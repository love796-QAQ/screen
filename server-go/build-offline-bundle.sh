#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
OUT=${1:-"$ROOT/../offline-kit/remote-ops-offline"}
SCHEMA=${REMOTE_OPS_SCHEMA_FILE:-"$ROOT/../server/db/schema.sql"}
DOCKERFILE=${REMOTE_OPS_DOCKERFILE:-"$ROOT/Dockerfile"}
SERVER_IMAGE=${REMOTE_OPS_SERVER_IMAGE:-remote-ops-server:updated}
AGENT_DIR=${REMOTE_OPS_AGENT_DIR:-"$ROOT/../agent"}
AGENT_BINARY=${REMOTE_OPS_AGENT_BINARY:-"$AGENT_DIR/dist/canteen-agent-linux-amd64"}

if [ ! -f "$SCHEMA" ] || [ ! -r "$SCHEMA" ]; then
  echo "schema file not readable: $SCHEMA" >&2
  exit 1
fi
for file in "$AGENT_BINARY" "$AGENT_DIR/install-agent.sh" "$AGENT_DIR/canteen-agent.service" \
  "$AGENT_DIR/49-screen-agent.rules" "$AGENT_DIR/config.default.json" "$AGENT_DIR/README.md"; do
  if [ ! -f "$file" ] || [ ! -r "$file" ]; then
    echo "agent release file not readable: $file" >&2
    exit 1
  fi
done
if [ -e "$OUT" ] && [ ! -d "$OUT" ]; then
  echo "output path is not a directory: $OUT" >&2
  exit 1
fi
if [ -d "$OUT" ] && [ -n "$(find "$OUT" -mindepth 1 -maxdepth 1 -print -quit)" ]; then
  echo "output directory must be empty; existing bundle files were preserved: $OUT" >&2
  exit 1
fi
mkdir -p "$OUT"
OUT=$(CDPATH= cd -- "$OUT" && pwd)

if [ -n "${REMOTE_OPS_SERVER_IMAGE:-}" ]; then
  docker image inspect "$SERVER_IMAGE" >/dev/null 2>&1 || {
    echo "server image is not available locally: $SERVER_IMAGE" >&2
    exit 1
  }
  if [ "$SERVER_IMAGE" != "remote-ops-server:updated" ]; then
    docker tag "$SERVER_IMAGE" remote-ops-server:updated
  fi
else
  if [ ! -f "$DOCKERFILE" ] || [ ! -r "$DOCKERFILE" ]; then
    echo "Dockerfile is not readable: $DOCKERFILE" >&2
    exit 1
  fi
  # A release bundle must reflect the source tree now, not a potentially stale
  # Docker layer from a previous local build (especially when working from a
  # Windows-mounted workspace under WSL).
  docker build --no-cache -f "$DOCKERFILE" -t remote-ops-server:updated "$ROOT"
fi
for image in postgres:16-alpine redis:7-alpine tailscale/tailscale:v1.106.6; do
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    docker pull "$image"
  fi
done
docker save -o "$OUT/remote-ops-images.tar.partial" remote-ops-server:updated postgres:16-alpine redis:7-alpine tailscale/tailscale:v1.106.6
mv "$OUT/remote-ops-images.tar.partial" "$OUT/remote-ops-images.tar"
cp "$ROOT/docker-compose.tailnet.yml" "$ROOT/docker-compose.offline.yml" "$ROOT/docker-compose.tls.yml" "$ROOT/deploy-offline.sh" "$ROOT/backup.sh" "$ROOT/README.md" "$ROOT/BACKUP-RESTORE.md" "$ROOT/.env.example" "$OUT/"
mkdir -p "$OUT/docs"
cp "$ROOT/docs/headscale.md" "$OUT/docs/"
cp -r "$ROOT/web" "$OUT/web"
cp "$SCHEMA" "$OUT/schema.sql"
mkdir -p "$OUT/agent/dist"
cp "$AGENT_BINARY" "$OUT/agent/dist/canteen-agent-linux-amd64"
cp "$AGENT_DIR/install-agent.sh" "$AGENT_DIR/canteen-agent.service" \
  "$AGENT_DIR/49-screen-agent.rules" "$AGENT_DIR/config.default.json" "$AGENT_DIR/README.md" "$OUT/agent/"
chmod +x "$OUT/agent/install-agent.sh" "$OUT/agent/dist/canteen-agent-linux-amd64"
chmod +x "$OUT/deploy-offline.sh" "$OUT/backup.sh"
(
  cd "$OUT"
  find . -type f ! -name SHA256SUMS -print0 | LC_ALL=C sort -z | xargs -0 sha256sum > SHA256SUMS
)
echo "offline bundle: $OUT"
