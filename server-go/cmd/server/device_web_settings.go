package main

import (
	"net/http"
)

func (a *app) deviceWebSettings(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	var req struct {
		Enabled  *bool  `json:"enabled"`
		Protocol string `json:"protocol"`
		Port     int    `json:"port"`
	}
	if !decodeManagementJSON(w, r, &req) {
		return
	}
	if (req.Protocol != "http" && req.Protocol != "https") || req.Port < 1 || req.Port > 65535 {
		http.Error(w, "invalid Web protocol or port", 400)
		return
	}
	p := principal(r)
	allowed, gateErr := a.tenantDeviceAllowed(r.Context(), p.UserID, id, "device.settings.manage")
	if gateErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	enabled := req.Enabled == nil || *req.Enabled
	// Disabling Web access must close existing Web sessions in the same
	// transition, using the same lock as session creation so a stream opened
	// concurrently cannot survive the disable.
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "device unavailable or access denied", 404)
		return
	}
	defer tx.Rollback()
	var saved string
	err = tx.QueryRowContext(r.Context(), `UPDATE devices d SET web_protocol=$2,web_port=$3,web_enabled=$4,web_settings_manual=true
	 WHERE d.id=$1::uuid AND d.is_fixed RETURNING d.id::text`, id, req.Protocol, req.Port, enabled).Scan(&saved)
	if err != nil {
		http.Error(w, "device unavailable or access denied", 404)
		return
	}
	var closed []string
	if !enabled {
		rows, closeErr := tx.QueryContext(r.Context(), `UPDATE remote_sessions SET status='closed',last_active_at=now(),ended_at=now()
		 WHERE device_id=$1::uuid AND status IN ('created','active') AND session_type='web' RETURNING id::text`, id)
		if closeErr != nil {
			http.Error(w, "device unavailable or access denied", 503)
			return
		}
		for rows.Next() {
			var sessionID string
			if rows.Scan(&sessionID) == nil {
				closed = append(closed, sessionID)
			}
		}
		if rows.Err() != nil {
			rows.Close()
			http.Error(w, "device unavailable or access denied", 503)
			return
		}
		rows.Close()
	}
	if _, err = tx.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,gateway_id,action,outcome,result,started_at,ended_at)
	 SELECT NULLIF($2,'')::uuid,gateway_id,'device_web_settings_save','success','Web settings saved',now(),now() FROM devices WHERE id=$1::uuid`, id, p.UserID); err != nil {
		http.Error(w, "device unavailable or access denied", 503)
		return
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "device unavailable or access denied", 503)
		return
	}
	for _, sessionID := range closed {
		a.cancelSessionLocked(sessionID)
	}
	jsonOut(w, map[string]any{"protocol": req.Protocol, "port": req.Port, "enabled": enabled})
}
