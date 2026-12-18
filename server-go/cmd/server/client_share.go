package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"
)

// The same exact node and route must still own the destination when publishing ACLs.
func clientShareTarget(nodes []headscaleNodeDetails, node, key, subnet, host string, resolve func(string, string) netip.Addr) (string, bool) {
	ip := resolve(node, key)
	if !ip.IsValid() {
		return "", false
	}
	for _, n := range nodes {
		if n.ID != node || !n.Online {
			continue
		}
		if subnet == "" {
			return ip.String(), host == "" || host == ip.String()
		}
		p, e := netip.ParsePrefix(subnet)
		target, err := netip.ParseAddr(host)
		if e != nil || err != nil || !clientSubnetAllowed(subnet) || !p.Contains(target) || !target.Is4() {
			return "", false
		}
		return target.String(), slices.Contains(n.AvailableRoutes, subnet) && slices.Contains(n.ApprovedRoutes, subnet) && slices.Contains(n.SubnetRoutes, subnet) && !subnetConflict(nodes, node, subnet)
	}
	return "", false
}

const shareClientSQL = ` FROM headscale_client_enrollments c JOIN users u ON u.id=c.user_id
 WHERE c.origin=$1 AND c.application_state='registered' AND c.revoked_at IS NULL AND NOT u.disabled AND u.deleted_at IS NULL
 AND c.node_id<>$2 AND NOT EXISTS(SELECT 1 FROM gateway_headscale_nodes g WHERE g.origin=c.origin AND g.node_id=c.node_id)`

func (a *app) prepareClientShare(ctx context.Context, s *deviceShare) bool {
	src := browserAutoNode()
	cfg, err := loadHeadscaleClientConfig()
	if err != nil || src == "" || !headscaleClientPolicyEnabled() || s.Gateway != "" || s.WebPort < 0 || s.SSHPort < 0 || s.WebPort > 65535 || s.SSHPort > 65535 || s.WebPort == s.SSHPort {
		return false
	}

	if a.db.QueryRowContext(ctx, "SELECT c.node_id,c.machine_key"+shareClientSQL+" AND c.id::text=$3", cfg.origin, src, s.Client).Scan(&s.node, &s.key) != nil {
		return false
	}

	nodes, err := cfg.routeNodes(ctx)
	if err != nil {
		return false
	}
	target, ok := clientShareTarget(nodes, s.node, s.key, s.Subnet, s.Target, verifiedHeadscaleNodeAddresses(nodes))
	if !ok {
		return false
	}
	s.Target = target
	return true
}

func (a *app) clientShareGrants(ctx context.Context, origin string) ([]headscalePolicyGrant, error) {
	src := browserAutoNode()
	if src == "" {
		return nil, nil
	}
	rows, err := a.db.QueryContext(ctx, browserClientSQL+`
 SELECT d.id,b.node_id,b.machine_key,c.node_id,c.machine_key,d.target,d.subnet,d.web_port,d.ssh_port,d.expires_at
 FROM device_shares d JOIN headscale_client_enrollments c ON c.id=d.client_id
 JOIN users u ON u.id=c.user_id JOIN users owner ON owner.id=d.owner_id CROSS JOIN browser b
 WHERE c.origin=$1 AND c.node_id<>$2 AND c.application_state='registered' AND c.revoked_at IS NULL
 AND c.node_id=d.client_node AND c.machine_key=d.client_key
 AND NOT u.disabled AND u.deleted_at IS NULL AND owner.platform_admin AND NOT owner.disabled AND owner.deleted_at IS NULL AND owner.auth_version=d.owner_version
 AND d.revoked_at IS NULL AND (d.expires_at IS NULL OR d.expires_at>now())`, origin, src)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []headscalePolicyGrant
	for rows.Next() {
		g := headscalePolicyGrant{Scope: "share"}
		var web, ssh int
		if err = rows.Scan(&g.DeviceID, &g.SourceID, &g.SourceKey, &g.TargetID, &g.TargetKey, &g.TargetIP, &g.ShareSubnet, &web, &ssh, &g.ExpiresAt); err != nil {
			return nil, err
		}
		for _, port := range []int{web, ssh} {
			if port > 0 {
				g.Port = port
				grants = append(grants, g)
			}
		}
	}
	return grants, rows.Err()
}

func (a *app) shareRoute(s *deviceShare, port int) (browserRoute, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	snapshot := a.headscaleAccessSnapshot
	r, ok := a.browserRoutes[browserTarget{kind: "share", device: s.ID, host: s.Target, port: port}]
	return r, ok && snapshot != nil && time.Since(snapshot.verifiedAt) < 45*time.Second
}

func (a *app) dialClientShare(ctx context.Context, s *deviceShare, port int) (net.Conn, error) {
	r, ok := a.shareRoute(s, port)
	if !ok {
		return nil, errors.New("share route unavailable")
	}
	return dialMeshBound(ctx, r.source, r.destination)
}
