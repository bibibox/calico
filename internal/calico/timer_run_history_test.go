package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bibibox/calico/internal/nodetest"
)

func addDueTimerForTest(sp *Super, id, spec, target, text string, due time.Time) *Timer {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	tm := &Timer{
		ID:      id,
		Spec:    spec,
		Thread:  mainThread,
		Target:  target,
		Text:    text,
		NextRun: due,
		Enabled: true,
		Owner:   "you",
	}
	sp.st.Timers = append(sp.st.Timers, tm)
	return tm
}

func TestTimerRunHistoryReplyStrongAndWeakBinding(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 6, 9, 0, 0, 0, time.Local)
	sp.nowFn = func() time.Time { return base }

	tm1 := addDueTimerForTest(sp, "m1", "daily 09:00", "", "巡检服务健康状态", base)
	tm2 := addDueTimerForTest(sp, "m2", "every 2h", "", "核对构建状态", base)

	sp.mu.Lock()
	sp.fireDueTimersLocked(base)
	if tm1.FireCount != 1 || len(tm1.Runs) != 1 {
		sp.mu.Unlock()
		t.Fatalf("after fire tm1: fire_count=%d runs=%+v", tm1.FireCount, tm1.Runs)
	}
	if tm1.Runs[0].Status != timerRunStatusRunning || tm1.Runs[0].TriggerID == "" || tm1.Runs[0].EndedAt != nil {
		sp.mu.Unlock()
		t.Fatalf("unexpected initial run on tm1: %+v", tm1.Runs[0])
	}
	t1 := sp.findTriggerLocked(tm1.Runs[0].TriggerID)
	t2 := sp.findTriggerLocked(tm2.Runs[0].TriggerID)
	chatTrig := sp.ingestLocked("chat", mainThread, "you", "顺便看下日志", "", "", "e999")
	// Verify timer delivery prompt includes light --re hint, while plain chat does not.
	promptTimer := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t1})
	promptChat := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{chatTrig})
	// Mixed batch: chat + timer. Strong --re #t1 must still bind tm1 accurately.
	sp.routerTurnTriggers = []string{chatTrig.ID, t1.ID}
	sp.mu.Unlock()

	if !strings.Contains(promptTimer, "--re "+t1.ID) || strings.Contains(promptTimer, "--re #"+t1.ID) {
		t.Fatalf("timer deliver prompt should hint shell-safe --re %s (without bare #), got:\n%s", t1.ID, promptTimer)
	}
	if strings.Contains(promptChat, "--re "+chatTrig.ID) || strings.Contains(promptChat, "--re #"+chatTrig.ID) {
		t.Fatalf("chat deliver prompt must not emit scheduled --re hint, got:\n%s", promptChat)
	}

	replyAt := base.Add(25 * time.Second)
	sp.nowFn = func() time.Time { return replyAt }
	longFirstLine := strings.Repeat("巡", 95)
	e1, warn1 := sp.ReplyWithTopic(mainThread, longFirstLine+"\n第二行明细不进入单行摘要", "#"+t1.ID, nil, false, nil, SourceMeta{}, false, "")
	if warn1 != "" {
		t.Fatalf("unexpected warn on strong --re timer reply: %s", warn1)
	}

	sp.mu.Lock()
	r1 := tm1.Runs[0]
	if r1.Status != timerRunStatusReplied || r1.EntryID != e1.ID || r1.EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("strong --re did not settle tm1: %+v", r1)
	}
	if utf8.RuneCountInString(r1.Summary) > timerRunSummaryMaxRunes || !strings.HasSuffix(r1.Summary, "…") || strings.Contains(r1.Summary, "\n") {
		sp.mu.Unlock()
		t.Fatalf("expected single-line <=80-rune summary, got %q (runes=%d)", r1.Summary, utf8.RuneCountInString(r1.Summary))
	}
	if tm2.Runs[0].Status != timerRunStatusRunning {
		sp.mu.Unlock()
		t.Fatalf("tm2 should remain running, got %+v", tm2.Runs[0])
	}

	// Weak fallback (no --re): sole timer trigger in routerTurnTriggers with zero mix.
	sp.routerTurnTriggers = []string{t2.ID}
	sp.mu.Unlock()

	e2, warn2 := sp.ReplyWithTopic(mainThread, "全部构建绿灯，无需处理\n详情略", "", nil, false, nil, SourceMeta{}, false, "")
	if warn2 != "" {
		t.Fatalf("unexpected warn on weak timer reply: %s", warn2)
	}

	sp.mu.Lock()
	r2 := tm2.Runs[0]
	sp.mu.Unlock()
	if r2.Status != timerRunStatusReplied || r2.EntryID != e2.ID || r2.Summary != "全部构建绿灯，无需处理" || r2.EndedAt == nil {
		t.Fatalf("weak fallback failed to settle tm2: %+v", r2)
	}
}

func TestTimerRunHistoryMixedBatchNoMisattribution(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.Local)
	sp.nowFn = func() time.Time { return base }

	tm1 := addDueTimerForTest(sp, "m1", "daily 10:00", "", "定时一", base)
	tm2 := addDueTimerForTest(sp, "m2", "daily 10:00", "", "定时二", base)

	sp.mu.Lock()
	sp.fireDueTimersLocked(base)
	t1ID := tm1.Runs[0].TriggerID
	t2ID := tm2.Runs[0].TriggerID
	u := sp.addEntryLocked("user", mainThread, "帮我看看这个问题", "", "")
	tChat := sp.ingestLocked("chat", mainThread, "you", "帮我看看这个问题", "", "", u.ID)
	tWorker := sp.ingestLocked("worker", mainThread, "wk-1", "report from wk-1: done", "", "", "wk-1")
	tHook := sp.ingestLocked("webhook:github", "github:org/repo#1", "alice", "PR updated", "", "", "")
	sp.mu.Unlock()

	cases := []struct {
		name  string
		batch []string
		reID  string
	}{
		{name: "mixed_with_chat_no_re", batch: []string{t1ID, tChat.ID}, reID: ""},
		{name: "mixed_with_chat_re_chat", batch: []string{t1ID, tChat.ID}, reID: "#" + tChat.ID},
		{name: "mixed_with_worker_no_re", batch: []string{t1ID, tWorker.ID}, reID: ""},
		{name: "mixed_with_webhook_no_re", batch: []string{t1ID, tHook.ID}, reID: ""},
		{name: "two_timers_no_re", batch: []string{t1ID, t2ID}, reID: ""},
	}
	for _, tc := range cases {
		sp.mu.Lock()
		sp.routerTurnTriggers = append([]string(nil), tc.batch...)
		sp.mu.Unlock()

		sp.ReplyWithTopic(mainThread, "普通回复："+tc.name, tc.reID, nil, false, nil, SourceMeta{}, false, "")

		sp.mu.Lock()
		st1, st2 := tm1.Runs[0].Status, tm2.Runs[0].Status
		sp.mu.Unlock()
		if st1 != timerRunStatusRunning || st2 != timerRunStatusRunning {
			t.Fatalf("%s misattributed timer run: tm1=%s tm2=%s", tc.name, st1, st2)
		}
	}
}

