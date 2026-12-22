package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func seedNotebookProdScaleEnv(tb testing.TB) (*Super, *Server, func(method, path string, body any) *httptest.ResponseRecorder) {
	tb.Helper()
	dir := tb.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		tb.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	sp.ensureMemory()
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	now := time.Now().Truncate(time.Second)

	// Seed off-window entries and triggers directly in SQLite.
	var offEntries []*Entry
	var offTriggers []*Trigger
	for i := 1; i <= 120; i++ {
		eid := fmt.Sprintf("e%d", i)
		tid := fmt.Sprintf("t%d", i)
		topic := fmt.Sprintf("Prod-Topic-%02d", i%20)
		offEntries = append(offEntries, &Entry{
			ID:     eid,
			Role:   "calico",
			Thread: mainThread,
			Text:   fmt.Sprintf("Off-window summary for batch %d with verification details.", i),
			Topic:  topic,
			At:     now.Add(-time.Duration(48+i) * time.Hour),
		})
		offTriggers = append(offTriggers, &Trigger{
			ID:     tid,
			Source: "chat",
			Thread: mainThread,
			Topic:  topic,
			Entry:  eid,
			Text:   fmt.Sprintf("Trigger request #%d", i),
			At:     now.Add(-time.Duration(48+i) * time.Hour),
			Action: "respond",
			Status: "delivered",
		})
	}
	if err := saveState(db, &State{Entries: offEntries, Triggers: offTriggers}, nil); err != nil {
		tb.Fatalf("saveState off-window: %v", err)
	}

	// Seed real artifact files on disk so peekArtifactTitle exercises file I/O.
	artDir := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		tb.Fatal(err)
	}
	artPaths := make([]string, 0, 12)
	for i := 0; i < 6; i++ {
		p := filepath.Join(artDir, fmt.Sprintf("report-%02d.md", i))
		body := fmt.Sprintf("# Daily Report %02d — Metrics & Audit\n\nSummary body line.\n", i)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			tb.Fatal(err)
		}
		artPaths = append(artPaths, p)
	}
	for i := 0; i < 6; i++ {
		p := filepath.Join(artDir, fmt.Sprintf("dashboard-%02d.html", i))
		body := fmt.Sprintf("<!doctype html><html><head><title>Dashboard %02d</title></head><body>ok</body></html>", i)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			tb.Fatal(err)
		}
		artPaths = append(artPaths, p)
	}

	// Seed 3,044 workers (9 active, 3,035 ended), realistic ~3.5KB payloads.
	bigTaskText := strings.Repeat("Investigate pipeline latency, verify data integrity, check regressions, and report metrics. ", 25)
	bigReportText := strings.Repeat("Completed batch verification with zero diff across partitions. ", 20)
	sp.mu.Lock()
	for i := 0; i < 3044; i++ {
		name := fmt.Sprintf("worker-prod-%04d", i)
		active := i < 9
		status := "done"
		if active {
			if i == 0 {
				status = "blocked"
			} else {
				status = "working"
			}
		} else if i%3 == 0 {
			status = "stopped"
		}
		topic := fmt.Sprintf("Prod-Topic-%02d", i%20)
		origin := ""
		// ~45 workers have empty topic + off-window origin_entry, like production.
		if i >= 10 && i < 55 {
			topic = ""
			origin = fmt.Sprintf("e%d", (i%100)+1)
		}
		// A couple of workers have empty topic and empty origin_entry to exercise entry-scan fallback.
		if i == 55 || i == 56 {
			topic = ""
			origin = ""
		}
		created := now.Add(-time.Duration(i+1) * time.Minute)
		wk := &Worker{
			ID:          fmt.Sprintf("wid-%04d", i),
			Name:        name,
			Label:       fmt.Sprintf("Worker Task %04d", i),
			Kind:        "claude",
			Cwd:         dir,
			Task:        bigTaskText,
			Thread:      mainThread,
			Topic:       topic,
			OriginEntry: origin,
			CreatedAt:   created,
			Status:      status,
			LastReport:  bigReportText,
			ReportAt:    created.Add(30 * time.Second),
			Ended:       !active,
			Stopped:     !active && status == "stopped",
		}
		if !active {
			wk.EndedAt = created.Add(45 * time.Second)
		}
		sp.st.Workers[name] = wk
	}

	// Seed 600 working-set entries (162 today, 80 calico replies with file mentions).
	// The 162 are 15s apart, closer just after midnight so that they stay today.
	padText := strings.Repeat("已完成阶段验证与数据核对，详细指标和对比结果如下，全部基线检查通过。", 10)
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayStep := min(15*time.Second, now.Sub(midnight)/163)
	for i := 0; i < 600; i++ {
		eid := fmt.Sprintf("e%d", 52000+i)
		at := now.Add(-time.Duration(600-i) * 4 * time.Minute)
		if i >= 438 { // last 162 entries today
			at = now.Add(-time.Duration(600-i) * todayStep)
		}
		role := "user"
		if i%2 == 1 {
			role = "calico"
		}
		text := padText
		var files []string
		if role == "calico" && i >= 438 && i < 450 {
			p := artPaths[i-438]
			if i%4 == 1 {
				files = []string{p}
			} else {
				text = text + "\n交付文件：" + p + "\n"
			}
		}
		e := &Entry{
			ID:     eid,
			Role:   role,
			Thread: mainThread,
			Text:   text,
			Topic:  fmt.Sprintf("Prod-Topic-%02d", i%20),
			At:     at,
			Files:  files,
		}
		if i == 590 {
			e.Role = "calico"
			e.Check = true
			e.Options = []string{"Approve", "Defer"}
			e.Text = "worker-prod-0000 ready for approval?"
			sp.st.PendingIDs = append(sp.st.PendingIDs, eid)
		}
		if i == 592 {
			e.Role = "event"
			e.Tone = "done"
			e.Ref = "worker-prod-0055"
			e.WorkerID = "wid-0055"
			e.Topic = "Resolved-From-Entries"
		}
		sp.st.Entries = append(sp.st.Entries, e)
	}

	// Seed 770 timers (24 enabled, 746 disabled).
	for i := 0; i < 770; i++ {
		enabled := i < 24
		tm := &Timer{
			ID:      fmt.Sprintf("tm%d", i+1),
			Spec:    "daily 09:00",
			Thread:  mainThread,
			Text:    fmt.Sprintf("Scheduled check #%04d for pipeline status", i),
			Enabled: enabled,
			Owner:   "router",
		}
		if enabled {
			tm.NextRun = now.Add(time.Duration(25-i) * time.Minute)
		}
		if i < 200 {
			tm.Runs = []TimerRun{
				{FiredAt: now.Add(-24 * time.Hour), TriggerID: fmt.Sprintf("t%d", (i%100)+1), Status: "replied"},
				{FiredAt: now.Add(-48 * time.Hour), TriggerID: fmt.Sprintf("t%d", ((i+1)%100)+1), Status: "replied"},
			}
		}
		sp.st.Timers = append(sp.st.Timers, tm)
	}
	sp.st.PinnedTopics = []string{"Prod-Topic-01", "Prod-Topic-03"}
	sp.mu.Unlock()

	// Seed 14 task markdown files (~2.6KB each, ~37KB total) mentioning active/inactive workers + e/t refs.
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	prose := strings.Repeat("- 持续推进中：检查集群吞吐、核对分区边界、验证增量对账输出并同步下游评测结果，链接 https://example.com/docs/runbook/12345 。\n", 18)
	for i := 0; i < 14; i++ {
		var sb strings.Builder
		fmt.Fprintf(&sb, "# Task Card %02d — 生产任务推进与验收\n\n", i)
		if i < 5 {
			// Match active worker i's topic so worker-prod-0000..0004 attach to tasks 0..4.
			fmt.Fprintf(&sb, "- **Topic**: Prod-Topic-%02d\n", i)
		} else {
			// Leave topic hint unset for i>=5 so stopped workers & SQLite refs resolve topic attribution.
			fmt.Fprintf(&sb, "- **Status**: 阶段 %d 验收中\n", i+1)
		}
		if i < 5 {
			fmt.Fprintf(&sb, "- **Status**: 阶段 %d 验收中\n", i+1)
		}
		fmt.Fprintf(&sb, "- [x] 阶段一完成 (`worker-prod-%04d`, `e%d`, `#t%d`)\n", 100+i*3, 1+i, 1+i)
		fmt.Fprintf(&sb, "- [~] 阶段二推进 (`worker-prod-%04d`, `worker-prod-%04d`)\n", 101+i*3, 102+i*3)
		if i < 5 {
			fmt.Fprintf(&sb, "- [ ] 活跃子任务 (`worker-prod-%04d`)\n", i)
		} else if i == 5 {
			fmt.Fprintf(&sb, "- [ ] 回溯无 topic worker (`worker-prod-0055`, `worker-prod-0015`)\n")
		} else {
			fmt.Fprintf(&sb, "- [ ] 待确认收尾 (`#t%d`)\n", 20+i)
		}
		sb.WriteString("\n## 详细记录\n")
		sb.WriteString(prose)
		p := filepath.Join(tasksDir, fmt.Sprintf("task-prod-%02d.md", i))
		if err := os.WriteFile(p, []byte(sb.String()), 0o600); err != nil {
			tb.Fatal(err)
		}
		// Distinct mtimes so sort order is deterministic.
		mt := now.Add(-time.Duration(i) * time.Minute)
		_ = os.Chtimes(p, mt, mt)
	}

	// Seed ~5KB okr.md
	var okrBuf strings.Builder
	okrBuf.WriteString("# Q4 OKR\n\n## Objective 1: Data Quality & Latency\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&okrBuf, "- [ ] KR %02d: Keep notebook and pipeline latency low across production workloads\n", i)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "okr.md"), []byte(okrBuf.String()), 0o600); err != nil {
		tb.Fatal(err)
	}

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	return sp, srv, call
}

