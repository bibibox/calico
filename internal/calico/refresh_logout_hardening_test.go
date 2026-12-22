package calico

import (
	"bytes"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func TestAuthFailureHeadersExplicitOrigin(t *testing.T) {
	t.Parallel()
	const master = "hardening-master-secret"
	srv, _, h := newTestAuthServer(t, master)

	// 1. /api/session unauthenticated -> 401 + X-Calico-Auth: required
	sessRec := doJSONReq(t, h, http.MethodGet, "/api/session", nil, "")
	if sessRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/session = %d, want 401", sessRec.Code)
	}
	if got := sessRec.Header().Get("X-Calico-Auth"); got != "required" {
		t.Fatalf("GET /api/session X-Calico-Auth = %q, want required", got)
	}

	// 2. /api/login invalid/empty/revoked token -> 401 + X-Calico-Auth: revoked
	for _, tok := range []string{"", "wrong-token"} {
		rec := doJSONReq(t, h, http.MethodPost, "/api/login", map[string]any{"token": tok}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST /api/login(%q) = %d, want 401", tok, rec.Code)
		}
		if got := rec.Header().Get("X-Calico-Auth"); got != "revoked" {
			t.Fatalf("POST /api/login(%q) X-Calico-Auth = %q, want revoked", tok, got)
		}
	}

	// 3. /api/pair invalid code -> 401 + X-Calico-Auth: invalid
	pairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": "ZZZZZZZZ", "kind": "browser"}, "")
	if pairRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/pair(invalid) = %d, want 401", pairRec.Code)
	}
	if got := pairRec.Header().Get("X-Calico-Auth"); got != "invalid" {
		t.Fatalf("POST /api/pair(invalid) X-Calico-Auth = %q, want invalid", got)
	}

	// 4. /api/node/local-session and /api/node/connect without machine identity -> 401 + X-Calico-Auth: required
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/node/local-session"},
		{http.MethodGet, "/api/node/connect"},
	} {
		rec := doJSONReq(t, h, tc.method, tc.path, nil, "Bearer "+master)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
		if got := rec.Header().Get("X-Calico-Auth"); got != "required" {
			t.Fatalf("%s %s X-Calico-Auth = %q, want required", tc.method, tc.path, got)
		}
	}

	// 5. writeOwnerInteractionRequired -> 403 + X-Calico-Auth: owner_required
	ownerRec := httptest.NewRecorder()
	writeOwnerInteractionRequired(ownerRec)
	if ownerRec.Code != http.StatusForbidden {
		t.Fatalf("writeOwnerInteractionRequired = %d, want 403", ownerRec.Code)
	}
	if got := ownerRec.Header().Get("X-Calico-Auth"); got != "owner_required" {
		t.Fatalf("writeOwnerInteractionRequired X-Calico-Auth = %q, want owner_required", got)
	}

	// 6. localUIProxy /api/local-ui/restore:
	//    - revoked node -> 401 + X-Calico-Auth: revoked
	//    - foreign host -> 403 + X-Calico-Auth: forbidden
	//    - upstream reverse-proxy HTML 401 (no X-Calico-Auth) -> 502 transient (never 401!)
	hubTS := httptest.NewServer(h)
	defer hubTS.Close()
	hubURL, _ := url.Parse(hubTS.URL)
	revokedProxy := newLocalUIProxy(hubTS.URL, "revoked-machine-token", "", hubURL)

	reqRev := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqRev.Host = "127.0.0.1:17788"
	recRev := httptest.NewRecorder()
	revokedProxy.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusUnauthorized || recRev.Header().Get("X-Calico-Auth") != "revoked" {
		t.Fatalf("revoked local-ui restore = (%d, X-Calico-Auth=%q), want (401, revoked)", recRev.Code, recRev.Header().Get("X-Calico-Auth"))
	}

	reqForb := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqForb.Host = "remote.example:17788"
	recForb := httptest.NewRecorder()
	revokedProxy.ServeHTTP(recForb, reqForb)
	if recForb.Code != http.StatusForbidden || recForb.Header().Get("X-Calico-Auth") != "forbidden" {
		t.Fatalf("foreign local-ui restore = (%d, X-Calico-Auth=%q), want (403, forbidden)", recForb.Code, recForb.Header().Get("X-Calico-Auth"))
	}

	htmlProxyTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("<html><body>401 Gateway SSO Required</body></html>"))
	}))
	defer htmlProxyTS.Close()
	htmlProxyURL, _ := url.Parse(htmlProxyTS.URL)
	gwProxy := newLocalUIProxy(htmlProxyTS.URL, "valid-machine-token", "", htmlProxyURL)

	reqGW := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqGW.Host = "127.0.0.1:17788"
	recGW := httptest.NewRecorder()
	gwProxy.ServeHTTP(recGW, reqGW)
	if recGW.Code != http.StatusBadGateway {
		t.Fatalf("upstream HTML 401 local-ui restore = %d, want 502 transient (body=%s)", recGW.Code, recGW.Body.String())
	}
	if got := recGW.Header().Get("X-Calico-Auth"); got != "" {
		t.Fatalf("upstream HTML 401 local-ui restore must not emit X-Calico-Auth, got %q", got)
	}
	_ = srv
}

