package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// writeFixture creates dirs and a file with the given body, failing the test on error.
func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fileRequest builds a GET /api/file request carrying the direct (missed) path
// plus the relative-path context the web app appends for repo-relative clicks.
func fileRequest(directPath, cwd, rel string) *http.Request {
	target := "/api/file?path=" + url.QueryEscape(directPath)
	if cwd != "" {
		target += "&cwd=" + url.QueryEscape(cwd)
	}
	if rel != "" {
		target += "&rel=" + url.QueryEscape(rel)
	}
	return httptest.NewRequest(http.MethodGet, target, nil)
}

func decodeResolvedHeader(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	v := rec.Header().Get("X-Calico-Resolved-Path")
	if v == "" {
		return ""
	}
	dec, err := url.PathUnescape(v)
	if err != nil {
		t.Fatalf("X-Calico-Resolved-Path not path-escaped: %q (%v)", v, err)
	}
	return dec
}

func TestSanitizeSubdirRel(t *testing.T) {
	t.Parallel()
	ok := []string{"web/app.js", "a/b/c.md", "README.md", "pkg/mod/x.go"}
	for _, rel := range ok {
		if got, valid := sanitizeSubdirRel(rel); !valid || got != rel {
			t.Fatalf("sanitizeSubdirRel(%q) = %q, %v; want %q, true", rel, got, valid, rel)
		}
	}
	bad := []string{
		"",
		"  ",
		"/etc/passwd",
		"~/.ssh/id_rsa",
		"../etc/passwd",
		"web/../../etc/passwd",
		"web\\app.js",
		"web/app\x00.js",
		"web/app\n.js",
		".",
		"..",
		"web/../..",
	}
	for _, rel := range bad {
		if _, valid := sanitizeSubdirRel(rel); valid {
			t.Fatalf("sanitizeSubdirRel(%q) must be rejected", rel)
		}
	}
}

// TestFileSubdirResolveUniqueHit covers the multi-repo workspace fix: the
// direct join <cwd>/<rel> misses, but exactly one immediate non-hidden
// subdirectory contains <rel>; the server serves that real file and announces
// it via X-Calico-Resolved-Path while X-File-Path reports the tilde real path.
func TestFileSubdirResolveUniqueHit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	workspace := filepath.Join(root, "agent-workspace")
	realFile := filepath.Join(workspace, "calico", "web", "app.js")
	const marker = "// CALICO_SUBDIR_RESOLVE_FIXTURE unique-hit\n"
	writeFixture(t, realFile, marker)
	// A non-directory entry and an unrelated top-level file must not matter.
	writeFixture(t, filepath.Join(workspace, "README.md"), "# workspace\n")

	srv := &Server{home: root}
	directMiss := filepath.Join(workspace, "web", "app.js")
	rec := httptest.NewRecorder()
	srv.readFile(rec, fileRequest(directMiss, workspace, "web/app.js"))

	if rec.Code != http.StatusOK {
		t.Fatalf("unique hit status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), marker) {
		t.Fatalf("body does not contain fixture marker: %q", rec.Body.String())
	}
	if got := decodeResolvedHeader(t, rec); got != realFile {
		t.Fatalf("X-Calico-Resolved-Path = %q, want %q", got, realFile)
	}
	if got := rec.Header().Get("X-File-Path"); url.PathEscape("~/agent-workspace/calico/web/app.js") != got {
		dec, _ := url.PathUnescape(got)
		t.Fatalf("X-File-Path = %q (decoded %q), want ~/agent-workspace/calico/web/app.js", got, dec)
	}
	if kind := rec.Header().Get("X-File-Kind"); kind != "text" {
		t.Fatalf("X-File-Kind = %q, want text", kind)
	}
}

