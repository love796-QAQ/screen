package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// tolerantEOFBody accepts legacy embedded HTTP servers that end a chunked
// response without its final framing bytes after already sending the page.
type tolerantEOFBody struct {
	io.ReadCloser
	done bool
}

func (b *tolerantEOFBody) Read(p []byte) (int, error) {
	if b.done {
		return 0, io.EOF
	}
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		b.done = true
		if n > 0 {
			return n, nil
		}
		return 0, io.EOF
	}
	return n, err
}

func deviceTLSConfig(session *remoteSession) *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if session.TLSFingerprint != "" {
		// An explicit session pin replaces CA/name verification, not identity
		// verification: any certificate with a different digest is rejected.
		config.InsecureSkipVerify = true
		config.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("device certificate missing")
			}
			cert := state.PeerCertificates[0]
			digest := sha256.Sum256(cert.Raw)
			if hex.EncodeToString(digest[:]) != session.TLSFingerprint {
				return errors.New("device certificate fingerprint mismatch")
			}
			if time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
				return errors.New("device certificate expired or not yet valid")
			}
			return nil
		}
	}
	return config
}

// webProxyFailureMessage intentionally exposes only an actionable, target-side
// category. It never includes internal addresses, tunnel errors or credentials.
func webProxyFailureMessage(err error) string {
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		if invalid.Reason == x509.Expired {
			return "设备 HTTPS 证书已过期，请更新设备证书后重试"
		}
		return "设备 HTTPS 证书无效"
	}
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return "设备 HTTPS 证书名称与目标不匹配"
	}
	var authority x509.UnknownAuthorityError
	if errors.As(err, &authority) {
		return "设备 HTTPS 证书不受信任，请配置有效证书或明确的证书指纹"
	}
	if strings.Contains(strings.ToLower(err.Error()), "certificate has expired") {
		return "设备 HTTPS 证书已过期，请更新设备证书后重试"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "web resource exceeds rewrite limit"):
		return "设备脚本或样式文件超过 32 MiB 兼容处理上限"
	case strings.Contains(message, "target outside allowed networks"):
		return "目标不在该网关允许访问的网段内"
	case strings.Contains(message, "gateway is not bound"):
		return "网关尚未绑定，无法建立设备连接"
	case strings.Contains(message, "invalid gateway self target"):
		return "不允许通过网关访问网关自身"
	case strings.Contains(message, "connection refused"):
		return "设备拒绝连接，请检查端口和 Web 服务是否已启动"
	case strings.Contains(message, "i/o timeout"), strings.Contains(message, "context deadline exceeded"), strings.Contains(message, "tls handshake timeout"):
		return "连接设备超时，请检查设备网络状态和服务响应"
	case strings.Contains(message, "no route to host"), strings.Contains(message, "network is unreachable"), strings.Contains(message, "host is unreachable"):
		return "网关无法到达该设备，请检查局域网连接和路由"
	case strings.Contains(message, "connection reset by peer"):
		return "设备主动重置了连接，请检查设备 Web 服务日志"
	case strings.Contains(message, "unexpected eof"):
		return "设备提前关闭了响应连接，返回内容可能不完整"
	default:
		return "无法连接设备，请检查设备状态、协议和端口"
	}
}

// wantsWebProxyFailurePage limits our friendly failure page to a navigation.
// Script, stylesheet and fetch callers must retain their normal 502 semantics.
func wantsWebProxyFailurePage(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest"))) {
	case "document", "iframe":
		return true
	case "":
		return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
	default:
		return false
	}
}

