package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// tenantMemberRequest intentionally references an existing global user.  A
// membership never owns the user account, so organization administrators
// cannot accidentally alter a user's global disabled state.
type tenantMemberRequest struct {
	UserID              string   `json:"userId"`
	DepartmentID        *string  `json:"departmentId"`
	RoleIDs             []string `json:"roleIds"`
	AccessDepartmentIDs []string `json:"accessDepartmentIds"`
}

// Raw fields let PATCH distinguish an omitted field from JSON null.  In
// particular, departmentId:null clears a member's primary department and an
// empty roleIds array deliberately removes all roles.
type tenantMemberPatchRequest struct {
	DepartmentID        json.RawMessage `json:"departmentId"`
	State               *string         `json:"state"`
	RoleIDs             json.RawMessage `json:"roleIds"`
	AccessDepartmentIDs json.RawMessage `json:"accessDepartmentIds"`
}

// tenantMemberPasswordResetRequest is deliberately separate from a membership
// PATCH: a password belongs to the global account, not an organization role.
type tenantMemberPasswordResetRequest struct {
	Password string `json:"password"`
}

type tenantCreateMemberAccountRequest struct {
	Username            string   `json:"username"`
	DisplayName         string   `json:"displayName"`
	Password            string   `json:"password"`
	DepartmentID        *string  `json:"departmentId"`
	RoleIDs             []string `json:"roleIds"`
	AccessDepartmentIDs []string `json:"accessDepartmentIds"`
}

