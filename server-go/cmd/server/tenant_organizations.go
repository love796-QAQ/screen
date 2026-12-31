package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

type tenantOrganizationRequest struct {
	Name  string  `json:"name"`
	State *string `json:"state"`
}

func (a *app) tenantOrganizationDetail(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method == http.MethodDelete {
		a.tenantTrashOrganization(w, r, id, false)
		return
	}
	if r.Method != http.MethodPatch {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body tenantOrganizationRequest
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if body.State != nil && *body.State != "active" && *body.State != "suspended" {
		http.Error(w, "invalid organization state", 400)
		return
	}
	if !a.auth(w, r) {
		return
	}
	ctx := r.Context()
	platform, err := a.platformAdminPrincipal(ctx, principal(r))
	if err != nil {
		http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
		return
	}
	// Only this edit endpoint allows platform admins to rename suspended organizations.
	if !platform {
		if body.State != nil {
			http.Error(w, "platform administrator role required", http.StatusForbidden)
			return
		}
		if !a.authorizeOrganizationManagement(w, r, id) {
			return
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "organization update unavailable", 503)
		return
	}
	defer tx.Rollback()
	stateChanged := false
	if body.State != nil {
		if err := lockTenantStructure(ctx, tx); err != nil {
			http.Error(w, "organization update unavailable", 503)
			return
		}
		var suspended bool
		err = tx.QueryRowContext(ctx, `SELECT suspended_at IS NOT NULL FROM schools WHERE id::text=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&suspended)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "organization update unavailable", 503)
			return
		}
		stateChanged = suspended != (*body.State == "suspended")
	}
	var savedState string
	err = tx.QueryRowContext(ctx, `UPDATE schools SET name=CASE WHEN $2='' THEN name ELSE $2 END,
		suspended_at=CASE WHEN $3::text='suspended' THEN COALESCE(suspended_at, now()) WHEN $3::text='active' THEN NULL ELSE suspended_at END
		WHERE id::text=$1 AND deleted_at IS NULL AND (suspended_at IS NULL OR $4)
		RETURNING name,CASE WHEN suspended_at IS NULL THEN 'active' ELSE 'suspended' END`, id, name, body.State, platform).Scan(&name, &savedState)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "organization update failed", 503)
		return
	}
	if stateChanged && *body.State == "suspended" {
		if err := retireGatewayBindings(ctx, tx, withdrawGatewayRoutes, schoolBindings, id); err != nil {
			managementError(w, "网关路由未能全部撤回，组织更改未保存。请检查 Headscale 和网关绑定后重试。", http.StatusServiceUnavailable)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "organization update failed", 503)
		return
	}
	if stateChanged {
		a.wakeHeadscaleClientPolicy()
		err := errors.Join(a.revokeUnauthorizedOrganizationSessions(ctx, id), a.scheduleTenantHeadscaleRefresh(ctx, id, ""))
		if err != nil {
			tenantAccessRefreshFailed(w, "组织")
			return
		}
	}
	jsonOut(w, map[string]any{"id": id, "name": name, "state": savedState})
}

func tenantAccessRefreshFailed(w http.ResponseWriter, target string) {
	tenantJSONStatus(w, http.StatusServiceUnavailable, map[string]string{
		"code":  "access_refresh_failed",
		"error": target + "更改已保存，权限刷新未全部完成。请核对现有会话和网关访问状态。",
	})
}

type tenantDepartmentRequest struct {
	Name      string  `json:"name"`
	ParentID  *string `json:"parentId"`
	State     *string `json:"state"`
	SortOrder *int    `json:"sortOrder"`
}
type tenantRoleRequest struct {
	Name           string                 `json:"name"`
	Permissions    []tenantRolePermission `json:"permissions"`
	DefaultScope   *string                `json:"defaultScope"`
	ScopeOverrides *[]string              `json:"scopeOverrides"`
}

func (a *app) requireTenantPlatformAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !a.auth(w, r) {
		return false
	}
	if a.db == nil {
		http.Error(w, "tenant authorization pending", http.StatusServiceUnavailable)
		return false
	}
	if ok, err := a.platformAdminPrincipal(r.Context(), principal(r)); err != nil || !ok {
		http.Error(w, "platform administrator role required", http.StatusForbidden)
		return false
	}
	return true
}

func (a *app) tenantOrganizations(w http.ResponseWriter, r *http.Request) {
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,name,CASE WHEN deleted_at IS NOT NULL THEN 'trashed' WHEN suspended_at IS NOT NULL THEN 'suspended' ELSE 'active' END FROM schools ORDER BY created_at DESC`)
		if err != nil {
			http.Error(w, "organizations unavailable", 503)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, name, state string
			if rows.Scan(&id, &name, &state) == nil {
				out = append(out, map[string]any{"id": id, "name": name, "state": state, "active": false})
			}
		}
		jsonOut(w, out)
	case http.MethodPost:
		var body tenantOrganizationRequest
		if !decodeManagementJSON(w, r, &body) || strings.TrimSpace(body.Name) == "" {
			http.Error(w, "organization name is required", 400)
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, "organization could not be created", http.StatusServiceUnavailable)
			return
		}
		defer tx.Rollback()
		var id string
		if err := tx.QueryRowContext(r.Context(), `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, strings.TrimSpace(body.Name)).Scan(&id); err != nil {
			http.Error(w, "organization could not be created", 409)
			return
		}
		// New organizations must be usable immediately; migration 023 seeds
		// historical rows only and therefore cannot cover future inserts.
		for _, role := range []struct {
			name, key string
			actions   []string
		}{
			{"Organization administrator", "org_admin", nil},
			{"Operator", "operator", []string{"organization.read", "department.read", "gateway.read", "gateway.scan", "gateway.diagnose", "gateway.ssh", "device.read", "terminal.read", "web_request", "ssh_terminal", "sftp_list", "sftp_download", "sftp_download_zip", "sftp_upload", "audit.read"}},
			{"Read only", "readonly", []string{"organization.read", "department.read", "gateway.read", "device.read", "audit.read"}},
		} {
			var roleID string
			if err := tx.QueryRowContext(r.Context(), `INSERT INTO organization_roles(school_id,name,system_key) VALUES($1::uuid,$2,$3) RETURNING id::text`, id, role.name, role.key).Scan(&roleID); err != nil {
				http.Error(w, "organization roles could not be created", http.StatusServiceUnavailable)
				return
			}
			for _, action := range role.actions {
				if _, err := tx.ExecContext(r.Context(), `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,$2,'subtree')`, roleID, action); err != nil {
					http.Error(w, "organization role permissions could not be created", http.StatusServiceUnavailable)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "organization could not be created", http.StatusServiceUnavailable)
			return
		}
		jsonOut(w, map[string]any{"id": id, "name": strings.TrimSpace(body.Name), "state": "active", "active": false})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

// tenantOrganizationDirectory is a navigation-only directory.  Unlike the
// organization management endpoint, a normal member sees only organizations
// with an active membership.  Listing a name here never grants a resource
// action; gateway, device, session, and audit access remains tenant-scoped.
func (a *app) tenantOrganizationDirectory(w http.ResponseWriter, r *http.Request) {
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
		http.Error(w, "organization directory unavailable", http.StatusServiceUnavailable)
		return
	}
	query := `SELECT s.id::text,s.name FROM schools s WHERE s.deleted_at IS NULL AND s.suspended_at IS NULL`
	args := []any{}
	if platformAdmin {
		// These are directory-card summaries, not a resource listing.  Keeping
		// them in the directory query avoids per-organization requests in the
		// platform workspace and excludes soft-deleted records at the source.
		// Suspended organizations stay visible to platform administrators so the
		// management page can re-activate them; active organizations sort first
		// so default organization selection never lands on a suspended tenant.
		query = `SELECT s.id::text,s.name,CASE WHEN s.suspended_at IS NULL THEN 'active' ELSE 'suspended' END,
			(SELECT count(*) FROM canteens c WHERE c.school_id=s.id AND c.deleted_at IS NULL),
			(SELECT count(*) FROM organization_memberships m WHERE m.school_id=s.id AND m.deleted_at IS NULL AND m.state='active'),
			(SELECT count(*) FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE c.school_id=s.id AND c.deleted_at IS NULL AND g.deleted_at IS NULL)
			FROM schools s WHERE s.deleted_at IS NULL ORDER BY (s.suspended_at IS NOT NULL), s.created_at DESC`
	} else {
		query += ` AND EXISTS(SELECT 1 FROM organization_memberships m JOIN users u ON u.id=m.user_id WHERE m.school_id=s.id AND m.user_id::text=$1 AND m.state='active' AND m.deleted_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL)`
		args = append(args, p.UserID)
		query += ` ORDER BY s.created_at DESC`
	}
	rows, err := a.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		http.Error(w, "organization directory unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name string
		item := map[string]any{}
		if platformAdmin {
			var state string
			var departments, members, gateways int
			if err := rows.Scan(&id, &name, &state, &departments, &members, &gateways); err != nil {
				continue
			}
			item["state"] = state
			item["active"] = state == "active"
			item["departmentCount"] = departments
			item["memberCount"] = members
			item["gatewayCount"] = gateways
		} else if err := rows.Scan(&id, &name); err != nil {
			continue
		}
		item["id"], item["name"] = id, name
		out = append(out, item)
	}
	jsonOut(w, out)
}

func (a *app) tenantDepartments(w http.ResponseWriter, r *http.Request, organizationID string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// The management tree is the active directory.  Trashed departments are
		// deliberately exposed only through the separate trash endpoint, so a
		// soft-deleted row can never occupy both views after a refresh.
		rows, err := a.db.QueryContext(r.Context(), `SELECT c.id::text,c.name,COALESCE(c.parent_id::text,''),c.state,c.sort_order,`+activeDepartmentSQL+`
			FROM canteens c WHERE c.school_id=$1::uuid AND c.deleted_at IS NULL AND c.state IN ('active','suspended') ORDER BY c.sort_order,c.created_at`, organizationID)
		if err != nil {
			http.Error(w, "departments unavailable", 503)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, name, parent, state string
			var sort int
			var active bool
			if err := rows.Scan(&id, &name, &parent, &state, &sort, &active); err != nil {
				http.Error(w, "departments unavailable", 503)
				return
			}
			item := map[string]any{"id": id, "organizationId": organizationID, "name": name, "state": state, "sortOrder": sort, "effectiveActive": active}
			if parent != "" {
				item["parentId"] = parent
			}
			out = append(out, item)
		}
		if rows.Err() != nil {
			http.Error(w, "departments unavailable", 503)
			return
		}
		jsonOut(w, out)
	case http.MethodPost:
		var body tenantDepartmentRequest
		if !decodeManagementJSON(w, r, &body) || strings.TrimSpace(body.Name) == "" {
			http.Error(w, "department name is required", 400)
			return
		}
		if !a.tenantParentAllowed(w, r, organizationID, body.ParentID, "") {
			return
		}
		var id string
		sort := 0
		if body.SortOrder != nil {
			sort = *body.SortOrder
		}
		if err := a.db.QueryRowContext(r.Context(), `INSERT INTO canteens(school_id,name,parent_id,sort_order) VALUES($1::uuid,$2,NULLIF($3,'')::uuid,$4) RETURNING id::text`, organizationID, strings.TrimSpace(body.Name), optionalID(body.ParentID), sort).Scan(&id); err != nil {
			http.Error(w, "department could not be created", 400)
			return
		}
		jsonOut(w, map[string]any{"id": id, "organizationId": organizationID, "name": strings.TrimSpace(body.Name), "parentId": body.ParentID, "state": "active", "sortOrder": sort})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func validTenantScope(scope tenantScope) bool {
	return scope == tenantScopeSelfDepartment || scope == tenantScopeSubtree || scope == tenantScopeOrganization
}

func roleScopeMetadata(body tenantRoleRequest) (string, bool) {
	if body.DefaultScope == nil && body.ScopeOverrides == nil {
		return "[]", true
	}
	if body.DefaultScope == nil || !validTenantScope(tenantScope(*body.DefaultScope)) {
		return "", false
	}
	// A request that sets only defaultScope is a valid "no overrides" form;
	// treat a missing scopeOverrides as an empty list instead of dereferencing nil.
	overrides := []string{}
	if body.ScopeOverrides != nil {
		overrides = *body.ScopeOverrides
	}
	actions, seen := map[string]bool{}, map[string]bool{}
	for _, p := range body.Permissions {
		actions[p.Action] = true
	}
	for _, action := range overrides {
		if action == "" || seen[action] || !actions[action] {
			return "", false
		}
		seen[action] = true
	}
	for _, p := range body.Permissions {
		if !seen[p.Action] && string(p.Scope) != *body.DefaultScope {
			return "", false
		}
	}
	b, _ := json.Marshal(overrides)
	return string(b), true
}

func (a *app) tenantRoles(w http.ResponseWriter, r *http.Request, organizationID string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.QueryContext(r.Context(), `SELECT r.id::text,r.name,COALESCE(r.system_key,''),r.state,COALESCE(r.default_scope,''),COALESCE(r.scope_overrides::text,'[]'),COALESCE(p.action,''),COALESCE(p.scope,'') FROM organization_roles r LEFT JOIN organization_role_permissions p ON p.role_id=r.id WHERE r.school_id=$1::uuid AND r.deleted_at IS NULL ORDER BY r.name,p.action,p.scope`, organizationID)
		if err != nil {
			http.Error(w, "roles unavailable", 503)
			return
		}
		defer rows.Close()
		byID := map[string]map[string]any{}
		order := []string{}
		for rows.Next() {
			var id, name, key, state, defaultScope, overrides, action, scope string
			if rows.Scan(&id, &name, &key, &state, &defaultScope, &overrides, &action, &scope) != nil {
				continue
			}
			item := byID[id]
			if item == nil {
				item = map[string]any{"id": id, "organizationId": organizationID, "name": name, "systemKey": key, "state": state, "permissions": []map[string]string{}, "defaultScope": defaultScope, "scopeOverrides": json.RawMessage(overrides)}
				byID[id] = item
				order = append(order, id)
			}
			if action != "" {
				item["permissions"] = append(item["permissions"].([]map[string]string), map[string]string{"action": action, "scope": scope})
			}
		}
		out := make([]map[string]any, 0, len(order))
		for _, id := range order {
			out = append(out, byID[id])
		}
		jsonOut(w, out)
	case http.MethodPost:
		var body tenantRoleRequest
		if !decodeManagementJSON(w, r, &body) || strings.TrimSpace(body.Name) == "" {
			http.Error(w, "role name is required", 400)
			return
		}
		for _, p := range body.Permissions {
			if strings.TrimSpace(p.Action) == "" || !validTenantScope(p.Scope) {
				http.Error(w, "invalid role permission", 400)
				return
			}
		}
		metadata, ok := roleScopeMetadata(body)
		if !ok {
			http.Error(w, "invalid role scope metadata", 400)
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, "roles unavailable", 503)
			return
		}
		defer tx.Rollback()
		var id string
		if err = tx.QueryRowContext(r.Context(), `INSERT INTO organization_roles(school_id,name,default_scope,scope_overrides) VALUES($1::uuid,$2,$3,$4::jsonb) RETURNING id::text`, organizationID, strings.TrimSpace(body.Name), body.DefaultScope, metadata).Scan(&id); err != nil {
			http.Error(w, "role could not be created", 409)
			return
		}
		for _, p := range body.Permissions {
			if _, err = tx.ExecContext(r.Context(), `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,$2,$3)`, id, p.Action, p.Scope); err != nil {
				http.Error(w, "role permission failed", 400)
				return
			}
		}
		if err = tx.Commit(); err != nil {
			http.Error(w, "role could not be created", 503)
			return
		}
		jsonOut(w, map[string]any{"id": id, "organizationId": organizationID, "name": strings.TrimSpace(body.Name), "state": "active", "permissions": body.Permissions})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func optionalID(id *string) string {
	if id == nil {
		return ""
	}
	return strings.TrimSpace(*id)
}

func (a *app) tenantParentAllowed(w http.ResponseWriter, r *http.Request, orgID string, parentID *string, childID string) bool {
	parent := optionalID(parentID)
	if parent == "" {
		return true
	}
	var valid bool
	q := `SELECT EXISTS(SELECT 1 FROM canteens p WHERE p.id::text=$1 AND p.school_id::text=$2 AND p.deleted_at IS NULL AND p.state='active')`
	if err := a.db.QueryRowContext(r.Context(), q, parent, orgID).Scan(&valid); err != nil || !valid {
		http.Error(w, "parent department is unavailable", 400)
		return false
	}
	if childID != "" {
		var cycle bool
		err := a.db.QueryRowContext(r.Context(), `WITH RECURSIVE descendants AS (SELECT id FROM canteens WHERE id::text=$1 UNION ALL SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id) SELECT EXISTS(SELECT 1 FROM descendants WHERE id::text=$2)`, childID, parent).Scan(&cycle)
		if err != nil || cycle {
			http.Error(w, "department move would create a cycle", 400)
			return false
		}
	}
	return true
}

// tenantParentAllowedTx applies the same organization and cycle rules while a
// department update holds the tenant structure lock. Keeping this check in the
// transaction prevents a concurrent trash/bind from changing the tree between
// validation and the update.
func tenantParentAllowedTx(ctx context.Context, tx *sql.Tx, orgID string, parentID *string, childID string) (bool, error) {
	parent := optionalID(parentID)
	if parent == "" {
		return true, nil
	}
	var valid bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM canteens p WHERE p.id::text=$1 AND p.school_id::text=$2 AND p.deleted_at IS NULL AND p.state='active' FOR KEY SHARE)`, parent, orgID).Scan(&valid); err != nil {
		return false, err
	}
	if !valid {
		return false, nil
	}
	if childID == "" {
		return true, nil
	}
	var cycle bool
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE descendants AS (SELECT id FROM canteens WHERE id::text=$1 UNION ALL SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id) SELECT EXISTS(SELECT 1 FROM descendants WHERE id::text=$2)`, childID, parent).Scan(&cycle)
	if err != nil {
		return false, err
	}
	return !cycle, nil
}

func (a *app) tenantDepartmentDetail(w http.ResponseWriter, r *http.Request, id string, restore bool) {
	if !a.auth(w, r) || a.db == nil {
		return
	}
	var organizationID string
	if err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id::text=$1`, id).Scan(&organizationID); err != nil {
		http.NotFound(w, r)
		return
	}
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	if restore {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		if err := a.tenantRestoreDepartmentTree(r.Context(), organizationID, id); err != nil {
			if err == sql.ErrNoRows {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "department restore failed", 503)
			return
		}
		a.wakeHeadscaleClientPolicy()
		if err := a.revokeUnauthorizedOrganizationSessions(r.Context(), organizationID); err != nil {
			http.Error(w, "department restored but session revocation failed", 503)
			return
		}
		jsonOut(w, map[string]any{"id": id, "state": "active"})
		return
	}
	if r.Method == http.MethodDelete {
		if err := a.tenantTrashDepartmentTree(r.Context(), organizationID, id, principal(r).UserID); err != nil {
			if err == sql.ErrNoRows {
				http.NotFound(w, r)
				return
			}
			if errors.Is(err, errDepartmentTreeHasBoundGateway) {
				http.Error(w, "该部门或下级部门仍绑定网关，请先解绑或转移网关，再删除部门", http.StatusConflict)
				return
			}
			http.Error(w, "department trash failed", 503)
			return
		}
		a.wakeHeadscaleClientPolicy()
		if err := a.revokeUnauthorizedOrganizationSessions(r.Context(), organizationID); err != nil {
			http.Error(w, "department trashed but session revocation failed", 503)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPatch {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body tenantDepartmentRequest
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	if body.State != nil && *body.State != "active" && *body.State != "suspended" {
		http.Error(w, "invalid department state", 400)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "department update unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if err = lockTenantStructure(r.Context(), tx); err != nil {
		http.Error(w, "department update unavailable", http.StatusServiceUnavailable)
		return
	}
	var orgID string
	var wasActive, active bool
	if err = tx.QueryRowContext(r.Context(), `SELECT c.school_id::text,`+activeDepartmentSQL+` FROM canteens c WHERE c.id::text=$1 AND c.deleted_at IS NULL AND c.state IN ('active','suspended') FOR UPDATE`, id).Scan(&orgID, &wasActive); err != nil {
		http.NotFound(w, r)
		return
	}
	if body.ParentID != nil {
		valid, parentErr := tenantParentAllowedTx(r.Context(), tx, orgID, body.ParentID, id)
		if parentErr != nil {
			http.Error(w, "department update unavailable", http.StatusServiceUnavailable)
			return
		}
		if !valid {
			http.Error(w, "parent department is unavailable or would create a cycle", http.StatusConflict)
			return
		}
	}
	name := strings.TrimSpace(body.Name)
	err = tx.QueryRowContext(r.Context(), `UPDATE canteens c SET name=CASE WHEN $2='' THEN name ELSE $2 END,parent_id=CASE WHEN $3 THEN NULLIF($4,'')::uuid ELSE parent_id END,state=COALESCE($5,state),sort_order=COALESCE($6,sort_order) WHERE id::text=$1 AND deleted_at IS NULL AND state IN ('active','suspended') RETURNING `+activeDepartmentSQL, id, name, body.ParentID != nil, optionalID(body.ParentID), body.State, body.SortOrder).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "department changed while updating", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "department update failed", 503)
		return
	}
	if wasActive && !active {
		if err := retireGatewayBindings(r.Context(), tx, withdrawGatewayRoutes, tenantGatewayScope, orgID, id); err != nil {
			managementError(w, "网关路由未能全部撤回，部门更改未保存。请检查 Headscale 和网关绑定后重试。", http.StatusServiceUnavailable)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "department update failed", http.StatusServiceUnavailable)
		return
	}
	if wasActive != active || body.ParentID != nil {
		a.wakeHeadscaleClientPolicy()
	}
	err = a.revokeUnauthorizedOrganizationSessions(r.Context(), orgID)
	if wasActive != active {
		err = errors.Join(err, a.scheduleTenantHeadscaleRefresh(r.Context(), orgID, id))
	}
	if err != nil {
		tenantAccessRefreshFailed(w, "部门")
		return
	}
	jsonOut(w, map[string]any{"id": id, "organizationId": orgID})
}

