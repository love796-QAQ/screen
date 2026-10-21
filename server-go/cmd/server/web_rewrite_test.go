package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func TestRewriteDeviceURL(t *testing.T) {
	session := &remoteSession{Host: "192.168.1.104", Port: 80, Protocol: "http"}
	origin := "https://session.proxy.example:8443"
	cases := []struct {
		name, input, want string
		bad               bool
	}{
		{"relative", "../login?next=%2F#form", "../login?next=%2F#form", false},
		{"root", "/admin/page", origin + "/admin/page", false},
		{"fragment", "#status", "#status", false},
		{"empty", "", "", false},
		{"absolute", "http://192.168.1.104/login?next=%2F#form", origin + "/login?next=%2F#form", false},
		{"escaped path", "http://192.168.1.104/a%2Fb?q=1", origin + "/a%2Fb?q=1", false},
		{"explicit default port", "http://192.168.1.104:80/", origin + "/", false},
		{"network path", "//192.168.1.104/image.jpg", origin + "/image.jpg", false},
		{"websocket", "ws://192.168.1.104/events?key=ok", "wss://session.proxy.example:8443/events?key=ok", false},
		{"outer spaces", " http://192.168.1.104/login ", origin + "/login", false},
		{"wrong target", "http://192.168.1.218/", "", true},
		{"wrong port", "http://192.168.1.104:81/", "", true},
		{"wrong scheme", "https://192.168.1.104:80/", "", true},
		{"wrong socket scheme", "wss://192.168.1.104:80/", "", true},
		{"network path wrong target", "//evil.example/", "", true},
		{"ambiguous slashes", "///evil.example/", "", true},
		{"ambiguous backslash", `/\evil.example/`, "", true},
		{"browser ignored whitespace", "ht\ttp://evil.example/", "", true},
		{"userinfo", "http://user:secret@192.168.1.104/", "", true},
		{"opaque", "http:evil.example", "", true},
		{"script", "javascript:alert(1)", "", true},
		{"data redirect", "data:text/html,hello", "", true},
		{"blob redirect", "blob:" + origin + "/key", "", true},
		{"malformed escape", "/%XX", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rewriteDeviceURL(tc.input, session, origin)
			if (err != nil) != tc.bad || got != tc.want {
				t.Fatalf("rewriteDeviceURL(%q) = %q, %v; want %q, bad=%v", tc.input, got, err, tc.want, tc.bad)
			}
		})
	}
	secure := &remoteSession{Host: "2001:db8::1", Port: 443, Protocol: "https"}
	got, err := rewriteDeviceURL("wss://[2001:db8::1]/events", secure, "http://session.localhost:18080")
	if err != nil || got != "ws://session.localhost:18080/events" {
		t.Fatalf("IPv6 rewrite = %q, %v", got, err)
	}
}

func rewriteTestHTML(t *testing.T, input string) string {
	t.Helper()
	body := rewriteHTML(io.NopCloser(strings.NewReader(input)), &remoteSession{Host: "192.168.1.104", Port: 80, Protocol: "http"}, "https://session.proxy.example")
	defer body.Close()
	result, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(result)
}

func TestRewriteHTMLInjectionAndAttributes(t *testing.T) {
	input := `<!doctype html><html><head><meta charset="utf-8"><base href="http://192.168.1.104/admin/"><script src="http://192.168.1.104/main.js"></script></head><body><a href="http://192.168.1.104/login?a=1&amp;b=2#page">link</a><form action="http://192.168.1.104/save"><button formaction="http://192.168.1.104/apply">save</button></form><video poster="http://192.168.1.104/poster.png"></video><object data="http://192.168.1.104/player"></object><img src="images/logo.png"><svg><use xlink:href="http://192.168.1.104/icons.svg#status"></use></svg><script>const raw = "<span>&value</span>";</script></body></html>`
	got := rewriteTestHTML(t, input)
	if strings.Count(got, proxyClientPath) != 1 || !strings.Contains(got, `<head><script data-remote-ops-client src="`+proxyClientPath+`"></script>`) {
		t.Fatalf("missing early single injection: %s", got)
	}
	if strings.Contains(got, "http://192.168.1.104") {
		t.Fatalf("device URL remains: %s", got)
	}
	for _, want := range []string{`href="https://session.proxy.example/admin/"`, `src="https://session.proxy.example/main.js"`, `href="https://session.proxy.example/login?a=1&amp;b=2#page"`, `action="https://session.proxy.example/save"`, `formaction="https://session.proxy.example/apply"`, `poster="https://session.proxy.example/poster.png"`, `data="https://session.proxy.example/player"`, `src="images/logo.png"`, `xlink:href="https://session.proxy.example/icons.svg#status"`, `const raw = "<span>&value</span>";`} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten HTML missing %q: %s", want, got)
		}
	}
}

