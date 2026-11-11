package updates

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   int64  `json:"mode"`
}
type Base struct {
	Version string `json:"version"`
	Files   []File `json:"files"`
}

type Manifest struct {
	ConfigMigrations []ConfigMigration `json:"configMigrations,omitempty"`
	KeyRotation      *KeyRotation      `json:"keyRotation,omitempty"`
	Target           []File            `json:"target,omitempty"`
	Bases            []Base            `json:"bases,omitempty"`
	Remove           []string          `json:"remove,omitempty"`
	Profile          string            `json:"profile,omitempty"`
	Version          string            `json:"version"`
	Arch             string            `json:"arch"`
	MinVersion       string            `json:"minVersion"`
	Notes            string            `json:"notes"`
	RequiresReboot   bool              `json:"requiresReboot"`
	Files            []File            `json:"files"`
}
type Release struct {
	Manifest   json.RawMessage `json:"manifest"`
	Signature  string          `json:"signature"`
	PackageURL string          `json:"packageUrl"`
}

const ProfileComplete = "complete"

// LegacyAllowed is the original application-only package path set. It remains
// valid for compatibility with agents that predate complete gateway updates.
var LegacyAllowed = map[string]bool{
	"usr/local/bin/canteen-agent": true, "usr/local/bin/screen-terminal-control": true,
	"usr/local/lib/screen-maintenance.py": true, "usr/local/share/screen-kiosk/unconfigured.html": true,
	"usr/local/bin/screen-kiosk-session": true, "usr/local/bin/screen-settings": true,
	"usr/local/bin/screen-settings-gtk.py": true, "usr/local/bin/screen-display-mode": true,
	"usr/local/bin/screen-kiosk-clear-cache": true, "usr/local/bin/screen-validate-url": true,
	"usr/local/bin/configure-display-url": true, "usr/local/bin/screen-type": true,
	"usr/local/bin/open-network-settings": true, "usr/local/bin/close-config-on-browser-focus": true,
}

// CompletePaths is the exact managed runtime closure for the complete profile. It excludes
// user configuration/state, identity, network configuration, OS/browser binaries,
// the immutable trust root, and user-home templates.
var CompletePaths = []string{
	"usr/local/bin/canteen-agent",
	"usr/local/bin/screen-terminal-control",
	"usr/local/lib/screen-maintenance.py",
	"usr/local/share/screen-kiosk/unconfigured.html",
	"usr/local/bin/screen-kiosk-session",
	"usr/local/bin/screen-settings",
	"usr/local/bin/screen-settings-gtk.py",
	"usr/local/bin/screen-display-mode",
	"usr/local/bin/screen-kiosk-clear-cache",
	"usr/local/bin/screen-validate-url",
	"usr/local/bin/configure-display-url",
	"usr/local/bin/screen-type",
	"usr/local/bin/open-network-settings",
	"usr/local/bin/close-config-on-browser-focus",
	"etc/chromium/policies/managed/screen-kiosk.json",
	"etc/polkit-1/rules.d/49-screen-agent.rules",
	"etc/polkit-1/rules.d/49-screen-network.rules",
	"etc/polkit-1/rules.d/49-screen-time.rules",
	"etc/polkit-1/rules.d/49-screen-update.rules",
	"etc/systemd/system/canteen-agent.service",
	"etc/systemd/system/screen-kiosk.service",
	"etc/systemd/system/screen-maintenance.service",
	"etc/systemd/system/screen-terminal-control.service",
	"etc/systemd/system/screen-update-check.service",
	"etc/systemd/system/screen-update-check.timer",
	"etc/systemd/system/screen-update-recover.service",
	"etc/systemd/system/screen-update.service",
	"usr/local/bin/screen-update",
}

// CorePaths protects the minimal installed execution/recovery contract, not a
// mandatory payload. Other project files may be added, moved or retired.
var CorePaths = []string{
	"usr/local/bin/canteen-agent", "usr/local/bin/screen-terminal-control",
	"usr/local/bin/screen-update", "usr/local/bin/screen-kiosk-session",
	"usr/local/lib/screen-maintenance.py",
	"etc/systemd/system/canteen-agent.service", "etc/systemd/system/screen-terminal-control.service",
	"etc/systemd/system/screen-maintenance.service", "etc/systemd/system/screen-kiosk.service",
	"etc/systemd/system/screen-update.service", "etc/systemd/system/screen-update-recover.service",
	"etc/polkit-1/rules.d/49-screen-update.rules",
}

var CompleteAllowed = func() map[string]bool {
	paths := make(map[string]bool, len(CompletePaths))
	for _, p := range CompletePaths {
		paths[p] = true
	}
	return paths
}()

// Allowed is the union for callers that need to recognize either package profile.
var Allowed = CompleteAllowed