func TestForEachWordTokenMatchesRegexSplit(t *testing.T) {
	t.Parallel()
	samples := []string{
		"",
		"   \t\n  ",
		"---",
		"worker-prod_0001",
		"foo,bar.baz/qux:e123:#t456",
		"话题：中文测试，含`worker-zh-1`与「引文」以及 https://example.com/a/b?x=1&y=2",
		"Unicode numbers ² Ⅳ ٣ and Cyrillic привет_мир and Japanese テスト-01",
		"Combining mark e\u0301 splitting and emoji 🚀✨done✅",
		"Invalid UTF-8 bytes abc\xffdef\xfe\x80ghi-123_ok",
		"```go\nworker-in-fence\n```\n",
	}
	for _, s := range samples {
		var want []string
		for _, part := range nbWordBoundRe.Split(s, -1) {
			if part != "" {
				want = append(want, part)
			}
		}
		var got []string
		forEachWordToken(s, func(tok string) bool {
			got = append(got, tok)
			return true
		})
		if !slices.Equal(got, want) {
			t.Fatalf("forEachWordToken(%q) = %#v, want %#v", s, got, want)
		}
		for _, tok := range want {
			if !textMentionsToken(s, tok) {
				t.Fatalf("textMentionsToken(%q, %q) = false, want true", s, tok)
			}
		}
		if textMentionsToken(s, "definitely-absent-token-xyz") {
			t.Fatalf("textMentionsToken(%q, absent) = true, want false", s)
		}
		if textMentionsToken(s, "") || textMentionsToken("", "a") {
			t.Fatalf("textMentionsToken empty input must return false")
		}
	}
}