// tenantMyRoleSummary exposes only the caller's active membership roles in one
// organization.  It is intentionally separate from the administrator-only
// member directory: a label in the top bar must not disclose other members.
func (a *app) tenantMyRoleSummary(w http.ResponseWriter, r *http.Request, organizationID string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.auth(w, r) || a.db == nil {
		return
	}
	p := principal(r)
	var platformAdmin bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1 AND auth_version=$2`, p.UserID, p.Version).Scan(&platformAdmin); err != nil {
		http.Error(w, "role summary unavailable", http.StatusServiceUnavailable)
		return
	}
	if platformAdmin {
		jsonOut(w, map[string]any{"platformAdmin": true, "roles": []map[string]string{}})
		return
	}
	// Report granted action/scope pairs together. A department restriction
	// continues to cap organization-wide grants; this is not a target ACL.
	var roles, grants, roots json.RawMessage
	var department string
	err := a.db.QueryRowContext(r.Context(), `
 WITH member AS (
    SELECT m.id,m.school_id,m.department_id,m.access_department_ids
    FROM organization_memberships m
    JOIN schools s ON s.id=m.school_id AND s.deleted_at IS NULL AND s.suspended_at IS NULL
    JOIN users u ON u.id=m.user_id AND NOT u.disabled AND u.deleted_at IS NULL AND u.auth_version=$3
    WHERE m.user_id::text=$1 AND m.school_id::text=$2 AND m.state='active' AND m.deleted_at IS NULL
 ), active_roles AS (
    SELECT r.id,r.name,COALESCE(r.system_key,'') AS key FROM member m
    JOIN organization_membership_roles mr ON mr.membership_id=m.id
    JOIN organization_roles r ON r.id=mr.role_id AND r.school_id=m.school_id AND r.state='active' AND r.deleted_at IS NULL
 ), grants AS (
    SELECT DISTINCT p.action,p.scope FROM active_roles r JOIN organization_role_permissions p ON p.role_id=r.id
 )
 SELECT COALESCE((SELECT json_agg(json_build_object('id',id,'name',name,'systemKey',key) ORDER BY name,id) FROM active_roles),'[]'),
 COALESCE((SELECT json_agg(g ORDER BY action,scope) FROM grants g),'[]'),
 COALESCE(department_id::text,''),COALESCE(to_json(access_department_ids),'null'::json)
 FROM member`, p.UserID, organizationID, p.Version).Scan(&roles, &grants, &department, &roots)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "organization membership required", http.StatusForbidden)
		return
	}
	if err != nil {
		managementQueryError(w, err)
		return
	}
	jsonOut(w, map[string]any{"platformAdmin": false, "roles": roles, "permissionGrants": grants, "departmentId": department, "accessDepartmentIds": roots})
}

// tenantCreateMemberAccount creates a fresh global operator and its first
// organization relationship as one transaction. It never accepts a user ID,
// so an organization administrator cannot adopt or alter an existing global
// account (including one belonging to another organization).
func (a *app) tenantCreateMemberAccount(w http.ResponseWriter, r *http.Request, organizationID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	var body tenantCreateMemberAccountRequest
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	body.DisplayName = strings.TrimSpace(body.DisplayName)
	if body.DisplayName == "" {
		body.DisplayName = body.Username
	}
	if !validUsername(body.Username) || len(body.DisplayName) > 120 || strings.IndexFunc(body.DisplayName, unicode.IsControl) >= 0 || !validNewPassword(body.Password) || !tenantUniqueIDs(body.RoleIDs) {
		http.Error(w, "invalid username, password, or roles", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	body.Password = ""
	if err != nil {
		http.Error(w, "account unavailable", http.StatusServiceUnavailable)
		return
	}
	departmentID := optionalID(body.DepartmentID)
	tx, err := a.beginMemberAssignment(r.Context())
	if err != nil {
		http.Error(w, "account unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var userID string
	if err = tx.QueryRowContext(r.Context(), `INSERT INTO users(username,display_name,password_hash,role) VALUES($1,$2,$3,'operator') RETURNING id::text`, body.Username, body.DisplayName, string(hash)).Scan(&userID); err != nil {
		http.Error(w, "username already exists", http.StatusConflict)
		return
	}
	if !tenantMemberTargetsValid(r, tx, organizationID, userID, departmentID, body.RoleIDs) {
		http.Error(w, "department or role unavailable in this organization", http.StatusBadRequest)
		return
	}
	var membershipID string
	if err = tx.QueryRowContext(r.Context(), `INSERT INTO organization_memberships(user_id,school_id,department_id,state) VALUES($1::uuid,$2::uuid,NULLIF($3,'')::uuid,'active') RETURNING id::text`, userID, organizationID, departmentID).Scan(&membershipID); err != nil {
		http.Error(w, "membership could not be created", http.StatusServiceUnavailable)
		return
	}
	if !tenantSetMemberAccessDepartments(r, tx, membershipID, organizationID, body.AccessDepartmentIDs, body.RoleIDs, nil) {
		http.Error(w, "invalid member access departments or roles", http.StatusBadRequest)
		return
	}
	if !tenantReplaceMemberRoles(r, tx, membershipID, body.RoleIDs) {
		http.Error(w, "member roles could not be assigned", http.StatusServiceUnavailable)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "account could not be created", http.StatusServiceUnavailable)
		return
	}
	roles := a.tenantMemberRoleViews(r, body.RoleIDs)
	tenantJSONStatus(w, http.StatusCreated, map[string]any{"userId": userID, "username": body.Username, "displayName": body.DisplayName, "organizationId": organizationID, "departmentId": nullableTenantID(departmentID), "accessDepartmentIds": body.AccessDepartmentIDs, "state": "active", "roles": roles})
}

func (a *app) tenantMemberRoleViews(r *http.Request, roleIDs []string) []map[string]string {
	out := []map[string]string{}
	if len(roleIDs) == 0 {
		return out
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,name,COALESCE(system_key,'') FROM organization_roles WHERE id=ANY($1::uuid[]) ORDER BY name,id`, roleIDs)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, key string
		if rows.Scan(&id, &name, &key) == nil {
			out = append(out, map[string]string{"id": id, "name": name, "systemKey": key})
		}
	}
	return out
}

