package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/net/html"
)

const proxyClientPath = "/__remote_ops/client.js"

// ESM imports are resolved by the browser before fetch/XHR hooks run. A
// device app served through a path-based session therefore needs its
// root-relative module specifiers rewritten in the response body as well.
// These expressions intentionally cover module syntax only, rather than
// rewriting arbitrary JavaScript strings that may be application data.
var (
	staticModuleSpecifier  = regexp.MustCompile(`(?s)(\b(?:import|export)\s+(?:(?:[\pL\pN_$*{},\s]+)\s+from\s+)?)(["'])(/[^"'\r\n]*)(["'])`)
	dynamicModuleSpecifier = regexp.MustCompile(`(?s)(\bimport\s*\(\s*)(["'])(/[^"'\r\n]*)(["'])`)
	locationAssignment     = regexp.MustCompile(`(?s)(\b(?:(?:window|document)\.)?location(?:\.(?:href|pathname))?\s*=\s*)(["'])(/[^"'\r\n]*)(["'])`)
	locationMethod         = regexp.MustCompile(`(?s)(\b(?:(?:window|document)\.)?location\.(?:assign|replace)\(\s*)(["'])(/[^"'\r\n]*)(["'])`)
	cssURLSpecifier        = regexp.MustCompile(`(?is)(\burl\(\s*)(["']?)(/[^\s)"']+)(["']?)`)
	cssImportSpecifier     = regexp.MustCompile(`(?is)(@import\s+)(["'])(/[^"'\r\n]*)(["'])`)
)

var errDeviceURL = errors.New("URL does not belong to the session target")

func sessionWebProtocol(s *remoteSession) string {
	if s.Protocol == "" {
		return "http"
	}
	return s.Protocol
}

func validProxyOrigin(origin string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && !strings.HasPrefix(u.Path, "/")) || u.RawQuery != "" || u.Fragment != "" {
		return nil, errDeviceURL
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path == "/" {
		u.Path = ""
	}
	u.RawPath = ""
	return u, nil
}

func urlPort(u *url.URL) (int, error) {
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return 0, errDeviceURL
		}
		return n, nil
	}
	switch u.Scheme {
	case "http", "ws":
		return 80, nil
	case "https", "wss":
		return 443, nil
	default:
		return 0, errDeviceURL
	}
}

func sameDeviceHost(actual, expected string) bool {
	ip, targetIP := net.ParseIP(actual), net.ParseIP(expected)
	if ip != nil && targetIP != nil {
		return ip.Equal(targetIP)
	}
	return strings.EqualFold(actual, expected)
}

// Reject browser/Go parser ambiguities before deciding whether a URL is local.
func parseDeviceURL(raw string) (*url.URL, error) {
	if strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return nil, errDeviceURL
	}
	u, err := url.Parse(strings.Trim(raw, " "))
	if err != nil || u.Opaque != "" || u.User != nil {
		return nil, errDeviceURL
	}
	return u, nil
}