func TestParseTaskMarkdownDetailGuardsEquivalence(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"# ✨ [Main Title](https://example.com/x) `v2`",
		"- **Topic**: Alpha-Track · extra metadata",
		"- [x] Done step (`e101`, link https://example.com/e999/t888)",
		"- `[~]` Doing **active** step (#t202)",
		"- [ ] Todo ~~old~~ step",
		"• Bullet prose line after fallbacks are populated",
		"## 下一步",
		"2) Confirm **release** gate [checklist](https://example.com/chk)",
		"```",
		"e777 #t666",
		"```",
		"- **Blocked**:",
		"  1. Waiting on QA sign-off",
		"中文话题：Fallback-Zh",
	}, "\n")
	got := parseTaskMarkdownDetail("sample-stem", raw)
	if got.Title != "Main Title v2" {
		t.Fatalf("Title = %q, want %q", got.Title, "Main Title v2")
	}
	if got.TopicHint != "Alpha-Track" {
		t.Fatalf("TopicHint = %q, want %q", got.TopicHint, "Alpha-Track")
	}
	if got.ProgressDone != 1 || got.ProgressInProgress != 1 || got.ProgressTotal != 3 {
		t.Fatalf("Progress = %d/%d/%d, want 1/1/3", got.ProgressDone, got.ProgressInProgress, got.ProgressTotal)
	}
	if !slices.Equal(got.EntryRefs, []string{"e101"}) {
		t.Fatalf("EntryRefs = %v, want [e101] (must strip URL e999 and fenced e777)", got.EntryRefs)
	}
	if !slices.Equal(got.TriggerRefs, []string{"t202"}) {
		t.Fatalf("TriggerRefs = %v, want [t202] (must strip URL t888 and fenced t666)", got.TriggerRefs)
	}
	if got.Note != "Confirm release gate checklist" {
		t.Fatalf("Note = %q, want %q", got.Note, "Confirm release gate checklist")
	}
	// Verify inline TOPIC uppercase case-fold detection without Chinese label.
	got2 := parseTaskMarkdownDetail("en-only", "# Title\n- Inline TOPIC: \"Fold-Case\"\n")
	if got2.TopicHint != "Fold-Case" {
		t.Fatalf("TopicHint (uppercase TOPIC) = %q, want %q", got2.TopicHint, "Fold-Case")
	}
}

