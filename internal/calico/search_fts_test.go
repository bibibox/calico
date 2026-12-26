package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func searchGET(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder, raw string) SearchResult {
	t.Helper()
	rec := call("GET", "/api/super/search?"+raw, nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/search?%s = %d: %s", raw, rec.Code, rec.Body.String())
	}
	var out SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	return out
}

func TestSearchTokenizerCJKAndIdentifiers(t *testing.T) {
	t.Parallel()
	idx := searchIndexText("示例文本 scan_word.py renderSampleResults 全角ＡＢＣ")
	for _, want := range []string{"示例", "例文", "文本", "scan", "word", "py", "render", "sample", "results", "abc"} {
		if !strings.Contains(" "+idx+" ", " "+want+" ") {
			t.Fatalf("index tokens %q missing %q", idx, want)
		}
	}
	match, groups := buildFTSQuery("示例文本 scan_word.py")
	if match == "" || len(groups) < 2 {
		t.Fatalf("buildFTSQuery = %q groups=%d", match, len(groups))
	}
	if !strings.Contains(match, `"示例 例文 文本"`) || !strings.Contains(match, `"scan word py"`) {
		t.Fatalf("unexpected FTS query: %q", match)
	}
	// Single-character CJK query keeps a unigram token.
	if m, _ := buildFTSQuery("昆"); !strings.Contains(m, `"昆"`) {
		t.Fatalf("single CJK query = %q", m)
	}
}

func TestSearchFTSChineseMultiCharAndIdentifiers(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	base := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)
	add := func(role, text string, off int) string {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		e := &Entry{ID: sp.st.nextID("e"), Role: role, Thread: mainThread, Text: text, At: base.Add(time.Duration(off) * time.Minute)}
		sp.st.Entries = append(sp.st.Entries, e)
		sp.changedLocked()
		return e.ID
	}
	zh := add("user", "示例文本核对完成，报告在 ~/workspace/scripts/scan_word.py", 1)
	camel := add("calico", "Optimized renderSampleResults pipeline for the drawer.", 2)
	sp.flush()

	if r := searchGET(t, call, "q="+url.QueryEscape("示例文本")); r.Total != 1 || r.Results[0].ID != zh {
		t.Fatalf("multi-char CJK search = %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("示例文")); r.Total != 1 || r.Results[0].ID != zh {
		t.Fatalf("CJK prefix phrase search = %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("scan_word.py")); r.Total != 1 || r.Results[0].ID != zh {
		t.Fatalf("path search = %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("renderSampleResults")); r.Total != 1 || r.Results[0].ID != camel {
		t.Fatalf("camel whole-token search = %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("results")); r.Total != 1 || r.Results[0].ID != camel {
		t.Fatalf("camel subtoken search = %+v", r)
	}
	if r := searchGET(t, call, "q="+url.QueryEscape("示例文本 nonexistent")); r.Total != 0 {
		t.Fatalf("AND semantics broken: %+v", r)
	}
}

func TestSearchFTSChineseBigramFallback(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "示例机组任务已归档", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Strict adjacency for 示例文本 misses; the bigram coverage fallback still
	// recalls the document through the shared 示例 bigram.
	r := searchGET(t, call, "q="+url.QueryEscape("示例文本"))
	if r.Total < 1 || r.Results[0].ID != e.ID {
		t.Fatalf("bigram fallback recall = %+v", r)
	}
}

func TestSearchFTSTopicScope(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "风格迁移专题", Text: "topic body", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "scope=topic&q="+url.QueryEscape("风格迁移"))
	if r.Total != 1 || len(r.Results) != 1 || r.Results[0].Kind != searchKindTopic || r.Results[0].Title != "风格迁移专题" {
		t.Fatalf("topic scope search = %+v", r)
	}
}

func TestSearchFTSHistoricalWorkerBeyondTwelveHours(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now().Truncate(time.Second)
	old := &Worker{
		Name:      "worker-hist-zq42",
		Label:     "历史巡检",
		Kind:      "claude",
		Task:      "rotate-credential-zq42 audit",
		Status:    "done",
		Ended:     true,
		CreatedAt: now.Add(-36 * time.Hour),
		ReportAt:  now.Add(-20 * time.Hour),
		EndedAt:   now.Add(-20 * time.Hour),
		Thread:    mainThread,
		Machine:   "test-node",
		Session:   "old-session",
	}
	sp.mu.Lock()
	sp.st.Workers[old.Name] = old
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	if len(sp.s.superState(t.Context()).Workers) != 0 {
		t.Fatal("archived worker should be outside the default snapshot")
	}
	r := searchGET(t, call, "scope=worker&q="+url.QueryEscape("rotate-credential-zq42"))
	if r.Total != 1 || len(r.Results) != 1 {
		t.Fatalf("historical worker search = %+v", r)
	}
	h := r.Results[0]
	if h.ID != old.Name || h.Kind != searchKindWorker || !strings.Contains(h.Title, "历史巡检") {
		t.Fatalf("worker hit = %+v", h)
	}
	if time.Since(h.At) < 12*time.Hour {
		t.Fatalf("worker hit time %v should be older than 12h", h.At)
	}
	var route struct {
		Worker    string
		Status    string
		Ended     bool
		Machine   string
		Session   string
		AgentKind string    `json:"agent_kind"`
		EndedAt   time.Time `json:"ended_at"`
	}
	if err := json.Unmarshal(h.Route, &route); err != nil || route.Worker != old.Name || route.Status != old.Status ||
		!route.Ended || route.Machine != old.Machine || route.Session != old.Session || route.AgentKind != old.Kind || !route.EndedAt.Equal(old.EndedAt) {
		t.Fatalf("archived worker route = %+v, err = %v", route, err)
	}
}

func TestSearchFTSDreamsBeyondThirtyAndMemorySearch(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	dreams := filepath.Join(sp.routerDir(), "dreams")
	if err := os.MkdirAll(dreams, 0o700); err != nil {
		t.Fatal(err)
	}
	// 40 journals: the oldest one carries the unique token and would have been
	// cut by the old 30-entry listDreamPaths cap.
	for i := 0; i < 40; i++ {
		name := time.Date(2026, 1, 1, 4, 0, 0, 0, time.Local).AddDate(0, 0, i).Format("2006-01-02") + "-0400.md"
		body := fmt.Sprintf("# Dream %02d\n\nRoutine consolidation notes.\n", i)
		if i == 0 {
			body += "\n- Legacy token: dream-needle-vx81\n"
		}
		if err := os.WriteFile(filepath.Join(dreams, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := searchGET(t, call, "scope=memory&q=dream-needle-vx81")
	if r.Total != 1 || r.Results[0].Kind != searchKindDream {
		t.Fatalf("old dream search = %+v", r)
	}
	// Legacy memory endpoint uses the same index and keeps its response shape.
	rec := call("GET", "/api/super/memory/search?q=dream-needle-vx81", nil)
	if rec.Code != 200 {
		t.Fatalf("memory search = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Files      []memFile `json:"files"`
		Dreams     []memFile `json:"dreams"`
		TotalFiles int       `json:"total_files"`
		TotalHits  int       `json:"total_hits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.TotalFiles != 1 || len(out.Dreams) != 1 || !strings.Contains(out.Dreams[0].Name, "2026-01-01") {
		t.Fatalf("memory endpoint dream = %+v", out)
	}
}

func TestMemorySearchWaitsForBackfill(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	notes := filepath.Join(sp.memDir(), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "backfill.md"), []byte("# Backfill\n\nneedle-backfill-wait-99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	sp.mu.Lock()
	sp.searchBackfillDone = done
	sp.mu.Unlock()

	waited := false
	go func() {
		time.Sleep(40 * time.Millisecond)
		waited = true
		close(done)
	}()

	rec := call("GET", "/api/super/memory/search?q=needle-backfill-wait-99", nil)
	if !waited {
		t.Fatal("GET /api/super/memory/search returned before searchBackfillDone closed")
	}
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/memory/search = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Files      []memFile `json:"files"`
		TotalFiles int       `json:"total_files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.TotalFiles != 1 || len(out.Files) != 1 || out.Files[0].Name != "notes/backfill.md" {
		t.Fatalf("unexpected memory search result after backfill wait: %+v", out)
	}
}

func TestSearchFTSHistoricalFileDeliverable(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID:     sp.st.nextID("e"),
		Role:   "calico",
		Thread: mainThread,
		Text:   "报告已生成。",
		At:     time.Now().Add(-48 * time.Hour),
		Files:  []string{"~/code/shop-api/bench-pagination-fz33.html"},
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "scope=file&q=bench-pagination-fz33")
	if r.Total != 1 || r.Results[0].ID != "~/code/shop-api/bench-pagination-fz33.html" {
		t.Fatalf("file deliverable search = %+v", r)
	}
	if r.Results[0].Kind != searchKindFile || !strings.Contains(r.Results[0].Title, "bench-pagination-fz33") {
		t.Fatalf("file hit fields = %+v", r.Results[0])
	}
}

func TestSearchFTSBackfillFromExistingDB(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	// Simulate an upgraded database: an entry exists in SQLite but not in the
	// search index, and the Super was created without a startup backfill.
	at := time.Now().Add(-72 * time.Hour)
	if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
		"e900", 900, at.Unix(), mainThread, `{"id":"e900","role":"user","thread":"chat:main","text":"legacybackfilltoken nine hundred"}`); err != nil {
		t.Fatal(err)
	}
	sp.startSearchBackfill()
	sp.waitForSearchBackfill()

	r := searchGET(t, call, "q=legacybackfilltoken")
	if r.Total != 1 || r.Results[0].ID != "e900" {
		t.Fatalf("backfilled search = %+v", r)
	}
	var marker string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker); err != nil || marker != "done" {
		t.Fatalf("backfill marker = %q err=%v", marker, err)
	}
}

func TestSearchFTSIncrementalUnflushedImmediately(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID:     sp.st.nextID("e"),
		Role:   "user",
		Thread: mainThread,
		Text:   "just typed incremental token wq17",
		At:     time.Now(),
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	// Deliberately no sp.flush(): search must index the pending row itself.
	r := searchGET(t, call, "q="+url.QueryEscape("incremental wq17"))
	if r.Total != 1 || r.Results[0].ID != e.ID {
		t.Fatalf("unflushed incremental search = %+v", r)
	}
}

func TestSearchFTSRankingBM25AndBoosts(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	titleHit := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "ranktoken", Text: "short note", At: now.Add(-time.Minute)}
	bodyHit := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "ranktoken appears only in the body of a much longer message that keeps going for a while", At: now}
	pinned := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "pinned ranktoken", At: now.Add(-time.Hour)}
	sp.st.Entries = append(sp.st.Entries, titleHit, bodyHit, pinned)
	for i := 0; i < 60; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
			Text: fmt.Sprintf("unrelated filler queue note %02d", i),
			At:   now.Add(-time.Duration(i+2) * time.Minute),
		})
	}
	sp.st.Pinned = append(sp.st.Pinned, pinned.ID)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "scope=all&q=ranktoken")
	var entryHits []SearchHit
	for _, h := range r.Results {
		if h.Kind == searchKindEntry {
			entryHits = append(entryHits, h)
		}
	}
	if len(entryHits) != 3 {
		t.Fatalf("ranking search entries = %+v (all %+v)", entryHits, r.Results)
	}
	if entryHits[0].ID != titleHit.ID {
		t.Fatalf("title-weighted hit should rank first, got %+v", entryHits)
	}
	// The pinned older message gets a business boost over the unpinned body hit.
	if entryHits[1].ID != pinned.ID {
		t.Fatalf("pinned boost should rank second, got %+v", entryHits)
	}

	// Worker relevance: a blocked, recently active worker outranks an old done one.
	blocked := &Worker{Name: "w-blocked-rk", Label: "rk-worker", Kind: "claude", Task: "rk-worker task", Status: "blocked", CreatedAt: now.Add(-2 * time.Hour), ReportAt: now}
	done := &Worker{Name: "w-done-rk", Label: "rk-worker", Kind: "claude", Task: "rk-worker task", Status: "done", Ended: true, CreatedAt: now.Add(-30 * time.Hour), ReportAt: now.Add(-20 * time.Hour)}
	sp.mu.Lock()
	sp.st.Workers[blocked.Name] = blocked
	sp.st.Workers[done.Name] = done
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()
	wr := searchGET(t, call, "scope=worker&q=rk-worker")
	if len(wr.Results) < 2 || wr.Results[0].ID != blocked.Name {
		t.Fatalf("worker boost ranking = %+v", wr.Results)
	}
}

