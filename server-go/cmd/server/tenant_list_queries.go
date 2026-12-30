package main

// sessionsBatchQuery deliberately has no tenant predicate: batches are read
// in stable keyset order and authorization is applied before filling the
// response limit. Rows are closed before the tenant gate queries run.
const sessionsBatchQuery = `SELECT s.id::text,g.gateway_id,COALESCE(s.device_id::text,''),s.session_type,host(s.target_host),s.target_port,s.status,s.created_at,s.expires_at,
       COALESCE(s.user_id::text,''),COALESCE(u.username,'unknown'),s.ended_at,COALESCE(s.access_action,'')
FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id LEFT JOIN users u ON u.id=s.user_id
WHERE s.user_id=$1::uuid AND ($2::timestamptz IS NULL OR (s.created_at,s.id)<($2::timestamptz,$3::uuid))
ORDER BY s.created_at DESC,s.id DESC LIMIT 100`

// Historical audits belong to the recorded school and department even after
// soft deletion or a gateway rebind. Apply access rules before LIMIT.
const auditsListQuery = `
SELECT a.id,COALESCE(a.session_type,''),COALESCE(host(a.target_host),''),COALESCE(a.target_port,0),COALESCE(a.result,''),a.created_at,
       COALESCE(a.user_id::text,''),COALESCE(u.username,'unknown'),COALESCE(a.school_id::text,''),COALESCE(sc.name,''),
       COALESCE(a.canteen_id::text,''),COALESCE(c.name,''),COALESCE(g.gateway_id,''),COALESCE(a.session_id::text,''),
       COALESCE(a.action,''),COALESCE(a.outcome,''),a.started_at,a.ended_at
FROM audit_logs a LEFT JOIN users u ON u.id=a.user_id LEFT JOIN schools sc ON sc.id=a.school_id
LEFT JOIN canteens c ON c.id=a.canteen_id LEFT JOIN gateways g ON g.id=a.gateway_id
WHERE ($1='' OR a.session_id::text=$1) AND ($2='' OR a.school_id::text=$2) AND a.school_id IS NOT NULL
AND (
 EXISTS (SELECT 1 FROM users pu WHERE pu.id::text=$3 AND pu.platform_admin AND NOT pu.disabled AND pu.deleted_at IS NULL)
 OR EXISTS (
   SELECT 1 FROM organization_memberships m JOIN users u2 ON u2.id=m.user_id
   JOIN organization_membership_roles mr ON mr.membership_id=m.id JOIN organization_roles r ON r.id=mr.role_id
   WHERE m.user_id::text=$3 AND m.school_id=a.school_id AND m.state='active' AND m.deleted_at IS NULL
     AND NOT u2.disabled AND u2.deleted_at IS NULL AND m.access_department_ids IS NULL
     AND r.school_id=m.school_id AND r.system_key='org_admin' AND r.state='active' AND r.deleted_at IS NULL
 )
 OR EXISTS (
   SELECT 1 FROM organization_memberships m JOIN users u2 ON u2.id=m.user_id
   JOIN organization_membership_roles mr ON mr.membership_id=m.id
   JOIN organization_roles r ON r.id=mr.role_id AND r.school_id=a.school_id AND r.state='active' AND r.deleted_at IS NULL
   JOIN organization_role_permissions perm ON perm.role_id=r.id AND perm.action='audit.read'
   WHERE m.user_id::text=$3 AND m.school_id=a.school_id AND m.state='active' AND m.deleted_at IS NULL
     AND NOT u2.disabled AND u2.deleted_at IS NULL
     AND tenant_permission_scope_allows(m.school_id,m.department_id,m.access_department_ids,perm.scope,COALESCE(a.canteen_id::text,''))
 )
)
ORDER BY a.created_at DESC,a.id DESC LIMIT 200`
