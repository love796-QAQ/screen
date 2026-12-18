package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"time"
)

type clientSubnet struct {
	Prefix     string `json:"prefix"`
	Advertised bool   `json:"advertised"`
	Approved   bool   `json:"approved"`
	Serving    bool   `json:"serving"`
	Reason     string `json:"reason,omitempty"`
}

// Only native private IPv4 subnets. Gateway 4via6 routes and exit nodes have
// different trust boundaries and must never be enabled by this endpoint.
func clientSubnetAllowed(raw string) bool {
	p, err := netip.ParsePrefix(raw)
	if err != nil || p.Masked().String() != raw || !p.Addr().Is4() {
		return false
	}
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		r := netip.MustParsePrefix(block)
		if r.Contains(p.Addr()) && p.Bits() >= r.Bits() {
			return true
		}
	}
	return false
}

func subnetConflict(nodes []headscaleNodeDetails, id, raw string) bool {
	p, _ := netip.ParsePrefix(raw)
	for _, other := range nodes {
		if other.ID == id {
			continue
		}
		for _, r := range other.ApprovedRoutes {
			if q, err := netip.ParsePrefix(r); err == nil && q.Bits() > 0 && q.Overlaps(p) {
				return true
			}
		}
	}
	return false
}

func clientSubnets(nodes []headscaleNodeDetails, id, key string, ownerActive bool, resolve func(string, string) netip.Addr) []clientSubnet {
	if id == os.Getenv("HEADSCALE_BROWSER_NODE_ID") || !resolve(id, key).IsValid() {
		return nil
	}
	var rows []clientSubnet
	for _, n := range nodes {
		if n.ID != id {
			continue
		}
		ranges := append(slices.Clone(n.AvailableRoutes), n.ApprovedRoutes...)
		slices.Sort(ranges)
		for _, r := range slices.Compact(ranges) {
			s := clientSubnet{Prefix: r, Advertised: slices.Contains(n.AvailableRoutes, r), Approved: slices.Contains(n.ApprovedRoutes, r), Serving: n.Online && slices.Contains(n.SubnetRoutes, r)}
			switch {
			case !clientSubnetAllowed(r):
				s.Reason = "仅支持私有 IPv4 子网"
			case !ownerActive:
				s.Reason = "账号已停用"
			case subnetConflict(nodes, id, r):
				s.Reason = "与其他节点已批准的路由重叠"
			case !s.Advertised:
				s.Reason = "已停止广播"
			case !n.Online:
				s.Reason = "客户端离线"
			}
			rows = append(rows, s)
		}
	}
	return rows
}

func (cfg headscaleClientConfig) routeNodes(ctx context.Context) ([]headscaleNodeDetails, error) {
	endpoint, err := headscaleNodeURL(cfg.origin)
	if err != nil {
		return nil, err
	}
	return readHeadscaleNodeDetails(ctx, endpoint, cfg.apiKey)
}

func (cfg headscaleClientConfig) approveRoutes(ctx context.Context, nodeID, machineKey string, approved []string) error {
	err := cfg.request(ctx, "node/"+nodeID+"/approve_routes", map[string]any{"routes": approved}, &struct{}{})
	if !headscaleRequestTimedOut(err) {
		return err
	}
	// The write may have completed after the response timed out. Check the
	// complete approved set on the same node before accepting it.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	nodes, readErr := cfg.routeNodes(readCtx)
	if readErr != nil || machineKey == "" {
		return err
	}
	want := slices.Clone(approved)
	slices.Sort(want)
	var match *headscaleNodeDetails
	for i := range nodes {
		if nodes[i].ID != nodeID {
			continue
		}
		if match != nil || nodes[i].MachineKey != machineKey {
			return err
		}
		match = &nodes[i]
	}
	if match == nil {
		return err
	}
	got := slices.Clone(match.ApprovedRoutes)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return err
	}
	return nil
}

