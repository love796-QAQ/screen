> Historical validation log. The vanilla DOM tests below were retired with the React migration. For current checks see ../.github/workflows/pr-integration-checks.yml.

# Validation Snapshot: 2026-09-08

## SSH credential repair verification: 2026-09-14

- `go test ./cmd/server` passes. It includes the strict JSON contract for
  `organizationId`, `name`, `username`, `authType`, and exactly the selected
  `password` or `privateKey`; legacy callers that omit `authType` retain the
  previous private-key precedence.
- `tests/test_session_docker.py` was run with an isolated PostgreSQL/Redis,
  real Agent tunnel, and one-run local OpenSSH account. It verified saved
  identity password authentication and direct device/gateway authentication
  through actual terminal sessions; direct-setting reads expose only metadata,
  blank same-type edits retain the encrypted credential, and changing type
  without a replacement credential is rejected.
- `tests/settings_runtime_browser_test.py` now drives the management SSH
  identity form and asserts that password and private-key selections send
  separate, selected-only fields. Run it in both engines when Playwright is
  available: `py -3.10 -u tests/settings_runtime_browser_test.py` and
  `$env:PLAYWRIGHT_BROWSER='webkit'; py -3.10 -u tests/settings_runtime_browser_test.py`.
  This checkpoint does not claim those browser executions on hosts lacking the
  matching Python Playwright runtime.

## Settings browser runtime regression

`tests/settings_runtime_browser_test.py` serves the production `web/admin.html`
and its static assets over a loopback HTTP server, then drives the real page
with a small API fixture. It covers existing-session bootstrap with one
organization, all five settings tabs, refresh, organization switching, and
leaving/returning through main navigation. It fails on browser `pageerror` or
console errors and asserts organization-scoped requests.

Install browsers outside the repository (do not commit Playwright binaries):

```powershell
py -3.10 -m playwright install chromium webkit
py -3.10 -u tests/settings_runtime_browser_test.py
$env:PLAYWRIGHT_BROWSER='webkit'; py -3.10 -u tests/settings_runtime_browser_test.py
```

This is a development checkpoint, not a production-release declaration.

## Current deployment and delivery checkpoint: 2026-09-08

- Production on `192.168.1.218:18080` is healthy with PostgreSQL and Redis.
  The deployed Server includes migration `015_merge_legacy_ip_only_devices.sql`.
- That migration merged the historical port-per-row, MAC-less records for
  Gateway `gw-cba8b9af7615` / `192.168.1.13` into its current MAC-backed
  device. Device permissions, SSH settings, sessions, discovery history and
  discovered-service references are moved before obsolete records are removed.
  The production check reduced that IP from four device rows to one.
- A live cookie-authenticated smoke test reached the bound 104 Gateway Agent
  (`0.3.0`) through Gateway-self SSH, then closed the terminal socket. The
  resulting session was `closed` and had Gateway-self create, terminal and
  close audit records. The kiosk service was not changed.
- A scoped live scan was sent only to `192.168.1.13/32` port `8080` through
  that Gateway. It completed with one host and one service and persisted the
  HTTP title and Server fingerprint. A live Web session to that same device
  returned HTTP 200 through the isolated proxy and was explicitly closed.
- The current offline delivery is
  `/opt/remote-ops-stack/offline-kit/remote-ops-offline-20260908-v2`.
  It contains the executable Agent installer and current Server image,
  PostgreSQL and Redis images. Its checksums passed; a fresh-volume, random
  port Docker Compose import validated the health endpoint and migrations
  through `015`. The disposable test project was removed afterward.
- Authentication tests no longer model retired `ADMIN_TOKEN`/Bearer login.
  Cookie login, anonymous denial, wrong-password denial, real Agent enrollment
  and Ed25519 key pinning passed against the current Server image.

## Resource Permissions Checkpoint: 2026-09-07

- Four-level school/canteen/Gateway/device grants, administrator account
  management, account disabling/password reset, auth-version invalidation,
  and role-aware management UI are implemented.
- 17 new real-service RBAC integration tests, the 15 session integration
  tests, 33 frontend tests, Server race tests and vet passed. Tests cover
  parent inheritance, device-only permissions, cross-school denial, atomic
  grant replacement, overlapping grants, selective live revocation, updates
  from another Server, no-op account updates, device IP changes, Gateway
  rebind/network-policy changes and concurrent last-admin protection.
- Desktop/mobile browser checks used real temporary administrator and operator
  accounts. The permission dialog shows inherited grants, fits the mobile
  viewport, and operator pages hide account/base-data/binding administration.
