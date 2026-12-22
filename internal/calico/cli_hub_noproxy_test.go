package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewHubHTTPClientDisablesProxy(t *testing.T) {
	t.Parallel()

	c := newHubHTTPClient(12 * time.Second)
	if c.Timeout != 12*time.Second {
		t.Fatalf("Timeout = %v, want 12s", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("Transport = %T, want non-nil *http.Transport", c.Transport)
	}
	if tr.Proxy != nil {
		t.Fatalf("newHubHTTPClient Transport.Proxy must be nil to bypass HTTP_PROXY/HTTPS_PROXY")
	}

	cZero := newHubHTTPClient(0)
	if cZero.Timeout != 0 {
		t.Fatalf("zero-timeout client Timeout = %v, want 0", cZero.Timeout)
	}

	// External update transport must keep proxy support intact.
	updTr := newUpdateTransport(false)
	if updTr.Proxy == nil {
		t.Fatalf("newUpdateTransport(false) must keep Proxy enabled for external downloads")
	}
}

func dialableNonLoopbackHubURL(t *testing.T, handler http.Handler) (hubURL string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen 0.0.0.0:0: %v", err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)

	port := ln.Addr().(*net.TCPAddr).Port
	candidates := []string{fmt.Sprintf("0.0.0.0:%d", port)}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP != nil {
				if ip4 := ipnet.IP.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsUnspecified() {
					candidates = append(candidates, net.JoinHostPort(ip4.String(), fmt.Sprintf("%d", port)))
				}
			}
		}
	}
	for _, addr := range candidates {
		conn, err := net.DialTimeout("tcp4", addr, time.Second)
		if err == nil {
			conn.Close()
			return "http://" + addr, func() { srv.Close() }
		}
	}
	srv.Close()
	t.Skip("no dialable non-loopback IPv4 address available in this environment")
	return "", func() {}
}