func TestTimerRunHistoryDispatchAttribution(t *testing.T) {
	t.Parallel()
	mock := newCLIAuthMockHerdr()
	mock.startMode = "ok"
	mock.startScreen = "❯ "
	_, sp := newCLIAuthTestSuper(t, mock, "claude")
	base := time.Date(2026, 12, 6, 11, 0, 0, 0, time.Local)
	sp.nowFn = func() time.Time { return base }

	tmRouter := addDueTimerForTest(sp, "m1", "daily 11:00", "", "巡检仓库并派单修复", base)
	tmWorker := addDueTimerForTest(sp, "m2", "every 1h", "wk-target", "直接给 worker 的定时检查", base)

	sp.mu.Lock()
	sp.fireDueTimersLocked(base)
	tRouterID := tmRouter.Runs[0].TriggerID
	tWorker := sp.findTriggerLocked(tmWorker.Runs[0].TriggerID)
	tChat := sp.ingestLocked("chat", mainThread, "you", "顺手修一下", "", "", "e1")
	sp.mu.Unlock()

	// 1) Spawn with explicitOrigin must NOT attribute to the timer.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tRouterID}
	sp.mu.Unlock()
	_, started0, err := sp.SpawnWithTopic("claude", sp.dir, "有显式 origin 的任务", mainThread, "wk-explicit", "", routerName, "", "", "", false, "", "e1", "")
	if err != nil {
		t.Fatalf("spawn with explicitOrigin: %v", err)
	}
	<-started0
	sp.mu.Lock()
	if tmRouter.Runs[0].Status != timerRunStatusRunning {
		sp.mu.Unlock()
		t.Fatalf("spawn with explicitOrigin must not attribute timer: %+v", tmRouter.Runs[0])
	}
	// 2) Spawn in a mixed batch (timer + chat) must NOT attribute to the timer.
	sp.routerTurnTriggers = []string{tRouterID, tChat.ID}
	sp.mu.Unlock()
	_, startedMix, err := sp.SpawnWithTopic("claude", sp.dir, "混批任务", mainThread, "wk-mix", "", routerName, "", "", "", false, "", "", "")
	if err != nil {
		t.Fatalf("spawn in mixed batch: %v", err)
	}
	<-startedMix
	sp.mu.Lock()
	if tmRouter.Runs[0].Status != timerRunStatusRunning {
		sp.mu.Unlock()
		t.Fatalf("spawn in mixed batch must not attribute timer: %+v", tmRouter.Runs[0])
	}

	// 3) Spawn in a pure running timer turn without explicitOrigin attributes dispatched + worker.
	sp.routerTurnTriggers = []string{tRouterID}
	sp.mu.Unlock()
	wk, started1, err := sp.SpawnWithTopic("claude", sp.dir, "修复定时巡检发现的回归问题", mainThread, "wk-timer", "", routerName, "", "", "", false, "", "", "")
	if err != nil {
		t.Fatalf("spawn for pure timer turn: %v", err)
	}
	<-started1
	sp.mu.Lock()
	rRouter := tmRouter.Runs[0]
	sp.mu.Unlock()
	if rRouter.Status != timerRunStatusDispatched || rRouter.Worker != wk.Name || rRouter.EndedAt == nil || !strings.Contains(rRouter.Summary, "修复定时巡检发现的回归问题") {
		t.Fatalf("pure timer spawn dispatch mismatch: %+v", rRouter)
	}

	// 4) Target-worker timer marks dispatched directly upon delivery to the worker.
	_ = mock
	sp.deliverWithLive(context.Background(), "wk-target", []*Trigger{tWorker}, nil, false)
	sp.mu.Lock()
	rWorker := tmWorker.Runs[0]
	sp.mu.Unlock()
	if rWorker.Status != timerRunStatusDispatched || rWorker.Worker != "wk-target" || rWorker.EndedAt == nil {
		t.Fatalf("worker-targeted timer delivery mismatch: %+v", rWorker)
	}
}

