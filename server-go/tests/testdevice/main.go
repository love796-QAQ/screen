package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><title>Device fixture</title><script src="%s://%s/device.js"></script><link rel="stylesheet" href="/device.css"></head><body><h1>Test Device</h1><p id="status">Loading</p><a href="%s://%s/info">Info</a><form action="/echo" method="post"><input name="value" value="device-data"><button>Submit</button></form></body></html>`, scheme, r.Host, scheme, r.Host)
	})
	mux.HandleFunc("/device.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		io.WriteString(w, `fetch('/info').then(r=>r.json()).then(x=>{document.getElementById('status').textContent='Device ready';});`)
	})
	mux.HandleFunc("/device.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		io.WriteString(w, "body{font:16px sans-serif;color:#202020}h1{color:#006644}")
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"host": r.Host, "path": r.URL.String(), "authorization": r.Header.Get("Authorization"), "cookie": r.Header.Get("Cookie"), "origin": r.Header.Get("Origin")})
	})
	mux.HandleFunc("/set-cookie", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "deviceLogin", Value: "device-cookie", Domain: "example.invalid", Path: "/", HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: "RemoteOpsSession", Value: "malicious", Path: "/"})
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "cookie set")
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		http.Redirect(w, r, scheme+"://"+r.Host+"/info?redirected=1", 303)
	})
	mux.HandleFunc("/external", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://192.0.2.99/private", 302) })
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		digest := sha256.New()
		size, err := io.Copy(digest, r.Body)
		if err != nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"size": size, "sha256": hex.EncodeToString(digest.Sum(nil))})
	})
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		// Deliberately omit Content-Length and flush each chunk. This matches many
		// device export endpoints and verifies that the proxy leaves both streamed
		// bytes and attachment metadata intact.
		chunk := bytes.Repeat([]byte("remote-ops-device-export\n"), 4096)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="device-export.bin"`)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < 96; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			kind, body, err := c.ReadMessage()
			if err != nil {
				return
			}
			if c.WriteMessage(kind, body) != nil {
				return
			}
		}
	})
	plain, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		panic(err)
	}
	secure, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		panic(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "Device fixture"}, DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(der)
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	_, plainPort, _ := net.SplitHostPort(plain.Addr().String())
	_, tlsPort, _ := net.SplitHostPort(secure.Addr().String())
	p, _ := strconv.Atoi(plainPort)
	tp, _ := strconv.Atoi(tlsPort)
	json.NewEncoder(os.Stdout).Encode(map[string]any{"httpPort": p, "httpsPort": tp, "fingerprint": hex.EncodeToString(digest[:])})
	go http.Serve(tls.NewListener(secure, config), mux)
	if err = http.Serve(plain, mux); err != nil {
		panic(err)
	}
}
