#!/bin/sh
# fleet 插件安装脚本：在新建实例内以 root 执行（sh -s，工作目录 /，10 分钟超时）。
# 镜像已含：二进制 /usr/local/bin/mibee-bell、unit（已启用，ExecStartPre 从
# /etc/fleet-plugin/config.env 渲染配置）。本脚本保证服务起来并自检健康。
# 注意：fleet 任务链（plugin-installs）不执行本脚本——它是 Web 手动安装/
# 接入路径与人工排障用的等价入口。
set -eu

LISTEN_PORT="${LISTEN_PORT:-9080}"
BIN=/usr/local/bin/mibee-bell
[ -x "$BIN" ] || { echo "install: $BIN missing from plugin image" >&2; exit 1; }

mkdir -p /opt/mibee-bell /var/lib/mibee-bell /etc/fleet-plugin
cp /opt/mibee-bell/mibee-bell.service /etc/systemd/system/mibee-bell.service
systemctl daemon-reload
systemctl enable --now mibee-bell

# 自检：healthz 在 30s 内应答；curl 缺席时退化为 systemctl 状态判断。
i=0
while [ "$i" -lt 30 ]; do
  if command -v curl >/dev/null 2>&1; then
    curl -fsS "http://127.0.0.1:${LISTEN_PORT}/healthz" >/dev/null 2>&1 && { echo "install: mibee-bell healthy on :${LISTEN_PORT}"; exit 0; }
  elif [ "$(systemctl is-active mibee-bell)" = "active" ]; then
    echo "install: mibee-bell unit active on :${LISTEN_PORT}"
    exit 0
  fi
  i=$((i + 1))
  sleep 1
done
echo "install: /healthz did not come up within 30s" >&2
journalctl -u mibee-bell --no-pager -n 40 >&2 || true
exit 1
