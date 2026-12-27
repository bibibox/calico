package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Workers of two topics share one human message: a reply to what one of them
// did goes to its topic, not to the first one's.
func TestReplyToWorkerEventKeepsItsTopic(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	ask := sp.addEntryLocked("user", mainThread, "登录超时和导出慢都看下", "", "")
	for i, w := range []*Worker{{Name: "wk-auth", Topic: "登录超时"}, {Name: "wk-export", Topic: "导出提速"}} {
		w.Kind, w.Thread, w.OriginEntry, w.Status = "codex", mainThread, ask.ID, workerStatusDone
		w.CreatedAt = now.Add(time.Duration(i-60) * time.Second)
		sp.installWorkerGenerationLocked(w)
		sp.bindEntryTopicLocked(ask.ID, w.Topic)
	}
	trig := sp.ingestWorkerTurnLocked(sp.st.Workers["wk-export"], "导出从 9 秒降到 2 秒")
	sp.mu.Unlock()

	e, _ := sp.Reply(mainThread, "导出快多了", trig.ID, nil)
	if e == nil || e.Re == nil || e.Re.Entry != ask.ID || e.Re.Worker != "wk-export" || e.Re.WorkerID == "" {
		t.Fatalf("reply quotes %+v, want the human message with wk-export on it", e.Re)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if got := sp.effectiveEntryTopicDisplayLocked(e); got != "导出提速" {
		t.Fatalf("reply's topic = %q, want 导出提速", got)
	}
}

// A worker sent more work after it ended keeps its own origin and topic,
// whatever the turn that sends it is about.
func TestRevivedWorkerTakesNoTopicFromTheTurn(t *testing.T) {
	t.Parallel()
	srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
	mock.mu.Lock()
	mock.panes = nil
	mock.mu.Unlock()
	now := time.Now()
	sp.mu.Lock()
	old := sp.addEntryLocked("user", mainThread, "顺手查一下日志", "", "")
	cur := sp.addEntryLocked("user", mainThread, "发布怎么样了", "", "")
	cur.Topic = "发布流程"
	w := &Worker{Name: "wk-old", Kind: "codex", Cwd: sp.dir, Thread: mainThread, OriginEntry: old.ID, Session: "sess-old",
		Status: workerStatusDone, Ended: true, CreatedBy: routerName, CreatedAt: now.Add(-time.Hour)}
	sp.installWorkerGenerationLocked(w)
	trig := &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, Text: cur.Text, Ref: cur.ID, Topic: "发布流程", Status: "delivered", At: now, Targets: []string{routerName}}
	sp.st.Triggers = append(sp.st.Triggers, trig)
	sp.routerTurnTriggers, sp.routerAskedAt = []string{trig.ID}, now
	turnTopic, _ := sp.captureActiveSpawnTopicLocked(mainThread)
	ref := sp.workerRefLocked(w)
	sp.mu.Unlock()
	if turnTopic != "发布流程" {
		t.Fatalf("the turn's topic = %q: the test sets up nothing", turnTopic)
	}

	code, res := srv.spawnWorker(spawnRequest{Resume: workerShortID(w.ID), Task: "再看一眼", By: routerName, revives: ref})
	if code != 202 {
		t.Fatalf("%d %v", code, res)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if got := sp.st.Workers["wk-old"].Topic; got != "" {
		t.Fatalf("revived worker took topic %q", got)
	}
	if got := sp.findEntryLocked(old.ID).Topic; got != "" {
		t.Fatalf("its old message was tagged %q", got)
	}
}

// What an agent asks the human is no quota popup, even when it is about one.
func TestQuotaDialogLeavesQuestionsToTheHuman(t *testing.T) {
	t.Parallel()
	const codexBox = "Question 1/1 (1 unanswered)\n" +
		"Usage limit reached: choose the button of the empty state.\n\n" +
		"› 1. Upgrade plan  Goes to billing\n" +
		"  2. Dismiss       Closes the card\n\n" +
		"tab to add notes | enter to submit answer | esc to interrupt"
	if d, ok := detectQuotaExhaustedDialog(codexBox, cliAuthDetectOptions{}); ok {
		t.Fatalf("a question read as a quota popup: %+v", d)
	}
	if _, ok := detectQuotaExhaustedDialog(agyQuotaLimitMenuScreen, cliAuthDetectOptions{}); !ok {
		t.Fatal("the real popup is not seen")
	}
}

// A worker stopped on its quota that went on since asks like any other.
func TestQuotaErrorWorkerStillAsks(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	_, sp, mock, setNow := newQuotaDialogTestEnv(t, []quotaDialogMockPane{{
		name: "wk-agy", paneID: "w1:p1", wsID: "w1", kind: "agy", status: "blocked", cwd: "/tmp/repo", revision: 1,
		screen: "Run this command?\n  go test ./...\n\n❯ 1. Yes, run command\n  2. No\n\nEnter to confirm · Esc to cancel",
	}}, t0, true)
	sp.st.Workers["wk-agy"] = &Worker{Name: "wk-agy", Kind: "agy", Cwd: "/tmp/repo", Task: "x", Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
		CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusError, LastError: "Quota limit reached"}
	for i := range 3 {
		setNow(t0.Add(time.Duration(i) * 5 * time.Second))
		sp.tick(context.Background())
	}
	sp.mu.Lock()
	status := sp.st.Workers["wk-agy"].Status
	sp.mu.Unlock()
	if status != workerStatusBlocked || countBlockedCards(sp, "wk-agy") != 1 {
		t.Fatalf("status %q with %d cards, want it blocked with one", status, countBlockedCards(sp, "wk-agy"))
	}
	if len(mock.sentLog()) != 0 {
		t.Fatalf("its prompt was answered: %+v", mock.sentLog())
	}
}

// The router's quota popup ends its turn: settling it again must not drop the
// messages kept for the recovery.
func TestRouterQuotaPopupKeepsItsMessages(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	_, sp, mock, setNow := newQuotaDialogTestEnv(t, []quotaDialogMockPane{{
		name: routerName, paneID: "r1:p1", wsID: "r1", kind: "agy", status: "blocked", cwd: "/tmp/router", screen: agyQuotaLimitMenuScreen, revision: 1,
	}}, t0, false)
	sp.st.Settings.RouterKind, sp.st.Settings.RouterModel = "agy", "gemini-3.1-pro"
	trig := &Trigger{ID: "t1", Source: "chat", Thread: mainThread, Text: "改一下登录页", Ref: "e1", Status: "delivered", At: t0, Targets: []string{routerName}}
	sp.st.Triggers = []*Trigger{trig}
	sp.routerTurnTriggers, sp.routerTurnPane = []string{"t1"}, "r1:p1"
	sp.routerAskedAt, sp.routerAskedChat = t0.Add(-time.Minute), true
	ctx := context.Background()
	sp.processBlockedRouterPane(ctx, map[string]liveAgent{routerName: {Pane: "r1:p1", Name: routerName, Kind: "agy", Status: "blocked"}},
		&tickPlan{blockedRouterPane: "r1:p1", blockedRouterKind: "agy"}, t0)
	kept := func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return slices.Contains(sp.routerBlockedTriggersLocked(), "t1")
	}
	if !kept() {
		t.Fatal("its message was not kept")
	}
	mock.set(routerName, "idle", "❯ ", 2)
	setNow(t0.Add(10 * time.Second))
	sp.routerSettled(ctx, "r1:p1") // as the tick does once the popup is gone
	if !kept() {
		t.Fatal("its message was dropped once the popup was gone")
	}
}

