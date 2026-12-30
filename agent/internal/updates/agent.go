package updates

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const agentPath = "usr/local/bin/canteen-agent"
const AgentResult = "/var/lib/canteen-agent/update-result"

func ValidateAgentManifest(m Manifest) error {
	if m.Profile != "agent" || len(m.Files) != 1 || m.Files[0].Path != agentPath || m.Files[0].Mode != 0755 || m.RequiresReboot || len(m.Remove)+len(m.Bases)+len(m.Target)+len(m.ConfigMigrations) != 0 || m.KeyRotation != nil {
		return fmt.Errorf("only the gateway agent executable is allowed")
	}
	m.Profile = ""
	return validateLegacyManifestFiles(m)
}

// Keep the kiosk updater's accepted formats separate. Verify the agent manifest
// before fetching the archive, then check both the archive and extracted file.
func fetchAgent(stage, current, id string) (string, error) {
	base, err := manager()
	if err != nil || base.Scheme != "https" {
		return "", fmt.Errorf("HTTPS manager required")
	}
	c := client(base)
	c.Timeout = 45 * time.Second
	u, _ := sameSource(base, "/api/v1/terminal-updates/latest")
	q := u.Query()
	q.Set("profile", "agent")
	q.Set("version", current)
	q.Set("arch", runtime.GOARCH)
	u.RawQuery = q.Encode()
	res, err := get(c, u.String())
	if err != nil {
		return "", err
	}
	var env struct {
		Envelope
		Digest string `json:"packageSha256"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env)
	res.Body.Close()
	if err != nil || env.Digest != id || env.PackageSize <= 0 || env.PackageSize > 128<<20 {
		return "", fmt.Errorf("published agent package changed")
	}
	raw, err := base64.StdEncoding.DecodeString(env.ManifestJSON)
	if err != nil {
		return "", err
	}
	m, err := verifyAgentRelease(raw, env.Signature, current)
	if err != nil {
		return "", err
	}
	pu, err := sameSource(base, env.PackageURL)
	if err != nil {
		return "", err
	}
	c.Timeout = 30 * time.Minute
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 45 * time.Second
	c.Transport = transport
	res, err = get(c, pu.String())
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	file, err := os.Create(filepath.Join(stage, "package"))
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	idle := time.AfterFunc(90*time.Second, func() { res.Body.Close() })
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(agentProgress{res.Body, idle}, env.PackageSize+1))
	idle.Stop()
	if err != nil || n != env.PackageSize || hex.EncodeToString(hash.Sum(nil)) != id {
		return "", fmt.Errorf("agent package checksum mismatch")
	}
	if _, err = file.Seek(0, 0); err != nil {
		return "", err
	}
	if err = Extract(file, stage, m, raw, env.Signature); err != nil {
		return "", err
	}
	if binaryAgentVersion(filepath.Join(stage, agentPath)) != m.Version {
		return "", fmt.Errorf("agent binary version mismatch")
	}
	return m.Version, nil
}

func verifyAgentRelease(raw []byte, signature, current string) (Manifest, error) {
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return Manifest{}, err
	}
	keys, err := trustedKeys()
	if err != nil {
		return Manifest{}, err
	}
	verified := false
	for _, k := range keys {
		pub, e := decodePublicKey(k)
		if e == nil && ed25519.Verify(pub, raw, sig) {
			verified = true
			break
		}
	}
	var m Manifest
	if !verified || json.Unmarshal(raw, &m) != nil || m.Arch != runtime.GOARCH || ValidateAgentManifest(m) != nil {
		return Manifest{}, fmt.Errorf("agent signature or profile rejected")
	}
	if v, e := Compare(m.Version, current); e != nil || v <= 0 {
		return Manifest{}, fmt.Errorf("not a newer agent")
	}
	if m.MinVersion != "" {
		if v, e := Compare(current, m.MinVersion); e != nil || v < 0 {
			return Manifest{}, fmt.Errorf("agent baseline too old")
		}
	}
	return m, nil
}

func agentReady(dir, version, pid string) bool {
	if pid == "" || pid == "0" {
		return false
	}
	for _, name := range []string{"connected", "bound"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	marker, err := os.ReadFile(filepath.Join(dir, "update-ready"))
	return err == nil && string(marker) == version+" "+pid
}

func agentHealth(version string, requireRegistration bool) bool {
	var last string
	stable := 0
	for i := 0; i < 50; i++ {
		time.Sleep(time.Second)
		pid, e := exec.Command("systemctl", "show", "-p", "MainPID", "--value", "canteen-agent.service").Output()
		p := strings.TrimSpace(string(pid))
		ready := e == nil && agentReady(filepath.Dir(AgentResult), version, p)
		if !requireRegistration && e == nil && p != "" && p != "0" {
			// Offline local installation: require the exact replacement executable.
			live, e1 := os.Stat("/proc/" + p + "/exe")
			dest, e2 := os.Stat("/" + agentPath)
			ready = e1 == nil && e2 == nil && os.SameFile(live, dest)
		}
		if !ready {
			stable = 0
			continue
		}
		if last != p {
			last = p
			stable = 0
		}
		stable++
		if stable >= 5 {
			return true
		}
	}
	return false
}

const agentStageSpace = 300 << 20

func backupAgentBinary(dest string) error {
	if err := spaceCheck(PrivateDir, agentStageSpace); err != nil {
		return err
	}
	// /var and /usr may be separate filesystems. Atomic copy needs room for
	// the entire temporary file even when a previous backup already exists.
	info, err := os.Stat(dest)
	if err != nil {
		return err
	}
	if err := spaceCheck(filepath.Dir(dest), uint64(info.Size())); err != nil {
		return err
	}
	return copyFile(dest, dest+".previous", 0755)
}

// The installer runs in a separate transient unit, outside the agent cgroup.
func UpdateAgent(current, id string) (err error) {
	if os.Geteuid() != 0 || runtime.GOOS != "linux" {
		return fmt.Errorf("root on Linux required")
	}
	if err = ensureRootDir(PrivateDir); err != nil {
		return err
	}
	unlock, err := acquireLock(PrivateDir + "/lock")
	if err != nil {
		return err
	}
	defer unlock()
	result := func(s string) { _ = atomic(AgentResult, []byte(s), 0600) }
	if err = recoverAgentLocked(false); err != nil {
		return err
	}
	// ExecStopPost must run the verified current binary even if the candidate cannot start.
	const dest = "/" + agentPath
	if err = safeTarget(agentPath); err != nil {
		return err
	}
	if err = backupAgentBinary(dest); err != nil {
		result("failed")
		return err
	}
	if err = atomic(AgentResult, []byte("running"), 0600); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			result("failed")
		}
	}()
	// The backup may have consumed space on the staging filesystem.
	if err = spaceCheck(PrivateDir, agentStageSpace); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(PrivateDir, "agent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	version, err := fetchAgent(stage, current, id)
	if err != nil {
		return err
	}
	return activateAgent(stage, current, version, true, result)
}

// Both callers hold the update lock and have saved the previous executable.
func activateAgent(stage, current, version string, requireRegistration bool, result func(string)) (err error) {
	const dest = "/" + agentPath
	pending := filepath.Join(PrivateDir, "agent.pending")
	if err = atomic(pending, []byte(current), 0600); err != nil {
		return err
	}
	if err = copyFile(filepath.Join(stage, agentPath), dest, 0755); err != nil {
		return err
	}
	restart := func() error { return exec.Command("systemctl", "restart", "canteen-agent.service").Run() }
	if restart() == nil && agentHealth(version, requireRegistration) {
		if err = durableRemove(pending); err != nil {
			return err
		}
		result("installed")
		return nil
	}
	if err = restoreAgentBinary(dest); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "reset-failed", "canteen-agent.service").Run()
	if err = restart(); err != nil {
		return err
	}
	if !agentHealth(current, requireRegistration) {
		return fmt.Errorf("old agent restored; registration not confirmed")
	}
	if err = durableRemove(pending); err != nil {
		return err
	}
	result("rolled-back")
	return nil
}

type agentProgress struct {
	io.Reader
	idle *time.Timer
}

func (p agentProgress) Read(b []byte) (int, error) {
	n, e := p.Reader.Read(b)
	if n > 0 {
		p.idle.Reset(90 * time.Second)
	}
	return n, e
}

// The boot recovery unit runs before the gateway. The transient updater's
// ExecStopPost uses the same journal when the updater is killed mid-install.
func RecoverAgent() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("root required")
	}
	if e := ensureRootDir(PrivateDir); e != nil {
		return e
	}
	unlock, e := acquireLock(PrivateDir + "/lock")
	if e != nil {
		return e
	}
	defer unlock()
	if err := recoverAgentLocked(true); err != nil {
		return err
	}
	// A pending system transaction must stay busy until its own recovery runs.
	if _, err := os.Stat(filepath.Join(PrivateDir, "transaction.json")); !os.IsNotExist(err) {
		return err
	}
	return recoverIncompleteStatus()
}

// Keep .previous available for ExecStopPost and another interrupted recovery.
// Linking in the same directory avoids allocating another full binary on rollback.
func restoreAgentBinary(dest string) error {
	backup, tmp := dest+".previous", dest+".restore"
	info, err := os.Lstat(backup)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() == 0 {
		return fmt.Errorf("invalid Agent rollback binary")
	}
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return err
	}
	current, err := os.Lstat(dest)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !os.SameFile(info, current) {
		if err := os.Link(backup, tmp); err != nil {
			return copyFile(backup, dest, 0755)
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	dir, err := os.Open(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func recoverAgentLocked(restart bool) error {
	pending := filepath.Join(PrivateDir, "agent.pending")
	_, e := os.Stat(pending)
	if os.IsNotExist(e) {
		b, _ := os.ReadFile(rootPath(AgentResult))
		if string(b) == "running" {
			return atomic(rootPath(AgentResult), []byte("failed"), 0600)
		}
		return nil
	}
	if e != nil {
		return e
	}
	dest := rootPath(agentPath)
	if e = restoreAgentBinary(dest); e != nil {
		return e
	}
	if restart {
		_ = exec.Command("systemctl", "reset-failed", "canteen-agent.service").Run()
		if e = exec.Command("systemctl", "restart", "canteen-agent.service").Run(); e != nil {
			return e
		}
	}
	if e = atomic(rootPath(AgentResult), []byte("rolled-back"), 0600); e != nil {
		return e
	}
	return durableRemove(pending)
}
