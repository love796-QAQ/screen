package updates

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
)

// Templates are release-owned. Active configuration may be edited on a device.
// Never infer permission to overwrite a whole home or /etc directory.
var projectConfigPaths = map[string]bool{
	"etc/canteen-agent/config.json":       true,
	"etc/screen-kiosk.conf":               true,
	"etc/X11/xorg.conf.d/10-kiosk.conf":   true,
	"etc/xdg/openbox/rc.xml":              true,
	"home/screen/.config/openbox/rc.xml":  true,
	"home/screen/.config/gtk-3.0/gtk.css": true,
}
var projectTemplatePaths = map[string]bool{
	"etc/skel/.config/openbox/rc.xml":  true,
	"etc/skel/.config/gtk-3.0/gtk.css": true,
}

func ConfigPath(p string) bool {
	return projectConfigPaths[p] || strings.HasPrefix(p, "etc/screen-kiosk/config.d/") && ManagedPath(p)
}

type ConfigMigration struct {
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`
}

func pointerParts(p string) ([]string, error) {
	if len(p) > 512 || !strings.HasPrefix(p, "/") {
		return nil, fmt.Errorf("invalid configuration JSON pointer")
	}
	parts := strings.Split(p[1:], "/")
	if len(parts) > 16 {
		return nil, fmt.Errorf("configuration JSON pointer too deep")
	}
	for i, part := range parts {
		if part == "" {
			return nil, fmt.Errorf("empty configuration JSON pointer segment")
		}
		for j := 0; j < len(part); j++ {
			if part[j] == '~' {
				if j+1 == len(part) || part[j+1] != '0' && part[j+1] != '1' {
					return nil, fmt.Errorf("invalid JSON pointer escape")
				}
				j++
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

func ValidateConfigMigrations(m Manifest) error {
	if len(m.ConfigMigrations) == 0 {
		return nil
	}
	if len(m.Target) == 0 || m.Profile != ProfileManaged || len(m.ConfigMigrations) > 64 {
		return fmt.Errorf("configuration migrations require a managed package (maximum 64)")
	}
	payload := map[string]bool{}
	for _, f := range m.Files {
		payload[f.Path] = true
	}
	for _, r := range m.ConfigMigrations {
		if !ConfigPath(r.Path) || !strings.HasSuffix(r.Path, ".json") || !payload[r.Path] {
			return fmt.Errorf("migration must name a JSON configuration in the payload")
		}
		from, e := pointerParts(r.From)
		if e != nil {
			return e
		}
		to, e := pointerParts(r.To)
		if e != nil {
			return e
		}
		if pointerPrefix(from, to) || pointerPrefix(to, from) {
			return fmt.Errorf("overlapping configuration migration pointers")
		}
		if r.Path == "etc/canteen-agent/config.json" {
			for _, protected := range [][]string{{"gateway", "id"}, {"gateway", "identity_file"}} {
				if pointerPrefix(from, protected) || pointerPrefix(protected, from) || pointerPrefix(to, protected) || pointerPrefix(protected, to) {
					return fmt.Errorf("device identity configuration cannot be migrated")
				}
			}
		}
	}
	return nil
}
func pointerPrefix(a, b []string) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func jsonObject(b []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out map[string]any
	if e := d.Decode(&out); e != nil || out == nil {
		return nil, fmt.Errorf("configuration must be a JSON object")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("trailing configuration JSON")
	}
	return out, nil
}

// Only defaults that the operator did not change follow the new release.
// A locally deleted field remains deleted; unknown operator fields are retained.
func mergeDefaults(old, current, next map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range current {
		out[k] = v
	}
	for k, previous := range old {
		value, exists := current[k]
		future, retained := next[k]
		if !exists {
			continue
		}
		if reflect.DeepEqual(value, previous) {
			if retained {
				out[k] = future
			} else {
				delete(out, k)
			}
			continue
		}
		beforeMap, a := previous.(map[string]any)
		nowMap, b := value.(map[string]any)
		nextMap, c := future.(map[string]any)
		if a && b && c {
			out[k] = mergeDefaults(beforeMap, nowMap, nextMap)
		}
	}
	for k, v := range next {
		if _, oldHad := old[k]; !oldHad {
			if _, has := current[k]; !has {
				out[k] = v
			}
		}
	}
	return out
}

func renameConfig(doc map[string]any, r ConfigMigration) error {
	from, _ := pointerParts(r.From)
	to, _ := pointerParts(r.To)
	parent := doc
	for _, k := range from[:len(from)-1] {
		v, ok := parent[k]
		if !ok {
			return nil
		}
		child, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("migration source is not an object: %s", r.From)
		}
		parent = child
	}
	v, exists := parent[from[len(from)-1]]
	if !exists {
		return nil
	}
	dest := doc
	for _, k := range to[:len(to)-1] {
		x, ok := dest[k]
		if !ok {
			x = map[string]any{}
			dest[k] = x
		}
		child, ok := x.(map[string]any)
		if !ok {
			return fmt.Errorf("migration destination is not an object: %s", r.To)
		}
		dest = child
	}
	if _, exists := dest[to[len(to)-1]]; exists {
		return fmt.Errorf("configuration migration would overwrite an existing field: %s", r.To)
	}
	dest[to[len(to)-1]] = v
	delete(parent, from[len(from)-1])
	return nil
}

const configCachePrefix = "var/lib/screen-update/config-defaults/"
const configLimit = 1 << 20

type fileChange struct {
	Path     string
	Data     []byte
	Mode     os.FileMode
	UID, GID int
	Remove   bool
}

func dataRecord(p string, data componentData) File {
	h := sha256.Sum256(data.Data)
	return File{Path: p, SHA256: hex.EncodeToString(h[:]), Mode: int64(data.Mode.Perm())}
}

func configOwner(p string) (int, int, error) {
	if !strings.HasPrefix(p, "home/screen/") {
		return 0, 0, nil
	}
	b, e := os.ReadFile(rootPath("etc/passwd"))
	if e != nil {
		return 0, 0, e
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 4 && fields[0] == "screen" {
			uid, e := strconv.Atoi(fields[2])
			if e != nil {
				return 0, 0, e
			}
			gid, e := strconv.Atoi(fields[3])
			return uid, gid, e
		}
	}
	return 0, 0, fmt.Errorf("screen account is missing")
}

func planConfigurations(stage string, m Manifest) ([]fileChange, map[string]componentData, error) {
	var changes []fileChange
	expected := map[string]componentData{}
	base := map[string]File{}
	for _, b := range m.Bases {
		if b.Version == installed() {
			for _, f := range b.Files {
				base[f.Path] = f
			}
		}
	}
	payload := map[string]bool{}
	for _, f := range m.Files {
		payload[f.Path] = true
	}
	for _, f := range m.Target {
		if !ConfigPath(f.Path) {
			continue
		}
		current, e := readComponent(targetRoot, f.Path, configLimit)
		if e != nil {
			return nil, nil, e
		}
		expected[f.Path] = current
		if !payload[f.Path] {
			// An unchanged signed default is still useful as a future three-way
			// merge base. Never seed from an operator-modified configuration.
			cached, e := readComponent(targetRoot, configCachePrefix+f.Path, configLimit)
			if e != nil {
				return nil, nil, e
			}
			if !cached.Exists && current.Exists && dataRecord(f.Path, current).SHA256 == f.SHA256 {
				changes = append(changes, fileChange{Path: configCachePrefix + f.Path, Data: current.Data, Mode: 0600})
			}
			continue
		}
		next, e := readComponent(stage, f.Path, configLimit)
		if e != nil || !next.Exists {
			return nil, nil, fmt.Errorf("missing configuration payload: %s: %v", f.Path, e)
		}
		cached, e := readComponent(targetRoot, configCachePrefix+f.Path, configLimit)
		if e != nil {
			return nil, nil, e
		}
		previous, hasBase := base[f.Path]
		if cached.Exists && hasBase && dataRecord(f.Path, cached).SHA256 != previous.SHA256 {
			cached.Exists = false
		}
		unchanged := current.Exists && hasBase && dataRecord(f.Path, current).SHA256 == previous.SHA256
		if !hasBase && cached.Exists && current.Exists {
			unchanged = bytes.Equal(current.Data, cached.Data)
		}
		data := next.Data
		if strings.HasSuffix(f.Path, ".json") {
			future, e := jsonObject(next.Data)
			if e != nil {
				return nil, nil, fmt.Errorf("%s: %w", f.Path, e)
			}
			if current.Exists {
				now, e := jsonObject(current.Data)
				if e != nil {
					return nil, nil, fmt.Errorf("%s: %w", f.Path, e)
				}
				old := map[string]any{}
				if cached.Exists {
					old, e = jsonObject(cached.Data)
					if e != nil {
						return nil, nil, fmt.Errorf("invalid saved configuration default: %s", f.Path)
					}
				} else if unchanged {
					old, _ = jsonObject(current.Data)
				}
				for _, migration := range m.ConfigMigrations {
					if migration.Path == f.Path {
						if e = renameConfig(now, migration); e != nil {
							return nil, nil, e
						}
						if e = renameConfig(old, migration); e != nil {
							return nil, nil, e
						}
					}
				}
				merged := mergeDefaults(old, now, future)
				// The identity and its backing key path are stable across defaults updates.
				if f.Path == "etc/canteen-agent/config.json" {
					if original, ok := now["gateway"].(map[string]any); ok {
						g, ok := merged["gateway"].(map[string]any)
						if !ok {
							g = map[string]any{}
							merged["gateway"] = g
						}
						for _, k := range []string{"id", "identity_file"} {
							if v, ok := original[k]; ok {
								g[k] = v
							}
						}
					}
				}
				data, _ = json.MarshalIndent(merged, "", "  ")
				data = append(data, '\n')
			}
		} else if current.Exists && !unchanged {
			data = current.Data
		}
		mode, uid, gid := os.FileMode(f.Mode), current.UID, current.GID
		if current.Exists {
			mode = current.Mode.Perm()
		} else {
			uid, gid, e = configOwner(f.Path)
			if e != nil {
				return nil, nil, e
			}
		}
		desired := componentData{Data: data, Mode: mode, UID: uid, GID: gid, Exists: true}
		expected[f.Path] = desired
		if !current.Exists || !bytes.Equal(data, current.Data) {
			changes = append(changes, fileChange{Path: f.Path, Data: data, Mode: mode, UID: uid, GID: gid})
		}
		changes = append(changes, fileChange{Path: configCachePrefix + f.Path, Data: next.Data, Mode: 0600})
	}
	for _, p := range m.Remove {
		if !ConfigPath(p) {
			continue
		}
		current, e := readComponent(targetRoot, p, configLimit)
		if e != nil {
			return nil, nil, e
		}
		cached, e := readComponent(targetRoot, configCachePrefix+p, configLimit)
		if e != nil {
			return nil, nil, e
		}
		old, known := base[p]
		unchanged := known && dataRecord(p, current).SHA256 == old.SHA256 || !known && cached.Exists && bytes.Equal(current.Data, cached.Data)
		if current.Exists && unchanged {
			changes = append(changes, fileChange{Path: p, Remove: true})
			current = componentData{}
		}
		expected[p] = current
		if cached.Exists {
			changes = append(changes, fileChange{Path: configCachePrefix + p, Remove: true})
		}
	}
	return changes, expected, nil
}

func checkConfigurations(expected map[string]componentData) error {
	for p, want := range expected {
		got, e := readComponent(targetRoot, p, configLimit)
		if e != nil {
			return e
		}
		if got.Exists != want.Exists || got.Exists && (!bytes.Equal(got.Data, want.Data) || got.Mode.Perm() != want.Mode.Perm() || got.UID != want.UID || got.GID != want.GID) {
			return fmt.Errorf("installed configuration differs from the preserved/merged result: %s", p)
		}
	}
	return nil
}

func transactionPath(p string) bool {
	return ManagedPath(p) || p == trustKeyPath || p == trustSetPath || strings.HasPrefix(p, configCachePrefix) && ConfigPath(strings.TrimPrefix(p, configCachePrefix))
}
