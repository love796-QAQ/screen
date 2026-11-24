package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const networkManagerPath = "/org/freedesktop/NetworkManager"
const networkRecoveryWindow = 270 * time.Second

var verifyNetworkRecovery = requestMaintenanceRecovery
var errNetworkCommitUncertain = errors.New("网络配置仍在核对，请稍后查看结果")

func networkCheckpointCall(method, checkpoint string) (string, error) {
	return nmBusctl("--system", "call", "org.freedesktop.NetworkManager", networkManagerPath,
		"org.freedesktop.NetworkManager", method, "o", checkpoint)
}

func rollbackCheckpoint(p networkPending) error {
	output, err := networkCheckpointCall("CheckpointRollback", p.Checkpoint)
	if err != nil {
		return err
	}
	fields := strings.Fields(output)
	if len(fields) < 4 || fields[0] != "a{su}" {
		return fmt.Errorf("NetworkManager 没有返回逐网卡的恢复结果")
	}
	count, err := strconv.Atoi(fields[1])
	if err != nil || count != (len(fields)-2)/2 || (len(fields)-2)%2 != 0 {
		return fmt.Errorf("NetworkManager 返回了无效的恢复结果")
	}
	matched := false
	for i := 2; i < len(fields); i += 2 {
		if p.DevicePath == "" || strings.Trim(fields[i], `"`) == p.DevicePath {
			matched = true
			if fields[i+1] != "0" {
				return fmt.Errorf("NetworkManager 恢复网卡失败（代码 %s）", fields[i+1])
			}
		}
	}
	if !matched {
		return fmt.Errorf("NetworkManager 未确认目标网卡已恢复")
	}
	return nil
}

func networkHasIPv4(device string) bool {
	output, err := nmCommand("-g", "IP4.ADDRESS", "device", "show", device)
	if err == nil {
		for _, value := range nonEmptyLines(string(output)) {
			ip, _, err := net.ParseCIDR(value)
			if err == nil && ip.To4() != nil && ip.IsGlobalUnicast() {
				return true
			}
		}
	}
	return false
}

func pendingNetworkReady(p networkPending) bool {
	return networkDeviceReady(p.Device, p.Profile) && (!p.WiFi || networkHasIPv4(p.Device))
}

func wifiActivationWait(profile, mode string) int {
	if profile != "" && mode == "" {
		value, _ := nmCommand("-g", "ipv4.method", "connection", "show", "uuid", profile)
		if strings.TrimSpace(string(value)) == "manual" {
			return 25
		}
	}
	if mode == "static" {
		return 25
	}
	dhcp := 45
	if profile != "" {
		value, _ := nmCommand("-g", "ipv4.dhcp-timeout", "connection", "show", "uuid", profile)
		if seconds, err := strconv.Atoi(strings.TrimSpace(string(value))); err == nil && seconds > 0 {
			dhcp = min(seconds, 180)
		}
	}
	return dhcp + 15
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func activateNetworkRequest(ctx context.Context, req networkApplyRequest, p networkPending, wait int) error {
	command := func(args ...string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := nmContextCommand(ctx, args...)
		return err
	}
	if !p.PreserveProfile {
		var create []string
		switch {
		case p.Replaces != "":
			create = []string{"connection", "clone", "uuid", p.Replaces, p.Profile}
		case !p.WiFi && validNetworkUUID(p.PreviousProfile):
			create = []string{"connection", "clone", p.PreviousProfile, p.Profile}
		case !p.WiFi:
			create = []string{"connection", "add", "type", req.Type, "ifname", p.Device, "con-name", p.Profile, "connection.autoconnect", "no"}
		default:
			create = wifiAddArgs(req, p.Profile)
		}
		if err := command(create...); err != nil {
			return fmt.Errorf("无法准备连接配置")
		}
		modify := []string{"connection", "modify", p.Profile, "connection.autoconnect", "no"}
		if p.WiFi {
			modify = append(modify, "ipv4.may-fail", "no")
		}
		if req.Hidden {
			modify = append(modify, "802-11-wireless.hidden", "yes")
		}
		if p.Replaces != "" && req.Password != "" {
			modify = append(modify, "wifi-sec.psk", req.Password, "wifi-sec.psk-flags", "0")
		}
		if req.Mode != "" {
			modify = append(modify, ipv4Settings(req)...)
		}
		if err := command(modify...); err != nil {
			return fmt.Errorf("无法应用连接参数")
		}
	}
	if p.WiFi && p.PreserveProfile && p.PreviousProfile == p.Profile {
		// Trigger a new association even when NM still considers the same
		// profile active with an unusable lease. The checkpoint protects it.
		if err := command("--wait", "8", "device", "disconnect", p.Device); err != nil && networkDeviceReady(p.Device, p.Profile) {
			return fmt.Errorf("无法断开旧的 Wi-Fi 连接")
		}
	}
	if err := command("--wait", strconv.Itoa(wait), "connection", "up", p.Profile, "ifname", p.Device); err != nil {
		return fmt.Errorf("连接激活未完成，请检查信号、认证和地址分配")
	}
	if !p.WiFi {
		return nil
	}
	for ctx.Err() == nil {
		if pendingNetworkReady(p) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(400 * time.Millisecond):
		}
	}
	return fmt.Errorf("无线网卡未取得可用的管理 IPv4 地址")
}