// Non-network schemes are deliberately rejected here because Location headers
// use this helper too. HTML-only local resources are handled separately below.
func rewriteDeviceURL(raw string, s *remoteSession, origin string) (string, error) {
	u, err := parseDeviceURL(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme == "" && u.Host == "" {
		// Three leading slashes are an authority in a browser, not a Go URL.
		if strings.HasPrefix(strings.Trim(raw, " "), "//") {
			return "", errDeviceURL
		}
		// Root-relative device assets (for example /hp/device/app.js) would
		// otherwise resolve at the platform root instead of this session path.
		if strings.HasPrefix(u.Path, "/") {
			proxy, proxyErr := validProxyOrigin(origin)
			if proxyErr != nil {
				return "", proxyErr
			}
			proxy.Path = strings.TrimSuffix(proxy.Path, "/") + u.Path
			proxy.RawQuery = u.RawQuery
			return proxy.String(), nil
		}
		return raw, nil
	}
	protocol := sessionWebProtocol(s)
	if protocol != "http" && protocol != "https" {
		return "", errDeviceURL
	}
	if u.Scheme == "" {
		u.Scheme = protocol
	}
	websocket := u.Scheme == "ws" || u.Scheme == "wss"
	expected := protocol
	if websocket {
		expected = "ws" + strings.TrimPrefix(protocol, "http")
	}
	port, err := urlPort(u)
	if err != nil || u.Scheme != expected || !sameDeviceHost(u.Hostname(), s.Host) || port != s.Port || u.Host == "" {
		return "", errDeviceURL
	}
	proxy, err := validProxyOrigin(origin)
	if err != nil {
		return "", err
	}
	if websocket {
		proxy.Scheme = "ws" + strings.TrimPrefix(proxy.Scheme, "http")
	}
	basePath := strings.TrimSuffix(proxy.Path, "/")
	if basePath != "" {
		path := u.Path
		if path == "" {
			path = "/"
		}
		u.Path = basePath + path
		if u.RawPath != "" {
			u.RawPath = strings.TrimSuffix(proxy.EscapedPath(), "/") + u.RawPath
		}
	}
	u.Scheme, u.Host = proxy.Scheme, proxy.Host
	return u.String(), nil
}

type rewrittenHTML struct {
	*io.PipeReader
	source    io.ReadCloser
	closeOnce sync.Once
	closeErr  error
}

func (b *rewrittenHTML) closeSource() error {
	b.closeOnce.Do(func() { b.closeErr = b.source.Close() })
	return b.closeErr
}

func (b *rewrittenHTML) Close() error {
	// Unblock both a writer awaiting the downstream reader and a tokenizer
	// awaiting the upstream server. Closing only the pipe leaves the latter live.
	err := b.PipeReader.Close()
	if sourceErr := b.closeSource(); err == nil {
		err = sourceErr
	}
	return err
}

func proxyClientURL(origin string) string {
	proxy, err := validProxyOrigin(origin)
	if err != nil || proxy.Path == "" {
		return proxyClientPath
	}
	return strings.TrimSuffix(proxy.String(), "/") + proxyClientPath
}

func rewriteHTML(body io.ReadCloser, s *remoteSession, origin string) io.ReadCloser {
	reader, writer := io.Pipe()
	result := &rewrittenHTML{PipeReader: reader, source: body}
	go func() {
		err := streamDeviceHTML(writer, body, s, origin, proxyClientURL(origin))
		_ = result.closeSource()
		_ = writer.CloseWithError(err)
	}()
	return result
}

func rewriteTextRootURLs(input []byte, s *remoteSession, origin string, patterns ...*regexp.Regexp) []byte {
	text := string(input)
	for _, pattern := range patterns {
		text = pattern.ReplaceAllStringFunc(text, func(match string) string {
			parts := pattern.FindStringSubmatch(match)
			if len(parts) != 5 || (parts[2] != "" && parts[2] != parts[4]) {
				return match
			}
			mapped, err := rewriteDeviceURL(parts[3], s, origin)
			if err != nil {
				return match
			}
			return parts[1] + parts[2] + mapped + parts[4]
		})
	}
	return []byte(text)
}

// rewriteProxyTextResponse handles the two resource formats where browsers
// resolve root-relative URLs without passing through the injected client
// hooks: ECMAScript modules and CSS url()/@import resources. Keep a strict
// size limit; oversized resources pass through byte-for-byte rather than
// buffering a device download in memory.
func rewriteHPHTTPSUpgrade(raw []byte, origin string, secure bool) []byte {
	from := []byte(`window.location=String(window.location).replace(/^http:\/\//,"https://")`)
	if secure {
		// HP Unified.js separately decides whether to show its HTTPS prompt by
		// inspecting String(window.location). The outer single-port proxy can be
		// HTTP even when this session's upstream is already pinned HTTPS, so do
		// not let that outer URL drive the device's secure-channel state. Keep
		// this virtual scheme strictly inside HP's predicate: replacing global
		// window.location would be both unsafe and ineffective.
		hpIsOverHTTPS := []byte(`e.hlp.isOverHttps=function(){return e.hlp.hasHttpsPrefix(String(window.location))}`)
		raw = bytes.ReplaceAll(raw, hpIsOverHTTPS, []byte(`e.hlp.isOverHttps=function(){return true}`))
		// A direct HP function invocation must not navigate the browser from the
		// authenticated proxy URL to the device's own HTTPS origin.
		return bytes.ReplaceAll(raw, from, []byte(`void 0`))
	}
	// Keep the current device path/query/fragment, but navigate only to the
	// authenticated proxy's fixed internal upgrade route.
	to := []byte(`window.location=` + strconv.Quote(strings.TrimSuffix(origin, "/")+`/__remote_ops/upgrade-https?next=`) + `+encodeURIComponent(location.pathname+location.search+location.hash)`)
	return bytes.ReplaceAll(raw, from, to)
}

func rewriteProxyTextResponse(body io.ReadCloser, contentType string, s *remoteSession, origin string) (io.ReadCloser, error) {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	var patterns []*regexp.Regexp
	switch mediaType {
	case "application/javascript", "application/ecmascript", "text/javascript", "text/ecmascript":
		patterns = []*regexp.Regexp{staticModuleSpecifier, dynamicModuleSpecifier, locationAssignment, locationMethod}
	case "text/css":
		patterns = []*regexp.Regexp{cssURLSpecifier, cssImportSpecifier}
	default:
		return body, nil
	}
	const maxRewriteBytes = 4 << 20
	prefix, err := io.ReadAll(io.LimitReader(body, maxRewriteBytes+1))
	if err != nil {
		_ = body.Close()
		return nil, err
	}
	if len(prefix) > maxRewriteBytes {
		return &joinedReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), body), closer: body}, nil
	}
	_ = body.Close()
	rewritten := rewriteTextRootURLs(prefix, s, origin, patterns...)
	if mediaType == "application/javascript" || mediaType == "application/ecmascript" || mediaType == "text/javascript" || mediaType == "text/ecmascript" {
		rewritten = rewriteHPHTTPSUpgrade(rewritten, origin, sessionWebProtocol(s) == "https")
	}
	return io.NopCloser(bytes.NewReader(rewritten)), nil
}