func TestSearchFTSRestartPersistence(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "persistedtoken survives restart", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()
	if r := searchGET(t, call, "q=persistedtoken"); r.Total != 1 {
		t.Fatalf("pre-restart search = %+v", r)
	}
	var before int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	db.Close()

	dir := sp.dir
	db2, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	st, err := loadState(db2, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: nil}
	sp2 := &Super{s: srv, db: db2, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp2
	var after int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM search_fts`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("restart rebuilt index: before=%d after=%d", before, after)
	}
	rec := func() SearchResult {
		res := sp2.SearchScoped("", "persistedtoken", 30, "chat", "")
		return res
	}()
	if rec.Total != 1 || rec.Results[0].ID != e.ID {
		t.Fatalf("post-restart search = %+v", rec)
	}
}

func BenchmarkSearchFTSChatQuery(b *testing.B) {
	dir := b.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		b.Fatal(err)
	}
	base := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 2000; i++ {
		role := "calico"
		text := fmt.Sprintf("routine batch item %04d reported with renderSampleResults and 示例文本 notes", i)
		if i%7 == 0 {
			role = "user"
			text = fmt.Sprintf("请核对 sample_df 1020 分区 batch %04d 的完整性", i)
		}
		st.Entries = append(st.Entries, &Entry{
			ID: fmt.Sprintf("e%d", i+1), Role: role, Thread: mainThread, Text: text,
			At: base.Add(time.Duration(i) * time.Minute),
		})
	}
	if err := saveStateCached(db, st, nil, nil); err != nil {
		b.Fatal(err)
	}
	srv := &Server{token: "bench", home: dir}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	sp.SearchScoped("", "batch 1500", 30, "chat", "") // warm hash cache
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if r := sp.SearchScoped("", "batch 1500", 30, "chat", ""); r.Total == 0 {
			b.Fatal("benchmark query returned no hits")
		}
	}
}

func TestSearchFTSPaginationCursor(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	base := time.Now()
	sp.mu.Lock()
	var ids []string
	for i := 0; i < 5; i++ {
		e := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: fmt.Sprintf("pagecursor token row %d", i), At: base.Add(time.Duration(i) * time.Minute)}
		sp.st.Entries = append(sp.st.Entries, e)
		ids = append(ids, e.ID)
	}
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		raw := "q=" + url.QueryEscape("pagecursor") + "&limit=2"
		if cursor != "" {
			raw += "&cursor=" + url.QueryEscape(cursor)
		}
		r := searchGET(t, call, raw)
		for _, h := range r.Results {
			if seen[h.ID] {
				t.Fatalf("duplicate hit %s across pages", h.ID)
			}
			seen[h.ID] = true
		}
		pages++
		if !r.HasMore {
			if r.NextCursor != "" {
				t.Fatalf("final page must not carry a cursor")
			}
			break
		}
		if r.NextCursor == "" {
			t.Fatalf("has_more without next_cursor")
		}
		cursor = r.NextCursor
		if pages > 5 {
			t.Fatalf("pagination did not terminate")
		}
	}
	if len(seen) != len(ids) {
		t.Fatalf("pagination saw %d of %d hits", len(seen), len(ids))
	}
}

// ---------------------------------------------------------------- regression

// P0-1: memory/dream hits keep the body-derived snippet; the path only becomes
// the navigation id. File hits use the path as their snippet.
func TestSearchMemoryHitKeepsBodySnippet(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	if err := os.MkdirAll(filepath.Join(sp.memDir(), "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "# Neutral Notes\n\nsnippetneedle appears in this note body, never in its path.\n"
	if err := os.WriteFile(filepath.Join(sp.memDir(), "notes", "neutral.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := searchGET(t, call, "scope=memory&q=snippetneedle")
	if r.Total != 1 || len(r.Results) != 1 {
		t.Fatalf("memory search = %+v", r)
	}
	h := r.Results[0]
	if h.ID != "notes/neutral.md" {
		t.Fatalf("memory hit id = %q, want the route path", h.ID)
	}
	if !strings.Contains(h.Snippet, "snippetneedle appears in this note body") {
		t.Fatalf("memory snippet should come from the body, got %q", h.Snippet)
	}
	if strings.Contains(h.Snippet, "notes/neutral.md") {
		t.Fatalf("memory snippet leaked the path: %q", h.Snippet)
	}
}

func TestSearchFileHitSnippetIsPathOnly(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID:     sp.st.nextID("e"),
		Role:   "calico",
		Thread: mainThread,
		Text:   "the report is ready in the attachments",
		At:     time.Now(),
		Files:  []string{"~/demo/artifact-fz77.html"},
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "scope=file&q=artifact-fz77")
	if r.Total != 1 || len(r.Results) != 1 {
		t.Fatalf("file search = %+v", r)
	}
	h := r.Results[0]
	if h.ID != "~/demo/artifact-fz77.html" {
		t.Fatalf("file hit id = %q", h.ID)
	}
	if !strings.Contains(h.Snippet, "artifact-fz77.html") {
		t.Fatalf("file snippet should carry the path, got %q", h.Snippet)
	}
	if strings.Contains(h.Snippet, "report is ready") {
		t.Fatalf("file snippet should not splice the entry body, got %q", h.Snippet)
	}
}

// P0-2: the memory endpoint must rank through the explicit bm25 expression, not
// the select alias that can resolve to FTS5's negative hidden rank column.
func TestMemorySearchRanksByRelevance(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	notes := filepath.Join(sp.memDir(), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	// Title match in a short file outranks a single body mention buried in a
	// long file; the alias bug would invert exactly this order.
	if err := os.WriteFile(filepath.Join(notes, "alpha.md"), []byte("# ordertoken\n\nshort note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	long := "# Other\n\n" + strings.Repeat("filler words here ", 120) + " ordertoken\n"
	if err := os.WriteFile(filepath.Join(notes, "beta.md"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := call("GET", "/api/super/memory/search?q=ordertoken", nil)
	if rec.Code != 200 {
		t.Fatalf("memory search = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Files []memFile `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("memory results = %+v", out.Files)
	}
	if out.Files[0].Name != "notes/alpha.md" {
		t.Fatalf("relevance order = %s, %s; want notes/alpha.md first", out.Files[0].Name, out.Files[1].Name)
	}
}

