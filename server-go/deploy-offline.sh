#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
COMPOSE="$ROOT/docker-compose.offline.yml"
PROJECT=${COMPOSE_PROJECT_NAME:-remote-ops}
HEALTH_URL=${REMOTE_OPS_HEALTH_URL:-http://127.0.0.1:18080/healthz}
HEALTH_TIMEOUT=${REMOTE_OPS_HEALTH_TIMEOUT:-120}

for command in docker python3; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "required command not installed: $command" >&2
    exit 1
  }
done
case "$HEALTH_TIMEOUT" in
  ''|*[!0-9]*) echo "REMOTE_OPS_HEALTH_TIMEOUT must be a positive number of seconds" >&2; exit 1 ;;
esac
if ! [ "$HEALTH_TIMEOUT" -gt 0 ] 2>/dev/null; then
  echo "REMOTE_OPS_HEALTH_TIMEOUT must be a positive number of seconds" >&2
  exit 1
fi
case "$HEALTH_URL" in
  http://?*|https://?*) ;;
  *) echo "REMOTE_OPS_HEALTH_URL must be an HTTP or HTTPS URL" >&2; exit 1 ;;
esac
# Compose reads .env automatically, but validate the SSH credential key here so
# a first deployment fails with an actionable message instead of a container loop.
SSH_KEY=${SSH_SECRET_KEY:-}
if [ -z "$SSH_KEY" ] && [ -f "$ROOT/.env" ]; then
  SSH_KEY=$(sed -n 's/^SSH_SECRET_KEY=//p' "$ROOT/.env" | tail -n 1)
fi
if [ -z "$SSH_KEY" ]; then
  echo "SSH_SECRET_KEY is required. Copy .env.example to .env, generate a base64url 32-byte key, then rerun." >&2
  exit 1
fi
# Pass the key through the environment rather than argv so it never appears in
# process listings.
if ! SSH_KEY="$SSH_KEY" python3 - <<'PY'
import base64
import os
value = os.environ.get("SSH_KEY", "")
try:
    raw = base64.urlsafe_b64decode(value + "=" * (-len(value) % 4))
except Exception:
    raise SystemExit(1)
raise SystemExit(0 if len(raw) == 32 else 1)
PY
then
  echo "SSH_SECRET_KEY must be a base64url-encoded 32-byte key; do not change it after saving SSH identities." >&2
  exit 1
fi
export SSH_SECRET_KEY="$SSH_KEY"
if [ -f "$ROOT/.env" ]; then
  env_mode=$(stat -c '%a' "$ROOT/.env" 2>/dev/null || true)
  case "$env_mode" in 600|400|'') ;; *) echo "warning: $ROOT/.env has mode $env_mode; run chmod 600 to protect SSH_SECRET_KEY" >&2 ;; esac
fi

docker compose version >/dev/null

# The repository and a standalone bundle keep schema.sql in different places.
SCHEMA=${REMOTE_OPS_SCHEMA_FILE:-}
if [ -z "$SCHEMA" ]; then
  if [ -f "$ROOT/schema.sql" ]; then
    SCHEMA="$ROOT/schema.sql"
  else
    SCHEMA="$ROOT/../server/db/schema.sql"
  fi
fi
if [ ! -f "$SCHEMA" ] || [ ! -r "$SCHEMA" ]; then
  echo "schema file not readable: $SCHEMA" >&2
  exit 1
fi
SCHEMA_DIR=$(CDPATH= cd -- "$(dirname -- "$SCHEMA")" && pwd)
REMOTE_OPS_SCHEMA_FILE="$SCHEMA_DIR/$(basename -- "$SCHEMA")"
export REMOTE_OPS_SCHEMA_FILE
cd "$ROOT"

if [ -f "$ROOT/SHA256SUMS" ]; then
  (cd "$ROOT" && sha256sum --check SHA256SUMS)
elif [ -f "$ROOT/remote-ops-images.tar" ]; then
  echo "offline image archive has no SHA256SUMS manifest" >&2
  exit 1
fi
docker compose -p "$PROJECT" -f "$COMPOSE" config --quiet

if [ -f "$ROOT/remote-ops-images.tar" ]; then
  docker load -i "$ROOT/remote-ops-images.tar"
fi

if ! docker image inspect remote-ops-server:updated >/dev/null 2>&1; then
  echo "missing image remote-ops-server:updated" >&2
  exit 1
fi
for image in postgres:16-alpine redis:7-alpine; do
  docker image inspect "$image" >/dev/null 2>&1 || {
    echo "missing image $image" >&2
    exit 1
  }
done

case ${1:-} in
  --setup) export SCREEN_REQUIRE_MESH=false
    echo "Setup only: register the management node before enabling remote access." >&2
    set -- -f "$COMPOSE" ;;
  '') export SCREEN_REQUIRE_MESH=true
    set -- -f "$COMPOSE" -f "$ROOT/docker-compose.tailnet.yml"
    docker compose -p "$PROJECT" "$@" config --quiet
    docker compose -p "$PROJECT" "$@" run --pull never --rm --no-deps -T server --check-headscale ;;
  *) echo 'Usage: deploy-offline.sh [--setup]' >&2; exit 2 ;;
esac
docker compose -p "$PROJECT" "$@" up -d --no-build --pull never
docker compose -p "$PROJECT" "$@" ps
python3 - "$HEALTH_URL" "$HEALTH_TIMEOUT" <<'PY'
import json
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen

url, timeout = sys.argv[1], int(sys.argv[2])
if urlsplit(url).scheme not in ("http", "https"):
    sys.exit("REMOTE_OPS_HEALTH_URL must be an HTTP or HTTPS URL")
deadline = time.monotonic() + timeout
last_error = "health endpoint did not respond"
while time.monotonic() < deadline:
    try:
        request = Request(url, headers={"Accept": "application/json"})
        with urlopen(request, timeout=min(5, deadline - time.monotonic())) as response:
            raw = response.read((64 << 10) + 1)
            if response.status != 200 or len(raw) > (64 << 10):
                raise ValueError("invalid health response")
            payload = json.loads(raw)
            if not isinstance(payload, dict) or any(payload.get(key) is not True for key in ("ok", "postgres", "redis")):
                raise ValueError("ok, postgres and redis must all be true")
        print(json.dumps({key: payload[key] for key in ("ok", "postgres", "redis")}, separators=(",", ":")))
        break
    except (HTTPError, URLError, OSError, ValueError) as error:
        last_error = str(error)
    remaining = deadline - time.monotonic()
    if remaining > 0:
        time.sleep(min(1, remaining))
else:
    sys.exit(f"service did not become healthy within {timeout}s: {last_error}")
PY
