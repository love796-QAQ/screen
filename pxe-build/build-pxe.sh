#!/bin/sh
set -eu
iso=${1:?用法: build-pxe.sh V3_ISO SCREEN_URL OUT_DIR}
url=${2-}
out=${3:?用法: build-pxe.sh V3_ISO SCREEN_URL OUT_DIR}
case "$url" in ""|http://*|https://*) ;; *) echo 'SCREEN_URL 必须为空或 http(s) URL' >&2; exit 2;; esac
python3 "$(dirname "$0")/../iso-build/assets/screen-validate-url" --boot "$url" || { echo 'invalid screen URL (encode double quotes, backslashes and backticks as %22, %5C and %60)' >&2; exit 2; }
extract_iso() {
  if command -v 7z >/dev/null 2>&1; then
    7z x -y -o"$tmp" "$iso" >/dev/null
  elif command -v xorriso >/dev/null 2>&1; then
    mkdir -p "$tmp/live"
    xorriso -osirrox on -indev "$iso" -extract /live "$tmp/live" >/dev/null 2>&1
  else
    echo '需要 p7zip-full 或 xorriso（用于读取 ISO）' >&2; exit 1
  fi
}
test -s "$iso" || { echo 'ISO input is missing or empty' >&2; exit 1; }
python3 "$(dirname "$0")/../iso-build/check-output-path.py" pxe "$out" "$(dirname "$0")/.." "$iso"
requested_out=$out
tmp=$(mktemp -d -p "${TMPDIR:-/root}")
trap 'rm -rf "$tmp"' EXIT
out="$tmp/output"
mkdir -p "$out"
extract_iso
live_dir="$tmp/live"; [ -d "$live_dir" ] || live_dir="$tmp"
cp "$(find "$live_dir" -maxdepth 1 -name 'vmlinuz*' | head -n 1)" "$out/vmlinuz"
cp "$(find "$live_dir" -maxdepth 1 -name 'initrd.img*' | head -n 1)" "$out/initrd"
cp "$live_dir/filesystem.squashfs" "$out/"
# 将当前源码中的 PXE 网址兼容安装器注入 v3 文件系统，普通 v3 ISO 不受影响。
unsquashfs -d "$tmp/rootfs" "$live_dir/filesystem.squashfs" >/dev/null
python3 "$(dirname "$0")/../iso-build/verify-pxe-source.py" "$(dirname "$0")/.." "$tmp/rootfs"
install -D -m 0644 "$(dirname "$0")/../iso-build/assets/chromium-kiosk-policy.json" \
  "$tmp/rootfs/etc/chromium/policies/managed/screen-kiosk.json"
mkdir -p "$tmp/rootfs/usr/local/share/screen-kiosk"
cp "$(dirname "$0")/../iso-build/assets/unconfigured.html" "$tmp/rootfs/usr/local/share/screen-kiosk/"
cp "$(dirname "$0")/../iso-build/assets/kiosk-install" "$tmp/rootfs/usr/local/bin/kiosk-install"
cp "$(dirname "$0")/../iso-build/assets/auto-install" "$tmp/rootfs/usr/local/bin/auto-install"
cp "$(dirname "$0")/../iso-build/assets/screen-validate-url" "$tmp/rootfs/usr/local/bin/screen-validate-url"
cp "$(dirname "$0")/../iso-build/assets/screen-kiosk-session" "$tmp/rootfs/usr/local/bin/screen-kiosk-session"
cp "$(dirname "$0")/../iso-build/assets/screen-display-mode" "$tmp/rootfs/usr/local/bin/screen-display-mode"
cp "$(dirname "$0")/../iso-build/assets/screen-settings" "$tmp/rootfs/usr/local/bin/screen-settings"
cp "$(dirname "$0")/../iso-build/assets/screen-settings-gtk.py" "$tmp/rootfs/usr/local/bin/screen-settings-gtk.py"
cp "$(dirname "$0")/../iso-build/assets/screen-kiosk-clear-cache" "$tmp/rootfs/usr/local/bin/screen-kiosk-clear-cache"
cp "$(dirname "$0")/../iso-build/assets/screen-kiosk.service" "$tmp/rootfs/etc/systemd/system/screen-kiosk.service"
cp "$(dirname "$0")/../iso-build/assets/screen-installer-live.service" "$tmp/rootfs/etc/systemd/system/screen-installer-live.service"
cp "$(dirname "$0")/../iso-build/assets/screen-kiosk-session" "$tmp/rootfs/usr/local/bin/screen-kiosk-session"
cp "$(dirname "$0")/../iso-build/assets/openbox-rc.xml" "$tmp/rootfs/etc/skel/.config/openbox/rc.xml"
cp "$(dirname "$0")/../iso-build/assets/close-config-on-browser-focus" "$tmp/rootfs/usr/local/bin/close-config-on-browser-focus"
cp "$(dirname "$0")/../iso-build/assets/open-network-settings" "$tmp/rootfs/usr/local/bin/open-network-settings"
cp "$(dirname "$0")/../iso-build/assets/configure-display-url" "$tmp/rootfs/usr/local/bin/configure-display-url"
cp "$(dirname "$0")/../iso-build/assets/screen-type" "$tmp/rootfs/usr/local/bin/screen-type"
chmod 755 "$tmp/rootfs/usr/local/bin/close-config-on-browser-focus" "$tmp/rootfs/usr/local/bin/open-network-settings" "$tmp/rootfs/usr/local/bin/configure-display-url" "$tmp/rootfs/usr/local/bin/screen-type"
chmod 755 "$tmp/rootfs/usr/local/bin/screen-settings" "$tmp/rootfs/usr/local/bin/screen-settings-gtk.py" "$tmp/rootfs/usr/local/bin/screen-kiosk-clear-cache"
mkdir -p "$tmp/rootfs/etc/skel/.config/gtk-3.0"
cp "$(dirname "$0")/../iso-build/assets/gtk.css" "$tmp/rootfs/etc/skel/.config/gtk-3.0/gtk.css"
cp "$(dirname "$0")/../iso-build/assets/gtk.css" "$tmp/rootfs/home/screen/.config/gtk-3.0/gtk.css" 2>/dev/null || true
chmod 755 "$tmp/rootfs/usr/local/bin/kiosk-install"
sh "$(dirname "$0")/../agent/stage-image.sh" "$tmp/rootfs"
python3 "$(dirname "$0")/../iso-build/verify-runtime.py" "$tmp/rootfs" --normalize
# Injecting new source into an old ISO cannot supply missing Debian packages.
for tool in usr/bin/import usr/sbin/dnsmasq usr/sbin/nft usr/bin/qrencode; do
  if [ ! -e "$tmp/rootfs/$tool" ] && [ ! -L "$tmp/rootfs/$tool" ]; then
    echo "ISO 缺少手机配置依赖 $tool；请先使用当前源码重新构建最终 ISO。" >&2
    exit 1
  fi
