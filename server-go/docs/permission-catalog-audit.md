# Permission catalog cleanup

Migration 032 removes only `gateway.operate` and `sftp_delete` role tuples and
their `scope_overrides` entries. Neither action has a production authorization
consumer. In particular, `sftp_delete` is deliberately not converted to
`sftp_remove`: conversion would turn a previously ineffective grant into a
working file-delete grant.

Remote access still uses short-lived `remote_sessions` as an authorization and
lifecycle anchor for SSH, SFTP, and isolated Web proxy connections. The UI now
calls this group “远程连接与访问（短时连接生命周期）”; no runtime authorization
model was changed.

`gateway.bind` is a live backend authorization action but is not currently in
the role-editor catalog. Whether to expose it for delegation or restrict the
operation to organization/platform administrators remains a separate product
and security decision; this cleanup does not alter it.

The retired global-user resource-grant frontend has also been removed.  It
previously rendered `/api/v1/users` plus a separate school/canteen/gateway/
device whitelist dialog, but the authoritative UI now manages organization
members and role action/scope grants.  Browser bootstrap no longer requests
`/api/v1/users`.  This is a frontend cleanup only: the legacy API remains for
backward-compatible integrations and tests.
