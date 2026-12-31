package main

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"os"
	"strings"
)

func (a *app) scheduleTenantHeadscaleRefresh(ctx context.Context, organizationID string) error {
	rows, err := a.db.QueryContext(ctx, `SELECT DISTINCT g.gateway_id FROM gateways g JOIN canteens c ON c.id=g.canteen_id WHERE c.school_id::text=$1`, organizationID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		a.scheduleHeadscaleRefresh(id)
	}
	return rows.Err()
}

type gatewayRetirement int

const (
	withdrawGatewayRoutes gatewayRetirement = iota
	purgeGatewayNodes
	physicalBinding = "g.id=$1::uuid"
	schoolBindings  = "c.school_id::text=$1"
)

// Scope is a fixed SQL fragment chosen by a caller holding the corresponding
// gateway or school lock. Never release a binding before native deletion.
func retireGatewayBindings(ctx context.Context, tx *sql.Tx, mode gatewayRetirement, scope string, args ...any) error {
	rows, err := tx.QueryContext(ctx, `SELECT g.id::text,n.origin,
 COALESCE(CASE WHEN n.node_id IS NULL AND n.preauth_expires_at>now() THEN n.preauth_key_id END,''),
 COALESCE(n.node_id,''),COALESCE(n.machine_key,'')
 FROM gateway_headscale_nodes n JOIN gateways g ON g.id=n.gateway_db_id
 LEFT JOIN canteens c ON c.id=g.canteen_id WHERE `+scope+` ORDER BY g.id FOR UPDATE OF n`, args...)
	if err != nil {
		return err
	}
	type binding struct{ gatewayID, origin, keyID, nodeID, machineKey string }
	bindings := []binding{}
	for rows.Next() {
		var b binding
		if err := rows.Scan(&b.gatewayID, &b.origin, &b.keyID, &b.nodeID, &b.machineKey); err != nil {
			rows.Close()
			return err
		}
		bindings = append(bindings, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(bindings) == 0 {
		return nil
	}
	cfg, err := loadHeadscaleClientConfig()
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.origin != cfg.origin {
			return errors.New("gateway Headscale origin differs from configured origin")
		}
		if b.keyID != "" {
			if err := expireGatewayEnrollmentKey(ctx, b.origin, cfg.apiKey, b.keyID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE gateway_headscale_nodes SET preauth_expires_at=now() WHERE gateway_db_id=$1 AND origin=$2`, b.gatewayID, b.origin); err != nil {
				return err
			}
		}
		if b.nodeID == "" && b.machineKey == "" {
			continue
		}
		if b.nodeID == "" || b.machineKey == "" || b.nodeID == strings.TrimSpace(os.Getenv("HEADSCALE_BROWSER_NODE_ID")) {
			return errors.New("gateway identity is incomplete or protected")
		}
		var reused bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM headscale_client_enrollments WHERE origin=$1 AND (node_id=$2 OR machine_key=$3))`, b.origin, b.nodeID, b.machineKey).Scan(&reused); err != nil {
			return err
		}
		if reused {
			return errors.New("gateway identity is also registered as a client")
		}
		if mode == purgeGatewayNodes {
			if err := cfg.deleteBoundHeadscaleNode(ctx, b.nodeID, b.machineKey); err != nil {
				return err
			}
			continue
		}
		nodes, err := cfg.routeNodes(ctx)
		if err != nil {
			return err
		}
		var matched *headscaleNodeDetails
		for i := range nodes {
			if nodes[i].ID != b.nodeID {
				continue
			}
			if matched != nil || nodes[i].MachineKey != b.machineKey {
				return errors.New("gateway Headscale identity changed")
			}
			matched = &nodes[i]
		}
		if matched == nil {
			continue
		}
		approved, err := withoutGatewayVia6Routes(matched.ApprovedRoutes)
		if err != nil {
			return err
		}
		if len(approved) != len(matched.ApprovedRoutes) {
			if err := cfg.approveRoutes(ctx, b.nodeID, b.machineKey, approved); err != nil {
				return err
			}
		}

	}
	return nil
}
func withoutGatewayVia6Routes(routes []string) ([]string, error) {
	approved := make([]string, 0, len(routes))
	via6 := netip.MustParsePrefix("fd7a:115c:a1e0:b1a::/64")
	for _, route := range routes {
		p, err := netip.ParsePrefix(route)
		if err != nil {
			return nil, err
		}
		if !via6.Contains(p.Addr()) {
			approved = append(approved, route)
		}
	}
	return approved, nil
}
