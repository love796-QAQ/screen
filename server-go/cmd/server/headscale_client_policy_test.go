package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestHeadscalePolicyWakeCoalesces(t *testing.T) {
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	a := &app{headscalePolicyWake: make(chan struct{}, 1)}
	a.wakeHeadscaleClientPolicy()
	a.wakeHeadscaleClientPolicy()
	if got := len(a.headscalePolicyWake); got != 1 {
		t.Fatalf("expected one coalesced reconciliation request, got %d", got)
	}
	<-a.headscalePolicyWake
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "false")
	a.wakeHeadscaleClientPolicy()
	if len(a.headscalePolicyWake) != 0 {
		t.Fatal("disabled policy management was signaled")
	}
}

func TestBuildHeadscaleClientPolicyRestrictsVerifiedEndpoints(t *testing.T) {
	node := func(id, machine, ip string) headscaleNodeDetails {
		return headscaleNodeDetails{headscaleNode: headscaleNode{ID: id, IPAddresses: []string{ip}}, MachineKey: machine}
	}
	nodes := []headscaleNodeDetails{
		node("1", "client", "100.64.0.1"), node("2", "gateway", "100.64.0.2"),
		node("3", "lan", "192.168.1.1"), node("4", "duplicate", "100.64.0.3"),
		node("5", "duplicate-two", "100.64.0.3"),
	}
	grants := []headscalePolicyGrant{
		{SourceID: "1", SourceKey: "client", TargetID: "2", TargetKey: "gateway", Port: 22},
		{SourceID: "1", SourceKey: "wrong", TargetID: "2", TargetKey: "gateway", Port: 22},
		{SourceID: "1", SourceKey: "client", TargetID: "2", TargetKey: "gateway", Port: 443},
		{SourceID: "1", SourceKey: "client", TargetID: "2", TargetKey: "gateway", Port: 65536, Permission: headscaleLocalTCPAction},
		{SourceID: "1", SourceKey: "client", TargetID: "3", TargetKey: "lan", Port: 22},
		{SourceID: "1", SourceKey: "client", TargetID: "4", TargetKey: "duplicate", Port: 22},
	}
	policy, count, err := buildHeadscaleClientPolicy(grants, nodes)
	if err != nil || count != 1 || string(policy) != `{"acls":[{"action":"accept","proto":"tcp","src":["100.64.0.1"],"dst":["100.64.0.2:22"]}]}` {
		t.Fatalf("policy=%s count=%d error=%v", policy, count, err)
	}
	revoked, count, err := buildHeadscaleClientPolicy(grants[1:], nodes)
	if err != nil || count != 0 || string(revoked) != `{"acls":[]}` || headscalePolicyCoversGrant(revoked, policy) {
		t.Fatalf("revoked policy=%s count=%d error=%v", revoked, count, err)
	}
	grants[2].Permission = headscaleLocalTCPAction
	policy, count, err = buildHeadscaleClientPolicy(grants, nodes)
	if err != nil || count != 2 || string(policy) != `{"acls":[{"action":"accept","proto":"tcp","src":["100.64.0.1"],"dst":["100.64.0.2:22","100.64.0.2:443"]}]}` {
		t.Fatalf("explicit TCP grant policy=%s count=%d error=%v", policy, count, err)
	}
}

func TestHeadscalePolicyRejectsUnknownLiveRules(t *testing.T) {
	t.Setenv("HEADSCALE_MANAGE_CLIENT_POLICY", "true")
	bootstrap := []byte(`{ "acls": [] }`)
	external := []byte(`{"acls":[],"ssh":[]}`)
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", headscalePolicySHA(bootstrap))
	state := headscaleClientPolicyStatus{PendingSHA: headscalePolicySHA([]byte(`{"acls":[]}`))}
	if !headscaleOwnedPolicy(bootstrap, state) || !headscaleOwnedPolicy([]byte(`{"acls":[]}`), state) || headscaleOwnedPolicy(external, state) {
		t.Fatal("expected only the bootstrap and journaled digest to be accepted")
	}
	t.Setenv("HEADSCALE_ENROLL_POLICY_SHA256", headscalePolicySHA(external))
	if headscaleOwnedPolicy(external, headscaleClientPolicyStatus{}) {
		t.Fatal("bootstrap digest also requires the exact deny policy shape")
	}
}