func writeTestHubTarget(t *testing.T, dir, baseURL, tok string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "addr"), []byte(baseURL+"\n"), 0o600); err != nil {
		t.Fatalf("write addr: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(tok+"\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
}

func TestCLIHubCallsBypassProxySubprocess(t *testing.T) {
	const (
		childEnv      = "CALICO_TEST_CLI_NOPROXY_CHILD"
		childHubEnv   = "CALICO_TEST_CLI_NOPROXY_HUB"
		childTokenEnv = "CALICO_TEST_CLI_NOPROXY_TOKEN"
		childProxyEnv = "CALICO_TEST_CLI_NOPROXY_PROXY"
	)

	if os.Getenv(childEnv) == "1" {
		hubURL := os.Getenv(childHubEnv)
		tok := os.Getenv(childTokenEnv)
		proxyURL := os.Getenv(childProxyEnv)

		// 1) All direct CLI / Hub helpers must hit Hub directly with zero proxy hits.
		got, err := cliCallWithTimeout(http.MethodGet, "/api/ping", nil, 5*time.Second)
		if err != nil {
			t.Fatalf("cliCallWithTimeout failed under HTTP_PROXY/HTTPS_PROXY: %v", err)
		}
		if !strings.Contains(string(got), `"via":"hub"`) {
			t.Fatalf("cliCallWithTimeout body = %q, want hub JSON", string(got))
		}

		got, err = cliCallWithErrorCode(http.MethodPost, "/api/approval/consume", map[string]any{"token": "apv_ok"})
		if err != nil {
			t.Fatalf("cliCallWithErrorCode failed under HTTP_PROXY/HTTPS_PROXY: %v", err)
		}
		if !strings.Contains(string(got), `"token":"apv_ok"`) {
			t.Fatalf("cliCallWithErrorCode body = %q, want consume receipt", string(got))
		}

		raw, _, err := cliRawCall(http.MethodGet, "/api/memory/export", nil, "")
		if err != nil {
			t.Fatalf("cliRawCall failed under HTTP_PROXY/HTTPS_PROXY: %v", err)
		}
		if string(raw) != "zip-bytes" {
			t.Fatalf("cliRawCall body = %q, want zip-bytes", string(raw))
		}

		verRaw, status, err := cliHubRequest(context.Background(), hubURL, tok, http.MethodGet, "/api/version", 5*time.Second)
		if err != nil || status != http.StatusOK || !strings.Contains(string(verRaw), `"v0.4.9-test"`) {
			t.Fatalf("cliHubRequest = (%q, %d, %v), want 200 v0.4.9-test", string(verRaw), status, err)
		}

		target, err := url.Parse(hubURL)
		if err != nil {
			t.Fatalf("parse hubURL: %v", err)
		}
		lp := newLocalUIProxy(hubURL, tok, "", target)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:17788/api/ping", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		lp.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"via":"hub"`) {
			t.Fatalf("localUIProxy = (%d, %q), want 200 hub JSON", rec.Code, rec.Body.String())
		}

		// 2) Verify proxy is genuinely active in this fresh child process:
		// a default http.Client without Proxy:nil gets intercepted with 403 HTML,
		// and HTTPS_PROXY also resolves for an HTTPS Hub URL.
		httpsReq, err := http.NewRequest(http.MethodGet, "https://10.0.0.1:7788/api/ping", nil)
		if err != nil {
			t.Fatalf("new https req: %v", err)
		}
		gotProxy, err := http.ProxyFromEnvironment(httpsReq)
		if err != nil || gotProxy == nil || gotProxy.String() != proxyURL {
			t.Fatalf("http.ProxyFromEnvironment(https) = (%v, %v), want %q", gotProxy, err, proxyURL)
		}

		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(hubURL + "/api/control-check")
		if err != nil {
			t.Fatalf("control default http.Client failed unexpectedly: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "403 Forbidden") {
			t.Fatalf("control default http.Client = (%d, %q), want 403 HTML from test proxy", resp.StatusCode, string(body))
		}
		return
	}

	var cliProxyHits atomic.Int32
	var controlProxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/control-check") {
			controlProxyHits.Add(1)
		} else {
			cliProxyHits.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Server", "test-egress-proxy")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, "<!DOCTYPE html><html><head><title>403 Forbidden</title></head><body><h1>403 Forbidden</h1></body></html>")
	}))
	defer proxySrv.Close()

	const tok = "test-hub-token"
	var hubHits atomic.Int32
	hubURL, closeHub := dialableNonLoopbackHubURL(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		hubHits.Add(1)
		switch r.URL.Path {
		case "/api/ping":
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "via": "hub"})
		case "/api/approval/consume":
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": "apv_ok"})
		case "/api/memory/export":
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, "zip-bytes")
		case "/api/version":
			writeJSON(w, http.StatusOK, map[string]any{"version": "v0.4.9-test"})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	}))
	defer closeHub()

	dir := t.TempDir()
	writeTestHubTarget(t, dir, hubURL, tok)

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCLIHubCallsBypassProxySubprocess$", "-test.v")
	env := make([]string, 0, len(os.Environ())+10)
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "HTTP_PROXY=") ||
			strings.HasPrefix(upper, "HTTPS_PROXY=") ||
			strings.HasPrefix(upper, "ALL_PROXY=") ||
			strings.HasPrefix(upper, "NO_PROXY=") ||
			strings.HasPrefix(upper, "CALICO_HOME=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		childEnv+"=1",
		childHubEnv+"="+hubURL,
		childTokenEnv+"="+tok,
		childProxyEnv+"="+proxySrv.URL,
		"CALICO_HOME="+dir,
		"HTTP_PROXY="+proxySrv.URL,
		"HTTPS_PROXY="+proxySrv.URL,
		"http_proxy="+proxySrv.URL,
		"https_proxy="+proxySrv.URL,
		"NO_PROXY=",
		"no_proxy=",
	)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, string(out))
	}
	if got := cliProxyHits.Load(); got != 0 {
		t.Fatalf("proxy received %d CLI/Hub requests, want 0", got)
	}
	if got := controlProxyHits.Load(); got != 1 {
		t.Fatalf("control default client proxy hits = %d, want 1 (proxy must be active in test)", got)
	}
	if got := hubHits.Load(); got != 5 {
		t.Fatalf("hub direct hits = %d, want 5", got)
	}
}

func TestCLIHubCallsBypassProxyInProcess(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, "<html><body>403 Forbidden</body></html>")
	}))
	defer proxySrv.Close()

	const tok = "inproc-token"
	hubURL, closeHub := dialableNonLoopbackHubURL(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": r.URL.Path})
	}))
	defer closeHub()

	dir := t.TempDir()
	writeTestHubTarget(t, dir, hubURL, tok)

	t.Setenv("CALICO_HOME", dir)
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("https_proxy", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	b1, err := cliCallWithTimeout(http.MethodGet, "/api/super/list", nil, 5*time.Second)
	if err != nil {
		t.Fatalf("cliCallWithTimeout: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b1, &m); err != nil || m["ok"] != true {
		t.Fatalf("unexpected cliCallWithTimeout response: %s (%v)", string(b1), err)
	}

	b2, err := cliCallWithErrorCode(http.MethodPost, "/api/approval/consume", map[string]any{"token": "apv_test"})
	if err != nil {
		t.Fatalf("cliCallWithErrorCode: %v", err)
	}
	if !strings.Contains(string(b2), `"/api/approval/consume"`) {
		t.Fatalf("unexpected cliCallWithErrorCode response: %s", string(b2))
	}

	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("proxy hits = %d, want 0", got)
	}
}

