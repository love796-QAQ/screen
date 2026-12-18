package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestSecuritySettingsOptions(t *testing.T) {
	defaults := defaultSecuritySettings()
	if defaults != (securitySettings{120, 12, 5, 5, true}) || !validSecuritySettings(defaults) {
		t.Fatalf("unexpected default policy: %+v", defaults)
	}
	for _, idle := range []int{30, 60, 120, 240} {
		for _, hours := range []int{8, 12, 24} {
			for _, warning := range []int{1, 5, 10} {
				for _, grace := range []int{1, 5, 10, 15} {
					if !validSecuritySettings(securitySettings{idle, hours, warning, grace, false}) {
						t.Fatalf("rejected policy %d %d %d %d", idle, hours, warning, grace)
					}
				}
			}
		}
	}
	for _, invalid := range []securitySettings{{}, {31, 12, 5, 5, true}, {120, 9, 5, 5, true}, {120, 12, 2, 5, true}, {120, 12, 5, 2, true}} {
		if validSecuritySettings(invalid) {
			t.Fatalf("accepted invalid policy: %+v", invalid)
		}
	}
}

func TestLoginPolicyCapsRenewalAndAppliesReductions(t *testing.T) {
	now := time.Now()
	issued := now.Add(-7*time.Hour - 59*time.Minute)
	p := loginSession{token: "token", UserID: "user", ClientClass: "desktop", IssuedAt: issued, LastActivityAt: now.Add(-time.Minute), AbsoluteExpiresAt: issued.Add(12 * time.Hour), ExpiresAt: now.Add(time.Hour)}
	a := &app{securityConfig: securitySettings{120, 8, 5, 5, true}, operatorTokens: map[string]loginSession{p.token: p}}
	renewed, ok, err := a.touchLogin(context.Background(), p)
	if err != nil || !ok {
		t.Fatalf("renewal failed: %v %v", ok, err)
	}
	if !renewed.AbsoluteExpiresAt.Equal(issued.Add(8*time.Hour)) || !renewed.ExpiresAt.Equal(renewed.AbsoluteExpiresAt) {
		t.Fatalf("renewal exceeded absolute deadline: %+v", renewed)
	}
	expired := p
	expired.IssuedAt = now.Add(-9 * time.Hour)
	a.operatorTokens[p.token] = expired
	if _, ok, err := a.touchLogin(context.Background(), expired); ok || err != nil {
		t.Fatalf("expired login renewed: %v %v", ok, err)
	}
	p.IssuedAt, p.LastActivityAt = now.Add(-2*time.Hour), now.Add(-time.Hour)
	p.ExpiresAt, p.AbsoluteExpiresAt = now.Add(time.Hour), now.Add(8*time.Hour)
	a.securityConfig = securitySettings{30, 8, 5, 5, false}
	a.operatorTokens[p.token] = p
	if _, ok, err := a.touchLogin(context.Background(), p); ok || err != nil {
		t.Fatalf("idle policy reduction did not expire login: %v %v", ok, err)
	}
}

func TestLoginMetadataIncludesSecurityPolicy(t *testing.T) {
	now := time.Now()
	p := loginSession{token: credentialHash("test"), UserID: "user", Role: "admin", ClientClass: "desktop", IssuedAt: now, LastActivityAt: now, ExpiresAt: now.Add(2 * time.Hour), AbsoluteExpiresAt: now.Add(12 * time.Hour)}
	a := &app{operatorTokens: map[string]loginSession{p.token: p}}
	for _, tc := range []struct {
		method string
		handle func(http.ResponseWriter, *http.Request)
	}{{"GET", a.me}, {"POST", a.activity}} {
		r := httptest.NewRequest(tc.method, "/api/v1/auth", nil)
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "test"})
		w := httptest.NewRecorder()
		tc.handle(w, r)
		var body struct {
			ExpiresAt         time.Time        `json:"expiresAt"`
			AbsoluteExpiresAt time.Time        `json:"absoluteExpiresAt"`
			SecuritySettings  securitySettings `json:"securitySettings"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.ExpiresAt.IsZero() || !body.AbsoluteExpiresAt.Equal(p.AbsoluteExpiresAt) || body.SecuritySettings != defaultSecuritySettings() {
			t.Fatalf("%s: %d %s", tc.method, w.Code, w.Body.String())
		}
	}
}

func TestLoginRenewalUsesCurrentStateForLongLivedConnection(t *testing.T) {
	now := time.Now()
	current := loginSession{token: "token", UserID: "user", ClientClass: "desktop", IssuedAt: now.Add(-3 * time.Hour), LastActivityAt: now.Add(-time.Minute), AbsoluteExpiresAt: now.Add(9 * time.Hour), ExpiresAt: now.Add(time.Hour)}
	stale := current
	stale.ExpiresAt = now.Add(-time.Minute)
	a := &app{operatorTokens: map[string]loginSession{current.token: current}}
	renewed, ok, err := a.touchLogin(context.Background(), stale)
	if err != nil || !ok || !renewed.ExpiresAt.After(now.Add(time.Hour)) {
		t.Fatalf("current login was not renewed: %+v %v %v", renewed, ok, err)
	}
}

func TestSecurityPolicyReplicaRefresh(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	a := &app{db: db}
	if err = a.loadSecuritySettings(ctx); err != nil {
		t.Fatal(err)
	}
	previous := a.securitySettings().AutoReconnect
	if _, err = db.ExecContext(ctx, "UPDATE platform_security_settings SET auto_reconnect=NOT auto_reconnect WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("UPDATE platform_security_settings SET auto_reconnect=$1 WHERE singleton", previous)
	go a.refreshSecuritySettings(ctx, 10*time.Millisecond)
	for a.securitySettings().AutoReconnect == previous {
		select {
		case <-ctx.Done():
			t.Fatal("stale replica policy")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