// P0-3: role/topic/kind words and the fixed memory path prefixes must not be
// indexed as searchable text.
func TestSearchMetaExcludesRoleTopicAndMemoryPrefix(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID:     sp.st.nextID("e"),
		Role:   "calico",
		Thread: mainThread,
		Topic:  "示例专题",
		Text:   "standalone neutral sentence",
		At:     time.Now(),
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	if r := searchGET(t, call, "q=calico"); r.Total != 0 {
		t.Fatalf("role leaked into the index: %+v", r)
	}
	if r := searchGET(t, call, "scope=topic&q=topic"); r.Total != 0 {
		t.Fatalf("topic kind leaked into the index: %+v", r)
	}
	if r := searchGET(t, call, "scope=topic&q="+url.QueryEscape("示例专题")); r.Total != 1 {
		t.Fatalf("real topic text should still match: %+v", r)
	}

	// Create the memory tree by hand instead of ensureMemory: the seeded hub
	// files mention "memory/..." in their own bodies, which would match for the
	// right reason and mask a meta regression.
	if err := os.MkdirAll(filepath.Join(sp.memDir(), "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "notes", "plain.md"), []byte("# Plain\n\nquiet words\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := searchGET(t, call, "scope=memory&q=memory"); r.Total != 0 {
		t.Fatalf("memory/ prefix leaked into the index: %+v", r)
	}
	if r := searchGET(t, call, "scope=memory&q=md"); r.Total != 0 {
		t.Fatalf(".md suffix leaked into the index: %+v", r)
	}
	if r := searchGET(t, call, "scope=memory&q=plain"); r.Total != 1 {
		t.Fatalf("real memory text should still match: %+v", r)
	}
}

// P1-1: when a page is truncated by limit, NextCursor must advance only past
// the rows actually consumed so no hit is skipped.
func TestSearchPaginationConsumesExactlyReturnedRows(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	base := time.Now()
	dropped := &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, InPlace: true,
		Re: &Quote{Entry: "e999999"}, Text: "hiddenpage token", At: base,
	}
	sp.mu.Lock()
	keep := make([]*Entry, 0, 3)
	for i := 0; i < 3; i++ {
		keep = append(keep, &Entry{
			ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
			Text: fmt.Sprintf("hiddenpage token kept %d", i),
			At:   base.Add(-time.Duration(i+1) * time.Minute),
		})
	}
	sp.st.Entries = append(sp.st.Entries, dropped)
	sp.st.Entries = append(sp.st.Entries, keep...)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		raw := "q=hiddenpage&limit=2"
		if cursor != "" {
			raw += "&cursor=" + url.QueryEscape(cursor)
		}
		r := searchGET(t, call, raw)
		for _, h := range r.Results {
			if seen[h.ID] {
				t.Fatalf("duplicate hit %s", h.ID)
			}
			seen[h.ID] = true
		}
		if r.HasMore {
			if r.NextCursor == "" {
				t.Fatalf("has_more without next_cursor")
			}
			cursor = r.NextCursor
			if pages > 4 {
				t.Fatalf("pagination did not terminate")
			}
			continue
		}
		break
	}
	if seen[dropped.ID] {
		t.Fatalf("un-jumpable hidden entry leaked into results")
	}
	if len(seen) != len(keep) {
		t.Fatalf("pagination saw %d hits, want %d (%v)", len(seen), len(keep), seen)
	}
}

// P1-1: scope=all must page past rows that hydration drops instead of returning
// an empty page with has_more=true.
func TestSearchScopeAllPagesPastUnjumpableRows(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	base := time.Now()
	sp.mu.Lock()
	for i := 0; i < 2; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, InPlace: true,
			Topic: "allpage", Text: "allpage allpage allpage",
			At: base.Add(-time.Duration(i) * time.Minute), Re: &Quote{Entry: "e888888"},
		})
	}
	w := &Worker{
		Name: "w-allpage-fz", Label: "alpha", Kind: "claude",
		Task:      "run a long routine audit that mentions allpage once among many filler words",
		Status:    "done",
		CreatedAt: base.Add(-20 * time.Minute),
		Thread:    mainThread,
	}
	sp.st.Workers[w.Name] = w
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "scope=all&limit=1&q=allpage")
	if len(r.Results) == 0 {
		t.Fatalf("scope=all stopped on dropped rows: has_more=%v total=%d", r.HasMore, r.Total)
	}
	found := false
	for _, h := range r.Results {
		if h.Kind == searchKindWorker && h.ID == w.Name {
			found = true
		}
	}
	if !found {
		t.Fatalf("first non-empty page should reach the worker hit, got %+v", r.Results)
	}
}

