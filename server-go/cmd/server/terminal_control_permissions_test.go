package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLegacyTerminalConfigRedirectsIntoCookieScope(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		request := httptest.NewRequest(method, "/terminal-config/gw-test/api/v1/terminal/network?check=1", nil)
		response := httptest.NewRecorder()
		(&app{}).terminalConfig(response, request)
		if response.Code != http.StatusPermanentRedirect || response.Header().Get("Location") != "/api/v1/terminal-config/gw-test/api/v1/terminal/network?check=1" {
			t.Fatalf("legacy %s redirect: status=%d location=%q", method, response.Code, response.Header().Get("Location"))
		}
	}
}

func TestTerminalNetworkAndRemotePermissions(t *testing.T) {
	cases := []struct{ path, method, want string }{
		{"/api/v1/terminal/network", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/wifi", http.MethodGet, "terminal.read"},
		{"/api/v1/terminal/network/hotspot", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/apply", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/network/confirm", http.MethodGet, "terminal.manage"},
		{"/api/v1/terminal/network/confirm", http.MethodPost, "terminal.manage"},
		{"/api/v1/terminal/remote/screen", http.MethodGet, "terminal.input"},
		{"/api/v1/terminal/remote/input", http.MethodPost, "terminal.input"},
		{"/api/v1/terminal/remote/input", http.MethodGet, ""},
		{"/api/v1/terminal/network/apply", http.MethodGet, ""},
		{"/api/v1/terminal/network/execute", http.MethodPost, ""},
	}
	for _, item := range cases {
		if got := terminalPathAction(item.path, item.method); got != item.want {
			t.Errorf("%s %s: got %q, want %q", item.method, item.path, got, item.want)
		}
	}
}