- The isolated OpenSSH fixture explicitly permits many simultaneous pre-auth
  connections and disables per-source penalties for intentional banner tests.
  Production SSH configuration was not modified.
- The complete `offline-kit/remote-ops-rbac-20260907/` bundle passed actual
  image import, fresh-volume Compose startup, schema migration and health
  checks. Its disposable test volumes/containers/accounts were cleaned up.
- 218's prior image is preserved as `remote-ops-server:pre-rbac-20260907`.
  Backup checksums passed at
  `/opt/remote-ops-stack/server-go/backups/remote-ops-20260907-122620`.
- Only the Server container was replaced. Both migrations are present on
  218. Current container image ID:
  `sha256:2bb89e139e979b3f489dec340a8604837e976d3f995879e3ab18c715dbf3243e`.
  Running binary SHA256 matches the tested build:
  `924b387f395927df0cb92fc27f0914e3b2e9bcd2e79a519cb2c2501c67fec521`.
- Live session `51e1a827-d827-413a-9c74-052b5b1c3ade` reached 104's SSH banner
  through its Agent, was interrupted by DELETE, and produced three audit rows.
  104 remains online/bound; kiosk PID 519 and Agent PID 3477 did not change.
- The deployment has no persisted operator accounts yet; the existing
  bootstrap administrator credential was preserved. Operators created in the
  management UI start with zero grants and require explicit authorization.
- Server archive: `server-go/dist/remote-ops-server-rbac-20260907.tar`, SHA256
  `366a710611419989373c41b6dfa757c0a1b261f858fb9fcac5024fc97f020252`.

## Session Checkpoint: 2026-09-07

- Server and Agent Go race tests and vet passed in WSL Debian.
- All 15 Docker/PostgreSQL/Redis/real-Agent/OpenSSH integration cases passed.
  The tests cover account-only access with an empty bootstrap token, owner
  isolation, target pinning, live close/logout, idle expiry, 8 MiB streaming
  PATCH upload, interrupted HTTP download, actual SSH command execution,
  SFTP upload/download/mkdir/remove, complete session audit attribution,
  Redis health failure, database migration replay after Server restart, and
  devices whose optional name/type are NULL remaining visible and readable.
- All 18 frontend authentication/display regression tests passed at this
  checkpoint. Remote entry points shared the active account session, while
  logout and rejected/expired logins were handled correctly.
- Session state and create/close/expiry audit records are transactional. All
  remote consumers use a session-bound in-process TCP connection; no internal
  component needs a bootstrap token or port 18080 loopback connection.
- The test fixture now pins its ephemeral host ports: Docker otherwise
  reallocates implicit published ports on restart. Transient connection resets
  during restart are retried, not treated as failed application startup.
- Go regression tests also cover real WebSocket write backpressure/timeouts,
  cancellation during OPEN acknowledgement, stale bridge cleanup, and bounded
  streaming multipart uploads without Server-side temporary-file spooling.
- All 12 offline-script tests passed. The actual exported bundle was also
  loaded and deployed into a new, isolated Compose project using real images
  and fresh data volumes; schema initialization, migrations and health passed.
  That disposable project and its volumes were removed after verification.
- An isolated browser session used a real operator login. Desktop and 390px
  mobile screenshots confirmed session/audit attribution and table scrolling.
  The mobile document width matched the viewport; overflow stayed in tables.

## Live Deployment: 2026-09-07

- 218 was accessed exclusively with the local Ed25519 SSH key. The previous
  Server image remains tagged `remote-ops-server:pre-session-20260907`.
- Database/Redis backup checksums passed at
  `/opt/remote-ops-stack/server-go/backups/remote-ops-20260907-114448`.
- Only `remote-ops-server-1` was recreated. PostgreSQL, Redis and the unrelated
  MySQL container remained running. `/healthz` reports all three booleans true.
- Running container image ID:
  `sha256:1fc49bca63c5b14ed2cfc9ea976275754b9fa8518e656f2d73f9d8df11063f17`.
  The extracted running binary matches the locally tested payload exactly:
  `a34360acbdc49ab0cd41c0fd9e6f88ffc0fd595b7f1d38d1266b1ad54f493eee`.
- Gateway `gw-cba8b9af7615` is online and bound, running Agent 0.2.0. The live
  smoke session `2dd643c9-be5d-4b20-bac2-926b7637bf15` received 104's SSH banner
  through the Agent, then its DELETE immediately interrupted the socket and
  left three attributed audit records (the deployed bootstrap principal).
