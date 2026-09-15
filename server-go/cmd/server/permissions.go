package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

func (p loginSession) bootstrap() bool { return p.Role == "admin" }

func (a *app) me(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.auth(w, r) {
		p := principal(r)
		platformAdmin := false
		if a.db != nil {
			if err := a.db.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1 AND auth_version=$2`, p.UserID, p.Version).Scan(&platformAdmin); err != nil {
				http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		jsonOut(w, map[string]any{"userId": p.UserID, "username": p.Username, "role": p.Role, "platformAdmin": platformAdmin, "expiresAt": p.ExpiresAt})
	}
}

// activity is intentionally separate from ordinary authenticated requests.
// Background refresh, SSE and presence handlers authenticate normally but do
// not call this endpoint, so they cannot keep an abandoned browser logged in.
func (a *app) activity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.auth(w, r) {
		return
	}
	p, ok, err := a.touchLogin(r.Context(), principal(r))
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c, err := r.Cookie("remote_ops_session")
	if err != nil || c.Value == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	a.setOperatorCookie(w, r, c.Value, p.ExpiresAt)
	jsonOut(w, map[string]any{"expiresAt": p.ExpiresAt})
}

type userView struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"createdAt"`
}

// platformAdministratorView is intentionally narrower than userView.  The
// management UI needs to identify platform administrators, not enumerate
// global accounts or expose their legacy role metadata.
type platformAdministratorView struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	State       string `json:"state"`
	IsProtected bool   `json:"isProtected"`
}

type platformAdministratorCreateRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
}

type platformAdministratorUpdateRequest struct {
	DisplayName *string `json:"displayName"`
	Password    *string `json:"password"`
	Disabled    *bool   `json:"disabled"`
}

type userRequest struct {
	Username string  `json:"username"`
	Password *string `json:"password"`
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

type userPermissions struct {
	Schools  []string `json:"schools"`
	Canteens []string `json:"canteens"`
	Gateways []string `json:"gateways"`
	Devices  []string `json:"devices"`
}

func decodeManagementJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	var extra any
	if !errors.Is(d.Decode(&extra), io.EOF) {
		http.Error(w, "expected one JSON object", http.StatusBadRequest)
		return false
	}
	return true
}

// validNewPassword keeps bcrypt's 72-byte limit and requires all four
// character classes. There is deliberately no separate minimum length: the
// complexity rule is the configured password policy for this platform.
func validNewPassword(value string) bool {
	if value == "" || len(value) > 72 {
		return false
	}
	var upper, lower, digit, symbol bool
	for _, r := range value {
		switch {
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsLower(r):
			lower = true
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			symbol = true
		}
	}
	return upper && lower && digit && symbol
}

