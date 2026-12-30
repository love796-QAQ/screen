package updates

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const StateDir = "/var/lib/screen-kiosk/update"

var PrivateDir = "/var/lib/screen-update"
var targetRoot = "/"
var commandHook func(...string) error
var healthHook func() error
var spaceCheck = checkSpace
var lookupPath = exec.LookPath

func rootPath(p string) string { return filepath.Join(targetRoot, p) }

type Request struct {
	ID            string `json:"id"`
	Action        string `json:"action"`
	Version       string `json:"version"`
	Source        string `json:"source,omitempty"`
	PackageSHA256 string `json:"packageSha256,omitempty"`
}
type Status struct {
	PackageSHA256    string `json:"packageSha256,omitempty"`
	Source           string `json:"source,omitempty"`
	ID               string `json:"id"`
	Action           string `json:"action"`
	Status           string `json:"status"`
	Phase            string `json:"phase"`
	Message          string `json:"message"`
	Component        string `json:"component,omitempty"`
	CurrentVersion   string `json:"currentVersion"`
	AvailableVersion string `json:"availableVersion"`
	Available        bool   `json:"available"`
	Downloaded       bool   `json:"downloaded"`
	Progress         int    `json:"progress"`
	DownloadedBytes  int64  `json:"downloadedBytes"`
	TotalBytes       int64  `json:"totalBytes"`
	PackageSize      int64  `json:"packageSize"`
	Notes            string `json:"notes"`
	RequiresReboot   bool   `json:"requiresReboot"`
	UpdatedAt        string `json:"updatedAt"`
}
type Envelope struct {
	ManifestJSON string `json:"manifestJSON"`
	Signature    string `json:"signature"`
	PackageURL   string `json:"packageUrl"`
	PackageSize  int64  `json:"packageSize"`
}

func atomic(p string, b []byte, mode os.FileMode) error {
	_ = os.Remove(p + ".tmp")
	f, e := os.OpenFile(p+".tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	f.Close()
	if e != nil {
		return e
	}
	if e = os.Rename(p+".tmp", p); e != nil {
		return e
	}
	if runtime.GOOS != "linux" {
		return nil
	}
	d, e := os.Open(filepath.Dir(p))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func writeJSON(p string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return atomic(p, b, 0644)
}

var lastStatusLog string

func (s *Status) save() error {
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	err := writeJSON(PrivateDir+"/status.json", s)
	k := s.ID + "/" + s.Status + "/" + s.Phase
	if k != lastStatusLog {
		lastStatusLog = k
		b, _ := json.Marshal(s)
		if f, e := os.OpenFile(PrivateDir+"/events.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); e == nil {
			f.Write(append(b, '\n'))
			f.Sync()
			f.Close()
		}
	}
	return err
}
func command(args ...string) error {
	if commandHook != nil {
		return commandHook(args...)
	}
	c := exec.Command(args[0], args[1:]...)
	b, e := c.CombinedOutput()
	if e != nil {
		return fmt.Errorf("%s: %w: %s", args[0], e, b)
	}
	return nil
}
func installed() string {
	b, e := readLimited(rootPath("/usr/local/share/screen-kiosk/version"), 4096, false)
	if e != nil {
		b, e = readLimited(rootPath("/var/lib/screen-kiosk/version"), 4096, false)
		if e != nil {
			return "0.0.0"
		}
	}
	return strings.TrimPrefix(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]), "v")
}
func manager() (*url.URL, error) {
	b, e := readLimited("/home/screen/.config/canteen-agent/server-url", 4096, false)
	s := strings.TrimSpace(string(b))
	if os.IsNotExist(e) {
		var c struct {
			Server struct {
				URL string `json:"url"`
			} `json:"server"`
		}
		b, e = readLimited("/etc/canteen-agent/config.json", 65536, false)
		if e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &c); e != nil {
			return nil, e
		}
		s = c.Server.URL
	}
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("尚未配置管理端地址，请先设置运维平台")
	}
	u, e := url.Parse(s)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, fmt.Errorf("invalid manager URL")
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u, nil
}
func sameSource(base *url.URL, p string) (*url.URL, error) {
	u, e := url.Parse(p)
	if e != nil {
		return nil, e
	}
	u = base.ResolveReference(u)
	if u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil {
		return nil, fmt.Errorf("download source differs from manager")
	}
	return u, nil
}
func client(base *url.URL) *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != base.Scheme || r.URL.Host != base.Host {
			return fmt.Errorf("redirect outside manager")
		}
		return nil
	}}
}
func get(c *http.Client, u string) (*http.Response, error) {
	r, e := c.Get(u)
	if e != nil {
		return nil, e
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, fmt.Errorf("manager HTTP %d", r.StatusCode)
	}
	return r, nil
}

