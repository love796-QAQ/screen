package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type shareSpec struct {
	Client  string `json:"client"`
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway"`
	Target  string `json:"target"`
	WebPort int    `json:"webPort"`
	WebTLS  bool   `json:"webTls"`
	SSHPort int    `json:"sshPort"`
}
type deviceShare struct {
	shareSpec
	ID                   string     `json:"id"`
	Note                 string     `json:"note"`
	Creator              string     `json:"creator"`
	ActiveConnections    int        `json:"activeConnections"`
	Expires              *time.Time `json:"expires"`
	owner, hash, webHash string
	node, key            string
}
type shareHub struct {
	a                 *app
	web               []string
	jump, fingerprint string
	mu                sync.Mutex
	createMu          sync.Mutex
	active            map[*deviceShare]context.CancelFunc
}

func (s shareSpec) valid(g *Gateway) bool {
	if g == nil || g.CanteenID == nil || g.GatewayID != s.Gateway || (s.WebPort == 0 && s.SSHPort == 0) || s.WebPort < 0 || s.WebPort > 65535 || s.SSHPort < 0 || s.SSHPort > 65535 || s.WebPort == s.SSHPort {
		return false
	}
	if s.Target == "gateway" {
		return (s.WebPort == 0 || s.WebPort == 80 && !s.WebTLS) && (s.SSHPort == 0 || s.SSHPort == 22)
	}
	ip, e := netip.ParseAddr(s.Target)
	if e != nil || !ip.Is4() || !ip.IsPrivate() || strings.Split(g.LANIP, "/")[0] == s.Target {
		return false
	}
	for _, n := range g.AllowedNetworks {
		if p, e := netip.ParsePrefix(n); e == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}
func (s shareSpec) session(kind string) *remoteSession {
	r := &remoteSession{GatewayID: s.Gateway, Host: s.Target, Type: kind, Port: s.WebPort}
	if kind == "ssh" {
		r.Port = s.SSHPort
	}
	if s.Target == "gateway" {
		r.Host = "127.0.0.1"
		r.TargetType = "terminal_config"
		if kind == "ssh" {
			r.TargetType = "gateway_self"
		}
	}
	return r
}
func (h *shareHub) permitted(ctx context.Context, s *deviceShare, g *Gateway) bool {
	if !s.valid(g) {
		return false
	}
	actions := []string{"gateway.read"}
	if s.WebPort > 0 {
		actions = append(actions, "web_request")
		if s.Target == "gateway" {
			actions = append(actions, "terminal.read")
		}
	}
	if s.SSHPort > 0 {
		actions = append(actions, "ssh_terminal")
		if s.Target == "gateway" {
			actions = append(actions, "gateway.ssh")
		}
	}
	for _, action := range actions {
		if ok, e := h.a.tenantGatewayAllowed(ctx, s.owner, s.Gateway, action); e != nil || !ok {
			return false
		}
	}
	return true
}

const liveShare = "revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now())"

func (h *shareHub) admin(w http.ResponseWriter, r *http.Request) {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		managementError(w, "origin", 403)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+r.Host && origin != "http://"+r.Host {
		managementError(w, "origin", 403)
		return
	}
	if !h.a.requireAdmin(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if h.a.db == nil {
		managementError(w, "数据库不可用", 503)
		return
	}
	ctx := r.Context()
	p := principal(r)
	switch r.Method {
	case "GET":
		if r.URL.Query().Get("all") == "1" {
			h.overview(w, ctx)
			return
		}
		rows, e := h.a.db.QueryContext(ctx, "SELECT id,target,web_port,web_tls,ssh_port,expires_at,note,COALESCE((SELECT username FROM users WHERE users.id=device_shares.owner_id),'') FROM device_shares WHERE ((gateway=$1 AND $2='') OR (client_id::text=$2 AND $1='')) AND "+liveShare+" ORDER BY created_at DESC", r.URL.Query().Get("gateway"), r.URL.Query().Get("client"))
		if e != nil {
			managementError(w, "读取失败", 500)
			return
		}
		defer rows.Close()
		list := []deviceShare{}
		for rows.Next() {
			var s deviceShare
			if rows.Scan(&s.ID, &s.Target, &s.WebPort, &s.WebTLS, &s.SSHPort, &s.Expires, &s.Note, &s.Creator) != nil {
				managementError(w, "读取失败", 500)
				return
			}
			s.ActiveConnections = h.connectionCount(s.ID)
			list = append(list, s)
		}
		if rows.Err() != nil {
			managementError(w, "读取失败", 500)
			return
		}
		jsonOut(w, map[string]any{"web": len(h.web) > 0, "ssh": h.jump != "", "items": list})
	case "POST":
		var req struct {
			shareSpec
			Minutes int
			Note    string
		}
		if !decodeManagementJSON(w, r, &req) {
			return
		}
		req.Note = strings.TrimSpace(req.Note)
		if utf8.RuneCountInString(req.Note) > 200 {
			managementError(w, "备注最多 200 字", 400)
			return
		}
		s := deviceShare{shareSpec: req.shareSpec, owner: p.UserID, Note: req.Note}
		if s.WebPort != 0 && len(h.web) == 0 || s.SSHPort != 0 && h.jump == "" {
			managementError(w, "未配置对应分享入口", 409)
			return
		}
		switch req.Minutes {
		case 15, 60, 1440, 10080:
			t := time.Now().Add(time.Duration(req.Minutes) * time.Minute)
			s.Expires = &t
		case 0:
		default:
			managementError(w, "有效期无效", 400)
			return
		}
		var department, publicKey any
		if s.Client != "" {
			if !h.a.prepareClientShare(ctx, &s) {
				managementError(w, "客户端或路由不可用，请检查目标地址和端口后刷新", 409)
				return
			}
		} else {
			if s.Subnet != "" {
				managementError(w, "分享目标无效", 400)
				return
			}
			g, e := h.a.loadGateway(ctx, s.Gateway)
			if e != nil || g.Status != "online" || !h.permitted(ctx, &s, g) {
				managementError(w, "请检查目标 IP、端口及网关授权，网关本机请直接选择网关", 400)
				return
			}
			if s.Expires == nil && s.Target != "gateway" {
				var fixed bool
				if h.a.db.QueryRowContext(ctx, shareFixedSQL, s.Gateway, s.Target).Scan(&fixed) != nil || !fixed {
					managementError(w, "长期分享仅限网关或固定设备", 400)
					return
				}
			}
			department, publicKey = *g.CanteenID, g.PublicKey
		}
		var id [8]byte
		if _, e := rand.Read(id[:]); e != nil {
			managementError(w, "生成失败", 500)
			return
		}
		s.ID = hex.EncodeToString(id[:])
		secret, e := randomWebSecret()
		if e != nil {
			managementError(w, "生成失败", 500)
			return
		}
		webSecret, e := randomWebSecret()
		if e != nil {
			managementError(w, "生成失败", 500)
			return
		}
		var entry string
		// Serialize port allocation. The database index also prevents
		// accidental reuse by a second server pointing at this database.
		h.createMu.Lock()
		defer h.createMu.Unlock()
		if s.WebPort > 0 {
			if _, e = h.a.db.ExecContext(ctx, `UPDATE device_shares SET revoked_at=now() WHERE web_addr IS NOT NULL AND revoked_at IS NULL AND expires_at<=now()`); e != nil {
				managementError(w, "回收分享端口失败", 500)
				return
			}
			e = h.a.db.QueryRowContext(ctx, `SELECT address FROM unnest($1::text[]) AS t(address)
                WHERE NOT EXISTS (SELECT 1 FROM device_shares WHERE web_addr=address AND revoked_at IS NULL)
                LIMIT 1`, h.web).Scan(&entry)
			if e != nil {
				managementError(w, "没有可用的 Web 分享端口，请先撤销不再使用的分享", 409)
				return
			}
		}
		_, e = h.a.db.ExecContext(ctx, `INSERT INTO device_shares(id,gateway,department,gateway_key,owner_id,owner_version,target,web_port,web_tls,ssh_port,secret_hash,web_hash,expires_at,web_addr,client_id,client_node,client_key,subnet,note) VALUES($1,NULLIF($2,''),$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NULLIF($14,''),NULLIF($15,'')::uuid,NULLIF($16,''),NULLIF($17,''),$18,$19)`, s.ID, s.Gateway, department, publicKey, p.UserID, p.Version, s.Target, s.WebPort, s.WebTLS, s.SSHPort, credentialHash(secret), credentialHash(webSecret), s.Expires, entry, s.Client, s.node, s.key, s.Subnet, s.Note)
		if e != nil {
			managementError(w, "保存失败", 500)
			return
		}
		if s.Client != "" {
			syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), headscalePolicySyncTimeout)
			defer cancel()
			_, syncErr := h.a.syncHeadscaleClientPolicy(syncCtx)
			_, ready := h.a.shareRoute(&s, max(s.WebPort, s.SSHPort))
			if syncErr != nil || !ready {
				clean, stop := context.WithTimeout(context.Background(), 3*time.Second)
				defer stop()
				_, _ = h.a.db.ExecContext(clean, "UPDATE device_shares SET revoked_at=now() WHERE id=$1", s.ID)
				h.a.wakeHeadscaleClientPolicy()
				managementError(w, "分享策略未生效，请刷新路由后重试", 503)
				return
			}
		}
		h.shareEvent(s.ID, p.UserID, "share_created", false)
		log.Printf("device share created id=%s by=%s gateway=%s target=%s web=%d ssh=%d", s.ID, p.UserID, s.Gateway, s.Target, s.WebPort, s.SSHPort)
		out := map[string]string{"id": s.ID}
		if s.Expires != nil {
			out["expires"] = s.Expires.UTC().Format(time.RFC3339)
		}
		if s.WebPort > 0 {
			out["url"] = "https://" + entry + "/__share_open/" + s.ID + "#" + webSecret
		}
		if s.SSHPort > 0 {
			out["jump"] = h.jump
			out["password"] = secret
			out["fingerprint"] = h.fingerprint
			out["target"] = s.session("ssh").Host
		}
		jsonOut(w, out)
	case "PATCH":
		h.changeExpiry(w, r)
	case "DELETE":
		id := r.URL.Query().Get("id")
		h.mu.Lock()
		defer h.mu.Unlock()
		result, e := h.a.db.ExecContext(ctx, "UPDATE device_shares SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL", id)
		if e != nil {
			managementError(w, "撤销失败", 500)
			return
		}
		for s, cancel := range h.active {
			if s.ID == id {
				cancel()
			}
		}
		h.a.wakeHeadscaleClientPolicy()
		if n, _ := result.RowsAffected(); n > 0 {
			h.shareEvent(id, p.UserID, "share_revoked", false)
		}
		log.Printf("device share revoked id=%q by=%s", id, p.UserID)
		jsonOut(w, true)
	default:
		managementError(w, "method", 405)
	}
}

