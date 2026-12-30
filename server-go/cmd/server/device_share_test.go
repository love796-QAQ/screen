package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDeviceShareScope(t *testing.T) {
	d := "d"
	g := &Gateway{GatewayID: "g", CanteenID: &d, AllowedNetworks: []string{"192.168.0.0/24"}}
	s := shareSpec{Gateway: "g", Target: "192.168.0.2", SSHPort: 2222}
	if !s.valid(g) {
		t.Fatal("valid LAN denied")
	}
	for _, s.Target = range []string{"127.0.0.1", "169.254.169.254", "192.168.1.2", "gateway", "localhost"} {
		if s.valid(g) {
			t.Fatal(s.Target)
		}
	}
}

func TestDeviceSharePostgres(t *testing.T) {

	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("hs-lan-%d", time.Now().UnixNano())
	insert := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := db.QueryRowContext(ctx, q+" RETURNING id::text", args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	school := insert(`INSERT INTO schools(name) VALUES($1)`, suffix)
	defer exec(`DELETE FROM schools WHERE id::text=$1`, school)
	dept := insert(`INSERT INTO canteens(school_id,name) VALUES($1::uuid,'test')`, school)
	defer exec(`DELETE FROM canteens WHERE id::text=$1`, dept)
	user := insert(`INSERT INTO users(username,password_hash,role) VALUES($1,'unused','operator')`, suffix)
	defer exec(`DELETE FROM users WHERE id::text=$1`, user)
	defer exec(`DELETE FROM audit_logs WHERE user_id=$1`, user)
	gateway := insert(`INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'test','online')`, suffix, dept)
	defer exec(`DELETE FROM gateways WHERE id::text=$1`, gateway)
	t.Setenv("HEADSCALE_USERSPACE_EXPERIMENTAL", "false")
	exec("UPDATE users SET platform_admin=true,role='admin' WHERE id=$1", user)
	var version int
	if err := db.QueryRow("SELECT auth_version FROM users WHERE id=$1", user).Scan(&version); err != nil {
		t.Fatal(err)
	}
	token := "test"
	a := &app{db: db, operatorTokens: map[string]loginSession{credentialHash(token): {UserID: user, Version: version, ExpiresAt: time.Now().Add(time.Hour)}}, browserRoutes: browserRoutes{}}
	// Use the local fixture transport after normal route authorization. Real
	// management traffic must be bound to a point-to-point mesh interface.
	a.browserDial = func(ctx context.Context, route browserRoute) (net.Conn, error) {
		if !route.destination.Addr().IsLoopback() {
			return nil, fmt.Errorf("unexpected fixture target")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", route.destination.String())
	}
	h := &shareHub{a: a, web: []string{"agent.test:18494"}, jump: "jump.test:2222", active: map[*deviceShare]context.CancelFunc{}}
	admin := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/device-shares"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: token})
		w := httptest.NewRecorder()
		h.admin(w, req)
		if w.Code != 200 {
			t.Fatalf("%s %d %s", method, w.Code, w.Body.String())
		}
		return w
	}
	body := fmt.Sprintf(`{"Gateway":"%s","Target":"gateway","WebPort":80,"SSHPort":22,"Minutes":60}`, suffix)
	var info map[string]string
	if err := json.Unmarshal(admin("POST", "", body).Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	id := info["id"]
	if len(id) != 16 || info["expires"] == "" {
		t.Fatal("missing short account or expiry")
	}
	if !strings.HasPrefix(info["url"], "https://agent.test:18494/__share_open/"+id+"#") {
		t.Fatal("wrong share origin")
	}
	secret := strings.Split(info["url"], "#")[1]
	listBody := admin("GET", "?gateway="+suffix, "").Body.String()
	var listResponse struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(listBody), &listResponse); err != nil || len(listResponse.Items) == 0 {
		t.Fatalf("share list: %v", err)
	}
	for _, key := range []string{"id", "target", "webPort", "sshPort", "expires", "activeConnections"} {
		if _, ok := listResponse.Items[0][key]; !ok {
			t.Fatalf("missing %s", key)
		}
	}
	if strings.Contains(listBody, secret) {
		t.Fatal("secret leaked")
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Terminal-Action") != "terminal.read" {
			t.Error("wrong action")
		}
		if r.Header.Get("Cookie") != "" {
			t.Error("cookie leaked")
		}
		fmt.Fprint(w, "ok")
	}))
	defer web.Close()
	listen, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listen.Close()
	go func() {
		c, e := listen.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	for kind, address := range map[string]string{"terminal_config": web.Listener.Addr().String(), "gateway_self": listen.Addr().String()} {
		a.browserRoutes[browserTarget{gateway: suffix, kind: kind}] = browserRoute{source: netip.MustParseAddr("127.0.0.1"), destination: netip.MustParseAddrPort(address)}
	}
	visit := func(value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "https://agent.test:18494/terminal-config/share/api/v1/terminal/info", nil)
		r.TLS.ServerName = "agent.test"
		r.URL.Scheme = ""
		r.URL.Host = ""
		r.AddCookie(&http.Cookie{Name: shareCookie + "-" + id, Value: value})
		r.AddCookie(&http.Cookie{Name: "remote_ops_session", Value: "platform"})
		r.AddCookie(&http.Cookie{Name: deviceCookieName("sid", "Share_other_"), Value: "another-device"})
		w := httptest.NewRecorder()
		h.serveWeb(w, r, h.web[0])
		return w
	}
	login := httptest.NewRequest("POST", "https://agent.test:18494/__share_login/"+id, nil)
	login.URL.Scheme = ""
	login.URL.Host = ""
	login.TLS.ServerName = "agent.test"
	login.Header.Set("Origin", "https://"+login.Host)
	login.Header.Set("X-Share-Secret", secret)
	response := httptest.NewRecorder()
	h.serveWeb(response, login, h.web[0])
	if response.Code != 204 || len(response.Result().Cookies()) != 1 || response.Result().Cookies()[0].Value != secret {
		t.Fatal("web login failed")
	}
	if visit(info["password"]).Body.String() == "ok" || visit(secret).Body.String() != "ok" {
		t.Fatal("web isolation", visit(secret).Body.String(), h.lookup(ctx, id) == nil)
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(key)
	jump, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer jump.Close()
	go func() {
		c, e := jump.Accept()
		if e == nil {
			h.serveJump(c, signer)
		}
	}()
	client, e := ssh.Dial("tcp", jump.Addr().String(), &ssh.ClientConfig{User: id, Auth: []ssh.AuthMethod{ssh.Password(info["password"])}, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 3 * time.Second})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	if _, e = client.Dial("tcp", "127.0.0.1:23"); e == nil {
		t.Fatal("unexpected port")
	}
	stream, e := client.Dial("tcp", "127.0.0.1:22")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = stream.Write([]byte("hi")); e != nil {
		t.Fatal(e)
	}
	var data [2]byte
	if _, e = io.ReadFull(stream, data[:]); e != nil || string(data[:]) != "hi" {
		t.Fatal("ssh forward", e)
	}
	admin("PATCH", "", fmt.Sprintf(`{"id":%q,"minutes":15}`, id))
	if s := h.lookup(ctx, id); s == nil || s.Expires == nil || time.Until(*s.Expires) > 16*time.Minute {
		t.Fatal("expiry not changed")
	}
	overview := admin("GET", "?all=1", "").Body.String()
	if !strings.Contains(overview, id) || !strings.Contains(overview, "SSH 已连接") || !strings.Contains(overview, "Web 已验证") || strings.Contains(overview, secret) || strings.Contains(overview, info["password"]) {
		t.Fatal("share overview or audit failed")
	}
	admin("DELETE", "?id="+id, "")
	if visit(secret).Code != 404 {
		t.Fatal("web not revoked")
	}
	if _, e = stream.Read(data[:]); e == nil {
		t.Fatal("ssh not revoked")
	}
	if e = json.Unmarshal(admin("POST", "", body).Body.Bytes(), &info); e != nil {
		t.Fatal(e)
	}
	if visit(secret).Code != http.StatusForbidden {
		t.Fatal("old cookie accepted on reused port")
	}
	old := httptest.NewRecorder()
	h.serveWeb(old, login, h.web[0])
	if old.Code != 404 {
		t.Fatal("stale login endpoint accepted")
	}
	if info["id"] == id || !strings.HasPrefix(info["url"], "https://agent.test:18494/") {
		t.Fatal("port not recycled")
	}
	exec("UPDATE device_shares SET expires_at=now() WHERE id=$1", info["id"])
	if h.lookup(ctx, info["id"]) != nil {
		t.Fatal("expired")
	}
	if e = json.Unmarshal(admin("POST", "", body).Body.Bytes(), &info); e != nil {
		t.Fatal(e)
	}
	id = info["id"]
	if visit(strings.Split(info["url"], "#")[1]).Body.String() != "ok" {
		t.Fatal("port not available after expiry")
	}
}
