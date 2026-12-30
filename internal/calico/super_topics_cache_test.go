package calico

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

// projectFixtureTopics captures the same inputs as the HTTP/SSE snapshot.
func projectFixtureTopics(sp *Super, now time.Time, pending []PendingItem, processing map[string]bool) []SuperTopicView {
	groups := sp.topicGroups(context.Background(), sp.st, sp.topicRevisionLocked(), indexHistory(sp.st, nil))
	topics, _ := projectTopics(groups, now, sp.st, pending, processing, topicFixtureActivity(sp.st.Workers), nil)
	return topics
}

func topicFixtureActivity(workers map[string]*Worker) map[string]string {
	activity := map[string]string{}
	for _, w := range workers {
		if w != nil && !w.Ended && !w.Stopped && !w.Hibernating {
			activity[w.Name] = w.Status
		}
	}
	return activity
}

func makeTopicsCacheFixture(baseNow time.Time) *Super {
	st := &State{
		Workers: map[string]*Worker{
			"wk-alpha": {
				Name:        "wk-alpha",
				Kind:        "codex",
				Thread:      mainThread,
				Status:      "working",
				Topic:       "Alpha Work",
				OriginEntry: "e1",
				CreatedAt:   baseNow.Add(-2 * time.Hour),
			},
			"wk-beta": {
				Name:        "wk-beta",
				Kind:        "claude",
				Thread:      mainThread,
				Status:      "done",
				Ended:       true,
				EndedAt:     baseNow.Add(-30 * time.Minute),
				Topic:       "Beta Work",
				OriginEntry: "e4",
				CreatedAt:   baseNow.Add(-90 * time.Minute),
			},
		},
		Dismissed: map[string]bool{},
		Threads:   map[string]*Thread{mainThread: {ID: mainThread}},
	}

	entries := []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Topic: "Alpha Work", Text: "Kick off alpha investigation", At: baseNow.Add(-3 * time.Hour)},
		{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Alpha Work", Text: "Dispatched wk-alpha to inspect logs", At: baseNow.Add(-175 * time.Minute), Re: &Quote{Entry: "e1", Who: "you", Text: "Kick off alpha investigation"}},
		{ID: "e3", Role: "calico", Thread: mainThread, Topic: "Alpha Work", Text: "Alpha checkpoint ready for review", At: baseNow.Add(-170 * time.Minute), Re: &Quote{Entry: "e2", Who: "Calico", Worker: "wk-alpha", Text: "Dispatched wk-alpha"}, Options: []string{"Ship", "Hold"}},
		{ID: "e4", Role: "user", Thread: mainThread, Topic: "Beta Work", Text: "Audit beta query plan", At: baseNow.Add(-100 * time.Minute)},
		{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Beta Work", Text: "Query plan audited by wk-beta", At: baseNow.Add(-95 * time.Minute), Re: &Quote{Entry: "e4", Who: "you", Text: "Audit beta query plan"}},
		{ID: "e6", Role: "calico", Thread: mainThread, Topic: "Beta Work", Text: "Beta summary posted", At: baseNow.Add(-90 * time.Minute), Re: &Quote{Entry: "e5", Who: "Calico", Text: "Query plan audited"}},
		{ID: "e7", Role: "user", Thread: mainThread, Text: "Untagged topic root", At: baseNow.Add(-80 * time.Minute)},
		{ID: "e8", Role: "calico", Thread: mainThread, Text: "Untagged reply one", At: baseNow.Add(-75 * time.Minute), Re: &Quote{Entry: "e7", Who: "you", Text: "Untagged topic root"}},
		{ID: "e9", Role: "calico", Thread: mainThread, Text: "Untagged reply two", At: baseNow.Add(-70 * time.Minute), Re: &Quote{Entry: "e8", Who: "Calico", Text: "Untagged reply one"}},
	}
	for i := 10; i <= 80; i++ {
		role := "user"
		if i%2 == 0 {
			role = "calico"
		}
		entries = append(entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   role,
			Thread: mainThread,
			Text:   fmt.Sprintf("Filler message #%d", i),
			At:     baseNow.Add(-time.Duration(81-i) * time.Minute),
		})
	}
	st.Entries = entries
	st.Seq = 80

	sp := &Super{
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: func() time.Time { return baseNow },
	}
	return sp
}

