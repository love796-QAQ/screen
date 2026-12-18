package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"
)

type securitySettings struct {
	IdleMinutes    int  `json:"idleMinutes"`
	MaxHours       int  `json:"maxHours"`
	WarningMinutes int  `json:"warningMinutes"`
	GraceMinutes   int  `json:"graceMinutes"`
	AutoReconnect  bool `json:"autoReconnect"`
}

func defaultSecuritySettings() securitySettings {
	return securitySettings{IdleMinutes: 120, MaxHours: 12, WarningMinutes: 5, GraceMinutes: 5, AutoReconnect: true}
}

func validSecuritySettings(s securitySettings) bool {
	return (s.IdleMinutes == 30 || s.IdleMinutes == 60 || s.IdleMinutes == 120 || s.IdleMinutes == 240) &&
		(s.MaxHours == 8 || s.MaxHours == 12 || s.MaxHours == 24) &&
		(s.WarningMinutes == 1 || s.WarningMinutes == 5 || s.WarningMinutes == 10) &&
		(s.GraceMinutes == 1 || s.GraceMinutes == 5 || s.GraceMinutes == 10 || s.GraceMinutes == 15)
}

// securitySettings returns the last successfully loaded platform policy.
func (a *app) securitySettings() securitySettings {
	a.securityMu.RLock()
	s := a.securityConfig
	a.securityMu.RUnlock()
	if !validSecuritySettings(s) {
		return defaultSecuritySettings()
	}
	return s
}

// Other replicas may have updated the shared policy. Keep the last good
// settings on transient failures and bound the time spent holding securityMu.
func (a *app) refreshSecuritySettings(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			readCtx, cancel := context.WithTimeout(ctx, time.Second)
			err := a.loadSecuritySettings(readCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("refresh platform security settings: %v", err)
			}
		}
	}
}

func (a *app) loadSecuritySettings(ctx context.Context) error {
	if a.db == nil {
		return nil
	}
	a.securityMu.Lock()
	defer a.securityMu.Unlock()
	var s securitySettings
	err := a.db.QueryRowContext(ctx, `SELECT idle_minutes,max_hours,warning_minutes,grace_minutes,auto_reconnect
		FROM platform_security_settings WHERE singleton=true`).Scan(&s.IdleMinutes, &s.MaxHours, &s.WarningMinutes, &s.GraceMinutes, &s.AutoReconnect)
	if err != nil {
		return err
	}
	if !validSecuritySettings(s) {
		return errors.New("invalid stored platform security settings")
	}
	a.securityConfig = s
	return nil
}

func (a *app) adminSecuritySettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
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
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		if err := a.loadSecuritySettings(r.Context()); err != nil {
			http.Error(w, "security settings unavailable", http.StatusServiceUnavailable)
			return
		}
		jsonOut(w, a.securitySettings())
		return
	}
	// Pointers distinguish omitted fields from a requested false value.
	var input struct {
		IdleMinutes    *int  `json:"idleMinutes"`
		MaxHours       *int  `json:"maxHours"`
		WarningMinutes *int  `json:"warningMinutes"`
		GraceMinutes   *int  `json:"graceMinutes"`
		AutoReconnect  *bool `json:"autoReconnect"`
	}
	if !decodeManagementJSON(w, r, &input) {
		return
	}
	if input.IdleMinutes == nil || input.MaxHours == nil || input.WarningMinutes == nil || input.GraceMinutes == nil || input.AutoReconnect == nil {
		http.Error(w, "all security settings are required", http.StatusBadRequest)
		return
	}
	s := securitySettings{*input.IdleMinutes, *input.MaxHours, *input.WarningMinutes, *input.GraceMinutes, *input.AutoReconnect}
	if !validSecuritySettings(s) {
		http.Error(w, "invalid security settings", http.StatusBadRequest)
		return
	}
	a.securityMu.Lock()
	defer a.securityMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "security settings unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(r.Context(), `UPDATE platform_security_settings SET idle_minutes=$1,max_hours=$2,warning_minutes=$3,grace_minutes=$4,auto_reconnect=$5,updated_at=now() WHERE singleton=true`,
		s.IdleMinutes, s.MaxHours, s.WarningMinutes, s.GraceMinutes, s.AutoReconnect)
	if err != nil {
		http.Error(w, "security settings unavailable", http.StatusServiceUnavailable)
		return
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		http.Error(w, "security settings unavailable", http.StatusServiceUnavailable)
		return
	}
	_, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at)
		VALUES(NULLIF($1,'')::uuid,'platform_security_settings_update','success','updated',now(),now())`, principal(r).UserID)
	if err != nil || tx.Commit() != nil {
		http.Error(w, "security settings unavailable", http.StatusServiceUnavailable)
		return
	}
	a.securityConfig = s
	jsonOut(w, s)
}

func earlierTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// A login has a fixed absolute deadline. Policy reductions also apply to
// existing logins, using their original issue and last-activity timestamps.
func (a *app) applyLoginPolicy(p loginSession, now time.Time) loginSession {
	s := a.securitySettings()
	if p.IssuedAt.IsZero() {
		p.IssuedAt = now
	}
	if p.LastActivityAt.IsZero() {
		p.LastActivityAt = p.IssuedAt
	}
	absolute := p.IssuedAt.Add(time.Duration(s.MaxHours) * time.Hour)
	if p.AbsoluteExpiresAt.IsZero() || absolute.Before(p.AbsoluteExpiresAt) {
		p.AbsoluteExpiresAt = absolute
	}
	p.ExpiresAt = earlierTime(p.ExpiresAt, p.AbsoluteExpiresAt)
	p.ExpiresAt = earlierTime(p.ExpiresAt, p.LastActivityAt.Add(time.Duration(s.IdleMinutes)*time.Minute))
	return p
}

func (a *app) loginResponse(p loginSession) map[string]any {
	return map[string]any{"expiresAt": p.ExpiresAt, "absoluteExpiresAt": p.AbsoluteExpiresAt, "securitySettings": a.securitySettings()}
}

// Closing uses a detached, bounded context so a client disconnect cannot
// interrupt revocation. The periodic remote-session sweep retries failures.
func (a *app) closeLoginConnections(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	a.sessionMu.Lock()
	a.cancelTerminalInputsForLogin(token)
	for _, uses := range a.sessionUses {
		for use := range uses {
			if use.token == token {
				use.cancel()
			}
		}
	}
	a.sessionMu.Unlock()
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := a.closeSessionsForLogin(closeCtx, token)
	if err != nil {
		log.Printf("close remote sessions for expired login: %v", err)
	}
	return err
}
