package updates

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestProjectConfigurationScope(t *testing.T) {
	for p := range projectConfigPaths {
		if !ManagedPath(p) || !ConfigPath(p) {
			t.Fatal(p)
		}
	}
	for p := range projectTemplatePaths {
		if !ManagedPath(p) || ConfigPath(p) {
			t.Fatal(p)
		}
	}
	for _, p := range []string{"etc/screen-kiosk/update-public-keys.json", "home/screen/.config/canteen-agent/server-url", "etc/NetworkManager/system-connections/wired", "var/lib/canteen-agent/agent.key", "home/screen/.config/openbox/other", "etc/screen-kiosk/config.d/../update-public-key"} {
		if ManagedPath(p) {
			t.Fatal("protected path accepted", p)
		}
	}
}

func TestConfigurationMergeAndMigration(t *testing.T) {
	old, _ := jsonObject([]byte(`{"display":{"oldUrl":"","size":1,"removed":true},"deleted":1}`))
	current, _ := jsonObject([]byte(`{"display":{"oldUrl":"https://device.example","size":1,"removed":true},"custom":9007199254740993}`))
	next, _ := jsonObject([]byte(`{"display":{"url":"","size":2},"deleted":2,"new":true}`))
	r := ConfigMigration{From: "/display/oldUrl", To: "/display/url"}
	if e := renameConfig(old, r); e != nil {
		t.Fatal(e)
	}
	if e := renameConfig(current, r); e != nil {
		t.Fatal(e)
	}
	merged := mergeDefaults(old, current, next)
	b, _ := json.Marshal(merged)
	if string(b) != `{"custom":9007199254740993,"display":{"size":2,"url":"https://device.example"},"new":true}` {
		t.Fatal(string(b))
	}
	if e := renameConfig(map[string]any{"old": 1, "new": 2}, ConfigMigration{From: "/old", To: "/new"}); e == nil {
		t.Fatal("overwrote operator field")
	}
}

func configurationFixture(t *testing.T) (Manifest, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux transactions")
	}
	oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup := PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath
	t.Cleanup(func() {
		PrivateDir, targetRoot, commandHook, healthHook, spaceCheck, lookupPath = oldPrivate, oldRoot, oldCmd, oldHealth, oldSpace, oldLookup
	})
	PrivateDir, targetRoot = t.TempDir(), t.TempDir()
	stage := t.TempDir()
	commandHook = func(...string) error { return nil }
	healthHook = func() error { return nil }
	spaceCheck = func(string, uint64) error { return nil }
	lookupPath = func(s string) (string, error) { return s, nil }
	var base Base
	base.Version = "1.1.4"
	for _, p := range CorePaths {
		mode := os.FileMode(0644)
		if strings.HasPrefix(p, "usr/local/bin/") || strings.HasSuffix(p, "screen-maintenance.py") {
			mode = 0755
		}
		if e := writeComponent(targetRoot, p, []byte("unchanged"), mode, 0, 0); e != nil {
			t.Fatal(e)
		}
		base.Files = append(base.Files, record(p, []byte("unchanged"), int64(mode)))
	}
	for _, p := range []string{"usr/local/share/screen-kiosk/version", "var/lib/screen-kiosk/version"} {
		if e := writeComponent(targetRoot, p, []byte("1.1.4\n"), 0644, 0, 0); e != nil {
			t.Fatal(e)
		}
	}
	return Manifest{Profile: ProfileManaged, Version: "1.1.5", MinVersion: "1.1.4", Arch: "amd64", Target: append([]File(nil), base.Files...), Bases: []Base{base}}, stage
}

