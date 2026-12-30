package main

import (
	"database/sql"
	"errors"
	"net/http"

	"golang.org/x/crypto/bcrypt"
)

// changeOwnPassword revokes every operator session after checking the current password.
func (a *app) changeOwnPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "请求方式不正确", http.StatusMethodNotAllowed)
		return
	}
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "数据库不可用", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	if body.OldPassword == "" || len(body.OldPassword) > 72 || !validNewPassword(body.NewPassword) || body.OldPassword == body.NewPassword {
		http.Error(w, "密码格式不符合要求或新旧密码相同", http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, "密码处理失败", http.StatusBadRequest)
		return
	}
	p := principal(r)
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "修改密码失败", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(r.Context(), `SELECT password_hash FROM users WHERE id::text=$1 AND auth_version=$2 AND NOT disabled AND deleted_at IS NULL FOR UPDATE`, p.UserID, p.Version).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "登录已失效，请重新登录", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "修改密码失败", http.StatusServiceUnavailable)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(previous), []byte(body.OldPassword)) != nil {
		http.Error(w, "当前密码错误", http.StatusBadRequest)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `UPDATE users SET password_hash=$2,auth_version=auth_version+1 WHERE id::text=$1`, p.UserID, string(hash)); err != nil {
		http.Error(w, "修改密码失败", http.StatusInternalServerError)
		return
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at) VALUES($1::uuid,$1::uuid,'own_password_change','success','password_changed',now(),now())`, p.UserID); err != nil {
		http.Error(w, "审计记录失败", http.StatusInternalServerError)
		return
	}
	closed, err := revokeSessions(r.Context(), tx, p.UserID, p.UserID, true, "")
	if err != nil || tx.Commit() != nil {
		http.Error(w, "修改密码失败", http.StatusInternalServerError)
		return
	}
	a.invalidateUserTokens(r.Context(), p.UserID)
	for _, id := range closed {
		a.cancelSessionLocked(id)
	}
	http.SetCookie(w, &http.Cookie{Name: "remote_ops_session", Path: "/api/v1", HttpOnly: true, Secure: operatorCookieSecure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}
