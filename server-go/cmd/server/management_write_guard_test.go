package main

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestManagementWriteOriginGuard(t *testing.T) {
	t.Setenv("COOKIE_SECURE", "false")
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := managementWriteOriginGuard(ok)
	cases := []struct {
		name, method, url, origin, site string
		want                            int
	}{
		{"same-origin write", http.MethodPost, "http://ops.example/api/v1/users", "http://ops.example", "same-origin", http.StatusNoContent},
		{"cross-origin write", http.MethodPost, "http://ops.example/api/v1/users", "http://evil.example", "cross-site", http.StatusForbidden},
		{"cross-site without origin", http.MethodPost, "http://ops.example/api/v1/users", "", "cross-site", http.StatusForbidden},
		{"cross-origin delete", http.MethodDelete, "http://ops.example/api/v1/users/1", "https://evil.example", "", http.StatusForbidden},
		{"non-browser client", http.MethodPost, "http://ops.example/api/v1/users", "", "", http.StatusNoContent},
		{"cross-origin read allowed", http.MethodGet, "http://ops.example/api/v1/users", "http://evil.example", "cross-site", http.StatusNoContent},
		{"https behind own listener", http.MethodPatch, "https://ops.example/api/v1/users/1", "https://ops.example", "same-origin", http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.url, nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.url[:5] == "https" {
				req.TLS = &tls.ConnectionState{}
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status=%d want %d", rr.Code, tc.want)
			}
		})
	}
}

func TestManagementHTTPSBehindProxy(t *testing.T) {
	handler := managementWriteOriginGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		secure, origin string
		want           int
	}{
		{"true", "https://ops.example:8443", http.StatusNoContent},
		{"true", "http://ops.example:8443", http.StatusForbidden},
		{"true", "https://other.example:8443", http.StatusForbidden},
		{"true", "https://ops.example", http.StatusForbidden},
		{"false", "https://ops.example:8443", http.StatusForbidden},
	} {
		t.Setenv("COOKIE_SECURE", tc.secure)
		req := httptest.NewRequest(http.MethodPost, "http://ops.example:8443/api/v1/auth/login", nil)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("secure=%s origin=%s: got %d, want %d", tc.secure, tc.origin, rec.Code, tc.want)
		}
	}
}
