package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClockPermissionsAndSameOrigin(t *testing.T) {
	path := "/api/v1/terminal/time"
	for _, test := range []struct {
		action, method string
		allowed        bool
	}{
		{"terminal.read", http.MethodGet, true}, {"terminal.manage", http.MethodGet, true},
		{"terminal.manage", http.MethodPost, true}, {"terminal.read", http.MethodPost, false},
		{"terminal.input", http.MethodPost, false}, {"terminal.manage", http.MethodDelete, false},
	} {
		if got := internalPermissionAllowed(test.action, path, test.method); got != test.allowed {
			t.Fatalf("%s %s: %v", test.action, test.method, got)
		}
	}
	request := httptest.NewRequest(http.MethodPost, "http://192.168.1.86"+path, strings.NewReader(`{"unixMillis":1800000000000}`))
	request.Header.Set("Origin", "http://elsewhere.invalid")
	response := httptest.NewRecorder()
	(&service{}).auth(false, func(http.ResponseWriter, *http.Request) { t.Fatal("cross-origin clock write reached handler") })(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatal(response.Code)
	}
}

func TestClockReadsEffectiveNTPConfigurationWhenServiceIsStopped(t *testing.T) {
	oldCommand := clockCommand
	t.Cleanup(func() { clockCommand = oldCommand })
	clockCommand = func(_ context.Context, program string, args ...string) ([]byte, error) {
		switch {
		case program == "/usr/bin/timedatectl" && args[1] == "show":
			return []byte("Timezone=Asia/Shanghai\nNTP=no\nNTPSynchronized=no\n"), nil
		case program == "/usr/bin/timedatectl":
			return nil, errors.New("timesyncd is stopped")
		case program == "/usr/bin/systemd-analyze":
			return []byte("# /etc/systemd/timesyncd.conf\n[Time]\nNTP=ntp.aliyun.com\n"), nil
		default:
			t.Fatalf("unexpected command: %s %v", program, args)
			return nil, nil
		}
	}
	status, err := readClockStatus(context.Background())
	if err != nil || status.NTPEnabled || status.NTPServer != "ntp.aliyun.com" || status.NTPServerName != "" {
		t.Fatalf("got %+v, %v", status, err)
	}
}

func TestConfiguredNTPServersHonorsDropInOrderAndReset(t *testing.T) {
	config := "# /etc/systemd/timesyncd.conf\n[Time]\nNTP=ntp.aliyun.com\n" +
		"# /etc/systemd/timesyncd.conf.d/10-extra.conf\n[Time]\nNTP=ntp.example.org\n" +
		"# /etc/systemd/timesyncd.conf.d/99-screen-ntp.conf\n[Time]\nNTP=\nNTP=172.21.96.8 \\\n# comment\n 172.21.96.9\n" +
		"[Other]\nNTP=ignored.example.org\n"
	if got := configuredNTPServers(config); got != "172.21.96.8 172.21.96.9" {
		t.Fatalf("got %q", got)
	}
}

