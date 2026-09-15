-- Migration 023 created the historical org_admin role.  Complete the
-- built-in role set for organizations that existed before tenant creation;
-- future organizations are seeded atomically by tenantOrganizations.
INSERT INTO organization_roles(school_id,name,system_key)
SELECT s.id,'Operator','operator' FROM schools s
WHERE s.deleted_at IS NULL
  AND NOT EXISTS(SELECT 1 FROM organization_roles r WHERE r.school_id=s.id AND r.system_key='operator' AND r.deleted_at IS NULL);

INSERT INTO organization_roles(school_id,name,system_key)
SELECT s.id,'Read only','readonly' FROM schools s
WHERE s.deleted_at IS NULL
  AND NOT EXISTS(SELECT 1 FROM organization_roles r WHERE r.school_id=s.id AND r.system_key='readonly' AND r.deleted_at IS NULL);

INSERT INTO organization_role_permissions(role_id,action,scope)
SELECT r.id, actions.action, 'organization'
FROM organization_roles r
JOIN (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('gateway.scan'),
 ('device.read'),('session.read'),('session.create'),('session.use'),('web_request'),('ssh_terminal'),
 ('sftp_list'),('sftp_download'),('sftp_upload'),('sftp_delete'),('gateway.ssh'),
 ('device.settings.manage'),('gateway.settings.manage'),('ssh.identity.read'),
 ('ssh.identity.manage'),('audit.read')
) AS actions(action) ON true
WHERE r.system_key='operator' AND r.deleted_at IS NULL
ON CONFLICT DO NOTHING;

INSERT INTO organization_role_permissions(role_id,action,scope)
SELECT r.id, actions.action, 'organization'
FROM organization_roles r
JOIN (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('device.read'),
 ('session.read'),('ssh.identity.read'),('audit.read')
) AS actions(action) ON true
WHERE r.system_key='readonly' AND r.deleted_at IS NULL
ON CONFLICT DO NOTHING;