type joinedReadCloser struct {
	io.Reader
	closer io.Closer
}

func (r *joinedReadCloser) Close() error { return r.closer.Close() }

func htmlURLAttribute(key string) bool {
	switch key {
	case "href", "xlink:href", "src", "action", "formaction", "poster", "data", "background", "cite", "longdesc", "manifest":
		return true
	}
	return false
}

func rewriteHTMLURL(raw string, s *remoteSession, origin string) string {
	trimmed := strings.Trim(raw, " ")
	if !strings.ContainsRune(raw, '\\') && strings.IndexFunc(raw, unicode.IsControl) < 0 {
		u, err := url.Parse(trimmed)
		if err == nil {
			if u.Scheme == "data" {
				return raw
			}
			if u.Scheme == "blob" {
				// A blob created by this isolated origin is local, not a device
				// network endpoint. Cross-origin blob references cannot be used.
				local, err := url.Parse(u.Opaque)
				proxy, proxyErr := validProxyOrigin(origin)
				if err == nil && proxyErr == nil && local.User == nil && local.Scheme == proxy.Scheme && local.Host == proxy.Host {
					return raw
				}
			}
		}
	}
	mapped, err := rewriteDeviceURL(raw, s, origin)
	if err != nil {
		return "about:blank"
	}
	return mapped
}

func rewriteHTMLToken(token html.Token, s *remoteSession, origin string) (html.Token, bool, bool) {
	if token.Data == "meta" {
		for _, attr := range token.Attr {
			if attr.Key == "http-equiv" {
				switch strings.ToLower(strings.TrimSpace(attr.Val)) {
				case "refresh", "content-security-policy", "content-security-policy-report-only":
					return token, false, true
				}
			}
		}
	}
	changed := false
	attrs := token.Attr[:0]
	for _, attr := range token.Attr {
		switch attr.Key {
		case "srcset", "imagesrcset", "ping":
			// These attributes contain URL lists with a separate grammar. Keep
			// the ordinary src/href fallback until a list parser is supported.
			changed = true
			continue
		}
		if htmlURLAttribute(attr.Key) {
			mapped := rewriteHTMLURL(attr.Val, s, origin)
			if mapped != attr.Val {
				attr.Val, changed = mapped, true
			}
		}
		attrs = append(attrs, attr)
	}
	token.Attr = attrs
	return token, changed, false
}

