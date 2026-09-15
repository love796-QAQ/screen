package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
)

// tenantDepartmentActionAllowed is the database counterpart of
// tenantRolesAllow. It intentionally joins action and scope on the same role
// permission row, so a member's different roles cannot cross-amplify access.
func (a *app) tenantDepartmentActionAllowed(ctx context.Context, userID, organizationID, targetDepartmentID, action string) (bool, error) {
	if a.db == nil || userID == "" || organizationID == "" || action == "" {
		return false, nil
	}
	var allowed bool
	err := a.db.QueryRowContext(ctx, `
WITH RECURSIVE member AS (
  SELECT m.id,m.department_id FROM organization_memberships m
  JOIN users u ON u.id=m.user_id
  WHERE m.user_id::text=$1 AND m.school_id::text=$2 AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL
), descendants AS (
  SELECT id FROM canteens WHERE id IN (SELECT department_id FROM member)
  UNION ALL SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id
), grants AS (
  SELECT p.scope FROM member m JOIN organization_membership_roles mr ON mr.membership_id=m.id
  JOIN organization_roles r ON r.id=mr.role_id AND r.school_id::text=$2 AND r.state='active' AND r.deleted_at IS NULL
  JOIN organization_role_permissions p ON p.role_id=r.id AND p.action=$4
)
SELECT EXISTS(SELECT 1 FROM grants WHERE
  scope='organization' OR
  (scope='self_department' AND EXISTS(SELECT 1 FROM member WHERE department_id::text=$3)) OR
  (scope='subtree' AND EXISTS(SELECT 1 FROM descendants WHERE id::text=$3))
)`, userID, organizationID, targetDepartmentID, action).Scan(&allowed)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return allowed, err
}

// tenantOperationAllowed is the single application gate for tenant resources.
// A platform administrator is deliberately the only cross-organization
// shortcut.  An org_admin is a management role, not a global administrator.
func (a *app) tenantOperationAllowed(ctx context.Context, userID, organizationID, departmentID, action string) (bool, error) {
	if a.db == nil || userID == "" || organizationID == "" || action == "" {
		return false, nil
	}
	var allowed bool
	err := a.db.QueryRowContext(ctx, `
WITH RECURSIVE member AS (
 SELECT m.id,m.department_id FROM organization_memberships m
 JOIN users u ON u.id=m.user_id
 JOIN schools s ON s.id=m.school_id
 WHERE m.user_id::text=$1 AND m.school_id::text=$2
   AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL
   AND s.deleted_at IS NULL AND s.suspended_at IS NULL
), platform AS (
 SELECT EXISTS(SELECT 1 FROM users WHERE id::text=$1 AND platform_admin AND NOT disabled AND deleted_at IS NULL) ok
), org_admin AS (
 SELECT EXISTS(SELECT 1 FROM member m JOIN organization_membership_roles mr ON mr.membership_id=m.id
 JOIN organization_roles r ON r.id=mr.role_id
 WHERE r.system_key='org_admin' AND r.state='active' AND r.deleted_at IS NULL) ok
), descendants AS (
 SELECT department_id id FROM member WHERE department_id IS NOT NULL
 UNION ALL SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id
), grants AS (
 SELECT p.scope FROM member m JOIN organization_membership_roles mr ON mr.membership_id=m.id
 JOIN organization_roles r ON r.id=mr.role_id AND r.school_id::text=$2 AND r.state='active' AND r.deleted_at IS NULL
 JOIN organization_role_permissions p ON p.role_id=r.id AND p.action=$4
)
SELECT (
  (SELECT ok FROM platform) OR (SELECT ok FROM org_admin) OR
  CASE WHEN $3='' THEN EXISTS(SELECT 1 FROM grants WHERE scope='organization')
  ELSE EXISTS(SELECT 1 FROM grants WHERE scope='organization'
    OR (scope='self_department' AND EXISTS(SELECT 1 FROM member WHERE department_id::text=$3))
    OR (scope='subtree' AND EXISTS(SELECT 1 FROM descendants WHERE id::text=$3))) END
) AND EXISTS(SELECT 1 FROM schools WHERE id::text=$2 AND deleted_at IS NULL AND suspended_at IS NULL)`, userID, organizationID, departmentID, action).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return allowed, err
}

