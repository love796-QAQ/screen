package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func nameTestApp() *app {
	return &app{
		memory: map[string]*Gateway{"gw-1": {GatewayID: "gw-1", Name: "Original", Status: "offline", CanteenID: stringPtr("canteen-1"), AllowedNetworks: []string{"192.168.1.0/24"}}},
		operatorTokens: map[string]loginSession{
			credentialHash("admin"):    {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)},
			credentialHash("operator"): {Role: "operator", ExpiresAt: time.Now().Add(time.Hour)},
		},
	}
}

func stringPtr(v string) *string { return &v }

func TestGatewayNameAdminOnlyAndNameOnly(t *testing.T) {
	a := nameTestApp()
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{name: "operator denied", token: "operator", want: http.StatusForbidden},
		{name: "admin permitted", token: "admin", want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/api/v1/gateways/gw-1/name", strings.NewReader(`{"name":"  Renamed gateway  "}`))
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: tc.token})
			w := httptest.NewRecorder()
			a.gatewayName(w, r, "gw-1")
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
	g := a.memory["gw-1"]
	if g.Name != "Renamed gateway" || g.Status != "offline" || g.CanteenID == nil || *g.CanteenID != "canteen-1" || len(g.AllowedNetworks) != 1 || g.AllowedNetworks[0] != "192.168.1.0/24" {
		t.Fatalf("rename changed fields other than name: %#v", g)
	}
}

func TestGatewayNameFallbackAndLimit(t *testing.T) {
	a := nameTestApp()
	name, err := normalizedGatewayName(" \t", "gw-1")
	if err != nil || name != "gw-1" {
		t.Fatalf("blank fallback = %q, %v", name, err)
	}
	r := httptest.NewRequest(http.MethodPut, "/api/v1/gateways/gw-1/name", strings.NewReader(`{"name":"`+strings.Repeat("网", gatewayNameMaxLength+1)+`"}`))
	r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "admin"})
	w := httptest.NewRecorder()
	a.gatewayName(w, r, "gw-1")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("overlong name status = %d, want %d", w.Code, http.StatusBadRequest)
	}
	if got := a.memory["gw-1"].Name; got != "Original" {
		t.Fatalf("invalid rename persisted %q", got)
	}
}

func TestGatewaySettingsNetworksValidateAndDeduplicate(t *testing.T) {
	networks, err := normalizedAllowedNetworks([]string{" 192.168.1.9/24 ", "192.168.1.0/24", "2001:db8::1/64"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(networks, ","), "192.168.1.0/24,2001:db8::/64"; got != want {
		t.Fatalf("normalized networks = %q, want %q", got, want)
	}
	if _, err := normalizedAllowedNetworks([]string{"192.168.1.1/33"}); err == nil {
		t.Fatal("accepted invalid CIDR")
	}
	if empty, err := normalizedAllowedNetworks([]string{}); err != nil || len(empty) != 0 {
		t.Fatal("explicitly clearing subnet routes must be supported")
	}
	if _, err := normalizedAllowedNetworks(nil); err == nil {
		t.Fatal("accepted empty allowed networks")
	}
}

func TestGatewayMeshReadyNeedsCurrentLease(t *testing.T) {
	ip := netip.MustParseAddr("100.64.0.2")
	src := headscaleGatewaySource{"1", "admin"}
	now := time.Now()
	c := &agentConn{registeredAt: now}
	a := &app{conns: map[string]*agentConn{"gw": c},
		browserRoutes:          browserRoutes{{gateway: "gw", kind: "terminal_config"}: {destination: netip.AddrPortFrom(ip, 80), grant: headscalePolicyGrant{SourceID: src.id, SourceKey: src.key}}},
		headscaleGatewayLeases: map[string]headscaleGatewayLease{}}
	if a.gatewayMeshReady("gw") {
		t.Fatal("heartbeat mistaken for route readiness")
	}
	lease := headscaleGatewayLease{sentAt: now, until: now.Add(time.Minute), address: ip, ports: map[int]bool{80: true}, sources: map[int]map[headscaleGatewaySource]bool{80: {src: true}}}
	a.headscaleGatewayLeases["gw"] = lease
	if !a.gatewayMeshReady("gw") {
		t.Fatal("current route missing")
	}
	c.registeredAt = now.Add(time.Second)
	if a.gatewayMeshReady("gw") {
		t.Fatal("previous connection lease marked a replacement ready")
	}
}
