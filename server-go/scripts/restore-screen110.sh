#!/bin/bash
# Fresh dedicated Linux host only. Leaves containers stopped on failure.
set -euo pipefail
umask 077
[[ $EUID -eq 0 && $# -eq 1 ]] || { echo "Usage: sudo bash restore-screen110.sh ARCHIVE" >&2; exit 1; }
archive=$(realpath "$1")
script=$(cd "$(dirname "$0")" && pwd)
[[ ! -e /opt/screen110 ]] || { echo "Destination exists" >&2; exit 1; }
[[ -z $(docker ps -aq --filter label=com.docker.compose.project=screen110) ]] || { echo "Project exists" >&2; exit 1; }
for v in screen110_data screen110_ts; do
  if docker volume inspect "$v" >/dev/null 2>&1; then echo "Volume exists: $v" >&2; exit 1; fi
done
stage=$(mktemp -d /opt/.screen110-restore.XXXXXXXX)
python3 "$script/verify-screen110-snapshot.py" "$archive" --extract "$stage/payload"
p="$stage/payload"
test -f "$p/app/compose.yaml"
# Refuse any named volume already present, including names from Compose overrides.
(cd "$p/app" && docker compose -p screen110 config --format json) | python3 -c '
import json, subprocess, sys
cfg=json.load(sys.stdin)
for v in cfg.get("volumes", {}).values():
    if v.get("external"):
        raise SystemExit("External volume is not supported")
    name=v.get("name")
    if name and subprocess.run(["docker","volume","inspect",name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0:
        raise SystemExit("Destination volume exists: " + name)
'
# Validate nested volume archives before extraction.
python3 - "$p" <<'PY'
import pathlib,sys,tarfile
for f in pathlib.Path(sys.argv[1]).glob("volume-*.tar"):
    with tarfile.open(f) as t:
        for m in t:
            p=pathlib.PurePosixPath(m.name)
            if p.is_absolute() or ".." in p.parts or not (m.isfile() or m.isdir()):
                raise SystemExit("Unsafe volume member")
PY
docker image load -i "$p/images.tar" >/dev/null
while read -r ref id; do docker tag "$id" "$ref"; done < "$p/images.tsv"
mv "$p/app" /opt/screen110
cd /opt/screen110
dc() { docker compose -p screen110 "$@"; }
dc config -q
dc create --no-build --pull never
while IFS=$'\t' read -r service dest key; do
  [[ "$key" =~ ^[0-9a-f]{64}$ ]] || exit 1
  id=$(dc ps -aq "$service")
  vol=$(docker inspect -f "{{range .Mounts}}{{if eq .Destination \"$dest\"}}{{.Name}}{{end}}{{end}}" "$id")
  test -n "$vol"
  path=$(docker volume inspect "$vol" -f '{{.Mountpoint}}')
  tar -xpf "$p/volume-$key.tar" -C "$path" --numeric-owner
done < "$p/volumes.tsv"
dc up -d --no-build --pull never postgres
for i in $(seq 1 60); do
  if dc exec -T postgres pg_isready -U postgres >/dev/null 2>&1; then break; fi
  sleep 2
done
dc exec -T postgres pg_restore --exit-on-error --clean --if-exists --no-owner -U postgres -d postgres < "$p/management.dump"
dc up -d --no-build --pull never
dc ps
echo "Restore started. Verify service health and application access before removing $stage"
