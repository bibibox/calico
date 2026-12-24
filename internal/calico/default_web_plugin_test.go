package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bibibox/calico/web"
)

func newDefaultWebTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, home, calicoDir := newTestPluginServer(t)
	s.web = web.FS
	s.auths = newAuth(s.sup.db, s.token)
	return s, home, calicoDir
}

func loginTestSessionCookie(t *testing.T, h http.Handler, token string) *http.Cookie {
	t.Helper()
	rec := doJSONReq(t, h, http.MethodPost, "/api/login", map[string]any{"token": token}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/login = %d: %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, cookieName) && c.Value != "" {
			return c
		}
	}
	t.Fatalf("login did not set session cookie")
	return nil
}

func saveDefaultWebPluginSetting(t *testing.T, h http.Handler, pluginID string) *httptest.ResponseRecorder {
	t.Helper()
	getRec := doPluginReq(t, h, http.MethodGet, "/api/super/settings", nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/settings = %d: %s", getRec.Code, getRec.Body.String())
	}
	var got struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	got.Settings.DefaultWebPlugin = pluginID
	return doPluginReq(t, h, http.MethodPost, "/api/super/settings", map[string]any{"settings": got.Settings})
}

func TestDefaultWebPluginDisabledByDefault(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newDefaultWebTestServer(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body>dash</body></html>")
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
	cookie := loginTestSessionCookie(t, h, "test-token")

	// Default setting must be empty and never redirect `/`.
	if got := s.sup.defaultWebPlugin(); got != "" {
		t.Fatalf("default_web_plugin = %q, want empty", got)
	}
	for _, target := range []string{"/", "/?t=test-token"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s with default_web_plugin off = %d, want 200", target, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("GET %s expected native HTML", target)
		}
	}

	// POST /api/login must omit redirect when default_web_plugin is off.
	loginRec := doJSONReq(t, h, http.MethodPost, "/api/login", map[string]any{"token": "test-token"}, "")
	if strings.Contains(loginRec.Body.String(), `"redirect"`) {
		t.Fatalf("POST /api/login unexpectedly returned redirect when default off: %s", loginRec.Body.String())
	}
}