func TestRewriteExternalHPUnifiedHTTPSUpgrade(t *testing.T) {
	const source = `e.hlp.isOverHttps=function(){return e.hlp.hasHttpsPrefix(String(window.location))};e.hlp.switchToHttps=function(){window.location=String(window.location).replace(/^http:\/\//,"https://")};`
	origin := "http://ops.example:18080/__remote_ops/web/12345678-1234-1234-1234-123456789abc"
	for _, tc := range []struct {
		name, protocol, want string
		wantOuterPredicate   bool
	}{
		{"http route retains HP predicate", "http", `window.location=window.__remoteOpsMapNavigation("http://ops.example:18080/__remote_ops/web/12345678-1234-1234-1234-123456789abc/__remote_ops/upgrade-https?next="+encodeURIComponent(location.pathname+location.search+location.hash))`, true},
		{"https virtual device scheme", "https", "e.hlp.isOverHttps=function(){return true};e.hlp.switchToHttps=function(){void 0}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := rewriteProxyTextResponse(io.NopCloser(strings.NewReader(source)), "application/javascript", &remoteSession{Protocol: tc.protocol}, origin)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			got, err := io.ReadAll(body)
			if err != nil || !strings.Contains(string(got), tc.want) || strings.Contains(string(got), `replace(/^http`) {
				t.Fatalf("external JS rewrite = %q, %v", got, err)
			}
			if tc.wantOuterPredicate != strings.Contains(string(got), "e.hlp.isOverHttps=function(){return e.hlp.hasHttpsPrefix(String(window.location))}") {
				t.Fatalf("HP predicate rewrite mismatch: %q", got)
			}
			if tc.protocol == "https" && strings.Contains(string(got), "String(window.location)") {
				t.Fatalf("secure HP predicate still reads outer location: %q", got)
			}
		})
	}
	const unrelated = `other.isOverHttps=function(){return other.hasHttpsPrefix(String(window.location))};`
	body, err := rewriteProxyTextResponse(io.NopCloser(strings.NewReader(unrelated)), "application/javascript", &remoteSession{Protocol: "https"}, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != unrelated {
		t.Fatalf("unrelated HTTPS predicate was changed: %q, %v", got, err)
	}
}

func TestRewriteHTMLFailClosed(t *testing.T) {
	got := rewriteTestHTML(t, `<html><head><meta http-equiv="REFRESH" content="0; url=http://evil.example/"><meta HTTP-EQUIV="Content-Security-Policy" content="script-src 'none'"></head><body><a href="//evil.example/" ping="http://evil.example/ping">bad</a><img src="http://evil.example/image" srcset="http://evil.example/image 2x"><img src="data:image/png;base64,AAAA"><img src="blob:https://session.proxy.example/local"><img src="blob:https://evil.example/external"></body></html>`)
	if strings.Contains(got, "evil.example") || strings.Contains(strings.ToLower(got), "http-equiv") || strings.Contains(got, "srcset=") || strings.Contains(got, "ping=") {
		t.Fatalf("unsafe attributes remained: %s", got)
	}
	if !strings.Contains(got, `src="data:image/png;base64,AAAA"`) || !strings.Contains(got, `src="blob:https://session.proxy.example/local"`) || strings.Count(got, "about:blank") != 3 {
		t.Fatalf("resource handling mismatch: %s", got)
	}
}

func TestRewriteHTMLInjectsBeforeScriptWithoutHead(t *testing.T) {
	for _, input := range []string{`<script>first()</script>`, `<!-- comment --><body><script>first()</script>`, `<html><title>Device</title><script>first()</script>`, `<html><script>first()</script>`} {
		got := rewriteTestHTML(t, input)
		if strings.Index(got, proxyClientPath) > strings.Index(got, "first()") || strings.Count(got, proxyClientPath) != 1 {
			t.Errorf("injection was too late: %s", got)
		}
	}
}

