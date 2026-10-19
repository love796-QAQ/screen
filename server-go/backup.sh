#!/bin/sh
# Creates a portable, timestamped backup of the deployed remote-ops stack.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
COMPOSE=${COMPOSE_FILE:-"$ROOT/docker-compose.offline.yml"}
PROJECT=${COMPOSE_PROJECT_NAME:-remote-ops}
OUT=${1:-"$ROOT/backups/remote-ops-$(date +%Y%m%d-%H%M%S)"}
mkdir -p "$OUT"
POSTGRES=$(docker compose -p "$PROJECT" -f "$COMPOSE" ps -q postgres)
REDIS=$(docker compose -p "$PROJECT" -f "$COMPOSE" ps -q redis)
[ -n "$POSTGRES" ] || { echo "postgres container is not running" >&2; exit 1; }
[ -n "$REDIS" ] || { echo "redis container is not running" >&2; exit 1; }
docker exec "$POSTGRES" pg_dump -U remote_ops -d remote_ops -Fc >"$OUT/remote_ops.dump"
docker exec "$REDIS" redis-cli SAVE >/dev/null
docker cp "$REDIS:/data/dump.rdb" "$OUT/redis.rdb"
cp "$COMPOSE" "$OUT/docker-compose.offline.yml"
if [ -f "$ROOT/schema.sql" ]; then
  # Standalone offline bundles keep the schema beside this script.
  cp "$ROOT/schema.sql" "$OUT/schema.sql"
elif [ -f "$ROOT/../server/db/schema.sql" ]; then
  # The source checkout keeps it in the legacy server directory.
  cp "$ROOT/../server/db/schema.sql" "$OUT/schema.sql"
else
  echo "schema.sql is required for a recoverable backup" >&2
  exit 1
fi
(cd "$OUT" && sha256sum * >SHA256SUMS)
printf 'backup created: %s\n' "$OUT"