func TestTimerRunHistoryClosesWhenTargetWorkerStopsOrFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		want   string
		cancel func(*testing.T, *Super, *Worker, time.Time)
	}{
		{
			name: "stopped",
			want: timerRunStatusSkipped,
			cancel: func(t *testing.T, sp *Super, worker *Worker, _ time.Time) {
				if status, body := sp.s.stopWorker(t.Context(), worker.Name, true); status != http.StatusOK {
					t.Fatalf("stop worker: %d %v", status, body)
				}
			},
		},
		{
			name: "startup failed",
			want: timerRunStatusFailed,
			cancel: func(t *testing.T, sp *Super, worker *Worker, now time.Time) {
				sp.failStartingWorker(sp.testWorkerObservation(worker).workerRef, "startup timed out", "", false, now)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp, db, _ := newPendingTestEnv(t)
			now := time.Now().Truncate(time.Second)
			worker := &Worker{Name: "wk-cancel", Status: workerStatusStarting, Thread: mainThread, CreatedAt: now}
			sp.st.Workers[worker.Name] = worker
			tm := addDueTimerForTest(sp, "m1", "every 1h", worker.Name, "check build", now)
			sp.mu.Lock()
			sp.fireDueTimersLocked(now)
			triggerID := tm.Runs[0].TriggerID
			sp.mu.Unlock()
			if tm.Runs[0].Status != timerRunStatusRunning {
				t.Fatalf("initial run = %+v", tm.Runs[0])
			}
			tc.cancel(t, sp, worker, now.Add(time.Second))
			if got := sp.st.trigger(triggerID); got.Status != "ignored" {
				t.Fatalf("trigger = %+v", got)
			}
			assertRun := func(r TimerRun) {
				t.Helper()
				if r.Status != tc.want || r.EndedAt == nil || !strings.Contains(r.Summary, worker.Name) {
					t.Fatalf("run = %+v, want %s with an end time and reason", r, tc.want)
				}
			}
			assertRun(tm.Runs[0])

			if err := sp.flushErr(); err != nil {
				t.Fatal(err)
			}
			st, err := loadState(db, sp.dir)
			if err != nil {
				t.Fatal(err)
			}
			assertRun(st.Timers[0].Runs[0])

			// Recurring timers can fire after the target has already ended.
			sp.mu.Lock()
			sp.fireDueTimersLocked(now.Add(time.Hour))
			plan := tickPlan{deliveries: map[string][]*Trigger{}}
			sp.routeQueuedTriggersLocked(&plan)
			sp.mu.Unlock()
			if len(plan.deliveries[worker.Name]) != 0 {
				t.Fatalf("queued another delivery to the stopped worker: %+v", plan.deliveries)
			}
			assertRun(tm.Runs[0])
		})
	}
}

func TestTimerRunHistorySilentSettle(t *testing.T) {
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "● Done.\n❯ ", false)
	ctx := context.Background()
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	sp.nowFn = func() time.Time { return base }

	// Case A: pure quiet turn settles running timer to silent.
	tm1 := addDueTimerForTest(sp, "m1", "daily 12:00", "", "无异常就静默", base)
	sp.mu.Lock()
	sp.fireDueTimersLocked(base)
	t1ID := tm1.Runs[0].TriggerID
	sp.routerTurnTriggers = []string{t1ID}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	sp.routerSettled(ctx, mock.pane.paneID)

	sp.mu.Lock()
	r1 := tm1.Runs[0]
	sp.mu.Unlock()
	if r1.Status != timerRunStatusSilent || r1.EndedAt == nil {
		t.Fatalf("expected silent settle on quiet turn, got %+v", r1)
	}

	// Case B: mixed batch where Router replies ONLY to human chat and skips the timer silently.
	tm2 := addDueTimerForTest(sp, "m2", "daily 12:00", "", "有异常才说", base)
	sp.mu.Lock()
	sp.fireDueTimersLocked(base)
	t2ID := tm2.Runs[0].TriggerID
	u := sp.addEntryLocked("user", mainThread, "你好", "", "")
	tChat := sp.ingestLocked("chat", mainThread, "you", "你好", "", "", u.ID)
	sp.routerTurnTriggers = []string{tChat.ID, t2ID}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	sp.ReplyWithTopic(mainThread, "收到，你好！", "#"+tChat.ID, nil, false, nil, SourceMeta{}, false, "")
	sp.routerSettled(ctx, mock.pane.paneID)

	sp.mu.Lock()
	r2 := tm2.Runs[0]
	sp.mu.Unlock()
	if r2.Status != timerRunStatusSilent || r2.EndedAt == nil {
		t.Fatalf("expected skipped timer in answered chat batch to settle silent, got %+v", r2)
	}
}

