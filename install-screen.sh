#!/usr/bin/env bash
# Debian 13 x86_64 public-screen kiosk installer. Run as root with: sudo bash install-screen.sh
set -Eeuo pipefail

SCREEN_URL=''
ADMIN_USER='screenadmin'
SCREEN_USER='screen'
SCREEN_VERSION_FILE="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/screen-version.txt"
CHROMIUM_KIOSK_POLICY="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/iso-build/assets/chromium-kiosk-policy.json"

if [[ ${EUID} -ne 0 ]]; then
  echo '请使用 sudo bash install-screen.sh 运行。' >&2
  exit 1
fi
if [[ ! -r /etc/os-release ]]; then
  echo '未识别的系统。此脚本仅面向 Debian 13。' >&2
  exit 1
fi
. /etc/os-release
if [[ ${ID:-} != debian || ${VERSION_CODENAME:-} != trixie ]]; then
  echo "当前系统为 ${PRETTY_NAME:-未知}；请在 Debian 13 (trixie) 上运行。" >&2
  exit 1
fi
if [[ ! -r $SCREEN_VERSION_FILE ]]; then
  echo '找不到 screen-version.txt。' >&2
  exit 1
fi
if [[ ! -r $CHROMIUM_KIOSK_POLICY ]]; then
  echo '找不到 Chromium 大屏策略文件。' >&2
  exit 1
