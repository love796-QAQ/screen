package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type principalKey struct{}

func principal(r *http.Request) loginSession {
	p, _ := r.Context().Value(principalKey{}).(loginSession)
	return p
}

type remoteSession struct {
	ID, GatewayID, DeviceID, Host, Type, UserID                       string
	Protocol, TLSFingerprint, TargetType, SSHIdentityID, AccessAction string
	Port                                                              int
	// WebPath is request-local URL resolution context, never a session target.
	WebPath   string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// Bound the initial idle period and every renewal by the session's hard limit.
func (a *app) remoteSessionIdleMinutes() int {
	s := a.securitySettings()
	return min(s.IdleMinutes, s.MaxHours*60)
}

func (a *app) remoteSessionGrace() time.Duration {
	return time.Duration(a.securitySettings().GraceMinutes) * time.Minute
}

// Called with sessionMu held, so logout cannot race session creation.
func (a *app) loginAvailableForSession(token string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	p, ok := a.operatorTokens[token]
	return token != "" && ok && time.Now().Before(p.ExpiresAt)
}

// Only explicit user activity renews the idle window. Connection attempts,
// resource loads and presence streams must not keep a session alive.
func (a *app) touchRemoteSession(ctx context.Context, id string, p loginSession, attachment string) (time.Time, bool, error) {
	settings := a.securitySettings()
	var expiry time.Time
	err := a.db.QueryRowContext(ctx, `UPDATE remote_sessions SET last_active_at=now(),
		expires_at=LEAST(created_at+$4::int*interval '1 hour',now()+$5::int*interval '1 minute')
		WHERE id::text=$1 AND user_id::text=$2 AND (login_token_hash IS NULL OR login_token_hash=$3)
		AND status IN ('created','active') AND detached_at IS NULL AND expires_at>now()
		AND created_at+$4::int*interval '1 hour'>now()
		AND (COALESCE(access_action,'') NOT IN ('sftp_list','ssh_terminal') OR attachment_id::text=$6)
		RETURNING expires_at`, id, p.UserID, p.token, settings.MaxHours, a.remoteSessionIdleMinutes(), attachment).Scan(&expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return expiry, err == nil, err
}

// Transfer progress can renew a detached download while its own lease is live.
// Uploads require an attached, unexpired session. Both retain the hard limit.
func (a *app) touchSFTPTransfer(ctx context.Context, id string, p loginSession, download bool) error {
	leaseID := ""
	if download {
		use, ok := ctx.Value(sessionUseContextKey{}).(*sessionUse)
		if !ok {
			return context.Canceled
		}
		a.sessionMu.Lock()
		leaseID = use.downloadLeaseID
		a.sessionMu.Unlock()
		if leaseID == "" {
			return context.Canceled
		}
	}
	s := a.securitySettings()
	var expiry time.Time
	err := a.db.QueryRowContext(ctx, `WITH renewed AS (
		UPDATE sftp_download_leases SET expires_at=now()+interval '3 minutes'
		WHERE lease_id::text=$4 AND session_id::text=$1 AND expires_at>now() RETURNING session_id
	) UPDATE remote_sessions SET last_active_at=now(),
		expires_at=LEAST(created_at+$5::int*interval '1 hour',now()+$6::int*interval '1 minute')
		WHERE id::text=$1 AND user_id::text=$2 AND (login_token_hash IS NULL OR login_token_hash=$3)
		AND status='active' AND created_at+$5::int*interval '1 hour'>now()
		AND (($4<>'' AND id IN (SELECT session_id FROM renewed))
		 OR ($4='' AND detached_at IS NULL AND expires_at>now())) RETURNING expires_at`,
		id, p.UserID, p.token, leaseID, s.MaxHours, a.remoteSessionIdleMinutes()).Scan(&expiry)
	if err != nil {
		return err
	}
	_, ok, err := a.touchLogin(ctx, p)
	if err != nil {
		return err
	}
	if !ok {
		return context.Canceled
	}
	return nil
}

func sessionPurpose(sessionType, purpose string) string {
	if purpose == "" && sessionType == "ssh" {
		return "ssh_terminal"
	} // legacy API compatibility
	if purpose == "" && sessionType == "web" {
		return "web_request"
	}
	return purpose
}
func validSessionPurpose(sessionType, purpose string) bool {
	if sessionType == "web" {
		return purpose == "web_request"
	}
	return sessionType == "ssh" && (purpose == "ssh_terminal" || purpose == "sftp_list")
}
func sessionActionCompatible(purpose, action string) bool {
	if purpose == "web_request" {
		return action == "web_request"
	}
	if purpose == "ssh_terminal" {
		return action == "ssh_terminal"
	}
	return purpose == "sftp_list" && strings.HasPrefix(action, "sftp_")
}

type sessionUse struct {
	cancel          context.CancelFunc
	token           string
	action          string
	downloadLease   bool
	downloadLeaseID string
}

type sessionUseContextKey struct{}

type webLease struct {
	connections int
	generation  uint64
	timer       *time.Timer
	principal   loginSession
}

// serveWebPresence keeps one lightweight same-origin stream open while a
// proxied device tab exists. Closing the tab closes the stream. Page-to-page
// device navigation briefly reconnects, so lease expiry has a small grace
// window rather than ending a valid Web session mid-navigation.
func (a *app) serveWebPresence(w http.ResponseWriter, r *http.Request, s *remoteSession) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unavailable", http.StatusInternalServerError)
		return
	}
	leave := a.joinWebLease(s.ID, principal(r))
	defer leave()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()
	<-r.Context().Done()
}