func streamDeviceHTML(dst io.Writer, src io.Reader, s *remoteSession, origin, clientURL string) error {
	z := html.NewTokenizer(src)
	z.SetMaxBuf(4 << 20)
	injected := false
	inject := func() error {
		if injected {
			return nil
		}
		injected = true
		_, err := io.WriteString(dst, `<script src="`+clientURL+`"></script>`)
		return err
	}
	for {
		typ := z.Next()
		if typ == html.ErrorToken {
			if err := z.Err(); err != io.EOF {
				return err
			}
			return inject()
		}
		raw := z.Raw()
		var token html.Token
		changed, drop := false, false
		if typ == html.StartTagToken || typ == html.SelfClosingTagToken {
			token, changed, drop = rewriteHTMLToken(z.Token(), s, origin)
		}
		if drop {
			continue
		}
		if !injected {
			before := typ != html.CommentToken && typ != html.DoctypeToken && !(typ == html.TextToken && strings.TrimSpace(string(raw)) == "")
			if (typ == html.StartTagToken || typ == html.SelfClosingTagToken) && (token.Data == "html" || token.Data == "head") {
				before = false
			}
			if before {
				if err := inject(); err != nil {
					return err
				}
			}
		}
		var err error
		if changed {
			_, err = io.WriteString(dst, token.String())
		} else {
			_, err = dst.Write(raw)
		}
		if err != nil {
			return err
		}
		if (typ == html.StartTagToken || typ == html.SelfClosingTagToken) && token.Data == "head" {
			if err := inject(); err != nil {
				return err
			}
		}
	}
}

