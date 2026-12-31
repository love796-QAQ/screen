# Remote operations centre (Go)

Development server foundation for Agent registration, heartbeats, PostgreSQL
Gateway persistence and administrator binding to a canteen.

See [VALIDATION.md](VALIDATION.md) for tested artifacts, deployment boundaries,
and remaining release blockers.

## Online deployment

On a Linux host with Docker Compose 2.23.1 or newer, Bash and OpenSSL:

```sh
curl -fLO https://raw.githubusercontent.com/love796-QAQ/screen/main/server-go/deploy-online.sh
bash deploy-online.sh
```

The script pulls `ghcr.io/love796-qaq/screen-server:latest` and extracts its
matching Compose configuration and environment template. On the first run it
prompts for the `admin` password and saves the generated database password and
SSH encryption key in a private `.env` file. Run the same local script to upgrade.
Keep the deployment folder and its `.env` to retain the configuration and data
volumes. To deploy a specific published version, set `SCREEN_SERVER_IMAGE` to
its full GHCR image reference when running the script.

Releasing a server version only requires pushing the corresponding `server-v…`
tag. GitHub Actions publishes its versioned image and updates `latest` for the
current main version. Use the offline bundle below for an air-gapped host.

## Docker Compose for local development

From this directory run `docker compose up -d --build`. PostgreSQL is
initialised from `../server/db/schema.sql`; Redis is included for health and
access grants. Before the first startup, set a random `SSH_SECRET_KEY` (a base64url-encoded 32-byte key) plus `INITIAL_ADMIN_USERNAME` and `INITIAL_ADMIN_PASSWORD` in `.env`.

On an isolated production host with the images already imported, run
`./deploy-offline.sh --setup` for initial setup only. Follow [management node registration](docs/headscale.md) before running `./deploy-offline.sh` for deployment. The bundle includes the Tailscale image. Normal deployment checks Headscale before replacing services, starts the stack
without pulling or building, and fails unless `/healthz` reports PostgreSQL
and Redis healthy.

To prepare that bundle on a machine with Docker, run
`./build-offline-bundle.sh [output-directory]`. It builds the server image,
or set `REMOTE_OPS_SERVER_IMAGE` to package an already-verified local image.
exports it together with PostgreSQL and Redis, copies the offline Compose
files and schema, bundles the verified Linux amd64 Agent installer under
`agent/`, and writes `SHA256SUMS`. On each canteen Linux terminal, copy that
`agent/` directory and run `sudo sh agent/install-agent.sh <server-address>`;
the only field set on site is the central Server address.
Cached database images are reused; missing ones are downloaded. Bundle export
refuses a non-empty output directory to avoid overwriting an existing release.
The deployment helper locates the bundled schema, verifies checksums, imports
the images, and waits for PostgreSQL/Redis/application readiness. It requires
Docker Compose and Python 3 on the destination host.

The exported bundle can be tested independently on Linux with free port 18080:
`python3 tests/test_offline_real.py /absolute/path/to/bundle`. This creates a
uniquely named temporary Compose project and deletes only that test project's
containers and volumes after checking fresh schema and migrations.

## API

## Operator accounts

For browser use, set `INITIAL_ADMIN_USERNAME` and
`INITIAL_ADMIN_PASSWORD` in the server's `.env` before its first startup.
The server creates that account once, storing only a bcrypt hash; it never
overwrites an existing account. Sign in at `/admin` to receive an eight-hour
HttpOnly browser session cookie. Do not reuse the Linux root password for this account.

On an existing stack, those initial-admin variables can also create an account
whose username is not already present. Restart only the server after updating
them. They do not reset an existing account's password; preserve the database
and operational records when upgrading.

`POST /api/v1/auth/logout` revokes the current account session and interrupts
its active connections. Other logins for the same account are not revoked.
Remote sessions now record the authenticated user UUID. Operators can list,
open and close only their own sessions; administrators can inspect and close
all sessions. A close or expiry interrupts active TCP, Web, SSH and
SFTP connections, including idle sockets. A login's expiry also bounds the
lifetime of its active connections.

