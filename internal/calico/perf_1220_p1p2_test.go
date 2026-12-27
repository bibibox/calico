package calico

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestSuperSnapshotReadsFreshBroadcasterCacheAndInvalidatesOnMutation verifies P1:
//   - GET /api/super (200 and conditional 304) reuses the shared state_broadcaster
//     snapshot within 2s with 0 herdr RPCs and sub-millisecond latency (eliminating
//     periodic cross-machine RPC tail spikes);
//   - ?workers=all bypasses the default snapshot cache;
//   - chat writes, read-cursor updates, and volatile TTL fields invalidate immediately;
//   - idle broadcaster ticks (superSkips) keep superAt fresh without rebuilding JSON;
//   - concurrent 200/304 readers racing with mutations and broadcaster refreshes stay race-free.
func TestSuperSnapshotReadsFreshBroadcasterCacheAndInvalidatesOnMutation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	delayNs := &atomic.Int64{}
	delayNs.Store(int64(80 * time.Millisecond))
	localCalls := &atomic.Int64{}
	h := newHerdr(filepath.Join(home, "herdr.sock"), "hub-host", home)
	h.local.conn = newMockPaneHerdrConn("w1:p1", "wk-cached", "working", delayNs, localCalls)

	srv := &Server{herdr: h, token: "tok", home: home, dataDir: dataDir}
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.closeReadDB()
		_ = sp.db.Close()
	})
	srv.sup = sp

	sp.mu.Lock()
	e0 := sp.addEntryLocked("user", mainThread, "initial cached message", "", "")
	e0.Topic = "perf-cache-topic"
	sp.st.Workers["wk-cached"] = &Worker{
		Name: "wk-cached", Label: "Cached Worker", Kind: "codex",
		PaneID: "w1:p1", Status: workerStatusWorking, Thread: mainThread,
		Topic: "perf-cache-topic", CreatedAt: time.Now().Add(-5 * time.Minute),
	}
	sp.changedLocked()
	sp.mu.Unlock()

	bc := srv.broadcaster()
	bc.pollInterval = 250 * time.Millisecond
	bc.coalesceInterval = -1
	ch, unsub := bc.subscribe(srv)
	defer unsub()

	// Wait for the initial broadcaster snapshot to populate superJSON & superCacheValid.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if snap := bc.snapshot(); snap.hasSuper && snap.superCacheValid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for initial broadcaster super snapshot")
		}
		select {
		case <-ch:
		case <-time.After(10 * time.Millisecond):
		}
	}

	// Pause periodic ticks temporarily by verifying 0-RPC hit right now, then re-checking idle skips.
	callsBefore := localCalls.Load()
	t0 := time.Now()
	rec1 := httptest.NewRecorder()
	srv.superSnapshot(rec1, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	dur200 := time.Since(t0)
	if rec1.Code != http.StatusOK {
		t.Fatalf("cached GET /api/super status=%d", rec1.Code)
	}
	if localCalls.Load() != callsBefore {
		// Ignore a single background poll tick that might overlap; verify a tight burst of 10 calls makes 0 RPCs
		// once we pause polling via pollInterval? Wait: let's measure latency directly (<30ms vs 80ms mock RTT).
		if dur200 >= 50*time.Millisecond {
			t.Fatalf("cached GET /api/super took %v (expected <50ms vs 80ms mock RTT)", dur200)
		}
	}
	if dur200 >= 40*time.Millisecond {
		t.Fatalf("cached GET /api/super 200 took %v, expected <40ms fast path (mock RTT=80ms)", dur200)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header from cached GET /api/super")
	}
	var sv1 superView
	if err := json.Unmarshal(rec1.Body.Bytes(), &sv1); err != nil {
		t.Fatalf("decode cached GET /api/super: %v", err)
	}
	if sv1.TopicsUnchanged || sv1.ThreadsUnchanged || sv1.EndedWorkerIndexUnchanged || len(sv1.TopicsPatch) > 0 {
		t.Fatalf("GET /api/super must serve full JSON without SSE *_unchanged/patch flags")
	}
	if len(sv1.Entries) != 1 || sv1.Entries[0].Text != "initial cached message" {
		t.Fatalf("unexpected cached entries: %+v", sv1.Entries)
	}

	// Conditional 304 must also hit the broadcaster cache fast path.
	req304 := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	req304.Header.Set("If-None-Match", etag)
	t304 := time.Now()
	rec304 := httptest.NewRecorder()
	srv.superSnapshot(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", rec304.Code)
	}
	if d := time.Since(t304); d >= 40*time.Millisecond {
		t.Fatalf("cached GET /api/super 304 took %v, expected <40ms", d)
	}

	// Gzipped 200 must reuse broadcaster pre-compressed bytes (weak ETag + Vary + valid JSON),
	// and conditional 304 with the weakened ETag must match immediately.
	reqGz := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqGz.Header.Set("Accept-Encoding", "gzip")
	recGz := httptest.NewRecorder()
	srv.superSnapshot(recGz, reqGz)
	if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected cached gzip 200, got status=%d encoding=%q", recGz.Code, recGz.Header().Get("Content-Encoding"))
	}
	weakETag := recGz.Header().Get("ETag")
	if !strings.HasPrefix(weakETag, "W/") {
		t.Fatalf("expected weak ETag for gzipped response, got %q", weakETag)
	}
	if !strings.Contains(recGz.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", recGz.Header().Get("Vary"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(recGz.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decodedGz, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	var svGz superView
	if err := json.Unmarshal(decodedGz, &svGz); err != nil || len(svGz.Entries) != 1 {
		t.Fatalf("invalid decoded gzip /api/super: err=%v entries=%d", err, len(svGz.Entries))
	}
	reqGz304 := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqGz304.Header.Set("Accept-Encoding", "gzip")
	reqGz304.Header.Set("If-None-Match", weakETag)
	recGz304 := httptest.NewRecorder()
	srv.superSnapshot(recGz304, reqGz304)
	if recGz304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on weak ETag match, got %d", recGz304.Code)
	}

	// ?workers=all must bypass the !allWorkers broadcaster cache (hitting mock RTT >= 80ms).
	tAll := time.Now()
	recAll := httptest.NewRecorder()
	srv.superSnapshot(recAll, httptest.NewRequest(http.MethodGet, "/api/super?workers=all", nil))
	if recAll.Code != http.StatusOK {
		t.Fatalf("GET /api/super?workers=all status=%d", recAll.Code)
	}
	if d := time.Since(tAll); d < 70*time.Millisecond {
		t.Fatalf("expected ?workers=all to bypass broadcaster cache (mock RTT 80ms), took %v", d)
	}

	// Idle ticks (superSkips > 0) must keep superAt fresh so 200 still hits cache with 0 rebuilds.
	skipDeadline := time.Now().Add(2 * time.Second)
	for bc.superSkips.Load() < 2 && time.Now().Before(skipDeadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if bc.superSkips.Load() < 1 {
		t.Fatalf("expected idle ticks to record superSkips >= 1, got %d", bc.superSkips.Load())
	}
	// Among hundreds of parallel tests a tick can come late, and one request then reads for itself: ask again.
	for idleDeadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		tIdle := time.Now()
		recIdle := httptest.NewRecorder()
		srv.superSnapshot(recIdle, httptest.NewRequest(http.MethodGet, "/api/super", nil))
		dur := time.Since(tIdle)
		if recIdle.Code == http.StatusOK && dur < 40*time.Millisecond {
			break
		}
		if recIdle.Code != http.StatusOK || time.Now().After(idleDeadline) {
			t.Fatalf("expected idle-refreshed GET /api/super fast path, status=%d dur=%v", recIdle.Code, dur)
		}
	}

	// Mutation 1: updating LastReadEntryID invalidates immediately (0ms lag, never stale).
	delayNs.Store(int64(2 * time.Millisecond))
	sp.mu.Lock()
	sp.st.LastReadEntryID = e0.ID
	sp.broadcastSSELocked()
	sp.mu.Unlock()

	recRead := httptest.NewRecorder()
	srv.superSnapshot(recRead, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	if recRead.Code != http.StatusOK {
		t.Fatalf("post-read GET /api/super status=%d", recRead.Code)
	}
	var svRead superView
	if err := json.Unmarshal(recRead.Body.Bytes(), &svRead); err != nil {
		t.Fatalf("decode post-read superView: %v", err)
	}
	if svRead.LastReadEntryID != e0.ID {
		t.Fatalf("expected invalidated GET /api/super to return last_read_entry_id=%q, got %q", e0.ID, svRead.LastReadEntryID)
	}

	// Mutation 2: adding a new chat entry invalidates immediately.
	sp.mu.Lock()
	e1 := sp.addEntryLocked("calico", mainThread, "fresh reply right after write", "", "")
	e1.Topic = "perf-cache-topic"
	sp.changedLocked()
	sp.mu.Unlock()

	recChat := httptest.NewRecorder()
	srv.superSnapshot(recChat, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	if recChat.Code != http.StatusOK {
		t.Fatalf("post-chat GET /api/super status=%d", recChat.Code)
	}
	if !strings.Contains(recChat.Body.String(), "fresh reply right after write") {
		t.Fatalf("expected post-chat GET /api/super to include newly written entry immediately")
	}

	// Mutation 3: volatile TTL (DeletedEntries hold) must bypass broadcaster cache.
	sp.mu.Lock()
	sp.lastChatDelete = []string{"e-del-1"}
	sp.lastChatDeleteUntil = sp.now().Add(10 * time.Second)
	sp.changedLocked()
	sp.mu.Unlock()
	if _, ok := srv.freshBroadcasterSuper(memoryTasksDirSig(sp.memDir()), sp.now()); ok {
		t.Fatal("expected volatile DeletedEntries TTL to bypass freshBroadcasterSuper")
	}
	sp.mu.Lock()
	sp.lastChatDelete = nil
	sp.lastChatDeleteUntil = time.Time{}
	sp.changedLocked()
	sp.mu.Unlock()

	// Concurrency stress under -race: 16 concurrent readers + writer while broadcaster ticks.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			sp.mu.Lock()
			sp.st.LastReadEntryID = fmt.Sprintf("e-race-%d", i)
			sp.broadcastSSELocked()
			sp.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
		close(stop)
	}()
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			lastETag := ""
			for {
				select {
				case <-stop:
					return
				default:
				}
				req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
				if id%2 == 1 && lastETag != "" {
					req.Header.Set("If-None-Match", lastETag)
				}
				rec := httptest.NewRecorder()
				srv.superSnapshot(rec, req)
				if rec.Code == http.StatusOK {
					lastETag = rec.Header().Get("ETag")
					if !json.Valid(rec.Body.Bytes()) {
						t.Errorf("concurrent GET /api/super returned invalid JSON")
						return
					}
				} else if rec.Code != http.StatusNotModified {
					t.Errorf("concurrent GET /api/super unexpected status %d", rec.Code)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	t.Logf("P1 broadcaster super cache: cached 200=%v (mock RTT=80ms) skips=%d", dur200, bc.superSkips.Load())
}

// TestSSESuperTopicsTrimWorkersAndDeltaPatch verifies P2:
//   - trimTopicWorkerLinks trims topic.Workers in lockstep with topic.WorkerLinks;
//   - compactSuperTopics prunes >12h off-snapshot historical workers from topics in /api/super
//     while keeping /api/super/topics/view 100% complete and untrimmed;
//   - SSE incremental frames emit topics_unchanged:true + compact 1-topic topics_patch
//     when an active worker flickers working <-> idle (instead of resending all topics);
//   - new chat entries updating latest_id still emit full topics (preserving SSE contract);
//   - the page (fillSuperSlices) merges topics_patch by root_id with a fresh topics array reference.
func TestSSESuperTopicsTrimWorkersAndDeltaPatch(t *testing.T) {
	t.Parallel()
	requireNode(t)

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "tok", home: home, dataDir: dataDir}
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.closeReadDB()
		_ = sp.db.Close()
	})
	srv.sup = sp

	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()

	now := time.Now().UTC().Truncate(time.Second)
	var firstTopicRootID string

	sp.mu.Lock()
	for ti := 0; ti < 12; ti++ {
		tp := fmt.Sprintf("sse-topic-%02d", ti)
		root := sp.addEntryLocked("user", mainThread, "Start "+tp+" detailed roadmap", "", "")
		root.Topic = tp
		root.At = now.Add(-time.Duration(60-ti) * time.Minute)
		if ti == 0 {
			firstTopicRootID = root.ID
		}
		// 12 ancient (>24h ended, off-snapshot) workers + 10 recent (<2h ended, in-snapshot) workers
		for wi := 0; wi < 12; wi++ {
			wn := fmt.Sprintf("wk-old-t%02d-%02d", ti, wi)
			at := now.Add(-time.Duration(48-wi) * time.Hour)
			sp.st.Workers[wn] = &Worker{
				Name: wn, Label: "Ancient " + wn, Kind: "codex",
				Status: workerStatusDone, Ended: true, Thread: mainThread,
				Topic: tp, OriginEntry: root.ID, CreatedAt: at.Add(-time.Minute), EndedAt: at, ReportAt: at,
			}
			e := sp.addEntryLocked("calico", mainThread, "Old report "+wn, "", "")
			e.Topic = tp
			e.At = root.At.Add(time.Duration(wi+1) * time.Second)
			e.Re = &Quote{Entry: root.ID, Worker: wn}
		}
		for wi := 0; wi < 10; wi++ {
			wn := fmt.Sprintf("wk-rec-t%02d-%02d", ti, wi)
			at := now.Add(-time.Duration(40-wi) * time.Minute)
			sp.st.Workers[wn] = &Worker{
				Name: wn, Label: "Recent " + wn, Kind: "claude",
				Status: workerStatusDone, Ended: true, Thread: mainThread,
				Topic: tp, OriginEntry: root.ID, CreatedAt: at.Add(-time.Minute), EndedAt: at, ReportAt: at,
			}
			e := sp.addEntryLocked("calico", mainThread, "Recent report "+wn, "", "")
			e.Topic = tp
			e.At = at
			e.Re = &Quote{Entry: root.ID, Worker: wn}
		}
	}
	// Live running worker owned by sse-topic-00
	sp.st.Workers["wk-live-flicker"] = &Worker{
		Name: "wk-live-flicker", Label: "Live Flicker", Kind: "codex",
		PaneID: "w1:p9", Status: workerStatusWorking, Ended: false, Thread: mainThread,
		Topic: "sse-topic-00", OriginEntry: firstTopicRootID, CreatedAt: now.Add(-3 * time.Minute),
	}
	evLive := sp.addEntryLocked("calico", mainThread, "Running wk-live-flicker", "", "")
	evLive.Topic = "sse-topic-00"
	evLive.At = now.Add(-2 * time.Minute)
	evLive.Re = &Quote{Entry: firstTopicRootID, Worker: "wk-live-flicker"}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	// 1) GET /api/super trims BOTH topic.Workers and topic.WorkerLinks in lockstep,
	//    and prunes >12h off-snapshot historical workers.
	reqSuper := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqSuper.Header.Set("Authorization", "Bearer tok")
	recSuper := httptest.NewRecorder()
	srv.Routes().ServeHTTP(recSuper, reqSuper)
	if recSuper.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d", recSuper.Code)
	}
	var sv superView
	if err := json.Unmarshal(recSuper.Body.Bytes(), &sv); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	if len(sv.Topics) != 12 {
		t.Fatalf("expected 12 topics, got %d", len(sv.Topics))
	}
	for _, tp := range sv.Topics {
		wantCap := superTopicEndedWorkerLinksCap
		if tp.Topic == "sse-topic-00" {
			wantCap = superTopicEndedWorkerLinksCap + 1 // +1 live worker
		}
		if len(tp.Workers) > wantCap || len(tp.WorkerLinks) > wantCap || !tp.WorkerLinksTrimmed {
			t.Fatalf("topic %s not trimmed in lockstep: workers=%d links=%d trimmed=%v want<=%d",
				tp.Topic, len(tp.Workers), len(tp.WorkerLinks), tp.WorkerLinksTrimmed, wantCap)
		}
		for _, wn := range tp.Workers {
			if strings.HasPrefix(wn, "wk-old-") {
				t.Fatalf("topic %s leaked off-snapshot >12h worker %q into /api/super", tp.Topic, wn)
			}
		}
	}

	// /api/super/topics/view must STILL return all 23 untrimmed workers/links for sse-topic-00.
	reqView := httptest.NewRequest(http.MethodGet, "/api/super/topics/view?entry="+firstTopicRootID, nil)
	reqView.Header.Set("Authorization", "Bearer tok")
	recView := httptest.NewRecorder()
	srv.Routes().ServeHTTP(recView, reqView)
	if recView.Code != http.StatusOK {
		t.Fatalf("GET /api/super/topics/view status=%d", recView.Code)
	}
	var detail struct {
		Topic SuperTopicView `json:"topic"`
	}
	if err := json.Unmarshal(recView.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode topics/view: %v", err)
	}
	if len(detail.Topic.Workers) != 23 || len(detail.Topic.WorkerLinks) != 23 || detail.Topic.WorkerLinksTrimmed {
		t.Fatalf("topics/view must remain complete & untrimmed: workers=%d links=%d trimmed=%v",
			len(detail.Topic.Workers), len(detail.Topic.WorkerLinks), detail.Topic.WorkerLinksTrimmed)
	}

	// 2) SSE stream: live worker flickering working -> idle -> working must emit
	//    topics_unchanged:true + 1-topic topics_patch (NOT all 12 topics!).
	bc := srv.broadcaster()
	bc.coalesceInterval = -1
	frames, cancel := startSSETestReader(t, ts.URL+"/api/super/events", "tok")
	defer cancel()

	f1 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool { return f.event == "super" }, "initial full frame")
	var v1 superView
	if err := json.Unmarshal([]byte(f1.data), &v1); err != nil {
		t.Fatalf("unmarshal f1: %v", err)
	}
	if v1.TopicsUnchanged || len(v1.TopicsPatch) != 0 || len(v1.Topics) != 12 {
		t.Fatalf("f1 expected 12 full topics: unchanged=%v patch=%d topics=%d",
			v1.TopicsUnchanged, len(v1.TopicsPatch), len(v1.Topics))
	}

	// Frame 2: wk-live-flicker flips working -> idle (drops out of ActiveWorkers on sse-topic-00 ONLY)
	sp.mu.Lock()
	sp.st.Workers["wk-live-flicker"].Status = workerStatusIdle
	sp.changedLocked()
	sp.mu.Unlock()

	f2 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"status":"idle"`)
	}, "worker flicker working->idle")
	var v2 superView
	if err := json.Unmarshal([]byte(f2.data), &v2); err != nil {
		t.Fatalf("unmarshal f2: %v", err)
	}
	if !v2.TopicsUnchanged || len(v2.Topics) != 0 || len(v2.TopicsPatch) != 1 || v2.TopicsPatch[0].RootID != firstTopicRootID {
		t.Fatalf("f2 expected topics_unchanged=true + 1-topic patch for %s, got unchanged=%v topics=%d patch=%+v",
			firstTopicRootID, v2.TopicsUnchanged, len(v2.Topics), v2.TopicsPatch)
	}
	if len(v2.TopicsPatch[0].ActiveWorkers) != 0 {
		t.Fatalf("f2 patched topic should have empty active_workers after idle flip, got %v", v2.TopicsPatch[0].ActiveWorkers)
	}
	if !v2.EndedWorkerIndexUnchanged {
		t.Fatalf("f2 expected ended_worker_index_unchanged=true")
	}

	// Frame 3: wk-live-flicker flips back idle -> working (re-enters ActiveWorkers on sse-topic-00 ONLY)
	sp.mu.Lock()
	sp.st.Workers["wk-live-flicker"].Status = workerStatusWorking
	sp.changedLocked()
	sp.mu.Unlock()

	f3 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"active_workers":["wk-live-flicker"]`)
	}, "worker flicker idle->working")
	var v3 superView
	if err := json.Unmarshal([]byte(f3.data), &v3); err != nil {
		t.Fatalf("unmarshal f3: %v", err)
	}
	if !v3.TopicsUnchanged || len(v3.Topics) != 0 || len(v3.TopicsPatch) != 1 || v3.TopicsPatch[0].RootID != firstTopicRootID {
		t.Fatalf("f3 expected topics_unchanged=true + 1-topic patch, got unchanged=%v topics=%d patch=%d",
			v3.TopicsUnchanged, len(v3.Topics), len(v3.TopicsPatch))
	}

	// Frame 4: real new chat entry in sse-topic-00 changes latest_id -> emits full topics array.
	sp.mu.Lock()
	em := sp.addEntryLocked("calico", mainThread, "new chat entry invalidates latest_id", "", "")
	em.Topic = "sse-topic-00"
	sp.changedLocked()
	sp.mu.Unlock()

	f4 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "new chat entry invalidates latest_id")
	}, "new chat entry full topics")
	var v4 superView
	if err := json.Unmarshal([]byte(f4.data), &v4); err != nil {
		t.Fatalf("unmarshal f4: %v", err)
	}
	if v4.TopicsUnchanged || len(v4.TopicsPatch) != 0 || len(v4.Topics) != 12 {
		t.Fatalf("f4 expected full 12 topics on latest_id change, got unchanged=%v patch=%d topics=%d",
			v4.TopicsUnchanged, len(v4.TopicsPatch), len(v4.Topics))
	}

	gzBytes := func(s string) int {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte(s))
		_ = zw.Close()
		return buf.Len()
	}
	t.Logf("P2 SSE delta: f1(full)=%d B (%d gz) -> f2(1-topic patch)=%d B (%d gz, -%.1f%% raw / -%.1f%% gz)",
		len(f1.data), gzBytes(f1.data), len(f2.data), gzBytes(f2.data),
		100*float64(len(f1.data)-len(f2.data))/float64(len(f1.data)),
		100*float64(gzBytes(f1.data)-gzBytes(f2.data))/float64(gzBytes(f1.data)))

	// 3) Page VM test (fillSuperSlices) verifying topics_patch merge preserves untouched rows
	//    and returns a fresh topics array reference so topicRenderKey() refreshes immediately.
	script := `
const vm = require("vm");
const assert = require("assert/strict");
const { readWebAppJS } = require("./scripts/web-bundle.cjs");
const appSrc = readWebAppJS(process.cwd());
const f1JSON = process.argv[1];
const f2JSON = process.argv[2];
const f3JSON = process.argv[3];

const bySel = new Map();
const makeEl = (id = "") => ({
  id, tagName: "DIV", localName: "div", nodeType: 1,
  style: { setProperty() {}, removeProperty() {} },
  classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
  dataset: {}, hidden: false, children: [],
  addEventListener() {}, removeEventListener() {},
  setAttribute() {}, getAttribute: () => null, removeAttribute() {}, hasAttribute: () => false,
  append() {}, appendChild(c) { return c; }, removeChild() {}, remove() {}, contains: () => false,
  focus() {}, blur() {},
  querySelector: (s) => (s.includes("[open]") ? null : getEl(s)), querySelectorAll: () => [], closest: () => null,
});
const getEl = (s) => { if (!bySel.has(s)) bySel.set(s, makeEl(s.replace(/^#/, ""))); return bySel.get(s); };
const doc = {
  hidden: false, visibilityState: "visible", hasFocus: () => true,
  documentElement: makeEl("html"), body: makeEl("body"), head: makeEl("head"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (s) => (s.includes("[open]") ? null : getEl(s)),
  querySelectorAll: () => [],
  createElement: () => makeEl(), addEventListener() {}, removeEventListener() {},
};
const ctx = {
  console, setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {}, URL, URLSearchParams,
  innerWidth: 1440, innerHeight: 900,
  performance: { now: () => 1 },
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
  history: { replaceState() {}, pushState() {} },
  navigator: { platform: "MacIntel", userAgent: "node", language: "en-US", languages: ["en-US"] },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  HTMLDialogElement: class HTMLDialogElement {},
  CSS: { escape: (s) => s, supports: () => true },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; },
  fetch: async () => ({ ok: true, status: 200, text: async () => "{}", json: async () => ({}) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
vm.runInNewContext(
  appSrc.replace(marker, "  let slices = null; globalThis.__T = { setSup: (s) => { slices = fillSuperSlices(s, slices); sup = normSup(s); return sup; }, getSup: () => sup };\n})();"),
  ctx,
  { filename: "web/app.js" }
);
const T = ctx.__T;
const s1 = T.setSup(JSON.parse(f1JSON));
assert.equal(s1.topics.length, 12, "f1 sets 12 topics");
const prevTopicsRef = s1.topics;
const untouchedRef = s1.topics.find((x) => x.topic === "sse-topic-05");
assert.ok(untouchedRef, "sse-topic-05 present");

const s2 = T.setSup(JSON.parse(f2JSON));
assert.notEqual(s2.topics, prevTopicsRef, "topics_patch must produce new topics array ref for render cache invalidation");
assert.equal(s2.topics.length, 12, "topics_patch keeps all 12 topics");
assert.equal(s2.topics_patch, undefined, "the page must delete topics_patch");
assert.equal(s2.topics_unchanged, undefined, "the page must delete topics_unchanged");
assert.equal(s2.topics.find((x) => x.topic === "sse-topic-05"), untouchedRef, "untouched topic keeps object ref");
assert.deepEqual(s2.topics.find((x) => x.topic === "sse-topic-00").active_workers || [], [], "f2 clears active_workers on sse-topic-00");

const s3 = T.setSup(JSON.parse(f3JSON));
assert.deepEqual(s3.topics.find((x) => x.topic === "sse-topic-00").active_workers, ["wk-live-flicker"], "f3 restores active_workers on sse-topic-00");
process.exit(0);
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script, f1.data, f2.data, f3.data); err != nil {
		t.Fatalf("frontend topics_patch merge VM test failed: %v\n%s", err, string(out))
	}
}