func (a *app) serveProxyClient(w http.ResponseWriter, r *http.Request, s *remoteSession, origin string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proxy, err := validProxyOrigin(origin)
	protocol := sessionWebProtocol(s)
	if err != nil || (protocol != "http" && protocol != "https") || s.Host == "" || s.Port < 1 || s.Port > 65535 {
		http.Error(w, "invalid proxy target", http.StatusInternalServerError)
		return
	}
	config, err := json.Marshal(struct {
		Target string `json:"target"`
		Proxy  string `json:"proxy"`
	}{protocol + "://" + net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), proxy.String()})
	if err != nil {
		http.Error(w, "invalid proxy target", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = fmt.Fprintf(w, proxyClientScript, config)
}

const proxyClientScript = `(() => {
"use strict";
const config = %s;
const target = new URL(config.target);
const proxy = new URL(config.proxy);
const targetSocket = new URL(target);
const proxySocket = new URL(proxy);
const proxyPath = proxy.pathname.replace(/\/$/, "");
targetSocket.protocol = target.protocol === "https:" ? "wss:" : "ws:";
proxySocket.protocol = proxy.protocol === "https:" ? "wss:" : "ws:";
function mapURL(value, base) {
  // Resolve relative references in the device namespace, not the proxy's
  // session directory: ../ at the device root must stay at the device root.
  const raw = String(value);
  const deviceBase = new URL(base || document.baseURI);
  if (proxyPath !== "" && deviceBase.origin === proxy.origin &&
      (deviceBase.pathname === proxyPath || deviceBase.pathname.startsWith(proxyPath + "/"))) {
    deviceBase.pathname = deviceBase.pathname.slice(proxyPath.length) || "/";
    deviceBase.protocol = target.protocol;
    deviceBase.host = target.host;
    deviceBase.port = target.port;
  }
  const alreadyMapped = proxyPath !== "" && raw.startsWith(proxyPath + "/");
  const parsed = new URL(raw, alreadyMapped ? proxy : deviceBase);
  if (parsed.username || parsed.password) throw new TypeError("URL credentials are not supported");
  if (parsed.protocol === "data:" || (parsed.protocol === "blob:" && parsed.origin === proxy.origin)) return parsed.href;
  const socket = parsed.protocol === "ws:" || parsed.protocol === "wss:";
  const expected = socket ? targetSocket : target;
  const local = socket ? proxySocket : proxy;
  const localPath = parsed.origin === local.origin && (proxyPath === "" || parsed.pathname === proxyPath || parsed.pathname.startsWith(proxyPath + "/"));
  if (localPath) return parsed.href;
  if (parsed.origin !== expected.origin && parsed.origin !== local.origin) throw new TypeError("URL does not belong to the session target");
  parsed.protocol = local.protocol;
  parsed.host = local.host;
  parsed.port = local.port;
  if (proxyPath !== "") parsed.pathname = proxyPath + (parsed.pathname.startsWith("/") ? parsed.pathname : "/" + parsed.pathname);
  return parsed.href;
}
if (typeof window.fetch === "function") {
  const nativeFetch = window.fetch;
  window.fetch = function(input, init) {
    try {
      if (input instanceof Request) {
        const mapped = mapURL(input.url);
        input = mapped === input.url ? input : new Request(mapped, input);
      } else {
        input = mapURL(input);
      }
      return Reflect.apply(nativeFetch, this, [input, init]);
    } catch (error) {
      return Promise.reject(error);
    }
  };
}
if (typeof window.XMLHttpRequest === "function") {
  const nativeOpen = window.XMLHttpRequest.prototype.open;
  window.XMLHttpRequest.prototype.open = function(...args) {
    if (args.length >= 2) args[1] = mapURL(args[1]);
    return Reflect.apply(nativeOpen, this, args);
  };
}
for (const name of ["WebSocket", "EventSource"]) {
  const Native = window[name];
  if (typeof Native !== "function") continue;
  window[name] = new Proxy(Native, {
    construct(Target, args, NewTarget) {
      const mapped = args.slice();
      if (mapped.length) mapped[0] = mapURL(mapped[0]);
      return Reflect.construct(Target, mapped, NewTarget);
    }
  });
}
// Embedded management applications frequently use History API navigation or
// create links/forms after the original HTML was rewritten.  Those client-side
// routes must remain inside the session path as well; otherwise /login or a
// router redirect lands on the operations platform itself instead of the
// device.  Keep third-party URLs untouched: mapURL rejects them and the
// native browser behavior is preserved.
function tryMapNavigation(value) {
  try { return mapURL(value); } catch (_) { return null; }
}
// HP Unified.js sets image URLs after the initial HTML has been rewritten
// (for example img.src = "/images/brand_logo"). Those browser resource loads
// do not use fetch/XHR, so map them through the same target-only mapper. This
// is deliberately limited to HTMLImageElement src and its src attribute: it
// does not alter global URL setters, CSS, fonts, or arbitrary attributes.
function mapImageURL(value) {
  try { return mapURL(value); } catch (_) { return "about:blank"; }
}
// Runtime device UIs also construct CSS rules after the response-level CSS
// rewriter has run (HP Unified.js uses newGblStyle/addToStyleSheet/insertRule).
// Scan CSS url() tokens rather than regex-replacing them: data URLs can carry
// commas and parentheses, and fragments/blob URLs must retain browser meaning.
function mapCSSURL(value, base) {
  const trimmed = String(value).trim();
  if (!trimmed || trimmed[0] === "#" || /^(?:data:|blob:)/i.test(trimmed)) return null;
  try { return mapURL(trimmed, base); } catch (_) { return null; }
}
function rewriteCSSURLs(value, base) {
  const source = String(value);
  let result = "", cursor = 0, pos = 0;
  function skipString(at) {
    const quote = source[at++];
    for (; at < source.length; at++) {
      if (source[at] === "\\") { at++; continue; }
      if (source[at] === quote) return at + 1;
    }
    return source.length;
  }
  while (pos < source.length) {
    if (source[pos] === "/" && source[pos + 1] === "*") {
      const endComment = source.indexOf("*/", pos + 2);
      pos = endComment < 0 ? source.length : endComment + 2;
      continue;
    }
    if (source[pos] === "'" || source[pos] === '"') { pos = skipString(pos); continue; }
    if (source.slice(pos, pos + 3).toLowerCase() !== "url" ||
        (pos > 0 && /[A-Za-z0-9_-]/.test(source[pos - 1]))) { pos++; continue; }
    const begin = pos;
    pos += 3;
    while (pos < source.length && /\s/.test(source[pos])) pos++;
    if (source[pos] !== "(") continue;
    pos++;
    while (pos < source.length && /\s/.test(source[pos])) pos++;
    const quote = source[pos] === "'" || source[pos] === '"' ? source[pos++] : "";
    const valueStart = pos;
    let depth = 0, escaped = false;
    for (; pos < source.length; pos++) {
      const ch = source[pos];
      if (escaped) { escaped = false; continue; }
      if (ch === "\\") { escaped = true; continue; }
      if (quote) { if (ch === quote) break; continue; }
      if (ch === "(") { depth++; continue; }
      if (ch === ")" && depth-- === 0) break;
    }
    if (pos >= source.length || (quote && source[pos] !== quote)) { pos = begin + 3; continue; }
    const raw = source.slice(valueStart, pos);
    if (quote) {
      pos++;
      while (pos < source.length && /\s/.test(source[pos])) pos++;
    }
    if (source[pos] !== ")") { pos = begin + 3; continue; }
    const end = pos + 1;
    // CSS escaping has different syntax from URL escaping. Preserve those
    // tokens until a CSS-aware decoder/encoder is available.
    const mapped = raw.includes("\\") ? null : mapCSSURL(raw, base);
    if (mapped !== null) {
      result += source.slice(cursor, begin) + source.slice(begin, valueStart) + mapped + source.slice(valueStart + raw.length, end);
      cursor = end;
    }
    pos = end;
  }
  return cursor === 0 ? source : result + source.slice(cursor);
}
function mapStyleAttribute(element) {
  const value = element.getAttribute && element.getAttribute("style");
  if (value === null || value === undefined) return;
  const mapped = rewriteCSSURLs(value, document.baseURI);
  if (mapped !== value) element.setAttribute("style", mapped);
}
function mapStyleElement(element) {
  if (!element || element.tagName !== "STYLE") return;
  const value = element.textContent;
  const mapped = rewriteCSSURLs(value, element.baseURI || document.baseURI);
  if (mapped !== value) element.textContent = mapped;
}
function stylesheetBase(sheet) {
  return sheet && sheet.href ? sheet.href : document.baseURI;
}
function styleDeclarationBase(style) {
  const rule = style && style.parentRule;
  return rule && rule.parentStyleSheet ? stylesheetBase(rule.parentStyleSheet) : document.baseURI;
}
if (typeof CSSStyleSheet !== "undefined") {
  const insertRule = CSSStyleSheet.prototype.insertRule;
  if (typeof insertRule === "function") {
    CSSStyleSheet.prototype.insertRule = function(rule, index) {
      return insertRule.call(this, rewriteCSSURLs(rule, stylesheetBase(this)), index);
    };
  }
  const addRule = CSSStyleSheet.prototype.addRule;
  if (typeof addRule === "function") {
    CSSStyleSheet.prototype.addRule = function(selector, style, index) {
      return addRule.call(this, selector, rewriteCSSURLs(style, stylesheetBase(this)), index);
    };
  }
}
if (typeof CSSStyleDeclaration !== "undefined") {
  const setProperty = CSSStyleDeclaration.prototype.setProperty;
  if (typeof setProperty === "function") {
    CSSStyleDeclaration.prototype.setProperty = function(name, value, priority) {
      return setProperty.call(this, name, rewriteCSSURLs(value, styleDeclarationBase(this)), priority);
    };
  }
  const cssText = Object.getOwnPropertyDescriptor(CSSStyleDeclaration.prototype, "cssText");
  if (cssText && typeof cssText.set === "function") {
    Object.defineProperty(CSSStyleDeclaration.prototype, "cssText", {
      configurable: cssText.configurable, enumerable: cssText.enumerable, get: cssText.get,
      set(value) { return cssText.set.call(this, rewriteCSSURLs(value, styleDeclarationBase(this))); }
    });
  }
}
if (typeof HTMLImageElement !== "undefined") {
  const imageSrc = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, "src");
  if (imageSrc && typeof imageSrc.set === "function" && typeof imageSrc.get === "function") {
    try {
      Object.defineProperty(HTMLImageElement.prototype, "src", {
        configurable: imageSrc.configurable,
        enumerable: imageSrc.enumerable,
        get: imageSrc.get,
        set(value) { return imageSrc.set.call(this, mapImageURL(value)); }
      });
    } catch (_) {}
  }
  const nativeImageSetAttribute = HTMLImageElement.prototype.setAttribute;
  if (typeof nativeImageSetAttribute === "function") {
    HTMLImageElement.prototype.setAttribute = function(name, value) {
      if (String(name).toLowerCase() === "src") value = mapImageURL(value);
      return nativeImageSetAttribute.call(this, name, value);
    };
  }
}
// Some HP pages insert image markup as HTML strings.  Parser-created elements
// bypass both the src property and setAttribute hooks above, so watch only IMG
// source attributes.  The observer is deliberately not a generic DOM URL
// rewriter: mapURL still accepts only this session's device origin.
function mapImageAttribute(image, name) {
  const value = image.getAttribute(name);
  if (value === null || value === "") return;
  let mapped;
  if (name === "srcset") {
    // HP's srcset candidates are ordinary URL plus optional density entries.
    // Keep the descriptor intact while mapping each URL through the target-only
    // mapper.  An unsupported/external candidate becomes about:blank.
    mapped = value.split(",").map((candidate) => {
      const match = candidate.match(/^(\s*)(\S+)([\s\S]*)$/);
      return match ? match[1] + mapImageURL(match[2]) + match[3] : candidate;
    }).join(",");
  } else {
    mapped = mapImageURL(value);
  }
  if (mapped !== value) image.setAttribute(name, mapped);
}
function mapImageElement(image) {
  if (!image || image.tagName !== "IMG") return;
  mapImageAttribute(image, "src");
  mapImageAttribute(image, "srcset");
}
function mapImageTree(node) {
  if (!node || node.nodeType !== 1) return;
  mapImageElement(node);
  if (typeof node.querySelectorAll === "function") {
    node.querySelectorAll("img").forEach(mapImageElement);
  }
}
function mapResourceTree(node) {
  if (!node || node.nodeType !== 1) return;
  mapImageTree(node);
  mapStyleAttribute(node);
  mapStyleElement(node);
  if (typeof node.querySelectorAll === "function") {
    node.querySelectorAll("[style]").forEach(mapStyleAttribute);
    node.querySelectorAll("style").forEach(mapStyleElement);
  }
}
mapResourceTree(document.documentElement);
if (typeof MutationObserver === "function") {
  new MutationObserver((records) => {
    records.forEach((record) => {
      if (record.type === "attributes") {
        if (record.attributeName === "style") mapStyleAttribute(record.target);
        else mapImageElement(record.target);
      } else if (record.type === "characterData") {
        mapStyleElement(record.target.parentNode);
      } else record.addedNodes.forEach(mapResourceTree);
    });
  }).observe(document.documentElement, {
    childList: true,
    subtree: true,
    attributes: true,
    characterData: true,
    attributeFilter: ["src", "srcset", "style"]
  });
}
for (const method of ["pushState", "replaceState"]) {
  const native = history[method];
  if (typeof native !== "function") continue;
  history[method] = function(state, title, value) {
    if (value !== undefined && value !== null) {
      const mapped = tryMapNavigation(value);
      if (mapped !== null) value = mapped;
    }
    return native.call(history, state, title, value);
  };
}
document.addEventListener("click", (event) => {
  if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  const path = typeof event.composedPath === "function" ? event.composedPath() : [];
  const anchor = path.find((node) => typeof HTMLAnchorElement !== "undefined" && node instanceof HTMLAnchorElement);
  if (!anchor || anchor.hasAttribute("download") || (anchor.target && anchor.target.toLowerCase() !== "_self")) return;
  const mapped = tryMapNavigation(anchor.getAttribute("href") || anchor.href);
  if (mapped === null || mapped === anchor.href) return;
  event.preventDefault();
  location.assign(mapped);
}, true);
function rewriteFormAction(form) {
  if (!form) return;
  const raw = form.getAttribute("action");
  if (raw === null || raw === "") return;
  const mapped = tryMapNavigation(raw);
  if (mapped !== null) form.setAttribute("action", mapped);
}
document.addEventListener("submit", (event) => rewriteFormAction(event.target), true);
if (typeof HTMLFormElement !== "undefined") {
  for (const method of ["submit", "requestSubmit"]) {
    const native = HTMLFormElement.prototype[method];
    if (typeof native !== "function") continue;
    HTMLFormElement.prototype[method] = function(...args) {
      rewriteFormAction(this);
      return native.apply(this, args);
    };
  }
}
if (typeof window.open === "function") {
  const nativeOpen = window.open;
  window.open = function(value, ...args) {
    return nativeOpen.call(window, tryMapNavigation(value) || value, ...args);
  };
}
// Keep the Web session alive only while this browser tab is actually open.
// A brief grace period server-side absorbs normal device-page navigation.
let sessionPresence = null;
try {
  if (typeof window.EventSource === "function") {
    sessionPresence = new window.EventSource(proxyPath + "/__remote_ops/presence");
  }
} catch (_) {}
window.addEventListener("pagehide", () => {
  if (sessionPresence) sessionPresence.close();
}, {once:true});
// Presence is intentionally not activity. Only browser-originated input makes
// a same-origin proxy request, throttled so typing/clicking cannot create a
// keepalive loop. Device scripts cannot synthesize an isTrusted event.
let lastOperatorActivity = 0;
function reportOperatorActivity(event) {
  if (!event || !event.isTrusted || Date.now() - lastOperatorActivity < 45000) return;
  lastOperatorActivity = Date.now();
  fetch(proxyPath + "/__remote_ops/activity", {method:"POST", credentials:"same-origin", cache:"no-store"}).catch(() => {});
}
for (const type of ["pointerdown", "keydown", "touchstart"]) document.addEventListener(type, reportOperatorActivity, {passive:true, capture:true});
})();
`