Administrators can manage accounts and assign school, canteen, Gateway or
individual-device grants. Operators start with no access. Parent grants
inherit down the hierarchy; a device-only grant reveals its ancestor path
but does not allow scanning the Gateway or accessing sibling devices.
Lists, details, scans, session creation, Web/SSH/SFTP and audits enforce these
scopes in PostgreSQL. A device IP change invalidates an operator's session
target snapshot, so it cannot be reused for a different device at the old IP.

Grant replacement closes only sessions that lose access. Disabling an account,
changing its role or password revokes all its logins and sessions. Unchanged
account updates do not disconnect anyone. A Gateway rebind/network-policy
change closes its old sessions. Local revocation is immediate; active sessions
also revalidate against the database every second to observe other Server
instances' changes. This is not a claim of distributed Gateway routing/HA.

The last enabled administrator cannot be disabled or demoted, including
concurrent updates from different Server processes. Passwords must include an
uppercase letter, lowercase letter, digit and symbol, and be at most 72 UTF-8
bytes; only bcrypt hashes are stored.

Account and permission APIs (administrator-only except `/auth/me`):

* `GET /api/v1/auth/me` returns the current verified identity.
* `GET|POST /api/v1/users`; create with `{ "username": "operator", "password": "...", "role": "operator" }`.
* `GET|PATCH /api/v1/users/{id}`; patch `role`, `disabled` and/or `password`.
* `GET|PUT /api/v1/users/{id}/permissions`; replace the full grant set with
  `{ "schools": ["uuid"], "canteens": [], "gateways": ["external-gateway-id"], "devices": ["uuid"] }`.

Passwords are never returned. Invalid grant replacements roll back entirely.
The management page checks `/auth/me` rather than trusting a locally cached
role, and shows inherited grants in the authorization dialog.

`GET /healthz` is public. All management endpoints use the authenticated
HttpOnly session cookie.

* `GET /api/v1/gateways`
* `GET /api/v1/gateways/pending`
* `GET /api/v1/gateways/{gatewayId}`
* `POST /api/v1/gateways/{gatewayId}/bind` with
  `{ "canteenId": "<uuid>", "name": "Main Gateway", "allowedNetworks": ["192.168.1.0/24"] }`

基础数据接口（需要管理员登录会话）：

* `GET /api/v1/schools`
* `POST /api/v1/schools` with `{ "name": "校本部" }`
* `GET /api/v1/canteens`
* `POST /api/v1/canteens` with `{ "schoolId": "<uuid>", "name": "一食堂" }`
* `GET /api/v1/devices?gatewayId=<gateway-id>` returns Gateway-local device identities, current/previous IP, Web/SSH endpoints and raw discovery fingerprints (HTTP title, Server header, redirect, SSH banner and HTTPS certificate subject).
* GET /api/v1/devices/<device-id> also returns the latest 20 scan discovery events (new device, IP change, online/offline and Web/SSH service availability).
* `POST /api/v1/scans?gatewayId=<gateway-id>` to start a LAN scan
* `GET /api/v1/scans?gatewayId=<gateway-id>` to inspect scan tasks
* `POST /api/v1/sessions` with `{ "deviceId": "<uuid>", "type": "web", "port": 80 }` to create a short-lived remote session
* `GET /api/v1/sessions` to list recent remote sessions
* `DELETE /api/v1/sessions/{session-id}` to close a session
* `GET /api/v1/sessions/{session-id}/terminal` provides a browser SSH terminal.
  The target identity is resolved server-side from the selected SSH identity or
  the device/Gateway's saved SSH settings; terminal WebSocket frames carry only
  terminal I/O and resize events. SFTP endpoints provide directory listing,
  upload, download, mkdir, rename and remove operations. SFTP paths reject
  directory traversal (`..`) and NUL characters.