func TestTokenCookieSecureProxyDetection(t *testing.T) {
	t.Parallel()
	const master = "cookie-secure-master-secret"
	srv, _, h := newTestAuthServer(t, master)
	srv.publicURLs = []string{"https://calico.example.com"}
	wantCookie := srv.cookieName()

	doLogin := func(remoteAddr, host string, tlsOn bool, headers map[string]string) *http.Cookie {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"token": master})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remoteAddr
		if host != "" {
			req.Host = host
		}
		if tlsOn {
			req.TLS = &tls.ConnectionState{}
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/login (%s) = %d: %s", remoteAddr, rec.Code, rec.Body.String())
		}
		c := findCookie(rec, wantCookie)
		if c == nil {
			t.Fatalf("POST /api/login (%s) missing cookie %s", remoteAddr, wantCookie)
		}
		return c
	}

	cases := []struct {
		name       string
		remoteAddr string
		host       string
		tlsOn      bool
		headers    map[string]string
		wantSecure bool
	}{
		{
			name:       "plain HTTP LAN IP direct access keeps Secure=false",
			remoteAddr: "192.168.1.50:54321",
			host:       "192.168.1.10:7788",
			wantSecure: false,
		},
		{
			name:       "plain HTTP loopback direct access keeps Secure=false",
			remoteAddr: "127.0.0.1:54321",
			host:       "127.0.0.1:7788",
			wantSecure: false,
		},
		{
			name:       "trusted loopback reverse proxy X-Forwarded-Proto=https sets Secure=true",
			remoteAddr: "127.0.0.1:43210",
			host:       "calico.internal.test",
			headers:    map[string]string{"X-Forwarded-Proto": "https"},
			wantSecure: true,
		},
		{
			name:       "trusted private LAN reverse proxy multi-hop X-Forwarded-Proto=https, http sets Secure=true",
			remoteAddr: "10.0.0.5:43210",
			host:       "calico.internal.test",
			headers:    map[string]string{"X-Forwarded-Proto": "https, http"},
			wantSecure: true,
		},
		{
			name:       "trusted CGNAT proxy RFC 7239 Forwarded proto=https sets Secure=true",
			remoteAddr: "100.64.0.12:43210",
			host:       "calico.mesh.test",
			headers:    map[string]string{"Forwarded": `for=100.64.0.2;proto="https";host=calico.mesh.test`},
			wantSecure: true,
		},
		{
			name:       "trusted reverse proxy X-Forwarded-Proto=http keeps Secure=false",
			remoteAddr: "127.0.0.1:43210",
			host:       "192.168.1.10:7788",
			headers:    map[string]string{"X-Forwarded-Proto": "http"},
			wantSecure: false,
		},
		{
			name:       "misconfigured proxy X-Forwarded-Proto=https with same-host plain-HTTP Origin keeps Secure=false",
			remoteAddr: "10.0.0.5:43210",
			host:       "192.168.1.10:7788",
			headers:    map[string]string{"X-Forwarded-Proto": "https", "Origin": "http://192.168.1.10:7788"},
			wantSecure: false,
		},
		{
			name:       "untrusted public IP spoofing X-Forwarded-Proto=https keeps Secure=false",
			remoteAddr: "198.51.100.20:12345",
			host:       "198.51.100.1:7788",
			headers:    map[string]string{"X-Forwarded-Proto": "https"},
			wantSecure: false,
		},
		{
			name:       "public proxy matching configured https publicURL sets Secure=true",
			remoteAddr: "198.51.100.20:12345",
			host:       "calico.example.com",
			headers:    map[string]string{"X-Forwarded-Proto": "https"},
			wantSecure: true,
		},
		{
			name:       "direct TLS always sets Secure=true",
			remoteAddr: "198.51.100.20:12345",
			host:       "198.51.100.1:7788",
			tlsOn:      true,
			wantSecure: true,
		},
	}

	for _, tc := range cases {
		c := doLogin(tc.remoteAddr, tc.host, tc.tlsOn, tc.headers)
		if c.Secure != tc.wantSecure {
			t.Fatalf("%s: cookie Secure = %v, want %v", tc.name, c.Secure, tc.wantSecure)
		}
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
			t.Fatalf("%s: unexpected cookie flags HttpOnly=%v SameSite=%v", tc.name, c.HttpOnly, c.SameSite)
		}
	}

	// Verify GET /api/session refresh and POST /api/logout honor the same proxy HTTPS Secure flag.
	sessReq := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	sessReq.RemoteAddr = "127.0.0.1:43210"
	sessReq.Host = "calico.example.com"
	sessReq.Header.Set("X-Forwarded-Proto", "https")
	sessReq.AddCookie(&http.Cookie{Name: wantCookie, Value: master})
	sessRec := httptest.NewRecorder()
	h.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("GET /api/session behind HTTPS proxy = %d", sessRec.Code)
	}
	if sc := findCookie(sessRec, wantCookie); sc == nil || !sc.Secure {
		t.Fatalf("GET /api/session behind HTTPS proxy must refresh with Secure=true, got %+v", sc)
	}

	outReq := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	outReq.RemoteAddr = "127.0.0.1:43210"
	outReq.Host = "calico.example.com"
	outReq.Header.Set("X-Forwarded-Proto", "https")
	outRec := httptest.NewRecorder()
	h.ServeHTTP(outRec, outReq)
	if oc := findCookie(outRec, wantCookie); oc == nil || !oc.Secure || oc.MaxAge >= 0 {
		t.Fatalf("POST /api/logout behind HTTPS proxy must clear with Secure=true, got %+v", oc)
	}
}

