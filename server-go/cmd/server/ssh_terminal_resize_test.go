package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestValidTerminalResize(t *testing.T) {
	for _, input := range []terminalResizeMessage{
		{Type: "resize", Cols: 120, Rows: 40},
		{Type: "resize", Cols: 20, Rows: 5},
		{Type: "resize", Cols: 500, Rows: 200},
	} {
		if !validTerminalResize(input) {
			t.Fatalf("expected valid resize: %+v", input)
		}
	}
	for _, input := range []terminalResizeMessage{
		{Type: "input", Cols: 120, Rows: 40},
		{Type: "resize", Cols: 19, Rows: 40},
		{Type: "resize", Cols: 120, Rows: 4},
		{Type: "resize", Cols: 501, Rows: 40},
		{Type: "resize", Cols: 120, Rows: 201},
	} {
		if validTerminalResize(input) {
			t.Fatalf("expected invalid resize: %+v", input)
		}
	}
}

func TestReadTerminalEventsSeparatesResizeFromInput(t *testing.T) {
	eventsReady := make(chan (<-chan terminalInputEvent), 1)
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := websocket.Upgrade(w, r, nil, 0, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		events, inputDone := readTerminalEvents(ctx, client, cancel)
		eventsReady <- events
		<-inputDone
		close(done)
	}))
	defer server.Close()
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.WriteJSON(terminalResizeMessage{Type: "resize", Cols: 120, Rows: 40}); err != nil {
		t.Fatal(err)
	}
	if err := client.WriteMessage(websocket.BinaryMessage, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	var events <-chan terminalInputEvent
	select {
	case events = <-eventsReady:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal event reader did not start")
	}
	select {
	case event := <-events:
		if event.resize == nil || event.resize.Cols != 120 || event.resize.Rows != 40 {
			t.Fatalf("unexpected resize event: %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resize event not received")
	}
	select {
	case event := <-events:
		if event.resize != nil || string(event.data) != "ls\r" {
			t.Fatalf("unexpected terminal input: %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal input not received")
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("terminal event reader did not stop")
	}
}
