package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoginGuardWindows(t *testing.T) {
	var g loginGuard
	now := time.Unix(123, 0)
	for i := 0; i < 10; i++ {
		done, _ := g.begin(fmt.Sprintf("192.0.2.%d:1000", i), "alex", now)
		if done == nil {
			t.Fatal("early limit")
		}
		done(true)
	}
	if done, retry := g.begin("192.0.2.55:2000", "alex", now.Add(5*time.Second)); done != nil || retry != 55 {
		t.Fatalf("account retry after %d", retry)
	}
	now = now.Add(time.Minute)
	for i := 0; i < 100; i++ {
		done, _ := g.begin("192.0.2.1:1234", "alex", now)
		if done == nil {
			t.Fatal("successful login consumed budget")
		}
		done(false)
	}
	for i := 0; i < 60; i++ {
		done, _ := g.begin(fmt.Sprintf("192.0.2.1:%d", i), fmt.Sprint(i), now)
		if done == nil {
			t.Fatal("early shared IP limit")
		}
		done(true)
	}
	if done, _ := g.begin("192.0.2.1:80", "other", now); done != nil {
		t.Fatal("IP limit not applied")
	}
}

func TestLoginInFlightBound(t *testing.T) {
	var g loginGuard
	now := time.Now()
	for i := 0; i < 8; i++ {
		done, _ := g.begin("[::1]:1234", "alice", now)
		if done == nil {
			t.Fatal("unexpected rejection")
		}
		defer done(false)
	}
	if done, wait := g.begin("192.0.2.1:9090", "other", now); done != nil || wait != 1 {
		t.Fatal("missing concurrency limit")
	}
}

func TestManagementCookieTransport(t *testing.T) {
	for _, tc := range []struct {
		scheme, force string
		secure        bool
	}{{"http", "false", false}, {"https", "false", true}, {"http", "true", true}} {
		t.Setenv("COOKIE_SECURE", tc.force)
		r := httptest.NewRequest("GET", tc.scheme+"://test/admin", nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		new(app).setOperatorCookie(w, r, "test")
		cookie := w.Result().Cookies()[0]
		if cookie.Secure != tc.secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
			t.Fatalf("unexpected cookie flags for %+v", tc)
		}
	}
}

func TestManagementPageHeaders(t *testing.T) {
	file := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(file, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	managementPage(file)(w, httptest.NewRequest("GET", "/admin", nil))
	if w.Code != 200 || w.Body.String() != "ok" || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal(w.Result())
	}
}

func TestLoginGuardFullExpiry(t *testing.T) {
	now := time.Now()
	g := loginGuard{slots: make(map[string]*loginWindow)}
	for i := 0; i < 8192; i++ {
		deadline := now.Add(time.Minute)
		if i < 2 {
			deadline = now.Add(time.Second)
		}
		g.slots[fmt.Sprint(i)] = &loginWindow{until: deadline, attempts: 1}
	}
	if done, wait := g.begin("192.0.2.1", "tester", now); done != nil || wait != 1 {
		t.Fatalf("retry: %d", wait)
	}
	done, _ := g.begin("192.0.2.1", "tester", now.Add(time.Second))
	if done == nil {
		t.Fatal("expired slots still block login")
	}
	done(false)
	if len(g.slots) != 8190 {
		t.Fatal(len(g.slots))
	}
}