func TestAuthPersistenceFailureAndLoadErrorProtection(t *testing.T) {
	const master = "persist-master-secret"

	// 1. Fresh empty DB (sql.ErrNoRows) starts cleanly with loadErr == nil and persists normally.
	dbDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	auths := newAuth(db, master)
	if auths.loadErr != nil {
		t.Fatalf("fresh empty DB must not set loadErr, got %v", auths.loadErr)
	}
	srv := &Server{
		herdr: newHerdr(filepath.Join(dbDir, "missing.sock"), "hub", dbDir),
		token: master,
		home:  dbDir,
		auths: auths,
	}
	h := srv.Routes()

	// Seed one persisted browser device and one persisted machine device.
	bCode, _ := auths.newCode("browser")
	pairOK := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": bCode, "kind": "browser", "name": "Phone"}, "")
	if pairOK.Code != http.StatusOK {
		t.Fatalf("initial browser pair = %d: %s", pairOK.Code, pairOK.Body.String())
	}
	var seededBrowser struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(pairOK.Body.Bytes(), &seededBrowser)

	mCode, _ := auths.newCode("machine")
	pairMach := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": mCode, "kind": "machine", "name": "Laptop"}, "")
	if pairMach.Code != http.StatusOK {
		t.Fatalf("initial machine pair = %d: %s", pairMach.Code, pairMach.Body.String())
	}
	var seededMachine struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(pairMach.Body.Bytes(), &seededMachine)

	// 2. Transient DB write failure that recovers within retry backoff succeeds transparently!
	if _, err := db.Exec(`CREATE TABLE test_block_kv (flag INTEGER); INSERT INTO test_block_kv VALUES (1);
		CREATE TRIGGER test_kv_fail_update BEFORE UPDATE ON kv WHEN (SELECT COUNT(*) FROM test_block_kv) > 0
		BEGIN SELECT RAISE(ABORT, 'simulated transient write error'); END;`); err != nil {
		t.Fatalf("create transient failure trigger: %v", err)
	}
	dbUnlock, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open unlock conn: %v", err)
	}
	t.Cleanup(func() { dbUnlock.Close() })
	go func() {
		time.Sleep(35 * time.Millisecond)
		_, _ = dbUnlock.Exec(`DELETE FROM test_block_kv`)
	}()

	retryCode, _ := auths.newCode("browser")
	retryRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": retryCode, "kind": "browser", "name": "Tablet"}, "")
	if retryRec.Code != http.StatusOK {
		t.Fatalf("transient-failure pair should succeed after backoff retry, got %d: %s", retryRec.Code, retryRec.Body.String())
	}
	var retriedBrowser struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(retryRec.Body.Bytes(), &retriedBrowser)
	if _, err := db.Exec(`DROP TRIGGER test_kv_fail_update; DROP TABLE test_block_kv;`); err != nil {
		t.Fatalf("cleanup trigger: %v", err)
	}

	// Verify persisted snapshot contains all 3 devices.
	reloaded := newAuth(db, master)
	if len(reloaded.list()) != 3 {
		t.Fatalf("reloaded devices = %d, want 3", len(reloaded.list()))
	}

	// 3. Persistent Auth.save() failure MUST return 5xx (NEVER 200), set no cookie, roll back memory, and preserve pair code!
	if _, err := db.Exec(`CREATE TRIGGER test_kv_always_fail BEFORE UPDATE ON kv BEGIN SELECT RAISE(ABORT, 'disk full'); END;`); err != nil {
		t.Fatalf("create always-fail trigger: %v", err)
	}
	failCode, _ := auths.newCode("browser")
	failPairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": failCode, "kind": "browser", "name": "FailPhone"}, "")
	if failPairRec.Code < 500 || failPairRec.Code >= 600 {
		t.Fatalf("POST /api/pair on save() failure = %d, want 5xx (never 200): %s", failPairRec.Code, failPairRec.Body.String())
	}
	if findCookie(failPairRec, srv.cookieName()) != nil {
		t.Fatalf("POST /api/pair on save() failure must NOT set session cookie")
	}
	if len(auths.list()) != 3 {
		t.Fatalf("failed pair must roll back in-memory device, got %d devices", len(auths.list()))
	}
	if st := auths.pairCodeStatus(failCode); st.State != "active" {
		t.Fatalf("failed pair must restore pair code to active so retry works, got %q", st.State)
	}

	// nodeLocalSession on save() failure returns 5xx and rolls back minted device.
	failLocalRec := doJSONReq(t, h, http.MethodPost, "/api/node/local-session", nil, "Bearer "+seededMachine.Token)
	if failLocalRec.Code < 500 || failLocalRec.Code >= 600 {
		t.Fatalf("POST /api/node/local-session on save() failure = %d, want 5xx: %s", failLocalRec.Code, failLocalRec.Body.String())
	}
	if len(auths.list()) != 3 {
		t.Fatalf("failed nodeLocalSession must roll back in-memory device, got %d devices", len(auths.list()))
	}

	// deleteDevice on save() failure returns 5xx and keeps device in memory.
	failDelRec := doJSONReq(t, h, http.MethodPost, "/api/devices/"+seededBrowser.ID+"/delete", nil, "Bearer "+master)
	if failDelRec.Code < 500 || failDelRec.Code >= 600 {
		t.Fatalf("POST /api/devices/delete on save() failure = %d, want 5xx: %s", failDelRec.Code, failDelRec.Body.String())
	}
	if auths.get(seededBrowser.ID) == nil {
		t.Fatalf("failed deleteDevice must restore device in memory")
	}

	// renameDevice on save() failure returns 5xx and restores previous alias.
	failRenRec := doJSONReq(t, h, http.MethodPost, "/api/devices/"+seededBrowser.ID+"/rename", map[string]any{"alias": "NewAlias"}, "Bearer "+master)
	if failRenRec.Code < 500 || failRenRec.Code >= 600 {
		t.Fatalf("POST /api/devices/rename on save() failure = %d, want 5xx: %s", failRenRec.Code, failRenRec.Body.String())
	}
	if got := auths.get(seededBrowser.ID); got == nil || got.Alias != "" {
		t.Fatalf("failed renameDevice must restore previous alias, got %+v", got)
	}

	// Drop failure trigger -> previously unburned failCode can now pair cleanly and persist!
	if _, err := db.Exec(`DROP TRIGGER test_kv_always_fail;`); err != nil {
		t.Fatalf("drop always-fail trigger: %v", err)
	}
	recoverPairRec := doJSONReq(t, h, http.MethodPost, "/api/pair", map[string]any{"code": failCode, "kind": "browser", "name": "RecoveredPhone"}, "")
	if recoverPairRec.Code != http.StatusOK {
		t.Fatalf("retrying pair code after DB recovery = %d, want 200: %s", recoverPairRec.Code, recoverPairRec.Body.String())
	}
	if len(newAuth(db, master).list()) != 4 {
		t.Fatalf("expected 4 persisted devices after recovery, got %d", len(newAuth(db, master).list()))
	}

	// 4. newAuth() encountering a DB read error MUST record loadErr and refuse subsequent save() overwrites!
	closedDB, err := openDB(filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatalf("open closed.db: %v", err)
	}
	closedDB.Close()
	badReadAuth := newAuth(closedDB, master)
	if badReadAuth.loadErr == nil {
		t.Fatalf("newAuth on closed DB must record non-nil loadErr")
	}
	badCode, _ := badReadAuth.newCode("browser")
	if _, _, err := badReadAuth.redeemAndSave(badCode, "browser", "X", ""); err == nil {
		t.Fatalf("redeemAndSave after DB read error must fail instead of overwriting")
	}

	// 5. newAuth() encountering corrupted JSON in kv['devices'] MUST refuse save() so existing row is NEVER wiped!
	corruptDir := t.TempDir()
	corruptDB, err := openDB(filepath.Join(corruptDir, "corrupt.db"))
	if err != nil {
		t.Fatalf("open corrupt.db: %v", err)
	}
	t.Cleanup(func() { corruptDB.Close() })
	const rawCorrupt = `[{"id":"existing-phone","hash":"abc"` // truncated JSON
	if _, err := corruptDB.Exec(`INSERT INTO kv(k,v) VALUES('devices',?)`, rawCorrupt); err != nil {
		t.Fatalf("seed corrupt devices row: %v", err)
	}
	corruptAuth := newAuth(corruptDB, master)
	if corruptAuth.loadErr == nil {
		t.Fatalf("newAuth on corrupted kv['devices'] JSON must set loadErr")
	}
	corruptSrv := &Server{
		herdr: newHerdr(filepath.Join(corruptDir, "missing.sock"), "hub", corruptDir),
		token: master,
		home:  corruptDir,
		auths: corruptAuth,
	}
	cCode, _ := corruptAuth.newCode("browser")
	cRec := doJSONReq(t, corruptSrv.Routes(), http.MethodPost, "/api/pair", map[string]any{"code": cCode, "kind": "browser", "name": "NewBrowser"}, "")
	if cRec.Code < 500 || cRec.Code >= 600 {
		t.Fatalf("POST /api/pair on loadErr auth = %d, want 5xx", cRec.Code)
	}
	var afterRaw string
	if err := corruptDB.QueryRow(`SELECT v FROM kv WHERE k='devices'`).Scan(&afterRaw); err != nil {
		t.Fatalf("read kv['devices'] after blocked save: %v", err)
	}
	if afterRaw != rawCorrupt {
		t.Fatalf("kv['devices'] was overwritten after loadErr! got %q, want %q", afterRaw, rawCorrupt)
	}
}