func commitNetwork(p networkPending) error {
	autoconnect := "yes"
	if p.Replaces != "" && !p.AutoConfirm {
		autoconnect = p.OriginalAutoconnect
	}
	args := []string{"connection", "modify", p.Profile, "connection.autoconnect", autoconnect}
	if !p.PreserveProfile && p.Replaces == "" {
		args = append(args, "connection.autoconnect-priority", "100")
	}
	if p.Replaces != "" {
		if _, err := nmCommand("connection", "modify", "uuid", p.Replaces, "connection.autoconnect", "no"); err != nil {
			return err
		}
	}
	if _, err := nmCommand(args...); err != nil {
		restoreAutoconnect(p)
		return err
	}
	p.Committing = true
	if err := saveNetworkPendingLocked(p); err != nil {
		restoreAutoconnect(p)
		return err
	}
	if _, err := networkCheckpointCall("CheckpointDestroy", p.Checkpoint); err != nil {
		exists, checkErr := networkCheckpointExists(p.Checkpoint)
		if checkErr != nil || !exists && !pendingNetworkReady(p) {
			// NetworkManager may have accepted the destroy request before its
			// reply was lost. Keep the commit record and reconcile without rollback.
			time.AfterFunc(time.Second, func() { resumeNetworkCommit(p.Token) })
			return errNetworkCommitUncertain
		}
		if exists {
			restoreAutoconnect(p)
			p.Committing = false
			_ = saveNetworkPendingLocked(p)
			return err
		}
	}
	finishNetworkCommit(p)
	return nil
}

func finishNetworkCommit(p networkPending) {
	if p.Replaces != "" {
		// The previous UUID has been retired only after the new profile was verified.
		if _, err := nmCommand("connection", "delete", "uuid", p.Replaces); err != nil {
			log.Printf("network operation on %s: could not remove replaced profile %s", p.Device, p.Replaces)
		}
	}
	if p.UsesWiFiIPDraft {
		_ = os.Remove(wifiIPDraftPath(p.Device))
	}
}

func networkCheckpointExists(path string) (bool, error) {
	output, err := nmBusctl("--system", "get-property", "org.freedesktop.NetworkManager", networkManagerPath,
		"org.freedesktop.NetworkManager", "Checkpoints")
	if err != nil {
		return false, err
	}
	fields := strings.Fields(output)
	if len(fields) < 2 || fields[0] != "ao" {
		return false, errors.New("无效的 NetworkManager 检查点列表")
	}
	count, err := strconv.Atoi(fields[1])
	if err != nil || count != len(fields)-2 {
		return false, errors.New("无效的 NetworkManager 检查点列表")
	}
	for _, field := range fields[2:] {
		if strings.Trim(field, `"`) == path {
			return true, nil
		}
	}
	return false, nil
}

