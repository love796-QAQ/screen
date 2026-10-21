package main

import (
	"bytes"
	"crypto/des"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"net"
	"os"
	"time"
)

var desktopAuthDirectory = "/run/screen-terminal-control"

// The per-session credential is passed through an unlinked inherited file,
// never the command line, browser, environment, or a persistent password file.
func desktopPasswordFile(password string) (*os.File, error) {
	f, err := os.CreateTemp(desktopAuthDirectory, ".vnc-auth-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	key := []byte{23, 82, 107, 6, 35, 78, 88, 7} // LibVNCServer password-file format.
	for i := range key {
		key[i] = bits.Reverse8(key[i])
	}
	cipher, _ := des.NewCipher(key)
	plain, encrypted := make([]byte, 8), make([]byte, 8)
	copy(plain, password)
	cipher.Encrypt(encrypted, plain)
	if _, err = f.Write(encrypted); err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func desktopChallengeResponse(password string, challenge []byte) ([]byte, error) {
	if len(challenge) != 16 {
		return nil, fmt.Errorf("invalid VNC challenge")
	}
	key := make([]byte, 8)
	copy(key, password)
	for i := range key {
		key[i] = bits.Reverse8(key[i])
	}
	cipher, _ := des.NewCipher(key)
	response := make([]byte, 16)
	cipher.Encrypt(response[:8], challenge[:8])
	cipher.Encrypt(response[8:], challenge[8:])
	return response, nil
}

func authenticateDesktop(conn net.Conn, banner []byte, password string) error {
	if string(banner) != "RFB 003.008\n" {
		return fmt.Errorf("unsupported RFB version")
	}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	defer conn.SetDeadline(time.Time{})
	if _, err := conn.Write(banner); err != nil {
		return err
	}
	count := []byte{0}
	if _, err := io.ReadFull(conn, count); err != nil {
		return err
	}
	types := make([]byte, int(count[0]))
	if _, err := io.ReadFull(conn, types); err != nil {
		return err
	}
	if !bytes.Contains(types, []byte{2}) || bytes.Contains(types, []byte{1}) {
		return fmt.Errorf("VNC password authentication required")
	}
	if _, err := conn.Write([]byte{2}); err != nil {
		return err
	}
	challenge := make([]byte, 16)
	if _, err := io.ReadFull(conn, challenge); err != nil {
		return err
	}
	response, _ := desktopChallengeResponse(password, challenge)
	if _, err := conn.Write(response); err != nil {
		return err
	}
	result := make([]byte, 4)
	if _, err := io.ReadFull(conn, result); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(result) != 0 {
		return fmt.Errorf("VNC credential rejected")
	}
	return nil
}

type desktopRelayConn struct {
	net.Conn
	local, remote net.Addr
}

func (c *desktopRelayConn) LocalAddr() net.Addr  { return c.local }
func (c *desktopRelayConn) RemoteAddr() net.Addr { return c.remote }

// Browser authorization has already succeeded. Present the existing fixed RFB
// handshake to noVNC while keeping backend authentication entirely private.
// net.Pipe supplies bounded buffering, deadlines and disconnect cancellation.
func desktopAuthenticatedRelay(backend net.Conn) net.Conn {
	client, relay := net.Pipe()
	go func() {
		defer relay.Close()
		defer backend.Close()
		_ = relay.SetDeadline(time.Now().Add(8 * time.Second))
		version := make([]byte, 12)
		if _, err := io.ReadFull(relay, version); err != nil || string(version) != "RFB 003.008\n" {
			return
		}
		if _, err := relay.Write([]byte{1, 1}); err != nil {
			return
		}
		choice := []byte{0}
		if _, err := io.ReadFull(relay, choice); err != nil || choice[0] != 1 {
			return
		}
		if _, err := relay.Write([]byte{0, 0, 0, 0}); err != nil {
			return
		}
		_ = relay.SetDeadline(time.Time{})
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(backend, relay); done <- struct{}{} }()
		go func() { _, _ = io.Copy(relay, backend); done <- struct{}{} }()
		<-done
		_ = relay.Close()
		_ = backend.Close()
		<-done
	}()
	return &desktopRelayConn{Conn: client, local: backend.LocalAddr(), remote: backend.RemoteAddr()}
}
