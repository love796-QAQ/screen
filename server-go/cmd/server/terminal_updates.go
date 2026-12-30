package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const updatePackageLimit int64 = 256 << 20

var updateStoreMu sync.Mutex
var updateIDPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var updateVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type updateFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   int64  `json:"mode"`
}
type updateManifest struct {
	Profile          string                  `json:"profile,omitempty"`
	Version          string                  `json:"version"`
	Arch             string                  `json:"arch"`
	MinVersion       string                  `json:"minVersion"`
	Notes            string                  `json:"notes"`
	RequiresReboot   bool                    `json:"requiresReboot"`
	Files            []updateFile            `json:"files"`
	Target           []updateFile            `json:"target,omitempty"`
	Bases            []updateBase            `json:"bases,omitempty"`
	Remove           []string                `json:"remove,omitempty"`
	ConfigMigrations []updateConfigMigration `json:"configMigrations,omitempty"`
	KeyRotation      *updateKeyRotation      `json:"keyRotation,omitempty"`
}
type updateBase struct {
	Version string       `json:"version"`
	Files   []updateFile `json:"files"`
}
type updateConfigMigration struct {
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`
}
type updateKeyRotation struct {
	PublicKey      string `json:"publicKey"`
	RetirePrevious bool   `json:"retirePrevious,omitempty"`
}
type updateRelease struct {
	UploadedAt        string         `json:"uploadedAt"`
	PublishedAt       string         `json:"publishedAt,omitempty"`
	WithdrawnAt       string         `json:"withdrawnAt,omitempty"`
	Published         bool           `json:"published"`
	SignatureVerified bool           `json:"signatureVerified"`
	ID                string         `json:"id"`
	ManifestJSON      string         `json:"manifestJSON"`
	Signature         string         `json:"signature"`
	PackageURL        string         `json:"packageUrl"`
	PackageSHA256     string         `json:"packageSha256"`
	PackageSize       int64          `json:"packageSize"`
	Manifest          updateManifest `json:"manifest"`
}

func updateStore() string {
	if p := os.Getenv("TERMINAL_UPDATE_STORAGE_DIR"); p != "" {
		return p
	}
	return "/data/terminal-updates"
}
func updatePublicKey() (ed25519.PublicKey, error) {
	keys, err := updatePublicKeys()
	if err != nil {
		return nil, err
	}
	return keys[0], nil
}
func updatePublicKeys() ([]ed25519.PublicKey, error) {
	if values, configured := os.LookupEnv("TERMINAL_UPDATE_PUBLIC_KEYS"); configured {
		parts := strings.FieldsFunc(values, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n' })
		if len(parts) == 0 || len(parts) > 2 {
			return nil, errors.New("TERMINAL_UPDATE_PUBLIC_KEYS must contain one or two base64 Ed25519 public keys")
		}
		keys := make([]ed25519.PublicKey, 0, len(parts))
		seen := map[string]bool{}
		for _, part := range parts {
			b, e := base64.StdEncoding.DecodeString(part)
			if e != nil || len(b) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(b) != part {
				return nil, errors.New("TERMINAL_UPDATE_PUBLIC_KEYS contains an invalid key")
			}
			if seen[string(b)] {
				return nil, errors.New("TERMINAL_UPDATE_PUBLIC_KEYS contains duplicate keys")
			}
			seen[string(b)] = true
			keys = append(keys, ed25519.PublicKey(b))
		}
		return keys, nil
	}
	encoded := strings.TrimSpace(os.Getenv("TERMINAL_UPDATE_PUBLIC_KEY"))
	if encoded == "" {
		encoded = "QttereC7zKSgb78/9wC4iltPOzWmUVXHLo5+Ii/9I3w="
	}
	b, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("TERMINAL_UPDATE_PUBLIC_KEY must contain base64 Ed25519 public key")
	}
	return []ed25519.PublicKey{ed25519.PublicKey(b)}, nil
}
func inspectUpdate(filename string) (updateRelease, error) {
	var result updateRelease
	f, err := os.Open(filename)
	if err != nil {
		return result, err
	}
	defer f.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, f)
	if err != nil {
		return result, err
	}
	f.Seek(0, 0)
	gz, err := gzip.NewReader(f)
	if err != nil {
		return result, err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, updatePackageLimit+1))
	seen := map[string]bool{}
	payload := map[string]string{}
	modes := map[string]int64{}
	var raw, sig []byte
	var expanded int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return result, e
		}
		if h.Typeflag != tar.TypeReg || h.Name != path.Clean(h.Name) || strings.HasPrefix(h.Name, "/") || strings.Contains(h.Name, "\\") || strings.HasPrefix(h.Name, "../") || seen[h.Name] {
			return result, errors.New("unsafe or duplicate archive entry")
		}
		seen[h.Name] = true
		expanded += h.Size
		if h.Size < 0 || h.Size > 128<<20 || expanded > updatePackageLimit {
			return result, errors.New("expanded package too large")
		}
		switch h.Name {
		case "manifest.json":
			if h.Size > 1<<20 {
				return result, errors.New("manifest too large")
			}
			raw, e = io.ReadAll(tr)
		case "signature.ed25519":
			if h.Size > 1024 {
				return result, errors.New("signature too large")
			}
			sig, e = io.ReadAll(tr)
		default:
			if !strings.HasPrefix(h.Name, "payload/") {
				return result, errors.New("unexpected package entry")
			}
			d := sha256.New()
			_, e = io.Copy(d, tr)
			payload[strings.TrimPrefix(h.Name, "payload/")] = hex.EncodeToString(d.Sum(nil))
			modes[strings.TrimPrefix(h.Name, "payload/")] = h.Mode
		}
		if e != nil {
			return result, e
		}
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil {
		return result, errors.New("invalid package signature")
	}
	if err = json.Unmarshal(raw, &result.Manifest); err != nil {
		return result, err
	}
	m := result.Manifest
	if m.Profile == "agent" {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&m); err != nil {
			return result, errors.New("invalid agent manifest fields")
		}
	}
	trustedKeys, err := updatePublicKeys()
	if err != nil {
		return result, err
	}
	var signingKey ed25519.PublicKey
	for _, key := range trustedKeys {
		if ed25519.Verify(key, raw, signature) {
			signingKey = key
			break
		}
	}
	if len(signingKey) == 0 {
		return result, errors.New("invalid package signature")
	}
	if !updateVersionPattern.MatchString(m.Version) || (m.MinVersion != "" && !updateVersionPattern.MatchString(m.MinVersion)) || (m.Arch != "amd64" && m.Arch != "arm64") || len(m.Files) > 1000 {
		return result, errors.New("invalid manifest version, architecture or files")
	}
	if m.MinVersion != "" && updateIsNewer(m.MinVersion, m.Version) {
		return result, errors.New("minimum installed version exceeds release version")
	}
	newFormat := len(m.Target) > 0 || len(m.Bases) > 0 || len(m.Remove) > 0 || len(m.ConfigMigrations) > 0 || m.KeyRotation != nil
	if m.Profile == "agent" {
		// Agent releases replace exactly one executable and cannot carry managed
		// inventory, configuration, removal or trust changes.
		if err = validateAgentUpdateContract(m); err != nil {
			return result, err
		}
	} else if newFormat {
		if m.Profile != "managed" {
			return result, errors.New("new update format requires managed compatibility marker")
		}
		if err = validateUpdateContract(m); err != nil {
			return result, err
		}
		if m.KeyRotation != nil && m.KeyRotation.RetirePrevious {
			// The trust list is ordered: old first, introduced new key second.
			rotated, decodeErr := base64.StdEncoding.DecodeString(m.KeyRotation.PublicKey)
			if len(trustedKeys) != 2 {
				return result, errors.New("key retirement requires an ordered two-key trust set: old key first, introduced new key second")
			}
			if decodeErr != nil || len(rotated) != ed25519.PublicKeySize || !bytes.Equal(rotated, trustedKeys[1]) {
				return result, errors.New("key retirement must select the introduced second trusted key; the first key remains the old key")
			}
			if !bytes.Equal(signingKey, rotated) {
				return result, errors.New("key retirement package must be signed by the introduced second trusted key")
			}
		}
	} else if m.Profile != "" && m.Profile != "complete" {
		return result, errors.New("unsupported update profile")
	}
	allowed := updateLegacyAllowedPaths
	if m.Profile == "complete" {
		allowed = updateAllowedPaths
	}
	entries := map[string]bool{}
	for _, entry := range m.Files {
		pathOK := allowed[entry.Path]
		if m.Profile == "agent" {
			pathOK = entry.Path == "usr/local/bin/canteen-agent"
		} else if newFormat {
			pathOK = updateManagedPath(entry.Path)
		}
		if entries[entry.Path] || entry.Path != path.Clean(entry.Path) || !pathOK || strings.Contains(entry.Path, "\\") || !updateIDPattern.MatchString(entry.SHA256) || (entry.Mode != 420 && entry.Mode != 493) || payload[entry.Path] != entry.SHA256 || modes[entry.Path] != entry.Mode {
			return result, errors.New("invalid payload path, hash or mode")
		}
		entries[entry.Path] = true
	}
	if m.Profile == "complete" && !newFormat {
		if m.MinVersion == "" || updateIsNewer("1.1.4", m.MinVersion) {
			return result, errors.New("complete profile requires minimum version 1.1.4 or newer")
		}
		for _, p := range updateCompletePaths {
			if !entries[p] {
				return result, errors.New("complete profile missing required payload path: " + p)
			}
		}
		for _, entry := range m.Files {
			want := int64(420)
			if strings.HasPrefix(entry.Path, "usr/local/bin/") || entry.Path == "usr/local/lib/screen-maintenance.py" {
				want = 493
			}
			if entry.Mode != want {
				return result, errors.New("complete profile has invalid installed mode: " + entry.Path)
			}
		}
	}
	if newFormat {
		for _, f := range m.Files {
			if (strings.HasPrefix(f.Path, "etc/") || updateConfigPath(f.Path)) && f.Mode != 420 {
				return result, errors.New("invalid installed configuration mode: " + f.Path)
			}
			if strings.HasPrefix(f.Path, "usr/local/bin/") && f.Mode != 493 {
				return result, errors.New("invalid installed program mode: " + f.Path)
			}
		}
	}
	if len(entries) != len(payload) {
		return result, errors.New("unlisted payload file")
	}
	result.ID = hex.EncodeToString(digest.Sum(nil))
	result.SignatureVerified = true
	result.PackageSHA256 = result.ID
	result.PackageSize = size
	result.ManifestJSON = base64.StdEncoding.EncodeToString(raw)
	result.Signature = base64.StdEncoding.EncodeToString(signature)
	result.PackageURL = "/api/v1/terminal-updates/packages/" + result.ID + ".tar.gz"
	return result, nil
}

func validateAgentUpdateContract(m updateManifest) error {
	if m.Profile != "agent" || m.RequiresReboot || len(m.Files) != 1 ||
		m.Files[0].Path != "usr/local/bin/canteen-agent" || m.Files[0].Mode != 0755 ||
		!updateIDPattern.MatchString(m.Files[0].SHA256) || len(m.Target) != 0 ||
		len(m.Bases) != 0 || len(m.Remove) != 0 || len(m.ConfigMigrations) != 0 || m.KeyRotation != nil {
		return errors.New("invalid agent update contract")
	}
	if m.MinVersion != "" && !updateIsNewer(m.Version, m.MinVersion) {
		return errors.New("agent release must be newer than minimum version")
	}
	return nil
}

// The agent and complete runtime have independent publication channels.
func updatePublicationName(arch, profile string) string {
	if profile == "agent" {
		return "published-agent-" + arch + ".json"
	}
	return "published-" + arch + ".json"
}
func writeUpdateJSON(filename string, value any) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(filename), ".metadata-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(name, filename)
}
func (a *app) auditUpdate(r *http.Request, action, outcome, result string) {
	if a.db != nil {
		_, _ = a.db.ExecContext(r.Context(), `INSERT INTO audit_logs(user_id,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2,$3,$4,now(),now())`, principal(r).UserID, action, outcome, result)
	}
}
func (a *app) adminTerminalUpdates(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	updateStoreMu.Lock()
	defer updateStoreMu.Unlock()
	root := updateStore()
	if err := os.MkdirAll(root, 0700); err != nil {
		http.Error(w, "update storage unavailable", 503)
		return
	}
	suffix := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/terminal-updates"), "/")
	if r.Method == http.MethodGet && suffix == "" {
		entries, _ := filepath.Glob(filepath.Join(root, "*.json"))
		releases := []updateRelease{}
		for _, p := range entries {
			if strings.HasPrefix(filepath.Base(p), "published-") {
				continue
			}
			var v updateRelease
			b, e := os.ReadFile(p)
			if e == nil && json.Unmarshal(b, &v) == nil {
				if v.UploadedAt == "" {
					if info, err := os.Stat(p); err == nil {
						v.UploadedAt = info.ModTime().UTC().Format(time.RFC3339)
					}
				}
				v.SignatureVerified = true
				var published updateRelease
				if v.Manifest.Arch == "amd64" || v.Manifest.Arch == "arm64" {
					if data, err := os.ReadFile(filepath.Join(root, updatePublicationName(v.Manifest.Arch, v.Manifest.Profile))); err == nil && json.Unmarshal(data, &published) == nil && published.ID == v.ID {
						v.Published = true
						v.PublishedAt = published.PublishedAt
					} else {
						v.Published = false
					}
				} else {
					v.Published = false
				}
				releases = append(releases, v)
			}
		}
		sort.Slice(releases, func(i, j int) bool {
			if releases[i].Manifest.Version == releases[j].Manifest.Version {
				return releases[i].UploadedAt > releases[j].UploadedAt
			}
			return updateIsNewer(releases[i].Manifest.Version, releases[j].Manifest.Version)
		})
		jsonOut(w, releases)
		return
	}
	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && strings.HasSuffix(suffix, "/withdraw")) {
		id := strings.TrimSuffix(suffix, "/withdraw")
		if !updateIDPattern.MatchString(id) {
			http.Error(w, "invalid package ID", 400)
			return
		}
		var release updateRelease
		data, err := os.ReadFile(filepath.Join(root, id+".json"))
		if err != nil || json.Unmarshal(data, &release) != nil || release.ID != id {
			http.NotFound(w, r)
			return
		}
		if release.Manifest.Arch != "amd64" && release.Manifest.Arch != "arm64" {
			http.Error(w, "invalid publication architecture", 503)
			return
		}
		pointer := filepath.Join(root, updatePublicationName(release.Manifest.Arch, release.Manifest.Profile))
		var published updateRelease
		data, err = os.ReadFile(pointer)
		if err == nil && json.Unmarshal(data, &published) != nil {
			http.Error(w, "invalid publication state", 503)
			return
		}
		isPublished := err == nil && published.ID == id
		if err != nil && !os.IsNotExist(err) {
			http.Error(w, "cannot read publication state", 503)
			return
		}
		if r.Method == http.MethodDelete {
			if isPublished {
				http.Error(w, "请先撤回已发布版本，再删除升级包", 409)
				return
			}
			if err = os.Remove(filepath.Join(root, id+".tar.gz")); err != nil && !os.IsNotExist(err) {
				http.Error(w, "delete package failed", 500)
				return
			}
			if err = os.Remove(filepath.Join(root, id+".json")); err != nil {
				http.Error(w, "delete metadata failed", 500)
				return
			}
			a.auditUpdate(r, "terminal_update_delete", "success", id)
			jsonOut(w, map[string]bool{"deleted": true})
			return
		}
		if !isPublished {
			http.Error(w, "此版本当前未发布", 409)
			return
		}
		if err = os.Remove(pointer); err != nil {
			http.Error(w, "withdraw failed", 500)
			return
		}
		release.Published = false
		release.WithdrawnAt = time.Now().UTC().Format(time.RFC3339)
		if err = writeUpdateJSON(filepath.Join(root, id+".json"), release); err != nil {
			http.Error(w, "publication withdrawn but metadata update failed", 500)
			return
		}
		a.auditUpdate(r, "terminal_update_withdraw", "success", id)
		jsonOut(w, release)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if suffix != "" {
		id := strings.TrimSuffix(suffix, "/publish")
		if suffix != id+"/publish" || !updateIDPattern.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		release, e := inspectUpdate(filepath.Join(root, id+".tar.gz"))
		if e != nil {
			a.auditUpdate(r, "terminal_update_publish", "failed", e.Error())
			http.Error(w, e.Error(), 400)
			return
		}
		var old updateRelease
		if data, err := os.ReadFile(filepath.Join(root, id+".json")); err == nil && json.Unmarshal(data, &old) == nil {
			release.UploadedAt = old.UploadedAt
		}
		release.Published = true
		release.PublishedAt = time.Now().UTC().Format(time.RFC3339)
		if e = writeUpdateJSON(filepath.Join(root, updatePublicationName(release.Manifest.Arch, release.Manifest.Profile)), release); e != nil {
			http.Error(w, "publish failed", 500)
			return
		}
		if e = writeUpdateJSON(filepath.Join(root, id+".json"), release); e != nil {
			http.Error(w, "publication saved but metadata update failed", 500)
			return
		}
		a.auditUpdate(r, "terminal_update_publish", "success", id)
		jsonOut(w, release)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, updatePackageLimit)
	f, e := os.CreateTemp(root, ".upload-")
	if e != nil {
		http.Error(w, "storage unavailable", 503)
		return
	}
	name := f.Name()
	defer os.Remove(name)
	_, e = io.Copy(f, r.Body)
	if e == nil {
		e = f.Sync()
	}
	f.Close()
	if e != nil {
		http.Error(w, "upload too large or incomplete", 413)
		return
	}
	release, e := inspectUpdate(name)
	if e != nil {
		a.auditUpdate(r, "terminal_update_upload", "failed", e.Error())
		http.Error(w, e.Error(), 400)
		return
	}
	release.UploadedAt = time.Now().UTC().Format(time.RFC3339)
	var prior updateRelease
	if data, err := os.ReadFile(filepath.Join(root, release.ID+".json")); err == nil && json.Unmarshal(data, &prior) == nil {
		release.UploadedAt = prior.UploadedAt
		release.PublishedAt = prior.PublishedAt
		release.WithdrawnAt = prior.WithdrawnAt
	}
	target := filepath.Join(root, release.ID+".tar.gz")
	if _, e = os.Stat(target); os.IsNotExist(e) {
		e = os.Rename(name, target)
	}
	if e == nil {
		e = writeUpdateJSON(filepath.Join(root, release.ID+".json"), release)
	}
	if e != nil {
		http.Error(w, "storage failed", 500)
		return
	}
	a.auditUpdate(r, "terminal_update_upload", "success", release.ID)
	jsonOut(w, release)
}
func (a *app) publicTerminalUpdates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", 405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/api/v1/terminal-updates/packages/") {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/terminal-updates/packages/"), ".tar.gz")
		if !updateIDPattern.MatchString(id) || r.URL.Path != "/api/v1/terminal-updates/packages/"+id+".tar.gz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		http.ServeFile(w, r, filepath.Join(updateStore(), id+".tar.gz"))
		return
	}
	arch := r.URL.Query().Get("arch")
	if arch != "amd64" && arch != "arm64" {
		http.Error(w, "unsupported architecture", 400)
		return
	}
	profile := r.URL.Query().Get("profile")
	if profile != "" && profile != "agent" {
		http.Error(w, "unsupported update profile", 400)
		return
	}
	var release updateRelease
	b, e := os.ReadFile(filepath.Join(updateStore(), updatePublicationName(arch, profile)))
	if e != nil || json.Unmarshal(b, &release) != nil {
		jsonOut(w, map[string]bool{"available": false})
		return
	}
	if (profile == "agent") != (release.Manifest.Profile == "agent") {
		jsonOut(w, map[string]bool{"available": false})
		return
	}
	if r.URL.Path == "/api/v1/terminal-updates/latest" {
		if r.URL.Query().Get("arch") != release.Manifest.Arch || !release.Manifest.supportsSource(r.URL.Query().Get("version")) {
			jsonOut(w, map[string]bool{"available": false})
			return
		}
		jsonOut(w, release)
		return
	}
	if r.URL.Path != release.PackageURL {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeFile(w, r, filepath.Join(updateStore(), release.ID+".tar.gz"))
}

var updateLegacyAllowedPaths = map[string]bool{
	"usr/local/bin/canteen-agent":                 true,
	"usr/local/bin/screen-terminal-control":       true,
	"usr/local/bin/screen-kiosk-session":          true,
	"usr/local/bin/screen-settings":               true,
	"usr/local/bin/screen-settings-gtk.py":        true,
	"usr/local/bin/screen-display-mode":           true,
	"usr/local/bin/screen-kiosk-clear-cache":      true,
	"usr/local/bin/screen-validate-url":           true,
	"usr/local/bin/configure-display-url":         true,
	"usr/local/bin/screen-type":                   true,
	"usr/local/bin/open-network-settings":         true,
	"usr/local/bin/close-config-on-browser-focus": true,
	"usr/local/lib/screen-maintenance.py":         true, "usr/local/share/screen-kiosk/unconfigured.html": true,
}

var updateCompletePaths = []string{
	"usr/local/bin/canteen-agent", "usr/local/bin/screen-terminal-control",
	"usr/local/lib/screen-maintenance.py", "usr/local/share/screen-kiosk/unconfigured.html",
	"usr/local/bin/screen-kiosk-session", "usr/local/bin/screen-settings",
	"usr/local/bin/screen-settings-gtk.py", "usr/local/bin/screen-display-mode",
	"usr/local/bin/screen-kiosk-clear-cache", "usr/local/bin/screen-validate-url",
	"usr/local/bin/configure-display-url", "usr/local/bin/screen-type",
	"usr/local/bin/open-network-settings", "usr/local/bin/close-config-on-browser-focus",
	"usr/local/bin/screen-update",
	"etc/systemd/system/canteen-agent.service", "etc/systemd/system/screen-terminal-control.service",
	"etc/systemd/system/screen-maintenance.service", "etc/systemd/system/screen-kiosk.service",
	"etc/systemd/system/screen-update.service", "etc/systemd/system/screen-update-recover.service",
	"etc/systemd/system/screen-update-check.service", "etc/systemd/system/screen-update-check.timer",
	"etc/polkit-1/rules.d/49-screen-agent.rules", "etc/polkit-1/rules.d/49-screen-network.rules",
	"etc/polkit-1/rules.d/49-screen-time.rules", "etc/polkit-1/rules.d/49-screen-update.rules",
	"etc/chromium/policies/managed/screen-kiosk.json",
}

var updateAllowedPaths = func() map[string]bool {
	paths := make(map[string]bool, len(updateCompletePaths))
	for _, p := range updateCompletePaths {
		paths[p] = true
	}
	return paths
}()

var updateCorePaths = []string{
	"usr/local/bin/canteen-agent", "usr/local/bin/screen-terminal-control",
	"usr/local/bin/screen-update", "usr/local/bin/screen-kiosk-session",
	"usr/local/lib/screen-maintenance.py",
	"etc/systemd/system/canteen-agent.service", "etc/systemd/system/screen-terminal-control.service",
	"etc/systemd/system/screen-maintenance.service", "etc/systemd/system/screen-kiosk.service",
	"etc/systemd/system/screen-update.service", "etc/systemd/system/screen-update-recover.service",
	"etc/polkit-1/rules.d/49-screen-update.rules",
}

// Project-owned namespace. The updater never accepts arbitrary absolute paths or
// operating-system configuration outside these narrowly scoped trees.
func updateManagedPath(p string) bool {
	if p == "" || len(p) > 240 || p != path.Clean(p) || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	if updateSpecialConfigPath(p) {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return false
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
				return false
			}
		}
	}
	if updateLegacyAllowedPaths[p] {
		return true
	}
	if strings.HasPrefix(p, "usr/local/bin/screen-") && len(strings.TrimPrefix(p, "usr/local/bin/")) > len("screen-") && !strings.Contains(strings.TrimPrefix(p, "usr/local/bin/"), "/") {
		return true
	}
	if strings.HasPrefix(p, "usr/local/lib/screen-") && len(strings.TrimPrefix(p, "usr/local/lib/")) > len("screen-") && !strings.Contains(strings.TrimPrefix(p, "usr/local/lib/"), "/") {
		return true
	}
	if strings.HasPrefix(p, "usr/local/lib/screen-kiosk/") {
		return true
	}
	if strings.HasPrefix(p, "usr/local/share/screen-kiosk/") && p != "usr/local/share/screen-kiosk/version" {
		return true
	}
	if strings.HasPrefix(p, "etc/screen-kiosk/config.d/") {
		return true
	}
	if strings.HasPrefix(p, "etc/systemd/system/screen-") && !strings.Contains(strings.TrimPrefix(p, "etc/systemd/system/"), "/") && (strings.HasSuffix(p, ".service") || strings.HasSuffix(p, ".timer")) {
		return true
	}
	if p == "etc/systemd/system/canteen-agent.service" {
		return true
	}
	if strings.HasPrefix(p, "etc/polkit-1/rules.d/49-screen-") && !strings.Contains(strings.TrimPrefix(p, "etc/polkit-1/rules.d/"), "/") && strings.HasSuffix(p, ".rules") {
		return true
	}
	if strings.HasPrefix(p, "etc/chromium/policies/managed/screen-kiosk") && !strings.Contains(strings.TrimPrefix(p, "etc/chromium/policies/managed/"), "/") && strings.HasSuffix(p, ".json") {
		return true
	}
	return false
}

func updateConfigPath(p string) bool {
	switch p {
	case "etc/canteen-agent/config.json", "etc/screen-kiosk.conf", "etc/X11/xorg.conf.d/10-kiosk.conf", "etc/xdg/openbox/rc.xml", "home/screen/.config/openbox/rc.xml", "home/screen/.config/gtk-3.0/gtk.css":
		return true
	}
	return strings.HasPrefix(p, "etc/screen-kiosk/config.d/")
}
func updateSpecialConfigPath(p string) bool {
	switch p {
	case "etc/canteen-agent/config.json", "etc/screen-kiosk.conf", "etc/X11/xorg.conf.d/10-kiosk.conf", "etc/xdg/openbox/rc.xml", "home/screen/.config/openbox/rc.xml", "home/screen/.config/gtk-3.0/gtk.css", "etc/skel/.config/openbox/rc.xml", "etc/skel/.config/gtk-3.0/gtk.css":
		return true
	}
	return false
}

func validateUpdateContract(m updateManifest) error {
	if !updateIsNewer(m.Version, m.MinVersion) {
		return errors.New("target version must be newer than minimum supported version")
	}
	if len(m.Target) > 1000 || len(m.Bases) > 32 || len(m.Files) > 1000 || m.MinVersion == "" {
		return errors.New("invalid target or baseline inventory")
	}
	if c, err := updateCompare(m.MinVersion, "1.1.4"); err != nil || c < 0 {
		return errors.New("minimum migrated version is 1.1.4")
	}
	total := len(m.Target) + len(m.Files) + len(m.Remove)
	for _, b := range m.Bases {
		if len(b.Files) > 1000 {
			return errors.New("baseline inventory too large")
		}
		total += len(b.Files)
	}
	if total > 4096 {
		return errors.New("managed inventory too large")
	}
	validate := func(files []updateFile, required bool) (map[string]updateFile, error) {
		out := map[string]updateFile{}
		for _, f := range files {
			if !updateManagedPath(f.Path) || out[f.Path].Path != "" || !updateIDPattern.MatchString(f.SHA256) || (f.Mode != 420 && f.Mode != 493) {
				return nil, errors.New("invalid managed inventory entry")
			}
			if strings.HasPrefix(f.Path, "etc/") && f.Mode != 420 || strings.HasPrefix(f.Path, "usr/local/bin/") && f.Mode != 493 {
				return nil, errors.New("invalid managed inventory mode")
			}
			if updateConfigPath(f.Path) && f.Mode != 420 {
				return nil, errors.New("configuration paths must use mode 0644")
			}
			out[f.Path] = f
		}
		if required {
			for _, p := range updateCorePaths {
				if _, ok := out[p]; !ok {
					return nil, errors.New("runtime inventory missing core path: " + p)
				}
			}
		}
		return out, nil
	}
	target, err := validate(m.Target, true)
	if err != nil {
		return err
	}
	if len(m.ConfigMigrations) > 64 {
		return errors.New("too many configuration migrations")
	}
	if m.KeyRotation != nil {
		key, err := base64.StdEncoding.DecodeString(m.KeyRotation.PublicKey)
		if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != m.KeyRotation.PublicKey {
			return errors.New("invalid key rotation public key")
		}
	}
	listedPayload := map[string]bool{}
	for _, f := range m.Files {
		listedPayload[f.Path] = true
	}
	for _, migration := range m.ConfigMigrations {
		if !updateConfigPath(migration.Path) || !strings.HasSuffix(migration.Path, ".json") || !listedPayload[migration.Path] {
			return errors.New("configuration migration requires a changed managed JSON config file")
		}
		from, okFrom := updatePointerSegments(migration.From)
		to, okTo := updatePointerSegments(migration.To)
		if !okFrom || !okTo || updatePointerOverlap(from, to) {
			return errors.New("invalid configuration migration pointers")
		}
		if migration.Path == "etc/canteen-agent/config.json" {
			for _, protected := range [][]string{{"gateway", "id"}, {"gateway", "identity_file"}} {
				if updatePointerOverlap(from, protected) || updatePointerOverlap(to, protected) {
					return errors.New("configuration migration may not touch gateway identity fields")
				}
			}
		}
	}
	if len(m.Bases) == 0 {
		if len(m.Remove) != 0 || len(m.Files) != len(target) {
			return errors.New("full snapshot payload must equal target inventory")
		}
		for _, f := range m.Files {
			if target[f.Path] != f {
				return errors.New("full snapshot payload differs from target inventory")
			}
		}
		return nil
	}
	baseMaps := []map[string]updateFile{}
	versions := map[string]bool{}
	oldest := m.Bases[0].Version
	for _, base := range m.Bases {
		if !updateVersionPattern.MatchString(base.Version) || versions[base.Version] {
			return errors.New("invalid or duplicate baseline version")
		}
		if !updateIsNewer(m.Version, base.Version) {
			return errors.New("baseline version must precede target version")
		}
		versions[base.Version] = true
		if updateIsNewer(oldest, base.Version) {
			oldest = base.Version
		}
		bm, err := validate(base.Files, true)
		if err != nil {
			return err
		}
		baseMaps = append(baseMaps, bm)
	}
	if m.MinVersion != oldest {
		return errors.New("minimum version must equal oldest baseline")
	}
	wantPayload, wantRemove := map[string]updateFile{}, map[string]bool{}
	for _, bm := range baseMaps {
		for p, f := range target {
			old, ok := bm[p]
			if !ok || old.SHA256 != f.SHA256 || old.Mode != f.Mode {
				wantPayload[p] = f
			}
		}
		for p := range bm {
			if _, ok := target[p]; !ok {
				wantRemove[p] = true
			}
		}
	}
	if len(wantPayload) != len(m.Files) || len(wantRemove) != len(m.Remove) {
		return errors.New("payload or removal set does not cover baselines")
	}
	for _, f := range m.Files {
		if wantPayload[f.Path] != f {
			return errors.New("payload does not match target inventory")
		}
		delete(wantPayload, f.Path)
	}
	for _, p := range m.Remove {
		if !wantRemove[p] {
			return errors.New("invalid removal path")
		}
		delete(wantRemove, p)
	}
	return nil
}

func updatePointerSegments(pointer string) ([]string, bool) {
	if len(pointer) == 0 || len(pointer) > 512 || pointer[0] != '/' {
		return nil, false
	}
	parts := strings.Split(pointer[1:], "/")
	if len(parts) > 16 {
		return nil, false
	}
	out := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			return nil, false
		}
		var decoded strings.Builder
		for j := 0; j < len(part); j++ {
			if part[j] != '~' {
				decoded.WriteByte(part[j])
				continue
			}
			if j+1 >= len(part) || (part[j+1] != '0' && part[j+1] != '1') {
				return nil, false
			}
			j++
			if part[j] == '0' {
				decoded.WriteByte('~')
			} else {
				decoded.WriteByte('/')
			}
		}
		out[i] = decoded.String()
		if out[i] == "" {
			return nil, false
		}
	}
	return out, true
}
func updatePointerOverlap(a, b []string) bool {
	min := len(a)
	if len(b) < min {
		min = len(b)
	}
	for i := 0; i < min; i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m updateManifest) supportsSource(current string) bool {
	if !updateIsNewer(m.Version, current) || updateIsNewer(m.MinVersion, current) {
		return false
	}
	for _, base := range m.Bases {
		if base.Version == current {
			return true
		}
	}
	return len(m.Bases) == 0
}

func updateCompare(a, b string) (int, error) {
	if !updateVersionPattern.MatchString(a) || !updateVersionPattern.MatchString(b) {
		return 0, errors.New("invalid semantic version")
	}
	if updateIsNewer(a, b) {
		return 1, nil
	}
	if updateIsNewer(b, a) {
		return -1, nil
	}
	return 0, nil
}

// Compare strict semver components without machine-integer overflow.
func updateIsNewer(release, current string) bool {
	if !updateVersionPattern.MatchString(release) || !updateVersionPattern.MatchString(current) {
		return false
	}
	a, b := strings.Split(release, "."), strings.Split(current, ".")
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return len(a[i]) > len(b[i])
		}
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
