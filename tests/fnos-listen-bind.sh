#!/usr/bin/env bash
# Regression test for the fnOS install-wizard IPv6 bind wiring.
#
# fnOS store review rejected MiBeeNvr 0.17 for public IPv6 exposure: Go's
# ":port" wildcard becomes a dual-stack [::] socket on Linux even when the
# config looks IPv4-ish. Bell applies the same fix: the install wizard's
# wizard_ipv6 switch (default off) drives BELL_LISTEN_HOST in cmd/main, and
# the Go binary pins literal IPv4 hosts to AF_INET.
#
# This test drives the real lifecycle script with a stubbed binary and asserts
# the env + generated config for every wizard value, plus the wizard schema and
# build.sh packaging step.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MAIN="$ROOT/deploy/fnos/cmd/main"
WIZARD="$ROOT/deploy/fnos/wizard/install"
BUILD="$ROOT/deploy/fnos/build.sh"

fail() { echo "FAIL: $*" >&2; exit 1; }

# --- 1. The install wizard must expose the switch, defaulting to off. --------
python3 - "$WIZARD" <<'PY'
import json, sys
steps = json.load(open(sys.argv[1], encoding="utf-8-sig"))
items = [item for step in steps for item in step.get("items", [])]
matches = [item for item in items if item.get("field") == "wizard_ipv6"]
if not matches:
    raise SystemExit("wizard/install has no wizard_ipv6 field")
item = matches[0]
if item.get("type") != "switch":
    raise SystemExit(f"wizard_ipv6 has unsupported control type {item.get('type')!r}")
init = item.get("initValue")
# fnpack's schema validates initValue as a STRING (a JSON boolean fails the
# whole package build). Keep it a string and keep it off.
if not isinstance(init, str) or init.lower() not in ("false", "0", "off"):
    raise SystemExit(f"wizard_ipv6 must default to off as a string, got initValue={init!r}")
PY

# --- 2. build.sh must pack wizard/install into the assembled fpk project. ----
grep -Fq 'wizard/install' "$BUILD" \
  || fail "deploy/fnos/build.sh does not copy wizard/install"

# --- 3. cmd/main must pin the host for both off and on wizard values. --------
run_start() { # run_start <wizard value> <capture file>
  local ipv6="$1" capture="$2" tmp
  tmp="$(mktemp -d)"
  mkdir -p "$tmp/app/cmd" "$tmp/app/app/bin" "$tmp/pkgvar"
  cp "$MAIN" "$tmp/app/cmd/main"
  cat > "$tmp/app/app/bin/mibee-bell" <<STUB
#!/usr/bin/env bash
{
  printf 'BELL_LISTEN_HOST=%s\n' "\${BELL_LISTEN_HOST:-}"
  printf 'CONFIG:\n'
  cat "\$2"
} > "$capture"
STUB
  chmod +x "$tmp/app/app/bin/mibee-bell"
  local env_args=("TRIM_PKGVAR=$tmp/pkgvar")
  [ -n "$ipv6" ] && env_args+=("wizard_ipv6=$ipv6")
  if ! env "${env_args[@]}" bash "$tmp/app/cmd/main" start >/dev/null 2>&1; then
    rm -rf "$tmp"
    fail "cmd/main start exited non-zero (wizard_ipv6=${ipv6:-<unset>})"
  fi
  for _ in $(seq 1 40); do
    [ -s "$capture" ] && break
    sleep 0.05
  done
  if [ ! -s "$capture" ]; then
    rm -rf "$tmp"
    fail "stubbed binary never ran (wizard_ipv6=${ipv6:-<unset>})"
  fi
  rm -rf "$tmp"
}

assert_binding() { # assert_binding <wizard value> <host> <listen addr>
  local ipv6="$1" want_host="$2" want_addr="$3" capture log
  capture="$(mktemp)"
  : > "$capture"
  run_start "$ipv6" "$capture"
  log="$(cat "$capture")"
  rm -f "$capture"
  grep -Fxq "BELL_LISTEN_HOST=$want_host" <<<"$log" \
    || fail "wizard_ipv6=${ipv6:-<unset>}: expected BELL_LISTEN_HOST=$want_host, got: $log"
  grep -Fq "listen: \"$want_addr\"" <<<"$log" \
    || fail "wizard_ipv6=${ipv6:-<unset>}: expected config listen: \"$want_addr\", got: $log"
}

assert_binding ""      "0.0.0.0" "0.0.0.0:9080" # upgrade path: no wizard value
assert_binding "0"     "0.0.0.0" "0.0.0.0:9080" # explicitly off
assert_binding "false" "0.0.0.0" "0.0.0.0:9080" # switch serialized as a string
assert_binding "no"    "0.0.0.0" "0.0.0.0:9080"
assert_binding "1"     "::"      "[::]:9080"    # opted in
assert_binding "true"  "::"      "[::]:9080"
assert_binding "TRUE"  "::"      "[::]:9080"
assert_binding "True"  "::"      "[::]:9080"
assert_binding "on"    "::"      "[::]:9080"
assert_binding "yes"   "::"      "[::]:9080"

echo "fnos-listen-bind: OK"