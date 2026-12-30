package updates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"example.edu/canteen-agent/internal/agentstate"
)

// Local uploads use the same signature, extraction and installation checks as downloads.
func runLocal(req Request, s *Status) error {
	if req.Action != "import" && req.Action != "install" {
		return fmt.Errorf("unsupported local update action")
	}
	if e := spaceCheck(PrivateDir, 768<<20); e != nil {
		return e
	}
	s.Source = "local"
	s.Phase = "verifying"
	s.Message = "正在校验本地升级包"
	s.save()
	var data []byte
	var e error
	if req.Action == "import" {
		if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(req.ID) {
			return fmt.Errorf("invalid upload ID")
		}
		path := rootPath(StateDir + "/upload-" + req.ID + ".tar.gz")
		defer os.Remove(path)
		data, e = readLimited(path, 256<<20, false)
	} else {
		data, e = readLimited(PrivateDir+"/local-package.tar.gz", 256<<20, true)
	}
	if e != nil {
		return e
	}
	digest := sha256.Sum256(data)
	packageHash := hex.EncodeToString(digest[:])
	if req.Action == "install" && (req.PackageSHA256 == "" || req.PackageSHA256 != packageHash) {
		return fmt.Errorf("local package changed; upload or confirm again")
	}
	s.PackageSHA256 = packageHash
	raw, sig, e := localMetadata(data)
	if e != nil {
		return e
	}
	var m Manifest
	if e = json.Unmarshal(raw, &m); e != nil {
		return e
	}
	if m.Profile == "agent" {
		if len(data) > 128<<20 {
			return fmt.Errorf("agent package too large")
		}
		if e = safeTarget(agentPath); e != nil {
			return e
		}
		current := binaryAgentVersion(rootPath(agentPath))
		if current == "" {
			return fmt.Errorf("无法读取当前 Agent 版本，已停止安装")
		}
		m, e = verifyAgentRelease(raw, sig, current)
		s.Component, s.CurrentVersion = "agent", current
	} else {
		m, e = verifyTrustedRelease(raw, sig, s.CurrentVersion, runtime.GOARCH)
	}
	if e != nil {
		return e
	}
	if req.Version != "" && req.Version != m.Version {
		return fmt.Errorf("local release changed; upload again")
	}
	if m.RequiresReboot {
		return fmt.Errorf("release requires reboot; unsupported by application updater")
	}
	stage := PrivateDir + "/local-stage"
	if e = os.RemoveAll(stage); e != nil {
		return e
	}
	if e = os.Mkdir(stage, 0700); e != nil {
		return e
	}
	if e = Extract(bytes.NewReader(data), stage, m, raw, sig); e != nil {
		return e
	}
	if m.Profile == "agent" && binaryAgentVersion(filepath.Join(stage, agentPath)) != m.Version {
		return fmt.Errorf("Agent 程序与签名版本不符")
	}
	s.Available, s.Downloaded = true, true
	s.AvailableVersion, s.Notes = m.Version, m.Notes
	s.PackageSize, s.TotalBytes, s.DownloadedBytes = int64(len(data)), int64(len(data)), int64(len(data))
	s.Progress = 100
	if req.Action == "import" {
		if e = atomic(PrivateDir+"/local-package.tar.gz", data, 0600); e != nil {
			return e
		}
		s.Status, s.Phase = "downloaded", "complete"
		s.Message = "本地升级包已通过签名和文件校验，可安装"
		s.save()
		return nil
	}
	s.Status, s.Phase = "running", "installing"
	if m.Profile == "agent" {
		s.Message = "正在安装 Agent 并检查网关服务"
	}
	s.save()
	if m.Profile == "agent" {
		return installLocalAgent(stage, m.Version, s)
	}
	if e = install(stage, m); e != nil {
		return e
	}
	s.complete(m.Version)
	return nil
}

func localMetadata(data []byte) ([]byte, string, error) {
	gz, e := gzip.NewReader(bytes.NewReader(data))
	if e != nil {
		return nil, "", e
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 256<<20+1))
	var raw, sig []byte
	var expanded int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, "", e
		}
		expanded += h.Size
		if h.Size < 0 || h.Size > 128<<20 || expanded > 256<<20 {
			return nil, "", fmt.Errorf("package too large")
		}
		switch h.Name {
		case "manifest.json":
			if raw != nil || h.Size > 1<<20 {
				return nil, "", fmt.Errorf("invalid manifest")
			}
			raw, e = io.ReadAll(tr)
		case "signature.ed25519":
			if sig != nil || h.Size > 1024 {
				return nil, "", fmt.Errorf("invalid signature")
			}
			sig, e = io.ReadAll(tr)
		}
		if e != nil {
			return nil, "", e
		}
	}
	if !json.Valid(raw) || len(sig) == 0 {
		return nil, "", fmt.Errorf("missing signed metadata")
	}
	return raw, strings.TrimSpace(string(sig)), nil
}

// run holds the same lock as UpdateAgent. Never start a system transaction here.
func installLocalAgent(stage, version string, s *Status) error {
	if err := backupAgentBinary("/" + agentPath); err != nil {
		return err
	}
	connection, binding := agentstate.Connection("/home/screen/.config/canteen-agent/server-url", filepath.Dir(AgentResult), time.Now())
	if connection == "unknown" || (connection == "connected" && binding == "unknown") {
		return fmt.Errorf("无法确认网关绑定状态，已停止安装")
	}
	requireRegistration := connection == "connected" && binding == "bound"
	if err := atomic(AgentResult, []byte("running"), 0600); err != nil {
		return err
	}
	var outcome string
	result := func(value string) {
		outcome = value
		_ = atomic(AgentResult, []byte(value), 0600)
	}
	if err := activateAgent(stage, s.CurrentVersion, version, requireRegistration, result); err != nil {
		return err
	}
	if outcome == "rolled-back" {
		return fmt.Errorf("rolled back: Agent 未通过健康检查，已恢复旧版本")
	}
	s.complete(version)
	s.Message = "Agent 更新成功，已恢复管理连接"
	if !requireRegistration {
		s.Message = "Agent 更新成功，已确认本地进程运行，未验证管理连接"
	}
	return nil
}
