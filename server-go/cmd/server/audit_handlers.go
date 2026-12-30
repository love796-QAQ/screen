package main

import (
	"net/http"
	"time"
)

func (a *app) audits(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principal(r)
	organizationID := r.URL.Query().Get("organizationId")
	rows, e := a.db.QueryContext(r.Context(), auditsListQuery, r.URL.Query().Get("sessionId"), organizationID, p.UserID)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var typ, host, res string
		var userID, username, schoolID, schoolName, canteenID, canteenName, gatewayID, sessionID, action, outcome string
		var started, ended *time.Time
		var port int
		var t time.Time
		if err := rows.Scan(&id, &typ, &host, &port, &res, &t, &userID, &username, &schoolID, &schoolName, &canteenID, &canteenName, &gatewayID, &sessionID, &action, &outcome, &started, &ended); err != nil {
			managementQueryError(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "type": typ, "targetHost": host, "targetPort": port, "result": res, "createdAt": t,
			"userId": userID, "username": username, "schoolId": schoolID, "schoolName": schoolName, "canteenId": canteenID, "canteenName": canteenName, "gatewayId": gatewayID, "sessionId": sessionID, "action": action, "outcome": outcome, "startedAt": started, "endedAt": ended})
	}
	if err := rows.Err(); err != nil {
		managementQueryError(w, err)
		return
	}
	jsonOut(w, out)
}

// canteenOperations is the scoped activity feed for the food-service view.
// It deliberately queries by canteen and Gateway permission, never by a LAN
// IP alone: different canteens may reuse the same address space.
func (a *app) canteenOperations(w http.ResponseWriter, r *http.Request, canteenID string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	p := principal(r)
	var orgID string
	err := a.db.QueryRowContext(r.Context(), `SELECT school_id::text FROM canteens WHERE id=$1::uuid`, canteenID).Scan(&orgID)
	allowed, gateErr := a.tenantOperationAllowed(r.Context(), p.UserID, orgID, canteenID, "audit.read")
	if err != nil || gateErr != nil || !allowed {
		http.NotFound(w, r)
		return
	}
	type operation struct {
		kind, action, detail, gatewayID, status string
		at                                      time.Time
	}
	operations := []operation{}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT 'operation',COALESCE(a.action,a.session_type,'operation'),COALESCE(a.result,a.outcome,''),COALESCE(g.gateway_id,''),COALESCE(a.outcome,''),a.created_at
		FROM audit_logs a LEFT JOIN gateways g ON g.id=a.gateway_id
		WHERE a.canteen_id=$1::uuid
		UNION ALL
		SELECT 'scan','scan',('hosts='||t.hosts_found||', services='||t.services_found||', ports='||COALESCE(t.scan_ports::text,'{}')),g.gateway_id,t.status,COALESCE(t.finished_at,t.started_at,t.created_at)
		FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id
		WHERE g.canteen_id=$1::uuid
		UNION ALL
		SELECT 'device_event',e.event_type,COALESCE(d.current_ip::text,''),g.gateway_id,'',e.occurred_at
		FROM device_discovery_events e JOIN devices d ON d.id=e.device_id JOIN gateways g ON g.id=d.gateway_id
		WHERE g.canteen_id=$1::uuid
		ORDER BY 6 DESC LIMIT 50`, canteenID)
	if err != nil {
		managementQueryError(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var item operation
		if rows.Scan(&item.kind, &item.action, &item.detail, &item.gatewayID, &item.status, &item.at) == nil {
			operations = append(operations, item)
		}
	}
	out := make([]map[string]any, 0, len(operations))
	for _, item := range operations {
		out = append(out, map[string]any{"kind": item.kind, "action": item.action, "detail": item.detail, "gatewayId": item.gatewayID, "status": item.status, "at": item.at})
	}
	jsonOut(w, map[string]any{"canteenId": canteenID, "records": out})
}