func TestDefaultWebPluginRedirectAndQueryPreservation(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newDefaultWebTestServer(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body>dash</body></html>")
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
	saveRec := saveDefaultWebPluginSetting(t, h, "dash")
	if saveRec.Code != http.StatusOK {
		t.Fatalf("save default_web_plugin = %d: %s", saveRec.Code, saveRec.Body.String())
	}

	// Verify persistence across flush + DB reload.
	s.sup.flush()
	reloaded, hasSettings, err := loadStateWithMeta(s.sup.db, s.home)
	if err != nil || !hasSettings {
		t.Fatalf("reload settings: hasSettings=%v err=%v", hasSettings, err)
	}
	if reloaded.Settings.DefaultWebPlugin != "dash" {
		t.Fatalf("persisted DefaultWebPlugin = %q, want %q", reloaded.Settings.DefaultWebPlugin, "dash")
	}

	// Login response now advertises safe redirect target.
	loginRec := doJSONReq(t, h, http.MethodPost, "/api/login", map[string]any{"token": "test-token"}, "")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("POST /api/login = %d: %s", loginRec.Code, loginRec.Body.String())
	}
	var loginPayload map[string]any
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginPayload); err != nil {
		t.Fatal(err)
	}
	if loginPayload["redirect"] != "/plugins/dash/" {
		t.Fatalf("login redirect = %v, want /plugins/dash/", loginPayload["redirect"])
	}
	cookie := findCookie(loginRec, s.cookieName())
	if cookie == nil {
		t.Fatalf("missing session cookie")
	}

	// 1) Authenticated cookie GET / and HEAD / redirect with 302 + no-store + safe query preserved.
	for _, tc := range []struct {
		method string
		target string
		want   string
	}{
		{http.MethodGet, "/", "/plugins/dash/"},
		{http.MethodGet, "/?tab=inbox&foo=bar", "/plugins/dash/?tab=inbox&foo=bar"},
		{http.MethodGet, "/?native=0&foo=bar", "/plugins/dash/?native=0&foo=bar"},
		{http.MethodHead, "/", "/plugins/dash/"},
	} {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.Header.Set("If-None-Match", `"stale-etag"`)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("%s %s status = %d, want 302", tc.method, tc.target, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != tc.want {
			t.Fatalf("%s %s Location = %q, want %q", tc.method, tc.target, got, tc.want)
		}
		if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s %s missing Cache-Control: no-store, got %q", tc.method, tc.target, rec.Header().Get("Cache-Control"))
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Cookie") {
			t.Fatalf("%s %s missing Vary: Cookie, got %q", tc.method, tc.target, rec.Header().Get("Vary"))
		}
	}

	// 2) ?t=<valid_token> authenticates, mints Hub session cookie, strips t, and redirects.
	reqTok := httptest.NewRequest(http.MethodGet, "/?t=test-token&view=compact", nil)
	reqTok.Header.Set("Accept", "text/html")
	recTok := httptest.NewRecorder()
	h.ServeHTTP(recTok, reqTok)
	if recTok.Code != http.StatusFound {
		t.Fatalf("GET /?t=valid status = %d, want 302", recTok.Code)
	}
	if got := recTok.Header().Get("Location"); got != "/plugins/dash/?view=compact" {
		t.Fatalf("GET /?t=valid Location = %q, want /plugins/dash/?view=compact", got)
	}
	if findCookie(recTok, s.cookieName()) == nil {
		t.Fatalf("GET /?t=valid did not mint Hub session cookie")
	}

	// 3) Invalid ?t= must NOT redirect even when an old session cookie is present.
	reqBadTok := httptest.NewRequest(http.MethodGet, "/?t=wrong-token", nil)
	reqBadTok.Header.Set("Accept", "text/html")
	reqBadTok.AddCookie(cookie)
	recBadTok := httptest.NewRecorder()
	h.ServeHTTP(recBadTok, reqBadTok)
	if recBadTok.Code != http.StatusOK {
		t.Fatalf("GET /?t=wrong status = %d, want 200 native fallback", recBadTok.Code)
	}

	// 4) Browser pair redeems code and returns redirect, while want_token=true omits redirect;
	// paired browser cookie redirects, machine device cookie never redirects.
	pairNew := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "browser"}, "Bearer test-token")
	var pairCode struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(pairNew.Body.Bytes(), &pairCode)
	pairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": pairCode.Code, "kind": "browser", "name": "Phone",
	}, "")
	if pairRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair = %d: %s", pairRec.Code, pairRec.Body.String())
	}
	var pairPayload map[string]any
	_ = json.Unmarshal(pairRec.Body.Bytes(), &pairPayload)
	if pairPayload["redirect"] != "/plugins/dash/" {
		t.Fatalf("browser pair redirect = %v, want /plugins/dash/", pairPayload["redirect"])
	}
	browserCookie := findCookie(pairRec, s.cookieName())
	reqBrowser := httptest.NewRequest(http.MethodGet, "/", nil)
	reqBrowser.AddCookie(browserCookie)
	recBrowser := httptest.NewRecorder()
	h.ServeHTTP(recBrowser, reqBrowser)
	if recBrowser.Code != http.StatusFound || recBrowser.Header().Get("Location") != "/plugins/dash/" {
		t.Fatalf("paired browser GET / = %d loc=%q, want 302 /plugins/dash/", recBrowser.Code, recBrowser.Header().Get("Location"))
	}

	// want_token=true (cross-hub) must omit redirect.
	pairNew2 := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "browser"}, "Bearer test-token")
	_ = json.Unmarshal(pairNew2.Body.Bytes(), &pairCode)
	pairWantTok := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": pairCode.Code, "kind": "browser", "name": "OtherHub", "want_token": true,
	}, "")
	if strings.Contains(pairWantTok.Body.String(), `"redirect"`) {
		t.Fatalf("want_token=true pair should omit redirect: %s", pairWantTok.Body.String())
	}

	// Machine token in cookie must NOT redirect.
	pairNewM := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "machine"}, "Bearer test-token")
	_ = json.Unmarshal(pairNewM.Body.Bytes(), &pairCode)
	pairMachine := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": pairCode.Code, "kind": "machine", "name": "WorkerMac",
	}, "")
	var machinePayload struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(pairMachine.Body.Bytes(), &machinePayload)
	reqMach := httptest.NewRequest(http.MethodGet, "/", nil)
	reqMach.AddCookie(&http.Cookie{Name: s.cookieName(), Value: machinePayload.Token})
	recMach := httptest.NewRecorder()
	h.ServeHTTP(recMach, reqMach)
	if recMach.Code != http.StatusOK {
		t.Fatalf("machine cookie GET / = %d, want 200 native", recMach.Code)
	}

	// 5) Static assets, /manifest.webmanifest, /custom.css, and APIs never redirect to /plugins/.
	for _, p := range []string{"/manifest.webmanifest", "/app.js", "/app.css", "/i18n.js", "/custom.css", "/api/session"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (must never redirect)", p, rec.Code)
		}
	}
	reqIdx := httptest.NewRequest(http.MethodGet, "/index.html", nil)
	reqIdx.AddCookie(cookie)
	recIdx := httptest.NewRecorder()
	h.ServeHTTP(recIdx, reqIdx)
	if strings.HasPrefix(recIdx.Header().Get("Location"), "/plugins/") {
		t.Fatalf("GET /index.html unexpectedly redirected to plugin: %q", recIdx.Header().Get("Location"))
	}
}

