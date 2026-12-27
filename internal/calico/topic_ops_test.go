package calico

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func topicTestDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	var result T
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func topicTestExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func topicTestRow[T any](t *testing.T, db *sql.DB, query string, args ...any) T {
	t.Helper()
	var result T
	if err := db.QueryRow(query, args...).Scan(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestTopicOrganizeRenamesColdHistoryAndSearch(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)
	const from, to = "Archivepetal", "Archivegrove"
	cold := &Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: from, Text: "Original message", At: now.Add(-time.Hour)}
	sp.st.Entries = append(sp.st.Entries, cold, &Entry{ID: "e2", Role: "event", Thread: "chat:other", Topic: from, At: cold.At})
	for i := 3; i <= 602; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: fmt.Sprintf("e%d", i), Role: "event", Thread: mainThread, At: now})
	}
	warm := &Entry{ID: "e603", Role: "calico", Thread: mainThread, Topic: from, Text: "Review complete", At: now,
		Re: &Quote{Entry: cold.ID, Text: cold.Text}, Files: []string{"/tmp/example.txt"}}
	sp.st.Entries = append(sp.st.Entries, warm)
	sp.st.Seq = 604
	sp.st.Pinned = []string{cold.ID}
	sp.st.PinnedTopics = []string{"Planning", from, "Reference"}
	sp.st.Workers["review-worker"] = &Worker{Name: "review-worker", Thread: mainThread, Topic: from,
		OriginEntry: cold.ID, Task: "Review the draft", Status: "working", CreatedAt: cold.At}
	sp.st.Timers = []*Timer{{ID: "m604", Thread: mainThread, Topic: from, Spec: "in 1h", Text: "Review follow-up",
		Enabled: true, NextRun: now.Add(time.Hour)}}
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 600 || slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == cold.ID }) {
		t.Fatal("fixture must include entries outside the working set")
	}
	if pinned := sp.entryByIDCachedLocked(cold.ID); pinned == nil || pinned.Topic != from {
		t.Fatalf("cached cold entry: %+v", pinned)
	}
	// Preserve fields from newer or older clients on existing rows.
	topicTestExec(t, env.db, `UPDATE entries SET data=json_set(data,'$.legacy_field','preserve') WHERE id='e1'`)
	topicTestExec(t, env.db, `UPDATE workers SET data=json_set(data,'$.legacy_field','preserve') WHERE name='review-worker'`)
	topicTestExec(t, env.db, `UPDATE timers SET data=json_set(data,'$.legacy_field','preserve') WHERE id='m604'`)
	protected := []string{
		`SELECT json_array(at,thread,json_remove(data,'$.topic')) FROM entries WHERE id='e1'`,
		`SELECT json_array(created_at,origin_entry,json_remove(data,'$.topic')) FROM workers WHERE name='review-worker'`,
		`SELECT json_remove(data,'$.topic') FROM timers WHERE id='m604'`,
	}
	before := make([]string, len(protected))
	for i, q := range protected {
		before[i] = topicTestRow[string](t, env.db, q)
	}
	// A topic write must never enter the other history stores, including legacy tables.
	topicTestExec(t, env.db, "CREATE TABLE peer_messages(id TEXT PRIMARY KEY)")
	for _, table := range []string{"threads", "triggers", "feishu_origins", "approval_tokens", "peer_messages"} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			topicTestExec(t, env.db, fmt.Sprintf(`CREATE TRIGGER protect_%s_%s BEFORE %s ON %s
				BEGIN SELECT RAISE(ABORT, 'unexpected history write'); END`, table, op, op, table))
		}
	}
	listed := topicTestDecode[topicListResult](t, env.call(http.MethodGet, topicListPath, nil)).Topics
	if i := slices.IndexFunc(listed, func(row topicSummary) bool { return row.Topic == from }); i < 0 ||
		listed[i].Entries != 3 || listed[i].Workers != 1 || listed[i].Timers != 1 || !listed[i].Pinned {
		t.Fatalf("topic inventory: %+v", listed)
	}
	if err := sp.writeMessages(); err != nil {
		t.Fatal(err)
	}
	result := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: from, To: "  " + to + "  "}))
	if want := (topicOrganizeResult{From: from, To: to, Entries: 3, Workers: 1, Timers: 1, Pinned: true, RootID: cold.ID}); result != want {
		t.Fatalf("organization result = %+v, want %+v", result, want)
	}
	for i, q := range protected {
		if after := topicTestRow[string](t, env.db, q); after != before[i] {
			t.Fatalf("row outside topic changed: %s -> %s", before[i], after)
		}
	}
	for _, id := range []string{"e1", "e2", "e603"} {
		if row := loadEntryByID(env.db, id); row == nil || row.Topic != to {
			t.Fatalf("stored entry %s: %+v", id, row)
		}
	}
	if got := sp.entryByIDCachedLocked(cold.ID); got == nil || got.Topic != to {
		t.Fatalf("updated cold entry cache: %+v", got)
	}
	if sp.st.Entries[599].Topic != to || warm.Topic != from || sp.st.Workers["review-worker"].Topic != to || sp.st.Timers[0].Topic != to {
		t.Fatal("working set was not published atomically with copy-on-write entries")
	}
	if want := []string{"Planning", to, "Reference"}; !slices.Equal(sp.st.PinnedTopics, want) {
		t.Fatalf("pins = %q, want %q", sp.st.PinnedTopics, want)
	}
	if got := topicTestRow[string](t, env.db, `SELECT v FROM kv WHERE k='chat_revision'`); got != "1" {
		t.Fatalf("durable chat revision = %q", got)
	}
	if got := topicTestRow[int](t, env.db, `SELECT COUNT(*) FROM search_docs d JOIN search_fts f ON f.rowid=d.id
		WHERE search_fts MATCH ?`, strings.ToLower(to)); got != 4 {
		t.Fatalf("FTS matches at commit = %d, want 2 entries, a worker, and the topic", got)
	}
	if got := topicTestRow[int](t, env.db, `SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH ?`, strings.ToLower(from)); got != 0 {
		t.Fatalf("old topic still has %d FTS matches", got)
	}
	if got := topicTestRow[float64](t, env.db, `SELECT boost FROM search_docs WHERE doc_id='entry:e1'`); got != entryBoost(cold, map[string]bool{cold.ID: true}) {
		t.Fatalf("cold entry pin boost = %v", got)
	}
	search := topicTestDecode[SearchResult](t, env.call(http.MethodGet, "/api/super/search?q="+url.QueryEscape(to), nil))
	if !slices.ContainsFunc(search.Results, func(hit SearchHit) bool { return hit.ID == cold.ID && hit.Topic == to }) {
		t.Fatalf("search misses the reorganized cold entry: %+v", search)
	}
	body, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil || !strings.Contains(string(body), to) || strings.Contains(string(body), from) {
		t.Fatalf("messages.md = %q, err = %v", body, err)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil || reloaded.ChatRevision != 1 || reloaded.Timers[0].Topic != to || !slices.Equal(reloaded.PinnedTopics, sp.st.PinnedTopics) {
		t.Fatalf("reloaded state: %+v, err = %v", reloaded, err)
	}
}