- On 104, `screen-kiosk.service` remained active with MainPID 519 and Agent
  MainPID 3477. Neither service, identity, settings nor Chromium profile changed.
- Complete tested offline bundle:
  `offline-kit/remote-ops-session-20260907-final/` (three Docker images, Compose,
  deploy script, schema, frontend files and SHA256SUMS).
- Server-only transfer archive:
  `server-go/dist/remote-ops-server-session-20260907.tar`, SHA256
  `72825174f80e58fc7ffddaeefc8be5bfcd4d71def45451f28633150a200fb72f`.

## Previous Agent Checkpoint: 2026-09-05

### Verified Locally

- Agent and Server Go race tests and vet passed in this development session.
- Static Linux amd64 Agent 0.2.0 SHA256:
  `e5cdcc99d919a864c98033678bf9a7bd1a3d68316dcb08508d54b3b9785ef3f4`.
- Real GTK3/Xvfb: all 5 settings tests passed, including bare IP:port,
  invalid/empty ports, cursor-at-end, stale ACKs and bound-only save/close.
- Agent image staging: all 3 tests passed using the actual ELF, including
  refusal to package runtime identity or configured server addresses.
- Real Docker/PostgreSQL/Redis: all 5 authentication integration tests passed.
  Anonymous requests are rejected with an empty bootstrap token; explicit
  bootstrap tokens work; database-backed admin login can persist a school;
  wrong passwords and unknown tokens are rejected. The real Agent completes
  Challenge/Proof, becomes online, and a second private key cannot reuse the
  Gateway ID or replace its pinned public key.
- Server image `remote-ops-server:updated`:
  `sha256:259803ebdbe3b1f3db4399d4b955dbc0e894e91a5a7d5590285d3c7b05940265`.
- PXE rebuilt from the existing v5.1 ISO into WSL directory
  `/var/tmp/canteen-pxe-final-20260905`. Agent and GTK payload hashes match
  current files; squashfs/kernel/initrd checksums pass; the service is enabled,
  server address is blank, and no Gateway identity/state is embedded.
- The PXE directory is a local validation artifact only. No new complete ISO
  was built and no new payload was published to Serva or booted on hardware.
- `RELEASE-SHA256.txt` records current local payloads, not remote deployment.

### Remote Observation and Deployment Boundary

- Key-based SSH to 192.168.1.218 was used. PostgreSQL and Redis remain healthy;
  the root filesystem has approximately 2.4 GB available. The prior Server
  image is retained as `remote-ops-server:pre-auth-20260905`, and a database /
  Redis backup was created before replacement.
- 192.168.1.104 now runs the Agent binary above and the validated GTK settings
  file. Gateway ID `gw-cba8b9af7615`, its ED25519 private key, the configured
  Server URL, and the Chromium profile were preserved. Only the Agent service
  was restarted; `screen-kiosk.service` stayed active with MainPID `519`.
- 192.168.1.218 now runs production image
  `sha256:0a354940c1418cb2e8e187b22f3056482101dc4c36c1c89b7789435a8db29d47`.
  After restart, 104 completed Challenge/Proof and refreshed both connected
  and bound markers. PostgreSQL retained the same public key and reports the
  Gateway online with Agent version 0.2.0.
- A real scan task (`80871abc-9f08-4728-a448-2ef9ad65170a`) was sent over the
  authenticated control connection and completed; 49 device rows were present
  afterward.
- Current local archive:
  `agent/dist/agent-installation-validated-20260905-auth.tar`.

## Remaining Release Work

- Complete the final acceptance matrix against every requirement-document
  scenario, including physical installation/boot verification on the target
  kiosk hardware.
- Perform a production backup/restore drill on the final release artifact and
  retain the resulting checksums and rollback image.
- Decide and document production TLS/hostname policy for deployments where the
  school supplies only a shared domain/path; the single-port HTTP/IP mode is
  already supported for development and constrained networks.
- Publish the final ISO/PXE artifact and verify it on target hardware without
  changing the existing public-screen service or Chromium profile.

## 2026-09-09 Current Release Verification

- Agent and Server `go test ./...` and `go vet ./...` passed; Debian WSL
  `go test -race ./...` also passed for both modules.
- Frontend authentication and operator-page tests passed 17/17, including the
  temporary-access file-management/SFTP mapping.
- Docker integration passed: sessions 6/6, RBAC 10/10, Web proxy 8/8.
- Offline bundle `remote-ops-offline-20260909-v12` passed checksum, fresh
  Compose startup, health, PostgreSQL, Redis and all embedded migrations.