func TestClockSyncRestoresNTPAndUsesBrowserEpoch(t *testing.T) {
	for _, setFails := range []bool{false, true} {
		t.Run(strconv.FormatBool(setFails), func(t *testing.T) {
			oldCommand, oldFile := clockCommand, networkPendingFile
			oldPending := networkState.pending
			t.Cleanup(func() { clockCommand = oldCommand; networkPendingFile = oldFile; networkState.pending = oldPending })
			networkPendingFile = filepath.Join(t.TempDir(), "no-pending.json")
			networkState.pending = map[string]networkPending{}
			var calls []string
			var micros int64
			clockCommand = func(_ context.Context, program string, args ...string) ([]byte, error) {
				if program == "/usr/bin/timedatectl" {
					if args[1] == "show-timesync" {
						return []byte("SystemNTPServers=172.21.96.8\nServerName=172.21.96.8\nServerAddress=172.21.96.8\n"), nil
					}
					return []byte("Timezone=Asia/Shanghai\nNTP=yes\nNTPSynchronized=no\n"), nil
				}
				call := strings.Join(args, " ")
				calls = append(calls, call)
				if strings.Contains(call, "SetTime") {
					var err error
					micros, err = strconv.ParseInt(args[len(args)-3], 10, 64)
					if err != nil {
						t.Fatal(err)
					}
					if setFails {
						return nil, errors.New("set failed")
					}
				}
				return nil, nil
			}
			// Deliberately far from the test machine clock, to exercise repair.
			const target int64 = 1800000000000
			response := httptest.NewRecorder()
			(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(`{"unixMillis":1800000000000}`)))
			want := http.StatusOK
			if setFails {
				want = http.StatusServiceUnavailable
			}
			if response.Code != want {
				t.Fatalf("%d: %s", response.Code, response.Body.String())
			}
			if len(calls) != 3 || !strings.HasSuffix(calls[0], "SetNTP bb false false") || !strings.HasSuffix(calls[2], "SetNTP bb true false") {
				t.Fatalf("NTP not restored: %#v", calls)
			}
			if micros < target*1000 || micros > target*1000+5000000 {
				t.Fatalf("unexpected epoch: %d", micros)
			}
			if !setFails {
				var status clockStatus
				if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
					t.Fatal(err)
				}
				if !status.NTPEnabled || status.NTPSynchronized || status.NTPServer != "172.21.96.8" || status.NTPServerAddress != "172.21.96.8" {
					t.Fatalf("misleading sync status: %#v", status)
				}
			}
		})
	}
}

func TestClockInvalidTimestampAndPendingNetworkNeverSetTime(t *testing.T) {
	oldCommand, oldFile := clockCommand, networkPendingFile
	oldPending := networkState.pending
	t.Cleanup(func() { clockCommand = oldCommand; networkPendingFile = oldFile; networkState.pending = oldPending })
	networkPendingFile = filepath.Join(t.TempDir(), "no-pending.json")
	clockCommand = func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("unexpected clock side effect")
		return nil, nil
	}
	for _, body := range []string{`{}`, `{"unixMillis":-1}`, `{"unixMillis":4102444800000}`, `{"unixMillis":"now"}`, `{"source":"ntp","unixMillis":1800000000000}`} {
		response := httptest.NewRecorder()
		(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid timestamp accepted: %s => %d", body, response.Code)
		}
	}
	networkState.pending = map[string]networkPending{"existing": {Token: "existing", ExpiresAt: time.Now().Add(time.Minute)}}
	for _, body := range []string{`{"unixMillis":1800000000000}`, `{"source":"ntp"}`} {
		response := httptest.NewRecorder()
		(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(body)))
		if response.Code != http.StatusConflict {
			t.Fatal(response.Code)
		}
	}
}

func TestClockRetryNTPRequiresNewSynchronization(t *testing.T) {
	oldCommand, oldPendingFile, oldSyncFile := clockCommand, networkPendingFile, clockNTPSyncFile
	oldPending := networkState.pending
	t.Cleanup(func() {
		clockCommand, networkPendingFile, clockNTPSyncFile = oldCommand, oldPendingFile, oldSyncFile
		networkState.pending = oldPending
	})
	dir := t.TempDir()
	networkPendingFile = filepath.Join(dir, "no-pending.json")
	clockNTPSyncFile = filepath.Join(dir, "synchronized")
	networkState.pending = map[string]networkPending{}
	if err := os.WriteFile(clockNTPSyncFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	previous, err := ntpSyncStamp()
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	clockCommand = func(_ context.Context, program string, args ...string) ([]byte, error) {
		if program == "/usr/bin/timedatectl" {
			if args[1] == "show-timesync" {
				return []byte("SystemNTPServers=172.21.96.8\n"), nil
			}
			return []byte("Timezone=Etc/UTC\nNTP=yes\nNTPSynchronized=yes\n"), nil
		}
		call := strings.Join(args, " ")
		calls = append(calls, call)
		if strings.HasSuffix(call, "SetNTP bb true false") {
			// A real synchronization may step the wall clock backwards.
			stamp := previous.Add(-time.Minute)
			return nil, os.Chtimes(clockNTPSyncFile, stamp, stamp)
		}
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err = waitForNTPSync(ctx, previous)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("old synchronization counted as a new one: %v", err)
	}
	response := httptest.NewRecorder()
	(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(`{"source":"ntp"}`)))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ntpSynchronized":true`) {
		t.Fatalf("%d: %s", response.Code, response.Body.String())
	}
	if len(calls) != 2 || !strings.HasSuffix(calls[0], "SetNTP bb false false") || !strings.HasSuffix(calls[1], "SetNTP bb true false") {
		t.Fatalf("retry used unexpected clock operations: %v", calls)
	}
}

