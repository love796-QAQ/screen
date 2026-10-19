#!/bin/sh
set -eu
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
[ "$(id -u)" = 0 ] || { echo 'run as root' >&2; exit 1; }
binary=${CANTEEN_AGENT_BINARY:-$source_dir/dist/canteen-agent-linux-amd64}
[ -s "$binary" ] || { echo "build the Agent first: $binary" >&2; exit 1; }
terminal_binary=${SCREEN_TERMINAL_CONTROL_BINARY:-$source_dir/dist/screen-terminal-control-linux-amd64}
[ -s "$terminal_binary" ] || { echo "build terminal control first: $terminal_binary" >&2; exit 1; }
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
sed -i 's/\r$//' /etc/systemd/system/canteen-agent.service /etc/systemd/system/screen-terminal-control.service /etc/polkit-1/rules.d/49-screen-agent.rules
systemctl daemon-reload
systemctl enable canteen-agent.service
if id screen >/dev/null 2>&1; then systemctl enable screen-terminal-control.service; fi
systemctl restart canteen-agent.service
if id screen >/dev/null 2>&1; then systemctl restart screen-terminal-control.service; fi
