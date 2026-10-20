package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"reflect"
	"testing"
	"time"
)

func TestDesktopInputTrackerFragmentationAndRelease(t *testing.T) {
	tracker := newDesktopInputTracker()
	calls := [][]string{}
	tracker.exec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}
	hello := []byte("RFB 003.008\n")
	if err := tracker.feed(hello[:5]); err != nil {
		t.Fatal(err)
	}
	if err := tracker.feed(append(append([]byte(nil), hello[5:]...), 1, 1)); err != nil {
		t.Fatal(err)
	}
	key := []byte{4, 1, 0, 0, 0, 0, 0, 0x61}
	if err := tracker.feed(key[:3]); err != nil {
		t.Fatal(err)
	}
	coalesced := append(append([]byte(nil), key[3:]...), []byte{5, 5, 0, 50, 0, 60}...)
	if err := tracker.feed(coalesced); err != nil {
		t.Fatal(err)
	}
	if !tracker.keys[0x61] || tracker.buttons != 5 || tracker.lastX != 50 || tracker.lastY != 60 {
		t.Fatalf("tracked state keys=%v mask=%d point=%d,%d", tracker.keys, tracker.buttons, tracker.lastX, tracker.lastY)
	}
	if err := tracker.release(); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"mouseup", "1", "mouseup", "3", "keyup", "--delay", "0", "0x61"}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("release commands=%v, want %v", calls, want)
	}
	if len(tracker.keys) != 0 || tracker.buttons != 0 {
		t.Fatal("release did not clear tracked state")
	}
	if err := tracker.feed([]byte{4, 1, 0, 0, 0, 0, 0, 0x62}); err == nil {
		t.Fatal("accepted input after release")
	}
}

func TestDesktopInputTrackerSupportedMessagesAndBounds(t *testing.T) {
	tracker := newDesktopInputTracker()
	if err := tracker.feed([]byte("RFB 003.008\n\x01\x01")); err != nil {
		t.Fatal(err)
	}
	setPixel := make([]byte, 20)
	setPixel[0] = 0
	setEnc := []byte{2, 0, 0, 1, 0, 0, 0, 1}
	update := []byte{3, 0, 0, 0, 0, 0, 0, 0, 0, 1}
	cut := []byte{6, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'}
	continuous := []byte{150, 1, 0, 0, 0, 0, 0, 1, 0, 1}
	fence := []byte{248, 0, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'}
	xvp := []byte{250, 0, 0, 0}
	setSize := []byte{251, 0, 0, 1, 0, 1, 0, 0}
	qemu := []byte{255, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}
	all := append(setPixel, setEnc...)
	all = append(all, update...)
	all = append(all, cut...)
	all = append(all, continuous...)
	all = append(all, fence...)
	all = append(all, xvp...)
	all = append(all, setSize...)
	all = append(all, qemu...)
	if err := tracker.feed(all); err != nil {
		t.Fatalf("supported client message rejected: %v", err)
	}
	// Variable-size headers may be split across websocket frames at any byte.
	for _, msg := range [][]byte{setEnc, cut, fence, setSize, qemu} {
		tr := newDesktopInputTracker()
		if err := tr.feed([]byte("RFB 003.008\n\x01\x01")); err != nil {
			t.Fatal(err)
		}
		for _, one := range msg {
			if err := tr.feed([]byte{one}); err != nil {
				t.Fatalf("fragmented message %v: %v", msg, err)
			}
		}
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{{"version", []byte("RFB 003.007\n\x01\x01")}, {"security", []byte("RFB 003.008\n\x02\x01")}, {"type", []byte("RFB 003.008\n\x01\x01\x09")}, {"clipboard", append([]byte("RFB 003.008\n\x01\x01"), []byte{6, 0, 0, 0, 0x80, 0, 0, 0}...)}} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newDesktopInputTracker()
			if err := tr.feed(tc.data); err == nil {
				t.Fatalf("accepted malformed input %v", tc.data)
			}
		})
	}
	tooManyEncodings := []byte("RFB 003.008\n\x01\x01\x02\x00\x04\x01")
	if err := newDesktopInputTracker().feed(tooManyEncodings); err == nil {
		t.Fatal("accepted more than 1024 encodings")
	}
	large := make([]byte, desktopInputMaxMessage+1)
	if err := tracker.feed(large); err == nil {
		t.Fatal("accepted oversized pending data")
	}
}