// Runner is a root oneshot. Requests and temporary local uploads are read from
// the unprivileged directory. Validated caches, journals and backups are root-owned.
func Run(recoverOnly bool) error { return run(recoverOnly, nil) }
func Check() error {
	if _, e := manager(); e != nil {
		return nil
	}
	return run(false, &Request{ID: "scheduled", Action: "check"})
}
func run(recoverOnly bool, supplied *Request) (err error) {
	if os.Geteuid() != 0 {
		return fmt.Errorf("root required")
	}
	if err = ensureRootDir(PrivateDir); err != nil {
		return err
	}
	unlock, e := acquireLock(PrivateDir + "/lock")
	if e != nil {
		return e
	}
	defer unlock()
	if err = recoverAgentLocked(false); err != nil {
		return err
	}
	if err = recoverTransaction(); err != nil {
		return err
	}
	if recoverOnly {
		return recoverIncompleteStatus()
	}
	var req Request
	if supplied != nil {
		req = *supplied
	} else {
		b, e := readLimited(StateDir+"/request.json", 4096, false)
		if e != nil {
			return e
		}
		if len(b) > 4096 {
			return fmt.Errorf("request too large")
		}
		if e = json.Unmarshal(b, &req); e != nil {
			return e
		}
	}
	s := Status{ID: req.ID, Action: req.Action, Status: "running", Phase: "checking", CurrentVersion: installed()}
	s.save()
	defer func() {
		if err != nil {
			s.Status = "failed"
			s.Phase = "failed"
			if strings.Contains(err.Error(), "rolled back:") {
				s.Status = "rolled_back"
				s.Phase = "complete"
			}
			s.Message = err.Error()
		}
		s.save()
	}()
	if req.Action == "cancel" {
		s.Message = "下载已取消"
		s.Status = "cancelled"
		s.Phase = "cancelled"
		return nil
	}
	if req.Action == "import" || req.Source == "local" {
		return runLocal(req, &s)
	}
	if req.Action != "check" && req.Action != "download" && req.Action != "install" && req.Action != "start" {
		return fmt.Errorf("unknown action")
	}
	base, e := manager()
	if e != nil {
		return e
	}
	c := client(base)
	var env Envelope
	var r *http.Response
	var cached struct {
		Source   string   `json:"source"`
		Envelope Envelope `json:"envelope"`
	}
	if b, e := readLimited(PrivateDir+"/download.json", 1<<20, true); e == nil {
		_ = json.Unmarshal(b, &cached)
	}
	reuse := req.Action == "install" && cached.Source == base.String() && cached.Envelope.ManifestJSON != ""
	if reuse {
		env = cached.Envelope
	} else {
		u, _ := sameSource(base, "/api/v1/terminal-updates/latest")
		q := u.Query()
		q.Set("arch", runtime.GOARCH)
		q.Set("version", s.CurrentVersion)
		u.RawQuery = q.Encode()
		r, e = get(c, u.String())
		if e != nil {
			return e
		}
		e = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&env)
		r.Body.Close()
		if e != nil {
			return e
		}
	}
	if env.ManifestJSON == "" {
		s.Message = "当前已是最新版本，或管理端暂无可用更新"
		s.Status = "up-to-date"
		s.Phase = "complete"
		return nil
	}
	raw, e := base64.StdEncoding.DecodeString(env.ManifestJSON)
	if e != nil {
		return e
	}
	m, e := verifyTrustedRelease(raw, env.Signature, s.CurrentVersion, runtime.GOARCH)
	if e != nil {
		return e
	}
	if req.Version != "" && req.Version != m.Version {
		return fmt.Errorf("release changed; check again")
	}
	s.Available = true
	s.AvailableVersion = m.Version
	s.Notes = m.Notes
	if m.RequiresReboot {
		return fmt.Errorf("release requires reboot; unsupported by application updater")
	}
	s.RequiresReboot = m.RequiresReboot
	s.PackageSize = env.PackageSize
	s.TotalBytes = env.PackageSize
	if cached.Source == base.String() && cached.Envelope.ManifestJSON == env.ManifestJSON && cached.Envelope.Signature == env.Signature {
		if i, e := os.Stat(PrivateDir + "/package.tmp"); e == nil && i.Size() > 0 && (env.PackageSize <= 0 || i.Size() == env.PackageSize) {
			s.Downloaded = true
			s.DownloadedBytes = i.Size()
			s.Progress = 100
			reuse = true
		}
	}
	s.save()
	if req.Action == "check" {
		s.Message = "发现可用更新"
		s.Status = "available"
		s.Phase = "complete"
		return nil
	}
	var f *os.File
	if !reuse {
		if e = spaceCheck(PrivateDir, 768<<20); e != nil {
			return e
		}
		pu, e := sameSource(base, env.PackageURL)
		if e != nil {
			return e
		}
		if e = download(c, pu, env, &s); e != nil {
			return e
		}
		if s.Status == "cancelled" {
			return nil
		}
	}
	stage := PrivateDir + "/stage"
	os.RemoveAll(stage)
	if e = os.MkdirAll(stage, 0700); e != nil {
		return e
	}
	f, e = os.Open(PrivateDir + "/package.tmp")
	if e != nil {
		return e
	}
	e = Extract(f, stage, m, raw, env.Signature)
	f.Close()
	if e != nil {
		_ = os.Remove(PrivateDir + "/partial.json")
		_ = os.Remove(PrivateDir + "/package.tmp")
		_ = os.Remove(PrivateDir + "/download.json")
		return e
	}
	cached.Source = base.String()
	cached.Envelope = env
	if e = writeJSON(PrivateDir+"/download.json", cached); e != nil {
		return e
	}
	s.Downloaded = true
	s.Progress = 100
	s.Message = "更新包已下载并通过签名校验，可安装"
	s.Status = "downloaded"
	s.Phase = "complete"
	s.save()
	if req.Action == "download" {
		return nil
	}
	s.Status = "running"
	s.Phase = "installing"
	s.save()
	if e = install(stage, m); e != nil {
		return e
	}
	s.complete(m.Version)
	return nil
}

