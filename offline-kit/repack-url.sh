#!/bin/sh
# Run inside Debian/Ubuntu WSL after extracting screen-kiosk-offline-kit.tar.
set -eu

url=${1:?Usage: ./repack-url.sh <http(s)://display-url> [output.iso]}
out=${2:-screen-kiosk-offline-installer-amd64.iso}
case "$url" in http://*|https://*) ;; *) echo 'URL must start with http:// or https://' >&2; exit 2;; esac

stage=screen-iso-manual
test -d "$stage/live"
printf '%s\n' "$url" > "$stage/screen-kiosk-url.txt"
isohdpfx=/usr/lib/ISOLINUX/isohdpfx.bin
test -s "$isohdpfx" || { echo "缺少 $isohdpfx：请先 apt-get install -y syslinux-common" >&2; exit 1; }
rm -f "$out" "$out.sha256"
# -isohybrid-gpt-basdat 生成 MBR 0xEF 分区，EFI 固件从 U 盘引导实际使用它
xorriso -as mkisofs -r -V SCREEN_KIOSK -o "$out" \
  -isohybrid-mbr "$isohdpfx" \
  -eltorito-alt-boot -e EFI/BOOT/efiboot.img -no-emul-boot \
  -isohybrid-gpt-basdat "$stage"
sha256sum "$out" > "$out.sha256"