- Agent ELF packaging tests passed 3/3; the binary is static Linux amd64 and
  carries no runtime Gateway identity or configured Server address.
- Production observation on 2026-09-09: 192.168.1.218 runs Server image
  digest `sha256:9482ea11c2431c8d99f12ff7710fa04af47e0e58966281fd6373f80b21befd48`,
  `/healthz` reports PostgreSQL and Redis healthy, and Gateway
  `gw-cba8b9af7615` reports `online`.

## 2026-09-08 Offline backup and restore drill

- `backup.sh` now prefers the `schema.sql` stored beside it in a standalone
  offline bundle. A missing schema is a hard failure, preventing a backup
  that looks complete but cannot document its database structure.
- The portable backup-script tests passed for both the standalone-schema path
  and the explicit missing-schema failure.
- A real isolated Docker drill created fresh PostgreSQL and Redis volumes,
  inserted a school record, made a backup, verified its checksums, deleted the
  record, restored `remote_ops.dump` with `pg_restore --clean --if-exists`,
  and confirmed the record returned. The temporary project, containers,
  network and volumes were removed after the drill.
## Isolated Web Proxy Checkpoint: 2026-09-07

- Device Web sessions now use a dedicated per-session origin and a one-time
  launch ticket. The management login credential is never placed in a device
  URL or forwarded upstream. The isolated cookie is host-only, HttpOnly and
  Strict; duplicate or replayed credentials are rejected.
- Real Docker/PostgreSQL/Redis/Agent/device tests passed for ticket replay,
  sibling-origin denial, logout invalidation, malformed host refusal, device
  cookies and redirects, HTTP and pinned HTTPS devices, streamed upload, and
  WebSocket interruption. Go unit/race/vet checks and 45 frontend tests passed.
- A native TLS Server using a temporary certificate accepted a real Agent over
  WSS when the Agent trusted that CA. This was a disposable local test; no host
  trust store, 218 container or 104 service was changed.
- `offline-kit/remote-ops-webproxy-20260907/` was exported and deployed into a
  disposable fresh-volume Compose project. Health and migrations 001, 002 and
  003 passed. It includes `docker-compose.tls.yml`; production activation still
  requires a real wildcard DNS/certificate for `WEB_PROXY_DOMAIN` and explicit
  `MANAGEMENT_HOSTS`.
- This was an isolated 2026-09-07 checkpoint; production deployment status is
  recorded separately in the current release verification below.
## Scan Fingerprint Checkpoint: 2026-09-07

- The Agent now probes the bounded default ports 80, 443, 8080, 8443, 8000 and
  8888 for Web metadata, as well as SSH on 22. It records HTTP status/title,
  Server header, redirect location, HTTPS certificate subject and SSH banner.
  HTTPS discovery accepts self-signed devices only for read-only fingerprint
  collection; remote Web session TLS remains strict or explicitly pinned.
- Server migration `004_device_scan_fingerprints.sql` persists these raw values.
  Device identity is now Gateway plus MAC when known, otherwise Gateway plus
  current IP, so Web and SSH services discovered on one host accumulate on one
  device and a MAC-preserved DHCP IP change keeps that device identity.
- Agent socket tests cover HTTP, self-signed HTTPS and SSH banner probes. The
  real Agent/PostgreSQL/Redis/RBAC scan suite passed 17 cases. The fresh-volume
  offline bundle `offline-kit/remote-ops-scan-fingerprints-20260907/` passed
  checksum, migrations through 004 and health validation.
- This checkpoint remains local and has not replaced the verified RBAC Server
  on 218 or restarted the Gateway/kiosk on 104.
## 2026-09-07 discovery availability events (local only)

- Migration `005_device_status.sql` persists device online/offline state and scoped scan task CIDRs.
- Migration `006_device_discovery_events.sql` records scan-driven device discovery, IP changes, device availability, and discovered Web/SSH service availability without clearing manually maintained remote endpoint fields.
- `GET /api/v1/devices/<id>` returns the recent discovery event timeline for an authorized device.
- Real Docker RBAC/scan integration passed 17/17, including a scoped scan asserting persisted CIDR, device offline transition, and its `offline` discovery event.
- Fresh offline bundle `offline-kit/remote-ops-discovery-events-20260907/` passed image-integrity, Postgres/Redis/server health, and migrations through `006`.

## 2026-09-07 Gateway self SSH checkpoint (local only)

