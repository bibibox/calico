package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClosedTopicsPersistenceAutoReviveAndSafety(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// Seed a topic with an open task file in memory/tasks/.
	sp.mu.Lock()
	e1 := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Topic: "Release Audit", Text: "Check release notes", At: now.Add(-2 * time.Hour)}
	e2 := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "Release Audit", Text: "Checklist looks good", Re: &Quote{Entry: e1.ID}, At: now.Add(-90 * time.Minute)}
	sp.st.Entries = append(sp.st.Entries, e1, e2)
	sp.st.Workers["wk-active"] = &Worker{
		Name: "wk-active", Thread: mainThread, Topic: "Release Audit",
		OriginEntry: e1.ID, Status: workerStatusWorking, CreatedAt: now.Add(-time.Hour),
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	taskDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(taskDir, "release-audit.md")
	taskBody := "# Release Audit\n- Topic: Release Audit\nWaiting on final sign-off.\n"
	if err := os.WriteFile(taskPath, []byte(taskBody), 0o600); err != nil {
		t.Fatal(err)
	}
	taskBefore, err := os.Stat(taskPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1) Safety boundary: active worker blocks closing (409) and never touches tasks/*.md.
	rec := env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("close with active worker: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(taskPath); err != nil || string(b) != taskBody {
		t.Fatalf("tasks file mutated on rejected close: err=%v body=%q", err, string(b))
	}

	// End worker, add an active waiting timer -> still blocked (409) and tasks/*.md untouched.
	sp.mu.Lock()
	sp.st.Workers["wk-active"].Ended = true
	sp.st.Workers["wk-active"].Status = workerStatusDone
	sp.st.Timers = append(sp.st.Timers, &Timer{
		ID: sp.st.nextID("m"), Spec: "in 2h", Thread: mainThread, Topic: "Release Audit",
		Text: "Recheck later", Enabled: true, NextRun: now.Add(2 * time.Hour),
	})
	sp.changedLocked()
	sp.mu.Unlock()

	rec = env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("close with waiting timer: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Disable timer -> close succeeds, records latest entry_id (e2), persists to kv.closed_topics,
	// and never modifies memory/tasks/*.md.
	sp.mu.Lock()
	sp.st.Timers[0].Enabled = false
	sp.changedLocked()
	sp.mu.Unlock()

	closedRes := topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true}))
	if !closedRes.OK || !closedRes.Closed || !closedRes.Changed || closedRes.EntryID != e2.ID {
		t.Fatalf("close result = %+v, want closed at %s", closedRes, e2.ID)
	}
	taskAfter, err := os.Stat(taskPath)
	if err != nil || !taskAfter.ModTime().Equal(taskBefore.ModTime()) {
		t.Fatalf("topic close must never modify memory/tasks/*.md: before=%v after=%v err=%v", taskBefore.ModTime(), taskAfter.ModTime(), err)
	}

	// Verify idempotent second close + SQLite reload round-trip.
	again := topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "  release audit ", "closed": true}))
	if !again.Closed || again.Changed || again.EntryID != e2.ID {
		t.Fatalf("repeat close = %+v", again)
	}
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.ClosedTopics["release audit"]; got != e2.ID {
		t.Fatalf("reloaded ClosedTopics = %+v, want release audit=%s", reloaded.ClosedTopics, e2.ID)
	}

	// Snapshot reflects Closed=true.
	snap := env.srv.superState(t.Context())
	idx := slices.IndexFunc(snap.Topics, func(v SuperTopicView) bool { return v.Topic == "Release Audit" })
	if idx < 0 || !snap.Topics[idx].Closed {
		t.Fatalf("expected closed topic in snapshot, got %+v", snap.Topics)
	}

	// 2) Auto-revive #1: new message (idNum > e2) via ReplyWithTopic automatically exits closed_topics.
	e3, _ := sp.ReplyWithTopic(mainThread, "One more detail to verify", e2.ID, nil, false, nil, SourceMeta{}, false, "Release Audit")
	if e3 == nil {
		t.Fatal("expected reply entry")
	}
	sp.mu.Lock()
	_, stillClosed := sp.st.ClosedTopics["release audit"]
	sp.mu.Unlock()
	if stillClosed {
		t.Fatalf("new reply %s (> %s) did not auto-revive closed topic", e3.ID, e2.ID)
	}
	snap = env.srv.superState(t.Context())
	idx = slices.IndexFunc(snap.Topics, func(v SuperTopicView) bool { return v.Topic == "Release Audit" })
	if idx < 0 || snap.Topics[idx].Closed {
		t.Fatalf("topic remained closed after new reply: %+v", snap.Topics)
	}

	// 3) Auto-revive #2: close again (now at e3), then human /api/super/say quoting e3 revives durably in SQLite!
	closedRes = topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true}))
	if !closedRes.Closed || closedRes.EntryID != e3.ID {
		t.Fatalf("second close = %+v, want at %s", closedRes, e3.ID)
	}
	if rec := env.call(http.MethodPost, "/api/super/say", map[string]any{"text": "Let us reopen and check logs", "re": e3.ID}); rec.Code != http.StatusOK {
		t.Fatalf("human say status=%d body=%s", rec.Code, rec.Body.String())
	}
	reloaded2, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded2.ClosedTopics["release audit"]; ok {
		t.Fatalf("human reply did not durably auto-revive closed topic in SQLite: %+v", reloaded2.ClosedTopics)
	}

	// 4) Auto-revive #3: close again, then adding an active waiting timer revives automatically.
	_ = topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true}))
	if rec := env.call(http.MethodPost, "/api/super/timers", map[string]any{
		"spec": "in 3h", "topic": "Release Audit", "text": "Follow up later",
	}); rec.Code != http.StatusOK {
		t.Fatalf("add timer status=%d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	_, stillClosed = sp.st.ClosedTopics["release audit"]
	sp.mu.Unlock()
	if stillClosed {
		t.Fatal("adding waiting timer did not auto-revive closed topic")
	}

	// 5) Read-time auto-revival guard: even if ClosedTopics still holds an older entry_id
	//    or an active worker appears directly in state, projection never reports Closed=true.
	sp.mu.Lock()
	sp.st.Timers = nil
	sp.st.ClosedTopics = map[string]string{"release audit": e1.ID} // older than e3!
	sp.changedLocked()
	sp.mu.Unlock()
	snap = env.srv.superState(t.Context())
	idx = slices.IndexFunc(snap.Topics, func(v SuperTopicView) bool { return v.Topic == "Release Audit" })
	if idx < 0 || snap.Topics[idx].Closed {
		t.Fatalf("projection failed read-time auto-revive for newer entry: %+v", snap.Topics)
	}

	// 6) Explicit reopen removes key and is idempotent.
	_ = topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": true}))
	reopenRes := topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": false}))
	if !reopenRes.OK || reopenRes.Closed || !reopenRes.Changed {
		t.Fatalf("reopen result = %+v", reopenRes)
	}
	reopenAgain := topicTestDecode[topicCloseResult](t, env.call(http.MethodPost, topicClosePath, map[string]any{"topic": "Release Audit", "closed": false}))
	if !reopenAgain.OK || reopenAgain.Closed || reopenAgain.Changed {
		t.Fatalf("idempotent reopen result = %+v", reopenAgain)
	}
}

func TestClosedTopicsMigrateOnTopicMove(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Topic: "ClosedOld", Text: "Old closed", At: now.Add(-3 * time.Hour)},
		{ID: "e2", Role: "user", Thread: mainThread, Topic: "ClosedTarget", Text: "Target closed", At: now.Add(-2 * time.Hour)},
		{ID: "e3", Role: "user", Thread: mainThread, Topic: "ClosedMergeA", Text: "Merge A", At: now.Add(-90 * time.Minute)},
		{ID: "e4", Role: "user", Thread: mainThread, Topic: "OpenTarget", Text: "Active target", At: now.Add(-30 * time.Minute)},
		{ID: "e5", Role: "user", Thread: mainThread, Topic: "ClosedIntoOpen", Text: "Closed source", At: now.Add(-20 * time.Minute)},
		{ID: "e6", Role: "user", Thread: mainThread, Text: "Unnamed thread root", At: now.Add(-15 * time.Minute)},
	}
	sp.st.Seq = 6
	sp.st.ClosedTopics = map[string]string{
		"closedold":      "e1",
		"closedtarget":   "e2",
		"closedmergea":   "e3",
		"closedintoopen": "e5",
		"e6":             "e6",
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// 1) Pure rename migrates closed_topics key + entry_id (dry-run previews without mutating).
	dry := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "ClosedOld", To: "ClosedRenamed", DryRun: true}))
	if !dry.DryRun || !dry.Closed {
		t.Fatalf("dry-run rename expected Closed=true, got %+v", dry)
	}
	if sp.st.ClosedTopics["closedold"] != "e1" {
		t.Fatalf("dry-run mutated ClosedTopics: %+v", sp.st.ClosedTopics)
	}
	renamed := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "ClosedOld", To: "ClosedRenamed"}))
	if !renamed.Closed || sp.st.ClosedTopics["closedold"] != "" || sp.st.ClosedTopics["closedrenamed"] != "e1" {
		t.Fatalf("pure rename failed to migrate closed_topics: res=%+v map=%+v", renamed, sp.st.ClosedTopics)
	}

	// 2) Merge closed -> closed preserves max(entry_id) = e3 under closedtarget.
	mergedClosed := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "ClosedMergeA", To: "ClosedTarget"}))
	if !mergedClosed.Closed || sp.st.ClosedTopics["closedmergea"] != "" || sp.st.ClosedTopics["closedtarget"] != "e3" {
		t.Fatalf("merge closed->closed failed: res=%+v map=%+v", mergedClosed, sp.st.ClosedTopics)
	}

	// 3) Merge closed -> open removes closed source and keeps open target OPEN.
	mergedOpen := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{From: "ClosedIntoOpen", To: "OpenTarget"}))
	if !mergedOpen.Closed || sp.st.ClosedTopics["closedintoopen"] != "" || sp.st.ClosedTopics["opentarget"] != "" {
		t.Fatalf("merge closed->open must keep target open: res=%+v map=%+v", mergedOpen, sp.st.ClosedTopics)
	}

	// 4) Naming an unnamed closed thread_root migrates its closed key to the new topic name.
	named := topicTestDecode[topicOrganizeResult](t, env.call(http.MethodPost, topicOrganizePath,
		topicOrganizeRequest{ThreadRoot: "e6", To: "NamedFromRoot"}))
	if !named.Closed || sp.st.ClosedTopics["e6"] != "" || sp.st.ClosedTopics["namedfromroot"] != "e6" {
		t.Fatalf("thread_root rename failed to migrate closed_topics: res=%+v map=%+v", named, sp.st.ClosedTopics)
	}

	// Verify durable reload matches memory.
	reloaded, err := loadState(env.db, env.dir)
	if err != nil {
		t.Fatal(err)
	}
	wantClosed := map[string]string{
		"closedrenamed": "e1",
		"closedtarget":  "e3",
		"namedfromroot": "e6",
	}
	if len(reloaded.ClosedTopics) != len(wantClosed) {
		t.Fatalf("reloaded ClosedTopics = %+v, want %+v", reloaded.ClosedTopics, wantClosed)
	}
	for k, v := range wantClosed {
		if reloaded.ClosedTopics[k] != v {
			t.Fatalf("reloaded ClosedTopics[%q] = %q, want %q", k, reloaded.ClosedTopics[k], v)
		}
	}
}

func TestAntiEvaporation7dPending14dTopicsAndCheckboxlessTasks(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	add := func(role, topic, text string, age time.Duration, re *Quote, opts []string, check bool) *Entry {
		e := &Entry{
			ID: sp.st.nextID("e"), Role: role, Thread: mainThread, Topic: topic,
			Text: text, At: now.Add(-age), Re: re, Options: opts, Check: check,
		}
		sp.st.Entries = append(sp.st.Entries, e)
		return e
	}

	// Cold entries that will roll strictly outside the 600-entry RAM window:
	// (a) 3-day-old unanswered --opt card (>24h, <=7d)
	optRoot := add("user", "Schema Rollout", "Review schema migration plan", 74*time.Hour, nil, nil, false)
	opt3d := add("calico", "Schema Rollout", "Ready to apply migration?", 72*time.Hour, &Quote{Entry: optRoot.ID}, []string{"Apply", "Wait"}, false)
	// (b) 4-day-old unanswered --check card (>24h, <=7d)
	chkRoot := add("user", "Draft Notice", "Draft release announcement", 98*time.Hour, nil, nil, false)
	chk4d := add("calico", "Draft Notice", "Ready-to-paste release draft", 96*time.Hour, &Quote{Entry: chkRoot.ID}, nil, true)
	// (c) 3-day-old ANSWERED --opt card (must NOT resurrect!)
	ansCard := add("calico", "Answered Card", "Pick A or B?", 75*time.Hour, nil, []string{"A", "B"}, false)
	_ = add("user", "Answered Card", "Go with A", 74*time.Hour, &Quote{Entry: ansCard.ID}, nil, false)
	// (d) 8-day-old unanswered --opt card (>7d, expired for pending)
	_ = add("calico", "Expired Card", "Old expired question?", 8*24*time.Hour, nil, []string{"Yes", "No"}, false)
	// (e) 5-day-old unclosed explicit named topic (no pending, no pin, no task)
	silentRoot := add("user", "Vendor Audit", "Audit third-party API limits", 122*time.Hour, nil, nil, false)
	silentLatest := add("calico", "Vendor Audit", "Collected baseline rate limits", 120*time.Hour, &Quote{Entry: silentRoot.ID}, nil, false)
	// (f) 5-day-old CLOSED explicit named topic (must NOT appear as live)
	closedRoot := add("user", "Old Smalltalk", "Quick weather chat", 125*time.Hour, nil, nil, false)
	closedLatest := add("calico", "Old Smalltalk", "All set", 124*time.Hour, &Quote{Entry: closedRoot.ID}, nil, false)
	// (g) 20-day-old PINNED topic (>14d)
	pinRoot := add("user", "Long Term Pin", "Keep track of Q1 milestones", 20*24*time.Hour, nil, nil, false)
	_ = add("calico", "Long Term Pin", "Pinned milestone tracker", 20*24*time.Hour-time.Hour, &Quote{Entry: pinRoot.ID}, nil, false)
	// (h) 20-day-old topic linked ONLY to a checkbox-less memory/tasks/*.md file
	proseRoot := add("user", "Prose Task Topic", "Track ongoing latency cleanup", 20*24*time.Hour, nil, nil, false)
	_ = add("calico", "Prose Task Topic", "Baseline recorded", 20*24*time.Hour-time.Hour, &Quote{Entry: proseRoot.ID}, nil, false)

	// Push 610 filler entries so ALL entries above roll strictly out of memory into SQLite!
	for i := 0; i < 610; i++ {
		add("user", "", fmt.Sprintf("filler-%d", i), time.Duration(620-i)*time.Minute, nil, nil, false)
	}
	// Plus one fresh <24h pending card in memory.
	freshOpt := add("calico", "Fresh Topic", "Ship hotfix now?", 2*time.Hour, nil, []string{"Ship", "Hold"}, false)

	sp.st.PinnedTopics = []string{"Long Term Pin"}
	sp.st.ClosedTopics = map[string]string{"old smalltalk": closedLatest.ID}
	sp.changedLocked()
	sp.mu.Unlock()

	// Write checkbox-less open task file linked to Prose Task Topic + one unlinked open task file.
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "prose-only.md"), []byte("# Latency Cleanup\nTopic: Prose Task Topic\nStill investigating p99 tail spikes.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "standalone-open.md"), []byte("# Standalone Followup\nNo checkboxes yet, waiting on external reply.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	// Confirm cold entries genuinely rolled out of RAM.
	for _, id := range []string{opt3d.ID, chk4d.ID, silentLatest.ID, pinRoot.ID, proseRoot.ID} {
		if slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == id }) {
			t.Fatalf("expected %s to roll outside 600-entry working set", id)
		}
	}

	// 1) Snapshot check:
	//    - Main-chat pending bar (v.Pending) stays strictly 24h (only freshOpt).
	//    - Topic view (v.Topics) keeps 7d pending cards, 20d pinned topic, and 20d checkbox-less task topic!
	snap := env.srv.superState(t.Context())
	if len(snap.Pending) != 1 || snap.Pending[0].ID != freshOpt.ID {
		t.Fatalf("main pending-bar must remain strictly 24h: got %+v, want [%s]", snap.Pending, freshOpt.ID)
	}
	byTopic := map[string]SuperTopicView{}
	for _, tp := range snap.Topics {
		byTopic[tp.Topic] = tp
	}
	if tp, ok := byTopic["Schema Rollout"]; !ok || tp.PendingKind != "opt" || !slices.Contains(tp.PendingIDs, opt3d.ID) {
		t.Fatalf("3d --opt card missing from topic view: %+v", byTopic["Schema Rollout"])
	}
	if tp, ok := byTopic["Draft Notice"]; !ok || tp.PendingKind != "check" || !slices.Contains(tp.PendingIDs, chk4d.ID) {
		t.Fatalf("4d --check card missing from topic view: %+v", byTopic["Draft Notice"])
	}
	if tp, ok := byTopic["Answered Card"]; ok && tp.PendingKind != "" {
		t.Fatalf("answered 3d card must not resurrect: %+v", tp)
	}
	if tp, ok := byTopic["Expired Card"]; ok && tp.PendingKind != "" {
		t.Fatalf(">7d card must not show as pending: %+v", tp)
	}
	if tp, ok := byTopic["Long Term Pin"]; !ok || !tp.Pinned || tp.RootID != pinRoot.ID {
		t.Fatalf("20d pinned cold topic missing: %+v", byTopic["Long Term Pin"])
	}
	if tp, ok := byTopic["Prose Task Topic"]; !ok || tp.Progress == nil || tp.Progress.TaskID != "prose-only" || tp.Progress.Total != 0 {
		t.Fatalf("checkbox-less task topic missing or wrong progress: %+v", byTopic["Prose Task Topic"])
	}

	// 2) Zero-query topicsCache hit when dirtyGen is unchanged.
	buildsAfterFirst := sp.topicsCache.builds
	if buildsAfterFirst == 0 {
		t.Fatal("expected topicsCache to be populated")
	}
	_ = env.srv.superState(t.Context())
	liveRes := topicTestDecode[topicLiveResult](t, env.call(http.MethodGet, topicListPath+"?live=1", nil))
	if sp.topicsCache.builds != buildsAfterFirst {
		t.Fatalf("topicsCache rebuilt while dirtyGen unchanged: before=%d after=%d", buildsAfterFirst, sp.topicsCache.builds)
	}

	// 3) GET /api/super/topics?live=1 includes 5d unclosed named topic, 3d/4d pending, 20d pin,
	//    20d checkbox-less task topic, AND unlinked checkbox-less task, while excluding 5d closed topic!
	liveByTopic := map[string]liveTopicItem{}
	for _, it := range liveRes.Live {
		liveByTopic[it.Topic] = it
	}
	for _, want := range []string{"Fresh Topic", "Schema Rollout", "Draft Notice", "Vendor Audit", "Long Term Pin", "Prose Task Topic"} {
		if _, ok := liveByTopic[want]; !ok {
			t.Fatalf("live recall missing %q: %+v", want, liveRes.Live)
		}
	}
	if _, leaked := liveByTopic["Old Smalltalk"]; leaked {
		t.Fatalf("closed 5d topic leaked into live recall: %+v", liveByTopic["Old Smalltalk"])
	}
	if liveByTopic["Vendor Audit"].FocusID != silentLatest.ID {
		t.Fatalf("Vendor Audit focus_id = %q, want %q", liveByTopic["Vendor Audit"].FocusID, silentLatest.ID)
	}
	if !slices.ContainsFunc(liveRes.UnlinkedTasks, func(tk liveTaskItem) bool { return tk.TaskID == "standalone-open" }) {
		t.Fatalf("unlinked checkbox-less open task missing: %+v", liveRes.UnlinkedTasks)
	}
}

func TestStaleFollowUpgradedZeroTokenGateAndCandidates(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("UTC", 0)
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 18, 17, 35, 0, 0, loc) // Friday
	sp.nowFn = func() time.Time { return now }

	// 0) ROUTER.md stays strictly compact (no topic reopen bloat) while giving the
	//    concise close + full live-list closure loop within the 4864B budget.
	if strings.Contains(routerDoc, "topic reopen") {
		t.Fatal("ROUTER.md must remain concise; keep topic reopen usage in CLI --help")
	}
	for _, want := range []string{"{{BIN}} topic close", "{{BIN}} topic ls --live"} {
		if !strings.Contains(routerDoc, want) {
			t.Fatalf("ROUTER.md missing concise anti-forgetting hint %q", want)
		}
	}

	// 1) Empty state -> zero-token skipped.
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("empty state fired stale_follow: %+v", sig)
	}

	// 2) Unclosed silent named topic (36h ago, within 14d) -> fires with [topic](#eID)!
	sp.mu.Lock()
	silentE1 := &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Topic: "API Contract", Text: "Align schema", At: now.Add(-37 * time.Hour)}
	silentE2 := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "API Contract", Text: "Drafted v1 notes", Re: &Quote{Entry: silentE1.ID}, At: now.Add(-36 * time.Hour)}
	closedPending := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Topic: "Closed Q", Text: "Old closed decision?", Options: []string{"Yes", "No"}, At: now.Add(-30 * time.Hour)}
	sp.st.Entries = append(sp.st.Entries, silentE1, silentE2, closedPending)
	sp.st.ClosedTopics = map[string]string{"closed q": closedPending.ID}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	sig := sp.evalStaleFollowGate(now)
	joined := strings.Join(sig.Summary, "\n")
	if !sig.Fired || !strings.Contains(joined, fmt.Sprintf("[API Contract](#%s)", silentE2.ID)) {
		t.Fatalf("expected silent named topic candidate, got %+v", sig)
	}
	if strings.Contains(joined, "Closed Q") || strings.Contains(joined, closedPending.ID) {
		t.Fatalf("closed topic pending card leaked into stale_follow: %s", joined)
	}

	// Prompt guides semantic judgment (topic ls --live, topic close, live list with [topic](#eID), timer add, --opt rule)
	// and expresses natural, conflict-free colleague-style reminders (<=3 items, one per line, never join with `/`, inline defer, silent when no new blocker).
	prompt := buildRoutinePrompt("calico", routineStaleFollow, now, sig.Summary)
	for _, want := range []string{
		"topic ls --live",
		"topic close",
		"[topic](#eID)",
		"timer add",
		"reply",
		"Remind like a colleague",
		"≤3 items",
		"per line",
		"never join with `/`",
		"single blocker only",
		"no new blocker",
		routinePendingOptRule,
		"stay silent if resolved",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("stale_follow prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "1 blocker: light `--opt`") {
		t.Fatalf("stale_follow prompt must not reintroduce conflicting --opt clause:\n%s", prompt)
	}

	// 3) Deferring via waiting timer silences that topic back to 0-token skipped!
	sp.mu.Lock()
	sp.st.Timers = append(sp.st.Timers, &Timer{
		ID: sp.st.nextID("m"), Spec: "in 2d", Thread: mainThread, Topic: "API Contract",
		Text: "Revisit API Contract", Enabled: true, NextRun: now.Add(48 * time.Hour),
	})
	sp.changedLocked()
	sp.mu.Unlock()
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("deferred topic with waiting timer should skip stale_follow, got %+v", sig)
	}

	// 4) Remove timer and close topic -> also returns to 0-token skipped!
	sp.mu.Lock()
	sp.st.Timers = nil
	sp.changedLocked()
	sp.mu.Unlock()
	if _, err := sp.SetTopicClosed(context.Background(), "API Contract", true); err != nil {
		t.Fatal(err)
	}
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("closed topic should skip stale_follow, got %+v", sig)
	}
}

func TestCLITopicCloseReopenAndLsLive(t *testing.T) {
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	e1 := &Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "Sprint Prep", Text: "Plan sprint items", At: now.Add(-2 * time.Hour)}
	e2 := &Entry{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Sprint Prep", Text: "Drafted checklist", Re: &Quote{Entry: "e1"}, At: now.Add(-time.Hour)}
	e3 := &Entry{ID: "e3", Role: "user", Thread: mainThread, Topic: "Active Job", Text: "Run build", At: now.Add(-30 * time.Minute)}
	sp.st.Entries = []*Entry{e1, e2, e3}
	sp.st.Seq = 3
	sp.st.Workers["wk-build"] = &Worker{
		Name: "wk-build", Thread: mainThread, Topic: "Active Job",
		OriginEntry: "e3", Status: workerStatusWorking, CreatedAt: now.Add(-25 * time.Minute),
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "unlinked-item.md"), []byte("# Unlinked Item\nFollow up next week.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(env.mux)
	defer srv.Close()
	t.Setenv("CALICO_HOME", env.dir)
	for name, val := range map[string]string{"addr": srv.URL, "token": "test-tok"} {
		if err := os.WriteFile(filepath.Join(env.dir, name), []byte(val), 0o600); err != nil {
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

	// --help documents new subcommands.
	if err := run("--help"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ls [--live]", "close <topic>", "reopen <topic>"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("topic --help missing %q:\n%s", want, out.String())
		}
	}

	// ls --live table + JSON.
	if err := run("ls", "--live"); err != nil {
		t.Fatalf("topic ls --live: %v", err)
	}
	if !strings.Contains(out.String(), `"Sprint Prep"`) || !strings.Contains(out.String(), `"Active Job"`) || !strings.Contains(out.String(), "unlinked-item.md") {
		t.Fatalf("unexpected topic ls --live output:\n%s", out.String())
	}
	if err := run("ls", "--live", "--json"); err != nil {
		t.Fatalf("topic ls --live --json: %v", err)
	}
	var liveJSON topicLiveResult
	if err := json.Unmarshal(out.Bytes(), &liveJSON); err != nil || len(liveJSON.Live) != 2 || len(liveJSON.UnlinkedTasks) != 1 {
		t.Fatalf("unexpected topic ls --live --json: %q err=%v", out.String(), err)
	}

	// close active-worker topic fails cleanly (409).
	if err := run("close", "Active Job"); err == nil || !strings.Contains(err.Error(), "active worker") {
		t.Fatalf("expected active-worker refusal, got err=%v", err)
	}

	// close finished topic succeeds, drops from ls --live, shows CLOSED=true in ls.
	if err := run("close", "Sprint Prep"); err != nil || !strings.Contains(out.String(), `Closed topic "Sprint Prep" (at e2)`) {
		t.Fatalf("topic close: out=%q err=%v", out.String(), err)
	}
	if err := run("ls", "--live", "--json"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Sprint Prep") {
		t.Fatalf("closed topic remained in ls --live: %s", out.String())
	}
	if err := run("ls"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CLOSED") {
		t.Fatalf("topic ls missing CLOSED column:\n%s", out.String())
	}

	// reopen brings it right back into ls --live.
	if err := run("reopen", "Sprint Prep"); err != nil || !strings.Contains(out.String(), `Reopened topic "Sprint Prep"`) {
		t.Fatalf("topic reopen: out=%q err=%v", out.String(), err)
	}
	if err := run("ls", "--live", "--json"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Sprint Prep") {
		t.Fatalf("reopened topic missing from ls --live: %s", out.String())
	}
}