func TestTopicOrganizeMergePinsAndSplitIDs(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC()
	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Topic: "Draft", Thread: mainThread, Text: "Selected", At: now},
		{ID: "e2", Role: "user", Topic: "Review", Thread: mainThread, Text: "Latest", At: now.Add(time.Minute)},
		{ID: "e3", Role: "user", Topic: "draft", Thread: mainThread, Text: "Separate spelling", At: now},
		{ID: "e4", Role: "user", Thread: mainThread, Text: "Uncategorized", At: now},
	}
	sp.st.PinnedTopics = []string{"Planning", "Draft", "Reference", "Review", "Backlog"}
	sp.st.Workers["review-worker"] = &Worker{Name: "review-worker", Topic: "Draft", CreatedAt: now}
	sp.st.Timers = []*Timer{{ID: "m5", Topic: "Draft", NextRun: now.Add(24 * time.Hour), Enabled: true}}
	sp.st.Seq = 5
	sp.markDirtyLocked()
	list := topicTestDecode[topicListResult](t, env.call(http.MethodGet, topicListPath+"?limit=1", nil)).Topics
	if len(list) != 1 || list[0].Topic != "Review" || list[0].LastAt == nil || !list[0].LastAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("latest topic = %+v", list)
	}
	all := topicTestDecode[topicListResult](t, env.call(http.MethodGet, topicListPath, nil)).Topics
	if !slices.ContainsFunc(all, func(row topicSummary) bool { return row.Topic == "" && row.Entries == 1 }) ||
		!slices.ContainsFunc(all, func(row topicSummary) bool { return row.Topic == "Backlog" && row.Pinned && row.LastAt == nil }) {
		t.Fatalf("uncategorized and pin-only rows missing: %+v", all)
	}
	merge := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "Draft", To: "Review"}))
	if merge.Entries != 1 || merge.Workers != 1 || merge.Timers != 1 || !merge.Pinned {
		t.Fatalf("merge result: %+v", merge)
	}
	if want := []string{"Planning", "Review", "Reference", "Backlog"}; !slices.Equal(sp.st.PinnedTopics, want) {
		t.Fatalf("merged pins = %q, want %q", sp.st.PinnedTopics, want)
	}
	if sp.st.Entries[2].Topic != "draft" || loadEntryByID(env.db, "e1").Topic != "Review" ||
		topicTestRow[string](t, env.db, `SELECT v FROM kv WHERE k='seq'`) != "5" {
		t.Fatal("exact source matching or unflushed row persistence failed")
	}
	// The remaining spelling keeps the original case-insensitive search document.
	if title := topicTestRow[string](t, env.db, `SELECT title FROM search_docs WHERE doc_id='topic:draft'`); title != "draft" {
		t.Fatalf("surviving topic document title = %q", title)
	}
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	sp.st.Entries = sp.st.Entries[1:] // Select a persisted entry with no live copy.
	split := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{To: "Followup", Entries: []string{"e1", "e1"}, Workers: []string{"review-worker"}, Timers: []string{"m5"}}))
	if split.Entries != 1 || split.Workers != 1 || split.Timers != 1 || split.Pinned {
		t.Fatalf("split result: %+v", split)
	}
	if loadEntryByID(env.db, "e1").Topic != "Followup" || loadEntryByID(env.db, "e2").Topic != "Review" ||
		sp.st.Workers["review-worker"].Topic != "Followup" || sp.st.Timers[0].Topic != "Followup" ||
		!slices.Contains(sp.st.PinnedTopics, "Review") || slices.Contains(sp.st.PinnedTopics, "Followup") {
		t.Fatal("split changed the wrong objects or pins")
	}
	if got := topicTestRow[string](t, env.db, `SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:review'`); got != "e2" {
		t.Fatalf("old topic route = %q, want surviving entry", got)
	}
}

