#!/bin/sh
# Build the Linux fixture used by the isolated HTTP/HTTPS/WebSocket proxy test.
# It is intentionally separate from the production Docker image: the fixture
# mimics a LAN device and is only started by tests/test_web_proxy_docker.py.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
mkdir -p "$root/dist"
tmp="$root/dist/test-device.new"

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
  -ldflags='-s -w' -o "$tmp" ./tests/testdevice
chmod 0755 "$tmp"
mv "$tmp" "$root/dist/test-device"
printf 'TEST_DEVICE_FIXTURE=%s\n' "$root/dist/test-device"
