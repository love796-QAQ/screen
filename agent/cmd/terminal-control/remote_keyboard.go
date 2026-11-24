package main

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"time"
)

var capsLockIndicator = regexp.MustCompile(`\bCaps Lock:\s+(on|off)\b`)
var readRemoteCapsLock = remoteCapsLock

func remoteCapsLock(ctx context.Context) (bool, error) {
	cmd := exec.CommandContext(ctx, "xset", "q")
	cmd.Env = append(remoteXEnvironment(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	match := capsLockIndicator.FindSubmatch(out)
	if len(match) != 2 {
		return false, errors.New("missing Caps Lock indicator")
	}
	return string(match[1]) == "on", nil
}

func remoteKeyboardState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	capsLock, err := readRemoteCapsLock(ctx)
	if err != nil {
		http.Error(w, "无法读取远程键盘状态", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, map[string]bool{"capsLock": capsLock})
}

func syncRemoteCapsLock(ctx context.Context, desired bool) error {
	actual, err := readRemoteCapsLock(ctx)
	if err != nil || actual == desired {
		return err
	}
	_, err = remoteInputExec(ctx, []string{"key", "Caps_Lock"})
	return err
}