func (s *Status) complete(version string) {
	s.CurrentVersion = version
	s.Available, s.Downloaded = false, false
	s.AvailableVersion = ""
	s.Message = "应用更新成功，本地服务与桌面已通过健康检查"
	s.Status, s.Phase = "succeeded", "complete"
}

type backupFile struct {
	UID     int         `json:"uid,omitempty"`
	GID     int         `json:"gid,omitempty"`
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Mode    os.FileMode `json:"mode"`
}

// Checks and downloads have no installation journal, but their persisted busy
// state must also be released after a reboot. Keep partial archives for resume.
func recoverIncompleteStatus() error {
	b, err := readLimited(PrivateDir+"/status.json", 1<<20, true)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var s Status
	if err = json.Unmarshal(b, &s); err != nil {
		return err
	}
	switch s.Status {
	case "succeeded":
		// Normalize success records written by the original updater too.
		if s.CurrentVersion == s.AvailableVersion {
			s.complete(s.CurrentVersion)
			s.save()
		}
	case "running", "queued", "checking", "downloading", "installing", "verifying", "recovering", "applying", "rolling_back":
		s.Status, s.Phase = "failed", "complete"
		s.Available, s.Downloaded = false, false
		s.AvailableVersion = ""
		if s.Component == "agent" {
			s.CurrentVersion = binaryAgentVersion(rootPath(agentPath))
			s.Message = "上次 Agent 更新已中断，请核对当前版本和网关连接"
		} else {
			s.CurrentVersion = installed()
			s.Message = "上次更新任务已中断，请重新检查更新；已下载的部分内容将尝试续传"
		}
		return s.save()
	}
	return nil
}