// P1-2: the original TEXT-PK search_docs table must migrate to an explicit
// INTEGER PRIMARY KEY that stays aligned with search_fts across VACUUM.
func TestSearchDocsRowIDMigrationAndVacuum(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE search_docs (
			doc_id TEXT PRIMARY KEY, kind TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '', body TEXT NOT NULL DEFAULT '',
			meta TEXT NOT NULL DEFAULT '', route_json TEXT NOT NULL DEFAULT '{}',
			ts INTEGER NOT NULL DEFAULT 0, boost REAL NOT NULL DEFAULT 0,
			hash TEXT NOT NULL DEFAULT '')`,
		`CREATE VIRTUAL TABLE search_fts USING fts5(
			doc_id UNINDEXED, kind UNINDEXED, title, meta, body,
			tokenize='unicode61 remove_diacritics 2')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 3; i++ {
		docID := fmt.Sprintf("entry:legacy%d", i)
		body := fmt.Sprintf("legacyneedle row %d", i)
		if _, err := raw.Exec(`INSERT INTO search_docs(rowid,doc_id,kind,body,hash) VALUES(?,?,?,?,?)`,
			i, docID, searchKindEntry, body, fmt.Sprintf("h%d", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(`INSERT INTO search_fts(rowid,doc_id,kind,title,meta,body) VALUES(?,?,?,?,?,?)`,
			i, docID, searchKindEntry, "", "", searchIndexText(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertAligned := func(stage string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts f JOIN search_docs d ON d.id = f.rowid`).Scan(&n); err != nil {
			t.Fatalf("%s join: %v", stage, err)
		}
		if n != want {
			t.Fatalf("%s aligned rows = %d, want %d", stage, n, want)
		}
		var orphans int
		if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts f LEFT JOIN search_docs d ON d.id = f.rowid WHERE d.id IS NULL`).Scan(&orphans); err != nil {
			t.Fatalf("%s orphan query: %v", stage, err)
		}
		if orphans != 0 {
			t.Fatalf("%s has %d misaligned FTS rows", stage, orphans)
		}
	}
	assertAligned("after migration", 3)

	var ids []int64
	rows, err := db.Query(`SELECT id FROM search_docs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 3 || ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("migrated ids = %v, want [1 2 3]", ids)
	}

	if _, err := db.Exec(`VACUUM`); err != nil {
		t.Fatal(err)
	}
	assertAligned("after vacuum", 3)

	if err := upsertSearchDoc(db, searchDoc{
		DocID: "entry:extra", Kind: searchKindEntry, Body: "extraneedle", Hash: "hx",
	}); err != nil {
		t.Fatal(err)
	}
	var extra int64
	if err := db.QueryRow(`SELECT id FROM search_docs WHERE doc_id='entry:extra'`).Scan(&extra); err != nil {
		t.Fatal(err)
	}
	if extra <= 3 {
		t.Fatalf("new doc id = %d, want > 3", extra)
	}
	assertAligned("after insert", 4)
	var hits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'extraneedle'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("new doc searchable = %d err=%v", hits, err)
	}
}

// P1-3: files attached to an entry that has not been flushed yet are searchable.
func TestSearchUnflushedFileImmediatelySearchable(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "attachment ready", At: time.Now(),
		Files: []string{"~/tmp/unflushed-fq42.log"},
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	// Deliberately no sp.flush().

	r := searchGET(t, call, "scope=file&q=unflushed-fq42")
	if r.Total != 1 || len(r.Results) != 1 || r.Results[0].ID != "~/tmp/unflushed-fq42.log" {
		t.Fatalf("unflushed file search = %+v", r)
	}
}

// P1-3: a failed hash load must leave searchHashesInit false so the next search
// retries instead of treating every document as already indexed.
func TestSearchHashCacheInitOnlyAfterSuccessfulLoad(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
		Text: "hashinit token", At: time.Now(),
	})
	sp.changedLocked()
	sp.mu.Unlock()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	sp.syncPendingSearchDocs()

	sp.mu.Lock()
	init := sp.searchHashesInit
	sp.mu.Unlock()
	if init {
		t.Fatalf("searchHashesInit must stay false after a failed hash load")
	}
}

// P1-4: pinning, clapping and backfill all preserve/refresh the +0.35 pin boost.
func TestPinClapAndBackfillPreserveBoost(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "pinneedle neutral note", At: time.Now(),
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	boostOf := func(id string) float64 {
		t.Helper()
		var boost float64
		if err := db.QueryRow(`SELECT boost FROM search_docs WHERE doc_id=?`, "entry:"+id).Scan(&boost); err != nil {
			t.Fatalf("boost %s: %v", id, err)
		}
		return boost
	}

	if err := sp.Pin(e.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := boostOf(e.ID); got < 0.35 {
		t.Fatalf("pinned boost = %.2f, want >= 0.35", got)
	}

	if _, _, err := sp.ClapEntry(e.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	if got := boostOf(e.ID); got < 0.40 {
		t.Fatalf("clap after pin boost = %.2f, want pin+clap >= 0.40", got)
	}

	if err := sp.Pin(e.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := boostOf(e.ID); got >= 0.35 {
		t.Fatalf("unpinned boost = %.2f, want the pin boost gone", got)
	}
}

func TestBackfillPreservesPinnedBoost(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	at := time.Now().Add(-48 * time.Hour)
	if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
		"e700", 700, at.Unix(), mainThread,
		fmt.Sprintf(`{"id":"e700","role":"calico","thread":"chat:main","text":"backfillpin token","at":%q}`, at.Format(time.RFC3339))); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.st.Pinned = append(sp.st.Pinned, "e700")
	sp.mu.Unlock()

	sp.startSearchBackfill()
	sp.waitForSearchBackfill()

	var boost float64
	if err := db.QueryRow(`SELECT boost FROM search_docs WHERE doc_id='entry:e700'`).Scan(&boost); err != nil {
		t.Fatal(err)
	}
	if boost < 0.35 {
		t.Fatalf("backfilled pinned boost = %.2f, want >= 0.35", boost)
	}
}

// P1-5: separator-only words must not produce empty FTS groups, and the
// fallback tiers quote every token.
func TestSearchTokenizerSeparatorAndFallbackTiers(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"/", "-", "--", "://"} {
		if got := latinParts(word); len(got) != 0 {
			t.Fatalf("latinParts(%q) = %v, want empty", word, got)
		}
		if m, _ := buildFTSQuery(word); m != "" {
			t.Fatalf("buildFTSQuery(%q) = %q, want empty", word, m)
		}
	}
	if m, _ := buildFTSQuery("alpha / beta"); m != `"alpha" "beta"` {
		t.Fatalf("separator word not skipped: %q", m)
	}
	if idx := searchIndexText("a / b"); strings.Contains(" "+idx+" ", " / ") {
		t.Fatalf("separator indexed as a token: %q", idx)
	}

	_, groups := buildFTSQuery("示例文本")
	tiers := ftsFallbackQueries(groups)
	if len(tiers) != 2 {
		t.Fatalf("fallback tiers = %d, want 2", len(tiers))
	}
	if tiers[0].loose || !strings.Contains(tiers[0].query, `"示例" AND "例文" AND "文本"`) {
		t.Fatalf("AND tier = %+v", tiers[0])
	}
	if !tiers[1].loose || !strings.Contains(tiers[1].query, `"示例" OR "例文" OR "文本"`) {
		t.Fatalf("OR tier = %+v", tiers[1])
	}
	if _, g := buildFTSQuery("alpha beta"); len(ftsFallbackQueries(g)) != 0 {
		t.Fatalf("latin-only query should not need a fallback")
	}
}

// P1-5: the chat AND-bigram tier recalls documents that contain every bigram
// but not the adjacency the strict phrase requires.
func TestSearchChatBigramAndTier(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	e := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "示例 与 例文 与 文本 的散落记录", At: time.Now(),
	}
	sp.st.Entries = append(sp.st.Entries, e)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	r := searchGET(t, call, "q="+url.QueryEscape("示例文本"))
	if r.Total != 1 || r.Results[0].ID != e.ID {
		t.Fatalf("AND bigram fallback = %+v", r)
	}
}

// P1-6: role=event timeline rows are never written to the index.
func TestSearchSkipsEventRoleEntries(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	sp.mu.Lock()
	event := &Entry{
		ID: sp.st.nextID("e"), Role: "event", Thread: mainThread,
		Text: "eventneedle timeline chatter", At: time.Now(),
	}
	user := &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
		Text: "userneedle human question", At: time.Now(),
	}
	sp.st.Entries = append(sp.st.Entries, event, user)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id=?`, "entry:"+event.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("event entry was indexed")
	}
	if r := searchGET(t, call, "scope=all&q=eventneedle"); r.Total != 0 {
		t.Fatalf("event text searchable: %+v", r)
	}
	if r := searchGET(t, call, "q=userneedle"); r.Total != 1 || r.Results[0].ID != user.ID {
		t.Fatalf("user entry search = %+v", r)
	}
}

func TestSearchFTSContentlessSchemaAndLegacyMigration(t *testing.T) {
	t.Parallel()

	// 1) Fresh DB creates contentless search_fts with no search_fts_content shadow table.
	freshPath := filepath.Join(t.TempDir(), "fresh.db")
	freshDB, err := openDB(freshPath)
	if err != nil {
		t.Fatal(err)
	}
	defer freshDB.Close()

	var createSQL string
	if err := freshDB.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='search_fts'`).Scan(&createSQL); err != nil {
		t.Fatal(err)
	}
	if !isContentlessSearchFTS(createSQL) {
		t.Fatalf("fresh search_fts schema not contentless: %s", createSQL)
	}
	var shadowCnt int
	if err := freshDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='search_fts_content'`).Scan(&shadowCnt); err != nil {
		t.Fatal(err)
	}
	if shadowCnt != 0 {
		t.Fatalf("fresh DB must not create search_fts_content shadow table, got count=%d", shadowCnt)
	}

	// 2) Legacy DB with content-storing search_fts migrates smoothly on openDB.
	legacyPath := filepath.Join(t.TempDir(), "legacy_fts.db")
	raw, err := sql.Open("sqlite", "file:"+legacyPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE search_docs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			doc_id TEXT NOT NULL UNIQUE, kind TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '', body TEXT NOT NULL DEFAULT '',
			meta TEXT NOT NULL DEFAULT '', route_json TEXT NOT NULL DEFAULT '{}',
			ts INTEGER NOT NULL DEFAULT 0, boost REAL NOT NULL DEFAULT 0,
			hash TEXT NOT NULL DEFAULT '')`,
		`CREATE VIRTUAL TABLE search_fts USING fts5(
			doc_id UNINDEXED, kind UNINDEXED, title, meta, body,
			tokenize='unicode61 remove_diacritics 2')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='search_fts_content'`).Scan(&shadowCnt); err != nil || shadowCnt != 1 {
		t.Fatalf("legacy setup expected search_fts_content shadow table, count=%d err=%v", shadowCnt, err)
	}

	bigGoneBody := "goneheadtoken " + strings.Repeat("历史记录", 1100) + " gonetailtoken"
	bigLiveBody := "liveheadtoken " + strings.Repeat("进行中任务", 1100) + " livetailtoken"
	legacyDocs := []struct {
		id    int64
		docID string
		kind  string
		title string
		body  string
		route string
	}{
		{1, "entry:e1", searchKindEntry, "迁移标题", "示例迁移正文 migrateentrytoken", `{"scope":"chat","thread":"chat:main","role":"calico","n":1}`},
		{2, "worker:w-gone", searchKindWorker, "历史工人", bigGoneBody, `{"scope":"worker","worker":"w-gone","status":"gone","thread":"chat:main"}`},
		{3, "worker:w-live", searchKindWorker, "活跃工人", bigLiveBody, `{"scope":"worker","worker":"w-live","status":"working","thread":"chat:main"}`},
	}
	for _, d := range legacyDocs {
		if _, err := raw.Exec(`INSERT INTO search_docs(id,doc_id,kind,title,body,meta,route_json,ts,boost,hash) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			d.id, d.docID, d.kind, d.title, d.body, "", d.route, time.Now().UnixMilli(), 0.1, "legacyhash"); err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(`INSERT INTO search_fts(rowid,doc_id,kind,title,meta,body) VALUES(?,?,?,?,?,?)`,
			d.id, d.docID, d.kind, searchIndexText(d.title), "", searchIndexText(d.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='search_fts'`).Scan(&createSQL); err != nil {
		t.Fatal(err)
	}
	if !isContentlessSearchFTS(createSQL) {
		t.Fatalf("migrated search_fts schema not contentless: %s", createSQL)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='search_fts_content'`).Scan(&shadowCnt); err != nil {
		t.Fatal(err)
	}
	if shadowCnt != 0 {
		t.Fatalf("migrated DB must drop search_fts_content, got count=%d", shadowCnt)
	}
	if _, err := db.Exec(`INSERT INTO search_fts(search_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("contentless FTS integrity-check failed: %v", err)
	}

	// Verify existing docs remain searchable with rowid alignment, gone worker trimmed to <= 4 KB,
	// and live worker kept intact.
	var hits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'migrateentrytoken'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("migrated entry search = %d err=%v", hits, err)
	}
	cjkMatch, _ := buildFTSQuery("示例迁移")
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH ?`, cjkMatch).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("migrated CJK search (%q) = %d err=%v", cjkMatch, hits, err)
	}
	var goneStored, liveStored string
	if err := db.QueryRow(`SELECT body FROM search_docs WHERE doc_id='worker:w-gone'`).Scan(&goneStored); err != nil {
		t.Fatal(err)
	}
	if len(goneStored) > searchGoneWorkerMaxBodyBytes || !utf8.ValidString(goneStored) {
		t.Fatalf("migrated gone worker body len=%d validUTF8=%v, want <= %d valid UTF-8", len(goneStored), utf8.ValidString(goneStored), searchGoneWorkerMaxBodyBytes)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'goneheadtoken'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("gone worker head token = %d err=%v", hits, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'gonetailtoken'`).Scan(&hits); err != nil || hits != 0 {
		t.Fatalf("gone worker tail past 4KB must not be indexed, got %d err=%v", hits, err)
	}
	if err := db.QueryRow(`SELECT body FROM search_docs WHERE doc_id='worker:w-live'`).Scan(&liveStored); err != nil {
		t.Fatal(err)
	}
	if len(liveStored) != len(bigLiveBody) {
		t.Fatalf("live worker body was unexpectedly truncated: got %d want %d", len(liveStored), len(bigLiveBody))
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'livetailtoken'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("live worker tail token = %d err=%v", hits, err)
	}

	// Verify update & delete work cleanly on contentless_delete=1 FTS5.
	if err := upsertSearchDoc(db, searchDoc{
		DocID: "entry:e1", Kind: searchKindEntry, Title: "更新标题", Body: "replacedtoken only", Hash: "h2",
	}); err != nil {
		t.Fatalf("upsert on contentless FTS: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'migrateentrytoken'`).Scan(&hits); err != nil || hits != 0 {
		t.Fatalf("old token survived update: hits=%d err=%v", hits, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'replacedtoken'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("new token missing after update: hits=%d err=%v", hits, err)
	}
	if err := deleteSearchDoc(db, "entry:e1"); err != nil {
		t.Fatalf("delete on contentless FTS: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'replacedtoken'`).Scan(&hits); err != nil || hits != 0 {
		t.Fatalf("deleted doc token survived delete: hits=%d err=%v", hits, err)
	}
}

func TestSearchFTSGoneWorkerBodyTruncatedTo4KB(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	now := time.Now()
	gone := &Worker{
		Name:       "w-gone-big",
		Label:      "历史归档任务",
		Kind:       "claude",
		Status:     "gone",
		Ended:      true,
		Task:       "goneprefix99 " + strings.Repeat("历史详情段落", 900),
		LastReport: "gonereporttail99 " + strings.Repeat("z", 4096),
		CreatedAt:  now.Add(-48 * time.Hour),
		ReportAt:   now.Add(-47 * time.Hour),
		Thread:     mainThread,
	}
	active := &Worker{
		Name:       "w-active-big",
		Label:      "运行中任务",
		Kind:       "claude",
		Status:     "working",
		Task:       "activeprefix99 " + strings.Repeat("运行详情", 900),
		LastReport: "activereporttail99",
		CreatedAt:  now.Add(-time.Hour),
		ReportAt:   now,
		Thread:     mainThread,
	}
	sp.mu.Lock()
	sp.st.Workers[gone.Name] = gone
	sp.st.Workers[active.Name] = active
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	var goneBody, activeBody string
	if err := db.QueryRow(`SELECT body FROM search_docs WHERE doc_id='worker:w-gone-big'`).Scan(&goneBody); err != nil {
		t.Fatal(err)
	}
	if len(goneBody) > searchGoneWorkerMaxBodyBytes || !utf8.ValidString(goneBody) {
		t.Fatalf("gone worker stored body len=%d validUTF8=%v, want <= %d", len(goneBody), utf8.ValidString(goneBody), searchGoneWorkerMaxBodyBytes)
	}
	if err := db.QueryRow(`SELECT body FROM search_docs WHERE doc_id='worker:w-active-big'`).Scan(&activeBody); err != nil {
		t.Fatal(err)
	}
	if len(activeBody) <= searchGoneWorkerMaxBodyBytes {
		t.Fatalf("active worker body unexpectedly truncated to %d bytes", len(activeBody))
	}

	if r := searchGET(t, call, "scope=worker&q=goneprefix99"); r.Total != 1 || r.Results[0].ID != gone.Name {
		t.Fatalf("gone worker prefix search = %+v", r)
	}
	if r := searchGET(t, call, "scope=worker&q=gonereporttail99"); r.Total != 0 {
		t.Fatalf("gone worker tail past 4KB must not be indexed: %+v", r)
	}
	if r := searchGET(t, call, "scope=worker&q=activereporttail99"); r.Total != 1 || r.Results[0].ID != active.Name {
		t.Fatalf("active worker tail search = %+v", r)
	}
}

func TestAddTopicAggPreservesValidEntryOverWorkerSlug(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// Order 1: entry first, then newer worker on the same topic.
	aggs1 := map[string]*topicAgg{}
	addTopicAgg(aggs1, "风格迁移专题", base, mainThread, "e12")
	addTopicAgg(aggs1, "风格迁移专题", base.Add(5*time.Minute), mainThread, "audit2")
	a1 := aggs1[strings.ToLower("风格迁移专题")]
	if a1 == nil || a1.entry != "e12" || a1.ts != base.Add(5*time.Minute).UnixMilli() {
		t.Fatalf("entry-first agg = %+v, want entry=e12 and latest worker ts", a1)
	}

	// Order 2: newer worker first (as in prepareFlushDelta cache), then older entries.
	aggs2 := map[string]*topicAgg{}
	addTopicAgg(aggs2, "风格迁移专题", base.Add(10*time.Minute), mainThread, "audit2")
	addTopicAgg(aggs2, "风格迁移专题", base.Add(1*time.Minute), mainThread, "e8")
	addTopicAgg(aggs2, "风格迁移专题", base.Add(3*time.Minute), mainThread, "e12")
	a2 := aggs2[strings.ToLower("风格迁移专题")]
	if a2 == nil || a2.entry != "e12" || a2.ts != base.Add(10*time.Minute).UnixMilli() {
		t.Fatalf("worker-first agg = %+v, want entry=e12 and latest worker ts", a2)
	}

	// Worker-only topic with no entries still keeps the latest worker slug.
	aggs3 := map[string]*topicAgg{}
	addTopicAgg(aggs3, "WorkerOnly", base, mainThread, "w1")
	addTopicAgg(aggs3, "WorkerOnly", base.Add(2*time.Minute), mainThread, "w2")
	a3 := aggs3["workeronly"]
	if a3 == nil || a3.entry != "w2" {
		t.Fatalf("worker-only agg = %+v, want entry=w2", a3)
	}
}

func TestSearchFTSTopicColdRecallAndTopicViewIndex(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	now := time.Now().UTC()
	coldAt := now.Add(-72 * time.Hour)

	sp.mu.Lock()
	// Seed a cold Chinese topic and a cold mixed-case English topic far outside the 24h / 200-entry snapshot window.
	coldEntries := []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Topic: "风格迁移专题", Text: "先整理风格迁移的对比样本", At: coldAt},
		{ID: "e2", Role: "calico", Thread: mainThread, Topic: "风格迁移专题", Re: &Quote{Entry: "e1", Who: "You"}, Text: "已整理第一批风格迁移方案", At: coldAt.Add(time.Minute)},
		{ID: "e3", Role: "user", Thread: mainThread, Topic: "AlphaRollout", Text: "Start alpha rollout checklist", At: coldAt.Add(2 * time.Minute)},
		{ID: "e4", Role: "calico", Thread: mainThread, Topic: "AlphaRollout", Re: &Quote{Entry: "e3", Who: "You"}, Text: "Alpha rollout checklist ready", At: coldAt.Add(3 * time.Minute)},
	}
	// Worker created AFTER the cold topic's last entry must NOT clobber route.entry in scope=topic.
	sp.st.Workers["audit2"] = &Worker{
		Name:        "audit2",
		Label:       "风格迁移复核",
		Topic:       "风格迁移专题",
		OriginEntry: "e1",
		Thread:      mainThread,
		Status:      "done",
		Ended:       true,
		CreatedAt:   coldAt.Add(30 * time.Minute),
		EndedAt:     coldAt.Add(40 * time.Minute),
	}
	sp.st.Entries = append(sp.st.Entries, coldEntries...)
	// Push 220 recent untagged entries so e1..e4 fall completely outside superTopicsMinTail (200) and superTopicsWindow (24h).
	for i := 5; i <= 225; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "user",
			Thread: mainThread,
			Text:   fmt.Sprintf("recent noise message %d", i),
			At:     now.Add(-time.Duration(226-i) * time.Second),
		})
	}
	sp.st.Seq = 225
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Confirm the cold topic is genuinely absent from the default /api/super topics snapshot.
	snap := sp.s.superState(t.Context())
	for _, tp := range snap.Topics {
		if tp.Topic == "风格迁移专题" || tp.Topic == "AlphaRollout" {
			t.Fatalf("cold topic %q should be outside default snapshot window", tp.Topic)
		}
	}

	// 1. Recall cold Chinese topic via scope=topic and assert route.entry stays valid e2 (not worker slug "audit2").
	r := searchGET(t, call, "scope=topic&q="+url.QueryEscape("风格迁移"))
	var foundEntry string
	for i := range r.Results {
		var rt struct {
			Topic  string `json:"topic"`
			Entry  string `json:"entry"`
			Thread string `json:"thread"`
		}
		if json.Unmarshal(r.Results[i].Route, &rt) == nil && rt.Topic == "风格迁移专题" {
			foundEntry = rt.Entry
			break
		}
	}
	if foundEntry == "" {
		t.Fatalf("scope=topic missed cold Chinese topic: %+v", r.Results)
	}
	entryID := foundEntry
	if entryID != "e2" {
		t.Fatalf("cold topic route.entry = %q, want e2 (must not be overwritten by worker slug audit2)", entryID)
	}

	// 2. Hydrate full cold topic drawer via fast ?entry= path.
	recEntry := call("GET", "/api/super/topics/view?entry="+url.QueryEscape(entryID), nil)
	if recEntry.Code != 200 {
		t.Fatalf("GET /api/super/topics/view?entry=%s = %d: %s", entryID, recEntry.Code, recEntry.Body.String())
	}
	var viewByEntry struct {
		Topic   SuperTopicView `json:"topic"`
		Entries []*Entry       `json:"entries"`
	}
	if err := json.Unmarshal(recEntry.Body.Bytes(), &viewByEntry); err != nil {
		t.Fatal(err)
	}
	if viewByEntry.Topic.RootID != "e1" || len(viewByEntry.Entries) < 2 {
		t.Fatalf("topic view by entry = %+v (entries=%d), want root e1 and >=2 entries", viewByEntry.Topic, len(viewByEntry.Entries))
	}

	// 3. Hydrate cold topics via ?topic= (both exact-case fast index path and case-folded fallback).
	for _, qTopic := range []string{"风格迁移专题", "AlphaRollout", "alpharollout"} {
		recTopic := call("GET", "/api/super/topics/view?topic="+url.QueryEscape(qTopic), nil)
		if recTopic.Code != 200 {
			t.Fatalf("GET /api/super/topics/view?topic=%s = %d: %s", qTopic, recTopic.Code, recTopic.Body.String())
		}
		var out struct {
			Topic   SuperTopicView `json:"topic"`
			Entries []*Entry       `json:"entries"`
		}
		if err := json.Unmarshal(recTopic.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Entries) < 2 {
			t.Fatalf("topic view ?topic=%s returned %d entries, want >=2", qTopic, len(out.Entries))
		}
	}

	// 4. Verify the fast-path query plan uses entries_topic_at instead of full-table scan.
	planRows, err := db.Query(`EXPLAIN QUERY PLAN SELECT id FROM entries
		WHERE topic IS NOT NULL AND topic = ? AND thread IN ('', ?) AND json_valid(data)
		AND json_extract(data,'$.role') IN ('user','calico')
		ORDER BY at DESC, n DESC LIMIT 1`, "风格迁移专题", mainThread)
	if err != nil {
		t.Fatal(err)
	}
	defer planRows.Close()
	var plan strings.Builder
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "entries_topic_at") {
		t.Fatalf("fast-path superTopicView query plan did not use entries_topic_at:\n%s", plan.String())
	}
}

