package updates

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedUnitStateLifecycle(t *testing.T) {
	oldRoot, oldOutput, oldCommand := targetRoot, unitOutput, commandHook
	t.Cleanup(func() { targetRoot, unitOutput, commandHook = oldRoot, oldOutput, oldCommand })
	targetRoot = t.TempDir()
	mustWriteUnit := func(name, contents string) {
		t.Helper()
		p := filepath.Join(targetRoot, "etc/systemd/system", name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mustWriteUnit("screen-old.service", "[Service]\nExecStart=/bin/true\n")
	mustWriteUnit("screen-update-check.timer", "[Timer]\nOnBootSec=1m\n")
	// The running updater/recovery/check services must not be captured or stopped.
	m := Manifest{Files: []File{
		{Path: "etc/systemd/system/screen-old.service"},
		{Path: "etc/systemd/system/screen-new.timer"},
		{Path: "etc/systemd/system/screen-update.service"},
		{Path: "etc/systemd/system/screen-update-recover.service"},
		{Path: "etc/systemd/system/screen-update-check.service"},
		{Path: "etc/systemd/system/screen-update-check.timer"},
	}, Remove: []string{"etc/systemd/system/screen-gone.service"}}
	var calls []string
	unitOutput = func(args ...string) (string, error) {
		name, action := args[2], args[1]
		if action == "is-enabled" {
			if name == "screen-old.service" {
				return "disabled", fmt.Errorf("disabled")
			}
			if name == "screen-update-check.timer" {
				return "enabled", nil
			}
			if name == "screen-new.timer" {
				return "not-found", fmt.Errorf("not found")
			}
			return "not-found", fmt.Errorf("not found")
		}
		if action == "is-active" {
			if name == "screen-old.service" {
				return "inactive", fmt.Errorf("inactive")
			}
			if name == "screen-update-check.timer" {
				return "active", nil
			}
			return "inactive", fmt.Errorf("inactive")
		}
		return "", fmt.Errorf("unexpected query: %v", args)
	}
	commandHook = func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	states, err := captureUnitStates(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 4 {
		t.Fatalf("captured %d states, want 4: %+v", len(states), states)
	}
	if err := stopChangedUnits(states); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != "systemctl stop screen-update-check.timer" {
		t.Fatalf("did not only stop the changed check timer: %v", calls)
	}
	mustWriteUnit("screen-new.timer", "[Timer]\nOnBootSec=1m\n[Install]\nWantedBy=timers.target\n")
	// The old service is disabled and remains inactive. The new installable timer
	// is enabled and started. A removed unit that was already disabled needs no action.
	if err := applyUnitStates(states); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "systemctl enable --now screen-new.timer") {
		t.Fatalf("new installable timer was not enabled and started: %s", joined)
	}
	if !strings.Contains(joined, "systemctl start screen-update-check.timer") {
		t.Fatalf("previously active check timer was not restarted: %s", joined)
	}
	if strings.Contains(joined, "screen-update.service") || strings.Contains(joined, "screen-update-recover.service") || strings.Contains(joined, "screen-update-check.service") {
		t.Fatalf("transaction/check units were modified: %s", joined)
	}
}

func TestRemovedAndRollbackUnitStates(t *testing.T) {
	oldRoot, oldOutput, oldCommand := targetRoot, unitOutput, commandHook
	t.Cleanup(func() { targetRoot, unitOutput, commandHook = oldRoot, oldOutput, oldCommand })
	targetRoot = t.TempDir()
	path := rootPath("etc/systemd/system/screen-removed.service")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[Service]\nExecStart=/bin/true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var calls []string
	unitOutput = func(args ...string) (string, error) {
		if args[1] == "is-enabled" {
			return "enabled", nil
		}
		return "active", nil
	}
	commandHook = func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	states := []unitState{{Name: "screen-removed.service", Enabled: true, Active: true, Existed: true, Removed: true}}
	if err := stopChangedUnits(states); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := applyUnitStates(states); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(calls, "\n"); !strings.Contains(joined, "systemctl stop screen-removed.service") || !strings.Contains(joined, "systemctl disable screen-removed.service") {
		t.Fatalf("removed unit was not stopped and disabled: %s", joined)
	}

	// Rollback of an added unit must stop and disable it, while never stopping
	// the updater service that is executing recovery.
	newUnit := rootPath("etc/systemd/system/screen-added.service")
	if err := os.WriteFile(newUnit, []byte("[Service]\nExecStart=/bin/true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	calls = nil
	if err := undoNewUnits([]unitState{{Name: "screen-added.service"}}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "systemctl stop screen-added.service") || !strings.Contains(joined, "systemctl disable screen-added.service") {
		t.Fatalf("new unit rollback did not stop and disable unit: %s", joined)
	}
	if strings.Contains(joined, "screen-update.service") || strings.Contains(joined, "screen-update-recover.service") {
		t.Fatalf("rollback touched updater/recovery unit: %s", joined)
	}
}

func TestUnitInstallSectionRequiresInstallDirective(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"[Service]\nWantedBy=multi-user.target\n", false},
		{"[Install]\n# WantedBy=multi-user.target\n", false},
		{"[Install]\nWantedBy=multi-user.target\n", true},
		{"[Install]\nAlias=screen-alias.service\n", true},
	} {
		p := filepath.Join(t.TempDir(), "unit")
		if err := os.WriteFile(p, []byte(tc.text), 0644); err != nil {
			t.Fatal(err)
		}
		got, err := unitHasInstallSection(p)
		if err != nil || got != tc.want {
			t.Errorf("unitHasInstallSection(%q) = %v, %v; want %v", tc.text, got, err, tc.want)
		}
	}
}

func TestHealthUnitStates(t *testing.T) {
	oldRoot, oldOutput := targetRoot, unitOutput
	t.Cleanup(func() { targetRoot, unitOutput = oldRoot, oldOutput })
	targetRoot = t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := rootPath(filepath.Join("etc/systemd/system", name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("screen-old.service", "[Service]\nType=simple\n")
	write("screen-new.timer", "[Timer]\nOnBootSec=1m\n[Install]\nWantedBy=timers.target\n")
	write("screen-new-shot.service", "[Service]\nType=oneshot\n[Install]\nWantedBy=multi-user.target\n")
	write("screen-static.service", "[Service]\nType=simple\n")
	states := []unitState{
		{Name: "screen-old.service", Existed: true, Active: true},
		{Name: "screen-new.timer"},
		{Name: "screen-new-shot.service"},
		{Name: "screen-static.service"},
		{Name: "screen-removed.service", Existed: true, Removed: true},
		{Name: "screen-update.service", Existed: true, Active: true},
	}
	active := map[string]string{
		"screen-old.service":      "active",
		"screen-new.timer":        "active",
		"screen-new-shot.service": "inactive",
		"screen-static.service":   "inactive",
		"screen-removed.service":  "active",
		"screen-update.service":   "inactive",
	}
	oneshootResult := "success"
	unitOutput = func(args ...string) (string, error) {
		if args[1] == "is-active" {
			return active[args[2]], nil
		}
		if args[1] == "show" {
			if args[3] == "-p" && args[4] == "Type" {
				if args[2] == "screen-new-shot.service" {
					return "oneshot", nil
				}
				return "simple", nil
			}
			if args[3] == "-p" && args[4] == "Result" {
				return oneshootResult, nil
			}
		}
		return "", fmt.Errorf("unexpected unit query: %v", args)
	}
	if err := healthUnitStates(states); err != nil {
		t.Fatalf("healthy managed units rejected: %v", err)
	}
	active["screen-old.service"] = "inactive"
	if err := healthUnitStates(states); err == nil || !strings.Contains(err.Error(), "screen-old.service") {
		t.Fatalf("inactive previously-active service accepted: %v", err)
	}
	active["screen-old.service"] = "active"
	oneshootResult = "exit-code"
	if err := healthUnitStates(states); err == nil || !strings.Contains(err.Error(), "screen-new-shot.service") {
		t.Fatalf("failed oneshot accepted: %v", err)
	}
}
