#!/bin/sh
set -eu
root_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BUILD=${BUILD:-$root_dir}
STAGE=${STAGE:-$BUILD/.manual-stage}
# live-build 完成后可直接复用 chroot，避免再解压一份约数 GB 的根文件系统。
ROOTFS=${ROOTFS:-$BUILD/chroot}
OUT=${OUT:-$BUILD/screen-kiosk-offline-installer-amd64.iso}
for tool in unsquashfs mksquashfs xorriso mkfs.vfat mmd mcopy python3 truncate; do command -v "$tool" >/dev/null; done
isohdpfx=/usr/lib/ISOLINUX/isohdpfx.bin
test -s "$isohdpfx" || { echo "缺少 $isohdpfx：请先 apt-get install isolinux syslinux-common" >&2; exit 1; }
case "$OUT" in *.iso) ;; *) echo 'OUT must end in .iso' >&2; exit 1;; esac
test ! -L "$OUT" && test ! -L "$OUT.sha256" || { echo 'ISO outputs must not be symlinks' >&2; exit 1; }
for output_file in "$OUT" "$OUT.sha256"; do
  test ! -e "$output_file" || test -f "$output_file" || { echo 'ISO outputs must be regular files' >&2; exit 1; }
done
test -s "$BUILD/binary/live/filesystem.squashfs"
test -f "$BUILD/screen-kiosk-url.txt"
python3 "$root_dir/assets/screen-validate-url" --boot "$(cat "$BUILD/screen-kiosk-url.txt")" || { echo 'invalid screen URL (encode double quotes, backslashes and backticks as %22, %5C and %60)' >&2; exit 1; }
python3 "$root_dir/check-output-path.py" iso "$STAGE" "$root_dir/.." "$ROOTFS" "$OUT" "$BUILD/binary"
rm -rf "$STAGE"
mkdir -p "$STAGE/live" "$STAGE/boot/grub" "$STAGE/EFI/BOOT"
if [ ! -d "$ROOTFS/etc" ]; then
  unsquashfs -quiet -d "$ROOTFS" "$BUILD/binary/live/filesystem.squashfs"
fi
# Refresh every staged kiosk file (scripts, services, session helpers, agent
# binaries and /etc defaults), not only the installer and Openbox config, so a
# reused ROOTFS cannot mix old kiosk scripts with a new installer.
test -d "$BUILD/config/includes.chroot" || { echo "缺少 $BUILD/config/includes.chroot，请先执行 iso-build/build.sh" >&2; exit 1; }
cp -a "$BUILD/config/includes.chroot/." "$ROOTFS/"
install -d -m 0755 "$ROOTFS/home/screen/.config/openbox"
install -m 0644 "$ROOTFS/etc/skel/.config/openbox/rc.xml" "$ROOTFS/home/screen/.config/openbox/rc.xml"
owner=$(awk -F: '$1 == "screen" { print $3 ":" $4 }' "$ROOTFS/etc/passwd")
test -n "$owner"
chown -R "$owner" "$ROOTFS/home/screen" "$ROOTFS/var/lib/screen-kiosk"
rm -f "$ROOTFS/etc/systemd/system/multi-user.target.wants/avahi-daemon.service"
rm -f "$ROOTFS/etc/systemd/system/multi-user.target.wants/avahi-daemon.socket"
rm -f "$ROOTFS/etc/systemd/system/multi-user.target.wants/ModemManager.service"
rm -f "$ROOTFS/etc/systemd/system/multi-user.target.wants/wpa_supplicant.service"
rm -f "$ROOTFS/etc/systemd/system/multi-user.target.wants/apt-daily.service"
rm -f "$ROOTFS/etc/systemd/system/timers.target.wants/apt-daily.timer"
rm -f "$ROOTFS/etc/systemd/system/timers.target.wants/apt-daily-upgrade.timer"
sed -i 's/After=NetworkManager.service graphical.target/After=NetworkManager.service/' "$ROOTFS/etc/systemd/system/screen-installer-live.service"
# Reinforce clock and host defaults when packaging an already-built rootfs.
# The time-sync package itself must have been included by live-build; fail with
# a direct message if this is an old rootfs missing that package.
timesync_unit=
for candidate in "$ROOTFS/usr/lib/systemd/system/systemd-timesyncd.service" \
                "$ROOTFS/lib/systemd/system/systemd-timesyncd.service"; do
  if [ -f "$candidate" ]; then timesync_unit=$candidate; break; fi
done
test -n "$timesync_unit" || {
  echo 'rootfs is missing systemd-timesyncd; rebuild from the current kiosk package list' >&2
  exit 1
}
ln -snf /lib/systemd/system/systemd-timesyncd.service \
  "$ROOTFS/etc/systemd/system/sysinit.target.wants/systemd-timesyncd.service"