func TestSuperTopicsCacheHitAndInvalidation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	sp := makeTopicsCacheFixture(now)
	first := projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 1 || len(first) == 0 {
		t.Fatalf("first projection: builds=%d topics=%v", sp.topicsCache.builds, first)
	}

	// The graph survives time, pending, router, pin and cursor changes.
	sp.st.PinnedTopics = []string{"Alpha Work"}
	sp.st.LastReadEntryID = "e1"
	sp.st.Workers["wk-alpha"].Status = "blocked"
	next := projectFixtureTopics(sp, now.Add(time.Minute), []PendingItem{{ID: "e3", Kind: "opt"}}, map[string]bool{"e2": true})
	alpha := next[0]
	if sp.topicsCache.builds != 1 || alpha.RootID != "e1" || !alpha.Pinned || !alpha.Unread ||
		!alpha.Stuck || !alpha.RouterBusy || alpha.PendingKind != "opt" || len(alpha.EntryIDs) != 3 {
		t.Fatalf("live metadata should update on a cache hit: builds=%d alpha=%+v", sp.topicsCache.builds, alpha)
	}
	if reflect.DeepEqual(first, next) || first[0].Pinned || len(first[0].PendingIDs) != 0 {
		t.Fatal("previous projection changed after publishing a new one")
	}

	// Backbinding marks the working set dirty without changing chat_revision.
	if !sp.bindEntryTopicLocked("e7", "Gamma Backbound") {
		t.Fatal("backbind failed")
	}
	_ = projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 2 {
		t.Fatal("backbinding did not invalidate the graph")
	}
	// Organize and delete publish a new chat revision.
	sp.st.ChatRevision++
	sp.st.Entries[0].Topic = "Renamed"
	got := projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 3 || !slices.ContainsFunc(got, func(v SuperTopicView) bool { return v.Topic == "Renamed" }) {
		t.Fatalf("chat revision did not invalidate the graph: builds=%d", sp.topicsCache.builds)
	}
	sp.st.Entries = sp.st.Entries[1:]
	_ = projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 4 {
		t.Fatal("working set trim did not invalidate the graph")
	}
}

