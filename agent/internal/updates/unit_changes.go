package updates

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// unitState records the pre-transaction state of one managed systemd unit.
// Existed describes the unit file, not whether systemd currently has it loaded.
type unitState struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Active  bool   `json:"active"`
	Existed bool   `json:"existed"`
	Removed bool   `json:"removed,omitempty"`
}

var unitOutput = func(args ...string) (string, error) {
	b, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

// These units are involved in applying or recovering the transaction itself.
// The check timer is managed by reloadComponents after daemon-reload.
var transactionUnits = map[string]bool{
	"screen-update.service":         true,
	"screen-update-recover.service": true,
	"screen-update-check.service":   true,
}

func managedUnitName(p string) (string, bool) {
	const prefix = "etc/systemd/system/"
	if !strings.HasPrefix(p, prefix) || !ManagedPath(p) {
		return "", false
	}
	name := strings.TrimPrefix(p, prefix)
	if strings.Contains(name, "/") || !(strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".timer")) {
		return "", false
	}
	if transactionUnits[name] {
		return "", false
	}
	return name, true
}

func changedUnitNames(m Manifest) []string {
	set := map[string]bool{}
	for _, f := range m.Files {
		if name, ok := managedUnitName(f.Path); ok {
			set[name] = true
		}
	}
	for _, p := range m.Remove {
		if name, ok := managedUnitName(p); ok {
			set[name] = true
		}
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func captureUnitStates(m Manifest) ([]unitState, error) {
	names := changedUnitNames(m)
	removed := make(map[string]bool, len(m.Remove))
	for _, p := range m.Remove {
		if name, ok := managedUnitName(p); ok {
			removed[name] = true
		}
	}
	states := make([]unitState, 0, len(names))
	for _, name := range names {
		p := filepath.Join("etc/systemd/system", name)
		info, err := os.Lstat(rootPath(p))
		existed := err == nil
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if existed && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
			return nil, fmt.Errorf("unsafe managed unit file: %s", name)
		}
		state := unitState{Name: name, Existed: existed, Removed: removed[name]}
		if existed {
			var err error
			state.Enabled, err = queryUnitEnabled(name)
			if err != nil {
				return nil, err
			}
			state.Active, err = queryUnitActive(name)
			if err != nil {
				return nil, err
			}
		}
		states = append(states, state)
	}
	return states, nil
}

func queryUnitEnabled(name string) (bool, error) {
	status, err := unitOutput("systemctl", "is-enabled", name)
	switch strings.TrimSpace(status) {
	case "enabled", "enabled-runtime", "linked", "linked-runtime", "alias":
		return true, nil
	case "disabled", "static", "indirect", "generated", "transient", "masked", "not-found", "unknown", "masked-runtime", "":
		if err != nil && status == "" {
			return false, fmt.Errorf("query enabled state for %s: %w", name, err)
		}
		return false, nil
	default:
		if err != nil {
			return false, fmt.Errorf("query enabled state for %s: %w (%s)", name, err, status)
		}
		return false, fmt.Errorf("unknown enabled state for %s: %s", name, status)
	}
}

func queryUnitActive(name string) (bool, error) {
	status, err := unitOutput("systemctl", "is-active", name)
	switch strings.TrimSpace(status) {
	case "active", "reloading", "activating":
		return true, nil
	case "inactive", "failed", "deactivating", "maintenance", "not-found", "unknown", "":
		if err != nil && status == "" {
			return false, fmt.Errorf("query active state for %s: %w", name, err)
		}
		return false, nil
	default:
		if err != nil {
			return false, fmt.Errorf("query active state for %s: %w (%s)", name, err, status)
		}
		return false, fmt.Errorf("unknown active state for %s: %s", name, status)
	}
}

func stopChangedUnits(states []unitState) error {
	for _, state := range states {
		if state.Existed && state.Active {
			if err := command("systemctl", "stop", state.Name); err != nil {
				return fmt.Errorf("stop changed unit %s: %w", state.Name, err)
			}
		}
		if state.Existed && state.Removed && state.Enabled {
			if err := command("systemctl", "disable", state.Name); err != nil {
				return fmt.Errorf("disable removed unit %s: %w", state.Name, err)
			}
		}
	}
	return nil
}

func applyUnitStates(states []unitState) error {
	for _, state := range states {
		if transactionUnits[state.Name] {
			continue
		}
		p := rootPath(filepath.Join("etc/systemd/system", state.Name))
		_, err := os.Lstat(p)
		present := err == nil
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !present {
			continue
		}
		if !state.Existed {
			installable, err := unitHasInstallSection(p)
			if err != nil {
				return err
			}
			if installable {
				if err := command("systemctl", "enable", "--now", state.Name); err != nil {
					return fmt.Errorf("enable new unit %s: %w", state.Name, err)
				}
			}
			continue
		}
		if enabled, err := queryUnitEnabled(state.Name); err != nil {
			return err
		} else if enabled {
			if !state.Enabled {
				if err := command("systemctl", "disable", state.Name); err != nil {
					return fmt.Errorf("restore disabled state for %s: %w", state.Name, err)
				}
			}
		} else if state.Enabled {
			if err := command("systemctl", "enable", state.Name); err != nil {
				return fmt.Errorf("restore enabled state for %s: %w", state.Name, err)
			}
		}
		action := "stop"
		if state.Active {
			action = "start"
		}
		if err := command("systemctl", action, state.Name); err != nil {
			return fmt.Errorf("restore active state for %s: %w", state.Name, err)
		}
	}
	return nil
}

// undoNewUnits tears down units introduced by the in-flight transaction while
// their files are still present. Call this before restoring/removing files.
func undoNewUnits(states []unitState) error {
	for _, state := range states {
		if state.Existed || transactionUnits[state.Name] {
			continue
		}
		p := rootPath(filepath.Join("etc/systemd/system", state.Name))
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		active, err := queryUnitActive(state.Name)
		if err != nil {
			return err
		}
		if active {
			if err := command("systemctl", "stop", state.Name); err != nil {
				return fmt.Errorf("stop rolled-back new unit %s: %w", state.Name, err)
			}
		}
		enabled, err := queryUnitEnabled(state.Name)
		if err != nil {
			return err
		}
		if enabled {
			if err := command("systemctl", "disable", state.Name); err != nil {
				return fmt.Errorf("disable rolled-back new unit %s: %w", state.Name, err)
			}
		}
		if result, _ := unitOutput("systemctl", "is-failed", state.Name); strings.TrimSpace(result) == "failed" {
			if err := command("systemctl", "reset-failed", state.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// healthUnitStates verifies units that the transaction promised to leave
// running: units that were active before replacement, and newly added,
// installable units. A successful oneshot service may be inactive after it exits.
func healthUnitStates(states []unitState) error {
	for _, state := range states {
		if state.Removed || transactionUnits[state.Name] {
			continue
		}
		p := rootPath(filepath.Join("etc/systemd/system", state.Name))
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		expected := state.Active
		if !state.Existed {
			installable, err := unitHasInstallSection(p)
			if err != nil {
				return err
			}
			expected = installable
		}
		if !expected {
			continue
		}
		active, err := queryUnitActive(state.Name)
		if err != nil {
			return err
		}
		if active {
			continue
		}
		if strings.HasSuffix(state.Name, ".service") {
			typ, typeErr := unitOutput("systemctl", "show", state.Name, "-p", "Type", "--value")
			if typeErr != nil {
				return fmt.Errorf("query service type for %s: %w", state.Name, typeErr)
			}
			if strings.TrimSpace(typ) == "oneshot" {
				result, resultErr := unitOutput("systemctl", "show", state.Name, "-p", "Result", "--value")
				if resultErr != nil {
					return fmt.Errorf("query oneshot result for %s: %w", state.Name, resultErr)
				}
				if strings.TrimSpace(result) == "success" {
					continue
				}
				return fmt.Errorf("managed oneshot service failed: %s (result %s)", state.Name, strings.TrimSpace(result))
			}
		}
		return fmt.Errorf("managed unit is not active after update: %s", state.Name)
	}
	return nil
}

func restoreUnitStates(states []unitState) error {
	for _, state := range states {
		if transactionUnits[state.Name] {
			continue
		}
		p := rootPath(filepath.Join("etc/systemd/system", state.Name))
		_, err := os.Lstat(p)
		present := err == nil
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !state.Existed {
			continue
		}
		if !present {
			return fmt.Errorf("restored unit file is missing: %s", state.Name)
		}
		if enabled, err := queryUnitEnabled(state.Name); err != nil {
			return err
		} else if enabled {
			if !state.Enabled {
				if err := command("systemctl", "disable", state.Name); err != nil {
					return fmt.Errorf("restore disabled state for %s: %w", state.Name, err)
				}
			}
		} else if state.Enabled {
			if err := command("systemctl", "enable", state.Name); err != nil {
				return fmt.Errorf("restore enabled state for %s: %w", state.Name, err)
			}
		}
		action := "stop"
		if state.Active {
			action = "start"
		}
		if err := command("systemctl", action, state.Name); err != nil {
			return fmt.Errorf("restore active state for %s: %w", state.Name, err)
		}
	}
	return nil
}

func unitHasInstallSection(path string) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	inInstall := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inInstall = strings.EqualFold(strings.TrimSpace(line[1:len(line)-1]), "Install")
			continue
		}
		if !inInstall {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(value) != "" {
			switch strings.TrimSpace(key) {
			case "WantedBy", "RequiredBy", "Alias", "Also", "UpheldBy":
				return true, nil
			}
		}
	}
	return false, nil
}
