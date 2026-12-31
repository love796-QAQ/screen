package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"time"
)

// A site identifies a gateway, even when several schools use the same IPv4 subnet.
func viaPrefix(site int, p netip.Prefix) netip.Prefix {
	if site < 1 || site > 65535 || !p.Addr().Is4() || !p.Masked().Addr().IsPrivate() {
		return netip.Prefix{}
	}
	b := p.Masked().Addr().As4()
	if b[0] == 10 && p.Bits() < 8 || b[0] == 172 && p.Bits() < 12 || b[0] == 192 && p.Bits() < 16 {
		return netip.Prefix{}
	}
	v := [16]byte{0xfd, 0x7a, 0x11, 0x5c, 0xa1, 0xe0, 0x0b, 0x1a, 0, 0, byte(site >> 8), byte(site), b[0], b[1], b[2], b[3]}
	return netip.PrefixFrom(netip.AddrFrom16(v), 96+p.Bits())
}

func (a *app) headscaleLANPolicyGrants(ctx context.Context, origin string) ([]headscalePolicyGrant, error) {
	rows, err := a.db.QueryContext(ctx, browserClientSQL+`, targets AS (
 SELECT p.client_id,p.gateway_db_id,p.device_id,p.service_kind,p.target_ip,p.target_port,p.expires_at
 FROM headscale_device_grants p JOIN devices d ON d.id=p.device_id AND d.gateway_id=p.gateway_db_id AND d.current_ip=p.target_ip
 WHERE (p.service_kind IN ('tcp','udp') OR p.service_kind='web' AND d.web_enabled AND d.web_port=p.target_port
 OR p.service_kind='ssh' AND d.ssh_enabled AND d.ssh_port=p.target_port)
 AND (p.expires_at IS NULL OR p.expires_at > now())
 AND EXISTS(SELECT 1 FROM gateway_allowed_networks x WHERE x.gateway_id=p.gateway_db_id AND p.target_ip <<= x.cidr)
 UNION ALL
 SELECT b.id,x.gateway_id,NULL,'browser',x.cidr::inet,0,NULL::timestamptz FROM browser b CROSS JOIN gateway_allowed_networks x
 UNION ALL
 SELECT f.id,x.gateway_id,NULL,'fleet',x.cidr::inet,0,NULL::timestamptz
 FROM fleet f CROSS JOIN gateway_allowed_networks x WHERE f.gateway_scope='mesh'
 )
 SELECT c.id::text,g.gateway_id,c.user_id::text,c.node_id,c.machine_key,n.node_id,n.machine_key,n.via_site,
 COALESCE(p.device_id::text,''),p.service_kind,host(p.target_ip),masklen(p.target_ip),p.target_port,p.expires_at
 FROM targets p JOIN headscale_client_enrollments c ON c.id=p.client_id
 JOIN gateways g ON g.id=p.gateway_db_id JOIN gateway_headscale_nodes n ON n.gateway_db_id=g.id AND n.origin=c.origin
 WHERE c.origin=$1 AND c.revoked_at IS NULL AND c.node_id IS NOT NULL AND n.node_id IS NOT NULL
 AND g.deleted_at IS NULL AND g.canteen_id IS NOT NULL AND EXISTS(
 SELECT 1 FROM canteens c JOIN schools s ON s.id=c.school_id
 WHERE c.id=g.canteen_id AND c.deleted_at IS NULL AND c.state='active'
 AND s.deleted_at IS NULL AND s.suspended_at IS NULL)`, origin, browserAutoNode())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []headscalePolicyGrant
	for rows.Next() {
		var g headscalePolicyGrant
		var kind string
		var bits int
		if err = rows.Scan(&g.ClientID, &g.GatewayID, &g.UserID, &g.SourceID, &g.SourceKey, &g.TargetID, &g.TargetKey, &g.Site, &g.DeviceID, &kind, &g.TargetIP, &bits, &g.Port, &g.ExpiresAt); err != nil {
			return nil, err
		}
		ip, err := netip.ParseAddr(g.TargetIP)
		if err != nil || !ip.Is4() {
			continue
		}
		if kind != "browser" && kind != "fleet" {
			bits = 32
		}
		g.Network = netip.PrefixFrom(ip, bits).Masked()
		if !viaPrefix(g.Site, g.Network).IsValid() {
			continue
		}
		g.Permission = servicePermission(kind)
		if kind == "fleet" {
			g.Scope = "mesh"
			g.Permission = "device.headscale_tcp"
		}
		g.UDP = kind == "udp"
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

func servicePermission(kind string) string {
	switch kind {
	case "web":
		return "web_request"
	case "ssh":
		return "ssh_terminal"
	case "browser":
		return "gateway.read"
	default:
		return "device.headscale_tcp"
	}
}

func (a *app) adminHeadscaleLANGrants(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil || !headscaleClientPolicyEnabled() {
		http.Error(w, "Headscale client policy management is disabled", 503)
		return
	}
	origin, _, _, err := headscaleClientPolicyConfig()
	if err != nil {
		http.Error(w, "Headscale configuration unavailable", 503)
		return
	}
	if r.Method == http.MethodGet {
		rows, err := a.db.QueryContext(r.Context(), `SELECT c.id::text,g.gateway_id,p.device_id::text,p.service_kind,host(p.target_ip),p.target_port,n.via_site,p.expires_at,COALESCE(d.web_protocol,'http')
 FROM headscale_device_grants p JOIN headscale_client_enrollments c ON c.id=p.client_id
 JOIN devices d ON d.id=p.device_id JOIN gateways g ON g.id=p.gateway_db_id LEFT JOIN gateway_headscale_nodes n ON n.gateway_db_id=g.id AND n.origin=c.origin
 WHERE c.origin=$1 AND c.revoked_at IS NULL ORDER BY g.gateway_id,p.target_ip,p.target_port`, origin)
		if err != nil {
			http.Error(w, "cannot load LAN grants", 500)
			return
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var client, gw, device, kind, host, protocol string
			var port int
			var site sql.NullInt64
			var expires *time.Time
			if err = rows.Scan(&client, &gw, &device, &kind, &host, &port, &site, &expires, &protocol); err != nil {
				http.Error(w, "cannot read LAN grants", 500)
				return
			}
			addr := ""
			if ip, e := netip.ParseAddr(host); e == nil {
				if v := viaPrefix(int(site.Int64), netip.PrefixFrom(ip, 32)); v.IsValid() {
					addr = netip.AddrPortFrom(v.Addr(), uint16(port)).String()
				}
			}
			items = append(items, map[string]any{"clientId": client, "gatewayId": gw, "deviceId": device, "serviceKind": kind, "targetIp": host, "targetPort": port, "viaAddress": addr, "webProtocol": protocol, "expiresAt": expires, "routeReady": a.viaRouteReady(gw, addr)})
		}
		if rows.Err() != nil {
			http.Error(w, "cannot read LAN grants", 500)
			return
		}
		jsonOut(w, map[string]any{"grants": items})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	var in struct {
		ClientID    string     `json:"clientId"`
		DeviceID    string     `json:"deviceId"`
		ServiceKind string     `json:"serviceKind"`
		TargetPort  int        `json:"targetPort"`
		Enabled     *bool      `json:"enabled"`
		ExpiresAt   *time.Time `json:"expiresAt"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.ClientID == "" || in.DeviceID == "" || (in.ServiceKind != "web" && in.ServiceKind != "ssh" && in.ServiceKind != "tcp" && in.ServiceKind != "udp") || ((in.ServiceKind == "tcp" || in.ServiceKind == "udp") && (in.TargetPort < 1 || in.TargetPort > 65535)) || (in.ServiceKind != "tcp" && in.ServiceKind != "udp" && in.TargetPort != 0) || in.Enabled == nil {
		http.Error(w, "invalid LAN grant", 400)
		return
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()) && *in.Enabled {
		http.Error(w, "expiry must be in the future", 400)
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "cannot update LAN grant", 500)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(733482254103029714)`); err != nil {
		http.Error(w, "cannot lock LAN grants", 500)
		return
	}
	if !*in.Enabled {
		// Revocation must remain possible after an IP changes, a service is
		// disabled, or a client is revoked. Remove all stale matching grants.
		_, err = tx.ExecContext(ctx, `DELETE FROM headscale_device_grants m USING headscale_client_enrollments c
			WHERE m.client_id=c.id AND c.id::text=$1 AND c.origin=$2
			AND m.device_id::text=$3 AND m.service_kind=$4 AND ($4 NOT IN ('tcp','udp') OR m.target_port=$5)`, in.ClientID, origin, in.DeviceID, in.ServiceKind, in.TargetPort)
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES($1::uuid,'headscale_lan_grant','success',$2,now(),now())`, principal(r).UserID, in.DeviceID+":"+in.ServiceKind+":revoke")
		}
		if err != nil || tx.Commit() != nil {
			http.Error(w, "cannot revoke LAN grant", 500)
			return
		}
		status, syncErr := a.syncHeadscaleClientPolicy(ctx)
		if syncErr != nil {
			w.WriteHeader(http.StatusBadGateway)
			jsonOut(w, map[string]any{"saved": true, "verified": false, "status": status, "error": syncErr.Error()})
			return
		}
		jsonOut(w, map[string]any{"saved": true, "verified": true, "status": status})
		return
	}
	var userID, gatewayDBID, gatewayID, targetIP string
	var targetPort int
	err = tx.QueryRowContext(ctx, `SELECT c.user_id::text,g.id::text,g.gateway_id,host(d.current_ip),
		CASE WHEN $4='web' THEN d.web_port WHEN $4='ssh' THEN d.ssh_port ELSE $5::integer END
		FROM headscale_client_enrollments c JOIN devices d ON d.id::text=$3 JOIN gateways g ON g.id=d.gateway_id
		JOIN gateway_headscale_nodes n ON n.gateway_db_id=g.id AND n.origin=c.origin AND n.node_id IS NOT NULL
		WHERE c.id::text=$1 AND c.origin=$2 AND c.revoked_at IS NULL AND c.node_id IS NOT NULL AND c.node_id<>$6 AND g.deleted_at IS NULL
		AND d.current_ip IS NOT NULL AND EXISTS(SELECT 1 FROM gateway_allowed_networks x WHERE x.gateway_id=g.id AND d.current_ip <<= x.cidr)
		AND (($4='web' AND d.web_enabled AND d.web_port IS NOT NULL) OR ($4='ssh' AND d.ssh_enabled AND d.ssh_port IS NOT NULL) OR $4 IN ('tcp','udp')) FOR SHARE OF c,d,g,n`, in.ClientID, origin, in.DeviceID, in.ServiceKind, in.TargetPort, browserAutoNode()).Scan(&userID, &gatewayDBID, &gatewayID, &targetIP, &targetPort)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "confirmed client or permitted device service not found", 404)
		return
	}
	if err != nil {
		http.Error(w, "cannot load device service", 500)
		return
	}
	ip, err := netip.ParseAddr(targetIP)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		http.Error(w, "device must use a private IPv4 address", 400)
		return
	}
	permission := servicePermission(in.ServiceKind)
	ok, err := tenantDeviceAllowedQuery(ctx, tx, userID, in.DeviceID, permission)
	if err != nil {
		http.Error(w, "cannot check permission", 500)
		return
	}
	if !ok {
		http.Error(w, "client owner lacks device permission", 403)
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO headscale_device_grants(client_id,device_id,gateway_db_id,service_kind,target_ip,target_port,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(client_id,device_id,service_kind,target_port)
 DO UPDATE SET gateway_db_id=EXCLUDED.gateway_db_id,target_ip=EXCLUDED.target_ip,expires_at=EXCLUDED.expires_at`, in.ClientID, in.DeviceID, gatewayDBID, in.ServiceKind, targetIP, targetPort, in.ExpiresAt)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES($1::uuid,'headscale_lan_grant','success',$2,now(),now())`, principal(r).UserID, in.DeviceID+":"+in.ServiceKind)
	}
	if err != nil || tx.Commit() != nil {
		http.Error(w, "cannot save LAN grant", 500)
		return
	}
	status, syncErr := a.syncHeadscaleClientPolicy(ctx)
	if syncErr != nil {
		w.WriteHeader(http.StatusBadGateway)
		jsonOut(w, map[string]any{"saved": true, "verified": false, "status": status, "error": syncErr.Error()})
		return
	}
	jsonOut(w, map[string]any{"saved": true, "verified": true, "gatewayId": gatewayID, "status": status})
}
