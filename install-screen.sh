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
  ca-certificates fonts-noto-cjk xclip xdotool imagemagick dnsmasq-base nftables qrencode iproute2 polkitd \
  zenity unclutter-xfixes wmctrl x11vnc locales

if ! LC_ALL=C locale -a | grep -Eix 'zh_CN\.utf-?8' >/dev/null; then
  localedef -i zh_CN -f UTF-8 zh_CN.UTF-8
fi

systemctl enable NetworkManager
if ! id "$SCREEN_USER" &>/dev/null; then
  adduser --disabled-password --gecos 'Public Screen Kiosk' "$SCREEN_USER"
fi
usermod -aG video,audio,render "$SCREEN_USER"
sh "$agent_dir/install-agent.sh"

install -d -m 0755 /etc/xdg/openbox /etc/skel/.config/openbox
install -d -o "$SCREEN_USER" -g "$SCREEN_USER" -m 0700 /home/screen/.config
install -d -o "$SCREEN_USER" -g "$SCREEN_USER" -m 0755 /home/screen/.config/openbox /home/screen/.config/gtk-3.0
install -d -m 0755 /etc/X11/xorg.conf.d
install -d -m 0755 /var/lib/screen-kiosk /usr/local/share/screen-kiosk
install -m 0644 "$(dirname "$0")/iso-build/assets/unconfigured.html" /usr/local/share/screen-kiosk/unconfigured.html
if [[ ! -f /var/lib/screen-kiosk/kiosk-url ]]; then
  printf '%s\n' "$SCREEN_URL" > /var/lib/screen-kiosk/kiosk-url
fi
chown "$SCREEN_USER:$SCREEN_USER" /var/lib/screen-kiosk /var/lib/screen-kiosk/kiosk-url
ASSETS="$(dirname "$0")/iso-build/assets"
install -m 0755 "$ASSETS/screen-kiosk-session" /usr/local/bin/screen-kiosk-session
install -m 0755 "$ASSETS/screen-display-mode" /usr/local/bin/screen-display-mode
install -m 0755 "$ASSETS/screen-type" /usr/local/bin/screen-type
install -m 0755 "$ASSETS/screen-validate-url" /usr/local/bin/screen-validate-url
install -m 0755 "$ASSETS/screen-settings" /usr/local/bin/screen-settings
install -m 0755 "$ASSETS/screen-settings-gtk.py" /usr/local/bin/screen-settings-gtk.py
install -m 0755 "$ASSETS/screen-kiosk-clear-cache" /usr/local/bin/screen-kiosk-clear-cache
install -m 0755 "$ASSETS/open-network-settings" /usr/local/bin/open-network-settings
install -m 0755 "$ASSETS/configure-display-url" /usr/local/bin/configure-display-url
install -m 0755 "$ASSETS/close-config-on-browser-focus" /usr/local/bin/close-config-on-browser-focus
install -o "$SCREEN_USER" -g "$SCREEN_USER" -m 0644 "$ASSETS/gtk.css" /home/screen/.config/gtk-3.0/gtk.css
install -m 0644 "$ASSETS/openbox-rc.xml" /etc/skel/.config/openbox/rc.xml
install -o "$SCREEN_USER" -g "$SCREEN_USER" -m 0644 "$ASSETS/openbox-rc.xml" /home/screen/.config/openbox/rc.xml
install -m 0644 "$ASSETS/openbox-rc.xml" /etc/xdg/openbox/rc.xml
install -m 0644 "$ASSETS/xorg-kiosk.conf" /etc/X11/xorg.conf.d/10-kiosk.conf
printf '%s\nagent=%s\ninstall-mode=online\n' "$SCREEN_VERSION" "$AGENT_VERSION" > /var/lib/screen-kiosk/version

cat > /etc/screen-kiosk.conf <<EOF
# 修改后执行：sudo systemctl restart screen-kiosk
SCREEN_URL='$SCREEN_URL'
EOF
chmod 0644 /etc/screen-kiosk.conf

install -D -o root -g root -m 0644 "$CHROMIUM_KIOSK_POLICY" \
  /etc/chromium/policies/managed/screen-kiosk.json


cat > /etc/systemd/system/screen-kiosk.service <<EOF
[Unit]
Description=Public screen kiosk
After=network-online.target NetworkManager.service systemd-user-sessions.service
Wants=network-online.target
Conflicts=getty@tty1.service

[Service]
User=$SCREEN_USER
Group=$SCREEN_USER
PAMName=login
TTYPath=/dev/tty1
TTYReset=yes
StandardInput=tty
StandardOutput=null
StandardError=journal
Environment=HOME=/home/$SCREEN_USER
Environment=LANG=zh_CN.UTF-8
Environment=LANGUAGE=zh_CN:zh
Environment=LC_ALL=zh_CN.UTF-8
WorkingDirectory=/home/$SCREEN_USER
ExecStart=/usr/bin/startx /usr/local/bin/screen-kiosk-session -- :0 vt1 -keeptty -nolisten tcp
# pam_systemd moves the X session out of this service cgroup. Signal the
# xinit child of this exact startx process so it tears down clients and X.
ExecStop=-/usr/bin/pkill --signal TERM --parent \$MAINPID --exact xinit
TimeoutStopSec=15
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable screen-kiosk.service
systemctl set-default multi-user.target

echo '部署完成。请执行 sudo reboot；重启后将自动显示大屏。'
