package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestProbeSSHHostKeyDoesNotAuthenticate(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var passwordCalls atomic.Int32
	var publicKeyCalls atomic.Int32
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { passwordCalls.Add(1); return nil, nil },
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			publicKeyCalls.Add(1)
			return nil, nil
		},
	}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, e := listener.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		_, _, _, _ = ssh.NewServerConn(c, cfg)
	}()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := probeSSHHostKeyConn(context.Background(), conn, listener.Addr().String())
	if err != nil || observed == nil {
		t.Fatalf("probe did not return the host key: key=%v err=%v", observed, err)
	}
	if got, want := string(observed.Marshal()), string(signer.PublicKey().Marshal()); got != want {
		t.Fatal("probe returned a different host key")
	}
	<-done
	if passwordCalls.Load() != 0 {
		t.Fatalf("probe performed password authentication %d times", passwordCalls.Load())
	}
	if publicKeyCalls.Load() != 0 {
		t.Fatalf("probe performed public-key authentication %d times", publicKeyCalls.Load())
	}
}
