package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func seedWidePerfDB(tb testing.TB, numEntries, numTriggers, numWorkers, numTimers int, seedSearch bool) (*Super, string) {
	tb.Helper()
	dir := tb.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC().Truncate(time.Second)
	tx, err := db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	entryStmt, err := tx.Prepare(insertEntrySQL)
	if err != nil {
		tb.Fatal(err)
	}
	trigStmt, err := tx.Prepare(insertTriggerSQL)
	if err != nil {
		tb.Fatal(err)
	}
	workerStmt, err := tx.Prepare(`INSERT INTO workers(name,created_at,label,origin_entry,data) VALUES(?,?,?,?,?)`)
	if err != nil {
		tb.Fatal(err)
	}
	timerStmt, err := tx.Prepare(`INSERT INTO timers(id,data) VALUES(?,?)`)
	if err != nil {
		tb.Fatal(err)
	}

	var searchDocs []searchDoc
	for i := 1; i <= numEntries; i++ {
		eid := fmt.Sprintf("e%d", i)
		role := "calico"
		if i%3 == 0 {
			role = "user"
		}
		topic := ""
		if i%2 == 0 {
			topic = fmt.Sprintf("Prod-Topic-%03d", i%180)
		}
		text := fmt.Sprintf("Message %d discussing pipeline status and verification checks.", i)
		if i%2 == 0 {
			text = fmt.Sprintf("Calico release batch %d: verified notebook, topics, and worker delivery on chat:main.", i)
		}
		at := now.Add(-time.Duration(numEntries-i) * time.Second).Add(time.Duration(i%997) * time.Millisecond)
		e := Entry{
			ID:     eid,
			Role:   role,
			Thread: mainThread,
			Topic:  topic,
			Text:   text,
			At:     at,
		}
		raw, _ := json.Marshal(&e)
		if _, err := entryStmt.Exec(e.ID, i, e.At.Unix(), e.Thread, string(raw), "", "", 0, e.Topic); err != nil {
			tb.Fatal(err)
		}
		if seedSearch && i > numEntries-15000 {
			searchDocs = append(searchDocs, searchDocForEntry(&e, nil))
		}
	}

	bigTrigText := strings.Repeat("Trigger payload body with context and worker summary lines. ", 15)
	for i := 1; i <= numTriggers; i++ {
		tid := fmt.Sprintf("t%d", i)
		entryRef := ""
		if i%3 == 0 {
			entryRef = fmt.Sprintf("e%d", numEntries-(i%1000))
		}
		t := Trigger{
			ID:     tid,
			Source: "chat",
			Thread: mainThread,
			From:   "human",
			Entry:  entryRef,
			Text:   bigTrigText,
			At:     now.Add(-time.Duration(numTriggers-i) * time.Second),
			Action: "respond",
			Status: "delivered",
		}
		raw, _ := json.Marshal(&t)
		if _, err := trigStmt.Exec(t.ID, i, t.At.Unix(), t.Status, t.Source, t.Thread, string(raw)); err != nil {
			tb.Fatal(err)
		}
	}

	bigTask := strings.Repeat("Investigate full-stack latency, inspect SQLite plans, and verify no regressions. ", 25)
	bigReport := strings.Repeat("Completed verification pass across all endpoints with zero diffs. ", 20)
	for i := 0; i < numWorkers; i++ {
		name := fmt.Sprintf("worker-perf-%04d", i)
		ended := i >= 7
		status := "working"
		if ended {
			status = "gone"
		}
		w := Worker{
			Name:        name,
			Label:       fmt.Sprintf("Task %04d", i),
			Kind:        "claude",
			Cwd:         dir,
			Task:        bigTask,
			Thread:      mainThread,
			PaneID:      fmt.Sprintf("pane-%04d", i),
			CreatedBy:   routerName,
			CreatedAt:   now.Add(-time.Duration(numWorkers-i) * time.Minute),
			Status:      status,
			LastReport:  bigReport,
			ReportAt:    now.Add(-time.Duration(numWorkers-i) * time.Minute),
			Ended:       ended,
			EndedAt:     now.Add(-time.Duration(numWorkers-i) * time.Minute),
			OriginEntry: fmt.Sprintf("e%d", numEntries-(i%500)),
			Topic:       fmt.Sprintf("Prod-Topic-%03d", i%180),
		}
		raw, _ := json.Marshal(&w)
		if _, err := workerStmt.Exec(w.Name, w.CreatedAt.Unix(), w.Label, w.OriginEntry, string(raw)); err != nil {
			tb.Fatal(err)
		}
	}

	for i := 0; i < numTimers; i++ {
		tm := Timer{
			ID:      fmt.Sprintf("tm%04d", i),
			Spec:    "in 30m",
			Text:    fmt.Sprintf("Follow up timer %d for release check", i),
			Thread:  mainThread,
			Topic:   fmt.Sprintf("Prod-Topic-%03d", i%180),
			Enabled: i < 12,
			NextRun: now.Add(time.Duration(i+1) * time.Minute),
		}
		raw, _ := json.Marshal(&tm)
		if _, err := timerStmt.Exec(tm.ID, string(raw)); err != nil {
			tb.Fatal(err)
		}
	}

	_ = entryStmt.Close()
	_ = trigStmt.Close()
	_ = workerStmt.Close()
	_ = timerStmt.Close()
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}

	if seedSearch && len(searchDocs) > 0 {
		for off := 0; off < len(searchDocs); off += 500 {
			end := min(off+500, len(searchDocs))
			if err := indexSearchDocs(db, searchDocs[off:end]); err != nil {
				tb.Fatalf("indexSearchDocs: %v", err)
			}
		}
	}

	st, err := loadState(db, dir)
	if err != nil {
		tb.Fatal(err)
	}
	sp := &Super{db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	sp.ensureMemory()
	return sp, dbPath
}

