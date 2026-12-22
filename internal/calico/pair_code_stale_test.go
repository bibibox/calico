package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPairCodeStatusLifecycle pins the read-only code-state seam the devices
// page polls: active -> used / expired, plus normalization and unknown codes.
func TestPairCodeStatusLifecycle(t *testing.T) {
	t.Parallel()
	a := newAuth(nil, "master-secret")
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }

	// A freshly minted browser code is active and reports its kind/expiry.
	bcode, bexp := a.newCode("browser")
	st := a.pairCodeStatus(bcode)
	if st.State != "active" || st.Kind != "browser" || st.Code != bcode {
		t.Fatalf("fresh browser status = %+v, want active browser %s", st, bcode)
	}
	if !st.Expires.Equal(bexp) {
		t.Fatalf("status expires %v != newCode expiry %v", st.Expires, bexp)
	}
	// Lookup normalizes lower-case + surrounding whitespace like redeem does.
	if got := a.pairCodeStatus("  " + strings.ToLower(bcode) + " "); got.Code != bcode || got.State != "active" {
		t.Fatalf("normalized lookup = %+v, want %s active", got, bcode)
	}
	// Unknown and empty codes are reported, never fabricated.
	if u := a.pairCodeStatus("ZZZZZZZZ"); u.State != "unknown" || u.Kind != "" {
		t.Fatalf("unknown status = %+v", u)
	}
	if e := a.pairCodeStatus("   "); e.State != "unknown" || e.Code != "" {
		t.Fatalf("empty status = %+v", e)
	}

	// A machine code consumed by `calico node --pair-only` reads back as used,
	// and redeeming it again surfaces the exact message 寰宇 saw.
	mcode, _ := a.newCode("machine")
	if _, _, err := a.redeem(mcode, "machine", "e2e-node", "linux/amd64"); err != nil {
		t.Fatalf("first machine redeem: %v", err)
	}
	ms := a.pairCodeStatus(mcode)
	if ms.State != "used" || ms.Kind != "machine" {
		t.Fatalf("consumed machine status = %+v, want used machine", ms)
	}
	if _, _, err := a.redeem(mcode, "browser", "gate", ""); err == nil || !strings.Contains(err.Error(), "已被使用") {
		t.Fatalf("re-deem consumed code err = %v, want 已被使用 message", err)
	}

	// Time passing past the TTL flips an untouched code to expired; a used
	// code stays used (consumption is the terminal state).
	now = now.Add(11 * time.Minute)
	if es := a.pairCodeStatus(bcode); es.State != "expired" {
		t.Fatalf("aged browser status = %+v, want expired", es)
	}
	now = now.Add(25 * time.Hour)
	if us := a.pairCodeStatus(mcode); us.State != "used" {
		t.Fatalf("old used machine status = %+v, want used", us)
	}
}