func (h *shareHub) lookup(ctx context.Context, id string) *deviceShare {
	s := h.credential(ctx, id)
	if s != nil && s.Client != "" {
		if _, ok := h.a.shareRoute(s, max(s.WebPort, s.SSHPort)); !ok {
			return nil
		}
	}
	return s
}
func (h *shareHub) credential(ctx context.Context, id string) *deviceShare {
	// Accept existing links and jump accounts until they expire.
	if len(id) != 16 && len(id) != 32 {
		return nil
	}
	s := &deviceShare{ID: id}
	err := h.a.db.QueryRowContext(ctx, `SELECT COALESCE(d.gateway,''),COALESCE(d.client_id::text,''),d.subnet,d.target,d.web_port,d.web_tls,d.ssh_port,d.expires_at,d.owner_id::text,d.secret_hash,d.web_hash FROM device_shares d JOIN users u ON u.id=d.owner_id LEFT JOIN gateways g ON g.gateway_id=d.gateway
 WHERE d.id=$1 AND (EXISTS (SELECT 1 FROM headscale_client_enrollments c JOIN users cu ON cu.id=c.user_id WHERE c.id=d.client_id AND c.revoked_at IS NULL AND c.application_state='registered' AND c.machine_key=d.client_key AND c.node_id=d.client_node AND NOT cu.disabled AND cu.deleted_at IS NULL) OR (g.canteen_id=d.department AND g.public_key=d.gateway_key)) AND u.platform_admin AND NOT u.disabled AND u.deleted_at IS NULL AND u.auth_version=d.owner_version AND d.revoked_at IS NULL AND (d.expires_at IS NULL OR d.expires_at>now())`, id).Scan(&s.Gateway, &s.Client, &s.Subnet, &s.Target, &s.WebPort, &s.WebTLS, &s.SSHPort, &s.Expires, &s.owner, &s.hash, &s.webHash)
	if err != nil {
		return nil
	}
	if s.Client != "" {

		return s
	}
	g, e := h.a.loadGateway(ctx, s.Gateway)
	if e != nil || !h.permitted(ctx, s, g) {
		return nil
	}
	if s.Expires == nil && s.Target != "gateway" {
		var fixed bool
		if h.a.db.QueryRowContext(ctx, shareFixedSQL, s.Gateway, s.Target).Scan(&fixed) != nil || !fixed {
			return nil
		}
	}
	return s
}

