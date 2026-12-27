package calico

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newHiddenOriginQuoteEnv builds a Super like production: a human message, the
// worker's visible spawn row, and the worker itself carrying OriginEntry.
func newHiddenOriginQuoteEnv(t *testing.T) (*Super, *Worker, time.Time) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	sp := &Super{
		db:   db,
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	w := &Worker{Name: "img-fix", Kind: "claude", Thread: mainThread, OriginEntry: "e-human", Status: "working"}
	sp.st.Workers[w.Name] = w
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: "e-human", Role: "user", Thread: mainThread, Text: "帮我修一下图片上传的 bug", At: now.Add(-9 * time.Minute)},
		// A visible spawn row is present: the legacy hidden-event detector used
		// to fall back to this row and lose the human origin.
		&Entry{ID: "e-spawn", Role: "event", Thread: mainThread, Ref: w.Name, Tone: "spawn", Text: "派出 img-fix（claude）：修图", At: now.Add(-8 * time.Minute)},
	)
	return sp, w, now
}

// TestHiddenWorkerEventWriteLinksEntryAndDerefsToHumanOrigin covers the real
// production path: the hidden "finished a turn" event is written together with
// its worker trigger, the trigger records t.Entry, and `calico reply --re t<id>`
// dereferences through the worker's OriginEntry even though a visible spawn row
// exists on the same thread.
func TestHiddenWorkerEventWriteLinksEntryAndDerefsToHumanOrigin(t *testing.T) {
	t.Parallel()
	sp, w, _ := newHiddenOriginQuoteEnv(t)

	sp.mu.Lock()
	trig := sp.ingestWorkerTurnLocked(w, "修好了")
	if trig == nil {
		sp.mu.Unlock()
		t.Fatal("ingestWorkerEventLocked returned nil trigger")
	}
	trig.Status = "delivered"
	entryID := trig.Entry
	trigID := trig.ID
	sp.mu.Unlock()

	if entryID == "" {
		t.Fatal("hidden worker event trigger did not record t.Entry")
	}
	hidden := sp.findEntryLocked(entryID)
	if hidden == nil {
		t.Fatalf("t.Entry %q does not resolve to an entry", entryID)
	}
	if isVisibleTimelineEvent(hidden) {
		t.Fatalf("entry %q should be hidden chatter, got visible", entryID)
	}

	if got := sp.hiddenWorkerEventNameLocked(trigID); got != "img-fix" {
		t.Fatalf("hiddenWorkerEventNameLocked(%s) = %q, want img-fix", trigID, got)
	}

	// Both the direct entry id and the trigger id must dereference to the human
	// message that spawned the worker.
	for _, re := range []string{trigID, entryID} {
		q, _, warn := sp.resolveReplyQuoteLocked(re, "")
		if q == nil || warn != "" {
			t.Fatalf("resolveReplyQuoteLocked(%s) = (%+v, %q), want human-origin quote", re, q, warn)
		}
		if q.Entry != "e-human" || q.Who != "你" || q.Text != "帮我修一下图片上传的 bug" {
			t.Fatalf("resolveReplyQuoteLocked(%s) = %+v, want Entry=e-human human message", re, q)
		}
	}

	reply, warn := sp.Reply(mainThread, "这条说明挂在人类原消息下", trigID, nil)
	if warn != "" || reply.Re == nil || reply.Re.Entry != "e-human" {
		t.Fatalf("Reply(%s) = %+v warn=%q, want Entry=e-human human-origin quote", trigID, reply.Re, warn)
	}
}

// TestLegacyChatterTriggerSemanticallyHiddenDespiteVisibleSpawn covers triggers
// written before t.Entry backfill: a pure "finished a turn" trigger with no
// entry link must still be recognized as hidden by its semantics instead of
// anchoring on the worker's visible spawn row.
func TestLegacyChatterTriggerSemanticallyHiddenDespiteVisibleSpawn(t *testing.T) {
	t.Parallel()
	sp, _, now := newHiddenOriginQuoteEnv(t)
	legacy := &Trigger{
		ID: "t-legacy", Source: "worker", Thread: mainThread, From: "img-fix", Ref: "img-fix",
		Text: "worker img-fix finished a turn. Last message:\n修好了", At: now.Add(-time.Minute), Status: "delivered",
	}
	sp.st.Triggers = append(sp.st.Triggers, legacy)

	if got := sp.hiddenWorkerEventNameLocked(legacy.ID); got != "img-fix" {
		t.Fatalf("hiddenWorkerEventNameLocked(%s) = %q, want img-fix", legacy.ID, got)
	}
	q, _, warn := sp.resolveReplyQuoteLocked(legacy.ID, "")
	if q == nil || warn != "" || q.Entry != "e-human" {
		t.Fatalf("resolveReplyQuoteLocked(%s) = (%+v, %q), want Entry=e-human", legacy.ID, q, warn)
	}

	// Raw worker report events are also hidden from the main timeline (matching
	// frontend isHiddenSuperEntry), so report triggers dereference to the human
	// origin while preserving worker provenance metadata.
	if !workerTriggerSemanticallyHidden(legacy, "img-fix") {
		t.Fatal("finished-turn trigger should be semantically hidden")
	}
	report := &Trigger{ID: "t-report", Source: "worker", Thread: mainThread, From: "img-fix", Ref: "img-fix",
		Text: "report from img-fix:\n修好了", At: now.Add(-30 * time.Second)}
	sp.st.Triggers = append(sp.st.Triggers, report)
	if !workerTriggerSemanticallyHidden(report, "img-fix") {
		t.Fatal("report trigger must be semantically hidden to dereference to human origin")
	}
	rq, _, rwarn := sp.resolveReplyQuoteLocked(report.ID, "")
	if rq == nil || rwarn != "" || rq.Entry != "e-human" || rq.Who != "你" || rq.Worker != "img-fix" {
		t.Fatalf("resolveReplyQuoteLocked(report) = (%+v, %q), want deref Entry=e-human Worker=img-fix", rq, rwarn)
	}
}

