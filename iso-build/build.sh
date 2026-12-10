#!/bin/sh
set -eu

root_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$root_dir"
for tool in lb python3; do command -v "$tool" >/dev/null; done
sh "$root_dir/../agent/stage-image.sh" --check-binaries
agent_binary=${CANTEEN_AGENT_BINARY:-$root_dir/../agent/dist/canteen-agent-linux-amd64}
test -s "$agent_binary" || {
  echo 'Build the Agent first: sh ../agent/build.sh' >&2
  exit 1
}
screen_version=$(head -n 1 "$root_dir/../screen-version.txt" | tr -d '\r')
printf '%s\n' "$screen_version" | grep -Eq '^v?[0-9]+(\.[0-9]+){2}$' || {
  echo 'screen-version.txt must contain a semantic version on its first line' >&2
  exit 1
}
agent_version=$("$agent_binary" --version)
printf '%s\n' "$agent_version" | grep -Eq '^[0-9]+(\.[0-9]+){2}$' || {
  echo 'Agent binary returned an invalid semantic version' >&2
  exit 1
}

# Keep live-build's package cache between builds.  The generated config,
# chroot and binary trees are still rebuilt from scratch, while cached Debian
# packages avoid repeating the slow downloads on the dedicated build host.
rm -rf config auto clean binary chroot .build
# firmware-linux is explicitly included in kiosk.list.chroot. Avoid b43
# installer packages, which download firmware at build time and are not offline-capable.
debian_mirror=${SCREEN_DEBIAN_MIRROR:-https://mirrors.tuna.tsinghua.edu.cn/debian/}
debian_security_mirror=${SCREEN_DEBIAN_SECURITY_MIRROR:-https://mirrors.tuna.tsinghua.edu.cn/debian-security/}
lb config \
  --architectures amd64 \
  --distribution trixie \
  --archive-areas 'main contrib non-free non-free-firmware' \
  --mirror-bootstrap "$debian_mirror" \
  --mirror-chroot "$debian_mirror" \
  --mirror-chroot-security "$debian_security_mirror" \
  --mirror-binary "$debian_mirror" \
  --mirror-binary-security "$debian_security_mirror" \
  --binary-images iso-hybrid \
  --bootloader grub-efi \
  --uefi-secure-boot enable \
  --apt-recommends false \
  --firmware-chroot false \
  --firmware-binary true \
  --iso-application 'Screen Kiosk Offline Installer' \
  --iso-publisher 'Screen Kiosk' \
  --iso-volume 'SCREEN_KIOSK' \
  --bootappend-live 'boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 locales=zh_CN.UTF-8'

mkdir -p config/package-lists config/includes.chroot/usr/local/bin \
  config/includes.chroot/etc/systemd/system \
  config/includes.chroot/etc \
  config/includes.chroot/etc/systemd/system/graphical.target.wants \
  config/includes.chroot/etc/NetworkManager/system-connections \
  config/includes.chroot/etc/skel/.config/openbox \
  config/includes.chroot/etc/skel/.config/gtk-3.0

cp assets/kiosk.list.chroot config/package-lists/kiosk.list.chroot
mkdir -p config/includes.chroot/usr/local/share/screen-kiosk
cp assets/unconfigured.html config/includes.chroot/usr/local/share/screen-kiosk/
install -D -m 0644 assets/chromium-kiosk-policy.json \
  config/includes.chroot/etc/chromium/policies/managed/screen-kiosk.json
cp assets/screen-kiosk-session config/includes.chroot/usr/local/bin/
cp assets/screen-display-mode config/includes.chroot/usr/local/bin/
cp assets/screen-type config/includes.chroot/usr/local/bin/
cp assets/close-config-on-browser-focus config/includes.chroot/usr/local/bin/
cp assets/kiosk-install config/includes.chroot/usr/local/bin/
cp assets/auto-install config/includes.chroot/usr/local/bin/
cp assets/screen-validate-url config/includes.chroot/usr/local/bin/
cp assets/configure-display-url config/includes.chroot/usr/local/bin/
cp assets/open-network-settings config/includes.chroot/usr/local/bin/
cp assets/screen-settings config/includes.chroot/usr/local/bin/
cp assets/screen-settings-gtk.py config/includes.chroot/usr/local/bin/
cp assets/screen-kiosk-clear-cache config/includes.chroot/usr/local/bin/
chmod 0755 config/includes.chroot/usr/local/bin/screen-kiosk-clear-cache
cp assets/screen-installer-live.service config/includes.chroot/etc/systemd/system/
cp assets/screen-kiosk.service config/includes.chroot/etc/systemd/system/
printf '%s\nagent=%s\ninstall-mode=offline-or-pxe\n' "$screen_version" "$agent_version" > config/includes.chroot/etc/screen-kiosk-version
cp assets/openbox-rc.xml config/includes.chroot/etc/skel/.config/openbox/rc.xml
cp assets/gtk.css config/includes.chroot/etc/skel/.config/gtk-3.0/gtk.css
install -D -m 0644 assets/xorg-kiosk.conf config/includes.chroot/etc/X11/xorg.conf.d/10-kiosk.conf

mkdir -p config/hooks/live
cp assets/0100-kiosk-config.hook.chroot config/hooks/live/
chmod +x config/hooks/live/0100-kiosk-config.hook.chroot

# 素材可能来自 Windows（CRLF 行尾）：shebang 带 \r 会导致脚本无法执行，统一转为 LF
sed -i 's/\r$//' config/includes.chroot/usr/local/bin/* \
  config/includes.chroot/etc/systemd/system/*.service \
  config/includes.chroot/etc/skel/.config/openbox/rc.xml \
  config/hooks/live/* config/package-lists/*

# Copy the ELF after text-only CRLF normalization above.
sh "$root_dir/../agent/stage-image.sh" "$root_dir/config/includes.chroot" includes

lb build