func TestTopicOrganizePreviewValidationAndRollback(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC()
	sp.st.Entries = []*Entry{{ID: "e1", Role: "user", Topic: "Original", Thread: mainThread, Text: "Keep this message", At: now}}
	sp.st.Workers["worker-one"] = &Worker{Name: "worker-one", Topic: "Original", CreatedAt: now}
	sp.st.Timers = []*Timer{{ID: "m2", Topic: "Original", NextRun: now.Add(time.Hour)}}
	sp.st.PinnedTopics = []string{"Original"}
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if err := sp.writeMessages(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sp.memDir(), "messages.md")
	oldTime := now.Add(-time.Hour)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	fileBefore, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	before := topicTestRow[int](t, env.db, "SELECT total_changes()")
	gen := sp.sseGeneration()
	preview := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "Original", To: "Updated", DryRun: true}))
	if !preview.DryRun || preview.Entries != 1 || preview.Workers != 1 || preview.Timers != 1 || !preview.Pinned {
		t.Fatalf("preview = %+v", preview)
	}
	noOp := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "Original", To: "Original"}))
	if noOp.Entries+noOp.Workers+noOp.Timers != 0 || noOp.Pinned {
		t.Fatalf("same-name move = %+v", noOp)
	}
	for _, body := range []any{
		topicOrganizeRequest{From: "Original", To: "Updated", Entries: []string{"e1"}},
		topicOrganizeRequest{From: " ", To: "Updated", Workers: []string{"worker-one"}},
		topicOrganizeRequest{To: "Updated"},
		topicOrganizeRequest{From: "Original", To: " \n "},
		topicOrganizeRequest{From: "Original", To: "2026-12-07"},
		topicOrganizeRequest{From: "Original", To: strings.Repeat("x", topicInputMaxRunes+1)},
		topicOrganizeRequest{From: "Original", To: "task:reserved"},
		topicOrganizeRequest{To: "Updated", Timers: []string{"m2", " "}},
		`{"from":"Original","to":"Updated","dryrun":true}`,
		`{"from":"Original","to":"Updated"}{}`,
	} {
		if rec := env.call(http.MethodPost, topicOrganizePath, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid request %+v returned %d: %s", body, rec.Code, rec.Body)
		}
	}
	for _, dryRun := range []bool{true, false} {
		rec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{To: "Updated", DryRun: dryRun,
			Entries: []string{"e1", "e999"}, Workers: []string{"missing-worker"}, Timers: []string{"m999"}})
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "e999") ||
			!strings.Contains(rec.Body.String(), "missing-worker") || !strings.Contains(rec.Body.String(), "m999") {
			t.Fatalf("missing IDs: %d %s", rec.Code, rec.Body)
		}
	}
	if got := topicTestRow[int](t, env.db, "SELECT total_changes()"); got != before {
		t.Fatalf("preview or rejected requests wrote rows: %d -> %d", before, got)
	}
	fileAfter, err := os.Stat(path)
	if err != nil || !fileAfter.ModTime().Equal(fileBefore.ModTime()) {
		t.Fatal("preview or rejected requests rewrote messages.md")
	}

	topicTestExec(t, env.db, `CREATE TRIGGER reject_topic_doc BEFORE INSERT ON search_docs
		WHEN NEW.doc_id='topic:updated' BEGIN SELECT RAISE(ABORT, 'test failure'); END`)
	rec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{From: "Original", To: "Updated"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("forced index failure: %d %s", rec.Code, rec.Body)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []*State{sp.st, reloaded} {
		if state.Entries[0].Topic != "Original" || state.Workers["worker-one"].Topic != "Original" ||
			state.Timers[0].Topic != "Original" || !slices.Equal(state.PinnedTopics, []string{"Original"}) || state.ChatRevision != 0 {
			t.Fatal("failed transaction published partial changes")
		}
	}
	if sp.sseGeneration() != gen || sp.dirty ||
		topicTestRow[int](t, env.db, `SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'updated'`) != 0 ||
		topicTestRow[int](t, env.db, `SELECT COUNT(*) FROM search_fts WHERE search_fts MATCH 'original'`) != 3 {
		t.Fatal("preview or rollback affected broadcast, dirty state, or search index")
	}
}

