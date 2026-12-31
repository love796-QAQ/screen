package main

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
)

func (a *app) loadGateway(ctx context.Context, id string) (*Gateway, error) {
	if a.db == nil {
		a.mu.RLock()
		g, ok := a.memory[id]
		if !ok {
			a.mu.RUnlock()
			return nil, sql.ErrNoRows
		}
		cp := *g
		a.mu.RUnlock()
		return &cp, nil
	}
	var g Gateway
	var last sql.NullTime
	var cid, name sql.NullString
	err := a.db.QueryRowContext(ctx, `SELECT gateway_id,public_key,COALESCE(hostname,''),COALESCE(agent_version,''),COALESCE(kernel_version,''),COALESCE(lan_ip::text,''),COALESCE(reported_lan_cidr::text,''),status::text,name,canteen_id::text,COALESCE((SELECT c.school_id::text FROM canteens c WHERE c.id=gateways.canteen_id),''),last_heartbeat,COALESCE(uptime_seconds,0),COALESCE(cpu_percent,0),COALESCE(memory_total_bytes,0),COALESCE(memory_used_bytes,0) FROM gateways WHERE gateway_id=$1`, id).Scan(&g.GatewayID, &g.PublicKey, &g.Hostname, &g.AgentVersion, &g.KernelVersion, &g.LANIP, &g.ReportedLANCIDR, &g.Status, &name, &cid, &g.OrganizationID, &last, &g.UptimeSeconds, &g.CPUPercent, &g.MemoryTotalBytes, &g.MemoryUsedBytes)
	if err != nil {
		return nil, err
	}
	if name.Valid {
		g.Name = name.String
	}
	if cid.Valid {
		g.CanteenID = &cid.String
	}
	if last.Valid {
		g.LastHeartbeat = &last.Time
		g.LastSeen = &last.Time
		g.Connected = (g.Status == "online" || g.Status == "pending") && gatewayConnected(g.LastHeartbeat, time.Now())
	}
	rows, e := a.db.QueryContext(ctx, `SELECT cidr::text FROM gateway_allowed_networks WHERE gateway_id=(SELECT id FROM gateways WHERE gateway_id=$1) ORDER BY cidr`, id)
	if e == nil {
		defer rows.Close()
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				g.AllowedNetworks = append(g.AllowedNetworks, n)
			}
		}
	}
	return &g, nil
}

// A control heartbeat alone does not establish the management route.
// This is presentation state only; dialSessionTarget enforces the actual grant.
func (a *app) gatewayView(g *Gateway) *Gateway {
	if a.db == nil || g.Status != "online" {
		return g
	}
	if !g.Connected {
		g.Status = "offline"
		g.CanScan = false
	} else if g.CanteenID != nil && browserAutoNode() != "" {
		g.MeshPending = !a.gatewayMeshReady(g.GatewayID)
	}
	return g
}

func (a *app) gatewayMeshReady(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	c := a.conns[id]
	lease := a.headscaleGatewayLeases[id]
	route, ok := a.browserRoutes[browserTarget{gateway: id, kind: "terminal_config"}]
	return ok && c != nil && !lease.sentAt.Before(c.registeredAt) && time.Now().Before(lease.until) &&
		lease.address == route.destination.Addr() && lease.ports[80] &&
		lease.sources[80][headscaleGatewaySource{route.grant.SourceID, route.grant.SourceKey}]
}

func gatewayProofPayload(gatewayID, nonce string) []byte {
	return []byte("canteen-agent-auth-v1\n" + gatewayID + "\n" + nonce)
}

func decodeGatewayPublicKey(encoded string) (ed25519.PublicKey, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("publicKey must be a base64 Ed25519 public key")
	}
	return ed25519.PublicKey(key), nil
}