func TestHeadscaleClientPolicyStorageAPI(t *testing.T) {
	const policy = `{"acls":[]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/policy" || r.Header.Get("Authorization") != "Bearer key" {
			t.Error("wrong Headscale API route or authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodPut:
			var body map[string]string
			if r.Header.Get("Content-Type") != "application/json" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || body["policy"] != policy {
				t.Error("wrong policy payload")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		case http.MethodGet:
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"policy": policy, "updatedAt": "2026-12-17T01:00:00Z"})
	}))
	defer upstream.Close()
	original := headscaleHTTPClient.Transport
	headscaleHTTPClient.Transport = upstream.Client().Transport
	t.Cleanup(func() { headscaleHTTPClient.Transport = original })
	for _, desired := range [][]byte{[]byte(policy), nil} {
		got, err := readHeadscaleClientPolicy(context.Background(), upstream.URL, "key", desired)
		if err != nil || string(got) != policy {
			t.Fatalf("policy=%q err=%v", got, err)
		}
	}
}

func TestHeadscaleLocalTCPReadinessBelongsToCurrentConnection(t *testing.T) {
	grant := headscalePolicyGrant{GatewayID: "gateway", Port: 22}
	addr := netip.MustParseAddr("100.64.0.2")
	conn := &agentConn{headscaleLAN: headscaleLANPreparation{
		userspace: true, id: "prepare", localPending: []headscaleLocalTCPForward{{Port: 22}},
	}}
	a := &app{conns: map[string]*agentConn{"gateway": conn}}
	if a.headscaleLocalReadyAddress(grant).IsValid() ||
		a.confirmHeadscaleLAN("gateway", conn, "wrong", addr.String()) {
		t.Fatal("local TCP port was ready before its acknowledgment")
	}
	if !a.confirmHeadscaleLAN("gateway", conn, "prepare", addr.String()) ||
		a.headscaleLocalReadyAddress(grant) != addr {
		t.Fatal("local TCP port was not ready after its acknowledgment")
	}
	other := grant
	other.Port = 443
	if a.headscaleLocalReadyAddress(other).IsValid() {
		t.Fatal("acknowledgment included an unprepared local TCP port")
	}

	nodes := []headscaleNodeDetails{
		{headscaleNode: headscaleNode{ID: "1", IPAddresses: []string{"100.64.0.1"}}, MachineKey: "source"},
		{headscaleNode: headscaleNode{ID: "2", IPAddresses: []string{"100.64.0.3"}}, MachineKey: "target"},
	}
	grant.SourceID, grant.SourceKey = "1", "source"
	grant.TargetID, grant.TargetKey = "2", "target"
	grant.ListenerIP = addr
	if policy, count, err := buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes); err != nil || count != 0 {
		t.Fatalf("mismatched local listener generated an ACL: %s, count=%d, error=%v", policy, count, err)
	}
	if !a.clearHeadscaleLAN("gateway", conn) || a.headscaleLocalReadyAddress(grant).IsValid() {
		t.Fatal("local TCP listener stayed ready after failure")
	}
	a.conns["gateway"] = &agentConn{}
	if a.confirmHeadscaleLAN("gateway", conn, "prepare", addr.String()) ||
		a.headscaleLocalReadyAddress(grant).IsValid() {
		t.Fatal("local TCP listener readiness survived a replacement connection")
	}
}

func TestHeadscaleDisconnectedGatewayLease(t *testing.T) {
	addr := netip.MustParseAddr("100.64.0.2")
	access := &headscaleGatewayAccess{targetID: "2", targetKey: "key", targetIP: addr,
		sources: map[int]map[headscaleGatewaySource]bool{22: {{id: "1", key: "source"}: true}}}
	conn := &agentConn{}
	a := &app{
		conns: map[string]*agentConn{"gateway": conn},
		headscaleAccessSnapshot: &headscaleAccessSnapshot{
			gateways: map[string]*headscaleGatewayAccess{"gateway": access},
		},
	}
	result := headscaleEnrollment{Type: "HEADSCALE_ACCESS", access: access,
		LocalTCPForwards: []headscaleLocalTCPForward{{Port: 22}}}
	a.recordHeadscaleGatewayLease("gateway", conn, result)
	lease := a.headscaleGatewayLeases["gateway"]
	delete(a.conns, "gateway")
	grant := headscalePolicyGrant{GatewayID: "gateway", SourceID: "1", SourceKey: "source", TargetID: "2", TargetKey: "key", Port: 22}
	if a.headscaleLocalReadyAddress(grant) != addr || !a.headscaleGatewayLeases["gateway"].until.Equal(lease.until) {
		t.Fatal("disconnection lost or extended the delivered lease")
	}
	other := grant
	other.Port = 443
	if a.headscaleLocalReadyAddress(other).IsValid() {
		t.Fatal("unverified port was retained")
	}
	other = grant
	other.SourceKey = "new source"
	if a.headscaleLocalReadyAddress(other).IsValid() {
		t.Fatal("unverified source was retained")
	}
	other = grant
	other.TargetKey = "replacement"
	if a.headscaleLocalReadyAddress(other).IsValid() {
		t.Fatal("replacement identity inherited a lease")
	}
	lease.until = time.Now().Add(-time.Second)
	a.headscaleGatewayLeases["gateway"] = lease
	if a.headscaleLocalReadyAddress(grant).IsValid() {
		t.Fatal("expired lease was retained")
	}
	a.conns["gateway"] = conn
	a.recordHeadscaleGatewayLease("gateway", conn, result)
	a.recordHeadscaleGatewayLease("gateway", conn, headscaleEnrollment{Type: "HEADSCALE_ACCESS_REVOKED"})
	delete(a.conns, "gateway")
	if a.headscaleLocalReadyAddress(grant).IsValid() {
		t.Fatal("explicit revocation retained the lease")
	}
}

func TestHeadscaleUDPAndExpirySnapshot(t *testing.T) {
	nodes := []headscaleNodeDetails{
		{headscaleNode: headscaleNode{ID: "1", IPAddresses: []string{"100.64.0.1", "fd7a:115c:a1e0::1"}}, MachineKey: "source"},
		{headscaleNode: headscaleNode{ID: "2", IPAddresses: []string{"100.64.0.2"}}, MachineKey: "target"},
	}
	expires := time.Now().Add(time.Hour)
	grant := headscalePolicyGrant{GatewayID: "gateway", SourceID: "1", SourceKey: "source", TargetID: "2", TargetKey: "target",
		DeviceID: "device", Permission: "device.headscale_tcp", Site: 4, Network: netip.MustParsePrefix("192.168.1.5/32"), Port: 53, UDP: true, ExpiresAt: &expires}
	tcp := grant
	tcp.UDP = false
	policy, count, err := buildHeadscaleClientPolicy([]headscalePolicyGrant{grant, tcp}, nodes)
	if err != nil || count != 2 {
		t.Fatalf("policy=%s count=%d err=%v", policy, count, err)
	}
	var parsed struct {
		ACLs []struct {
			Proto string
			Dst   []string
		}
	}
	if json.Unmarshal(policy, &parsed) != nil || len(parsed.ACLs) != 2 || parsed.ACLs[0].Proto != "tcp" || parsed.ACLs[1].Proto != "udp" || len(parsed.ACLs[1].Dst) != 1 {
		t.Fatalf("separate protocol ACLs missing: %s", policy)
	}
	snapshot := newHeadscaleAccessSnapshot([]headscalePolicyGrant{grant, tcp}, nodes)
	access := snapshot.gateways["gateway"]
	want := netip.AddrPortFrom(viaPrefix(4, grant.Network).Addr(), 53)
	if access == nil || len(access.udp) != 1 || access.udp[0] != want || !access.expiresAt.Equal(expires) {
		t.Fatalf("wrong UDP endpoint or expiry: %+v", access)
	}
	expired := time.Now().Add(-time.Second)
	grant.ExpiresAt = &expired
	policy, count, err = buildHeadscaleClientPolicy([]headscalePolicyGrant{grant}, nodes)
	if err != nil || count != 0 || string(policy) != `{"acls":[]}` {
		t.Fatalf("expired policy=%s count=%d err=%v", policy, count, err)
	}
}

func TestTrustedMesh(t *testing.T) {
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	nodes := []headscaleNodeDetails{}
	for _, id := range []string{"1", "2", "3", "4", "5"} {
		nodes = append(nodes, headscaleNodeDetails{headscaleNode: headscaleNode{ID: id, IPAddresses: []string{"100.64.0." + id, "fd7a:115c:a1e0::" + id}}, MachineKey: id})
	}
	grants := []headscalePolicyGrant{
		{Scope: "mesh", SourceID: "1", SourceKey: "1"},
		{Scope: "mesh", SourceID: "2", SourceKey: "2"},
		{Scope: "mesh", SourceID: "3", SourceKey: "3"},
		{Scope: "mesh", SourceID: "4", SourceKey: "wrong"},
		{Scope: "mesh", SourceID: "2", SourceKey: "2", TargetID: "5", TargetKey: "5", GatewayID: "gw", Port: 80, Permission: headscaleLocalTCPAction},
		{Scope: "mesh", SourceID: "2", SourceKey: "2", TargetID: "5", TargetKey: "5", GatewayID: "gw", Site: 1, Network: netip.MustParsePrefix("192.168.1.0/24"), Permission: "device.headscale_tcp"},
	}
	grants[4].ClientID = "trusted"
	grants[5].ClientID = "trusted"
	grants[4].ListenerIP = netip.MustParseAddr("100.64.0.5")
	snapshot := newHeadscaleAccessSnapshot(grants, nodes)
	links := snapshot.connections["trusted"]
	if len(snapshot.connections) != 1 || len(links) != 2 || links[0].Address != "100.64.0.5" || links[0].Port != 0 || links[1].Site != 1 || links[1].Network != "192.168.1.0/24" {
		t.Fatal(snapshot.connections)
	}
	access := snapshot.gateways["gw"]
	if access == nil || len(access.mesh) != 2 || access.mesh[0].String() != "100.64.0.2" || access.mesh[1].String() != "fd7a:115c:a1e0::2" {
		t.Fatalf("wrong mesh sources %+v", access)
	}
	policy, _, err := buildHeadscaleClientPolicy(grants, nodes)
	var parsed struct {
		ACLs []struct {
			Src, Dst []string
			Proto    string
		}
	}
	if err != nil || json.Unmarshal(policy, &parsed) != nil || len(parsed.ACLs) != 4 {
		t.Fatalf("%s %v", policy, err)
	}
	for _, r := range parsed.ACLs {
		if r.Proto != "" {
			t.Fatal(r)
		}
		for _, s := range append(r.Src, r.Dst...) {
			if s == "100.64.0.1" || s == "100.64.0.4" || s == "*:*" {
				t.Fatal(r)
			}
		}
	}
}
