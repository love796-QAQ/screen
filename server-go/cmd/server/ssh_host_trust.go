package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"golang.org/x/crypto/ssh"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var errSSHHostKeyCaptured = errors.New("ssh host key captured")
var errHostTrustConflict = errors.New("ssh host trust compare-and-swap conflict")

type sshHostTrustError struct{ State, Target, OldFingerprint, NewFingerprint, PublicKey, Algorithm string }

func (e *sshHostTrustError) Error() string { return "ssh host trust " + e.State }

type sshHostTrust struct {
	GatewayRowID, GatewayID, OrganizationID, TargetRef string
	Port                                               int
}

func sshKeyFingerprint(key ssh.PublicKey) string { return ssh.FingerprintSHA256(key) }
func sshAuthorizedKey(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func (a *app) sshTrustTarget(ctx context.Context, s *remoteSession) (sshHostTrust, error) {
	if s == nil || s.GatewayID == "" || s.Port < 1 || s.Port > 65535 {
		return sshHostTrust{}, errors.New("invalid SSH target")
	}
	ref := s.Host
	if s.DeviceID != "" {
		ref = s.DeviceID
	}
	if s.TargetType == "gateway_self" {
		ref = "gateway_self"
	}
	var t sshHostTrust
	err := a.db.QueryRowContext(ctx, `SELECT g.id::text,g.gateway_id,c.school_id::text FROM gateways g JOIN canteens c ON c.id=g.canteen_id JOIN schools sc ON sc.id=c.school_id WHERE g.gateway_id=$1 AND g.deleted_at IS NULL AND c.deleted_at IS NULL AND c.state='active' AND sc.deleted_at IS NULL AND sc.suspended_at IS NULL`, s.GatewayID).Scan(&t.GatewayRowID, &t.GatewayID, &t.OrganizationID)
	t.TargetRef, t.Port = ref, s.Port
	return t, err
}

// probeSSHHostKey stops at host-key exchange; it configures no authentication
// method, so it cannot send a password or sign with an operator private key.
func (a *app) probeSSHHostKey(ctx context.Context, s *remoteSession) (ssh.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, sshHandshakeTimeout)
	defer cancel()
	conn, err := a.dialSessionTarget(ctx, s)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return probeSSHHostKeyConn(ctx, conn, net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
}

func probeSSHHostKeyConn(ctx context.Context, conn net.Conn, target string) (ssh.PublicKey, error) {
	// NewClientConn does not consistently interrupt a blocked read when only its
	// Config timeout expires.  A deadline and the context close guarantee this
	// probe cannot strand a request (and are cleared before returning).
	_ = conn.SetDeadline(time.Now().Add(sshHandshakeTimeout))
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer func() { close(done); _ = conn.SetDeadline(time.Time{}) }()
	var captured ssh.PublicKey
	cfg := &ssh.ClientConfig{User: "host-key-probe", HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error { captured = key; return errSSHHostKeyCaptured }, Timeout: sshHandshakeTimeout}
	_, _, _, err := ssh.NewClientConn(conn, target, cfg)
	if captured == nil {
		return nil, err
	}
	return captured, nil
}
func (a *app) trustedSSHHostKey(ctx context.Context, s *remoteSession) (sshHostTrust, ssh.PublicKey, string, error) {
	t, err := a.sshTrustTarget(ctx, s)
	if err != nil {
		return t, nil, "", err
	}
	var raw, fp string
	err = a.db.QueryRowContext(ctx, `SELECT public_key,fingerprint FROM ssh_host_trusts WHERE organization_id=$1::uuid AND gateway_id=$2::uuid AND target_ref=$3 AND target_port=$4`, t.OrganizationID, t.GatewayRowID, t.TargetRef, t.Port).Scan(&raw, &fp)
	if err != nil {
		return t, nil, "", err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
	return t, key, fp, err
}

// saveSSHHostTrust implements the confirmation as a real compare-and-swap.
// Empty expectedFingerprint creates only an absent pin; a non-empty one can
// replace only the value the reviewer saw.  The audit record is committed in
// the same transaction, so a successful response is always auditable.
func (a *app) saveSSHHostTrust(ctx context.Context, t sshHostTrust, s *remoteSession, key ssh.PublicKey, expectedFingerprint, userID string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	fp := sshKeyFingerprint(key)
	args := []any{t.OrganizationID, t.GatewayRowID, t.TargetRef, t.Port, sshAuthorizedKey(key), fp, key.Type(), userID}
	var result sql.Result
	if expectedFingerprint == "" {
		result, err = tx.ExecContext(ctx, `INSERT INTO ssh_host_trusts(organization_id,gateway_id,target_ref,target_port,public_key,fingerprint,algorithm,confirmed_by) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,NULLIF($8,'')::uuid) ON CONFLICT(organization_id,gateway_id,target_ref,target_port) DO NOTHING`, args...)
	} else {
		args = append(args, expectedFingerprint)
		result, err = tx.ExecContext(ctx, `UPDATE ssh_host_trusts SET public_key=$5,fingerprint=$6,algorithm=$7,confirmed_by=NULLIF($8,'')::uuid,confirmed_at=now() WHERE organization_id=$1::uuid AND gateway_id=$2::uuid AND target_ref=$3 AND target_port=$4 AND fingerprint=$9`, args...)
	}
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errHostTrustConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(user_id,school_id,gateway_id,session_id,target_host,target_port,action,outcome,result,started_at,ended_at) VALUES(NULLIF($1,'')::uuid,$2::uuid,$3::uuid,NULLIF($4,'')::uuid,$5::inet,$6,'ssh_host_trust_confirm','success',$7,now(),now())`, userID, t.OrganizationID, t.GatewayRowID, s.ID, s.Host, s.Port, fp); err != nil {
		return err
	}
	return tx.Commit()
}
func (a *app) ensureSSHHostTrust(ctx context.Context, s *remoteSession) (ssh.HostKeyCallback, error) {
	observed, err := a.probeSSHHostKey(ctx, s)
	if err != nil {
		return nil, err
	}
	_, pinned, old, err := a.trustedSSHHostKey(ctx, s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &sshHostTrustError{State: "untrusted", Target: net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), NewFingerprint: sshKeyFingerprint(observed), PublicKey: sshAuthorizedKey(observed), Algorithm: observed.Type()}
	}
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(observed.Marshal(), pinned.Marshal()) {
		return nil, &sshHostTrustError{State: "changed", Target: net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), OldFingerprint: old, NewFingerprint: sshKeyFingerprint(observed), PublicKey: sshAuthorizedKey(observed), Algorithm: observed.Type()}
	}
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if !bytes.Equal(key.Marshal(), pinned.Marshal()) {
			return errors.New("SSH host key changed after verification")
		}
		return nil
	}, nil
}

func (a *app) hostTrustSession(id string, ctx context.Context) (*remoteSession, error) {
	s := &remoteSession{}
	err := a.db.QueryRowContext(ctx, `SELECT s.id::text,g.gateway_id,COALESCE(s.device_id::text,''),host(s.target_host),s.target_port,s.session_type,COALESCE(s.access_action,'') FROM remote_sessions s JOIN gateways g ON g.id=s.gateway_id WHERE s.id::text=$1 AND s.session_type='ssh' AND s.status IN ('created','active') AND s.expires_at>now()`, id).Scan(&s.ID, &s.GatewayID, &s.DeviceID, &s.Host, &s.Port, &s.Type, &s.AccessAction)
	// Gateway-self sessions use the Agent's loopback target, at any configured
	// port.  An arbitrary temporary IP intentionally remains IP+port scoped;
	// it must never inherit the gateway-self pin merely because it has no device.
	if s.DeviceID == "" && s.Host == "127.0.0.1" {
		s.TargetType = "gateway_self"
	}
	return s, err
}
func (a *app) sshHostTrustSession(w http.ResponseWriter, r *http.Request, id string) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	s, err := a.hostTrustSession(id, r.Context())
	if err != nil {
		http.Error(w, "session unavailable", 404)
		return
	}
	ok, err := a.tenantSessionBusinessAllowed(r.Context(), principal(r).UserID, id, s.AccessAction)
	if err != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !ok {
		http.Error(w, "session unavailable", 404)
		return
	}
	key, err := a.probeSSHHostKey(r.Context(), s)
	if err != nil {
		http.Error(w, "unable to read SSH host key", 502)
		return
	}
	_, _, old, e := a.trustedSSHHostKey(r.Context(), s)
	state := "untrusted"
	if e == nil {
		state = "trusted"
		if old != sshKeyFingerprint(key) {
			state = "changed"
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		http.Error(w, "SSH host trust unavailable", 503)
		return
	}
	canConfirm, confirmErr := a.tenantSessionBusinessAllowed(r.Context(), principal(r).UserID, id, "ssh.hosttrust.manage")
	if confirmErr != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	jsonOut(w, map[string]any{"state": state, "target": net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), "algorithm": key.Type(), "fingerprint": sshKeyFingerprint(key), "publicKey": sshAuthorizedKey(key), "oldFingerprint": old, "canConfirm": canConfirm})
}
func (a *app) confirmSSHHostTrust(w http.ResponseWriter, r *http.Request) {
	if !a.auth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		SessionID           string `json:"sessionId"`
		PublicKey           string `json:"publicKey"`
		ExpectedFingerprint string `json:"expectedFingerprint"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.SessionID == "" {
		http.Error(w, "invalid JSON", 400)
		return
	}
	ok, err := a.tenantSessionBusinessAllowed(r.Context(), principal(r).UserID, req.SessionID, "ssh.hosttrust.manage")
	if err != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !ok {
		http.Error(w, "administrator host-trust permission required", 403)
		return
	}
	s, err := a.hostTrustSession(req.SessionID, r.Context())
	if err != nil {
		http.Error(w, "session unavailable", 404)
		return
	}
	expected, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
	if err != nil {
		http.Error(w, "invalid SSH public key", 400)
		return
	}
	observed, err := a.probeSSHHostKey(r.Context(), s)
	if err != nil {
		http.Error(w, "unable to read SSH host key", 502)
		return
	}
	if !bytes.Equal(expected.Marshal(), observed.Marshal()) {
		http.Error(w, "SSH host key changed; do not trust it until rechecked", 409)
		return
	}
	t, err := a.sshTrustTarget(r.Context(), s)
	if err != nil {
		http.Error(w, "trust target unavailable", 409)
		return
	}
	fp := sshKeyFingerprint(observed)
	// The preview is a security decision, not merely an advisory value.  Make
	// the write conditional on the pin it displayed: an empty expected value
	// may create only an absent row, while a non-empty value may replace only
	// that exact stored fingerprint.  This prevents two administrators from
	// silently overwriting each other's host-key decision.
	if err := a.saveSSHHostTrust(r.Context(), t, s, observed, req.ExpectedFingerprint, principal(r).UserID); err != nil {
		if errors.Is(err, errHostTrustConflict) {
			http.Error(w, "saved SSH host trust changed; recheck before updating", 409)
			return
		}
		http.Error(w, "unable to save SSH host trust", 503)
		return
	}
	jsonOut(w, map[string]any{"state": "trusted", "fingerprint": fp, "algorithm": observed.Type()})
}

// sshHostTrustSettings is intentionally limited to the recorded managed
// device/gateway target; callers cannot provide an IP, port, or credentials.
func (a *app) sshHostTrustSettings(w http.ResponseWriter, r *http.Request, id string, gateway bool) {
	if !a.auth(w, r) {
		return
	}
	action := "device.settings.manage"
	allowed := false
	var err error
	if gateway {
		action = "gateway.settings.manage"
		allowed, err = a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, action)
	} else {
		allowed, err = a.tenantDeviceAllowed(r.Context(), principal(r).UserID, id, action)
	}
	if err != nil {
		http.Error(w, "tenant authorization unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "managed target unavailable or access denied", 404)
		return
	}
	s := &remoteSession{Type: "ssh", Port: 22}
	if gateway {
		err = a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,'', '127.0.0.1',COALESCE(x.port,22) FROM gateways g LEFT JOIN ssh_connection_settings x ON x.gateway_id=g.id WHERE g.gateway_id=$1`, id).Scan(&s.GatewayID, &s.DeviceID, &s.Host, &s.Port)
		s.TargetType = "gateway_self"
	} else {
		err = a.db.QueryRowContext(r.Context(), `SELECT g.gateway_id,d.id::text,host(d.current_ip),COALESCE(x.port,d.ssh_port) FROM devices d JOIN gateways g ON g.id=d.gateway_id LEFT JOIN ssh_connection_settings x ON x.device_id=d.id WHERE d.id::text=$1 AND d.ssh_enabled AND d.ssh_port IS NOT NULL`, id).Scan(&s.GatewayID, &s.DeviceID, &s.Host, &s.Port)
	}
	if err != nil {
		http.Error(w, "managed SSH target unavailable", 404)
		return
	}
	if r.Method == http.MethodGet {
		t, e := a.sshTrustTarget(r.Context(), s)
		if e != nil {
			http.Error(w, "trust unavailable", 503)
			return
		}
		var fp, at string
		e = a.db.QueryRowContext(r.Context(), `SELECT fingerprint,confirmed_at::text FROM ssh_host_trusts WHERE organization_id=$1::uuid AND gateway_id=$2::uuid AND target_ref=$3 AND target_port=$4`, t.OrganizationID, t.GatewayRowID, t.TargetRef, t.Port).Scan(&fp, &at)
		if errors.Is(e, sql.ErrNoRows) {
			jsonOut(w, map[string]any{"state": "untrusted"})
			return
		}
		if e != nil {
			http.Error(w, "trust unavailable", 503)
			return
		}
		jsonOut(w, map[string]any{"state": "trusted", "fingerprint": fp, "confirmedAt": at})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	// Reading an existing pin must work while a gateway is offline.  Only a
	// network probe/confirmation requires an online tunnel.
	var gatewayOnline bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT status='online' FROM gateways WHERE gateway_id=$1`, s.GatewayID).Scan(&gatewayOnline); err != nil || !gatewayOnline {
		http.Error(w, "managed SSH target unavailable", 404)
		return
	}
	var req struct {
		PublicKey           string `json:"publicKey"`
		ExpectedFingerprint string `json:"expectedFingerprint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", 400)
		return
	}
	key, e := a.probeSSHHostKey(r.Context(), s)
	if e != nil {
		http.Error(w, "unable to read SSH host key", 502)
		return
	}
	if req.PublicKey != "" {
		ok, e := func() (bool, error) {
			if gateway {
				return a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "ssh.hosttrust.manage")
			}
			return a.tenantDeviceAllowed(r.Context(), principal(r).UserID, id, "ssh.hosttrust.manage")
		}()
		if e != nil {
			http.Error(w, "tenant authorization unavailable", 503)
			return
		}
		if !ok {
			http.Error(w, "administrator host-trust permission required", 403)
			return
		}
		expected, _, _, _, e := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
		if e != nil {
			http.Error(w, "invalid SSH public key", 400)
			return
		}
		if !bytes.Equal(expected.Marshal(), key.Marshal()) {
			http.Error(w, "SSH host key changed; do not trust it until rechecked", 409)
			return
		}
		t, e := a.sshTrustTarget(r.Context(), s)
		if e != nil {
			http.Error(w, "trust unavailable", 503)
			return
		}
		fp := sshKeyFingerprint(key)
		if e := a.saveSSHHostTrust(r.Context(), t, s, key, req.ExpectedFingerprint, principal(r).UserID); e != nil {
			if errors.Is(e, errHostTrustConflict) {
				http.Error(w, "saved SSH host trust changed; recheck before updating", 409)
				return
			}
			http.Error(w, "unable to save SSH host trust", 503)
			return
		}
		jsonOut(w, map[string]any{"state": "trusted", "fingerprint": fp, "algorithm": key.Type()})
		return
	}
	canConfirm := false
	if gateway {
		canConfirm, _ = a.tenantGatewayAllowed(r.Context(), principal(r).UserID, id, "ssh.hosttrust.manage")
	} else {
		canConfirm, _ = a.tenantDeviceAllowed(r.Context(), principal(r).UserID, id, "ssh.hosttrust.manage")
	}
	jsonOut(w, map[string]any{"state": "probe", "target": net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), "algorithm": key.Type(), "fingerprint": sshKeyFingerprint(key), "publicKey": sshAuthorizedKey(key), "canConfirm": canConfirm})
}