func BenchmarkWidePerf_ListTopics(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 30000, 1000, 3046, 772, false)
	ctx := context.Background()
	// Warm up once
	if _, err := sp.listTopics(ctx, 50); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		topics, err := sp.listTopics(ctx, 50)
		if err != nil || len(topics) == 0 {
			b.Fatalf("listTopics failed: len=%d err=%v", len(topics), err)
		}
	}
}

func BenchmarkWidePerf_ShowEntry(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 2000, 15000, 3046, 100, false)
	target := "e1950"
	if _, ok := sp.show(target, true); !ok {
		b.Fatalf("show %s not found", target)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := sp.show(target, true); !ok {
			b.Fatal("show failed")
		}
	}
}

func BenchmarkWidePerf_FlushIncremental(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 600, 600, 3046, 772, false)
	// Initial flush populates flushCache.
	sp.mu.Lock()
	sp.dirty = true
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sp.mu.Lock()
		sp.st.Seq++
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID:     fmt.Sprintf("e%d", 100000+i),
			Role:   "calico",
			Thread: mainThread,
			Topic:  "Prod-Topic-001",
			Text:   fmt.Sprintf("Incremental update %d", i),
			At:     time.Now().UTC(),
		})
		sp.changedLocked()
		sp.mu.Unlock()
		if err := sp.flushErr(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWidePerf_SearchChat(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 15000, 600, 3046, 100, true)
	// Warm up search hash init
	res := sp.SearchScoped(mainThread, "calico", 20, searchScopeChat, "")
	if len(res.Results) == 0 {
		b.Fatal("expected search results")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := sp.SearchScoped(mainThread, "calico", 20, searchScopeChat, "")
		if len(r.Results) == 0 {
			b.Fatal("expected search results")
		}
	}
}

func BenchmarkWidePerf_MemorySearch(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 600, 100, 3046, 100, false)
	doneDir := filepath.Join(sp.memDir(), "tasks", "done")
	if err := os.MkdirAll(doneDir, 0o700); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 550; i++ {
		p := filepath.Join(doneDir, fmt.Sprintf("done-task-%04d.md", i))
		body := fmt.Sprintf("# Done Task %04d\n\nCalico completed verification batch %d and logged results.\n", i, i)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		p := filepath.Join(sp.memDir(), "tasks", fmt.Sprintf("open-task-%02d.md", i))
		body := fmt.Sprintf("# Open Task %02d\n\nCalico active task %d tracking benchmarks.\n", i, i)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	// Warm initial index sync
	files, _, _, _, _ := sp.memorySearchFTS("calico", 60, false)
	if len(files) == 0 {
		b.Fatal("expected memory search hits")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, _, _, _, _ := sp.memorySearchFTS("calico", 60, false)
		if len(f) == 0 {
			b.Fatal("expected memory search hits")
		}
	}
}

func BenchmarkWidePerf_StartupLoadState(b *testing.B) {
	sp, dbPath := seedWidePerfDB(b, 30000, 15000, 3046, 772, false)
	dir := sp.dir
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db, err := openDB(dbPath)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := loadState(db, dir); err != nil {
			_ = db.Close()
			b.Fatal(err)
		}
		_ = db.Close()
	}
}

func BenchmarkWidePerf_PluginsDoctor(b *testing.B) {
	home := b.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	const nPlugins = 15
	for i := 0; i < nPlugins; i++ {
		id := fmt.Sprintf("bench-plugin-%02d", i)
		pdir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(pdir, 0o700); err != nil {
			b.Fatal(err)
		}
		mf := fmt.Sprintf(`{"schema_version":2,"id":%q,"name":%q,"description":"bench plugin","kind":"service","version":"1.0.0","status_cmd":["/bin/true"]}`, id, id)
		if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(mf), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
		time.Sleep(40 * time.Millisecond)
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "ok"}
	}
	b.Cleanup(func() { mgr.Stop(2 * time.Second) })
	ctx := context.Background()
	if rep, err := mgr.Doctor(ctx, ""); err != nil || len(rep.Reports) != nPlugins {
		b.Fatalf("doctor warmup failed: len=%d err=%v errs=%v", len(rep.Reports), err, rep.Errors)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := mgr.Doctor(ctx, "")
		if err != nil || len(rep.Reports) != nPlugins {
			b.Fatalf("doctor failed: len=%d err=%v", len(rep.Reports), err)
		}
	}
}

