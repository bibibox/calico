package calico

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/bibibox/calico/web"
)

func TestCustomCSSRouteMissingFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{
		token:   "secret-token",
		home:    t.TempDir(),
		dataDir: dir,
		web:     web.FS,
	}
	h := srv.Routes()

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/custom.css", nil)
		// Deliberately unauthenticated: static stylesheets must load before login.
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s /custom.css (missing) status = %d, want 200", method, rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("%s /custom.css (missing) body len = %d, want 0", method, rec.Body.Len())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
			t.Fatalf("%s /custom.css Content-Type = %q, want %q", method, ct, "text/css; charset=utf-8")
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s /custom.css Cache-Control = %q, want no-store", method, cc)
		}
		if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
			t.Fatalf("%s /custom.css X-Content-Type-Options = %q, want nosniff", method, nosniff)
		}
	}
}

func TestCustomCSSRouteServesAndReloads(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cssPath := filepath.Join(dir, "custom.css")
	initial := ":root { --accent: #7c3aed; --bg: #faf9f6; }\n"
	if err := os.WriteFile(cssPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial custom.css: %v", err)
	}

	srv := &Server{
		token:   "secret-token",
		home:    t.TempDir(),
		dataDir: dir,
		web:     web.FS,
	}
	h := srv.Routes()

	// 1. Existing file served with exact body and required headers.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /custom.css status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != initial {
		t.Fatalf("GET /custom.css body = %q, want %q", got, initial)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("GET /custom.css Content-Type = %q, want %q", ct, "text/css; charset=utf-8")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /custom.css Cache-Control = %q, want no-store", cc)
	}
	if cl := rec.Header().Get("Content-Length"); cl != strconv.Itoa(len(initial)) {
		t.Fatalf("GET /custom.css Content-Length = %q, want %d", cl, len(initial))
	}

	// 2. HEAD returns matching headers and empty body.
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/custom.css", nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /custom.css = (%d, len=%d), want (200, 0)", headRec.Code, headRec.Body.Len())
	}
	if cl := headRec.Header().Get("Content-Length"); cl != strconv.Itoa(len(initial)) {
		t.Fatalf("HEAD /custom.css Content-Length = %q, want %d", cl, len(initial))
	}

	// 3. Updating file takes effect immediately without restarting hub.
	updated := ":root { --accent: #0f766e; }\n"
	if err := os.WriteFile(cssPath, []byte(updated), 0o600); err != nil {
		t.Fatalf("update custom.css: %v", err)
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if rec2.Code != http.StatusOK || rec2.Body.String() != updated {
		t.Fatalf("GET /custom.css after edit = (%d, %q), want (200, %q)", rec2.Code, rec2.Body.String(), updated)
	}

	// 4. Removing file degrades cleanly back to 200 empty body.
	if err := os.Remove(cssPath); err != nil {
		t.Fatalf("remove custom.css: %v", err)
	}
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if rec3.Code != http.StatusOK || rec3.Body.Len() != 0 {
		t.Fatalf("GET /custom.css after delete = (%d, len=%d), want (200, 0)", rec3.Code, rec3.Body.Len())
	}

	// 5. Symlink to a valid stylesheet works; broken symlink & directory return 200 empty.
	target := filepath.Join(t.TempDir(), "theme.css")
	symCSS := ":root { --fg: #222; }\n"
	if err := os.WriteFile(target, []byte(symCSS), 0o600); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}
	if err := os.Symlink(target, cssPath); err != nil {
		t.Fatalf("symlink custom.css: %v", err)
	}
	recSym := httptest.NewRecorder()
	h.ServeHTTP(recSym, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if recSym.Code != http.StatusOK || recSym.Body.String() != symCSS {
		t.Fatalf("GET /custom.css via symlink = (%d, %q), want (200, %q)", recSym.Code, recSym.Body.String(), symCSS)
	}
	_ = os.Remove(target)
	recBroken := httptest.NewRecorder()
	h.ServeHTTP(recBroken, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if recBroken.Code != http.StatusOK || recBroken.Body.Len() != 0 {
		t.Fatalf("GET /custom.css broken symlink = (%d, len=%d), want (200, 0)", recBroken.Code, recBroken.Body.Len())
	}
	_ = os.Remove(cssPath)
	if err := os.Mkdir(cssPath, 0o700); err != nil {
		t.Fatalf("mkdir custom.css: %v", err)
	}
	recDir := httptest.NewRecorder()
	h.ServeHTTP(recDir, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if recDir.Code != http.StatusOK || recDir.Body.Len() != 0 {
		t.Fatalf("GET /custom.css when dir = (%d, len=%d), want (200, 0)", recDir.Code, recDir.Body.Len())
	}

	// 6. Non-GET/HEAD methods are rejected.
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/custom.css", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /custom.css status = %d, want 405", postRec.Code)
	}
}

func TestCustomCSSRouteSizeLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cssPath := filepath.Join(dir, "custom.css")

	srv := &Server{
		token:   "secret-token",
		home:    t.TempDir(),
		dataDir: dir,
	}
	h := srv.Routes()

	// Exact 1 MiB limit is allowed.
	exact := bytes.Repeat([]byte("a"), maxCustomCSSBytes)
	if err := os.WriteFile(cssPath, exact, 0o600); err != nil {
		t.Fatalf("write 1 MiB custom.css: %v", err)
	}
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if okRec.Code != http.StatusOK {
		t.Fatalf("GET /custom.css (1 MiB) status = %d, want 200", okRec.Code)
	}
	if okRec.Body.Len() != maxCustomCSSBytes {
		t.Fatalf("GET /custom.css (1 MiB) body len = %d, want %d", okRec.Body.Len(), maxCustomCSSBytes)
	}
	if cc := okRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /custom.css (1 MiB) Cache-Control = %q, want no-store", cc)
	}

	// 1 MiB + 1 byte is rejected with 413 and does not leak the oversized payload.
	over := bytes.Repeat([]byte("b"), maxCustomCSSBytes+1)
	if err := os.WriteFile(cssPath, over, 0o600); err != nil {
		t.Fatalf("write oversized custom.css: %v", err)
	}
	overRec := httptest.NewRecorder()
	h.ServeHTTP(overRec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
	if overRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("GET /custom.css (>1 MiB) status = %d, want 413", overRec.Code)
	}
	if ct := overRec.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("GET /custom.css (>1 MiB) Content-Type = %q, want text/css; charset=utf-8", ct)
	}
	if cc := overRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /custom.css (>1 MiB) Cache-Control = %q, want no-store", cc)
	}
	if overRec.Body.Len() >= maxCustomCSSBytes {
		t.Fatalf("GET /custom.css (>1 MiB) echoed oversized body: len=%d", overRec.Body.Len())
	}
}

func TestCustomCSSDataDirResolution(t *testing.T) {
	// Not parallel: uses t.Setenv("CALICO_HOME", ...).
	t.Run("super_dir", func(t *testing.T) {
		supDir := t.TempDir()
		want := ":root { --accent: #111111; }\n"
		if err := os.WriteFile(filepath.Join(supDir, "custom.css"), []byte(want), 0o600); err != nil {
			t.Fatalf("write supDir custom.css: %v", err)
		}
		srv := &Server{
			home: t.TempDir(),
			sup:  &Super{dir: supDir},
		}
		rec := httptest.NewRecorder()
		srv.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("super dir custom.css = (%d, %q), want (200, %q)", rec.Code, rec.Body.String(), want)
		}
	})

	t.Run("calico_home_env", func(t *testing.T) {
		envDir := t.TempDir()
		want := ":root { --accent: #2563eb; }\n"
		if err := os.WriteFile(filepath.Join(envDir, "custom.css"), []byte(want), 0o600); err != nil {
			t.Fatalf("write CALICO_HOME custom.css: %v", err)
		}
		t.Setenv("CALICO_HOME", envDir)
		srv := &Server{home: t.TempDir()}
		rec := httptest.NewRecorder()
		srv.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("CALICO_HOME custom.css = (%d, %q), want (200, %q)", rec.Code, rec.Body.String(), want)
		}
	})

	t.Run("default_home_dot_calico", func(t *testing.T) {
		t.Setenv("CALICO_HOME", "")
		home := t.TempDir()
		dotCalico := filepath.Join(home, ".calico")
		if err := os.MkdirAll(dotCalico, 0o700); err != nil {
			t.Fatalf("mkdir .calico: %v", err)
		}
		want := ":root { --accent: #15803d; }\n"
		if err := os.WriteFile(filepath.Join(dotCalico, "custom.css"), []byte(want), 0o600); err != nil {
			t.Fatalf("write ~/.calico/custom.css: %v", err)
		}
		srv := &Server{home: home}
		rec := httptest.NewRecorder()
		srv.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/custom.css", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("~/.calico/custom.css = (%d, %q), want (200, %q)", rec.Code, rec.Body.String(), want)
		}
	})
}

func TestCustomCSSFrontendContract(t *testing.T) {
	t.Parallel()

	// The page links /custom.css only while there is one, last in its head, and says so by another ETag: no restart.
	dir := t.TempDir()
	h := (&Server{token: "secret-token", home: t.TempDir(), dataDir: dir, web: web.FS}).Routes()
	get := func(gz bool, etag string) (*httptest.ResponseRecorder, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if gz {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		body := io.Reader(rec.Body)
		if rec.Header().Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(rec.Body)
			if err != nil {
				t.Fatal(err)
			}
			body = zr
		}
		b, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		return rec, string(b)
	}
	const link = `<link rel="stylesheet" href="/custom.css">`
	for _, gz := range []bool{false, true} {
		os.Remove(filepath.Join(dir, "custom.css"))
		plain, html := get(gz, "")
		if plain.Code != 200 || strings.Contains(html, "custom.css") || !strings.Contains(html, "</html>") {
			t.Fatalf("gzip=%v without custom.css: %d, linked=%v", gz, plain.Code, strings.Contains(html, "custom.css"))
		}
		if err := os.WriteFile(filepath.Join(dir, "custom.css"), []byte("body{color:red}"), 0o600); err != nil {
			t.Fatal(err)
		}
		tag := plain.Header().Get("ETag")
		linked, html2 := get(gz, tag)
		app, custom, head := strings.Index(html2, `href="/app.css`), strings.Index(html2, link), strings.Index(html2, "</head>")
		if linked.Code != 200 || linked.Header().Get("ETag") == tag || app < 0 || custom < app || head != custom+len(link)+1 {
			t.Fatalf("gzip=%v with custom.css: %d ETag %q (was %q), app.css at %d, custom.css at %d, </head> at %d", gz, linked.Code, linked.Header().Get("ETag"), tag, app, custom, head)
		}
		if strings.Replace(html2, link+"\n", "", 1) != html {
			t.Fatalf("gzip=%v: the link is not the only difference", gz)
		}
		if ct := linked.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("gzip=%v Content-Type = %q", gz, ct)
		}
		if again, _ := get(gz, linked.Header().Get("ETag")); again.Code != http.StatusNotModified {
			t.Fatalf("gzip=%v unchanged: %d, want 304", gz, again.Code)
		}
	}
}
