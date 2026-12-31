package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHeadscaleClientNativeApproval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing credential")
		}
		switch r.URL.RequestURI() {
		case "/api/v1/user?id=8":
			w.Write([]byte(`{"users":[{"id":"8","name":"client"}]}`))
		case "/api/v1/auth/register":
			var in map[string]string
			if json.NewDecoder(r.Body).Decode(&in) != nil || r.Method != "POST" || in["user"] != "client" || in["authId"] != "abc" {
				t.Error("wrong registration")
			}
			w.Write([]byte(`{"node":{"id":"42","user":{"id":"8"},"machineKey":"m","nodeKey":"n"}}`))
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	node, err := (headscaleClientConfig{origin: srv.URL, apiKey: "test"}).approve(context.Background(), "8", "abc")
	if err != nil || node.ID != "42" {
		t.Fatal(err, node.ID)
	}
}
func TestHeadscaleClientMutationRejectsUntrustedIdentity(t *testing.T) {
	tests := []struct {
		name  string
		admin bool
		body  string
		code  int
	}{
		{"owner cannot approve", false, `{"action":"approve","id":"d235ee76-0af6-4628-a698-27caee703034"}`, http.StatusForbidden},
		{"admin cannot bypass application", true, `{"action":"register","authId":"abc"}`, http.StatusForbidden},
		{"owner cannot self-confirm", false, `{"action":"register","id":"d235ee76-0af6-4628-a698-27caee703034"}`, http.StatusForbidden},
		{"admin cannot claim target key", true, `{"action":"claim","id":"d235ee76-0af6-4628-a698-27caee703034"}`, http.StatusForbidden},
		{"admin cannot retry target key", true, `{"action":"retry","id":"d235ee76-0af6-4628-a698-27caee703034"}`, http.StatusForbidden},
		{"retry cannot specify a node", false, `{"action":"retry","id":"d235ee76-0af6-4628-a698-27caee703034","nodeId":"42"}`, http.StatusBadRequest},
		{"confirmation cannot specify node ID", true, `{"action":"register","id":"d235ee76-0af6-4628-a698-27caee703034","nodeId":"42"}`, http.StatusBadRequest},
		{"claim cannot specify account ID", false, `{"action":"claim","id":"d235ee76-0af6-4628-a698-27caee703034","userId":"other"}`, http.StatusBadRequest},
		{"reject invalid registration ID", true, `{"action":"revoke","id":"42"}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			(&app{}).updateHeadscaleClient(w, r, headscaleClientConfig{}, "test", tt.admin)
			if w.Code != tt.code {
				t.Fatalf("status %d, expected %d", w.Code, tt.code)
			}
		})
	}
}

func TestDeleteBoundNodeChecksIdentityAndReadback(t *testing.T) {
	t.Setenv("HEADSCALE_BROWSER_NODE_ID", "1")
	exists := true
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Error("missing API credential")
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/node":
			if exists {
				w.Write([]byte(`{"nodes":[{"id":"5","machineKey":"m"}]}`))
			} else {
				w.Write([]byte(`{"nodes":[]}`))
			}
		case r.Method == "DELETE" && r.URL.Path == "/api/v1/node/5":
			calls++
			exists = false
			w.WriteHeader(504)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	old := headscaleHTTPClient
	headscaleHTTPClient = server.Client()
	defer func() { headscaleHTTPClient = old }()
	cfg := headscaleClientConfig{server.URL, "key"}
	for _, tt := range [][2]string{{"1", "admin"}, {"5", "wrong"}, {"6", "m"}, {"05", "m"}} {
		if cfg.deleteBoundHeadscaleNode(context.Background(), tt[0], tt[1]) == nil {
			t.Fatal("unverified deletion", tt)
		}
	}
	for i := 0; i < 2; i++ {
		if err := cfg.deleteBoundHeadscaleNode(context.Background(), "5", "m"); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one native delete, got %d", calls)
	}
}
