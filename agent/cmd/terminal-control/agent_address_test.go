package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredAgentURLHonorsExplicitEmptyOverride(t *testing.T) {
	dir := t.TempDir()
	override := filepath.Join(dir, "server-url")
	defaults := filepath.Join(dir, "config.json")
	if err := os.WriteFile(defaults, []byte(`{"server":{"url":"https://ops.example.org"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := configuredAgentURL(override, defaults); got != "https://ops.example.org" {
		t.Fatalf("default URL = %q", got)
	}
	if err := writeText(override, "\n", 0600); err != nil {
		t.Fatal(err)
	}
	if got := configuredAgentURL(override, defaults); got != "" {
		t.Fatalf("explicitly cleared URL = %q", got)
	}
}

func TestSettingsServerAddressAcceptsBlank(t *testing.T) {
	for input, want := range map[string]string{"": "", " \t ": "", "192.168.1.85:18080": "http://192.168.1.85:18080"} {
		if got, err := normalizeSettingsAddress("server", input); got != want || err != nil {
			t.Errorf("normalizeSettingsAddress(server, %q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := normalizeSettingsAddress("server", "http://host:70000"); err == nil {
		t.Fatal("invalid nonempty address accepted")
	}
}

func TestAgentAddressSaveRequiresExplicitURLField(t *testing.T) {
	s := &service{}
	for _, body := range []string{`{}`, `{"url":null}`} {
		rec := httptest.NewRecorder()
		s.agent(rec, httptest.NewRequest(http.MethodPut, "/api/v1/terminal/agent", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("PUT with %s returned %d", body, rec.Code)
		}
	}
}
