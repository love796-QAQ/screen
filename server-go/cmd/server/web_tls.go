package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type tlsPreview struct {
	Fingerprint string    `json:"fingerprint"`
	Subject     string    `json:"subject"`
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"`
}

type tlsPreviewGrant struct{ SessionID, Fingerprint, Nonce string }

func webHTTPSUpgradeTarget(s *remoteSession, tlsPort int) (*remoteSession, bool) {
	if s == nil || s.DeviceID == "" || sessionWebProtocol(s) != "http" || s.Port < 1 || s.Port > 65535 || tlsPort < 1 || tlsPort > 65535 {
		return nil, false
	}
	secure := *s
	secure.Protocol, secure.Port = "https", tlsPort
	return &secure, true
}

// discoveredHTTPSPort derives the only permissible upgrade destination from
// this same managed device's recorded HTTP endpoint and HTTPS scan result.
// No browser value participates in target selection.
func (a *app) discoveredHTTPSPort(ctx context.Context, s *remoteSession) (int, error) {
	var port int
	err := a.db.QueryRowContext(ctx, `SELECT svc.port FROM devices d JOIN gateways g ON g.id=d.gateway_id
		JOIN network_scan_tasks task ON task.gateway_id=g.id
		JOIN network_scan_hosts h ON h.scan_task_id=task.id AND h.ip=d.current_ip
		JOIN network_scan_services svc ON svc.scan_host_id=h.id
		WHERE d.id=$1::uuid AND g.gateway_id=$2 AND d.web_enabled AND d.web_protocol='http' AND d.web_port=$3
		AND svc.protocol='https' AND svc.port BETWEEN 1 AND 65535
		ORDER BY CASE WHEN svc.port=443 THEN 0 ELSE 1 END, h.created_at DESC, svc.port LIMIT 1`, s.DeviceID, s.GatewayID, s.Port).Scan(&port)
	return port, err
}

// previewDeviceTLS performs only a bounded TLS handshake over the already
// authorized Agent tunnel. No HTTP request, device cookie, or credentials are
// sent before a human confirms the displayed leaf certificate fingerprint.
func (a *app) previewDeviceTLS(ctx context.Context, s *remoteSession) (tlsPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	conn, err := a.dialSessionTarget(ctx, s)
	if err != nil {
		return tlsPreview{}, err
	}
	defer conn.Close()
	tlsConn := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}) // fingerprint is verified only after explicit confirmation
	if err = tlsConn.HandshakeContext(ctx); err != nil {
		return tlsPreview{}, err
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return tlsPreview{}, errors.New("device certificate missing")
	}
	cert := state.PeerCertificates[0]
	if time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return tlsPreview{}, errors.New("device certificate expired or not yet valid")
	}
	digest := sha256.Sum256(cert.Raw)
	return tlsPreview{Fingerprint: hex.EncodeToString(digest[:]), Subject: cert.Subject.String(), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter}, nil
}

func (a *app) trustedDeviceTLS(ctx context.Context, s *remoteSession) (string, error) {
	if s == nil || s.DeviceID == "" {
		return "", sql.ErrNoRows
	}
	var fingerprint string
	err := a.db.QueryRowContext(ctx, `SELECT t.fingerprint
		FROM device_tls_trusts t JOIN gateways g ON g.id=t.gateway_id
		WHERE g.gateway_id=$1 AND t.device_id=$2::uuid AND t.target_host=$3::inet AND t.target_port=$4`,
		s.GatewayID, s.DeviceID, s.Host, s.Port).Scan(&fingerprint)
	return fingerprint, err
}

