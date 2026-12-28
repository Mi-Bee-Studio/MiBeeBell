#!/bin/sh
# MiBeeBell installer for Linux (systemd hosts; other inits get manual steps).
#
#   curl -fsSL <install.sh URL> | sudo sh                    # latest release
#   curl -fsSL <install.sh URL> | sudo sh -s -- --version 0.2.0
#   sudo sh install.sh --local mibee-bell_linux_arm64.tar.gz  # offline / air-gapped
#   sudo sh install.sh --uninstall [--purge]
#
# Downloads the release archive for this CPU from the public releases page,
# verifies its SHA-256 against the release's checksums.txt, installs the
# binary to /opt/mibee-bell, writes a minimal config on first install and a
# hardened systemd unit, then starts the service. Re-running it upgrades in
# place: config and database stay, the previous binary is kept as
# mibee-bell.bak. The admin password is set on the first visit to the web UI.
#
# Environment overrides (each also has a flag):
#   BELL_VERSION        release to install, e.g. 0.2.0 (default: newest stable)
#   BELL_PORT           listen port written to a NEW config (default 9080)
#   BELL_DIR            install directory (default /opt/mibee-bell)
#   BELL_DOWNLOAD_BASE  release download base (point it at a mirror)
#   BELL_RELEASES_API   GitHub API endpoint listing the releases
#   BELL_RELEASES_FEED  releases atom feed (fallback when the API is rate-limited)
set -eu

# Release source. The project's own releases use `vX.Y.Z` tags with bare
# `mibee-bell-<arch>` binaries; legacy releases in `mickeyzzc/releases` used
# `mibeebell-vX.Y.Z` tags with `mibee-bell_linux_<arch>.tar.gz` archives.
# Both naming schemes are auto-detected; BELL_DOWNLOAD_BASE / BELL_RELEASES_API
# / BELL_RELEASES_FEED can point at a mirror or the legacy repo.
REPO_RELEASES="https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download"
REPO_API="https://api.github.com/repos/Mi-Bee-Studio/MiBeeBell/releases?per_page=100"
REPO_FEED="https://github.com/Mi-Bee-Studio/MiBeeBell/releases.atom"

version="${BELL_VERSION:-}"
port="${BELL_PORT:-9080}"
dir="${BELL_DIR:-/opt/mibee-bell}"
download_base="${BELL_DOWNLOAD_BASE:-$REPO_RELEASES}"
releases_api="${BELL_RELEASES_API:-$REPO_API}"
releases_feed="${BELL_RELEASES_FEED:-$REPO_FEED}"
local_file=""
action="install"
purge=0
start=1
service="mibee-bell"
user="mibee"

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

usage() {
	cat <<'EOF'
Usage: install.sh [options]
  --version X.Y.Z   install this release (default: newest stable)
  --port N          listen port for a new config (default 9080)
  --dir PATH        install directory (default /opt/mibee-bell)
  --local FILE      install from a downloaded .tar.gz (or bare binary), no network
  --no-start        install but do not (re)start the service
  --uninstall       stop and remove the service and binary (keeps data)
  --purge           with --uninstall: also delete the directory and the user
  --print-unit      print the systemd unit this script installs, then exit
  -h, --help        this help
EOF
}

# unit renders the systemd unit for the install directory ($1). It must stay
# identical to deploy/mibee-bell.service for the default directory (CI diffs
# `install.sh --print-unit` against that file).
unit() {
	cat <<EOF
[Unit]
Description=MiBeeBell (蜂铃) — MiBee ecosystem alert notification hub
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$user
Group=$user
ExecStart=$1/mibee-bell --config $1/config.yaml
WorkingDirectory=$1
Restart=on-failure
RestartSec=5
# hardening
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=$1
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--version) version="${2:?--version needs a value}"; shift 2 ;;
	--port) port="${2:?--port needs a value}"; shift 2 ;;
	--dir) dir="${2:?--dir needs a value}"; shift 2 ;;
	--local) local_file="${2:?--local needs a file}"; shift 2 ;;
	--no-start) start=0; shift ;;
	--uninstall) action="uninstall"; shift ;;
	--purge) purge=1; shift ;;
	--print-unit) unit "$dir"; exit 0 ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown option: $1" ;;
	esac
done