func (a *app) updateClientSubnet(w http.ResponseWriter, r *http.Request, cfg headscaleClientConfig, actor, id, raw string, approve bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	unavailable := func() { http.Error(w, "路由状态未确认，请刷新后核对", 503) }
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable()
		return
	}
	defer tx.Rollback()
	// Headscale replaces the entire approved set. Serialize read-modify-write.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(733482254103029713)"); err != nil {
		unavailable()
		return
	}
	var node, key, owner string
	var ownerActive bool
	err = tx.QueryRowContext(ctx, `SELECT e.node_id,e.machine_key,e.user_id::text,NOT u.disabled AND u.deleted_at IS NULL
 FROM headscale_client_enrollments e JOIN users u ON u.id=e.user_id
 WHERE e.origin=$1 AND e.id::text=$2 AND e.revoked_at IS NULL AND e.application_state='registered'
 AND NOT EXISTS (SELECT 1 FROM gateway_headscale_nodes g WHERE g.origin=e.origin AND g.node_id=e.node_id) FOR UPDATE OF e`, cfg.origin, id).Scan(&node, &key, &owner, &ownerActive)
	if err != nil || node == os.Getenv("HEADSCALE_BROWSER_NODE_ID") {
		http.Error(w, "客户端已变更，请刷新", 409)
		return
	}
	nodes, err := cfg.routeNodes(ctx)
	if err != nil {
		unavailable()
		return
	}
	valid := false
	for _, route := range clientSubnets(nodes, node, key, ownerActive, verifiedHeadscaleNodeAddresses(nodes)) {
		if route.Prefix == raw && route.Approved != approve && (!approve || route.Reason == "") {
			valid = true
			break
		}
	}
	if !valid {
		http.Error(w, "路由不可操作或状态已变更，请刷新", 409)
		return
	}
	approved := []string{}
	for _, n := range nodes {
		if n.ID == node {
			for _, p := range n.ApprovedRoutes {
				if p != raw {
					approved = append(approved, p)
				}
			}
		}
	}
	action := "headscale_client_route_disable"
	if approve {
		approved = append(approved, raw)
		action = "headscale_client_route_approve"
	}
	if err = cfg.approveRoutes(ctx, node, key, approved); err != nil {
		unavailable()
		return
	}
	a.wakeHeadscaleClientPolicy()
	if !approve {
		if _, err = tx.ExecContext(ctx, "DELETE FROM headscale_subnet_grants WHERE provider_id::text=$1 AND prefix=$2", id, raw); err != nil {
			unavailable()
			return
		}
		if _, err = tx.ExecContext(ctx, "UPDATE device_shares SET revoked_at=now() WHERE client_id::text=$1 AND subnet=$2 AND revoked_at IS NULL", id, raw); err != nil {
			unavailable()
			return
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at)
 VALUES($1::uuid,$2::uuid,$3,'success',$4,now(),now())`, actor, owner, action, "node="+node+" route="+raw)
	if err != nil || tx.Commit() != nil {
		unavailable()
		return
	}
	syncCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), headscalePolicySyncTimeout)
	defer stop()
	_, err = a.syncHeadscaleClientPolicy(syncCtx)
	jsonOut(w, map[string]bool{"policySynced": err == nil})
}

func subnetServing(nodes []headscaleNodeDetails, id, key, prefix string, resolve func(string, string) netip.Addr) bool {
	for _, r := range clientSubnets(nodes, id, key, true, resolve) {
		if r.Prefix == prefix && r.Approved && r.Serving && r.Reason == "" {
			return true
		}
	}
	return false
}

func saveSubnetGrant(ctx context.Context, tx *sql.Tx, origin, client, provider, prefix string, expiresAt *time.Time) error {
	cfg, err := loadHeadscaleClientConfig()
	if err != nil || cfg.origin != origin {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(733482254103029713)"); err != nil {
		return err
	}
	var id, key string
	err = tx.QueryRowContext(ctx, `WITH clients AS (SELECT c.id,c.node_id,c.machine_key`+shareClientSQL+` AND c.id::text IN ($3,$4) ORDER BY c.id FOR UPDATE OF c)
    SELECT node_id,machine_key FROM clients WHERE id::text=$4 AND (SELECT count(*) FROM clients)=2`, origin, browserAutoNode(), client, provider).Scan(&id, &key)
	if err != nil {
		return err
	}
	nodes, err := cfg.routeNodes(ctx)
	if err != nil || !subnetServing(nodes, id, key, prefix, verifiedHeadscaleNodeAddresses(nodes)) {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO headscale_subnet_grants(client_id,provider_id,prefix,expires_at) VALUES($1,$2,$3,$4)
 ON CONFLICT(client_id,provider_id,prefix) DO UPDATE SET expires_at=EXCLUDED.expires_at`, client, provider, prefix, expiresAt)
	return err
}
