-- Tighten only untouched historical built-ins. A role is eligible only when
-- its stable key, original display name, and complete old organization-wide
-- permission set all match. Renamed roles and any customisation are retained.
WITH old_actions(action) AS (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('gateway.scan'),
 ('device.read'),('session.read'),('session.create'),('session.use'),('web_request'),('ssh_terminal'),
 ('sftp_list'),('sftp_download'),('sftp_upload'),('sftp_delete'),('gateway.ssh'),
 ('device.settings.manage'),('gateway.settings.manage'),('ssh.identity.read'),
 ('ssh.identity.manage'),('audit.read')
), matched AS (
 SELECT r.id FROM organization_roles r WHERE r.system_key='operator' AND r.name='Operator' AND r.deleted_at IS NULL
 AND (SELECT count(*) FROM organization_role_permissions p WHERE p.role_id=r.id)=20
 AND NOT EXISTS(SELECT 1 FROM organization_role_permissions p WHERE p.role_id=r.id AND (p.scope<>'organization' OR NOT EXISTS(SELECT 1 FROM old_actions a WHERE a.action=p.action)))
), removed AS (DELETE FROM organization_role_permissions WHERE role_id IN (SELECT id FROM matched) RETURNING role_id)
INSERT INTO organization_role_permissions(role_id,action,scope)
SELECT x.role_id,a.action,'subtree' FROM (SELECT DISTINCT role_id FROM removed) x CROSS JOIN (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('gateway.scan'),('gateway.diagnose'),('gateway.ssh'),
 ('device.read'),('session.create'),('session.read'),('session.use'),('session.close'),('web_request'),('ssh_terminal'),
 ('sftp_list'),('sftp_download'),('sftp_download_zip'),('sftp_upload'),('audit.read')) a(action);

WITH old_actions(action) AS (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('device.read'),('session.read'),('ssh.identity.read'),('audit.read')
), matched AS (
 SELECT r.id FROM organization_roles r WHERE r.system_key='readonly' AND r.name='Read only' AND r.deleted_at IS NULL
 AND (SELECT count(*) FROM organization_role_permissions p WHERE p.role_id=r.id)=7
 AND NOT EXISTS(SELECT 1 FROM organization_role_permissions p WHERE p.role_id=r.id AND (p.scope<>'organization' OR NOT EXISTS(SELECT 1 FROM old_actions a WHERE a.action=p.action)))
), removed AS (DELETE FROM organization_role_permissions WHERE role_id IN (SELECT id FROM matched) RETURNING role_id)
INSERT INTO organization_role_permissions(role_id,action,scope)
SELECT x.role_id,a.action,'subtree' FROM (SELECT DISTINCT role_id FROM removed) x CROSS JOIN (VALUES
 ('organization.read'),('department.read'),('gateway.read'),('device.read'),('session.read'),('audit.read')) a(action);
