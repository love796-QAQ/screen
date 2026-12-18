#!/bin/sh
# Manual integration test. Run only inside a disposable Linux or WSL environment.
# Requires Headscale 0.29.x and the matching upstream config-example.yaml,
# Tailscale 1.102.3 or 1.106.6, a usable /dev/net/tun and root namespace privileges.
# --management-tsnet tests a userspace local TCP relay.
# --management-tsnet-enroll-fault drops one registration response and allows the natural retry.
# Set HEADSCALE_ENROLL_FAULT_COUNT=2 to also drop the first recovery response.
# --management-tsnet-sing-box uses a sing-box client through a local HTTP CONNECT proxy.
# Set SING_BOX_SYSTEM_INTERFACE=true for direct TCP through the sing-box TUN instead.
# Use Headscale 0.29.8 or later for mixed Tailscale versions in the userspace modes.
set -eu
relay=lan
sing_box=false
sing_box_proxy=false
enroll_fault=
case "${1:-}" in
    --management-tsnet) management=true; userspace=1; relay=local ;;
    --management-tsnet-enroll-fault) management=true; userspace=1; relay=local; enroll_fault=${HEADSCALE_ENROLL_FAULT_COUNT:-1} ;;
    --management-tsnet-sing-box) management=true; userspace=1; relay=local; sing_box=true ;;
    *) echo "Usage: $0 --management-tsnet[|-enroll-fault|-sing-box]" >&2; exit 2 ;;
esac
if [ "$(id -u)" -ne 0 ]; then
    echo "Run in a disposable Linux environment with root network namespace privileges." >&2
    exit 1
fi

for cmd in go ip openssl python3; do
    command -v "$cmd" >/dev/null || { echo "Missing command: $cmd" >&2; exit 1; }
done
for path in "${HEADSCALE_BIN:?Set HEADSCALE_BIN to the Headscale binary}" "${TAILSCALE_BIN_DIR:?Set TAILSCALE_BIN_DIR to the directory containing tailscale and tailscaled}/tailscale" "$TAILSCALE_BIN_DIR/tailscaled"; do
    test -f "$path" && test -x "$path" || { echo "Missing executable: $path" >&2; exit 1; }
done
test -r "${HEADSCALE_EXAMPLE_CONFIG:?Set HEADSCALE_EXAMPLE_CONFIG to the matching example YAML}" || { echo "Cannot read Headscale example configuration" >&2; exit 1; }
test -c /dev/net/tun || { echo "A usable /dev/net/tun is required" >&2; exit 1; }
headscale_version_output=$("$HEADSCALE_BIN" version)
printf '%s\n' "$headscale_version_output"
headscale_version=$(printf '%s\n' "$headscale_version_output" | awk '$1 == "headscale" && $2 == "version" { print $3; exit }')
"$TAILSCALE_BIN_DIR/tailscale" version
agent_dir=$(CDPATH='' cd "$(dirname "$0")/.." && pwd)
if $sing_box; then
    : "${SING_BOX_BIN:?Set SING_BOX_BIN to sing-box built with with_tailscale}"
    "$SING_BOX_BIN" version
    "$SING_BOX_BIN" version | grep -q with_tailscale
    case "${SING_BOX_SYSTEM_INTERFACE:-false}" in
        true) ;;
        false) sing_box_proxy=true ;;
        *) echo "SING_BOX_SYSTEM_INTERFACE must be true or false" >&2; exit 2 ;;
    esac
fi
ctl=172.29.186.1
names="ctl client ga gb sa sb"
d=$(mktemp -d "${TMPDIR:-/tmp}/screen-lan-e2e.XXXXXX")
id=$(openssl rand -hex 4)
prefix="sle$id"
created=
echo "Test files and logs: $d"

