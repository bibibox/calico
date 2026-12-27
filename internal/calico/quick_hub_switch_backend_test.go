package calico

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bibibox/calico/web"
)

func TestDynamicManifestWebAppNames(t *testing.T) {
	t.Parallel()

	// Unit-level table check on hubManifestNames helper.
	cases := []struct {
		alias     string
		wantName  string
		wantShort string
	}{
		{"", "Calico", "Calico"},
		{"   \t\n ", "Calico", "Calico"},
		{"Calico", "Calico", "Calico"},
		{"calico", "Calico", "Calico"},
		{"CALICO", "Calico", "Calico"},
		{"devbox", "Calico · devbox", "Calico · devbox"},
		{"家里Mac", "Calico · 家里Mac", "Calico · 家里Mac"},
		{"云端开发机", "Calico · 云端开发机", "Calico · 云端开发机"},
		{"Calico · lab", "Calico · lab", "Calico · lab"},
		{"Calico - studio", "Calico - studio", "Calico - studio"},
		{"production-workstation-01", "Calico · production-workstation-01", "Calico · produc…"},
		{"超长别名测试开发环境一号机", "Calico · 超长别名测试开发环境一号机", "Calico · 超长别名测试…"},
	}
	for _, tc := range cases {
		gotName, gotShort := hubManifestNames(tc.alias)
		if gotName != tc.wantName || gotShort != tc.wantShort {
			t.Errorf("hubManifestNames(%q) = (%q, %q), want (%q, %q)", tc.alias, gotName, gotShort, tc.wantName, tc.wantShort)
		}
		if utf8.RuneCountInString(gotShort) > 16 {
			t.Errorf("hubManifestNames(%q) short_name %q exceeds 16 runes", tc.alias, gotShort)
		}
	}

	// End-to-end HTTP test with real Server + Herdr alias transitions.
	dir := t.TempDir()
	herdr := newHerdr(filepath.Join(dir, "no.sock"), "raw-os-hostname", dir)
	srv := &Server{
		token:   "test-master-tok",
		home:    dir,
		dataDir: dir,
		herdr:   herdr,
		web:     web.FS,
	}
	h := srv.Routes()

	fetchManifest := func(t *testing.T, path string, gzipReq bool, ifNoneMatch string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if gzipReq {
			req.Header.Set("Accept-Encoding", "gzip")
		} else {
			req.Header.Set("Accept-Encoding", "identity")
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			return rec, nil
		}
		raw := rec.Body.Bytes()
		if rec.Header().Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("gunzip manifest: %v", err)
			}
			raw, err = io.ReadAll(zr)
			_ = zr.Close()
			if err != nil {
				t.Fatalf("read gunzipped manifest: %v", err)
			}
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("invalid manifest JSON: %v\nbody=%s", err, string(raw))
		}
		return rec, doc
	}

	// 1) No explicit alias -> stays "Calico" (must NOT leak raw OS hostname).
	rec0, doc0 := fetchManifest(t, "/manifest.webmanifest", false, "")
	if rec0.Code != http.StatusOK {
		t.Fatalf("no-alias GET /manifest.webmanifest = %d, want 200", rec0.Code)
	}
	if doc0["name"] != "Calico" || doc0["short_name"] != "Calico" {
		t.Fatalf("no-alias manifest names = (%v, %v), want (Calico, Calico)", doc0["name"], doc0["short_name"])
	}
	if ct := rec0.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("Content-Type = %q, want application/manifest+json", ct)
	}
	if cc := rec0.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("manifest Cache-Control = %q, want no-cache", cc)
	}
	etag0 := rec0.Header().Get("ETag")

	// Even with ?v=<buildHash>, manifest must remain no-cache so runtime renames propagate.
	recV, _ := fetchManifest(t, "/manifest.webmanifest?v="+web.AssetBuildHash(web.FS), false, "")
	if cc := recV.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("versioned manifest Cache-Control = %q, want no-cache", cc)
	}

	// 2) Alias duplicating "Calico" stays unchanged.
	herdr.SetMachineAlias("", "  calico  ")
	_, docDup := fetchManifest(t, "/manifest.webmanifest", false, "")
	if docDup["name"] != "Calico" || docDup["short_name"] != "Calico" {
		t.Fatalf("duplicate-Calico alias produced (%v, %v)", docDup["name"], docDup["short_name"])
	}

	// 3) Explicit alias with quotes / special chars -> dynamic valid JSON, ETag + 304 + HEAD.
	herdr.SetMachineAlias("", `dev "box" \ 家里`)
	recAliased, docAliased := fetchManifest(t, "/manifest.webmanifest", false, "")
	if docAliased["name"] != `Calico · dev "box" \ 家里` {
		t.Fatalf("aliased name = %v", docAliased["name"])
	}
	gotShort, _ := docAliased["short_name"].(string)
	if !strings.HasPrefix(gotShort, "Calico · ") || utf8.RuneCountInString(gotShort) > 16 {
		t.Fatalf("aliased short_name = %q, want Calico · prefix & <=16 runes", gotShort)
	}
	if docAliased["display"] != "standalone" || docAliased["icons"] == nil {
		t.Fatalf("aliased manifest dropped static fields: %+v", docAliased)
	}
	if cc := recAliased.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("aliased Cache-Control = %q, want no-cache", cc)
	}
	if ct := recAliased.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("aliased Content-Type = %q, want application/manifest+json", ct)
	}
	etagAliased := recAliased.Header().Get("ETag")
	if etagAliased == "" || etagAliased == etag0 {
		t.Fatalf("aliased ETag %q should differ from base ETag %q", etagAliased, etag0)
	}

	// 304 Not Modified on matching ETag.
	rec304, _ := fetchManifest(t, "/manifest.webmanifest", false, etagAliased)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", rec304.Code)
	}

	// Gzipped dynamic manifest uses distinct -gz ETag, Vary: Accept-Encoding, and smaller wire size.
	recGz, docGz := fetchManifest(t, "/manifest.webmanifest", true, "")
	if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzipped aliased manifest status=%d encoding=%q", recGz.Code, recGz.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(recGz.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("gzipped aliased manifest missing Vary: Accept-Encoding")
	}
	etagGz := recGz.Header().Get("ETag")
	if etagGz == "" || !strings.HasSuffix(etagGz, `-gz"`) || etagGz == etagAliased {
		t.Fatalf("gzipped aliased ETag = %q (raw=%q)", etagGz, etagAliased)
	}
	if docGz["name"] != docAliased["name"] || recGz.Body.Len() >= recAliased.Body.Len() {
		t.Fatalf("gzipped aliased manifest mismatch or not smaller: gz=%d raw=%d", recGz.Body.Len(), recAliased.Body.Len())
	}
	if recGz304, _ := fetchManifest(t, "/manifest.webmanifest", true, etagGz); recGz304.Code != http.StatusNotModified {
		t.Fatalf("gzipped If-None-Match status = %d, want 304", recGz304.Code)
	}

	// HEAD returns headers with empty body.
	headReq := httptest.NewRequest(http.MethodHead, "/manifest.webmanifest", nil)
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("ETag") != etagAliased {
		t.Fatalf("HEAD /manifest.webmanifest = %d body=%d etag=%q", headRec.Code, headRec.Body.Len(), headRec.Header().Get("ETag"))
	}

	// 4) Clearing alias immediately restores original static manifest ("Calico").
	herdr.SetMachineAlias("", "")
	recReset, docReset := fetchManifest(t, "/manifest.webmanifest", false, "")
	if docReset["name"] != "Calico" || docReset["short_name"] != "Calico" || recReset.Header().Get("ETag") != etag0 {
		t.Fatalf("cleared alias manifest = (%v, %v, %q), want (Calico, Calico, %q)", docReset["name"], docReset["short_name"], recReset.Header().Get("ETag"), etag0)
	}
}