func TestRewriteProxyTextResponseRewritesModuleAndCSSRoots(t *testing.T) {
	session := &remoteSession{Host: "192.168.1.43", Port: 8080, Protocol: "http"}
	origin := "http://ops.example.edu/__remote_ops/web/12345678-1234-1234-1234-123456789abc"
	js := "import \"/node_modules/vite/dist/client/env.mjs\";\n" +
		"import App from \"/src/App.vue\";\n" +
		"export { value } from \"/src/value.ts\";\n" +
		"const lazy = import(\"/src/lazy.ts\");\n" +
		"const text = \"/this-is-display-text\";\n" +
		"fetch(\"/api/runtime\");"
	body, err := rewriteProxyTextResponse(io.NopCloser(strings.NewReader(js)), "text/javascript; charset=utf-8", session, origin)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	for _, want := range []string{
		"import \"" + origin + "/node_modules/vite/dist/client/env.mjs\"",
		"from \"" + origin + "/src/App.vue\"",
		"from \"" + origin + "/src/value.ts\"",
		"import(\"" + origin + "/src/lazy.ts\")",
		"const text = \"/this-is-display-text\"",
		"fetch(\"/api/runtime\")",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	redirects := "window.location.href = \"/login?redirect=home\"; location.replace('/logout');"
	body, err = rewriteProxyTextResponse(io.NopCloser(strings.NewReader(redirects)), "application/javascript", session, origin)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, err = io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	got = string(gotBytes)
	for _, want := range []string{
		`window.location.href = window.__remoteOpsMapNavigation("/login?redirect=home")`,
		`location.replace(window.__remoteOpsMapNavigation('/logout'))`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	css := "@import \"/assets/base.css\"; .logo{background:url('/assets/logo.svg')} .font{src:url(/fonts/device.woff2)}"
	body, err = rewriteProxyTextResponse(io.NopCloser(strings.NewReader(css)), "text/css", session, origin)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, err = io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	got = string(gotBytes)
	for _, want := range []string{"@import \"" + origin + "/assets/base.css\"", "url('" + origin + "/assets/logo.svg')", "url(" + origin + "/fonts/device.woff2)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

type rewriteFailingReader struct{ closed bool }

func (r *rewriteFailingReader) Read(p []byte) (int, error) {
	copy(p, `import "/prefix";`)
	return len(`import "/prefix";`), errors.New("upstream read failed")
}
func (r *rewriteFailingReader) Close() error { r.closed = true; return nil }

func TestRewriteProxyTextResponsePropagatesUpstreamReadError(t *testing.T) {
	source := &rewriteFailingReader{}
	body, err := rewriteProxyTextResponse(source, "application/javascript", &remoteSession{}, "http://session.local")
	if err == nil || body != nil || !source.closed {
		t.Fatalf("read failure must fail closed and close upstream: body=%v err=%v closed=%v", body, err, source.closed)
	}
}

type rewriteTrackedSource struct {
	io.Reader
	closed chan struct{}
	once   sync.Once
	close  func() error
}

func (s *rewriteTrackedSource) Close() error {
	var err error
	s.once.Do(func() {
		if s.close != nil {
			err = s.close()
		}
		close(s.closed)
	})
	return err
}

func TestRewriteHTMLStreamsBeforeEOF(t *testing.T) {
	upstream, writeUpstream := io.Pipe()
	source := &rewriteTrackedSource{Reader: upstream, closed: make(chan struct{}), close: upstream.Close}
	body := rewriteHTML(source, &remoteSession{Host: "192.168.1.104", Port: 80}, "http://session.localhost")
	defer body.Close()
	defer writeUpstream.Close()
	prefix := `<html><head>`
	written := make(chan error, 1)
	go func() { _, err := io.WriteString(writeUpstream, prefix); written <- err }()
	result := make(chan string, 1)
	go func() {
		expected := prefix + `<script data-remote-ops-client src="` + proxyClientPath + `"></script>`
		buffer := make([]byte, len(expected))
		_, err := io.ReadFull(body, buffer)
		if err != nil {
			result <- "error: " + err.Error()
			return
		}
		result <- string(buffer)
	}()
	select {
	case got := <-result:
		if got != prefix+`<script data-remote-ops-client src="`+proxyClientPath+`"></script>` {
			t.Fatalf("unexpected streamed prefix: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rewriter buffered upstream until EOF")
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-source.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("closing rewritten body did not close upstream")
	}
}

func TestRewriteHTMLCloseInterruptsBlockedUpstream(t *testing.T) {
	upstream, writer := io.Pipe()
	source := &rewriteTrackedSource{Reader: upstream, closed: make(chan struct{}), close: upstream.Close}
	body := rewriteHTML(source, &remoteSession{}, "http://session.localhost")
	defer writer.Close()
	readDone := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, body); readDone <- err }()
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-source.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("source remained blocked")
	}
	select {
	case err := <-readDone:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("unexpected close result: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("downstream remained blocked")
	}
}

func TestRewriteHTMLClosesSourceOnTokenizerError(t *testing.T) {
	source := &rewriteTrackedSource{Reader: strings.NewReader(`<script>` + strings.Repeat("x", (32<<20)+1)), closed: make(chan struct{})}
	body := rewriteHTML(source, &remoteSession{}, "http://session.localhost")
	defer body.Close()
	_, err := io.Copy(io.Discard, body)
	if !errors.Is(err, html.ErrBufferExceeded) {
		t.Fatalf("expected bounded tokenizer error, got %v", err)
	}
	select {
	case <-source.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("tokenizer failure did not close source")
	}
}

func TestServeProxyClient(t *testing.T) {
	server := &app{}
	session := &remoteSession{Host: "192.168.1.104", Port: 443, Protocol: "https", ID: "private-session-id", UserID: "private-user-id"}
	response := httptest.NewRecorder()
	server.serveProxyClient(response, httptest.NewRequest(http.MethodGet, proxyClientPath, nil), session, "https://session.proxy.example")
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/javascript") {
		t.Fatalf("unexpected client response: %+v", response)
	}
	body := response.Body.String()
	for _, want := range []string{`"target":"https://192.168.1.104:443"`, `"proxy":"https://session.proxy.example"`, "new URL(", "window.fetch", "XMLHttpRequest.prototype.open", `"WebSocket", "EventSource"`, "HTMLImageElement", "mapImageURL", `String(name).toLowerCase() === "src"`, "MutationObserver", "mapResourceTree", "rewriteCSSURLs", "const insertRule = CSSStyleSheet.prototype.insertRule", "const setProperty = CSSStyleDeclaration.prototype.setProperty", `attributeFilter: ["src", "srcset", "style"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("client script missing %q", want)
		}
	}
	for _, required := range []string{"HTMLScriptElement.prototype", "HTMLLinkElement.prototype", "nativeElementSetAttribute", "rewriteHTMLFragment", "window.__remoteOpsMapNavigation"} {
		if !strings.Contains(body, required) {
			t.Errorf("client script missing navigation or dynamic resource safeguard %q", required)
		}
	}
	for _, forbidden := range []string{"\nElement.prototype.setAttribute =", "window.location ="} {
		if strings.Contains(body, forbidden) {
			t.Errorf("image resource mapping exceeded its narrow scope: %q", forbidden)
		}
	}
	for _, forbidden := range []string{session.ID, session.UserID, "access_token", "Authorization", "localStorage", "sessionStorage"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("client script contains private state or credentials: %q", forbidden)
		}
	}
	head := httptest.NewRecorder()
	server.serveProxyClient(head, httptest.NewRequest(http.MethodHead, proxyClientPath, nil), session, "https://session.proxy.example")
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD returned a body: %s", head.Body.String())
	}
	post := httptest.NewRecorder()
	server.serveProxyClient(post, httptest.NewRequest(http.MethodPost, proxyClientPath, nil), session, "https://session.proxy.example")
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST was allowed: %d", post.Code)
	}
}

func TestProxyClientCSSURLMapperRuntime(t *testing.T) {
	for _, origins := range []struct{ target, proxy string }{
		{"https://192.168.1.104", "https://session.proxy.example"},
		{"http://192.168.1.1", "http://91.213.189.202:18080"},
		{"http://192.168.1.1:8080", "http://session.proxy.example"},
	} {
		t.Run(origins.target+"_via_"+origins.proxy, func(t *testing.T) {
			if _, err := exec.LookPath("node"); err != nil {
				t.Skip("node is required for the client-script runtime check")
			}
			server := &app{}
			session := &remoteSession{Host: "192.168.1.104", Port: 443, Protocol: "https"}
			response := httptest.NewRecorder()
			server.serveProxyClient(response, httptest.NewRequest(http.MethodGet, proxyClientPath, nil), session, "https://session.proxy.example/__remote_ops/web/test-session")
			script := response.Body.String()
			if !strings.HasSuffix(script, "})();\n") {
				t.Fatal("unexpected proxy client wrapper")
			}
			script = strings.TrimSuffix(script, "})();\n") + ";globalThis.__test={rewriteCSSURLs,mapResourceTree,mapURL};})();\n"
			const harness = `
const vm=require("vm"), fs=require("fs");
class Sheet { constructor(href){this.href=href} insertRule(rule){this.rule=rule;return 0} }
class Decl { setProperty(name,value){this.property=[name,value]} get cssText(){return this.text||""} set cssText(value){this.text=value} }
class Document {}
Object.defineProperty(Document.prototype,"cookie",{configurable:true,get(){return ""},set(value){this._cookie=value}});
class Element { setAttribute(name,value){this[name]=String(value)} getAttribute(name){return this[name]??null} removeAttribute(name){delete this[name]} insertAdjacentHTML(){} }
Object.defineProperty(Element.prototype,"innerHTML",{configurable:true,get(){return this._innerHTML||""},set(value){this._innerHTML=String(value)}});
Object.defineProperty(Element.prototype,"outerHTML",{configurable:true,get(){return this._outerHTML||""},set(value){this._outerHTML=String(value)}});
const context={URL,console,Document,Element,
 document:{baseURI:"https://session.proxy.example/__remote_ops/web/test-session/",documentElement:{nodeType:1,querySelectorAll:()=>[]},addEventListener:()=>{}},
 window:{fetch:undefined,XMLHttpRequest:undefined,WebSocket:undefined,EventSource:undefined,open:undefined,addEventListener:()=>{}},
 history:{},location:{assign:()=>{}},MutationObserver:undefined,CSSStyleSheet:Sheet,CSSStyleDeclaration:Decl};
context.globalThis=context;
vm.runInNewContext(fs.readFileSync(0,"utf8"),context);
const map=context.__test.rewriteCSSURLs;
const cssBase="https://192.168.1.104/framework/Unified.css";
const docBase="https://session.proxy.example/__remote_ops/web/test-session/";
const urlMap=context.__test.mapURL;
for (const [input,base,path] of [
 ["../cgi-bin/ajax",docBase,"/cgi-bin/ajax"],
 ["../../cgi-bin/ajax?x=1#reply",docBase,"/cgi-bin/ajax?x=1#reply"],
 ["../cgi-bin/ajax",docBase+"html/login.html","/cgi-bin/ajax"],
 ["./login",docBase+"html/index.html","/html/login"],
 ["/cgi-bin/ajax",docBase,"/cgi-bin/ajax"],
 ["./img/login/login_phone.png",docBase,"/img/login/login_phone.png"],
 ["/__remote_ops/web/test-session/cgi-bin/ajax",docBase,"/cgi-bin/ajax"],
 [docBase+"cgi-bin/ajax",docBase,"/cgi-bin/ajax"]
]) {
 const want=docBase.slice(0,-1)+path;
 if(urlMap(input,base)!==want) throw new Error("incorrect session URL: "+input+" => "+urlMap(input,base));
 if(urlMap(want,base)!==want) throw new Error("URL mapping is not idempotent");
}
let blocked=false; try {urlMap("https://outside.example/api",docBase)} catch (_) {blocked=true}
if(!blocked) throw new Error("external target was allowed");
const sheet=new context.CSSStyleSheet(cssBase); sheet.insertRule(".x{background:url(icons/lock.png)}");
const decl=new context.CSSStyleDeclaration(); decl.setProperty("background-image","url(/images/cartridge.png)"); decl.cssText="mask-image:url(/images/mask.png)";
const style={nodeType:1,tagName:"STYLE",baseURI:docBase,textContent:".x:before{content:url(/images/pseudo.png)}",querySelectorAll:()=>[]}; context.__test.mapResourceTree(style);
process.stdout.write(JSON.stringify({
 relative:map(".x{background:url(icons/lock.png)}",cssBase),
 root:map(".x{background:url('/images/cartridge.png')}",docBase),
 external:map(".x{background:url(https://outside.example/x.png)}",docBase),
 opaque:map(".x{background:url(data:image/svg+xml,a(b,c));mask:url(blob:https://outside.example/id);content:url(#fragment)}",docBase),
 literal:map("/* url(/images/comment.png) */.x:before{content:'url(/images/literal.png)'} .myurl(/images/not-a-function)",docBase),
 escaped:map(".x{background:url(/images/lock\\2epng)}",docBase),
 idempotent:map(map(".x{background:url(/images/once.png)}",docBase),docBase),
 insertRule:sheet.rule,setProperty:decl.property[1],cssText:decl.text,styleText:style.textContent
}));`
			replace := strings.NewReplacer("https://192.168.1.104:443", origins.target, "https://192.168.1.104", origins.target, "https://session.proxy.example", origins.proxy)
			script = replace.Replace(script)
			cmd := exec.Command("node", "-e", replace.Replace(harness))
			cmd.Stdin = strings.NewReader(script)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("client mapper runtime failed: %v\n%s", err, out)
			}
			var got map[string]string
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("invalid client mapper output %q: %v", out, err)
			}
			checks := map[string]string{
				"relative":    `.x{background:url(https://session.proxy.example/__remote_ops/web/test-session/framework/icons/lock.png)}`,
				"root":        `.x{background:url('https://session.proxy.example/__remote_ops/web/test-session/images/cartridge.png')}`,
				"external":    `.x{background:url(https://outside.example/x.png)}`,
				"opaque":      `.x{background:url(data:image/svg+xml,a(b,c));mask:url(blob:https://outside.example/id);content:url(#fragment)}`,
				"literal":     `/* url(/images/comment.png) */.x:before{content:'url(/images/literal.png)'} .myurl(/images/not-a-function)`,
				"escaped":     `.x{background:url(/images/lock\2epng)}`,
				"idempotent":  `.x{background:url(https://session.proxy.example/__remote_ops/web/test-session/images/once.png)}`,
				"insertRule":  `.x{background:url(https://session.proxy.example/__remote_ops/web/test-session/framework/icons/lock.png)}`,
				"setProperty": `url(https://session.proxy.example/__remote_ops/web/test-session/images/cartridge.png)`,
				"cssText":     `mask-image:url(https://session.proxy.example/__remote_ops/web/test-session/images/mask.png)`,
				"styleText":   `.x:before{content:url(https://session.proxy.example/__remote_ops/web/test-session/images/pseudo.png)}`,
			}
			for name, want := range checks {
				want = replace.Replace(want)
				if got[name] != want {
					t.Errorf("%s mapper output = %q, want %q", name, got[name], want)
				}
			}
		})
	}
}

func TestProxyClientMaintainsWebPresence(t *testing.T) {
	if !strings.Contains(proxyClientScript, `proxyPath + "/__remote_ops/presence"`) {
		t.Fatal("proxy client does not keep a same-origin presence stream")
	}
	if !strings.Contains(proxyClientScript, `window.addEventListener("pagehide"`) {
		t.Fatal("proxy client does not close presence on page exit")
	}
	for _, required := range []string{`"/__remote_ops/activity"`, `event.isTrusted`, `lastOperatorActivity`, `credentials:"same-origin"`} {
		if !strings.Contains(proxyClientScript, required) {
			t.Fatalf("proxy client idle activity missing %q", required)
		}
	}
}

func TestProxyClientKeepsClientSideNavigationInSessionPath(t *testing.T) {
	for _, want := range []string{
		`["pushState", "replaceState"]`,
		`document.addEventListener("click"`,
		`document.addEventListener("submit"`,
		`HTMLFormElement.prototype[method]`,
		`window.open = function`,
		`function hookNavigationURL(proto)`,
		`function tryMapNavigation(value)`,
		`history[method] = function`,
	} {
		if !strings.Contains(proxyClientScript, want) {
			t.Errorf("proxy client does not protect client-side navigation: missing %q", want)
		}
	}
}
