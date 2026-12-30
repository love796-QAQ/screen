package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type scanRequest struct {
	Scope string `json:"scope"`
	Ports []int  `json:"ports"`
}

var defaultScanPorts = []int{80, 443, 22, 8080, 8443, 8000, 8888, 554, 3389}

func normalizeScanPorts(input []int) ([]int, error) {
	if len(input) == 0 {
		return append([]int(nil), defaultScanPorts...), nil
	}
	if len(input) > 32 {
		return nil, errors.New("at most 32 scan ports are allowed")
	}
	seen := make(map[int]struct{}, len(input))
	ports := make([]int, 0, len(input))
	for _, port := range input {
		if port < 1 || port > 65535 {
			return nil, errors.New("scan ports must be between 1 and 65535")
		}
		if _, duplicate := seen[port]; duplicate {
			continue
		}
		seen[port] = struct{}{}
		ports = append(ports, port)
	}
	if len(ports) == 0 {
		return nil, errors.New("at least one scan port is required")
	}
	return ports, nil
}

func scanPortsArray(ports []int) string {
	parts := make([]string, len(ports))
	for i, port := range ports {
		parts[i] = strconv.Itoa(port)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func parseScanPorts(raw string) []int {
	raw = strings.Trim(strings.TrimSpace(raw), "{}")
	if raw == "" {
		return []int{}
	}
	ports := []int{}
	for _, item := range strings.Split(raw, ",") {
		port, err := strconv.Atoi(item)
		if err == nil && port >= 1 && port <= 65535 {
			ports = append(ports, port)
		}
	}
	return ports
}

func (a *app) scans(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if a.db == nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	p := principal(r)
	if r.Method == http.MethodPost {
		var v *scanRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if err := decoder.Decode(&v); err != nil || v == nil {
			http.Error(w, "invalid scan request", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "invalid scan request", http.StatusBadRequest)
			return
		}
		v.Scope = strings.TrimSpace(v.Scope)
		if v.Scope != "" {
			if _, _, e := net.ParseCIDR(v.Scope); e != nil {
				http.Error(w, "scope must be a CIDR", 400)
				return
			}
		}
		ports, err := normalizeScanPorts(v.Ports)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gid := r.URL.Query().Get("gatewayId")
		if gid == "" {
			http.Error(w, "gatewayId is required", 400)
			return
		}
		if !a.requireGatewayAction(w, r, gid, "gateway.scan", "gateway unavailable") {
			return
		}
		tx, e := a.db.BeginTx(r.Context(), nil)
		if e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		defer tx.Rollback()
		// Serialize only this gateway.  A user can still scan different gateways
		// concurrently, while two browser tabs cannot create duplicate work.
		if _, e = tx.ExecContext(r.Context(), `SELECT pg_advisory_xact_lock(hashtext($1))`, gid); e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		var activeID string
		e = tx.QueryRowContext(r.Context(), `SELECT t.id::text FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE g.gateway_id=$1 AND t.status IN ('queued','running') ORDER BY t.created_at DESC LIMIT 1`, gid).Scan(&activeID)
		if e == nil {
			_ = tx.Commit()
			jsonOut(w, map[string]any{"id": activeID, "gatewayId": gid, "status": "running", "existing": true})
			return
		}
		if !errors.Is(e, sql.ErrNoRows) {
			http.Error(w, "scan unavailable", 503)
			return
		}
		var id string
		// The Agent independently enforces this too. Enforce it before task
		// creation so an attempted supernet scan cannot briefly appear as a
		// running task, while a safe /32 or subnet of an approved LAN works.
		if e := tx.QueryRowContext(r.Context(), `INSERT INTO network_scan_tasks(user_id,gateway_id,status,started_at,scope,scan_ports) SELECT NULLIF($2,'')::uuid,g.id,'running',now(),NULLIF($3,'')::cidr,$4::int[] FROM gateways g WHERE gateway_id=$1 AND canteen_id IS NOT NULL AND status='online' AND ($3='' OR EXISTS (SELECT 1 FROM gateway_allowed_networks n WHERE n.gateway_id=g.id AND NULLIF($3,'')::cidr <<= n.cidr)) RETURNING id::text`, gid, p.UserID, v.Scope, scanPortsArray(ports)).Scan(&id); e != nil {
			http.Error(w, "gateway unavailable", http.StatusNotFound)
			return
		}
		if e := tx.Commit(); e != nil {
			http.Error(w, "scan unavailable", 503)
			return
		}
		a.mu.RLock()
		c := a.conns[gid]
		a.mu.RUnlock()
		if c == nil {
			_, _ = a.db.ExecContext(r.Context(), `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid`, id)
			jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "failed", "error": "gateway offline"})
			return
		}
		if err := writeJSONAgent(c, agentMessage{Type: "SCAN", TaskID: id, Scope: v.Scope, Ports: ports}); err != nil {
			_, _ = a.db.ExecContext(r.Context(), `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE id=$1::uuid`, id)
			jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "failed", "error": "gateway connection failed"})
			return
		}
		jsonOut(w, map[string]any{"id": id, "gatewayId": gid, "status": "running", "ports": ports})
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gid := r.URL.Query().Get("gatewayId")
	q := `SELECT t.id::text,t.status,t.started_at,t.finished_at,t.created_at,g.gateway_id,COALESCE(t.scan_ports::text,'{}'),COALESCE(t.hosts_found,0),COALESCE(t.services_found,0) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE true`
	args := []any{}
	if gid != "" {
		q += ` AND g.gateway_id=$1`
		args = append(args, gid)
	}
	q += ` ORDER BY t.created_at DESC LIMIT 100`
	rows, e := a.db.QueryContext(r.Context(), q, args...)
	if e != nil {
		managementQueryError(w, e)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, s, g string
		var st, fi, cr *time.Time
		var portsRaw string
		var hostsFound, servicesFound int
		if rows.Scan(&id, &s, &st, &fi, &cr, &g, &portsRaw, &hostsFound, &servicesFound) == nil {
			allowed, _ := a.tenantGatewayAllowed(r.Context(), p.UserID, g, "gateway.read")
			if !allowed {
				continue
			}
			out = append(out, map[string]any{"id": id, "status": s, "startedAt": st, "finishedAt": fi, "createdAt": cr, "gatewayId": g, "ports": parseScanPorts(portsRaw), "hostsFound": hostsFound, "servicesFound": servicesFound})
		}
	}
	jsonOut(w, out)
}

