"""Non-destructive live deployment smoke test through a registered Agent.

The production control plane authenticates only through its HttpOnly browser
session cookie. Credentials are supplied through REMOTE_OPS_USERNAME and
REMOTE_OPS_PASSWORD environment variables so neither a retired Bearer token
nor a password is embedded in a command line, URL or output.
"""

import argparse
from http.cookies import SimpleCookie
import json
import os
import subprocess
import time
from urllib.error import HTTPError
from urllib.request import Request, urlopen

import websocket


def request(base, path, cookie, method="GET", body=None):
    headers = {"Cookie": "remote_ops_session=" + cookie}
    if body is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(body).encode()
    try:
        response = urlopen(Request(base + path, method=method, headers=headers, data=body), timeout=12)
    except HTTPError as error:
        response = error
    with response:
        raw = response.read()
        if response.status >= 400:
            raise RuntimeError(f"{method} {path} returned HTTP {response.status}")
        return json.loads(raw) if raw else None


def login(base, username, password):
    body = json.dumps({"username": username, "password": password}).encode()
    with urlopen(Request(base + "/api/v1/auth/login", method="POST",
                         headers={"Content-Type": "application/json"}, data=body), timeout=12) as response:
        cookie = SimpleCookie()
        cookie.load(response.headers.get("Set-Cookie", ""))
    session = cookie.get("remote_ops_session")
    if session is None or not session.value:
        raise RuntimeError("login did not return a session cookie")
    return session.value


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--base", required=True)
    parser.add_argument("--gateway", required=True)
    parser.add_argument("--target")
    parser.add_argument("--gateway-self", action="store_true")
    parser.add_argument("--container", help="read bootstrap login variables from this local Docker container")
    args = parser.parse_args()
    username = os.environ.get("REMOTE_OPS_USERNAME", "")
    password = os.environ.get("REMOTE_OPS_PASSWORD", "")
    if (not username or not password) and args.container:
        raw = subprocess.check_output(["docker", "inspect", args.container], text=True)
        values = dict(item.split("=", 1) for item in json.loads(raw)[0]["Config"]["Env"] if "=" in item)
        username, password = values.get("INITIAL_ADMIN_USERNAME", ""), values.get("INITIAL_ADMIN_PASSWORD", "")
    if not username or not password:
        raise RuntimeError("set REMOTE_OPS_USERNAME and REMOTE_OPS_PASSWORD in the environment")
    if args.gateway_self == bool(args.target):
        raise RuntimeError("provide exactly one of --target or --gateway-self")

    base = args.base.rstrip("/")
    cookie = login(base, username, password)
    health = request(base, "/healthz", cookie)
    if not all(health.get(key) is True for key in ("ok", "postgres", "redis")):
        raise RuntimeError("deployed dependencies are unhealthy")
    gateway = request(base, "/api/v1/gateways/" + args.gateway, cookie)
    if gateway["status"] != "online" or not gateway.get("canteenId"):
        raise RuntimeError("Gateway is offline or unbound")
    if args.gateway_self:
        session = request(base, "/api/v1/gateways/" + args.gateway + "/self-ssh", cookie, "POST", {})
    else:
        devices = request(base, "/api/v1/devices?gatewayId=" + args.gateway, cookie)
        device = next((item for item in devices if item["currentIp"].split("/")[0] == args.target), None)
        if device is None:
            raise RuntimeError("target is not a saved device under the requested Gateway")
        session = request(base, "/api/v1/sessions", cookie, "POST",
                          {"deviceId": device["id"], "type": "ssh", "port": 22})
    closed = False
    ws = None
    try:
        address = base.replace("http://", "ws://", 1).replace("https://", "wss://", 1) + "/api/v1/sessions/" + session["id"] + "/terminal"
        ws = websocket.create_connection(address, cookie="remote_ops_session=" + cookie, timeout=12)
        # The terminal handler opens the pinned TCP target itself. A harmless
        # newline makes OpenSSH emit output without submitting a credential.
        ws.send("\r")
        first = ws.recv()
        data = first.encode() if isinstance(first, str) else first
        if not data:
            raise RuntimeError("SSH terminal did not produce output")
        request(base, "/api/v1/sessions/" + session["id"], cookie, "DELETE")
        closed = True
        # A close can race with terminal bytes already queued in the browser
        # socket. Drain those bytes, but require the socket itself to close.
        ws.settimeout(3)
        deadline = time.monotonic() + 3
        try:
            while time.monotonic() < deadline:
                if ws.recv() in ("", b""):
                    break
            else:
                raise RuntimeError("closed session socket did not disconnect")
        except websocket.WebSocketConnectionClosedException:
            pass
    finally:
        if ws is not None:
            ws.close()
        if not closed:
            request(base, "/api/v1/sessions/" + session["id"], cookie, "DELETE")
    audit = request(base, "/api/v1/audits?sessionId=" + session["id"], cookie)
    actions = {row["action"] for row in audit}
    create_action = "gateway_self_ssh_create" if args.gateway_self else "session_create"
    if not {create_action, "session_close"}.issubset(actions):
        raise RuntimeError("session audit is incomplete")
    print(json.dumps({"health": health, "gatewayId": args.gateway, "bound": True,
                      "agentVersion": gateway["agentVersion"], "targetSSH": True,
                      "gatewaySelf": args.gateway_self,
                      "closeInterruptedTunnel": True, "auditEntries": len(audit)}, indent=2))


if __name__ == "__main__":
    main()
