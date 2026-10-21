package main

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultNTPServer = "ntp.aliyun.com"

var clockMu sync.Mutex
var clockCommand = runClockCommand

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
		UnixMillis int64 `json:"unixMillis"`
	}
	if decodeJSON(w, r, &body) != nil {
		return
	}
	// Never validate against the device clock: repairing a large offset is the point.
	if body.UnixMillis < 946684800000 || body.UnixMillis >= 4102444800000 {
		http.Error(w, "当前手机或电脑时间无效，请先检查其系统时间", http.StatusBadRequest)
		return
	}
	clockMu.Lock()
	defer clockMu.Unlock()
	// Do not jump the wall clock halfway through a network rollback transaction.
	networkState.Lock()
	defer networkState.Unlock()
	loadNetworkPendingLocked()
	if len(networkState.pending) != 0 {
		http.Error(w, "请先等待网络连接完成，或确认、恢复待处理的网络参数，再同步时间", http.StatusConflict)
		return
	}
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
