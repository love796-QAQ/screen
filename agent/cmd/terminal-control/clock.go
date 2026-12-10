package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var clockMu sync.Mutex
var clockCommand = runClockCommand
var clockNTPSyncFile = "/run/systemd/timesync/synchronized"

type clockStatus struct {
	UnixMillis      int64  `json:"unixMillis"`
	Timezone        string `json:"timezone"`
	NTPEnabled      bool   `json:"ntpEnabled"`
	NTPSynchronized bool   `json:"ntpSynchronized"`
	NTPServer       string `json:"ntpServer"`
	// These fields describe the server selected by timesyncd. The kernel
	// synchronization flag does not prove that this server has responded.
	NTPServerName    string `json:"ntpServerName"`
	NTPServerAddress string `json:"ntpServerAddress"`
}

func runClockCommand(ctx context.Context, program string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, program, args...).Output()
}

func readClockStatus(ctx context.Context) (clockStatus, error) {
	output, err := clockCommand(ctx, "/usr/bin/timedatectl", "--no-pager", "show", "-p", "Timezone", "-p", "NTP", "-p", "NTPSynchronized")
	status := clockStatus{UnixMillis: time.Now().UnixMilli()}
	if err != nil {
		return status, err
	}
	ntpKnown := false
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "Timezone":
			status.Timezone = strings.TrimSpace(value)
		case "NTP":
			ntpKnown = strings.TrimSpace(value) == "yes" || strings.TrimSpace(value) == "no"
			status.NTPEnabled = strings.TrimSpace(value) == "yes"
		case "NTPSynchronized":
			status.NTPSynchronized = strings.TrimSpace(value) == "yes"
		}
	}
	if !ntpKnown {
		return status, errors.New("NTP service state unavailable")
	}
	if servers, err := clockCommand(ctx, "/usr/bin/timedatectl", "--no-pager", "show-timesync", "-p", "SystemNTPServers", "-p", "ServerName", "-p", "ServerAddress"); err == nil {
		for _, line := range strings.Split(string(servers), "\n") {
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "SystemNTPServers":
				status.NTPServer = strings.TrimSpace(value)
			case "ServerName":
				status.NTPServerName = strings.TrimSpace(value)
			case "ServerAddress":
				status.NTPServerAddress = strings.TrimSpace(value)
			}
		}
	}
	if status.NTPServer == "" {
		if config, err := clockCommand(ctx, "/usr/bin/systemd-analyze", "--no-pager", "cat-config", "systemd/timesyncd.conf"); err == nil {
			status.NTPServer = configuredNTPServers(string(config))
		}
	}
	return status, nil
}

// cat-config emits the main file and effective drop-ins in application order.
// NTP= appends to the list unless the assignment is empty, which clears it.
func configuredNTPServers(config string) string {
	var servers []string
	var continued string
	inTimeSection := false
	for _, raw := range strings.Split(config, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "# /") && continued == "" {
			inTimeSection = false
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		line = continued + line
		if prefix, ok := strings.CutSuffix(line, "\\"); ok {
			continued = prefix + " "
			continue
		}
		continued = ""
		if strings.HasPrefix(line, "[") {
			inTimeSection = line == "[Time]"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !inTimeSection || !ok || strings.TrimSpace(key) != "NTP" {
			continue
		}
		if fields := strings.Fields(value); len(fields) == 0 {
			servers = nil
		} else {
			servers = append(servers, fields...)
		}
	}
	return strings.Join(servers, " ")
}

func saveNTPServer(w http.ResponseWriter, ctx context.Context, server string) {
	payload, _ := json.Marshal(map[string]string{"server": server})
	response, err := maintenanceRequest(ctx, http.MethodPost, "/ntp-server", payload)
	if err != nil {
		http.Error(w, "无法连接校时配置服务", http.StatusServiceUnavailable)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
		http.Error(w, strings.TrimSpace(string(message)), response.StatusCode)
		return
	}
	status, err := readClockStatus(ctx)
	if err != nil {
		http.Error(w, "服务器已保存，暂时无法读取同步状态", http.StatusServiceUnavailable)
		return
	}
	status.NTPServer = server
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, status)
}

func timedateCall(ctx context.Context, method, signature string, args ...string) error {
	call := []string{"--system", "call", "org.freedesktop.timedate1", "/org/freedesktop/timedate1", "org.freedesktop.timedate1", method, signature}
	_, err := clockCommand(ctx, "/usr/bin/busctl", append(call, args...)...)
	return err
}

func restoreAutomaticNTP() error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return timedateCall(ctx, "SetNTP", "bb", "true", "false")
}

