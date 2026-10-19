package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRemotePermission(t *testing.T) {
	cases := []struct {
		path, method, want string
	}{
		{remoteScreenPath, http.MethodGet, "terminal.input"},
		{remoteInputPath, http.MethodPost, "terminal.input"},
		{remoteScreenPath, http.MethodPost, ""},
		{remoteInputPath, http.MethodGet, ""},
		{"/api/v1/terminal/remote/other", http.MethodGet, ""},
	}
	for _, tc := range cases {
		if got := remotePermission(tc.path, tc.method); got != tc.want {
			t.Errorf("remotePermission(%q, %q) = %q, want %q", tc.path, tc.method, got, tc.want)
		}
	}
}

func TestRemoteClickBounds(t *testing.T) {
	geometry := displaySize{width: 1920, height: 1080}
	got, err := remoteClickArgs(1919, 1079, geometry)
	want := []string{"mousemove", "--sync", "1919", "1079", "click", "1"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("valid click = (%v, %v), want (%v, nil)", got, err, want)
	}
	for _, point := range [][2]int{{-1, 0}, {0, -1}, {1920, 0}, {0, 1080}} {
		if _, err := remoteClickArgs(point[0], point[1], geometry); err == nil {
			t.Errorf("accepted out-of-bounds coordinate %v", point)
		}
	}
}

func TestRemoteInputArgumentsAreRestricted(t *testing.T) {
	ctx := context.Background()
	valid, err := remoteInputArgs(ctx, remoteInputRequest{Action: "key", Key: "ctrl+r"})
	if err != nil || !reflect.DeepEqual(valid, []string{"key", "--clearmodifiers", "ctrl+r"}) {
		t.Fatalf("valid key args = (%v, %v)", valid, err)
	}
	settings, err := remoteInputArgs(ctx, remoteInputRequest{Action: "key", Key: "ctrl+alt+s"})
	if err != nil || !reflect.DeepEqual(settings, []string{"key", "--clearmodifiers", "ctrl+alt+s"}) {
		t.Fatalf("settings shortcut args = (%v, %v)", settings, err)
	}
	for _, req := range []remoteInputRequest{
		{Action: "key", Key: "ctrl+alt+Delete"},
		{Action: "key", Key: "shell"},
		{Action: "scroll", Direction: "sideways", Amount: 2},
		{Action: "scroll", Direction: "down", Amount: 11},
		{Action: "run", Key: "xdotool"},
	} {
		if _, err := remoteInputArgs(ctx, req); err == nil {
			t.Errorf("accepted unsafe request %+v", req)
		}
	}
	got, err := remoteInputArgs(ctx, remoteInputRequest{Action: "scroll", Direction: "down", Amount: 3})
	want := []string{"click", "--repeat", "3", "--delay", "45", "5"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("scroll args = (%v, %v), want (%v, nil)", got, err, want)
	}
}

func TestRemoteScreenshotOutputBound(t *testing.T) {
	b := &limitedBuffer{limit: 4}
	if _, err := b.Write([]byte("jpeg")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("x")); err == nil || !b.overflow {
		t.Fatal("oversized screenshot output was not rejected")
	}
}

func TestRemoteScreenHeadersAndJPEGLimit(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{2560, 1440}, nil }
	remoteCapture = func(context.Context) ([]byte, error) { return []byte("jpeg-fixture"), nil }
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "jpeg-fixture" {
		t.Fatalf("screen response: status=%d type=%q body=%q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	if w.Header().Get("X-Screen-Width") != "2560" || w.Header().Get("X-Screen-Height") != "1440" {
		t.Fatalf("screen dimensions = %sx%s", w.Header().Get("X-Screen-Width"), w.Header().Get("X-Screen-Height"))
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}

	remoteLastScreen = time.Time{}
	remoteCapture = func(context.Context) ([]byte, error) { return make([]byte, remoteMaxJPEG+1), nil }
	w = callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("oversize JPEG status = %d, want 503", w.Code)
	}
}

func TestRemoteScreenTimeoutAndPermission(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{1920, 1080}, nil }
	remoteCapture = func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout status = %d, want 504", w.Code)
	}

	called := false
	remoteCapture = func(context.Context) ([]byte, error) { called = true; return []byte("jpeg"), nil }
	remoteLastScreen = time.Time{}
	w = callRemoteScreen(t, "terminal.manage")
	if w.Code != http.StatusForbidden || called {
		t.Fatalf("wrong permission status=%d captureCalled=%v", w.Code, called)
	}
}

func callRemoteScreen(t *testing.T, action string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	(&service{}).installRemoteHandlers(mux, true)
	req := httptest.NewRequest(http.MethodGet, remoteScreenPath, nil)
	req.Header.Set("X-Terminal-Expires", time.Now().Add(time.Minute).Format(time.RFC3339))
	req.Header.Set("X-Terminal-User", "user-id")
	req.Header.Set("X-Terminal-Gateway", "gateway-id")
	req.Header.Set("X-Terminal-Request-ID", "request-id")
	req.Header.Set("X-Terminal-Action", action)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestRemoteScreenGeometryFailurePreventsCapture(t *testing.T) {
	oldGeometry, oldCapture, oldLast := remoteGeometry, remoteCapture, remoteLastScreen
	t.Cleanup(func() { remoteGeometry, remoteCapture, remoteLastScreen = oldGeometry, oldCapture, oldLast })
	remoteGeometry = func(context.Context) (displaySize, error) { return displaySize{}, fmt.Errorf("no display") }
	called := false
	remoteCapture = func(context.Context) ([]byte, error) { called = true; return []byte("jpeg"), nil }
	remoteLastScreen = time.Time{}
	w := callRemoteScreen(t, "terminal.input")
	if w.Code != http.StatusServiceUnavailable || called || !strings.Contains(w.Body.String(), "geometry") {
		t.Fatalf("geometry failure status=%d captureCalled=%v body=%q", w.Code, called, w.Body.String())
	}
}