// TestPairStatusEndpoint covers the HTTP contract the frontend reconciles
// against: auth required, input validation, and consumed-state reflection.
func TestPairStatusEndpoint(t *testing.T) {
	t.Parallel()
	const master = "master-secret-token"
	srv, _, h := newTestAuthServer(t, master)
	wantCookie := srv.cookieName()

	mint := func(t *testing.T, kind, auth string) string {
		t.Helper()
		rec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": kind}, auth)
		if rec.Code != http.StatusOK {
			t.Fatalf("pair/new %s = %d: %s", kind, rec.Code, rec.Body.String())
		}
		var out struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Code == "" {
			t.Fatalf("bad pair/new body: %s", rec.Body.String())
		}
		return out.Code
	}
	status := func(t *testing.T, code, auth string, cookies ...*http.Cookie) (int, PairCodeStatus, *http.Response) {
		t.Helper()
		target := "/api/pair/status"
		if code != "" {
			target += "?code=" + code
		}
		rec := doJSONReq(t, h, http.MethodGet, target, nil, auth, cookies...)
		var st PairCodeStatus
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return rec.Code, st, rec.Result()
	}

	// Unauthenticated callers are rejected (the route sits behind s.auth).
	if code, _, _ := status(t, "ABCDEFGH", ""); code != http.StatusUnauthorized {
		t.Fatalf("status without auth = %d, want 401", code)
	}
	// Missing / over-long code → 400.
	if code, _, _ := status(t, "", "Bearer "+master); code != http.StatusBadRequest {
		t.Fatalf("status empty code = %d, want 400", code)
	}
	if code, _, _ := status(t, strings.Repeat("A", 33), "Bearer "+master); code != http.StatusBadRequest {
		t.Fatalf("status long code = %d, want 400", code)
	}

	// Fresh machine code: active, and no-store so polls never cache a state.
	mcode := mint(t, "machine", "Bearer "+master)
	code, st, res := status(t, mcode, "Bearer "+master)
	if code != http.StatusOK || st.State != "active" || st.Kind != "machine" {
		t.Fatalf("fresh machine status = %d %+v", code, st)
	}
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("status Cache-Control = %q, want no-store", cc)
	}

	// Consume the machine code the way install.sh does (kind=machine redeem).
	pr := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": mcode, "kind": "machine", "name": "e2e-node", "os": "linux/amd64",
	}, "")
	if pr.Code != http.StatusOK {
		t.Fatalf("machine pair = %d: %s", pr.Code, pr.Body.String())
	}
	if code, st, _ := status(t, mcode, "Bearer "+master); code != 200 || st.State != "used" {
		t.Fatalf("consumed machine status = %d %+v, want used", code, st)
	}

	// A browser code consumed by a second browser redemption likewise flips.
	bcode := mint(t, "browser", "Bearer "+master)
	br := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": bcode, "kind": "browser", "name": "Chrome",
	}, "")
	if br.Code != http.StatusOK {
		t.Fatalf("browser pair = %d: %s", br.Code, br.Body.String())
	}
	if code, st, _ := status(t, bcode, "Bearer "+master); code != 200 || st.State != "used" || st.Kind != "browser" {
		t.Fatalf("consumed browser status = %d %+v", code, st)
	}

	// Unknown codes return 200 + state=unknown so the client rotates them.
	if code, st, _ := status(t, "ZZZZZZZZ", "Bearer "+master); code != 200 || st.State != "unknown" {
		t.Fatalf("unknown status = %d %+v", code, st)
	}

	// A paired browser cookie (the real #/devices session) may query status.
	freshBrowser := mint(t, "browser", "Bearer "+master)
	pairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": freshBrowser, "kind": "browser", "name": "Safari",
	}, "")
	cookie := findCookie(pairRec, wantCookie)
	if cookie == nil {
		t.Fatalf("browser pair did not set %s cookie: %s", wantCookie, pairRec.Body.String())
	}
	if code, st, _ := status(t, freshBrowser, "", cookie); code != 200 || st.State != "used" {
		t.Fatalf("cookie-authed status = %d %+v", code, st)
	}
}

