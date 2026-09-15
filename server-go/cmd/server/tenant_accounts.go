package main

import (
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// tenantAccounts is intentionally platform-only: organization administrators
// assign memberships but cannot create, disable, or take over global accounts.
func (a *app) tenantAccounts(w http.ResponseWriter, r *http.Request) {
	if !a.requireTenantPlatformAdmin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if !validUsername(body.Username) || !validNewPassword(body.Password) {
		http.Error(w, "invalid username or password", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	body.Password = ""
	if err != nil {
		http.Error(w, "account unavailable", 503)
		return
	}
	var id string
	if err = a.db.QueryRowContext(r.Context(), `INSERT INTO users(username,password_hash,role) VALUES($1,$2,'operator') RETURNING id::text`, body.Username, string(hash)).Scan(&id); err != nil {
		http.Error(w, "username already exists", http.StatusConflict)
		return
	}
	jsonOut(w, map[string]any{"id": id, "username": body.Username})
}