func TestClockRestoreRunsAfterClientCancellation(t *testing.T) {
	oldCommand, oldFile := clockCommand, networkPendingFile
	oldPending := networkState.pending
	t.Cleanup(func() { clockCommand = oldCommand; networkPendingFile = oldFile; networkState.pending = oldPending })
	networkPendingFile = filepath.Join(t.TempDir(), "no-pending.json")
	networkState.pending = map[string]networkPending{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	restored := false
	clockCommand = func(callCtx context.Context, program string, args ...string) ([]byte, error) {
		if program == "/usr/bin/timedatectl" {
			return []byte("Timezone=Asia/Shanghai\nNTP=yes\nNTPSynchronized=no"), nil
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "SetTime") {
			cancel()
			return nil, context.Canceled
		}
		if strings.Contains(joined, "SetNTP bb true") {
			restored = callCtx.Err() == nil
		}
		return nil, nil
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(`{"unixMillis":1800000000000}`)).WithContext(ctx)
	(&service{}).clock(response, request)
	if !restored {
		t.Fatal("cancelled request left NTP disabled")
	}
}

func TestClockUnknownNTPStateNeverChangesTime(t *testing.T) {
	oldCommand, oldFile := clockCommand, networkPendingFile
	oldPending := networkState.pending
	t.Cleanup(func() { clockCommand = oldCommand; networkPendingFile = oldFile; networkState.pending = oldPending })
	networkPendingFile = filepath.Join(t.TempDir(), "no-pending.json")
	networkState.pending = map[string]networkPending{}
	clockCommand = func(_ context.Context, program string, _ ...string) ([]byte, error) {
		if program != "/usr/bin/timedatectl" {
			t.Fatal("changed time without knowing NTP state")
		}
		return []byte("Timezone=Asia/Shanghai\n"), nil
	}
	response := httptest.NewRecorder()
	(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(`{"unixMillis":1800000000000}`)))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatal(response.Code)
	}
}

func TestClockPauseTimeoutStillRestoresAutomaticNTP(t *testing.T) {
	oldCommand, oldFile := clockCommand, networkPendingFile
	oldPending := networkState.pending
	t.Cleanup(func() { clockCommand = oldCommand; networkPendingFile = oldFile; networkState.pending = oldPending })
	networkPendingFile = filepath.Join(t.TempDir(), "no-pending.json")
	networkState.pending = map[string]networkPending{}
	restored := false
	clockCommand = func(ctx context.Context, program string, args ...string) ([]byte, error) {
		if program == "/usr/bin/timedatectl" {
			return []byte("NTP=yes\n"), nil
		}
		call := strings.Join(args, " ")
		if strings.Contains(call, "SetTime") {
			t.Fatal("set time after uncertain NTP pause")
		}
		if strings.Contains(call, "SetNTP bb false") {
			return nil, context.DeadlineExceeded
		}
		if strings.Contains(call, "SetNTP bb true") {
			restored = ctx.Err() == nil
		}
		return nil, nil
	}
	response := httptest.NewRecorder()
	(&service{}).clock(response, httptest.NewRequest(http.MethodPost, "/api/v1/terminal/time", strings.NewReader(`{"unixMillis":1800000000000}`)))
	if response.Code != http.StatusServiceUnavailable || !restored {
		t.Fatalf("uncertain pause left NTP disabled: %d restored=%v", response.Code, restored)
	}
}