func (a *app) tenantMembers(w http.ResponseWriter, r *http.Request, organizationID string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		a.tenantMembersList(w, r, organizationID)
	case http.MethodPost:
		var body tenantMemberRequest
		if !decodeManagementJSON(w, r, &body) {
			return
		}
		body.UserID = strings.TrimSpace(body.UserID)
		if body.UserID == "" || !tenantUniqueIDs(body.RoleIDs) {
			http.Error(w, "user and unique role ids are required", http.StatusBadRequest)
			return
		}
		departmentID := optionalID(body.DepartmentID)
		if !a.tenantMemberCreateAllowed(w, r, organizationID, body.UserID) {
			return
		}
		if !a.tenantCreateMember(w, r, organizationID, body.UserID, departmentID, body.RoleIDs, body.AccessDepartmentIDs) {
			return
		}
		tenantJSONStatus(w, http.StatusCreated, map[string]any{"userId": body.UserID, "organizationId": organizationID, "departmentId": nullableTenantID(departmentID), "accessDepartmentIds": body.AccessDepartmentIDs, "state": "active", "roleIds": body.RoleIDs})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *app) tenantMembersList(w http.ResponseWriter, r *http.Request, organizationID string) {
	rows, err := a.db.QueryContext(r.Context(), `
SELECT m.user_id::text,u.username,COALESCE(NULLIF(u.display_name,''),u.username),COALESCE(m.department_id::text,''),m.state,COALESCE(to_json(m.access_department_ids),'null'::json),
       COALESCE(ro.id::text,''),COALESCE(ro.name,''),COALESCE(ro.system_key,'')
FROM organization_memberships m
JOIN users u ON u.id=m.user_id
LEFT JOIN organization_membership_roles mr ON mr.membership_id=m.id
LEFT JOIN organization_roles ro ON ro.id=mr.role_id AND ro.deleted_at IS NULL
WHERE m.school_id=$1::uuid AND m.deleted_at IS NULL AND u.deleted_at IS NULL
ORDER BY u.username,ro.name,ro.id`, organizationID)
	if err != nil {
		http.Error(w, "members unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	byUser := map[string]map[string]any{}
	order := []string{}
	for rows.Next() {
		var userID, username, displayName, departmentID, state, roleID, roleName, systemKey string
		var accessDepartmentsJSON json.RawMessage
		if err := rows.Scan(&userID, &username, &displayName, &departmentID, &state, &accessDepartmentsJSON, &roleID, &roleName, &systemKey); err != nil {
			http.Error(w, "members unavailable", http.StatusInternalServerError)
			return
		}
		item := byUser[userID]
		if item == nil {
			item = map[string]any{"userId": userID, "username": username, "displayName": displayName, "state": state, "accessDepartmentIds": accessDepartmentsJSON, "roles": []map[string]string{}}
			if departmentID != "" {
				item["departmentId"] = departmentID
			}
			byUser[userID] = item
			order = append(order, userID)
		}
		if roleID != "" {
			item["roles"] = append(item["roles"].([]map[string]string), map[string]string{"id": roleID, "name": roleName, "systemKey": systemKey})
		}
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "members unavailable", http.StatusInternalServerError)
		return
	}
	out := make([]map[string]any, 0, len(order))
	for _, userID := range order {
		out = append(out, byUser[userID])
	}
	jsonOut(w, out)
}

// Hold the department tree stable from assignment checks through commit.
func (a *app) beginMemberAssignment(ctx context.Context) (*sql.Tx, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared($1)`, tenantStructureLock); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (a *app) tenantCreateMember(w http.ResponseWriter, r *http.Request, organizationID, userID, departmentID string, roleIDs, accessDepartmentIDs []string) bool {
	tx, err := a.beginMemberAssignment(r.Context())
	if err != nil {
		http.Error(w, "members unavailable", http.StatusServiceUnavailable)
		return false
	}
	defer tx.Rollback()
	if !tenantMemberTargetsValid(r, tx, organizationID, userID, departmentID, roleIDs) {
		http.Error(w, "user, department, or role is unavailable in this organization", http.StatusBadRequest)
		return false
	}
	var membershipID string
	// (user_id, school_id) is unique across trashed rows too.  Revive a
	// previously deleted membership so removing a member is reversible; an
	// existing live membership still conflicts because the WHERE clause fails.
	err = tx.QueryRowContext(r.Context(), `INSERT INTO organization_memberships(user_id,school_id,department_id,state,deleted_at) VALUES($1::uuid,$2::uuid,NULLIF($3,'')::uuid,'active',NULL)
		ON CONFLICT (user_id,school_id) DO UPDATE SET state='active',deleted_at=NULL,trash_batch=NULL,department_id=EXCLUDED.department_id,updated_at=now()
		WHERE organization_memberships.deleted_at IS NOT NULL
		RETURNING id::text`, userID, organizationID, departmentID).Scan(&membershipID)
	if err != nil {
		http.Error(w, "membership already exists or could not be created", http.StatusConflict)
		return false
	}
	if !tenantSetMemberAccessDepartments(r, tx, membershipID, organizationID, accessDepartmentIDs, roleIDs, nil) {
		http.Error(w, "invalid member access departments or roles", http.StatusBadRequest)
		return false
	}
	if !tenantReplaceMemberRoles(r, tx, membershipID, roleIDs) {
		http.Error(w, "member roles could not be assigned", http.StatusInternalServerError)
		return false
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "member could not be created", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func (a *app) tenantMemberDetail(w http.ResponseWriter, r *http.Request, organizationID, userID string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var body tenantMemberPatchRequest
		if !decodeManagementJSON(w, r, &body) {
			return
		}
		a.tenantPatchMember(w, r, organizationID, userID, body)
	case http.MethodDelete:
		a.tenantDeleteMember(w, r, organizationID, userID)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// tenantResetMemberPassword lets a platform administrator reset a global
// account only after proving that account is a current member of this
// organization. Platform administrators themselves use their dedicated route.
func (a *app) tenantResetMemberPassword(w http.ResponseWriter, r *http.Request, organizationID, userID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) || a.db == nil {
		if a.db == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.Contains(userID, "/") {
		http.NotFound(w, r)
		return
	}
	var body tenantMemberPasswordResetRequest
	if !decodeManagementJSON(w, r, &body) || !validNewPassword(body.Password) {
		http.Error(w, "invalid password", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	body.Password = ""
	if err != nil {
		http.Error(w, "password could not be set", http.StatusBadRequest)
		return
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "member password reset unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(804617264)`); err != nil {
		http.Error(w, "member password reset unavailable", http.StatusServiceUnavailable)
		return
	}
	if !authorizeAdminTransaction(w, r, tx) {
		return
	}
	var platformAdmin bool
	err = tx.QueryRowContext(r.Context(), `SELECT u.platform_admin FROM organization_memberships m JOIN users u ON u.id=m.user_id WHERE m.user_id::text=$1 AND m.school_id::text=$2 AND m.deleted_at IS NULL AND u.deleted_at IS NULL FOR UPDATE`, userID, organizationID).Scan(&platformAdmin)
	if err != nil || platformAdmin {
		http.NotFound(w, r)
		return
	}
	p := principal(r)
	if _, err = tx.ExecContext(r.Context(), `UPDATE users SET password_hash=$2,auth_version=auth_version+1 WHERE id::text=$1 AND deleted_at IS NULL`, userID, string(hash)); err != nil {
		http.Error(w, "member password reset failed", http.StatusInternalServerError)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,school_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,$3::uuid,'member_password_reset','success','password_reset',now(),now())`, p.UserID, userID, organizationID); err != nil {
		http.Error(w, "audit unavailable", http.StatusInternalServerError)
		return
	}
	closed, err := revokeSessions(r.Context(), tx, userID, p.UserID, true, "")
	if err != nil || tx.Commit() != nil {
		http.Error(w, "member password reset failed", http.StatusInternalServerError)
		return
	}
	a.invalidateUserTokens(r.Context(), userID)
	for _, sid := range closed {
		a.cancelSessionLocked(sid)
	}
	jsonOut(w, map[string]any{"userId": userID, "organizationId": organizationID})
}

// Called after commit so no database locks are held while waiting for sessionMu.
func (a *app) cancelMemberSessions(ids []string) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	for _, id := range ids {
		a.cancelSessionLocked(id)
	}
}

func (a *app) tenantPatchMember(w http.ResponseWriter, r *http.Request, organizationID, userID string, body tenantMemberPatchRequest) {
	departmentID, departmentSet, ok := tenantOptionalPatchID(body.DepartmentID)
	if !ok || (body.State != nil && *body.State != "active" && *body.State != "suspended") {
		http.Error(w, "invalid member update", http.StatusBadRequest)
		return
	}
	roleIDs, rolesSet, ok := tenantPatchIDs(body.RoleIDs)
	if !ok || (rolesSet && !tenantUniqueIDs(roleIDs)) {
		http.Error(w, "invalid member roles", http.StatusBadRequest)
		return
	}
	tx, err := a.beginMemberAssignment(r.Context())
	if err != nil {
		http.Error(w, "members unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	// Serialize changes that could otherwise each observe a different
	// administrator and concurrently remove both of them.
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, organizationID); err != nil {
		http.Error(w, "member update unavailable", http.StatusServiceUnavailable)
		return
	}
	var membershipID, currentDepartment, currentState string
	var currentAccessDepartments []byte
	err = tx.QueryRowContext(r.Context(), `SELECT id::text,COALESCE(department_id::text,''),state,COALESCE(to_json(access_department_ids),'null'::json) FROM organization_memberships WHERE user_id::text=$1 AND school_id::text=$2 AND deleted_at IS NULL FOR UPDATE`, userID, organizationID).Scan(&membershipID, &currentDepartment, &currentState, &currentAccessDepartments)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "member update unavailable", http.StatusServiceUnavailable)
		return
	}
	if !departmentSet {
		departmentID = currentDepartment
	}
	if !rolesSet {
		roleIDs, err = tenantMemberRoleIDs(r, tx, membershipID)
		if err != nil {
			http.Error(w, "member roles unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	var previousAccess, accessDepartmentIDs []string
	if err := json.Unmarshal(currentAccessDepartments, &previousAccess); err != nil {
		http.Error(w, "member access departments unavailable", http.StatusServiceUnavailable)
		return
	}
	accessSet := len(body.AccessDepartmentIDs) != 0
	if !accessSet {
		accessDepartmentIDs = previousAccess
	} else if json.Unmarshal(body.AccessDepartmentIDs, &accessDepartmentIDs) != nil {
		http.Error(w, "invalid member access departments", http.StatusBadRequest)
		return
	}
	state := currentState
	if body.State != nil {
		state = *body.State
	}
	// A paused subtree must not prevent suspending a member or reducing their scope.
	newDepartment := departmentID
	if departmentID == currentDepartment {
		newDepartment = ""
	}
	if !tenantMemberTargetsValid(r, tx, organizationID, userID, newDepartment, roleIDs) {
		http.Error(w, "user, department, or role is unavailable in this organization", http.StatusBadRequest)
		return
	}
	if !tenantKeepsOrganizationAdmin(r, tx, organizationID, membershipID, state, roleIDs) {
		http.Error(w, "the last active organization administrator cannot be removed or suspended", http.StatusConflict)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE organization_memberships SET department_id=NULLIF($2,'')::uuid,state=$3,updated_at=now() WHERE id=$1::uuid`, membershipID, departmentID, state); err != nil {
		http.Error(w, "member update failed", http.StatusServiceUnavailable)
		return
	}
	if (accessSet || (rolesSet && accessDepartmentIDs != nil)) &&
		!tenantSetMemberAccessDepartments(r, tx, membershipID, organizationID, accessDepartmentIDs, roleIDs, previousAccess) {
		http.Error(w, "invalid member access departments or roles", http.StatusBadRequest)
		return
	}
	if rolesSet && !tenantReplaceMemberRoles(r, tx, membershipID, roleIDs) {
		http.Error(w, "member roles could not be assigned", http.StatusInternalServerError)
		return
	}
	closed, err := tenantRevokeMemberOrganizationSessions(r, tx, userID, organizationID)
	if err != nil || tx.Commit() != nil {
		http.Error(w, "member update failed", http.StatusServiceUnavailable)
		return
	}
	a.cancelMemberSessions(closed)
	jsonOut(w, map[string]any{"userId": userID, "organizationId": organizationID, "departmentId": nullableTenantID(departmentID), "state": state, "accessDepartmentIds": accessDepartmentIDs, "roleIds": roleIDs})
}