func (a *app) tenantRoleDetail(w http.ResponseWriter, r *http.Request, organizationID, id string) {
	if !a.requireTenantOrganizationAdmin(w, r, organizationID) {
		return
	}
	if r.Method != http.MethodPatch && r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var systemKey string
	if err := a.db.QueryRowContext(r.Context(), `SELECT COALESCE(system_key,'') FROM organization_roles WHERE id::text=$1 AND school_id::text=$2 AND deleted_at IS NULL`, id, organizationID).Scan(&systemKey); err != nil {
		http.NotFound(w, r)
		return
	}
	// The membership handler relies on this immutable key to protect the last
	// org administrator.  Deleting or suspending the role would bypass it.
	if systemKey == "org_admin" {
		http.Error(w, "built-in organization administrator role cannot be changed", http.StatusConflict)
		return
	}
	if r.Method == http.MethodDelete {
		res, err := a.db.ExecContext(r.Context(), `UPDATE organization_roles SET state='trashed',deleted_at=now() WHERE id::text=$1 AND school_id::text=$2 AND deleted_at IS NULL`, id, organizationID)
		if err != nil {
			http.Error(w, "role delete failed", 503)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			http.NotFound(w, r)
			return
		}
		if err := a.revokeUnauthorizedOrganizationSessions(r.Context(), organizationID); err != nil {
			http.Error(w, "role deleted but session revocation failed", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var body tenantRoleRequest
	if !decodeManagementJSON(w, r, &body) || strings.TrimSpace(body.Name) == "" {
		http.Error(w, "role name is required", 400)
		return
	}
	for _, p := range body.Permissions {
		if strings.TrimSpace(p.Action) == "" || !validTenantScope(p.Scope) {
			http.Error(w, "invalid role permission", 400)
			return
		}
	}
	metadata, ok := roleScopeMetadata(body)
	if !ok {
		http.Error(w, "invalid role scope metadata", 400)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "roles unavailable", 503)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `UPDATE organization_roles SET name=$3,default_scope=CASE WHEN $4 THEN $5 ELSE NULL END,scope_overrides=CASE WHEN $4 THEN $6::jsonb ELSE '[]'::jsonb END WHERE id::text=$1 AND school_id::text=$2`, id, organizationID, strings.TrimSpace(body.Name), body.DefaultScope != nil && body.ScopeOverrides != nil, body.DefaultScope, metadata); err != nil {
		http.Error(w, "role update failed", 409)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `DELETE FROM organization_role_permissions WHERE role_id=$1::uuid`, id); err != nil {
		http.Error(w, "role update failed", 503)
		return
	}
	for _, p := range body.Permissions {
		if _, err = tx.ExecContext(r.Context(), `INSERT INTO organization_role_permissions(role_id,action,scope) VALUES($1::uuid,$2,$3)`, id, p.Action, p.Scope); err != nil {
			http.Error(w, "role update failed", 400)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "role update failed", 503)
		return
	}
	if err := a.revokeUnauthorizedOrganizationSessions(r.Context(), organizationID); err != nil {
		http.Error(w, "role updated but session revocation failed", http.StatusServiceUnavailable)
		return
	}
	jsonOut(w, map[string]any{"id": id, "organizationId": organizationID, "name": strings.TrimSpace(body.Name), "permissions": body.Permissions})
}