func TestRestartAndInitialTokenReAuthOverDirtyCookies(t *testing.T) {
	t.Parallel()
	const master = "initial-master-token-987654"
	dbDir := t.TempDir()
	db, err := openDB(filepath.Join(dbDir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	makeServer := func() (*Server, http.Handler) {
		a := newAuth(db, master)
		if a.loadErr != nil {
			t.Fatalf("newAuth loadErr: %v", a.loadErr)
		}
		s := &Server{
			herdr: newHerdr(filepath.Join(dbDir, "missing.sock"), "hub", dbDir),
			token: master,
			home:  dbDir,
			auths: a,
		}
		return s, s.Routes()
	}

	// 1. Pair device before Hub restart and verify it persists cleanly across restart.
	s1, h1 := makeServer()
	cn := s1.cookieName()
	c1, _ := s1.auths.newCode("browser")
	p1 := doJSONReq(t, h1, http.MethodPost, "/api/pair", map[string]any{"code": c1, "kind": "browser", "name": "BrowserBeforeRestart"}, "")
	if p1.Code != http.StatusOK {
		t.Fatalf("pre-restart pair = %d: %s", p1.Code, p1.Body.String())
	}
	var dev1 struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(p1.Body.Bytes(), &dev1)
	dev1Cookie := findCookie(p1, cn)
	if dev1Cookie == nil {
		t.Fatalf("missing cookie after pre-restart pair")
	}

	// Simulate Hub restart reading the same SQLite DB.
	s2, h2 := makeServer()
	if r := doJSONReq(t, h2, http.MethodGet, "/api/session", nil, "", dev1Cookie); r.Code != http.StatusOK {
		t.Fatalf("paired browser cookie must survive Hub restart, got %d", r.Code)
	}

	// 2. Revoke dev1 so the browser now carries dirty/stale cookies (both scoped and legacy).
	if del := doJSONReq(t, h2, http.MethodPost, "/api/devices/"+dev1.ID+"/delete", nil, "Bearer "+master); del.Code != http.StatusOK {
		t.Fatalf("delete dev1 = %d", del.Code)
	}
	dirtyScoped := &http.Cookie{Name: cn, Value: dev1.Token}
	dirtyLegacy := &http.Cookie{Name: cookieName, Value: "stale-legacy-token"}
	if r := doJSONReq(t, h2, http.MethodGet, "/api/session", nil, "", dirtyScoped, dirtyLegacy); r.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie must fail session with 401, got %d", r.Code)
	}

	// 3. Re-authenticate with the initial master token while sending dirty cookies -> succeeds and cleanly overwrites cookie!
	reLogin := doJSONReq(t, h2, http.MethodPost, "/api/login", map[string]any{"token": master}, "", dirtyScoped, dirtyLegacy)
	if reLogin.Code != http.StatusOK {
		t.Fatalf("initial master token login with dirty cookies = %d: %s", reLogin.Code, reLogin.Body.String())
	}
	freshMasterCookie := findCookie(reLogin, cn)
	if freshMasterCookie == nil || freshMasterCookie.Value != master {
		t.Fatalf("expected fresh scoped master cookie overwriting dirty cookie, got %+v", freshMasterCookie)
	}
	// Session with both leftover dirty legacy cookie and freshly overwritten scoped cookie succeeds.
	if r := doJSONReq(t, h2, http.MethodGet, "/api/session", nil, "", dirtyLegacy, freshMasterCookie); r.Code != http.StatusOK {
		t.Fatalf("GET /api/session after initial token re-login = %d, want 200", r.Code)
	}

	// 4. Re-pair a new browser device while sending dirty cookies -> persists cleanly and survives another restart!
	c2, _ := s2.auths.newCode("browser")
	p2 := doJSONReq(t, h2, http.MethodPost, "/api/pair", map[string]any{"code": c2, "kind": "browser", "name": "BrowserRePaired"}, "", dirtyScoped, dirtyLegacy)
	if p2.Code != http.StatusOK {
		t.Fatalf("re-pair with dirty cookies = %d: %s", p2.Code, p2.Body.String())
	}
	rePairedCookie := findCookie(p2, cn)
	if rePairedCookie == nil || rePairedCookie.Value == dev1.Token {
		t.Fatalf("re-pair must issue fresh device cookie, got %+v", rePairedCookie)
	}

	// Simulate another Hub restart -> re-paired device is persisted on disk and authenticates cleanly.
	_, h3 := makeServer()
	if r := doJSONReq(t, h3, http.MethodGet, "/api/session", nil, "", dirtyLegacy, rePairedCookie); r.Code != http.StatusOK {
		t.Fatalf("re-paired device must survive subsequent Hub restart, got %d", r.Code)
	}
}

func TestWebRefreshLogoutHardeningContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	out, err := runNodeTest(t, filepath.Join("..", ".."), webRefreshLogoutHardeningScript)
	if err != nil {
		t.Fatalf("web refresh-logout hardening JS tests failed: %v\n%s", err, string(out))
	}
}

