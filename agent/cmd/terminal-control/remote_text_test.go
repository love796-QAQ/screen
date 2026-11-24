package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestRemoteTextChecksOwnerAndClipboardBeforeSendingKeys(t *testing.T) {
	oldPrepare, oldExec, oldOwner := prepareRemoteClipboard, remoteInputExec, desktopInputOwner
	t.Cleanup(func() {
		prepareRemoteClipboard, remoteInputExec, desktopInputOwner = oldPrepare, oldExec, oldOwner
		desktopActive.Store(false)
		inputRequests.Delete("ffffeeee-0000-4000-8000-000000000001")
	})
	const owner = "3955dca3-89d5-4db8-bbe7-210a43f99a68"
	desktopInputOwner = owner
	desktopActive.Store(true)
	var commands [][]string
	fail := true
	prepareRemoteClipboard = func(_ context.Context, text string) error {
		if text != "fixture text" {
			t.Fatalf("unexpected clipboard content")
		}
		if fail {
			return errors.New("clipboard failed")
		}
		return nil
	}
	remoteInputExec = func(_ context.Context, args []string) ([]byte, error) {
		commands = append(commands, args)
		return nil, nil
	}
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/terminal/input", strings.NewReader(body))
		r.Header.Set("Idempotency-Key", "ffffeeee-0000-4000-8000-000000000001")
		w := httptest.NewRecorder()
		(&service{}).input(w, r)
		return w
	}
	if got := post(`{"action":"clear"}`); got.Code != 409 || len(commands) != 0 {
		t.Fatalf("clear without ownership sent commands: %v %v", got, commands)
	}
	paste := `{"text":"fixture text","session":"` + owner + `"}`
	if got := post(paste); got.Code != 503 || len(commands) != 0 {
		t.Fatalf("failed clipboard still sent keys: %v %v", got, commands)
	}
	fail = false
	if got := post(paste); got.Code != 200 || !reflect.DeepEqual(commands, [][]string{{"key", "--clearmodifiers", "ctrl+v"}}) {
		t.Fatalf("paste by owner did not send one shortcut: %v %v", got, commands)
	}
}
