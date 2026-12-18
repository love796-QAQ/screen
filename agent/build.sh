#!/bin/sh
set -eu
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$source_dir"
agent_version=$(tr -d "\r\n" < cmd/agent/AGENT_VERSION)
version=$(cat VERSION)
screen_version=$(head -n 1 ../screen-version.txt | sed "s/^v//")
[ "$version" = "$screen_version" ] || { echo "Application version sources disagree" >&2; exit 1; }
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false \
  -ldflags="-s -w -X main.agentVersion=$agent_version" -o dist/canteen-agent-linux-amd64 ./cmd/agent
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
  -ldflags='-s -w' -o dist/screen-terminal-control-linux-amd64 ./cmd/terminal-control
sha256sum dist/canteen-agent-linux-amd64
sha256sum dist/screen-terminal-control-linux-amd64

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w" -o dist/screen-update-linux-amd64 ./cmd/screen-update
sha256sum dist/screen-update-linux-amd64