func TestSuperNotebookSemanticEquivalenceAndRealTimeRefresh(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	now := time.Now().Truncate(time.Second)

	// Seed off-window entries and triggers.
	if err := saveState(sp.db, &State{
		Entries: []*Entry{
			{ID: "e10", Role: "calico", Thread: mainThread, Text: "Origin entry", Topic: "Origin-Resolved-Topic", At: now.Add(-5 * time.Hour)},
			{ID: "e20", Role: "user", Thread: mainThread, Text: "Trig entry", Topic: "Trigger-Resolved-Topic", At: now.Add(-3 * time.Hour)},
		},
		Triggers: []*Trigger{
			{ID: "t20", Source: "chat", Thread: mainThread, Topic: "Trigger-Resolved-Topic", Entry: "e20", At: now.Add(-3 * time.Hour), Status: "delivered"},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	artFile := filepath.Join(sp.dir, "summary-today.md")
	if err := os.WriteFile(artFile, []byte("# Today Deliverable Heading\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sp.mu.Lock()
	// Add 1,500 unrelated historical workers to force the large-worker-set path.
	for i := 0; i < 1500; i++ {
		name := fmt.Sprintf("hist-noise-%04d", i)
		sp.st.Workers[name] = &Worker{
			Name:      name,
			Status:    "done",
			Ended:     true,
			Topic:     "Noise-Topic",
			Thread:    mainThread,
			CreatedAt: now.Add(-time.Duration(100+i) * time.Minute),
			EndedAt:   now.Add(-time.Duration(99+i) * time.Minute),
		}
	}
	// Tie-breaking test: two inactive workers with IDENTICAL activity time & CreatedAt; Name ASC ("tie-a" < "tie-b") must win.
	tieAt := now.Add(-20 * time.Minute)
	sp.st.Workers["tie-b"] = &Worker{Name: "tie-b", Status: "stopped", Ended: true, Stopped: true, Topic: "Tie-B-Topic", Thread: mainThread, CreatedAt: tieAt, EndedAt: tieAt}
	sp.st.Workers["tie-a"] = &Worker{Name: "tie-a", Status: "stopped", Ended: true, Stopped: true, Topic: "Tie-A-Topic", Thread: mainThread, CreatedAt: tieAt, EndedAt: tieAt}
	// Seed 20 mentioned inactive workers in a separate task file so len(inactiveWorkers) > len(rfTokens)
	// for tie-task.md, exercising the map-lookup + rank-sort branch as well.
	var bulkMention strings.Builder
	bulkMention.WriteString("# Bulk Mentions\n")
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("bulk-ended-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name:      name,
			Status:    "done",
			Ended:     true,
			Topic:     "Bulk-Topic",
			Thread:    mainThread,
			CreatedAt: now.Add(-time.Duration(30+i) * time.Minute),
			EndedAt:   now.Add(-time.Duration(29+i) * time.Minute),
		}
		fmt.Fprintf(&bulkMention, "- `%s`\n", name)
	}
	// Inactive worker mentioned ONLY inside a fenced code block, resolved via off-window OriginEntry e10.
	sp.st.Workers["fenced-wk"] = &Worker{Name: "fenced-wk", Status: "done", Ended: true, OriginEntry: "e10", Thread: mainThread, CreatedAt: now.Add(-15 * time.Minute), EndedAt: now.Add(-14 * time.Minute)}
	// Inactive worker matched ONLY via task filename stem, resolved via in-memory entry scan.
	sp.st.Workers["stem-match-wk"] = &Worker{ID: "wid-stem", Name: "stem-match-wk", Status: "done", Ended: true, Thread: mainThread, CreatedAt: now.Add(-12 * time.Minute), EndedAt: now.Add(-11 * time.Minute)}
	// Active worker covered by task + active uncovered worker.
	sp.st.Workers["live-covered"] = &Worker{Name: "live-covered", Label: "Live Covered", Status: "working", Topic: "Live-Topic", Thread: mainThread, CreatedAt: now.Add(-5 * time.Minute)}
	sp.st.Workers["live-adhoc"] = &Worker{Name: "live-adhoc", Label: "Live AdHoc", Status: "blocked", Topic: "AdHoc-Topic", Thread: mainThread, CreatedAt: now.Add(-2 * time.Minute)}

	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: "e300", Role: "event", Tone: "done", Thread: mainThread, Ref: "stem-match-wk", WorkerID: "wid-stem", Topic: "Stem-Entry-Topic", At: now.Add(-10 * time.Minute)},
		&Entry{ID: "e301", Role: "calico", Thread: mainThread, Text: "Generated report at " + artFile, Topic: "Live-Topic", At: now.Add(-1 * time.Minute)},
		&Entry{ID: "e302", Role: "calico", Thread: mainThread, Text: "Yesterday report /tmp/yesterday.md", Topic: "Live-Topic", At: now.Add(-36 * time.Hour)},
	)
	// Enabled timers with equal NextRun must tie-break by idNum(ID) ASC; disabled timers must be omitted.
	nextT := now.Add(30 * time.Minute)
	sp.st.Timers = append(sp.st.Timers,
		&Timer{ID: "tm10", Spec: "in 30m", Text: "Later id", NextRun: nextT, Enabled: true},
		&Timer{ID: "tm2", Spec: "in 30m", Text: "Earlier id", NextRun: nextT, Enabled: true},
		&Timer{ID: "tm1", Spec: "in 10m", Text: "Disabled", NextRun: now.Add(10 * time.Minute), Enabled: false},
		&Timer{ID: "tm3", Spec: "in 15m", Text: "Soonest", NextRun: now.Add(15 * time.Minute), Enabled: true},
	)
	sp.mu.Unlock()

	writeTask := func(name, content string, offset time.Duration) {
		p := filepath.Join(tasksDir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(offset)
		_ = os.Chtimes(p, mt, mt)
	}
	writeTask("tie-task.md", "# Tie Break\n- [ ] mentions `tie-b` and `tie-a`\n", -1*time.Minute)
	writeTask("bulk-mentions.md", bulkMention.String(), -1*time.Minute-30*time.Second)
	writeTask("fenced-task.md", "# Fenced Worker\n- [ ] step\n```\nfenced-wk\n```\n", -2*time.Minute)
	writeTask("stem-match-wk.md", "# Stem Matched\n- [x] done\n", -3*time.Minute)
	writeTask("live-task.md", "# Live Covered Card\n- [~] running `live-covered`\n", -4*time.Minute)
	writeTask("trigger-task.md", "# Trigger Card\n- [ ] ref `#t20`\n", -5*time.Minute)

	getNB := func() notebookView {
		rec := call(http.MethodGet, "/api/super/notebook", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/notebook = %d: %s", rec.Code, rec.Body.String())
		}
		var nb notebookView
		if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil {
			t.Fatalf("unmarshal notebook: %v", err)
		}
		return nb
	}

	nb := getNB()
	byID := map[string]notebookTask{}
	for _, tk := range nb.Tasks {
		byID[tk.ID] = tk
	}
	if byID["tie-task"].Topic != "Tie-A-Topic" {
		t.Fatalf("tie-task Topic = %q, want Tie-A-Topic (tie-break by Name ASC)", byID["tie-task"].Topic)
	}
	if byID["fenced-task"].Topic != "Origin-Resolved-Topic" || byID["fenced-task"].EntryID != "e10" {
		t.Fatalf("fenced-task = %+v, want Topic=Origin-Resolved-Topic EntryID=e10", byID["fenced-task"])
	}
	if byID["stem-match-wk"].Topic != "Stem-Entry-Topic" || byID["stem-match-wk"].EntryID != "e300" {
		t.Fatalf("stem-match-wk = %+v, want Topic=Stem-Entry-Topic EntryID=e300", byID["stem-match-wk"])
	}
	if byID["live-task"].Topic != "Live-Topic" || byID["live-task"].Tone != "active" || byID["live-task"].Worker != "live-covered" {
		t.Fatalf("live-task = %+v, want active live-covered on Live-Topic", byID["live-task"])
	}
	if byID["trigger-task"].Topic != "Trigger-Resolved-Topic" || byID["trigger-task"].EntryID != "e20" {
		t.Fatalf("trigger-task = %+v, want Trigger-Resolved-Topic / e20", byID["trigger-task"])
	}
	if byID["w:live-adhoc"].Topic != "AdHoc-Topic" || byID["w:live-adhoc"].Tone != "attn" || !byID["w:live-adhoc"].AdHoc {
		t.Fatalf("w:live-adhoc = %+v, want AdHoc attn on AdHoc-Topic", byID["w:live-adhoc"])
	}
	// Artifacts: only today's file with peeked Markdown H1 title.
	if len(nb.Artifacts) != 1 || nb.Artifacts[0].Title != "Today Deliverable Heading" {
		t.Fatalf("Artifacts = %+v, want 1 today artifact titled 'Today Deliverable Heading'", nb.Artifacts)
	}
	// Timers: only enabled, sorted by NextRun then idNum(ID).
	wantTimers := []string{"tm3", "tm2", "tm10"}
	gotTimers := make([]string, len(nb.Timers))
	for i, tm := range nb.Timers {
		gotTimers[i] = tm.ID
	}
	if !reflect.DeepEqual(gotTimers, wantTimers) {
		t.Fatalf("Timers = %v, want %v", gotTimers, wantTimers)
	}

	// Real-time refresh check: edit live-task.md immediately and re-fetch; must reflect 0-staleness update.
	writeTask("live-task.md", "# Live Covered Card\n- [x] step 1 (`live-covered`)\n- [x] step 2\n", 0)
	nb2 := getNB()
	var updated notebookTask
	for _, tk := range nb2.Tasks {
		if tk.ID == "live-task" {
			updated = tk
		}
	}
	if updated.ProgressDone != 2 || updated.ProgressTotal != 2 {
		t.Fatalf("real-time refresh missed task edit: got progress %d/%d, want 2/2", updated.ProgressDone, updated.ProgressTotal)
	}
}

func TestSuperNotebookProdScaleMatchesNaiveReferenceAndMeetsLatencyBudget(t *testing.T) {
	sp, _, call := seedNotebookProdScaleEnv(t)

	// Run 3 consecutive requests (mirroring production probe) and check latency + determinism.
	var firstBody []byte
	var durations []time.Duration
	for i := 0; i < 3; i++ {
		start := time.Now()
		rec := call(http.MethodGet, "/api/super/notebook", nil)
		elapsed := time.Since(start)
		durations = append(durations, elapsed)
		if rec.Code != http.StatusOK {
			t.Fatalf("req %d: GET /api/super/notebook = %d: %s", i, rec.Code, rec.Body.String())
		}
		if i == 0 {
			firstBody = append([]byte(nil), rec.Body.Bytes()...)
		} else if !bytes.Equal(firstBody, rec.Body.Bytes()) {
			t.Fatalf("req %d returned non-deterministic body", i)
		}
	}

	var nb notebookView
	if err := json.Unmarshal(firstBody, &nb); err != nil {
		t.Fatalf("unmarshal notebook: %v", err)
	}
	// 14 task files + 4 uncovered active workers (workers 0..4 covered, 5..8 uncovered).
	if len(nb.Tasks) != 18 {
		t.Fatalf("len(Tasks) = %d, want 18 (14 file tasks + 4 ad-hoc active workers)", len(nb.Tasks))
	}
	if len(nb.Artifacts) == 0 {
		t.Fatalf("expected non-empty today's artifacts")
	}
	if len(nb.Timers) != 20 {
		t.Fatalf("len(Timers) = %d, want 20 (capped from 24 enabled)", len(nb.Timers))
	}
	if len(nb.Plans) != 40 {
		t.Fatalf("len(Plans) = %d, want 40", len(nb.Plans))
	}

	// Cross-check task worker matching against naive regex Split oracle across ALL 3,044 workers.
	rawTasks := readNotebookTaskFiles(sp.memDir())
	sp.mu.Lock()
	allWorkers := make([]*Worker, 0, len(sp.st.Workers))
	for _, wk := range sp.st.Workers {
		if wk != nil {
			allWorkers = append(allWorkers, cloneWorker(wk))
		}
	}
	sp.mu.Unlock()
	sort.Slice(allWorkers, func(i, j int) bool {
		if !allWorkers[i].CreatedAt.Equal(allWorkers[j].CreatedAt) {
			return allWorkers[i].CreatedAt.After(allWorkers[j].CreatedAt)
		}
		if allWorkers[i].Name != allWorkers[j].Name {
			return allWorkers[i].Name < allWorkers[j].Name
		}
		return allWorkers[i].PaneID < allWorkers[j].PaneID
	})
	byID := map[string]notebookTask{}
	for _, tk := range nb.Tasks {
		byID[tk.ID] = tk
	}
	for _, rf := range rawTasks {
		var wantActive []string
		for _, wk := range allWorkers {
			if isNotebookInactiveWorker(wk) {
				continue
			}
			// Naive regex Split check.
			mentioned := slices.Contains(nbWordBoundRe.Split(rf.text, -1), wk.Name) ||
				slices.Contains(nbWordBoundRe.Split(rf.stem, -1), wk.Name)
			if !mentioned {
				continue
			}
			if wkTp := cleanTopic(wk.Topic); wkTp != "" && rf.parsed.TopicHint != "" && topicsConflict(wkTp, rf.parsed.TopicHint) {
				continue
			}
			wantActive = append(wantActive, wk.Name)
		}
		gotTk, ok := byID[rf.stem]
		if !ok {
			t.Fatalf("missing task %q", rf.stem)
		}
		gotActive := make([]string, len(gotTk.Workers))
		for i, w := range gotTk.Workers {
			gotActive[i] = w.Name
		}
		if !slices.Equal(gotActive, wantActive) {
			t.Fatalf("task %q active workers = %v, want %v", rf.stem, gotActive, wantActive)
		}
	}

	// Before the fix this exact 3,044-worker fixture took ~3,680ms/req.
	// Guard with a generous 150ms budget so even noisy CI / -race stays green while catching any O(tasks*workers) regression.
	const maxAllowed = 150 * time.Millisecond
	for i, d := range durations {
		t.Logf("prod-scale GET /api/super/notebook #%d: %v (body=%d bytes)", i+1, d, len(firstBody))
		if d > maxAllowed {
			t.Fatalf("req %d took %v, exceeds regression budget %v", i+1, d, maxAllowed)
		}
	}
}

func BenchmarkSuperNotebookProdScale(b *testing.B) {
	_, _, call := seedNotebookProdScaleEnv(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := call(http.MethodGet, "/api/super/notebook", nil)
		if rec.Code != http.StatusOK {
			b.Fatalf("GET /api/super/notebook = %d: %s", rec.Code, rec.Body.String())
		}
	}
}
