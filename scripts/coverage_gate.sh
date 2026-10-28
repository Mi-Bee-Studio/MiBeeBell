#!/usr/bin/env bash
# Coverage gate (ADR-027 / docs/quality.md §2).
# Usage: coverage_gate.sh <coverprofile> [total_min] [critical_min]
#   total_min     overall threshold in percent (default 85)
#   critical_min  per-package threshold for critical packages (default 80)
# Notes:
#   - `go test ./...` writes one block per (statement-range) per test binary,
#     so the same block can appear several times; duplicates are collapsed by
#     max(count), matching `go tool cover -func` semantics.
#   - Critical packages not yet present in the profile are skipped (they
#     cannot fail before they exist); every one that IS present must pass.
set -euo pipefail

profile=${1:?usage: coverage_gate.sh <coverprofile> [total_min] [critical_min]}
total_min=${2:-85}
critical_min=${3:-80}
module=$(go list -m)

awk -v module="$module" -v total_min="$total_min" -v critical_min="$critical_min" '
NR > 1 {
  key = $1
  stmts = $2
  count = $3
  if (!(key in cnt) || count > cnt[key]) cnt[key] = count
  st[key] = stmts
}
END {
  fail = 0
  for (k in cnt) {
    file = k; sub(/:.*/, "", file)
    pkg = file; sub(/\/[^\/]*$/, "", pkg)
    rel = pkg
    if (index(rel, module "/") == 1) rel = substr(rel, length(module) + 2)
    t[rel] += st[k]
    if (cnt[k] > 0) c[rel] += st[k]
  }
  gt = 0; gc = 0
  printf "package coverage (statements):\n"
  for (p in t) {
    pct = (t[p] == 0) ? 100 : 100 * c[p] / t[p]
    printf "  %s: %.1f%%\n", p, pct
    gt += t[p]; gc += c[p]
    if (p ~ /^internal\/(pipeline|rule|dispatch|store|ingest)(\/.*)?$/ && pct < critical_min) {
      printf "FAIL: critical package %s %.1f%% < %d%%\n", p, pct, critical_min > "/dev/stderr"
      fail = 1
    }
  }
  if (gt == 0) { printf "FAIL: empty coverage profile\n" > "/dev/stderr"; exit 1 }
  tpct = 100 * gc / gt
  printf "total: %.1f%% (min %s%%)\n", tpct, total_min
  if (tpct < total_min) {
    printf "FAIL: total coverage %.1f%% < %s%%\n", tpct, total_min > "/dev/stderr"
    fail = 1
  }
  exit fail
}
' "$profile"
