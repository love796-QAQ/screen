-- These actions have no production authorization consumer.  Removing them
-- does not translate either action to a live permission (in particular,
-- sftp_delete must not become sftp_remove).
DELETE FROM organization_role_permissions
WHERE action IN ('gateway.operate', 'sftp_delete');

-- Keep the role scope metadata consistent with its remaining permissions.
-- Preserve non-array legacy values defensively rather than rewriting them.
UPDATE organization_roles
SET scope_overrides = (
  SELECT COALESCE(jsonb_agg(item.value), '[]'::jsonb)
  FROM jsonb_array_elements(scope_overrides) AS item(value)
  WHERE item.value NOT IN ('"gateway.operate"'::jsonb, '"sftp_delete"'::jsonb)
)
WHERE jsonb_typeof(scope_overrides) = 'array'
  AND scope_overrides ?| ARRAY['gateway.operate', 'sftp_delete'];