func TestSuperTopicsCache24hBoundaryAndEmptyCache(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	st := &State{
		Workers:   map[string]*Worker{},
		Dismissed: map[string]bool{},
		Threads:   map[string]*Thread{mainThread: {ID: mainThread}},
	}
	// Two 3-msg off-window topics placed BEFORE old200Floor (so inclusion depends
	// purely on the 24h recency window).
	entries := []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Topic: "Window Topic A", Text: "A1", At: t0.Add(-2 * time.Minute)},
		{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Window Topic A", Text: "A2", At: t0.Add(-1 * time.Minute), Re: &Quote{Entry: "e1", Who: "you", Text: "A1"}},
		{ID: "e3", Role: "calico", Thread: mainThread, Topic: "Window Topic A", Text: "A3", At: t0, Re: &Quote{Entry: "e2", Who: "Calico", Text: "A2"}},
		{ID: "e4", Role: "user", Thread: mainThread, Topic: "Window Topic B", Text: "B1", At: t0.Add(8 * time.Minute)},
		{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Window Topic B", Text: "B2", At: t0.Add(9 * time.Minute), Re: &Quote{Entry: "e4", Who: "you", Text: "B1"}},
		{ID: "e6", Role: "calico", Thread: mainThread, Topic: "Window Topic B", Text: "B3", At: t0.Add(10 * time.Minute), Re: &Quote{Entry: "e5", Who: "Calico", Text: "B2"}},
	}
	// Add 220 recent filler entries so e1..e6 sit strictly before old200Floor (len-200 = 26)
	// and before cutStart (len-60 = 166). All filler entries inside [old200Floor..cutStart) are
	// single user messages (filtered out by shape filter) so only A and B are candidates.
	for i := 7; i <= 226; i++ {
		entries = append(entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "user",
			Thread: mainThread,
			Text:   fmt.Sprintf("Solo filler %d", i),
			At:     t0.Add(20*time.Minute + time.Duration(i)*time.Second),
		})
	}
	st.Entries = entries
	sp := &Super{st: st, subs: map[chan struct{}]bool{}}

	topicNames := func(vs []SuperTopicView) []string {
		out := make([]string, 0, len(vs))
		for _, v := range vs {
			out = append(out, v.Topic)
		}
		return out
	}
	checkStep := func(label string, now time.Time, wantBuilds uint64, wantNames []string) {
		t.Helper()
		got := projectFixtureTopics(sp, now, nil, nil)
		if sp.topicsCache.builds != wantBuilds {
			t.Fatalf("%s: builds = %d, want %d", label, sp.topicsCache.builds, wantBuilds)
		}
		if !reflect.DeepEqual(topicNames(got), wantNames) {
			t.Fatalf("%s: topics = %v, want %v", label, topicNames(got), wantNames)
		}
	}

	// Both A (latest=t0) and B (latest=t0+10m) within 24h.
	checkStep("23h (cold)", t0.Add(23*time.Hour), 1, []string{"Window Topic B", "Window Topic A"})
	checkStep("23h59m59s (hit)", t0.Add(24*time.Hour-time.Second), 1, []string{"Window Topic B", "Window Topic A"})
	checkStep("exact 24h for A (hit)", t0.Add(24*time.Hour), 1, []string{"Window Topic B", "Window Topic A"})

	// 1ns past A's 24h cutoff -> immediate invalidation, A drops while B stays.
	checkStep("24h+1ns A expires (same graph)", t0.Add(24*time.Hour+time.Nanosecond), 1, []string{"Window Topic B"})
	checkStep("24h+5m (hit)", t0.Add(24*time.Hour+5*time.Minute), 1, []string{"Window Topic B"})
	checkStep("exact 24h for B (hit)", t0.Add(24*time.Hour+10*time.Minute), 1, []string{"Window Topic B"})

	// 1ns past B's 24h cutoff -> immediate invalidation, empty (nil) result cached.
	checkStep("24h+10m+1ns B expires (same graph)", t0.Add(24*time.Hour+10*time.Minute+time.Nanosecond), 1, []string{})
	if got := projectFixtureTopics(sp, t0.Add(25*time.Hour), nil, nil); got != nil || sp.topicsCache.builds != 1 {
		t.Fatalf("empty cache hit at 25h failed: got=%v builds=%d, want nil / 1", got, sp.topicsCache.builds)
	}

	// Clock rewind across B and then A boundaries -> immediate invalidation each time.
	checkStep("rewind to 24h+5m (same graph)", t0.Add(24*time.Hour+5*time.Minute), 1, []string{"Window Topic B"})
	checkStep("rewind to 23h (same graph)", t0.Add(23*time.Hour), 1, []string{"Window Topic B", "Window Topic A"})
}

