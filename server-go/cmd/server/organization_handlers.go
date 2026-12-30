package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type schoolRequest struct {
	Name string `json:"name"`
}
type canteenRequest struct {
	SchoolID string `json:"schoolId"`
	Name     string `json:"name"`
}

func (a *app) schools(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	if r.Method == http.MethodPost {
		if !a.requireAdmin(w, r) {
			return
		}
		var v schoolRequest
		if json.NewDecoder(r.Body).Decode(&v) != nil || strings.TrimSpace(v.Name) == "" {
			http.Error(w, "name is required", 400)
			return
		}
		var id string
		if e := a.db.QueryRowContext(r.Context(), `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, strings.TrimSpace(v.Name)).Scan(&id); e != nil {
			managementQueryError(w, e)
			return
		}
		jsonOut(w, map[string]any{"id": id, "name": v.Name})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	p := principal(r)
	rows, e := a.db.QueryContext(r.Context(), `SELECT id::text,name,created_at FROM schools WHERE deleted_at IS NULL ORDER BY created_at DESC`)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, n string
		var t time.Time
		if rows.Scan(&id, &n, &t) == nil {
			allowed, _ := a.tenantOperationAllowed(r.Context(), p.UserID, id, "", "organization.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "name": n, "createdAt": t})
		}
	}
	jsonOut(w, out)
}
func (a *app) canteens(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		jsonOut(w, []any{})
		return
	}
	if r.Method == http.MethodPost {
		if !a.requireAdmin(w, r) {
			return
		}
		var v canteenRequest
		if json.NewDecoder(r.Body).Decode(&v) != nil || strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.SchoolID) == "" {
			http.Error(w, "部门 ID 和名称不能为空", 400)
			return
		}
		var id string
		if e := a.db.QueryRowContext(r.Context(), `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, v.SchoolID, strings.TrimSpace(v.Name)).Scan(&id); e != nil {
			managementQueryError(w, e)
			return
		}
		jsonOut(w, map[string]any{"id": id, "schoolId": v.SchoolID, "name": v.Name})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	p := principal(r)
	rows, e := a.db.QueryContext(r.Context(), `SELECT id::text,school_id::text,name,created_at FROM canteens WHERE deleted_at IS NULL AND state='active' ORDER BY created_at DESC`)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, s, n string
		var t time.Time
		if rows.Scan(&id, &s, &n, &t) == nil {
			allowed, _ := a.tenantOperationAllowed(r.Context(), p.UserID, s, id, "department.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "schoolId": s, "name": n, "createdAt": t})
		}
	}
	jsonOut(w, out)
}