func (a *app) storeDeviceTLS(ctx context.Context, s *remoteSession, fingerprint string, p loginSession) error {
	if s == nil || s.DeviceID == "" || len(fingerprint) != 64 {
		return errors.New("invalid device certificate trust target")
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO device_tls_trusts(gateway_id,device_id,target_host,target_port,fingerprint,confirmed_by)
		SELECT g.id,$2::uuid,$3::inet,$4,$5,NULLIF($6,'')::uuid FROM gateways g
		WHERE g.gateway_id=$1
		ON CONFLICT(gateway_id,device_id,target_host,target_port) DO UPDATE
		SET fingerprint=EXCLUDED.fingerprint,confirmed_by=EXCLUDED.confirmed_by,confirmed_at=now()`,
		s.GatewayID, s.DeviceID, s.Host, s.Port, fingerprint, p.UserID)
	return err
}

func secureSessionWithFingerprint(s *remoteSession, fingerprint string, tlsPort int) *remoteSession {
	secure, ok := webHTTPSUpgradeTarget(s, tlsPort)
	if !ok || len(fingerprint) != 64 {
		return nil
	}
	secure.TLSFingerprint = fingerprint
	return secure
}

func tlsPreviewKey(cookie string) string { return webGrantKey("tls-preview", cookie) }
func tlsUpgradeKey(cookie string) string { return webGrantKey("tls-upgrade", cookie) }

func encodeTLSPreview(sessionID string, p tlsPreview, nonce string) string {
	b, _ := json.Marshal(tlsPreviewGrant{SessionID: sessionID, Fingerprint: p.Fingerprint, Nonce: nonce})
	return string(b)
}

func decodeTLSPreview(raw, sessionID, nonce string) (string, bool) {
	var grant tlsPreviewGrant
	if json.Unmarshal([]byte(raw), &grant) != nil || grant.SessionID != sessionID || grant.Nonce != nonce || len(grant.Fingerprint) != 64 || len(nonce) != 43 {
		return "", false
	}
	_, err := hex.DecodeString(grant.Fingerprint)
	return grant.Fingerprint, err == nil
}

func tlsConfirmationHTML(p tlsPreview, changed bool, origin, next, nonce, host string) string {
	heading := "确认设备 HTTPS 证书"
	message := "该设备使用自签名或非受信任证书。确认后，仅此网关、此设备、此 IP 的 HTTPS 443 将固定校验下列指纹。"
	if changed {
		heading = "设备证书已变更"
		message = "已保存的设备证书与当前证书不一致，已阻断连接。请核对设备后重新确认。"
	}
	return "<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width,initial-scale=1\"><link rel=stylesheet href=\"/scrollbars.css?v=1\"><title>" + heading + "</title><style>:root{color:#172554;background:#f4f5ff;font:16px ui-sans-serif,system-ui,-apple-system,\"Microsoft YaHei\",sans-serif}*{box-sizing:border-box}body{margin:0;min-height:100vh;padding:32px 16px;background:#f4f5ff}.card{width:min(100%,620px);margin:auto;padding:28px;border:1px solid #dedcff;border-radius:22px;background:#fff}.mark{font-size:22px}.eyebrow{margin:14px 0 5px;color:#6d28d9}.changed .eyebrow{color:#b45309}h1{margin:0;font-size:24px}p{line-height:1.65;color:#52617a}.target,code{display:block;margin:18px 0;padding:14px;border-radius:12px;overflow-wrap:anywhere}.target{background:#f5f3ff;color:#4c1d95;font-weight:750}code{background:#111827;color:#e9d5ff;white-space:pre-wrap}dl{border-top:1px solid #e7e7f3}dt{margin-top:13px;color:#667085}dd{margin:3px 0}.actions{display:flex;gap:10px}.primary,.cancel{min-height:44px;padding:10px 15px;border-radius:10px;font:inherit;font-weight:700}.primary{border:0;background:#6d28d9;color:#fff}.cancel{color:#5b21b6;text-decoration:none}@media(max-width:480px){body{padding:16px}.card{padding:22px 18px}.actions{flex-direction:column}.primary,.cancel{text-align:center;width:100%}}</style><main class=\"card " + map[bool]string{true: "changed"}[changed] + "\"><div class=mark aria-hidden=true>▣</div><div class=eyebrow>设备身份核验</div><h1>" + heading + "</h1><p>" + message + "</p><div class=target>" + htmlEscape(host) + ":443</div><dl><dt>证书主体</dt><dd>" + htmlEscape(p.Subject) + "</dd><dt>有效期</dt><dd>" + p.NotBefore.Local().Format("2006-01-02 15:04:05") + " 至 " + p.NotAfter.Local().Format("2006-01-02 15:04:05") + "</dd></dl><code>SHA-256\n" + p.Fingerprint + "</code><form method=post action=\"" + htmlEscape(strings.TrimSuffix(origin, "/")+"/__remote_ops/upgrade-https") + "\"><input type=hidden name=next value=\"" + htmlEscape(next) + "\"><input type=hidden name=nonce value=\"" + htmlEscape(nonce) + "\"><div class=actions><button class=primary type=submit>我已核对，信任并继续</button><a class=cancel href=\"" + htmlEscape(next) + "\">取消</a></div></form></main><script>" + tlsPresenceScript(origin) + "</script>"
}

// writeTLSConfirmationPage deliberately overrides the proxy-wide no-referrer
// policy. The page's same-origin POST is protected by a mandatory exact Origin,
// Fetch Metadata when supplied, an administrator role, and a one-time nonce.
// no-referrer makes browsers serialize that form's Origin as "null" on HTTP,
// which would make the confirmation impossible while weakening none of those
// checks is unacceptable.
func writeTLSConfirmationPage(w http.ResponseWriter, p tlsPreview, changed bool, origin, next, nonce, host string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", tlsConfirmationCSP(origin))
	w.Header().Set("Referrer-Policy", "same-origin")
	_, _ = w.Write([]byte(tlsConfirmationHTML(p, changed, origin, next, nonce, host)))
}

func tlsPresenceScript(origin string) string {
	return `(()=>{let p;try{p=new EventSource(` + strconv.Quote(strings.TrimSuffix(origin, "/")+`/__remote_ops/presence`) + `)}catch(_){}addEventListener("pagehide",()=>p&&p.close(),{once:true})})()`
}

func tlsAdminRequiredHTML() string {
	return "<!doctype html><meta charset=utf-8><meta name=viewport content=\"width=device-width,initial-scale=1\"><style>body{margin:0;padding:32px 16px;background:#f4f5ff;color:#172554;font:16px system-ui}.card{max-width:520px;margin:auto;padding:28px;border-radius:20px;background:#fff;box-shadow:0 18px 48px #312e8130}</style><main class=card><h1>需要管理员确认</h1><p>设备 HTTPS 证书信任只能由管理员确认。请联系管理员核对该设备后继续。</p></main>"
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}

func tlsPreviewError(err error) error {
	return fmt.Errorf("unable to read device TLS certificate: %w", err)
}
