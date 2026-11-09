package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultNTPServer = "ntp.aliyun.com"

var clockMu sync.Mutex
var clockCommand = runClockCommand
var clockNTPSyncFile = "/run/systemd/timesync/synchronized"

type clockStatus struct {
	UnixMillis      int64  `json:"unixMillis"`
	Timezone        string `json:"timezone"`
	NTPEnabled      bool   `json:"ntpEnabled"`
	NTPSynchronized bool   `json:"ntpSynchronized"`
	NTPServer       string `json:"ntpServer"`
}

func runClockCommand(ctx context.Context, program string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, program, args...).Output()
}

func readClockStatus(ctx context.Context) (clockStatus, error) {
	output, err := clockCommand(ctx, "/usr/bin/timedatectl", "--no-pager", "show", "-p", "Timezone", "-p", "NTP", "-p", "NTPSynchronized")
	status := clockStatus{UnixMillis: time.Now().UnixMilli(), NTPServer: defaultNTPServer}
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
	return status, nil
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
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	// Never validate against the device clock: repairing a large offset is the point.
	retryNTP := body.Source == "ntp"
	if (body.Source != "" && !retryNTP) || (retryNTP && body.UnixMillis != 0) {
		http.Error(w, "校时来源无效", http.StatusBadRequest)
		return
	}
	if !retryNTP && (body.UnixMillis < 946684800000 || body.UnixMillis >= 4102444800000) {
		http.Error(w, "当前手机或电脑时间无效，请先检查其系统时间", http.StatusBadRequest)
		return
	}
	if !clockMu.TryLock() {
		http.Error(w, "正在同步设备时间，请稍后再试", http.StatusConflict)
		return
	}
	defer clockMu.Unlock()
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