func TestSearchTopicExcludesEventsAndCleansLegacyPseudoTopics(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	base := time.Now().UTC().Add(-2 * time.Hour)

	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{
			ID:     "e1",
			Role:   "event",
			Thread: mainThread,
			Topic:  "event-only-pseudo",
			Ref:    "peer:pal-1:event-only-pseudo",
			Text:   "sent receipt only",
			At:     base,
		},
		{
			ID:     "e2",
			Role:   "user",
			Thread: mainThread,
			Topic:  "mixed-real-topic",
			Text:   "real user question",
			At:     base.Add(1 * time.Minute),
		},
		{
			ID:     "e3",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "mixed-real-topic",
			Text:   "real calico reply",
			At:     base.Add(2 * time.Minute),
		},
		{
			ID:     "e4",
			Role:   "event",
			Thread: mainThread,
			Topic:  "mixed-real-topic",
			Ref:    "peer:pal-1:mixed-real-topic",
			Text:   "newer system receipt",
			At:     base.Add(10 * time.Minute),
		},
	}
	sp.st.Threads = map[string]*Thread{
		"peer:pal-1:sync": {ID: "peer:pal-1:sync", Title: "Peer Sync Thread", LastAt: base},
	}
	docs := searchDocsForTopics(sp.st)
	sp.mu.Unlock()

	foundMixed := false
	for _, d := range docs {
		if d.DocID == "topic:event-only-pseudo" {
			t.Fatalf("searchDocsForTopics must exclude event-only pseudo-topic: %+v", d)
		}
		if d.DocID == "topic:mixed-real-topic" {
			foundMixed = true
			var route struct {
				Entry string `json:"entry"`
			}
			if err := json.Unmarshal([]byte(d.RouteJSON), &route); err != nil {
				t.Fatalf("decode route_json: %v", err)
			}
			if route.Entry != "e3" {
				t.Fatalf("mixed topic route entry = %q, want e3 (not newer event e4)", route.Entry)
			}
		}
	}
	if !foundMixed {
		t.Fatalf("expected mixed-real-topic in searchDocsForTopics")
	}

	// Simulate an upgraded legacy DB: mark previous v2 complete, clear v3 marker,
	// and seed a stale event-only pseudo-topic + a valid peer thread doc.
	sp.mu.Lock()
	sp.dirty = true
	sp.mu.Unlock()
	sp.flush()

	if err := indexSearchDocs(db, []searchDoc{
		(searchDoc{
			DocID:     "topic:event-only-pseudo",
			Kind:      searchKindTopic,
			Title:     "event-only-pseudo",
			Body:      "event-only-pseudo",
			RouteJSON: `{"scope":"topic","topic":"event-only-pseudo","entry":"e1","thread":"chat:main"}`,
			TS:        base.UnixMilli(),
			Boost:     0.08,
		}).withHash(),
		searchDocForThread(&Thread{ID: "peer:pal-1:sync", Title: "Peer Sync Thread"}),
	}); err != nil {
		t.Fatalf("seed legacy search docs: %v", err)
	}
	_, _ = db.Exec(`DELETE FROM kv WHERE k=?`, searchBackfillMarker)
	_, _ = db.Exec(`INSERT INTO kv(k,v) VALUES('search_index_v2','done') ON CONFLICT(k) DO UPDATE SET v=excluded.v`)

	sp.runSearchBackfill()

	var marker string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker); err != nil || marker != "done" {
		t.Fatalf("expected %s=done after backfill, got %q err=%v", searchBackfillMarker, marker, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='topic:event-only-pseudo'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy event-only pseudo-topic should be deleted, count=%d err=%v", count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='topic:thread:peer:pal-1:sync'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("peer thread topic doc must be preserved, count=%d err=%v", count, err)
	}

	var mixedRoute string
	if err := db.QueryRow(`SELECT route_json FROM search_docs WHERE doc_id='topic:mixed-real-topic'`).Scan(&mixedRoute); err != nil {
		t.Fatalf("query mixed topic route: %v", err)
	}
	var route struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal([]byte(mixedRoute), &route); err != nil {
		t.Fatalf("unmarshal mixedRoute: %v", err)
	}
	if route.Entry != "e3" {
		t.Fatalf("backfilled mixed topic route entry = %q, want e3", route.Entry)
	}

	// Opening the mixed topic via the route entry succeeds directly with HTTP 200 (no 404).
	rec := call("GET", "/api/super/topics/view?entry="+url.QueryEscape(route.Entry), nil)
	if rec.Code != 200 {
		t.Fatalf("open topic via route entry %s = %d, want 200: %s", route.Entry, rec.Code, rec.Body.String())
	}
}