func TestRegisterHubEndpointSecurityAndUpsert(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	auths := newAuth(nil, "master-secret-token")
	// Mint a paired browser token and a paired machine token to verify authorization boundaries.
	bCode, _ := auths.newCode("browser")
	_, browserTok, err := auths.redeem(bCode, "browser", "hub peer-a", "")
	if err != nil {
		t.Fatalf("redeem browser: %v", err)
	}
	mCode, _ := auths.newCode("machine")
	_, machineTok, err := auths.redeem(mCode, "machine", "node-1", "linux")
	if err != nil {
		t.Fatalf("redeem machine: %v", err)
	}

	srv := &Server{
		token:   "master-secret-token",
		home:    dir,
		dataDir: dir,
		auths:   auths,
		web:     web.FS,
	}
	h := srv.Routes()

	// Seed an existing unrelated hub C so we verify atomic preservation & zero token leakage.
	if err := saveHubs(srv.hubsPath(), []remoteHub{
		{Key: "hc0001", Name: "hub-c", URL: "https://hub-c.example.com", Token: "secret-c-token"},
	}); err != nil {
		t.Fatalf("seed hubs.json: %v", err)
	}

	doReg := func(body string, authHeader, origin, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/hubs/register", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if host != "" {
			req.Host = host
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1) Auth enforcement: unauthenticated and machine tokens are rejected.
	if rec := doReg(`{"name":"hub-a","url":"https://hub-a.example.com","token":"tok-a-1"}`, "", "", "hub-b.example.com"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/hubs/register = %d, want 401", rec.Code)
	}
	if rec := doReg(`{"name":"hub-a","url":"https://hub-a.example.com","token":"tok-a-1"}`, "Bearer "+machineTok, "", "hub-b.example.com"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("machine-token POST /api/hubs/register = %d, want 401", rec.Code)
	}

	// 2) CORS preflight matches existing /api/ CORS policy (no credentials allowed).
	optReq := httptest.NewRequest(http.MethodOptions, "/api/hubs/register", nil)
	optReq.Host = "hub-b.example.com"
	optReq.Header.Set("Origin", "https://hub-a.example.com")
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS /api/hubs/register = %d, want 204", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "https://hub-a.example.com" {
		t.Fatalf("ACAO = %q, want https://hub-a.example.com", got)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("must not set Access-Control-Allow-Credentials, got %q", got)
	}

	// 3) Cross-origin Bearer browser token registers hub A atomically without leaking any tokens.
	rec1 := doReg(`{"name":"  hub-a\n","url":"https://hub-a.example.com/","token":"tok-a-1"}`, "Bearer "+browserTok, "https://hub-a.example.com", "hub-b.example.com")
	if rec1.Code != http.StatusOK {
		t.Fatalf("register hub-a = %d: %s", rec1.Code, rec1.Body.String())
	}
	if strings.Contains(rec1.Body.String(), "tok-a-1") || strings.Contains(rec1.Body.String(), "secret-c-token") {
		t.Fatalf("register response must never echo tokens: %s", rec1.Body.String())
	}
	var resp1 struct {
		OK      bool `json:"ok"`
		Existed bool `json:"existed"`
		Hub     struct {
			Key  string `json:"key"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"hub"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil || !resp1.OK || resp1.Existed || resp1.Hub.Key == "" || resp1.Hub.Name != "hub-a" || resp1.Hub.URL != "https://hub-a.example.com" {
		t.Fatalf("unexpected register response: %s", rec1.Body.String())
	}

	// Verify hub-c was preserved alongside hub-a.
	saved := loadHubs(srv.hubsPath())
	if len(saved) != 2 || saved[0].Key != "hc0001" || saved[0].Token != "secret-c-token" || saved[1].Key != resp1.Hub.Key || saved[1].Token != "tok-a-1" {
		t.Fatalf("hubs.json after register = %+v", saved)
	}

	// 4) Re-registering same URL (case/slash normalized) updates in place preserving key.
	rec2 := doReg(`{"name":"hub-a-renamed","url":"HTTPS://HUB-A.EXAMPLE.COM","token":"tok-a-2"}`, "Bearer "+browserTok, "https://hub-a.example.com", "hub-b.example.com")
	if rec2.Code != http.StatusOK {
		t.Fatalf("re-register hub-a = %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 struct {
		OK      bool `json:"ok"`
		Existed bool `json:"existed"`
		Hub     struct {
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"hub"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil || !resp2.OK || !resp2.Existed || resp2.Hub.Key != resp1.Hub.Key || resp2.Hub.Name != "hub-a-renamed" {
		t.Fatalf("unexpected upsert response: %s", rec2.Body.String())
	}
	saved2 := loadHubs(srv.hubsPath())
	if len(saved2) != 2 || saved2[1].Token != "tok-a-2" || saved2[1].Name != "hub-a-renamed" {
		t.Fatalf("hubs.json after upsert = %+v", saved2)
	}

	// 5) Security validations: reject bad schemes, credentials in URL, query/fragment, self-loop, empty token.
	badBodies := []struct {
		desc string
		body string
	}{
		{"javascript scheme", `{"name":"x","url":"javascript:alert(1)","token":"t"}`},
		{"data scheme", `{"name":"x","url":"data:text/html,hi","token":"t"}`},
		{"file scheme", `{"name":"x","url":"file:///etc/passwd","token":"t"}`},
		{"embedded userinfo", `{"name":"x","url":"https://user:pass@hub-a.example.com","token":"t"}`},
		{"query param", `{"name":"x","url":"https://hub-a.example.com/?pair=SECRET","token":"t"}`},
		{"fragment", `{"name":"x","url":"https://hub-a.example.com/#x","token":"t"}`},
		{"self registration", `{"name":"self","url":"https://hub-b.example.com","token":"t"}`},
		{"empty token", `{"name":"x","url":"https://hub-x.example.com","token":"   "}`},
	}
	for _, tc := range badBodies {
		if rec := doReg(tc.body, "Bearer "+browserTok, "https://hub-a.example.com", "hub-b.example.com"); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: POST /api/hubs/register = %d, want 400 (body=%s)", tc.desc, rec.Code, rec.Body.String())
		}
	}
}

// Hubs behind one proxy share its host, each under its own path: only this one's own address is itself.
func TestRegisterHubUnderAPath(t *testing.T) {
	reg := func(host, prefix, u string, public ...string) bool {
		target, ok := validHTTPBaseURL(u)
		if !ok {
			t.Fatalf("bad url %s", u)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/hubs/register", nil)
		r.Host = host
		if prefix != "" {
			r.Header.Set("X-Forwarded-Prefix", prefix)
		}
		return (&Server{publicURLs: public}).isSelfHubURL(r, target)
	}
	for _, tc := range []struct {
		host, prefix, url string
		public            []string
		self              bool
	}{
		{"gw.example.com", "/hub-b", "https://gw.example.com/hub-b", nil, true},
		{"gw.example.com", "/hub-b/, /x", "https://GW.example.com/hub-b/", nil, true},
		{"gw.example.com", "/hub-b", "https://gw.example.com/hub-a", nil, false},
		{"gw.example.com", "/hub-b", "https://gw.example.com", nil, false},
		{"gw.example.com", "", "https://gw.example.com/hub-b", []string{"https://gw.example.com/hub-b"}, true},
		{"127.0.0.1:7788", "", "https://gw.example.com/hub-b/", []string{"https://gw.example.com/hub-b"}, true},
		{"gw.example.com", "", "https://gw.example.com/hub-a", []string{"https://gw.example.com/hub-b"}, false},
		{"gw.example.com", "", "https://gw.example.com", []string{"https://gw.example.com/hub-b"}, false},
		{"hub.example.com", "", "https://hub.example.com/", nil, true},
		{"hub.example.com", "", "https://hub.example.com/hub-a", nil, false},
		{"hub.example.com", "", "https://other.example.com", nil, false},
	} {
		if got := reg(tc.host, tc.prefix, tc.url, tc.public...); got != tc.self {
			t.Errorf("host %s prefix %q public %v: %s is itself = %v", tc.host, tc.prefix, tc.public, tc.url, got)
		}
	}
}
