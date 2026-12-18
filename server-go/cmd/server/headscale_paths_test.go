package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagementPath(t *testing.T) {
	for _, tc := range []struct {
		p    managementPeer
		want string
	}{
		{managementPeer{Relay: "relay-900"}, "idle"},
		{managementPeer{Active: true, Relay: "relay-900", CurAddr: "1.2.3.4:5678"}, "direct"},
		{managementPeer{Active: true, Relay: "relay-900"}, "derp"},
		{managementPeer{Active: true, Relay: "relay-900", PeerRelay: "peer"}, "peer"},
		{managementPeer{Active: true}, ""},
	} {
		if got := tc.p.path(); got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

func TestHeadscaleGatewayDisplayName(t *testing.T) {
	for _, tc := range []struct{ name, id, school, department, want string }{
		{"网关一", "gw-1", "学校", "部门", "网关一"},
		{"gw-1", "gw-1", "学校", "部门", "学校 / 部门"},
		{" ", "gw-1", "", "部门", "部门"},
		{"", "gw-1", "", "", "gw-1"},
	} {
		if got := headscaleGatewayDisplayName(tc.name, tc.id, tc.school, tc.department); got != tc.want {
			t.Fatalf("got %q want %q", got, tc.want)
		}
	}
}

func TestNodeStorePreferredRelay(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"4":{"IPv4":"100.64.0.4","Hostinfo":{"NetInfo":{"PreferredDERP":900}}},"5":{"Hostinfo":null}}`)
	}))
	defer server.Close()
	reports := localRelayReports(context.Background(), server.URL)
	node := headscaleNode{ID: "4", IPAddresses: []string{"100.64.0.4"}}
	regions := map[int]string{900: "东京"}
	if reports["4"].name(node, regions) != "东京" || reports["5"].name(node, regions) != "" {
		t.Fatal("incorrect region")
	}
	node.IPAddresses = []string{"100.64.0.3"}
	if reports["4"].name(node, regions) != "" {
		t.Fatal("matched wrong node")
	}
}
