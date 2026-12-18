#!/bin/bash
# Dedicated compose deployment: run from /opt/screen110 as root.
set -euo pipefail
umask 077
cd /opt/screen110
exec 9>.backup.lock
flock -n 9
install -d -m700 /var/backups/screen110
base=/var/backups/screen110
work=$(mktemp -d "$base/.tmp.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
out="$base/screen110-$(date -u +%Y%m%dT%H%M%SZ).tar.gz"
docker compose exec -T postgres pg_dump -Fc -U postgres postgres > "$work/management.dump"
python3 - "$work" <<'PY'
import sqlite3,sys
with sqlite3.connect("file:hsdata/db.sqlite?mode=ro",uri=True,timeout=20) as source, sqlite3.connect(sys.argv[1]+"/headscale.sqlite") as copy:
    source.backup(copy)
    if copy.execute("pragma integrity_check").fetchone()!=("ok",): raise SystemExit("invalid Headscale copy")
PY
state=$(docker volume inspect screen110_ts -f '{{.Mountpoint}}')
test -s "$state/node"
mkdir "$work/state"
cp -a "$state/node" "$work/state/"
tar czf "$work/archive" compose.yaml server.env db.env env tls share-host-key* schema.sql hsdata/{config.yaml,noise_private.key,derp_server_private.key,relay,deny.hujson} share-stream.conf headscale-registration.conf.template updates -C "$work" management.dump headscale.sqlite state
gzip -t "$work/archive"
mv "$work/archive" "$out"
sha256sum "$out" > "$out.sha256"
find "$base" -maxdepth 1 -type f -name 'screen110-????????T??????Z.tar.gz*' -mtime +6 -delete
echo "$out"
