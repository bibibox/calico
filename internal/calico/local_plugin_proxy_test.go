package calico

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeTestPluginManifest(t *testing.T, calicoDir, id, rawJSON string, perm os.FileMode) string {
	t.Helper()
	dir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(rawJSON), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "plugin.json"), perm); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLocalPluginProxyAuthAndRedirect(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	var upstreamHits atomic.Int32
	var seenQuery atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		seenQuery.Store(r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	writeTestPluginManifest(t, calicoDir, "dash", `{
		"id": "dash",
		"name": "Local Dash",
		"description": "Local loopback dashboard",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstream.URL+`"
	}`, 0o644)

	h := s.Routes()

	// 1) Unauthenticated requests (GET /plugins/{id}, GET/POST /plugins/{id}/...) return 401 and never touch upstream.
	for _, tc := range []struct {
		method string
		path   string
		header map[string]string
	}{
		{http.MethodGet, "/plugins/dash", nil},
		{http.MethodGet, "/plugins/dash/", nil},
		{http.MethodGet, "/plugins/dash/api/items", nil},
		{http.MethodPost, "/plugins/dash/api/action", nil},
		{http.MethodGet, "/plugins/dash/", map[string]string{"Authorization": "Bearer wrong-token"}},
		{http.MethodGet, "/plugins/dash/?t=wrong-token", nil},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without valid auth = %d, want 401 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-Calico-Auth") != "required" {
			t.Fatalf("%s %s missing X-Calico-Auth header", tc.method, tc.path)
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("unauthenticated requests reached upstream %d times", upstreamHits.Load())
	}

	// 2) Authenticated /plugins/{id} returns 302 redirect to /plugins/{id}/ (stripping ?t= auth token, preserving others).
	req := httptest.NewRequest(http.MethodGet, "/plugins/dash?t=test-token&tab=metrics", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("GET /plugins/dash status = %d, want 302", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/plugins/dash/?tab=metrics" {
		t.Fatalf("Location = %q, want %q", got, "/plugins/dash/?tab=metrics")
	}
	if len(rec.Result().Cookies()) == 0 {
		t.Fatalf("expected ?t= auth to mint Hub session cookie")
	}

	// 3) Cookie, Bearer token, and ?t= all authenticate /plugins/{id}/... and strip Hub token query params.
	sessionCookie := rec.Result().Cookies()[0]
	for _, tc := range []struct {
		name      string
		path      string
		setupReq  func(*http.Request)
		wantQuery string
	}{
		{
			name: "session cookie",
			path: "/plugins/dash/api/items?page=2",
			setupReq: func(r *http.Request) {
				r.AddCookie(sessionCookie)
			},
			wantQuery: "page=2",
		},
		{
			name: "bearer token",
			path: "/plugins/dash/api/items?page=3",
			setupReq: func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer test-token")
			},
			wantQuery: "page=3",
		},
		{
			name: "query ?t= stripped",
			path: "/plugins/dash/api/items?t=test-token&page=4",
			setupReq: func(r *http.Request) {
			},
			wantQuery: "page=4",
		},
		{
			name: "cookie plus query ?t= still stripped",
			path: "/plugins/dash/api/items?t=test-token&page=5",
			setupReq: func(r *http.Request) {
				r.AddCookie(sessionCookie)
			},
			wantQuery: "page=5",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			tc.setupReq(r)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, r)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rr.Code, rr.Body.String())
			}
			if gotQ, _ := seenQuery.Load().(string); gotQ != tc.wantQuery {
				t.Fatalf("upstream RawQuery = %q, want %q", gotQ, tc.wantQuery)
			}
		})
	}

	// 4) Paired browser device is allowed; paired computer/node device is denied (401).
	auths := newAuth(nil, "test-token")
	auths.devices[hashToken("browser-dev-tok")] = &Device{ID: "d-phone", Name: "iPhone", Kind: "browser", Hash: hashToken("browser-dev-tok")}
	auths.devices[hashToken("node-dev-tok")] = &Device{ID: "d-node", Name: "Box", Kind: "node", Hash: hashToken("node-dev-tok")}
	s.auths = auths

	bReq := httptest.NewRequest(http.MethodGet, "/plugins/dash/api/items", nil)
	bReq.Header.Set("Authorization", "Bearer browser-dev-tok")
	bRec := httptest.NewRecorder()
	h.ServeHTTP(bRec, bReq)
	if bRec.Code != http.StatusOK {
		t.Fatalf("paired browser token = %d, want 200", bRec.Code)
	}

	nReq := httptest.NewRequest(http.MethodGet, "/plugins/dash/api/items", nil)
	nReq.Header.Set("Authorization", "Bearer node-dev-tok")
	nRec := httptest.NewRecorder()
	h.ServeHTTP(nRec, nReq)
	if nRec.Code != http.StatusUnauthorized {
		t.Fatalf("paired node token = %d, want 401", nRec.Code)
	}

	// 5) Invalid plugin IDs return 404 rather than reflecting into redirects.
	for _, badPath := range []string{"/plugins/UPPER", "/plugins/UPPER/", "/plugins/bad!id/"} {
		badRec := doPluginReq(t, h, http.MethodGet, badPath, nil)
		if badRec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", badPath, badRec.Code)
		}
	}

	// 6) HTML without <head> still injects the prefix shim and rewrites attributes cleanly.
	noHead := string(rewritePluginHTML([]byte(`<html><body><a href="/x">x</a></body></html>`), "/plugins/dash"))
	if !strings.Contains(noHead, `<html><script>(function(){var P="/plugins/dash"`) || !strings.Contains(noHead, `href="/plugins/dash/x"`) {
		t.Fatalf("no-head HTML rewrite failed: %s", noHead)
	}
}

func TestLocalPluginProxyRejectsNonLoopbackAndSSRF(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	writeTestPluginManifest(t, calicoDir, "ext-web", `{
		"id": "ext-web",
		"name": "External Dashboard",
		"description": "External HTTPS web_url",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://dashboard.example.com/app"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "imds-web", `{
		"id": "imds-web",
		"name": "Cloud Metadata",
		"description": "Link-local non-loopback IP",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://169.254.169.254/latest/meta-data"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "lan-web", `{
		"id": "lan-web",
		"name": "Private LAN",
		"description": "RFC1918 non-loopback IP",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://10.0.0.5:8080/"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "no-web", `{
		"id": "no-web",
		"name": "No Web",
		"description": "No web_url declared",
		"kind": "service",
		"version": "1.0.0"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "unsafe-perm", `{
		"id": "unsafe-perm",
		"name": "Unsafe Perm",
		"description": "World-writable manifest",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:9999"
	}`, 0o666)

	h := s.Routes()

	for _, tc := range []struct {
		path     string
		wantCode int
	}{
		{"/plugins/ext-web/", http.StatusForbidden},
		{"/plugins/imds-web/", http.StatusForbidden},
		{"/plugins/lan-web/", http.StatusForbidden},
		{"/plugins/unsafe-perm/", http.StatusForbidden},
		{"/plugins/no-web/", http.StatusNotFound},
		{"/plugins/unknown-plugin/", http.StatusNotFound},
	} {
		rec := doPluginReq(t, h, http.MethodGet, tc.path, nil)
		if rec.Code != tc.wantCode {
			t.Fatalf("GET %s = %d, want %d (body=%s)", tc.path, rec.Code, tc.wantCode, rec.Body.String())
		}
	}

	// Direct parseLoopbackPluginWebURL edge cases
	for _, good := range []string{
		"http://127.0.0.1:8080",
		"http://127.0.0.1:8080/panel",
		"https://localhost:8443/ui",
		"http://[::1]:9000/",
		"http://127.0.0.2:7000",
	} {
		if _, ok := parseLoopbackPluginWebURL(good); !ok {
			t.Fatalf("expected loopback URL %q to be accepted", good)
		}
	}
	for _, bad := range []string{
		"",
		"https://example.com",
		"http://0.0.0.0:8080",
		"http://[::]:8080",
		"http://169.254.169.254:80",
		"http://192.168.1.10:8080",
		"http://127.0.0.1.nip.io:8080",
		"http://evil.localhost:8080",
		"http://[::ffff:127.0.0.1]:8080",
		"http://user:pass@127.0.0.1:8080",
		"ftp://127.0.0.1:21",
		"javascript:alert(1)",
	} {
		if _, ok := parseLoopbackPluginWebURL(bad); ok {
			t.Fatalf("expected non-loopback/invalid URL %q to be rejected", bad)
		}
	}

	// Direct DialContext SSRF guard check (blocks non-loopback IPs and non-localhost domains before dialing).
	dialer := &net.Dialer{Timeout: time.Second}
	for _, addr := range []string{
		"8.8.8.8:80",
		"169.254.169.254:80",
		"10.0.0.1:8080",
		"0.0.0.0:8080",
		"example.com:80",
		"[fe80::1%eth0]:80",
	} {
		if conn, err := dialLoopbackOnly(context.Background(), dialer, net.DefaultResolver, "tcp", addr); err == nil {
			_ = conn.Close()
			t.Fatalf("dialLoopbackOnly(%q) succeeded, expected error", addr)
		}
	}
}

func TestLocalPluginProxyHTMLRewriteAndShim(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	rawHTML := `<!doctype html>
<html>
<head data-app="board">
  <meta charset="utf-8">
  <meta name="csrf-token" content="local-csrf-42">
  <link rel="stylesheet" href="/static/app.css">
  <link rel="icon" href='//cdn.example.com/favicon.ico'>
  <script src="/static/app.js"></script>
</head>
<body>
  <a href="/">Home</a>
  <a href="/?tab=2">Tab 2</a>
  <a href="/plugins/board/already">Already Prefixed</a>
  <a href="/plugins/board">Exact Prefix</a>
  <a href="/plugins/board-other/x">Sibling Prefix</a>
  <a href="https://external.example.com/docs">Docs</a>
  <a href="relative/page.html">Relative</a>
  <img src='/assets/logo.png' data-src="/raw-data-attr">
  <form method="POST" action="/api/save"><button formaction="/api/alt">Save</button></form>
  <script>
    const tpl = '<a href="/untouched-in-js">raw</a>';
    fetch('/api/status');
  </script>
</body>
</html>`

	var gotAcceptEncoding atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAcceptEncoding.Store(r.Header.Get("Accept-Encoding"))
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"upstream-etag"`)
			_, _ = w.Write([]byte(rawHTML))
		case "/gzipped":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			_, _ = zw.Write([]byte(`<html><head></head><body><a href="/gz-link">gz</a></body></html>`))
			_ = zw.Close()
			_, _ = w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	writeTestPluginManifest(t, calicoDir, "board", `{
		"id": "board",
		"name": "Board",
		"description": "Local SPA dashboard",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstream.URL+`"
	}`, 0o644)

	h := s.Routes()

	req := httptest.NewRequest(http.MethodGet, "/plugins/board/", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /plugins/board/ = %d, want 200", rec.Code)
	}
	if ae, _ := gotAcceptEncoding.Load().(string); ae != "identity" {
		t.Fatalf("upstream Accept-Encoding = %q, want identity", ae)
	}
	if gotCE := rec.Header().Get("Content-Encoding"); gotCE != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", gotCE)
	}
	if gotVary := rec.Header().Get("Vary"); !strings.Contains(gotVary, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", gotVary)
	}
	if gotCL := rec.Header().Get("Content-Length"); gotCL != "" {
		t.Fatalf("expected stale uncompressed Content-Length to be removed on gzipped response, got %q", gotCL)
	}
	gotETag := rec.Header().Get("ETag")
	if !strings.HasPrefix(gotETag, `W/"`) || gotETag == `"upstream-etag"` {
		t.Fatalf("expected weak ETag recomputed for rewritten HTML (not stale upstream ETag), got %q", gotETag)
	}

	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader on rewritten HTML: %v", err)
	}
	rawBody, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip rewritten HTML: %v", err)
	}
	if err := zr.Close(); err != nil {
		t.Fatalf("close gzip reader: %v", err)
	}
	if rec.Body.Len() >= len(rawBody) {
		t.Fatalf("expected gzipped HTML (%d bytes) smaller than raw (%d bytes)", rec.Body.Len(), len(rawBody))
	}
	body := string(rawBody)

	// Verify uncompressed client receives exact Content-Length, Vary, and matching weak ETag.
	plainReq := httptest.NewRequest(http.MethodGet, "/plugins/board/", nil)
	plainReq.Header.Set("Authorization", "Bearer test-token")
	plainRec := httptest.NewRecorder()
	h.ServeHTTP(plainRec, plainReq)
	if plainRec.Code != http.StatusOK {
		t.Fatalf("plain GET /plugins/board/ = %d, want 200", plainRec.Code)
	}
	if plainRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("plain GET unexpected Content-Encoding = %q", plainRec.Header().Get("Content-Encoding"))
	}
	if plainRec.Header().Get("Content-Length") != strconv.Itoa(len(rawBody)) {
		t.Fatalf("plain GET Content-Length = %q, want %d", plainRec.Header().Get("Content-Length"), len(rawBody))
	}
	if plainRec.Header().Get("ETag") != gotETag {
		t.Fatalf("plain GET ETag = %q, want %q", plainRec.Header().Get("ETag"), gotETag)
	}
	if plainRec.Body.String() != body {
		t.Fatalf("plain GET HTML differs from gunzipped HTML")
	}

	// Verify attribute rewrites and preserved tags.
	for _, want := range []string{
		`<head data-app="board"><script>(function(){var P="/plugins/board"`,
		`<meta name="csrf-token" content="local-csrf-42">`,
		`href="/plugins/board/static/app.css"`,
		`href='//cdn.example.com/favicon.ico'`,
		`<script src="/plugins/board/static/app.js"></script>`,
		`href="/plugins/board/"`,
		`href="/plugins/board/?tab=2"`,
		`href="/plugins/board/already"`,
		`href="/plugins/board"`,
		`href="/plugins/board/plugins/board-other/x"`,
		`href="https://external.example.com/docs"`,
		`href="relative/page.html"`,
		`src='/plugins/board/assets/logo.png'`,
		`data-src="/raw-data-attr"`,
		`action="/plugins/board/api/save"`,
		`formaction="/plugins/board/api/alt"`,
		`const tpl = '<a href="/untouched-in-js">raw</a>';`,
		`window.fetch`,
		`XMLHttpRequest.prototype.open`,
		`window.EventSource`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rewritten HTML missing %q\n--- body ---\n%s", want, body)
		}
	}
	if strings.Contains(body, `/plugins/board/plugins/board/already`) {
		t.Fatalf("double-prefixed already-prefixed path in HTML")
	}

	// Verify transparent gunzip fallback when upstream still sends Content-Encoding: gzip.
	gzReq := httptest.NewRequest(http.MethodGet, "/plugins/board/gzipped", nil)
	gzReq.Header.Set("Authorization", "Bearer test-token")
	gzRec := httptest.NewRecorder()
	h.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK {
		t.Fatalf("GET /plugins/board/gzipped = %d, want 200", gzRec.Code)
	}
	if gzRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected Content-Encoding to be cleared after decompression, got %q", gzRec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(gzRec.Body.String(), `href="/plugins/board/gz-link"`) {
		t.Fatalf("gzipped HTML was not decompressed & rewritten: %s", gzRec.Body.String())
	}

	// Same upstream-gzipped HTML requested by a gzip-capable client is gunzipped,
	// rewritten, and cleanly re-compressed once on egress.
	gzClientReq := httptest.NewRequest(http.MethodGet, "/plugins/board/gzipped", nil)
	gzClientReq.Header.Set("Authorization", "Bearer test-token")
	gzClientReq.Header.Set("Accept-Encoding", "gzip")
	gzClientRec := httptest.NewRecorder()
	h.ServeHTTP(gzClientRec, gzClientReq)
	if gzClientRec.Code != http.StatusOK {
		t.Fatalf("gzip GET /plugins/board/gzipped = %d, want 200", gzClientRec.Code)
	}
	if gzClientRec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected egress Content-Encoding=gzip, got %q", gzClientRec.Header().Get("Content-Encoding"))
	}
	zr2, err := gzip.NewReader(bytes.NewReader(gzClientRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader on re-gzipped HTML: %v", err)
	}
	reGzippedHTML, err := io.ReadAll(zr2)
	_ = zr2.Close()
	if err != nil {
		t.Fatalf("read re-gzipped HTML: %v", err)
	}
	if !strings.Contains(string(reGzippedHTML), `href="/plugins/board/gz-link"`) {
		t.Fatalf("re-gzipped HTML missing rewritten link: %s", string(reGzippedHTML))
	}

	// Optional runtime JS verification of the injected shim via node when available.
	if _, err := exec.LookPath("node"); err == nil {
		shim := string(buildPluginProxyShimScript("/plugins/board"))
		jsCode := strings.TrimSuffix(strings.TrimPrefix(shim, "<script>"), "</script>")
		harness := `
const seen = { fetch: [], xhr: [], es: [] };
global.location = { origin: "https://hub.example.com" };
global.window = global;
global.window.fetch = function(input, init) {
  seen.fetch.push(typeof input === "string" ? input : (input instanceof URL ? input.href : input.url));
  return Promise.resolve({ ok: true });
};
global.XMLHttpRequest = function() {};
global.XMLHttpRequest.prototype.open = function(method, url) { seen.xhr.push([method, String(url)]); };
global.EventSource = function(url, cfg) { this.url = String(url); this.cfg = cfg; seen.es.push(String(url)); };
global.EventSource.CONNECTING = 0; global.EventSource.OPEN = 1; global.EventSource.CLOSED = 2;
` + jsCode + `
window.fetch("/api/status");
window.fetch("//cdn.example.com/lib.js");
window.fetch("https://other.example.com/x");
window.fetch("/plugins/board/api/keep");
window.fetch("https://hub.example.com/api/abs");
window.fetch(new URL("/api/urlobj", location.origin));
const x = new XMLHttpRequest();
x.open("POST", "/api/submit", true);
x.open("GET", "//cdn.example.com/raw", true);
const es = new EventSource("/api/events");
if (!(es instanceof EventSource)) throw new Error("EventSource instanceof broken");
console.log(JSON.stringify(seen));
`
		out, err := runNodeScript(t, harness)
		if err != nil {
			t.Fatalf("node shim harness failed: %v\n%s", err, string(out))
		}
		var res struct {
			Fetch []string   `json:"fetch"`
			XHR   [][]string `json:"xhr"`
			ES    []string   `json:"es"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
			t.Fatalf("parse node output %q: %v", string(out), err)
		}
		wantFetch := []string{
			"/plugins/board/api/status",
			"//cdn.example.com/lib.js",
			"https://other.example.com/x",
			"/plugins/board/api/keep",
			"https://hub.example.com/plugins/board/api/abs",
			"https://hub.example.com/plugins/board/api/urlobj",
		}
		if strings.Join(res.Fetch, "|") != strings.Join(wantFetch, "|") {
			t.Fatalf("fetch shim got %v, want %v", res.Fetch, wantFetch)
		}
		if len(res.XHR) != 2 || res.XHR[0][1] != "/plugins/board/api/submit" || res.XHR[1][1] != "//cdn.example.com/raw" {
			t.Fatalf("xhr shim got %v", res.XHR)
		}
		if len(res.ES) != 1 || res.ES[0] != "/plugins/board/api/events" {
			t.Fatalf("EventSource shim got %v", res.ES)
		}
	}
}

func TestLocalPluginProxySameOriginPostCredentialStrippingAndCSRF(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	type capturedReq struct {
		Method   string
		Path     string
		Host     string
		Origin   string
		Referer  string
		Auth     string
		Cookie   string
		Prefix   string
		CSRF     string
		BodyText string
	}
	var last capturedReq
	var upstreamHits atomic.Int32

	var upstreamURL string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		b, _ := io.ReadAll(r.Body)
		last = capturedReq{
			Method:   r.Method,
			Path:     r.URL.Path,
			Host:     r.Host,
			Origin:   r.Header.Get("Origin"),
			Referer:  r.Header.Get("Referer"),
			Auth:     r.Header.Get("Authorization"),
			Cookie:   r.Header.Get("Cookie"),
			Prefix:   r.Header.Get("X-Forwarded-Prefix"),
			CSRF:     r.Header.Get("X-CSRF-Token"),
			BodyText: string(b),
		}
		// Simulate a strict local plugin that enforces loopback Host + Origin + CSRF token.
		u, _ := url.Parse(upstreamURL)
		if r.Host != u.Host {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != u.Scheme+"://"+u.Host {
			http.Error(w, "bad origin", http.StatusForbidden)
			return
		}
		if r.Header.Get("X-CSRF-Token") != "csrf-secret-99" {
			http.Error(w, "bad csrf", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"saved":true}`))
	}))
	defer upstream.Close()
	upstreamURL = upstream.URL
	targetURL, _ := url.Parse(upstreamURL)

	writeTestPluginManifest(t, calicoDir, "strict-app", `{
		"id": "strict-app",
		"name": "Strict App",
		"description": "Local plugin enforcing loopback Host/Origin and CSRF",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstreamURL+`"
	}`, 0o644)

	h := s.Routes()
	hubCookieName := s.cookieName()

	// 1) Same-origin POST succeeds; Hub cookie & Authorization are stripped; Host/Origin/Referer/Prefix rewritten.
	req := httptest.NewRequest(http.MethodPost, "http://hub.local:7799/plugins/strict-app/api/save", strings.NewReader(`{"k":"v"}`))
	req.Host = "hub.local:7799"
	req.Header.Set("Authorization", "Bearer test-token")
	req.AddCookie(&http.Cookie{Name: hubCookieName, Value: "test-token"})
	req.AddCookie(&http.Cookie{Name: cookieName, Value: "legacy-hub-tok"})
	req.AddCookie(&http.Cookie{Name: "plugin_pref", Value: "dark"})
	req.Header.Set("Origin", "http://hub.local:7799")
	req.Header.Set("Referer", "http://hub.local:7799/plugins/strict-app/")
	req.Header.Set("X-CSRF-Token", "csrf-secret-99")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin POST = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if last.Auth != "" {
		t.Fatalf("Hub Authorization leaked to upstream: %q", last.Auth)
	}
	if strings.Contains(last.Cookie, "calico_token") || strings.Contains(last.Cookie, "test-token") {
		t.Fatalf("Hub Cookie leaked to upstream: %q", last.Cookie)
	}
	if last.Cookie != "plugin_pref=dark" {
		t.Fatalf("expected non-Calico plugin cookie preserved, got %q", last.Cookie)
	}
	if last.Host != targetURL.Host {
		t.Fatalf("upstream Host = %q, want %q", last.Host, targetURL.Host)
	}
	if last.Origin != upstreamURL {
		t.Fatalf("upstream Origin = %q, want %q", last.Origin, upstreamURL)
	}
	if last.Referer != upstreamURL+"/" {
		t.Fatalf("upstream Referer = %q, want %q", last.Referer, upstreamURL+"/")
	}
	if last.Prefix != "/plugins/strict-app" {
		t.Fatalf("upstream X-Forwarded-Prefix = %q, want /plugins/strict-app", last.Prefix)
	}
	if last.BodyText != `{"k":"v"}` {
		t.Fatalf("upstream body = %q", last.BodyText)
	}

	// Verify Cookie header is deleted entirely when only Hub cookie was present.
	reqOnlyHubCookie := httptest.NewRequest(http.MethodPost, "http://hub.local:7799/plugins/strict-app/api/save", strings.NewReader(`{}`))
	reqOnlyHubCookie.Host = "hub.local:7799"
	reqOnlyHubCookie.AddCookie(&http.Cookie{Name: hubCookieName, Value: "test-token"})
	reqOnlyHubCookie.Header.Set("Origin", "http://hub.local:7799")
	reqOnlyHubCookie.Header.Set("X-CSRF-Token", "csrf-secret-99")
	recOnly := httptest.NewRecorder()
	h.ServeHTTP(recOnly, reqOnlyHubCookie)
	if recOnly.Code != http.StatusOK {
		t.Fatalf("cookie-only same-origin POST = %d, want 200", recOnly.Code)
	}
	if last.Cookie != "" {
		t.Fatalf("expected empty upstream Cookie when only Hub cookie was sent, got %q", last.Cookie)
	}

	// 2) Cross-origin unsafe requests (POST/PUT/PATCH/DELETE + WebSocket upgrade) must be rejected with 403.
	hitsBefore := upstreamHits.Load()
	for _, tc := range []struct {
		name    string
		method  string
		headers map[string]string
	}{
		{"cross-site Origin POST", http.MethodPost, map[string]string{"Origin": "https://evil.example"}},
		{"null Origin POST", http.MethodPost, map[string]string{"Origin": "null"}},
		{"different port Origin POST", http.MethodPost, map[string]string{"Origin": "http://hub.local:9999"}},
		{"cross-site Referer POST", http.MethodPost, map[string]string{"Referer": "https://evil.example/phish"}},
		{"cross-site Sec-Fetch-Site POST", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{"cross-site PUT", http.MethodPut, map[string]string{"Origin": "https://evil.example"}},
		{"cross-site PATCH", http.MethodPatch, map[string]string{"Origin": "https://evil.example"}},
		{"cross-site DELETE", http.MethodDelete, map[string]string{"Origin": "https://evil.example"}},
		{"cross-site WebSocket upgrade", http.MethodGet, map[string]string{"Upgrade": "websocket", "Origin": "https://evil.example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://hub.local:7799/plugins/strict-app/api/save", strings.NewReader(`{}`))
			r.Host = "hub.local:7799"
			r.AddCookie(&http.Cookie{Name: hubCookieName, Value: "test-token"})
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, r)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("%s = %d, want 403 (body=%s)", tc.name, rr.Code, rr.Body.String())
			}
		})
	}
	if upstreamHits.Load() != hitsBefore {
		t.Fatalf("cross-origin rejected requests reached upstream (%d -> %d)", hitsBefore, upstreamHits.Load())
	}
}

func TestLocalPluginProxyRedirectAndSetCookieRewrite(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	var upstreamURL string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := url.Parse(upstreamURL)
		switch r.URL.Path {
		case "/r-root":
			http.Redirect(w, r, "/login?next=/home", http.StatusFound)
		case "/r-same-origin":
			http.Redirect(w, r, upstreamURL+"/settings#sec", http.StatusFound)
		case "/r-localhost-alias":
			http.Redirect(w, r, "http://localhost:"+u.Port()+"/alias", http.StatusFound)
		case "/r-already":
			http.Redirect(w, r, "/plugins/redir/done", http.StatusFound)
		case "/r-external":
			http.Redirect(w, r, "https://oauth.example.com/auth", http.StatusFound)
		case "/r-proto-rel":
			w.Header().Set("Location", "//cdn.example.com/file")
			w.WriteHeader(http.StatusFound)
		case "/cookie":
			w.Header().Add("Set-Cookie", "sid=abc123; Path=/; Domain=127.0.0.1; HttpOnly")
			w.Header().Add("Set-Cookie", "sub=xyz; Path=/api; SameSite=Lax")
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	upstreamURL = upstream.URL

	writeTestPluginManifest(t, calicoDir, "redir", `{
		"id": "redir",
		"name": "Redir Plugin",
		"description": "Tests 3xx Location and Set-Cookie rewriting",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstreamURL+`"
	}`, 0o644)

	h := s.Routes()

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/plugins/redir/r-root", "/plugins/redir/login?next=/home"},
		{"/plugins/redir/r-same-origin", "/plugins/redir/settings#sec"},
		{"/plugins/redir/r-localhost-alias", "/plugins/redir/alias"},
		{"/plugins/redir/r-already", "/plugins/redir/done"},
		{"/plugins/redir/r-external", "https://oauth.example.com/auth"},
		{"/plugins/redir/r-proto-rel", "//cdn.example.com/file"},
	} {
		rec := doPluginReq(t, h, http.MethodGet, tc.path, nil)
		if rec.Code != http.StatusFound {
			t.Fatalf("GET %s = %d, want 302", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != tc.want {
			t.Fatalf("GET %s Location = %q, want %q", tc.path, got, tc.want)
		}
	}

	cRec := doPluginReq(t, h, http.MethodGet, "/plugins/redir/cookie", nil)
	if cRec.Code != http.StatusOK {
		t.Fatalf("GET /plugins/redir/cookie = %d, want 200", cRec.Code)
	}
	scVals := cRec.Header().Values("Set-Cookie")
	if len(scVals) != 2 {
		t.Fatalf("expected 2 Set-Cookie headers, got %v", scVals)
	}
	if !strings.Contains(scVals[0], "Path=/plugins/redir/") || strings.Contains(strings.ToLower(scVals[0]), "domain=") {
		t.Fatalf("unexpected rewritten Set-Cookie[0]: %q", scVals[0])
	}
	if !strings.Contains(scVals[1], "Path=/plugins/redir/api") {
		t.Fatalf("unexpected rewritten Set-Cookie[1]: %q", scVals[1])
	}
}

func TestLocalPluginProxyUpstreamDownCleanError(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	// Bind an ephemeral loopback port and close it immediately to guarantee ECONNREFUSED.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()

	writeTestPluginManifest(t, calicoDir, "down-svc", `{
		"id": "down-svc",
		"name": "Down Service",
		"description": "Stopped local plugin",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://`+deadAddr+`"
	}`, 0o644)

	h := s.Routes()

	// JSON client
	reqJSON := httptest.NewRequest(http.MethodGet, "/plugins/down-svc/api/ping", nil)
	reqJSON.Header.Set("Authorization", "Bearer test-token")
	reqJSON.Header.Set("Accept", "application/json")
	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, reqJSON)
	if recJSON.Code != http.StatusServiceUnavailable && recJSON.Code != http.StatusBadGateway {
		t.Fatalf("down upstream JSON status = %d, want 502/503", recJSON.Code)
	}
	for _, leak := range []string{deadAddr, "test-token", calicoDir, "dial tcp"} {
		if strings.Contains(recJSON.Body.String(), leak) {
			t.Fatalf("JSON error body leaked internal detail %q: %s", leak, recJSON.Body.String())
		}
	}

	// Browser HTML client
	reqHTML := httptest.NewRequest(http.MethodGet, "/plugins/down-svc/", nil)
	reqHTML.Header.Set("Authorization", "Bearer test-token")
	reqHTML.Header.Set("Accept", "text/html,application/xhtml+xml")
	recHTML := httptest.NewRecorder()
	h.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusServiceUnavailable && recHTML.Code != http.StatusBadGateway {
		t.Fatalf("down upstream HTML status = %d, want 502/503", recHTML.Code)
	}
	if !strings.Contains(recHTML.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html error page, got %q", recHTML.Header().Get("Content-Type"))
	}
	for _, leak := range []string{deadAddr, "test-token", calicoDir, "dial tcp"} {
		if strings.Contains(recHTML.Body.String(), leak) {
			t.Fatalf("HTML error page leaked internal detail %q: %s", leak, recHTML.Body.String())
		}
	}
}

