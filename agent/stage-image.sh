#!/bin/sh
# Stage only distributable files. Never copy a deployed gateway's identity.
set -eu
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
binary=${CANTEEN_AGENT_BINARY:-$source_dir/dist/canteen-agent-linux-amd64}
[ -s "$binary" ] || { echo "build the Agent first: $binary" >&2; exit 1; }
terminal_binary=${SCREEN_TERMINAL_CONTROL_BINARY:-$source_dir/dist/screen-terminal-control-linux-amd64}
[ -s "$terminal_binary" ] || { echo "build terminal control first: $terminal_binary" >&2; exit 1; }
update_binary=${SCREEN_UPDATE_BINARY:-$source_dir/dist/screen-update-linux-amd64}
[ -s "$update_binary" ] || { echo "build update helper first" >&2; exit 1; }
for executable in "$binary" "$terminal_binary" "$update_binary"; do
  magic=$(od -An -tx1 -N6 "$executable" | tr -d ' \n')
  arch=$(od -An -tx1 -j18 -N2 "$executable" | tr -d ' \n')
  [ "$magic" = 7f454c460201 ] && [ "$arch" = 3e00 ] || {
    echo "image executable must be a Linux amd64 ELF binary: $executable" >&2; exit 1;
  }
done
if [ "${1:-}" = --check-binaries ]; then exit 0; fi
target=${1:?usage: stage-image.sh ROOTFS [rootfs|includes]}
stage_kind=${2:-rootfs}
case "$stage_kind" in rootfs|includes) ;; *) echo "invalid image stage mode" >&2; exit 1;; esac
target=$(CDPATH= cd -- "$target" && pwd -P)
[ "$target" != / ] || { echo 'image root must not be /' >&2; exit 1; }
if [ -d "$target/var/lib/canteen-agent" ] &&
   [ -n "$(find "$target/var/lib/canteen-agent" -mindepth 1 -print -quit)" ]; then
  echo 'refusing to package gateway identity or runtime state; use a clean image root' >&2
  exit 1
fi
if [ -s "$target/home/screen/.config/canteen-agent/server-url" ]; then
  echo 'refusing to package a configured server address' >&2; exit 1
fi
if { [ -d "$target/var/lib/screen-maintenance" ] &&
     [ -n "$(find "$target/var/lib/screen-maintenance" -mindepth 1 -print -quit)" ]; } ||
   [ -e "$target/var/lib/screen-kiosk/maintenance-access.js" ] ||
   [ -e "$target/var/lib/screen-kiosk/network-pending.json" ]; then
  echo 'refusing to package maintenance credentials or pending network state' >&2
  exit 1
fi
if [ -e "$target/etc/canteen-agent/config.json" ] &&
   ! cmp -s "$source_dir/config.default.json" "$target/etc/canteen-agent/config.json"; then
  echo 'refusing to replace non-default Agent configuration in an image' >&2; exit 1
fi
install -d -m 0755 "$target/usr/local/bin" "$target/etc/canteen-agent" \
  "$target/etc/systemd/system/multi-user.target.wants" "$target/etc/polkit-1/rules.d"
screen_ids=
if [ "$stage_kind" = rootfs ]; then
  test -f "$target/etc/passwd" || { echo "image root has no passwd file" >&2; exit 1; }
  screen_ids=$(awk -F: '$1 == "screen" { print $3 ":" $4 }' "$target/etc/passwd")
  [ -n "$screen_ids" ] || { echo 'screen user is missing from image root' >&2; exit 1; }
fi
install -d -m 0750 "$target/home/screen/.config/canteen-agent"
if [ -n "$screen_ids" ]; then chown "$screen_ids" "$target/home/screen/.config/canteen-agent"; fi
install -m 0755 "$binary" "$target/usr/local/bin/canteen-agent"
install -m 0755 "$terminal_binary" "$target/usr/local/bin/screen-terminal-control"
install -m 0644 "$source_dir/config.default.json" "$target/etc/canteen-agent/config.json"
install -m 0644 "$source_dir/canteen-agent.service" "$target/etc/systemd/system/canteen-agent.service"
install -m 0644 "$source_dir/screen-terminal-control.service" "$target/etc/systemd/system/screen-terminal-control.service"
install -m 0644 "$source_dir/49-screen-agent.rules" "$target/etc/polkit-1/rules.d/49-screen-agent.rules"
install -m 0644 "$source_dir/49-screen-network.rules" "$target/etc/polkit-1/rules.d/49-screen-network.rules"
install -m 0644 "$source_dir/49-screen-time.rules" "$target/etc/polkit-1/rules.d/49-screen-time.rules"
sed -i 's/\r$//' "$target/etc/polkit-1/rules.d/49-screen-time.rules"
install -d -m 0755 "$target/usr/local/lib"
install -m 0755 "$source_dir/screen-maintenance.py" "$target/usr/local/lib/screen-maintenance.py"
install -m 0644 "$source_dir/screen-maintenance.service" "$target/etc/systemd/system/screen-maintenance.service"
sed -i 's/\r$//' "$target/usr/local/lib/screen-maintenance.py" "$target/etc/systemd/system/screen-maintenance.service" "$target/etc/polkit-1/rules.d/49-screen-network.rules"
ln -sfn /etc/systemd/system/screen-maintenance.service "$target/etc/systemd/system/multi-user.target.wants/screen-maintenance.service"
sed -i 's/\r$//' "$target/etc/systemd/system/canteen-agent.service" "$target/etc/systemd/system/screen-terminal-control.service" "$target/etc/polkit-1/rules.d/49-screen-agent.rules"
ln -sfn /etc/systemd/system/canteen-agent.service "$target/etc/systemd/system/multi-user.target.wants/canteen-agent.service"
ln -sfn /etc/systemd/system/screen-terminal-control.service "$target/etc/systemd/system/multi-user.target.wants/screen-terminal-control.service"
cmp "$binary" "$target/usr/local/bin/canteen-agent"
cmp "$terminal_binary" "$target/usr/local/bin/screen-terminal-control"

install -d -m 0755 "$target/etc/screen-kiosk" "$target/usr/local/share/screen-kiosk"
install -m 0755 "$update_binary" "$target/usr/local/bin/screen-update"
install -m 0644 "$source_dir/update-public-key" "$target/etc/screen-kiosk/update-public-key"
install -m 0644 "$source_dir/VERSION" "$target/usr/local/share/screen-kiosk/version"
for update_asset in screen-update.service screen-update-recover.service screen-update-check.service screen-update-check.timer; do
 install -m 0644 "$source_dir/$update_asset" "$target/etc/systemd/system/$update_asset"
 sed -i 's/\r$//' "$target/etc/systemd/system/$update_asset"
done
install -m 0644 "$source_dir/49-screen-update.rules" "$target/etc/polkit-1/rules.d/49-screen-update.rules"
sed -i 's/\r$//' "$target/etc/polkit-1/rules.d/49-screen-update.rules"
ln -sfn /etc/systemd/system/screen-update-recover.service "$target/etc/systemd/system/multi-user.target.wants/screen-update-recover.service"

install -d -m 0755 "$target/etc/systemd/system/timers.target.wants"
ln -sfn /etc/systemd/system/screen-update-check.timer "$target/etc/systemd/system/timers.target.wants/screen-update-check.timer"

printf 'AGENT_IMAGE_STAGE=PASS\n'
python3 "$source_dir/stage-update-defaults.py" "$target" "$stage_kind"