func (a *app) tenantDeleteMember(w http.ResponseWriter, r *http.Request, organizationID, userID string) {
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "members unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, organizationID); err != nil {
		http.Error(w, "member delete unavailable", http.StatusServiceUnavailable)
		return
	}
	var membershipID string
	err = tx.QueryRowContext(r.Context(), `SELECT id::text FROM organization_memberships WHERE user_id::text=$1 AND school_id::text=$2 AND deleted_at IS NULL FOR UPDATE`, userID, organizationID).Scan(&membershipID)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "member delete unavailable", http.StatusServiceUnavailable)
		return
	}
	if !tenantKeepsOrganizationAdmin(r, tx, organizationID, membershipID, "trashed", nil) {
		http.Error(w, "the last active organization administrator cannot be removed or suspended", http.StatusConflict)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE organization_memberships SET state='trashed',deleted_at=now(),updated_at=now() WHERE id=$1::uuid`, membershipID); err != nil {
		http.Error(w, "member delete failed", http.StatusServiceUnavailable)
		return
	}
	closed, err := tenantRevokeMemberOrganizationSessions(r, tx, userID, organizationID)
	if err != nil || tx.Commit() != nil {
		http.Error(w, "member delete failed", http.StatusServiceUnavailable)
		return
	}
	a.cancelMemberSessions(closed)
	w.WriteHeader(http.StatusNoContent)
}

func tenantMemberTargetsValid(r *http.Request, tx *sql.Tx, organizationID, userID, departmentID string, roleIDs []string) bool {
	var valid bool
	if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM schools WHERE id::text=$1 AND deleted_at IS NULL AND suspended_at IS NULL) AND EXISTS(SELECT 1 FROM users WHERE id::text=$2 AND NOT disabled AND deleted_at IS NULL)`, organizationID, userID).Scan(&valid); err != nil || !valid {
		return false
	}
	if departmentID != "" {
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM canteens c WHERE c.id::text=$1 AND c.school_id::text=$2 AND `+activeDepartmentSQL+`)`, departmentID, organizationID).Scan(&valid); err != nil || !valid {
			return false
		}
	}
	for _, roleID := range roleIDs {
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM organization_roles WHERE id::text=$1 AND school_id::text=$2 AND state='active' AND deleted_at IS NULL)`, roleID, organizationID).Scan(&valid); err != nil || !valid {
			return false
		}
	}
	return true
}