func TestConfigurationTransactions(t *testing.T) {
	for _, scenario := range []string{"success", "rollback", "conflict", "remove-custom"} {
		t.Run(scenario, func(t *testing.T) {
			m, stage := configurationFixture(t)
			p := "etc/screen-kiosk/config.d/display.json"
			old := []byte(`{"url":"","scale":1}`)
			current := []byte(`{"url":"https://operator.example","scale":1,"extra":true}`)
			next := []byte(`{"address":"","scale":2,"new":true}`)
			for name, data := range map[string][]byte{p: current, configCachePrefix + p: old} {
				if e := writeComponent(targetRoot, name, data, 0600, 0, 0); e != nil {
					t.Fatal(e)
				}
			}
			m.Bases[0].Files = append(m.Bases[0].Files, record(p, old, 0644))
			if scenario == "remove-custom" {
				m.Remove = []string{p}
			} else {
				f := record(p, next, 0644)
				m.Target = append(m.Target, f)
				m.Files = []File{f}
				m.ConfigMigrations = []ConfigMigration{{Path: p, From: "/url", To: "/address"}}
				if e := writeComponent(stage, p, next, 0644, 0, 0); e != nil {
					t.Fatal(e)
				}
			}
			if scenario == "rollback" {
				healthHook = func() error { return fmt.Errorf("injected health failure") }
			}
			if scenario == "conflict" {
				current = []byte(`{"url":"old","address":"existing"}`)
				writeComponent(targetRoot, p, current, 0600, 0, 0)
			}
			e := install(stage, m)
			if (e == nil) != (scenario == "success" || scenario == "remove-custom") {
				t.Fatalf("%s: %v", scenario, e)
			}
			got, _ := readComponent(targetRoot, p, configLimit)
			cached, _ := readComponent(targetRoot, configCachePrefix+p, configLimit)
			if got.Mode.Perm() != 0600 {
				t.Fatal("operator file mode changed")
			}
			if scenario == "success" {
				doc, _ := jsonObject(got.Data)
				if doc["address"] != "https://operator.example" || doc["scale"] != json.Number("2") || doc["extra"] != true || !bytes.Equal(cached.Data, next) {
					t.Fatal(string(got.Data))
				}
			} else if !bytes.Equal(got.Data, current) {
				t.Fatal("operator configuration lost", string(got.Data))
			}
			if scenario == "rollback" || scenario == "conflict" {
				if !bytes.Equal(cached.Data, old) {
					t.Fatal("default cache rollback failed")
				}
			}
			if scenario == "remove-custom" && cached.Exists {
				t.Fatal("retired default cache retained")
			}
		})
	}
}

func TestUnchangedAndModifiedTextConfiguration(t *testing.T) {
	for _, custom := range []bool{false, true} {
		t.Run(fmt.Sprint(custom), func(t *testing.T) {
			m, stage := configurationFixture(t)
			p := "home/screen/.config/openbox/rc.xml"
			old := []byte("<old/>")
			next := []byte("<new/>")
			current := old
			if custom {
				current = []byte("<operator/>")
			}
			writeComponent(targetRoot, p, current, 0644, 1234, 1234)
			m.Bases[0].Files = append(m.Bases[0].Files, record(p, old, 0644))
			f := record(p, next, 0644)
			m.Files = []File{f}
			m.Target = append(m.Target, f)
			writeComponent(stage, p, next, 0644, 0, 0)
			if e := install(stage, m); e != nil {
				t.Fatal(e)
			}
			got, e := readComponent(targetRoot, p, configLimit)
			if e != nil {
				t.Fatal(e)
			}
			want := next
			if custom {
				want = current
			}
			if !bytes.Equal(got.Data, want) || got.UID != 1234 || got.GID != 1234 {
				t.Fatal("text or ownership changed", got)
			}
		})
	}
}