ln -snf /usr/share/zoneinfo/Asia/Shanghai "$ROOTFS/etc/localtime"
printf '%s\n' Asia/Shanghai > "$ROOTFS/etc/timezone"
printf '0.0 0 0\n0\nUTC\n' > "$ROOTFS/etc/adjtime"
install -d -m 0755 "$ROOTFS/etc/systemd"
cat > "$ROOTFS/etc/systemd/timesyncd.conf" <<'EOF'
[Time]
NTP=ntp.aliyun.com
EOF
target_hostname=$(tr -d '\r\n' < "$ROOTFS/etc/hostname" 2>/dev/null || true)
case "$target_hostname" in ''|*[!A-Za-z0-9.-]*) target_hostname=localhost.localdomain ;; esac
printf '%s\n' "$target_hostname" > "$ROOTFS/etc/hostname"
hosts_tmp="$ROOTFS/etc/hosts.screen-kiosk-tmp"
if [ -f "$ROOTFS/etc/hosts" ]; then
  awk '$1 == "127.0.0.1" {
         for (i = 2; i <= NF; i++) {
           if ($i == "#") break
           if ($i != "localhost") aliases = aliases " " $i
         }
         next
       }
       $1 != "127.0.1.1" { print }
       END { print "127.0.0.1 localhost" aliases }' "$ROOTFS/etc/hosts" > "$hosts_tmp"
else
  printf '127.0.0.1 localhost\n' > "$hosts_tmp"
fi
if ! grep -Eq '^[[:space:]]*::1[[:space:]]' "$hosts_tmp"; then
  printf '::1 localhost ip6-localhost ip6-loopback\n' >> "$hosts_tmp"
