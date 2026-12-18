package main

import (
	"bytes"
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

func TestHeadscaleDERPPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "derp.yaml")
	t.Setenv("HEADSCALE_DERP_MAP_PATH", path)
	expires := time.Now().Add(time.Hour)
	a := &app{operatorTokens: map[string]loginSession{
		credentialHash("operator"): {Role: "operator", ExpiresAt: expires},
		credentialHash("admin"):    {Role: "admin", ExpiresAt: expires},
	}}
	send := func(method, token string, change derpChange) *httptest.ResponseRecorder {
		data, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/v1/admin/headscale/derp", bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		w := httptest.NewRecorder()
		a.adminHeadscaleDERP(w, r)
		return w
	}
	post := func(status int, change derpChange) {
		t.Helper()
		if w := send(http.MethodPost, "admin", change); w.Code != status {
			t.Fatalf("%s: expected %d, got %d: %s", change.Action, status, w.Code, w.Body.String())
		}
	}
	old := derpRegion{ID: 900, Code: "old", Name: "Old # relay", Host: "old.example.org", DERPPort: 443, STUNPort: 3478}
	next := derpRegion{ID: 901, Code: "new", Name: "New relay", Host: "new.example.org", DERPPort: 8443, STUNPort: 3479}
	initial := derpChange{Action: "save", Regions: []derpRegion{old}}
	initial.Regions[0].ID = 0
	if w := send(http.MethodPost, "operator", initial); w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	post(http.StatusOK, initial)
	post(http.StatusConflict, initial)
	state, err := readDERPMap(path)
	if err != nil || len(state.Active) != 0 || len(state.Inactive) != 1 {
		t.Fatal(state, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "regions: {}") {
		t.Fatal("saved relay published prematurely")
	}
	pass := func(derpRegion) error { return nil }
	fail := func(derpRegion) error { return errors.New("unreachable") }
	apply := func(c derpChange, probe func(derpRegion) error, ok bool) {
		t.Helper()
		result, e := changeDERPState(state, c, nil, probe)
		if (e == nil) != ok {
			t.Fatalf("%v %v", c, e)
		}
		if ok {
			state = result
		}
	}
	apply(derpChange{Action: "enable", ID: 900}, fail, false)
	apply(derpChange{Action: "enable", ID: 900}, pass, true)
	stop := derpChange{Action: "disable", ID: 900, Confirmed: true}
	apply(stop, pass, false)
	apply(derpChange{Action: "delete", ID: 900}, pass, false)
	next.ID = 0
	apply(derpChange{Action: "save", Regions: []derpRegion{next}}, pass, true)
	apply(derpChange{Action: "enable", ID: 901}, pass, true)
	apply(stop, pass, false)
	state.EnabledAt = 0
	apply(stop, fail, false)
	apply(stop, pass, true)
	if len(state.Active) != 1 || state.Active[0].ID != 901 || len(state.Inactive) != 1 {
		t.Fatal(state)
	}
	apply(derpChange{Action: "delete", ID: 900}, pass, true)
	if err := os.WriteFile(path, []byte("regions: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	post(http.StatusServiceUnavailable, initial)
}