func TestSearchV2ToV3UpgradeFastPathSkipsFullRewriteAndPrunesEventTopics(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 24, 10, 0, 0, 123000000, time.UTC)

	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{
			ID:     "e1",
			Role:   "user",
			Thread: mainThread,
			Topic:  "UnchangedReal",
			Text:   "stable topic message",
			Files:  []string{"/tmp/v2-spec.pdf"},
			At:     base,
		},
		{
			ID:     "e2",
			Role:   "event",
			Thread: mainThread,
			Topic:  "LegacyEventOnly",
			Ref:    "peer:pal-1:legacy",
			Text:   "legacy event receipt",
			At:     base.Add(time.Minute),
		},
		{
			ID:     "e3",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "MixedSameTS",
			Text:   "real calico answer",
			At:     base.Add(2 * time.Minute),
		},
		{
			ID:     "e4",
			Role:   "event",
			Thread: mainThread,
			Topic:  "MixedSameTS",
			Ref:    "peer:pal-1:mixed",
			Text:   "same-millisecond event receipt",
			At:     base.Add(2 * time.Minute),
		},
	}
	sp.st.Workers = map[string]*Worker{
		"w-fast": {
			Name:      "w-fast",
			Thread:    mainThread,
			Topic:     "WorkerFastTopic",
			Task:      "check fast upgrade",
			Status:    "done",
			CreatedAt: base.Add(3 * time.Minute),
		},
	}
	sp.st.Threads = map[string]*Thread{
		"peer:pal-1:sync": {ID: "peer:pal-1:sync", Title: "Peer Sync Thread", LastAt: base},
	}
	sp.dirty = true
	sp.mu.Unlock()
	sp.flush()

	// Insert a raw-SQL entry with topic IS NULL so entries_topic_null path is exercised too.
	nullEntry := Entry{
		ID:     "e5",
		Role:   "user",
		Thread: mainThread,
		Topic:  "NullColTopic",
		Text:   "raw sql entry without materialized topic column",
		At:     base.Add(4 * time.Minute),
	}
	rawNull, _ := json.Marshal(&nullEntry)
	if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
		nullEntry.ID, 5, nullEntry.At.Unix(), nullEntry.Thread, string(rawNull)); err != nil {
		t.Fatalf("insert null-topic entry: %v", err)
	}

	// Place an unindexed memory file on disk to prove v2->v3 skips syncMemorySearchDocs.
	notesDir := filepath.Join(sp.memDir(), "notes")
	if err := os.MkdirAll(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "skip-v3.md"), []byte("# Skip V3\n\nshould not be indexed by v2->v3 topic-only upgrade\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify query plans use entries_topic_at and entries_topic_null indexes.
	for _, tc := range []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "entries_topic_at",
			sql: `EXPLAIN QUERY PLAN SELECT id, topic, thread, at, COALESCE(json_extract(data,'$.at'),'')
				FROM entries INDEXED BY entries_topic_at
				WHERE topic IS NOT NULL AND topic > ''
				  AND thread IN ('', ?) AND json_valid(data)
				  AND COALESCE(json_extract(data,'$.thread'),'') IN ('', ?)
				  AND json_extract(data,'$.role') IN ('user','calico')`,
			want: "entries_topic_at",
		},
		{
			name: "entries_topic_null",
			sql: `EXPLAIN QUERY PLAN SELECT id, COALESCE(json_extract(data,'$.topic'),''), thread, at, COALESCE(json_extract(data,'$.at'),'')
				FROM entries INDEXED BY entries_topic_null
				WHERE topic IS NULL AND thread IN ('', ?) AND json_valid(data)
				  AND COALESCE(json_extract(data,'$.thread'),'') IN ('', ?)
				  AND COALESCE(json_extract(data,'$.topic'),'') != ''
				  AND json_extract(data,'$.role') IN ('user','calico')`,
			want: "entries_topic_null",
		},
	} {
		rows, err := db.Query(tc.sql, mainThread, mainThread)
		if err != nil {
			t.Fatalf("%s explain: %v", tc.name, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			plan.WriteString(detail)
			plan.WriteByte('\n')
		}
		rows.Close()
		if !strings.Contains(plan.String(), tc.want) {
			t.Fatalf("%s query plan missing %s:\n%s", tc.name, tc.want, plan.String())
		}
	}

	// Seed legacy v2 state:
	// - sentinel hashes on entry/file/worker/thread docs (would be overwritten by a full backfill)
	// - stale event-only pseudo-topic in both DB and in-memory flush cache
	// - same-TS corrupted route on topic:mixedsamets pointing to event e4 instead of calico e3
	if err := indexSearchDocs(db, []searchDoc{
		(searchDoc{
			DocID:     "topic:legacyeventonly",
			Kind:      searchKindTopic,
			Title:     "LegacyEventOnly",
			Body:      "LegacyEventOnly",
			RouteJSON: `{"entry":"e2","scope":"topic","thread":"chat:main","topic":"LegacyEventOnly"}`,
			TS:        base.Add(time.Minute).UnixMilli(),
			Boost:     0.08,
		}).withHash(),
		(searchDoc{
			DocID:     "topic:mixedsamets",
			Kind:      searchKindTopic,
			Title:     "MixedSameTS",
			Body:      "MixedSameTS",
			RouteJSON: `{"entry":"e4","scope":"topic","thread":"chat:main","topic":"MixedSameTS"}`,
			TS:        base.Add(2 * time.Minute).UnixMilli(),
			Boost:     0.08,
		}).withHash(),
	}); err != nil {
		t.Fatalf("seed legacy topic docs: %v", err)
	}
	sentinels := []string{"entry:e1", "file:/tmp/v2-spec.pdf", "worker:w-fast", "topic:thread:peer:pal-1:sync"}
	for _, id := range sentinels {
		res, err := db.Exec(`UPDATE search_docs SET hash='v2-sentinel' WHERE doc_id=?`, id)
		if err != nil {
			t.Fatalf("set sentinel on %s: %v", id, err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("expected existing doc %s before v2->v3 upgrade, rows=%d", id, n)
		}
	}

	sp.mu.Lock()
	if sp.saved == nil {
		sp.saved = newFlushCache()
	}
	sp.saved.ensureMaps()
	sp.saved.search["topic:legacyeventonly"] = "stale-cache-hash"
	sp.saved.topicAggs["legacyeventonly"] = topicAgg{label: "LegacyEventOnly", thread: mainThread, entry: "e2"}
	sp.mu.Unlock()

	// Audit every write to search_docs during v2->v3 upgrade.
	for _, stmt := range []string{
		`CREATE TABLE search_write_audit (op TEXT, doc_id TEXT)`,
		`CREATE TRIGGER audit_sd_ins AFTER INSERT ON search_docs BEGIN INSERT INTO search_write_audit VALUES('insert', NEW.doc_id); END`,
		`CREATE TRIGGER audit_sd_upd AFTER UPDATE ON search_docs BEGIN INSERT INTO search_write_audit VALUES('update', NEW.doc_id); END`,
		`CREATE TRIGGER audit_sd_del AFTER DELETE ON search_docs BEGIN INSERT INTO search_write_audit VALUES('delete', OLD.doc_id); END`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("setup audit %q: %v", stmt, err)
		}
	}

	_, _ = db.Exec(`DELETE FROM kv WHERE k=?`, searchBackfillMarker)
	_, _ = db.Exec(`INSERT INTO kv(k,v) VALUES(?, 'done') ON CONFLICT(k) DO UPDATE SET v=excluded.v`, searchBackfillPrevMarker)

	sp.runSearchBackfill()

	var marker string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker); err != nil || marker != "done" {
		t.Fatalf("expected %s=done, got %q err=%v", searchBackfillMarker, marker, err)
	}

	// Verify ZERO writes to entry/file/worker/thread/memory docs and unchanged topic:unchangedreal.
	arows, err := db.Query(`SELECT op, doc_id FROM search_write_audit`)
	if err != nil {
		t.Fatal(err)
	}
	defer arows.Close()
	for arows.Next() {
		var op, id string
		if err := arows.Scan(&op, &id); err != nil {
			t.Fatal(err)
		}
		if id == "topic:unchangedreal" {
			t.Fatalf("unchanged topic doc should not be rewritten during v2->v3 upgrade (op=%s)", op)
		}
		if !strings.HasPrefix(id, "topic:") || strings.HasPrefix(id, "topic:thread:") {
			t.Fatalf("v2->v3 topic-only upgrade must not rewrite non-topic doc %s (op=%s)", id, op)
		}
	}
	if err := arows.Err(); err != nil {
		t.Fatal(err)
	}

	for _, id := range sentinels {
		var h string
		if err := db.QueryRow(`SELECT hash FROM search_docs WHERE doc_id=?`, id).Scan(&h); err != nil || h != "v2-sentinel" {
			t.Fatalf("sentinel doc %s hash = %q err=%v, want v2-sentinel", id, h, err)
		}
	}

	var memCnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id LIKE 'memory:%skip-v3.md'`).Scan(&memCnt); err != nil || memCnt != 0 {
		t.Fatalf("v2->v3 fast path should skip syncMemorySearchDocs, got memCnt=%d err=%v", memCnt, err)
	}

	// Legacy event-only pseudo-topic deleted from DB and evicted from memory cache.
	var staleCnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='topic:legacyeventonly'`).Scan(&staleCnt); err != nil || staleCnt != 0 {
		t.Fatalf("topic:legacyeventonly should be deleted, count=%d err=%v", staleCnt, err)
	}
	sp.mu.Lock()
	_, stillCached := sp.saved.search["topic:legacyeventonly"]
	aggsCleared := sp.saved.topicAggs == nil
	sp.mu.Unlock()
	if stillCached {
		t.Fatal("stale topic:legacyeventonly was not evicted from sp.saved.search")
	}
	if !aggsCleared {
		t.Fatal("sp.saved.topicAggs should be reset to nil after pruning stale topic docs")
	}

	// Same-TS mixed topic route repaired to real calico entry e3, and null-col + worker topics preserved.
	var mixedEntry, nullEntryRoute, workerRoute string
	if err := db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:mixedsamets'`).Scan(&mixedEntry); err != nil || mixedEntry != "e3" {
		t.Fatalf("topic:mixedsamets route entry = %q err=%v, want e3", mixedEntry, err)
	}
	if err := db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:nullcoltopic'`).Scan(&nullEntryRoute); err != nil || nullEntryRoute != "e5" {
		t.Fatalf("topic:nullcoltopic route entry = %q err=%v, want e5", nullEntryRoute, err)
	}
	if err := db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:workerfasttopic'`).Scan(&workerRoute); err != nil || workerRoute != "w-fast" {
		t.Fatalf("topic:workerfasttopic route entry = %q err=%v, want w-fast", workerRoute, err)
	}
}

