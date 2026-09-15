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
	var saved string
	err := a.db.QueryRowContext(r.Context(), `WITH changed AS (
	 UPDATE devices d SET web_protocol=$2,web_port=$3,web_enabled=COALESCE($4,true),web_settings_manual=true
	 WHERE d.id=$1::uuid AND d.is_fixed RETURNING d.*
 ), logged AS (
 INSERT INTO audit_logs(user_id,gateway_id,action,outcome,result,started_at,ended_at)
 SELECT NULLIF($5,'')::uuid,gateway_id,'device_web_settings_save','success','Web settings saved',now(),now() FROM changed RETURNING id
) SELECT id::text FROM changed`, id, req.Protocol, req.Port, req.Enabled, p.UserID).Scan(&saved)
	if err != nil {
		http.Error(w, "device unavailable or access denied", 404)
		return
	}
	jsonOut(w, map[string]any{"protocol": req.Protocol, "port": req.Port})
}