// A router lost before it was given anything has no conversation to resume or
// to file as cut off: the next one starts on the same handoff notes. One a
// person used in its terminal has.
func TestRouterLostBeforeFirstPromptStartsOver(t *testing.T) {
	t.Parallel()
	const id = "e44c5b12-3d55-42e6-a126-ea74e3b0ed04"
	for _, used := range []bool{false, true} {
		t.Run(fmt.Sprint("used=", used), func(t *testing.T) {
			mock := newRaceMockHerdr(nil)
			mock.upAfter = routerResumeSettle / 2
			sp, _ := newLostRouterSuper(t, mock, routerCanonicalState{PaneID: "w-gone:p1", Kind: "claude", Session: id, Generation: 4, Fresh: true})
			sp.mu.Lock()
			sp.st.Settings.RouterKind = "claude"
			sp.setLastHandoverSessionLocked("s-before")
			sp.mu.Unlock()
			lines := []string{`{"type":"system","subtype":"init","timestamp":"2026-12-17T08:00:00Z"}`}
			if used {
				lines = append(lines, `{"type":"user","timestamp":"2026-12-17T08:00:01Z","message":{"role":"user","content":"在终端里说的"}}`)
			}
			writeClaudeRouterLogLines(t, filepath.Join(sp.s.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), id+".jsonl"), lines)

			wakeRouterAndWait(t, sp)
			_, _, started := mock.snapshot()
			if len(started) != 1 || slices.Contains(started[0], "--resume") != used {
				t.Fatalf("started %v, want it resumed: %v", started, used)
			}
			sp.mu.Lock()
			notes := sp.lastHandoverSession
			sp.mu.Unlock()
			if routerEventWith(sp, "意外中断") != nil || notes != "s-before" {
				t.Fatalf("filed as cut off, or its handoff notes dropped (%q)", notes)
			}
		})
	}
}