func TestTopicOrganizeConcurrentFlushAndSearch(t *testing.T) {
	t.Parallel()
	_, sp := newSuperLockSplitTestEnv(t)
	sp.st.Entries = []*Entry{{ID: "e1", Role: "user", Thread: mainThread, Topic: "Beforestar", Text: "Example", At: time.Now()}}
	sp.markDirtyLocked()
	entered, release := make(chan struct{}), make(chan struct{})
	sp.flushSaveFn = func(db *sql.DB, st *State, timers []string, cache *flushCache) (map[string]string, error) {
		close(entered)
		<-release
		return saveStateCachedWithSearchDelta(db, st, timers, cache)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	flushed := make(chan error, 1)
	go func() { flushed <- sp.flushErr() }()
	<-entered
	finished := make(chan error, 1)
	scanned := make(chan struct{})
	writable := make(chan struct{})
	go func() {
		_, err := sp.organizeTopics(ctx, topicOrganizeRequest{From: "Beforestar", To: "Afterstar"})
		finished <- err
	}()
	go func() {
		defer close(scanned)
		sp.syncPendingSearchDocs()
	}()
	go func() {
		sp.mu.Lock()
		sp.mu.Unlock()
		close(writable)
	}()
	select {
	case <-writable:
	case <-ctx.Done():
		close(release)
		t.Fatal("a waiting writer held the live state lock")
	}
	close(release)
	for _, done := range []<-chan error{flushed, finished} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("writer deadlock")
		}
	}
	select {
	case <-scanned:
	case <-ctx.Done():
		t.Fatal("search deadlock")
	}
	if got := loadEntryByID(sp.db, "e1"); got == nil || got.Topic != "Afterstar" || sp.st.Entries[0].Topic != "Afterstar" {
		t.Fatalf("flush overwrote the new topic: %+v", got)
	}
	if got := sp.SearchScoped(mainThread, "Beforestar", 10, searchScopeAll, ""); got.Total != 0 {
		t.Fatalf("search replayed stale documents: %+v", got)
	}
}