func resumeNetworkCommit(token string) {
	networkState.Lock()
	p, ok := networkState.pending[token]
	if !ok || !p.Committing || p.Restoring {
		networkState.Unlock()
		return
	}
	release, err := acquireNetworkGate()
	if err != nil {
		networkState.Unlock()
		time.AfterFunc(time.Second, func() { resumeNetworkCommit(token) })
		return
	}
	if result, ok := loadNetworkResultLocked(p.Token); ok && result.Status == "connected" {
		clearNetworkPendingLocked(p.Token)
		networkState.Unlock()
		release()
		return
	}
	exists, err := networkCheckpointExists(p.Checkpoint)
	if err != nil {
		if time.Now().Before(p.ExpiresAt) {
			time.AfterFunc(time.Second, func() { resumeNetworkCommit(token) })
		} else {
			recordUncertainNetworkCommitLocked(p)
		}
		networkState.Unlock()
		release()
		return
	}
	ready := pendingNetworkReady(p)
	if !exists {
		if ready {
			// The checkpoint is already committed. Retrying the commit could
			// touch an old profile that was removed before the process stopped.
			finishNetworkCommit(p)
			recordNetworkOutcomeLocked(p.Token, "connected", "网络配置已保存。", "")
			clearNetworkPendingLocked(p.Token)
		} else {
			recordUncertainNetworkCommitLocked(p)
		}
		networkState.Unlock()
		release()
		return
	}
	if ready && time.Now().Before(p.ExpiresAt) {
		err := commitNetwork(p)
		if err == nil {
			recordNetworkOutcomeLocked(p.Token, "connected", "网络配置已保存。", "")
			clearNetworkPendingLocked(p.Token)
		}
		if err == nil || err == errNetworkCommitUncertain {
			networkState.Unlock()
			release()
			return
		}
	}
	p = markNetworkRestoringLocked(p)
	networkState.Unlock()
	runNetworkRollback(p, "failed", "网络配置保存未完成", release)
}

func recordUncertainNetworkCommitLocked(p networkPending) {
	recordNetworkOutcomeLocked(p.Token, "unknown", "无法确认网络配置保存结果，已保留连接配置。", "")
	clearNetworkPendingLocked(p.Token)
}

func restoreAutoconnect(p networkPending) {
	if p.OriginalAutoconnect == "" {
		return
	}
	profile := p.Replaces
	if profile == "" && p.PreserveProfile {
		profile = p.Profile
	}
	if validNetworkUUID(profile) {
		_, _ = nmCommand("connection", "modify", "uuid", profile, "connection.autoconnect", p.OriginalAutoconnect)
	}
}

func maintenanceRequest(ctx context.Context, method, path string, payload []byte) (*http.Response, error) {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", networkHelperSocket)
	}}
	req, err := http.NewRequestWithContext(ctx, method, "http://maintenance"+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return (&http.Client{Transport: transport}).Do(req)
}