* `POST /api/v1/sessions/{session-id}/sftp/list` lists a remote directory;
  `POST .../sftp/upload` uploads multipart data; `GET .../sftp/download`,
  `POST .../sftp/mkdir`, `POST .../sftp/rename` and `POST .../sftp/remove`
  manage files. Browser requests contain only paths and file bytes, never SSH
  usernames, passwords, private keys or credential headers.
* `GET /api/v1/audits` to list recent operation audit records

Session audit records include the acting user, school, canteen, Gateway,
target, session ID, action, outcome, start and end times. Operators see their
own audit records; administrators see all. Use `?sessionId=<uuid>` to filter.
Passwords, bearer credentials and request bodies are not recorded.

Web uses a session-bound launch ticket. Create a Web session, then call
`POST /api/v1/sessions/{session-id}/web-launch` in the authenticated management
session. The response contains a short-lived, single-use launch URL. It never
contains a management credential. The browser exchanges it for a host-only,
HttpOnly session cookie. In the default single-port deployment mode, the URL
is served through the management origin at
`/__remote_ops/web/<session-id>/`; no extra public port, subdomain, wildcard
DNS or certificate is required.

The proxy streams HTTP methods including `PATCH` and `OPTIONS`, rewrites
same-device absolute HTML URLs and redirects, keeps device authentication away
from the management token, and closes streams on session close or expiry.
HTTPS device targets validate normal CA/name trust by default. A 64-hex
leaf-certificate SHA-256 pin is an explicit alternative for devices with a
private certificate.

For stronger browser-origin isolation, optionally configure a dedicated
`WEB_PROXY_DOMAIN` with wildcard DNS/certificate and `MANAGEMENT_HOSTS`. Use
`docker-compose.tls.yml` with `TLS_CERT_FILE`, `TLS_KEY_FILE`,
`WEB_PROXY_DOMAIN` and `MANAGEMENT_HOSTS`. This enhancement is optional; the
single-origin path mode remains the default for IP:port, HTTP domain-path and
HTTPS domain-path deployments.

Browser origin isolation note: in the default path mode the device page is
served from the management origin, so a page controlled by the device could
issue same-origin requests with the operator's session cookie. State-changing
`/api/v1/` requests reject cross-origin browser `Origin`/`Sec-Fetch-Site`
values and the default CORS policy blocks reading responses from other
origins, but a browser cannot separate two paths on one host. Treat devices
browsed in path mode as trusted, or enable `WEB_PROXY_DOMAIN` so each session
is served from its own `s-<session-id>` origin. Management WebSocket and HTML
pages continue to work in both modes.

SSH, SFTP and HTTP use the management node's authorized Tailscale routes.
The gateway Ed25519 identity authenticates its control connection.

Gateway-local SSH is a separate, deliberately narrow operation:
`POST /api/v1/gateways/{gateway-id}/self-ssh` creates an SSH session only for
`127.0.0.1:22` through the gateway's authorized SSH listener.

Temporary access and network diagnostics remain Gateway-scoped. `POST
/api/v1/gateways/{gateway-id}/temporary-sessions` accepts only a non-loopback
unicast IP that belongs to that Gateway's `allowedNetworks`; it creates a
short-lived Web or SSH session using normal Gateway authorization. `POST
/api/v1/gateways/{gateway-id}/diagnostics` performs a bounded
three-second TCP reachability check from the bound Agent to one such IP and
port. It cannot run commands, resolve arbitrary hostnames, or target
loopback/multicast/unspecified addresses. The result is bound to both the
random task ID and the requested Gateway before it is accepted, then is
recorded as a `network_diagnostic` audit event.

LAN scans accept an optional `ports` array on `POST /api/v1/scans`; an omitted
array preserves the default common-device ports (`80,443,22,8080,8443,8000,
8888,554,3389`). Explicit requests are deduplicated and limited to 32 valid
TCP ports. Each scan task stores the requested ports plus its discovered-host
and discovered-service counts, which the food-service operations page shows in
the recent scan history. A `/32` scope is treated as one real host, while
normal IPv4 network scans omit only network and broadcast addresses.

