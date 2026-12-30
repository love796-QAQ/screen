package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var webFiles embed.FS

const (
	stateDir   = "/var/lib/screen-kiosk"
	socketPath = "/run/screen-terminal-control/agent.sock"
	listenAddr = ":80"
)

type job struct {
	ID             string    `json:"id"`
	Type           string    `json:"type"`
	Status         string    `json:"status"`
	Message        string    `json:"message,omitempty"`
	IdempotencyKey string    `json:"idempotencyKey,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}
type service struct {
	mu      sync.Mutex
	inputMu sync.Mutex
}

var jobIDPattern = regexp.MustCompile("^[0-9a-f-]{36}$")

func main() {
	if os.Geteuid() == 0 {
		log.Fatal("terminal-control must run as the screen user")
	}
	s := &service{}
	networkState.Lock()
	loadNetworkPendingLocked()
	networkState.Unlock()
	go s.recoverCacheJobs()
	if err := os.MkdirAll(filepath.Dir(socketPath), 0750); err != nil {
		log.Fatal(err)
	}
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		log.Fatal(err)
	}
	if err = os.Chmod(socketPath, 0600); err != nil {
		log.Fatal(err)
	}
	internal := &http.Server{Handler: s.handler(true), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	go func() {
		if e := internal.Serve(ln); e != nil {
			log.Printf("internal listener: %v", e)
		}
	}()
	server := &http.Server{Addr: listenAddr, Handler: s.handler(false), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	stop, cancelSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancelSignals()
	stopped := make(chan struct{})
	go func() {
		<-stop.Done()
		// Stop accepting input before releasing anything this service holds.
		_ = server.Close()
		_ = internal.Close()
		stopAllDesktops()
		releaseAllRemotePointer()
		close(stopped)
	}()
	log.Printf("terminal-control HTTP listening on %s", listenAddr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		cancelSignals()
		<-stopped
		log.Fatal(err)
	}
	<-stopped
}

func (s *service) handler(internal bool) http.Handler {
	mux := http.NewServeMux()
	s.installHandlers(mux, internal)
	if !internal {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
			if local == nil {
				http.Error(w, "local network interface required", http.StatusForbidden)
				return
			}
			host, _, err := net.SplitHostPort(local.String())
			ip := net.ParseIP(host)
			if err != nil || !allowedLocalAddress(ip) || !hostMatchesLocalIP(r.Host, ip) || !remoteIsPrivate(r.RemoteAddr) {
				http.Error(w, "local network interface required", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	return mux
}

func normalizeIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

var gatewayIPv6Path = "/var/lib/canteen-agent/web-ipv6"

func hostMatchesLocalIP(host string, localIP net.IP) bool {
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		hostname = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	} else if strings.Contains(host, ":") {
		return false
	}
	ip := net.ParseIP(hostname)
	// tsnet forwards authorized port 80 connections to loopback, preserving Host.
	if localIP.IsLoopback() {
		addr, err := netip.ParseAddr(hostname)
		if err == nil && addr.Is6() && !addr.Is4In6() && !addr.IsLoopback() {
			b, err := os.ReadFile(gatewayIPv6Path)
			return err == nil && addr.String() == string(b)
		}
		if err == nil && netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
			return true
		}
	}
	return ip != nil && normalizeIP(ip).Equal(normalizeIP(localIP))
}

func remoteIsPrivate(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := normalizeIP(net.ParseIP(host))
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback())
}

func allowedLocalAddress(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ip = normalizeIP(ip)
	if ip.IsLoopback() {
		return true
	}
	if !ip.IsPrivate() {
		return false
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var candidate net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				candidate = value.IP
			case *net.IPAddr:
				candidate = value.IP
			}
			if candidate != nil && normalizeIP(candidate).Equal(ip) {
				return true
			}
		}
	}
	return false
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func writeAtomic(path string, value any, mode os.FileMode) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + fmt.Sprintf(".%d.tmp", time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