- Migration `008_gateway_self_access.sql` adds an independent Gateway-local SSH
  grant and a stored Gateway SSH host-key fingerprint.
- `POST /api/v1/gateways/<id>/self-ssh` creates only an SSH session targeting
  `127.0.0.1:22`; normal device/Gateway grants do not authorize it. The Agent
  accepts the loopback target only with `targetType=gateway_self`, and explicitly
  rejects loopback for ordinary opens even if a loopback CIDR is configured.
- The admin UI exposes Gateway SSH, host-key configuration, and a separate
  `网关 SSH` permission group. Gateway SSH uses the same strict host-key trust
  policy as device SSH/SFTP.
- Go tests/vet, 46 frontend tests, and the real Docker RBAC suite passed 18/18,
  including the dedicated self-SSH authorization and fixed-target test.
- This checkpoint is local only; the latest image has not replaced the verified
  Server on `192.168.1.218` and no kiosk service on `192.168.1.104` was changed.

## 2026-09-07 Network diagnostic checkpoint (local only)

- `POST /api/v1/gateways/{id}/diagnostics` is a bounded TCP reachability test
  performed only by a bound Agent. It accepts a numeric, non-loopback unicast
  target inside the requesting Gateway's allowed networks and a valid TCP port.
- The Agent uses a three-second dial timeout and returns only reachability,
  elapsed milliseconds and a dial error. It does not execute a shell command
  or support arbitrary hostname resolution.
- Server waiters bind the random task ID to the requested Gateway ID, so a
  response from a different connected Gateway cannot satisfy the request.
  Results are persisted to `audit_logs` as `network_diagnostic`.
- Go tests/vet, 46 frontend tests and the real Docker RBAC suite passed 20/20.
  The integration check uses the real Agent and verifies a reachable target,
  loopback refusal, allowed-network refusal, unauthorized-user refusal and
  audit persistence.
- This checkpoint is local only; it has not changed the deployed Server on
  `192.168.1.218` or the kiosk service on `192.168.1.104`.

## 2026-09-07 Scan configuration and summary checkpoint (local only)

- Migration `010_scan_configuration_summary.sql` records requested scan ports,
  discovered-host count and discovered-service count on each scan task.
- Scan requests may select up to 32 valid TCP ports; omitted ports retain the
  existing common-device default set. The Agent also enforces this limit before
  probing and treats a `/32` scope as its one intended target.
- Recent scan history in the food-service operations page displays status,
  host/service totals and the actual port set used by that task.
- Go tests/vet, 46 frontend tests and the real Docker RBAC suite passed 21/21,
  including a real Agent scan against explicit HTTP/SSH fixture ports, summary
  persistence, de-duplication and invalid/oversized port rejection.
- This checkpoint is local only; it has not changed the deployed Server on
  `192.168.1.218` or the kiosk service on `192.168.1.104`.

## 2026-09-07 Canteen operations-record checkpoint (local only)

- `GET /api/v1/canteens/{id}/operations` provides the food-service-specific
  recent record feed. It combines remote-operation audits, scan summaries and
  device discovery events without using IP address as a cross-canteen key.
- The food-service page renders this feed below the selected canteen's basic
  information and Gateway controls, alongside scan history and saved devices.
- Go tests/vet, 46 frontend tests and the real Docker RBAC suite passed 22/22.
  The integration test proves that a user with the selected Gateway grant can
  read the feed and a user scoped to another canteen receives 404.
- This checkpoint is local only; it has not changed the deployed Server on
  `192.168.1.218` or the kiosk service on `192.168.1.104`.

## 2026-09-07 ICMP host-discovery checkpoint (local only)

- The Agent now sends one native ICMP Echo probe per allowed IPv4 scan target,
  alongside existing ARP-neighbour and TCP service discovery. ICMP-only hosts
  are saved as online host records; devices that block ICMP continue through
  TCP probing without a scan failure.
- Linux root verification received an Echo Reply from `127.0.0.1`. The isolated
  Docker network may suppress raw ICMP replies, and its real Agent regression
  explicitly accepts that expected network-policy fallback while continuing to
  verify TCP discovery.
- Server matching now prefers Gateway-local MAC identity for DHCP movement but
  falls back to the existing Gateway/IP record when an older device gains a
  newly observed ARP MAC, preventing duplicate records.
- Agent and Server Go tests/vet passed, and the real Docker RBAC suite passed
  22/22. This checkpoint is local only; neither `192.168.1.218` nor
  `192.168.1.104` was changed.
