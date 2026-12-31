package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

type headscaleClientPolicyStatus struct {
	AppliedSHA string     `json:"appliedSha256"`
	PendingSHA string     `json:"pendingSha256"`
	CheckedAt  *time.Time `json:"checkedAt"`
	VerifiedAt *time.Time `json:"verifiedAt"`
	Active     int        `json:"activeGrants"`
	LastError  string     `json:"lastError"`
}

type headscalePolicyGrant struct {
	ProviderID  string       `json:"providerId,omitempty"`
	Prefix      string       `json:"prefix,omitempty"`
	ShareSubnet string       `json:"-"`
	Scope       string       `json:"scope,omitempty"`
	ClientID    string       `json:"clientId"`
	GatewayID   string       `json:"gatewayId"`
	Port        int          `json:"port"`
	UserID      string       `json:"-"`
	SourceID    string       `json:"-"`
	SourceKey   string       `json:"-"`
	TargetID    string       `json:"-"`
	TargetKey   string       `json:"-"`
	Permission  string       `json:"-"`
	DeviceID    string       `json:"-"`
	TargetIP    string       `json:"-"`
	Site        int          `json:"-"`
	Network     netip.Prefix `json:"-"`
	ListenerIP  netip.Addr   `json:"-"`
	UDP         bool         `json:"-"`
	ExpiresAt   *time.Time   `json:"expiresAt,omitempty"`
}

const headscaleLocalTCPAction = "gateway.headscale_tcp"

func headscaleLocalTCPPermission(port int) string {
	switch {
	case port == 22:
		return "gateway.ssh"
	case port > 0 && port <= 65535:
		return headscaleLocalTCPAction
	default:
		return ""
	}
}

func (g headscalePolicyGrant) validPort() bool {
	if g.ExpiresAt != nil && !g.ExpiresAt.After(time.Now()) {
		return false
	}
	if g.UDP && (g.Site == 0 || g.DeviceID == "" || g.Permission != "device.headscale_tcp") {
		return false
	}
	if g.Site != 0 {
		if !viaPrefix(g.Site, g.Network).IsValid() {
			return false
		}
		if g.DeviceID == "" {
			return g.Port == 0 && g.SourceID != "" && ((g.Permission == "gateway.read" && g.SourceID == browserAutoNode()) ||
				(g.Scope == "mesh" && g.Permission == "device.headscale_tcp" && g.SourceID != browserAutoNode()))
		}
		return g.Port > 0 && g.Port <= 65535 && g.Network.Bits() == 32 && (g.Permission == "web_request" || g.Permission == "ssh_terminal" || g.Permission == "device.headscale_tcp")
	}
	action := headscaleLocalTCPPermission(g.Port)
	return g.DeviceID == "" && action != "" && (g.Permission == action || g.Port == 22 && g.Permission == "")
}

const headscalePolicyLimit = 4 << 20

