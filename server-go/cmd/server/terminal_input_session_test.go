package main

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTerminalInputLoginCancellationAndCleanup(t *testing.T) {
	p := loginSession{token: "fixture-login", UserID: "fixture-user", ExpiresAt: time.Now().Add(time.Minute)}
	a := &app{operatorTokens: map[string]loginSession{p.token: p}}
	ctx, done, ok := a.beginTerminalInput(context.Background(), p, "fixture-terminal")
	if !ok {
		t.Fatal("valid login could not register terminal input")
	}
	defer done()
	a.sessionMu.Lock()
	a.forgetLoginClass(context.Background(), p.token, p.UserID, p.ClientClass)
	a.cancelTerminalInputsForLogin(p.token)
	a.sessionMu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("terminal input survived cancellation of its login")
	}
	if _, _, ok := a.beginTerminalInput(context.Background(), p, "fixture-terminal"); ok {
		t.Fatal("revoked login registered another terminal input")
	}
	done()
	if len(a.terminalInputUses) != 0 {
		t.Fatal("closed input retained its registration")
	}
}

func TestTerminalInputRevalidationCancelsRemovedLogin(t *testing.T) {
	p := loginSession{token: "fixture-login", UserID: "fixture-user", ExpiresAt: time.Now().Add(time.Minute)}
	a := &app{operatorTokens: map[string]loginSession{p.token: p}}
	ctx, done, ok := a.beginTerminalInput(context.Background(), p, "fixture-terminal")
	if !ok {
		t.Fatal("valid login could not register terminal input")
	}
	defer done()
	a.forgetLoginClass(context.Background(), p.token, p.UserID, p.ClientClass)
	a.revalidateTerminalInputs(context.Background())
	if ctx.Err() == nil {
		t.Fatal("removed login remained active after revalidation")
	}
}

func TestTerminalInputRevalidationRejectsRevokedLoginVersionPostgres(t *testing.T) {
	dsn, err := tenantTestDatabaseURL(os.Getenv("TEST_TENANT_DATABASE_URL"), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Skip(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	suffix := fmt.Sprintf("terminal-revocation-%d", time.Now().UnixNano())
	var org, dept, user string
	var version int
	must(tx.QueryRowContext(ctx, `INSERT INTO schools(name) VALUES($1) RETURNING id::text`, suffix).Scan(&org))
	must(tx.QueryRowContext(ctx, `INSERT INTO canteens(school_id,name) VALUES($1::uuid,$2) RETURNING id::text`, org, suffix).Scan(&dept))
	must(tx.QueryRowContext(ctx, `INSERT INTO users(username,password_hash,role,platform_admin)
		VALUES($1,'unused','admin',true) RETURNING id::text,auth_version`, suffix).Scan(&user, &version))
	_, err = tx.ExecContext(ctx, `INSERT INTO gateways(gateway_id,canteen_id,public_key,status) VALUES($1,$2::uuid,'key','online')`, suffix, dept)
	must(err)
	must(tx.Commit())
	defer func() {
		_, _ = db.ExecContext(ctx, `DELETE FROM gateways WHERE gateway_id=$1`, suffix)
		_, _ = db.ExecContext(ctx, `DELETE FROM schools WHERE id::text=$1`, org)
		_, _ = db.ExecContext(ctx, `DELETE FROM users WHERE id::text=$1`, user)
	}()

	p := loginSession{token: "fixture-login", UserID: user, Version: version, ExpiresAt: time.Now().Add(time.Minute)}
	a := &app{db: db, operatorTokens: map[string]loginSession{p.token: p}}
	active, done, ok := a.beginTerminalInput(ctx, p, suffix)
	if !ok {
		t.Fatal("valid login could not register terminal input")
	}
	defer done()
	a.revalidateTerminalInputs(ctx)
	if active.Err() != nil {
		t.Fatal("authorized terminal input was canceled")
	}

	_, err = db.ExecContext(ctx, `UPDATE users SET auth_version=auth_version+1 WHERE id::text=$1`, user)
	must(err)
	allowed, err := a.tenantGatewayAllowed(ctx, user, suffix, "terminal.input")
	if err != nil || !allowed {
		t.Fatalf("fixture lost its gateway grant: allowed=%v err=%v", allowed, err)
	}
	a.revalidateTerminalInputs(ctx)
	if active.Err() == nil {
		t.Fatal("stale cached login remained active after its database version changed")
	}
	if _, _, ok := a.beginTerminalInput(ctx, p, suffix); ok {
		t.Fatal("revoked login registered another terminal input")
	}
}

func TestTerminalInputCancellationClosesEstablishedWebSocket(t *testing.T) {
	p := loginSession{token: "fixture-login", UserID: "fixture-user", ExpiresAt: time.Now().Add(time.Minute)}
	a := &app{operatorTokens: map[string]loginSession{p.token: p}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, done, ok := a.beginTerminalInput(r.Context(), p, "fixture-terminal")
		if !ok {
			w.WriteHeader(401)
			return
		}
		defer done()
		a.proxyTerminalDesktopWithDial(w, r.WithContext(ctx), "fixture-terminal", "terminal.input", time.Now(), func(ctx context.Context, _ *remoteSession) (net.Conn, error) {
			client, upstream := net.Pipe()
			go func() {
				defer upstream.Close()
				req, err := http.ReadRequest(bufio.NewReader(upstream))
				if err == nil {
					_, err = fmt.Fprintf(upstream, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", websocketAccept(req.Header.Get("Sec-WebSocket-Key")))
				}
				if err == nil {
					<-ctx.Done()
				}
			}()
			return client, nil
		})
	}))
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/terminal-config/fixture-terminal/api/v1/terminal/remote/desktop"
	conn, _, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": []string{server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a.sessionMu.Lock()
	a.cancelTerminalInputsForLogin(p.token)
	a.sessionMu.Unlock()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err = conn.ReadMessage(); err == nil {
		t.Fatal("canceled remote input stayed open")
	}
	if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatal("canceled remote input was not closed before the read deadline")
	}
}