type journal struct {
	Units      []unitState  `json:"units,omitempty"`
	Profile    string       `json:"profile,omitempty"`
	Files      []backupFile `json:"files"`
	OldVersion string       `json:"oldVersion"`
	OldDisplay []byte       `json:"oldDisplay"`
	HadDisplay bool         `json:"hadDisplay"`
}

var services = []string{"canteen-agent.service", "screen-terminal-control.service", "screen-maintenance.service", "screen-kiosk.service"}

func servicesDo(action string) error {
	for _, s := range services {
		if e := command("systemctl", action, s); e != nil {
			return e
		}
	}
	return nil
}
func safeTarget(p string) error { return safeTargetAt(targetRoot, p) }
func safeTargetAt(root, p string) error {
	target := filepath.Join(root, p)
	for d := filepath.Dir(target); d != filepath.Clean(root); d = filepath.Dir(d) {
		i, e := os.Lstat(d)
		if e != nil {
			return e
		}
		if i.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink parent forbidden: %s", d)
		}
	}
	if i, e := os.Lstat(target); e == nil && !i.Mode().IsRegular() {
		return fmt.Errorf("nonregular target")
	}
	return nil
}
func copyFile(src, dst string, mode os.FileMode) error {
	b, e := os.ReadFile(src)
	if e != nil {
		return e
	}
	return atomic(dst, b, mode)
}
func install(stage string, m Manifest) error {
	if e := preflightComponents(stage, m); e != nil {
		return e
	}
	if _, e := os.Stat(rootPath("/var/lib/screen-kiosk/network-pending.json")); e == nil {
		return fmt.Errorf("network change pending")
	}
	for _, dep := range []string{"systemctl", "python3", "chromium"} {
		if _, e := lookupPath(dep); e != nil {
			return fmt.Errorf("missing runtime dependency %s", dep)
		}
	}
	// Require ample space for payload, persistent backup and rollback writes.
	if e := spaceCheck(PrivateDir, 768<<20); e != nil {
		return e
	}
	changes, expectedConfigs, e := planConfigurations(stage, m)
	if e != nil {
		return e
	}
	rotation, e := planKeyRotation(m)
	if e != nil {
		return e
	}
	changes = append(changes, rotation...)
	verified := m
	for _, f := range m.Files {
		if f.Path == agentPath {
			keep, err := keepInstalledAgent(stage)
			if err != nil {
				return err
			}
			if keep {
				pinned, exists, checkErr := installedComponent(agentPath)
				if checkErr != nil || !exists {
					return fmt.Errorf("cannot verify existing gateway binary")
				}
				verified.Files = preserveAgent(m.Files, pinned)
				verified.Target = preserveAgent(m.Target, pinned)
				continue
			}
		}
		if ConfigPath(f.Path) {
			continue
		}
		data, e := readComponent(stage, f.Path, 128<<20)
		if e != nil || !data.Exists {
			return fmt.Errorf("missing staged component %s: %v", f.Path, e)
		}
		changes = append(changes, fileChange{Path: f.Path, Data: data.Data, Mode: os.FileMode(f.Mode)})
	}
	for _, p := range m.Remove {
		if !ConfigPath(p) {
			changes = append(changes, fileChange{Path: p, Remove: true})
		}
	}
	j := journal{Profile: m.Profile, OldVersion: installed()}
	if len(m.Target) != 0 {
		var e error
		j.Units, e = captureUnitStates(m)
		if e != nil {
			return e
		}
	}
	if b, e := readLimited(rootPath("/var/lib/screen-kiosk/version"), 4096, false); e == nil {
		j.OldDisplay = b
		j.HadDisplay = true
	}
	backup := PrivateDir + "/backup"
	os.RemoveAll(backup)
	if e := os.MkdirAll(backup, 0700); e != nil {
		return e
	}
	for _, f := range changes {
		if !transactionPath(f.Path) {
			return fmt.Errorf("invalid transaction path: %s", f.Path)
		}
		v := backupFile{Path: f.Path}
		previous, e := readComponent(targetRoot, f.Path, 128<<20)
		if e != nil {
			return e
		}
		if previous.Exists {
			v.Existed = true
			v.Mode, v.UID, v.GID = previous.Mode.Perm(), previous.UID, previous.GID
			dst := backup + "/" + f.Path
			if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
				return e
			}
			if e = atomic(dst, previous.Data, 0600); e != nil {
				return e
			}
		}
		j.Files = append(j.Files, v)
	}
	if e := writeJSON(PrivateDir+"/transaction.json", j); e != nil {
		return e
	}
	failed := func(e error) error {
		re := recoverTransaction()
		if re != nil {
			return fmt.Errorf("%v; rollback: %w", e, re)
		}
		return fmt.Errorf("rolled back: %w", e)
	}
	if e := servicesDo("stop"); e != nil {
		return failed(e)
	}
	if e := stopChangedUnits(j.Units); e != nil {
		return failed(e)
	}
	for _, f := range changes {
		var e error
		if f.Remove {
			e = removeComponent(targetRoot, f.Path)
		} else {
			e = writeComponent(targetRoot, f.Path, f.Data, f.Mode, f.UID, f.GID)
		}
		if e != nil {
			return failed(e)
		}
	}
	if e := atomic(rootPath("/usr/local/share/screen-kiosk/version"), []byte(m.Version+"\n"), 0644); e != nil {
		return failed(e)
	}
	if e := atomic(rootPath("/var/lib/screen-kiosk/version"), displayVersion(j.OldDisplay, m.Version), 0644); e != nil {
		return failed(e)
	}
	if e := reloadComponents(m.Profile); e != nil {
		return failed(e)
	}
	if e := servicesDo("start"); e != nil {
		return failed(e)
	}
	if e := applyUnitStates(j.Units); e != nil {
		return failed(e)
	}
	if e := health(); e != nil {
		return failed(e)
	}
	if e := healthUnitStates(j.Units); e != nil {
		return failed(e)
	}
	if e := checkInstalledComponents(verified); e != nil {
		return failed(e)
	}
	if e := checkConfigurations(expectedConfigs); e != nil {
		return failed(e)
	}
	for _, f := range rotation {
		got, e := readComponent(targetRoot, f.Path, 2048)
		if e != nil || !got.Exists || string(got.Data) != string(f.Data) {
			return failed(fmt.Errorf("key rotation verification failed: %s", f.Path))
		}
	}
	return durableRemove(PrivateDir + "/transaction.json")
}
func health() error {
	if healthHook != nil {
		return healthHook()
	}
	var last error
	for i := 0; i < 20; i++ {
		last = nil
		for _, s := range services {
			if e := command("systemctl", "is-active", "--quiet", s); e != nil {
				last = e
				break
			}
		}
		if last == nil {
			c := &http.Client{Timeout: 2 * time.Second}
			r, e := c.Get("http://127.0.0.1/api/v1/terminal/info")
			if e == nil {
				r.Body.Close()
				if r.StatusCode == 200 {
					if e := command("runuser", "-u", "screen", "--", "env", "DISPLAY=:0", "XAUTHORITY=/home/screen/.Xauthority", "xdotool", "getdisplaygeometry"); e == nil {
						if e = command("pgrep", "-u", "screen", "-f", "chromium"); e == nil {
							return nil
						}
					}
				}
			}
			last = fmt.Errorf("local terminal health failed")
		}
		time.Sleep(time.Second)
	}
	return last
}
func recoverTransaction() error {
	b, e := readLimited(PrivateDir+"/transaction.json", 1<<20, true)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var j journal
	if e = json.Unmarshal(b, &j); e != nil {
		return e
	}
	_ = servicesDo("stop")
	if e = undoNewUnits(j.Units); e != nil {
		return e
	}
	if e = restoreFiles(targetRoot, PrivateDir+"/backup", j.Files); e != nil {
		return e
	}
	if e = reloadComponents(j.Profile); e != nil {
		return e
	}
	if e = restoreUnitStates(j.Units); e != nil {
		return e
	}
	if e = atomic(rootPath("/usr/local/share/screen-kiosk/version"), []byte(j.OldVersion+"\n"), 0644); e != nil {
		return e
	}
	if j.HadDisplay {
		if e = atomic(rootPath("/var/lib/screen-kiosk/version"), j.OldDisplay, 0644); e != nil {
			return e
		}
	} else {
		_ = os.Remove(rootPath("/var/lib/screen-kiosk/version"))
	}
	for _, service := range services {
		if e = command("systemctl", "--no-block", "start", service); e != nil {
			return e
		}
	}
	if e = durableRemove(PrivateDir + "/transaction.json"); e != nil {
		return e
	}
	return writeJSON(PrivateDir+"/status.json", Status{Status: "rolled_back", Phase: "complete", CurrentVersion: j.OldVersion, Message: "Recovered interrupted or failed installation"})
}