func (a *app) upsertRegister(ctx context.Context, m registerMessage) (*Gateway, error) {
	now := time.Now().UTC()
	if m.GatewayID == "" || m.PublicKey == "" {
		return nil, errors.New("gatewayId and publicKey are required")
	}
	if _, err := decodeGatewayPublicKey(m.PublicKey); err != nil {
		return nil, err
	}
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[m.GatewayID]
		if g == nil {
			g = &Gateway{GatewayID: m.GatewayID, PublicKey: m.PublicKey, Status: "pending"}
			a.memory[m.GatewayID] = g
		} else if g.PublicKey != m.PublicKey {
			a.mu.Unlock()
			return nil, errors.New("gateway identity does not match enrolled public key")
		}
		g.Hostname = m.Hostname
		g.AgentVersion = m.AgentVersion
		g.KernelVersion = m.KernelVersion
		g.LANIP = m.LANIP
		g.ReportedLANCIDR = m.ReportedLANCIDR
		g.LastHeartbeat = &now
		g.LastSeen = &now
		g.UptimeSeconds, g.CPUPercent, g.MemoryTotalBytes, g.MemoryUsedBytes = m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes
		if g.Status == "offline" || g.Status == "pending" {
			g.Status = "online"
		}
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	result, e := a.db.ExecContext(ctx, `INSERT INTO gateways(gateway_id,public_key,hostname,agent_version,kernel_version,lan_ip,reported_lan_cidr,status,last_heartbeat,uptime_seconds,cpu_percent,memory_total_bytes,memory_used_bytes) VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::inet,NULLIF($7,'')::cidr,'pending',now(),$8,$9,$10,$11) ON CONFLICT(gateway_id) DO UPDATE SET hostname=EXCLUDED.hostname,agent_version=EXCLUDED.agent_version,kernel_version=EXCLUDED.kernel_version,lan_ip=EXCLUDED.lan_ip,reported_lan_cidr=EXCLUDED.reported_lan_cidr,status=CASE WHEN gateways.deleted_at IS NOT NULL THEN 'pending' WHEN gateways.status='disabled' THEN gateways.status WHEN gateways.canteen_id IS NULL THEN 'pending' ELSE 'online' END,last_heartbeat=now(),uptime_seconds=EXCLUDED.uptime_seconds,cpu_percent=EXCLUDED.cpu_percent,memory_total_bytes=EXCLUDED.memory_total_bytes,memory_used_bytes=EXCLUDED.memory_used_bytes WHERE gateways.public_key=EXCLUDED.public_key`, m.GatewayID, m.PublicKey, m.Hostname, m.AgentVersion, m.KernelVersion, m.LANIP, m.ReportedLANCIDR, m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes)
	if e != nil {
		return nil, e
	}
	if affected, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if affected == 0 {
		return nil, errors.New("gateway identity does not match enrolled public key")
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_physical_registry(physical_id,public_key,last_authenticated_at) VALUES($1,$2,now()) ON CONFLICT(physical_id) DO UPDATE SET last_authenticated_at=now() WHERE gateway_physical_registry.public_key=EXCLUDED.public_key`, m.GatewayID, m.PublicKey)
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,reappeared_at,updated_at) SELECT id,CASE WHEN deleted_at IS NOT NULL OR canteen_id IS NULL THEN 'pending' ELSE 'online' END,now(),CASE WHEN deleted_at IS NOT NULL THEN now() ELSE NULL END,now() FROM gateways WHERE gateway_id=$1 ON CONFLICT(gateway_id) DO UPDATE SET status=EXCLUDED.status,last_heartbeat=now(),reappeared_at=COALESCE(EXCLUDED.reappeared_at,gateway_registry_presence.reappeared_at),updated_at=now()`, m.GatewayID)
	return a.loadGateway(ctx, m.GatewayID)
}
func (a *app) heartbeat(ctx context.Context, id string, m heartbeatMessage) (*Gateway, error) {
	now := time.Now().UTC()
	if a.db == nil {
		a.mu.Lock()
		g := a.memory[id]
		if g == nil {
			a.mu.Unlock()
			return nil, sql.ErrNoRows
		}
		g.LastHeartbeat = &now
		g.LastSeen = &now
		g.UptimeSeconds, g.CPUPercent, g.MemoryTotalBytes, g.MemoryUsedBytes = m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes
		if m.ReportedLANCIDR != "" {
			g.ReportedLANCIDR = m.ReportedLANCIDR
		}
		if g.Status == "offline" {
			g.Status = "pending"
		}
		cp := *g
		a.mu.Unlock()
		return &cp, nil
	}
	if _, e := a.db.ExecContext(ctx, `UPDATE gateways SET last_heartbeat=now(),status=CASE WHEN deleted_at IS NOT NULL THEN 'pending' WHEN status='disabled' THEN status WHEN canteen_id IS NULL THEN 'pending' ELSE 'online' END,uptime_seconds=$2,cpu_percent=$3,memory_total_bytes=$4,memory_used_bytes=$5,reported_lan_cidr=COALESCE(NULLIF($6,'')::cidr,reported_lan_cidr) WHERE gateway_id=$1`, id, m.UptimeSeconds, m.CPUPercent, m.MemoryTotalBytes, m.MemoryUsedBytes, m.ReportedLANCIDR); e != nil {
		return nil, e
	}
	_, _ = a.db.ExecContext(ctx, `INSERT INTO gateway_registry_presence(gateway_id,status,last_heartbeat,reappeared_at,updated_at) SELECT id,CASE WHEN deleted_at IS NOT NULL OR canteen_id IS NULL THEN 'pending' ELSE 'online' END,now(),CASE WHEN deleted_at IS NOT NULL THEN now() ELSE NULL END,now() FROM gateways WHERE gateway_id=$1 ON CONFLICT(gateway_id) DO UPDATE SET status=EXCLUDED.status,last_heartbeat=now(),reappeared_at=COALESCE(EXCLUDED.reappeared_at,gateway_registry_presence.reappeared_at),updated_at=now()`, id)
	return a.loadGateway(ctx, id)
}

func (a *app) markOffline(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if a.db == nil {
		a.mu.Lock()
		if g := a.memory[id]; g != nil && g.Status != "disabled" {
			g.Status = "offline"
		}
		a.mu.Unlock()
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE gateways SET status='offline' WHERE gateway_id=$1 AND status <> 'disabled'`, id)
	// A disconnected Agent can no longer deliver its scan result; fail the
	// running task now so the UI does not wait for the size-based timeout.
	_, _ = a.db.ExecContext(ctx, `UPDATE network_scan_tasks SET status='failed',finished_at=now() WHERE status='running' AND gateway_id=(SELECT id FROM gateways WHERE gateway_id=$1)`, id)
}