func ntpSyncStamp() (time.Time, error) {
	info, err := os.Stat(clockNTPSyncFile)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

func restartAutomaticNTP(ctx context.Context) (time.Time, error) {
	status, err := readClockStatus(ctx)
	if err != nil {
		return time.Time{}, errors.New("无法读取自动校时状态")
	}
	if !status.NTPEnabled {
		return time.Time{}, errors.New("自动校时未启用，无法发起 NTP 重试")
	}
	pauseErr := timedateCall(ctx, "SetNTP", "bb", "false", "false")
	// timesyncd touches this file only after a successful server exchange.
	// Read the old stamp while the service is stopped so it cannot be mistaken for this retry.
	stamp, stampErr := ntpSyncStamp()
	if restoreAutomaticNTP() != nil {
		return time.Time{}, errors.New("未能恢复自动校时，请检查 NTP 服务")
	}
	if pauseErr != nil {
		return time.Time{}, errors.New("无法重新启动本次 NTP 同步，请稍后重试")
	}
	if stampErr != nil {
		return time.Time{}, errors.New("已发起 NTP 同步，但无法读取同步结果")
	}
	return stamp, nil
}

func waitForNTPSync(ctx context.Context, previous time.Time) (clockStatus, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		stamp, err := ntpSyncStamp()
		if err != nil {
			return clockStatus{}, err
		}
		if !stamp.IsZero() && !stamp.Equal(previous) {
			status, err := readClockStatus(ctx)
			if err == nil && status.NTPEnabled && status.NTPSynchronized {
				return status, nil
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}
	return clockStatus{}, ctx.Err()
}

func (s *service) clock(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if r.Method == http.MethodGet {
		status, err := readClockStatus(ctx)
		if err != nil {
			http.Error(w, "无法读取设备校时状态", http.StatusServiceUnavailable)
			return
		}
		jsonReply(w, status)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	received := time.Now()
	var body struct {
		UnixMillis int64  `json:"unixMillis"`
		Source     string `json:"source,omitempty"`
		NTPServer  string `json:"ntpServer,omitempty"`
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	// Never validate against the device clock: repairing a large offset is the point.
	retryNTP := body.Source == "ntp"
	setNTPServer := body.Source == "ntp-server"
	if (body.Source != "" && !retryNTP && !setNTPServer) ||
		((retryNTP || setNTPServer) && body.UnixMillis != 0) ||
		(!setNTPServer && body.NTPServer != "") {
		http.Error(w, "校时来源无效", http.StatusBadRequest)
		return
	}
	if !retryNTP && !setNTPServer && (body.UnixMillis < 946684800000 || body.UnixMillis >= 4102444800000) {
		http.Error(w, "当前手机或电脑时间无效，请先检查其系统时间", http.StatusBadRequest)
		return
	}
	if !clockMu.TryLock() {
		http.Error(w, "正在同步设备时间，请稍后再试", http.StatusConflict)
		return
	}
	defer clockMu.Unlock()
	if setNTPServer {
		saveNTPServer(w, ctx, strings.TrimSpace(body.NTPServer))
		return
	}
	// Do not jump the wall clock halfway through a network rollback transaction.
	networkState.Lock()
	loadNetworkPendingLocked()
	if len(networkState.pending) != 0 {
		networkState.Unlock()
		http.Error(w, "请先等待网络连接完成，或确认、恢复待处理的网络参数，再同步时间", http.StatusConflict)
		return
	}
	if retryNTP {
		previous, err := restartAutomaticNTP(ctx)
		networkState.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		waitCtx, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		status, err := waitForNTPSync(waitCtx, previous)
		if errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "本次等待 NTP 同步超时。请检查终端是否联网，自动校时会继续尝试。", http.StatusGatewayTimeout)
			return
		}
		if err != nil {
			http.Error(w, "无法读取本次 NTP 同步结果", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonReply(w, status)
		return
	}
	defer networkState.Unlock()
	status, err := readClockStatus(ctx)
	if err != nil {
		http.Error(w, "无法读取自动校时状态，未修改设备时间", http.StatusServiceUnavailable)
		return
	}
	if status.NTPEnabled {
		if err = timedateCall(ctx, "SetNTP", "bb", "false", "false"); err != nil {
			// A timed-out D-Bus call might already have paused the service.
			if restoreAutomaticNTP() != nil {
				http.Error(w, "暂停自动校时失败，且未能恢复原设置；未修改设备时间", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, "无法暂停自动校时，未修改设备时间", http.StatusServiceUnavailable)
			return
		}
	}
	target := time.UnixMilli(body.UnixMillis).Add(time.Since(received)).UnixMicro()
	setErr := timedateCall(ctx, "SetTime", "xbb", strconv.FormatInt(target, 10), "false", "false")
	if status.NTPEnabled {
		// Restore automatic NTP even if the request disconnects or SetTime fails.
		err = restoreAutomaticNTP()
		if err != nil {
			message := "时间已设置，但恢复自动校时失败，请检查校时服务"
			if setErr != nil {
				message = "时间同步失败，且未能恢复自动校时，请检查校时服务"
			}
			http.Error(w, message, http.StatusServiceUnavailable)
			return
		}
	}
	if setErr != nil {
		http.Error(w, "无法设置设备时间，请检查校时权限与服务", http.StatusServiceUnavailable)
		return
	}
	status.UnixMillis = time.Now().UnixMilli()
	status.NTPSynchronized = false // Manual adjustment is not proof of NTP synchronization.
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, status)
}

// Keep a distinct permission gate: this changes system time, not terminal input.
func clockPermission(path, method string) string {
	if path != "/api/v1/terminal/time" {
		return ""
	}
	switch method {
	case http.MethodGet:
		return "terminal.read"
	case http.MethodPost:
		return "terminal.manage"
	default:
		return ""
	}
}
