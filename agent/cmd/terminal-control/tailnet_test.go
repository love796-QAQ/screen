package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTailnetSettings(t *testing.T) {
	old := gatewayIPv6Path
	gatewayIPv6Path = filepath.Join(t.TempDir(), "web-ipv6")
	defer func() { gatewayIPv6Path = old }()
	if err := os.WriteFile(gatewayIPv6Path, []byte("fd7a:115c:a1e0::2"), 0644); err != nil {
		t.Fatal(err)
	}
	if hostMatchesLocalIP("[fd7a:115c:a1e0::2]", net.ParseIP("192.168.1.110")) {
		t.Fatal("accepted non-loopback proxy")
	}
	srv := httptest.NewServer((&service{}).handler(false))
	defer srv.Close()
	for host, want := range map[string]int{"100.64.0.42": 200, "outside.example": 403, "[fd7a:115c:a1e0::2]": 200, "[fd7a:115c:a1e0::2]:80": 200, "[fd7a:115c:a1e0::3]": 403, "[fd7a:115c:a1e0:b1a:0:1:c0a8:101]": 403} {
		r, _ := http.NewRequest("GET", srv.URL+"/", nil)
		r.Host = host
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: %d", host, resp.StatusCode)
		}
	}
}
