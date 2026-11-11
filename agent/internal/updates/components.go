package updates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// This profile targets the existing Debian kiosk runtime. It never runs arbitrary
// package hooks or changes the trust root, device identity or network profiles.
var componentCommands = []string{
	"systemctl", "systemd-analyze", "python3", "chromium", "openbox",
	"runuser", "xdotool", "wmctrl", "x11vnc", "xclip", "qrencode",
	"nmcli", "nft", "dnsmasq", "pkcheck",
}

func preflightComponents(stage string, m Manifest) error {
	if m.Profile == "" && len(m.Target) == 0 {
		return nil
	}
	if e := ValidateManifestFiles(m); e != nil {
		return e
	}
	for _, dep := range componentCommands {
		if _, e := lookupPath(dep); e != nil {
			return fmt.Errorf("完整升级缺少系统依赖 %s；请先迁移系统基础环境: %w", dep, e)
		}
	}
	if e := checkBaseline(m); e != nil {
		return e
	}
	args := []string{"systemd-analyze", "verify", "--man=no"}
	units, e := os.MkdirTemp(stage, ".verify-units-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(units)
	for _, f := range m.Files {
		if strings.HasPrefix(f.Path, "etc/systemd/system/") {
			data, e := os.ReadFile(filepath.Join(stage, f.Path))
			if e != nil {
				return e
			}
			// Lint references to newly staged executables without first installing
			// them into the live filesystem. The original signed unit is installed.
			text := string(data)
			for _, program := range m.Files {
				if program.Mode == 0755 {
					text = strings.ReplaceAll(text, "/"+program.Path, filepath.Join(stage, program.Path))
				}
			}
			name := filepath.Join(units, filepath.Base(f.Path))
			if e := os.WriteFile(name, []byte(text), 0600); e != nil {
				return e
			}
			args = append(args, name)
		}
		if len(m.Target) > 0 && strings.HasPrefix(f.Path, "etc/chromium/policies/managed/") {
			data, e := os.ReadFile(filepath.Join(stage, f.Path))
			if e != nil {
				return e
			}
			var policy map[string]json.RawMessage
			if e := json.Unmarshal(data, &policy); e != nil || policy == nil {
				return fmt.Errorf("invalid browser policy: %s", f.Path)
			}
		}
	}
	if len(args) > 3 {
		if e := command(args...); e != nil {
			return fmt.Errorf("升级服务配置校验失败: %w", e)
		}
	}
	return nil
}

// Create only the parents of already validated, exactly allowlisted components.
// Check every existing ancestor before mkdir, rather than following symlinks.
func prepareComponentParent(name string) error {
	if !ManagedPath(name) {
		return fmt.Errorf("forbidden component path: %s", name)
	}
	dir := filepath.Clean(targetRoot)
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(name)), "/") {
		dir = filepath.Join(dir, part)
		i, e := os.Lstat(dir)
		if os.IsNotExist(e) {
			if e = os.Mkdir(dir, 0755); e != nil {
				return e
			}
			continue
		}
		if e != nil {
			return e
		}
		if !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe component parent: %s", dir)
		}
	}
	return nil
}

func reloadComponents(profile string) error {
	if profile == "" {
		return nil
	}
	if profile != ProfileComplete && profile != ProfileManaged {
		return fmt.Errorf("unsupported update profile: %s", profile)
	}
	if e := command("systemctl", "daemon-reload"); e != nil {
		return e
	}
	if profile == ProfileManaged {
		return nil
	}
	// Preserve the operator's enabled/disabled timer state. Polkit watches its
	// rule directory itself, so restarting the authorization daemon is unnecessary.
	return command("systemctl", "try-restart", "screen-update-check.timer")
}

func checkInstalledComponents(m Manifest) error {
	if m.Profile == "" && len(m.Target) == 0 {
		return nil
	}
	expected := m.Files
	if len(m.Target) != 0 {
		expected = m.Target
	}
	for _, f := range expected {
		if len(m.Target) != 0 && ConfigPath(f.Path) {
			continue
		}
		if e := safeTarget(f.Path); e != nil {
			return e
		}
		b, e := os.ReadFile(rootPath(f.Path))
		if e != nil {
			return e
		}
		h := sha256.Sum256(b)
		if hex.EncodeToString(h[:]) != f.SHA256 {
			return fmt.Errorf("installed component digest mismatch: %s", f.Path)
		}
		i, e := os.Stat(rootPath(f.Path))
		if e != nil || i.Mode().Perm() != os.FileMode(f.Mode) {
			return fmt.Errorf("installed component mode mismatch: %s", f.Path)
		}
	}
	for _, p := range m.Remove {
		if ConfigPath(p) {
			continue
		}
		if _, e := os.Lstat(rootPath(p)); !os.IsNotExist(e) {
			return fmt.Errorf("removed component still exists: %s", p)
		}
	}
	if commandHook != nil {
		return command(rootPath("/usr/local/bin/screen-update"), "--capabilities")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, rootPath("/usr/local/bin/screen-update"), "--capabilities").Output()
	if e != nil {
		return fmt.Errorf("更新助手检查失败: %w", e)
	}
	var caps struct {
		Managed       bool `json:"managedUpdates"`
		Complete      bool `json:"completeUpdates"`
		Configuration bool `json:"configurationUpdates"`
		KeyRotation   bool `json:"keyRotation"`
	}
	if e := json.Unmarshal(out, &caps); e != nil {
		return fmt.Errorf("invalid updater capabilities: %w", e)
	}
	if len(m.Target) != 0 && !caps.Managed || len(m.Target) == 0 && !caps.Managed && !caps.Complete {
		return fmt.Errorf("更新助手不支持目标升级格式")
	}
	for _, f := range m.Target {
		if ConfigPath(f.Path) && !caps.Configuration {
			return fmt.Errorf("更新助手不支持配置保留和迁移")
		}
	}
	trust, e := readComponent(targetRoot, trustSetPath, 2048)
	if e != nil {
		return e
	}
	if (m.KeyRotation != nil || trust.Exists) && !caps.KeyRotation {
		return fmt.Errorf("更新助手不支持签名公钥轮换")
	}
	return nil
}