fi
SCREEN_VERSION=$(head -n 1 "$SCREEN_VERSION_FILE")
if [[ ! $SCREEN_VERSION =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo 'screen-version.txt 格式无效。' >&2
  exit 1
fi
if ! id "$ADMIN_USER" &>/dev/null; then
  echo "管理员用户 $ADMIN_USER 不存在。请修改脚本中的 ADMIN_USER 后重试。" >&2
  exit 1
fi
agent_dir="$(CDPATH= cd -- "$(dirname -- "$0")/agent" && pwd)"
test -s "$agent_dir/dist/canteen-agent-linux-amd64" || {
  echo '请先构建 agent/dist/canteen-agent-linux-amd64。' >&2
  exit 1
}
test -s "$agent_dir/dist/screen-terminal-control-linux-amd64" || {
  echo '请先构建 agent/dist/screen-terminal-control-linux-amd64。' >&2
  exit 1
}
AGENT_VERSION=$("$agent_dir/dist/canteen-agent-linux-amd64" --version)
if [[ ! $AGENT_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo 'Agent 二进制返回的版本号无效。' >&2
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends \
  xserver-xorg x11-xserver-utils xinit openbox \
  chromium network-manager dbus-x11 python3-gi gir1.2-gtk-3.0 librsvg2-common \
  ca-certificates fonts-noto-cjk xclip xdotool imagemagick dnsmasq-base nftables qrencode iproute2 polkitd

systemctl enable NetworkManager
if ! id "$SCREEN_USER" &>/dev/null; then
  adduser --disabled-password --gecos 'Public Screen Kiosk' "$SCREEN_USER"
fi
usermod -aG video,audio,render "$SCREEN_USER"
sh "$agent_dir/install-agent.sh"

install -d -m 0755 /etc/xdg/openbox
install -d -m 0755 /home/screen/.config/gtk-3.0
install -d -m 0755 /etc/X11/xorg.conf.d
install -d -m 0755 /var/lib/screen-kiosk /usr/local/share/screen-kiosk
install -m 0644 "$(dirname "$0")/iso-build/assets/unconfigured.html" /usr/local/share/screen-kiosk/unconfigured.html
if [[ ! -f /var/lib/screen-kiosk/kiosk-url ]]; then
  printf '%s\n' "$SCREEN_URL" > /var/lib/screen-kiosk/kiosk-url
fi
chown "$SCREEN_USER:$SCREEN_USER" /var/lib/screen-kiosk /var/lib/screen-kiosk/kiosk-url
install -m 0755 "$(dirname "$0")/iso-build/assets/screen-settings" /usr/local/bin/screen-settings
install -m 0755 "$(dirname "$0")/iso-build/assets/screen-settings-gtk.py" /usr/local/bin/screen-settings-gtk.py
install -m 0755 "$(dirname "$0")/iso-build/assets/screen-kiosk-clear-cache" /usr/local/bin/screen-kiosk-clear-cache
install -m 0755 "$(dirname "$0")/iso-build/assets/open-network-settings" /usr/local/bin/open-network-settings
install -m 0755 "$(dirname "$0")/iso-build/assets/configure-display-url" /usr/local/bin/configure-display-url
install -m 0644 "$(dirname "$0")/iso-build/assets/gtk.css" /home/screen/.config/gtk-3.0/gtk.css
printf '%s\nagent=%s\ninstall-mode=online\n' "$SCREEN_VERSION" "$AGENT_VERSION" > /var/lib/screen-kiosk/version

cat > /etc/screen-kiosk.conf <<EOF
# 修改后执行：sudo systemctl restart screen-kiosk
SCREEN_URL='$SCREEN_URL'
EOF
chmod 0644 /etc/screen-kiosk.conf

cat > /etc/X11/xorg.conf.d/10-kiosk.conf <<'EOF'
Section "ServerFlags"
    Option "DontZap" "true"
EndSection
EOF

cat > /usr/local/bin/screen-kiosk-session <<'EOF'
#!/usr/bin/env bash
set -Eeuo pipefail
. /etc/screen-kiosk.conf
export DISPLAY=:0
export XDG_RUNTIME_DIR="/run/user/$(id -u)"

xset s off
xset -dpms
xset s noblank
openbox --config-file /etc/xdg/openbox/rc.xml &

STATE_DIR=/var/lib/screen-kiosk
CACHE_REQUEST="$STATE_DIR/cache-clear.request"
CACHE_PROCESSING="$STATE_DIR/cache-clear.processing"
CACHE_RESULT="$STATE_DIR/cache-clear.result"
consume_cache_request() {
  [[ -f "$CACHE_REQUEST" || -f "$CACHE_PROCESSING" ]] || return 0
  if [[ -f "$CACHE_REQUEST" ]]; then mv -f "$CACHE_REQUEST" "$CACHE_PROCESSING" || return 0; fi
  REQUEST_ID=$(python3 - "$CACHE_PROCESSING" <<'PY'
import json, re, sys
try: value=json.load(open(sys.argv[1], encoding="utf-8"))["id"]
except Exception: raise SystemExit(1)
if not isinstance(value,str) or not re.fullmatch(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}",value): raise SystemExit(1)
print(value)
PY
  ) || { echo "Invalid kiosk cache-clear request; refusing cleanup" >&2; rm -f "$CACHE_PROCESSING"; return 0; }
  RESULT_TMP="$CACHE_RESULT.$REQUEST_ID.tmp"
  if /usr/local/bin/screen-kiosk-clear-cache --wait-for-exit; then RESULT_OK=true; RESULT_ERROR=''; else RESULT_OK=false; RESULT_ERROR='缓存目录不可安全清理，请联系维护人员'; fi
  if ! python3 - "$REQUEST_ID" "$RESULT_OK" "$RESULT_ERROR" "$RESULT_TMP" <<'PY'
import json, os, sys
request_id, ok, error, path=sys.argv[1:]
with open(path,"w",encoding="utf-8") as output:
 json.dump({"id":request_id,"ok":ok=="true","error":error},output,ensure_ascii=False); output.write("\n"); output.flush(); os.fsync(output.fileno())
os.chmod(path,0o600)
PY
  then echo "Unable to write kiosk cache-clear result" >&2; rm -f "$RESULT_TMP" "$CACHE_PROCESSING"; return 0; fi
  if ! mv -f "$RESULT_TMP" "$CACHE_RESULT"; then echo "Unable to publish kiosk cache-clear result" >&2; rm -f "$RESULT_TMP"; fi
  rm -f "$CACHE_PROCESSING" || true
}

while true; do
  consume_cache_request || echo "Unable to consume kiosk cache-clear request" >&2
  SCREEN_URL=$(cat /var/lib/screen-kiosk/kiosk-url 2>/dev/null || true)
  case "$SCREEN_URL" in
    http://*|https://*) ;;
    *) SCREEN_URL=file:///usr/local/share/screen-kiosk/unconfigured.html ;;
  esac
  chromium \
    --kiosk "$SCREEN_URL" \
    --no-first-run \
    --no-default-browser-check \
    --disable-session-crashed-bubble \
    --disable-translate \
    --disable-features=Translate,MediaRouter,OptimizationHints,AutofillServerCommunication \
    --disable-sync \
    --user-data-dir=/var/lib/screen-kiosk/chromium-profile || true
  sleep 3
done
EOF
chmod 0755 /usr/local/bin/screen-kiosk-session
install -D -o root -g root -m 0644 "$CHROMIUM_KIOSK_POLICY" \
  /etc/chromium/policies/managed/screen-kiosk.json

cat > /etc/xdg/openbox/rc.xml <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<openbox_config xmlns="http://openbox.org/3.4/rc">
  <focus> <focusNew>yes</focusNew> </focus>
  <desktops> <number>1</number> </desktops>
  <keyboard>
    <keybind key="C-A-s"><action name="Execute"><command>/usr/local/bin/screen-settings</command></action></keybind>
  </keyboard>
  <mouse/>
  <menu/>
  <applications/>
</openbox_config>
EOF

cat > /etc/systemd/system/screen-kiosk.service <<EOF
[Unit]
Description=Public screen Chromium kiosk
After=network-online.target NetworkManager.service systemd-user-sessions.service
Wants=network-online.target

[Service]
User=$SCREEN_USER
Group=$SCREEN_USER
PAMName=login
TTYPath=/dev/tty1
TTYReset=yes
TTYVHangup=yes
TTYVTDisallocate=yes
StandardInput=tty
StandardOutput=null
StandardError=journal
Environment=HOME=/home/$SCREEN_USER
WorkingDirectory=/home/$SCREEN_USER
ExecStart=/usr/bin/startx /usr/local/bin/screen-kiosk-session -- :0 vt1 -keeptty -nolisten tcp
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable screen-kiosk.service
systemctl set-default multi-user.target

echo '部署完成。请执行 sudo reboot；重启后将自动显示大屏。'