// An explicit scope caps every assigned role. Legacy organization administrators
// keep their existing shortcut and cannot be assigned a departmental scope.
func tenantSetMemberAccessDepartments(r *http.Request, tx *sql.Tx, membershipID, organizationID string, departmentIDs, roleIDs, previous []string) bool {
	if !tenantUniqueIDs(departmentIDs) {
		return false
	}
	ctx := r.Context()
	if departmentIDs != nil {
		var valid bool
		err := tx.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM canteens c WHERE c.school_id::text=$1 AND c.id::text=ANY($2::text[])
        AND ((`+activeDepartmentSQL+`) OR (c.deleted_at IS NULL AND c.id::text=ANY($4::text[]))))=cardinality($2::text[])
  AND NOT EXISTS(SELECT 1 FROM organization_roles WHERE id::text=ANY($3::text[]) AND system_key='org_admin')`,
			organizationID, departmentIDs, roleIDs, previous).Scan(&valid)
		if err != nil || !valid {
			return false
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE organization_memberships
SET access_department_ids=CASE WHEN $2::text[] IS NULL THEN NULL
    ELSE ARRAY(SELECT unnest($2::text[])::uuid) END WHERE id::text=$1`, membershipID, departmentIDs)
	return err == nil
}

func tenantReplaceMemberRoles(r *http.Request, tx *sql.Tx, membershipID string, roleIDs []string) bool {
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM organization_membership_roles WHERE membership_id=$1::uuid`, membershipID); err != nil {
		return false
	}
	for _, roleID := range roleIDs {
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO organization_membership_roles(membership_id,role_id) VALUES($1::uuid,$2::uuid)`, membershipID, roleID); err != nil {
			return false
		}
	}
	return true
}

