package calico

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// appProxyTo is the app's page proxy in front of a hub at addr, up or not.
func appProxyTo(t *testing.T, addr string) *httptest.Server {
	t.Helper()
	target, err := url.Parse("http://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	ui := httptest.NewServer(newLocalUIProxy(target.String(), "machine-tok", "", target))
	t.Cleanup(ui.Close)
	return ui
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// A hub on its way back up answers what was asked meanwhile, a message too: nothing of it had been sent.
func TestLocalUIRidesOutHubRestart(t *testing.T) {
	addr := freeAddr(t)
	ui := appProxyTo(t, addr)
	time.AfterFunc(300*time.Millisecond, func() {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Errorf("hub back on %s: %v", addr, err)
			return
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) })}
		t.Cleanup(func() { srv.Close() })
		go srv.Serve(ln)
	})
	got := make(chan string, 2)
	ask := func(method, body string) {
		req, _ := http.NewRequest(method, ui.URL+"/api/x", strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			got <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		got <- resp.Status + " " + string(b)
	}
	go ask("GET", "")
	go ask("POST", "hi")
	seen := map[string]bool{<-got: true, <-got: true}
	if !seen["200 OK "] || !seen["200 OK hi"] {
		t.Fatalf("answers = %v", seen)
	}
}

// Dropped once it was sent, a read is asked again and a message never is; only one refused outright is known not to
// have reached the hub.
func TestLocalUIHubUnreachable(t *testing.T) {
	var asked, drops atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) <= drops.Load() {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Write([]byte("ok"))
	}))
	defer hub.Close()
	addr := strings.TrimPrefix(hub.URL, "http://")

	ask := func(ui *httptest.Server, method, path string) (*http.Response, map[string]string) {
		t.Helper()
		var body io.Reader
		if method == "POST" {
			body = strings.NewReader("{}")
		}
		req, _ := http.NewRequest(method, ui.URL+path, body)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(raw), "dial tcp") || strings.Contains(string(raw), "EOF") {
			t.Fatalf("%s %s tells of its insides: %s", method, path, raw)
		}
		var out map[string]string
		json.Unmarshal(raw, &out)
		return resp, out
	}

	for _, tc := range []struct {
		method string
		drops  int32
		status int
		asked  int32
	}{
		{"GET", 2, 200, 3},
		{"GET", 9, 502, 3},
		{"POST", 1, 502, 1},
	} {
		asked.Store(0)
		drops.Store(tc.drops)
		resp, out := ask(appProxyTo(t, addr), tc.method, "/api/x")
		if resp.StatusCode != tc.status || asked.Load() != tc.asked {
			t.Fatalf("%s dropped %d times = %d after %d asks", tc.method, tc.drops, resp.StatusCode, asked.Load())
		}
		if tc.status == 502 && (out["code"] != "hub_unreachable" || out["delivery"] != "") {
			t.Fatalf("%s dropped: %v", tc.method, out)
		}
	}

	away := appProxyTo(t, freeAddr(t))
	start := time.Now()
	resp, out := ask(away, "POST", "/api/x")
	if resp.StatusCode != 502 || out["code"] != "hub_unreachable" || out["delivery"] != "rejected" {
		t.Fatalf("refused: %d %v", resp.StatusCode, out)
	}
	if took := time.Since(start); took < 2*time.Second || took > 10*time.Second {
		t.Fatalf("told after %v", took)
	}
	if resp, _ := ask(away, "GET", "/"); resp.StatusCode != 502 || resp.Header.Get("Refresh") == "" {
		t.Fatalf("a page opened meanwhile = %d, Refresh %q", resp.StatusCode, resp.Header.Get("Refresh"))
	}
}
