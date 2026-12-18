package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Headscale persists the node before writing the successful response onto
// the encrypted control stream. Examine its API before forwarding each
// upstream read and discard the first one after each enrollment key is consumed.
func dropHeadscaleRegistrationResponse(t *testing.T, ctx context.Context, origin, apiKey string, count int) (string, <-chan headscaleNodeDetails) {
	t.Helper()
	upstream, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := headscaleNodeURL(origin)
	if err != nil {
		t.Fatal(err)
	}
	user := os.Getenv("TEST_HEADSCALE_REAL_LAN_ENROLL_USER_ID")
	nodes, err := readHeadscaleNodeDetails(ctx, endpoint, apiKey)
	if err != nil || user == "" {
		t.Fatalf("read isolated Headscale fault fixture: %v", err)
	}
	for _, node := range nodes {
		if node.User.ID == user {
			t.Fatal("fault fixture requires an empty enrollment user")
		}
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(upstream.Hostname(), "0"))
	if err != nil {
		t.Fatal(err)
	}

	dropped := make(chan headscaleNodeDetails, count)
	var mutex sync.Mutex
	injected := make(map[string]bool, count)
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.ModifyResponse = func(response *http.Response) error {
		if response.StatusCode != http.StatusSwitchingProtocols || response.Request.URL.Path != "/ts2021" {
			return nil
		}
		stream, ok := response.Body.(io.ReadWriteCloser)
		if !ok {
			return io.ErrUnexpectedEOF
		}
		response.Body = &registrationDropStream{
			ReadWriteCloser: stream,
			drop: func() (bool, error) {
				mutex.Lock()
				defer mutex.Unlock()
				if len(injected) == count {
					return false, nil
				}
				nodes, err := readHeadscaleNodeDetails(ctx, endpoint, apiKey)
				if err != nil {
					return false, err
				}
				for _, node := range nodes {
					if node.User.ID == user && node.PreAuthKey.ID != "" && !injected[node.PreAuthKey.ID] {
						injected[node.PreAuthKey.ID] = true
						dropped <- node
						return true, nil
					}
				}
				return false, nil
			},
		}
		return nil
	}
	server := &http.Server{Handler: proxy}
	dir := os.Getenv("TEST_HEADSCALE_REAL_LAN_DIR")
	done := make(chan error, 1)
	go func() {
		done <- server.ServeTLS(listener, filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	}()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
		if err := <-done; err != http.ErrServerClosed {
			t.Error(err)
		}
	})
	return "https://" + listener.Addr().String(), dropped
}

type registrationDropStream struct {
	io.ReadWriteCloser
	drop func() (bool, error)
}

func (s *registrationDropStream) Read(p []byte) (int, error) {
	n, err := s.ReadWriteCloser.Read(p)
	if n > 0 {
		drop, lookupErr := s.drop()
		if lookupErr != nil {
			_ = s.Close()
			return 0, lookupErr
		}
		if drop {
			_ = s.Close()
			return 0, io.ErrUnexpectedEOF
		}
	}
	return n, err
}
