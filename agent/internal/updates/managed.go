package updates

import (
	"fmt"
	"path"
	"strings"
)

// ManagedPath permits project-owned namespaces, not arbitrary system paths.
// Device state, configuration, trust roots and OS executables remain outside.
const ProfileManaged = "managed"

func ManagedPath(p string) bool {
	if p == "" || len(p) > 240 || path.Clean(p) != p || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return false
	}
	if projectConfigPaths[p] || projectTemplatePaths[p] {
		return true
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") {
			return false
		}
		for _, c := range segment {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
				return false
			}
		}
	}
	if LegacyAllowed[p] {
		return true
	}
	if p == "usr/local/share/screen-kiosk/version" {
		return false
	}
	if strings.HasPrefix(p, "usr/local/share/screen-kiosk/") || strings.HasPrefix(p, "usr/local/lib/screen-kiosk/") {
		return true
	}
	if strings.HasPrefix(p, "etc/screen-kiosk/config.d/") {
		return true
	}
	dir, name := path.Split(p)
	switch dir {
	case "usr/local/bin/", "usr/local/lib/":
		return strings.HasPrefix(name, "screen-") && len(name) > len("screen-")
	case "etc/systemd/system/":
		return p == "etc/systemd/system/canteen-agent.service" || strings.HasPrefix(name, "screen-") && (strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".timer"))
	case "etc/polkit-1/rules.d/":
		return strings.HasPrefix(name, "49-screen-") && strings.HasSuffix(name, ".rules")
	case "etc/chromium/policies/managed/":
		return strings.HasPrefix(name, "screen-kiosk") && strings.HasSuffix(name, ".json")
	}
	return false
}

func ValidateManifestFiles(m Manifest) error {
	if e := ValidateConfigMigrations(m); e != nil {
		return e
	}
	if e := ValidateKeyRotation(m); e != nil {
		return e
	}
	if len(m.Target) == 0 {
		if len(m.Bases) != 0 || len(m.Remove) != 0 {
			return fmt.Errorf("delta metadata requires target inventory")
		}
		return validateLegacyManifestFiles(m)
	}
	if m.Profile != ProfileManaged {
		return fmt.Errorf("unsupported managed package format")
	}
	if c, e := Compare(m.MinVersion, "1.1.4"); e != nil || c < 0 {
		return fmt.Errorf("minimum migrated version is 1.1.4")
	}
	if c, e := Compare(m.Version, m.MinVersion); e != nil || c <= 0 {
		return fmt.Errorf("target version must be newer than the minimum supported version")
	}
	total := len(m.Target) + len(m.Files) + len(m.Remove)
	if len(m.Target) > 1000 || len(m.Files) > 1000 || len(m.Bases) > 32 {
		return fmt.Errorf("managed inventory limit exceeded")
	}
	for _, b := range m.Bases {
		total += len(b.Files)
	}
	if total > 4096 || len(m.Files)+len(m.Remove) == 0 {
		return fmt.Errorf("invalid managed inventory size or empty update")
	}
	target, e := inventory(m.Target)
	if e != nil {
		return e
	}
	for _, p := range CorePaths {
		if _, ok := target[p]; !ok {
			return fmt.Errorf("target missing required component: %s", p)
		}
	}
	payload, e := inventory(m.Files)
	if e != nil {
		return e
	}
	for p, f := range payload {
		if target[p] != f {
			return fmt.Errorf("payload differs from target inventory: %s", p)
		}
	}
	removed := map[string]bool{}
	for _, p := range m.Remove {
		if !ManagedPath(p) || removed[p] {
			return fmt.Errorf("invalid duplicate/removal path: %s", p)
		}
		if _, ok := target[p]; ok {
			return fmt.Errorf("cannot remove target component: %s", p)
		}
		removed[p] = true
	}
	versions := map[string]bool{}
	wantPayload, wantRemove := map[string]bool{}, map[string]bool{}
	lowest := ""
	for _, b := range m.Bases {
		if versions[b.Version] {
			return fmt.Errorf("duplicate baseline version")
		}
		versions[b.Version] = true
		if c, e := Compare(b.Version, m.MinVersion); e != nil || c < 0 {
			return fmt.Errorf("baseline below minimum version")
		}
		if c, e := Compare(m.Version, b.Version); e != nil || c <= 0 {
			return fmt.Errorf("baseline must precede target")
		}
		if lowest == "" {
			lowest = b.Version
		} else if c, _ := Compare(b.Version, lowest); c < 0 {
			lowest = b.Version
		}
		base, e := inventory(b.Files)
		if e != nil {
			return e
		}
		for _, p := range CorePaths {
			if _, ok := base[p]; !ok {
				return fmt.Errorf("baseline missing required component: %s", p)
			}
		}
		for p, f := range target {
			if base[p] != f {
				wantPayload[p] = true
				if _, ok := payload[p]; !ok {
					return fmt.Errorf("delta missing changed component: %s", p)
				}
			}
		}
		for p := range base {
			if _, ok := target[p]; !ok {
				wantRemove[p] = true
				if !removed[p] {
					return fmt.Errorf("delta missing removal: %s", p)
				}
			}
		}
	}
	if len(m.Bases) == 0 {
		if len(m.Remove) != 0 || len(payload) != len(target) {
			return fmt.Errorf("snapshot must contain every target component")
		}
	} else if lowest != m.MinVersion {
		return fmt.Errorf("minimum version must equal oldest supplied baseline")
	} else if len(wantPayload) != len(payload) || len(wantRemove) != len(removed) {
		return fmt.Errorf("payload must match the supported baseline difference union")
	}
	return nil
}

func inventory(files []File) (map[string]File, error) {
	out := map[string]File{}
	for _, f := range files {
		if !ManagedPath(f.Path) || f.Mode != 0644 && f.Mode != 0755 {
			return nil, fmt.Errorf("invalid managed path/mode: %s", f.Path)
		}
		if _, ok := out[f.Path]; ok {
			return nil, fmt.Errorf("duplicate component: %s", f.Path)
		}
		if len(f.SHA256) != 64 {
			return nil, fmt.Errorf("invalid component digest")
		}
		for _, c := range f.SHA256 {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return nil, fmt.Errorf("invalid component digest")
			}
		}
		if (strings.HasPrefix(f.Path, "etc/") || ConfigPath(f.Path)) && f.Mode != 0644 {
			return nil, fmt.Errorf("configuration must be mode 0644")
		}
		if strings.HasPrefix(f.Path, "usr/local/bin/") && f.Mode != 0755 {
			return nil, fmt.Errorf("program must be executable")
		}
		out[f.Path] = f
	}
	return out, nil
}