const webRefreshLogoutHardeningScript = `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");
process.on("unhandledRejection", () => {});

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function createHarness({ hostname = "192.168.1.10", origin = "http://192.168.1.10:7788" } = {}) {
  const bySel = new Map();
  function makeEl(id = "") {
    const listeners = new Map(), attrs = new Map();
    const el = {
      id, tagName: "DIV", nodeType: 1, value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false,
      className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
      childElementCount: 0, scrollTop: 0, scrollHeight: 400, clientHeight: 400,
      offsetParent: {}, isConnected: true, _qs: {}, _qsa: {},
      style: { setProperty() {}, getPropertyValue: () => "", removeProperty() {} },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener() {},
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        if (sel.startsWith("#")) return getEl(sel);
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains() { return false; },
      append(c) { el.children.push(c); el.childElementCount = el.children.length; },
      appendChild(c) { el.children.push(c); el.childElementCount = el.children.length; },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); el.childElementCount = el.children.length; },
      get firstChild() { return el.children[0] || null; },
      remove() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
      getBoundingClientRect() { return { top: 0, bottom: 20, left: 0, right: 100, width: 100, height: 20 }; },
    };
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    return el;
  }
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const storage = new Map();
  let fetchHandler = async () => mkJSON(200, { ok: true });
  let timerSeq = 1;
  const timers = new Map();

  function mkJSON(status, obj, hdrs = {}) {
    const lower = { "content-type": "application/json; charset=utf-8" };
    for (const [k, v] of Object.entries(hdrs)) lower[k.toLowerCase()] = v;
    const raw = JSON.stringify(obj);
    const makeObj = () => ({
      ok: status >= 200 && status < 300,
      status,
      statusText: status === 200 ? "OK" : "ERR",
      headers: { get: (k) => lower[String(k || "").toLowerCase()] ?? null },
      clone: () => makeObj(),
      text: async () => raw,
      json: async () => obj,
      blob: async () => new Blob([raw], { type: "image/png" }),
    });
    return makeObj();
  }
  function mkHTML(status, html, hdrs = {}) {
    const lower = { "content-type": "text/html; charset=utf-8" };
    for (const [k, v] of Object.entries(hdrs)) lower[k.toLowerCase()] = v;
    const makeObj = () => ({
      ok: status >= 200 && status < 300,
      status,
      statusText: status === 401 ? "Unauthorized" : status === 403 ? "Forbidden" : "ERR",
      headers: { get: (k) => lower[String(k || "").toLowerCase()] ?? null },
      clone: () => makeObj(),
      text: async () => html,
      json: async () => { throw new SyntaxError("Unexpected token <"); },
      blob: async () => new Blob([html], { type: "text/html" }),
    });
    return makeObj();
  }

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => { const e = makeEl(tag); if (tag === "section") bySel.set("#boot-offline", e); return e; },
    getElementById: (id) => bySel.get("#" + id) || null,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, TypeError, SyntaxError, Promise,
    URL, URLSearchParams, Object, Array, Number, String, Boolean, Blob, Uint8Array,
    TextEncoder, TextDecoder, atob, btoa, AbortController, AbortSignal, DOMException,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, ms }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval() {},
    queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin, host: origin.replace(/^https?:\/\//, ""), hostname, href: origin + "/#/calico", pathname: "/", search: "", reload() {} },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", userAgent: "Chrome/120", maxTouchPoints: 0, language: "zh-CN", languages: ["zh-CN"] },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: {} },
    crypto: { randomUUID: () => "hardening-uuid" },
    performance: { now: () => 1000 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
      get length() { return storage.size; },
      key: (i) => [...storage.keys()][i] ?? null,
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: (url, init) => fetchHandler(String(url), init || {}),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.URL.createObjectURL = () => "blob:mock-thumb";
  ctx.URL.revokeObjectURL = () => {};

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__H = {",
    "    api, authFetch, boot, login, pair, showLogin, restoreSessionState, isLocalAuth401, isCalicoLoginRevoked401, isLocalAuth403, authBackup,",
    "    loadThumb, observeThumbImg, fetchFile,",
    "    setCachePreAuth: (v) => { cachePreAuth = !!v; },",
    "    getState: () => ({ booted, cachePreAuth, offlineBootPending, sessionRecoverTimer, bootRetryTimer }),",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  return {
    H: ctx.__H,
    C: ctx.__calicoCache,
    getEl,
    storage: ctx.localStorage,
    timers,
    mkJSON,
    mkHTML,
    setFetch(fn) { fetchHandler = fn; },
    makeThumbImg(imgPath) {
      const btn = makeEl("thumb-btn");
      btn.classList.add("thumb");
      btn.dataset.img = imgPath;
      const img = makeEl("thumb-img");
      img.tagName = "IMG";
      img.parentElement = btn;
      return { btn, img };
    },
  };
}

(async () => {
  // ── 1. isLocalAuth401: HTML 401 & non-Calico JSON 401 MUST return false; Calico header/JSON returns true ──
  {
    const h = createHarness();
    const html401 = h.mkHTML(401, "<html><body>401 SSO Login Required</body></html>");
    const empty401 = { ok: false, status: 401, headers: { get: () => null }, text: async () => "", json: async () => ({}) };
    const gwJson401 = h.mkJSON(401, { message: "gateway token expired" });
    const calicoReq401 = h.mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
    const calicoRev401 = h.mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" });
    const headerlessJson401 = h.mkJSON(401, { error: "unauthorized" });

    assert.equal(h.H.isLocalAuth401(html401, {}), false, "HTML 401 without X-Calico-Auth must NOT be classified as Calico auth 401");
    assert.equal(h.H.isLocalAuth401(empty401, {}), false, "empty 401 without X-Calico-Auth must NOT be classified as Calico auth 401");
    assert.equal(h.H.isLocalAuth401(gwJson401, { message: "gateway token expired" }), false, "gateway JSON 401 must NOT be classified as Calico auth 401");
    assert.equal(h.H.isLocalAuth401(calicoReq401, { error: "unauthorized" }), true, "X-Calico-Auth: required must be recognized");
    assert.equal(h.H.isLocalAuth401(calicoRev401, { error: "invalid token" }), true, "X-Calico-Auth: revoked must be recognized");
    assert.equal(h.H.isLocalAuth401(headerlessJson401, { error: "unauthorized" }), false, "headerless JSON 401 without X-Calico-Auth must NOT be treated as Calico auth 401");
  }

  // ── 2. HTML 401 on /api/session and /api/login MUST preserve authBackup & NOT kick to #login ──
  {
    const h = createHarness();
    h.H.authBackup.set("saved-device-tok");

    // 2a. /api/session returns proxy HTML 401 -> api() does NOT clear authBackup or show #login
    h.setFetch(async (u) => {
      if (u === "/api/session") return h.mkHTML(401, "<html><body>Proxy 401</body></html>");
      throw new Error("unexpected fetch: " + u);
    });
    await assert.rejects(() => h.H.api("/api/session"));
    assert.equal(h.H.authBackup.get(), "saved-device-tok", "HTML 401 on /api/session must preserve authBackup");
    assert.equal(h.getEl("#login").hidden, true, "HTML 401 on /api/session must NOT show #login");

    // 2b. /api/session returns genuine Calico 401, but POST /api/login hits upstream proxy HTML 401 ->
    // restoreSessionState() MUST return "transient", preserve authBackup, schedule auto-recover, NOT show #login!
    h.setFetch(async (u) => {
      if (u === "/api/session") return h.mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
      if (u === "/api/login") return h.mkHTML(401, "<html><body>SSO Gateway 401</body></html>");
      throw new Error("unexpected fetch: " + u);
    });
    await assert.rejects(() => h.H.api("/api/session"));
    assert.equal(h.H.authBackup.get(), "saved-device-tok", "HTML 401 on /api/login must NOT clear authBackup");
    assert.equal(h.getEl("#login").hidden, true, "HTML 401 on /api/login must NOT show #login");
    assert.ok(h.H.getState().sessionRecoverTimer > 0, "transient proxy 401 schedules lightweight auto-recover");

    // 2c. POST /api/login returns upstream proxy 403 -> transient, authBackup preserved
    h.setFetch(async (u) => {
      if (u === "/api/login") return h.mkHTML(403, "<html><body>WAF 403</body></html>");
      throw new Error("unexpected fetch: " + u);
    });
    assert.equal(await h.H.restoreSessionState(), "transient", "proxy 403 on /api/login must be transient");
    assert.equal(h.H.authBackup.get(), "saved-device-tok", "proxy 403 on /api/login must preserve authBackup");

    // 2d. POST /api/login returns explicit Calico revoked 401 -> clears authBackup & shows #login!
    h.setFetch(async (u) => {
      if (u === "/api/session") return h.mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
      if (u === "/api/login") return h.mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" });
      throw new Error("unexpected fetch: " + u);
    });
    await assert.rejects(() => h.H.api("/api/session"), /unauthorized/);
    assert.equal(h.H.authBackup.get(), "", "explicit Calico 401 revocation must clear authBackup");
    assert.equal(h.getEl("#login").hidden, false, "explicit Calico 401 revocation must show #login");
  }

  // ── 3. localUIProxy 127.0.0.1 fallback: stale localStorage token -> /api/login 401 -> MUST fall back to /api/local-ui/restore ──
  {
    const h = createHarness({ hostname: "127.0.0.1", origin: "http://127.0.0.1:17788" });
    h.H.authBackup.set("stale-old-device-token");
    const calls = [];
    let cookieRestored = false;
    h.setFetch(async (u) => {
      calls.push(u);
      if (u === "/api/session") {
        return cookieRestored
          ? h.mkJSON(200, { ok: true })
          : h.mkJSON(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
      }
      if (u === "/api/login") {
        return h.mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" });
      }
      if (u === "/api/local-ui/restore") {
        cookieRestored = true;
        return h.mkJSON(200, { ok: true });
      }
      throw new Error("unexpected fetch: " + u);
    });
    const res = await h.H.api("/api/session");
    assert.deepEqual(res, { ok: true });
    assert.deepEqual(calls, ["/api/session", "/api/login", "/api/local-ui/restore", "/api/session"]);
    assert.equal(h.H.authBackup.get(), "", "stale token cleared while loopback restore succeeds");
    assert.equal(h.getEl("#login").hidden, true, "loopback fallback must keep user signed in without flashing #login");

    // Loopback /api/local-ui/restore returning 502 (hub down) -> transient, stays signed in!
    h.H.authBackup.set("stale-tok-2");
    h.setFetch(async (u) => {
      if (u === "/api/login") return h.mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" });
      if (u === "/api/local-ui/restore") return h.mkJSON(502, { error: "hub down" });
      throw new Error("unexpected fetch: " + u);
    });
    assert.equal(await h.H.restoreSessionState(), "transient", "loopback 502 must be transient");
    assert.equal(h.getEl("#login").hidden, true, "loopback 502 must NOT kick to #login");

    // Loopback /api/local-ui/restore returning Calico 401 revoked -> truly revoked!
    h.setFetch(async (u) => {
      if (u === "/api/local-ui/restore") return h.mkJSON(401, { error: "node revoked" }, { "X-Calico-Auth": "revoked" });
      throw new Error("unexpected fetch: " + u);
    });
    assert.equal(await h.H.restoreSessionState(), "revoked", "loopback explicit Calico 401 must be revoked");
  }

  // ── 4. authFetch() + cachePreAuth concurrent loadThumb -> /api/file & gateway 401/403 protection ──
  {
    const h = createHarness();
    h.H.authBackup.set("valid-tok-thumb");
    h.C.writeNow(
      { sup: { router: { status: "idle" }, entries: [{ id: "e1", role: "user", text: "hi" }], pending: [], pinned: [], workers: [] }, state: null },
      { origin: "http://192.168.1.10:7788", token: "valid-tok-thumb", storage: h.storage }
    );

    // 4a. During cachePreAuth=true, loadThumb & observeThumbImg must NOT issue /api/file requests!
    const fileCalls = [];
    h.setFetch(async (u) => {
      fileCalls.push(u);
      return h.mkHTML(401, "<html><body>Proxy 401</body></html>");
    });
    h.H.setCachePreAuth(true);
    const { btn, img } = h.makeThumbImg("/tmp/demo.png");
    h.H.observeThumbImg(img);
    await h.H.loadThumb(img);
    assert.equal(fileCalls.length, 0, "cachePreAuth must block premature /api/file thumbnail requests");
    assert.equal(btn.classList.contains("broken"), false, "blocked pre-auth thumb must not be marked broken");
    assert.equal(img.dataset.asked, undefined, "blocked pre-auth thumb must stay eligible for post-auth observe");

    // 4b. After cachePreAuth=false, gateway HTML 401 on /api/file via authFetch/fetchFile MUST NOT call showLogin() or wipe cache/authBackup!
    h.H.setCachePreAuth(false);
    await h.H.loadThumb(img);
    assert.equal(fileCalls.length, 1, "post-auth loadThumb issued /api/file");
    assert.equal(h.getEl("#login").hidden, true, "gateway HTML 401 on /api/file must NOT kick to #login");
    assert.equal(h.H.authBackup.get(), "valid-tok-thumb", "gateway HTML 401 on /api/file must preserve authBackup");
    assert.ok(h.C.read({ origin: "http://192.168.1.10:7788", token: "valid-tok-thumb", storage: h.storage }), "gateway HTML 401 on /api/file must preserve snapshot cache");

    // 4c. Gateway HTML 403 on authFetch must NOT wipe snapshot cache or kick to #login!
    h.setFetch(async () => h.mkHTML(403, "<html><body>Gateway 403</body></html>"));
    const res403 = await h.H.authFetch("/api/file?path=/tmp/demo.png");
    assert.equal(res403.status, 403);
    assert.equal(h.getEl("#login").hidden, true, "gateway HTML 403 on authFetch must NOT show #login");
    assert.ok(h.C.read({ origin: "http://192.168.1.10:7788", token: "valid-tok-thumb", storage: h.storage }), "gateway HTML 403 on authFetch must preserve snapshot cache");
  }

  // ── 5. Initial master token re-login cleanly overwrites stale authBackup even if an old restore is in flight ──
  {
    const h = createHarness();
    h.H.authBackup.set("old-revoked-device-tok");
    let resolveOldLogin;
    h.setFetch(async (u, init) => {
      if (u === "/api/login") {
        const body = JSON.parse(init.body || "{}");
        if (body.token === "old-revoked-device-tok") {
          return new Promise((resolve) => { resolveOldLogin = resolve; });
        }
        if (body.token === "initial-master-tok") {
          return h.mkJSON(200, { ok: true });
        }
      }
      if (u === "/api/session") return h.mkJSON(200, { ok: true });
      return h.mkJSON(200, { ok: true });
    });

    // Start background restore with stale token, then immediately re-login with initial master token.
    const oldRestoreP = h.H.restoreSessionState();
    await h.H.login("initial-master-tok");
    assert.equal(h.H.authBackup.get(), "initial-master-tok", "login() with initial master token must overwrite stale authBackup");

    // Old in-flight restore finishes with 401 revoked -> MUST NOT clobber the fresh initial-master-tok!
    resolveOldLogin(h.mkJSON(401, { error: "invalid token" }, { "X-Calico-Auth": "revoked" }));
    await oldRestoreP;
    assert.equal(h.H.authBackup.get(), "initial-master-tok", "stale in-flight restore must NEVER wipe fresh master token");
  }

  console.log("OK: web refresh-logout hardening contracts passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
