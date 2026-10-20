package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"time"
)

const desktopInputMaxMessage = 1<<20 + 8

// desktopInputTracker follows the client-to-server RFB byte stream so a lost
// websocket can release only keys and buttons that this session pressed.
type desktopInputTracker struct {
	mu             sync.Mutex
	buf            []byte
	ready          bool
	closed         bool
	keys           map[uint32]bool
	pressedKeys    map[uint32]bool // conservative history for feed-before-write failures
	buttons        uint8
	pressedButtons uint8 // union of every observed nonzero button mask
	lastX          uint16
	lastY          uint16
	exec           func(context.Context, []string) ([]byte, error)
}

func newDesktopInputTracker() *desktopInputTracker {
	return &desktopInputTracker{keys: make(map[uint32]bool), pressedKeys: make(map[uint32]bool), exec: runDesktopInput}
}

func runDesktopInput(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "xdotool", args...)
	cmd.Env = desktopEnvironment()
	return cmd.CombinedOutput()
}

func (t *desktopInputTracker) feed(data []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return fmt.Errorf("RFB input tracker is closed")
	}
	if len(t.buf)+len(data) > desktopInputMaxMessage {
		return fmt.Errorf("RFB client message buffer exceeded")
	}
	t.buf = append(t.buf, data...)
	if !t.ready {
		if len(t.buf) < 14 {
			return nil
		}
		if !bytes.Equal(t.buf[:12], []byte("RFB 003.008\n")) || t.buf[12] != 1 || t.buf[13] > 1 {
			return fmt.Errorf("invalid fixed RFB handshake")
		}
		t.buf = t.buf[14:]
		t.ready = true
	}
	for len(t.buf) > 0 {
		n, err := desktopClientMessageLength(t.buf)
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
		if n < 0 || n > desktopInputMaxMessage {
			return fmt.Errorf("invalid RFB client message length")
		}
		if len(t.buf) < n {
			break
		}
		if err := t.trackMessage(t.buf[:n]); err != nil {
			return err
		}
		t.buf = t.buf[n:]
	}
	if len(t.buf) > desktopInputMaxMessage {
		return fmt.Errorf("RFB client message buffer exceeded")
	}
	return nil
}

func desktopClientMessageLength(b []byte) (int, error) {
	if len(b) < 1 {
		return 0, nil
	}
	switch b[0] {
	case 0:
		return 20, nil // SetPixelFormat
	case 2:
		if len(b) < 4 {
			return 0, nil
		}
		count := int(binary.BigEndian.Uint16(b[2:4]))
		if count > 1024 {
			return 0, fmt.Errorf("too many RFB encodings")
		}
		return 4 + count*4, nil
	case 3:
		return 10, nil // FramebufferUpdateRequest
	case 4:
		return 8, nil // KeyEvent
	case 5:
		return 6, nil // PointerEvent
	case 6:
		if len(b) < 8 {
			return 0, nil
		}
		length := int64(int32(binary.BigEndian.Uint32(b[4:8])))
		if length < 0 {
			length = -length
		}
		if length > 1<<20 {
			return 0, fmt.Errorf("RFB clipboard message too large")
		}
		return 8 + int(length), nil
	case 150:
		return 10, nil // EnableContinuousUpdates
	case 248:
		if len(b) < 9 {
			return 0, nil
		}
		return 9 + int(b[8]), nil // Fence
	case 250:
		return 4, nil // XVP
	case 251:
		if len(b) < 8 {
			return 0, nil
		}
		return 8 + int(b[6])*16, nil // SetDesktopSize
	case 255:
		if len(b) < 2 {
			return 0, nil
		}
		if b[1] != 0 {
			return 0, fmt.Errorf("unsupported QEMU extended key subtype %d", b[1])
		}
		if len(b) < 12 {
			return 0, nil
		}
		return 12, nil // QEMU ExtendedKeyEvent
	default:
		return 0, fmt.Errorf("unsupported RFB client message type %d", b[0])
	}
}

func (t *desktopInputTracker) trackMessage(b []byte) error {
	switch b[0] {
	case 4, 255:
		down := b[1] != 0
		keysym := binary.BigEndian.Uint32(b[4:8])
		if b[0] == 255 {
			flag := binary.BigEndian.Uint16(b[2:4])
			if flag > 1 {
				return fmt.Errorf("invalid QEMU extended key down flag")
			}
			down = flag != 0
		}
		if down {
			if !t.pressedKeys[keysym] && len(t.pressedKeys) >= 256 {
				return fmt.Errorf("too many held RFB keys")
			}
			t.keys[keysym] = true
			t.pressedKeys[keysym] = true
		} else {
			delete(t.keys, keysym)
		}
	case 5:
		t.buttons = b[1] // each PointerEvent contains the full button mask
		t.pressedButtons |= b[1]
		t.lastX = binary.BigEndian.Uint16(b[2:4])
		t.lastY = binary.BigEndian.Uint16(b[4:6])
	}
	return nil
}

func (t *desktopInputTracker) release() error {
	t.mu.Lock()
	t.closed = true
	keys := make([]uint32, 0, len(t.keys))
	for key := range t.pressedKeys {
		keys = append(keys, key)
	}
	buttons, run := t.pressedButtons, t.exec
	t.mu.Unlock()
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	if run == nil {
		run = remoteInputExec
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var args []string
	for button := 1; button <= 8; button++ {
		if buttons&(1<<uint(button-1)) == 0 {
			continue
		}
		args = append(args, "mouseup", strconv.Itoa(button))
	}
	if len(keys) > 0 {
		args = append(args, "keyup", "--delay", "0")
		for _, key := range keys {
			args = append(args, fmt.Sprintf("0x%x", key))
		}
	}
	if len(args) > 0 {
		if _, err := run(ctx, args); err != nil {
			return fmt.Errorf("release remote input: %w", err)
		}
	}
	t.mu.Lock()
	t.keys = make(map[uint32]bool)
	t.pressedKeys = make(map[uint32]bool)
	t.buttons = 0
	t.pressedButtons = 0
	t.mu.Unlock()
	return nil
}
