#!/bin/sh
# 发布前的硬性校验：只接受 manual-package.sh 生成的完整 U 盘 ISO。
set -eu

root_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ISO=${1:-$root_dir/screen-kiosk-offline-installer-amd64.iso}
SHA_FILE=${ISO}.sha256

fail() {
  echo "ISO_RELEASE_CHECK=FAIL: $*" >&2
  exit 1
}

command -v xorriso >/dev/null || fail '缺少 xorriso'
command -v sha256sum >/dev/null || fail '缺少 sha256sum'
command -v unsquashfs >/dev/null || fail '缺少 unsquashfs'
command -v python3 >/dev/null || fail '缺少 python3'
test -s "$ISO" || fail "找不到最终 ISO：$ISO"
test -s "$SHA_FILE" || fail "找不到 SHA-256 文件：$SHA_FILE"

# 先确保发布文件没有在复制或下载过程中损坏。校验文件使用相对文件名，
# 因此与 ISO 一起复制到任何目录后仍可直接复验。
(
  cd "$(dirname -- "$ISO")"
  sha256sum -c "$(basename -- "$SHA_FILE")" >/dev/null
) || fail 'SHA-256 不匹配'

# 这三项在一次错误的 v4 封装中曾缺失；任一缺失均禁止发布。
for path in \
  /boot/grub/grub.cfg \
  /EFI/BOOT/grub.cfg \
  /EFI/BOOT/BOOTX64.EFI \
  /EFI/BOOT/grubx64.efi \
  /EFI/BOOT/efiboot.img \
  /live/vmlinuz \
  /live/initrd.img \
  /live/filesystem.squashfs \
  /screen-kiosk-url.txt \
  /screen-kiosk-version.txt
do
  xorriso -indev "$ISO" -find "$path" -type f -exec lsdl 2>/dev/null | grep -q "'$path'" \
    || fail "ISO 内缺少或无法读取：$path"
done

boot_report=$(xorriso -indev "$ISO" -report_el_torito plain 2>&1) || fail '无法读取 El Torito 引导目录'
printf '%s\n' "$boot_report" | grep -q 'El Torito boot img :.*UEFI' \
  || fail '没有 UEFI El Torito 启动项'
printf '%s\n' "$boot_report" | grep -q 'El Torito img path :.* /EFI/BOOT/efiboot.img' \
  || fail 'UEFI 启动映像路径错误'

system_report=$(xorriso -indev "$ISO" -report_system_area plain 2>&1) || fail '无法读取磁盘引导区'
printf '%s\n' "$system_report" | grep -q 'System area summary: MBR cyl-align-on GPT' \
  || fail '缺少 ISO hybrid 的 MBR/GPT 启动结构'

# Verify the compressed artifact itself, not only the pre-compression build tree.
runtime_tmp=$(mktemp -d -p "${TMPDIR:-/var/tmp}" screen-iso-verify.XXXXXX)
trap 'rm -rf "$runtime_tmp"' EXIT
xorriso -osirrox on -indev "$ISO" -extract /live/filesystem.squashfs "$runtime_tmp/root.squashfs" >/dev/null 2>&1 \
  || fail '无法提取最终文件系统'
unsquashfs -no-progress -d "$runtime_tmp/root" "$runtime_tmp/root.squashfs" \
  'usr/local' 'etc/systemd' 'etc/polkit-1/rules.d' 'etc/screen-kiosk' \
  'etc/hosts' 'etc/hostname' 'etc/localtime' 'etc/timezone' 'etc/adjtime' \
  'var/lib/dpkg/status' 'usr/share/zoneinfo/Asia/Shanghai' \
  'usr/bin/sh' 'usr/bin/dash' 'usr/bin/bash' 'usr/bin/env' 'usr/bin/python3*' >/dev/null \
  || fail '无法读取最终文件系统中的运行时文件'
python3 "$root_dir/verify-runtime.py" "$runtime_tmp/root" || fail '最终文件系统脚本校验失败'

echo "ISO_RELEASE_CHECK=PASS"
echo "ISO=$ISO"
sha256sum "$ISO"