// Near the context limit a message still goes in between two retries: held
// back, it would end the retry, and the turn being retried with it.
func TestMessageGoesInBetweenRouterRetries(t *testing.T) {
	t.Parallel()
	now := time.Now()
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "cursor", status: "idle", cwd: "/tmp", screen: "❯ "}})
	sp.nowFn = func() time.Time { return now }
	sp.routerLaunching, sp.st.Settings.RouterKind = false, "cursor"
	dir := filepath.Join(sp.dir, "transcripts", "cursor")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "cur-1.jsonl")
	if err := os.WriteFile(log, []byte(`{"type":"usage","used":170000,"window":200000}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(dir, acpPaneMeta{PaneID: "w0:p0", SessionID: "cur-1", Path: log, Cwd: sp.routerDir()}); err != nil {
		t.Fatal(err)
	}
	m := &Trigger{ID: "t2", Thread: mainThread, Source: "chat", From: "you", Text: "还在吗", Status: "queued", Targets: []string{routerName}, At: now}
	sp.mu.Lock()
	sp.st.Triggers, sp.routerRetrying = []*Trigger{m}, true
	sp.mu.Unlock()
	live := map[string]liveAgent{routerName: {Name: routerName, Pane: "w0:p0", Kind: "cursor", Status: "idle", Ready: true, Session: "cur-1"}}
	sp.dispatchRouterTick(context.Background(), context.Background(), live, []*Trigger{m}, false, now)
	if mock.promptCount() != 1 {
		t.Fatalf("the message went in %d times, want once", mock.promptCount())
	}
}

// A background task's notice, or a sub-agent on its own, in the handover turn
// neither holds the handover up nor costs it its notes.
func TestHandoverPastBackgroundWork(t *testing.T) {
	t.Parallel()
	srv, sp := newHandoverTestSuper(t)
	sp.ensureMemory()
	now := time.Date(2026, 12, 26, 18, 20, 0, 0, time.UTC)
	at := func(s int) string { return now.Add(time.Duration(s) * time.Second).Format(time.RFC3339) }
	const notes = `## Open\n- Alice 的合同还没回`
	prompt := fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. 80%% full; rotating."}}`, at(0))
	for name, c := range map[string]struct {
		lines []string
		bytes bool
	}{
		"a task's notice comes in": {[]string{prompt,
			fmt.Sprintf(`{"type":"user","timestamp":"%s","isMeta":true,"message":{"role":"user","content":"<task-notification>bg done</task-notification>"}}`, at(1)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"%s"}]}}`, at(2), notes)}, true},
		"only the notice is answered": {[]string{prompt,
			fmt.Sprintf(`{"type":"user","timestamp":"%s","isMeta":true,"message":{"role":"user","content":"<task-notification>bg done</task-notification>"}}`, at(1)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"The tests passed."}]}}`, at(2))}, false},
		"a sub-agent runs on": {[]string{prompt,
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Agent","input":{"description":"look","prompt":"look","run_in_background":true}}]}}`, at(1)),
			fmt.Sprintf(`{"type":"user","timestamp":"%s","toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1","outputFile":"/tmp/x"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"Async agent launched successfully.\nagentId: a1"}]}}`, at(2)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m2","stop_reason":"end_turn","content":[{"type":"text","text":"%s"}]}}`, at(3), notes)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			sid := "sess-" + strings.ReplaceAll(strings.ReplaceAll(name, " ", "-"), "'", "")
			writeClaudeRouterLogLines(t, filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sid+".jsonl"), c.lines)
			h := &handover{at: now, kind: "claude", session: sid, pane: "w0:p2", preUserCnt: 0}
			ts := sp.inspectHandoverLocalTranscript(h, "claude", sid, "w0:p2")
			if !ts.pickedUp || ts.hasRunningTool || !ts.cleanDone && !ts.ended {
				t.Fatalf("still waited for: %+v", ts)
			}
			if n := sp.finalizeHandoffFile(h, now.Add(5*time.Second)); (n > 0) != c.bytes {
				t.Fatalf("%d bytes of notes, want some: %v", n, c.bytes)
			}
		})
	}
}