func TestDesktopInputTrackerTracksExtendedKeyEvents(t *testing.T) {
	tracker := newDesktopInputTracker()
	calls := [][]string{}
	tracker.exec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}
	if err := tracker.feed([]byte("RFB 003.008\n\x01\x01")); err != nil {
		t.Fatal(err)
	}
	msg := make([]byte, 12)
	msg[0] = 255
	msg[1] = 0
	binary.BigEndian.PutUint16(msg[2:4], 1)
	binary.BigEndian.PutUint32(msg[4:8], 0xffe3)
	binary.BigEndian.PutUint32(msg[8:12], 29)
	if err := tracker.feed(msg); err != nil {
		t.Fatal(err)
	}
	if !tracker.keys[0xffe3] {
		t.Fatal(fmt.Sprintf("extended keysym not tracked: %v", tracker.keys))
	}
	// QEMU extended events carry down in the 16-bit field at bytes 2:4.
	binary.BigEndian.PutUint16(msg[2:4], 0)
	if err := tracker.feed(msg); err != nil {
		t.Fatal(err)
	}
	if tracker.keys[0xffe3] {
		t.Fatal("extended key-up left keysym held")
	}
	if err := tracker.release(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(calls, [][]string{{"keyup", "--delay", "0", "0xffe3"}}) {
		t.Fatalf("QEMU key-up was forgotten by conservative cleanup: %v", calls)
	}
	badSubtype := append([]byte(nil), msg...)
	badSubtype[1] = 1
	tr := newDesktopInputTracker()
	_ = tr.feed([]byte("RFB 003.008\n\x01\x01"))
	if err := tr.feed(badSubtype); err == nil {
		t.Fatal("accepted unsupported QEMU extended-key subtype")
	}
}

func TestDesktopInputTrackerRetainsUncertainWriteReleases(t *testing.T) {
	tracker := newDesktopInputTracker()
	if err := tracker.feed([]byte("RFB 003.008\n\x01\x01")); err != nil {
		t.Fatal(err)
	}
	calls := [][]string{}
	tracker.exec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}
	keyDown := []byte{4, 1, 0, 0, 0, 0, 0, 0x61}
	keyUp := append([]byte(nil), keyDown...)
	keyUp[1] = 0
	if err := tracker.feed(keyDown); err != nil {
		t.Fatal(err)
	}
	if err := tracker.feed(keyUp); err != nil {
		t.Fatal(err)
	}
	if err := tracker.feed([]byte{5, 1, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := tracker.feed([]byte{5, 0, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := tracker.release(); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"mouseup", "1", "keyup", "--delay", "0", "0x61"}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("uncertain state cleanup=%v, want %v", calls, want)
	}
}

func TestDesktopInputTrackerBatchReleaseRetainsFailedState(t *testing.T) {
	tracker := newDesktopInputTracker()
	tracker.keys = map[uint32]bool{0x62: true, 0x61: true}
	tracker.pressedKeys = map[uint32]bool{0x62: true, 0x61: true}
	tracker.buttons, tracker.pressedButtons = 5, 5
	calls := [][]string{}
	tracker.exec = func(_ context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(calls) == 1 {
			return nil, fmt.Errorf("partial cleanup failure")
		}
		return nil, nil
	}
	if err := tracker.release(); err == nil {
		t.Fatal("failed batch reported success")
	}
	if len(tracker.keys) != 2 || len(tracker.pressedKeys) != 2 || tracker.buttons != 5 || tracker.pressedButtons != 5 {
		t.Fatal("failed batch discarded ownership")
	}
	if err := tracker.release(); err != nil {
		t.Fatal(err)
	}
	want := []string{"mouseup", "1", "mouseup", "3", "keyup", "--delay", "0", "0x61", "0x62"}
	if !reflect.DeepEqual(calls, [][]string{want, want}) {
		t.Fatalf("batch retry=%v", calls)
	}
	if len(tracker.pressedKeys) != 0 || tracker.pressedButtons != 0 {
		t.Fatal("successful retry retained ownership")
	}
	if err := tracker.release(); err != nil || len(calls) != 2 {
		t.Fatalf("empty cleanup executed a command: %v %v", calls, err)
	}
}

func TestRemoteBatchReleaseInXvfb(t *testing.T) {
	for _, tool := range []string{"xvfb-run", "xdotool", "xev"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	script := `log=$(mktemp); xev -event button -event keyboard -geometry 200x200+10+10 >"$log" 2>&1 & p=$!; trap 'kill "$p" 2>/dev/null; wait "$p" 2>/dev/null; rm -f "$log"' EXIT; sleep .25; window=$(xdotool search --onlyvisible --name . | head -1); xdotool windowfocus --sync "$window" mousemove 50 50 mousedown 1 mousedown 3 keydown --delay 0 ctrl shift a b || exit; sleep .1; xdotool "$@" || exit; sleep .15; cat "$log"; test "$(grep -c 'ButtonRelease event' "$log")" -eq 2 && test "$(grep -c 'KeyRelease event' "$log")" -eq 4`
	args := []string{"-a", "sh", "-c", script, "batch-release"}
	args = append(args, remoteInputReleaseArgs([]int{3, 1}, []string{"shift", "b", "ctrl", "a"})...)
	if out, err := exec.CommandContext(ctx, "xvfb-run", args...).CombinedOutput(); err != nil {
		t.Fatalf("real multi-button/key cleanup failed: %v: %s", err, out)
	}
}
