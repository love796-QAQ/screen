package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func updateTestEnvironment(t *testing.T) {
	t.Helper()
	oldDir, oldPath, oldStarter, oldBound := updateDirectory, updateStatusPath, updateStarter, updateRemoteBound
	updateDirectory = t.TempDir()
	updateStatusPath = filepath.Join(t.TempDir(), "status.json")
	updateStarter = func() error { return nil }
	updateRemoteBound = func() bool { return false }
	updateControl.pendingID = ""
	updateControl.queuedAt = time.Time{}
	t.Cleanup(func() {
		updateDirectory, updateStatusPath, updateStarter, updateRemoteBound = oldDir, oldPath, oldStarter, oldBound
		updateControl.pendingID = ""
	})
}
func seedUpdateState(t *testing.T, state map[string]any) {
	t.Helper()
	data, _ := json.Marshal(state)
	if err := os.WriteFile(updateStatusPath, data, 0644); err != nil {
		t.Fatal(err)
	}
}
func callUpdate(t *testing.T, internal bool, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s := &service{}
	s.installUpdateHandlers(mux, internal)
	method := http.MethodPost
	if body == "" {
		method = http.MethodGet
	}
	r := httptest.NewRequest(method, "http://localhost/api/v1/terminal/updates"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://localhost")
	if internal {
		r.Header.Set("X-Terminal-Expires", time.Now().Add(time.Minute).Format(time.RFC3339))
		r.Header.Set("X-Terminal-User", "test")
		r.Header.Set("X-Terminal-Gateway", "test")
		r.Header.Set("X-Terminal-Request-ID", "test")
		r.Header.Set("X-Terminal-Action", "terminal.manage")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}
func TestUpdateLocalCheckDoesNotRequireBinding(t *testing.T) {
	updateTestEnvironment(t)
	w := callUpdate(t, false, "/check", "{}")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(updateDirectory, "request.json"))
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	_ = json.Unmarshal(data, &request)
	if request["action"] != "check" {
		t.Fatal(request)
	}
	if w = callUpdate(t, false, "/check", "{}"); w.Code != 409 {
		t.Fatal("duplicate task accepted", w.Code)
	}
}
func TestUpdateInstallRequiresAvailableDownloadedExactVersion(t *testing.T) {
	updateTestEnvironment(t)
	for _, state := range []map[string]any{{"available": false}, {"available": true, "availableVersion": "1.2.0"}, {"available": true, "availableVersion": "1.2.1", "downloaded": true}} {
		seedUpdateState(t, state)
		if w := callUpdate(t, false, "/install", `{"version":"1.2.0"}`); w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	seedUpdateState(t, map[string]any{"available": true, "availableVersion": "1.2.0", "downloaded": true})
	if w := callUpdate(t, false, "/install", `{"version":"1.2.0"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestUpdateRemoteStartRequiresInternalBoundAndAvailable(t *testing.T) {
	updateTestEnvironment(t)
	seedUpdateState(t, map[string]any{"available": true, "availableVersion": "1.2.0"})
	for _, internal := range []bool{false, true} {
		if w := callUpdate(t, internal, "/start", `{"version":"1.2.0"}`); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	updateRemoteBound = func() bool { return true }
	if w := callUpdate(t, true, "/start", `{"version":"1.2.0"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestUpdateStartFailureIsReportedAndNoInstallCancel(t *testing.T) {
	updateTestEnvironment(t)
	updateStarter = func() error { return errors.New("service unavailable") }
	if w := callUpdate(t, false, "/check", "{}"); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	seedUpdateState(t, map[string]any{"status": "installing"})
	if w := callUpdate(t, false, "/cancel", "{}"); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}
