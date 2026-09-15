package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAuthFailsClosedWithoutSession(t *testing.T) {
	a := &app{}
	for name, check := range map[string]func(http.ResponseWriter, *http.Request) bool{
		"management": a.auth, "session": a.authSession, "administrator": a.requireAdmin,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			if check(w, httptest.NewRequest("GET", "/api/v1/gateways", nil)) || w.Code != http.StatusUnauthorized {
				t.Fatalf("unconfigured authentication must reject access: %d", w.Code)
			}
		})
	}
}

func TestOperatorRoleAndExpiry(t *testing.T) {
	a := &app{operatorTokens: map[string]loginSession{
		credentialHash("operator"): {Role: "operator", ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("admin"):    {Role: "admin", ExpiresAt: time.Now().Add(time.Hour)},
		credentialHash("expired"):  {Role: "admin", ExpiresAt: time.Now().Add(-time.Hour)},
	}}
	for _, tc := range []struct {
		token  string
		status int
	}{
		{"operator", http.StatusForbidden}, {"admin", http.StatusOK},
		{"expired", http.StatusUnauthorized}, {"unknown", http.StatusUnauthorized},
	} {
		t.Run(tc.token, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/v1/schools", nil)
			r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: tc.token})
			w := httptest.NewRecorder()
			a.requireAdmin(w, r)
			if w.Code != tc.status {
				t.Fatalf("want %d, got %d", tc.status, w.Code)
			}
		})
	}
}

func TestClientClassUsesMobileOnlyForPhones(t *testing.T) {
	for _, tc := range []struct{ ua, want string }{
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit Mobile", "mobile"},
		{"Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit Mobile", "mobile"},
		{"Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit", "desktop"},
		{"Mozilla/5.0 (Linux; Android 14; SM-X700) AppleWebKit", "desktop"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "desktop"},
	} {
		if got := clientClass(tc.ua); got != tc.want {
			t.Fatalf("class %q: got %q, want %q", tc.ua, got, tc.want)
		}
	}
}

func TestRedisLoginSlotRotatesOnlySameClass(t *testing.T) {
	rawURL := os.Getenv("TEST_REDIS_URL")
	if rawURL == "" {
		t.Skip("set TEST_REDIS_URL for isolated Redis rotation test")
	}
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(options)
	defer client.Close()
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("auth-test-%d", time.Now().UnixNano())
	userID := "isolated-" + suffix
	a := &app{operatorTokens: map[string]loginSession{}, redis: client}
	makeLogin := func(token, class string) loginSession {
		return loginSession{token: token, UserID: userID, Username: "isolated", Role: "operator", ClientClass: class, Version: 1, ExpiresAt: time.Now().Add(8 * time.Hour)}
	}
	desktopOld, desktopNew, mobile := makeLogin("desktop-old-"+suffix, "desktop"), makeLogin("desktop-new-"+suffix, "desktop"), makeLogin("mobile-"+suffix, "mobile")
	defer client.Del(ctx, operatorSessionKey(desktopOld.token), operatorSessionKey(desktopNew.token), operatorSessionKey(mobile.token), operatorClientKey(userID, "desktop"), operatorClientKey(userID, "mobile"))
	if err := a.rememberLogin(ctx, desktopOld); err != nil {
		t.Fatal(err)
	}
	if err := a.rememberLogin(ctx, desktopNew); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.loadLogin(ctx, desktopOld.token); err != nil || ok {
		t.Fatalf("same-class old token remained valid: ok=%v err=%v", ok, err)
	}
	if _, ok, err := a.loadLogin(ctx, desktopNew.token); err != nil || !ok {
		t.Fatalf("same-class replacement invalid: ok=%v err=%v", ok, err)
	}
	if err := a.rememberLogin(ctx, mobile); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.loadLogin(ctx, desktopNew.token); err != nil || !ok {
		t.Fatalf("desktop token lost after mobile login: ok=%v err=%v", ok, err)
	}
	if _, ok, err := a.loadLogin(ctx, mobile.token); err != nil || !ok {
		t.Fatalf("mobile token invalid: ok=%v err=%v", ok, err)
	}
	a.forgetLoginClass(ctx, desktopOld.token, userID, "desktop")
	if current, err := client.Get(ctx, operatorClientKey(userID, "desktop")).Result(); err != nil || current != desktopNew.token {
		t.Fatalf("old logout removed replacement slot: current=%q err=%v", current, err)
	}
}

func TestRedisTouchLoginRenewsOnlyCurrentSlot(t *testing.T) {
	rawURL := os.Getenv("TEST_REDIS_URL")
	if rawURL == "" {
		t.Skip("set TEST_REDIS_URL for isolated Redis activity test")
	}
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(options)
	defer client.Close()
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("touch-%d", time.Now().UnixNano())
	userID := "isolated-" + suffix
	a := &app{operatorTokens: map[string]loginSession{}, redis: client}
	old := loginSession{token: "old-" + suffix, UserID: userID, Username: "isolated", Role: "operator", ClientClass: "desktop", Version: 1, ExpiresAt: time.Now().Add(time.Minute)}
	current := loginSession{token: "current-" + suffix, UserID: userID, Username: "isolated", Role: "operator", ClientClass: "desktop", Version: 1, ExpiresAt: time.Now().Add(time.Minute)}
	defer client.Del(ctx, operatorSessionKey(old.token), operatorSessionKey(current.token), operatorClientKey(userID, "desktop"))
	if err := a.rememberLogin(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := a.rememberLogin(ctx, current); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.touchLogin(ctx, old); err != nil || ok {
		t.Fatalf("replaced token revived: ok=%v err=%v", ok, err)
	}
	renewed, ok, err := a.touchLogin(ctx, current)
	if err != nil || !ok {
		t.Fatalf("current token did not renew: ok=%v err=%v", ok, err)
	}
	if renewed.ExpiresAt.Before(time.Now().Add(29 * time.Minute)) {
		t.Fatalf("renewal did not set idle TTL: %v", renewed.ExpiresAt)
	}
	a.mu.RLock()
	cached := a.operatorTokens[current.token]
	a.mu.RUnlock()
	if cached.ExpiresAt.Before(time.Now().Add(29 * time.Minute)) {
		t.Fatalf("memory cache expiry was not renewed: %v", cached.ExpiresAt)
	}
	a.mu.Lock()
	a.operatorTokens = map[string]loginSession{}
	a.mu.Unlock()
	if _, restored, err := a.loadLogin(ctx, current.token); err != nil || !restored {
		t.Fatalf("Redis session did not survive an empty process cache: restored=%v err=%v", restored, err)
	}
	ttl, err := client.PTTL(ctx, operatorClientKey(userID, "desktop")).Result()
	if err != nil || ttl < 29*time.Minute {
		t.Fatalf("slot TTL not renewed: %v %v", ttl, err)
	}
}
