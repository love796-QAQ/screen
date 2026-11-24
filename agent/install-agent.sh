#!/bin/sh
set -eu
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
[ "$(id -u)" = 0 ] || { echo 'run as root' >&2; exit 1; }
binary=${CANTEEN_AGENT_BINARY:-$source_dir/dist/canteen-agent-linux-amd64}
[ -s "$binary" ] || { echo "build the Agent first: $binary" >&2; exit 1; }
terminal_binary=${SCREEN_TERMINAL_CONTROL_BINARY:-$source_dir/dist/screen-terminal-control-linux-amd64}
[ -s "$terminal_binary" ] || { echo "build terminal control first: $terminal_binary" >&2; exit 1; }
update_binary=${SCREEN_UPDATE_BINARY:-$source_dir/dist/screen-update-linux-amd64}
[ -s "$update_binary" ] || { echo 'build update helper before installation' >&2; exit 1; }
for update_asset in update-public-key VERSION screen-update.service screen-update-recover.service screen-update-check.service screen-update-check.timer 49-screen-update.rules 49-screen-time.rules; do
 [ -s "$source_dir/$update_asset" ] || { echo "missing update bootstrap asset: $update_asset" >&2; exit 1; }
done
if [ -e /etc/screen-kiosk/update-public-key ] && ! cmp -s "$source_dir/update-public-key" /etc/screen-kiosk/update-public-key; then
 echo 'installed update trust root differs; explicit administrator key migration required' >&2; exit 1
fi
if [ -f /usr/local/bin/screen-terminal-control ]; then
  upgrade_backup="/var/backups/screen-terminal-control-$(date -u +%Y%m%d-%H%M%S)-$$"
  install -d -m 0700 "$upgrade_backup"
  for previous in /usr/local/bin/screen-terminal-control /usr/local/lib/screen-maintenance.py \
    /etc/systemd/system/screen-terminal-control.service /etc/systemd/system/screen-maintenance.service \
    /etc/polkit-1/rules.d/49-screen-network.rules /usr/local/share/screen-kiosk/unconfigured.html \
    /etc/canteen-agent/config.json /home/screen/.config/canteen-agent/server-url /var/lib/screen-kiosk/kiosk-url; do
    if [ -f "$previous" ]; then cp -p --parents "$previous" "$upgrade_backup/"; fi
  done
  printf '终端升级备份：%s\n' "$upgrade_backup"
fi
# The standalone upgrade path needs the same runtime tools as ISO/online install.
if id screen >/dev/null 2>&1; then
  missing_packages=
  for package in imagemagick x11vnc dnsmasq-base nftables qrencode network-manager xdotool xclip x11-xserver-utils python3 python3-gi iproute2 polkitd; do
    if ! dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q 'install ok installed'; then
      missing_packages="$missing_packages $package"
    fi
  done
  if [ -n "$missing_packages" ]; then
    apt-get update
    # Package names above are a fixed allowlist, never caller-supplied text.
    apt-get install -y --no-install-recommends $missing_packages
  fi
fi
server_url=${1:-${CANTEEN_SERVER_URL:-}}
if [ -n "$server_url" ]; then
  server_url=$("$binary" --normalize-server-url "$server_url")
  command -v python3 >/dev/null || { echo 'python3 is required to update JSON configuration' >&2; exit 1; }
fi
install -d -m 0755 /etc/canteen-agent /var/lib/canteen-agent /usr/local/bin /etc/polkit-1/rules.d /etc/systemd/system
if id screen >/dev/null 2>&1; then
  install -d -o screen -g screen -m 0750 /var/lib/screen-kiosk /home/screen/.config/canteen-agent
fi
config=/etc/canteen-agent/config.json
if [ ! -f "$config" ]; then
  install -m 0644 "$source_dir/config.default.json" "$config"
fi
if [ -n "$server_url" ]; then
  python3 - "$config" "$server_url" <<'PY'
import json, os, sys
path, url = sys.argv[1:]
with open(path, encoding='utf-8') as f:
    config = json.load(f)
config.setdefault('server', {})['url'] = url
temporary = path + '.new'
with open(temporary, 'w', encoding='utf-8') as f:
    json.dump(config, f, indent=2)
    f.write('\n')
