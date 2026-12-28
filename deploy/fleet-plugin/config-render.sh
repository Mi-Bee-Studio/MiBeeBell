#!/bin/sh
# fleet 插件镜像的配置渲染器（unit 的 ExecStartPre）：
# 读 /etc/fleet-plugin/config.env（fleet inject_config 写入的模板值：
# LISTEN_PORT / ADMIN_PASSWORD），渲染 /opt/mibee-bell/config.yaml 后返回，
# 由 ExecStart 启动 bell。
# 幂等：已存在配置且未提供新 ADMIN_PASSWORD 时保持现状（升级重启不丢配置）。
set -eu

ENV_FILE=/etc/fleet-plugin/config.env
CONF=/opt/mibee-bell/config.yaml
BIN=/usr/local/bin/mibee-bell
DATA_DIR=/var/lib/mibee-bell

LISTEN_PORT="9080"
ADMIN_PASSWORD=""
if [ -f "$ENV_FILE" ]; then
  # config.env 行形如 key='value'
  LISTEN_PORT=$(sed -n "s/^LISTEN_PORT='\(.*\)'/\1/p" "$ENV_FILE" | tail -1)
  ADMIN_PASSWORD=$(sed -n "s/^ADMIN_PASSWORD='\(.*\)'/\1/p" "$ENV_FILE" | tail -1)
fi
[ -n "$LISTEN_PORT" ] || LISTEN_PORT=9080

mkdir -p "$(dirname "$CONF")" "$DATA_DIR"

if [ -f "$CONF" ] && [ -z "$ADMIN_PASSWORD" ]; then
  exit 0 # 已有配置且无新口令：保持现状
fi

{
  echo "# rendered by config-render.sh $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  echo "server:"
  echo "  listen: \"0.0.0.0:${LISTEN_PORT}\""
  echo "storage:"
  echo "  driver: \"sqlite\""
  echo "  path: \"$DATA_DIR/bell.db\""
} > "$CONF"

if [ -n "$ADMIN_PASSWORD" ]; then
  # Password goes over stdin only — never as a process-list-visible argument (#122).
  HASH="$(printf '%s\n' "$ADMIN_PASSWORD" | "$BIN" hash-password 2>/dev/null | sed -n 's/.*"password_hash":"\([^"]*\)".*/\1/p')"
  [ -n "$HASH" ] || { echo "config-render: hash-password produced no hash" >&2; exit 1; }
  printf 'auth:\n  password_hash: "%s"\n' "$HASH" >> "$CONF"
fi

chmod 600 "$CONF"