done
screen_version=$(head -n 1 "$(dirname "$0")/../screen-version.txt" | tr -d '\r')
agent_version=$("$tmp/rootfs/usr/local/bin/canteen-agent" --version)
test "$(sed -n 's/^agent=//p' "$tmp/rootfs/etc/screen-kiosk-version")" = "$agent_version" || {
  echo 'ISO Agent version metadata does not match its binary; rebuild final ISO' >&2; exit 1;
}
printf '%s\n' "$screen_version" | grep -Eq '^v?[0-9]+(\.[0-9]+){2}$' || { echo 'screen-version.txt is invalid' >&2; exit 1; }
printf '%s\n' "$agent_version" | grep -Eq '^[0-9]+(\.[0-9]+){2}$' || { echo 'Agent binary returned an invalid semantic version' >&2; exit 1; }
printf '%s\nagent=%s\ninstall-mode=offline-or-pxe\n' "$screen_version" "$agent_version" > "$tmp/rootfs/etc/screen-kiosk-version"
cp "$tmp/rootfs/etc/screen-kiosk-version" "$out/screen-kiosk-version.txt"
rm -f "$out/filesystem.squashfs"
mksquashfs "$tmp/rootfs" "$out/filesystem.squashfs" -comp xz -noappend -processors "${SQUASHFS_PROCESSORS:-4}" >/dev/null
printf '%s\n' "$url" > "$out/screen-kiosk-url.txt"
# Keep the query string and literal dollar signs in a single GRUB argument.
grub_url=$(printf '%s' "$url" | sed 's/[\\"$]/\\&/g')
cat > "$out/grub.cfg" <<EOF
set timeout=0
set timeout_style=hidden
set default=0
menuentry 'Screen Kiosk $screen_version network installer' {
    net_bootp
    insmod http
    linux (http,\${net_default_server})/vmlinuz boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 vt.global_cursor_default=0 fetch=http://\${net_default_server}/filesystem.squashfs "kiosk.url=$grub_url"
    initrd (http,\${net_default_server})/initrd
}
EOF
if command -v grub-script-check >/dev/null 2>&1; then
  grub-script-check "$out/grub.cfg"
fi
cat > "$out/boot.ipxe" <<EOF
#!ipxe
dhcp
set base http://\${next-server}
kernel \${base}/vmlinuz boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 vt.global_cursor_default=0 fetch=\${base}/filesystem.squashfs kiosk.url=$url
initrd \${base}/initrd
boot
EOF
(
  cd "$out"
  sha256sum filesystem.squashfs vmlinuz initrd screen-kiosk-url.txt boot.ipxe grub.cfg screen-kiosk-version.txt > SHA256SUMS
)
python3 "$(dirname "$0")/../iso-build/check-output-path.py" pxe "$requested_out" \
  "$(dirname "$0")/.." "$iso" --publish "$out"
echo "PXE 文件已生成：$requested_out"