// TestNodeLocalSessionExchange verifies the passwordless loopback SSO endpoint:
// only a machine token may exchange; the result is a usable browser session;
// the persisted ui_token is reused (one browser device per node install) and
// an unresolvable token triggers a fresh mint.
func TestNodeLocalSessionExchange(t *testing.T) {
	t.Parallel()
	const master = "master-secret-token"
	_, auths, h := newTestAuthServer(t, master)

	machineToken := func() string {
		t.Helper()
		rec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "machine"}, "Bearer "+master)
		var nc struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &nc); err != nil {
			t.Fatal(err)
		}
		pr := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
			"code": nc.Code, "kind": "machine", "name": "sso-node",
		}, "")
		var pair struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(pr.Body.Bytes(), &pair); err != nil || pair.Token == "" {
			t.Fatalf("machine pair failed: %s", pr.Body.String())
		}
		return pair.Token
	}
	browserToken := func() string {
		t.Helper()
		rec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "browser"}, "Bearer "+master)
		var nc struct {
			Code string `json:"code"`
		}
		json.Unmarshal(rec.Body.Bytes(), &nc)
		pr := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
			"code": nc.Code, "kind": "browser", "name": "gate",
		}, "")
		var pair struct {
			Token string `json:"token"`
		}
		json.Unmarshal(pr.Body.Bytes(), &pair)
		return pair.Token
	}

	call := func(auth string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return doJSONReq(t, h, http.MethodPost, "/api/node/local-session", body, auth)
	}

	// No credentials, master token and browser token are all rejected: this
	// exchange is exclusively for an authenticated paired node.
	if r := call("", map[string]any{}); r.Code != http.StatusUnauthorized {
		t.Fatalf("no-auth local-session = %d, want 401", r.Code)
	}
	if r := call("Bearer "+master, map[string]any{}); r.Code != http.StatusUnauthorized {
		t.Fatalf("master local-session = %d, want 401", r.Code)
	}
	if r := call("Bearer "+browserToken(), map[string]any{}); r.Code != http.StatusUnauthorized {
		t.Fatalf("browser local-session = %d, want 401", r.Code)
	}

	mt := machineToken()
	r := call("Bearer "+mt, map[string]any{})
	if r.Code != http.StatusOK {
		t.Fatalf("machine local-session = %d: %s", r.Code, r.Body.String())
	}
	var out struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil || len(out.Token) != 48 || out.ID == "" {
		t.Fatalf("bad local-session response: %s", r.Body.String())
	}
	uiToken := out.Token

	// The exchanged token is a full browser session: it can read /api/devices
	// and mint new pairing codes without secondary pairing.
	devRec := doJSONReq(t, h, http.MethodGet, "/api/devices", nil, "Bearer "+uiToken)
	if devRec.Code != http.StatusOK {
		t.Fatalf("ui token GET /api/devices = %d: %s", devRec.Code, devRec.Body.String())
	}
	pairRec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "browser"}, "Bearer "+uiToken)
	if pairRec.Code != http.StatusOK {
		t.Fatalf("ui token POST /api/pair/new = %d: %s", pairRec.Code, pairRec.Body.String())
	}

	// Offering the persisted ui_token returns the same token (reuse path).
	r2 := call("Bearer "+mt, map[string]any{"ui_token": uiToken})
	var out2 struct {
		Token string `json:"token"`
	}
	json.Unmarshal(r2.Body.Bytes(), &out2)
	if r2.Code != 200 || out2.Token != uiToken {
		t.Fatalf("reuse ui_token = %d %+v, want same token", r2.Code, out2)
	}
	// A stale/unknown ui_token mints a fresh session instead of failing.
	r3 := call("Bearer "+mt, map[string]any{"ui_token": strings.Repeat("a", 64)})
	var out3 struct {
		Token string `json:"token"`
	}
	json.Unmarshal(r3.Body.Bytes(), &out3)
	if r3.Code != 200 || out3.Token == "" || out3.Token == uiToken {
		t.Fatalf("stale ui_token exchange = %d %+v", r3.Code, out3)
	}

	// Two node-local-ui browser devices exist: the initial mint and the
	// stale-token remint; the reuse call created none.
	browserDevs := 0
	for _, d := range auths.list() {
		if d.Kind == "browser" && d.OS == "node-local-ui" {
			browserDevs++
			if !strings.Contains(d.Name, "sso-node") {
				t.Fatalf("local UI device name = %q, want node name suffix", d.Name)
			}
		}
	}
	if browserDevs != 2 {
		t.Fatalf("node-local-ui browser devices = %d, want 2 (initial + stale remint)", browserDevs)
	}
}