func (s *deviceShare) matches(secret string, web bool) bool {
	hash := s.hash
	if web {
		hash = s.webHash
	}
	return subtle.ConstantTimeCompare([]byte(credentialHash(secret)), []byte(hash)) == 1
}

// Register before checking the database, so revocation also covers pending dials.
func (h *shareHub) dial(ctx context.Context, s *deviceShare, kind string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.active[s] = cancel
	h.mu.Unlock()
	remove := func() { cancel(); h.mu.Lock(); delete(h.active, s); h.mu.Unlock() }
	var active bool
	if h.a.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM device_shares WHERE id=$1 AND "+liveShare+")", s.ID).Scan(&active) != nil || !active {
		remove()
		return nil, context.Canceled
	}
	var c net.Conn
	var e error
	if s.Client != "" {
		c, e = h.a.dialClientShare(ctx, s, s.session(kind).Port)
	} else {
		c, e = h.a.dialSessionTarget(ctx, s.session(kind))
	}
	if e != nil {
		remove()
		return nil, e
	}
	wrapped := &shareConn{Conn: c, done: remove}
	go func() {
		defer wrapped.Close()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-tick.C:
			}
			check, stop := context.WithTimeout(ctx, 5*time.Second)
			current := h.lookup(check, s.ID)
			valid := current != nil
			if !valid && s.Client != "" {
				h.a.mu.RLock()
				grace := time.Now().Before(h.a.shareGraceUntil)
				h.a.mu.RUnlock()
				if grace {
					current = h.credential(check, s.ID)
					valid = current != nil
				}
			}
			stop()
			if !valid {
				return
			}
			timer.Stop()
			if current.Expires != nil {
				timer.Reset(time.Until(*current.Expires))
			}
		}
	}()
	return wrapped, nil
}

type shareConn struct {
	net.Conn
	done func()
	once sync.Once
}

func (c *shareConn) Close() error { c.once.Do(c.done); return c.Conn.Close() }

func (h *shareHub) connectionCount(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for s := range h.active {
		if s.ID == id {
			n++
		}
	}
	return n
}
