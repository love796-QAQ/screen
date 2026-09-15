package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// eofOnCloseConn converts net.Pipe's local close error into the normal EOF
// expected by net/http when the target has completed a response.
type eofOnCloseConn struct{ net.Conn }

func (c eofOnCloseConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
		// Readers may legally return their final bytes together with a close
		// error. Deliver those bytes first; report EOF on the next read.
		if n > 0 {
			return n, nil
		}
		return 0, io.EOF
	}
	return n, err
}

// dialSessionTarget returns a real byte stream over the existing Agent
// connection. No local HTTP listener, bootstrap token, or second login is used.
func (a *app) dialSessionTarget(ctx context.Context, s *remoteSession) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := newAgentStreamID()
	if err != nil {
		return nil, err
	}
	local, remote := net.Pipe()
	streamCtx, cancel := context.WithCancel(ctx)
	// A Web response can arrive in many 32 KiB frames while the HTTP client is
	// temporarily busy parsing it. Keep a bounded per-stream backlog instead of
	// tearing down an otherwise healthy device response after 16 frames.
	messages := make(chan tunnelMessage, 256)
	cc := &clientConn{receive: func(m tunnelMessage) error {
		select {
		case <-streamCtx.Done():
			return streamCtx.Err()
		case messages <- m:
			return nil
		default:
			// A stalled consumer must not block unrelated multiplexed streams.
			cancel()
			return errors.New("tunnel receive buffer exhausted")
		}
	}}
	a.mu.Lock()
	ac := a.conns[s.GatewayID]
	if ac == nil {
		a.mu.Unlock()
		cancel()
		local.Close()
		remote.Close()
		return nil, errors.New("gateway offline")
	}
	b := &streamBridge{client: cc, agent: ac, gatewayID: s.GatewayID, clientStreamID: id, agentStreamID: id}
	key := streamKey(s.GatewayID, id)
	if a.streams == nil {
		a.streams = make(map[string]*streamBridge)
	}
	a.streams[key] = b
	a.mu.Unlock()
	var once sync.Once
	var openMu sync.Mutex
	finish := func() {
		once.Do(func() {
			local.Close()
			remote.Close()
			cancel()
			openMu.Lock()
			defer openMu.Unlock()
			if a.removeBridge(key, b) {
				_ = writeJSONAgent(ac, tunnelMessage{Type: "CLOSE", GatewayID: s.GatewayID, StreamID: id})
			}
		})
	}
	openMu.Lock()
	context.AfterFunc(streamCtx, finish)
	err = streamCtx.Err()
	if err == nil {
		err = writeJSONAgent(ac, tunnelMessage{Type: "OPEN", GatewayID: s.GatewayID, StreamID: id, Host: s.Host, Port: s.Port, TargetType: s.TargetType})
	}
	openMu.Unlock()
	if err != nil {
		finish()
		return nil, err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-streamCtx.Done():
		err = streamCtx.Err()
	case <-timer.C:
		err = errors.New("target connection timed out")
	case opened := <-messages:
		if opened.Type != "OPEN_OK" {
			if opened.Error != "" {
				err = fmt.Errorf("target connection failed: %s", opened.Error)
			} else {
				err = errors.New("target connection failed")
			}
		}
	}
	if err != nil {
		finish()
		return nil, err
	}
	if err = streamCtx.Err(); err != nil {
		finish()
		return nil, err
	}
	go func() {
		defer finish()
		buf := make([]byte, 32<<10)
		for {
			n, err := remote.Read(buf)
			if n > 0 {
				if writeAgentData(ac, s.GatewayID, id, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-streamCtx.Done():
				return
			case m := <-messages:
				if m.Type == "CLOSE" || m.Type == "OPEN_ERROR" || m.Type == "ERROR" {
					// The target has finished its response. Close only the Pipe peer that
					// feeds the HTTP reader, so it observes EOF rather than a local
					// ErrClosedPipe while ReverseProxy is copying the response body.
					_ = remote.Close()
					return
				}
				if m.Type != "DATA" {
					continue
				}
				if _, err := remote.Write(m.Bytes); err != nil && err != io.EOF {
					return
				}
			}
		}
	}()
	return eofOnCloseConn{local}, nil
}