// TestLocalUIProxyBootstrap drives the node loopback proxy against a real
// httptest hub: the first loopback HTML navigation receives an HttpOnly
// calico_token cookie minted via the machine identity, the SPA is proxied,
// and the cookie authenticates API calls through the proxy. The token is
// persisted into an isolated CALICO_HOME/node.json and reused on the next
// exchange; a foreign Host (DNS-rebinding shape) gets no bootstrap cookie.
func TestLocalUIProxyBootstrap(t *testing.T) {
	// persistNodeUIToken writes under CALICO_HOME; isolate it from the real
	// ~/.calico/node.json on this machine. (t.Setenv is incompatible with
	// t.Parallel, so this test runs serially.)
	t.Setenv("CALICO_HOME", t.TempDir())

	const master = "master-secret-token"
	srv, _, h := newTestAuthServer(t, master)
	wantCookie := srv.cookieName()
	ts := httptest.NewServer(h)
	defer ts.Close()
	hubURL := ts.URL

	// Produce a paired machine exactly like `calico node --pair-only`.
	mintRec := doJSONReq(t, h, http.MethodPost, "/api/pair/new", map[string]any{"kind": "machine"}, "Bearer "+master)
	var mc struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(mintRec.Body.Bytes(), &mc); err != nil {
		t.Fatal(err)
	}
	pairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{
		"code": mc.Code, "kind": "machine", "name": "proxy-node", "os": "linux/amd64",
	}, "")
	var mp struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	if err := json.Unmarshal(pairRec.Body.Bytes(), &mp); err != nil || mp.Token == "" {
		t.Fatalf("machine pair: %s", pairRec.Body.String())
	}

	// Seed node.json so the persistence path has a config to update.
	cfgPath := nodeConfigPath()
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	seed, _ := json.MarshalIndent(nodeConfig{Hub: hubURL, ID: mp.ID, Name: "proxy-node", Token: mp.Token}, "", "  ")
	if err := os.WriteFile(cfgPath, seed, 0o600); err != nil {
		t.Fatal(err)
	}

	target, err := url.Parse(hubURL)
	if err != nil {
		t.Fatal(err)
	}
	p := newLocalUIProxy(hubURL, mp.Token, "", target)

	// 1) First loopback HTML navigation: bootstrap cookie + proxied SPA.
	nav := httptest.NewRequest(http.MethodGet, "/", nil)
	nav.Host = "127.0.0.1:17788"
	nav.Header.Set("Accept", "text/html,application/xhtml+xml")
	navRec := httptest.NewRecorder()
	p.ServeHTTP(navRec, nav)
	if navRec.Code != http.StatusOK {
		t.Fatalf("bootstrap GET / = %d body=%s", navRec.Code, navRec.Body.String())
	}
	var uiCookie *http.Cookie
	for _, c := range navRec.Result().Cookies() {
		if c.Name == wantCookie {
			uiCookie = c
		}
	}
	if uiCookie == nil || uiCookie.Value == "" || !uiCookie.HttpOnly {
		t.Fatalf("bootstrap response missing HttpOnly %s cookie: %+v", wantCookie, navRec.Result().Cookies())
	}
	if !strings.Contains(strings.ToLower(navRec.Body.String()), "<!doctype html") {
		t.Fatalf("bootstrap GET / did not proxy the SPA index (body head: %.120s)", navRec.Body.String())
	}

	// The exchanged token was persisted to node.json.
	saved, ok := loadNodeConfig()
	if !ok || saved.UIToken != uiCookie.Value {
		t.Fatalf("node.json ui_token not persisted: ok=%v saved=%+v cookie=%s", ok, saved, uiCookie.Value)
	}

	// 2) The planted cookie authenticates API calls through the proxy.
	for _, path := range []string{"/api/session", "/api/devices"} {
		rq := httptest.NewRequest(http.MethodGet, path, nil)
		rq.AddCookie(uiCookie)
		rr := httptest.NewRecorder()
		p.ServeHTTP(rr, rq)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s via proxy with UI cookie = %d: %s", path, rr.Code, rr.Body.String())
		}
	}

	// 3) A fresh proxy reusing the persisted token gets the same token back.
	p2 := newLocalUIProxy(hubURL, mp.Token, saved.UIToken, target)
	tok2, err := p2.exchangeUIToken(context.Background())
	if err != nil {
		t.Fatalf("reuse exchange: %v", err)
	}
	if tok2 != uiCookie.Value {
		t.Fatalf("reused ui token = %q, want %q", tok2, uiCookie.Value)
	}

	// 4) A foreign Host on an HTML navigation must not trigger the cookie
	//    bootstrap (DNS-rebinding / LAN-exposed-UI boundary).
	evil := httptest.NewRequest(http.MethodGet, "/", nil)
	evil.Host = "evil.example.com:17788"
	evil.Header.Set("Accept", "text/html")
	evilRec := httptest.NewRecorder()
	p.ServeHTTP(evilRec, evil)
	for _, c := range evilRec.Result().Cookies() {
		if c.Name == wantCookie || c.Name == cookieName {
			t.Fatalf("foreign-Host navigation unexpectedly set %s cookie", c.Name)
		}
	}

	// 5) A non-HTML /api navigation without a cookie is forwarded and the hub
	//    answers 401 (the proxy never injects credentials upstream).
	apiReq := httptest.NewRequest(http.MethodGet, "/api/devices", nil)
	apiRec := httptest.NewRecorder()
	p.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusUnauthorized {
		t.Fatalf("cookie-less /api/devices via proxy = %d, want 401", apiRec.Code)
	}
}
