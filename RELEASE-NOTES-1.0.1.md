# Component release notes: 2026-09-29

This source release declares independent versions: server `1.0.1`, Agent `1.0.0`, and public-screen system `v1.0.0`. The server version is reported by `/healthz`; the Agent reports `1.0.0` with `--version` and in its registration message. New screen installations write `v1.0.0`, the installed Agent version, and install mode to the existing `/var/lib/screen-kiosk/version` file read by GTK settings.

The release contains these platform changes:

1. Preserve already-read response bytes when rewriting proxied text, and propagate non-EOF read failures instead of returning a damaged successful response.
2. Move slow database work out of the global session-use lock while retaining pending-use cancellation and revoke/close race protection.
3. Bound agent network-scan execution to a fixed worker pool without shrinking scan scope or changing probe semantics.
4. Replace unauthenticated admin-page polling with event-driven initialization while retaining reload, login, and organization-switch loading.
5. Let authenticated SFTP downloads survive page detach through a server-side lease; force-close and revocation remain cancelling operations. Download leases have a one-hour hard limit and a two-minute idle limit.
6. Stream single-file SFTP downloads through the browser's native download path with a reliable `Content-Length`, so the browser can show the expected size and progress.
7. Correct proxy rewriting for relative paths and image ports so proxied resources resolve against the intended upstream address.
8. Show workspace initialization as preparing or failed with a retry path instead of waiting indefinitely or silently remaining blank.

The checked-in ISO/PXE source now stamps new screen installations with `v1.0.0` and includes version metadata in future release packages. Existing ISO/PXE files and historical release notes were not rewritten or rebuilt in this change; the existing v5.1 images must not be represented as v1.0.0. This document records source intent, not successful ISO/PXE production or deployment. Planned component tags for the reviewed source release are `v1.0.1` (server), `agent-v1.0.0`, and `screen-v1.0.0`.