// webActivity is reached only through the authenticated, same-origin proxy
// route. It deliberately has no relationship to the EventSource presence
// stream: a real trusted interaction injected into the device page must make
// this POST, while a background connection cannot extend the operator login.
func (a *app) webActivity(w http.ResponseWriter, r *http.Request, s *remoteSession) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p, ok, err := a.touchLogin(r.Context(), principal(r))
	if err != nil {
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	expiry, ok, err := a.touchRemoteSession(r.Context(), s.ID, p, "")
	if err != nil || !ok {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return
	}
	jsonOut(w, map[string]any{"expiresAt": p.ExpiresAt, "sessionExpiresAt": expiry, "absoluteExpiresAt": p.AbsoluteExpiresAt, "securitySettings": a.securitySettings()})
}

func (a *app) joinWebLease(id string, p loginSession) func() {
	a.sessionMu.Lock()
	if a.webLeases == nil {
		a.webLeases = make(map[string]*webLease)
	}
	lease := a.webLeases[id]
	if lease == nil {
		lease = &webLease{principal: p}
		a.webLeases[id] = lease
	}
	if lease.timer != nil {
		lease.timer.Stop()
		lease.timer = nil
	}
	lease.generation++
	lease.connections++
	a.sessionMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			a.sessionMu.Lock()
			defer a.sessionMu.Unlock()
			if a.webLeases[id] != lease || lease.connections == 0 {
				return
			}
			lease.connections--
			if lease.connections != 0 {
				return
			}
			lease.generation++
			generation := lease.generation
			lease.timer = time.AfterFunc(a.remoteSessionGrace(), func() {
				a.sessionMu.Lock()
				if a.webLeases[id] != lease || lease.connections != 0 || lease.generation != generation {
					a.sessionMu.Unlock()
					return
				}
				delete(a.webLeases, id)
				_, err := a.endSessionLocked(context.Background(), id, lease.principal)
				a.sessionMu.Unlock()
				if err != nil {
					log.Printf("close web session %s: %v", id, err)
				}
			})
		})
	}
}

// Registration and revocation share a lock so a connection cannot slip in
// between the database close and cancellation of the active users.
func (a *app) beginSessionWithAction(w http.ResponseWriter, r *http.Request, id, sessionType, action string) (context.Context, *remoteSession, func(), bool) {
	return a.beginSession(w, r, id, sessionType, action, false)
}

// Only an explicit attachment may resume a detached session during its grace
// period. Ordinary operations require an attached session.
func (a *app) beginSessionForAttachment(w http.ResponseWriter, r *http.Request, id, sessionType, action string) (context.Context, *remoteSession, func(), bool) {
	return a.beginSession(w, r, id, sessionType, action, true)
}