func TestTrustRotationAndRollback(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(fmt.Sprint(rollback), func(t *testing.T) {
			m, stage := configurationFixture(t)
			pub, private, _ := ed25519.GenerateKey(rand.Reader)
			next, nextPrivate, _ := ed25519.GenerateKey(rand.Reader)
			key := base64.StdEncoding.EncodeToString(pub)
			newKey := base64.StdEncoding.EncodeToString(next)
			writeComponent(targetRoot, trustKeyPath, []byte(key+"\n"), 0644, 0, 0)
			p := "usr/local/share/screen-kiosk/assets/trust-note"
			f := record(p, []byte("change"), 0644)
			m.Target = append(m.Target, f)
			m.Files = []File{f}
			writeComponent(stage, p, []byte("change"), 0644, 0, 0)
			m.KeyRotation = &KeyRotation{PublicKey: newKey}
			verify := func(signer ed25519.PrivateKey) error {
				raw, _ := json.Marshal(m)
				_, e := verifyTrustedRelease(raw, base64.StdEncoding.EncodeToString(ed25519.Sign(signer, raw)), "1.1.4", "amd64")
				return e
			}
			m.KeyRotation = &KeyRotation{PublicKey: key, RetirePrevious: true}
			if e := verify(private); e == nil {
				t.Fatal("singleton old key retired itself")
			}
			m.KeyRotation = &KeyRotation{PublicKey: newKey}
			if e := verify(private); e != nil {
				t.Fatal(e)
			}
			if e := verify(nextPrivate); e == nil {
				t.Fatal("trusted unknown key")
			}
			if rollback {
				healthHook = func() error { return fmt.Errorf("injected") }
			}
			e := install(stage, m)
			if (e == nil) == rollback {
				t.Fatal(e)
			}
			keys, e := trustedKeys()
			if e != nil {
				t.Fatal(e)
			}
			if rollback {
				if len(keys) != 1 || keys[0] != key {
					t.Fatal("rotation rollback failed")
				}
				return
			}
			if len(keys) != 2 {
				t.Fatal(keys)
			}
			m.KeyRotation = &KeyRotation{PublicKey: key, RetirePrevious: true}
			if e := verify(private); e == nil {
				t.Fatal("old key claimed to be the introduced key")
			}
			m.KeyRotation = &KeyRotation{PublicKey: newKey}
			m.KeyRotation.RetirePrevious = true
			if e := verify(private); e == nil {
				t.Fatal("old key retired itself")
			}
			if e := verify(nextPrivate); e != nil {
				t.Fatal(e)
			}
			changes, e := planKeyRotation(m)
			if e != nil {
				t.Fatal(e)
			}
			for _, change := range changes {
				if e := writeComponent(targetRoot, change.Path, change.Data, change.Mode, 0, 0); e != nil {
					t.Fatal(e)
				}
			}
			m.KeyRotation = nil
			if e := verify(private); e == nil {
				t.Fatal("retired key still accepted")
			}
			if e := verify(nextPrivate); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestUnchangedConfigurationSeedsFutureMerge(t *testing.T) {
	m, stage := configurationFixture(t)
	p := "etc/screen-kiosk/config.d/display.json"
	old := []byte(`{"url":"","scale":1}`)
	f := record(p, old, 0644)
	m.Target = append(m.Target, f)
	m.Bases[0].Files = append(m.Bases[0].Files, f)
	writeComponent(targetRoot, p, old, 0644, 0, 0)
	asset := "usr/local/share/screen-kiosk/new.txt"
	change := record(asset, []byte("added"), 0644)
	m.Target = append(m.Target, change)
	m.Files = []File{change}
	writeComponent(stage, asset, []byte("added"), 0644, 0, 0)
	if e := install(stage, m); e != nil {
		t.Fatal(e)
	}
	cached, _ := readComponent(targetRoot, configCachePrefix+p, configLimit)
	if !bytes.Equal(cached.Data, old) {
		t.Fatal("unchanged default was not saved")
	}
	writeComponent(targetRoot, p, []byte(`{"url":"custom","scale":1}`), 0644, 0, 0)
	next := []byte(`{"url":"","scale":2}`)
	m.Bases = []Base{{Version: "1.1.5", Files: append([]File(nil), m.Target...)}}
	m.Version, m.MinVersion = "1.1.6", "1.1.5"
	for i := range m.Target {
		if m.Target[i].Path == p {
			m.Target[i] = record(p, next, 0644)
		}
	}
	m.Files = []File{record(p, next, 0644)}
	writeComponent(stage, p, next, 0644, 0, 0)
	if e := install(stage, m); e != nil {
		t.Fatal(e)
	}
	got, _ := readComponent(targetRoot, p, configLimit)
	doc, _ := jsonObject(got.Data)
	if doc["url"] != "custom" || doc["scale"] != json.Number("2") {
		t.Fatal(string(got.Data))
	}
}

func TestRejectUpdaterLosingConfigurationOrTrustCapabilities(t *testing.T) {
	for _, scenario := range []string{"configuration", "trust", "supported"} {
		t.Run(scenario, func(t *testing.T) {
			_, _ = configurationFixture(t)
			commandHook = nil
			caps := `{"managedUpdates":true,"configurationUpdates":true,"keyRotation":true}`
			if scenario == "configuration" {
				caps = `{"managedUpdates":true}`
			}
			if scenario == "trust" {
				caps = `{"managedUpdates":true,"configurationUpdates":true}`
			}
			program := []byte("#!/bin/sh\nprintf '%s\\n' '" + caps + "'\n")
			if e := writeComponent(targetRoot, "usr/local/bin/screen-update", program, 0755, 0, 0); e != nil {
				t.Fatal(e)
			}
			m := Manifest{Profile: ProfileManaged, Target: []File{{Path: "etc/canteen-agent/config.json"}}}
			if scenario == "trust" {
				writeComponent(targetRoot, trustSetPath, []byte("[]"), 0644, 0, 0)
			}
			e := checkInstalledComponents(m)
			if (e == nil) != (scenario == "supported") {
				t.Fatalf("%s: %v", scenario, e)
			}
		})
	}
}
