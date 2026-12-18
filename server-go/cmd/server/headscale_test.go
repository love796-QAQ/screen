package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHeadscaleVersionIntegration(t *testing.T) {
	origin := os.Getenv("TEST_HEADSCALE_POLICY_URL")
	expected := os.Getenv("TEST_HEADSCALE_EXPECTED_VERSION")
	if origin == "" || expected == "" {
		t.Skip("requires an isolated Headscale origin and the expected release version")
	}
	version, compatibility := readHeadscaleVersion(context.Background(), origin)
	if version != expected || compatibility == "unknown" {
		t.Fatalf("Headscale /version returned %q (%s), want version %q", version, compatibility, expected)
	}
	t.Logf("Headscale /version returned %s (%s)", version, compatibility)
}

func TestHeadscaleNodeURL(t *testing.T) {
	endpoint, err := headscaleNodeURL("https://headscale.example.com:8443/")
	if err != nil || endpoint != "https://headscale.example.com:8443/api/v1/node" {
		t.Fatalf("unexpected endpoint %q, %v", endpoint, err)
	}
	for _, origin := range []string{"http://example.com", "https://alice:secret@example.com", "https://example.com/path", "https://example.com?q=x", "https://example.com/#", "https:///"} {
		if _, err := headscaleNodeURL(origin); err == nil {
			t.Errorf("accepted invalid origin %q", origin)
		}
	}
}

func TestReadHeadscaleNodes(t *testing.T) {
	const key = "test-key"
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("unexpected upstream request method or authorization")
		}
		switch r.URL.Path {
		case "/api/v1/node":
			fmt.Fprint(w, `{"nodes":[{"id":"1","givenName":"gateway","online":true,"ipAddresses":["100.64.0.1"],"preAuthKey":{"key":"secret"},"machineKey":"secret"}]}`)
		case "/empty":
			fmt.Fprint(w, `{"nodes":[]}`)
		case "/redirect":
			http.Redirect(w, r, "/followed", http.StatusFound)
		case "/followed":
			t.Error("Headscale redirect was followed")
		case "/invalid":
			fmt.Fprint(w, `{"error":"sensitive upstream details"}`)
		}
	}))
	defer upstream.Close()
	original := headscaleHTTPClient.Transport
	headscaleHTTPClient.Transport = upstream.Client().Transport
	t.Cleanup(func() { headscaleHTTPClient.Transport = original })

	result, err := readHeadscaleNodes(context.Background(), upstream.URL+"/api/v1/node", key)
	if err != nil || len(result.Nodes) != 1 || result.Nodes[0].GivenName != "gateway" || !result.Nodes[0].Online {
		t.Fatalf("unexpected node list %+v, %v", result, err)
	}
	raw, err := json.Marshal(result)
	if err != nil || strings.Contains(string(raw), "secret") {
		t.Fatal("unexpected fields in node list")
	}
	empty, err := readHeadscaleNodes(context.Background(), upstream.URL+"/empty", key)
	if err != nil || empty.Nodes == nil || len(empty.Nodes) != 0 {
		t.Fatalf("unexpected empty node list %+v, %v", empty, err)
	}
	for _, path := range []string{"/redirect", "/invalid"} {
		if _, err := readHeadscaleNodes(context.Background(), upstream.URL+path, key); err == nil {
			t.Errorf("unexpected success for %s", path)
		}
	}
}

func TestHeadscaleRequiresPlatformAdministrator(t *testing.T) {
	t.Setenv("HEADSCALE_URL", "")
	t.Setenv("HEADSCALE_API_KEY", "")
	expires := time.Now().Add(time.Hour)
	a := &app{operatorTokens: map[string]loginSession{
		credentialHash("operator"): {Role: "operator", ExpiresAt: expires},
		credentialHash("admin"):    {Role: "admin", ExpiresAt: expires},
	}}
	for _, handler := range []http.HandlerFunc{a.adminHeadscaleStatus, a.adminHeadscaleNodes} {
		for _, tc := range []struct {
			method string
			token  string
			status int
		}{
			{http.MethodGet, "", http.StatusUnauthorized},
			{http.MethodGet, "operator", http.StatusForbidden},
			{http.MethodPost, "admin", http.StatusMethodNotAllowed},
		} {
			r := httptest.NewRequest(tc.method, "/", nil)
			if tc.token != "" {
				r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: tc.token})
			}
			w := httptest.NewRecorder()
			handler(w, r)
			if w.Code != tc.status {
				t.Errorf("unexpected response %d, want %d", w.Code, tc.status)
			}
		}
	}
}

func TestHeadscaleStatusVersion(t *testing.T) {
	for _, tc := range []struct {
		name, body, version, compatibility string
		status                             int
	}{
		{"old", `{"version":"v0.29.7","commit":"ignored"}`, "v0.29.7", "below_minimum", http.StatusOK},
		{"fixed", `{"version":"v0.29.8"}`, "v0.29.8", "meets_minimum", http.StatusOK},
		{"later", `{"version":"0.30.0+build"}`, "0.30.0+build", "meets_minimum", http.StatusOK},
		{"unknown", `{"version":"dev-build"}`, "", "unknown", http.StatusOK},
		{"prerelease", `{"version":"v0.29.8-rc.1"}`, "", "unknown", http.StatusOK},
		{"invalid", `<html>proxy page</html>`, "", "unknown", http.StatusOK},
		{"unavailable", "", "", "unknown", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/api/v1/node":
					if r.Header.Get("Authorization") != "Bearer test-key" {
						t.Error("node request is missing authorization")
					}
					fmt.Fprint(w, `{"nodes":[]}`)
				case "/version":
					if r.Header.Get("Authorization") != "" {
						t.Error("version request sent credentials")
					}
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer upstream.Close()
			original := headscaleHTTPClient.Transport
			headscaleHTTPClient.Transport = upstream.Client().Transport
			t.Cleanup(func() { headscaleHTTPClient.Transport = original })
			t.Setenv("HEADSCALE_URL", upstream.URL+"/")
			t.Setenv("HEADSCALE_API_KEY", "test-key")

			a := &app{operatorTokens: map[string]loginSession{
				credentialHash("admin"): {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)},
			}}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "admin"})
			w := httptest.NewRecorder()
			a.adminHeadscaleStatus(w, r)

			var result struct {
				Configured, Connected  bool
				Version, Compatibility string
			}
			err := json.Unmarshal(w.Body.Bytes(), &result)
			if w.Code != http.StatusOK || err != nil || !result.Configured || !result.Connected ||
				result.Version != tc.version || result.Compatibility != tc.compatibility {
				t.Fatalf("unexpected Headscale status %d %s", w.Code, w.Body.String())
			}
		})
	}
}