func TestSuperStateWithLiveTopicsCacheDeterminismAndRaceFree(t *testing.T) {
	t.Parallel()
	baseNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	st, live := buildBenchState(baseNow, 260, 16, 40)

	srv := &Server{
		token:   "test-token",
		home:    t.TempDir(),
		dataDir: t.TempDir(),
	}
	sp := &Super{
		s:     srv,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: func() time.Time { return baseNow },
		routerRuntime: routerRuntime{
			routerMissedLoaded: true,
			routerUsage:        ctxUsage{Used: 32000, Window: 200000},
		},
		workerRuntime: workerRuntime{
			workerSeenLive: map[string]bool{},
		},
	}
	srv.sup = sp

	// 1) Snapshot matches uncached Topics & Pinned and stays strictly deterministic across 15 calls.
	first := srv.superStateWithLive(live)
	if len(first.Topics) == 0 || len(first.Pinned) == 0 {
		t.Fatalf("expected non-empty topics (%d) and pinned (%d)", len(first.Topics), len(first.Pinned))
	}
	if sp.topicsCache.builds != 1 {
		t.Fatalf("expected 1 topics build after first snapshot, got %d", sp.topicsCache.builds)
	}
	sp.mu.Lock()
	wantPinned := sp.pinnedLocked()
	sp.mu.Unlock()
	if !reflect.DeepEqual(first.Pinned, wantPinned) {
		t.Fatalf("pinnedWithIndexLocked mismatch vs pinnedLocked:\ngot:  %+v\nwant: %+v", first.Pinned, wantPinned)
	}

	wantJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		v := srv.superStateWithLive(live)
		if sp.topicsCache.builds != 1 {
			t.Fatalf("snapshot iteration %d rebuilt topics cache (builds=%d)", i, sp.topicsCache.builds)
		}
		gotJSON, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("superStateWithLive JSON non-deterministic on iteration %d", i)
		}
	}

	// 2) Concurrent -race stress: mutate entries/workers under sp.mu while readers call
	//    superStateWithLive + json.Marshal / writeJSONETag.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			sp.mu.Lock()
			if i%2 == 0 {
				cp := *sp.st.Entries[5]
				cp.Topic = fmt.Sprintf("Rotated Topic %d", i%5)
				sp.st.Entries[5] = &cp
			} else if w := sp.st.Workers["worker-01"]; w != nil {
				w.Ended = i%4 == 1
				w.Topic = fmt.Sprintf("Rotated Topic %d", i%3)
			}
			sp.changedLocked()
			sp.mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			v := srv.superStateWithLive(live)
			if _, err := json.Marshal(v); err != nil {
				t.Errorf("marshal superStateWithLive: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
			rec := httptest.NewRecorder()
			writeJSONETag(rec, req, srv.superStateWithLive(live))
			if rec.Code != http.StatusOK {
				t.Errorf("writeJSONETag status = %d", rec.Code)
			}
		}
	}()
	wg.Wait()
}

