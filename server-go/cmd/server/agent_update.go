package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// The authenticated socket advertises support. Older agents never receive
// an update command. The agent independently verifies the published package.
func (a *app) adminAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	id := r.URL.Query().Get("gateway")
	if id == "" {
		http.Error(w, "请选择网关", 400)
		return
	}
	g, e := a.loadGateway(r.Context(), id)
	if e != nil || g == nil || g.CanteenID == nil || g.Status != "online" {
		http.Error(w, "网关尚未绑定或离线", 409)
		return
	}
	a.mu.RLock()
	c := a.conns[id]
	if c == nil {
		a.mu.RUnlock()
		http.Error(w, "网关尚未连接", 409)
		return
	}
	arch, current, result := c.updateArch, c.updateVersion, c.updateResult
	a.mu.RUnlock()
	supported := arch == "amd64" || arch == "arm64"
	var release updateRelease
	if supported {
		data, err := os.ReadFile(filepath.Join(updateStore(), updatePublicationName(arch, "agent")))
		if err != nil && !os.IsNotExist(err) {
			http.Error(w, "读取发布信息失败", 503)
			return
		}
		if err == nil && (json.Unmarshal(data, &release) != nil || release.Manifest.Arch != arch || release.Manifest.Profile != "agent" || !updateIDPattern.MatchString(release.ID)) {
			http.Error(w, "网关发布信息无效", 503)
			return
		}
	}
	available := release.ID != "" && updateIsNewer(release.Manifest.Version, current)
	if min := release.Manifest.MinVersion; min != "" {
		cmp, err := updateCompare(current, min)
		available = available && err == nil && cmp >= 0
	}
	switch r.Method {
	case "GET":
		jsonOut(w, map[string]any{"supported": supported, "arch": arch, "version": current, "available": available, "id": release.ID, "latest": release.Manifest.Version, "result": result})
	case "POST":
		var input struct{ ID string }
		if !decodeManagementJSON(w, r, &input) {
			return
		}
		if !available || input.ID != release.ID || result == "running" {
			http.Error(w, "版本已变更或正在更新，请刷新", 409)
			return
		}
		if writeJSONAgent(c, map[string]string{"type": "AGENT_UPDATE", "packageId": release.ID}) != nil {
			http.Error(w, "网关连接已失效", 409)
			return
		}
		a.auditUpdate(r, "agent_update_requested", "success", id+" "+current+" -> "+release.Manifest.Version)
		jsonOut(w, map[string]bool{"queued": true})
	default:
		http.Error(w, "method", 405)
	}
}