os.chmod(temporary, 0o644)
os.replace(temporary, path)
PY
  if id screen >/dev/null 2>&1; then
    install -d -o screen -g screen -m 0700 /home/screen/.config/canteen-agent
    printf '%s\n' "$server_url" > /home/screen/.config/canteen-agent/server-url.new
    chown screen:screen /home/screen/.config/canteen-agent/server-url.new
    chmod 0600 /home/screen/.config/canteen-agent/server-url.new
    mv /home/screen/.config/canteen-agent/server-url.new /home/screen/.config/canteen-agent/server-url
  fi
fi
# Replace the executable atomically so upgrades also work while it is running.
install -m 0755 "$binary" /usr/local/bin/canteen-agent.new
if [ -f /usr/local/bin/canteen-agent ]; then
  cp -p /usr/local/bin/canteen-agent /usr/local/bin/canteen-agent.previous
fi
mv /usr/local/bin/canteen-agent.new /usr/local/bin/canteen-agent
install -m 0755 "$terminal_binary" /usr/local/bin/screen-terminal-control.new
mv /usr/local/bin/screen-terminal-control.new /usr/local/bin/screen-terminal-control
install -m 0644 "$source_dir/screen-terminal-control.service" /etc/systemd/system/screen-terminal-control.service
install -m 0644 "$source_dir/canteen-agent.service" /etc/systemd/system/canteen-agent.service
install -m 0644 "$source_dir/49-screen-agent.rules" /etc/polkit-1/rules.d/49-screen-agent.rules
install -m 0644 "$source_dir/49-screen-network.rules" /etc/polkit-1/rules.d/49-screen-network.rules
install -m 0644 "$source_dir/49-screen-time.rules" /etc/polkit-1/rules.d/49-screen-time.rules
sed -i 's/\r$//' /etc/polkit-1/rules.d/49-screen-time.rules
install -d -m 0755 /usr/local/lib
install -m 0755 "$source_dir/screen-maintenance.py" /usr/local/lib/screen-maintenance.py
install -m 0644 "$source_dir/screen-maintenance.service" /etc/systemd/system/screen-maintenance.service
if id screen >/dev/null 2>&1 && [ -f "$source_dir/../iso-build/assets/unconfigured.html" ]; then
  install -d -m 0755 /usr/local/share/screen-kiosk
  install -m 0644 "$source_dir/../iso-build/assets/unconfigured.html" /usr/local/share/screen-kiosk/unconfigured.html
fi
sed -i 's/\r$//' /usr/local/lib/screen-maintenance.py /etc/systemd/system/screen-maintenance.service /etc/polkit-1/rules.d/49-screen-network.rules
sed -i 's/\r$//' /etc/systemd/system/canteen-agent.service /etc/systemd/system/screen-terminal-control.service /etc/polkit-1/rules.d/49-screen-agent.rules
systemctl daemon-reload
systemctl enable canteen-agent.service
if id screen >/dev/null 2>&1; then systemctl enable screen-terminal-control.service screen-maintenance.service; fi
systemctl restart canteen-agent.service
if id screen >/dev/null 2>&1; then systemctl restart screen-terminal-control.service; fi
if id screen >/dev/null 2>&1; then systemctl restart screen-maintenance.service; fi

# Bootstrap immutable update trust from this reviewed installation source.
install -d -m 0755 /etc/screen-kiosk /usr/local/share/screen-kiosk
install -m 0755 "$update_binary" /usr/local/bin/screen-update
if [ ! -e /etc/screen-kiosk/update-public-key ]; then
 install -m 0644 "$source_dir/update-public-key" /etc/screen-kiosk/update-public-key
fi
install -m 0644 "$source_dir/VERSION" /usr/local/share/screen-kiosk/version
for update_asset in screen-update.service screen-update-recover.service screen-update-check.service screen-update-check.timer; do
 install -m 0644 "$source_dir/$update_asset" "/etc/systemd/system/$update_asset"
 sed -i 's/\r$//' "/etc/systemd/system/$update_asset"
done
install -m 0644 "$source_dir/49-screen-update.rules" /etc/polkit-1/rules.d/49-screen-update.rules
systemctl daemon-reload
systemctl enable screen-update-recover.service

sed -i 's/\r$//' /etc/polkit-1/rules.d/49-screen-update.rules
systemctl enable --now screen-update-check.timer