fi
{
  printf '127.0.1.1 %s localhost.localdomain localhost\n' "$target_hostname"
  cat "$hosts_tmp"
} > "$ROOTFS/etc/hosts"
rm -f "$hosts_tmp"
sh "$root_dir/../agent/stage-image.sh" "$ROOTFS"
python3 "$root_dir/verify-runtime.py" "$ROOTFS" --normalize
# Select one version; never independently pick unrelated kernel/initrd files.
kernel=$(find "$ROOTFS/boot" -maxdepth 1 -type f -name 'vmlinuz-*' | sort -V | tail -n 1)
test -n "$kernel"
kernel_version=${kernel##*/vmlinuz-}
initrd="$ROOTFS/boot/initrd.img-$kernel_version"
test -s "$initrd" || { echo "missing matching initrd: $initrd" >&2; exit 1; }
test -d "$ROOTFS/usr/lib/modules/$kernel_version" || { echo 'matching kernel modules are missing' >&2; exit 1; }
mksquashfs "$ROOTFS" "$STAGE/live/filesystem.squashfs" -noappend -comp zstd -Xcompression-level 1 -processors 4 >/dev/null
cp "$kernel" "$STAGE/live/vmlinuz"
cp "$initrd" "$STAGE/live/initrd.img"
cp "$BUILD/screen-kiosk-url.txt" "$STAGE/screen-kiosk-url.txt"
cp "$BUILD/config/includes.chroot/etc/screen-kiosk-version" "$STAGE/screen-kiosk-version.txt"
cat > "$STAGE/boot/grub/grub.cfg" <<'EOF'
set default=0
set timeout_style=hidden
set timeout=0
menuentry '启动大屏离线安装器' {
    linux /live/vmlinuz boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 locales=zh_CN.UTF-8
    initrd /live/initrd.img
}
menuentry '强制重装（覆盖硬盘已有系统）' {
    linux /live/vmlinuz boot=live components quiet loglevel=0 systemd.show_status=0 rd.systemd.show_status=0 udev.log_priority=3 locales=zh_CN.UTF-8 kiosk.force=1
    initrd /live/initrd.img
}
EOF
# --- EFI boot volume (Secure Boot capable) ---
# shim (BOOTX64.EFI) + Debian 签名 grub：优先取 live-build 的 binary 树（trixie 为 EFI/boot/），否则用系统包
efi_bootx64=
efi_grubx64=
if [ -s "$BUILD/binary/EFI/boot/bootx64.efi" ] && [ -s "$BUILD/binary/EFI/boot/grubx64.efi" ]; then
  efi_bootx64="$BUILD/binary/EFI/boot/bootx64.efi"
  efi_grubx64="$BUILD/binary/EFI/boot/grubx64.efi"
elif [ -s "$BUILD/binary/EFI/BOOT/BOOTX64.EFI" ] && [ -s "$BUILD/binary/EFI/BOOT/grubx64.efi" ]; then
  efi_bootx64="$BUILD/binary/EFI/BOOT/BOOTX64.EFI"
  efi_grubx64="$BUILD/binary/EFI/BOOT/grubx64.efi"
else
  test -s /usr/lib/shim/shimx64.efi.signed || { echo '缺少 shim：请先 apt-get install shim-signed' >&2; exit 1; }
  efi_bootx64=/usr/lib/shim/shimx64.efi.signed
  for g in /usr/lib/grub/x86_64-efi-signed/grubx64.efi.signed /usr/lib/grub/efi-signed/grubx64.efi; do
    if [ -s "$g" ]; then efi_grubx64="$g"; break; fi
  done
  test -n "$efi_grubx64" || { echo '缺少签名 grub：请先 apt-get install grub-efi-amd64-signed' >&2; exit 1; }
fi
install -m 0644 "$efi_bootx64" "$STAGE/EFI/BOOT/BOOTX64.EFI"
install -m 0644 "$efi_grubx64" "$STAGE/EFI/BOOT/grubx64.efi"
# 跳转配置：签名 grub 无内嵌配置，按前缀找卷内 grub.cfg（本 grub 前缀为 /boot/grub，
# 某些环境也走 fw_path=/EFI/BOOT），两处都放一份。搜索 /live/vmlinuz 定位 ISO 文件系统
# （引导卷内没有此文件，不会匹配到自己造成死循环），再加载树上的主配置。
cat > "$STAGE/EFI/BOOT/grub.cfg" <<'EOF'
search --set=root --file /live/vmlinuz
configfile ($root)/boot/grub/grub.cfg
EOF
# 映像须小于 32MiB-512（El Torito 扇区数上限 65535×512B），否则 xorriso 会把扇区数写成 0。
# 必须用 mkfs.fat 创建 FAT16：mformat -F 在 16MB 下会造出簇数不足 65525 的非法 FAT32，
# UEFI 的 FatDxe 拒载（netinst 的 EFI 映像就是 mkfs.fat 创建的 FAT12）。
truncate -s 16M "$STAGE/EFI/BOOT/efiboot.img"
mkfs.vfat -F 16 "$STAGE/EFI/BOOT/efiboot.img" >/dev/null
mmd -i "$STAGE/EFI/BOOT/efiboot.img" ::EFI ::EFI/BOOT ::BOOT ::BOOT/GRUB
mcopy -i "$STAGE/EFI/BOOT/efiboot.img" "$STAGE/EFI/BOOT/BOOTX64.EFI" ::EFI/BOOT/BOOTX64.EFI
mcopy -i "$STAGE/EFI/BOOT/efiboot.img" "$STAGE/EFI/BOOT/grubx64.efi" ::EFI/BOOT/grubx64.efi
mcopy -i "$STAGE/EFI/BOOT/efiboot.img" "$STAGE/EFI/BOOT/grub.cfg" ::EFI/BOOT/grub.cfg
mcopy -i "$STAGE/EFI/BOOT/efiboot.img" "$STAGE/EFI/BOOT/grub.cfg" ::BOOT/GRUB/grub.cfg
mcopy -i "$STAGE/EFI/BOOT/efiboot.img" "$STAGE/EFI/BOOT/grub.cfg" ::grub.cfg
FINAL_OUT=$OUT
mkdir -p "$(dirname -- "$FINAL_OUT")"
iso_tmp=$(mktemp -d "$(dirname -- "$FINAL_OUT")/.screen-iso-build.XXXXXX")
trap 'rm -rf "$iso_tmp"' EXIT
OUT="$iso_tmp/image.iso"
# -isohybrid-gpt-basdat 会生成 MBR 0xEF 分区（EFI 固件从 U 盘引导实际使用的分区）
# 并附带 GPT（basic-data 类型，不影响引导）。
# 注意：不要改动 El Torito 目录——xorriso 原生 "01 ef" 目录 OVMF 可识别，
# 改成 "55 aa" 反而会被拒（2026-08-14 实测踩坑）。
xorriso -as mkisofs -r -V SCREEN_KIOSK -o "$OUT" \
  -isohybrid-mbr "$isohdpfx" \
  -eltorito-alt-boot -e EFI/BOOT/efiboot.img -no-emul-boot \
  -isohybrid-gpt-basdat "$STAGE" >/dev/null
(
  cd "$(dirname -- "$OUT")"
  sha256sum "$(basename -- "$OUT")" > "$(basename -- "$OUT").sha256"
)
sh "$root_dir/verify-iso.sh" "$OUT"
python3 "$root_dir/publish-iso.py" "$OUT" "$FINAL_OUT"
ls -lh "$FINAL_OUT" "$FINAL_OUT.sha256"
