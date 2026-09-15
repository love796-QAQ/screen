package main

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

// tenantTestDatabaseURL is deliberately test-only. Future tenant isolation
// integration tests must opt in with a separate DSN and can never silently
// reuse the application's configured database.
func tenantTestDatabaseURL(testDSN, appDSN string) (string, error) {
	testDSN, appDSN = strings.TrimSpace(testDSN), strings.TrimSpace(appDSN)
	if testDSN == "" {
		return "", errors.New("TEST_TENANT_DATABASE_URL is required")
	}
	if appDSN != "" && testDSN == appDSN {
		return "", errors.New("tenant tests refuse DATABASE_URL")
	}
	u, err := url.Parse(testDSN)
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return "", errors.New("TEST_TENANT_DATABASE_URL must be a complete PostgreSQL DSN")
	}
	return testDSN, nil
}

func TestTenantIsolationTestDSNGuard(t *testing.T) {
	valid := "postgres://tenant_test:secret@127.0.0.1:55432/tenant_isolation_test?sslmode=disable"
	if got, err := tenantTestDatabaseURL(valid, "postgres://app:secret@db/app"); err != nil || got != valid {
		t.Fatalf("independent test DSN rejected: got=%q err=%v", got, err)
	}
	if _, err := tenantTestDatabaseURL(valid, valid); err == nil {
		t.Fatal("test DSN equal to DATABASE_URL was accepted")
	}
	if _, err := tenantTestDatabaseURL("postgres://broken", ""); err == nil {
		t.Fatal("incomplete test DSN was accepted")
	}
}
