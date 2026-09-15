package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"testing"
	"time"
)

func TestPinnedTLSStillRequiresExactFingerprintAndValidity(t *testing.T) {
	cert := &x509.Certificate{Raw: []byte("device-certificate"), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	digest := sha256.Sum256(cert.Raw)
	state := tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
	if err := deviceTLSConfig(&remoteSession{TLSFingerprint: hex.EncodeToString(digest[:])}).VerifyConnection(state); err != nil {
		t.Fatalf("matching pin rejected: %v", err)
	}
	if err := deviceTLSConfig(&remoteSession{TLSFingerprint: "0000000000000000000000000000000000000000000000000000000000000000"}).VerifyConnection(state); err == nil {
		t.Fatal("wrong pin accepted")
	}
	cert.NotAfter = time.Now().Add(-time.Hour)
	if err := deviceTLSConfig(&remoteSession{TLSFingerprint: hex.EncodeToString(digest[:])}).VerifyConnection(state); err == nil {
		t.Fatal("expired certificate accepted")
	}
}