func TestTimerRunHistoryTerminalFailuresAndOrphanRecovery(t *testing.T) {
	t.Parallel()
	mock := newCLIAuthMockHerdr()
	mock.startMode = "ok"
	mock.startScreen = "❯ "
	const routerPaneID = "ws0:p1"
	mock.panes[routerPaneID] = &workerErrMockPane{
		name:   routerName,
		paneID: routerPaneID,
		wsID:   "ws0",
		kind:   "claude",
		status: "idle",
		screen: "❯ ",
	}
	_, sp := newCLIAuthTestSuper(t, mock, "claude")
	ctx := context.Background()
	base := time.Now().Truncate(time.Second)

	setRouterScreen := func(screen string) {
		mock.mu.Lock()
		if p := mock.panes[routerPaneID]; p != nil {
			p.screen = screen
		} else {
			mock.panes[routerPaneID] = &workerErrMockPane{
				name:   routerName,
				paneID: routerPaneID,
				wsID:   "ws0",
				kind:   "claude",
				status: "idle",
				screen: screen,
			}
		}
		mock.mu.Unlock()
	}

	fireOne := func(id string) (*Timer, string) {
		tm := addDueTimerForTest(sp, id, "daily 09:00", "", "task "+id, base)
		sp.mu.Lock()
		sp.fireDueTimersLocked(base)
		tid := tm.Runs[0].TriggerID
		sp.mu.Unlock()
		return tm, tid
	}

	// 1) routerSettled terminal permanent error.
	tm1, tid1 := fireOne("m-err")
	setRouterScreen("API Error: 401 Invalid API key")
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tid1}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, routerPaneID)
	sp.mu.Lock()
	if tm1.Runs[0].Status != timerRunStatusFailed || tm1.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("routerSettled error expected failed, got %+v", tm1.Runs[0])
	}
	sp.mu.Unlock()

	// 2) handleRouterQuotaExhausted (terminal: no fallback configured).
	tm2, tid2 := fireOne("m-quota")
	sp.mu.Lock()
	sp.st.Settings.RouterFallbackKind = ""
	sp.st.Settings.RouterFallbackModel = ""
	sp.routerTurnTriggers = []string{tid2}
	sp.mu.Unlock()
	sp.handleRouterQuotaExhausted(ctx, routerPaneID, "You've hit your usage limit", quotaResetHint{})
	sp.mu.Lock()
	if tm2.Runs[0].Status != timerRunStatusFailed || tm2.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("handleRouterQuotaExhausted expected failed, got %+v", tm2.Runs[0])
	}
	sp.mu.Unlock()

	// 3) handleRouterAuthWall.
	tm3, tid3 := fireOne("m-auth")
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tid3}
	sp.mu.Unlock()
	sp.handleRouterAuthWall(ctx, routerPaneID, "claude", cliAuthWall{Rule: "login_prompt", Reason: "Please log in"})
	sp.mu.Lock()
	if tm3.Runs[0].Status != timerRunStatusFailed || tm3.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("handleRouterAuthWall expected failed, got %+v", tm3.Runs[0])
	}
	sp.mu.Unlock()

	// 4) reconcileCrashedRouterTurnLocked.
	tm4, tid4 := fireOne("m-crash")
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tid4}
	sp.routerAskedAt = time.Now().Add(-5 * time.Second)
	sp.reconcileCrashedRouterTurnLocked(false, true, time.Now())
	if tm4.Runs[0].Status != timerRunStatusFailed || tm4.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("reconcileCrashedRouterTurnLocked expected failed, got %+v", tm4.Runs[0])
	}
	sp.mu.Unlock()

	// 5) restartRouter interrupts active turn.
	tm5, tid5 := fireOne("m-restart")
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tid5}
	sp.routerAskedAt = time.Now().Add(-5 * time.Second)
	sp.mu.Unlock()
	_ = sp.restartRouter(ctx, true, false)
	waitRouterLaunchSettled(t, sp)
	sp.mu.Lock()
	if tm5.Runs[0].Status != timerRunStatusFailed || tm5.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("restartRouter expected failed, got %+v", tm5.Runs[0])
	}
	sp.mu.Unlock()

	// 6) verifyRouterPendingAck retries exhausted.
	tm6, tid6 := fireOne("m-ack")
	setRouterScreen("❯ [calico] 1 new event")
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tid6}
	sp.routerAskedAt = time.Now().Add(-5 * time.Second)
	sp.routerPendingAck = []pendingRouterDelivery{{
		Seq:         99,
		DeliveredAt: time.Now().Add(-time.Minute),
		PaneID:      routerPaneID,
		Kind:        "claude",
		Prompt:      "[calico] 1 new event\n#" + tid6,
		TriggerIDs:  []string{tid6},
		Attempts:    maxRouterDeliveryRetries,
		EnterSent:   true,
	}}
	sp.mu.Unlock()
	live := map[string]liveAgent{routerName: {Name: routerName, Pane: routerPaneID, Kind: "claude", Status: "idle", Ready: true}}
	sp.verifyRouterPendingAck(ctx, live, false, time.Now())
	sp.mu.Lock()
	if tm6.Runs[0].Status != timerRunStatusFailed || tm6.Runs[0].EndedAt == nil {
		sp.mu.Unlock()
		t.Fatalf("verifyRouterPendingAck exhausted expected failed, got %+v", tm6.Runs[0])
	}
	sp.mu.Unlock()

	// 7) loadState settles old orphaned runs and fresh runs already ignored by
	// older builds, while preserving fresh runs awaiting delivery.
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "orphan.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now()
	st := defaultState(dir)
	st.Timers = []*Timer{{
		ID:        "m-orphan",
		Spec:      "every 1h",
		Thread:    mainThread,
		Text:      "orphan check",
		NextRun:   now.Add(time.Hour),
		Enabled:   true,
		FireCount: 3,
		Runs: []TimerRun{
			{TriggerID: "t-fresh", FiredAt: now.Add(-5 * time.Minute), Status: timerRunStatusRunning},
			{TriggerID: "t-stale", FiredAt: now.Add(-35 * time.Minute), Status: timerRunStatusRunning},
			{TriggerID: "t2", FiredAt: now.Add(-2 * time.Minute), Status: timerRunStatusRunning},
		},
	}}
	st.Triggers = []*Trigger{{ID: "t2", Source: "timer", Ref: "m-orphan", Status: "ignored", At: now.Add(-2 * time.Minute)}}
	if err := saveStateCached(db, st, nil, newFlushCache()); err != nil {
		t.Fatal(err)
	}
	rsBytes, _ := json.Marshal(routineState{
		Date:    now.Format("2006-01-02"),
		Outcome: "triggered",
		At:      now.Add(-40 * time.Minute),
		Runs: []TimerRun{
			{TriggerID: "t-r-stale", FiredAt: now.Add(-40 * time.Minute), Status: timerRunStatusRunning},
		},
	})
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, routineKVPrefix+routineMorningBrief, string(rsBytes)); err != nil {
		t.Fatal(err)
	}

	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if len(reloaded.Timers) != 1 || len(reloaded.Timers[0].Runs) != 3 {
		t.Fatalf("unexpected reloaded timers: %+v", reloaded.Timers)
	}
	if reloaded.Timers[0].Runs[0].Status != timerRunStatusRunning {
		t.Fatalf("fresh <30m running run should remain running, got %+v", reloaded.Timers[0].Runs[0])
	}
	if reloaded.Timers[0].Runs[1].Status != timerRunStatusFailed || reloaded.Timers[0].Runs[1].EndedAt == nil {
		t.Fatalf("stale >30m running run should converge to failed, got %+v", reloaded.Timers[0].Runs[1])
	}
	if run := reloaded.Timers[0].Runs[2]; run.Status != timerRunStatusFailed || run.EndedAt == nil {
		t.Fatalf("previously ignored run should converge on startup, got %+v", run)
	}
	mbTimer := reloaded.BuiltinTimers[routineMorningBrief]
	if mbTimer == nil || len(mbTimer.Runs) != 1 || mbTimer.Runs[0].Status != timerRunStatusFailed || mbTimer.Runs[0].EndedAt == nil {
		t.Fatalf("stale >30m legacy routine running run should migrate into BuiltinTimers and converge to failed, got %+v", mbTimer)
	}
	var legacyCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM kv WHERE k=?`, routineKVPrefix+routineMorningBrief).Scan(&legacyCount); err != nil || legacyCount != 0 {
		t.Fatalf("migrated legacy routine kv row should be removed, count=%d err=%v", legacyCount, err)
	}
}

func TestTimerRunHistoryCapAtTenAndPersistence(t *testing.T) {
	t.Parallel()
	sp, db, _ := newPendingTestEnv(t)
	start := time.Date(2026, 12, 6, 8, 0, 0, 0, time.Local)
	tm := addDueTimerForTest(sp, "m-cap", "every 1h", "", "每小时巡检", start)

	for i := 0; i < 12; i++ {
		now := start.Add(time.Duration(i) * time.Hour)
		sp.nowFn = func() time.Time { return now }
		sp.mu.Lock()
		sp.fireDueTimersLocked(now)
		tid := tm.Runs[0].TriggerID
		sp.routerTurnTriggers = []string{tid}
		sp.mu.Unlock()
		sp.ReplyWithTopic(mainThread, fmt.Sprintf("第 %d 次汇报", i+1), "#"+tid, nil, false, nil, SourceMeta{}, false, "")
	}

	sp.mu.Lock()
	if tm.FireCount != 12 {
		sp.mu.Unlock()
		t.Fatalf("FireCount = %d, want 12", tm.FireCount)
	}
	if len(tm.Runs) != maxTimerRuns {
		sp.mu.Unlock()
		t.Fatalf("len(Runs) = %d, want %d", len(tm.Runs), maxTimerRuns)
	}
	if tm.Runs[0].Summary != "第 12 次汇报" || tm.Runs[9].Summary != "第 3 次汇报" {
		sp.mu.Unlock()
		t.Fatalf("newest-first truncation mismatch: first=%q last=%q", tm.Runs[0].Summary, tm.Runs[9].Summary)
	}
	sp.mu.Unlock()

	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatalf("loadState after flush: %v", err)
	}
	if len(reloaded.Timers) != 1 || reloaded.Timers[0].FireCount != 12 || len(reloaded.Timers[0].Runs) != maxTimerRuns {
		t.Fatalf("SQLite timers.data round-trip failed: %+v", reloaded.Timers)
	}
	if reloaded.Timers[0].Runs[0].EntryID == "" || reloaded.Timers[0].Runs[0].Summary != "第 12 次汇报" {
		t.Fatalf("reloaded run payload mismatch: %+v", reloaded.Timers[0].Runs[0])
	}
}

func TestRoutineRunHistorySkippedLifecycleAndTimersAPI(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	ctx := context.Background()

	sp.mu.Lock()
	sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
	sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "09:00"}
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: true, At: "17:30"}
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{Enabled: true, StartAt: "09:00", EndAt: "22:00", IntervalHours: 1}
	sp.mu.Unlock()

	// 1) Pure-Go gate on Tuesday 09:00 (no signals): morning_brief records skipped,
	//    while proactive_checkin anchors its first-observation baseline (0 runs)
	//    and records skipped on the next interval tick (+1h).
	tue0900 := time.Date(2026, 11, 24, 9, 0, 0, 0, time.Local)
	sp.nowFn = func() time.Time { return tue0900 }
	sp.checkRoutinesAt(ctx, tue0900, nil, false)

	mbRS := sp.loadRoutineState(routineMorningBrief)
	if len(mbRS.Runs) != 1 || mbRS.Runs[0].Status != timerRunStatusSkipped || mbRS.Runs[0].EndedAt == nil {
		t.Fatalf("morning_brief skip run mismatch: %+v", mbRS.Runs)
	}
	pcRS := sp.loadRoutineState(routineProactiveCheckin)
	if pcRS.Outcome != "baseline" || len(pcRS.Runs) != 0 {
		t.Fatalf("proactive_checkin first observation should anchor baseline with 0 runs: %+v", pcRS)
	}
	tue1000 := tue0900.Add(time.Hour)
	sp.nowFn = func() time.Time { return tue1000 }
	sp.checkRoutinesAt(ctx, tue1000, nil, false)
	pcRS = sp.loadRoutineState(routineProactiveCheckin)
	if len(pcRS.Runs) != 1 || pcRS.Runs[0].Status != timerRunStatusSkipped {
		t.Fatalf("proactive_checkin skip run mismatch: %+v", pcRS.Runs)
	}

	// Cap routine runs at 10 via 11 more proactive skips.
	for i := 2; i <= 12; i++ {
		ts := tue0900.Add(time.Duration(i) * time.Hour)
		sp.checkRoutinesAt(ctx, ts, nil, false)
	}
	pcRS = sp.loadRoutineState(routineProactiveCheckin)
	if len(pcRS.Runs) != maxTimerRuns {
		t.Fatalf("proactive_checkin runs = %d, want capped at %d", len(pcRS.Runs), maxTimerRuns)
	}

	// 2) Trigger morning_brief on Wednesday 09:00 with an open task signal -> running -> replied via --re #t...
	wed0900 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.Local)
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "alpha.md"), "# Alpha\n- pending", wed0900.Add(-2*time.Hour))
	sp.nowFn = func() time.Time { return wed0900 }
	sp.checkRoutinesAt(ctx, wed0900, nil, false)

	mbRS = sp.loadRoutineState(routineMorningBrief)
	if len(mbRS.Runs) != 2 || mbRS.Runs[0].Status != timerRunStatusRunning || mbRS.Runs[0].TriggerID == "" || mbRS.Runs[1].Status != timerRunStatusSkipped {
		t.Fatalf("morning_brief triggered run mismatch (should prepend while keeping prior skipped): %+v", mbRS.Runs)
	}
	mbTrigID := mbRS.Runs[0].TriggerID
	sp.mu.Lock()
	mbTrig := sp.findTriggerLocked(mbTrigID)
	sp.mu.Unlock()
	if prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{mbTrig}); !strings.Contains(prompt, "--re "+mbTrigID) || strings.Contains(prompt, "--re #"+mbTrigID) {
		t.Fatalf("routine deliver prompt missing shell-safe --re hint:\n%s", prompt)
	}

	e, warn := sp.ReplyWithTopic(mainThread, "早安简报：Alpha 推进中", "#"+mbTrigID, nil, false, nil, SourceMeta{}, false, "")
	if warn != "" {
		t.Fatalf("routine --re reply returned unexpected warn: %s", warn)
	}
	if e.Re == nil || e.Re.Who != "定时" || e.Re.Text != "每日晨报" {
		t.Fatalf("routine --re quote = %+v, want Who=定时 Text=每日晨报", e.Re)
	}
	mbRS = sp.loadRoutineState(routineMorningBrief)
	if mbRS.Runs[0].Status != timerRunStatusReplied || mbRS.Runs[0].EntryID != e.ID || mbRS.Runs[0].Summary != "早安简报：Alpha 推进中" {
		t.Fatalf("morning_brief reply lifecycle failed: %+v", mbRS.Runs[0])
	}

	// 3) Combined Monday 09:00 morning_brief + weekly_review updates BOTH routines from one trigger.
	mon0900 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.Local)
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "done", "2026-11-29-ship.md"), "# Shipped", mon0900.Add(-12*time.Hour))
	sp.nowFn = func() time.Time { return mon0900 }
	sp.checkRoutinesAt(ctx, mon0900, nil, false)
	mbRS = sp.loadRoutineState(routineMorningBrief)
	wrRS := sp.loadRoutineState(routineWeeklyReview)
	if mbRS.Runs[0].Status != timerRunStatusRunning || wrRS.Runs[0].Status != timerRunStatusRunning || mbRS.Runs[0].TriggerID != wrRS.Runs[0].TriggerID {
		t.Fatalf("merged morning_weekly should start running on both: mb=%+v wr=%+v", mbRS.Runs[0], wrRS.Runs[0])
	}
	mergedTrigID := mbRS.Runs[0].TriggerID
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{mergedTrigID}
	sp.mu.Unlock()
	eMerged, _ := sp.ReplyWithTopic(mainThread, "周一合并复盘与晨报", "", nil, false, nil, SourceMeta{}, false, "")
	mbRS = sp.loadRoutineState(routineMorningBrief)
	wrRS = sp.loadRoutineState(routineWeeklyReview)
	if mbRS.Runs[0].Status != timerRunStatusReplied || mbRS.Runs[0].EntryID != eMerged.ID ||
		wrRS.Runs[0].Status != timerRunStatusReplied || wrRS.Runs[0].EntryID != eMerged.ID {
		t.Fatalf("merged weak reply should settle both routines: mb=%+v wr=%+v", mbRS.Runs[0], wrRS.Runs[0])
	}

	// 4) GET /api/super/timers and ?ended_limit=0 both expose routine_runs.
	for _, path := range []string{"/api/super/timers", "/api/super/timers?ended_limit=0"} {
		rec := call("GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var out struct {
			Timers      []*Timer              `json:"timers"`
			RoutineRuns map[string][]TimerRun `json:"routine_runs"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		if len(out.RoutineRuns[routineMorningBrief]) < 2 || out.RoutineRuns[routineMorningBrief][0].EntryID != eMerged.ID {
			t.Fatalf("GET %s routine_runs.morning_brief = %+v", path, out.RoutineRuns[routineMorningBrief])
		}
		if len(out.RoutineRuns[routineWeeklyReview]) != 1 || out.RoutineRuns[routineWeeklyReview][0].EntryID != eMerged.ID {
			t.Fatalf("GET %s routine_runs.weekly_review = %+v", path, out.RoutineRuns[routineWeeklyReview])
		}
		if len(out.RoutineRuns[routineProactiveCheckin]) != maxTimerRuns {
			t.Fatalf("GET %s routine_runs.proactive_checkin len = %d, want %d", path, len(out.RoutineRuns[routineProactiveCheckin]), maxTimerRuns)
		}
	}
}