func BenchmarkWidePerf_ExtractTaskPointers(b *testing.B) {
	body := strings.Repeat("# Task Goal\n- Progress item verifying worker-perf-0001 and tm0005 status on chat:main.\n- Extra notes about deploy pipeline and metrics.\n", 40)
	workers := make([]string, 30)
	for i := range workers {
		workers[i] = fmt.Sprintf("worker-perf-%04d", i)
	}
	timers := make([]string, 20)
	for i := range timers {
		timers[i] = fmt.Sprintf("tm%04d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		row := parseTaskIndexRow("perf-task", body, workers, timers)
		if row.Pointers == "" {
			b.Fatal("expected pointers")
		}
	}
}

func BenchmarkWidePerf_WorkerGCSelect(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 200, 600, 3046, 50, false)
	now := time.Now().UTC().Truncate(time.Second)
	idleSince := now.Add(-3 * time.Hour)
	sp.gc.gracePeriod = -1
	live := map[string]liveAgent{}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("worker-perf-%04d", i)
		w := sp.st.Workers[name]
		w.Ended = false
		w.Status = workerStatusIdle
		w.WorkspaceID = fmt.Sprintf("ws-%04d", i)
		w.Session = fmt.Sprintf("sess-%04d", i)
		w.IdleSince = &idleSince
		live[name] = liveAgent{Name: name, Pane: w.PaneID, Workspace: w.WorkspaceID, Kind: w.Kind, Status: workerStatusIdle, Session: w.Session}
	}
	sp.st.Threads["thread:sub"] = &Thread{ID: "thread:sub", Subscribers: []string{"worker-perf-0001"}}
	for i := 0; i < 12 && i < len(sp.st.Triggers); i++ {
		sp.st.Triggers[i].Status = "queued"
		if i%2 == 0 {
			sp.st.Triggers[i].Targets = []string{"worker-perf-0000"}
		} else {
			sp.st.Triggers[i].Targets = nil
			sp.st.Triggers[i].Source = "webhook:ci"
			sp.st.Triggers[i].Thread = "thread:sub"
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sp.mu.Lock()
		cands := sp.selectWorkerGCCandidatesLocked(live, nil, now)
		sp.mu.Unlock()
		if len(cands) == 0 {
			b.Fatal("expected GC candidates")
		}
	}
}

func BenchmarkWidePerf_WorkerStateSnapshot(b *testing.B) {
	sp, _ := seedWidePerfDB(b, 200, 100, 3046, 50, false)
	srv := &Server{sup: sp}
	now := time.Now().UTC().Truncate(time.Second)
	byPane := make(map[string]liveAgent, 6)
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("worker-perf-%04d", i)
		w := sp.st.Workers[name]
		w.Ended = false
		w.Status = workerStatusWorking
		byPane[w.PaneID] = liveAgent{Name: name, Pane: w.PaneID, Kind: w.Kind, Status: workerStatusWorking}
	}
	live := workerLiveSnapshot{at: now, byPane: byPane}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := srv.workerStateSnapshot(live, now)
		if len(snap.byPane) != 6 {
			b.Fatalf("byPane len=%d, want 6", len(snap.byPane))
		}
	}
}

func BenchmarkWidePerf_TrustDialogForFallback(b *testing.B) {
	screen := "Folder access check\nWorkspace: /srv/work/project-alpha   \nQuick safety check: Is this a project you trust?\n❯ 1. Yes, I trust this folder\n  2. No, exit"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !trustDialogFor(screen, "/home/u/project-alpha", "~/project-alpha") {
			b.Fatal("expected trustDialogFor match")
		}
	}
}

func explainPlanString(t *testing.T, sp *Super, query string, args ...any) string {
	t.Helper()
	rows, err := sp.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed for %q: %v", query, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows err: %v", err)
	}
	return strings.Join(lines, " | ")
}

func TestWidePerf_QueryPlans(t *testing.T) {
	sp, _ := seedWidePerfDB(t, 2000, 1000, 100, 50, true)

	cases := []struct {
		name      string
		query     string
		args      []any
		wantSub   string
		forbidSub string
	}{
		{
			name:      "listTopics_covering_index",
			query:     `SELECT topic, COUNT(*), COALESCE(MAX(at),0) FROM entries WHERE topic IS NOT NULL GROUP BY topic`,
			wantSub:   "COVERING INDEX entries_topic_at",
			forbidSub: "TEMP B-TREE",
		},
		{
			name:      "listTopics_recompute_max",
			query:     `SELECT id, at FROM entries WHERE topic IS NOT NULL AND topic = ? ORDER BY at DESC`,
			args:      []any{"Prod-Topic-001"},
			wantSub:   "entries_topic_at",
			forbidSub: "TEMP B-TREE",
		},
		{
			name:    "listTopics_null_fallback_index",
			query:   `SELECT id, COALESCE(json_extract(data,'$.topic'),''), at FROM entries WHERE topic IS NULL AND json_valid(data)`,
			wantSub: "entries_topic_null",
		},
		{
			name:      "entryTriggerRefs_partial_index",
			query:     `SELECT data FROM triggers WHERE json_valid(data) AND json_extract(data,'$.entry') IS NOT NULL AND json_extract(data,'$.entry') != '' AND json_extract(data,'$.entry') = ? ORDER BY n ASC`,
			args:      []any{"e1950"},
			wantSub:   "INDEX triggers_entry",
			forbidSub: "SCAN triggers",
		},
		{
			name:      "startup_entries_order_by_n",
			query:     `SELECT id, data FROM entries ORDER BY n DESC LIMIT 600`,
			wantSub:   "entries_n",
			forbidSub: "TEMP B-TREE",
		},
		{
			name:      "startup_triggers_order_by_n",
			query:     `SELECT id, data FROM triggers ORDER BY n DESC LIMIT 600`,
			wantSub:   "triggers_n",
			forbidSub: "TEMP B-TREE",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := explainPlanString(t, sp, tc.query, tc.args...)
			if !strings.Contains(plan, tc.wantSub) {
				t.Fatalf("query plan %q missing %q", plan, tc.wantSub)
			}
			if tc.forbidSub != "" && strings.Contains(plan, tc.forbidSub) {
				t.Fatalf("query plan %q unexpectedly contains %q", plan, tc.forbidSub)
			}
		})
	}
}

