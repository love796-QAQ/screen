package main

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// A protocol transition is routed through the existing certificate review
// flow, never silently trusted or sent to an arbitrary redirect host/port.
func (a *app) mapWebRedirect(ctx context.Context, raw string, s *remoteSession, origin string) (string, error) {
	if mapped, err := rewriteDeviceURL(raw, s, origin); err == nil {
		return mapped, nil
	}
	u, err := parseDeviceURL(raw)
	if err != nil || sessionWebProtocol(s) != "http" || u.Scheme != "https" || !sameDeviceHost(u.Hostname(), s.Host) || a.db == nil {
		return "", errDeviceURL
	}
	port, err := urlPort(u)
	if err != nil {
		return "", err
	}
	allowedPort, err := a.discoveredHTTPSPort(ctx, s)
	if err != nil || port != allowedPort {
		return "", errDeviceURL
	}
	secure, ok := webHTTPSUpgradeTarget(s, allowedPort)
	if !ok {
		return "", errDeviceURL
	}
	next, err := rewriteDeviceURL(raw, secure, origin)
	if err != nil {
		return "", err
	}
	nextURL, err := url.Parse(next)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(origin, "/") + "/__remote_ops/upgrade-https?next=" + url.QueryEscape(nextURL.RequestURI()+fragmentSuffix(nextURL)), nil
}

func fragmentSuffix(u *url.URL) string {
	if u.Fragment == "" {
		return ""
	}
	return "#" + u.EscapedFragment()
}

func mapHTTPSNavigation(raw string, s *remoteSession, origin string) (string, error) {
	u, err := parseDeviceURL(raw)
	if err != nil || sessionWebProtocol(s) != "http" || u.Scheme != "https" || !sameDeviceHost(u.Hostname(), s.Host) {
		return "", errDeviceURL
	}
	port, err := urlPort(u)
	if err != nil {
		return "", err
	}
	secure := *s
	secure.Protocol, secure.Port = "https", port
	next, err := rewriteDeviceURL(raw, &secure, origin)
	if err != nil {
		return "", err
	}
	nextURL, err := url.Parse(next)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(origin, "/") + "/__remote_ops/upgrade-https?port=" + strconv.Itoa(port) + "&next=" + url.QueryEscape(nextURL.RequestURI()+fragmentSuffix(nextURL)), nil
}

// Path sessions must not forward the management application's cookies or
// another device's cookies. Names are virtualized as well as cookie paths.
func deviceCookiePrefix(s *remoteSession, origin string) string {
	u, err := validProxyOrigin(origin)
	if err != nil || u.Path == "" {
		return ""
	}
	return "RODevice_" + strings.ReplaceAll(s.ID, "-", "") + "_"
}

func deviceCookieName(name, prefix string) string {
	if prefix == "" {
		return name
	}
	return prefix + base64.RawURLEncoding.EncodeToString([]byte(name))
}

func originalDeviceCookieName(name, prefix string) (string, bool) {
	if prefix == "" {
		return name, !isProxyCookie(name)
	}
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(name, prefix))
	if err != nil || len(b) == 0 || isProxyCookie(string(b)) || (&http.Cookie{Name: string(b), Value: "v"}).Valid() != nil {
		return "", false
	}
	return string(b), true
}

func defaultDeviceCookiePath(path string) string {
	if !strings.HasPrefix(path, "/") {
		return "/"
	}
	i := strings.LastIndex(path, "/")
	if i <= 0 {
		return "/"
	}
	return path[:i]
}