func TestDefaultWebPluginNativeEscapeAndAntiLoop(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newDefaultWebTestServer(t)

	// Start a real Hub HTTP server so a transparent reverse-proxy web plugin
	// can fetch Hub `/` back-origin without triggering a 302 redirect loop.
	hubSrv := httptest.NewServer(s.Routes())
	defer hubSrv.Close()

	var proxyBackOriginHits atomic.Int32
	// Simulate a transparent reverse-proxy plugin:
	// - strips X-Forwarded-Prefix when requesting Hub `/`
	// - requests Hub `/` with NO added escape header/query
	// - injects a marker into Hub's 200 HTML response
	transparentProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyBackOriginHits.Add(1)
		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, hubSrv.URL+r.URL.RequestURI(), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for k, vals := range r.Header {
			kl := strings.ToLower(k)
			if kl == "host" || kl == "x-forwarded-prefix" || kl == "x-forwarded-for" || kl == "x-forwarded-host" || kl == "x-forwarded-proto" || kl == "accept-encoding" {
				continue
			}
			for _, v := range vals {
				upReq.Header.Add(k, v)
			}
		}
		upReq.Header.Set("Accept-Encoding", "identity")
		client := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		upResp, err := client.Do(upReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer upResp.Body.Close()
		body, _ := io.ReadAll(upResp.Body)
		if upResp.StatusCode >= 300 && upResp.StatusCode < 400 {
			// If Hub wrongly redirected back-origin request, propagate 302 so test catches the loop!
			w.Header().Set("Location", upResp.Header.Get("Location"))
			w.WriteHeader(upResp.StatusCode)
			return
		}
		ct := upResp.Header.Get("Content-Type")
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		if strings.Contains(strings.ToLower(ct), "text/html") {
			body = bytes.Replace(body, []byte("</head>"), []byte("<!-- transparent-proxy-injected --></head>"), 1)
		}
		w.WriteHeader(upResp.StatusCode)
		_, _ = w.Write(body)
	}))
	defer transparentProxy.Close()

	writeTestPluginManifest(t, calicoDir, "proxy-ui", `{
		"id": "proxy-ui",
		"name": "Transparent Proxy UI",
		"description": "Proxies Hub / and injects UI",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+transparentProxy.URL+`"
	}`, 0o644)

	h := s.Routes()
	if rec := saveDefaultWebPluginSetting(t, h, "proxy-ui"); rec.Code != http.StatusOK {
		t.Fatalf("save default_web_plugin = %d: %s", rec.Code, rec.Body.String())
	}

	// End-to-end redirect-following browser client with CookieJar:
	// GET hubSrv.URL/ -> 302 /plugins/proxy-ui/ -> pluginProxy (strips Hub cookie) ->
	// transparentProxy -> GET hubSrv.URL/ (unauthenticated) -> 200 native HTML -> injected -> 200!
	jar, _ := cookiejar.New(nil)
	var redirects int
	browser := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			redirects = len(via)
			if len(via) > 3 {
				return fmt.Errorf("redirect loop detected after %d hops (last=%s)", len(via), req.URL.String())
			}
			return nil
		},
	}

	// Seed session cookie via /api/login.
	loginResp, err := browser.Post(hubSrv.URL+"/api/login", "application/json", strings.NewReader(`{"token":"test-token"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()

	resp, err := browser.Get(hubSrv.URL + "/")
	if err != nil {
		t.Fatalf("browser GET / failed (possible redirect loop): %v", err)
	}
	defer resp.Body.Close()
	htmlBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("final status = %d, want 200", resp.StatusCode)
	}
	if redirects != 1 {
		t.Fatalf("redirect hops = %d, want 1", redirects)
	}
	if resp.Request.URL.Path != "/plugins/proxy-ui/" {
		t.Fatalf("final URL path = %q, want /plugins/proxy-ui/", resp.Request.URL.Path)
	}
	if !strings.Contains(string(htmlBody), "<!-- transparent-proxy-injected -->") {
		t.Fatalf("expected transparent proxy injected marker in final HTML")
	}
	if proxyBackOriginHits.Load() != 1 {
		t.Fatalf("transparent proxy back-origin hits = %d, want 1", proxyBackOriginHits.Load())
	}

	// Verify all explicit escape hatches & anti-loop bypasses return 200 native HTML (no 302).
	cookie := loginTestSessionCookie(t, h, "test-token")
	cases := []struct {
		name     string
		target   string
		withCook bool
		headers  map[string]string
	}{
		{"query ?native=1", "/?native=1", true, nil},
		{"query ?native=true", "/?native=true", true, nil},
		{"query bare ?native", "/?native", true, nil},
		{"query ?pair=CODE", "/?pair=ABCDEFGH", true, nil},
		{"query ?peer_invite=...", "/?peer_invite=calico-peer%3A%2F%2Fv2%2Fabc", true, nil},
		{"query bare ?peer_invite", "/?peer_invite", true, nil},
		{"query ?lk_mobile_jump_to_browser=true", "/?lk_mobile_jump_to_browser=true", true, nil},
		{"query ?lk_jump_to_browser=true", "/?lk_jump_to_browser=true", true, nil},
		{"query both lark jump params", "/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true", true, nil},
		{"header X-Calico-Native: 1", "/", true, map[string]string{"X-Calico-Native": "1"}},
		{"header X-Calico-Native: true", "/", true, map[string]string{"X-Calico-Native": "true"}},
		{"header X-Forwarded-Prefix", "/", true, map[string]string{"X-Forwarded-Prefix": "/plugins/proxy-ui"}},
		{"Authorization Bearer only (no cookie)", "/", false, map[string]string{"Authorization": "Bearer test-token"}},
		{"unauthenticated GET /", "/", false, nil},
		{"Sec-Fetch-Dest: empty", "/", true, map[string]string{"Sec-Fetch-Dest": "empty"}},
		{"Sec-Fetch-Dest: iframe", "/", true, map[string]string{"Sec-Fetch-Dest": "iframe"}},
		{"Sec-Fetch-Mode: cors", "/", true, map[string]string{"Sec-Fetch-Mode": "cors"}},
		{"Accept: application/json", "/", true, map[string]string{"Accept": "application/json"}},
		{"Accept: text/event-stream", "/", true, map[string]string{"Accept": "text/event-stream"}},
		{"Upgrade: websocket", "/", true, map[string]string{"Upgrade": "websocket"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.withCook {
				req.AddCookie(cookie)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d (Location=%q), want 200 native HTML", tc.name, rec.Code, rec.Header().Get("Location"))
			}
		})
	}
}

