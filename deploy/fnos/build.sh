#!/usr/bin/env bash
# Assemble the fnOS native fpk project for MiBeeBell. Run from repo root:
#   FNOS_ARCH=arm64 bash deploy/fnos/build.sh [version]   (default arm64)
#   FNOS_ARCH=amd64 bash deploy/fnos/build.sh [version]   (x86 fnOS boxes)
# Produces deploy/fnos/out/mibee-bell-<arch>/ ready for `fnpack build`
# (run fnpack where it is installed — on the fnOS box itself, or the
# official linux-amd64 binary in CI).
set -euo pipefail

VERSION="${1:-0.1.0}"
# Target architecture: "arm64" (fnOS platform=arm — aarch64 NAS (e.g. NanoPi-R4S class box), the
# class) or "amd64" (fnOS platform=x86). fnpack accepts platform values
# x86 / arm / loongarch / risc-v / all.
ARCH="${FNOS_ARCH:-arm64}"
case "${ARCH}" in
  arm64) FN_PLATFORM="arm" ;;
  amd64) FN_PLATFORM="x86" ;;
  *) echo "unsupported FNOS_ARCH (want arm64|amd64)" >&2; exit 2 ;;
esac
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
HERE="${ROOT}/deploy/fnos"
OUT="${HERE}/out/mibee-bell-${ARCH}"

cd "${ROOT}"

echo "==> cross-compiling linux/${ARCH} static binary (fnOS platform=${FN_PLATFORM})"
CGO_ENABLED=0 GOOS=linux GOARCH=${ARCH} \
  go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
  -o "${OUT}/app/bin/mibee-bell" ./cmd/mibee-bell/

echo "==> assembling fnpack project"
mkdir -p "${OUT}/app/bin" "${OUT}/app/ui/images" "${OUT}/config" "${OUT}/cmd" "${OUT}/wizard"
cp "${HERE}/manifest" "${OUT}/manifest"
# sed patterns are spacing-agnostic ([[:space:]]*): the literal-space form
# silently missed the platform line (off by one space) and both arch
# packages shipped platform=arm — the x86 fpk was rejected by fnOS review.
sed -i -E "s/^version[[:space:]]*=.*/version               = ${VERSION}/" "${OUT}/manifest"
sed -i -E "s/^platform[[:space:]]*=.*/platform              = ${FN_PLATFORM}/" "${OUT}/manifest"
grep -E "^(version|platform)" "${OUT}/manifest"
cp "${HERE}/cmd/main" "${OUT}/cmd/main"
# Install wizard (wizard_ipv6 switch must reach cmd/main's BELL_LISTEN_HOST).
cp "${HERE}/wizard/install" "${OUT}/wizard/install"
chmod +x "${OUT}/cmd/main"
bash -n "${OUT}/cmd/main"   # never pack a broken start script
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
# box registered with the old name 404s the desktop icon (a real-box lesson,
# 2026-10-31) until the app is fully reinstalled.
cp "${HERE}/app/ui/images/bello_64.png" "${HERE}/app/ui/images/bello_256.png" "${OUT}/app/ui/images/"
cp "${HERE}/app/ui/images/bello_64.png" "${OUT}/app/ui/images/bell_64.png"
cp "${HERE}/app/ui/images/bello_256.png" "${OUT}/app/ui/images/bell_256.png"

echo "==> project assembled at ${OUT}"
echo "    next (where fnpack exists): fnpack build -d ${OUT}"
