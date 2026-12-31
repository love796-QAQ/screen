package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"example.edu/canteen-agent/internal/agentstate"
)

var updateControl = struct {
	sync.Mutex
	pendingID string
	queuedAt  time.Time
}{}
var updateStatusPath = "/var/lib/screen-update/status.json"
var updateDirectory = "/var/lib/screen-kiosk/update"
var updateStarter = func() error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "start", "--no-block", "screen-update.service").CombinedOutput()
	if err != nil {
		return fmt.Errorf("无法启动更新服务：%s", strings.TrimSpace(string(out)))
	}
	return nil
}
var updateRemoteBound = func() bool {
	connection, binding := agentstate.Connection("/home/screen/.config/canteen-agent/server-url", "/var/lib/canteen-agent", time.Now())
	return connection == "connected" && binding == "bound"
}

func updatePermission(path, method string) string {
	if path == "/api/v1/terminal/updates" && method == http.MethodGet {
		return "terminal.read"
	}
	if method == http.MethodPost {
		switch path {
		case "/api/v1/terminal/updates/check", "/api/v1/terminal/updates/download", "/api/v1/terminal/updates/install", "/api/v1/terminal/updates/start", "/api/v1/terminal/updates/cancel", "/api/v1/terminal/updates/upload":
			return "terminal.manage"
		}
	}
	return ""
}

func updateState() map[string]any {
	result := map[string]any{"status": "idle", "message": "检查管理端是否提供新版本", "available": false}
	if data, err := os.ReadFile(updateStatusPath); err == nil {
		if json.Unmarshal(data, &result) != nil {
			result = map[string]any{"status": "failed", "message": "无法读取更新状态，请重新检查", "available": false}
		}
	}
	if result["currentVersion"] == nil {
		data, _ := os.ReadFile(filepath.Join(stateDir, "version"))
		result["currentVersion"] = strings.Split(strings.TrimSpace(string(data)), "\n")[0]
	}
	if updateControl.pendingID != "" {
		if result["id"] == updateControl.pendingID {
			updateControl.pendingID = ""
		} else if time.Since(updateControl.queuedAt) < 30*time.Second {
			result["status"], result["message"], result["id"] = "queued", "正在启动更新任务…", updateControl.pendingID
		} else {
			updateControl.pendingID = ""
			result["status"], result["message"] = "failed", "更新服务未响应，请重试或检查服务日志"
		}
	}
	return result
}

func updateBusy(state map[string]any) bool {
	switch state["status"] {
	case "queued", "running", "checking", "downloading", "installing", "verifying", "recovering", "applying", "rolling_back":
		return true
	}
	switch state["phase"] {
	case "checking", "downloading", "verifying", "installing", "applying", "health_check", "rolling_back", "recovering":
		return true
	}
	return false
}

func (s *service) installUpdateHandlers(mux *http.ServeMux, internal bool) {
	handler := s.auth(internal, func(w http.ResponseWriter, r *http.Request) {
		if updatePermission(r.URL.Path, r.Method) == "" {
			http.Error(w, "method not allowed", 405)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/api/v1/terminal/updates/")
		if action == "upload" {
			if internal {
				http.Error(w, "请在设备本地页面上传升级包", 403)
				return
			}
			// Stream the package to disk before taking updateControl so a slow
			// upload cannot block status reads or other update actions. The read
			// deadline bounds how long a stalled client may keep the connection.
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
			defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
			uploadLocalUpdate(w, r)
			return
		}
		updateControl.Lock()
		defer updateControl.Unlock()
		state := updateState()
		if r.Method == http.MethodGet {
			jsonReply(w, state)
			return
		}
		if action == "start" && (!internal || !updateRemoteBound()) {
			http.Error(w, "远程升级仅允许已绑定并在线的设备", 403)
			return
		}
		var body struct {
			Version       string `json:"version"`
			Source        string `json:"source"`
			PackageSHA256 string `json:"packageSha256"`
		}
		if decodeJSON(w, r, &body) != nil {
			return
		}
		if body.Source != "" && body.Source != "local" {
			http.Error(w, "更新来源无效", 400)
			return
		}
		if action == "cancel" {
			if state["status"] != "downloading" && state["phase"] != "downloading" {
				http.Error(w, "仅可取消下载中的任务", 409)
				return
			}
		} else if updateBusy(state) {
			http.Error(w, "已有更新任务正在执行", 409)
			return
		}
		if action == "download" || action == "install" || action == "start" {
			if state["available"] != true || body.Version == "" || state["availableVersion"] != body.Version {
				http.Error(w, "请先检查并确认有可用的新版本", 409)
				return
			}
			if action == "install" && state["downloaded"] != true {
				http.Error(w, "请先下载并校验更新包", 409)
				return
			}
			if action == "install" && (state["source"] == "local") != (body.Source == "local") {
				http.Error(w, "更新来源已变化，请重新确认安装", 409)
				return
			}
			if action == "install" && body.Source == "local" && (len(body.PackageSHA256) != 64 || state["packageSha256"] != body.PackageSHA256) {
				http.Error(w, "本地升级包已变化，请重新确认安装", 409)
				return
			}
		}
		networkState.Lock()
		networkPending := len(networkState.pending) > 0
		networkState.Unlock()
		if networkPending && (action == "install" || action == "start") {
			http.Error(w, "网络更改正在等待确认，请完成后再更新", 409)
			return
		}
		if err := os.MkdirAll(updateDirectory, 0755); err != nil {
			http.Error(w, "无法创建更新任务目录", 500)
			return
		}
		id, err := randomHex(16)
		if err != nil {
			http.Error(w, "无法创建更新任务标识", 500)
			return
		}
		request := map[string]any{"id": id, "action": action, "version": body.Version}
		if action == "install" {
			request["source"] = body.Source
			request["packageSha256"] = body.PackageSHA256
		}
		data, _ := json.Marshal(request)
		temp, err := os.CreateTemp(updateDirectory, ".request-*")
		if err != nil {
			http.Error(w, "无法创建更新请求", 500)
			return
		}
		name := temp.Name()
		defer os.Remove(name)
		if _, err = temp.Write(data); err == nil {
			err = temp.Sync()
		}
		closeErr := temp.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(name, filepath.Join(updateDirectory, "request.json"))
		}
		if err != nil {
			http.Error(w, "无法保存更新请求", 500)
			return
		}
		if action != "cancel" {
			if err = updateStarter(); err != nil {
				http.Error(w, err.Error(), 503)
				return
			}
			updateControl.pendingID, updateControl.queuedAt = id, time.Now()
		}
		jsonReply(w, map[string]any{"id": id, "accepted": true, "status": "queued"})
	})
	mux.HandleFunc("/api/v1/terminal/updates", handler)
	mux.HandleFunc("/api/v1/terminal/updates/", handler)
}