func TestSearchBackfillTopicDocsPreservesConcurrentInMemoryAndMediaTopics(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)

	// Flush baseline DB rows: one event-only stale topic, two empty-text attachment
	// messages (user + calico), and one main-thread worker topic.
	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{
			ID:     "e1",
			Role:   "event",
			Thread: mainThread,
			Topic:  "StaleEventOnly",
			Ref:    "peer:pal-1:stale",
			Text:   "stale event receipt",
			At:     base,
		},
		{
			ID:     "e2",
			Role:   "user",
			Thread: mainThread,
			Topic:  "ImageOnlyUser",
			Text:   "",
			Files:  []string{"/tmp/upload-photo.png"},
			At:     base.Add(time.Minute),
		},
		{
			ID:     "e3",
			Role:   "calico",
			Thread: mainThread,
			Topic:  "PdfOnlyCalico",
			Text:   "",
			Files:  []string{"/tmp/deliverable.pdf"},
			At:     base.Add(2 * time.Minute),
		},
	}
	sp.st.Workers = map[string]*Worker{
		"w-db": {
			Name:      "w-db",
			Thread:    mainThread,
			Topic:     "WorkerOnlyTopic",
			Task:      "background analysis",
			Status:    "working",
			CreatedAt: base.Add(3 * time.Minute),
		},
	}
	sp.dirty = true
	sp.mu.Unlock()
	sp.flush()

	// Seed legacy stale topic + an existing doc for a topic that will be newly pinned during backfill.
	if err := indexSearchDocs(db, []searchDoc{
		(searchDoc{
			DocID:     "topic:staleeventonly",
			Kind:      searchKindTopic,
			Title:     "StaleEventOnly",
			Body:      "StaleEventOnly",
			RouteJSON: `{"entry":"e1","scope":"topic","thread":"chat:main","topic":"StaleEventOnly"}`,
			TS:        base.UnixMilli(),
			Boost:     0.08,
		}).withHash(),
		(searchDoc{
			DocID:     "topic:freshpinnedtopic",
			Kind:      searchKindTopic,
			Title:     "FreshPinnedTopic",
			Body:      "FreshPinnedTopic",
			RouteJSON: `{"entry":"e77","scope":"topic","thread":"chat:main","topic":"FreshPinnedTopic"}`,
			TS:        base.UnixMilli(),
			Boost:     0.08,
		}).withHash(),
	}); err != nil {
		t.Fatal(err)
	}

	// Step 1: Collect DB-only topic aggs BEFORE new in-memory topics arrive (simulating backfill window).
	aggs, err := sp.collectTopicAggsFromDB()
	if err != nil {
		t.Fatalf("collectTopicAggsFromDB: %v", err)
	}

	// Step 2: Create unflushed in-memory entry, unflushed worker, and newly pinned topic
	// during the backfill window, and sync pending search docs without flushing to SQLite.
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:     "e99",
		Role:   "user",
		Thread: mainThread,
		Topic:  "UnflushedLiveTopic",
		Text:   "created during backfill window",
		At:     base.Add(10 * time.Minute),
	})
	sp.st.Workers["w-live"] = &Worker{
		Name:      "w-live",
		Thread:    mainThread,
		Topic:     "UnflushedWorkerTopic",
		Task:      "live worker topic",
		Status:    "working",
		CreatedAt: base.Add(11 * time.Minute),
	}
	sp.st.PinnedTopics = append(sp.st.PinnedTopics, "FreshPinnedTopic")
	sp.saved.ensureMaps()
	sp.saved.search["topic:staleeventonly"] = "stale-hash"
	sp.dirty = true
	sp.dirtyGen++
	sp.mu.Unlock()
	sp.syncPendingSearchDocs()

	// Step 3: Run backfillTopicDocs concurrently with live search syncs and flushes under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 4; i++ {
			if err := sp.backfillTopicDocs(aggs); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			sp.syncPendingSearchDocs()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 4; i++ {
			sp.mu.Lock()
			sp.dirty = true
			sp.dirtyGen++
			sp.mu.Unlock()
			_ = sp.flushErr()
		}
	}()
	wg.Wait()
	close(errCh)
	for berr := range errCh {
		t.Fatalf("concurrent backfillTopicDocs error: %v", berr)
	}

	// Verify stale event-only doc is removed, while unflushed/pinned/worker/media topics survive.
	var staleCnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='topic:staleeventonly'`).Scan(&staleCnt); err != nil || staleCnt != 0 {
		t.Fatalf("topic:staleeventonly should be deleted, count=%d err=%v", staleCnt, err)
	}
	sp.mu.Lock()
	_, cachedStale := sp.saved.search["topic:staleeventonly"]
	sp.mu.Unlock()
	if cachedStale {
		t.Fatal("stale topic:staleeventonly still present in sp.saved.search")
	}

	for id, wantEntry := range map[string]string{
		"topic:unflushedlivetopic":   "e99",
		"topic:unflushedworkertopic": "w-live",
		"topic:freshpinnedtopic":     "e77",
		"topic:workeronlytopic":      "w-db",
		"topic:imageonlyuser":        "e2",
		"topic:pdfonlycalico":        "e3",
	} {
		var gotEntry string
		if err := db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id=?`, id).Scan(&gotEntry); err != nil || gotEntry != wantEntry {
			t.Fatalf("%s route entry = %q err=%v, want %q", id, gotEntry, err, wantEntry)
		}
	}
}

