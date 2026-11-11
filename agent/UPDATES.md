# Signed application update bundles

The immutable trust root is `agent/update-public-key`, installed root-owned at
`/etc/screen-kiosk/update-public-key`. Existing gateways require one reviewed
installation of the helper, units, polkit rule and this public key. Never deploy
the signing private key. `agent/update-signing-private.key` is ignored by Git;
keep an offline backup because a lost key cannot publish to this trust root.
Key replacement requires an administrator; application bundles cannot replace it.

Build binaries with `agent/build.sh`. `agent/VERSION` is the image's installed
application version (strict major.minor.patch). Create a clean staged image root
using the normal image build after setting both application version sources to
the new release, then sign its allowed application files:

```
cd agent
go run ./cmd/update-bundle --root /path/to/clean-root --version 1.1.2 --min-version 1.1.1 --notes 'Release notes' --key update-signing-private.key --out dist/update-1.1.2.tar.gz
```

The builder requires both Linux amd64 Go applications and checks Agent build
version against the manifest, validates the signing key against the selected
public key, and requires the staged VERSION to match. It sorts files, fixes tar ownership and timestamps and signs exact
manifest bytes. Same staged files and metadata with the same key produce the
same bundle. It never copies runtime state, configuration, credentials, browser,
kernel or Debian packages. The allowed application paths are explicit in
`internal/updates/protocol.go`; helper, units and polkit policy updates require a
reviewed administrator installation.

Management server provides `GET /api/v1/terminal-updates/latest?arch=amd64&version=...`:
`{manifestJSON: base64(original manifest bytes), signature: base64(Ed25519 signature), packageUrl: same-origin URL, packageSize: bytes}`.
An empty manifestJSON indicates no update. Download and all redirects must retain
the configured manager's scheme and authority. HTTPS uses normal certificate
verification. HTTP works on a LAN because metadata and every payload digest are
signed; an attacker can still withhold releases. The existing settings server-url
file is authoritative even when empty, matching the Agent.

The unprivileged terminal writes `/var/lib/screen-kiosk/update/request.json` with
`{id,action,version}` then starts `screen-update.service`. Actions are `check`,
`download`, `install`, `start`, `cancel`. Supplying version pins the expected
release. Cancel writes the same request file and is observed during download.
The public status is `/var/lib/screen-update/status.json`; its parent is owned by
root. Archives, backup and stage remain private. Install revalidates and reuses the private signed downloaded package when its
manager origin and expected release match. Interrupted downloads resume with HTTP Range; partial metadata pins exact signed
manifest bytes, signature and same-origin package URL. Strict Content-Range
validation rejects mismatched offsets; HTTP 200 restarts safely and complete
HTTP 416 partials still undergo full signature/digest validation. Daily randomized timer checks only and never
installs. Unconfigured gateways skip scheduled checks.

The root service runs only on demand. It locks against concurrent updates,
rejects pending network changes, validates dependency commands and free space,
then backs up application files and durably journals before replacement. It
stops/starts Agent, terminal-control, maintenance and kiosk, probes local terminal
info plus all four services and local X display/Chromium process, and rolls back failed installations. The recovery
oneshot restores interrupted transactions before application service startup.
Persistent backup and events.jsonl remain for administrator inspection. It does not reboot or
install system dependencies automatically. Packages requiring reboot are rejected; application updates use service restarts.

The device's local web page also accepts a signed tar.gz through
`POST /api/v1/terminal/updates/upload` with a 256 MiB limit. The root helper's
`import` action verifies its signature, version, architecture and every payload
digest before caching it privately. Status identifies this source as `local`.
Installation requires a separate confirmed `install` request with `source=local`
and the expected version and package SHA-256 captured at confirmation. The API
and root helper reject a changed package even when its version is unchanged.
The helper revalidates the private archive before using the
normal backup, health check and rollback transaction. This path works with an
empty manager URL. Existing devices need the updated helper and terminal-control
installed once by an administrator before the upload entry is available.

Tests cover wrong signatures, old/minimum versions, wrong architecture,
archive traversal, links, duplicates, digest mismatch, origin boundaries and
idempotent file rollback/recovery. Sandboxed installer integration also covers
success, service restart failure, health failure, pending network rejection and
interrupted journal recovery, including application and version restoration. Real service stop/start, power interruption,
LAN integration and disk-full behavior require a disposable gateway validation;
unit tests alone do not establish those runtime outcomes.
