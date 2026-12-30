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
	mu      sync.Mutex
	slots   map[string]*loginWindow
	sweep   time.Time
	pending int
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
	if !now.Before(g.sweep) {
		for k, v := range g.slots {
			if !now.Before(v.until) {
				delete(g.slots, k)
			}
		}
		g.sweep = now.Add(10 * time.Second)
	}
	// Use a higher shared-address threshold for a school NAT or reverse proxy.
	keys := [2]string{"ip:" + host, "account:" + credentialHash(user)}
	limits := [2]int{60, 10}
	var windows [2]*loginWindow
	for i, key := range keys {
		v := g.slots[key]
		if v == nil || !now.Before(v.until) {
			if v == nil && len(g.slots) >= 8192 {
				return nil, 10
			}
			v = &loginWindow{until: now.Add(time.Minute)}
			g.slots[key] = v
		}
		if v.attempts >= limits[i] {
			return nil, int((v.until.Sub(now)-1)/time.Second) + 1
		}
		windows[i] = v
	}
	g.pending++
	for _, v := range windows {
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