func tenantMemberRoleIDs(r *http.Request, tx *sql.Tx, membershipID string) ([]string, error) {
	rows, err := tx.QueryContext(r.Context(), `SELECT role_id::text FROM organization_membership_roles WHERE membership_id=$1::uuid ORDER BY role_id`, membershipID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roleIDs := []string{}
	for rows.Next() {
		var roleID string
		if err := rows.Scan(&roleID); err != nil {
			return nil, err
		}
		roleIDs = append(roleIDs, roleID)
	}
	return roleIDs, rows.Err()
}

// The roles use a stable system key rather than a display name, so a renamed
// built-in role cannot accidentally defeat the last-admin safeguard.
func tenantKeepsOrganizationAdmin(r *http.Request, tx *sql.Tx, organizationID, membershipID, nextState string, nextRoleIDs []string) bool {
	var currentAdmin bool
	err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM organization_memberships m JOIN users u ON u.id=m.user_id JOIN schools s ON s.id=m.school_id JOIN organization_membership_roles mr ON mr.membership_id=m.id JOIN organization_roles ro ON ro.id=mr.role_id WHERE m.id=$1::uuid AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL AND s.deleted_at IS NULL AND s.suspended_at IS NULL AND m.access_department_ids IS NULL AND ro.school_id=m.school_id AND ro.system_key='org_admin' AND ro.state='active' AND ro.deleted_at IS NULL)`, membershipID).Scan(&currentAdmin)
	if err != nil || !currentAdmin {
		return err == nil
	}
	nextAdmin := nextState == "active"
	if nextRoleIDs != nil {
		nextAdmin = false
		for _, roleID := range nextRoleIDs {
			var isAdmin bool
			if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM organization_roles WHERE id::text=$1 AND school_id::text=$2 AND system_key='org_admin' AND state='active' AND deleted_at IS NULL)`, roleID, organizationID).Scan(&isAdmin); err != nil {
				return false
			}
			nextAdmin = nextAdmin || isAdmin
		}
	}
	if nextAdmin {
		return true
	}
	var others int
	err = tx.QueryRowContext(r.Context(), `SELECT count(DISTINCT m.id) FROM organization_memberships m JOIN users u ON u.id=m.user_id JOIN schools s ON s.id=m.school_id JOIN organization_membership_roles mr ON mr.membership_id=m.id JOIN organization_roles ro ON ro.id=mr.role_id WHERE m.school_id::text=$1 AND m.id<>$2::uuid AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL AND s.deleted_at IS NULL AND s.suspended_at IS NULL AND m.access_department_ids IS NULL AND ro.school_id=m.school_id AND ro.system_key='org_admin' AND ro.state='active' AND ro.deleted_at IS NULL`, organizationID, membershipID).Scan(&others)
	return err == nil && others > 0
}

