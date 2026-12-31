#!/bin/sh
# Creates a portable, timestamped backup of the deployed remote-ops stack.
set -eu
umask 077

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
COMPOSE=${COMPOSE_FILE:-"$ROOT/docker-compose.offline.yml"}
PROJECT=${COMPOSE_PROJECT_NAME:-remote-ops}
OUT=${1:-"$ROOT/backups/remote-ops-$(date +%Y%m%d-%H%M%S)"}
if [ -e "$OUT" ]; then
  echo "backup output already exists: $OUT" >&2
  exit 1
fi
# Build in a private staging directory first; a failed dump must not leave a
# half-written directory that looks like a valid backup.
mkdir -p "$(dirname "$OUT")"
STAGE="${OUT}.partial-$$"
cleanup() {
  rm -rf "$STAGE"
}
trap cleanup EXIT
mkdir -m 700 "$STAGE"
POSTGRES=$(docker compose -p "$PROJECT" -f "$COMPOSE" ps -q postgres)
REDIS=$(docker compose -p "$PROJECT" -f "$COMPOSE" ps -q redis)
[ -n "$POSTGRES" ] || { echo "postgres container is not running" >&2; exit 1; }
[ -n "$REDIS" ] || { echo "redis container is not running" >&2; exit 1; }
docker exec "$POSTGRES" pg_dump -U remote_ops -d remote_ops -Fc >"$STAGE/remote_ops.dump"
test -s "$STAGE/remote_ops.dump" || { echo "pg_dump produced an empty file" >&2; exit 1; }
docker exec "$REDIS" redis-cli SAVE >/dev/null
docker cp "$REDIS:/data/dump.rdb" "$STAGE/redis.rdb"
cp "$COMPOSE" "$STAGE/docker-compose.offline.yml"
if [ -f "$ROOT/.env" ]; then
  # .env holds SSH_SECRET_KEY; without it saved SSH credentials cannot be
  # decrypted after restore. Keep the copy owner-only.
  cp "$ROOT/.env" "$STAGE/.env"
  chmod 600 "$STAGE/.env"
fi
if [ -f "$ROOT/schema.sql" ]; then
  # Standalone offline bundles keep the schema beside this script.
  cp "$ROOT/schema.sql" "$STAGE/schema.sql"
elif [ -f "$ROOT/../server/db/schema.sql" ]; then
  # The source checkout keeps it in the legacy server directory.
  cp "$ROOT/../server/db/schema.sql" "$STAGE/schema.sql"
else
  echo "schema.sql is required for a recoverable backup" >&2
  exit 1
fi
(
  cd "$STAGE"
  set -- *
  if [ -f .env ]; then set -- "$@" .env; fi
  sha256sum "$@" >SHA256SUMS
)
mv "$STAGE" "$OUT"
trap - EXIT
printf 'backup created: %s\n' "$OUT"