func TestTopicOrganizeReplansColdBackbinding(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	cold := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "Cold entry", At: time.Now()}
	if err := upsertEntryData(env.db, cold); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := sp.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sp.searchSyncMu.Lock()
	unlockSearch := sync.OnceFunc(sp.searchSyncMu.Unlock)
	defer unlockSearch()
	started := sp.db.Stats().WaitCount
	type outcome struct {
		result topicOrganizeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := sp.organizeTopics(ctx, topicOrganizeRequest{From: "Beforestar", To: "Afterstar"})
		done <- outcome{result, err}
	}()
	for sp.db.Stats().WaitCount == started {
		select {
		case <-ctx.Done():
			t.Fatal("organizer did not start the history scan")
		case <-time.After(time.Millisecond):
		}
	}
	// Take the live lock while the scan is waiting for SQLite, then let the
	// scan finish. Search remains locked until after the concurrent bind.
	live := make(chan struct{})
	go func() {
		sp.mu.Lock()
		sp.mu.Unlock()
		close(live)
	}()
	select {
	case <-live:
	case <-ctx.Done():
		t.Fatal("history scan held the live state lock")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	// Queue behind the scan on the single connection. By the time binding
	// runs, the original plan has already read the old topic.
	if _, err := sp.db.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	bound := sp.bindEntryTopicLocked(cold.ID, "Beforestar")
	sp.mu.Unlock()
	if !bound {
		t.Fatal("cold entry was not bound")
	}
	unlockSearch()
	select {
	case got := <-done:
		if got.err != nil || got.result.Entries != 1 {
			t.Fatalf("organizer missed the concurrent cold bind: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("organizer did not finish")
	}
	if got := loadEntryByID(sp.db, cold.ID); got == nil || got.Topic != "Afterstar" {
		t.Fatalf("replanned entry = %+v", got)
	}
}

func TestTopicOrganizeSSEInvalidatesHistory(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	sp.st.Entries = []*Entry{{ID: "e1", Topic: "Original", Thread: mainThread, Role: "user", At: time.Now()}}
	sp.st.ChatRevision = 3
	sp.lastChatDelete = []string{"e2"}
	sp.lastChatDeleteUntil = time.Now().Add(time.Minute)
	server := httptest.NewServer(env.mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-tok")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scan := bufio.NewScanner(resp.Body)
	next := func(revision int) superView {
		t.Helper()
		for scan.Scan() {
			if data, ok := strings.CutPrefix(scan.Text(), "data: "); ok {
				var view superView
				if err := json.Unmarshal([]byte(data), &view); err != nil {
					t.Fatal(err)
				}
				if view.ChatRevision == revision {
					return view
				}
			}
		}
		t.Fatalf("no SSE snapshot with revision %d: %v", revision, scan.Err())
		return superView{}
	}
	if initial := next(3); len(initial.DeletedEntries) != 1 || initial.Entries[0].Topic != "Original" {
		t.Fatalf("initial snapshot = %+v", initial)
	}
	topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "Original", To: "Updated"}))
	if view := next(4); len(view.DeletedEntries) != 0 || len(view.Entries) != 1 || view.Entries[0].Topic != "Updated" {
		t.Fatalf("updated snapshot = %+v", view)
	}
}