func TestWorkerReportQuoteGoesToWhoeverAsked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := time.Now()
	sp := &Super{
		db:   db,
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	// Seed human prompt e1 + picked decision card e2.
	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "帮我排查首页渲染卡顿", Topic: "性能优化", At: now.Add(-10 * time.Minute)},
		{
			ID: "e2", Role: "calico", Thread: mainThread, Text: "按方案 A+B 一起落地吗？", Topic: "方案拍板",
			Options: []string{"按方案 A+B 一起改", "只做方案 A"},
			Pick:    &DecisionPick{State: "picked", Text: "按方案 A+B 一起改", At: now.Add(-8 * time.Minute)},
			At:      now.Add(-9 * time.Minute),
		},
	}

	wHuman := &Worker{Name: "wk-perf", Kind: "codex", Thread: mainThread, OriginEntry: "e1", Topic: "性能优化"}
	sp.installWorkerGenerationLocked(wHuman)
	wPick := &Worker{Name: "wk-pick", Kind: "codex", Thread: mainThread, OriginEntry: "e2", Topic: "方案拍板"}
	sp.installWorkerGenerationLocked(wPick)
	wCron := &Worker{Name: "wk-cron", Kind: "codex", Thread: mainThread, Topic: "定时巡检"}
	sp.installWorkerGenerationLocked(wCron)

	if err := sp.Report("wk-perf", "排查完毕，重排耗时从 42ms 降到 3ms"); err != nil {
		t.Fatalf("Report(wk-perf): %v", err)
	}
	trigHuman := sp.st.Triggers[len(sp.st.Triggers)-1]

	if err := sp.Report("wk-pick", "方案 A+B 已落地并全部单测通过"); err != nil {
		t.Fatalf("Report(wk-pick): %v", err)
	}
	trigPick := sp.st.Triggers[len(sp.st.Triggers)-1]

	if err := sp.Report("wk-cron", "每日定时巡检 100% 通过"); err != nil {
		t.Fatalf("Report(wk-cron): %v", err)
	}
	trigCron := sp.st.Triggers[len(sp.st.Triggers)-1]

	entryIdx := func() map[string]int {
		m := make(map[string]int, len(sp.st.Entries))
		for i, e := range sp.st.Entries {
			m[e.ID] = i
		}
		return m
	}

	// 1) Human-origin worker report dereferences to e1 while preserving Worker/WorkerID provenance.
	reply1, warn1 := sp.Reply(mainThread, "首页渲染卡顿已修好，重排降到 3ms。", trigHuman.ID, nil)
	if warn1 != "" || reply1.Re == nil {
		t.Fatalf("Reply(trigHuman) = (%+v, %q), want clean deref quote", reply1.Re, warn1)
	}
	if reply1.Re.Entry != "e1" || reply1.Re.Who != "你" || reply1.Re.Worker != "wk-perf" || reply1.Re.WorkerID != wHuman.ID {
		t.Fatalf("reply1.Re = %+v, want Entry=e1 Who=你 Worker=wk-perf WorkerID=%s", reply1.Re, wHuman.ID)
	}
	if calicoReplyTargetsNonChat(reply1, entryIdx(), sp.st.Entries) {
		t.Fatal("dereferenced human-origin reply must NOT be classified as non-chat")
	}

	// 2) Picked-decision-card worker report dereferences to e2 ("你选择了") while preserving Worker/WorkerID provenance.
	reply2, warn2 := sp.Reply(mainThread, "已按拍板落地方案 A+B，单测全绿。", trigPick.ID, nil)
	if warn2 != "" || reply2.Re == nil {
		t.Fatalf("Reply(trigPick) = (%+v, %q), want clean deref quote", reply2.Re, warn2)
	}
	if reply2.Re.Entry != "e2" || reply2.Re.Who != "你选择了" || !strings.Contains(reply2.Re.Text, "按方案 A+B 一起改") || reply2.Re.Worker != "wk-pick" || reply2.Re.WorkerID != wPick.ID {
		t.Fatalf("reply2.Re = %+v, want Entry=e2 Who=你选择了 Worker=wk-pick WorkerID=%s", reply2.Re, wPick.ID)
	}
	if calicoReplyTargetsNonChat(reply2, entryIdx(), sp.st.Entries) {
		t.Fatal("dereferenced picked-decision reply must NOT be classified as non-chat")
	}

	// 3) Cron/routine worker without OriginEntry keeps worker provenance & summary with Entry="" (no dangling hidden-entry link) and zero warning.
	reply3, warn3 := sp.Reply(mainThread, "每日定时巡检全部通过。", trigCron.ID, nil)
	if warn3 != "" || reply3.Re == nil {
		t.Fatalf("Reply(trigCron) = (%+v, %q), want provenance quote without warning", reply3.Re, warn3)
	}
	if reply3.Re.Entry != "" || reply3.Re.Worker != "wk-cron" || reply3.Re.WorkerID != wCron.ID || !strings.Contains(reply3.Re.Text, "每日定时巡检 100% 通过") {
		t.Fatalf("reply3.Re = %+v, want Entry=\"\" Worker=wk-cron WorkerID=%s summary", reply3.Re, wCron.ID)
	}
}

