package calico

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHasBackgroundFooterVariantsAndFalsePositives(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		screen string
		want   bool
	}{
		{
			name:   "agy footer with 1 task(s) and border lines",
			screen: "Done launching build.\n────────────────────\n❯ \n────────────────────\n? for shortcuts      auto · Gemini 4 Neon · xhigh · 1 task(s) · /tasks\n",
			want:   true,
		},
		{
			name:   "claude footer with 1 background task",
			screen: "❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage",
			want:   true,
		},
		{
			name:   "claude footer with 2 local agents",
			screen: "❯ \n  ⏵⏵ bypass permissions on · 2 local agents · ↓ to manage",
			want:   true,
		},
		{
			name:   "codex footer with background terminal running",
			screen: "› \n  1 background terminal running · /ps to view\n  gpt-5 · 90% left · ~/repo",
			want:   true,
		},
		{
			name:   "generic timer running above bare prompt",
			screen: "status: 1 timer running\n> ",
			want:   true,
		},
		{
			name:   "active timer footer",
			screen: "❯ \n? for shortcuts · 1 active timer",
			want:   true,
		},
		{
			name:   "zero background tasks is not waiting",
			screen: "❯ \n? for shortcuts · 0 task(s) · /tasks",
			want:   false,
		},
		{
			name:   "clean idle footer",
			screen: "All tests green.\n────────────────────\n❯ \n────────────────────\n? for shortcuts      auto · Gemini 4 Neon · xhigh\n",
			want:   false,
		},
		{
			name:   "assistant prose mentioning 1 background task above prompt is ignored",
			screen: "● Fixed the bug where\n  1 background task leaked on exit.\n────────────────────\n❯ \n────────────────────\n? for shortcuts      auto · Gemini 4 Neon · xhigh\n",
			want:   false,
		},
		{
			name:   "assistant bullet mentioning background task above bare prompt is ignored",
			screen: "● Fixed 1 background task leak.\n> ",
			want:   false,
		},
		{
			name:   "claude NBSP prompt stops scan before prose mentioning background tasks",
			screen: "● Audited 1 background task and 2 shells still running.\n────────────────────\n❯\u00a0Try \"refactor auth.go\"\n────────────────────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n",
			want:   false,
		},
		{
			name:   "claude NBSP prompt with real background footer below still detects waiting",
			screen: "❯\u00a0Try \"refactor auth.go\"\n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage\n",
			want:   true,
		},
		{
			name:   "promptless assistant prose mentioning background task is ignored",
			screen: "Summary:\n1. Fixed 1 background task running on another host.\n2. Verified 2 local agents exited cleanly.\n",
			want:   false,
		},
		{
			name:   "promptless codex bullet mentioning background terminal is ignored",
			screen: "• Fixed the bug where 1 background terminal running blocked exit.\n",
			want:   false,
		},
		{
			name:   "promptless markdown table mentioning 1 shell is ignored",
			screen: "| Item | Status |\n| 1 shell | ok |\n",
			want:   false,
		},
		{
			name:   "promptless delimited status footer with 1 task(s) still detects waiting",
			screen: "How's the CLI experience so far?\n? for shortcuts      auto · Gemini 4 Neon · xhigh · 1 task(s) · /tasks\n",
			want:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasBackground(tc.screen); got != tc.want {
				t.Fatalf("hasBackground() = %v, want %v\nscreen:\n%s", got, tc.want, tc.screen)
			}
		})
	}
	if !screenLooksIdle("● Audited 1 background task.\n────\n❯\u00a0Try \"refactor auth.go\"\n────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n") {
		t.Fatal("claude NBSP idle prompt must classify as screenLooksIdle=true")
	}
}