func restoreFiles(root, backup string, files []backupFile) error {
	for _, f := range files {
		if !transactionPath(f.Path) {
			return fmt.Errorf("invalid recovery path")
		}
		var e error
		if f.Existed {
			var b []byte
			b, e = readLimited(filepath.Join(backup, f.Path), 128<<20, true)
			if e == nil {
				e = writeComponent(root, f.Path, b, f.Mode, f.UID, f.GID)
			}
		} else {
			e = removeComponent(root, f.Path)
		}
		if e != nil {
			return e
		}
	}
	return nil
}

func displayVersion(old []byte, version string) []byte {
	v := binaryAgentVersion(rootPath(agentPath))
	if v == "" {
		v = version
	}
	lines := []string{"v" + version, "agent=" + v}
	for _, line := range strings.Split(string(old), "\n")[1:] {
		if strings.HasPrefix(line, "install-mode=") {
			lines = append(lines, line)
		}
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

func durableRemove(p string) error {
	if e := os.Remove(p); e != nil {
		return e
	}
	if runtime.GOOS != "linux" {
		return nil
	}
	d, e := os.Open(filepath.Dir(p))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

// Never treat a failed version probe as a missing Agent. Decide before stopping services.
func keepInstalledAgent(stage string) (bool, error) {
	candidate := binaryAgentVersion(filepath.Join(stage, agentPath))
	if candidate == "" {
		return false, fmt.Errorf("cannot read staged Agent version")
	}
	if err := safeTarget(agentPath); err != nil {
		return false, err
	}
	dest := rootPath(agentPath)
	if _, err := os.Lstat(dest); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	deployed := binaryAgentVersion(dest)
	if deployed == "" {
		return false, fmt.Errorf("cannot read installed Agent version; refusing replacement")
	}
	cmp, err := Compare(candidate, deployed)
	return cmp < 0, err
}

func binaryAgentVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	b, e := exec.CommandContext(ctx, path, "--version").Output()
	if e != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if _, e = Compare(v, v); e != nil {
		return ""
	}
	return v
}

// Verify the original trusted binary after a full update retains a newer Agent.
// Keep the signed manifest and differential baseline checks unchanged.
func preserveAgent(files []File, pinned File) []File {
	out := append([]File(nil), files...)
	for i := range out {
		if out[i].Path == agentPath {
			out[i] = pinned
		}
	}
	return out
}