func TestTimerRunHistoryUIContractsJS(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert");
const root = process.argv[1];
const { readWebAppJS, readWebAppPanelsJS, readWebAppCSS } = require(path.join(root, "scripts/web-bundle.cjs"));

const appSrc = readWebAppJS(root);
const panelsSrc = readWebAppPanelsJS(root);
const cssSrc = readWebAppCSS(root);
const i18nSrc = fs.readFileSync(path.join(root, "web/i18n.js"), "utf8");

// 1) Static checks
for (const key of [
  "timer.runLast", "timer.runsRecent",
  "timer.runSt.running", "timer.runSt.replied", "timer.runSt.dispatched",
  "timer.runSt.silent", "timer.runSt.skipped", "timer.runSt.failed",
  "timer.runViewReply", "timer.runViewWorker",
]) {
  assert.ok((i18nSrc.match(new RegExp('"' + key.replace(/\./g, "\\.") + '"', "g")) || []).length >= 2, "both zh/en dicts must define " + key);
}
{
  const label = "web/app.css", src = cssSrc;
  for (const needle of [".tm-runs", ".tm-runs-sum", ".tm-run-dot", ".tm-runs-list", ".tm-run-link", ".set-routine-row.has-runs"]) {
    assert.ok(src.includes(needle), label + " missing " + needle);
  }
}

function makeEl(id, tag = "DIV") {
  const cls = new Set();
  const attrs = new Map();
  const listeners = new Map();
  let _html = "";
  const el = {
    id, tagName: tag, hidden: false, open: false, value: "", textContent: "",
    scrollTop: 0, scrollHeight: 400, clientHeight: 400,
    style: { setProperty() {}, removeProperty() {} },
    dataset: {},
    isConnected: true,
    _qs: Object.create(null),
    _qsa: Object.create(null),
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    classList: {
      add(...xs) { xs.forEach((x) => cls.add(x)); },
      remove(...xs) { xs.forEach((x) => cls.delete(x)); },
      toggle(x, f) { const on = f === undefined ? !cls.has(x) : !!f; on ? cls.add(x) : cls.delete(x); return on; },
      contains(x) { return cls.has(x); },
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) { for (const fn of listeners.get(type) || []) fn({ target: el, preventDefault() {}, stopPropagation() {}, ...ev }); },
    querySelector(sel) {
      if (Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {}, insertAdjacentHTML() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 }; },
  };
  return el;
}

function runSuite(label, src, pSrc) {
  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");

  const storage = new Map();
  const rafCbs = [];
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };
  const ctx = {
    console, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    queueMicrotask, URL, URLSearchParams, Date, Math, JSON, Map, Set, Array, Object, Promise, RegExp, Error, Number, String, Boolean,
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "timer-run-test-uuid" },
    navigator: { language: "zh-CN", platform: "Linux", userAgent: "node", clipboard: { writeText: async () => {} } },
    isSecureContext: true,
    visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
    location: { hash: "#/auto", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/auto" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
    requestAnimationFrame: (fn) => { rafCbs.push(fn); return rafCbs.length; },
    cancelAnimationFrame() {},
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    document: doc,
    innerWidth: 1280,
    innerHeight: 800,
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, text: async () => JSON.stringify({ ok: true }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  let jumpedEntries = [];
  let openedWorkers = [];
  const marker = "  boot();\n})();";
  const instrumented = src.replace(
    marker,
    [
      "  jumpToEntry = async (id) => { globalThis.__jumpedEntries.push(id); };",
      "  openWorkerDrawer = (opts) => { globalThis.__openedWorkers.push(opts); };",
      "  globalThis.__test = {",
      "    timersHTML, mountAppPanelsIfRegistered,",
      "    route, computeTimersSig, timerRunsOpen,",
      "    getPendingJumpEntry: () => pendingJumpEntry,",
      "    setView: (v) => { view = v; }, getView: () => view,",
      "    getBody: () => $(\"#auto-body\"),",
      "  };",
      "})();",
    ].join("\n")
  );
  ctx.__jumpedEntries = jumpedEntries;
  ctx.__openedWorkers = openedWorkers;
  vm.runInNewContext(instrumented, ctx, { filename: label });
  vm.runInNewContext(pSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { openEntryFromAnywhere, recommendedRoutinesHTML, renderTimerRowHTML, renderTimerRunsHTML });\n  return __panelsExport;\n};"), ctx, { filename: label.replace(/app\.js$/, "app-panels.js") });
  ctx.__test.mountAppPanelsIfRegistered();
  const T = ctx.__test;

  const now = new Date();
  const isoAt = (minsAgo) => new Date(now.getTime() - minsAgo * 60000).toISOString();

  // 2) Untouched timers & routines render ZERO run-history DOM
  const untouchedHtml = T.timersHTML(
    [{ id: "m0", spec: "daily 09:00", text: "从未跑过", enabled: true, next_run: isoAt(-60), owner: "you" }],
    {}
  );
  assert.ok(!untouchedHtml.includes("tm-runs"), label + ": never-run timers & routines must render zero .tm-runs DOM");
  assert.ok(!untouchedHtml.includes("has-runs"), label + ": never-run routines must not get .has-runs class");

  // A reminder goes to the human, its session link a pill, its run 已提醒 with the row it posted.
  const remindHtml = T.timersHTML(
    [{ id: "m2", kind: "reminder", spec: "at 2026-12-18 21:00", text: "回到 [记忆方案](#s3) 继续", enabled: false, last_run: isoAt(1), owner: "you",
      runs: [{ fired_at: isoAt(1), ended_at: isoAt(1), status: "reminded", entry_id: "e900" }] }],
    {}
  );
  assert.ok(remindHtml.includes("→ 直接提醒我"), label + ": reminder row targets the human: " + remindHtml);
  assert.ok(remindHtml.includes('<a class="cite-pill is-session" href="#s3" data-ref="s3"') && !remindHtml.includes("](#s3)"), label + ": session link renders as a pill");
  assert.ok(remindHtml.includes("已提醒") && remindHtml.includes('data-tm-jump-entry="e900"'), label + ": reminded run links its row");

  // 3) Populated custom timer + recommended routine runs: collapsed by default, selective links
  const customRuns = [
    { trigger_id: "t12", fired_at: isoAt(5), ended_at: isoAt(4), status: "replied", summary: "检查完成，一切正常", entry_id: "e501" },
    { trigger_id: "t11", fired_at: isoAt(65), ended_at: isoAt(64), status: "dispatched", summary: "排查构建失败", worker: "codex-1" },
    { trigger_id: "t10", fired_at: isoAt(125), ended_at: isoAt(124), status: "silent" },
    { trigger_id: "t9", fired_at: isoAt(185), ended_at: isoAt(184), status: "failed", summary: "API 超时" },
  ];
  const routineRuns = {
    morning_brief: [
      { fired_at: isoAt(10), ended_at: isoAt(10), status: "skipped" },
      { trigger_id: "t5", fired_at: isoAt(1500), ended_at: isoAt(1499), status: "replied", summary: "早安简报", entry_id: "e300" },
    ],
    proactive_checkin: [
      { trigger_id: "t8", fired_at: isoAt(15), ended_at: isoAt(14), status: "dispatched", summary: "跟进阻塞 PR", worker: "claude-2" },
    ],
  };
  const popHtml = T.timersHTML(
    [{ id: "m1", spec: "every 1h", text: "巡检构建", enabled: true, next_run: isoAt(-55), fire_count: 4, runs: customRuns }],
    { routineRuns }
  );
  assert.ok(popHtml.includes('<details class="tm-runs" data-tm-runs-key="timer:m1">'), label + ": custom timer runs should render collapsed by default");
  assert.ok(popHtml.includes("已汇报") && popHtml.includes("近 4 次"), label + ": custom timer summary should show latest status and count");
  assert.ok(popHtml.includes('data-tm-jump-entry="e501"') && popHtml.includes("查看回复 ›"), label + ": replied run must render 查看回复 › link");
  assert.ok(popHtml.includes('data-tm-open-worker="codex-1"') && popHtml.includes("看任务 ›"), label + ": dispatched run must render 看任务 › link");
  assert.ok(popHtml.includes('<details class="tm-runs" data-tm-runs-key="routine:morning_brief">'), label + ": morning_brief routine runs must render collapsed");
  assert.ok(popHtml.includes("跳过") && popHtml.includes("近 2 次"), label + ": skipped routine summary must render");
  assert.ok(popHtml.includes('data-tm-runs-key="routine:proactive_checkin"') && popHtml.includes('data-tm-open-worker="claude-2"'), label + ": proactive_checkin dispatched run must render worker link");
  assert.ok(!popHtml.includes('data-tm-runs-key="routine:weekly_review"'), label + ": routines without runs must stay clean");
  assert.ok(!popHtml.includes('data-tm-runs-key="routine:stale_follow"'), label + ": stale_follow without runs must stay clean");

  // Silent / skipped / failed items must NEVER render action buttons
  const silentOnly = T.renderTimerRunsHTML([
    { fired_at: isoAt(1), status: "silent" },
    { fired_at: isoAt(2), status: "skipped" },
    { fired_at: isoAt(3), status: "failed", summary: "error" },
  ], "timer:quiet");
  assert.ok(!silentOnly.includes("tm-run-link"), label + ": silent/skipped/failed runs must not render extra action buttons");

  // Cap expanded rows at 10
  const twelve = Array.from({ length: 12 }, (_, i) => ({ fired_at: isoAt(i + 1), status: "silent" }));
  const capHtml = T.renderTimerRunsHTML(twelve, "timer:cap");
  assert.equal((capHtml.match(/class="tm-run-item"/g) || []).length, 10, label + ": expanded list must cap at 10 items");

  // 4) Toggle persistence across re-renders
  const body = T.getBody();
  const detTimer = makeEl("det-m1", "DETAILS");
  detTimer.dataset = { tmRunsKey: "timer:m1" };
  detTimer.hasAttribute = (k) => k === "data-tm-runs-key";
  detTimer.open = true;
  body.dispatch("toggle", { target: detTimer });
  assert.ok(T.timerRunsOpen.has("timer:m1"), label + ": opening details must record key in timerRunsOpen");
  const rerenderOpen = T.timersHTML(
    [{ id: "m1", spec: "every 1h", text: "巡检构建", enabled: true, next_run: isoAt(-55), runs: customRuns }],
    { routineRuns }
  );
  assert.ok(rerenderOpen.includes('<details class="tm-runs" data-tm-runs-key="timer:m1" open>'), label + ": re-render must preserve open state");
  detTimer.open = false;
  body.dispatch("toggle", { target: detTimer });
  assert.ok(!T.timerRunsOpen.has("timer:m1"), label + ": closing details must remove key from timerRunsOpen");
  const rerenderClosed = T.timersHTML(
    [{ id: "m1", spec: "every 1h", text: "巡检构建", enabled: true, next_run: isoAt(-55), runs: customRuns }],
    { routineRuns }
  );
  assert.ok(rerenderClosed.includes('<details class="tm-runs" data-tm-runs-key="timer:m1">'), label + ": re-render after close must collapse");

  // 5) computeTimersSig detects routineRuns changes
  const sigA = T.computeTimersSig({ timers: [], routineRuns: {} });
  const sigB = T.computeTimersSig({ timers: [], routineRuns });
  assert.notEqual(sigA, sigB, label + ": computeTimersSig must include routineRuns");

  // 6) Click 「查看回复 ↗」 -> switches to #/calico, queues pendingJumpEntry, smoothly calls jumpToEntry
  T.setView("auto");
  ctx.location.hash = "#/auto";
  const jumpBtn = makeEl("jump-e501", "BUTTON");
  jumpBtn.dataset = { tmJumpEntry: "e501" };
  jumpBtn.closest = (s) => (s === "button" ? jumpBtn : null);
  body.dispatch("click", { target: jumpBtn });
  assert.equal(ctx.location.hash, "#/calico", label + ": clicking jump reply must navigate to #/calico");
  assert.equal(T.getView(), "calico", label + ": route() must switch view to calico");
  assert.equal(T.getPendingJumpEntry(), null, label + ": pendingJumpEntry must be consumed on route()");
  while (rafCbs.length) rafCbs.shift()();
  assert.deepEqual(jumpedEntries, ["e501"], label + ": route() must invoke jumpToEntry('e501')");

  // 7) Click 「看任务 ↗」 -> opens worker drawer via openWorkerFromAnywhere
  T.setView("auto");
  ctx.location.hash = "#/auto";
  const wkBtn = makeEl("open-codex-1", "BUTTON");
  wkBtn.dataset = { tmOpenWorker: "codex-1" };
  wkBtn.closest = (s) => (s === "button" ? wkBtn : null);
  body.dispatch("click", { target: wkBtn });
  assert.equal(ctx.location.hash, "#/calico", label + ": clicking view task must navigate to #/calico");
  assert.equal(openedWorkers.length, 1, label + ": openWorkerDrawer must be called once");
  assert.equal(openedWorkers[0].worker, "codex-1", label + ": openWorkerDrawer must receive worker name");

  // 8) English i18n verification
  ctx.CalicoI18n.setLang("en");
  const enHtml = T.timersHTML(
    [{ id: "m1", spec: "every 1h", text: "Check build", enabled: true, next_run: isoAt(-55), runs: customRuns }],
    { routineRuns }
  );
  for (const enPhrase of ["Replied", "Dispatched", "Silent", "Failed", "Skipped", "Recent 4", "View reply ›", "View task ›"]) {
    assert.ok(enHtml.includes(enPhrase), label + ": English render missing " + enPhrase);
  }
}

runSuite("web/app.js", appSrc, panelsSrc);
`
	out, err := nodetest.Run(t, nodetest.Options{}, "-e", script, root)
	if err != nil {
		t.Fatalf("timer run history JS contract failed: %v\n%s", err, string(out))
	}
}