// scanResults returns the immutable host/service observations captured for a
// particular task. Authorization is evaluated through the task's Gateway;
// a matching private IP on another Gateway is never sufficient.
func (a *app) scanResults(w http.ResponseWriter, r *http.Request, taskID string) {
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
	var gatewayID, status, portsRaw string
	var started, finished, created *time.Time
	var hostsFound, servicesFound int
	err := a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,t.status,COALESCE(t.scan_ports::text,'{}'),t.started_at,t.finished_at,t.created_at,COALESCE(t.hosts_found,0),COALESCE(t.services_found,0) FROM network_scan_tasks t JOIN gateways g ON g.id=t.gateway_id WHERE t.id=$1::uuid`, taskID).Scan(&gatewayID, &status, &portsRaw, &started, &finished, &created, &hostsFound, &servicesFound)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "invalid scan id", http.StatusBadRequest)
		return
	}
	allowed, _ := a.tenantGatewayAllowed(r.Context(), p.UserID, gatewayID, "gateway.read")
	if !allowed {
		http.NotFound(w, r)
		return
	}
	hostRows, err := a.db.QueryContext(r.Context(), `
 SELECT h.ip::text,COALESCE(h.mac::text,''),h.reachable,h.created_at,
   COALESCE(json_agg(json_build_object(
    'port',s.port,'protocol',s.protocol,'status',s.status,'httpTitle',s.http_title,
    'httpServer',s.http_server,'redirectLocation',s.redirect_location,
    'sshBanner',s.ssh_banner,'httpsCertSubject',s.https_cert_subject
   ) ORDER BY s.port) FILTER (WHERE s.port IS NOT NULL),'[]'::json)
 FROM network_scan_hosts h LEFT JOIN network_scan_services s ON s.scan_host_id=h.id
 WHERE h.scan_task_id=$1::uuid GROUP BY h.id ORDER BY h.ip`, taskID)
	if err != nil {
		managementQueryError(w, err)
		return
	}
	defer hostRows.Close()
	hosts := []map[string]any{}
	for hostRows.Next() {
		var ip, mac string
		var reachable bool
		var observedAt time.Time
		var services json.RawMessage
		if err := hostRows.Scan(&ip, &mac, &reachable, &observedAt, &services); err != nil {
			managementQueryError(w, err)
			return
		}
		hosts = append(hosts, map[string]any{"ip": canonicalIPAddress(ip), "mac": mac, "reachable": reachable, "observedAt": observedAt, "services": services})
	}
	if err := hostRows.Err(); err != nil {
		managementQueryError(w, err)
		return
	}
	jsonOut(w, map[string]any{"id": taskID, "gatewayId": gatewayID, "status": status, "ports": parseScanPorts(portsRaw), "startedAt": started, "finishedAt": finished, "createdAt": created, "hostsFound": hostsFound, "servicesFound": servicesFound, "hosts": hosts})
}