func referenceListTopics(t *testing.T, sp *Super, limit int) []topicSummary {
	t.Helper()
	ctx := context.Background()
	byTopic := map[string]*topicSummary{}
	get := func(item topicItem) *topicSummary {
		row := byTopic[item.topic]
		if row == nil {
			row = &topicSummary{Topic: item.topic}
			byTopic[item.topic] = row
		}
		if !item.at.IsZero() && (row.LastAt == nil || item.at.After(*row.LastAt)) {
			at := item.at.UTC()
			row.LastAt = &at
		}
		return row
	}
	err := sp.readTopicInventory(ctx, func(inv topicInventory, query topicQuery) error {
		if err := inv.walkEntries(query, func(item topicItem) { get(item).Entries++ }); err != nil {
			return err
		}
		for _, item := range inv.workers {
			get(item).Workers++
		}
		for _, item := range inv.timers {
			get(item).Timers++
		}
		pins := normalizePinnedTopics(inv.pins)
		seen := make([]bool, len(pins))
		for _, row := range byTopic {
			if i := slices.IndexFunc(pins, func(pin string) bool { return pinnedTopicEqual(pin, row.Topic) }); i >= 0 {
				row.Pinned = true
				seen[i] = true
			}
		}
		for i, pin := range pins {
			if !seen[i] {
				get(topicItem{topic: pin}).Pinned = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("referenceListTopics: %v", err)
	}
	out := make([]topicSummary, 0, len(byTopic))
	for _, item := range byTopic {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.LastAt != nil && b.LastAt != nil && !a.LastAt.Equal(*b.LastAt) {
			return a.LastAt.After(*b.LastAt)
		}
		if (a.LastAt == nil) != (b.LastAt == nil) {
			return a.LastAt != nil
		}
		return a.Topic < b.Topic
	})
	return out[:min(len(out), limit)]
}

func TestWidePerf_ListTopicsSemanticEquivalence(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	insertMaterialized := func(n int, e Entry) {
		raw, _ := json.Marshal(&e)
		if _, err := db.Exec(insertEntrySQL, e.ID, n, e.At.Unix(), e.Thread, string(raw), "", "", 0, e.Topic); err != nil {
			t.Fatal(err)
		}
	}
	insertRawNullTopic := func(n int, e Entry) {
		raw, _ := json.Marshal(&e)
		if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`, e.ID, n, e.At.Unix(), e.Thread, string(raw)); err != nil {
			t.Fatal(err)
		}
	}

	// Same-second sub-second ties across Alpha and Beta (must preserve nanosecond order).
	insertMaterialized(1, Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "Alpha", Text: "a1", At: base.Add(150 * time.Millisecond)})
	insertMaterialized(2, Entry{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Alpha", Text: "a2", At: base.Add(850 * time.Millisecond)})
	insertMaterialized(3, Entry{ID: "e3", Role: "user", Thread: mainThread, Topic: "Beta", Text: "b1", At: base.Add(500 * time.Millisecond)})
	// Topic Gamma whose latest materialized entry is shadowed by live state moving it to Delta.
	insertMaterialized(4, Entry{ID: "e4", Role: "user", Thread: mainThread, Topic: "Gamma", Text: "g-old", At: base.Add(-2 * time.Minute)})
	insertMaterialized(5, Entry{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Gamma", Text: "g-moved", At: base.Add(5 * time.Minute)})
	// Topic Epsilon where ALL materialized rows are shadowed by live state, leaving only a raw NULL-topic row.
	insertMaterialized(6, Entry{ID: "e6", Role: "user", Thread: mainThread, Topic: "Epsilon", Text: "ep-live", At: base.Add(3 * time.Minute)})
	insertRawNullTopic(7, Entry{ID: "e7", Role: "calico", Thread: mainThread, Topic: "Epsilon", Text: "ep-null", At: base.Add(-30 * time.Second)})
	// Pure raw NULL-topic row on a new topic + untagged cold row + zero-time cold row + malformed JSON row.
	insertRawNullTopic(8, Entry{ID: "e8", Role: "user", Thread: mainThread, Topic: "LegacyNull", Text: "ln", At: base.Add(2 * time.Minute).Add(444 * time.Millisecond)})
	insertMaterialized(9, Entry{ID: "e9", Role: "user", Thread: mainThread, Topic: "", Text: "untagged", At: base.Add(-10 * time.Second)})
	insertMaterialized(10, Entry{ID: "e10", Role: "user", Thread: mainThread, Topic: "ZeroTimeOnly", Text: "zt", At: time.Time{}})

	st := &State{Workers: map[string]*Worker{}, Threads: map[string]*Thread{}}
	// Live overrides: e5 moved Gamma -> Delta, e6 moved Epsilon -> Delta, plus brand-new unflushed e12.
	st.Entries = []*Entry{
		{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Delta", Text: "g-moved", At: base.Add(5 * time.Minute)},
		{ID: "e6", Role: "user", Thread: mainThread, Topic: "Delta", Text: "ep-live", At: base.Add(3 * time.Minute)},
		{ID: "e12", Role: "calico", Thread: mainThread, Topic: "Beta", Text: "b2", At: base.Add(900 * time.Millisecond)},
	}
	st.Workers["w1"] = &Worker{Name: "w1", Topic: "Alpha", Thread: mainThread, CreatedAt: base.Add(-time.Hour), Ended: true, EndedAt: base.Add(4 * time.Minute)}
	st.Workers["w2"] = &Worker{Name: "w2", Topic: "WorkerOnly", Thread: mainThread, CreatedAt: base.Add(-5 * time.Minute)}
	lr := base.Add(-1 * time.Minute)
	st.Timers = []*Timer{
		{ID: "tm1", Topic: "Alpha", Thread: mainThread, LastRun: &lr},
		{ID: "tm2", Topic: "TimerOnly", Thread: mainThread},
	}
	st.PinnedTopics = []string{"Alpha", "OrphanPin"}

	sp := &Super{db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}

	for _, limit := range []int{2, 3, 5, 8, 50} {
		want := referenceListTopics(t, sp, limit)
		got, err := sp.listTopics(context.Background(), limit)
		if err != nil {
			t.Fatalf("listTopics(limit=%d): %v", limit, err)
		}
		wantJSON, _ := json.Marshal(want)
		gotJSON, _ := json.Marshal(got)
		if string(wantJSON) != string(gotJSON) {
			t.Fatalf("listTopics(limit=%d) mismatch:\nwant=%s\ngot =%s", limit, wantJSON, gotJSON)
		}
	}

	// Verify updateTopicRow keeps materialized entries.topic synchronized.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := updateTopicRow(tx, "entries", "id", "e1", "RenamedAlpha"); err != nil || !ok {
		_ = tx.Rollback()
		t.Fatalf("updateTopicRow failed: ok=%v err=%v", ok, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var matTopic string
	if err := db.QueryRow(`SELECT topic FROM entries WHERE id='e1'`).Scan(&matTopic); err != nil {
		t.Fatal(err)
	}
	if matTopic != "RenamedAlpha" {
		t.Fatalf("entries.topic not updated by updateTopicRow: got %q", matTopic)
	}
}

// TestWidePerf_FlushSigFieldCoverage uses reflection to verify that mutating
// EVERY exported JSON-persisted field of Worker, Timer, TimerRun, or Trigger
// changes flushSigHasher's output. This prevents silent drift if new fields are
// added in the future.
func TestWidePerf_FlushSigFieldCoverage(t *testing.T) {
	mutateField := func(fv reflect.Value) bool {
		switch fv.Kind() {
		case reflect.String:
			fv.SetString("mutated-val")
			return true
		case reflect.Bool:
			fv.SetBool(true)
			return true
		case reflect.Int, reflect.Int64:
			fv.SetInt(42)
			return true
		case reflect.Slice:
			if fv.Type().Elem().Kind() == reflect.String {
				fv.Set(reflect.ValueOf([]string{"item-1"}))
				return true
			}
			if fv.Type().Elem() == reflect.TypeOf(TimerRun{}) {
				fv.Set(reflect.ValueOf([]TimerRun{{TriggerID: "t1"}}))
				return true
			}
		case reflect.Map:
			if fv.Type().Key().Kind() == reflect.String && fv.Type().Elem().Kind() == reflect.String {
				fv.Set(reflect.ValueOf(map[string]string{"k": "v"}))
				return true
			}
		case reflect.Struct:
			if fv.Type() == reflect.TypeOf(time.Time{}) {
				fv.Set(reflect.ValueOf(time.Date(2026, 12, 12, 10, 20, 30, 123456, time.UTC)))
				return true
			}
		case reflect.Ptr:
			elem := fv.Type().Elem()
			if elem == reflect.TypeOf(time.Time{}) {
				ts := time.Date(2026, 12, 12, 10, 20, 30, 654321, time.UTC)
				fv.Set(reflect.ValueOf(&ts))
				return true
			}
			if elem == reflect.TypeOf([2]string{}) {
				pair := [2]string{"a", "b"}
				fv.Set(reflect.ValueOf(&pair))
				return true
			}
			if elem == reflect.TypeOf(sessionActions{}) {
				fv.Set(reflect.ValueOf(&sessionActions{Read: true}))
				return true
			}
		}
		return false
	}

	checkStruct := func(name string, typ reflect.Type, hashFn func(any) flushSig) {
		t.Helper()
		baseVal := reflect.New(typ)
		baseSig := hashFn(baseVal.Interface())
		for i := 0; i < typ.NumField(); i++ {
			sf := typ.Field(i)
			if !sf.IsExported() {
				continue
			}
			if sf.Tag.Get("json") == "-" {
				continue
			}
			v := reflect.New(typ)
			if !mutateField(v.Elem().Field(i)) {
				t.Fatalf("unhandled field kind for %s.%s (%s)", name, sf.Name, sf.Type)
			}
			gotSig := hashFn(v.Interface())
			if gotSig == baseSig {
				t.Fatalf("flushSigHasher.%s missed persisted field %s.%s", name, name, sf.Name)
			}
		}
	}

	var h flushSigHasher
	checkStruct("Worker", reflect.TypeOf(Worker{}), func(v any) flushSig { return h.worker(v.(*Worker)) })
	checkStruct("Timer", reflect.TypeOf(Timer{}), func(v any) flushSig { return h.timer(v.(*Timer)) })
	checkStruct("Trigger", reflect.TypeOf(Trigger{}), func(v any) flushSig { return h.trigger(v.(*Trigger)) })
	checkStruct("TimerRun", reflect.TypeOf(TimerRun{}), func(v any) flushSig {
		return h.timer(&Timer{ID: "tm1", Runs: []TimerRun{*v.(*TimerRun)}})
	})
}

func TestWidePerf_FlushIncrementalEquivalenceAndSilentChange(t *testing.T) {
	sp, dbPath := seedWidePerfDB(t, 50, 20, 80, 15, false)
	sp.mu.Lock()
	sp.dirty = true
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatalf("initial flush: %v", err)
	}
	if len(sp.saved.workers) != 80 || len(sp.saved.workerQuicks) != 80 {
		t.Fatalf("expected populated flushCache: workers=%d quicks=%d", len(sp.saved.workers), len(sp.saved.workerQuicks))
	}

	// 1. Mutate one worker, one timer (Runs), one trigger (Meta), and append an entry.
	sp.mu.Lock()
	sp.st.Workers["worker-perf-0010"].LastReport = "updated incremental report"
	sp.st.Workers["worker-perf-0010"].Topic = "Brand-New-Topic"
	sp.st.Timers[3].Runs = append(sp.st.Timers[3].Runs, TimerRun{
		TriggerID: "t999",
		FiredAt:   time.Now().UTC().Truncate(time.Second),
		Status:    "ok",
		Summary:   "ran once",
	})
	sp.st.Triggers[0].Meta = map[string]string{"extra": "persisted"}
	sp.st.Seq++
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:     "e9999",
		Role:   "calico",
		Thread: mainThread,
		Topic:  "Brand-New-Topic",
		Text:   "brand new incremental entry",
		At:     time.Now().UTC().Truncate(time.Second),
	})
	sp.changedLocked()
	sp.mu.Unlock()

	if err := sp.flushErr(); err != nil {
		t.Fatalf("incremental flush: %v", err)
	}

	// Reload from fresh SQLite connection and verify all mutations persisted.
	db2, err := openDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	reloaded, err := loadState(db2, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Workers["worker-perf-0010"].LastReport; got != "updated incremental report" {
		t.Fatalf("worker LastReport not persisted: got %q", got)
	}
	if got := reloaded.Workers["worker-perf-0010"].Topic; got != "Brand-New-Topic" {
		t.Fatalf("worker Topic not persisted: got %q", got)
	}
	var tmFound *Timer
	for _, tm := range reloaded.Timers {
		if tm.ID == sp.st.Timers[3].ID {
			tmFound = tm
			break
		}
	}
	if tmFound == nil || len(tmFound.Runs) != 1 || tmFound.Runs[0].TriggerID != "t999" {
		t.Fatalf("timer Runs not persisted: %+v", tmFound)
	}
	var trigFound *Trigger
	for _, tr := range reloaded.Triggers {
		if tr.ID == sp.st.Triggers[0].ID {
			trigFound = tr
			break
		}
	}
	if trigFound == nil || trigFound.Meta["extra"] != "persisted" {
		t.Fatalf("trigger Meta not persisted: %+v", trigFound)
	}
	// Verify search_docs topic entry was indexed for Brand-New-Topic.
	var topicDocCnt int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id = ?`, "topic:"+normalizeTopicKey("Brand-New-Topic")).Scan(&topicDocCnt); err != nil {
		t.Fatal(err)
	}
	if topicDocCnt != 1 {
		t.Fatalf("expected search_docs topic row for Brand-New-Topic, got %d", topicDocCnt)
	}

	// 2. Verify silent in-place mutation detection on an unchanged historical worker.
	sp.mu.Lock()
	idleAt := time.Now().UTC().Truncate(time.Second)
	snap := cloneStateForFlushFiltered(sp.st, sp.saved, sp.workerStops)
	if _, included := snap.Workers["worker-perf-0020"]; included {
		sp.mu.Unlock()
		t.Fatal("unchanged worker-perf-0020 should be omitted from filtered snapshot")
	}
	sp.st.Workers["worker-perf-0020"].Session = "sess-silent-123"
	sp.st.Workers["worker-perf-0020"].IdleSince = &idleAt
	changed := stateSilentlyChangedSinceSnapshot(snap, sp.st, sp.saved)
	sp.mu.Unlock()
	if !changed {
		t.Fatal("stateSilentlyChangedSinceSnapshot failed to detect silent Session/IdleSince mutation on skipped worker")
	}
}

func TestWidePerf_SearchChatAndMemoryEquivalenceAndRace(t *testing.T) {
	sp, _ := seedWidePerfDB(t, 120, 40, 20, 10, true)

	// Add a secondary thread entry and a non-indexable system entry.
	now := time.Now().UTC().Truncate(time.Second)
	extraEntries := []*Entry{
		{ID: "e5001", Role: "user", Thread: "thread:side", Text: "Calico side thread canary", At: now.Add(10 * time.Second)},
		{ID: "e5002", Role: "system", Thread: mainThread, Text: "Calico hidden system canary", At: now.Add(11 * time.Second)},
		{ID: "e5003", Role: "event", Thread: mainThread, Ref: "peer:p1", Text: "Calico peer event canary", At: now.Add(12 * time.Second)},
	}
	var docs []searchDoc
	for idx, e := range extraEntries {
		raw, _ := json.Marshal(e)
		if _, err := sp.db.Exec(insertEntrySQL, e.ID, 5001+idx, e.At.Unix(), e.Thread, string(raw), "", "", 0, e.Topic); err != nil {
			t.Fatal(err)
		}
		docs = append(docs, searchDocForEntry(e, nil))
	}
	if err := indexSearchDocs(sp.db, docs); err != nil {
		t.Fatal(err)
	}

	// Chat scope isolates threads & excludes non-indexable roles, keeps peer_event.
	sideRes := sp.SearchScoped("thread:side", "canary", 10, searchScopeChat, "")
	if sideRes.Total != 1 || len(sideRes.Results) != 1 || sideRes.Results[0].ID != "e5001" {
		t.Fatalf("side thread chat search unexpected: %+v", sideRes)
	}
	mainCanary := sp.SearchScoped(mainThread, "canary", 10, searchScopeChat, "")
	if mainCanary.Total != 1 || len(mainCanary.Results) != 1 || mainCanary.Results[0].ID != "e5003" {
		t.Fatalf("main thread chat search should include peer_event e5003 and exclude system e5002 / side e5001: %+v", mainCanary)
	}

	// Pagination and out-of-bounds cursor.
	p1 := sp.SearchScoped(mainThread, "calico", 10, searchScopeChat, "")
	if p1.Total < 50 || len(p1.Results) != 10 || !p1.HasMore || p1.NextCursor == "" {
		t.Fatalf("page 1 unexpected: total=%d len=%d hasMore=%v", p1.Total, len(p1.Results), p1.HasMore)
	}
	p2 := sp.SearchScoped(mainThread, "calico", 10, searchScopeChat, p1.NextCursor)
	if p2.Total != p1.Total || len(p2.Results) != 10 || p2.Results[0].ID == p1.Results[0].ID {
		t.Fatalf("page 2 unexpected: total=%d len=%d", p2.Total, len(p2.Results))
	}
	oob := sp.SearchScoped(mainThread, "calico", 10, searchScopeChat, encodeSearchCursor(p1.Total+100))
	if oob.Total != p1.Total || len(oob.Results) != 0 || oob.HasMore {
		t.Fatalf("OOB cursor unexpected: total=%d len=%d hasMore=%v", oob.Total, len(oob.Results), oob.HasMore)
	}

	// Memory search: 65 matching files -> single query returns 60 with totalFiles >= 65.
	doneDir := filepath.Join(sp.memDir(), "tasks", "done")
	if err := os.MkdirAll(doneDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 65; i++ {
		p := filepath.Join(doneDir, fmt.Sprintf("mem-%03d.md", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("# Mem %03d\n\nCalico memory needle alpha %d.\n", i, i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, _, totalFiles, _, _ := sp.memorySearchFTS("needle", 60, false)
	if len(files) != 60 || totalFiles != 65 {
		t.Fatalf("memorySearchFTS(limit=60) got len=%d total=%d, want 60 / 65", len(files), totalFiles)
	}

	// Verify searchFileCache picks up on-disk modification and deletion.
	editPath := filepath.Join(doneDir, "mem-000.md")
	if err := os.WriteFile(editPath, []byte("# Mem 000\n\nCalico memory uniqueEditedToken999.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bump mtime explicitly so fast filesystem granularity never masks the edit.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(editPath, future, future)
	edited, _, _, _, _ := sp.memorySearchFTS("uniqueEditedToken999", 10, false)
	if len(edited) != 1 {
		t.Fatalf("expected modified memory file to re-index, got %d hits", len(edited))
	}
	if err := os.Remove(editPath); err != nil {
		t.Fatal(err)
	}
	afterDel, _, _, _, _ := sp.memorySearchFTS("uniqueEditedToken999", 10, false)
	if len(afterDel) != 0 {
		t.Fatalf("expected deleted memory file to be removed from search index, got %d hits", len(afterDel))
	}

	// Concurrent searches + memory writes under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_ = sp.SearchScoped(mainThread, "calico", 15, searchScopeChat, "")
				_ = sp.SearchScoped(mainThread, "calico", 15, searchScopeAll, "")
				_, _, _, _, _ = sp.memorySearchFTS("needle", 60, false)
			}
		}(g)
	}
	wg.Wait()
}

func TestWidePerf_ShowEntryFastPathAndTriggerLookup(t *testing.T) {
	sp, _ := seedWidePerfDB(t, 50, 200, 10, 5, false)
	// Insert a malformed JSON trigger to prove json_valid(data) guard stays safe.
	if _, err := sp.db.Exec(`INSERT INTO triggers(id,n,at,status,source,thread,data) VALUES('t_bad',99999,0,'delivered','chat','chat:main','{bad')`); err != nil {
		t.Fatal(err)
	}
	// Seed a known trigger pointing at e40.
	tr := Trigger{ID: "t_link_40", Source: "chat", Thread: mainThread, From: "human", Entry: "e40", Text: "hello", At: time.Now().UTC(), Action: "respond", Status: "delivered"}
	raw, _ := json.Marshal(&tr)
	if _, err := sp.db.Exec(insertTriggerSQL, tr.ID, 100001, tr.At.Unix(), tr.Status, tr.Source, tr.Thread, string(raw)); err != nil {
		t.Fatal(err)
	}

	out, ok := sp.show("e40", true)
	if !ok {
		t.Fatal("show e40 returned ok=false")
	}
	if !strings.Contains(out, "entry e40") || !strings.Contains(out, "t_link_40") {
		t.Fatalf("show e40 missing expected content or trigger link:\n%s", out)
	}
	tout, ok := sp.show("t_link_40", true)
	if !ok || !strings.Contains(tout, "trigger t_link_40") {
		t.Fatalf("show t_link_40 failed: ok=%v out=%s", ok, tout)
	}
}

func TestWidePerf_PluginsDoctorConcurrentOrderAndRace(t *testing.T) {
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	const nPlugins = 12
	for i := 0; i < nPlugins; i++ {
		id := fmt.Sprintf("plug-%02d", i)
		pdir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(pdir, 0o700); err != nil {
			t.Fatal(err)
		}
		mf := fmt.Sprintf(`{"schema_version":2,"id":%q,"name":%q,"description":"test plugin","kind":"service","version":"1.0.0","status_cmd":["/bin/true"]}`, id, id)
		if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(mf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.runProbeFn = func(_ context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
		// Reverse-order sleep so later plugins finish before earlier ones.
		idx := int(it.manifest.ID[len(it.manifest.ID)-1] - '0')
		time.Sleep(time.Duration(10-idx) * 2 * time.Millisecond)
		if it.manifest.ID == "plug-07" {
			return cachedPluginProbe{state: "error", rawState: "error", enabled: true, errMsg: "boom"}
		}
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "ok"}
	}
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	var wg sync.WaitGroup
	for g := 0; g < 3; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := mgr.Doctor(context.Background(), "")
			if err != nil {
				t.Errorf("Doctor error: %v", err)
				return
			}
			if rep.Healthy {
				t.Errorf("expected Healthy=false because plug-07 errored")
			}
			if len(rep.Reports) != nPlugins {
				t.Errorf("expected %d reports, got %d", nPlugins, len(rep.Reports))
				return
			}
			for i := 0; i < nPlugins; i++ {
				wantID := fmt.Sprintf("plug-%02d", i)
				if rep.Reports[i].ID != wantID {
					t.Errorf("report[%d].ID = %q, want deterministic %q", i, rep.Reports[i].ID, wantID)
				}
			}
		}()
	}
	wg.Wait()
}

func TestWidePerf_ExtractTaskPointersAndTopicsEquivalence(t *testing.T) {
	raw := "已通知 WK-1 与 wk-1 处理，等待 wk-10 和 tm02 回报；另有 wk_a 完成，以及 tm020 不应误中其他词。"
	workers := []string{"wk-1", "wk-2", "wk_a", "wk-10", "wk"}
	timers := []string{"tm02", "tm99"}

	got := extractTaskPointers(raw, nil, nil, "", workers, timers)
	var want []string
	for _, wn := range workers {
		if textMentionsToken(raw, wn) {
			want = append(want, "worker:"+wn)
		}
	}
	for _, tid := range timers {
		if textMentionsToken(raw, tid) {
			want = append(want, "timer:"+tid)
		}
	}
	wantStr := strings.Join(want, ", ")
	if got != wantStr {
		t.Fatalf("extractTaskPointers mismatch:\ngot =%q\nwant=%q", got, wantStr)
	}
	// Verify case-sensitive non-match matches textMentionsToken exactly.
	if gotUpper := extractTaskPointers("only WORKER-1 here", nil, nil, "", []string{"worker-1"}, nil); gotUpper != "-" {
		t.Fatalf("expected case-sensitive non-match for WORKER-1 vs worker-1, got %q", gotUpper)
	}

	// Verify topicWorkerTokens preserves exact prefix/word-boundary behavior.
	wt := topicWorkerTokens("已启动 worker-1，未启动 worker-10")
	if !slices.Contains(wt, "worker-1") || !slices.Contains(wt, "worker-10") {
		t.Fatalf("expected worker-1 and worker-10 in topicWorkerTokens: %v", wt)
	}
}
