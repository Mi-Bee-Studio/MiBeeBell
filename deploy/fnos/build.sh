#!/usr/bin/env bash
# Assemble the fnOS native fpk project for MiBeeBell. Run from repo root:
#   bash deploy/fnos/build.sh [version]
# Produces deploy/fnos/out/mibee-bell/ ready for `fnpack build`
# (run fnpack where it is installed — on the fnOS box itself).
set -euo pipefail

VERSION="${1:-0.1.0}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
HERE="${ROOT}/deploy/fnos"
OUT="${HERE}/out/mibee-bell"

cd "${ROOT}"

echo "==> cross-compiling linux/arm64 static binary"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
  -o "${OUT}/app/bin/mibee-bell" ./cmd/mibee-bell/

echo "==> assembling fnpack project"
mkdir -p "${OUT}/app/bin" "${OUT}/app/ui/images" "${OUT}/config" "${OUT}/cmd"
cp "${HERE}/manifest" "${OUT}/manifest"
sed -i "s/^version               = .*/version               = ${VERSION}/" "${OUT}/manifest"
cp "${HERE}/cmd/main" "${OUT}/cmd/main"
chmod +x "${OUT}/cmd/main"
for hook in install_init install_callback uninstall_init uninstall_callback \
            upgrade_init upgrade_callback config_init config_callback; do
  printf '#!/bin/bash\nexit 0\n' > "${OUT}/cmd/${hook}"
  chmod +x "${OUT}/cmd/${hook}"
done
cp "${HERE}/config/privilege" "${HERE}/config/resource" "${OUT}/config/"
cp "${HERE}/app/ui/config" "${OUT}/app/ui/config"
cp "${HERE}/ICON.PNG" "${HERE}/ICON_256.PNG" "${OUT}/"
# bello_* matches app/ui/config's icon pattern. bell_* aliases keep legacy
# registrations working after in-place upgrades: fnOS snapshots ui/config's
# icon path at install time and never re-reads it, so a renamed pattern on a
# box registered with the old name 404s the desktop icon (R4S lesson,
# 2026-10-31) until the app is fully reinstalled.
cp "${HERE}/app/ui/images/bello_64.png" "${HERE}/app/ui/images/bello_256.png" "${OUT}/app/ui/images/"
cp "${HERE}/app/ui/images/bello_64.png" "${OUT}/app/ui/images/bell_64.png"
cp "${HERE}/app/ui/images/bello_256.png" "${OUT}/app/ui/images/bell_256.png"

echo "==> project assembled at ${OUT}"
echo "    next (on the fnOS box): fnpack build -d <this-dir> && sudo appcenter-cli install-fpk <fpk>"