cleanup() {
    failed=0
    for n in $created; do
        ip netns pids "$prefix-$n" | xargs -r kill 2>/dev/null || true
        if ! ip netns del "$prefix-$n"; then failed=1; fi
    done
    return "$failed"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

run() {
    ns=$1; shift
    ip netns exec "$prefix-$ns" "$@"
}

if $management; then
    : "${POSTGRES_BIN_DIR:?Set POSTGRES_BIN_DIR to the PostgreSQL bin directory}"
    command -v runuser >/dev/null
    command -v nsenter >/dev/null
    for cmd in initdb postgres pg_isready psql; do
        test -x "$POSTGRES_BIN_DIR/$cmd" || { echo "Missing PostgreSQL executable: $cmd" >&2; exit 1; }
    done
    go -C "$agent_dir" build -buildvcs=false -o "$d/agent" ./cmd/agent
    go -C "$agent_dir/../server-go" test ./cmd/server -c -o "$d/server.test"
fi
export SSL_CERT_FILE="$d/tls.crt"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -keyout "$d/tls.key" -out "$d/tls.crt" -subj "/CN=$ctl" -addext "subjectAltName=IP:$ctl" >/dev/null 2>&1

for n in $names; do ip netns add "$prefix-$n"; created="$created $n"; ip -n "$prefix-$n" link set lo up; done
ip -n "$prefix-ctl" link add ctlbr type bridge
ip -n "$prefix-ctl" addr add "$ctl/24" dev ctlbr
ip -n "$prefix-ctl" link set ctlbr up
i=1

for n in client ga gb; do
    i=$((i+1))
    ip -n "$prefix-ctl" link add "port$i" type veth peer name transit0 netns "$prefix-$n"
    ip -n "$prefix-ctl" link set "port$i" master ctlbr
    ip -n "$prefix-ctl" link set "port$i" up
    ip -n "$prefix-$n" addr add "172.29.186.$i/24" dev transit0
    ip -n "$prefix-$n" link set transit0 up
done

for suffix in a b; do
    ip -n "$prefix-g$suffix" link add school0 type veth peer name school0 netns "$prefix-s$suffix"
    ip -n "$prefix-g$suffix" addr add 192.168.176.1/24 dev school0
    ip -n "$prefix-s$suffix" addr add 192.168.176.2/24 dev school0
    ip -n "$prefix-g$suffix" link set school0 up
    ip -n "$prefix-s$suffix" link set school0 up
 run "s$suffix" python3 -u -c '
import socket,sys,threading
def echo(c):
    with c:
        for data in iter(lambda:c.recv(4096),b""):
            c.sendall(sys.argv[1].encode()+data)
with socket.create_server(("192.168.176.2",8123)) as s:
    while True: threading.Thread(target=echo,args=(s.accept()[0],),daemon=True).start()
' "$suffix" >"$d/echo-$suffix.log" 2>&1 &
done

python3 - "$HEADSCALE_EXAMPLE_CONFIG" "$d/config.yaml" "$d" "$ctl" <<'PY'
import pathlib,sys
origin, out, d, ctl = sys.argv[1:]
text=pathlib.Path(origin).read_text()
for required in ("server_url: http://127.0.0.1:8080", "listen_addr: 127.0.0.1:8080",
                 "  mode: file", "  type: sqlite", "/var/lib/headscale/db.sqlite",
                 'tls_cert_path: ""', 'tls_key_path: ""', "/var/run/headscale/headscale.sock"):
    if required not in text:
        raise SystemExit(f"expected the upstream Headscale 0.29.x example configuration: missing {required}")
for old,new in {
 "http://127.0.0.1:8080":f"https://{ctl}:8080",
 "listen_addr: 127.0.0.1:8080":f"listen_addr: {ctl}:8080",
 "/var/lib/headscale":d, "/var/run/headscale":d,
 "  mode: file":"  mode: database",
 "    enabled: false":"    enabled: true",
 "    ipv4: 198.51.100.1":f"    ipv4: {ctl}",
 "    ipv6: 2001:db8::1":"    ipv6: ''",
 'tls_cert_path: ""':f"tls_cert_path: {d}/tls.crt",
 'tls_key_path: ""':f"tls_key_path: {d}/tls.key",
 "disable_check_updates: false":"disable_check_updates: true",
 "  auto_update_enabled: true":"  auto_update_enabled: false",
 "  urls:\n    - https://controlplane.tailscale.com/derpmap/default":"  urls: []",
 }.items():
 text=text.replace(old,new)
assert "/var/lib/headscale" not in text and "/var/run/headscale" not in text
pathlib.Path(out).write_text(text)
PY

hs() { run ctl env -i PATH="$PATH" "$HEADSCALE_BIN" -c "$d/config.yaml" "$@"; }
hs serve >"$d/headscale.log" 2>&1 &
for x in $(seq 1 30); do [ -S "$d/headscale.sock" ] && break; sleep .2; done
[ -S "$d/headscale.sock" ] || { cat "$d/headscale.log"; exit 1; }

policy() {
  printf '%s' "$1" >"$d/policy.hujson"
  hs policy set -f "$d/policy.hujson"
}
addpolicy() {
  doc=$(python3 -c 'import sys,json; print(json.dumps({"acls":[{"action":"accept","proto":"tcp","src":sys.argv[1:2],"dst":sys.argv[2:]}]}))' "$@")
  policy "$doc"
}
policy '{"acls":[]}'

sing_box_launcher=
client_user=
if $sing_box; then
    # Give the TUN endpoint a stable default interface before its first
    # registration. The controller bridge has no external network link.
    if ! $sing_box_proxy; then
        ip -n "$prefix-client" route add default via "$ctl" dev transit0
    fi
    client_user=$(hs users create client -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
    sing_box_launcher="$d/launch-sing-box"
    cat >"$sing_box_launcher" <<EOF
#!/bin/sh
set -eu
d="$d"
prefix="$prefix"
SING_BOX_BIN="$SING_BOX_BIN"
HEADSCALE_BIN="$HEADSCALE_BIN"
sing_box_proxy="$sing_box_proxy"
user="$client_user"
EOF
    cat >>"$sing_box_launcher" <<'EOF'
    control_url=$1
    run() {
        ns=$1; shift
        ip netns exec "$prefix-$ns" "$@"
    }
    hs() { run ctl env -i PATH="$PATH" "$HEADSCALE_BIN" -c "$d/config.yaml" "$@"; }
    if [ "$control_url" != wait ]; then
    (
        umask 077
        python3 - "$d" "$control_url" "$sing_box_proxy" <<'PY'
import json
import os
import pathlib
import sys

d, control_url, proxy = sys.argv[1:]
system_interface = proxy == "false"
config = {
    "endpoints": [{
        "type": "tailscale", "tag": "test-tailnet", "hostname": "sing-box-client",
        "state_directory": f"{d}/sing-box-state",
        "taildrop_directory": f"{d}/sing-box-taildrop",
        "control_url": control_url, "accept_routes": False,
        "system_interface": system_interface,
        "system_interface_name": "screen-ts" if system_interface else "",
    }],
}
if not system_interface:
    config["inbounds"] = [{"type": "http", "listen": "127.0.0.1", "listen_port": 18080}]
    config["route"] = {"final": "test-tailnet"}
pathlib.Path(d, "sing-box.json").write_text(json.dumps(config))
PY
        run client env TS_NO_LOGS_NO_SUPPORT=true "$SING_BOX_BIN" run -c "$d/sing-box.json"
    ) </dev/null >"$d/client.log" 2>&1 &
    for x in $(seq 1 60); do
        code=$(grep -oE '/register/[a-zA-Z0-9_-]+' "$d/client.log" | head -1 | cut -d/ -f3)
        if [ -n "$code" ]; then echo "$code"; exit 0; fi
        sleep .5
    done
    exit 1
    fi
    for x in $(seq 1 60); do
        if hs nodes list -o json | python3 -c '
import ipaddress, json, sys
node = next((n for n in (json.load(sys.stdin) or []) if n["name"] == "sing-box-client"), None)
if not node or str(node["user"]["id"]) != sys.argv[1]:
    sys.exit(1)
print(next(ip for ip in node["ip_addresses"] if ipaddress.ip_address(ip).version == 4))
' "$user" >"$d/client.ip"; then break; fi
        sleep .3
    done
    test -s "$d/client.ip" || { tail -20 "$d/client.log"; exit 1; }
    if ! $sing_box_proxy; then
        client_ip=$(cat "$d/client.ip")
        for x in $(seq 1 60); do
            if ip -n "$prefix-client" -4 addr show dev screen-ts | grep -qF "inet $client_ip/"; then break; fi
            sleep .3
        done
        ip -n "$prefix-client" -4 addr show dev screen-ts | grep -F "inet $client_ip/"
        ip -n "$prefix-client" -4 route replace 100.64.0.0/10 dev screen-ts src "$client_ip"
        ip -n "$prefix-client" -4 route get 100.64.0.254 | grep -F "dev screen-ts"
    fi
EOF
    chmod 0700 "$sing_box_launcher"
fi
for n in client ga gb; do
 if [ "$n" = client ] && $sing_box; then continue; fi
 user=$(hs users create "$n" -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
 key=$(hs preauthkeys create -u "$user" -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')
 run "$n" sh -c 'echo "$$" >"$1"; shift; exec env TS_NO_LOGS_NO_SUPPORT=true "$@"' sh "$d/$n.pid" "$TAILSCALE_BIN_DIR/tailscaled" --state="$d/$n.state" --socket="$d/$n.sock" --port=41641 >"$d/$n.log" 2>&1 &
 for x in $(seq 1 30); do [ -S "$d/$n.sock" ] && break; sleep .2; done
 run "$n" "$TAILSCALE_BIN_DIR/tailscale" --socket="$d/$n.sock" up --login-server="https://$ctl:8080" --auth-key="$key" --hostname="$n" --accept-dns=false --accept-routes=false --timeout=12s
 run "$n" "$TAILSCALE_BIN_DIR/tailscale" --socket="$d/$n.sock" ip -4 >"$d/$n.ip"
done
src=
if ! $sing_box; then src=$(cat "$d/client.ip"); fi
a=$(cat "$d/ga.ip")
b=$(cat "$d/gb.ip")
echo "Tailnet IPv4 client=${src:-pending enrollment} school-a=$a school-b=$b"

if $management; then
    # PostgreSQL listens solely inside the isolated controller namespace.
    chmod 0711 "$d"
    install -d -m 0700 -o nobody "$d/postgres"
    run ctl runuser -u nobody -- env "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" "$POSTGRES_BIN_DIR/initdb" -D "$d/postgres" -A trust --no-locale -U postgres >"$d/postgres-init.log" 2>&1 || { cat "$d/postgres-init.log"; exit 1; }
    run ctl runuser -u nobody -- env "LD_LIBRARY_PATH=${LD_LIBRARY_PATH:-}" "$POSTGRES_BIN_DIR/postgres" -D "$d/postgres" -h 127.0.0.1 -k '' -p 55432 >"$d/postgres.log" 2>&1 &
    for x in $(seq 1 30); do
        if run ctl "$POSTGRES_BIN_DIR/pg_isready" -h 127.0.0.1 -p 55432 -q; then break; fi
        sleep .2
    done
    run ctl "$POSTGRES_BIN_DIR/pg_isready" -h 127.0.0.1 -p 55432 -q || { cat "$d/postgres.log"; exit 1; }
    run ctl "$POSTGRES_BIN_DIR/psql" -h 127.0.0.1 -p 55432 -U postgres -X -v ON_ERROR_STOP=1 \
        -f "$agent_dir/../server/db/schema.sql" >"$d/postgres-schema.log" 2>&1 || { cat "$d/postgres-schema.log"; exit 1; }
    hs nodes list -o json >"$d/nodes.json"
    node_id() {
        [ -n "$1" ] || return 0
        python3 -c 'import json,sys; print(next(n["id"] for n in json.load(sys.stdin) if sys.argv[1] in n["ip_addresses"]))' "$1" <"$d/nodes.json"
    }
    api_key=$(hs apikeys create -o json | python3 -c 'import json,sys; print(json.load(sys.stdin))')
    enroll_user=1
    if [ "$userspace" = 1 ]; then
        enroll_user=$(hs users create agent -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
    fi
    mkdir "$d/bin"
    cat >"$d/bin/tailscale" <<EOF
#!/bin/sh
exec "$TAILSCALE_BIN_DIR/tailscale" --socket="$d/ga.sock" "\$@"
EOF
    cat >"$d/launch-agent" <<EOF
#!/bin/sh
exec nsenter --mount=/proc/$$/ns/mnt -- ip netns exec "$prefix-ga" env PATH="$d/bin:\$PATH" SCREEN_HEADSCALE_TSNET="$userspace" SCREEN_HEADSCALE_ENROLL_URL="\${SCREEN_HEADSCALE_ENROLL_URL:-https://$ctl:8080}" "$d/agent" -config "$d/agent.json" -state-dir "$d/agent-state" -server-url-file "$d/no-override"
EOF
    cat >"$d/probe-client" <<EOF
#!/bin/sh
exec ip netns exec "$prefix-client" python3 "$d/probe.py" "\${1:-$a}" "\${2:-2222}" "$sing_box_proxy"
EOF
    cat >"$d/probe.py" <<'PY'
import errno
import socket
import sys

target = (sys.argv[1], int(sys.argv[2]))
proxy = sys.argv[3] == "true"

def probe(conn):
    reader = conn.makefile("rb")
    if proxy:
        authority = f"{target[0]}:{target[1]}"
        conn.sendall(f"CONNECT {authority} HTTP/1.1\r\nHost: {authority}\r\n\r\n".encode())
        if reader.readline().split()[1:2] != [b"200"]:
            return b""
        while reader.readline() not in (b"", b"\r\n"):
            pass
    conn.sendall(b"echo")
    return reader.read(5)

# A local proxy startup failure is a fixture error.
proxy_conn = socket.create_connection(("127.0.0.1", 18080), 1) if proxy else None
try:
    with (proxy_conn if proxy else socket.create_connection(target, 1)) as conn:
        conn.settimeout(1)
        reply = probe(conn)
except TimeoutError:
    reply = b""
except OSError as exc:
    if exc.errno not in (errno.ENETUNREACH, errno.EHOSTUNREACH, errno.ECONNREFUSED, errno.ECONNRESET, errno.EPIPE):
        raise
    reply = b""
if reply not in (b"aecho", b""):
    raise RuntimeError(f"unexpected school response: {reply!r}")
print("allowed" if reply else "denied")
PY
    cat >"$d/restart-gateway-tailnet" <<EOF
#!/bin/sh
exec nsenter --mount=/proc/$$/ns/mnt -- "$d/restart-gateway-tailnet-in-harness" "\$@"
EOF
    cat >"$d/restart-gateway-tailnet-in-harness" <<'EOF'
#!/bin/sh
set -eu
d=$1; prefix=$2; tailscale_dir=$3; mode=$4
case "$mode" in
    daemon-stop|daemon-start|reboot|userspace-reboot) ;;
    *) exit 2 ;;
esac
gateway="$prefix-ga"
if [ "$mode" != daemon-start ]; then
    pid=$(cat "$d/ga.pid")
    test "$(ip netns identify "$pid")" = "$gateway"
    kill -KILL "$pid"
    for x in $(seq 1 50); do
        [ "$(ip netns identify "$pid" 2>/dev/null || true)" != "$gateway" ] && break
        sleep .1
    done
    test "$(ip netns identify "$pid" 2>/dev/null || true)" != "$gateway"
fi
[ "$mode" != daemon-stop ] || exit 0

if [ "$mode" = reboot ] || [ "$mode" = userspace-reboot ]; then
    # Recreate the gateway kernel network state with its persistent files intact.
    test -z "$(ip netns pids "$gateway")"
    # The controller's isolated mount namespace can retain references to the
    # old network namespace. Remove both link pairs before replacing it.
    ip -n "$gateway" link del transit0
    ip -n "$gateway" link del school0
    ip netns del "$gateway"
    ip netns add "$gateway"
    ip -n "$gateway" link set lo up
    ip -n "$prefix-ctl" link add port3 type veth peer name transit0 netns "$gateway"
    ip -n "$prefix-ctl" link set port3 master ctlbr
    ip -n "$prefix-ctl" link set port3 up
    ip -n "$gateway" addr add 172.29.186.3/24 dev transit0
    ip -n "$gateway" link set transit0 up
    ip -n "$gateway" link add school0 type veth peer name school0 netns "$prefix-sa"
    ip -n "$gateway" addr add 192.168.176.1/24 dev school0
    ip -n "$prefix-sa" addr add 192.168.176.2/24 dev school0
    ip -n "$gateway" link set school0 up
    ip -n "$prefix-sa" link set school0 up
fi

[ "$mode" != userspace-reboot ] || exit 0
rm -f "$d/ga.sock"
ip netns exec "$gateway" sh -c 'echo "$$" >"$1"; shift; exec env TS_NO_LOGS_NO_SUPPORT=true "$@"' sh "$d/ga.pid" "$tailscale_dir/tailscaled" --state="$d/ga.state" --socket="$d/ga.sock" --port=41641 >>"$d/ga.log" 2>&1 </dev/null &
for x in $(seq 1 50); do
    if [ -S "$d/ga.sock" ] && ip -n "$gateway" -4 addr show dev tailscale0 | grep -F "inet $(cat "$d/ga.ip")/" >/dev/null; then
        exit 0
    fi
    sleep .2
done
echo "Gateway Tailscale address did not return after $mode; see $d/ga.log" >&2
exit 1
EOF
    cat >"$d/occupy-port" <<EOF
#!/bin/sh
exec nsenter --mount=/proc/$$/ns/mnt -- ip netns exec "$prefix-ga" python3 -u -c '
import socket, sys
with socket.create_server((sys.argv[1], int(sys.argv[3]))) as listener:
    print("ready", flush=True)
    while True:
        conn, _ = listener.accept()
        with conn:
            if conn.recv(4):
                conn.sendall(sys.argv[2].encode())
' "\${1:-$a}" "\${2:-wrong}" "\${3:-2222}"
EOF
    chmod 0700 "$d/bin/tailscale" "$d/launch-agent" "$d/probe-client" "$d/restart-gateway-tailnet" "$d/restart-gateway-tailnet-in-harness" "$d/occupy-port"
    run ctl env -i PATH="$PATH" SSL_CERT_FILE="$SSL_CERT_FILE" \
        TEST_HEADSCALE_REAL_LAN_DIR="$d" TEST_HEADSCALE_REAL_LAN_MANAGEMENT_ADDR="$ctl:8443" \
        TEST_HEADSCALE_REAL_LAN_NAMESPACE_PREFIX="$prefix" TEST_HEADSCALE_REAL_LAN_TAILSCALE_DIR="$TAILSCALE_BIN_DIR" \
        TEST_HEADSCALE_REAL_LAN_USERSPACE="$userspace" TEST_HEADSCALE_REAL_LAN_ENROLL_FAULT="$enroll_fault" \
        TEST_HEADSCALE_REAL_LAN_RELAY="$relay" \
        TEST_HEADSCALE_REAL_LAN_ENROLL_USER_ID="$enroll_user" \
        TEST_HEADSCALE_REAL_LAN_CLIENT_USER_ID="$client_user" TEST_HEADSCALE_REAL_LAN_SING_BOX_LAUNCHER="$sing_box_launcher" \
        TEST_HEADSCALE_POLICY_DATABASE_URL='postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable' \
        TEST_HEADSCALE_POLICY_URL="https://$ctl:8080" TEST_HEADSCALE_POLICY_API_KEY="$api_key" \
        TEST_HEADSCALE_EXPECTED_VERSION="$headscale_version" \
        TEST_HEADSCALE_POLICY_CLIENT_NODE_ID="$(node_id "$src")" TEST_HEADSCALE_POLICY_GATEWAY_NODE_ID="$(node_id "$a")" \
        "$d/server.test" -test.run '^TestHeadscale(Version|ClientPolicy)Integration$' -test.v -test.timeout=330s
    exit
fi