func TestSuperTopicViewReadsColdSQLiteHistory(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	now := time.Now()
	add := func(thread, role, text, topic, parent string) string {
		e := &Entry{ID: st.nextID("e"), Thread: thread, Role: role, Text: text, Topic: topic, At: now}
		if parent != "" {
			e.Re = &Quote{Entry: parent}
		}
		st.Entries = append(st.Entries, e)
		return e.ID
	}
	const title = "旧版 SQLite 话题"
	root := add("", "user", "历史起点", title, "")
	reply := add(mainThread, "calico", "历史回复", title, root)
	other := add("worker:private", "calico", "独立会话", title, "")
	for i := 0; i < 600; i++ {
		add(mainThread, "user", "后续对话", "", "")
	}
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == root || e.ID == reply }) {
		t.Fatal("history fixture must be outside the in-memory window")
	}
	for _, query := range []string{"entry=" + root, "entry=" + reply, "topic=" + url.QueryEscape(title)} {
		rec := env.call(http.MethodGet, "/api/super/topics/view?"+query, nil)
		var got struct {
			Topic   SuperTopicView `json:"topic"`
			Entries []*Entry       `json:"entries"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("read %s: status %d, body %s", query, rec.Code, rec.Body.String())
		}
		want := []string{root, reply}
		if got.Topic.RootID != root || got.Topic.LatestID != reply ||
			!slices.Equal(got.Topic.EntryIDs, want) || len(got.Entries) != 2 ||
			got.Entries[0].ID != root || got.Entries[1].ID != reply || got.Topic.ParentIDs[reply] != root {
			t.Fatalf("read %s: wrong conversation: %s", query, rec.Body.String())
		}
	}
	if rec := env.call(http.MethodGet, "/api/super/topics/view?entry="+other, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("entry outside main chat: status %d", rec.Code)
	}
}

func TestSuperTopicsInMemoryCrossWindowTopicAlignsRootIDWithTopicView(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	now := time.Now()
	add := func(role, text, topic, parent string, at time.Time) string {
		e := &Entry{ID: st.nextID("e"), Thread: mainThread, Role: role, Text: text, Topic: topic, At: at}
		if parent != "" {
			e.Re = &Quote{Entry: parent}
		}
		st.Entries = append(st.Entries, e)
		return e.ID
	}
	const title = "Cross Day Sync"
	histRoot := add("user", "Earlier kickoff", title, "", now.Add(-12*time.Hour))
	histReply := add("calico", "Earlier update", title, histRoot, now.Add(-11*time.Hour))
	for i := 0; i < 600; i++ {
		add("user", fmt.Sprintf("Filler message %d", i), "", "", now.Add(-10*time.Hour+time.Duration(i)*time.Second))
	}
	recentMsg := add("calico", "Latest follow-up in hot window", title, "", now.Add(-2*time.Minute))
	env.sp.dirty = true
	if err := env.sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == histRoot || e.ID == histReply }) {
		t.Fatal("historical root must be outside in-memory window")
	}
	if !slices.ContainsFunc(st.Entries, func(e *Entry) bool { return e.ID == recentMsg }) {
		t.Fatal("recent message must remain inside in-memory window")
	}

	supRec := env.call(http.MethodGet, "/api/super", nil)
	if supRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d body=%s", supRec.Code, supRec.Body.String())
	}
	var supSnap struct {
		Topics []SuperTopicView `json:"topics"`
	}
	if err := json.Unmarshal(supRec.Body.Bytes(), &supSnap); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	var supTopic *SuperTopicView
	for i := range supSnap.Topics {
		if supSnap.Topics[i].Topic == title {
			supTopic = &supSnap.Topics[i]
			break
		}
	}
	if supTopic == nil {
		t.Fatalf("expected %q in /api/super topics", title)
	}

	viewRec := env.call(http.MethodGet, "/api/super/topics/view?entry="+recentMsg, nil)
	if viewRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/topics/view status=%d body=%s", viewRec.Code, viewRec.Body.String())
	}
	var viewSnap struct {
		Topic SuperTopicView `json:"topic"`
	}
	if err := json.Unmarshal(viewRec.Body.Bytes(), &viewSnap); err != nil {
		t.Fatalf("decode /api/super/topics/view: %v", err)
	}
	if viewSnap.Topic.RootID != histRoot {
		t.Fatalf("topics/view root_id=%q, want historical root %q", viewSnap.Topic.RootID, histRoot)
	}
	if supTopic.RootID != viewSnap.Topic.RootID {
		t.Fatalf("/api/super root_id=%q diverged from /api/super/topics/view root_id=%q", supTopic.RootID, viewSnap.Topic.RootID)
	}
}

func TestSuperTopicTaskProgressFollowsExactWorkerAndFileEdits(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	now := time.Now()
	for _, pair := range []struct{ topic, worker string }{
		{"索引检查", "wk-index"},
		{"索引归档", "wk-index-archive"},
	} {
		id := st.nextID("e")
		st.Entries = append(st.Entries, &Entry{ID: id, Thread: mainThread, Role: "user", Text: "检查进展", Topic: pair.topic, At: now})
		st.Workers[pair.worker] = &Worker{Name: pair.worker, Topic: pair.topic, OriginEntry: id, CreatedAt: now}
	}
	dir := filepath.Join(env.sp.memDir(), "tasks")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	task := filepath.Join(dir, "index-task.md")
	writeTask := func(body string) {
		t.Helper()
		if err := os.WriteFile(task, []byte("# 维护记录\nWorker: wk-index-archive\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(done, total int) {
		t.Helper()
		rec := env.call(http.MethodGet, "/api/super", nil)
		var got superView
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("read snapshot: status %d, body %s", rec.Code, rec.Body.String())
		}
		if len(got.Topics) != 2 {
			t.Fatalf("expected two topic rows: %+v", got.Topics)
		}
		for _, row := range got.Topics {
			if row.Topic == "索引检查" {
				if row.Progress != nil {
					t.Fatalf("a similar worker name gained unrelated progress: %+v", row.Progress)
				}
				continue
			}
			if row.Topic != "索引归档" || row.Progress == nil ||
				row.Progress.TaskID != "index-task" || row.Progress.Done != done || row.Progress.Total != total {
				t.Fatalf("expected progress %d/%d in 索引归档: %+v", done, total, row)
			}
		}
	}
	writeTask("- [x] 完成准备\n- [ ] 验证结果\n")
	expect(1, 2)
	writeTask("- [x] 完成准备\n- [x] 验证结果\n- [ ] 记录结果\n")
	expect(2, 3)
}

func TestSuperTopicWorkerLinksTrimmingAndDrawerHydration(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	st := env.sp.st
	now := time.Now().UTC().Truncate(time.Second)

	// Seed 4 ended topics with 24 ended workers each + 1 active topic with 2 active + 18 ended workers.
	var endedRootID string
	for ti := 0; ti < 4; ti++ {
		tp := fmt.Sprintf("归档专题-%d", ti)
		root := &Entry{ID: st.nextID("e"), Thread: mainThread, Role: "user", Text: "启动专题 " + tp, Topic: tp, At: now.Add(-time.Duration(100+ti) * time.Minute)}
		st.Entries = append(st.Entries, root)
		if ti == 0 {
			endedRootID = root.ID
		}
		for wi := 0; wi < 24; wi++ {
			wName := fmt.Sprintf("wk-arch-%d-%02d", ti, wi)
			at := now.Add(-time.Duration(90-wi) * time.Minute)
			st.Workers[wName] = &Worker{
				Name:        wName,
				Label:       fmt.Sprintf("归档步骤 %02d", wi),
				Topic:       tp,
				OriginEntry: root.ID,
				Status:      workerStatusDone,
				Ended:       true,
				CreatedAt:   at.Add(-time.Minute),
			}
			st.Entries = append(st.Entries, &Entry{
				ID: st.nextID("e"), Thread: mainThread, Role: "calico",
				Text: fmt.Sprintf("已完成 %s", wName), Topic: tp, At: at,
				Re: &Quote{Entry: root.ID, Worker: wName},
			})
		}
	}

	activeTopic := "活跃专题"
	activeRoot := &Entry{ID: st.nextID("e"), Thread: mainThread, Role: "user", Text: "继续跟进", Topic: activeTopic, At: now.Add(-40 * time.Minute)}
	st.Entries = append(st.Entries, activeRoot)
	for wi := 0; wi < 18; wi++ {
		wName := fmt.Sprintf("wk-act-ended-%02d", wi)
		at := now.Add(-time.Duration(35-wi) * time.Minute)
		st.Workers[wName] = &Worker{
			Name: wName, Topic: activeTopic, OriginEntry: activeRoot.ID,
			Status: workerStatusDone, Ended: true, CreatedAt: at.Add(-time.Minute),
		}
		st.Entries = append(st.Entries, &Entry{
			ID: st.nextID("e"), Thread: mainThread, Role: "calico",
			Text: "记录 " + wName, Topic: activeTopic, At: at,
			Re: &Quote{Entry: activeRoot.ID, Worker: wName},
		})
	}
	for wi := 0; wi < 2; wi++ {
		wName := fmt.Sprintf("wk-act-live-%02d", wi)
		at := now.Add(-time.Duration(2-wi) * time.Minute)
		st.Workers[wName] = &Worker{
			Name: wName, Topic: activeTopic, OriginEntry: activeRoot.ID,
			Status: workerStatusWorking, Ended: false, CreatedAt: at.Add(-time.Minute),
		}
		st.Entries = append(st.Entries, &Entry{
			ID: st.nextID("e"), Thread: mainThread, Role: "calico",
			Text: "运行中 " + wName, Topic: activeTopic, At: at,
			Re: &Quote{Entry: activeRoot.ID, Worker: wName},
		})
	}

	// 1. /api/super trims historical ended worker_links to superTopicEndedWorkerLinksCap while keeping all active workers.
	rec := env.call(http.MethodGet, "/api/super", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d body=%s", rec.Code, rec.Body.String())
	}
	var snap superView
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	var gotEnded, gotActive *SuperTopicView
	for i := range snap.Topics {
		switch snap.Topics[i].Topic {
		case "归档专题-0":
			gotEnded = &snap.Topics[i]
		case activeTopic:
			gotActive = &snap.Topics[i]
		}
	}
	if gotEnded == nil || gotActive == nil {
		t.Fatalf("expected both ended and active topics in /api/super, got %d topics", len(snap.Topics))
	}
	if len(gotEnded.WorkerLinks) != superTopicEndedWorkerLinksCap || !gotEnded.WorkerLinksTrimmed {
		t.Fatalf("ended topic worker_links=%d trimmed=%v, want %d/true", len(gotEnded.WorkerLinks), gotEnded.WorkerLinksTrimmed, superTopicEndedWorkerLinksCap)
	}
	if _, ok := gotEnded.WorkerLinks["wk-arch-0-23"]; !ok {
		t.Fatalf("ended topic trimmed worker_links should keep most recent worker wk-arch-0-23, got %v", gotEnded.WorkerLinks)
	}
	if _, ok := gotEnded.WorkerLinks["wk-arch-0-00"]; ok {
		t.Fatalf("ended topic trimmed worker_links should drop oldest worker wk-arch-0-00")
	}
	if len(gotActive.WorkerLinks) != 2+superTopicEndedWorkerLinksCap || !gotActive.WorkerLinksTrimmed {
		t.Fatalf("active topic worker_links=%d trimmed=%v, want %d/true", len(gotActive.WorkerLinks), gotActive.WorkerLinksTrimmed, 2+superTopicEndedWorkerLinksCap)
	}
	for _, live := range []string{"wk-act-live-00", "wk-act-live-01"} {
		if _, ok := gotActive.WorkerLinks[live]; !ok {
			t.Fatalf("active topic must keep live worker %s in worker_links", live)
		}
	}

	// 2. /api/super/topics/view returns the COMPLETE untrimmed worker_links without cache corruption.
	viewRec := env.call(http.MethodGet, "/api/super/topics/view?entry="+endedRootID, nil)
	if viewRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/topics/view status=%d body=%s", viewRec.Code, viewRec.Body.String())
	}
	var detail struct {
		Topic   SuperTopicView `json:"topic"`
		Entries []*Entry       `json:"entries"`
	}
	if err := json.Unmarshal(viewRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode topics/view: %v", err)
	}
	if len(detail.Topic.WorkerLinks) != 24 || detail.Topic.WorkerLinksTrimmed {
		t.Fatalf("topics/view worker_links=%d trimmed=%v, want 24/false", len(detail.Topic.WorkerLinks), detail.Topic.WorkerLinksTrimmed)
	}
	if _, ok := detail.Topic.WorkerLinks["wk-arch-0-00"]; !ok {
		t.Fatalf("topics/view must preserve oldest worker wk-arch-0-00")
	}

	// 3. Quantify gzip reduction vs untrimmed snapshot.
	gzSize := func(b []byte) int {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(b)
		_ = zw.Close()
		return buf.Len()
	}
	trimmedGz := gzSize(rec.Body.Bytes())
	untrimmedSnap := snap
	untrimmedSnap.Topics = append([]SuperTopicView(nil), snap.Topics...)
	groups := env.sp.topicGroups(context.Background(), env.sp.st, env.sp.topicRevisionLocked(), indexHistory(env.sp.st, nil))
	byRoot := map[string]SuperTopicView{}
	for _, g := range groups {
		byRoot[g.RootID] = g
	}
	for i := range untrimmedSnap.Topics {
		if full, ok := byRoot[untrimmedSnap.Topics[i].RootID]; ok {
			untrimmedSnap.Topics[i].WorkerLinks = full.WorkerLinks
			untrimmedSnap.Topics[i].WorkerLinksTrimmed = false
		}
	}
	untrimmedBytes, _ := json.Marshal(untrimmedSnap)
	untrimmedGz := gzSize(untrimmedBytes)
	savedPct := float64(untrimmedGz-trimmedGz) * 100 / float64(untrimmedGz)
	t.Logf("/api/super worker_links trim: raw %d B -> %d B | gz %d B -> %d B (-%.1f%%)",
		len(untrimmedBytes), rec.Body.Len(), untrimmedGz, trimmedGz, savedPct)
	if trimmedGz >= untrimmedGz {
		t.Fatalf("expected trimmed /api/super gzip (%d B) < untrimmed (%d B)", trimmedGz, untrimmedGz)
	}
}

func BenchmarkSuperTopicsLocked(b *testing.B) {
	baseNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	_, sp, _ := newBenchSuperServer(b, baseNow, 420, 32, 120, false)
	ctx := context.Background()
	revision := sp.topicRevisionLocked()
	h := indexHistory(sp.st, nil)
	warm := sp.topicGroups(ctx, sp.st, revision, h)
	if len(warm) == 0 {
		b.Fatal("expected groups for benchmark fixture")
	}
	b.Run("CacheHit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = len(sp.topicGroups(ctx, sp.st, revision, h))
		}
	})
	b.Run("CacheMiss", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			revision.dirty++
			benchSinkInt = len(sp.topicGroups(ctx, sp.st, revision, h))
		}
	})
}

// TestTopicProjectionFixture is run as a child by browser VM tests. Keeping the
// fixture behind the public projection avoids a second grouping algorithm.
func TestTopicProjectionFixture(t *testing.T) {
	if os.Getenv("CALICO_TOPIC_FIXTURE") != "1" {
		t.Skip("fixture subprocess")
	}
	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 64*1024), 64*1024*1024)
	out := json.NewEncoder(os.Stdout)
	for input.Scan() {
		var f struct {
			Entries    []*Entry
			Workers    []*Worker
			Pending    *[]PendingItem
			Pins       []string
			Closed     map[string]string
			Timers     []WaitingTimerView
			Processing map[string]bool
			Read       string
			Floor      string
			Cursors    map[string]string
			Tasks      []notebookTask
			NowMillis  int64
		}
		if err := json.Unmarshal(input.Bytes(), &f); err != nil {
			t.Fatal(err)
		}
		now := time.UnixMilli(f.NowMillis)
		st := &State{Entries: f.Entries, Workers: map[string]*Worker{}, PinnedTopics: f.Pins, ClosedTopics: f.Closed, LastReadEntryID: f.Read, topicReads: topicReads{f.Floor, f.Cursors}}
		for _, w := range f.Workers {
			if w != nil {
				st.Workers[w.Name] = w
			}
		}
		for _, timer := range f.Timers {
			st.Timers = append(st.Timers, &Timer{Thread: mainThread, Enabled: true, Topic: timer.Topic, Spec: "in 1h", NextRun: timer.NextRun})
		}
		groups := buildTopicGroups(st.Entries, st.Workers)
		for i := range groups {
			if groups[i].Topic != "" {
				continue
			}
			// A few fixtures have browser-local synthetic labels. Grouping and
			// membership still come from Go.
			if groups[i].Title == "" {
				groups[i].Title = groups[i].RootID
			}
		}
		var pending []PendingItem
		if f.Pending == nil {
			pending, _ = pendingForThread(st, mainThread, now, pendingMaxAge, func(string) *Entry { return nil })
		} else {
			pending = *f.Pending
		}
		var refs []topicTaskRef
		for _, task := range f.Tasks {
			if task.AdHoc || task.Kind == "ad_hoc" {
				continue
			}
			ref := topicTaskRef{topic: normalizeTopicKey(task.Topic), title: normalizeTopicKey(task.Title),
				entries: []string{task.EntryID}, workers: []string{task.Worker},
				progress: topicProgress{TaskID: task.ID, Done: task.ProgressDone, Doing: task.ProgressInProgress, Total: task.ProgressTotal}}
			for _, worker := range task.Workers {
				ref.workers = append(ref.workers, worker.Name)
			}
			refs = append(refs, ref)
		}
		progress := (&Super{}).topicTaskProgress(t.Context(), refs, groups, indexHistory(st, nil))
		topics, threads := projectTopics(groups, now, st, pending, f.Processing, topicFixtureActivity(st.Workers), progress)
		if err := out.Encode(struct {
			Topics  []SuperTopicView `json:"topics"`
			Threads []SuperTopicView `json:"threads"`
			Pending []PendingItem    `json:"pending"`
		}{topics, threads, pending}); err != nil {
			t.Fatal(err)
		}
	}
	if err := input.Err(); err != nil {
		t.Fatal(err)
	}
}