version="${version#v}"
case "$port" in '' | *[!0-9]*) die "--port must be a number: $port" ;; esac
case "$dir" in /*) ;; *) die "--dir must be an absolute path: $dir" ;; esac

[ "$(uname -s)" = "Linux" ] || die "Linux only (use the Windows zip or the fnOS package elsewhere)"
[ "$(id -u)" -eq 0 ] || die "run as root (sudo)"

has() { command -v "$1" >/dev/null 2>&1; }
systemd_up() { has systemctl && [ -d /run/systemd/system ]; }

fetch() { # fetch URL DEST
	if has curl; then
		curl -fsSL --retry 3 -o "$2" "$1"
	elif has wget; then
		wget -q -O "$2" "$1"
	else
		die "need curl or wget"
	fi
}

stop_service() {
	if systemd_up && systemctl is-active --quiet "$service" 2>/dev/null; then
		systemctl stop "$service"
	fi
}

if [ "$action" = "uninstall" ]; then
	stop_service
	if systemd_up; then
		systemctl disable "$service" >/dev/null 2>&1 || true
		rm -f "/etc/systemd/system/$service.service"
		systemctl daemon-reload
	fi
	rm -f "$dir/mibee-bell" "$dir/mibee-bell.bak"
	if [ "$purge" -eq 1 ]; then
		rm -rf "$dir"
		if id "$user" >/dev/null 2>&1; then
			userdel "$user" 2>/dev/null || deluser "$user" 2>/dev/null || true
		fi
		say "MiBeeBell removed, including $dir (config + database)."
	else
		say "MiBeeBell removed. Config and database kept in $dir (--purge deletes them)."
	fi
	exit 0
fi

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
armv6l | armv7l | armhf | arm) arch=armv6 ;; # the ARMv6 build runs on ARMv7 too
*) die "unsupported CPU: $(uname -m) (supported: x86_64, aarch64, armv6/armv7)" ;;
esac

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

if [ -n "$local_file" ]; then
	[ -f "$local_file" ] || die "no such file: $local_file"
	case "$local_file" in
	*.tar.gz | *.tgz) tar -xzf "$local_file" -C "$tmp" ;;
	*) cp "$local_file" "$tmp/mibee-bell" ;;
	esac
	say "installing from $local_file (checksum not verified — compare it with checksums.txt yourself)"
else
	# Two release naming schemes are supported: current `vX.Y.Z` tags with
	# bare `mibee-bell-<arch>` binaries, and legacy `mibeebell-vX.Y.Z` tags
	# with `mibee-bell_linux_<arch>.tar.gz` archives (mickeyzzc/releases).
	tag=""
	if [ -z "$version" ]; then
		# newest first, stable only: both patterns end at the closing quote, so a
		# pre-release tag (v0.2.1-rc.1) never matches as "0.2.1"
		if fetch "$releases_api" "$tmp/releases.json" 2>/dev/null; then
			tag="$(grep -oE '"tag_name": *"(mibeebell-)?v[0-9][0-9.]*"' "$tmp/releases.json" | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')"
		fi
		if [ -z "$tag" ] && fetch "$releases_feed" "$tmp/releases.atom" 2>/dev/null; then
			# the API is rate-limited per IP (shared NAT); the feed is not
			tag="$(grep -oE 'releases/tag/(mibeebell-)?v[0-9][0-9.]*"' "$tmp/releases.atom" | head -n 1 | sed 's|.*releases/tag/||; s/"$//')"
		fi
		version="${tag##*v}"
		[ -n "$version" ] || die "cannot find the latest MiBeeBell release; pass --version X.Y.Z"
	else
		tag="v$version"
	fi
	say "downloading MiBeeBell $version ($arch)..."
	found=0
	for candidate_tag in "$tag" "mibeebell-v$version"; do
		[ "$found" -eq 0 ] || break
		base="$download_base/$candidate_tag"
		for asset in "mibee-bell-$arch" "mibee-bell_linux_$arch.tar.gz"; do
			fetch "$base/$asset" "$tmp/$asset" 2>/dev/null || continue
			fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "download failed: $base/checksums.txt"
			has sha256sum || die "need sha256sum to verify the download"
			# sha256sum -c on empty stdin exits 0 ("no properly formatted
			# checksum lines found"): assert the asset line exists first.
			line=$(cd "$tmp" && grep "[ *]$asset\$" checksums.txt | head -n 1)
			[ -n "$line" ] || die "checksum entry missing for $asset -- not installing"
			(cd "$tmp" && printf "%s\n" "$line" | sha256sum -c - >/dev/null) ||
				die "checksum mismatch for $asset -- not installing"
			found=1
			break
		done
	done
	[ "$found" -eq 1 ] || die "download failed: no release asset for MiBeeBell $version ($arch)"
	say "checksum ok"
	case "$asset" in
	*.tar.gz) tar -xzf "$tmp/$asset" -C "$tmp" ;;
	*) cp "$tmp/$asset" "$tmp/mibee-bell" ;;
	esac
fi
[ -f "$tmp/mibee-bell" ] || die "no mibee-bell binary in the package"

stop_service
mkdir -p "$dir"
had_config=0
[ -f "$dir/config.yaml" ] && had_config=1
if [ -f "$dir/mibee-bell" ]; then
	cp -p "$dir/mibee-bell" "$dir/mibee-bell.bak"
	upgraded=1
else
	upgraded=0
fi
cp "$tmp/mibee-bell" "$dir/mibee-bell.new"
chmod 0755 "$dir/mibee-bell.new"
mv "$dir/mibee-bell.new" "$dir/mibee-bell"

if [ ! -f "$dir/config.yaml" ]; then
	cat >"$dir/config.yaml" <<EOF
# MiBeeBell config. Everything else is set in the web UI (Settings), which
# writes it back here. The admin password is created on the first visit.
server:
  listen: ":$port"
storage:
  path: $dir/mibee-bell.db
EOF
fi
# config.yaml carries the admin password hash / crypto key / API keys once
# the wizard writes them — never group/other readable (#116).
chmod 0600 "$dir/config.yaml"

if ! id "$user" >/dev/null 2>&1; then
	if has useradd; then
		useradd --system --home-dir "$dir" --no-create-home --shell /usr/sbin/nologin "$user"
	else
		adduser -S -D -H -h "$dir" "$user" # busybox
	fi
fi
chown -R "$user:$user" "$dir"

listen="$(sed -n 's/^ *listen: *"\{0,1\}\([^"]*\)"\{0,1\} *$/\1/p' "$dir/config.yaml" | head -n 1)"
port_now="${listen##*:}"
installed="$("$dir/mibee-bell" -version 2>/dev/null || echo "mibee-bell")"

if systemd_up; then
	unit "$dir" >"/etc/systemd/system/$service.service"
	systemctl daemon-reload
	systemctl enable "$service" >/dev/null 2>&1
	if [ "$start" -eq 1 ]; then
		systemctl restart "$service"
		ok=0
		for _ in 1 2 3 4 5 6 7 8 9 10; do
			if has curl && curl -fs -o /dev/null "http://127.0.0.1:${port_now:-$port}/healthz"; then ok=1; break; fi
			if ! has curl && has wget && wget -q -O /dev/null "http://127.0.0.1:${port_now:-$port}/healthz"; then ok=1; break; fi
			sleep 1
		done
		if [ "$ok" -ne 1 ]; then
			if [ "$upgraded" -eq 1 ] && [ -f "$dir/mibee-bell.bak" ]; then
				say "health check failed on port ${port_now:-$port} — rolling back to previous binary"
				systemctl stop "$service" >/dev/null 2>&1 || true
				cp -p "$dir/mibee-bell.bak" "$dir/mibee-bell"
				chown "$user:$user" "$dir/mibee-bell" 2>/dev/null || true
				systemctl start "$service" >/dev/null 2>&1 || true
				ok2=0
				for _ in 1 2 3 4 5 6 7 8 9 10; do
					if has curl && curl -fs -o /dev/null "http://127.0.0.1:${port_now:-$port}/healthz"; then ok2=1; break; fi
					if ! has curl && has wget && wget -q -O /dev/null "http://127.0.0.1:${port_now:-$port}/healthz"; then ok2=1; break; fi
					sleep 1
				done
				if [ "$ok2" -eq 1 ]; then
					die "upgrade failed: new binary never became healthy; rolled back to previous binary (config/data untouched)"
				else
					die "upgrade failed and rollback did not answer healthz either — check: journalctl -u $service -n 50"
				fi
			fi
			say "warning: no answer on port ${port_now:-$port} yet — check: journalctl -u $service -n 50"
		fi
	fi
else
	say "systemd not found — start it yourself:"
	say "  su -s /bin/sh $user -c '$dir/mibee-bell --config $dir/config.yaml'"
fi

if [ "$upgraded" -eq 1 ]; then
	say "upgraded: $installed (previous binary kept as $dir/mibee-bell.bak; config and data unchanged)"
elif [ "$had_config" -eq 1 ]; then
	say "installed: $installed (reusing the config and data already in $dir)"
else
	say "installed: $installed"
	say "open http://<this-host>:${port_now:-$port} to set the admin password"
fi