// Text written along with a question is part of the answer, no passing note.
func TestTextBeforeAQuestionIsNoNote(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeClaudeRouterLogLines(t, p, []string{
		`{"type":"user","timestamp":"2026-12-26T10:00:00Z","message":{"role":"user","content":"选哪个"}}`,
		`{"type":"assistant","timestamp":"2026-12-26T10:00:01Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"text","text":"两个方案都行，差别在成本。"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-26T10:00:01Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"AskUserQuestion","input":{"questions":[{"question":"选哪个？","header":"方案","options":[{"label":"A"},{"label":"B"}]}]}}]}}`,
	})
	tr := newTranscript(p, "claude")
	tr.openTail()
	for _, m := range tr.msgs {
		if m.Kind == "assistant" && m.Phase == "interim" {
			t.Fatalf("marked as a passing note: %+v", m)
		}
	}
}

// The router's process keeps the pane ID it was started with when its pane is
// moved to another workspace.
func TestReplyFromMovedRouterPane(t *testing.T) {
	t.Parallel()
	srv, sp, _, _ := newReplyGuardTestEnv(t, nil)
	now := time.Now()
	sp.mu.Lock()
	sp.recordCanonicalRouterLaunchWithWindowLocked("w1:p1", "claude", "s1", contextWindowSpec{}, time.Time{}, now)
	sp.observeCanonicalRouterLocked(liveAgent{Pane: "w9:p4", Kind: "claude", Session: "s1"}, now)
	sp.mu.Unlock()
	for pane, want := range map[string]int{"w1:p1": 0, "w9:p4": 0, "w5:p1": 403} {
		if code, _, msg := srv.validateReplyCallerPane(context.Background(), pane); code != want {
			t.Errorf("reply from %s: %d %s, want %d", pane, code, msg, want)
		}
	}
}

func TestManagedRouterNames(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{"calico": true, "calico-next-1": true, "calico-next-27": true, "calico-next-": false, "calico-next-gen": false, "calico-dream": false} {
		if isManagedRouterName(name) != want {
			t.Errorf("%s: want %v", name, want)
		}
	}
}

// An image a reply attached is listed under its own name, though what is kept
// is the copy in uploads/.
func TestNotebookListsAttachedImage(t *testing.T) {
	_, sp, handler, tok, _ := newReplySnapshotTestServer(t)
	src := filepath.Join(t.TempDir(), "chart.png")
	if err := os.WriteFile(src, []byte("\x89PNG\r\n\x1a\nx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, _ := sp.ReplyWithSource(mainThread, "图在这："+src, "", nil, false, []string{src}, SourceMeta{}); e == nil || len(e.Files) != 1 || e.Files[0] == src {
		t.Fatalf("no copy was kept: %+v", e)
	}
	rec := doJSONReq(t, handler, "GET", "/api/super/notebook", nil, "Bearer "+tok)
	var nb struct {
		Artifacts []notebookArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil || len(nb.Artifacts) != 1 || nb.Artifacts[0].Name != "chart.png" {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
}

func TestApprovalRequiredSaysHow(t *testing.T) {
	t.Parallel()
	_, sp := newHandoverTestSuper(t)
	err := sp.validateApprovalToken("", approvalActionForgeComment, "github:o/r#1")
	if err == nil || !strings.Contains(err.Error(), "--approval-action forge_comment --approval-target github:o/r#1") {
		t.Fatalf("%v", err)
	}
}
