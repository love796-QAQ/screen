-- Read-only tenant migration readiness report. Run with psql against the
-- intended non-production review database before enabling tenant-only UI.
\pset pager off
\echo 'active legacy accounts without an active tenant membership and their legacy grants'
WITH grants AS (
 SELECT user_id, 'school:'||school_id::text AS grant FROM user_school_permissions
 UNION ALL SELECT user_id, 'department:'||canteen_id::text FROM user_canteen_permissions
 UNION ALL SELECT user_id, 'gateway:'||gateway_id::text FROM user_gateway_permissions
 UNION ALL SELECT user_id, 'device:'||device_id::text FROM user_device_permissions
)
SELECT u.id::text,u.username,u.role,COALESCE(string_agg(grants.grant, ',' ORDER BY grants.grant),'NONE') AS legacy_grants
FROM users u
LEFT JOIN grants ON grants.user_id=u.id
WHERE NOT u.disabled AND u.role IN ('admin','operator')
  AND NOT EXISTS(SELECT 1 FROM organization_memberships m WHERE m.user_id=u.id AND m.state='active' AND m.deleted_at IS NULL)
GROUP BY u.id,u.username,u.role ORDER BY u.username;

\echo 'candidate organization and department inferred from each legacy grant (review only; no automatic mapping)'
SELECT u.username,'school' AS grant_kind,s.id::text AS organization_id,NULL::text AS department_id
FROM users u JOIN user_school_permissions p ON p.user_id=u.id JOIN schools s ON s.id=p.school_id
WHERE NOT u.disabled
UNION ALL SELECT u.username,'department',s.id::text,c.id::text
FROM users u JOIN user_canteen_permissions p ON p.user_id=u.id JOIN canteens c ON c.id=p.canteen_id JOIN schools s ON s.id=c.school_id
WHERE NOT u.disabled
UNION ALL SELECT u.username,'gateway',s.id::text,c.id::text
FROM users u JOIN user_gateway_permissions p ON p.user_id=u.id JOIN gateways g ON g.id=p.gateway_id JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id
WHERE NOT u.disabled
UNION ALL SELECT u.username,'device',s.id::text,c.id::text
FROM users u JOIN user_device_permissions p ON p.user_id=u.id JOIN devices d ON d.id=p.device_id JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id
WHERE NOT u.disabled
ORDER BY 1,2,3,4;

\echo 'SSH identities that need ownership review before a multi-org rollout'
SELECT i.id::text,i.name,COALESCE(i.school_id::text,'UNASSIGNED') AS organization_id,
       (SELECT count(*) FROM schools s WHERE s.deleted_at IS NULL) AS active_organizations
FROM ssh_identities i
WHERE i.school_id IS NULL OR (SELECT count(*) FROM schools s WHERE s.deleted_at IS NULL)>1
ORDER BY i.name;

\echo 'users with active memberships in multiple organizations'
SELECT u.id::text,u.username,count(*) AS active_organizations
FROM users u JOIN organization_memberships m ON m.user_id=u.id
WHERE m.state='active' AND m.deleted_at IS NULL
GROUP BY u.id,u.username HAVING count(*)>1
ORDER BY u.username;
