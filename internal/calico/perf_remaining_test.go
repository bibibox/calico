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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bibibox/calico/web"
)

func TestAPIGzipMiddlewareJSONSSEAndGuards(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		token:   "test-tok",
		home:    home,
		dataDir: dataDir,
		web:     web.FS,
	}
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	srv.sup = sp

	// Seed realistic super entries so /api/super exceeds the 256B gzip threshold significantly.
	sp.mu.Lock()
	for i := 0; i < 20; i++ {
		sp.addEntryLocked("calico", mainThread, strings.Repeat("Structured response line for compression check. ", 8), "", "")
	}
	sp.mu.Unlock()

	h := srv.Routes()

	// 1) GET /api/super with Accept-Encoding: gzip -> compressed + weak ETag + Vary + lossless body.
	reqPlain := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqPlain.Header.Set("Authorization", "Bearer test-tok")
	recPlain := httptest.NewRecorder()
	h.ServeHTTP(recPlain, reqPlain)
	if recPlain.Code != http.StatusOK {
		t.Fatalf("plain GET /api/super status=%d", recPlain.Code)
	}
	if ce := recPlain.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("plain request unexpectedly compressed: %q", ce)
	}
	strongETag := recPlain.Header().Get("ETag")
	if !strings.HasPrefix(strongETag, `"`) {
		t.Fatalf("plain ETag = %q, want strong quoted ETag", strongETag)
	}
	plainBody := recPlain.Body.Bytes()

	reqGz := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqGz.Header.Set("Authorization", "Bearer test-tok")
	reqGz.Header.Set("Accept-Encoding", "gzip, deflate")
	recGz := httptest.NewRecorder()
	h.ServeHTTP(recGz, reqGz)
	if recGz.Code != http.StatusOK {
		t.Fatalf("gzip GET /api/super status=%d", recGz.Code)
	}
	if ce := recGz.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", ce)
	}
	if vary := recGz.Header().Get("Vary"); !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", vary)
	}
	weakETag := recGz.Header().Get("ETag")
	if weakETag != "W/"+strongETag {
		t.Fatalf("gzip ETag = %q, want %q", weakETag, "W/"+strongETag)
	}
	zr, err := gzip.NewReader(bytes.NewReader(recGz.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	gunzipped, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	if !bytes.Equal(gunzipped, plainBody) {
		t.Fatalf("gunzipped /api/super mismatch: got %d bytes, want %d bytes", len(gunzipped), len(plainBody))
	}
	if recGz.Body.Len() >= len(plainBody)/2 {
		t.Fatalf("expected >50%% gzip reduction on /api/super: raw=%d gz=%d", len(plainBody), recGz.Body.Len())
	}
	t.Logf("/api/super payload: raw=%d B -> gzip=%d B (%.1f%% reduction)",
		len(plainBody), recGz.Body.Len(), 100*(1-float64(recGz.Body.Len())/float64(len(plainBody))))

	// 2) Conditional 304 matches both weak ETag (W/"...") and strong ETag.
	for _, inm := range []string{weakETag, strongETag} {
		req304 := httptest.NewRequest(http.MethodGet, "/api/super", nil)
		req304.Header.Set("Authorization", "Bearer test-tok")
		req304.Header.Set("Accept-Encoding", "gzip")
		req304.Header.Set("If-None-Match", inm)
		rec304 := httptest.NewRecorder()
		h.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
			t.Fatalf("GET /api/super If-None-Match=%q -> status=%d bodyLen=%d, want 304 empty", inm, rec304.Code, rec304.Body.Len())
		}
	}

	// 3) Small JSON (<256B, e.g. /api/session) stays uncompressed.
	reqSmall := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	reqSmall.Header.Set("Authorization", "Bearer test-tok")
	reqSmall.Header.Set("Accept-Encoding", "gzip")
	recSmall := httptest.NewRecorder()
	h.ServeHTTP(recSmall, reqSmall)
	if recSmall.Code != http.StatusOK || recSmall.Header().Get("Content-Encoding") != "" {
		t.Fatalf("small /api/session should not be gzipped: code=%d ce=%q", recSmall.Code, recSmall.Header().Get("Content-Encoding"))
	}

	// 4) Non-compressible binary, Range, HEAD, Upgrade, and no-transform pass through untouched.
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/test-bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(bytes.Repeat([]byte("A"), 2048))
		case "/api/test-notransform":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-transform")
			_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("x", 1024) + `"}`))
		case "/api/test-json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("y", 1024) + `"}`))
		}
	})
	wrapped := apiGzip(inner)
	for _, tc := range []struct {
		name   string
		method string
		path   string
		hdrs   map[string]string
		wantCE string
	}{
		{"binary", http.MethodGet, "/api/test-bin", map[string]string{"Accept-Encoding": "gzip"}, ""},
		{"no-transform", http.MethodGet, "/api/test-notransform", map[string]string{"Accept-Encoding": "gzip"}, ""},
		{"head", http.MethodHead, "/api/test-json", map[string]string{"Accept-Encoding": "gzip"}, ""},
		{"range", http.MethodGet, "/api/test-json", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-100"}, ""},
		{"upgrade", http.MethodGet, "/api/test-json", map[string]string{"Accept-Encoding": "gzip", "Upgrade": "calico-node"}, ""},
		{"q0", http.MethodGet, "/api/test-json", map[string]string{"Accept-Encoding": "gzip;q=0"}, ""},
		{"eligible", http.MethodGet, "/api/test-json", map[string]string{"Accept-Encoding": "gzip"}, "gzip"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		for k, v := range tc.hdrs {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Encoding"); got != tc.wantCE {
			t.Fatalf("case %s: Content-Encoding = %q, want %q", tc.name, got, tc.wantCE)
		}
	}

	// 5) Live streaming SSE /api/super/events with explicit gzip flushes events immediately.
	ts := httptest.NewServer(h)
	defer ts.Close()
	sseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/super/events", nil)
	sseReq.Header.Set("Authorization", "Bearer test-tok")
	sseReq.Header.Set("Accept-Encoding", "gzip")
	rawClient := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	sseResp, err := rawClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE gzip request failed: %v", err)
	}
	defer sseResp.Body.Close()
	if ce := sseResp.Header.Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("SSE Content-Encoding = %q, want gzip", ce)
	}
	gzStream, err := gzip.NewReader(sseResp.Body)
	if err != nil {
		t.Fatalf("SSE gzip.NewReader failed (header not flushed immediately?): %v", err)
	}
	defer gzStream.Close()
	sc := bufio.NewScanner(gzStream)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var gotID, gotEvent, gotData string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			gotID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			gotEvent = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			gotData = strings.TrimPrefix(line, "data: ")
		}
		if gotData != "" {
			break
		}
	}
	if gotEvent != "super" || gotID == "" || !strings.Contains(gotData, "Structured response line") {
		t.Fatalf("unexpected gzipped SSE frame: id=%q event=%q dataLen=%d", gotID, gotEvent, len(gotData))
	}
}

func TestHistoryEndpointETag304AndGzip(t *testing.T) {
	history.Lock()
	prevList, prevLoaded := history.list, history.loaded
	history.list = nil
	history.loaded = true
	for i := 0; i < 20; i++ {
		history.list = append(history.list, &Ended{
			ID:      "hist-" + string(rune('a'+i)),
			Kind:    "codex",
			Cwd:     "/tmp/demo-project/subdir",
			Title:   "Performance audit session entry with realistic summary text",
			Session: "sess-" + string(rune('a'+i)),
			Ended:   time.Now().Add(-time.Duration(i) * time.Minute),
		})
	}
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = prevList, prevLoaded
		history.Unlock()
	})

	srv := &Server{token: "tok", home: t.TempDir()}
	h := srv.Routes()

	req1 := httptest.NewRequest(http.MethodGet, "/api/history", nil)
	req1.Header.Set("Authorization", "Bearer tok")
	req1.Header.Set("Accept-Encoding", "gzip")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("GET /api/history: code=%d ce=%q", rec1.Code, rec1.Header().Get("Content-Encoding"))
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("GET /api/history missing ETag header")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/history", nil)
	req2.Header.Set("Authorization", "Bearer tok")
	req2.Header.Set("Accept-Encoding", "gzip")
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified || rec2.Body.Len() != 0 {
		t.Fatalf("GET /api/history with matching ETag: code=%d len=%d, want 304 empty", rec2.Code, rec2.Body.Len())
	}
}

func newDelayMockHerdrConn(delay time.Duration, counter *atomic.Int64) *herdrConn {
	return &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &req)
				if delay > 0 {
					time.Sleep(delay)
				}
				if counter != nil && (req.Method == "workspace.list" || req.Method == "pane.list" || req.Method == "agent.list") {
					counter.Add(1)
				}
				var result any
				switch req.Method {
				case "workspace.list":
					result = map[string]any{"workspaces": []map[string]any{{"workspace_id": "w1", "label": "work", "number": 1}}}
				case "pane.list":
					result = map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1", "workspace_id": "w1", "agent": "codex", "agent_status": "idle", "cwd": "/tmp"}}}
				case "agent.list":
					result = map[string]any{"agents": []map[string]any{{"pane_id": "w1:p1", "workspace_id": "w1", "name": "wk-1", "agent": "codex", "agent_status": "idle", "interactive_ready": true}}}
				default:
					result = map[string]any{}
				}
				resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": result})
				_, _ = c2.Write(append(resp, '\n'))
			}()
			return c1, nil
		},
	}
}

func TestStateParallelFanOutAndSharedSSEBroadcaster(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var rpcCount atomic.Int64
	srv := &Server{
		herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		token:   "tok",
		home:    home,
		dataDir: dataDir,
	}
	srv.herdr.local.conn = newDelayMockHerdrConn(60*time.Millisecond, &rpcCount)
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	srv.sup = sp

	// Warm title and idle-ask caches once so the timing isolates the 3 parallel Herdr list RPCs.
	_ = srv.state(context.Background())
	rpcCount.Store(0)

	// 1) Parallel s.state() runs 3x 60ms RPCs in ~1 RTT (<110ms, vs >=180ms serial).
	start := time.Now()
	st := srv.state(context.Background())
	elapsed := time.Since(start)
	if !st.OK || len(st.Agents) != 1 {
		t.Fatalf("state() = %+v, want OK with 1 agent", st)
	}
	if elapsed >= 120*time.Millisecond {
		t.Fatalf("state() took %v; expected parallel fan-out well below 3x60ms serial (180ms)", elapsed)
	}
	t.Logf("parallel state() with 3x60ms RPCs finished in %v (vs ~180ms serial)", elapsed)

	// 2) Shared SSE broadcaster serves 4 concurrent clients from 1 shared fan-out and supports ?super_etag/?state_etag dedup.
	home2 := t.TempDir()
	dataDir2 := filepath.Join(home2, ".calico")
	if err := os.MkdirAll(dataDir2, 0o700); err != nil {
		t.Fatal(err)
	}
	var rpcCount2 atomic.Int64
	srv2 := &Server{
		herdr:   newHerdr(filepath.Join(home2, "unused.sock"), "local", home2),
		token:   "tok",
		home:    home2,
		dataDir: dataDir2,
	}
	srv2.herdr.local.conn = newDelayMockHerdrConn(5*time.Millisecond, &rpcCount2)
	sp2, err := newSuper(srv2, dataDir2)
	if err != nil {
		t.Fatalf("newSuper(2): %v", err)
	}
	t.Cleanup(func() { _ = sp2.db.Close() })
	srv2.sup = sp2
	srv2.broadcaster().pollInterval = 2 * time.Second

	ts := httptest.NewServer(srv2.Routes())
	defer ts.Close()

	const numClients = 4
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	type clientGot struct {
		superID string
		stateID string
		err     error
	}
	results := make([]clientGot, numClients)
	var wg sync.WaitGroup
	clientCancels := make([]context.CancelFunc, numClients)
	for i := 0; i < numClients; i++ {
		cctx, ccancel := context.WithCancel(ctx)
		clientCancels[i] = ccancel
		wg.Add(1)
		go func(idx int, cctx context.Context) {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(cctx, http.MethodGet, ts.URL+"/api/events", nil)
			req.Header.Set("Authorization", "Bearer tok")
			resp, err := ts.Client().Do(req)
			if err != nil {
				results[idx].err = err
				return
			}
			defer resp.Body.Close()
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
			var curID, curEv string
			for sc.Scan() {
				line := sc.Text()
				if strings.HasPrefix(line, "id: ") {
					curID = strings.TrimPrefix(line, "id: ")
				} else if strings.HasPrefix(line, "event: ") {
					curEv = strings.TrimPrefix(line, "event: ")
				} else if strings.HasPrefix(line, "data: ") {
					if curEv == "super" && results[idx].superID == "" {
						results[idx].superID = curID
					} else if curEv == "state" && results[idx].stateID == "" {
						results[idx].stateID = curID
					}
					if results[idx].superID != "" && results[idx].stateID != "" {
						return
					}
				}
			}
		}(i, cctx)
	}
	wg.Wait()
	for i, r := range results {
		if r.err != nil || r.superID == "" || r.stateID == "" {
			t.Fatalf("client %d failed: %+v", i, r)
		}
	}
	// Shared fan-out should execute 3 RPCs (1 shared cycle) rather than 4*4 = 16 RPCs.
	gotRPCs := rpcCount2.Load()
	if gotRPCs > 6 {
		t.Fatalf("expected shared broadcaster <=6 RPCs for %d clients, got %d", numClients, gotRPCs)
	}
	t.Logf("%d concurrent /api/events clients shared %d Herdr list RPCs (vs %d unshared)", numClients, gotRPCs, numClients*4)

	// 3) Reconnect with matching ?super_etag & ?state_etag skips duplicate initial push, then receives new push on sp.markChanged().
	dedupCtx, dedupCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dedupCancel()
	dedupURL := ts.URL + "/api/events?super_etag=" + results[0].superID + "&state_etag=" + results[0].stateID
	dreq, _ := http.NewRequestWithContext(dedupCtx, http.MethodGet, dedupURL, nil)
	dreq.Header.Set("Authorization", "Bearer tok")
	dresp, err := ts.Client().Do(dreq)
	if err != nil {
		t.Fatalf("dedup SSE connect: %v", err)
	}
	defer dresp.Body.Close()

	gotEvents := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(dresp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		var curEv string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				curEv = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") && curEv != "" {
				gotEvents <- curEv + ":" + strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	select {
	case ev := <-gotEvents:
		t.Fatalf("expected initial matching super_etag/state_etag to be skipped, got %q", ev[:min(len(ev), 120)])
	case <-time.After(120 * time.Millisecond):
	}

	// Mutate super state -> dedup client immediately receives fresh super event.
	sp2.mu.Lock()
	sp2.addEntryLocked("calico", mainThread, "fresh-after-dedup-marker", "", "")
	sp2.mu.Unlock()
	sp2.markChanged()
	select {
	case ev := <-gotEvents:
		if !strings.HasPrefix(ev, "super:") || !strings.Contains(ev, "fresh-after-dedup-marker") {
			t.Fatalf("unexpected pushed event after mutation: %q", ev[:min(len(ev), 160)])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fresh super event after sp.markChanged()")
	}

	// 4) Closing all SSE subscribers stops the shared broadcaster automatically.
	dedupCancel()
	for _, cc := range clientCancels {
		cc()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bc := srv2.broadcaster()
		bc.mu.Lock()
		running := bc.running
		subs := len(bc.subs)
		bc.mu.Unlock()
		if !running && subs == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("broadcaster did not stop after last SSE subscriber disconnected")
}

func TestStaticVersionedImmutableCacheAndPluginIDCache(t *testing.T) {
	t.Parallel()
	srv := &Server{token: "tok", home: t.TempDir(), web: web.FS}
	h := srv.Routes()

	// 1) Preloads and tags use the exact same per-file version.
	buildHash := web.AssetBuildHash(web.FS)
	if len(buildHash) != 8 {
		t.Fatalf("AssetBuildHash = %q, want 8-hex string", buildHash)
	}
	recIdx := httptest.NewRecorder()
	h.ServeHTTP(recIdx, httptest.NewRequest(http.MethodGet, "/", nil))
	if recIdx.Code != http.StatusOK {
		t.Fatalf("GET / status=%d", recIdx.Code)
	}
	if cc := recIdx.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("GET / Cache-Control = %q, want no-cache", cc)
	}
	htmlBody := recIdx.Body.String()
	versions := web.Versions(web.FS)
	for _, name := range []string{"app.js", "i18n.js", "app.css", "icon.svg", "cache.js", "vendor/cm-composer.js", "app-projects.js"} {
		key := versions.For(name)
		if len(key) != 16 || !strings.Contains(htmlBody, `"`+name+`":"`+key+`"`) {
			t.Fatalf("missing version for %s in page manifest: %q", name, key)
		}
		url := "/" + name + "?v=" + key
		if name == "app.js" || name == "i18n.js" {
			if !strings.Contains(htmlBody, `rel="preload" as="script" href="`+url+`"`) || !strings.Contains(htmlBody, `src="`+url+`"`) {
				t.Fatalf("preload does not match script %s", url)
			}
		}
		if (name == "app.css" || name == "icon.svg") && !strings.Contains(htmlBody, `href="`+url+`"`) {
			t.Fatalf("missing stylesheet or icon %s", url)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("GET %s = %d, %s", url, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}

	// 2) Versioned ?v=<buildHash> returns immutable; unversioned or mismatched ?v= returns no-cache.
	for _, p := range []string{"/app.js", "/app.css", "/icon.svg", "/i18n.js", "/vendor/xterm.js", "/vendor/katex/katex.min.css"} {
		recImm := httptest.NewRecorder()
		h.ServeHTTP(recImm, httptest.NewRequest(http.MethodGet, p+"?v="+buildHash, nil))
		if cc := recImm.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("GET %s?v=%s Cache-Control = %q, want immutable", p, buildHash, cc)
		}

		recNoV := httptest.NewRecorder()
		h.ServeHTTP(recNoV, httptest.NewRequest(http.MethodGet, p, nil))
		if cc := recNoV.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s (no ?v) Cache-Control = %q, want no-cache", p, cc)
		}

		recBadV := httptest.NewRecorder()
		h.ServeHTTP(recBadV, httptest.NewRequest(http.MethodGet, p+"?v=deadbeef", nil))
		if cc := recBadV.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET %s?v=deadbeef Cache-Control = %q, want no-cache", p, cc)
		}
	}

	// A lazy part of the page is never another build's.
	for v, want := range map[string]int{"?v=" + buildHash: http.StatusOK, "?v=" + versions.For("app-worker.js"): http.StatusOK, "?v=" + versions.For("app-projects.js"): http.StatusNotFound, "": http.StatusOK, "?v=deadbeef": http.StatusNotFound} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app-worker.js"+v, nil))
		if rec.Code != want {
			t.Fatalf("GET /app-worker.js%s status=%d, want %d", v, rec.Code, want)
		}
	}

	// 3) localPluginAgentIDs caches hits and invalidates immediately when agents/ dir changes.
	home := t.TempDir()
	calicoHome := filepath.Join(home, ".calico")
	agentsDir := filepath.Join(calicoHome, "agents")
	binDir := filepath.Join(home, "bin")
	for _, d := range []string{agentsDir, binDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := writeExecutable(t, binDir, "mock-plug-bin", "#!/bin/sh\nexit 0\n")
	if ids := localPluginAgentIDs(calicoHome, home); len(ids) != 0 {
		t.Fatalf("initial localPluginAgentIDs = %v, want empty", ids)
	}
	// Add a plugin manifest and bump dir mtime so cache invalidates immediately without waiting 5s TTL.
	manifest := `{"id":"mock-cached-plug","protocol":"tui","command":"` + exe + `","detect_as":"none"}`
	if err := os.WriteFile(filepath.Join(agentsDir, "mock-cached-plug.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(agentsDir, future, future)
	ids := localPluginAgentIDs(calicoHome, home)
	if len(ids) != 1 || ids[0] != "mock-cached-plug" {
		t.Fatalf("after adding plugin, localPluginAgentIDs = %v, want [mock-cached-plug]", ids)
	}
}

func TestWebPerfFrontendGuardsNodeVM(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const path = require("node:path");
const fs = require("node:fs");
const vm = require("node:vm");
const bundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));

const appSrc = bundle.readWebAppJS(process.argv[1]);
const i18nSrc = fs.readFileSync(path.join(process.argv[1], "web/i18n.js"), "utf8");

// 1) Verify stripped app.js parses cleanly and preserves literal comments inside strings/templates.
new vm.Script(appSrc, { filename: "web/app.js" });
assert.ok(appSrc.includes("isNoSelectSubtree"), "MutationObserver ancestor filter missing");
assert.ok(appSrc.includes("if (!opts?.force && document.hidden && hist.length) return Promise.resolve();"), "loadHistory hidden guard missing");
assert.ok(appSrc.includes("if (isLoginVisible() || document.hidden) return;"), "extTimer hidden guard missing");
assert.ok(appSrc.includes("if (document.hidden || view !== \"calico\") return;"), "pending queue hidden guard missing");
assert.ok(!appSrc.includes("await loadHubs();\n      checkUpdates();"), "cold boot must not block on await loadHubs()");

// 2) Behavioral VM check: MutationObserver skips deep streaming nodes inside #super-thread and #wd-thread,
//    and connect() always opts into ?sessions=1, adds ?super_etag=... only when live synced, and never sends state_etag.
let observerCb = null;
let openedESUrls = [];
let fetchCalls = [];
let docHidden = false;

class FakeNode {
  constructor(tag, id = "") {
    this.tagName = tag;
    this.id = id;
    this.nodeType = 1;
    this.childElementCount = 1;
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.value = "";
    this.innerHTML = "";
    this.textContent = "";
    this.dataset = {};
    this.style = { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" };
    this.classList = { toggle() {}, add() {}, remove() {}, contains: () => false };
    this.qsaCount = 0;
    this._qs = {};
    Object.defineProperty(this, "parentNode", { value: null, writable: true, enumerable: false });
  }
  appendChild(c) { if (c && typeof c === "object") c.parentNode = this; return c; }
  append(...nodes) { for (const n of nodes) this.appendChild(n); }
  prepend(...nodes) { for (const n of nodes) this.appendChild(n); }
  remove() {}
  replaceChildren() {}
  addEventListener() {}
  removeEventListener() {}
  setAttribute() {}
  removeAttribute() {}
  hasAttribute() { return false; }
  getAttribute() { return null; }
  contains() { return false; }
  focus() {}
  blur() {}
  querySelector(sel) { return (this._qs[sel] ||= new FakeNode("DIV")); }
  querySelectorAll(sel) {
    if (sel === "select") this.qsaCount++;
    return [];
  }
  getBoundingClientRect() { return { top: 0, left: 0, bottom: 100, right: 100, width: 100, height: 100 }; }
  closest(sel) {
    const ids = sel.split(",").map((s) => s.trim().replace(/^#/, ""));
    for (let cur = this; cur; cur = cur.parentNode) {
      if (cur.id && ids.includes(cur.id)) return cur;
    }
    return null;
  }
}

const elCache = new Map();
const getEl = (sel) => {
  const id = sel.replace(/^#/, "");
  if (!elCache.has(id)) elCache.set(id, new FakeNode("DIV", id));
  return elCache.get(id);
};

class FakeES {
  constructor(url) {
    this.url = url;
    this.readyState = 1;
    this.ls = {};
    openedESUrls.push(url);
  }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  emit(t, data, lastEventId = "") {
    for (const fn of (this.ls[t] || [])) fn({ data: JSON.stringify(data), lastEventId });
  }
  close() { this.readyState = 2; }
}

const ctx = {
  console, URL, URLSearchParams, setTimeout, clearTimeout, setInterval: () => 1, clearInterval() {},
  Blob, Uint8Array, TextEncoder, atob, AbortController, Event,
  Promise, Map, Set, Date, Math, JSON, RegExp, Error, Object, Array, String, Number, Boolean,
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Linux Chrome", platform: "Linux" },
  location: { hostname: "127.0.0.1", pathname: "/", search: "", hash: "#/calico", href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788" },
  EventSource: FakeES,
  MutationObserver: class { constructor(cb) { observerCb = cb; } observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  Element: FakeNode,
  HTMLElement: FakeNode,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  crypto: { randomUUID: () => "uuid-perf-1" },
  requestAnimationFrame: (fn) => fn(),
  cancelAnimationFrame() {},
  innerWidth: 1280,
  innerHeight: 800,
  devicePixelRatio: 1,
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  fetch: async (url, opts) => {
    const headers = (opts && opts.headers) || {};
    fetchCalls.push({ url: String(url), headers });
    if (String(url) === "/api/history" && headers["X-Calico-Sessions"] === "1") {
      if (headers["If-None-Match"] === '"hist-v1"') {
        return { status: 304, ok: false, headers: { get: () => null }, text: async () => "" };
      }
      return {
        status: 200, ok: true,
        headers: { get: (k) => (k.toLowerCase() === "etag" ? '"hist-v1"' : null) },
        text: async () => JSON.stringify({ stream: "hist-gen-1", revision: 1, sessions: [{ id: "h1", kind: "codex", session: "s1", ended: new Date().toISOString() }] }),
      };
    }
    return { status: 200, ok: true, headers: { get: () => null }, text: async () => "{}" };
  },
  document: {
    documentElement: new FakeNode("HTML"),
    body: new FakeNode("BODY"),
    get hidden() { return docHidden; },
    hasFocus: () => !docHidden,
    createElement: (tag) => new FakeNode(tag.toUpperCase()),
    createDocumentFragment: () => new FakeNode("#fragment"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => getEl(sel),
    querySelectorAll: () => [],
    addEventListener() {},
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = "  globalThis.__perfTest = { apiEtags, connect, loadHistory, setSynced: (v) => { liveSuperSynced = v; }, setLocalState: (v) => { localState = v; }, getHistLen: () => hist.length, setSuperView: (etag) => { lastSuperView = { etag, slices: {} }; } };\n})();";
assert.ok(appSrc.includes(marker), "missing boot marker");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

// A) MutationObserver skips deep children inside #super-thread and #wd-thread.
assert.ok(typeof observerCb === "function", "MutationObserver callback registered");
const superThread = new FakeNode("DIV", "super-thread");
const deepMsg = new FakeNode("DIV");
superThread.appendChild(deepMsg);
const addedInsideSuper = new FakeNode("DIV");
observerCb([{ target: deepMsg, addedNodes: [addedInsideSuper] }]);
assert.equal(addedInsideSuper.qsaCount, 0, "mutations inside #super-thread subtree must NOT run querySelectorAll('select')");

const wdThread = new FakeNode("DIV", "wd-thread");
const wdStep = new FakeNode("DIV");
wdThread.appendChild(wdStep);
const addedInsideWd = new FakeNode("DIV");
observerCb([{ target: wdStep, addedNodes: [addedInsideWd] }]);
assert.equal(addedInsideWd.qsaCount, 0, "mutations inside #wd-thread subtree must NOT run querySelectorAll('select')");

const modal = new FakeNode("DIALOG", "new-modal");
const addedInModal = new FakeNode("DIV");
observerCb([{ target: modal, addedNodes: [addedInModal] }]);
assert.equal(addedInModal.qsaCount, 1, "mutations inside modal MUST still scan for <select>");

// B) connect() always opens /api/events?sessions=1; super_etag only when live synced; state baseline is always full (no state_etag).
const T = ctx.__perfTest;
const esQuery = (u) => {
  const [p, q = ""] = u.split("?");
  assert.equal(p, "/api/events", "events path: " + u);
  return new URLSearchParams(q);
};
T.connect();
assert.deepEqual([...esQuery(openedESUrls[0])], [["sessions", "1"], ["slices", "1"]], "cold connect vouches for nothing: " + openedESUrls[0]);
T.apiEtags.set("super", 'W/"sup123"');
T.setSuperView('W/"sup123"');
T.apiEtags.set("state", 'W/"st456"');
T.setSynced(true);
T.setLocalState({ ok: true });
T.connect();
const qs = esQuery(openedESUrls[1]);
assert.equal(qs.get("sessions"), "1", "warm connect keeps sessions=1: " + openedESUrls[1]);
assert.equal(qs.get("super_etag"), 'W/"sup123"');
assert.ok(!qs.has("state_etag"), "warm connect must not send state_etag: " + openedESUrls[1]);

// C) loadHistory uses ETag/304 and skips when document.hidden with cached data.
(async () => {
  await T.loadHistory();
  assert.equal(fetchCalls[0].headers["X-Calico-Sessions"], "1", "local loadHistory requests the versioned snapshot");
  assert.equal(T.getHistLen(), 1, "initial history loaded");
  await T.loadHistory();
  assert.equal(fetchCalls[1].headers["X-Calico-Sessions"], "1", "revalidation keeps the versioned snapshot header");
  assert.equal(fetchCalls[1].headers["If-None-Match"], '"hist-v1"', "second loadHistory sends If-None-Match");
  assert.equal(T.getHistLen(), 1, "304 preserves cached history");
  const beforeHidden = fetchCalls.length;
  docHidden = true;
  await T.loadHistory();
  assert.equal(fetchCalls.length, beforeHidden, "hidden tab skips /api/history poll");
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, jsTest, root); err != nil {
		t.Fatalf("Node VM perf guards test failed: %v\n%s", err, string(out))
	}
}