func validUsername(value string) bool {
	return value != "" && len(value) <= 64 && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (a *app) users(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet {
		rows, err := a.db.QueryContext(r.Context(), `SELECT id::text,username,role,disabled,created_at FROM users ORDER BY created_at,username`)
		if err != nil {
			http.Error(w, "users unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		out := []userView{}
		for rows.Next() {
			var u userView
			if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.Disabled, &u.CreatedAt); err != nil {
				http.Error(w, "users unavailable", http.StatusInternalServerError)
				return
			}
			out = append(out, u)
		}
		jsonOut(w, out)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req userRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !validUsername(req.Username) || req.Password == nil || !validNewPassword(*req.Password) || req.Role == nil || (*req.Role != "admin" && *req.Role != "operator") || req.Disabled != nil {
		http.Error(w, "username, role and a password with uppercase, lowercase, digit and symbol (at most 72 bytes) are required", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, "password could not be set", http.StatusBadRequest)
		return
	}
	var u userView
	p := principal(r)
	err = a.db.QueryRowContext(r.Context(), `WITH actor AS (
		SELECT id FROM users WHERE id::text=$4 AND platform_admin AND NOT disabled AND deleted_at IS NULL AND auth_version=$5 FOR SHARE
	), made AS (
		INSERT INTO users(username,password_hash,role) SELECT $1,$2,$3 WHERE EXISTS(SELECT 1 FROM actor) RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at)
		SELECT NULLIF($4,'')::uuid,id,'user_create','success','user_created:'||username,now(),now() FROM made
	) SELECT id::text,username,role,disabled,created_at FROM made`, req.Username, string(hash), *req.Role, p.UserID, p.Version).
		Scan(&u.ID, &u.Username, &u.Role, &u.Disabled, &u.CreatedAt)
	if err != nil {
		http.Error(w, "username already exists or user creation failed", http.StatusConflict)
		return
	}
	jsonOut(w, u)
}

// platformAdministrators lists only the small, read-only set needed by the
// platform-administrator panel.  It is not a tenant endpoint: organization
// administrators must never be able to use it to enumerate global accounts.
func (a *app) platformAdministrators(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodPost {
		a.createPlatformAdministrator(w, r)
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id::text,username, COALESCE(NULLIF(display_name,''),username), CASE WHEN disabled THEN 'disabled' ELSE 'active' END,username='admin'
		FROM users
		WHERE platform_admin AND deleted_at IS NULL
		ORDER BY username`)
	if err != nil {
		http.Error(w, "platform administrators unavailable", http.StatusServiceUnavailable)
		return
	}
	defer rows.Close()
	out := []platformAdministratorView{}
	for rows.Next() {
		var item platformAdministratorView
		if err := rows.Scan(&item.ID, &item.Username, &item.DisplayName, &item.State, &item.IsProtected); err != nil {
			http.Error(w, "platform administrators unavailable", http.StatusInternalServerError)
			return
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "platform administrators unavailable", http.StatusInternalServerError)
		return
	}
	jsonOut(w, out)
}

// createPlatformAdministrator checks the real platform_admin grant, not the legacy role.
func (a *app) createPlatformAdministrator(w http.ResponseWriter, r *http.Request) {
	var req platformAdministratorCreateRequest
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	req.Username, req.DisplayName = strings.TrimSpace(req.Username), strings.TrimSpace(req.DisplayName)
	if !validUsername(req.Username) || req.DisplayName == "" || len(req.DisplayName) > 120 || strings.IndexFunc(req.DisplayName, unicode.IsControl) >= 0 || !validNewPassword(req.Password) {
		http.Error(w, "valid username, display name and password are required", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	req.Password = ""
	if err != nil {
		http.Error(w, "password could not be set", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	var item platformAdministratorView
	err = a.db.QueryRowContext(r.Context(), `WITH actor AS (
		SELECT id FROM users WHERE id::text=$4 AND auth_version=$5 AND platform_admin AND NOT disabled AND deleted_at IS NULL FOR SHARE
	), made AS (
		INSERT INTO users(username,display_name,password_hash,role,platform_admin)
		SELECT $1,$2,$3,'admin',true WHERE EXISTS(SELECT 1 FROM actor)
		RETURNING id,username,display_name,disabled
	), logged AS (
		INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at)
		SELECT NULLIF($4,'')::uuid,id,'platform_administrator_create','success','platform_administrator_created:'||username,now(),now() FROM made
	) SELECT id::text,username,display_name,CASE WHEN disabled THEN 'disabled' ELSE 'active' END,username='admin' FROM made`, req.Username, req.DisplayName, string(hash), p.UserID, p.Version).Scan(&item.ID, &item.Username, &item.DisplayName, &item.State, &item.IsProtected)
	if err != nil {
		http.Error(w, "username already exists or platform administrator creation failed", http.StatusConflict)
		return
	}
	jsonOut(w, item)
}

// platformAdministratorDetail manages only platform administrators. It never
// changes their legacy role or organization memberships.
func (a *app) platformAdministratorDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "PATCH, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.requireAdmin(w, r) || a.db == nil {
		if a.db == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/platform-administrators/"), "/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	var req platformAdministratorUpdateRequest
	if r.Method == http.MethodPatch {
		if !decodeManagementJSON(w, r, &req) {
			return
		}
		if req.DisplayName == nil && req.Password == nil && req.Disabled == nil {
			http.Error(w, "no platform administrator changes supplied", http.StatusBadRequest)
			return
		}
		if req.DisplayName != nil {
			v := strings.TrimSpace(*req.DisplayName)
			if v == "" || len(v) > 120 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				http.Error(w, "invalid display name", http.StatusBadRequest)
				return
			}
			req.DisplayName = &v
		}
		if req.Password != nil && !validNewPassword(*req.Password) {
			http.Error(w, "invalid password", http.StatusBadRequest)
			return
		}
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "platform administrator unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(804617264)`); err != nil {
		http.Error(w, "platform administrator unavailable", http.StatusServiceUnavailable)
		return
	}
	if !authorizeAdminTransaction(w, r, tx) {
		return
	}
	var username string
	var disabled bool
	if err = tx.QueryRowContext(r.Context(), `SELECT username,disabled FROM users WHERE id::text=$1 AND platform_admin AND deleted_at IS NULL FOR UPDATE`, id).Scan(&username, &disabled); err != nil {
		http.NotFound(w, r)
		return
	}
	p := principal(r)
	if username == "admin" && (r.Method == http.MethodDelete || (req.Disabled != nil && *req.Disabled)) {
		http.Error(w, "the initialized admin account cannot be deleted or disabled", http.StatusConflict)
		return
	}
	if id == p.UserID && (r.Method == http.MethodDelete || (req.Disabled != nil && *req.Disabled)) {
		http.Error(w, "you cannot delete or disable your own platform administrator account", http.StatusConflict)
		return
	}
	var closed []string
	if r.Method == http.MethodDelete {
		closed, err = revokeSessions(r.Context(), tx, id, p.UserID, true, "")
		if err == nil {
			_, err = tx.ExecContext(r.Context(), `UPDATE users SET deleted_at=now(),disabled=true,auth_version=auth_version+1 WHERE id::text=$1`, id)
		}
		if err == nil {
			_, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,NULL,'platform_administrator_delete','success',$2,now(),now())`, p.UserID, "platform_administrator_deleted:"+username)
		}
		if err != nil || tx.Commit() != nil {
			http.Error(w, "platform administrator deletion failed", http.StatusConflict)
			return
		}
		a.invalidateUserTokens(r.Context(), id)
		for _, sid := range closed {
			a.cancelSessionLocked(sid)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	name := ""
	if req.DisplayName != nil {
		name = *req.DisplayName
	}
	var hash any
	if req.Password != nil {
		v, e := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if e != nil {
			http.Error(w, "password could not be set", http.StatusBadRequest)
			return
		}
		hash = string(v)
	}
	var actualName string
	var actualDisabled bool
	if err = tx.QueryRowContext(r.Context(), `UPDATE users SET display_name=CASE WHEN $2='' THEN display_name ELSE $2 END,password_hash=COALESCE($3,password_hash),disabled=COALESCE($4,disabled),auth_version=auth_version+1 WHERE id::text=$1 AND deleted_at IS NULL RETURNING COALESCE(NULLIF(display_name,''),username),disabled`, id, name, hash, req.Disabled).Scan(&actualName, &actualDisabled); err != nil {
		http.Error(w, "platform administrator update failed", http.StatusInternalServerError)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,'platform_administrator_update','success',$3,now(),now())`, p.UserID, id, "platform_administrator_updated:"+username); err != nil {
		http.Error(w, "audit unavailable", http.StatusInternalServerError)
		return
	}
	closed, err = revokeSessions(r.Context(), tx, id, p.UserID, true, "")
	if err != nil || tx.Commit() != nil {
		http.Error(w, "platform administrator update failed", http.StatusInternalServerError)
		return
	}
	a.invalidateUserTokens(r.Context(), id)
	for _, sid := range closed {
		a.cancelSessionLocked(sid)
	}
	state := "active"
	if actualDisabled {
		state = "disabled"
	}
	jsonOut(w, map[string]any{"id": id, "username": username, "displayName": actualName, "state": state, "isProtected": username == "admin"})
}

func (a *app) invalidateUserTokens(ctx context.Context, id string) {
	invalidated := []string{}
	a.mu.Lock()
	for token, login := range a.operatorTokens {
		if login.UserID == id {
			delete(a.operatorTokens, token)
			invalidated = append(invalidated, token)
		}
	}
	a.mu.Unlock()
	if a.redis != nil && len(invalidated) > 0 {
		keys := make([]string, 0, len(invalidated))
		for _, token := range invalidated {
			keys = append(keys, operatorSessionKey(token))
		}
		_ = a.redis.Del(ctx, keys...).Err()
	}
}

func (a *app) userDetail(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/users/")
	if strings.HasSuffix(id, "/permissions") {
		a.userPermissions(w, r, strings.TrimSuffix(id, "/permissions"))
		return
	}
	if r.Method == http.MethodDelete {
		var username string
		if err := a.db.QueryRowContext(r.Context(), `SELECT username FROM users WHERE id::text=$1`, id).Scan(&username); err == nil && username == "admin" {
			http.Error(w, "the initialized admin account cannot be deleted", http.StatusConflict)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPatch {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req userRequest
	if r.Method == http.MethodPatch {
		if !decodeManagementJSON(w, r, &req) {
			return
		}
		if req.Username != "" || (req.Role != nil && *req.Role != "admin" && *req.Role != "operator") || (req.Password != nil && !validNewPassword(*req.Password)) {
			http.Error(w, "invalid user update", http.StatusBadRequest)
			return
		}
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(804617264)`); err != nil {
		http.Error(w, "user update unavailable", http.StatusServiceUnavailable)
		return
	}
	if !authorizeAdminTransaction(w, r, tx) {
		return
	}
	var u userView
	if err = tx.QueryRowContext(r.Context(), `SELECT id::text,username,role,disabled,created_at FROM users WHERE id::text=$1 AND deleted_at IS NULL FOR UPDATE`, id).
		Scan(&u.ID, &u.Username, &u.Role, &u.Disabled, &u.CreatedAt); err != nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		jsonOut(w, u)
		return
	}
	oldRole, oldDisabled := u.Role, u.Disabled
	if req.Role != nil {
		u.Role = *req.Role
	}
	if req.Disabled != nil {
		u.Disabled = *req.Disabled
	}
	if oldRole == u.Role && oldDisabled == u.Disabled && req.Password == nil {
		jsonOut(w, u)
		return
	}
	if oldRole == "admin" && !oldDisabled && (u.Role != "admin" || u.Disabled) {
		var others int
		if err = tx.QueryRowContext(r.Context(), `SELECT count(*) FROM users WHERE role='admin' AND NOT disabled AND id::text<>$1`, id).Scan(&others); err != nil || others == 0 {
			http.Error(w, "the last enabled administrator cannot be disabled or demoted", http.StatusConflict)
			return
		}
	}
	var hash any
	if req.Password != nil {
		value, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, "password could not be set", http.StatusBadRequest)
			return
		}
		hash = string(value)
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE users SET role=$2,disabled=$3,password_hash=COALESCE($4,password_hash),auth_version=auth_version+1 WHERE id::text=$1`, id, u.Role, u.Disabled, hash); err != nil {
		http.Error(w, "user update failed", http.StatusInternalServerError)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,'user_update','success',$3,now(),now())`, principal(r).UserID, id, "user_updated:"+u.Username); err != nil {
		http.Error(w, "audit unavailable", http.StatusInternalServerError)
		return
	}
	closed, err := revokeSessions(r.Context(), tx, id, principal(r).UserID, true, "")
	if err != nil || tx.Commit() != nil {
		http.Error(w, "user update failed", http.StatusInternalServerError)
		return
	}
	invalidated := []string{}
	a.mu.Lock()
	for token, login := range a.operatorTokens {
		if login.UserID == id {
			delete(a.operatorTokens, token)
			invalidated = append(invalidated, token)
		}
	}
	a.mu.Unlock()
	if a.redis != nil && len(invalidated) != 0 {
		keys := make([]string, 0, len(invalidated))
		for _, token := range invalidated {
			keys = append(keys, operatorSessionKey(token))
		}
		_ = a.redis.Del(r.Context(), keys...).Err()
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	jsonOut(w, u)
}

func (a *app) userPermissions(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req userPermissions
	if r.Method == http.MethodPut && !decodeManagementJSON(w, r, &req) {
		return
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(804617264)`); err != nil {
		http.Error(w, "permission update unavailable", http.StatusServiceUnavailable)
		return
	}
	if !authorizeAdminTransaction(w, r, tx) {
		return
	}
	var found string
	if err = tx.QueryRowContext(r.Context(), `SELECT id::text FROM users WHERE id::text=$1 FOR UPDATE`, id).Scan(&found); err != nil {
		http.NotFound(w, r)
		return
	}
	groups := []struct {
		table, resource, field string
		values                 *[]string
	}{
		{"user_school_permissions", "schools", "school_id", &req.Schools},
		{"user_canteen_permissions", "canteens", "canteen_id", &req.Canteens},
		{"user_gateway_permissions", "gateways", "gateway_id", &req.Gateways},
		{"user_device_permissions", "devices", "device_id", &req.Devices},
	}
	for _, group := range groups {
		key := "id::text"
		if group.resource == "gateways" {
			key = "gateway_id"
		}
		if r.Method == http.MethodPut {
			if len(*group.values) > 1024 {
				http.Error(w, "too many resource grants", http.StatusBadRequest)
				return
			}
			if _, err = tx.ExecContext(r.Context(), "DELETE FROM "+group.table+" WHERE user_id=$1::uuid", id); err != nil {
				http.Error(w, "permission update failed", http.StatusInternalServerError)
				return
			}
			seen := map[string]bool{}
			for _, value := range *group.values {
				if seen[value] {
					continue
				}
				seen[value] = true
				result, err := tx.ExecContext(r.Context(), "INSERT INTO "+group.table+"(user_id,"+group.field+") SELECT $1::uuid,id FROM "+group.resource+" WHERE "+key+"=$2", id, value)
				if err != nil {
					http.Error(w, "permission update failed", http.StatusBadRequest)
					return
				}
				if n, _ := result.RowsAffected(); n != 1 {
					http.Error(w, "permission resource not found", http.StatusBadRequest)
					return
				}
			}
		}
		rows, err := tx.QueryContext(r.Context(), "SELECT r."+key+" FROM "+group.table+" p JOIN "+group.resource+" r ON r.id=p."+group.field+" WHERE p.user_id=$1::uuid ORDER BY 1", id)
		if err != nil {
			http.Error(w, "permissions unavailable", http.StatusInternalServerError)
			return
		}
		*group.values = []string{}
		for rows.Next() {
			var value string
			if err = rows.Scan(&value); err == nil {
				*group.values = append(*group.values, value)
			}
		}
		rows.Close()
	}
	var closed []string
	if r.Method == http.MethodPut {
		if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,'permissions_update','success','permissions_updated',now(),now())`, principal(r).UserID, id); err != nil {
			http.Error(w, "audit unavailable", http.StatusInternalServerError)
			return
		}
		closed, err = revokeSessions(r.Context(), tx, id, principal(r).UserID, false, "")
		if err != nil {
			http.Error(w, "session revocation failed", http.StatusInternalServerError)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "permissions update failed", http.StatusInternalServerError)
		return
	}
	for _, session := range closed {
		a.cancelSessionLocked(session)
	}
	jsonOut(w, req)
}

func authorizeAdminTransaction(w http.ResponseWriter, r *http.Request, tx *sql.Tx) bool {
	p := principal(r)
	var platform bool
	if err := tx.QueryRowContext(r.Context(), `SELECT platform_admin AND NOT disabled AND deleted_at IS NULL FROM users WHERE id::text=$1 AND auth_version=$2 FOR SHARE`, p.UserID, p.Version).Scan(&platform); err != nil || !platform {
		http.Error(w, "platform administrator role required", http.StatusForbidden)
		return false
	}
	return true
}

func revokeSessions(ctx context.Context, tx *sql.Tx, userID, actorID string, all bool, gatewayID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `WITH ended AS (
		WITH RECURSIVE descendants AS (
			SELECT m.department_id AS id FROM organization_memberships m
			WHERE m.user_id::text=$1 AND m.state='active' AND m.deleted_at IS NULL AND m.department_id IS NOT NULL
			UNION ALL
			SELECT c.id FROM canteens c JOIN descendants d ON c.parent_id=d.id
		), permitted AS (
			SELECT s.id FROM remote_sessions s
			JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id JOIN schools school ON school.id=c.school_id
			WHERE s.user_id::text=$1 AND g.deleted_at IS NULL AND c.deleted_at IS NULL AND c.state='active'
			  AND school.deleted_at IS NULL AND school.suspended_at IS NULL
			  AND (
				EXISTS(SELECT 1 FROM users u WHERE u.id::text=$1 AND u.platform_admin AND NOT u.disabled AND u.deleted_at IS NULL)
				OR EXISTS(
					SELECT 1 FROM organization_memberships m JOIN organization_membership_roles mr ON mr.membership_id=m.id
					JOIN organization_roles role ON role.id=mr.role_id
					WHERE m.user_id::text=$1 AND m.school_id=c.school_id AND m.state='active' AND m.deleted_at IS NULL
					  AND role.system_key='org_admin' AND role.state='active' AND role.deleted_at IS NULL)
				OR EXISTS(
					SELECT 1 FROM organization_memberships m JOIN organization_membership_roles mr ON mr.membership_id=m.id
					JOIN organization_roles role ON role.id=mr.role_id AND role.school_id=c.school_id AND role.state='active' AND role.deleted_at IS NULL
					JOIN organization_role_permissions permission ON permission.role_id=role.id AND permission.action=s.access_action
					WHERE m.user_id::text=$1 AND m.school_id=c.school_id AND m.state='active' AND m.deleted_at IS NULL
					  AND (permission.scope='organization'
						OR (permission.scope='self_department' AND m.department_id=c.id)
						OR (permission.scope='subtree' AND EXISTS(SELECT 1 FROM descendants d WHERE d.id=c.id))))
			  )
		)
		UPDATE remote_sessions s SET status='closed',last_active_at=now(),ended_at=now()
		WHERE s.status IN ('created','active') AND ((s.user_id::text=$1 AND ($3 OR NOT EXISTS(SELECT 1 FROM permitted p WHERE p.id=s.id))) OR s.gateway_id::text=$4) RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,target_user_id,session_type,target_host,target_port,action,outcome,result,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,s.id,s.user_id,s.session_type,s.target_host,s.target_port,'session_revoke','success','access_revoked',s.created_at,now()
		FROM ended s JOIN gateways g ON g.id=s.gateway_id LEFT JOIN canteens c ON c.id=g.canteen_id
	) SELECT id::text FROM ended`, userID, actorID, all, gatewayID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