// A reply to a worker's report quotes whoever asked for the work, and still
// stands for that very report: in search, for an anchor on the hidden row, for
// what a new engine is given again, and never for a newer human message.
func TestReplyToReportStandsForThatReport(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	card := sp.addEntryLocked("calico", mainThread, "按哪个方案？", "", "")
	card.Options, card.Pick = []string{"A", "B"}, &DecisionPick{State: "picked", Text: "A", At: time.Now()}
	sp.installWorkerGenerationLocked(&Worker{Name: "wk-plan", Kind: "codex", Thread: mainThread, OriginEntry: card.ID})
	sp.mu.Unlock()
	report := func(text string) *Trigger {
		t.Helper()
		if err := sp.Report("wk-plan", text); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		tr := sp.st.Triggers[len(sp.st.Triggers)-1]
		tr.Status, tr.Targets = "delivered", nil
		return tr
	}
	first, second := report("接口骨架搭好了"), report("压测通过琥珀指标")

	sp.mu.Lock()
	asked := time.Now()
	again := sp.addEntryReLocked("user", mainThread, "方案 A 的成本是多少？", "", "", &Quote{Entry: card.ID, Who: "Calico", Text: card.Text})
	question := sp.ingestLocked("chat", mainThread, "you", again.Text, "", "", again.ID)
	question.Status = "delivered"
	for range 3 {
		sp.addEntryLocked("user", mainThread, "别的事", "", "")
	}
	sp.mu.Unlock()

	reply, warn := sp.Reply(mainThread, "方案 A 压测过了。", second.ID, nil)
	if warn != "" || reply.Re == nil || reply.Re.Entry != card.ID || reply.Re.Worker != "wk-plan" || reply.Re.Report != second.Entry {
		t.Fatalf("reply quotes %+v (%q), want %s for report %s", reply.Re, warn, card.ID, second.Entry)
	}

	sp.mu.Lock()
	_, unanswered := classifyChatTriggers(sp.st.Entries, sp.messageHistoryLocked(), []string{question.ID}, asked, nil)
	sp.routerHandledTriggers = nil // as after a Hub restart
	requeued := sp.requeueTriggersForRouterLocked([]string{first.ID, second.ID})
	sp.mu.Unlock()
	if len(unanswered) != 1 {
		t.Fatal("the reply to the report passes as the answer to the newer question")
	}
	if requeued != 1 || first.Status != "queued" || second.Status != "delivered" {
		t.Fatalf("requeued %d, statuses %s and %s; want only the unanswered first report", requeued, first.Status, second.Status)
	}

	sp.flush()
	var window struct {
		ResolvedID string `json:"resolved_id"`
	}
	for id, want := range map[string]string{second.Entry: reply.ID, first.Entry: ""} {
		rec := call("GET", "/api/super/earlier?win=1&anchor="+id, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &window); err != nil || window.ResolvedID != want {
			t.Fatalf("anchor %s resolves to %q (%v), want %q", id, window.ResolvedID, err, want)
		}
	}
	hit, ok := sp.hydrateEntrySearchHit(loadEntryByID(sp.db, second.Entry), searchScopeChat, mainThread, nil, "", 1, nil)
	if !ok || hit.TargetID != reply.ID {
		t.Fatalf("search hit on the report = %+v, %v; want it to open %s", hit, ok, reply.ID)
	}
}