The food-service operations view loads `GET /api/v1/canteens/{id}/operations`
for a scoped recent-record feed. It combines manual remote-operation audits,
scan summaries and device discovery events for that canteen only. Access is
checked through the canteen's Gateway permissions; a similarly numbered LAN
in another canteen cannot contribute records or be queried through this API.

SFTP uploads stream directly to the target without spooling to the Server's
disk. Multipart field `path` must precede the single `file` part. Metadata is
limited to 16 KiB; the complete upload defaults to 1 GiB, configurable with
`MAX_SFTP_UPLOAD_BYTES`. Oversized uploads return 413. Like a direct SFTP
upload, cancellation can leave a partial target file.
Agent control writes have a five-second deadline. Failed sockets are closed.

浏览器管理页：`/admin`。输入管理员令牌后可创建基础数据、绑定网关、发起扫描并查看设备。

Binding pushes an `ACK` with `bound:true` and allowed networks to a connected
Agent over its WebSocket.

Gateway WebSocket enrollment uses proof of private-key possession. The Agent
sends `REGISTER`, the Server returns a random one-time `CHALLENGE`, and the
Agent signs `canteen-agent-auth-v1\n<gatewayId>\n<nonce>` with its ED25519
private key in a `PROOF` frame. Only a valid proof is accepted; an enrolled
Gateway ID cannot replace its pinned public key. Unauthenticated heartbeats
and tunnel frames are rejected.


## Authentication Integration Test

Build the current test image with
`docker build -t remote-ops-server:updated server-go` from the
repository root, then run `python3 server-go/tests/test_auth_docker.py -v`
on Linux with Docker. PostgreSQL and Redis images must already be present.
The test uses real services, random test credentials, loopback-only ports,
and temporary database storage. It removes only its own containers/network.
Its five cases also run the real Agent binary, verify Challenge/Proof and the
online database transition, then prove a second private key cannot reuse the
same Gateway ID or replace the pinned public key.

For the current session transport regression run
`python3 server-go/tests/test_session_docker.py -v` as root on Linux with
`python3-websocket` and `openssh-server` installed. Its isolated fixtures use
real Docker PostgreSQL/Redis, the real Agent and a temporary OpenSSH account.
It validates the current SSH Terminal WebSocket, SFTP session endpoints,
one-time Web launch URL, ownership isolation and live session close. It does
not contain retired browser-TCP, `sshPath`, or legacy Web proxy API coverage.

The frontend regression suite is
`node --test server-go/tests/test_web_auth.mjs`.

The additional RBAC integration suite is
`python3 server-go/tests/test_rbac_docker.py -v`, with the same real-service
prerequisites. `AUTH_TEST_IMAGE` can select a separately tagged build. The
isolated OpenSSH target disables per-source penalties and raises `MaxStartups`
because these tests deliberately open many unauthenticated banner connections;
no setting is changed on a deployed Gateway or production SSH daemon. The
suite covers Gateway-self SSH, temporary access and network diagnostics,
including allowed-network enforcement, loopback refusal and audit persistence.

## Database Upgrades

Versioned SQL migrations are embedded in the Server binary from
`cmd/server/migrations/`. Startup applies unapplied migrations in an advisory-
locked transaction and fails if the configured database is unavailable or a
migration fails. Existing databases receive additive session/audit columns;
they are not recreated. Back up the stack before replacing the Server image.
`/healthz` checks live PostgreSQL and Redis connectivity and returns HTTP 503
with `ok:false` if either dependency is unhealthy.

## Transport

The Agent WebSocket carries JSON control messages only. Remote sessions require [Headscale setup](docs/headscale.md). Temporary sessions can reach unregistered hosts over an authorized 4via6 route within the selected gateway’s allowed networks.