func TestWorkerBackgroundWaitSuppressesMidTurnWakeAndNeverSwallowsSignals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("suppresses mid-turn bg wait then wakes when bg clears silently", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-bg", paneID: "w1:p1", wsID: "w1", kind: "agy", status: "working", cwd: "/tmp", screen: "Launching build..."},
		})
		sp.workerBgRecheckInterval = 30 * time.Millisecond
		sp.st.Workers["wk-bg"] = &Worker{
			Name: "wk-bg", Kind: "agy", Cwd: "/tmp", Task: "run long build",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		// Turn 1 ends while 1 background task is still running -> becomes "waiting", 0 triggers.
		mock.setPane("wk-bg", "done", "Build started in background.\n────\n❯ \n────\n? for shortcuts · 1 task(s) · /tasks\n")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-bg"]
		if w.Status != "waiting" || w.IdleSince != nil {
			t.Fatalf("expected status=waiting IdleSince=nil, got status=%q idle=%v", w.Status, w.IdleSince)
		}
		if len(sp.st.Triggers) != 0 {
			t.Fatalf("expected 0 triggers during background wait, got %+v", sp.st.Triggers)
		}
		if len(sp.st.Entries) != 0 {
			t.Fatalf("expected 0 '完成了一轮' noise entries during background wait, got %+v", sp.st.Entries)
		}
		sp.mu.Unlock()

		// Recheck tick while background task is STILL active -> still 0 triggers.
		time.Sleep(40 * time.Millisecond)
		sp.tick(ctx)
		sp.mu.Lock()
		if w.Status != "waiting" || len(sp.st.Triggers) != 0 {
			t.Fatalf("still-waiting worker should stay waiting with 0 triggers: status=%q triggers=%d", w.Status, len(sp.st.Triggers))
		}
		sp.mu.Unlock()

		// Background task clears silently (no new working turn) -> next recheck emits "finished a turn".
		mock.setPane("wk-bg", "done", "Build completed.\n────\n❯ \n────\n? for shortcuts      auto · Gemini 4 Neon\n")
		time.Sleep(40 * time.Millisecond)
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if w.Status != "done" || w.IdleSince == nil {
			t.Fatalf("after bg cleared: status=%q idle=%v, want done + non-nil IdleSince", w.Status, w.IdleSince)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "finished a turn") {
			t.Fatalf("expected 1 finished-a-turn trigger after bg cleared, got %+v", sp.st.Triggers)
		}
	})

	t.Run("genuine finish after waking from background wait is delivered immediately", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-wake", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "working", cwd: "/tmp", screen: "Running..."},
		})
		sp.st.Workers["wk-wake"] = &Worker{
			Name: "wk-wake", Kind: "claude", Cwd: "/tmp", Task: "run tests",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		// Mid-turn background shell running -> suppressed.
		mock.setPane("wk-wake", "idle", "❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage")
		sp.tick(ctx)
		sp.mu.Lock()
		if sp.st.Workers["wk-wake"].Status != "waiting" || len(sp.st.Triggers) != 0 {
			t.Fatalf("mid-turn wait failed: status=%q triggers=%d", sp.st.Workers["wk-wake"].Status, len(sp.st.Triggers))
		}
		sp.mu.Unlock()

		// Background task notifies agent -> agent resumes working -> finishes cleanly with no bg tasks.
		mock.setPane("wk-wake", "working", "Checking test output...")
		sp.tick(ctx)
		mock.setPane("wk-wake", "done", "● All 24 tests passed.\n❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.st.Workers["wk-wake"].Status != "done" {
			t.Fatalf("status = %q, want done", sp.st.Workers["wk-wake"].Status)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "finished a turn") {
			t.Fatalf("expected immediate finished-a-turn trigger on genuine completion, got %+v", sp.st.Triggers)
		}
	})

	t.Run("report while waiting delivers immediately without duplicate finished-a-turn", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-rep", paneID: "w3:p1", wsID: "w3", kind: "agy", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.workerBgRecheckInterval = 20 * time.Millisecond
		sp.st.Workers["wk-rep"] = &Worker{
			Name: "wk-rep", Kind: "agy", Cwd: "/tmp", Task: "deploy",
			Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-rep", "done", "❯ \n? for shortcuts · 1 task(s) · /tasks")
		sp.tick(ctx)
		if err := sp.Report("wk-rep", "BLOCKED: need prod approval"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		// Footer clears after report -> must NOT emit duplicate finished-a-turn.
		mock.setPane("wk-rep", "done", "❯ \n? for shortcuts")
		time.Sleep(30 * time.Millisecond)
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "report from wk-rep:\nBLOCKED: need prod approval") {
			t.Fatalf("expected exactly 1 report trigger, got %+v", sp.st.Triggers)
		}
		if sp.st.Workers["wk-rep"].Status != "done" {
			t.Fatalf("status = %q, want done", sp.st.Workers["wk-rep"].Status)
		}
	})

	t.Run("BLOCKED dialog while waiting delivers immediately", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-blk", paneID: "w4:p1", wsID: "w4", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.st.Settings.AskPermissions = true
		sp.st.Workers["wk-blk"] = &Worker{
			Name: "wk-blk", Kind: "claude", Cwd: "/tmp", Task: "inspect",
			Thread: mainThread, PaneID: "w4:p1", WorkspaceID: "w4",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-blk", "idle", "❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage")
		sp.tick(ctx)
		mock.setPane("wk-blk", "blocked", "Do you want to proceed?\n1. Yes\n2. No")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.st.Workers["wk-blk"].Status != "blocked" {
			t.Fatalf("status = %q, want blocked", sp.st.Workers["wk-blk"].Status)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "is BLOCKED on a dialog") {
			t.Fatalf("expected immediate BLOCKED trigger, got %+v", sp.st.Triggers)
		}
	})

	t.Run("exited while waiting delivers immediately", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-exit", paneID: "w5:p1", wsID: "w5", kind: "agy", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.st.Workers["wk-exit"] = &Worker{
			Name: "wk-exit", Kind: "agy", Cwd: "/tmp", Task: "watch",
			Thread: mainThread, PaneID: "w5:p1", WorkspaceID: "w5",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-exit", "done", "❯ \n? for shortcuts · 1 task(s) · /tasks")
		sp.tick(ctx)

		// Pane disappears from herdr: single-frame miss is debounced; reaching
		// workerMissThreshold consecutive misses marks gone and delivers immediately.
		mock.mu.Lock()
		mock.panes = nil
		mock.mu.Unlock()
		sp.tick(ctx)
		sp.mu.Lock()
		if sp.st.Workers["wk-exit"].Ended || sp.st.Workers["wk-exit"].Status == "gone" {
			sp.mu.Unlock()
			t.Fatalf("single missing tick should be debounced, got ended=%v status=%q", sp.st.Workers["wk-exit"].Ended, sp.st.Workers["wk-exit"].Status)
		}
		sp.mu.Unlock()
		for i := 1; i < workerMissThreshold; i++ {
			sp.tick(ctx)
		}

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if !sp.st.Workers["wk-exit"].Ended || sp.st.Workers["wk-exit"].Status != "gone" {
			t.Fatalf("expected ended/gone, got ended=%v status=%q", sp.st.Workers["wk-exit"].Ended, sp.st.Workers["wk-exit"].Status)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "worker wk-exit exited") {
			t.Fatalf("expected immediate exited trigger, got %+v", sp.st.Triggers)
		}
	})

	t.Run("API error with background footer still triggers error path immediately", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-err", paneID: "w6:p1", wsID: "w6", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.st.Workers["wk-err"] = &Worker{
			Name: "wk-err", Kind: "claude", Cwd: "/tmp", Task: "audit",
			Thread: mainThread, PaneID: "w6:p1", WorkspaceID: "w6",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-err", "done", "API Error: 401 Unauthorized\n❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.st.Workers["wk-err"].Status != "error" {
			t.Fatalf("status = %q, want error (API error must not be suppressed by bg footer)", sp.st.Workers["wk-err"].Status)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "stopped on an error") {
			t.Fatalf("expected immediate API error trigger, got %+v", sp.st.Triggers)
		}
	})
}