func tenantOptionalPatchID(raw json.RawMessage) (string, bool, bool) {
	if len(raw) == 0 {
		return "", false, true
	}
	if string(raw) == "null" {
		return "", true, true
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false, false
	}
	value = strings.TrimSpace(value)
	return value, true, value != ""
}

func tenantPatchIDs(raw json.RawMessage) ([]string, bool, bool) {
	if len(raw) == 0 {
		return nil, false, true
	}
	var values []string
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return nil, false, false
	}
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	return values, true, true
}

func tenantUniqueIDs(values []string) bool {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return false
		}
		if _, exists := seen[value]; exists {
			return false
		}
		seen[value] = struct{}{}
	}
	return true
}

func nullableTenantID(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func tenantJSONStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// An organization administrator cannot turn an already cross-organization
// account into a member of a second organization.  Only a platform
// administrator may establish that relationship.  Trashed or suspended
// history does not block a fresh organization assignment.
func (a *app) tenantMemberCreateAllowed(w http.ResponseWriter, r *http.Request, organizationID, userID string) bool {
	var platform, elsewhere bool
	err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE id::text=$1 AND platform_admin AND NOT disabled AND deleted_at IS NULL), EXISTS(SELECT 1 FROM organization_memberships WHERE user_id::text=$2 AND school_id::text<>$3 AND state='active' AND deleted_at IS NULL)`, principal(r).UserID, userID, organizationID).Scan(&platform, &elsewhere)
	if err != nil {
		http.Error(w, "member authorization unavailable", http.StatusServiceUnavailable)
		return false
	}
	if !platform && elsewhere {
		http.Error(w, "organization administrators cannot add cross-organization users", http.StatusForbidden)
		return false
	}
	return true
}

// Membership changes may invalidate a user's active remote sessions.  Scope
// revocation is intentionally limited to the changed organization: a global
// user can keep independently authorized work in another organization.
func tenantRevokeMemberOrganizationSessions(r *http.Request, tx *sql.Tx, userID, organizationID string) ([]string, error) {
	rows, err := tx.QueryContext(r.Context(), `WITH ended AS (
 UPDATE remote_sessions s SET status='closed',last_active_at=now(),ended_at=now()
 FROM gateways g JOIN canteens c ON c.id=g.canteen_id
 WHERE s.gateway_id=g.id AND s.user_id::text=$1 AND c.school_id::text=$2
   AND s.status IN ('created','active')
 RETURNING s.id::text
) SELECT id FROM ended`, userID, organizationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