func TestTopicCLI(t *testing.T) {
	env := newTopicPinTestEnv(t)
	env.sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Topic: "Old name", Thread: mainThread, At: time.Now()},
		{ID: "e2", Role: "user", Topic: "Old name", Thread: mainThread, At: time.Now()},
	}
	env.sp.st.Workers["worker-one"] = &Worker{Name: "worker-one", Topic: "Old name"}
	env.sp.st.Timers = []*Timer{{ID: "m3", Topic: "Old name"}}
	env.sp.st.Seq = 3
	server := httptest.NewServer(env.mux)
	defer server.Close()
	t.Setenv("CALICO_HOME", env.dir)
	for name, value := range map[string]string{"addr": server.URL, "token": "test-tok"} {
		if err := os.WriteFile(filepath.Join(env.dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	run := func(args ...string) error {
		t.Helper()
		out.Reset()
		errOut.Reset()
		return runTopicCLI(args, cliCall, &out, &errOut)
	}
	if err := run("ls", "--limit=1", "--json"); err != nil || !strings.Contains(out.String(), `"topic":"Old name"`) {
		t.Fatalf("topic ls: %q, err = %v", out.String(), err)
	}
	if err := run("mv", "Old name", "New name", "--dry-run"); err != nil || !strings.Contains(out.String(), "Would update 2 entries, 1 workers, 1 timers") || !strings.Contains(errOut.String(), "--force") {
		t.Fatalf("topic mv preview: out=%q errOut=%q err=%v", out.String(), errOut.String(), err)
	}
	if err := run("set", "New name", "--entry", "e1, e2", "--entry=e1", "--worker", "worker-one", "--timer=m3", "--json"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("topic set without --force must refuse overwriting existing topic: err=%v", err)
	}
	if err := run("set", "New name", "--entry", "e1, e2", "--entry=e1", "--worker", "worker-one", "--timer=m3", "--force", "--json"); err != nil {
		t.Fatal(err)
	}
	var result topicOrganizeResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Entries != 2 || result.Workers != 1 || result.Timers != 1 || result.To != "New name" {
		t.Fatalf("topic set: %q, err = %v", out.String(), err)
	}
	if err := run("set", "New name", "--entry", "e999"); err == nil || !strings.Contains(err.Error(), "e999") {
		t.Fatalf("missing ID: %v", err)
	}
	if err := run("mv", "New name", "--dry-rnu"); err == nil || !strings.Contains(err.Error(), "unexpected flag") {
		t.Fatalf("mistyped flag was accepted: %v", err)
	}
	if err := run("mv", "--", "New name", "-Literal name"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("topic mv without --force must refuse overwriting existing topic: err=%v", err)
	}
	if err := run("mv", "--force", "--", "New name", "-Literal name"); err != nil || !strings.Contains(out.String(), `"-Literal name"`) {
		t.Fatalf("literal topic name: %q, err = %v", out.String(), err)
	}
	if err := run("ls", "--limit=0"); err == nil {
		t.Fatal("invalid limit was accepted")
	}
	if err := run("update", "Release"); err == nil || !strings.Contains(err.Error(), "--summary") {
		t.Fatalf("topic update of nothing: %v", err)
	}
	if err := run("update", "Release", "--summary", "Two checks left"); err != nil || !strings.Contains(out.String(), "Two checks left") {
		t.Fatalf("topic update: %q, err = %v", out.String(), err)
	}
	if err := run("close", "Release", "--summary=Shipped"); err != nil || !strings.Contains(out.String(), "Closed topic") || env.sp.st.TopicMeta["release"].Summary != "Shipped" {
		t.Fatalf("topic close: %q, %+v, err = %v", out.String(), env.sp.st.TopicMeta, err)
	}
	if err := run("reopen", "Release", "--summary", "x"); err == nil {
		t.Fatal("reopen took a summary")
	}
	if err := run("update", "Release", "--summary", ""); err != nil || env.sp.st.TopicMeta["release"].Summary != "" {
		t.Fatalf("topic update to nothing: %+v, err = %v", env.sp.st.TopicMeta, err)
	}
}

func TestTopicOrganizeRejectMergeConflictAndColdHistory(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	// Put target topic "Release" into cold SQLite history outside the 600-entry window.
	coldTarget := &Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "Release", Text: "Old release notes", At: now.Add(-2 * time.Hour)}
	sp.st.Entries = append(sp.st.Entries, coldTarget)
	for i := 2; i <= 602; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: fmt.Sprintf("e%d", i), Role: "event", Thread: mainThread, At: now.Add(-time.Hour)})
	}
	srcEntry := &Entry{ID: "e603", Role: "user", Thread: mainThread, Topic: "Draft Notes", Text: "Current draft", At: now}
	sp.st.Entries = append(sp.st.Entries, srcEntry)
	sp.st.Seq = 605
	sp.st.PinnedTopics = []string{"Draft Notes"}
	sp.st.Workers["draft-agent"] = &Worker{Name: "draft-agent", Thread: mainThread, Topic: "Draft Notes", CreatedAt: now}
	sp.st.Workers["rel-agent"] = &Worker{Name: "rel-agent", Thread: mainThread, Topic: "Release", CreatedAt: now.Add(-2 * time.Hour)}
	sp.st.Timers = []*Timer{
		{ID: "m604", Thread: mainThread, Topic: "Draft Notes", Spec: "in 1h", NextRun: now.Add(time.Hour), Enabled: true},
		{ID: "m605", Thread: mainThread, Topic: "Release", Spec: "in 2h", NextRun: now.Add(2 * time.Hour), Enabled: true},
	}
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == coldTarget.ID }) {
		t.Fatal("target entry must be evicted to cold history")
	}

	// Case-insensitive match against cold history returns 409 Conflict with full preview counts.
	revBefore := sp.st.ChatRevision
	genBefore := sp.sseGeneration()
	rec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		From: "Draft Notes", To: "release", RejectMerge: true,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("cold merge conflict status = %d, body = %s", rec.Code, rec.Body)
	}
	var conflict struct {
		Error         string `json:"error"`
		Code          string `json:"code"`
		From          string `json:"from"`
		To            string `json:"to"`
		Entries       int    `json:"entries"`
		Workers       int    `json:"workers"`
		Timers        int    `json:"timers"`
		Pinned        bool   `json:"pinned"`
		DryRun        bool   `json:"dry_run"`
		MergeTarget   string `json:"merge_target"`
		TargetEntries int    `json:"target_entries"`
		TargetWorkers int    `json:"target_workers"`
		TargetTimers  int    `json:"target_timers"`
		RootID        string `json:"root_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.Code != "merge_conflict" || !conflict.DryRun || conflict.MergeTarget != "Release" ||
		conflict.Entries != 1 || conflict.Workers != 1 || conflict.Timers != 1 || !conflict.Pinned ||
		conflict.TargetEntries != 1 || conflict.TargetWorkers != 1 || conflict.TargetTimers != 1 ||
		conflict.RootID != coldTarget.ID {
		t.Fatalf("unexpected 409 conflict payload: %+v", conflict)
	}
	if sp.st.ChatRevision != revBefore || sp.sseGeneration() != genBefore || loadEntryByID(env.db, srcEntry.ID).Topic != "Draft Notes" {
		t.Fatal("409 merge conflict mutated state or broadcast SSE")
	}

	// Confirming merge without RejectMerge commits cleanly and returns earlier merged root_id.
	merged := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		From: "Draft Notes", To: "Release",
	}))
	if merged.Entries != 1 || merged.Workers != 1 || merged.Timers != 1 || !merged.Pinned ||
		merged.MergeTarget != "Release" || merged.TargetEntries != 1 || merged.RootID != coldTarget.ID {
		t.Fatalf("confirmed merge result = %+v", merged)
	}
	if loadEntryByID(env.db, srcEntry.ID).Topic != "Release" {
		t.Fatal("confirmed merge did not update source entry")
	}
}

func TestTopicOrganizeCaseOnlyRenameAndUnnamedModeB(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Topic: "api", Text: "API design", At: now},
		{ID: "e2", Role: "user", Thread: mainThread, Topic: "Draft", Text: "Upper", At: now.Add(time.Second)},
		{ID: "e3", Role: "user", Thread: mainThread, Topic: "draft", Text: "Lower", At: now.Add(2 * time.Second)},
		{ID: "e4", Role: "user", Thread: mainThread, Text: "Unnamed root", At: now.Add(3 * time.Second)},
		{ID: "e5", Role: "calico", Thread: mainThread, Text: "Unnamed reply", Re: &Quote{Entry: "e4"}, At: now.Add(4 * time.Second)},
	}
	sp.st.Workers["unnamed-agent"] = &Worker{Name: "unnamed-agent", Thread: mainThread, OriginEntry: "e4", CreatedAt: now.Add(3 * time.Second)}
	sp.st.PinnedTopics = []string{"api", "PinOnly"}
	sp.st.Seq = 5
	sp.markDirtyLocked()

	// Pure case-only rename ("api" -> "API") has no other target items, so RejectMerge succeeds.
	caseRes := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		From: "api", To: "API", RejectMerge: true,
	}))
	if caseRes.Entries != 1 || caseRes.MergeTarget != "" || caseRes.TargetEntries != 0 || caseRes.RootID != "e1" || !caseRes.Pinned {
		t.Fatalf("case-only rename = %+v", caseRes)
	}

	// Renaming "Draft" -> "draft" when a distinct "draft" entry already exists MUST trigger 409.
	dupRec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		From: "Draft", To: "draft", RejectMerge: true,
	})
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("distinct case-variant merge expected 409, got %d: %s", dupRec.Code, dupRec.Body)
	}

	// Mode B naming an unnamed thread against an existing topic triggers 409.
	modeBConflict := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		To: "API", Entries: []string{"e4", "e5"}, Workers: []string{"unnamed-agent"}, RejectMerge: true,
	})
	if modeBConflict.Code != http.StatusConflict {
		t.Fatalf("Mode B merge conflict expected 409, got %d: %s", modeBConflict.Code, modeBConflict.Body)
	}

	// Mode B naming an unnamed thread against a pin-only existing topic also triggers 409.
	pinConflict := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		To: "PinOnly", Entries: []string{"e4", "e5"}, RejectMerge: true,
	})
	if pinConflict.Code != http.StatusConflict {
		t.Fatalf("pin-only target conflict expected 409, got %d: %s", pinConflict.Code, pinConflict.Body)
	}

	// Mode B naming an unnamed thread to a fresh topic name commits cleanly with RejectMerge.
	named := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		To: "Build Logs", Entries: []string{"e4", "e5"}, Workers: []string{"unnamed-agent"}, RejectMerge: true,
	}))
	if named.Entries != 2 || named.Workers != 1 || named.MergeTarget != "" || named.RootID != "e4" {
		t.Fatalf("Mode B unnamed upgrade = %+v", named)
	}
	if loadEntryByID(env.db, "e4").Topic != "Build Logs" || loadEntryByID(env.db, "e5").Topic != "Build Logs" ||
		sp.st.Workers["unnamed-agent"].Topic != "Build Logs" {
		t.Fatal("Mode B unnamed upgrade did not persist topic on entries and worker")
	}
}

func TestTopicOrganizeThreadRootResolvesColdChainAndWorkersAtomically(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	// Unnamed chain spanning cold SQLite history (e1 root + e2 cold reply) and
	// live working set (e603 reply), plus an owned worker and untagged worker timer.
	coldRoot := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "Why did build fail?", At: now.Add(-2 * time.Hour)}
	coldReply := &Entry{ID: "e2", Role: "calico", Thread: mainThread, Text: "Dispatching agent", Re: &Quote{Entry: "e1"}, At: now.Add(-119 * time.Minute)}
	existingTarget := &Entry{ID: "e3", Role: "user", Thread: mainThread, Topic: "Release", Text: "Existing target", At: now.Add(-118 * time.Minute)}
	sp.st.Entries = append(sp.st.Entries, coldRoot, coldReply, existingTarget)
	for i := 4; i <= 602; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: fmt.Sprintf("e%d", i), Role: "event", Thread: mainThread, At: now.Add(-time.Hour)})
	}
	warmReply := &Entry{ID: "e603", Role: "user", Thread: mainThread, Text: "Any update?", Re: &Quote{Entry: "e2"}, At: now}
	sp.st.Entries = append(sp.st.Entries, warmReply)
	sp.st.Seq = 605
	sp.st.Workers["chain-agent"] = &Worker{Name: "chain-agent", Thread: mainThread, OriginEntry: "e1", CreatedAt: now.Add(-119 * time.Minute)}
	sp.st.Timers = []*Timer{
		{ID: "m604", Thread: mainThread, Target: "chain-agent", Spec: "in 1h", NextRun: now.Add(time.Hour), Enabled: true},
	}
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == coldRoot.ID || e.ID == coldReply.ID }) {
		t.Fatal("cold chain root/reply must be outside the live working set")
	}

	// Validation: invalid thread_root or mixed modes -> 400; missing entry -> 404.
	for _, bad := range []topicOrganizeRequest{
		{ThreadRoot: "not-an-entry", To: "Build"},
		{From: "Release", ThreadRoot: "e1", To: "Build"},
		{ThreadRoot: "e1", Entries: []string{"e1"}, To: "Build"},
	} {
		if rec := env.call(http.MethodPost, topicOrganizePath, bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid thread_root request %+v returned %d: %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{ThreadRoot: "e9999", To: "Build"}); rec.Code != http.StatusNotFound {
		t.Fatalf("missing thread_root returned %d: %s", rec.Code, rec.Body)
	}

	// RejectMerge against existing cold topic "Release" returns 409 with full chain counts (3 entries, 1 worker, 1 timer).
	conflictRec := env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		ThreadRoot: "e603", To: "release", RejectMerge: true,
	})
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("thread_root merge conflict status = %d, body = %s", conflictRec.Code, conflictRec.Body)
	}
	var conflict map[string]any
	if err := json.Unmarshal(conflictRec.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict["code"] != "merge_conflict" || conflict["merge_target"] != "Release" ||
		int(conflict["entries"].(float64)) != 3 || int(conflict["workers"].(float64)) != 1 || int(conflict["timers"].(float64)) != 1 ||
		int(conflict["target_entries"].(float64)) != 1 {
		t.Fatalf("unexpected thread_root 409 payload: %+v", conflict)
	}

	// Naming the unnamed chain via tail seed e603 atomically tags e1, e2 (cold), e603 (warm), chain-agent, and m604.
	named := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath, topicOrganizeRequest{
		ThreadRoot: "e603", To: "Build Triage", RejectMerge: true,
	}))
	if named.Entries != 3 || named.Workers != 1 || named.Timers != 1 || named.RootID != "e1" || named.MergeTarget != "" {
		t.Fatalf("thread_root organize result = %+v", named)
	}
	for _, id := range []string{"e1", "e2", "e603"} {
		if row := loadEntryByID(env.db, id); row == nil || row.Topic != "Build Triage" {
			t.Fatalf("entry %s topic not updated: %+v", id, row)
		}
	}
	if sp.st.Workers["chain-agent"].Topic != "Build Triage" || sp.st.Timers[0].Topic != "Build Triage" {
		t.Fatalf("worker/timer topic not updated: worker=%q timer=%q", sp.st.Workers["chain-agent"].Topic, sp.st.Timers[0].Topic)
	}
}
