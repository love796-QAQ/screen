#!/bin/sh
# Run inside Debian/Ubuntu WSL after extracting screen-kiosk-offline-kit.tar.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
url=${1:?Usage: ./repack-url.sh <http(s)://display-url> [output.iso]}
out=${2:-screen-kiosk-offline-installer-amd64.iso}
case "$url" in http://?*|https://?*) ;; *) echo 'URL must start with http:// or https://' >&2; exit 2;; esac
# Match screen-validate-url --boot without requiring Python in the offline kit.
case "$url" in *'"'*|*'\'*|*'`'*) echo 'Encode double quotes, backslashes and backticks as %22, %5C and %60' >&2; exit 2;; esac
case "$url" in *[[:space:]]*|*[[:cntrl:]]*) echo 'URL must not contain whitespace or control characters' >&2; exit 2;; esac
authority=${url#*://}
case "$authority" in ''|/*|'?'*|'#'*) echo 'URL must contain a host' >&2; exit 2;; esac
case "$out" in *.iso) ;; *) echo 'output must end in .iso' >&2; exit 2;; esac
test ! -L "$out" && test ! -L "$out.sha256" || { echo 'output files must not be symlinks' >&2; exit 2; }
for existing in "$out" "$out.sha256"; do
  if [ -e "$existing" ] && [ ! -f "$existing" ]; then
    echo 'output must be a regular file' >&2
    exit 2
  fi
done

stage="$script_dir/screen-iso-manual"
test -d "$stage/live" || { echo "缺少 $stage/live，请先在离线包目录解压 screen-kiosk-offline-kit.tar" >&2; exit 1; }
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
