#!/bin/sh
set -eu
source_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "$source_dir"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
  -ldflags='-s -w' -o dist/canteen-agent-linux-amd64 ./cmd/agent
sha256sum dist/canteen-agent-linux-amd64