func (a *app) tenantGatewayAllowed(ctx context.Context, userID, gatewayID, action string) (bool, error) {
	var orgID, departmentID string
	err := a.db.QueryRowContext(ctx, `SELECT c.school_id::text,g.canteen_id::text
		FROM gateways g JOIN canteens c ON c.id=g.canteen_id
		JOIN schools s ON s.id=c.school_id
		WHERE g.gateway_id=$1 AND g.deleted_at IS NULL AND c.deleted_at IS NULL AND c.state='active'
		AND s.deleted_at IS NULL AND s.suspended_at IS NULL
		AND NOT EXISTS (WITH RECURSIVE parents AS (SELECT c2.id,c2.parent_id,c2.state,c2.deleted_at FROM canteens c2 WHERE c2.id=g.canteen_id UNION ALL SELECT p.id,p.parent_id,p.state,p.deleted_at FROM canteens p JOIN parents x ON x.parent_id=p.id) SELECT 1 FROM parents WHERE state<>'active' OR deleted_at IS NOT NULL)`, gatewayID).Scan(&orgID, &departmentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return a.tenantOperationAllowed(ctx, userID, orgID, departmentID, action)
}

func (a *app) tenantDeviceAllowed(ctx context.Context, userID, deviceID, action string) (bool, error) {
	var orgID, departmentID string
	err := a.db.QueryRowContext(ctx, `SELECT c.school_id::text,g.canteen_id::text FROM devices d
		JOIN gateways g ON g.id=d.gateway_id JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id
		WHERE d.id::text=$1 AND g.deleted_at IS NULL AND c.deleted_at IS NULL AND c.state='active'
		AND s.deleted_at IS NULL AND s.suspended_at IS NULL
		AND NOT EXISTS (WITH RECURSIVE parents AS (SELECT c2.id,c2.parent_id,c2.state,c2.deleted_at FROM canteens c2 WHERE c2.id=g.canteen_id UNION ALL SELECT p.id,p.parent_id,p.state,p.deleted_at FROM canteens p JOIN parents x ON x.parent_id=p.id) SELECT 1 FROM parents WHERE state<>'active' OR deleted_at IS NOT NULL)`, deviceID).Scan(&orgID, &departmentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return a.tenantOperationAllowed(ctx, userID, orgID, departmentID, action)
}

// tenantSessionOwnerAllowed deliberately has no administrator shortcut: a
// temporary connection and its credentials belong only to its creator.
func (a *app) tenantSessionOwnerAllowed(ctx context.Context, userID, sessionID string) (bool, error) {
	var owner, organizationID string
	err := a.db.QueryRowContext(ctx, `SELECT COALESCE(rs.user_id::text,''),c.school_id::text FROM remote_sessions rs JOIN gateways g ON g.id=rs.gateway_id JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id WHERE rs.id::text=$1 AND g.deleted_at IS NULL AND c.deleted_at IS NULL AND c.state='active' AND s.deleted_at IS NULL AND s.suspended_at IS NULL`, sessionID).Scan(&owner, &organizationID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if owner == "" || owner != userID {
		return false, nil
	}
	var member bool
	err = a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users u WHERE u.id::text=$1 AND NOT u.disabled AND u.deleted_at IS NULL AND u.platform_admin)
		OR EXISTS(SELECT 1 FROM organization_memberships m JOIN users u ON u.id=m.user_id WHERE m.user_id::text=$1 AND m.school_id::text=$2 AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL)`, userID, organizationID).Scan(&member)
	return member, err
}

// tenantSessionBusinessAllowed binds an owned temporary connection to the
// same target and concrete business permission which is being exercised.
func (a *app) tenantSessionBusinessAllowed(ctx context.Context, userID, sessionID, action string) (bool, error) {
	var owner, deviceID, gatewayID, purpose, host string
	err := a.db.QueryRowContext(ctx, `SELECT COALESCE(s.user_id::text,''),COALESCE(s.device_id::text,''),g.gateway_id,COALESCE(s.access_action,''),host(s.target_host) FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id WHERE s.id::text=$1`, sessionID).Scan(&owner, &deviceID, &gatewayID, &purpose, &host)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if owner == "" || owner != userID {
		return false, nil
	}
	// A host-trust confirmation is a separate security-management permission;
	// every transport operation must also match the saved connection purpose.
	if action != "ssh.hosttrust.manage" && !sessionActionCompatible(purpose, action) {
		return false, nil
	}
	var allowed bool
	if deviceID != "" {
		allowed, err = a.tenantDeviceAllowed(ctx, userID, deviceID, action)
	} else {
		allowed, err = a.tenantGatewayAllowed(ctx, userID, gatewayID, action)
	}
	if err != nil || !allowed {
		return allowed, err
	}
	// Gateway-self terminal connections retain their distinct entry gate for
	// their entire lifetime; arbitrary temporary gateway SSH does not inherit it.
	if deviceID == "" && host == "127.0.0.1" && (purpose == "ssh_terminal" || purpose == "sftp_list") {
		return a.tenantGatewayAllowed(ctx, userID, gatewayID, "gateway.ssh")
	}
	return true, nil
}

// revokeUnauthorizedOrganizationSessions applies the saved business purpose
// and owner gate after tenant authorization changes.
func (a *app) revokeUnauthorizedOrganizationSessions(ctx context.Context, organizationID string) error {
	if a.db == nil || organizationID == "" {
		return nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT rs.id::text,COALESCE(rs.user_id::text,''),COALESCE(rs.access_action,'') FROM remote_sessions rs JOIN gateways g ON g.id=rs.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE c.school_id::text=$1 AND rs.status IN ('created','active')`, organizationID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var rejected []string
	for rows.Next() {
		var id, userID, action string
		if err := rows.Scan(&id, &userID, &action); err != nil {
			return err
		}
		allowed, gateErr := a.tenantSessionBusinessAllowed(ctx, userID, id, action)
		if gateErr != nil {
			return gateErr
		}
		if !allowed {
			rejected = append(rejected, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range rejected {
		result, err := a.db.ExecContext(ctx, `UPDATE remote_sessions SET status='closed',last_active_at=now(),ended_at=now() WHERE id::text=$1 AND status IN ('created','active')`, id)
		if err != nil {
			return err
		}
		if changed, _ := result.RowsAffected(); changed != 0 {
			a.sessionMu.Lock()
			a.cancelSessionLocked(id)
			a.sessionMu.Unlock()
		}
	}
	return nil
}

// tenantHistoricalAuditAllowed intentionally does not require the historical
// school or department to remain active.  Audit rows carry their original
// school/canteen snapshot, so a soft delete cannot make an operator lose the
// evidence they were entitled to read, nor can a later gateway rebind move it.
func (a *app) tenantHistoricalAuditAllowed(ctx context.Context, userID, organizationID, departmentID string) (bool, error) {
	if a.db == nil || userID == "" || organizationID == "" {
		return false, nil
	}
	var allowed bool
	err := a.db.QueryRowContext(ctx, `WITH RECURSIVE member AS (
 SELECT m.id,m.department_id FROM organization_memberships m JOIN users u ON u.id=m.user_id
 WHERE m.user_id::text=$1 AND m.school_id::text=$2 AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL
), descendants AS (
 SELECT department_id id FROM member WHERE department_id IS NOT NULL
 UNION ALL SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id
), platform AS (SELECT EXISTS(SELECT 1 FROM users WHERE id::text=$1 AND platform_admin AND NOT disabled AND deleted_at IS NULL) ok),
org_admin AS (SELECT EXISTS(SELECT 1 FROM member m JOIN organization_membership_roles mr ON mr.membership_id=m.id JOIN organization_roles r ON r.id=mr.role_id WHERE r.system_key='org_admin' AND r.state='active' AND r.deleted_at IS NULL) ok),
grants AS (SELECT p.scope FROM member m JOIN organization_membership_roles mr ON mr.membership_id=m.id JOIN organization_roles r ON r.id=mr.role_id AND r.school_id::text=$2 AND r.state='active' AND r.deleted_at IS NULL JOIN organization_role_permissions p ON p.role_id=r.id AND p.action='audit.read')
SELECT (SELECT ok FROM platform) OR (SELECT ok FROM org_admin) OR EXISTS(SELECT 1 FROM grants WHERE scope='organization' OR (scope='self_department' AND EXISTS(SELECT 1 FROM member WHERE department_id::text=$3)) OR (scope='subtree' AND EXISTS(SELECT 1 FROM descendants WHERE id::text=$3)))`, userID, organizationID, departmentID).Scan(&allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return allowed, err
}

func (a *app) requireTenantOrganizationAdmin(w http.ResponseWriter, r *http.Request, organizationID string) bool {
	if !a.auth(w, r) {
		return false
	}
	ok, err := a.tenantOperationAllowed(r.Context(), principal(r).UserID, organizationID, "", "organization.manage")
	if err != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return false
	}
	if !ok {
		http.Error(w, "organization administrator role required", 403)
		return false
	}
	return true
}