func TestTopicIndexExcludesNonMainThreadEntriesAndWorkers(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{
			ID:     "e1",
			Role:   "user",
			Thread: "peer:pal-1:sync",
			Topic:  "PeerThreadOnly",
			Text:   "non-main user entry",
			At:     base.Add(5 * time.Minute),
		},
		{
			ID:     "e2",
			Role:   "calico",
			Thread: "chat:side",
			Topic:  "SideThreadOnly",
			Text:   "non-main calico entry",
			At:     base.Add(6 * time.Minute),
		},
		{
			ID:     "e3",
			Role:   "user",
			Thread: mainThread,
			Topic:  "SharedTopic",
			Text:   "main thread anchor message",
			At:     base.Add(time.Minute),
		},
		{
			ID:     "e4",
			Role:   "calico",
			Thread: "peer:pal-1:sync",
			Topic:  "SharedTopic",
			Text:   "newer non-main entry sharing topic name",
			At:     base.Add(20 * time.Minute),
		},
	}
	sp.st.Workers = map[string]*Worker{
		"w-side-only": {
			Name:      "w-side-only",
			Thread:    "chat:side",
			Topic:     "SideWorkerOnly",
			Task:      "side thread worker",
			Status:    "working",
			CreatedAt: base.Add(7 * time.Minute),
		},
		"w-side-shared": {
			Name:      "w-side-shared",
			Thread:    "chat:side",
			Topic:     "SharedTopic",
			Task:      "newer side worker sharing topic name",
			Status:    "working",
			CreatedAt: base.Add(30 * time.Minute),
		},
	}
	docs := searchDocsForTopics(sp.st)
	sp.dirty = true
	sp.mu.Unlock()

	if len(docs) != 1 || docs[0].DocID != "topic:sharedtopic" {
		t.Fatalf("searchDocsForTopics = %+v, want only topic:sharedtopic", docs)
	}
	if !strings.Contains(docs[0].RouteJSON, `"entry":"e3"`) {
		t.Fatalf("topic:sharedtopic route = %s, want entry e3", docs[0].RouteJSON)
	}

	// Verify syncPendingSearchDocs, flush, and flushCache.prune all enforce main-thread constraint.
	sp.syncPendingSearchDocs()
	sp.flush()

	assertTopicAbsent := func(stage string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			var cnt int
			if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id=?`, id).Scan(&cnt); err != nil || cnt != 0 {
				t.Fatalf("%s: %s must not exist in search_docs, count=%d err=%v", stage, id, cnt, err)
			}
		}
	}
	assertSharedRoutesMain := func(stage, docID, wantEntry string) {
		t.Helper()
		var gotEntry, gotThread string
		if err := db.QueryRow(`SELECT json_extract(route_json,'$.entry'), json_extract(route_json,'$.thread') FROM search_docs WHERE doc_id=?`, docID).Scan(&gotEntry, &gotThread); err != nil {
			t.Fatalf("%s: query %s: %v", stage, docID, err)
		}
		if gotEntry != wantEntry || !isTopicAggThread(gotThread) {
			t.Fatalf("%s: %s routed to entry=%q thread=%q, want entry=%q main thread", stage, docID, gotEntry, gotThread, wantEntry)
		}
	}

	assertTopicAbsent("after flush", "topic:peerthreadonly", "topic:sidethreadonly", "topic:sideworkeronly")
	assertSharedRoutesMain("after flush", "topic:sharedtopic", "e3")

	// Worker docs for non-main-thread workers remain searchable under scope=worker.
	var sideWorkerCnt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='worker:w-side-only'`).Scan(&sideWorkerCnt); err != nil || sideWorkerCnt != 1 {
		t.Fatalf("non-main worker doc should still exist in search_docs, count=%d err=%v", sideWorkerCnt, err)
	}

	// Exercise flushCache.prune: non-main topics must not be retained when pruning oversized search cache.
	sp.mu.Lock()
	sp.saved.ensureMaps()
	sp.saved.search["topic:peerthreadonly"] = "stale-peer"
	sp.saved.search["topic:sideworkeronly"] = "stale-worker"
	for i := 0; i < 600; i++ {
		sp.saved.search[fmt.Sprintf("entry:e_pad_%d", i)] = "pad"
	}
	sp.saved.prune(sp.st)
	_, keptPeer := sp.saved.search["topic:peerthreadonly"]
	_, keptSideW := sp.saved.search["topic:sideworkeronly"]
	_, keptShared := sp.saved.search["topic:sharedtopic"]
	sp.mu.Unlock()
	if keptPeer || keptSideW || !keptShared {
		t.Fatalf("flushCache.prune keptPeer=%v keptSideW=%v keptShared=%v, want false/false/true", keptPeer, keptSideW, keptShared)
	}

	// v2 -> v3 upgrade purges any legacy non-main topic docs and keeps main-thread shared topic intact.
	if err := indexSearchDocs(db, []searchDoc{
		(searchDoc{
			DocID:     "topic:peerthreadonly",
			Kind:      searchKindTopic,
			Title:     "PeerThreadOnly",
			Body:      "PeerThreadOnly",
			RouteJSON: `{"entry":"e1","scope":"topic","thread":"peer:pal-1:sync","topic":"PeerThreadOnly"}`,
			TS:        base.Add(5 * time.Minute).UnixMilli(),
			Boost:     0.08,
		}).withHash(),
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`DELETE FROM kv WHERE k=?`, searchBackfillMarker)
	_, _ = db.Exec(`INSERT INTO kv(k,v) VALUES(?, 'done') ON CONFLICT(k) DO UPDATE SET v=excluded.v`, searchBackfillPrevMarker)
	sp.runSearchBackfill()
	assertTopicAbsent("after v2->v3", "topic:peerthreadonly", "topic:sidethreadonly", "topic:sideworkeronly")
	assertSharedRoutesMain("after v2->v3", "topic:sharedtopic", "e3")

	// organizeTopics renaming a non-main-only topic must not create a 404 topic doc;
	// renaming SharedTopic must keep routing to main-thread e3 (HTTP 200 on topic view).
	if _, err := sp.organizeTopics(context.Background(), topicOrganizeRequest{From: "PeerThreadOnly", To: "PeerThreadRenamed"}); err != nil {
		t.Fatalf("organizeTopics non-main: %v", err)
	}
	assertTopicAbsent("after organize non-main", "topic:peerthreadonly", "topic:peerthreadrenamed")

	if _, err := sp.organizeTopics(context.Background(), topicOrganizeRequest{From: "SharedTopic", To: "SharedRenamed"}); err != nil {
		t.Fatalf("organizeTopics shared: %v", err)
	}
	assertTopicAbsent("after organize shared old", "topic:sharedtopic")
	assertSharedRoutesMain("after organize shared new", "topic:sharedrenamed", "e3")

	rec := call("GET", "/api/super/topics/view?entry=e3", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/topics/view?entry=e3 = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