func hotspotDisruptionAllowed(r *http.Request) bool {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(remote); ip != nil && ip.IsLoopback() {
		return true
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || local.IP.To4() == nil {
		return false
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range interfaces {
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.Equal(local.IP) {
				kind, err := nmCommand("-g", "GENERAL.TYPE", "device", "show", iface.Name)
				if err != nil || strings.TrimSpace(string(kind)) != "ethernet" {
					return false
				}
				state, err := nmCommand("-g", "GENERAL.STATE", "device", "show", iface.Name)
				fields := strings.Fields(string(state))
				return err == nil && len(fields) > 0 && fields[0] == "100"
			}
		}
	}
	return false
}

func requestMaintenanceRecovery(p networkPending) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), networkRecoveryWindow-10*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]string{"token": p.Token})
	retryUntil := time.Now().Add(8 * time.Second)
	for {
		response, err := maintenanceRequest(ctx, http.MethodPost, "/recover", payload)
		if err == nil && response.StatusCode != http.StatusConflict {
			defer response.Body.Close()
			var state struct {
				Recovery string `json:"recovery"`
				Error    string `json:"error"`
			}
			if response.StatusCode == 200 && json.NewDecoder(io.LimitReader(response.Body, 8192)).Decode(&state) == nil {
				return state.Recovery, state.Error
			}
			return "", "维护热点服务未确认接入恢复"
		}
		if response != nil {
			response.Body.Close()
		}
		if ctx.Err() != nil || !time.Now().Before(retryUntil) {
			return "", "维护热点服务暂未确认接入恢复"
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// The pending record keeps other writers out while the maintenance daemon takes
// ownership of fallback after the Go worker releases the shared file lock.
func markNetworkRestoringLocked(p networkPending) networkPending {
	p.Restoring, p.Applying, p.activationInFlight = true, false, false
	p.ExpiresAt = time.Now().Add(networkRecoveryWindow)
	if err := saveNetworkPendingLocked(p); err != nil {
		log.Printf("network operation on %s: could not persist recovery state", p.Device)
		networkState.pending[p.Token] = p
	}
	return p
}

func finishWiFiRecovery(p networkPending, status, reason string) {
	via, failure := verifyNetworkRecovery(p)
	message := reason
	switch via {
	case "previous":
		message += "。原接入已恢复。"
	case "wifi":
		message += "。已有 Wi-Fi 接入可用。"
	case "ethernet":
		message += "。可通过有线网络访问。"
	case "hotspot":
		message += "。维护热点已恢复，可重新接入。"
	default:
		if status != "forgotten" && status != "forget_failed" {
			status = "recovery_failed"
		}
		// A restarted or older maintenance service can still pick up the fallback.
		_ = os.WriteFile(networkWiFiFailedFile, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600)
		if failure != "" {
			message += "。" + failure + "。"
		}
	}
	networkState.Lock()
	if current, ok := networkState.pending[p.Token]; ok && current.Restoring {
		recordNetworkOutcomeLocked(p.Token, status, message, via)
		clearNetworkPendingLocked(p.Token)
	}
	networkState.Unlock()
	log.Printf("network operation on %s: %s (access=%s)", p.Device, status, via)
}

func runNetworkRollback(p networkPending, status, reason string, release func()) {
	err := rollbackCheckpoint(p)
	if err == nil || !p.Committing {
		if !p.PreserveProfile && p.Profile != "" {
			_, _ = nmCommand("connection", "delete", p.Profile)
		}
		restoreAutoconnect(p)
	}
	if err != nil {
		reason += "，" + err.Error()
	}
	if p.WiFi {
		p = prepareWiFiRecovery(p, status, reason)
		release()
		finishWiFiRecovery(p, status, reason)
		return
	}
	networkState.Lock()
	if err != nil {
		status = "recovery_failed"
	}
	recordNetworkOutcomeLocked(p.Token, status, reason, "")
	clearNetworkPendingLocked(p.Token)
	networkState.Unlock()
	release()
}

func prepareWiFiRecovery(p networkPending, status, reason string) networkPending {
	networkState.Lock()
	defer networkState.Unlock()
	p.RecoveryReady, p.FinalStatus, p.FinalMessage = true, status, reason
	return markNetworkRestoringLocked(p)
}

func expireNetworkOperation(token string, deadline time.Time) {
	networkState.Lock()
	p, ok := networkState.pending[token]
	if !ok || !p.ExpiresAt.Equal(deadline) || p.RecoveryReady || p.Kind == "forget" {
		networkState.Unlock()
		return
	}
	if p.Committing && !p.Restoring {
		networkState.Unlock()
		resumeNetworkCommit(token)
		return
	}
	if p.activationInFlight && p.cancelActivation != nil {
		p.cancelActivation()
		networkState.Unlock()
		return
	}
	release, err := acquireNetworkGate()
	if err != nil {
		networkState.Unlock()
		time.AfterFunc(time.Second, func() { expireNetworkOperation(token, deadline) })
		return
	}
	p = markNetworkRestoringLocked(p)
	networkState.Unlock()
	runNetworkRollback(p, "expired", "网络确认期限已到", release)
}

func deleteSavedWiFi(profile string) error {
	_, deleteErr := nmCommand("connection", "delete", "uuid", profile)
	profiles, err := nmCommand("-g", "UUID", "connection", "show")
	if err != nil {
		return fmt.Errorf("无法核对已保存的 Wi-Fi 列表")
	}
	for _, id := range nonEmptyLines(string(profiles)) {
		if id == profile {
			if deleteErr != nil {
				return fmt.Errorf("无法删除已保存的 Wi-Fi")
			}
			return fmt.Errorf("配置仍在已保存列表中，请刷新后重试")
		}
	}
	return nil
}

func completeForget(p networkPending, release func()) {
	status, message := "forgotten", "已忘记所选 Wi-Fi"
	if err := deleteSavedWiFi(p.Profile); err != nil {
		status, message = "forget_failed", err.Error()
	}
	p = prepareWiFiRecovery(p, status, message)
	release()
	finishWiFiRecovery(p, p.FinalStatus, p.FinalMessage)
}

func resumeForget(token string) {
	networkState.Lock()
	p, ok := networkState.pending[token]
	if !ok || p.Kind != "forget" || p.RecoveryReady {
		networkState.Unlock()
		return
	}
	release, err := acquireNetworkGate()
	if err != nil {
		networkState.Unlock()
		time.AfterFunc(time.Second, func() { resumeForget(token) })
		return
	}
	networkState.Unlock()
	completeForget(p, release)
}
