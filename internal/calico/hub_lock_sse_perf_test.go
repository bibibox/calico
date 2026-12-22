package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShowDoesNotBlockOnSQLiteLockConvoyAndSkipsNonTriggerDBQueries(t *testing.T) {
	t.Parallel()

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

	if sp.roDB == nil {
		t.Fatal("expected newSuper to initialize dedicated read-only SQLite pool (sp.roDB)")
	}

	now := time.Now().UTC().Truncate(time.Second)
	sp.mu.Lock()
	coldEntry := &Entry{
		ID:     "e1",
		Role:   "user",
		Thread: mainThread,
		Text:   "cold sqlite entry body",
		Topic:  "perf-audit",
		At:     now.Add(-2 * time.Hour),
	}
	coldTrig := &Trigger{
		ID:     "t2",
		Source: "chat",
		Thread: mainThread,
		From:   "human",
		Text:   "cold sqlite trigger payload",
		Entry:  "e1",
		At:     now.Add(-2 * time.Hour),
		Action: "respond",
		Status: "delivered",
	}
	sp.st.Entries = append(sp.st.Entries, coldEntry)
	sp.st.Triggers = append(sp.st.Triggers, coldTrig)
	sp.st.Threads[mainThread] = &Thread{
		ID:          mainThread,
		Subscribers: []string{"wk-active"},
		LastAt:      now,
		Triggers:    []string{"t2"},
	}
	sp.st.Workers["wk-active"] = &Worker{
		Name:      "wk-active",
		Kind:      "codex",
		Status:    "working",
		Thread:    mainThread,
		Cwd:       home,
		Task:      "inspect concurrent show locking",
		Topic:     "perf-audit",
		CreatedBy: routerName,
		CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Seq = 10
	sp.changedLocked()
	sp.mu.Unlock()

	sp.flush()

	// Evict coldEntry & coldTrig from memory so Show("e1"), Show("t2"), and
	// Show("chat:main") must fall back to SQLite.
	sp.mu.Lock()
	sp.st.Entries = nil
	sp.st.Triggers = nil
	sp.mu.Unlock()

	// 1) Occupy the primary write DB's single connection with an open write tx
	//    (simulating slow SQLite fsync / flush / checkpoint on sp.db).
	tx, err := sp.db.Begin()
	if err != nil {
		t.Fatalf("sp.db.Begin: %v", err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO kv(k,v) VALUES('lock_convoy_probe','1')`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("tx write: %v", err)
	}

	checkFast := func(desc string, fn func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn()
		}()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			_ = tx.Rollback()
			t.Fatalf("%s blocked while primary sp.db writer connection was held", desc)
		}
	}

	// Worker lookup hits memory immediately without touching SQLite.
	checkFast("Show(worker)", func() {
		out, ok := sp.Show("wk-active")
		if !ok || !strings.Contains(out, "worker wk-active (codex)") {
			t.Errorf("Show(wk-active) = (%v, %q)", ok, out)
		}
	})
	// Missing non-trigger name skips SQLite triggers lookup completely.
	checkFast("Show(missing-non-trigger)", func() {
		if out, ok := sp.Show("nonexistent-worker-xyz"); ok || out != "" {
			t.Errorf("Show(nonexistent-worker-xyz) = (%v, %q), want (false, empty)", ok, out)
		}
	})
	// Cold entry, cold trigger, and thread with cold trigger resolve via roDB
	// without waiting on sp.db's busy single connection.
	checkFast("Show(cold-entry)", func() {
		out, ok := sp.Show("e1")
		if !ok || !strings.Contains(out, "cold sqlite entry body") || !strings.Contains(out, "triggers: #t2") {
			t.Errorf("Show(e1) = (%v, %q)", ok, out)
		}
	})
	checkFast("Show(cold-trigger)", func() {
		out, ok := sp.Show("#t2")
		if !ok || !strings.Contains(out, "cold sqlite trigger payload") {
			t.Errorf("Show(#t2) = (%v, %q)", ok, out)
		}
	})
	checkFast("Show(thread-with-cold-trigger)", func() {
		out, ok := sp.Show(mainThread)
		if !ok || !strings.Contains(out, "thread chat:main") || !strings.Contains(out, "#t2") {
			t.Errorf("Show(chat:main) = (%v, %q)", ok, out)
		}
	})
	if err := tx.Rollback(); err != nil {
		t.Fatalf("tx.Rollback: %v", err)
	}

	// 2) Prove sp.show() releases sp.mu BEFORE hitting SQLite even when roDB is
	//    nil (fallback to single-connection sp.db): holding sp.db must NEVER
	//    cause a lock convoy that blocks sp.mu.Lock() or Show(worker)!
	fallbackDir := t.TempDir()
	fallbackDB, err := openDB(filepath.Join(fallbackDir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB(fallback): %v", err)
	}
	t.Cleanup(func() { _ = fallbackDB.Close() })
	spNoRO := &Super{
		s:    &Server{home: fallbackDir, dataDir: fallbackDir},
		db:   fallbackDB,
		dir:  fallbackDir,
		st:   defaultState(fallbackDir),
		subs: map[chan struct{}]bool{},
	}
	spNoRO.st.Triggers = []*Trigger{coldTrig}
	spNoRO.st.Workers["wk-fast"] = &Worker{
		Name: "wk-fast", Kind: "claude", Status: "working", Thread: mainThread,
		Cwd: fallbackDir, Task: "fast path", CreatedBy: routerName, CreatedAt: now,
	}
	spNoRO.changedLocked()
	spNoRO.flush()
	spNoRO.st.Triggers = nil

	blockTx, err := fallbackDB.Begin()
	if err != nil {
		t.Fatalf("fallbackDB.Begin: %v", err)
	}
	trigDone := make(chan string, 1)
	go func() {
		out, _ := spNoRO.Show("t2")
		trigDone <- out
	}()
	// Give Show("t2") time to unlock sp.mu and block waiting on fallbackDB's single conn.
	time.Sleep(40 * time.Millisecond)

	// While Show("t2") is blocked on SQLite, both spNoRO.mu and Show("wk-fast") MUST remain unblocked.
	lockOK := make(chan struct{})
	go func() {
		spNoRO.mu.Lock()
		_ = len(spNoRO.st.Workers)
		spNoRO.mu.Unlock()
		if out, ok := spNoRO.Show("wk-fast"); !ok || !strings.Contains(out, "worker wk-fast") {
			t.Errorf("Show(wk-fast) while fallback DB blocked = (%v, %q)", ok, out)
		}
		close(lockOK)
	}()
	select {
	case <-lockOK:
	case <-time.After(400 * time.Millisecond):
		_ = blockTx.Rollback()
		t.Fatal("LOCK CONVOY REGRESSION: sp.mu or Show(worker) blocked while Show(t2) waited on SQLite")
	}

	_ = blockTx.Rollback()
	select {
	case out := <-trigDone:
		if !strings.Contains(out, "cold sqlite trigger payload") {
			t.Fatalf("Show(t2) after tx release = %q", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Show(t2) after releasing fallbackDB tx")
	}
}

func TestReadOnlyDBPoolIsolationConcurrentReadsAndMaintenance(t *testing.T) {
	t.Parallel()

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

	if sp.roDB == nil {
		t.Fatal("expected sp.roDB to be opened")
	}
	// 1) Read-only pool must reject writes.
	if _, err := sp.roDB.Exec(`INSERT INTO kv(k,v) VALUES('must_fail','1')`); err == nil {
		t.Fatal("expected write on sp.roDB to fail, but succeeded")
	}

	// 2) Read-after-write visibility across WAL connections.
	if err := sp.saveKV("wal_vis_key", "wal_vis_val"); err != nil {
		t.Fatalf("saveKV: %v", err)
	}
	if got, ok := sp.loadKV("wal_vis_key"); !ok || got != "wal_vis_val" {
		t.Fatalf("loadKV via roDB = (%q, %v), want (wal_vis_val, true)", got, ok)
	}

	// 3) Seed entries + concurrent stress: writer flushing & mutating while
	//    multiple goroutines concurrently call Show, DBHealth, and readDB queries.
	now := time.Now().UTC().Truncate(time.Second)
	sp.mu.Lock()
	for i := 1; i <= 25; i++ {
		e := &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "user",
			Thread: mainThread,
			Text:   fmt.Sprintf("concurrent-wal-entry-%d", i),
			At:     now.Add(time.Duration(i) * time.Second),
		}
		sp.st.Entries = append(sp.st.Entries, e)
		sp.st.Triggers = append(sp.st.Triggers, &Trigger{
			ID:     fmt.Sprintf("t%d", i),
			Source: "chat",
			Thread: mainThread,
			From:   "human",
			Text:   fmt.Sprintf("concurrent-wal-trig-%d", i),
			Entry:  e.ID,
			At:     e.At,
			Action: "respond",
			Status: "delivered",
		})
	}
	sp.st.Workers["wk-race"] = &Worker{
		Name: "wk-race", Kind: "codex", Status: "working", Thread: mainThread,
		Cwd: home, Task: "race stress", CreatedBy: routerName, CreatedAt: now,
	}
	sp.st.Seq = 30
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Evict oldest 10 entries/triggers from memory to exercise SQLite fallback under contention.
	sp.mu.Lock()
	sp.st.Entries = sp.st.Entries[10:]
	sp.st.Triggers = sp.st.Triggers[10:]
	sp.mu.Unlock()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			sp.mu.Lock()
			sp.st.Workers["wk-race"].Status = fmt.Sprintf("working-%d", i%3)
			sp.addEntryLocked("calico", mainThread, fmt.Sprintf("live-msg-%d", i), "", "")
			sp.mu.Unlock()
			if i%5 == 0 {
				sp.flush()
			}
		}
		close(stop)
	}()
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				switch (id + i) % 4 {
				case 0:
					if out, ok := sp.Show("wk-race"); !ok || !strings.Contains(out, "worker wk-race") {
						t.Errorf("concurrent Show(wk-race) failed: ok=%v", ok)
						return
					}
				case 1:
					if out, ok := sp.Show("e3"); !ok || !strings.Contains(out, "concurrent-wal-entry-3") {
						t.Errorf("concurrent Show(e3) failed: ok=%v", ok)
						return
					}
				case 2:
					if out, ok := sp.Show("t5"); !ok || !strings.Contains(out, "concurrent-wal-trig-5") {
						t.Errorf("concurrent Show(t5) failed: ok=%v", ok)
						return
					}
				case 3:
					if _, err := sp.DBHealth(); err != nil {
						t.Errorf("concurrent DBHealth failed: %v", err)
						return
					}
				}
			}
		}(r)
	}
	wg.Wait()
	sp.flush()

	// 4) WAL TRUNCATE checkpoint and full DB maintenance (including VACUUM)
	//    must succeed cleanly while sp.roDB is open and warm.
	if _, err := walCheckpoint(sp.db, "TRUNCATE"); err != nil {
		t.Fatalf("walCheckpoint(TRUNCATE) with open roDB: %v", err)
	}
	opts := defaultDBMaintenanceOpts()
	opts.AllowFullVacuum = true
	if _, err := sp.runDBMaintenance(now.Add(48*time.Hour), opts); err != nil {
		t.Fatalf("runDBMaintenance with open roDB: %v", err)
	}
	if got, ok := sp.loadKV("wal_vis_key"); !ok || got != "wal_vis_val" {
		t.Fatalf("roDB read after maintenance = (%q, %v), want (wal_vis_val, true)", got, ok)
	}
}

func seedHeavyPerfSuper(t *testing.T, sp *Super, activeCount, endedCount, entryCount int) {
	t.Helper()
	now := sp.now()
	sp.mu.Lock()
	for i := 1; i <= entryCount; i++ {
		topic := fmt.Sprintf("topic-%02d", (i%10)+1)
		e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("Message %03d: %s", i, strings.Repeat("Structured progress update with context. ", 25)), "", "")
		e.Topic = topic
	}
	for i := 1; i <= activeCount; i++ {
		name := fmt.Sprintf("wk-active-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name:      name,
			Label:     fmt.Sprintf("Active Job %02d", i),
			Kind:      "codex",
			Status:    "working",
			PaneID:    fmt.Sprintf("w1:p%d", i),
			Session:   fmt.Sprintf("sess-active-%02d", i),
			Thread:    mainThread,
			Topic:     fmt.Sprintf("topic-%02d", (i%10)+1),
			Task:      fmt.Sprintf("Active worker task %02d: %s", i, strings.Repeat("detailed requirements ", 30)),
			CreatedBy: routerName,
			CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
	}
	for i := 1; i <= endedCount; i++ {
		name := fmt.Sprintf("wk-ended-%03d", i)
		endedAt := now.Add(-time.Duration(i+1) * time.Minute)
		sp.st.Workers[name] = &Worker{
			Name:       name,
			Label:      fmt.Sprintf("Archived Job %03d", i),
			Kind:       "claude",
			Status:     "done",
			Ended:      true,
			Session:    fmt.Sprintf("sess-ended-%03d", i),
			Thread:     mainThread,
			Topic:      fmt.Sprintf("topic-%02d", (i%10)+1),
			Task:       fmt.Sprintf("Archived task %03d: %s", i, strings.Repeat("historical prompt text ", 20)),
			LastReport: fmt.Sprintf("Archived report %03d: %s", i, strings.Repeat("verification summary ", 10)),
			CreatedBy:  routerName,
			CreatedAt:  endedAt.Add(-5 * time.Minute),
			EndedAt:    endedAt,
			ReportAt:   endedAt,
		}
	}
	sp.changedLocked()
	sp.mu.Unlock()
}

func TestSuperSnapshotETag304FastPathLatencyAndInvalidation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var rpcCount atomic.Int64
	var routerStatus atomic.Value
	routerStatus.Store("idle")
	srv := &Server{
		herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		token:   "tok",
		home:    home,
		dataDir: dataDir,
	}
	// 80ms mock RPC delay simulates a remote node RTT like mac.
	srv.herdr.local.conn = newDynamicMockHerdrConn(80*time.Millisecond, &rpcCount, &routerStatus)
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.closeReadDB()
		_ = sp.db.Close()
	})
	seedHeavyPerfSuper(t, sp, 15, 220, 60)
	// Serve the workers as a restarted Hub loads them from disk.
	sp.flush()
	sp.closeReadDB()
	if err := sp.db.Close(); err != nil {
		t.Fatal(err)
	}
	if sp, err = newSuper(srv, dataDir); err != nil {
		t.Fatalf("reload newSuper: %v", err)
	}
	if len(sp.st.Workers) != 235 {
		t.Fatalf("reloaded %d workers, want 235", len(sp.st.Workers))
	}
	srv.sup = sp

	// Simulate active Hub background loop keeping liveSnapshot fresh (as Super.Run does in prod).
	sp.liveLoopRunning.Store(true)
	t.Cleanup(func() { sp.liveLoopRunning.Store(false) })

	h := srv.Routes()
	doGET := func(path, inm string) (*httptest.ResponseRecorder, time.Duration) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer tok")
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, req)
		return rec, time.Since(start)
	}

	// 1) Initial full GET /api/super -> 200 OK (~200+ KiB raw, includes remote RTT).
	rec200, dur200 := doGET("/api/super", "")
	if rec200.Code != http.StatusOK {
		t.Fatalf("GET /api/super = %d", rec200.Code)
	}
	etag1 := rec200.Header().Get("ETag")
	if etag1 == "" || rec200.Body.Len() < 100*1024 {
		t.Fatalf("unexpected /api/super response: etag=%q len=%d", etag1, rec200.Body.Len())
	}

	// 2) 10 conditional GETs with matching If-None-Match -> 0 RPCs, 0 JSON marshal, p50 < 2ms!
	rpcBefore304 := rpcCount.Load()
	samples := make([]time.Duration, 0, 10)
	for i := 0; i < 10; i++ {
		inm := etag1
		if i%2 == 1 {
			inm = "W/" + etag1
		}
		rec304, d := doGET("/api/super", inm)
		if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
			t.Fatalf("iter %d: got status=%d bodyLen=%d, want 304 empty", i, rec304.Code, rec304.Body.Len())
		}
		samples = append(samples, d)
	}
	if gotRPC := rpcCount.Load() - rpcBefore304; gotRPC != 0 {
		t.Fatalf("304 fast-path executed %d Herdr RPCs, want 0", gotRPC)
	}
	slices.Sort(samples)
	p50 := samples[len(samples)/2]
	if p50 >= 2*time.Millisecond {
		t.Fatalf("304 fast-path p50 = %v, want < 2ms (samples=%v)", p50, samples)
	}
	t.Logf("/api/super 200 (%d B): %v -> 304 fast-path p50: %v (min=%v max=%v, 0 RPCs)",
		rec200.Body.Len(), dur200, p50, samples[0], samples[len(samples)-1])

	// 3) ?workers=all uses an independent cache slot and does not collide with default ETag.
	recAll, _ := doGET("/api/super?workers=all", etag1)
	if recAll.Code != http.StatusOK || recAll.Header().Get("ETag") == etag1 {
		t.Fatalf("GET /api/super?workers=all status=%d etag=%q (default=%q)", recAll.Code, recAll.Header().Get("ETag"), etag1)
	}
	recAll304, _ := doGET("/api/super?workers=all", recAll.Header().Get("ETag"))
	if recAll304.Code != http.StatusNotModified {
		t.Fatalf("GET /api/super?workers=all matching ETag = %d, want 304", recAll304.Code)
	}

	// 4) Mutation invalidates cache immediately: new entry -> 200 OK with new ETag.
	sp.mu.Lock()
	sp.addEntryLocked("calico", mainThread, "fresh-invalidation-entry", "", "")
	sp.mu.Unlock()
	recAfterEntry, _ := doGET("/api/super", etag1)
	if recAfterEntry.Code != http.StatusOK || !strings.Contains(recAfterEntry.Body.String(), "fresh-invalidation-entry") {
		t.Fatalf("after addEntry: status=%d, expected 200 with new entry", recAfterEntry.Code)
	}
	etag2 := recAfterEntry.Header().Get("ETag")

	// 5) Worker status change invalidates cache immediately.
	sp.mu.Lock()
	sp.st.Workers["wk-active-01"].Status = "idle"
	sp.changedLocked()
	sp.mu.Unlock()
	recAfterWorker, _ := doGET("/api/super", etag2)
	if recAfterWorker.Code != http.StatusOK || recAfterWorker.Header().Get("ETag") == etag2 {
		t.Fatalf("after worker status change: status=%d etag=%q", recAfterWorker.Code, recAfterWorker.Header().Get("ETag"))
	}
	etag3 := recAfterWorker.Header().Get("ETag")

	// 6) Disk memory/tasks/*.md change invalidates cache immediately.
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(tasksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "t1.md"), []byte("# Task\n- [ ] step\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recAfterTask, _ := doGET("/api/super", etag3)
	if recAfterTask.Code != http.StatusOK || recAfterTask.Header().Get("ETag") == etag3 {
		t.Fatalf("after tasks dir edit: status=%d etag=%q", recAfterTask.Code, recAfterTask.Header().Get("ETag"))
	}
	etag4 := recAfterTask.Header().Get("ETag")

	// 7) Live herdr status change without background loop active is never served stale.
	sp.liveLoopRunning.Store(false)
	routerStatus.Store("working")
	recAfterLive, _ := doGET("/api/super", etag4)
	if recAfterLive.Code != http.StatusOK || !strings.Contains(recAfterLive.Body.String(), `"status":"working"`) {
		t.Fatalf("after live herdr status change: status=%d, expected 200 with working router", recAfterLive.Code)
	}
}

func TestSSESlimEndedWorkerIndexPayloadAndCoalescing(t *testing.T) {
	t.Parallel()

	// 1) Verify marshalSuperViewWithSlim produces fullJSON byte-for-byte identical to json.Marshal(sv).
	srv, sp, _, _, ts := newBroadcasterTestServer(t, 2*time.Millisecond, 10*time.Second)
	t.Cleanup(func() { sp.closeReadDB() })
	seedHeavyPerfSuper(t, sp, 15, 220, 60)

	sv := srv.superStateWithLive(nil)
	if len(sv.EndedWorkerIndex) != 205 {
		t.Fatalf("EndedWorkerIndex len = %d, want 205", len(sv.EndedWorkerIndex))
	}
	wantFull, err := json.Marshal(sv)
	if err != nil {
		t.Fatalf("json.Marshal(sv): %v", err)
	}
	res, _, _, idxHash, err := marshalSuperViewWithSlim(sv, nil, nil, "")
	if err != nil {
		t.Fatalf("marshalSuperViewWithSlim: %v", err)
	}
	fullJSON, slimJSON := res.fullJSON, res.slimJSON
	if !bytes.Equal(fullJSON, wantFull) {
		t.Fatalf("marshalSuperViewWithSlim fullJSON mismatch vs json.Marshal(sv): got %dB want %dB", len(fullJSON), len(wantFull))
	}
	if idxHash == "" || res.hashes.topics == "" || len(slimJSON) >= len(fullJSON)-40*1024 {
		t.Fatalf("expected >=40 KiB slimming: full=%dB slim=%dB hashes=%+v", len(fullJSON), len(slimJSON), res.hashes)
	}
	t.Logf("SSE single-frame slimming: full=%d B (%.1f KiB) -> slim=%d B (%.1f KiB), saved=%d B (-%.1f%%)",
		len(fullJSON), float64(len(fullJSON))/1024,
		len(slimJSON), float64(len(slimJSON))/1024,
		len(fullJSON)-len(slimJSON),
		100*float64(len(fullJSON)-len(slimJSON))/float64(len(fullJSON)))

	// 2) Verify default effectiveCoalesceInterval is 1.5s for production 1s pollInterval.
	prodBC := &stateBroadcaster{pollInterval: 1 * time.Second}
	if got := prodBC.effectiveCoalesceInterval(prodBC.pollInterval); got != defaultSuperCoalesceInterval {
		t.Fatalf("effectiveCoalesceInterval(1s) = %v, want %v", got, defaultSuperCoalesceInterval)
	}

	// 3) End-to-end SSE test: first frame full, incremental slim, archive change full, archive clear full.
	bc := srv.broadcaster()
	bc.coalesceInterval = 800 * time.Millisecond

	frames, cancel := startSSETestReader(t, ts.URL+"/api/super/events", "tok")
	defer cancel()

	// Frame 1 (cold connect): MUST include full ended_worker_index (205 entries).
	f1 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super"
	}, "initial full super SSE frame")
	var v1 superView
	if err := json.Unmarshal([]byte(f1.data), &v1); err != nil {
		t.Fatalf("unmarshal f1: %v", err)
	}
	if len(v1.EndedWorkerIndex) != 205 || v1.EndedWorkerIndexUnchanged {
		t.Fatalf("f1 expected 205 EndedWorkerIndex and unchanged=false, got len=%d unchanged=%v", len(v1.EndedWorkerIndex), v1.EndedWorkerIndexUnchanged)
	}

	// Frame 2: burst 10 rapid worker status flips within <800ms -> coalesced into 1 trailing SLIM frame!
	buildsBeforeBurst := bc.superBuilds.Load()
	for i := 0; i < 10; i++ {
		sp.mu.Lock()
		sp.st.Workers["wk-active-01"].Status = fmt.Sprintf("working-burst-%d", i)
		sp.changedLocked()
		sp.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	f2 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "working-burst-9")
	}, "coalesced slim worker frame")
	var v2 superView
	if err := json.Unmarshal([]byte(f2.data), &v2); err != nil {
		t.Fatalf("unmarshal f2: %v", err)
	}
	if !v2.EndedWorkerIndexUnchanged || len(v2.EndedWorkerIndex) != 0 {
		t.Fatalf("f2 expected slim frame (unchanged=true, len=0), got unchanged=%v len=%d", v2.EndedWorkerIndexUnchanged, len(v2.EndedWorkerIndex))
	}
	if len(f2.data) >= len(f1.data)-40*1024 {
		t.Fatalf("expected f2 slim payload to drop >=40 KiB: f1=%dB f2=%dB", len(f1.data), len(f2.data))
	}
	burstBuilds := bc.superBuilds.Load() - buildsBeforeBurst
	if burstBuilds > 2 {
		t.Fatalf("expected 10 rapid worker updates to coalesce into <=2 builds, got %d (coalesced=%d)", burstBuilds, bc.superCoalesced.Load())
	}
	if bc.superCoalesced.Load() == 0 {
		t.Fatalf("expected superCoalesced > 0 during rapid worker burst")
	}
	t.Logf("10 rapid worker flips in 100ms -> builds=%d coalesced=%d, f1=%dB -> f2(slim)=%dB",
		burstBuilds, bc.superCoalesced.Load(), len(f1.data), len(f2.data))

	// Frame 3: Urgent human chat entry right inside the 800ms coalesce window MUST bypass
	//          coalescing immediately (zero superCoalesced increment, well under 800ms)
	//          AND still stay slim because ended_worker_index did not change!
	coalescedBeforeChat := bc.superCoalesced.Load()
	chatStart := time.Now()
	sp.mu.Lock()
	sp.addEntryLocked("calico", mainThread, "urgent-human-chat-bypass", "", "")
	sp.mu.Unlock()
	f3 := waitSSEFrame(t, frames, 2*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "urgent-human-chat-bypass")
	}, "urgent chat bypass frame")
	chatElapsed := time.Since(chatStart)
	if bc.superCoalesced.Load() != coalescedBeforeChat {
		t.Fatalf("urgent chat entry was coalesced (before=%d after=%d)", coalescedBeforeChat, bc.superCoalesced.Load())
	}
	if chatElapsed >= 500*time.Millisecond {
		t.Fatalf("urgent chat update took %v, expected immediate bypass well below 800ms coalesce window", chatElapsed)
	}
	var v3 superView
	if err := json.Unmarshal([]byte(f3.data), &v3); err != nil {
		t.Fatalf("unmarshal f3: %v", err)
	}
	if !v3.EndedWorkerIndexUnchanged || len(v3.EndedWorkerIndex) != 0 {
		t.Fatalf("f3 expected slim frame when archive unchanged: unchanged=%v len=%d", v3.EndedWorkerIndexUnchanged, len(v3.EndedWorkerIndex))
	}

	// Frame 4: New ended worker changes ended_worker_index -> MUST push FULL updated index!
	sp.mu.Lock()
	endedAt := sp.now().Add(-10 * time.Hour)
	sp.st.Workers["wk-ended-new-archive"] = &Worker{
		Name: "wk-ended-new-archive", Label: "Fresh Archive", Kind: "claude",
		Status: "done", Ended: true, Session: "sess-fresh-archive",
		Thread: mainThread, CreatedBy: routerName, CreatedAt: endedAt.Add(-time.Minute), EndedAt: endedAt,
	}
	sp.changedLocked()
	sp.mu.Unlock()
	f4 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "wk-ended-new-archive")
	}, "archive-changed full frame")
	var v4 superView
	if err := json.Unmarshal([]byte(f4.data), &v4); err != nil {
		t.Fatalf("unmarshal f4: %v", err)
	}
	if v4.EndedWorkerIndexUnchanged || len(v4.EndedWorkerIndex) != 206 {
		t.Fatalf("f4 expected full updated index (len=206, unchanged=false), got len=%d unchanged=%v", len(v4.EndedWorkerIndex), v4.EndedWorkerIndexUnchanged)
	}

	// Frame 5: Client connecting with ?super_etag matching latest full ETag skips initial push,
	//          then receives SLIM frame directly on next worker status change!
	dedupFrames, dedupCancel := startSSETestReader(t, ts.URL+"/api/super/events?super_etag="+f4.id, "tok")
	defer dedupCancel()
	select {
	case unexpected := <-dedupFrames:
		t.Fatalf("expected matching ?super_etag to skip initial frame, got %s (%dB)", unexpected.event, len(unexpected.data))
	case <-time.After(100 * time.Millisecond):
	}
	sp.mu.Lock()
	sp.st.Workers["wk-active-02"].Status = "idle"
	sp.changedLocked()
	sp.mu.Unlock()
	fDedup := waitSSEFrame(t, dedupFrames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super"
	}, "post-dedup slim frame")
	var vDedup superView
	if err := json.Unmarshal([]byte(fDedup.data), &vDedup); err != nil {
		t.Fatalf("unmarshal fDedup: %v", err)
	}
	if !vDedup.EndedWorkerIndexUnchanged || len(vDedup.EndedWorkerIndex) != 0 {
		t.Fatalf("post-dedup incremental frame expected slim (unchanged=true, len=0), got unchanged=%v len=%d",
			vDedup.EndedWorkerIndexUnchanged, len(vDedup.EndedWorkerIndex))
	}

	// Frame 6: Clearing all archived ended workers -> MUST emit full frame with
	//          unchanged=false and empty ended_worker_index so clients clear stale cache.
	sp.mu.Lock()
	for name, w := range sp.st.Workers {
		if w != nil && w.Ended {
			delete(sp.st.Workers, name)
		}
	}
	sp.addEntryLocked("calico", mainThread, "archive-cleared-marker", "", "")
	sp.mu.Unlock()
	f6 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "archive-cleared-marker")
	}, "archive-cleared frame")
	var v6 superView
	if err := json.Unmarshal([]byte(f6.data), &v6); err != nil {
		t.Fatalf("unmarshal f6: %v", err)
	}
	if v6.EndedWorkerIndexUnchanged || len(v6.EndedWorkerIndex) != 0 {
		t.Fatalf("f6 after archive cleared expected unchanged=false len=0, got unchanged=%v len=%d",
			v6.EndedWorkerIndexUnchanged, len(v6.EndedWorkerIndex))
	}
}

func TestSSESlimTopicsThreadsAndColdThreadCompaction(t *testing.T) {
	t.Parallel()

	srv, sp, _, _, ts := newBroadcasterTestServer(t, 2*time.Millisecond, 10*time.Second)
	t.Cleanup(func() { sp.closeReadDB() })

	now := sp.now()
	sp.mu.Lock()
	sp.st.Threads[mainThread] = &Thread{ID: mainThread, Title: "Main", LastAt: now}

	// Seed 40 historical cold topics (>48h old, outside visible notebook window and chat tail)
	// each with historical ended workers so they project into v.Threads via 14d cold recall.
	var coldEntries []*Entry
	for i := 0; i < 40; i++ {
		tp := fmt.Sprintf("cold-project-%02d", i)
		baseAt := now.Add(-time.Duration(48+i*2) * time.Hour)
		root := &Entry{
			ID: sp.st.nextID("e"), Thread: mainThread, Role: "user",
			Text: fmt.Sprintf("Kick off %s analysis", tp), Topic: tp, At: baseAt,
		}
		mid := &Entry{
			ID: sp.st.nextID("e"), Thread: mainThread, Role: "calico",
			Text: fmt.Sprintf("Running workers for %s", tp), Topic: tp, At: baseAt.Add(time.Minute),
			Re: &Quote{Entry: root.ID},
		}
		last := &Entry{
			ID: sp.st.nextID("e"), Thread: mainThread, Role: "calico",
			Text: fmt.Sprintf("Wrapped up %s cleanly", tp), Topic: tp, At: baseAt.Add(2 * time.Minute),
			Re: &Quote{Entry: mid.ID},
		}
		coldEntries = append(coldEntries, root, mid, last)

		// 6 historical workers (>24h ended, not in /api/super snapshot) per cold topic.
		for j := 0; j < 6; j++ {
			wn := fmt.Sprintf("wk-old-%02d-%02d", i, j)
			endedAt := baseAt.Add(time.Duration(j+1) * time.Minute)
			sp.st.Workers[wn] = &Worker{
				Name: wn, Label: fmt.Sprintf("Old %02d-%02d", i, j), Kind: "codex",
				Status: "done", Ended: true, Session: fmt.Sprintf("s-old-%02d-%02d", i, j),
				Thread: mainThread, Topic: tp, OriginEntry: root.ID, CreatedBy: routerName,
				CreatedAt: endedAt.Add(-time.Minute), EndedAt: endedAt, ReportAt: endedAt,
			}
		}
	}
	// Attach one recently ended worker (<6h, present in /api/super) to cold-project-00
	// so we verify cold compaction preserves snapshot-visible worker links while pruning old ones.
	recentEndedAt := now.Add(-2 * time.Hour)
	sp.st.Workers["wk-recent-cold-link"] = &Worker{
		Name: "wk-recent-cold-link", Label: "Recent Cold Followup", Kind: "claude",
		Status: "done", Ended: true, Session: "s-recent-cold", Thread: mainThread,
		Topic: "cold-project-00", CreatedBy: routerName,
		CreatedAt: recentEndedAt.Add(-5 * time.Minute), EndedAt: recentEndedAt, ReportAt: recentEndedAt,
	}

	// Persist cold entries to SQLite, then fill in-memory window with 220 fresh chat entries
	// so cold topics are strictly off-window and recalled via 14d SQLite cold recall.
	sp.st.Entries = append(sp.st.Entries, coldEntries...)
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatalf("flush cold entries: %v", err)
	}
	sp.mu.Lock()
	sp.st.Entries = nil

	// Active visible topics (within 24h & tail window) + active workers.
	for i := 0; i < 6; i++ {
		tp := fmt.Sprintf("active-topic-%02d", i)
		e1 := sp.addEntryLocked("user", mainThread, fmt.Sprintf("Discuss %s details", tp), "", "")
		e1.Topic = tp
		e1.At = now.Add(-time.Duration(30-i) * time.Minute)
		e2 := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("Working on %s", tp), "", "")
		e2.Topic = tp
		e2.Re = &Quote{Entry: e1.ID}
		e2.At = now.Add(-time.Duration(25-i) * time.Minute)
		e3 := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("Milestone ready for %s", tp), "", "")
		e3.Topic = tp
		e3.Re = &Quote{Entry: e2.ID}
		e3.At = now.Add(-time.Duration(20-i) * time.Minute)
	}
	// Pad tail entries past superTopicsMinTail (200) so cold threads stay strictly outside v.Entries.
	for i := 0; i < 205; i++ {
		e := sp.addEntryLocked("user", mainThread, fmt.Sprintf("Tail chatter %03d", i), "", "")
		e.Topic = "active-topic-00"
		e.At = now.Add(-time.Duration(205-i) * time.Second)
	}
	// Add an in-window warm thread (2 untagged user messages inside v.Entries, NOT visible in notebook -> stays in v.Threads, overlaps v.Entries).
	warmRoot := sp.addEntryLocked("user", mainThread, "Quick untagged follow-up 1", "", "")
	warmRoot.At = now.Add(-5 * time.Second)
	warmReply := sp.addEntryLocked("user", mainThread, "Quick untagged follow-up 2", "", "")
	warmReply.Re = &Quote{Entry: warmRoot.ID}
	warmReply.At = now.Add(-4 * time.Second)
	sp.st.Workers["wk-live-sse"] = &Worker{
		Name: "wk-live-sse", Label: "Live Worker", Kind: "codex", Status: "working",
		PaneID: "w1:p1", Session: "s-live-sse", Thread: mainThread, Topic: "active-topic-00",
		CreatedBy: routerName, CreatedAt: now.Add(-10 * time.Minute),
	}
	// Seed enough recent ended workers to populate EndedWorkerIndex as well.
	for i := 0; i < 25; i++ {
		wn := fmt.Sprintf("wk-ended-idx-%02d", i)
		ea := now.Add(-time.Duration(30+i) * time.Minute)
		sp.st.Workers[wn] = &Worker{
			Name: wn, Label: fmt.Sprintf("Ended %02d", i), Kind: "claude",
			Status: "done", Ended: true, Session: fmt.Sprintf("s-ei-%02d", i),
			Thread: mainThread, Topic: "active-topic-01", CreatedBy: routerName,
			CreatedAt: ea.Add(-time.Minute), EndedAt: ea, ReportAt: ea,
		}
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatalf("flush warm entries: %v", err)
	}

	// 1) GET /api/super returns full contract (never *_unchanged) with compacted cold threads.
	reqSuper := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	reqSuper.Header.Set("Authorization", "Bearer tok")
	recSuper := httptest.NewRecorder()
	srv.Routes().ServeHTTP(recSuper, reqSuper)
	if recSuper.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d body=%s", recSuper.Code, recSuper.Body.String())
	}
	var httpView superView
	if err := json.Unmarshal(recSuper.Body.Bytes(), &httpView); err != nil {
		t.Fatalf("decode GET /api/super: %v", err)
	}
	if httpView.TopicsUnchanged || httpView.ThreadsUnchanged || httpView.EndedWorkerIndexUnchanged {
		t.Fatalf("GET /api/super must never set *_unchanged flags: topics=%v threads=%v ended=%v",
			httpView.TopicsUnchanged, httpView.ThreadsUnchanged, httpView.EndedWorkerIndexUnchanged)
	}
	if len(httpView.Topics) < 6 || len(httpView.Threads) < 40 || len(httpView.EndedWorkerIndex) == 0 {
		t.Fatalf("unexpected fixture counts: topics=%d threads=%d endedIdx=%d",
			len(httpView.Topics), len(httpView.Threads), len(httpView.EndedWorkerIndex))
	}

	// Verify cold thread compaction vs warm overlapping thread preservation.
	var cold0, cold1, warm *SuperTopicView
	for i := range httpView.Threads {
		th := &httpView.Threads[i]
		switch {
		case th.Topic == "cold-project-00":
			cold0 = th
		case th.Topic == "cold-project-01":
			cold1 = th
		case th.RootID == warmRoot.ID:
			warm = th
		}
	}
	if cold0 == nil || cold1 == nil || warm == nil {
		t.Fatalf("missing expected threads: cold0=%v cold1=%v warm=%v", cold0 != nil, cold1 != nil, warm != nil)
	}
	if len(warm.EntryIDs) != 2 || len(warm.ParentIDs) == 0 {
		t.Fatalf("warm overlapping thread must retain entry_ids and parent_ids: %+v", warm)
	}
	if len(cold1.EntryIDs) != 0 || len(cold1.ParentIDs) != 0 || len(cold1.WorkerReports) != 0 || cold1.MissingRoot != nil {
		t.Fatalf("cold non-overlapping thread should prune off-window fields: %+v", cold1)
	}
	if len(cold1.Workers) != 0 || len(cold1.WorkerLinks) != 0 || !cold1.WorkerLinksTrimmed {
		t.Fatalf("cold thread without snapshot workers should prune workers/worker_links and set WorkerLinksTrimmed=true: %+v", cold1)
	}
	if cold1.FocusID != "" {
		t.Fatalf("cold thread with focus_id==latest_id should omit redundant focus_id, got %q", cold1.FocusID)
	}
	if cold1.RootID == "" || cold1.LatestID == "" || cold1.Title == "" || cold1.TotalCount < 2 {
		t.Fatalf("cold thread must keep core identity/search fields: %+v", cold1)
	}
	// cold0 has one recently ended worker present in /api/super -> MUST be preserved while 6 old workers pruned!
	if len(cold0.Workers) != 1 || cold0.Workers[0] != "wk-recent-cold-link" || len(cold0.WorkerLinks) != 1 || !cold0.WorkerLinksTrimmed {
		t.Fatalf("cold0 should keep only snapshot-visible worker wk-recent-cold-link: workers=%v links=%v trimmed=%v",
			cold0.Workers, cold0.WorkerLinks, cold0.WorkerLinksTrimmed)
	}

	// Verify /api/super/topics/view still returns COMPLETE untrimmed workers/links for cold1 (no cache mutation).
	reqView := httptest.NewRequest(http.MethodGet, "/api/super/topics/view?entry="+cold1.RootID, nil)
	reqView.Header.Set("Authorization", "Bearer tok")
	recView := httptest.NewRecorder()
	srv.Routes().ServeHTTP(recView, reqView)
	if recView.Code != http.StatusOK {
		t.Fatalf("GET /api/super/topics/view status=%d body=%s", recView.Code, recView.Body.String())
	}
	var detail struct {
		Topic SuperTopicView `json:"topic"`
	}
	if err := json.Unmarshal(recView.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode topics/view: %v", err)
	}
	if len(detail.Topic.Workers) != 6 || len(detail.Topic.WorkerLinks) != 6 || detail.Topic.WorkerLinksTrimmed {
		t.Fatalf("topics/view must return complete untrimmed workers/links for cold1: workers=%d links=%d trimmed=%v",
			len(detail.Topic.Workers), len(detail.Topic.WorkerLinks), detail.Topic.WorkerLinksTrimmed)
	}

	// 2) Verify marshalSuperViewWithSlim produces fullJSON byte-for-byte identical to json.Marshal(sv).
	sv := srv.superStateWithLive(nil)
	wantFull, err := json.Marshal(sv)
	if err != nil {
		t.Fatalf("json.Marshal(sv): %v", err)
	}
	marshaled, _, _, _, err := marshalSuperViewWithSlim(sv, nil, nil, "")
	if err != nil {
		t.Fatalf("marshalSuperViewWithSlim: %v", err)
	}
	if !bytes.Equal(marshaled.fullJSON, wantFull) {
		t.Fatalf("fullJSON mismatch vs json.Marshal(sv): got %dB want %dB", len(marshaled.fullJSON), len(wantFull))
	}
	if marshaled.hashes.topics == "" || marshaled.hashes.threads == "" || marshaled.hashes.endedWorker == "" {
		t.Fatalf("expected all 3 section hashes non-empty: %+v", marshaled.hashes)
	}

	// 3) End-to-end SSE test covering:
	//    - Frame 1 (initial): full topics + threads + ended_worker_index
	//    - Frame 2 (worker status flip): all 3 stripped (*_unchanged: true)
	//    - Frame 3 (chat message changes topics only): mixed frame (fresh topics, threads_unchanged + ended_worker_index_unchanged)
	//    - Frame 4 (?super_etag dedup): skips initial push, then receives all-3-unchanged slim frame
	//    - Frame 5 (clear all topics/threads/ended): emits neither arrays nor *_unchanged flags
	bc := srv.broadcaster()
	bc.coalesceInterval = -1 // immediate flush for deterministic test
	frames, cancel := startSSETestReader(t, ts.URL+"/api/super/events", "tok")
	defer cancel()

	f1 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool { return f.event == "super" }, "initial full frame")
	var v1 superView
	if err := json.Unmarshal([]byte(f1.data), &v1); err != nil {
		t.Fatalf("unmarshal f1: %v", err)
	}
	if v1.TopicsUnchanged || v1.ThreadsUnchanged || v1.EndedWorkerIndexUnchanged || len(v1.Topics) < 6 || len(v1.Threads) < 40 {
		t.Fatalf("f1 expected full snapshot: topics=%d(%v) threads=%d(%v) ended=%d(%v)",
			len(v1.Topics), v1.TopicsUnchanged, len(v1.Threads), v1.ThreadsUnchanged, len(v1.EndedWorkerIndex), v1.EndedWorkerIndexUnchanged)
	}

	// Frame 2: steady-state active worker heartbeat/status transition (working -> waiting)
	//          keeps ActiveWorkers identical -> ALL 3 sections stripped (*_unchanged: true)!
	sp.mu.Lock()
	sp.st.Workers["wk-live-sse"].Status = "waiting"
	sp.changedLocked()
	sp.mu.Unlock()
	f2 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, `"status":"waiting"`)
	}, "steady-state slim frame")
	var v2 superView
	if err := json.Unmarshal([]byte(f2.data), &v2); err != nil {
		t.Fatalf("unmarshal f2: %v", err)
	}
	if !v2.TopicsUnchanged || !v2.ThreadsUnchanged || !v2.EndedWorkerIndexUnchanged {
		t.Fatalf("f2 expected all 3 *_unchanged=true: topics=%v threads=%v ended=%v",
			v2.TopicsUnchanged, v2.ThreadsUnchanged, v2.EndedWorkerIndexUnchanged)
	}
	if len(v2.Topics) != 0 || len(v2.Threads) != 0 || len(v2.EndedWorkerIndex) != 0 {
		t.Fatalf("f2 slim frame must omit unchanged arrays: topics=%d threads=%d ended=%d",
			len(v2.Topics), len(v2.Threads), len(v2.EndedWorkerIndex))
	}
	t.Logf("SSE 3-section slimming: f1(full)=%d B -> f2(slim)=%d B (-%.1f%%)",
		len(f1.data), len(f2.data), 100*float64(len(f1.data)-len(f2.data))/float64(len(f1.data)))

	// Frame 3: chat message in active-topic-00 changes Topics ONLY -> mixed incremental frame!
	sp.mu.Lock()
	em := sp.addEntryLocked("calico", mainThread, "mixed-frame-topic-update", "", "")
	em.Topic = "active-topic-00"
	sp.changedLocked()
	sp.mu.Unlock()
	f3 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "mixed-frame-topic-update")
	}, "mixed partial slim frame")
	var v3 superView
	if err := json.Unmarshal([]byte(f3.data), &v3); err != nil {
		t.Fatalf("unmarshal f3: %v", err)
	}
	if v3.TopicsUnchanged || len(v3.Topics) < 6 {
		t.Fatalf("f3 expected fresh topics (unchanged=false, len>=6), got unchanged=%v len=%d", v3.TopicsUnchanged, len(v3.Topics))
	}
	if !v3.ThreadsUnchanged || len(v3.Threads) != 0 || !v3.EndedWorkerIndexUnchanged || len(v3.EndedWorkerIndex) != 0 {
		t.Fatalf("f3 expected threads & ended_worker_index unchanged=true: threads=%v(%d) ended=%v(%d)",
			v3.ThreadsUnchanged, len(v3.Threads), v3.EndedWorkerIndexUnchanged, len(v3.EndedWorkerIndex))
	}

	// Frame 4: ?super_etag dedup reconnect skips initial push, then receives all-3-unchanged slim frame.
	dedupFrames, dedupCancel := startSSETestReader(t, ts.URL+"/api/super/events?super_etag="+f3.id, "tok")
	defer dedupCancel()
	select {
	case unexpected := <-dedupFrames:
		t.Fatalf("expected matching ?super_etag to skip initial frame, got %s", unexpected.event)
	case <-time.After(100 * time.Millisecond):
	}
	sp.mu.Lock()
	sp.st.Workers["wk-live-sse"].Status = "working"
	sp.changedLocked()
	sp.mu.Unlock()
	f4 := waitSSEFrame(t, dedupFrames, 3*time.Second, func(f sseFrame) bool { return f.event == "super" }, "dedup slim frame")
	var v4 superView
	if err := json.Unmarshal([]byte(f4.data), &v4); err != nil {
		t.Fatalf("unmarshal f4: %v", err)
	}
	if !v4.TopicsUnchanged || !v4.ThreadsUnchanged || !v4.EndedWorkerIndexUnchanged {
		t.Fatalf("f4 post-dedup expected all 3 unchanged=true: topics=%v threads=%v ended=%v",
			v4.TopicsUnchanged, v4.ThreadsUnchanged, v4.EndedWorkerIndexUnchanged)
	}

	// Frame 5: Clearing topics, threads, and ended workers -> must omit arrays AND *_unchanged=false.
	sp.mu.Lock()
	sp.st.Entries = nil
	if sp.db != nil {
		_, _ = sp.db.Exec(`DELETE FROM entries`)
	}
	for k, w := range sp.st.Workers {
		if w != nil && w.Ended {
			delete(sp.st.Workers, k)
		}
	}
	sp.st.ChatRevision++
	sp.st.Workers["wk-live-sse"].Topic = ""
	sp.st.Workers["wk-live-sse"].Status = "cleared-state"
	sp.changedLocked()
	sp.mu.Unlock()
	f5 := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "super" && strings.Contains(f.data, "cleared-state")
	}, "cleared sections frame")
	var v5 superView
	if err := json.Unmarshal([]byte(f5.data), &v5); err != nil {
		t.Fatalf("unmarshal f5: %v", err)
	}
	if v5.TopicsUnchanged || v5.ThreadsUnchanged || v5.EndedWorkerIndexUnchanged ||
		len(v5.Topics) != 0 || len(v5.Threads) != 0 || len(v5.EndedWorkerIndex) != 0 {
		t.Fatalf("f5 after clear expected empty & unchanged=false: topics=%d(%v) threads=%d(%v) ended=%d(%v)",
			len(v5.Topics), v5.TopicsUnchanged, len(v5.Threads), v5.ThreadsUnchanged, len(v5.EndedWorkerIndex), v5.EndedWorkerIndexUnchanged)
	}
}

func BenchmarkSuperSnapshot304FastPathVsFull(b *testing.B) {
	home := b.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		b.Fatal(err)
	}
	srv := &Server{token: "tok", home: home, dataDir: dataDir}
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		b.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.closeReadDB()
		_ = sp.db.Close()
	}()
	srv.sup = sp

	now := sp.now()
	sp.mu.Lock()
	for i := 1; i <= 60; i++ {
		e := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("Bench msg %03d: %s", i, strings.Repeat("Structured response payload. ", 25)), "", "")
		e.Topic = fmt.Sprintf("topic-%02d", (i%10)+1)
	}
	for i := 1; i <= 15; i++ {
		name := fmt.Sprintf("wk-active-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name: name, Label: fmt.Sprintf("Active %02d", i), Kind: "codex", Status: "working",
			PaneID: fmt.Sprintf("w1:p%d", i), Session: fmt.Sprintf("s-a-%02d", i), Thread: mainThread,
			Topic: fmt.Sprintf("topic-%02d", (i%10)+1), Task: strings.Repeat("task text ", 40),
			CreatedBy: routerName, CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
	}
	for i := 1; i <= 220; i++ {
		name := fmt.Sprintf("wk-ended-%03d", i)
		endedAt := now.Add(-time.Duration(i+1) * time.Minute)
		sp.st.Workers[name] = &Worker{
			Name: name, Label: fmt.Sprintf("Ended %03d", i), Kind: "claude", Status: "done", Ended: true,
			Session: fmt.Sprintf("s-e-%03d", i), Thread: mainThread, Topic: fmt.Sprintf("topic-%02d", (i%10)+1),
			Task: strings.Repeat("ended task ", 20), CreatedBy: routerName,
			CreatedAt: endedAt.Add(-5 * time.Minute), EndedAt: endedAt, ReportAt: endedAt,
		}
	}
	sp.changedLocked()
	sp.mu.Unlock()

	h := srv.Routes()
	warmReq := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	warmReq.Header.Set("Authorization", "Bearer tok")
	warmRec := httptest.NewRecorder()
	h.ServeHTTP(warmRec, warmReq)
	etag := warmRec.Header().Get("ETag")

	b.Run("200_full_serialize", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
			req.Header.Set("Authorization", "Bearer tok")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})

	b.Run("304_etag_fast_path", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
			req.Header.Set("Authorization", "Bearer tok")
			req.Header.Set("If-None-Match", etag)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("status=%d", rec.Code)
			}
		}
	})
}