func writeWebProxyFailure(w http.ResponseWriter, r *http.Request, message string) {
	if !wantsWebProxyFailurePage(r) {
		http.Error(w, message, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>无法连接设备</title><style>:root{color-scheme:light}*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:24px;background:radial-gradient(circle at 14% 16%,#e5e7ff 0,transparent 29%),radial-gradient(circle at 86% 84%,#dff8f1 0,transparent 28%),#f5f7fc;color:#20254b;font:15px ui-sans-serif,system-ui,-apple-system,"Microsoft YaHei",sans-serif}.connection-card{width:min(100%,390px);padding:30px;border:1px solid #e1e4f3;border-radius:18px;background:#fff;box-shadow:0 20px 54px #20245b16;text-align:center}.connection-icon{display:grid;place-items:center;width:48px;height:48px;margin:0 auto 16px;border-radius:14px;background:#fff1f1;color:#c2415a}.connection-status{margin:9px 0 20px;color:#667085;line-height:1.6;overflow-wrap:anywhere}.retry{border:0;border-radius:9px;background:#585bd2;color:#fff;padding:10px 18px;font:inherit;cursor:pointer}.retry:hover{background:#474abe}@media(max-width:480px){body{padding:16px}.connection-card{padding:25px 20px}}</style><main class="connection-card" role="alert"><div class="connection-icon" aria-hidden="true">!</div><h1>无法连接设备</h1><p class="connection-status">`+html.EscapeString(message)+`</p><button class="retry" type="button" onclick="location.reload()">重试</button></main></html>`)
}

func (a *app) proxyDevice(w http.ResponseWriter, r *http.Request, session *remoteSession, targetPath *url.URL, origin string, isolated bool) {
	requestSession := *session
	requestSession.WebPath = targetPath.RequestURI()
	session = &requestSession
	ctx := r.Context()
	stop := watchProxyCancellation(ctx, w)
	defer stop()
	started := time.Now()
	outcome := "success"
	defer func() {
		if ctx.Err() != nil {
			outcome = "cancelled"
		}
		a.recordSessionAudit(ctx, r, session, "web_request", outcome, started)
	}()
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return a.dialSessionTarget(ctx, session)
		},
		// Keep the device-side connection alive while it streams the response.
		// Some older embedded HTTP servers truncate binary resources when the
		// client explicitly requests Connection: close.
		DisableKeepAlives:     false,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		TLSClientConfig:       deviceTLSConfig(session),
	}
	defer transport.CloseIdleConnections()
	proxy := &httputil.ReverseProxy{
		Transport:     a.wrapDeviceDigestTransport(transport, r, session, origin),
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &url.URL{Scheme: session.Protocol, Host: net.JoinHostPort(session.Host, strconv.Itoa(session.Port)), Path: targetPath.Path, RawPath: targetPath.RawPath, RawQuery: targetPath.RawQuery}
			deviceOrigin, _ := url.Parse(deviceWebOrigin(session))
			pr.Out.Host = deviceOrigin.Host
			pr.Out.Header.Del("X-SSH-Username")
			pr.Out.Header.Del("X-SSH-Password")
			pr.Out.Header.Del("Proxy-Authorization")
			pr.Out.Header.Del("Forwarded")
			pr.Out.Header.Del("X-Forwarded-Host")
			pr.Out.Header.Del("X-Forwarded-For")
			pr.Out.Header.Del("X-Forwarded-Proto")
			pr.Out.Header.Del("Accept-Encoding")
			pr.Out.Header.Del("Cookie")
			if isolated {
				proxyRequestCookies(pr.In, pr.Out, deviceCookiePrefix(session, origin))
			}
			if pr.Out.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", deviceWebOrigin(session))
			}
			pr.Out.Header.Del("Referer")
			if isolated {
				if referer := deviceReferer(pr.In.Header.Get("Referer"), origin, session); referer != "" {
					pr.Out.Header.Set("Referer", referer)
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			digestPage := resp.Header.Get("X-Remote-Ops-Digest-Page") == "1"
			resp.Header.Del("X-Remote-Ops-Digest-Page")
			// ReverseProxy upgrades a 101 response by taking ownership of the
			// original read/write connection. Do not wrap or rewrite that body:
			// doing so turns it into a read-only stream and breaks WebSocket
			// handshakes after the device has already accepted them.
			if resp.StatusCode == http.StatusSwitchingProtocols {
				return nil
			}
			resp.Body = &tolerantEOFBody{ReadCloser: resp.Body}
			// Some embedded web servers advertise a Content-Length larger than
			// the bytes they actually send. tolerantEOFBody accepts that legacy
			// EOF, so never forward the stale length to the browser: otherwise it
			// rejects images and scripts as truncated.
			resp.ContentLength = -1
			resp.Header.Del("Content-Length")
			if resp.StatusCode >= 400 {
				outcome = "target_error"
			}
			cookies := resp.Cookies()
			resp.Header.Del("Set-Cookie")
			resp.Header.Del("Clear-Site-Data")
			resp.Header.Del("Service-Worker-Allowed")
			resp.Header.Del("Content-Security-Policy")
			resp.Header.Del("Content-Security-Policy-Report-Only")
			resp.Header.Del("Access-Control-Allow-Origin")
			resp.Header.Del("Access-Control-Allow-Credentials")
			resp.Header.Set("Referrer-Policy", "no-referrer")
			resp.Header.Set("Cache-Control", "no-store")
			if !isolated {
				resp.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
				resp.Header.Del("WWW-Authenticate")
				resp.Header.Del("Location")
				resp.Header.Del("Refresh")
				return nil
			}
			resp.Header.Set("Content-Security-Policy", "frame-ancestors 'self'; base-uri 'self'; form-action 'self'; worker-src 'none'")
			resp.Header.Set("X-Frame-Options", "SAMEORIGIN")
			resp.Header.Set("Referrer-Policy", "same-origin")
			resp.Header.Set("Origin-Agent-Cluster", "?1")
			resp.Header.Set("Cross-Origin-Opener-Policy", "same-origin")
			proxyOrigin, err := validProxyOrigin(origin)
			if err != nil {
				return err
			}
			cookieBase := strings.TrimSuffix(proxyOrigin.Path, "/")
			for _, cookie := range cookies {
				if isProxyCookie(cookie.Name) {
					continue
				}
				cookie.Domain = ""
				cookie.Name = deviceCookieName(cookie.Name, deviceCookiePrefix(session, origin))
				cookie.Secure = proxyOrigin.Scheme == "https"
				if !cookie.Secure {
					if cookie.SameSite == http.SameSiteNoneMode {
						cookie.SameSite = http.SameSiteLaxMode
					}
					cookie.Partitioned = false
				}
				if cookieBase != "" {
					path := cookie.Path
					if !strings.HasPrefix(path, "/") {
						path = defaultDeviceCookiePath(targetPath.Path)
					}
					cookie.Path = cookieBase + path
				}
				resp.Header.Add("Set-Cookie", cookie.String())
			}
			if digestPage {
				return nil
			}
			if location := resp.Header.Get("Location"); location != "" {
				mapped, err := a.mapWebRedirect(ctx, location, session, origin)
				if err != nil {
					return err
				}
				resp.Header.Set("Location", mapped)
				if strings.Contains(mapped, "/__remote_ops/upgrade-https?") {
					// Certificate review is a navigation, not a credential-bearing
					// replay of the device's POST body to the internal review route.
					resp.StatusCode = http.StatusSeeOther
				}
			}
			if value := resp.Header.Get("Refresh"); value != "" {
				if mapped, ok := rewriteRefresh(value, func(raw string) (string, error) { return a.mapWebRedirect(ctx, raw, session, origin) }); ok {
					resp.Header.Set("Refresh", mapped)
				} else {
					resp.Header.Del("Refresh")
				}
			}
			if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") && r.Method != http.MethodHead && resp.StatusCode != http.StatusSwitchingProtocols {
				resp.Body = rewriteHTML(resp.Body, session, origin)
				resp.ContentLength = -1
				resp.Header.Del("Content-Length")
				resp.Header.Del("ETag")
				resp.Header.Del("Content-MD5")
			} else if r.Method != http.MethodHead && resp.StatusCode != http.StatusSwitchingProtocols {
				// Preserve device status codes and payloads. Only module/CSS URL
				// references need a session-path adjustment before the browser sees
				// them; all other response formats remain untouched.
				body, err := rewriteProxyTextResponse(resp.Body, resp.Header.Get("Content-Type"), session, origin)
				if err != nil {
					return err
				}
				resp.Body = body
				resp.Header.Del("ETag")
				resp.Header.Del("Content-MD5")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			outcome = "failed"
			if ctx.Err() != nil {
				outcome = "cancelled"
			}
			// The browser receives only a safe target-side message below. Keep the
			// original error in the server log so operators can distinguish an
			// Upgrade/tunnel failure from an ordinary device-side rejection.
			if errors.Is(err, errViaPending) {
				w.Header().Set("Retry-After", "3")
				http.Error(w, "组网路由正在同步，请稍后重试", http.StatusServiceUnavailable)
				return
			}
			log.Printf("web proxy session %s failed: %v", session.ID, err)
			writeWebProxyFailure(w, r, webProxyFailureMessage(err))
		},
	}
	proxy.ServeHTTP(w, r)
}
