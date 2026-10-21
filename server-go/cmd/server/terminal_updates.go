package main

import (
	"archive/tar"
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
	Version        string       `json:"version"`
	Arch           string       `json:"arch"`
	MinVersion     string       `json:"minVersion"`
	Notes          string       `json:"notes"`
	RequiresReboot bool         `json:"requiresReboot"`
	Files          []updateFile `json:"files"`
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
	encoded := strings.TrimSpace(os.Getenv("TERMINAL_UPDATE_PUBLIC_KEY"))
	if encoded == "" {
		encoded = "QttereC7zKSgb78/9wC4iltPOzWmUVXHLo5+Ii/9I3w="
	}
	b, e := base64.StdEncoding.DecodeString(encoded)
	if e != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("TERMINAL_UPDATE_PUBLIC_KEY must contain base64 Ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}
func inspectUpdate(filename string) (updateRelease, error) {
	var result updateRelease
	key, err := updatePublicKey()
	if err != nil {
		return result, err
	}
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
	if err != nil || !ed25519.Verify(key, raw, signature) {
		return result, errors.New("invalid package signature")
	}
	if err = json.Unmarshal(raw, &result.Manifest); err != nil {
		return result, err
	}
	m := result.Manifest
	if !updateVersionPattern.MatchString(m.Version) || (m.MinVersion != "" && !updateVersionPattern.MatchString(m.MinVersion)) || (m.Arch != "amd64" && m.Arch != "arm64") || len(m.Files) == 0 || len(m.Files) > 100 {
		return result, errors.New("invalid manifest version, architecture or files")
	}
	entries := map[string]bool{}
	for _, entry := range m.Files {
		if entries[entry.Path] || entry.Path != path.Clean(entry.Path) || !updateAllowedPaths[entry.Path] || strings.Contains(entry.Path, "\\") || !updateIDPattern.MatchString(entry.SHA256) || (entry.Mode != 420 && entry.Mode != 493) || payload[entry.Path] != entry.SHA256 || modes[entry.Path] != entry.Mode {
			return result, errors.New("invalid payload path, hash or mode")
		}
		entries[entry.Path] = true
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
				if data, err := os.ReadFile(filepath.Join(root, "published-"+v.Manifest.Arch+".json")); err == nil && json.Unmarshal(data, &published) == nil && published.ID == v.ID {
					v.Published = true
					v.PublishedAt = published.PublishedAt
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
		pointer := filepath.Join(root, "published-"+release.Manifest.Arch+".json")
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
		if e = writeUpdateJSON(filepath.Join(root, "published-"+release.Manifest.Arch+".json"), release); e != nil {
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
	var release updateRelease
	b, e := os.ReadFile(filepath.Join(updateStore(), "published-"+r.URL.Query().Get("arch")+".json"))
	if e != nil || json.Unmarshal(b, &release) != nil {
		jsonOut(w, map[string]bool{"available": false})
		return
	}
	if r.URL.Path == "/api/v1/terminal-updates/latest" {
		if r.URL.Query().Get("arch") != release.Manifest.Arch || !updateIsNewer(release.Manifest.Version, r.URL.Query().Get("version")) {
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

var updateAllowedPaths = map[string]bool{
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