// Not parallel: once upstream closes, a parallel test's server could take its port.
func TestDefaultWebPluginGracefulDegradation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	s, _, calicoDir := newDefaultWebTestServer(t)
	h := s.Routes()
	cookie := loginTestSessionCookie(t, h, "test-token")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<html><body>ok</body></html>")
	}))
	upstreamClosed := false
	defer func() {
		if !upstreamClosed {
			upstream.Close()
		}
	}()

	// Service plugin whose status_cmd toggles between running and stopped via a state file.
	pluginDir := filepath.Join(calicoDir, "plugins", "dyn-web")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(pluginDir, "state.flag")
	statusScript := filepath.Join(pluginDir, "status.sh")
	scriptBody := fmt.Sprintf(`#!/bin/sh
if [ -f "%s" ]; then
  mode=$(cat "%s")
  if [ "$mode" = "running" ]; then
    printf '{"state":"running","summary":"up","web_url":"%s"}\n'
    exit 0
  fi
  if [ "$mode" = "external" ]; then
    printf '{"state":"running","summary":"ext","web_url":"https://example.com/app"}\n'
    exit 0
  fi
  if [ "$mode" = "error" ]; then
    printf '{"state":"error","error":"boom"}\n'
    exit 1
  fi
fi
printf '{"state":"stopped","summary":"stopped"}\n'
exit 3
`, stateFile, stateFile, upstream.URL)
	if err := writeExecFile(statusScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	stopScript := filepath.Join(pluginDir, "stop.sh")
	if err := writeExecFile(stopScript, []byte("#!/bin/sh\nrm -f \""+stateFile+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	startScript := filepath.Join(pluginDir, "start.sh")
	if err := writeExecFile(startScript, []byte("#!/bin/sh\necho running > \""+stateFile+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestPluginManifest(t, calicoDir, "dyn-web", `{
		"id": "dyn-web",
		"name": "Dynamic Web",
		"description": "Dynamic loopback web_url plugin",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/status.sh"],
		"start_cmd": ["${PLUGIN_DIR}/start.sh"],
		"stop_cmd": ["${PLUGIN_DIR}/stop.sh"]
	}`, 0o644)

	// Setting default_web_plugin while stopped is allowed for dynamic web_url plugins.
	if rec := saveDefaultWebPluginSetting(t, h, "dyn-web"); rec.Code != http.StatusOK {
		t.Fatalf("save stopped dynamic plugin failed: %d %s", rec.Code, rec.Body.String())
	}

	assertRootStatus := func(label string, wantCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept", "text/html")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("%s: GET / status = %d (Location=%q), want %d", label, rec.Code, rec.Header().Get("Location"), wantCode)
		}
	}

	// 1) Stopped -> gracefully serves native 200.
	assertRootStatus("stopped", http.StatusOK)

	// 2) Started -> redirects 302.
	if rec := doPluginReq(t, h, http.MethodPost, "/api/super/plugins/dyn-web/action", map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start dyn-web = %d: %s", rec.Code, rec.Body.String())
	}
	assertRootStatus("running", http.StatusFound)

	// 3) External non-loopback web_url -> degrades to native 200.
	_ = os.WriteFile(stateFile, []byte("external"), 0o644)
	s.sup.plugins.invalidateCache("dyn-web")
	assertRootStatus("non-loopback web_url", http.StatusOK)

	// 4) Probe error -> degrades to native 200.
	_ = os.WriteFile(stateFile, []byte("error"), 0o644)
	s.sup.plugins.invalidateCache("dyn-web")
	assertRootStatus("probe error", http.StatusOK)

	// 5) Warm cache + crashed loopback listener -> TCP liveness check catches crash immediately and degrades to 200 (no 502/503!).
	_ = os.WriteFile(stateFile, []byte("running"), 0o644)
	s.sup.plugins.invalidateCache("dyn-web")
	assertRootStatus("running before crash", http.StatusFound)
	upstream.Close()
	upstreamClosed = true
	assertRootStatus("crashed listener with warm cache", http.StatusOK)

	// 6) Explicit stop (meta.Disabled=true) -> native 200.
	if rec := doPluginReq(t, h, http.MethodPost, "/api/super/plugins/dyn-web/action", map[string]any{"action": "stop"}); rec.Code != http.StatusOK {
		t.Fatalf("stop dyn-web = %d: %s", rec.Code, rec.Body.String())
	}
	assertRootStatus("explicitly stopped", http.StatusOK)

	// 7) Uninstall automatically clears default_web_plugin setting and serves native 200.
	if rec := doPluginReq(t, h, http.MethodDelete, "/api/super/plugins/dyn-web", nil); rec.Code != http.StatusOK {
		t.Fatalf("delete dyn-web = %d: %s", rec.Code, rec.Body.String())
	}
	if got := s.sup.defaultWebPlugin(); got != "" {
		t.Fatalf("default_web_plugin after uninstall = %q, want empty", got)
	}
	assertRootStatus("after uninstall", http.StatusOK)
}

func TestDefaultWebPluginSettingsValidationAndCLI(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	s, _, calicoDir := newDefaultWebTestServer(t)
	h := s.Routes()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := "http://" + ln.Addr().String()

	startScript := filepath.Join(calicoDir, "plugins", "web-svc", "start.sh")
	writeTestPluginManifest(t, calicoDir, "web-svc", `{
		"id": "web-svc",
		"name": "Web Service",
		"description": "Loopback service",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "`+addr+`",
		"start_cmd": ["${PLUGIN_DIR}/start.sh"]
	}`, 0o644)
	_ = writeExecFile(startScript, []byte("#!/bin/sh\nexit 0\n"), 0o755)

	writeTestPluginManifest(t, calicoDir, "ext-web", `{
		"id": "ext-web",
		"name": "External Web",
		"description": "External HTTPS only",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://dashboard.example.com"
	}`, 0o644)

	writeTestPluginManifest(t, calicoDir, "no-web", `{
		"id": "no-web",
		"name": "No Web",
		"description": "Provider without web_url",
		"kind": "provider",
		"version": "1.0.0"
	}`, 0o644)

	daemonDir := filepath.Join(calicoDir, "plugins", "daemon-only")
	if err := os.MkdirAll(daemonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	daemonStatus := filepath.Join(daemonDir, "status.sh")
	_ = writeExecFile(daemonStatus, []byte("#!/bin/sh\nprintf '{\"state\":\"running\",\"summary\":\"daemon up\"}\\n'\n"), 0o755)
	writeTestPluginManifest(t, calicoDir, "daemon-only", `{
		"id": "daemon-only",
		"name": "Daemon Only",
		"description": "Running service without web_url",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/status.sh"]
	}`, 0o644)

	// Invalid IDs / non-installed / external-only / no-web / running daemon without web_url must fail with 400.
	for _, bad := range []string{"../evil", "BAD ID", "not-installed", "ext-web", "no-web", "daemon-only"} {
		rec := saveDefaultWebPluginSetting(t, h, bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("save default_web_plugin=%q status = %d, want 400 (body=%s)", bad, rec.Code, rec.Body.String())
		}
	}

	// CLI runner wired against the live in-memory mux.
	var out, errOut bytes.Buffer
	runner := &pluginCLIRunner{
		callAPI: func(method, path string, body any, _ time.Duration) ([]byte, error) {
			rec := doPluginReq(t, h, method, path, body)
			if rec.Code >= 400 {
				return nil, fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
			}
			return rec.Body.Bytes(), nil
		},
		out:       &out,
		errOut:    &errOut,
		calicoDir: calicoDir,
		home:      s.home,
	}

	// 1) calico plugin default-web (empty)
	if err := runner.run([]string{"default-web"}); err != nil {
		t.Fatalf("default-web get: %v", err)
	}
	if !strings.Contains(out.String(), "native Calico UI") {
		t.Fatalf("unexpected default-web empty output: %q", out.String())
	}

	// 2) calico plugin default-web web-svc
	out.Reset()
	if err := runner.run([]string{"default-web", "web-svc"}); err != nil {
		t.Fatalf("default-web set: %v", err)
	}
	if !strings.Contains(out.String(), "/plugins/web-svc/") || !strings.Contains(out.String(), "/?native=1") {
		t.Fatalf("unexpected default-web set output: %q", out.String())
	}
	if got := s.sup.defaultWebPlugin(); got != "web-svc" {
		t.Fatalf("defaultWebPlugin = %q, want web-svc", got)
	}

	// 3) calico plugin autostart web-svc on / get / off
	out.Reset()
	if err := runner.run([]string{"autostart", "web-svc", "on"}); err != nil {
		t.Fatalf("autostart on: %v", err)
	}
	if !strings.Contains(out.String(), "auto-start=on") {
		t.Fatalf("unexpected autostart on output: %q", out.String())
	}
	out.Reset()
	if err := runner.run([]string{"info", "web-svc"}); err != nil {
		t.Fatalf("info web-svc: %v", err)
	}
	if !strings.Contains(out.String(), "Auto-start:   on") || !strings.Contains(out.String(), "Web proxy:    /plugins/web-svc/") {
		t.Fatalf("info output missing Auto-start or Web proxy:\n%s", out.String())
	}
	out.Reset()
	if err := runner.run([]string{"autostart", "web-svc", "off"}); err != nil {
		t.Fatalf("autostart off: %v", err)
	}
	if !strings.Contains(out.String(), "auto-start=off") {
		t.Fatalf("unexpected autostart off output: %q", out.String())
	}

	// 4) Non-service plugin rejects autostart.
	if err := runner.run([]string{"autostart", "no-web", "on"}); err == nil {
		t.Fatalf("expected autostart on provider plugin to fail")
	}

	// 5) Even if an already-configured default_web_plugin directory is manually deleted,
	// saving unrelated settings must still succeed.
	_ = os.RemoveAll(filepath.Join(calicoDir, "plugins", "web-svc"))
	getRec := doPluginReq(t, h, http.MethodGet, "/api/super/settings", nil)
	var cur struct {
		Settings Settings `json:"settings"`
	}
	_ = json.Unmarshal(getRec.Body.Bytes(), &cur)
	cur.Settings.ReplyChars = 320
	saveOther := doPluginReq(t, h, http.MethodPost, "/api/super/settings", map[string]any{"settings": cur.Settings})
	if saveOther.Code != http.StatusOK {
		t.Fatalf("saving unrelated setting while default_web_plugin removed = %d: %s", saveOther.Code, saveOther.Body.String())
	}

	// 6) calico plugin default-web --clear
	out.Reset()
	if err := runner.run([]string{"default-web", "--clear"}); err != nil {
		t.Fatalf("default-web --clear: %v", err)
	}
	if got := s.sup.defaultWebPlugin(); got != "" {
		t.Fatalf("defaultWebPlugin after --clear = %q, want empty", got)
	}
}

func TestLocalPluginServiceAutoStartOptInAndNonBlocking(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	s, _, calicoDir := newDefaultWebTestServer(t)
	h := s.Routes()
	mgr := s.sup.plugins

	makeSvc := func(id string, initialRunning bool, failStart bool, slowStart bool) (startCountPath string) {
		t.Helper()
		dir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runFlag := filepath.Join(dir, "running.flag")
		startLog := filepath.Join(dir, "starts.log")
		if initialRunning {
			_ = os.WriteFile(runFlag, []byte("1"), 0o644)
		}
		statusSh := filepath.Join(dir, "status.sh")
		_ = writeExecFile(statusSh, []byte(fmt.Sprintf(`#!/bin/sh
if [ -f "%s" ]; then
  printf '{"state":"running","summary":"up"}\n'
  exit 0
fi
printf '{"state":"stopped","summary":"stopped"}\n'
exit 3
`, runFlag)), 0o755)

		startBody := fmt.Sprintf("#!/bin/sh\necho started >> \"%s\"\n", startLog)
		if slowStart {
			startBody += "sleep 10\n"
		} else if failStart {
			startBody += "echo start failed >&2\nexit 1\n"
		} else {
			startBody += fmt.Sprintf("echo 1 > \"%s\"\nexit 0\n", runFlag)
		}
		_ = writeExecFile(filepath.Join(dir, "start.sh"), []byte(startBody), 0o755)
		_ = writeExecFile(filepath.Join(dir, "stop.sh"), []byte(fmt.Sprintf("#!/bin/sh\nrm -f \"%s\"\n", runFlag)), 0o755)

		writeTestPluginManifest(t, calicoDir, id, `{
			"id": "`+id+`",
			"name": "Service `+id+`",
			"description": "Test service `+id+`",
			"kind": "service",
			"version": "1.0.0",
			"status_cmd": ["${PLUGIN_DIR}/status.sh"],
			"start_cmd": ["${PLUGIN_DIR}/start.sh"],
			"stop_cmd": ["${PLUGIN_DIR}/stop.sh"]
		}`, 0o644)
		return startLog
	}

	optOutLog := makeSvc("opt-out", false, false, false)
	optInLog := makeSvc("opt-in", false, false, false)
	defaultHPLog := makeSvc("default-hp", false, false, false)
	stoppedOptInLog := makeSvc("stopped-opt-in", false, false, false)
	alreadyRunLog := makeSvc("already-run", true, false, false)
	failingLog := makeSvc("failing-svc", false, true, false)

	// Enable auto_start via API for opt-in, stopped-opt-in, already-run, failing-svc.
	for _, id := range []string{"opt-in", "stopped-opt-in", "already-run", "failing-svc"} {
		rec := doPluginReq(t, h, http.MethodPost, "/api/super/plugins/"+id+"/autostart", map[string]any{"auto_start": true})
		if rec.Code != http.StatusOK {
			t.Fatalf("enable autostart %s = %d: %s", id, rec.Code, rec.Body.String())
		}
	}
	// Explicitly stop stopped-opt-in so meta.Disabled=true must be respected on startup.
	if rec := doPluginReq(t, h, http.MethodPost, "/api/super/plugins/stopped-opt-in/action", map[string]any{"action": "stop"}); rec.Code != http.StatusOK {
		t.Fatalf("stop stopped-opt-in = %d: %s", rec.Code, rec.Body.String())
	}
	// Configure default-hp as default_web_plugin (without separately setting auto_start).
	if rec := saveDefaultWebPluginSetting(t, h, "default-hp"); rec.Code != http.StatusOK {
		t.Fatalf("set default_web_plugin = %d: %s", rec.Code, rec.Body.String())
	}

	// Simulate Hub startup: StartWarmup must return immediately (non-blocking).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t0 := time.Now()
	mgr.StartWarmup(ctx)
	if elapsed := time.Since(t0); elapsed > 200*time.Millisecond {
		t.Fatalf("StartWarmup blocked Hub startup for %v", elapsed)
	}

	lineCount := func(path string) int {
		b, err := os.ReadFile(path)
		if err != nil {
			return 0
		}
		n := 0
		for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if ln != "" {
				n++
			}
		}
		return n
	}

	// Wait until opt-in, default-hp, and failing-svc have all completed their auto-start attempt.
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		resp := mgr.List(context.Background(), false)
		states := map[string]string{}
		for _, p := range resp.Plugins {
			states[p.ID] = p.State
		}
		if states["opt-in"] == "connected" && states["default-hp"] == "connected" && lineCount(failingLog) >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Verify exact auto-start matrix.
	if c := lineCount(optOutLog); c != 0 {
		t.Fatalf("opt-out service was unexpectedly auto-started %d time(s)", c)
	}
	if c := lineCount(optInLog); c != 1 {
		t.Fatalf("opt-in start count = %d, want 1", c)
	}
	if c := lineCount(defaultHPLog); c != 1 {
		t.Fatalf("default-hp start count = %d, want 1", c)
	}
	if c := lineCount(stoppedOptInLog); c != 0 {
		t.Fatalf("explicitly stopped service was unexpectedly auto-started %d time(s)", c)
	}
	if c := lineCount(alreadyRunLog); c != 0 {
		t.Fatalf("already-running service invoked start_cmd %d time(s), want 0", c)
	}
	if c := lineCount(failingLog); c != 1 {
		t.Fatalf("failing-svc start attempt count = %d, want 1", c)
	}
	mgr.Stop(2 * time.Second)

	// Verify a slow/hanging auto-start plugin never blocks Hub startup or shutdown.
	slowCalicoDir := filepath.Join(t.TempDir(), ".calico")
	slowMgr := newLocalPluginManager(slowCalicoDir, filepath.Dir(slowCalicoDir), nil, nil, nil)
	slowDir := filepath.Join(slowCalicoDir, "plugins", "slow-svc")
	_ = os.MkdirAll(slowDir, 0o755)
	_ = writeExecFile(filepath.Join(slowDir, "status.sh"), []byte("#!/bin/sh\nexit 3\n"), 0o755)
	_ = writeExecFile(filepath.Join(slowDir, "start.sh"), []byte("#!/bin/sh\nsleep 15\n"), 0o755)
	writeTestPluginManifest(t, slowCalicoDir, "slow-svc", `{
		"id": "slow-svc",
		"name": "Slow Svc",
		"description": "Slow startup test",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/status.sh"],
		"start_cmd": ["${PLUGIN_DIR}/start.sh"]
	}`, 0o644)
	_ = writeLocalPluginMeta(slowDir, LocalPluginMeta{AutoStart: true})

	slowCtx, slowCancel := context.WithCancel(context.Background())
	defer slowCancel()
	startAt := time.Now()
	slowMgr.StartWarmup(slowCtx)
	if elapsed := time.Since(startAt); elapsed > 200*time.Millisecond {
		t.Fatalf("StartWarmup with slow plugin blocked for %v", elapsed)
	}
	time.Sleep(100 * time.Millisecond)
	stopAt := time.Now()
	slowMgr.Stop(800 * time.Millisecond)
	if elapsed := time.Since(stopAt); elapsed > 2*time.Second {
		t.Fatalf("Stop() blocked on slow auto-start plugin for %v", elapsed)
	}
}

func TestDefaultWebPluginWebUIAndI18nContracts(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	b, err := readWebAllAppJS(filepath.Join(root, "web"))
	if err != nil {
		t.Fatalf("read web app bundle: %v", err)
	}
	src := string(b)
	for _, want := range []string{
		`function isNativeEscapeRequested()`,
		`function maybeRedirectToDefaultPlugin(redirectPath)`,
		`function isEligibleDefaultWebPlugin(p)`,
		`function settingsDefaultWebPluginOptsHTML(curVal)`,
		`name="default_web_plugin"`,
		`id="plg-autostart-chk"`,
		`/autostart`,
		`tx("set.defaultWebPluginLabel"`,
		`tx("plg.autoStartLabel"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("web app bundle missing %q", want)
		}
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	script := `
const assert = require("assert");
const vm = require("vm");
const fs = require("fs");
const appSrc = require("./scripts/web-bundle.cjs").readWebAllAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// Verify bilingual keys exist in both zh & en.
const win = {
  navigator: { language: "zh-CN", languages: ["zh-CN"] },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  document: { documentElement: { lang: "", dataset: {}, setAttribute() {} }, querySelectorAll: () => [], querySelector: () => null },
  addEventListener() {}, dispatchEvent() {}, console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
};
win.window = win; win.globalThis = win;
vm.runInNewContext(i18nSrc, win);
for (const k of [
  "set.defaultWebPluginLabel",
  "set.defaultWebPluginNative",
  "set.defaultWebPluginHelpHtml",
  "set.defaultWebPluginUnavailable",
  "plg.autoStartLabel",
  "plg.autoStartOnToast",
  "plg.autoStartOffToast",
]) {
  assert.ok(win.CalicoI18n.D.zh[k], "missing zh key: " + k);
  assert.ok(win.CalicoI18n.D.en[k], "missing en key: " + k);
}
assert.ok(win.CalicoI18n.D.zh["set.defaultWebPluginHelpHtml"].includes("/?native=1"));
assert.ok(win.CalicoI18n.D.en["set.defaultWebPluginHelpHtml"].includes("/?native=1"));
assert.ok(win.CalicoI18n.D.zh["set.defaultWebPluginHelpHtml"].includes("自动拉起"));
assert.ok(win.CalicoI18n.D.en["set.defaultWebPluginHelpHtml"].includes("auto-starts"));
assert.ok(appSrc.includes("default_web_plugin"));

// Verify isEligibleDefaultWebPlugin strictly requires a valid web_proxy_url
// so pure background/daemon service plugins are never listed as homepage targets.
const fnMatch = appSrc.match(/function isEligibleDefaultWebPlugin\(p\)\s*\{[\s\S]*?\n  \}/);
assert.ok(fnMatch, "isEligibleDefaultWebPlugin function missing");
const optsMatch = appSrc.match(/function settingsDefaultWebPluginOptsHTML\(curVal\)\s*\{[\s\S]*?\n  \}/);
assert.ok(optsMatch, "settingsDefaultWebPluginOptsHTML function missing");
const helperCtx = {
  parseSafePluginProxyUrl: (u) => (typeof u === "string" && /^\/plugins\/[a-z0-9-]+\/$/.test(u) ? u : ""),
  pluginStateLabel: (p) => (p.state === "connected" ? "运行中" : "已停止"),
  esc: (s) => String(s ?? ""),
  tx: (k, fb, vars) => {
    let out = fb || k;
    if (vars) for (const [vk, vv] of Object.entries(vars)) out = out.replace("{" + vk + "}", String(vv));
    return out;
  },
  __S: {
    pluginsPayload: {
      plugins: [
        { id: "web-ok", name: "Web OK", kind: "service", state: "connected", web_proxy_url: "/plugins/web-ok/" },
        { id: "daemon-run", name: "Daemon Run", kind: "service", state: "connected", commands: { status_cmd: ["./status.sh"] } },
        { id: "daemon-stop", name: "Daemon Stop", kind: "service", state: "stopped", commands: { status_cmd: ["./status.sh"] } },
      ],
    },
  },
};
vm.runInNewContext(fnMatch[0] + "\n" + optsMatch[0], helperCtx);
const eligible = helperCtx.isEligibleDefaultWebPlugin;
assert.strictEqual(eligible({ id: "p1", kind: "service", web_proxy_url: "/plugins/p1/" }), true);
assert.strictEqual(eligible({ id: "p2", kind: "service", state: "connected", commands: { status_cmd: ["./status.sh"] } }), false, "running service without web_proxy_url must be rejected");
assert.strictEqual(eligible({ id: "p2b", kind: "service", state: "stopped", commands: { status_cmd: ["./status.sh"] } }), false, "stopped service without web_proxy_url must be rejected");
assert.strictEqual(eligible({ id: "p3", kind: "service" }), false, "service without web_url or status_cmd must be rejected");
assert.strictEqual(eligible({ id: "p4", kind: "service", commands: { status_cmd: [] } }), false, "service with empty status_cmd must be rejected");
assert.strictEqual(eligible({ id: "p5", kind: "service", readonly: true, web_proxy_url: "/plugins/p5/" }), false);
assert.strictEqual(eligible({ id: "p6", kind: "service", web_proxy_url: "https://example.com/" }), false);

const optsHtml = helperCtx.settingsDefaultWebPluginOptsHTML("");
assert.ok(optsHtml.includes('value="web-ok"'), "web-ok must be included in options");
assert.ok(!optsHtml.includes("daemon-run"), "daemon-run must be excluded from options");
assert.ok(!optsHtml.includes("daemon-stop"), "daemon-stop must be excluded from options");

const fallbackHtml = helperCtx.settingsDefaultWebPluginOptsHTML("daemon-run");
assert.ok(fallbackHtml.includes("daemon-run（当前不可用）"), "previously saved ineligible plugin must render unavailable fallback");
`
	if out, err := runNodeTest(t, root, script); err != nil {
		t.Fatalf("node contract check failed: %v\n%s", err, string(out))
	}
}
