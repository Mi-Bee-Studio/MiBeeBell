#!/usr/bin/env sh
# MiBeeBell installer: copies the binary into /opt/mibee-bell and installs
# the systemd unit. Run as root on the target host:
#   ./install.sh /path/to/mibee-bell-linux-<arch>
set -eu

binary="${1:?usage: install.sh <path-to-mibee-bell-binary>}"
dest=/opt/mibee-bell

mkdir -p "$dest"
install -m 0755 "$binary" "$dest/mibee-bell.new"
[ -f "$dest/mibee-bell" ] && mv "$dest/mibee-bell" "$dest/mibee-bell.bak.$(date +%Y%m%d-%H%M%S)"
mv "$dest/mibee-bell.new" "$dest/mibee-bell"

if [ ! -f "$dest/config.yaml" ]; then
  cat > "$dest/config.yaml" <<'EOF'
server:
  listen: ":9080"
storage:
  path: /opt/mibee-bell/mibee-bell.db
ingest:
  alertmanager: true
  bark_compat: true
EOF
  echo "wrote default config to $dest/config.yaml (edit it, then run:"
  echo "  $dest/mibee-bell hash-password   # → auth.password_hash)"
  echo "  $dest/mibee-bell encrypt-config  # → 渠道凭证加密迁移 crypto.key)"
fi

id mibee >/dev/null 2>&1 || useradd --system --home "$dest" --shell /usr/sbin/nologin mibee
chown -R mibee:mibee "$dest"

install -m 0644 "$(dirname "$0")/mibee-bell.service" /etc/systemd/system/mibee-bell.service
systemctl daemon-reload
systemctl enable mibee-bell
echo "installed. start with: systemctl start mibee-bell"
