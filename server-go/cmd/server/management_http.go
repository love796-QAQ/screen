package main

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Single management process. Reserve slots before the query and bcrypt so
// parallel failures count too. Never trust client-supplied forwarding headers.
type loginGuard struct {
	mu                 sync.Mutex
	slots              map[string]*loginWindow
	sweep, firstExpiry time.Time
	pending            int
}
type loginWindow struct {
	attempts int
	until    time.Time
}

func (g *loginGuard) begin(addr, user string, now time.Time) (func(bool), int) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending >= 8 {
		return nil, 1
	}
	if g.slots == nil {
		g.slots = make(map[string]*loginWindow)
	}
	if !now.Before(g.sweep) || (len(g.slots) >= 8191 && !now.Before(g.firstExpiry)) {
		// Wake at the first expiry even when the table is full. New windows
		// live a minute, so none can expire before this next sweep.
		g.sweep = now.Add(10 * time.Second)
		g.firstExpiry = g.sweep
		for k, v := range g.slots {
			if !now.Before(v.until) {
				delete(g.slots, k)
			} else if v.until.Before(g.firstExpiry) {
				g.firstExpiry = v.until
			}
		}
	}
	// Use a higher shared-address threshold for a school NAT or reverse proxy.
	keys := [2]string{"ip:" + host, "account:" + credentialHash(user)}
	limits := [2]int{60, 10}
	var windows [2]*loginWindow
	needed := 0
	for i, key := range keys {
		v := g.slots[key]
		if v == nil || !now.Before(v.until) {
			if v == nil {
				needed++
			}
			v = &loginWindow{until: now.Add(time.Minute)}

		}
		if v.attempts >= limits[i] {
			return nil, int((v.until.Sub(now)-1)/time.Second) + 1
		}
		windows[i] = v
	}
	if len(g.slots)+needed > 8192 {
		return nil, int((g.firstExpiry.Sub(now)-1)/time.Second) + 1
	}
	g.pending++
	for i, v := range windows {
		g.slots[keys[i]] = v
		v.attempts++
	}
	return func(failed bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.pending--
		if !failed {
			for i, v := range windows {
				v.attempts--
				if v.attempts == 0 && g.slots[keys[i]] == v {
					delete(g.slots, keys[i])
				}
			}
		}
	}, 0
}

func operatorCookieSecure(r *http.Request) bool {
	force, _ := strconv.ParseBool(os.Getenv("COOKIE_SECURE"))
	return r.TLS != nil || force
}

func managementPage(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		serveManagementFile(w, r, path, false)
	}
}

// managementWriteOriginGuard rejects cross-origin state changes on the
// management API. Browsers attach Origin to non-GET fetch and form requests;
// non-browser clients (CLI tools, the Gateway Agent, tests) omit it and stay
// compatible. This blocks classic CSRF and cross-origin device subdomains.
func managementWriteOriginGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "cross-origin request denied", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != requestScheme(r)+"://"+r.Host {
				http.Error(w, "cross-origin request denied", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func managementQueryError(w http.ResponseWriter, err error) {
	var dbErr interface{ SQLState() string }
	if errors.As(err, &dbErr) {
		switch dbErr.SQLState() {
		case "23505":
			managementError(w, "记录已存在", http.StatusConflict)
			return
		case "23503", "23514", "22P02":
			managementError(w, "参数无效或关联记录不存在", http.StatusBadRequest)
			return
		}
	}
	log.Printf("management query failed: %v", err)
	managementError(w, "查询失败，请稍后重试", http.StatusInternalServerError)
}

func managementError(w http.ResponseWriter, message string, status int) {
	code := strings.ToUpper(strings.ReplaceAll(http.StatusText(status), " ", "_"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": message})
}