// ValidateManifestFiles checks path policy and, for the complete profile, requires the full
// signed managed runtime closure. It also rejects unknown profiles.
func validateLegacyManifestFiles(m Manifest) error {
	allowed := LegacyAllowed
	if m.Profile == ProfileComplete {
		allowed = CompleteAllowed
	} else if m.Profile != "" {
		return fmt.Errorf("unsupported update profile: %s", m.Profile)
	}
	seen := make(map[string]bool, len(m.Files))
	for _, f := range m.Files {
		if !allowed[f.Path] || path.Clean(f.Path) != f.Path || seen[f.Path] || (f.Mode != 0644 && f.Mode != 0755) {
			return fmt.Errorf("forbidden or duplicate path/mode: %s", f.Path)
		}
		if b, e := hex.DecodeString(f.SHA256); e != nil || len(b) != 32 {
			return fmt.Errorf("invalid digest")
		}
		seen[f.Path] = true
	}
	if m.Profile == ProfileComplete {
		if len(m.Files) == 0 || len(m.Files) > 100 {
			return fmt.Errorf("invalid file count")
		}
		if c, err := Compare(m.MinVersion, "1.1.4"); err != nil || c < 0 {
			return fmt.Errorf("complete profile requires minimum version 1.1.4 or newer")
		}
		for _, p := range CompletePaths {
			if !seen[p] {
				return fmt.Errorf("complete profile missing required path: %s", p)
			}
		}
		for _, f := range m.Files {
			want := int64(0644)
			if strings.HasPrefix(f.Path, "usr/local/bin/") || f.Path == "usr/local/lib/screen-maintenance.py" {
				want = 0755
			}
			if f.Mode != want {
				return fmt.Errorf("complete profile mode mismatch for %s", f.Path)
			}
		}
	}
	return nil
}

func Compare(a, b string) (int, error) {
	parse := func(s string) ([3]int, error) {
		var v [3]int
		p := strings.Split(s, ".")
		if len(p) != 3 {
			return v, fmt.Errorf("version must be major.minor.patch")
		}
		for i, n := range p {
			x, e := strconv.Atoi(n)
			if e != nil || x < 0 || strconv.Itoa(x) != n {
				return v, fmt.Errorf("invalid version")
			}
			v[i] = x
		}
		return v, nil
	}
	x, e := parse(a)
	if e != nil {
		return 0, e
	}
	y, e := parse(b)
	if e != nil {
		return 0, e
	}
	for i := range x {
		if x[i] < y[i] {
			return -1, nil
		}
		if x[i] > y[i] {
			return 1, nil
		}
	}
	return 0, nil
}
func Verify(raw []byte, sig string, key []byte, current, arch string) (Manifest, error) {
	var m Manifest
	s, e := base64.StdEncoding.DecodeString(sig)
	if e != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, raw, s) {
		return m, fmt.Errorf("invalid release signature")
	}
	if e = json.Unmarshal(raw, &m); e != nil {
		return m, e
	}
	if m.Arch != arch {
		return m, fmt.Errorf("architecture mismatch")
	}
	c, e := Compare(m.Version, current)
	if e != nil || c <= 0 {
		return m, fmt.Errorf("release must be newer than installed version")
	}
	if m.MinVersion != "" {
		c, e = Compare(current, m.MinVersion)
		if e != nil || c < 0 {
			return m, fmt.Errorf("minimum version not met")
		}
	}
	if len(m.Target) == 0 && (len(m.Files) == 0 || len(m.Files) > 100) {
		return m, fmt.Errorf("invalid file count")
	}
	if e := ValidateManifestFiles(m); e != nil {
		return m, e
	}
	if m.KeyRotation != nil && m.KeyRotation.RetirePrevious && m.KeyRotation.PublicKey != base64.StdEncoding.EncodeToString(key) {
		return m, fmt.Errorf("retiring a signing key requires a signature from the new key")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		seen[f.Path] = true
	}
	return m, nil
}
func Extract(r io.Reader, dest string, m Manifest, raw []byte, sig string) error {
	gz, e := gzip.NewReader(r)
	if e != nil {
		return e
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	want := map[string]File{}
	for _, f := range m.Files {
		want["payload/"+f.Path] = f
	}
	seen := map[string]bool{}
	var total int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if h.Typeflag != tar.TypeReg || seen[h.Name] || h.Size < 0 || h.Size > 128<<20 {
			return fmt.Errorf("unsafe tar member")
		}
		seen[h.Name] = true
		total += h.Size
		if total > 256<<20 {
			return fmt.Errorf("package too large")
		}
		b, e := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if e != nil || int64(len(b)) != h.Size {
			return fmt.Errorf("truncated tar")
		}
		if h.Name == "manifest.json" {
			if string(b) != string(raw) {
				return fmt.Errorf("manifest differs")
			}
			continue
		}
		if h.Name == "signature.ed25519" {
			if strings.TrimSpace(string(b)) != sig {
				return fmt.Errorf("signature differs")
			}
			continue
		}
		f, ok := want[h.Name]
		if !ok {
			return fmt.Errorf("unexpected member %s", h.Name)
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			return fmt.Errorf("digest mismatch")
		}
		p := dest + "/" + f.Path
		if e = os.MkdirAll(path.Dir(p), 0700); e != nil {
			return e
		}
		if e = os.WriteFile(p, b, os.FileMode(f.Mode)); e != nil {
			return e
		}
	}
	if !seen["manifest.json"] || !seen["signature.ed25519"] {
		return fmt.Errorf("missing signed metadata")
	}
	for n := range want {
		if !seen[n] {
			return fmt.Errorf("missing payload")
		}
	}
	return nil
}