func deviceWebOrigin(s *remoteSession) string {
	scheme := sessionWebProtocol(s)
	host := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	if (scheme == "http" && s.Port == 80) || (scheme == "https" && s.Port == 443) {
		host = s.Host
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	return scheme + "://" + host
}

// Convert only a referer belonging to this session into the device namespace.
func deviceReferer(raw, origin string, s *remoteSession) string {
	u, err := url.Parse(raw)
	p, pErr := validProxyOrigin(origin)
	if err != nil || pErr != nil || u.User != nil || u.Scheme != p.Scheme || u.Host != p.Host {
		return ""
	}
	base := strings.TrimSuffix(p.Path, "/")
	if base != "" {
		if !strings.HasPrefix(u.Path, base+"/") {
			return ""
		}
		u.Path = strings.TrimPrefix(u.Path, base)
		u.RawPath = ""
	}
	targetOrigin, _ := url.Parse(deviceWebOrigin(s))
	u.Scheme, u.Host = targetOrigin.Scheme, targetOrigin.Host
	u.Fragment = ""
	return u.String()
}

// Parse Refresh without treating a URL's semicolons as header delimiters.
func rewriteRefresh(value string, mapURL func(string) (string, error)) (string, bool) {
	delay, rest, hasURL := strings.Cut(value, ";")
	delay = strings.TrimSpace(delay)
	if delay == "" {
		return "", false
	}
	for _, c := range delay {
		if (c < '0' || c > '9') && c != '.' {
			return "", false
		}
	}
	if !hasURL {
		return delay, true
	}
	key, raw, ok := strings.Cut(strings.TrimSpace(rest), "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
		return "", false
	}
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && ((raw[0] == '\'' && raw[len(raw)-1] == '\'') || (raw[0] == '"' && raw[len(raw)-1] == '"')) {
		raw = raw[1 : len(raw)-1]
	}
	mapped, err := mapURL(raw)
	if err != nil {
		return "", false
	}
	return delay + "; url=" + mapped, true
}

func proxyRequestCookies(in *http.Request, out *http.Request, prefix string) {
	out.Header.Del("Cookie")
	for _, cookie := range in.Cookies() {
		if name, ok := originalDeviceCookieName(cookie.Name, prefix); ok {
			copy := *cookie
			copy.Name = name
			out.AddCookie(&copy)
		}
	}
}

func rewriteNavigationHandler(source string) string {
	const prefix = "(function(){\n"
	const suffix = "\n})"
	rewritten := string(rewriteNavigationJS([]byte(prefix + source + suffix)))
	if strings.HasPrefix(rewritten, prefix) && strings.HasSuffix(rewritten, suffix) {
		return rewritten[len(prefix) : len(rewritten)-len(suffix)]
	}
	return source
}

const proxyCookieClientScript = `
// Virtualize script-written cookies using the same namespace as Set-Cookie.
if (config.cookiePrefix) {
  const descriptor = Object.getOwnPropertyDescriptor(Document.prototype, "cookie");
  if (descriptor && descriptor.configurable && descriptor.get && descriptor.set) {
    const cookiePrefix = config.cookiePrefix;
    const encodeName = (name) => cookiePrefix + btoa(name).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
    const decodeName = (name) => {
      if (!name.startsWith(cookiePrefix)) return null;
      try { return atob(name.slice(cookiePrefix.length).replace(/-/g,"+").replace(/_/g,"/")); } catch (_) { return null; }
    };
    Object.defineProperty(Document.prototype, "cookie", {
      configurable: descriptor.configurable, enumerable: descriptor.enumerable,
      get() {
        return descriptor.get.call(this).split(/;\s*/).map((part) => {
          const index = part.indexOf("=");
          if (index < 0) return null;
          const name = decodeName(part.slice(0,index));
          return name === null ? null : name + part.slice(index);
        }).filter((part) => part !== null).join("; ");
      },
      set(value) {
        const parts = String(value).split(";");
        const index = parts[0].indexOf("=");
        if (index < 1) return;
        const name = parts[0].slice(0,index).trim();
        if (name === "RemoteOpsSession" || name.startsWith("__Host-RemoteOpsSession")) return;
        let alias;
        try { alias = encodeName(name); } catch (_) { return; }
        let path = null;
        const attributes = [];
        for (const attribute of parts.slice(1)) {
          const pair = attribute.trim().split("=");
          const key = pair.shift().toLowerCase();
          const val = pair.join("=");
          if (key === "domain") {
            const domain = val.toLowerCase().replace(/^\./,"");
            if (domain && domain !== target.hostname.toLowerCase()) return;
          } else if (key === "path") { path = val; }
          else if (proxy.protocol !== "https:" && key === "samesite" && val.toLowerCase() === "none") { attributes.push("SameSite=Lax"); }
          else if (proxy.protocol !== "https:" && key === "partitioned") { continue; }
          else if (key !== "secure") { attributes.push(attribute.trim()); }
        }
        if (!path || !path.startsWith("/")) {
          const current = new URL(this.URL || document.URL);
          const devicePath = current.pathname.startsWith(proxyPath + "/") ? current.pathname.slice(proxyPath.length) : "/";
          path = devicePath.slice(0,devicePath.lastIndexOf("/")) || "/";
        }
        const mappedPath = path === proxyPath || path.startsWith(proxyPath + "/") ? path : proxyPath + path;
        const result = [alias + parts[0].slice(index), ...attributes, "Path=" + mappedPath];
        if (proxy.protocol === "https:") result.push("Secure");
        return descriptor.set.call(this, result.join("; "));
      }
    });
  }
}
`