func (a *app) beginSession(w http.ResponseWriter, r *http.Request, id, sessionType, action string, allowDetached bool) (context.Context, *remoteSession, func(), bool) {
	if a.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return nil, nil, nil, false
	}
	p := principal(r)
	ctx, cancel := context.WithCancel(r.Context())
	u := &sessionUse{cancel: cancel, token: p.token, action: action}
	a.sessionMu.Lock()
	a.mu.RLock()
	_, valid := a.operatorTokens[p.token]
	a.mu.RUnlock()
	if !valid {
		a.sessionMu.Unlock()
		cancel()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, nil, nil, false
	}
	if a.sessionUses == nil {
		a.sessionUses = make(map[string]map[*sessionUse]struct{})
	}
	if a.sessionUses[id] == nil {
		a.sessionUses[id] = make(map[*sessionUse]struct{})
	}
	a.sessionUses[id][u] = struct{}{}
	a.sessionMu.Unlock()
	var once sync.Once
	var cancelDeadline context.CancelFunc
	done := func() {
		once.Do(func() {
			cancel()
			if cancelDeadline != nil {
				cancelDeadline()
			}
			a.sessionMu.Lock()
			delete(a.sessionUses[id], u)
			if len(a.sessionUses[id]) == 0 {
				delete(a.sessionUses, id)
			}
			a.sessionMu.Unlock()
		})
	}
	registered := false
	defer func() {
		if !registered {
			done()
		}
	}()
	allowed, tenantErr := a.tenantSessionBusinessAllowed(ctx, p.UserID, id, action)
	if tenantErr != nil {
		http.Error(w, "tenant authorization unavailable", http.StatusServiceUnavailable)
		return nil, nil, nil, false
	}
	if !allowed {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return nil, nil, nil, false
	}
	s := &remoteSession{}
	settings := a.securitySettings()
	err := a.db.QueryRowContext(ctx, `SELECT s.id::text,g.gateway_id,COALESCE(s.device_id::text,'') ,host(s.target_host),s.target_port,s.session_type,COALESCE(s.user_id::text,''),s.expires_at,s.protocol,s.tls_fingerprint,COALESCE(s.ssh_identity_id::text,''),COALESCE(s.access_action,''),s.created_at
		FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id
		WHERE s.id::text=$1 AND s.user_id::text=$3
		AND ($2='' OR s.session_type=$2) AND s.status IN ('created','active')
		AND (s.login_token_hash IS NULL OR s.login_token_hash=$4)
		AND (s.detached_at IS NULL OR ($7::boolean AND s.detached_at+$5::int*interval '1 minute'>now()))
		AND s.created_at+$6::int*interval '1 hour'>now()
		AND s.expires_at>now() AND g.status='online' AND g.canteen_id IS NOT NULL
		AND (s.device_id IS NULL OR EXISTS (SELECT 1 FROM devices d WHERE d.id=s.device_id AND ((s.session_type='web' AND d.web_enabled) OR (s.session_type='ssh' AND d.ssh_enabled))))`, id, sessionType, p.UserID, p.token, settings.GraceMinutes, settings.MaxHours, allowDetached).
		Scan(&s.ID, &s.GatewayID, &s.DeviceID, &s.Host, &s.Port, &s.Type, &s.UserID, &s.ExpiresAt, &s.Protocol, &s.TLSFingerprint, &s.SSHIdentityID, &s.AccessAction, &s.CreatedAt)
	if s.DeviceID == "" && s.Host == "127.0.0.1" && s.Port == 22 && s.Type == "ssh" {
		s.TargetType = "gateway_self"
	}
	if err != nil {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return nil, nil, nil, false
	}
	if !sessionActionCompatible(s.AccessAction, action) {
		http.Error(w, "session purpose does not allow this operation", http.StatusNotFound)
		return nil, nil, nil, false
	}
	deadline := s.CreatedAt.Add(time.Duration(settings.MaxHours) * time.Hour)
	if !time.Now().Before(deadline) {
		http.Error(w, "session expired", http.StatusGone)
		return nil, nil, nil, false
	}
	ctx, cancelDeadline = context.WithDeadline(ctx, deadline)
	if ctx.Err() != nil {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return nil, nil, nil, false
	}
	res, err := a.db.ExecContext(ctx, `UPDATE remote_sessions SET status='active' WHERE id=$1::uuid AND status IN ('created','active') AND expires_at>now() AND (detached_at IS NULL OR ($2::boolean AND detached_at+$3::int*interval '1 minute'>now()))`, id, allowDetached, settings.GraceMinutes)
	if err != nil {
		http.Error(w, "session unavailable", http.StatusServiceUnavailable)
		return nil, nil, nil, false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		http.Error(w, "session unavailable", http.StatusNotFound)
		return nil, nil, nil, false
	}
	a.sessionMu.Lock()
	if ctx.Err() != nil {
		a.sessionMu.Unlock()
		http.Error(w, "session unavailable", http.StatusNotFound)
		return nil, nil, nil, false
	}
	a.mu.RLock()
	_, valid = a.operatorTokens[p.token]
	a.mu.RUnlock()
	if !valid || ctx.Err() != nil {
		a.sessionMu.Unlock()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return nil, nil, nil, false
	}
	a.sessionMu.Unlock()
	ctx = context.WithValue(ctx, sessionUseContextKey{}, u)
	context.AfterFunc(ctx, done)
	registered = true
	return ctx, s, done, true
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.auth(w, r) {
		return
	}
	p := principal(r)
	a.forgetLoginClass(r.Context(), p.token, p.UserID, p.ClientClass)
	err := a.closeLoginConnections(r.Context(), p.token)
	http.SetCookie(w, &http.Cookie{Name: "remote_ops_session", Path: "/api/v1", HttpOnly: true, Secure: operatorCookieSecure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
	if err != nil {
		http.Error(w, "remote session cleanup unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) pruneLoginTokens() {
	stale := []string{}
	a.mu.RLock()
	for token, login := range a.operatorTokens {
		if !time.Now().Before(a.applyLoginPolicy(login, time.Now()).ExpiresAt) {
			stale = append(stale, token)
		}
	}
	a.mu.RUnlock()
	for _, token := range stale {
		// A different server may have renewed this login in Redis.
		_, valid, err := a.loadLogin(context.Background(), token)
		if err == nil && !valid {
			a.closeLoginConnections(context.Background(), token)
		}
	}
}

func (a *app) cancelSessionLocked(id string) {
	if lease := a.webLeases[id]; lease != nil {
		if lease.timer != nil {
			lease.timer.Stop()
		}
		delete(a.webLeases, id)
	}
	for use := range a.sessionUses[id] {
		use.cancel()
	}
}

// acquireSFTPDownloadLease lets only a transfer that has authenticated, opened,
// and statted its remote file survive a page-detach. The lease is shared via
// PostgreSQL so another server instance can distinguish it from browsing work.
func (a *app) acquireSFTPDownloadLease(ctx context.Context, id string) (func(), error) {
	u, ok := ctx.Value(sessionUseContextKey{}).(*sessionUse)
	if !ok || ctx.Err() != nil {
		return nil, context.Canceled
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var status string
	var detached, unexpired bool
	if err = tx.QueryRowContext(ctx, `SELECT status,detached_at IS NOT NULL,expires_at>now() FROM remote_sessions WHERE id=$1::uuid FOR UPDATE`, id).Scan(&status, &detached, &unexpired); err != nil {
		return nil, err
	}
	if status != "active" || detached || !unexpired {
		return nil, errors.New("session unavailable")
	}
	var leaseID string
	err = tx.QueryRowContext(ctx, `INSERT INTO sftp_download_leases(session_id,expires_at) VALUES($1::uuid,now()+interval '3 minutes') RETURNING lease_id::text`, id).Scan(&leaseID)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	a.sessionMu.Lock()
	if ctx.Err() != nil {
		a.sessionMu.Unlock()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = a.db.ExecContext(cleanupCtx, `DELETE FROM sftp_download_leases WHERE lease_id=$1::uuid`, leaseID)
		return nil, context.Canceled
	}
	u.downloadLease = true
	u.downloadLeaseID = leaseID
	a.sessionMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = a.db.ExecContext(cleanupCtx, `DELETE FROM sftp_download_leases WHERE lease_id=$1::uuid`, leaseID)
			a.sessionMu.Lock()
			u.downloadLease = false
			u.downloadLeaseID = ""
			a.sessionMu.Unlock()
		})
	}, nil
}

// Attach returns a new generation. A delayed detach from a previous page or
// WebSocket cannot disconnect the new attachment.
func (a *app) attachSession(ctx context.Context, id string, p loginSession) (string, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	var attachment string
	err := a.db.QueryRowContext(ctx, `UPDATE remote_sessions SET attachment_id=gen_random_uuid(),detached_at=NULL,
		login_token_hash=COALESCE(login_token_hash,$3)
		WHERE id::text=$1 AND user_id::text=$2 AND (login_token_hash IS NULL OR login_token_hash=$3)
		AND status IN ('created','active') AND expires_at>now()
		AND (detached_at IS NULL OR detached_at+$4::int*interval '1 minute'>now())
		AND created_at+$5::int*interval '1 hour'>now()
		RETURNING attachment_id::text`, id, p.UserID, p.token, a.securitySettings().GraceMinutes, a.securitySettings().MaxHours).Scan(&attachment)
	if err == nil {
		current, _ := ctx.Value(sessionUseContextKey{}).(*sessionUse)
		for use := range a.sessionUses[id] {
			if use != current && !use.downloadLease {
				use.cancel()
			}
		}
	}
	return attachment, err
}

func (a *app) attachSFTP(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, _, done, ok := a.beginSessionForAttachment(w, r, id, "ssh", "sftp_list")
	if !ok {
		return
	}
	defer done()
	attachment, err := a.attachSession(ctx, id, principal(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	jsonOut(w, map[string]any{"attachmentId": attachment})
}

func (a *app) sftpActivity(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		AttachmentID string `json:"attachmentId"`
	}
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	if body.AttachmentID == "" {
		http.Error(w, "attachmentId is required", http.StatusBadRequest)
		return
	}
	ctx, _, done, ok := a.beginSessionWithAction(w, r, id, "ssh", "sftp_list")
	if !ok {
		return
	}
	defer done()
	expiry, ok, err := a.touchRemoteSession(ctx, id, principal(r), body.AttachmentID)
	if err != nil {
		http.Error(w, "session unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, ok, err := a.touchLogin(ctx, principal(r))
	if err != nil || !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	jsonOut(w, map[string]any{"expiresAt": expiry, "loginExpiresAt": p.ExpiresAt, "absoluteExpiresAt": p.AbsoluteExpiresAt, "securitySettings": a.securitySettings()})
}

func (a *app) detachAttachment(ctx context.Context, id string, p loginSession, attachment string) (bool, error) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	var detached string
	err := a.db.QueryRowContext(ctx, `UPDATE remote_sessions SET detached_at=COALESCE(detached_at,now())
		WHERE id::text=$1 AND user_id::text=$2 AND login_token_hash=$3 AND attachment_id::text=$4
		AND status IN ('created','active') RETURNING id::text`, id, p.UserID, p.token, attachment).Scan(&detached)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for use := range a.sessionUses[id] {
		if !use.downloadLease {
			use.cancel()
		}
	}
	return true, nil
}

func (a *app) detachSession(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := principal(r)
	allowed, err := a.tenantSessionOwnerAllowed(r.Context(), p.UserID, id)
	if err != nil {
		http.Error(w, "session unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	var body struct {
		AttachmentID string `json:"attachmentId"`
	}
	if !decodeManagementJSON(w, r, &body) {
		return
	}
	if body.AttachmentID == "" {
		http.Error(w, "attachmentId is required", http.StatusBadRequest)
		return
	}
	detached, err := a.detachAttachment(r.Context(), id, p, body.AttachmentID)
	if err != nil {
		http.Error(w, "session unavailable", http.StatusServiceUnavailable)
		return
	}
	jsonOut(w, map[string]any{"id": id, "detached": detached})
}

// API mutations cancel immediately in this process. This check also catches
// revocations committed by another Server connected to the same database.
func (a *app) revalidateActiveSessions(ctx context.Context) {
	a.sessionMu.Lock()
	if len(a.sessionUses) == 0 {
		a.sessionMu.Unlock()
		return
	}
	type useSnapshot struct {
		use             *sessionUse
		leaseID, action string
	}
	snapshot := make(map[string][]useSnapshot, len(a.sessionUses))
	ids := make([]string, 0, len(a.sessionUses))
	leaseArgs := []string{}
	for id, uses := range a.sessionUses {
		ids = append(ids, id)
		for use := range uses {
			leaseID, action := use.downloadLeaseID, use.action
			snapshot[id] = append(snapshot[id], useSnapshot{use: use, leaseID: leaseID, action: action})
			if leaseID != "" {
				leaseArgs = append(leaseArgs, leaseID)
			}
		}
	}
	a.sessionMu.Unlock()
	rows, err := a.db.QueryContext(ctx, `SELECT s.id::text,COALESCE(s.user_id::text,''),COALESCE(s.access_action,''),s.detached_at IS NOT NULL,EXISTS(SELECT 1 FROM sftp_download_leases l WHERE l.session_id=s.id AND l.expires_at>now()) FROM remote_sessions s WHERE s.id=ANY($1::uuid[]) AND s.status IN ('created','active') AND s.expires_at>now() AND (s.device_id IS NULL OR EXISTS (SELECT 1 FROM devices d WHERE d.id=s.device_id AND ((s.session_type='web' AND d.web_enabled) OR (s.session_type='ssh' AND d.ssh_enabled))))`, ids)
	type state struct {
		user, purpose    string
		detached, leased bool
	}
	states := map[string]state{}
	if err == nil {
		for rows.Next() {
			var id string
			var value state
			if rows.Scan(&id, &value.user, &value.purpose, &value.detached, &value.leased) == nil {
				states[id] = value
			}
		}
		err = rows.Err()
		rows.Close()
	}
	validLeases := map[string]bool{}
	if err == nil && len(leaseArgs) > 0 {
		leaseRows, e := a.db.QueryContext(ctx, `SELECT lease_id::text FROM sftp_download_leases WHERE lease_id=ANY($1::uuid[]) AND expires_at>now()`, leaseArgs)
		if e != nil {
			err = e
		} else {
			for leaseRows.Next() {
				var lid string
				if leaseRows.Scan(&lid) == nil {
					validLeases[lid] = true
				}
			}
			if e = leaseRows.Err(); e != nil {
				err = e
			}
			leaseRows.Close()
		}
	}
	cancelUse := map[*sessionUse]bool{}
	cancelIfLeaseUnchanged := map[*sessionUse]string{}
	for id, uses := range snapshot {
		value, exists := states[id]
		if err != nil || !exists || value.user == "" {
			for _, item := range uses {
				cancelUse[item.use] = true
			}
			continue
		}
		purposeOK, _ := a.tenantSessionBusinessAllowed(ctx, value.user, id, value.purpose)
		for _, item := range uses {
			if value.detached && (!strings.HasPrefix(item.action, "sftp_download") || item.leaseID == "" || !validLeases[item.leaseID]) {
				cancelUse[item.use] = true
				cancelIfLeaseUnchanged[item.use] = item.leaseID
				continue
			}
			actionOK, _ := a.tenantSessionBusinessAllowed(ctx, value.user, id, item.action)
			if !purposeOK || !actionOK {
				cancelUse[item.use] = true
			}
		}
	}
	a.sessionMu.Lock()
	for id, uses := range a.sessionUses {
		for use := range uses {
			if cancelUse[use] {
				if snapshotLease, conditional := cancelIfLeaseUnchanged[use]; conditional && use.downloadLeaseID != snapshotLease {
					continue
				}
				use.cancel()
			}
		}
		if len(uses) == 0 {
			delete(a.sessionUses, id)
		}
	}
	a.sessionMu.Unlock()
}

// Both state change and its audit record commit in one statement.
func (a *app) endSession(ctx context.Context, id string, p loginSession) (bool, error) {
	allowed, err := a.tenantSessionOwnerAllowed(ctx, p.UserID, id)
	if err != nil {
		return false, err
	}
	if !allowed {
		return false, nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	return a.endSessionLocked(ctx, id, p)
}

func (a *app) endSessionLocked(ctx context.Context, id string, p loginSession) (bool, error) {
	var ended string
	err := a.db.QueryRowContext(ctx, `WITH ended AS (
		UPDATE remote_sessions SET status='closed',last_active_at=now(),ended_at=now()
		WHERE id::text=$1 AND user_id::text=$2 AND status IN ('created','active') RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($2,'')::uuid,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_closed','session_close','success',s.created_at,now()
		FROM ended s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING session_id
	) SELECT id::text FROM ended`, id, p.UserID).Scan(&ended)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	a.cancelSessionLocked(ended)
	return true, nil
}

// A login may have disconnected remote sessions with no live request to
// cancel. Close those records as well when the login is revoked or expires.
func (a *app) closeSessionsForLogin(ctx context.Context, token string) error {
	if a.db == nil || token == "" {
		return nil
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	for _, uses := range a.sessionUses {
		for use := range uses {
			if use.token == token {
				use.cancel()
			}
		}
	}
	rows, err := a.db.QueryContext(ctx, `WITH ended AS (
		UPDATE remote_sessions SET status='closed',ended_at=now()
		WHERE login_token_hash=$1 AND status IN ('created','active') RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'login_ended','session_close','success',s.created_at,now()
		FROM ended s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING session_id
	) SELECT id::text FROM ended`, token)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		a.cancelSessionLocked(id)
	}
	return rows.Err()
}

func (a *app) closeExpiredLoginSessions(ctx context.Context) {
	rows, err := a.db.QueryContext(ctx, `SELECT DISTINCT login_token_hash FROM remote_sessions
		WHERE status IN ('created','active') AND login_token_hash IS NOT NULL`)
	if err != nil {
		return
	}
	var tokens []string
	for rows.Next() {
		var token string
		if rows.Scan(&token) == nil {
			tokens = append(tokens, token)
		}
	}
	rows.Close()
	for _, token := range tokens {
		_, valid, err := a.loadLogin(ctx, token)
		if err == nil && !valid {
			if err := a.closeSessionsForLogin(ctx, token); err != nil {
				log.Printf("close expired login sessions: %v", err)
			}
		}
	}
}

func (a *app) expireSessions(ctx context.Context) {
	if a.db == nil {
		return
	}
	a.closeExpiredLoginSessions(ctx)
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	_, _ = a.db.ExecContext(ctx, `DELETE FROM sftp_download_leases WHERE expires_at<=now()`)
	detachedRows, detachedErr := a.db.QueryContext(ctx, `UPDATE remote_sessions s SET status='closed',ended_at=now()
		WHERE s.detached_at IS NOT NULL AND s.detached_at+$1::int*interval '1 minute'<=now()
		AND s.status IN ('created','active') AND NOT EXISTS(SELECT 1 FROM sftp_download_leases l WHERE l.session_id=s.id AND l.expires_at>now()) RETURNING s.id::text`, a.securitySettings().GraceMinutes)
	if detachedErr == nil {
		for detachedRows.Next() {
			var id string
			if detachedRows.Scan(&id) == nil {
				a.cancelSessionLocked(id)
			}
		}
		detachedRows.Close()
	}
	rows, err := a.db.QueryContext(ctx, `WITH ended AS (
		UPDATE remote_sessions SET status='expired',last_active_at=now(),ended_at=now()
		WHERE status IN ('created','active') AND (created_at+$1::int*interval '1 hour'<=now()
		 OR (expires_at<=now() AND NOT EXISTS(SELECT 1 FROM sftp_download_leases l WHERE l.session_id=remote_sessions.id AND l.expires_at>now()))) RETURNING *
	), logged AS (
		INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT s.user_id,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,'session_expired','session_expire','success',s.created_at,now()
		FROM ended s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id RETURNING session_id
	) SELECT id::text FROM ended`, a.securitySettings().MaxHours)
	if err != nil {
		log.Printf("expire sessions: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			a.cancelSessionLocked(id)
		}
	}
}

func (a *app) recordSessionAudit(ctx context.Context, r *http.Request, s *remoteSession, action, outcome string, started time.Time) {
	if a.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err := a.db.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,canteen_id,gateway_id,session_id,session_type,target_host,target_port,result,action,outcome,started_at,ended_at)
		SELECT NULLIF($1,'')::uuid,c.school_id,g.canteen_id,g.id,s.id,s.session_type,s.target_host,s.target_port,$3||':'||$4,$3,$4,$5,now()
		FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id JOIN canteens c ON c.id=g.canteen_id WHERE s.id=$2::uuid`,
		principal(r).UserID, s.ID, action, outcome, started)
	if err != nil {
		log.Printf("session audit %s: %v", action, err)
	}
}
