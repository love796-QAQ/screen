-- Temporary connections are lifecycle records, not independently grantable
-- resources.  The saved action pins each connection to its business purpose.
ALTER TABLE remote_sessions ADD COLUMN IF NOT EXISTS access_action text NOT NULL DEFAULT '';

-- A legacy SSH row cannot safely be inferred as terminal versus SFTP.  End
-- still-live legacy rows so the client reconnects with an explicit purpose.
UPDATE remote_sessions
SET status=CASE WHEN expires_at<=now() THEN 'expired' ELSE 'closed' END,
    last_active_at=now(), ended_at=COALESCE(ended_at,now())
WHERE status IN ('created','active') AND access_action='';

DELETE FROM organization_role_permissions
WHERE action IN ('session.create','session.read','session.use','session.close');

-- Keep only unknown/non-session metadata.  Non-array legacy metadata is
-- intentionally preserved without rewriting it.
UPDATE organization_roles
SET scope_overrides=(SELECT COALESCE(jsonb_agg(item.value),'[]'::jsonb)
  FROM jsonb_array_elements(scope_overrides) item(value)
  WHERE item.value NOT IN ('"session.create"'::jsonb,'"session.read"'::jsonb,'"session.use"'::jsonb,'"session.close"'::jsonb))
WHERE jsonb_typeof(scope_overrides)='array'
  AND scope_overrides ?| ARRAY['session.create','session.read','session.use','session.close'];