func TestLocalPluginViewWebProxyURLAndFrontendContract(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	writeTestPluginManifest(t, calicoDir, "loop-v4", `{
		"id": "loop-v4",
		"name": "Loopback IPv4",
		"description": "127.0.0.1 plugin",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:9123/panel"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "loop-host", `{
		"id": "loop-host",
		"name": "Loopback Hostname",
		"description": "localhost plugin",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://localhost:4567"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "loop-v6", `{
		"id": "loop-v6",
		"name": "Loopback IPv6",
		"description": "IPv6 loopback plugin",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://[::1]:8765/"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "ext-only", `{
		"id": "ext-only",
		"name": "External Only",
		"description": "Public HTTPS dashboard",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://dashboard.example.com/app"
	}`, 0o644)
	writeTestPluginManifest(t, calicoDir, "no-url", `{
		"id": "no-url",
		"name": "No URL",
		"description": "No web_url",
		"kind": "service",
		"version": "1.0.0"
	}`, 0o644)

	h := s.Routes()
	rec := doPluginReq(t, h, http.MethodGet, "/api/super/plugins?refresh=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins = %d: %s", rec.Code, rec.Body.String())
	}

	var resp LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]LocalPluginView{}
	for _, p := range resp.Plugins {
		byID[p.ID] = p
	}

	wantProxy := map[string]string{
		"loop-v4":   "/plugins/loop-v4/",
		"loop-host": "/plugins/loop-host/",
		"loop-v6":   "/plugins/loop-v6/",
		"ext-only":  "",
		"no-url":    "",
	}
	for id, want := range wantProxy {
		p, ok := byID[id]
		if !ok {
			t.Fatalf("missing plugin %q", id)
		}
		if p.WebProxyURL != want {
			t.Fatalf("plugin %q WebProxyURL = %q, want %q (WebURL=%q)", id, p.WebProxyURL, want, p.WebURL)
		}
	}
	// Original web_url must remain preserved for CLI/diagnostics.
	if byID["loop-v4"].WebURL != "http://127.0.0.1:9123/panel" {
		t.Fatalf("loop-v4 WebURL changed: %q", byID["loop-v4"].WebURL)
	}
	// Non-loopback and no-url JSON must omit "web_proxy_url".
	for _, id := range []string{"ext-only", "no-url"} {
		b, _ := json.Marshal(byID[id])
		if strings.Contains(string(b), `"web_proxy_url"`) {
			t.Fatalf("plugin %q JSON must omit empty web_proxy_url, got %s", id, string(b))
		}
	}

	// Frontend sync contract for web/ bundles.
	root := filepath.Join("..", "..")
	for _, dir := range []string{"web"} {
		b, err := readWebAllAppJS(filepath.Join(root, dir))
		if err != nil {
			t.Fatalf("read %s app bundles: %v", dir, err)
		}
		src := string(b)
		rel := dir + "/app.js+app-panels.js"
		for _, want := range []string{
			`function parseSafePluginProxyUrl(rawUrl)`,
			`function pluginOpenWebHref(p)`,
			`parseSafePluginProxyUrl(p.web_proxy_url)`,
			`const webHref = pluginOpenWebHref(p);`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing %q", rel, want)
			}
		}
	}
}

func TestLocalPluginProxyEndToEndLoopbackDashboard(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	// Start a realistic local plugin dashboard with HTML, root-relative CSS/API,
	// SSE stream, 302 redirect, and strict loopback Host/Origin + CSRF POST handler.
	var pluginURL string
	pluginSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := url.Parse(pluginURL)
		switch r.URL.Path {
		case "/panel":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<!doctype html><html><head><meta name="csrf-token" content="tok-e2e"><link rel="stylesheet" href="/app.css"></head><body><h1>OK</h1></body></html>`)
		case "/app.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = io.WriteString(w, `body{color:#111}`)
		case "/api/action":
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			if r.Host != u.Host || r.Header.Get("Origin") != pluginURL || r.Header.Get("X-CSRF-Token") != "tok-e2e" {
				http.Error(w, "csrf/origin failed", http.StatusForbidden)
				return
			}
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				http.Error(w, "hub credential leaked", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"done":true,"prefix":"`+r.Header.Get("X-Forwarded-Prefix")+`"}`)
		case "/api/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: ping\ndata: ok\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer pluginSrv.Close()
	pluginURL = pluginSrv.URL

	// Use dynamic status_cmd override to supply the loopback web_url with subpath /panel.
	dir := writeTestPluginManifest(t, calicoDir, "e2e-dash", `{
		"id": "e2e-dash",
		"name": "E2E Dash",
		"description": "Dynamic status_cmd loopback web UI",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/status.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dir, "status.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"web_url\":\""+pluginURL+"/panel\"}\\n'\nexit 0\n")

	// Start real Calico Hub HTTP server.
	hubSrv := httptest.NewServer(s.Routes())
	defer hubSrv.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}

	// 1) Unauthenticated browser gets 401 on /plugins/e2e-dash/.
	unauthResp, err := client.Get(hubSrv.URL + "/plugins/e2e-dash/")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthed GET = %d, want 401", unauthResp.StatusCode)
	}

	// 2) Login via /api/login (mints Hub session cookie into jar).
	loginResp, err := client.Post(hubSrv.URL+"/api/login", "application/json", strings.NewReader(`{"token":"test-token"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/login = %d, want 200", loginResp.StatusCode)
	}

	// 3) List plugins and verify web_proxy_url is exposed from dynamic status_cmd web_url.
	listResp, err := client.Get(hubSrv.URL + "/api/super/plugins?refresh=1")
	if err != nil {
		t.Fatal(err)
	}
	var plgList LocalPluginsListResponse
	if err := json.NewDecoder(listResp.Body).Decode(&plgList); err != nil {
		t.Fatal(err)
	}
	_ = listResp.Body.Close()
	if len(plgList.Plugins) != 1 || plgList.Plugins[0].WebProxyURL != "/plugins/e2e-dash/" {
		t.Fatalf("unexpected plugin list: %+v", plgList.Plugins)
	}

	// 4) Open /plugins/e2e-dash (follows 302 -> /plugins/e2e-dash/ -> proxies /panel and rewrites HTML).
	pageResp, err := client.Get(hubSrv.URL + "/plugins/e2e-dash")
	if err != nil {
		t.Fatal(err)
	}
	pageBytes, _ := io.ReadAll(pageResp.Body)
	_ = pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /plugins/e2e-dash = %d: %s", pageResp.StatusCode, string(pageBytes))
	}
	pageHTML := string(pageBytes)
	if !strings.Contains(pageHTML, `href="/plugins/e2e-dash/app.css"`) || !strings.Contains(pageHTML, `content="tok-e2e"`) {
		t.Fatalf("unexpected E2E HTML: %s", pageHTML)
	}

	// 5) Fetch rewritten stylesheet asset.
	cssResp, err := client.Get(hubSrv.URL + "/plugins/e2e-dash/app.css")
	if err != nil {
		t.Fatal(err)
	}
	cssBytes, _ := io.ReadAll(cssResp.Body)
	_ = cssResp.Body.Close()
	if cssResp.StatusCode != http.StatusOK || string(cssBytes) != "body{color:#111}" {
		t.Fatalf("GET app.css = %d %q", cssResp.StatusCode, string(cssBytes))
	}

	// 6) Send same-origin POST action through Hub proxy.
	postReq, err := http.NewRequest(http.MethodPost, hubSrv.URL+"/plugins/e2e-dash/api/action", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	postReq.Header.Set("Origin", hubSrv.URL)
	postReq.Header.Set("Referer", hubSrv.URL+"/plugins/e2e-dash/")
	postReq.Header.Set("X-CSRF-Token", "tok-e2e")
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postBytes, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /plugins/e2e-dash/api/action = %d: %s", postResp.StatusCode, string(postBytes))
	}
	if !strings.Contains(string(postBytes), `"prefix":"/plugins/e2e-dash"`) {
		t.Fatalf("unexpected POST response: %s", string(postBytes))
	}

	// 7) Consume SSE event stream through Hub proxy.
	sseResp, err := client.Get(hubSrv.URL + "/plugins/e2e-dash/api/events")
	if err != nil {
		t.Fatal(err)
	}
	sseBytes, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(string(sseBytes), "data: ok") {
		t.Fatalf("SSE response = %d %q", sseResp.StatusCode, string(sseBytes))
	}
}

func mustGunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip read failed: %v", err)
	}
	return out
}

func TestLocalPluginProxyGzipAndCaching(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	var htmlVersion atomic.Int32
	htmlVersion.Store(1)

	jsPayload := "export const app = {\n" + strings.Repeat("  message: 'hello local plugin bundle payload',\n", 90) + "};\n"
	cssPayload := "body{margin:0;padding:0}\n" + strings.Repeat(".panel-card{display:flex;gap:12px;border-radius:8px}\n", 70)
	svgPayload := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">` + strings.Repeat(`<rect x="1" y="1" width="10" height="10" fill="#123456"/>`, 40) + `</svg>`
	jsonItems := make([]map[string]any, 60)
	for i := range jsonItems {
		jsonItems[i] = map[string]any{
			"id":     i + 1,
			"title":  "plugin item record for gzip verification",
			"status": "active",
		}
	}
	jsonPayload, err := json.Marshal(map[string]any{"items": jsonItems})
	if err != nil {
		t.Fatal(err)
	}
	smallJSON := `{"ok":true,"count":3}`
	pngPayload := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte("imgdata"), 400)...)
	modTime := time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC)

	var preGzippedJS bytes.Buffer
	{
		zw := gzip.NewWriter(&preGzippedJS)
		_, _ = zw.Write([]byte(jsPayload))
		_ = zw.Close()
	}
	preBrotliPayload := []byte("simulated-brotli-payload-" + strings.Repeat("br", 300))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			v := htmlVersion.Load()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"upstream-html-v`+strconv.Itoa(int(v))+`"`)
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Length", "123")
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = io.WriteString(w, `<!doctype html><html><head><link rel="stylesheet" href="/static/app.css"></head><body><h1>Version `+strconv.Itoa(int(v))+`</h1><a href="/items">Items</a></body></html>`)

		case "/no-store.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("ETag", `"upstream-nostore"`)
			_, _ = io.WriteString(w, `<!doctype html><html><head></head><body><a href="/secret">Secret</a></body></html>`)

		case "/upstream-304.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", `"u304"`)
			w.WriteHeader(http.StatusNotModified)

		case "/static/app.js":
			const etag = `"js-v1"`
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("ETag", etag)
			w.Header().Set("Vary", "Origin")
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			http.ServeContent(w, r, "app.js", modTime, strings.NewReader(jsPayload))

		case "/static/app.css":
			const etag = `"css-v1"`
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			http.ServeContent(w, r, "app.css", modTime, strings.NewReader(cssPayload))

		case "/static/icon.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("ETag", `"svg-v1"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(svgPayload)))
			_, _ = io.WriteString(w, svgPayload)

		case "/static/precompressed.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Cache-Control", "public, max-age=600")
			w.Header().Set("ETag", `"pregz-v1"`)
			w.Header().Set("Content-Length", strconv.Itoa(preGzippedJS.Len()))
			_, _ = w.Write(preGzippedJS.Bytes())

		case "/static/prebrotli.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Content-Encoding", "br")
			w.Header().Set("Content-Length", strconv.Itoa(len(preBrotliPayload)))
			_, _ = w.Write(preBrotliPayload)

		case "/static/notransform.css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=3600, no-transform")
			w.Header().Set("Content-Length", strconv.Itoa(len(cssPayload)))
			_, _ = io.WriteString(w, cssPayload)

		case "/static/logo.png":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Length", strconv.Itoa(len(pngPayload)))
			_, _ = w.Write(pngPayload)

		case "/api/items":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "private, max-age=10")
			w.Header().Set("Content-Length", strconv.Itoa(len(jsonPayload)))
			_, _ = w.Write(jsonPayload)

		case "/api/items-chunked":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK) // unknown Content-Length (chunked)
			_, _ = w.Write(jsonPayload)

		case "/api/small":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Content-Length", strconv.Itoa(len(smallJSON)))
			_, _ = io.WriteString(w, smallJSON)

		case "/api/small-chunked":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, smallJSON)

		case "/api/ndjson":
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			for i := 0; i < 30; i++ {
				_, _ = io.WriteString(w, `{"seq":`+strconv.Itoa(i)+`,"msg":"stream line payload"}`+"\n")
			}

		case "/api/unbuffered":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, strings.Repeat("log line entry\n", 60))

		case "/api/empty":
			w.WriteHeader(http.StatusNoContent)

		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	writeTestPluginManifest(t, calicoDir, "perf", `{
		"id": "perf",
		"name": "Perf Plugin",
		"description": "Tests gzip compression and cache headers",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstream.URL+`"
	}`, 0o644)

	h := s.Routes()

	doReq := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer test-token")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("html rewrite gzip weak etag and 304", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/plugins/perf/", map[string]string{
			"Accept-Encoding": "gzip, deflate, br",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("Vary = %q, want Accept-Encoding", got)
		}
		if got := rec.Header().Get("Content-Length"); got != "" {
			t.Fatalf("stale Content-Length should be deleted, got %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("Cache-Control = %q, want no-cache", got)
		}
		etagV1 := rec.Header().Get("ETag")
		if !strings.HasPrefix(etagV1, `W/"`) || etagV1 == `"upstream-html-v1"` {
			t.Fatalf("ETag = %q, want weak ETag computed from rewritten HTML", etagV1)
		}
		decoded := string(mustGunzip(t, rec.Body.Bytes()))
		if !strings.Contains(decoded, `href="/plugins/perf/static/app.css"`) || !strings.Contains(decoded, `href="/plugins/perf/items"`) {
			t.Fatalf("rewritten HTML missing prefixed links: %s", decoded)
		}

		// Matching If-None-Match returns 304 without body or Content-Encoding.
		rec304 := doReq(http.MethodGet, "/plugins/perf/", map[string]string{
			"Accept-Encoding": "gzip",
			"If-None-Match":   etagV1,
		})
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("conditional GET / = %d, want 304", rec304.Code)
		}
		if rec304.Body.Len() != 0 {
			t.Fatalf("304 body len = %d, want 0", rec304.Body.Len())
		}
		if got := rec304.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("304 unexpected Content-Encoding = %q", got)
		}
		if got := rec304.Header().Get("ETag"); got != etagV1 {
			t.Fatalf("304 ETag = %q, want %q", got, etagV1)
		}
		if got := rec304.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("304 Cache-Control = %q, want no-cache", got)
		}
		if got := rec304.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("304 Vary = %q, want Accept-Encoding", got)
		}

		// Stale weak ETag returns 200 with updated content after upstream changes.
		htmlVersion.Store(2)
		recV2 := doReq(http.MethodGet, "/plugins/perf/", map[string]string{
			"Accept-Encoding": "gzip",
			"If-None-Match":   etagV1,
		})
		if recV2.Code != http.StatusOK {
			t.Fatalf("GET / after update = %d, want 200", recV2.Code)
		}
		etagV2 := recV2.Header().Get("ETag")
		if etagV2 == etagV1 || !strings.HasPrefix(etagV2, `W/"`) {
			t.Fatalf("updated HTML ETag = %q, want new weak ETag != %q", etagV2, etagV1)
		}
		if decodedV2 := string(mustGunzip(t, recV2.Body.Bytes())); !strings.Contains(decodedV2, "Version 2") {
			t.Fatalf("expected updated HTML v2, got %s", decodedV2)
		}

		// no-store HTML does not emit ETag, preserves Cache-Control: no-store, still gzips.
		recNS := doReq(http.MethodGet, "/plugins/perf/no-store.html", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recNS.Code != http.StatusOK || recNS.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("no-store HTML = %d ce=%q, want 200 gzip", recNS.Code, recNS.Header().Get("Content-Encoding"))
		}
		if got := recNS.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("no-store Cache-Control = %q", got)
		}
		if got := recNS.Header().Get("ETag"); got != "" {
			t.Fatalf("no-store HTML should not emit ETag, got %q", got)
		}

		// HEAD on HTML strips stale upstream ETag and Content-Length without compressing.
		recHead := doReq(http.MethodHead, "/plugins/perf/", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recHead.Code != http.StatusOK {
			t.Fatalf("HEAD / = %d, want 200", recHead.Code)
		}
		if recHead.Header().Get("Content-Encoding") != "" {
			t.Fatalf("HEAD / unexpected Content-Encoding = %q", recHead.Header().Get("Content-Encoding"))
		}
		if recHead.Header().Get("ETag") != "" || recHead.Header().Get("Content-Length") != "" {
			t.Fatalf("HEAD / should clear stale ETag/CL, got etag=%q cl=%q", recHead.Header().Get("ETag"), recHead.Header().Get("Content-Length"))
		}
		if !strings.Contains(recHead.Header().Get("Vary"), "Accept-Encoding") {
			t.Fatalf("HEAD / missing Vary: Accept-Encoding, got %q", recHead.Header().Get("Vary"))
		}

		// Upstream 304 must never be rewritten or compressed, preserving ETag and Cache-Control.
		recU304 := doReq(http.MethodGet, "/plugins/perf/upstream-304.html", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recU304.Code != http.StatusNotModified {
			t.Fatalf("GET /upstream-304.html = %d, want 304", recU304.Code)
		}
		if recU304.Body.Len() != 0 || recU304.Header().Get("Content-Encoding") != "" {
			t.Fatalf("upstream 304 HTML corrupted: bodyLen=%d ce=%q", recU304.Body.Len(), recU304.Header().Get("Content-Encoding"))
		}
		if recU304.Header().Get("ETag") != `"u304"` || recU304.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("upstream 304 HTML headers lost: etag=%q cc=%q", recU304.Header().Get("ETag"), recU304.Header().Get("Cache-Control"))
		}
	})

	t.Run("static js css svg gzip and 304 cache passthrough", func(t *testing.T) {
		// JS: gzipped + Vary merged with upstream Origin + ETag/Cache-Control/Last-Modified preserved.
		recJS := doReq(http.MethodGet, "/plugins/perf/static/app.js", map[string]string{
			"Accept-Encoding": "br, gzip;q=0.9",
		})
		if recJS.Code != http.StatusOK {
			t.Fatalf("GET app.js = %d, want 200", recJS.Code)
		}
		if recJS.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("app.js Content-Encoding = %q, want gzip", recJS.Header().Get("Content-Encoding"))
		}
		if recJS.Header().Get("Content-Length") != "" {
			t.Fatalf("app.js stale Content-Length = %q, want empty", recJS.Header().Get("Content-Length"))
		}
		if got := recJS.Header().Get("Vary"); !strings.Contains(got, "Origin") || !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("app.js Vary = %q, want Origin + Accept-Encoding", got)
		}
		if got := recJS.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("app.js Cache-Control = %q", got)
		}
		if got := recJS.Header().Get("ETag"); got != `"js-v1"` {
			t.Fatalf("app.js ETag = %q, want %q", got, `"js-v1"`)
		}
		if recJS.Header().Get("Last-Modified") == "" {
			t.Fatalf("app.js missing Last-Modified")
		}
		if got := string(mustGunzip(t, recJS.Body.Bytes())); got != jsPayload {
			t.Fatalf("app.js gunzipped mismatch (len=%d vs %d)", len(got), len(jsPayload))
		}
		if recJS.Body.Len() >= len(jsPayload) {
			t.Fatalf("app.js gzip (%d) not smaller than raw (%d)", recJS.Body.Len(), len(jsPayload))
		}

		// JS 304 via If-None-Match passthrough.
		recJS304 := doReq(http.MethodGet, "/plugins/perf/static/app.js", map[string]string{
			"Accept-Encoding": "gzip",
			"If-None-Match":   `"js-v1"`,
		})
		if recJS304.Code != http.StatusNotModified {
			t.Fatalf("304 GET app.js = %d, want 304", recJS304.Code)
		}
		if recJS304.Header().Get("Content-Encoding") != "" || recJS304.Body.Len() != 0 {
			t.Fatalf("304 app.js unexpected ce=%q bodyLen=%d", recJS304.Header().Get("Content-Encoding"), recJS304.Body.Len())
		}
		if recJS304.Header().Get("ETag") != `"js-v1"` || recJS304.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatalf("304 app.js headers lost: etag=%q cc=%q", recJS304.Header().Get("ETag"), recJS304.Header().Get("Cache-Control"))
		}

		// CSS: gzipped + ETag/Cache-Control preserved + 304 via If-Modified-Since.
		recCSS := doReq(http.MethodGet, "/plugins/perf/static/app.css", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recCSS.Code != http.StatusOK || recCSS.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("GET app.css = %d ce=%q, want 200 gzip", recCSS.Code, recCSS.Header().Get("Content-Encoding"))
		}
		if recCSS.Header().Get("ETag") != `"css-v1"` || recCSS.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Fatalf("app.css headers lost: etag=%q cc=%q", recCSS.Header().Get("ETag"), recCSS.Header().Get("Cache-Control"))
		}
		if got := string(mustGunzip(t, recCSS.Body.Bytes())); got != cssPayload {
			t.Fatalf("app.css gunzipped mismatch")
		}
		recCSS304 := doReq(http.MethodGet, "/plugins/perf/static/app.css", map[string]string{
			"Accept-Encoding":   "gzip",
			"If-Modified-Since": modTime.Format(http.TimeFormat),
		})
		if recCSS304.Code != http.StatusNotModified || recCSS304.Header().Get("Content-Encoding") != "" || recCSS304.Body.Len() != 0 {
			t.Fatalf("304 app.css failed: code=%d ce=%q len=%d", recCSS304.Code, recCSS304.Header().Get("Content-Encoding"), recCSS304.Body.Len())
		}

		// SVG: gzipped + ETag/Cache-Control preserved.
		recSVG := doReq(http.MethodGet, "/plugins/perf/static/icon.svg", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recSVG.Code != http.StatusOK || recSVG.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("GET icon.svg = %d ce=%q, want 200 gzip", recSVG.Code, recSVG.Header().Get("Content-Encoding"))
		}
		if recSVG.Header().Get("ETag") != `"svg-v1"` || recSVG.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("icon.svg headers lost: etag=%q cc=%q", recSVG.Header().Get("ETag"), recSVG.Header().Get("Cache-Control"))
		}
		if got := string(mustGunzip(t, recSVG.Body.Bytes())); got != svgPayload {
			t.Fatalf("icon.svg gunzipped mismatch")
		}
	})

	t.Run("json gzip known and chunked", func(t *testing.T) {
		for _, path := range []string{"/plugins/perf/api/items", "/plugins/perf/api/items-chunked"} {
			rec := doReq(http.MethodGet, path, map[string]string{
				"Accept-Encoding": "gzip",
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", path, rec.Code)
			}
			if rec.Header().Get("Content-Encoding") != "gzip" {
				t.Fatalf("GET %s Content-Encoding = %q, want gzip", path, rec.Header().Get("Content-Encoding"))
			}
			if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
				t.Fatalf("GET %s missing Vary: Accept-Encoding", path)
			}
			if rec.Header().Get("Content-Length") != "" {
				t.Fatalf("GET %s stale Content-Length = %q", path, rec.Header().Get("Content-Length"))
			}
			if got := mustGunzip(t, rec.Body.Bytes()); !bytes.Equal(got, jsonPayload) {
				t.Fatalf("GET %s gunzipped JSON mismatch", path)
			}
			if rec.Body.Len() >= len(jsonPayload) {
				t.Fatalf("GET %s gzip (%d) not smaller than raw (%d)", path, rec.Body.Len(), len(jsonPayload))
			}
		}
	})

	t.Run("client without gzip receives plaintext", func(t *testing.T) {
		for _, ae := range []string{"", "identity", "br, deflate", "gzip;q=0, identity"} {
			hdrs := map[string]string{}
			if ae != "" {
				hdrs["Accept-Encoding"] = ae
			}
			rec := doReq(http.MethodGet, "/plugins/perf/static/app.js", hdrs)
			if rec.Code != http.StatusOK {
				t.Fatalf("AE=%q status=%d, want 200", ae, rec.Code)
			}
			if rec.Header().Get("Content-Encoding") != "" {
				t.Fatalf("AE=%q unexpected Content-Encoding=%q", ae, rec.Header().Get("Content-Encoding"))
			}
			if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
				t.Fatalf("AE=%q missing Vary: Accept-Encoding", ae)
			}
			if rec.Header().Get("Content-Length") != strconv.Itoa(len(jsPayload)) {
				t.Fatalf("AE=%q Content-Length=%q, want %d", ae, rec.Header().Get("Content-Length"), len(jsPayload))
			}
			if rec.Body.String() != jsPayload {
				t.Fatalf("AE=%q body mismatch", ae)
			}
		}
	})

	t.Run("already compressed upstream not double compressed", func(t *testing.T) {
		recGz := doReq(http.MethodGet, "/plugins/perf/static/precompressed.js", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("precompressed.js = %d ce=%q", recGz.Code, recGz.Header().Get("Content-Encoding"))
		}
		if recGz.Header().Get("Content-Length") != strconv.Itoa(preGzippedJS.Len()) {
			t.Fatalf("precompressed.js Content-Length = %q, want %d", recGz.Header().Get("Content-Length"), preGzippedJS.Len())
		}
		if recGz.Header().Get("ETag") != `"pregz-v1"` || recGz.Header().Get("Cache-Control") != "public, max-age=600" {
			t.Fatalf("precompressed.js headers lost: etag=%q cc=%q", recGz.Header().Get("ETag"), recGz.Header().Get("Cache-Control"))
		}
		// Single gunzip must recover exact JS payload (would fail if double-gzipped).
		if got := string(mustGunzip(t, recGz.Body.Bytes())); got != jsPayload {
			t.Fatalf("precompressed.js was altered or double-compressed")
		}

		recBr := doReq(http.MethodGet, "/plugins/perf/static/prebrotli.js", map[string]string{
			"Accept-Encoding": "gzip",
		})
		if recBr.Code != http.StatusOK || recBr.Header().Get("Content-Encoding") != "br" {
			t.Fatalf("prebrotli.js = %d ce=%q, want 200 br", recBr.Code, recBr.Header().Get("Content-Encoding"))
		}
		if !bytes.Equal(recBr.Body.Bytes(), preBrotliPayload) {
			t.Fatalf("prebrotli.js body was modified")
		}
	})

	t.Run("small binary no-transform range 204 and stream responses stay uncompressed", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			path     string
			headers  map[string]string
			wantCode int
			wantBody []byte
			wantCL   string
		}{
			{
				name:     "small known-length json",
				path:     "/plugins/perf/api/small",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
				wantBody: []byte(smallJSON),
				wantCL:   strconv.Itoa(len(smallJSON)),
			},
			{
				name:     "small chunked json",
				path:     "/plugins/perf/api/small-chunked",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
				wantBody: []byte(smallJSON),
			},
			{
				name:     "binary png",
				path:     "/plugins/perf/static/logo.png",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
				wantBody: pngPayload,
				wantCL:   strconv.Itoa(len(pngPayload)),
			},
			{
				name:     "cache-control no-transform",
				path:     "/plugins/perf/static/notransform.css",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
				wantBody: []byte(cssPayload),
				wantCL:   strconv.Itoa(len(cssPayload)),
			},
			{
				name:     "range partial content",
				path:     "/plugins/perf/static/app.js",
				headers:  map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-31"},
				wantCode: http.StatusPartialContent,
				wantBody: []byte(jsPayload[:32]),
				wantCL:   "32",
			},
			{
				name:     "204 no content",
				path:     "/plugins/perf/api/empty",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusNoContent,
				wantBody: nil,
			},
			{
				name:     "ndjson stream",
				path:     "/plugins/perf/api/ndjson",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
			},
			{
				name:     "x-accel-buffering no stream",
				path:     "/plugins/perf/api/unbuffered",
				headers:  map[string]string{"Accept-Encoding": "gzip"},
				wantCode: http.StatusOK,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := doReq(http.MethodGet, tc.path, tc.headers)
				if rec.Code != tc.wantCode {
					t.Fatalf("status = %d, want %d", rec.Code, tc.wantCode)
				}
				if rec.Header().Get("Content-Encoding") != "" {
					t.Fatalf("unexpected Content-Encoding = %q", rec.Header().Get("Content-Encoding"))
				}
				if tc.wantCL != "" && rec.Header().Get("Content-Length") != tc.wantCL {
					t.Fatalf("Content-Length = %q, want %q", rec.Header().Get("Content-Length"), tc.wantCL)
				}
				if tc.wantBody != nil && !bytes.Equal(rec.Body.Bytes(), tc.wantBody) {
					t.Fatalf("body mismatch: got %d bytes, want %d bytes", rec.Body.Len(), len(tc.wantBody))
				}
			})
		}
	})
}

