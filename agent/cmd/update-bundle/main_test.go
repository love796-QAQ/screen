package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"example.edu/canteen-agent/internal/updates"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentBundleSignsOnlyStagedBinary(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "usr/local/bin/canteen-agent")
	if err := os.MkdirAll(filepath.Dir(bin), 0755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte("package main\nvar agentVersion string\nfunc main(){ println(agentVersion) }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-ldflags=-X main.agentVersion=1.2.3", "-o", bin, source)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v %s", err, output)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	key, pub := filepath.Join(keys, "private"), filepath.Join(keys, "public")
	for p, b := range map[string][]byte{key: private, pub: public} {
		if err := os.WriteFile(p, []byte(base64.StdEncoding.EncodeToString(b)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(root, "agent.tar.gz")
	if err := runAgentBundle(root, "1.2.4", "", "", key, pub, out); err == nil {
		t.Fatal("accepted mismatched binary version")
	}
	if err := runAgentBundle(root, "1.2.3", "1.2.2", "test", key, pub, out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	contents := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		contents[h.Name], err = io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
	}
	var manifest updates.Manifest
	if len(contents) != 3 || json.Unmarshal(contents["manifest.json"], &manifest) != nil || manifest.Profile != "agent" || manifest.Arch != "amd64" || len(manifest.Files) != 1 || manifest.Files[0].Mode != 0755 {
		t.Fatalf("unexpected bundle: %+v", manifest)
	}
	sig, err := base64.StdEncoding.DecodeString(string(contents["signature.ed25519"]))
	if err != nil || !ed25519.Verify(public, contents["manifest.json"], sig) {
		t.Fatal("invalid signature", err)
	}
	digest := sha256.Sum256(contents["payload/usr/local/bin/canteen-agent"])
	if hex.EncodeToString(digest[:]) != manifest.Files[0].SHA256 {
		t.Fatal("payload hash mismatch")
	}
}

func testFile(p, body string, mode int64) updates.File {
	s := sha256.Sum256([]byte(body))
	return updates.File{Path: p, SHA256: hex.EncodeToString(s[:]), Mode: mode}
}

func TestSignerMatchesRotationPolicy(t *testing.T) {
	oldPublic, oldPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newPublic, newPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rotation := &updates.KeyRotation{PublicKey: base64.StdEncoding.EncodeToString(newPublic)}
	if err := validateSigningKey(oldPrivate, oldPublic, rotation); err != nil {
		t.Fatalf("staging rotation should allow old signer: %v", err)
	}
	rotation.RetirePrevious = true
	if err := validateSigningKey(oldPrivate, oldPublic, rotation); err == nil {
		t.Fatal("allowed previous key to sign retirement")
	}
	if err := validateSigningKey(newPrivate, oldPublic, rotation); err != nil {
		t.Fatalf("new signer rejected for retirement: %v", err)
	}
}

func TestManagedManifestConfigMigrationAndRotation(t *testing.T) {
	files := make([]updates.File, 0, len(updates.CorePaths)+1)
	for _, p := range updates.CorePaths {
		mode := int64(0644)
		if strings.HasPrefix(p, "usr/local/bin/") {
			mode = 0755
		}
		files = append(files, testFile(p, "core", mode))
	}
	config := testFile("etc/canteen-agent/config.json", `{"gateway":{"old":1}}`, 0644)
	files = append(files, config)
	m := updates.Manifest{Profile: updates.ProfileManaged, Version: "1.2.0", Arch: "amd64", MinVersion: "1.1.4", Target: files, Files: files, ConfigMigrations: []updates.ConfigMigration{{Path: config.Path, From: "/gateway/old", To: "/gateway/new"}}, KeyRotation: &updates.KeyRotation{PublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}}
	if err := updates.ValidateManifestFiles(m); err != nil {
		t.Fatalf("valid migration/rotation rejected: %v", err)
	}
	m.ConfigMigrations[0].From = "/gateway/id"
	if err := updates.ValidateManifestFiles(m); err == nil {
		t.Fatal("accepted migration of protected identity")
	}
	m.ConfigMigrations[0].From = "/gateway/old"
	m.KeyRotation.PublicKey = "bad"
	if err := updates.ValidateManifestFiles(m); err == nil {
		t.Fatal("accepted invalid rotation key")
	}
}

func TestBaselineCapabilitiesGateAdvancedFeatures(t *testing.T) {
	base := []byte(`{"managedUpdates":true}`)
	if err := validateCapabilityJSON(base, false, false); err != nil {
		t.Fatal(err)
	}
	if err := validateCapabilityJSON(base, true, false); err == nil {
		t.Fatal("accepted configuration feature without baseline capability")
	}
	if err := validateCapabilityJSON(base, false, true); err == nil {
		t.Fatal("accepted key rotation without baseline capability")
	}
	full := []byte(`{"managedUpdates":true,"configurationUpdates":true,"keyRotation":true}`)
	if err := validateCapabilityJSON(full, true, true); err != nil {
		t.Fatal(err)
	}
}

func TestTargetHelperCapabilityRequirements(t *testing.T) {
	plain := map[string]updates.File{"usr/local/bin/screen-helper": testFile("usr/local/bin/screen-helper", "x", 0755)}
	if config, rotation := helperCapabilityRequirements(plain, nil, nil); config || rotation {
		t.Fatal("ordinary target unexpectedly requires advanced updater capabilities")
	}
	configFiles := map[string]updates.File{"etc/canteen-agent/config.json": testFile("etc/canteen-agent/config.json", "{}", 0644)}
	if config, rotation := helperCapabilityRequirements(configFiles, nil, nil); !config || rotation {
		t.Fatal("target config did not require configuration capability")
	}
	if config, rotation := helperCapabilityRequirements(plain, nil, &updates.KeyRotation{PublicKey: "key"}); config || !rotation {
		t.Fatal("key rotation did not require rotation capability")
	}
}

func TestValidateMinimumAllowsTargetAboveExplicitMinimum(t *testing.T) {
	if err := validateMinVersion("1.1.4", "1.1.4"); err == nil {
		t.Fatal("accepted an uninstallable same-version floor")
	}
	if err := validateMinVersion("1.1.5", "1.1.4"); err != nil {
		t.Fatalf("valid target/minimum rejected: %v", err)
	}
	if err := validateMinVersion("1.1.3", "1.1.4"); err == nil {
		t.Fatal("accepted target below explicit minimum")
	}
}

func TestSelectDiffAndUnionAcrossBaselines(t *testing.T) {
	old := testFile("usr/local/share/screen-kiosk/old.html", "old", 0644)
	changed := testFile("usr/local/share/screen-kiosk/start.html", "new", 0644)
	added := testFile("usr/local/share/screen-kiosk/assets/logo.svg", "logo", 0644)
	target := map[string]updates.File{changed.Path: changed, added.Path: added}
	base1 := map[string]updates.File{old.Path: old, changed.Path: testFile(changed.Path, "old", 0644)}
	base2 := map[string]updates.File{old.Path: old, changed.Path: changed}
	files, remove := selectDiff(target, []map[string]updates.File{base1, base2})
	if len(files) != 2 || files[0].Path != added.Path || files[1].Path != changed.Path {
		t.Fatalf("unexpected union payload: %#v", files)
	}
	if len(remove) != 1 || remove[0] != old.Path {
		t.Fatalf("unexpected removals: %#v", remove)
	}
}

func TestManagedSnapshotSkipsVersionAndRejectsManagedSymlink(t *testing.T) {
	root := t.TempDir()
	write := func(p string) {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("usr/local/share/screen-kiosk/version")
	write("usr/local/share/screen-kiosk/resource.html")
	write("etc/passwd")
	files, _, err := snapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["usr/local/share/screen-kiosk/version"]; ok {
		t.Fatal("version control file must not enter managed inventory")
	}
	if _, ok := files["usr/local/share/screen-kiosk/resource.html"]; !ok {
		t.Fatal("managed project resource omitted")
	}
	if _, ok := files["etc/passwd"]; ok {
		t.Fatal("OS file entered managed inventory")
	}
	if err := os.Symlink(filepath.Join(root, "usr/local/share/screen-kiosk/resource.html"), filepath.Join(root, "usr/local/share/screen-kiosk/linked.html")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, _, err := snapshot(root); err == nil {
		t.Fatal("accepted symlink in managed namespace")
	}
}

func TestManagedManifestValidatesSnapshotAndBaselines(t *testing.T) {
	files := make([]updates.File, 0, len(updates.CorePaths))
	for _, p := range updates.CorePaths {
		mode := int64(0644)
		if len(p) >= 14 && p[:14] == "usr/local/bin/" {
			mode = 0755
		}
		files = append(files, testFile(p, "target", mode))
	}
	resource := testFile("usr/local/share/screen-kiosk/page.html", "target resource", 0644)
	files = append(files, resource)
	m := updates.Manifest{Profile: updates.ProfileManaged, Version: "1.2.0", Arch: "amd64", MinVersion: "1.1.4", Target: files, Files: files}
	if err := updates.ValidateManifestFiles(m); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	base := make([]updates.File, len(files))
	copy(base, files)
	base[len(base)-1] = testFile(resource.Path, "old resource", 0644)
	m.Bases = []updates.Base{{Version: "1.1.4", Files: base}}
	m.Files = []updates.File{resource}
	if err := updates.ValidateManifestFiles(m); err != nil {
		t.Fatalf("valid diff rejected: %v", err)
	}
	m.Files = nil
	if err := updates.ValidateManifestFiles(m); err == nil {
		t.Fatal("accepted omitted changed resource")
	}
	legacy := updates.Manifest{Version: "1.2.0", Arch: "amd64", MinVersion: "1.1.4", Files: []updates.File{testFile("usr/local/bin/canteen-agent", "legacy", 0755)}}
	if err := updates.ValidateManifestFiles(legacy); err != nil {
		t.Fatalf("legacy package compatibility decoder rejected old package: %v", err)
	}
	legacy.Profile = "unknown"
	if err := updates.ValidateManifestFiles(legacy); err == nil {
		t.Fatal("accepted unknown old profile")
	}
}

func TestValidateBinariesAlwaysChecksUpdateHelperAndVersion(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "usr/local/bin"), 0755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte("package main\nvar agentVersion string\nfunc main(){}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"canteen-agent", "screen-terminal-control", "screen-update"} {
		args := []string{"build"}
		if name == "canteen-agent" {
			args = append(args, "-ldflags=-X main.agentVersion=1.2.0")
		}
		args = append(args, "-o", filepath.Join(root, "usr/local/bin", name), source)
		cmd := exec.Command("go", args...)
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("fixture build: %v %s", e, b)
		}
	}
	if err := validateBinaries(root, "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "usr/local/bin/screen-update")); err != nil {
		t.Fatal(err)
	}
	if err := validateBinaries(root, "1.2.0"); err == nil {
		t.Fatal("accepted target without update helper")
	}
}