// TestFileSubdirResolveAmbiguousNoGuess: when the same relative path exists in
// more than one immediate subdirectory (dot-directories excluded), the server
// must answer 404 with every candidate and never pick one.
func TestFileSubdirResolveAmbiguousNoGuess(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	workspace := filepath.Join(root, "agent-workspace")
	const rel = "web/ambiguous.js"
	writeFixture(t, filepath.Join(workspace, "repo-a", rel), "// CALICO_AMBIGUOUS_A\n")
	writeFixture(t, filepath.Join(workspace, "repo-b", rel), "// CALICO_AMBIGUOUS_B\n")
	// Hidden repository must be skipped by the one-level non-hidden scan.
	writeFixture(t, filepath.Join(workspace, ".hidden-repo", rel), "// CALICO_AMBIGUOUS_HIDDEN\n")
	// A symlink-to-directory (if the platform permits) must not be scanned as a dir.
	linkDir := filepath.Join(workspace, "link-repo")
	if err := os.Symlink(filepath.Join(workspace, "repo-a"), linkDir); err != nil {
		t.Logf("symlink fixture skipped: %v", err)
	}

	srv := &Server{home: root}
	directMiss := filepath.Join(workspace, rel)
	rec := httptest.NewRecorder()
	srv.readFile(rec, fileRequest(directMiss, workspace, rel))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("ambiguous status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Calico-Resolved-Path") != "" {
		t.Fatalf("ambiguous response must not set X-Calico-Resolved-Path, got %q", rec.Header().Get("X-Calico-Resolved-Path"))
	}
	var body struct {
		Error      string   `json:"error"`
		Candidates []string `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("404 body is not JSON: %v (%s)", err, rec.Body.String())
	}
	if body.Error == "" {
		t.Fatal("ambiguous 404 must carry an error message")
	}
	if len(body.Candidates) != 2 {
		t.Fatalf("candidates = %v, want exactly 2 non-hidden hits", body.Candidates)
	}
	joined := strings.Join(body.Candidates, "\n")
	if !strings.Contains(joined, "repo-a") || !strings.Contains(joined, "repo-b") {
		t.Fatalf("candidates must list repo-a and repo-b: %v", body.Candidates)
	}
	if strings.Contains(joined, ".hidden-repo") {
		t.Fatalf("hidden subdirectory must be excluded from candidates: %v", body.Candidates)
	}
	if strings.Contains(joined, "link-repo") {
		t.Fatalf("symlinked directory must not be treated as a scan target: %v", body.Candidates)
	}
}

// TestFileSubdirResolveTraversalRejected ensures malicious relative contexts
// never drive the fallback: traversal, absolute/home paths, backslashes and
// NUL/control bytes fall through to the ordinary 404 with no candidates and no
// file contents.
func TestFileSubdirResolveTraversalRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	workspace := filepath.Join(root, "agent-workspace")
	writeFixture(t, filepath.Join(workspace, "calico", "web", "app.js"), "// real fixture\n")
	// A sentinel outside the workspace that a traversal bug could expose.
	secret := filepath.Join(root, "secret.txt")
	writeFixture(t, secret, "CALICO_SECRET_SENTINEL\n")

	srv := &Server{home: root}
	directMiss := filepath.Join(workspace, "web", "app.js")
	malicious := []string{
		"../../../../" + filepath.Base(secret),
		"../secret.txt",
		"/etc/passwd",
		"~/.ssh/id_rsa",
		"web\\..\\..\\secret.txt",
		"web/app\x00.js",
	}
	for _, rel := range malicious {
		rec := httptest.NewRecorder()
		srv.readFile(rec, fileRequest(directMiss, workspace, rel))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("rel=%q status = %d, want 404", rel, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "CALICO_SECRET_SENTINEL") ||
			strings.Contains(rec.Body.String(), "root:") {
			t.Fatalf("rel=%q response leaked protected content: %s", rel, rec.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if _, ok := body["candidates"]; ok {
			t.Fatalf("rel=%q rejected context must not return candidates: %s", rel, rec.Body.String())
		}
		if rec.Header().Get("X-Calico-Resolved-Path") != "" {
			t.Fatalf("rel=%q must not resolve via fallback", rel)
		}
	}

	// A request with no relative context keeps the legacy plain 404 behavior.
	rec := httptest.NewRecorder()
	srv.readFile(rec, fileRequest(directMiss, "", ""))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("no-context miss status = %d, want 404", rec.Code)
	}
}

// TestFileSubdirResolveRemoteNode verifies the rel-context contract survives
// the hub -> node path: an explicit machine=mac request is reverse-proxied
// with cwd/rel intact and the node applies the same one-level resolution,
// returning the resolved header through the hub. It also exercises the
// implicit cross-machine HTML helper's query suffix and header allowlist.
func TestFileSubdirResolveRemoteNode(t *testing.T) {
	t.Parallel()
	hubHome := t.TempDir()
	nodeHome := t.TempDir()

	nodeWS := filepath.Join(nodeHome, "agent-workspace")
	nodeApp := filepath.Join(nodeWS, "calico", "web", "app.js")
	const appMarker = "// CALICO_REMOTE_SUBDIR_APP_FIXTURE\n"
	writeFixture(t, nodeApp, appMarker)
	nodeHTML := filepath.Join(nodeWS, "calico", "web", "page.html")
	const htmlMarker = "<!doctype html><title>Calico Remote Subdir</title><div>CALICO_REMOTE_SUBDIR_HTML_FIXTURE</div>"
	writeFixture(t, nodeHTML, htmlMarker)

	nodeSrv := &Server{home: nodeHome, node: true, web: fstest.MapFS{}}
	nodeHTTP := httptest.NewServer(nodeSrv.NodeRoutes())
	defer nodeHTTP.Close()
	nodeURL, _ := url.Parse(nodeHTTP.URL)

	var capturedHelperURL string
	herdr := newHerdr(filepath.Join(hubHome, "missing.sock"), "hub", hubHome)
	herdr.attach(&Machine{
		ID:     "mac",
		Name:   "mac",
		Home:   nodeHome,
		Online: true,
		client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.HasPrefix(req.URL.Path, "/api/file") && req.URL.Query().Get("as") == "html" {
					capturedHelperURL = req.URL.String()
				}
				cp := req.Clone(req.Context())
				cp.URL.Scheme = nodeURL.Scheme
				cp.URL.Host = nodeURL.Host
				cp.RequestURI = ""
				return http.DefaultTransport.RoundTrip(cp)
			}),
		},
	})

	hubSrv := &Server{
		herdr: herdr,
		token: "secret-tok",
		home:  hubHome,
		web:   fstest.MapFS{"index.html": {Data: []byte("ok")}, "app.js": {Data: []byte("")}, "app.css": {Data: []byte("")}},
	}
	handler := hubSrv.Routes()

	authedGet := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: "secret-tok"})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1) Explicit machine=mac routed proxy preserves cwd/rel; node resolves.
	directMiss := filepath.Join(nodeWS, "web", "app.js")
	target := "/api/file?path=" + url.QueryEscape(directMiss) +
		"&machine=mac&cwd=" + url.QueryEscape(nodeWS) + "&rel=" + url.QueryEscape("web/app.js")
	rec := authedGet(target)
	if rec.Code != http.StatusOK {
		t.Fatalf("routed remote unique hit status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), appMarker) {
		t.Fatalf("routed remote body missing marker: %q", rec.Body.String())
	}
	if got := decodeResolvedHeader(t, rec); got != nodeApp {
		t.Fatalf("routed remote X-Calico-Resolved-Path = %q, want %q", got, nodeApp)
	}

	// 2) Implicit hub->node HTML helper appends the cwd/rel suffix and copies
	//    the resolved header back through its allowlist.
	htmlMiss := filepath.Join(nodeWS, "web", "page.html")
	helperReq := httptest.NewRequest(http.MethodGet,
		"/api/file?as=html&path="+url.QueryEscape(htmlMiss)+
			"&cwd="+url.QueryEscape(nodeWS)+"&rel="+url.QueryEscape("web/page.html"), nil)
	helperRec := httptest.NewRecorder()
	if !hubSrv.tryRemoteHTMLFile(helperRec, helperReq, htmlMiss) {
		t.Fatal("tryRemoteHTMLFile must handle the online node response")
	}
	if helperRec.Code != http.StatusOK {
		t.Fatalf("implicit HTML helper status = %d: %s", helperRec.Code, helperRec.Body.String())
	}
	if !strings.Contains(helperRec.Body.String(), htmlMarker) {
		t.Fatalf("implicit HTML helper body missing marker: %q", helperRec.Body.String())
	}
	if got := decodeResolvedHeader(t, helperRec); got != nodeHTML {
		t.Fatalf("implicit HTML helper X-Calico-Resolved-Path = %q, want %q", got, nodeHTML)
	}
	if capturedHelperURL == "" {
		t.Fatal("roundTrip transport did not observe the helper request")
	}
	if !strings.Contains(capturedHelperURL, "cwd=") ||
		!strings.Contains(capturedHelperURL, "rel="+url.QueryEscape("web/page.html")) {
		t.Fatalf("helper upstream URL missing rel context suffix: %s", capturedHelperURL)
	}
}
