#!/usr/bin/env bash
# 把本目录打包成 .fleetplugin（fleet 插件商店格式，tar.gz，根目录即包内容）。
# 优先用 fleet 仓的 scripts/pack-plugin.sh（带必填校验与可选 HMAC 签名）；
# 找不到时退化为直接 tar。
# 用法：./build.sh [版本]   （默认读 manifest.yaml 的 version）
set -euo pipefail
cd "$(dirname "$0")"

VERSION=$(grep -E '^version:' manifest.yaml | awk '{print $2}')
OUT="bell-${VERSION}.fleetplugin"
FLEET_PACK="${FLEET_PACK:-/d/Repository/github.com/mickeyzzc/incus-fleet/scripts/pack-plugin.sh}"

if [ -x "$FLEET_PACK" ] || [ -f "$FLEET_PACK" ]; then
  bash "$FLEET_PACK" "$(pwd)" "$OUT"
else
  echo "pack-plugin.sh not found, plain tar fallback" >&2
  tar -czf "$OUT" manifest.yaml README.md install.sh mibee-bell.service build-image.sh
fi
echo "built ${OUT}:"
tar -tzf "$OUT"