func TestRouterQueueHumanPriorityAndAntiStarvation(t *testing.T) {
	t.Parallel()
	now := time.Now()

	t.Run("mixed batch orders human chat:main first and piggybacks ready low-prio pings in one turn", func(t *testing.T) {
		t.Parallel()
		tLowTurn := &Trigger{ID: "t1", Source: "worker", Thread: mainThread, From: "wk-1", Text: "worker wk-1 finished a turn. Last message:\nchecking...", At: now.Add(-40 * time.Second)}
		tTimer := &Trigger{ID: "t2", Source: "timer", Thread: mainThread, From: "tm1", Text: "hourly check", At: now.Add(-30 * time.Second)}
		tCand := &Trigger{ID: "t3", Source: "webhook:ops", Thread: mainThread, From: "bot", Action: "candidate", Text: "minor alert", At: now.Add(-20 * time.Second)}
		tReport := &Trigger{ID: "t4", Source: "worker", Thread: mainThread, From: "wk-2", Text: "report from wk-2:\nPR ready", At: now.Add(-15 * time.Second)}
		tHumanOther := &Trigger{ID: "t5", Source: "chat", Thread: "chat:side", From: "human", Text: "side note", At: now.Add(-10 * time.Second)}
		tHumanMain := &Trigger{ID: "t6", Source: "chat", Thread: mainThread, From: "human", Text: "quick question", At: now.Add(-2 * time.Second)}

		got := routerBatchForDelivery([]*Trigger{tLowTurn, tTimer, tCand, tReport, tHumanOther, tHumanMain}, now, maxDeliverBatchSize)
		if len(got) != 6 {
			t.Fatalf("batch len = %d, want 6 (human + urgent + piggybacked low-prio in one batch), got %+v", len(got), got)
		}
		wantOrder := []string{"t6", "t5", "t4", "t1", "t2", "t3"}
		for i, wantID := range wantOrder {
			if got[i].ID != wantID {
				t.Fatalf("batch[%d] = %s, want %s (full order: %+v)", i, got[i].ID, wantID, got)
			}
		}
	})

	t.Run("cap protection never truncates human chat:main behind >20 background triggers", func(t *testing.T) {
		t.Parallel()
		var all []*Trigger
		for i := 0; i < 25; i++ {
			all = append(all, &Trigger{
				ID:     "bg-" + string(rune('a'+i)),
				Source: "worker",
				Thread: mainThread,
				From:   "wk",
				Text:   "report from wk:\nitem",
				At:     now.Add(-time.Duration(60-i) * time.Second),
			})
		}
		human := &Trigger{ID: "t-human", Source: "chat", Thread: mainThread, From: "human", Text: "urgent reply", At: now}
		all = append(all, human)

		got := routerBatchForDelivery(all, now, 20)
		if len(got) != 20 {
			t.Fatalf("batch len = %d, want 20", len(got))
		}
		if got[0].ID != "t-human" {
			t.Fatalf("got[0].ID = %q, want t-human at index 0", got[0].ID)
		}
	})

	t.Run("cap protection prioritizes urgent worker reports/BLOCKED ahead of stale low-prio pings", func(t *testing.T) {
		t.Parallel()
		var all []*Trigger
		for i := 0; i < 22; i++ {
			all = append(all, &Trigger{
				ID:     "low-" + string(rune('a'+i)),
				Source: "worker",
				Thread: mainThread,
				From:   "wk",
				Text:   "worker wk finished a turn. Last message:\nstep",
				At:     now.Add(-time.Duration(100-i) * time.Second),
			})
		}
		blocked := &Trigger{ID: "t-blk", Source: "worker", Thread: mainThread, From: "wk-2", Text: "worker wk-2 is BLOCKED on a dialog", At: now.Add(-5 * time.Second)}
		report := &Trigger{ID: "t-rep", Source: "worker", Thread: mainThread, From: "wk-3", Text: "report from wk-3:\ndone", At: now.Add(-2 * time.Second)}
		all = append(all, blocked, report)

		got := routerBatchForDelivery(all, now, 20)
		if len(got) != 20 || got[0].ID != "t-blk" || got[1].ID != "t-rep" {
			t.Fatalf("urgent triggers must lead batch: len=%d first=%q second=%q", len(got), got[0].ID, got[1].ID)
		}
	})

	t.Run("aged low-priority ping sorts ahead of fresh low-priority ping while piggybacking in one batch", func(t *testing.T) {
		t.Parallel()
		agedTimer := &Trigger{ID: "t-old", Source: "timer", Thread: mainThread, From: "tm1", Text: "follow up", At: now.Add(-routerLowPrioDeferMaxAge - 10*time.Second)}
		freshTurn := &Trigger{ID: "t-fresh", Source: "worker", Thread: mainThread, From: "wk", Text: "worker wk finished a turn. Last message:\nmid", At: now.Add(-10 * time.Second)}
		human := &Trigger{ID: "t-human", Source: "chat", Thread: mainThread, From: "human", Text: "hi", At: now}

		got := routerBatchForDelivery([]*Trigger{freshTurn, agedTimer, human}, now, 20)
		if len(got) != 3 || got[0].ID != "t-human" || got[1].ID != "t-old" || got[2].ID != "t-fresh" {
			t.Fatalf("expected [t-human, t-old, t-fresh], got %+v", got)
		}
	})

	t.Run("end-to-end tick delivers human chat:main first and piggybacks ready low-prio ping in same turn", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "agy", status: "idle", cwd: "/tmp", screen: "❯ "},
			{name: "aa-worker", paneID: "w1:p1", wsID: "w1", kind: "agy", status: "idle", cwd: "/tmp", screen: "❯ "},
		})
		sp.st.Workers["aa-worker"] = &Worker{
			Name: "aa-worker", Kind: "agy", Cwd: "/tmp", Task: "bg",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: now.Add(-time.Minute), Status: "idle",
		}

		// Queue worker follow-up (alphabetically before "calico"), low-prio router ping, and human chat:main.
		sp.Ingest("router", mainThread, routerName, "worker nudge", "", "aa-worker", "aa-worker")
		lowTrig := sp.Ingest("worker", mainThread, "aa-worker", "worker aa-worker finished a turn. Last message:\nintermediate", "", routerName, "aa-worker")
		humanTrig := sp.Ingest("chat", mainThread, "human", "帮我看一下结论", "", routerName, "")

		sp.tick(ctx)

		mock.mu.Lock()
		prompts := append([]struct{ target, text string }(nil), mock.prompts...)
		mock.mu.Unlock()
		if len(prompts) != 2 {
			t.Fatalf("expected 2 prompt deliveries (router + worker), got %d: %+v", len(prompts), prompts)
		}
		if prompts[0].target != routerName && prompts[0].target != "w0:p0" {
			t.Fatalf("first delivered target = %q, want %q (or w0:p0) before worker RPCs", prompts[0].target, routerName)
		}
		humanIdx := strings.Index(prompts[0].text, "帮我看一下结论")
		lowIdx := strings.Index(prompts[0].text, "finished a turn")
		if humanIdx < 0 || lowIdx < 0 || humanIdx >= lowIdx {
			t.Fatalf("router prompt should lead with human message and piggyback low-prio ping in one turn:\n%s", prompts[0].text)
		}
		sp.mu.Lock()
		if humanTrig.Status != "delivered" || lowTrig.Status != "delivered" {
			t.Fatalf("statuses after tick 1: human=%q low=%q, want both delivered in one batch", humanTrig.Status, lowTrig.Status)
		}
		sp.mu.Unlock()

		// Next idle tick sends zero extra router prompts.
		sp.tick(ctx)
		if mock.promptCount() != 2 {
			t.Fatalf("expected no extra router wakeup on tick 2, got %d prompts", mock.promptCount())
		}
	})
}

