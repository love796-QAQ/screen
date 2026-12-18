#!/bin/bash
# Run as root on the dedicated screen110 host.
set -euo pipefail
umask 077
cd /opt/screen110
exec 9>.backup.lock
flock -n 9 || { echo "Backup already running" >&2; exit 1; }
base=/var/backups/screen110-full
test "$(df -Pk /var/backups | awk 'NR==2{print $4}')" -gt 1250000 || { echo "Insufficient free space" >&2;exit 1; }
install -d -m700 "$base"
work=$(mktemp -d "$base/.tmp.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
out="$base/screen110-full-$(date -u +%Y%m%dT%H%M%SZ).tar.gz"
test ! -e "$out"
mkdir "$work/payload" "$work/payload/app"
p="$work/payload"
# Only deployment files, excluding historical working copies and sockets.
for f in compose.yaml server.env db.env env tls server web updates share-host-key share-host-key.pub schema.sql share-stream.conf headscale-registration.conf.template headscale tailscale tailscaled; do
  test -e "$f" || { echo "Missing deployment file: $f" >&2; exit 1; }
  cp -a -- "$f" "$p/app/"
done
mkdir "$p/app/hsdata"
for f in config.yaml noise_private.key derp_server_private.key relay deny.hujson; do
  cp -a -- "hsdata/$f" "$p/app/hsdata/"
done
python3 - "$p/app/hsdata/db.sqlite" <<'PY'
import sqlite3,sys
with sqlite3.connect("file:hsdata/db.sqlite?mode=ro",uri=True,timeout=30) as src, sqlite3.connect(sys.argv[1]) as dst:
    src.backup(dst)
    if dst.execute("pragma integrity_check").fetchone()!=("ok",): raise SystemExit("Invalid SQLite backup")
PY
chown --reference=hsdata/db.sqlite "$p/app/hsdata/db.sqlite"
chmod --reference=hsdata/db.sqlite "$p/app/hsdata/db.sqlite"
docker compose exec -T postgres pg_dump -Fc -U postgres postgres > "$p/management.dump"
docker compose exec -T postgres pg_restore -l < "$p/management.dump" > /dev/null
# Redis only contains transient state. Never resurrect browser sessions.
: > "$p/volumes.tsv"
ids=$(docker compose ps -q)
test "$(printf '%s\n' "$ids" | wc -l)" -eq 7
: > "$p/images.tsv"
for id in $ids; do
  docker inspect -f '{{.Config.Image}} {{.Image}}' "$id" >> "$p/images.tsv"
  service=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' "$id")
  # Database and Redis are captured through their native backup formats.
  if [[ "$service" != postgres && "$service" != redis ]]; then
    docker inspect -f '{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}} {{.Destination}}{{println}}{{end}}{{end}}' "$id" |
    while read -r volume dest; do
      [[ -n "$volume" && "$service" == management-node && "$dest" == /state ]] || continue
      path=$(docker volume inspect "$volume" -f '{{.Mountpoint}}')
      key=$(printf '%s' "$volume" | sha256sum | cut -d' ' -f1)
      if [[ ! -f "$p/volume-$key.tar" ]]; then tar -C "$path" -cpf "$p/volume-$key.tar" .; fi
      printf '%s\t%s\t%s\n' "$service" "$dest" "$key" >> "$p/volumes.tsv"
    done
  fi
done
test -s "$p/volumes.tsv"
mapfile -t images < <(awk '{print $2}' "$p/images.tsv" | sort -u)
docker image save "${images[@]}" > "$p/images.tar"
(cd "$p" && find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS)
tar -C "$p" -czf "$work/full.tar.gz" .
gzip -t "$work/full.tar.gz"
mv "$work/full.tar.gz" "$out"
(cd "$base" && sha256sum "$(basename "$out")" > "$(basename "$out").sha256")
# Remove only completed full snapshots older than 14 days.
find "$base" -maxdepth 1 -type f -name 'screen110-full-????????T??????Z.tar.gz' -mtime +14 -exec sh -c 'for f do rm -f -- "$f" "$f.sha256"; done' sh {} +
echo "$out"