func TestCLIHubHTMLAndNonJSONErrors(t *testing.T) {
	const tok = "err-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html-403":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Server", "nginx")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "<html><head><title>403 Forbidden</title></head><body><center><h1>403 Forbidden</h1></center></body></html>")
		case "/html-502-no-ct":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "<!DOCTYPE html><html><body><h1>502 Bad Gateway</h1></body></html>")
		case "/json-err":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "worker not found"})
		case "/json-code-err":
			writeJSON(w, http.StatusForbidden, map[string]any{"code": "payload_mismatch", "error": "digest differs"})
		case "/empty-500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/plain-404":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, "route not found\n")
		default:
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeTestHubTarget(t, dir, srv.URL, tok)
	t.Setenv("CALICO_HOME", dir)

	t.Run("cliCallWithTimeout_html_403", func(t *testing.T) {
		_, err := cliCallWithTimeout(http.MethodGet, "/html-403", nil, 5*time.Second)
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		for _, want := range []string{"403", "HTML", "Server: nginx"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("error = %q, want substring %q", msg, want)
			}
		}
		for _, forbid := range []string{"<html>", "<h1>", "<body>"} {
			if strings.Contains(msg, forbid) {
				t.Fatalf("error leaked raw HTML %q: %q", forbid, msg)
			}
		}
	})

	t.Run("cliCallWithTimeout_html_502_sniffed", func(t *testing.T) {
		_, err := cliCallWithTimeout(http.MethodGet, "/html-502-no-ct", nil, 5*time.Second)
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "502") || !strings.Contains(msg, "HTML") {
			t.Fatalf("error = %q, want concise 502 HTML hint", msg)
		}
		if strings.Contains(msg, "<!DOCTYPE") || strings.Contains(msg, "<h1>") {
			t.Fatalf("error leaked raw HTML: %q", msg)
		}
	})

	t.Run("cliCallWithTimeout_json_and_plain_and_empty", func(t *testing.T) {
		if _, err := cliCallWithTimeout(http.MethodGet, "/json-err", nil, 5*time.Second); err == nil || err.Error() != "worker not found" {
			t.Fatalf("json-err = %v, want worker not found", err)
		}
		if _, err := cliCallWithTimeout(http.MethodGet, "/plain-404", nil, 5*time.Second); err == nil || err.Error() != "route not found" {
			t.Fatalf("plain-404 = %v, want route not found", err)
		}
		if _, err := cliCallWithTimeout(http.MethodGet, "/empty-500", nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "500") {
			t.Fatalf("empty-500 = %v, want HTTP 500 status", err)
		}
	})

	t.Run("cliCallWithErrorCode_html_and_json", func(t *testing.T) {
		_, err := cliCallWithErrorCode(http.MethodPost, "/html-403", map[string]any{"token": "x"})
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		for _, want := range []string{"unexpected HTTP status 403 from Hub", "HTML", "Server: nginx"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("cliCallWithErrorCode html error = %q, want substring %q", msg, want)
			}
		}
		if strings.Contains(msg, "<html>") {
			t.Fatalf("cliCallWithErrorCode leaked raw HTML: %q", msg)
		}

		_, err = cliCallWithErrorCode(http.MethodPost, "/json-code-err", map[string]any{"token": "x"})
		if err == nil || err.Error() != "payload_mismatch: digest differs" {
			t.Fatalf("cliCallWithErrorCode json error = %v, want payload_mismatch: digest differs", err)
		}
	})

	t.Run("cliRawCall_and_cliHubRequest_html_502", func(t *testing.T) {
		_, _, err := cliRawCall(http.MethodGet, "/html-502-no-ct", nil, "")
		if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "HTML") || strings.Contains(err.Error(), "<html>") {
			t.Fatalf("cliRawCall html error = %v, want concise 502 HTML hint", err)
		}
		_, code, err := cliHubRequest(context.Background(), srv.URL, tok, http.MethodGet, "/html-403", 5*time.Second)
		if code != http.StatusForbidden || err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "HTML") || strings.Contains(err.Error(), "<html>") {
			t.Fatalf("cliHubRequest html error = (%d, %v), want 403 concise HTML hint", code, err)
		}
	})

	// Ensure errors.Is/As compatibility isn't disrupted by nil response edge case.
	if err := cliHubResponseError(nil, []byte(`{"error":"boom"}`)); err == nil || !errors.Is(err, err) || err.Error() != "boom" {
		t.Fatalf("cliHubResponseError(nil, json) = %v, want boom", err)
	}
}