func readHeadscaleClientPolicy(ctx context.Context, origin, key string, desired []byte) ([]byte, error) {
	method := http.MethodGet
	var body io.Reader
	if desired != nil {
		method = http.MethodPut
		data, err := json.Marshal(map[string]string{"policy": string(desired)})
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+"/api/v1/policy", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if desired != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var resp *http.Response
	if desired != nil {
		resp, err = headscaleHTTPDoWithTimeout(req, headscalePolicyWriteTimeout)
	} else {
		resp, err = headscaleHTTPClient.Do(req)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Headscale policy %s returned HTTP %d", method, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, headscalePolicyLimit+1))
	if err != nil {
		return nil, err
	}
	var policy struct {
		Policy    string    `json:"policy"`
		UpdatedAt time.Time `json:"updatedAt"`
	}
	if len(data) > headscalePolicyLimit || json.Unmarshal(data, &policy) != nil ||
		policy.UpdatedAt.IsZero() || policy.Policy == "" {
		return nil, errors.New("Headscale did not return a stored database policy")
	}
	return []byte(policy.Policy), nil
}

func headscalePolicySHA(policy []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(policy))
}

func headscaleOwnedPolicy(policy []byte, state headscaleClientPolicyStatus) bool {
	hash := headscalePolicySHA(policy)
	if headscaleClientPolicyEnabled() && (hash == state.AppliedSHA || hash == state.PendingSHA) {
		return true
	}
	var compact bytes.Buffer
	return strings.EqualFold(hash, strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_POLICY_SHA256"))) &&
		json.Compact(&compact, policy) == nil && compact.String() == `{"acls":[]}`
}

func headscaleClientPolicyEnabled() bool {
	return os.Getenv("HEADSCALE_MANAGE_CLIENT_POLICY") == "true"
}

func (a *app) headscaleClientPolicyState(ctx context.Context, origin string) (headscaleClientPolicyStatus, error) {
	var status headscaleClientPolicyStatus
	err := a.db.QueryRowContext(ctx, `SELECT applied_sha256,pending_sha256,checked_at,verified_at,active_grants,last_error
		FROM headscale_client_policy_state WHERE origin=$1`, origin).
		Scan(&status.AppliedSHA, &status.PendingSHA, &status.CheckedAt, &status.VerifiedAt, &status.Active, &status.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return status, err
}

func (a *app) verifyManagedHeadscalePolicy(ctx context.Context, origin, key string) error {
	if !headscaleClientPolicyEnabled() {
		return verifyHeadscaleEnrollmentPolicy(ctx, origin, key, strings.TrimSpace(os.Getenv("HEADSCALE_ENROLL_POLICY_SHA256")))
	}
	state, err := a.headscaleClientPolicyState(ctx, origin)
	if err != nil {
		return err
	}
	policy, err := readHeadscaleClientPolicy(ctx, origin, key, nil)
	if err != nil {
		return err
	}
	if !headscaleOwnedPolicy(policy, state) {
		return errors.New("live Headscale policy differs from the configured deny policy and managed policy versions")
	}
	return nil
}

// Registered nodes can supply approved routes independently of their own
// gateway access. Only mesh and explicit subnet grants confer reader access.
func (g headscalePolicyGrant) effectiveRouteScope() headscalePolicyGrant {
	if g.Scope != "mesh" && g.Scope != "subnet" {
		g.Scope = "provider"
	}
	return g
}

// A single stored scope follows newly bound gateways without copying grant rows.
func (a *app) clientScopes(ctx context.Context, origin string) ([]headscalePolicyGrant, error) {
	rows, err := a.db.QueryContext(ctx, `WITH clients AS (SELECT c.id,c.gateway_scope,c.node_id,c.machine_key`+shareClientSQL+`)
SELECT id::text,gateway_scope,node_id,machine_key,'','','','',NULL::timestamptz FROM clients
UNION ALL SELECT c.id::text,'subnet',c.node_id,c.machine_key,p.id::text,p.node_id,p.machine_key,g.prefix,g.expires_at
FROM headscale_subnet_grants g JOIN clients c ON c.id=g.client_id JOIN clients p ON p.id=g.provider_id ORDER BY 1,2`, origin, browserAutoNode())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scopes []headscalePolicyGrant
	for rows.Next() {
		var g headscalePolicyGrant
		if err := rows.Scan(&g.ClientID, &g.Scope, &g.SourceID, &g.SourceKey, &g.ProviderID, &g.TargetID, &g.TargetKey, &g.Prefix, &g.ExpiresAt); err != nil {
			return nil, err
		}
		scopes = append(scopes, g)
	}
	return scopes, rows.Err()
}

func (a *app) headscalePolicyGrants(ctx context.Context, origin, autoNode string) ([]headscalePolicyGrant, error) {
	return a.gatewayGrantRows(ctx, origin, autoNode, true)
}

func (a *app) gatewayGrantRows(ctx context.Context, origin, autoNode string, expand bool) ([]headscalePolicyGrant, error) {
	// Only policy expansion ($3) requires active ancestors. Administrators
	// must still be able to see and revoke saved grants during suspension.
	rows, err := a.db.QueryContext(ctx, browserClientSQL+`, ports AS (
 SELECT client_id,gateway_db_id,port FROM headscale_client_gateway_grants
 UNION
 SELECT b.id,g.id,v.port FROM (SELECT id FROM browser UNION ALL SELECT id FROM fleet WHERE $3) b CROSS JOIN gateways g CROSS JOIN (VALUES (80),(22)) v(port)
 JOIN gateway_headscale_nodes n ON n.gateway_db_id=g.id AND n.origin=$1 AND n.node_id IS NOT NULL
 ) SELECT c.id::text,g.gateway_id,p.port,c.user_id::text,
		COALESCE(c.node_id,''),COALESCE(c.machine_key,''),COALESCE(n.node_id,''),COALESCE(n.machine_key,''),CASE WHEN $3 AND p.port=80 AND EXISTS (SELECT 1 FROM fleet f WHERE f.id=c.id AND gateway_scope='mesh') THEN 'mesh' ELSE '' END
		FROM ports p JOIN headscale_client_enrollments c ON c.id=p.client_id
		JOIN gateways g ON g.id=p.gateway_db_id LEFT JOIN gateway_headscale_nodes n ON n.gateway_db_id=g.id AND n.origin=c.origin
		WHERE c.origin=$1 AND c.revoked_at IS NULL AND g.deleted_at IS NULL AND g.canteen_id IS NOT NULL AND EXISTS(
   SELECT 1 FROM canteens c JOIN schools s ON s.id=c.school_id
   WHERE c.id=g.canteen_id AND c.deleted_at IS NULL AND s.deleted_at IS NULL
     AND (NOT $3 OR (s.suspended_at IS NULL AND `+activeDepartmentSQL+`)))
 ORDER BY c.id,g.gateway_id,p.port`, origin, autoNode, expand)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := []headscalePolicyGrant{}
	for rows.Next() {
		var g headscalePolicyGrant
		if err := rows.Scan(&g.ClientID, &g.GatewayID, &g.Port, &g.UserID, &g.SourceID, &g.SourceKey, &g.TargetID, &g.TargetKey, &g.Scope); err != nil {
			return nil, err
		}
		g.Permission = headscaleLocalTCPPermission(g.Port)
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

func verifiedHeadscaleNodeAddresses(nodes []headscaleNodeDetails) func(string, string) netip.Addr {
	return verifiedNodeAddresses(nodes, netip.MustParsePrefix("100.64.0.0/10"))
}
func verifiedNodeAddresses(nodes []headscaleNodeDetails, addrRange netip.Prefix) func(string, string) netip.Addr {
	addresses := make(map[string]netip.Addr)
	ipCount := make(map[netip.Addr]int)
	nodeCount := make(map[string]int)
	keys := make(map[string]string)
	for _, node := range nodes {
		nodeCount[node.ID]++
		keys[node.ID] = node.MachineKey
		for _, ip := range node.IPAddresses {
			addr, err := netip.ParseAddr(ip)
			if err == nil && addrRange.Contains(addr) {
				ipCount[addr]++
				addresses[node.ID] = addr
			}
		}
	}
	return func(id, machineKey string) netip.Addr {
		addr := addresses[id]
		if id != "" && machineKey != "" && nodeCount[id] == 1 && keys[id] == machineKey && ipCount[addr] == 1 {
			return addr
		}
		return netip.Addr{}
	}
}

func buildHeadscaleClientPolicy(grants []headscalePolicyGrant, nodes []headscaleNodeDetails) ([]byte, int, error) {
	return compileHeadscalePolicy(grants, nodes, nil)
}

func compileHeadscalePolicy(grants []headscalePolicyGrant, nodes []headscaleNodeDetails, routes browserRoutes) ([]byte, int, error) {
	type acl struct {
		Action string   `json:"action"`
		Proto  string   `json:"proto,omitempty"`
		Src    []string `json:"src"`
		Dst    []string `json:"dst"`
	}
	browserNode := os.Getenv("HEADSCALE_BROWSER_NODE_ID")
	resolveAddress := verifiedHeadscaleNodeAddresses(nodes)
	resolve6 := verifiedNodeAddresses(nodes, netip.MustParsePrefix("fd7a:115c:a1e0::/48"))
	destinations := make(map[string]map[string]bool)
	active := 0
	// Only explicit, verified membership. Never use a tailnet-wide wildcard.
	var peers, clientRoutes []string
	var meshRules []acl
	addresses := func(id, key string) []string {
		var out []string
		for _, ip := range []netip.Addr{resolveAddress(id, key), resolve6(id, key)} {
			if ip.IsValid() {
				out = append(out, ip.String())
			}
		}
		return out
	}
	allPorts := func(ips []string) []string {
		out := make([]string, len(ips))
		for i, ip := range ips {
			out[i] = ip + ":*"
		}
		return out
	}
	for _, g := range grants {
		if g.Scope == "subnet" {
			src := addresses(g.SourceID, g.SourceKey)
			if (g.ExpiresAt == nil || g.ExpiresAt.After(time.Now())) && len(src) > 0 && g.SourceID != browserNode && g.SourceID != g.TargetID && subnetServing(nodes, g.TargetID, g.TargetKey, g.Prefix, resolveAddress) {
				meshRules = append(meshRules, acl{Action: "accept", Src: src, Dst: []string{g.Prefix + ":*"}})
				active++
			}
			continue
		}
		if (g.Scope == "provider" || g.Scope == "mesh") && g.GatewayID == "" && g.TargetID == "" && g.SourceID != browserNode {
			if g.Scope == "mesh" {
				peers = append(peers, addresses(g.SourceID, g.SourceKey)...)
			}
			for _, r := range clientSubnets(nodes, g.SourceID, g.SourceKey, true, resolveAddress) {
				if r.Serving && r.Approved && r.Advertised && r.Reason == "" {
					clientRoutes = append(clientRoutes, r.Prefix)
				}
			}
			continue
		}
		source := resolveAddress(g.SourceID, g.SourceKey)
		target := resolveAddress(g.TargetID, g.TargetKey)
		if g.Scope == "share" {
			if g.SourceID != browserNode || !source.IsValid() || g.TargetID == browserNode || g.DeviceID == "" || g.Port < 1 || g.Port > 65535 || g.ExpiresAt != nil && !g.ExpiresAt.After(time.Now()) {
				continue
			}
			ip, ok := clientShareTarget(nodes, g.TargetID, g.TargetKey, g.ShareSubnet, g.TargetIP, resolveAddress)
			if !ok {
				continue
			}
			addr := netip.MustParseAddr(ip)
			if routes != nil {
				routes[browserTarget{kind: "share", device: g.DeviceID, host: ip, port: g.Port}] = browserRoute{source, netip.AddrPortFrom(addr, uint16(g.Port)), g}
			}
			src := source.String()
			if destinations[src] == nil {
				destinations[src] = map[string]bool{}
			}
			destinations[src][fmt.Sprintf("%s:%d", ip, g.Port)] = true
			active++
			continue
		}
		if !g.validPort() || g.SourceID == g.TargetID || !source.IsValid() || !target.IsValid() {
			continue
		}
		if g.ListenerIP.IsValid() && target != g.ListenerIP {
			continue
		}
		if g.Scope == "mesh" && g.Site == 0 && g.Port == 80 && g.SourceID != browserNode && g.TargetID != browserNode {
			client, gateway := addresses(g.SourceID, g.SourceKey), addresses(g.TargetID, g.TargetKey)
			meshRules = append(meshRules, acl{Action: "accept", Src: client, Dst: allPorts(gateway)}, acl{Action: "accept", Src: gateway, Dst: allPorts(client)})
			active++
			continue
		}
		dst := fmt.Sprintf("%s:%d", target, g.Port)
		if g.Site != 0 {
			source = resolve6(g.SourceID, g.SourceKey)
			if !source.IsValid() {
				continue
			}
			prefix := viaPrefix(g.Site, g.Network)
			if g.Port == 0 {
				dst = prefix.String() + ":*"
				if g.Scope == "mesh" {
					meshRules = append(meshRules, acl{Action: "accept", Src: []string{source.String()}, Dst: []string{dst}})
					active++
					continue
				}
			} else {
				dst = fmt.Sprintf("%s:%d", prefix, g.Port)
			}
		}
		if routes != nil && g.SourceID == browserNode {
			routes.add(g, source, target)
		}
		src := source.String()
		if g.UDP {
			src = "udp " + src
		}
		if destinations[src] == nil {
			destinations[src] = make(map[string]bool)
		}
		destinations[src][dst] = true
		active++
	}
	sources := make([]string, 0, len(destinations))
	for src := range destinations {
		sources = append(sources, src)
	}
	sort.Strings(sources)
	acls := make([]acl, 0, len(sources))
	for _, src := range sources {
		dst := make([]string, 0, len(destinations[src]))
		for target := range destinations[src] {
			dst = append(dst, target)
		}
		sort.Strings(dst)
		proto := "tcp"
		if strings.HasPrefix(src, "udp ") {
			proto = "udp"
			src = strings.TrimPrefix(src, "udp ")
		}
		acls = append(acls, acl{Action: "accept", Proto: proto, Src: []string{src}, Dst: dst})
	}
	if len(peers) > 0 {
		sort.Strings(peers)
		sort.Strings(clientRoutes)
		meshRules = append(meshRules, acl{Action: "accept", Src: peers, Dst: allPorts(append(peers, clientRoutes...))})
		active++
	}
	sort.Slice(meshRules, func(i, j int) bool {
		a, b := meshRules[i], meshRules[j]
		if a.Src[0] != b.Src[0] {
			return a.Src[0] < b.Src[0]
		}
		return a.Dst[0] < b.Dst[0]
	})
	acls = append(acls, meshRules...)
	policy, err := json.Marshal(struct {
		ACLs []acl `json:"acls"`
	}{acls})
	return policy, active, err
}

func headscaleClientPolicyConfig() (string, string, string, error) {
	origin := strings.TrimSuffix(strings.TrimSpace(os.Getenv("HEADSCALE_URL")), "/")
	key := strings.TrimSpace(os.Getenv("HEADSCALE_API_KEY"))
	endpoint, err := headscaleNodeURL(origin)
	if err != nil || key == "" || strings.ContainsAny(key, " \t\r\n") {
		return "", "", "", errors.New("invalid Headscale policy configuration")
	}
	return origin, key, endpoint, nil
}

func (a *app) syncHeadscaleClientPolicy(ctx context.Context) (result headscaleClientPolicyStatus, resultErr error) {
	a.headscalePolicyMu.Lock()
	defer a.headscalePolicyMu.Unlock()
	var recordOrigin string
	defer func() {
		if resultErr != nil {
			a.mu.Lock()
			// Only established shares can finish the previous verification window on a transport outage.
			var transport *url.Error
			if errors.As(resultErr, &transport) && transport.Op == "Get" {
				if prev := a.headscaleAccessSnapshot; prev != nil {
					a.shareGraceUntil = prev.verifiedAt.Add(45 * time.Second)
				}
			} else {
				a.shareGraceUntil = time.Time{}
			}
			a.headscaleAccessSnapshot = nil
			a.browserRoutes = nil
			a.mu.Unlock()
			result.LastError = resultErr.Error()
			if a.db != nil && recordOrigin != "" {
				recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				_, err := a.db.ExecContext(recordCtx, `INSERT INTO headscale_client_policy_state(origin,checked_at,last_error)
					VALUES ($1,now(),$2) ON CONFLICT(origin) DO UPDATE SET checked_at=now(),last_error=EXCLUDED.last_error`, recordOrigin, result.LastError)
				resultErr = errors.Join(resultErr, err)
			}
		}
	}()
	if a.db == nil || !headscaleClientPolicyEnabled() {
		return headscaleClientPolicyStatus{}, errors.New("Headscale client policy management is disabled")
	}
	origin, key, endpoint, err := headscaleClientPolicyConfig()
	if err != nil {
		return headscaleClientPolicyStatus{}, err
	}
	recordOrigin = origin
	lock, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return headscaleClientPolicyStatus{}, err
	}
	defer lock.Rollback()
	if _, err = lock.ExecContext(ctx, `SELECT pg_advisory_xact_lock(733482254103029713)`); err != nil {
		return headscaleClientPolicyStatus{}, err
	}
	status, err := a.headscaleClientPolicyState(ctx, origin)
	if err != nil {
		return status, err
	}
	err = a.reconcileHeadscaleClientPolicy(ctx, origin, key, endpoint, status)
	if err != nil {
		return status, err
	}
	return a.headscaleClientPolicyState(ctx, origin)
}

func (a *app) reconcileHeadscaleClientPolicy(ctx context.Context, origin, key, endpoint string, status headscaleClientPolicyStatus) error {
	allowed, err := a.authorizedHeadscalePolicyGrants(ctx, origin)
	if err != nil {
		return err
	}
	var nodes []headscaleNodeDetails
	if len(allowed) > 0 {
		nodes, err = readHeadscaleNodeDetails(ctx, endpoint, key)
		if err != nil {
			return err
		}
	}
	return a.publishHeadscaleClientPolicy(ctx, origin, key, status, allowed, nodes)
}

func (a *app) authorizedHeadscalePolicyGrants(ctx context.Context, origin string) ([]headscalePolicyGrant, error) {
	grants, err := a.headscalePolicyGrants(ctx, origin, browserAutoNode())
	if err != nil {
		return nil, err
	}
	if headscaleLANEnabled() {
		lanGrants, err := a.headscaleLANPolicyGrants(ctx, origin)
		if err != nil {
			return nil, err
		}
		grants = append(grants, lanGrants...)
	}
	// Grants for several ports or clients may use the same permission.
	// Reuse only within this sync. Listener readiness remains per grant.
	type permissionKey struct{ user, gateway, device, action string }
	checked := make(map[permissionKey]bool)
	allowed := grants[:0]
	for _, grant := range grants {
		if !grant.validPort() {
			continue
		}
		if grant.DeviceID == "" && grant.Site == 0 && headscaleUserspaceEnabled() {
			grant.ListenerIP = a.headscaleLocalReadyAddress(grant)
			if !grant.ListenerIP.IsValid() {
				continue
			}
		}
		k := permissionKey{grant.UserID, grant.GatewayID, grant.DeviceID, grant.Permission}
		ok, found := checked[k]
		if !found {
			if grant.DeviceID != "" {
				ok, err = a.tenantDeviceAllowed(ctx, k.user, k.device, k.action)
			} else {
				ok, err = a.tenantGatewayAllowed(ctx, k.user, k.gateway, k.action)
			}
			if err != nil {
				return nil, err
			}
			checked[k] = ok
		}
		if ok {
			allowed = append(allowed, grant)
		}
	}
	scopes, err := a.clientScopes(ctx, origin)
	if err != nil {
		return nil, err
	}
	for _, g := range scopes {
		if g.ExpiresAt != nil && !g.ExpiresAt.After(time.Now()) {
			continue
		}
		allowed = append(allowed, g.effectiveRouteScope())
	}
	shared, err := a.clientShareGrants(ctx, origin)
	return append(allowed, shared...), err
}

func (a *app) publishHeadscaleClientPolicy(ctx context.Context, origin, key string, status headscaleClientPolicyStatus, allowed []headscalePolicyGrant, nodes []headscaleNodeDetails) error {
	routes := make(browserRoutes)
	desired, active, err := compileHeadscalePolicy(allowed, nodes, routes)
	if err != nil {
		return err
	}
	digest := headscalePolicySHA(desired)
	policy, err := readHeadscaleClientPolicy(ctx, origin, key, nil)
	if err != nil {
		return err
	}
	if !headscaleOwnedPolicy(policy, status) {
		return errors.New("live Headscale policy differs from the configured deny policy and managed policy versions")
	}
	if !bytes.Equal(policy, desired) {
		cfg := headscaleClientConfig{origin: origin, apiKey: key}
		if err := cfg.request(ctx, "policy/check", map[string]string{"policy": string(desired)}, &struct{}{}); err != nil {
			return fmt.Errorf("Headscale policy check failed: %w", err)
		}
		// Persist the candidate before publishing it so an interrupted response can
		// be reconciled on the next attempt without adopting an unrelated policy.
		_, err = a.db.ExecContext(ctx, `INSERT INTO headscale_client_policy_state(origin,pending_sha256,checked_at,last_error)
			VALUES ($1,$2,now(),'Headscale policy update awaiting verification') ON CONFLICT(origin) DO UPDATE
			SET applied_sha256=$3,pending_sha256=$2,checked_at=now(),last_error=EXCLUDED.last_error`,
			origin, digest, headscalePolicySHA(policy))
		if err != nil {
			return err
		}
		_, writeErr := readHeadscaleClientPolicy(ctx, origin, key, desired)
		if writeErr != nil && !headscaleRequestTimedOut(writeErr) {
			return writeErr
		}
		// A timed-out write may have reached Headscale. Verify it before deciding
		// whether the pending policy was applied, and never repeat the write here.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		policy, err = readHeadscaleClientPolicy(readCtx, origin, key, nil)
		cancel()
		if err != nil {
			return err
		}
		if !bytes.Equal(policy, desired) {
			return errors.New("Headscale policy readback differs from the submitted policy")
		}
	}
	_, err = a.db.ExecContext(ctx, `INSERT INTO headscale_client_policy_state(origin,applied_sha256,checked_at,verified_at,active_grants)
		VALUES ($1,$2,now(),now(),$3) ON CONFLICT(origin) DO UPDATE SET applied_sha256=$2,pending_sha256='',
		checked_at=now(),verified_at=now(),active_grants=$3,last_error=''`, origin, digest, active)
	if err == nil {
		snapshot := newHeadscaleAccessSnapshot(allowed, nodes)
		a.mu.Lock()
		previous := a.headscaleAccessSnapshot
		for gateway, lease := range a.headscaleGatewayLeases {
			access := snapshot.gateways[gateway]
			if !time.Now().Before(lease.until) || access == nil ||
				access.targetID != lease.targetID || access.targetKey != lease.targetKey || access.targetIP != lease.address {
				delete(a.headscaleGatewayLeases, gateway)
				continue
			}
			ports := make(map[int]bool, len(access.tcp))
			for _, forward := range access.tcp {
				ports[forward.Port] = true
			}
			for port := range lease.ports {
				if !ports[port] {
					delete(lease.ports, port)
					delete(lease.sources, port)
					continue
				}
				for source := range lease.sources[port] {
					if !access.sources[port][source] {
						delete(lease.sources[port], source)
					}
				}
			}
			if len(lease.ports) == 0 {
				delete(a.headscaleGatewayLeases, gateway)
			}
		}
		a.browserRoutes = routes
		a.headscaleAccessSnapshot = snapshot
		a.shareGraceUntil = time.Time{}
		a.mu.Unlock()
		if (previous == nil && !snapshot.expiresAt.IsZero()) || (previous != nil && !previous.expiresAt.Equal(snapshot.expiresAt)) {
			a.wakeHeadscaleClientPolicy()
		}
		if digest != status.AppliedSHA || previous == nil {
			a.refreshHeadscaleGateways(previous, snapshot)
		}
	}
	return err
}

const recoveringGatewaysSQL = `SELECT COALESCE(string_agg(g.gateway_id,','),'') FROM gateway_headscale_nodes n
 JOIN gateways g ON g.id=n.gateway_db_id JOIN canteens c ON c.id=g.canteen_id JOIN schools s ON s.id=c.school_id
 WHERE n.origin=$1 AND n.node_id IS NOT NULL AND g.deleted_at IS NULL AND ` + activeDepartmentSQL + `
 AND s.deleted_at IS NULL AND s.suspended_at IS NULL AND g.last_heartbeat>now()-interval '90 seconds'`

func (a *app) runHeadscaleClientPolicySync(ctx context.Context) {
	if a.db == nil || !headscaleClientPolicyEnabled() {
		return
	}
	// Do not replace a verified live policy with an empty listener set
	// while authenticated gateways are reconnecting after server restart.
	// An expired or imminent grant takes precedence over this short window.
	if headscaleUserspaceEnabled() && headscaleEnrollmentEnabled() {
		var recovering string
		var expiryPending bool
		if a.db.QueryRowContext(ctx, `SELECT (`+recoveringGatewaysSQL+`),
			EXISTS(SELECT 1 FROM headscale_subnet_grants WHERE expires_at<=now()+interval '20 seconds'
			UNION ALL SELECT 1 FROM headscale_device_grants WHERE expires_at<=now()+interval '20 seconds'
			UNION ALL SELECT 1 FROM device_shares WHERE revoked_at IS NULL AND expires_at<=now()+interval '20 seconds')`,
			strings.TrimRight(os.Getenv("HEADSCALE_URL"), "/")).Scan(&recovering, &expiryPending) == nil && recovering != "" && !expiryPending {
			a.waitForGatewayListeners(ctx, strings.Split(recovering, ","), 20*time.Second)
			if ctx.Err() != nil {
				return
			}
		}
	}
	failures := 0
	var deadline time.Time
	for {
		syncCtx, cancel := context.WithTimeout(ctx, headscalePolicySyncTimeout)
		_, err := a.syncHeadscaleClientPolicy(syncCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("Headscale client policy synchronization failed: %v", err)
		}
		a.mu.RLock()
		snapshot := a.headscaleAccessSnapshot
		a.mu.RUnlock()
		delay := 20 * time.Second
		if err == nil {
			failures = 0
		} else {
			failures++
		}
		if failures > 0 && failures <= 3 {
			delay = 3 * time.Second
		}
		if err == nil && snapshot != nil {
			deadline = snapshot.expiresAt
		}
		retry := time.NewTimer(delay)
		var expiry <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() && deadline.After(time.Now()) {
			timer = time.NewTimer(time.Until(deadline))
			expiry = timer.C
		} else if err == nil && !deadline.IsZero() {
			// The deadline passed while the policy was being written.
			retry.Stop()
			retry = time.NewTimer(0)
		}
		select {
		case <-ctx.Done():
			retry.Stop()
			if timer != nil {
				timer.Stop()
			}
			return
		case <-a.headscalePolicyWake:
		case <-retry.C:
		case <-expiry:
		}
		retry.Stop()
		if timer != nil {
			timer.Stop()
		}
	}
}

// A buffered wake coalesces bursts while preserving the next reconciliation.
func (a *app) wakeHeadscaleClientPolicy() {
	if a.headscalePolicyWake == nil || !headscaleClientPolicyEnabled() {
		return
	}
	select {
	case a.headscalePolicyWake <- struct{}{}:
	default:
	}
}

// The snapshot is replaced only after the live policy has been read back.
type headscaleAccessSnapshot struct {
	connections map[string][]clientConnection
	verifiedAt  time.Time
	expiresAt   time.Time
	gateways    map[string]*headscaleGatewayAccess
	readyRoutes map[string][]netip.Prefix
}

type headscaleGatewayAccess struct {
	targetID, targetKey string
	targetIP            netip.Addr
	expiresAt           time.Time
	tcp                 []headscaleLocalTCPForward
	sources             map[int]map[headscaleGatewaySource]bool
	udp                 []netip.AddrPort
	mesh                []netip.Addr
}

type headscaleGatewaySource struct{ id, key string }

func newHeadscaleAccessSnapshot(grants []headscalePolicyGrant, nodes []headscaleNodeDetails) *headscaleAccessSnapshot {
	snapshot := &headscaleAccessSnapshot{connections: make(map[string][]clientConnection), verifiedAt: time.Now(), gateways: make(map[string]*headscaleGatewayAccess), readyRoutes: verifiedViaRoutes(grants, nodes)}
	resolve4 := verifiedHeadscaleNodeAddresses(nodes)
	resolve6 := verifiedNodeAddresses(nodes, netip.MustParsePrefix("fd7a:115c:a1e0::/48"))
	type ports struct {
		targetID, targetKey string
		targetIP            netip.Addr
		tcp                 map[int]map[netip.Addr]bool
		udp                 map[netip.AddrPort]bool
		sources             map[int]map[headscaleGatewaySource]bool
		management          netip.Addr
		mesh                []netip.Addr
		expiresAt           time.Time
	}
	byGateway := make(map[string]*ports)
	for _, grant := range grants {
		if grant.ExpiresAt != nil && (snapshot.expiresAt.IsZero() || grant.ExpiresAt.Before(snapshot.expiresAt)) {
			snapshot.expiresAt = *grant.ExpiresAt
		}
		if grant.Scope == "share" || !grant.validPort() || grant.SourceID == grant.TargetID {
			continue
		}
		target := resolve4(grant.TargetID, grant.TargetKey)
		source := resolve4(grant.SourceID, grant.SourceKey)
		if grant.Site != 0 {
			source = resolve6(grant.SourceID, grant.SourceKey)
		}
		if !source.IsValid() || !target.IsValid() || (grant.ListenerIP.IsValid() && target != grant.ListenerIP) {
			continue
		}
		if grant.ClientID != "" && grant.SourceID != browserAutoNode() {
			dest := clientConnection{Gateway: grant.GatewayID, Port: grant.Port, UDP: grant.UDP, Expires: grant.ExpiresAt}
			if grant.Site != 0 {
				dest.Site = grant.Site
				dest.Network = grant.Network.String()
			} else {
				dest.Address = target.String()
				if grant.Scope == "mesh" {
					dest.Port = 0
				}
			}
			snapshot.connections[grant.ClientID] = append(snapshot.connections[grant.ClientID], dest)
		}
		p := byGateway[grant.GatewayID]
		if p == nil {
			p = &ports{targetID: grant.TargetID, targetKey: grant.TargetKey, targetIP: target, tcp: make(map[int]map[netip.Addr]bool), udp: make(map[netip.AddrPort]bool), sources: make(map[int]map[headscaleGatewaySource]bool)}
			byGateway[grant.GatewayID] = p
		}
		if grant.ExpiresAt != nil && (p.expiresAt.IsZero() || grant.ExpiresAt.Before(p.expiresAt)) {
			p.expiresAt = *grant.ExpiresAt
		}
		if grant.UDP {
			prefix := viaPrefix(grant.Site, grant.Network)
			if prefix.IsValid() {
				p.udp[netip.AddrPortFrom(prefix.Addr(), uint16(grant.Port))] = true
			}
		} else if grant.Site == 0 && grant.ListenerIP.IsValid() {
			if p.tcp[grant.Port] == nil {
				p.tcp[grant.Port] = make(map[netip.Addr]bool)
				p.sources[grant.Port] = make(map[headscaleGatewaySource]bool)
			}
			p.tcp[grant.Port][source] = true
			p.sources[grant.Port][headscaleGatewaySource{grant.SourceID, grant.SourceKey}] = true
			if grant.Scope == "mesh" && grant.Port == 80 && grant.SourceID != browserAutoNode() {
				p.mesh = append(p.mesh, source)
				if ip := resolve6(grant.SourceID, grant.SourceKey); ip.IsValid() {
					p.mesh = append(p.mesh, ip)
				}
			}
			if grant.Port == 80 && grant.SourceID == os.Getenv("HEADSCALE_BROWSER_NODE_ID") {
				p.management = source
			}
		}
	}
	for gateway, p := range byGateway {
		sort.Slice(p.mesh, func(i, j int) bool { return p.mesh[i].Less(p.mesh[j]) })
		access := &headscaleGatewayAccess{mesh: p.mesh, expiresAt: p.expiresAt, targetID: p.targetID, targetKey: p.targetKey, targetIP: p.targetIP, sources: p.sources}
		for port, sources := range p.tcp {
			// Explicit IPv4 listeners take precedence over tsnet fallback handlers.
			for _, ip := range p.mesh {
				if ip.Is4() {
					sources[ip] = true
				}
			}
			forward := headscaleLocalTCPForward{Port: port}
			if port == 80 {
				forward.ManagementIP = p.management
			}
			for source := range sources {
				forward.Sources = append(forward.Sources, source)
			}
			sort.Slice(forward.Sources, func(i, j int) bool { return forward.Sources[i].Less(forward.Sources[j]) })
			access.tcp = append(access.tcp, forward)
		}
		sort.Slice(access.tcp, func(i, j int) bool { return access.tcp[i].Port < access.tcp[j].Port })
		for endpoint := range p.udp {
			access.udp = append(access.udp, endpoint)
		}
		sort.Slice(access.udp, func(i, j int) bool { return access.udp[i].Compare(access.udp[j]) < 0 })
		snapshot.gateways[gateway] = access
	}
	return snapshot
}

func (a *app) headscaleGatewayAccess(ctx context.Context, gatewayID string, nodes []headscaleNodeDetails) *headscaleGatewayAccess {
	if !headscaleClientPolicyEnabled() || ctx.Err() != nil {
		return nil
	}
	a.mu.RLock()
	snapshot := a.headscaleAccessSnapshot
	a.mu.RUnlock()
	if snapshot == nil || time.Since(snapshot.verifiedAt) > 45*time.Second {
		return nil
	}
	access := snapshot.gateways[gatewayID]
	if access == nil || (!access.expiresAt.IsZero() && !time.Now().Before(access.expiresAt)) {
		return nil
	}
	found := false
	seen := false
	for _, node := range nodes {
		if node.ID != access.targetID {
			continue
		}
		if seen || node.MachineKey != access.targetKey {
			return nil
		}
		seen = true
		for _, ip := range node.IPAddresses {
			if ip == access.targetIP.String() {
				found = true
			}
		}
	}
	if !found {
		return nil
	}
	return access
}

func headscalePolicyCoversGrant(policy, subset []byte) bool {
	type rules struct {
		ACLs []struct {
			Proto string
			Src   []string
			Dst   []string
		}
	}
	var live, wanted rules
	if json.Unmarshal(policy, &live) != nil || json.Unmarshal(subset, &wanted) != nil ||
		len(wanted.ACLs) != 1 || len(wanted.ACLs[0].Src) != 1 || len(wanted.ACLs[0].Dst) != 1 {
		return false
	}
	rule := wanted.ACLs[0]
	for _, acl := range live.ACLs {
		if acl.Proto == rule.Proto && len(acl.Src) == 1 && acl.Src[0] == rule.Src[0] {
			for _, dst := range acl.Dst {
				if dst == rule.Dst[0] {
					return true
				}
			}
		}
	}
	return false
}

func (a *app) adminHeadscaleClientGrants(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.requireAdmin(w, r) {
		return
	}
	if a.db == nil || !headscaleClientPolicyEnabled() {
		http.Error(w, "Headscale client policy management is disabled", http.StatusServiceUnavailable)
		return
	}
	origin, _, _, err := headscaleClientPolicyConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		grants, err := a.gatewayGrantRows(ctx, origin, "", false)
		if err == nil {
			var scopes []headscalePolicyGrant
			scopes, err = a.clientScopes(ctx, origin)
			for _, g := range scopes {
				if g.Scope != "" {
					grants = append(grants, g)
				}
			}
		}
		if err != nil {
			http.Error(w, "could not load client grants", http.StatusInternalServerError)
			return
		}
		status, err := a.headscaleClientPolicyState(ctx, origin)
		if err != nil {
			http.Error(w, "could not load policy status", http.StatusInternalServerError)
			return
		}
		jsonOut(w, map[string]any{"grants": grants, "status": status, "browserAutoNode": browserAutoNode()})
	case http.MethodPost:
		var input struct {
			ProviderID, Prefix string
			Scope              string
			ClientID           string
			GatewayID          string
			Port               int
			Enabled            *bool
			ExpiresAt          *time.Time `json:"expiresAt"`
		}
		parser := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		parser.DisallowUnknownFields()
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if contentType != "application/json" || parser.Decode(&input) != nil || parser.Decode(new(any)) != io.EOF || input.ClientID == "" ||
			input.Enabled == nil ||
			(input.Scope == "" && (input.GatewayID == "" || headscaleLocalTCPPermission(input.Port) == "")) ||
			(input.Scope != "" && ((input.Scope != "all" && input.Scope != "mesh" && input.Scope != "subnet") || input.GatewayID != "" || input.Port != 0)) ||
			(input.ExpiresAt != nil && (input.Scope != "subnet" || *input.Enabled && !input.ExpiresAt.After(time.Now()))) {
			http.Error(w, "client ID, gateway ID, a valid gateway TCP port and enabled are required", http.StatusBadRequest)
			return
		}
		tx, err := a.db.BeginTx(ctx, nil)
		if err != nil {
			http.Error(w, "could not save client gateway grant", http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()
		action := "headscale_client_gateway_grant_removed"
		auditDetail := fmt.Sprintf("gateway=%s tcp=%d", input.GatewayID, input.Port)
		if input.Scope == "subnet" {
			if input.ProviderID == "" || input.ProviderID == input.ClientID || !clientSubnetAllowed(input.Prefix) {
				http.Error(w, "请选择其他客户端的有效子网", 400)
				return
			}
			auditDetail = fmt.Sprintf("client=%s provider=%s subnet=%s", input.ClientID, input.ProviderID, input.Prefix)
			if *input.Enabled {
				action = "headscale_subnet_grant_added"
				if err = saveSubnetGrant(ctx, tx, origin, input.ClientID, input.ProviderID, input.Prefix, input.ExpiresAt); err != nil {
					http.Error(w, "路由或客户端不可用，请刷新后重试", 409)
					return
				}
			} else {
				action = "headscale_subnet_grant_removed"
				_, err = tx.ExecContext(ctx, `DELETE FROM headscale_subnet_grants g USING headscale_client_enrollments c WHERE c.origin=$1 AND c.id=g.client_id AND c.id::text=$2 AND g.provider_id::text=$3 AND g.prefix=$4`, origin, input.ClientID, input.ProviderID, input.Prefix)
			}
		} else if input.Scope != "" {
			if *input.Enabled && input.Scope == "mesh" && !headscaleLANEnabled() {
				http.Error(w, "内网访问未启用", 409)
				return
			}
			scope := ""
			if *input.Enabled {
				scope = input.Scope
				action = "headscale_client_gateway_grant_added"
			}
			auditDetail = fmt.Sprintf("client=%s scope=%s", input.ClientID, input.Scope)
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE headscale_client_enrollments c SET gateway_scope=$4
              WHERE c.id::text=$1 AND c.origin=$2 AND c.node_id<>$3 AND c.revoked_at IS NULL
              AND c.application_state='registered' AND ($4<>'' OR gateway_scope=$5)
              AND EXISTS(SELECT 1 FROM users u WHERE u.id=c.user_id AND NOT u.disabled AND u.deleted_at IS NULL)`,
				input.ClientID, origin, browserAutoNode(), scope, input.Scope)
			if err == nil {
				var count int64
				count, err = result.RowsAffected()
				if err == nil && count == 0 {
					http.Error(w, "客户端或授权已变更，请刷新后重试", 409)
					return
				}
			}
		} else if *input.Enabled {
			action = "headscale_client_gateway_grant_added"
			var userID string
			err = tx.QueryRowContext(ctx, `SELECT user_id::text FROM headscale_client_enrollments
				WHERE id::text=$1 AND origin=$2 AND revoked_at IS NULL AND node_id IS NOT NULL AND node_id<>$3`, input.ClientID, origin, browserAutoNode()).Scan(&userID)
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "confirmed client node not found", http.StatusNotFound)
				return
			}
			if err != nil {
				http.Error(w, "could not load client node", http.StatusInternalServerError)
				return
			}
			allowed, err := a.tenantGatewayAllowed(ctx, userID, input.GatewayID, headscaleLocalTCPPermission(input.Port))
			if err != nil {
				http.Error(w, "could not check client gateway permission", http.StatusInternalServerError)
				return
			}
			if !allowed {
				http.Error(w, "client owner lacks permission for the gateway TCP port", http.StatusForbidden)
				return
			}
			var result sql.Result
			result, err = tx.ExecContext(ctx, `INSERT INTO headscale_client_gateway_grants(client_id,gateway_db_id,port)
				SELECT c.id,g.id,$4 FROM headscale_client_enrollments c CROSS JOIN gateways g
				WHERE c.id::text=$1 AND c.origin=$2 AND c.revoked_at IS NULL AND c.node_id IS NOT NULL
					AND g.gateway_id=$3 AND g.deleted_at IS NULL AND EXISTS(
						SELECT 1 FROM gateway_headscale_nodes n WHERE n.gateway_db_id=g.id AND n.origin=$2 AND n.node_id IS NOT NULL)
				ON CONFLICT (client_id,gateway_db_id,port) DO UPDATE SET port=EXCLUDED.port`,
				input.ClientID, origin, input.GatewayID, input.Port)
			if err == nil {
				affected, countErr := result.RowsAffected()
				err = countErr
				if err == nil && affected == 0 {
					http.Error(w, "active confirmed client or gateway node not found", http.StatusConflict)
					return
				}
			}
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM headscale_client_gateway_grants p USING headscale_client_enrollments c,gateways g
				WHERE p.client_id=c.id AND p.gateway_db_id=g.id AND c.id::text=$1 AND c.origin=$2 AND g.gateway_id=$3 AND p.port=$4`,
				input.ClientID, origin, input.GatewayID, input.Port)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,target_user_id,action,outcome,result,started_at,ended_at)
                SELECT $1::uuid,c.user_id,$3,'success',$4,now(),now()
                FROM headscale_client_enrollments c WHERE c.id::text=$2 AND c.origin=$5`,
				principal(r).UserID, input.ClientID, action, auditDetail, origin)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			http.Error(w, "could not save client gateway grant", http.StatusInternalServerError)
			return
		}
		status, err := a.syncHeadscaleClientPolicy(ctx)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			jsonOut(w, map[string]any{"saved": true, "verified": false, "status": status, "error": err.Error()})
			return
		}
		jsonOut(w, map[string]any{"saved": true, "verified": true, "status": status})
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// A wake can belong to a different gateway. During cold start wait for
// the last recently connected gateway, bounded by the old lease window.
func (a *app) waitForGatewayListeners(ctx context.Context, gateways []string, limit time.Duration) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		a.mu.RLock()
		ready := true
		for _, id := range gateways {
			c := a.conns[id]
			if c == nil || len(c.headscaleLAN.localReady) == 0 {
				ready = false
				break
			}
		}
		a.mu.RUnlock()
		if ready {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-a.headscalePolicyWake:
		}
	}
}