func TestLocalPluginProxySSEAndChunkedStreamUncompressedLiveFlush(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)

	sseGate := make(chan struct{})
	logGate := make(chan struct{})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			// Event larger than pluginProxyMinGzipBytes to confirm SSE is excluded by MIME type.
			_, _ = io.WriteString(w, "event: init\ndata: "+strings.Repeat("x", 400)+"\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-sseGate:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, "event: done\ndata: ok\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}

		case "/logs":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "line-1\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-logGate:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, strings.Repeat("line-2-payload ", 40)+"\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	writeTestPluginManifest(t, calicoDir, "stream", `{
		"id": "stream",
		"name": "Stream Plugin",
		"description": "Tests live SSE and chunked stream passthrough",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+upstream.URL+`"
	}`, 0o644)

	hubSrv := httptest.NewServer(s.Routes())
	defer hubSrv.Close()

	// Disable automatic client decompression so we observe exact wire Content-Encoding.
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
		Timeout:   5 * time.Second,
	}

	// 1) SSE must stream live without gzip buffering even for >minGzipBytes events.
	sseReq, err := http.NewRequest(http.MethodGet, hubSrv.URL+"/plugins/stream/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer test-token")
	sseReq.Header.Set("Accept-Encoding", "gzip, deflate, br")
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}
	if ce := sseResp.Header.Get("Content-Encoding"); ce != "" {
		t.Fatalf("SSE must not be compressed, got Content-Encoding=%q", ce)
	}
	sseReader := bufio.NewReader(sseResp.Body)
	firstLine, err := sseReader.ReadString('\n')
	if err != nil || strings.TrimSpace(firstLine) != "event: init" {
		t.Fatalf("failed to receive first SSE event live: line=%q err=%v", firstLine, err)
	}
	close(sseGate)
	restSSE, err := io.ReadAll(sseReader)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restSSE), "event: done") {
		t.Fatalf("missing second SSE event: %q", string(restSSE))
	}

	// 2) Chunked text/plain stream flushing small first line must flush live uncompressed.
	logReq, err := http.NewRequest(http.MethodGet, hubSrv.URL+"/plugins/stream/logs", nil)
	if err != nil {
		t.Fatal(err)
	}
	logReq.Header.Set("Authorization", "Bearer test-token")
	logReq.Header.Set("Accept-Encoding", "gzip")
	logResp, err := client.Do(logReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logResp.Body.Close() }()
	if logResp.StatusCode != http.StatusOK {
		t.Fatalf("logs status = %d, want 200", logResp.StatusCode)
	}
	if ce := logResp.Header.Get("Content-Encoding"); ce != "" {
		t.Fatalf("live chunked stream must not be compressed, got Content-Encoding=%q", ce)
	}
	logReader := bufio.NewReader(logResp.Body)
	firstLog, err := logReader.ReadString('\n')
	if err != nil || firstLog != "line-1\n" {
		t.Fatalf("failed to receive first streamed log line live: line=%q err=%v", firstLog, err)
	}
	close(logGate)
	restLog, err := io.ReadAll(logReader)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restLog), "line-2-payload") {
		t.Fatalf("missing second streamed log line: %q", string(restLog))
	}
}

func TestLocalPluginProxyGzipAndETagHelpers(t *testing.T) {
	t.Parallel()

	// pluginClientAcceptsGzip
	for _, tc := range []struct {
		headers []string
		want    bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"identity"}, false},
		{[]string{"br, deflate"}, false},
		{[]string{"gzip"}, true},
		{[]string{"GZIP, deflate"}, true},
		{[]string{"br, gzip;q=0.5"}, true},
		{[]string{"gzip;q=0"}, false},
		{[]string{"gzip;q=0.0, br"}, false},
		{[]string{"gzip;q=bad"}, false},
		{[]string{"deflate", "gzip"}, true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, v := range tc.headers {
			req.Header.Add("Accept-Encoding", v)
		}
		if got := pluginClientAcceptsGzip(req); got != tc.want {
			t.Errorf("pluginClientAcceptsGzip(%v) = %v, want %v", tc.headers, got, tc.want)
		}
	}

	// isPluginProxyCompressibleContentType
	for _, tc := range []struct {
		ct   string
		want bool
	}{
		{"text/html; charset=utf-8", true},
		{"text/css", true},
		{"text/javascript; charset=utf-8", true},
		{"text/plain", true},
		{"application/javascript", true},
		{"application/x-javascript", true},
		{"application/json; charset=utf-8", true},
		{"application/problem+json", true},
		{"application/xml", true},
		{"application/xhtml+xml", true},
		{"image/svg+xml", true},
		{"application/wasm", true},
		{"text/event-stream", false},
		{"text/event-stream; charset=utf-8", false},
		{"application/x-ndjson", false},
		{"application/jsonl", false},
		{"application/stream+json", false},
		{"image/png", false},
		{"font/woff2", false},
		{"application/octet-stream", false},
		{"application/pdf", false},
		{"", false},
	} {
		if got := isPluginProxyCompressibleContentType(tc.ct); got != tc.want {
			t.Errorf("isPluginProxyCompressibleContentType(%q) = %v, want %v", tc.ct, got, tc.want)
		}
	}

	// matchesIfNoneMatch
	for _, tc := range []struct {
		inm  string
		etag string
		want bool
	}{
		{`W/"abc"`, `W/"abc"`, true},
		{`"abc"`, `W/"abc"`, true},
		{`W/"old", W/"abc"`, `W/"abc"`, true},
		{`*`, `W/"abc"`, true},
		{`W/"other"`, `W/"abc"`, false},
		{`w/"abc"`, `W/"abc"`, false},
		{"", `W/"abc"`, false},
	} {
		if got := matchesIfNoneMatch(tc.inm, tc.etag); got != tc.want {
			t.Errorf("matchesIfNoneMatch(%q, %q) = %v, want %v", tc.inm, tc.etag, got, tc.want)
		}
	}

	// ensureVaryAcceptEncoding
	h1 := http.Header{}
	ensureVaryAcceptEncoding(h1)
	if got := h1.Get("Vary"); got != "Accept-Encoding" {
		t.Errorf("empty Vary -> %q", got)
	}
	ensureVaryAcceptEncoding(h1)
	if got := h1.Get("Vary"); got != "Accept-Encoding" {
		t.Errorf("duplicate Vary -> %q", got)
	}
	h2 := http.Header{"Vary": {"Origin"}}
	ensureVaryAcceptEncoding(h2)
	if got := h2.Get("Vary"); got != "Origin, Accept-Encoding" {
		t.Errorf("merged Vary -> %q", got)
	}
	h3 := http.Header{"Vary": {"*"}}
	ensureVaryAcceptEncoding(h3)
	if got := h3.Get("Vary"); got != "*" {
		t.Errorf("wildcard Vary -> %q", got)
	}

	// shouldVaryPluginProxyAcceptEncoding on 304 carrying compressible vs non-compressible Content-Type
	if !shouldVaryPluginProxyAcceptEncoding(http.StatusNotModified, http.Header{"Content-Type": {"text/html; charset=utf-8"}}, 0) {
		t.Errorf("expected 304 text/html to advertise Vary: Accept-Encoding")
	}
	if shouldVaryPluginProxyAcceptEncoding(http.StatusNotModified, http.Header{"Content-Type": {"image/png"}}, 0) {
		t.Errorf("expected 304 image/png not to advertise Vary: Accept-Encoding")
	}
}
