#!/usr/bin/env bash
# 把 MiBeeBell 构建成 fleet 插件镜像并在目标集群发布为本地别名。
#
# 前置：WSL 已构建 build/mibee-bell-linux-amd64（GOOS=linux GOARCH=amd64
# CGO_ENABLED=0，含 go:embed 的 web/dist）。
#
# 用法（在能免密操作 incus 的宿主上执行，如 n100-server）：
#   ./build-image.sh <宿主上二进制路径> [别名]     # 默认别名 mibeebell-test
#
# 流程：起临时 debian/13 构建容器 → 推入二进制与 unit → 提交 → 停止 →
# publish 为集群本地镜像别名（fleet 插件 manifest 的 image.reference）。
set -euo pipefail

BIN_SRC="${1:?usage: build-image.sh <binary-on-host> [alias]}"
ALIAS="${2:-mibeebell-test}"
BUILDER="bell-image-builder-$$"

cleanup() { incus delete --force "$BUILDER" 2>/dev/null || true; }
trap cleanup EXIT

incus launch images:debian/13 "$BUILDER"
until incus list "$BUILDER" --format csv -c s | grep -q RUNNING; do sleep 1; done
sleep 3 # 等网络就绪
# curl 烤进镜像：install.sh 的 healthz 自检依赖它（debian 基础容器默认没有）。
incus exec "$BUILDER" -- sh -c "apt-get update -qq && apt-get install -y -qq curl" || echo "WARN: curl install failed — install.sh 会退化为 systemctl 自检" >&2

incus file push "$BIN_SRC" "$BUILDER/usr/local/bin/mibee-bell"
incus exec "$BUILDER" -- chmod +x /usr/local/bin/mibee-bell
incus exec "$BUILDER" -- mkdir -p /opt/mibee-bell /var/lib/mibee-bell /etc/fleet-plugin
HERE="$(cd "$(dirname "$0")" && pwd)"
incus file push "$HERE/mibee-bell.service" "$BUILDER/opt/mibee-bell/mibee-bell.service"
incus file push "$HERE/config-render.sh" "$BUILDER/opt/mibee-bell/config-render.sh"
incus exec "$BUILDER" -- chmod +x /opt/mibee-bell/config-render.sh
# unit 必须在镜像里就是启用态：fleet 任务链创建容器后不会跑 install.sh，
# bell 要随容器首次开机自动起来（配置由 ExecStartPre 在启动时渲染）。
incus exec "$BUILDER" -- sh -c "cp /opt/mibee-bell/mibee-bell.service /etc/systemd/system/ && systemctl daemon-reload && systemctl enable mibee-bell"

incus stop "$BUILDER"
incus publish "$BUILDER" --alias "$ALIAS" description="MiBeeBell fleet plugin image (binary + unit)" >/dev/null
incus image list | grep -F "$ALIAS"
echo "image alias '$ALIAS' published — manifest.yaml 的 artifact.image.reference 指向它"