func TestRouterDocCalmContractAndByteBudget(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)

	checkRouterDocBudget(t, b)
	for _, want := range []string{
		"Per human topic: dispatch+",
		"`tasks/`: skip one-off single-worker jobs",
		"tasks/<slug>.md",
		"read-only check",
		"`--opt`",
		"Ask first",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing %q:\n%s", want, doc)
		}
	}
	turnStart := strings.Index(doc, "## Turn & Reply\n")
	turnEnd := strings.Index(doc, "\n## Memory ")
	if turnStart < 0 || turnEnd <= turnStart {
		t.Fatalf("ROUTER.md missing ## Turn & Reply section boundaries:\n%s", doc)
	}
	turnLower := strings.ToLower(doc[turnStart:turnEnd])
	for _, neg := range []string{"never", "don't", "do not", "avoid", "instead of"} {
		if strings.Contains(turnLower, neg) {
			t.Fatalf("ROUTER.md ## Turn & Reply should stay strictly positive (found %q):\n%s", neg, doc[turnStart:turnEnd])
		}
	}
	if strings.Contains(doc, "whenever you propose an actionable suggestion") {
		t.Fatalf("ROUTER.md must not contain the old over-eager --opt clause")
	}
}

func TestWorkerBriefRequiresReportAndEmptyTurnScopesReportToCurrentTurn(t *testing.T) {
	t.Parallel()

	t.Run("standard worker brief requires report without optional softening", func(t *testing.T) {
		t.Parallel()
		w := &Worker{
			Name:   "codex-research",
			Kind:   "codex",
			Thread: mainThread,
			Task:   "Investigate cache eviction and propose a fix plan.",
		}
		brief := workerBrief("/usr/local/bin/calico", w)
		if strings.Contains(strings.ToLower(brief), "optional status update") {
			t.Fatalf("workerBrief must not label calico report as optional:\n%s", brief)
		}
		for _, want := range []string{
			workerBriefFooterHeading + ` for worker "codex-research" (thread ` + mainThread + `):`,
			workerBriefDefaultScopeNote,
			"Required when done or awaiting confirmation (including read-only findings/proposals): run `/usr/local/bin/calico report` with a brief summary of your result.",
			"prefixed with BLOCKED: and your suggested option.",
		} {
			if !strings.Contains(brief, want) {
				t.Fatalf("workerBrief missing %q:\n%s", want, brief)
			}
		}
		if idx := workerBriefFooterIndex(brief); idx <= 0 {
			t.Fatalf("workerBriefFooterIndex failed to match updated footer:\n%s", brief)
		}
	})

	t.Run("windows codex brief requires report while preserving approval guardrail", func(t *testing.T) {
		t.Parallel()
		w := &Worker{
			Name:   "win-codex-1",
			Kind:   windowsCodexKind,
			Thread: mainThread,
			Task:   "Inspect Windows build logs and propose options.",
		}
		brief := workerBrief("/opt/bin/calico", w)
		if strings.Contains(strings.ToLower(brief), "optional status update") {
			t.Fatalf("windows-codex brief must not label report as optional:\n%s", brief)
		}
		for _, want := range []string{
			"Required when done or awaiting confirmation:",
			"wsl.exe --distribution",
			"report --worker 'win-codex-1'",
			"BLOCKED:",
			"do not bypass approvals.",
		} {
			if !strings.Contains(brief, want) {
				t.Fatalf("windows-codex brief missing %q:\n%s", want, brief)
			}
		}
	})

	t.Run("shouldAlertEmptyTurn scopes report suppression to current turn", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		if !shouldAlertEmptyTurn(workerTurnActivity{hasUserTurn: true}, true, true, t0, t0.Add(time.Minute), workerTurnBaseline{}) {
			t.Fatal("Turn 1 report before Turn 2 turnAt must not suppress Turn 2 empty-output alert")
		}
		if shouldAlertEmptyTurn(workerTurnActivity{hasUserTurn: true}, true, true, t0.Add(70*time.Second), t0.Add(time.Minute), workerTurnBaseline{}) {
			t.Fatal("report during current turn must still suppress empty-output alert")
		}
	})
}
