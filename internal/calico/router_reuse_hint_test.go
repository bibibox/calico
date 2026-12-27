package calico

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRouterReuseCandidateSelectionBoundaries(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	newTestSuper := func(t *testing.T) (*Super, string) {
		t.Helper()
		home := filepath.Join(t.TempDir(), "dev")
		sp := &Super{
			st:    defaultState(home),
			s:     &Server{home: home},
			nowFn: func() time.Time { return now },
		}
		return sp, home
	}

	t.Run("same_topic_hibernated_hit_and_compact_format", func(t *testing.T) {
		t.Parallel()
		sp, home := newTestSuper(t)
		sp.st.Workers["fix-auth"] = &Worker{
			ID:         "w_59",
			Name:       "fix-auth",
			Label:      "Auth callback fix",
			Kind:       "codex",
			Run:        &[2]string{"gpt-5.4", "high"},
			Cwd:        filepath.Join(home, "workspace", "webapp"),
			Topic:      "Auth Refactor",
			Session:    "sess-auth-1",
			Status:     workerStatusDone,
			Ended:      true,
			EndedAt:    now.Add(-14 * time.Minute),
			CreatedAt:  now.Add(-25 * time.Minute),
			ReportAt:   now.Add(-15 * time.Minute),
			LastReport: "Fixed OAuth state check\nand added unit tests.",
		}
		trig := &Trigger{
			ID:     "t101",
			Source: "chat",
			Thread: mainThread,
			From:   "you",
			Topic:  "auth refactor", // case-insensitive match
			Text:   "Also handle expired refresh tokens in the same middleware.",
			At:     now,
		}

		cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now)
		if len(cands) != 1 {
			t.Fatalf("candidates = %d, want 1", len(cands))
		}
		line := formatRouterReuseCandidate(cands[0])
		want := "[hibernated worker on this topic: w59 (Auth callback fix) · codex/gpt-5.4 · ~/workspace/webapp · 14m ago · last: Fixed OAuth state check and added unit tests.]"
		if line != want {
			t.Fatalf("formatted candidate mismatch:\ngot:  %q\nwant: %q", line, want)
		}
	})

	t.Run("cleanly_stopped_completed_worker_is_eligible", func(t *testing.T) {
		t.Parallel()
		sp, home := newTestSuper(t)
		sp.st.Workers["wk-stopped"] = &Worker{
			Name:       "wk-stopped",
			Kind:       "claude",
			Model:      "sonnet",
			Cwd:        filepath.Join(home, "app"),
			Topic:      "Billing",
			Session:    "sess-bill-1",
			Status:     workerStatusGone,
			Ended:      true,
			Stopped:    true,
			Aborted:    false,
			EndedAt:    now.Add(-20 * time.Minute),
			CreatedAt:  now.Add(-40 * time.Minute),
			ReportAt:   now.Add(-21 * time.Minute),
			LastReport: "Drafted migration plan.",
		}
		trig := &Trigger{ID: "t102", Source: "chat", Thread: mainThread, From: "you", Topic: "Billing", Text: "Go ahead and implement it.", At: now}
		cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now)
		if len(cands) != 1 || cands[0].Name != "wk-stopped" {
			t.Fatalf("got candidates = %+v, want wk-stopped", cands)
		}
	})

	t.Run("multiple_candidates_pick_most_recent_within_window", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		sp.st.Workers["wk-old"] = &Worker{
			Name:      "wk-old",
			Kind:      "codex",
			Topic:     "Search",
			Session:   "sess-old",
			Status:    workerStatusDone,
			Ended:     true,
			EndedAt:   now.Add(-95 * time.Minute),
			CreatedAt: now.Add(-110 * time.Minute),
		}
		sp.st.Workers["wk-recent"] = &Worker{
			Name:      "wk-recent",
			Kind:      "agy",
			Topic:     "Search",
			Session:   "sess-recent",
			Status:    workerStatusIdle,
			Ended:     true,
			EndedAt:   now.Add(-12 * time.Minute),
			CreatedAt: now.Add(-30 * time.Minute),
		}
		sp.st.Workers["wk-expired"] = &Worker{
			Name:      "wk-expired",
			Kind:      "codex",
			Topic:     "Search",
			Session:   "sess-exp",
			Status:    workerStatusDone,
			Ended:     true,
			EndedAt:   now.Add(-3 * time.Hour),
			CreatedAt: now.Add(-4 * time.Hour),
		}
		trig := &Trigger{ID: "t103", Source: "chat", Thread: mainThread, From: "you", Topic: "Search", Text: "Follow up on tokenizer.", At: now}
		cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now)
		if len(cands) != 1 || cands[0].Name != "wk-recent" {
			t.Fatalf("got candidates = %+v, want wk-recent", cands)
		}
	})

	t.Run("out_of_window_ignored", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		sp.st.Workers["wk-stale"] = &Worker{
			Name:      "wk-stale",
			Kind:      "codex",
			Topic:     "Search",
			Session:   "sess-stale",
			Status:    workerStatusDone,
			Ended:     true,
			EndedAt:   now.Add(-routerReuseCandidateWindow - time.Minute),
			CreatedAt: now.Add(-3 * time.Hour),
		}
		trig := &Trigger{ID: "t104", Source: "chat", Thread: mainThread, From: "you", Topic: "Search", Text: "Check index.", At: now}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now); len(cands) != 0 {
			t.Fatalf("expected 0 candidates past window, got %+v", cands)
		}
	})

	t.Run("missing_session_or_unresumable_states_excluded", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		sp.st.Workers["wk-nosess"] = &Worker{
			Name: "wk-nosess", Kind: "codex", Topic: "Ops", Session: "",
			Status: workerStatusDone, Ended: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-shell"] = &Worker{
			Name: "wk-shell", Kind: "shell", Topic: "Ops", Session: "s-shell",
			Status: workerStatusDone, Ended: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-running"] = &Worker{
			Name: "wk-running", Kind: "codex", Topic: "Ops", Session: "s-run",
			Status: workerStatusWorking, Ended: false,
		}
		sp.st.Workers["wk-hibernating"] = &Worker{
			Name: "wk-hibernating", Kind: "codex", Topic: "Ops", Session: "s-hib",
			Status: workerStatusDone, Ended: true, Hibernating: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-failed"] = &Worker{
			Name: "wk-failed", Kind: "codex", Topic: "Ops", Session: "s-fail",
			Status: workerStatusFailed, Ended: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-error"] = &Worker{
			Name: "wk-error", Kind: "codex", Topic: "Ops", Session: "s-err",
			Status: workerStatusError, Ended: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-crashed"] = &Worker{
			Name: "wk-crashed", Kind: "codex", Topic: "Ops", Session: "s-crash",
			Status: workerStatusGone, Ended: true, Stopped: false, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-aborted"] = &Worker{
			Name: "wk-aborted", Kind: "codex", Topic: "Ops", Session: "s-abort",
			Status: workerStatusGone, Ended: true, Stopped: true, Aborted: true, EndedAt: now.Add(-5 * time.Minute),
		}
		sp.st.Workers["wk-startup-failed"] = &Worker{
			Name: "wk-startup-failed", Kind: "codex", Topic: "Ops", Session: "s-sf",
			Status: workerStatusIdle, Ended: true, StartupFailed: true, EndedAt: now.Add(-5 * time.Minute),
		}
		trig := &Trigger{ID: "t105", Source: "chat", Thread: mainThread, From: "you", Topic: "Ops", Text: "Run check.", At: now}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now); len(cands) != 0 {
			t.Fatalf("expected 0 candidates for unresumable workers, got %+v", cands)
		}
	})

	t.Run("timer_triggers_and_timer_originated_workers_excluded", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		dispatchedAt := now.Add(-20 * time.Minute)
		sp.st.Timers = []*Timer{
			{
				ID:    "tm1",
				Topic: "Nightly QA",
				Runs: []TimerRun{
					{
						TriggerID: "t90",
						FiredAt:   dispatchedAt.Add(-time.Minute),
						EndedAt:   &dispatchedAt,
						Status:    timerRunStatusDispatched,
						Worker:    "wk-patrol",
					},
				},
			},
		}
		sp.st.Workers["wk-patrol"] = &Worker{
			Name:      "wk-patrol",
			Kind:      "codex",
			Topic:     "Nightly QA",
			Session:   "sess-patrol",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: dispatchedAt,
			EndedAt:   now.Add(-10 * time.Minute),
		}
		sp.st.Workers["wk-by-timer"] = &Worker{
			Name:      "wk-by-timer",
			Kind:      "codex",
			CreatedBy: "timer:tm2",
			Topic:     "Nightly QA",
			Session:   "sess-patrol-2",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: now.Add(-18 * time.Minute),
			EndedAt:   now.Add(-8 * time.Minute),
		}

		// Human message on Nightly QA must NOT surface timer-originated workers.
		humanTrig := &Trigger{ID: "t106", Source: "chat", Thread: mainThread, From: "you", Topic: "Nightly QA", Text: "Investigate flaky test.", At: now}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{humanTrig}, now); len(cands) != 0 {
			t.Fatalf("timer-originated workers must be excluded, got %+v", cands)
		}

		// A normal human-created worker on the same topic IS surfaced for human triggers,
		// but NOT for inbound timer triggers.
		sp.st.Workers["wk-human"] = &Worker{
			Name:      "wk-human",
			Kind:      "codex",
			CreatedBy: routerName,
			Topic:     "Nightly QA",
			Session:   "sess-human",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: now.Add(-15 * time.Minute),
			EndedAt:   now.Add(-5 * time.Minute),
		}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{humanTrig}, now); len(cands) != 1 || cands[0].Name != "wk-human" {
			t.Fatalf("human trigger should select wk-human, got %+v", cands)
		}
		timerTrig := &Trigger{ID: "t107", Source: "timer", Thread: mainThread, From: "tm1", Ref: "tm1", Topic: "Nightly QA", Text: "Hourly patrol", At: now}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{timerTrig}, now); len(cands) != 0 {
			t.Fatalf("timer trigger must inject 0 candidates, got %+v", cands)
		}

		// Builtin routine timer-dispatched worker and builtin routine trigger are also excluded.
		builtinAt := now.Add(-12 * time.Minute)
		sp.st.BuiltinTimers[routineMorningWeekly] = &Timer{
			ID: "builtin:" + routineMorningWeekly,
			Runs: []TimerRun{
				{
					TriggerID: "t91",
					FiredAt:   builtinAt.Add(-time.Minute),
					EndedAt:   &builtinAt,
					Status:    timerRunStatusDispatched,
					Worker:    "wk-builtin",
				},
			},
		}
		sp.st.Workers["wk-builtin"] = &Worker{
			Name:      "wk-builtin",
			Kind:      "codex",
			CreatedBy: routerName,
			Topic:     "Daily Brief",
			Session:   "sess-builtin",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: builtinAt,
			EndedAt:   now.Add(-4 * time.Minute),
		}
		briefHuman := &Trigger{ID: "t109", Source: "chat", Thread: mainThread, From: "you", Topic: "Daily Brief", Text: "Add weekly chart.", At: now}
		if cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{briefHuman}, now); len(cands) != 0 {
			t.Fatalf("builtin timer worker must be excluded, got %+v", cands)
		}
	})

	t.Run("recycled_worker_name_not_excluded_by_old_timer_run", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		yesterday := now.Add(-24 * time.Hour)
		sp.st.Timers = []*Timer{
			{
				ID: "tm-old",
				Runs: []TimerRun{
					{
						TriggerID: "t10",
						FiredAt:   yesterday.Add(-time.Minute),
						EndedAt:   &yesterday,
						Status:    timerRunStatusDispatched,
						Worker:    "codex-1",
					},
				},
			},
		}
		sp.st.Workers["codex-1"] = &Worker{
			Name:      "codex-1",
			Kind:      "codex",
			CreatedBy: routerName,
			Topic:     "UI Polish",
			Session:   "sess-fresh",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: now.Add(-30 * time.Minute),
			EndedAt:   now.Add(-10 * time.Minute),
		}
		trig := &Trigger{ID: "t108", Source: "chat", Thread: mainThread, From: "you", Topic: "UI Polish", Text: "Tweak button padding.", At: now}
		cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now)
		if len(cands) != 1 || cands[0].Name != "codex-1" {
			t.Fatalf("recycled human worker should not be excluded by yesterday's timer run, got %+v", cands)
		}
	})

	t.Run("batch_dedup_topic_inheritance_and_worker_self_exclusion", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		sp.st.Entries = []*Entry{
			{ID: "e1", Role: "user", Thread: mainThread, Topic: "Cache Layer", Text: "Initial ask", At: now.Add(-40 * time.Minute)},
			{ID: "e2", Role: "user", Thread: mainThread, Re: &Quote{Entry: "e1"}, Text: "Follow up without explicit trigger topic", At: now},
		}
		sp.st.Workers["wk-cache"] = &Worker{
			Name:        "wk-cache",
			Kind:        "codex",
			OriginEntry: "e1",
			Session:     "sess-cache",
			Status:      workerStatusDone,
			Ended:       true,
			CreatedAt:   now.Add(-35 * time.Minute),
			EndedAt:     now.Add(-8 * time.Minute),
		}

		// Two chat messages on the same topic in one batch -> at most 1 candidate line, on the last trigger.
		t1 := &Trigger{ID: "t201", Source: "chat", Thread: mainThread, From: "you", Topic: "Cache Layer", Text: "Part 1", At: now.Add(-2 * time.Second)}
		t2 := &Trigger{ID: "t202", Source: "chat", Thread: mainThread, From: "you", Entry: "e2", Text: "Part 2", At: now}
		cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{t1, t2}, now)
		if len(cands) != 1 {
			t.Fatalf("same-topic batch should emit 1 deduplicated candidate, got %+v", cands)
		}
		if _, ok := cands[1]; !ok {
			t.Fatalf("deduplicated candidate should attach to last trigger index 1, got %+v", cands)
		}

		// Worker's own report must not self-suggest the same worker.
		wkRep := &Trigger{ID: "t203", Source: "worker", Thread: mainThread, From: "wk-cache", Ref: "wk-cache", Topic: "Cache Layer", Text: "report from wk-cache", At: now}
		if selfCands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{wkRep}, now); len(selfCands) != 0 {
			t.Fatalf("worker report must not self-suggest same worker, got %+v", selfCands)
		}
	})

	t.Run("zero_match_and_no_topic_inject_zero_bytes", func(t *testing.T) {
		t.Parallel()
		sp, _ := newTestSuper(t)
		sp.st.Workers["wk-other"] = &Worker{
			Name:      "wk-other",
			Kind:      "codex",
			Topic:     "Other Topic",
			Session:   "sess-other",
			Status:    workerStatusDone,
			Ended:     true,
			CreatedAt: now.Add(-20 * time.Minute),
			EndedAt:   now.Add(-5 * time.Minute),
		}
		for _, trig := range []*Trigger{
			{ID: "t301", Source: "chat", Thread: mainThread, From: "you", Topic: "", Text: "Quick question without topic", At: now},
			{ID: "t302", Source: "chat", Thread: mainThread, From: "you", Topic: "New Topic", Text: "Brand new topic", At: now},
			{ID: "t303", Source: "webhook:ci", Thread: mainThread, Topic: "Other Topic", Action: "candidate", Text: "Passive webhook", At: now},
		} {
			cands := sp.snapshotRouterReuseCandidatesLocked([]*Trigger{trig}, now)
			if len(cands) != 0 {
				t.Fatalf("trigger %s expected 0 candidates, got %+v", trig.ID, cands)
			}
			base := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
			withHints := formatDeliverPromptWithHints(routerName, false, "", 200, "calico", []*Trigger{trig}, routerMeter{}, false, cands)
			if withHints != base {
				t.Fatalf("zero-match prompt mutated bytes:\nbase:\n%s\ngot:\n%s", base, withHints)
			}
		}
	})
	t.Run("remote_machine_tag_formatted_compactly", func(t *testing.T) {
		t.Parallel()
		line := formatRouterReuseCandidate(routerReuseCandidate{
			Name:    "wk-remote",
			Kind:    "codex",
			Model:   "gpt-5.4",
			Machine: "build-node",
			Cwd:     "/srv/repos/app",
			Age:     25 * time.Minute,
		})
		want := "[hibernated worker on this topic: wk-remote · codex/gpt-5.4 @build-node · /srv/repos/app · 25m ago]"
		if line != want {
			t.Fatalf("remote candidate format = %q, want %q", line, want)
		}
	})
}

func TestRouterReuseCandidateDeliveryIntegrationAndScreenDetectors(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ ", false)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	sp.nowFn = func() time.Time { return now }
	sp.st.Workers["impl-api"] = &Worker{
		Name:       "impl-api",
		Label:      "API pagination",
		Kind:       "agy",
		Model:      "gemini-pro",
		Cwd:        sp.s.home + "/projects/service",
		Topic:      "API Pagination",
		Session:    "conv-api-1",
		Status:     workerStatusDone,
		Ended:      true,
		CreatedAt:  now.Add(-30 * time.Minute),
		EndedAt:    now.Add(-10 * time.Minute),
		ReportAt:   now.Add(-11 * time.Minute),
		LastReport: "Added cursor pagination to /v1/items; tests pass.",
	}
	sp.mu.Unlock()

	live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true}

	// 1. Matching topic event receives exactly one compact candidate line at the end.
	hit := sp.Ingest("chat", mainThread, "you", "Can we also add a limit cap of 100?", "", "", "")
	sp.mu.Lock()
	hit.Topic = "API Pagination"
	sp.mu.Unlock()
	sp.deliverWithLive(ctx, routerName, []*Trigger{hit}, &live, false)

	// 2. Unmatched topic event receives zero candidate bytes.
	sp.mu.Lock()
	sp.routerPendingAck = nil
	sp.mu.Unlock()
	miss := sp.Ingest("chat", mainThread, "you", "Unrelated topic ping.", "", "", "")
	sp.mu.Lock()
	miss.Topic = "Docs Cleanup"
	sp.mu.Unlock()
	sp.deliverWithLive(ctx, routerName, []*Trigger{miss}, &live, false)

	prompts := mock.promptTexts()
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want 2", len(prompts))
	}
	wantHint := "  [hibernated worker on this topic: impl-api (API pagination) · agy/gemini-pro · ~/projects/service · 10m ago · last: Added cursor pagination to /v1/items; tests pass.]\n"
	if !strings.HasSuffix(prompts[0], wantHint) {
		t.Fatalf("delivered prompt missing expected trailing candidate line:\nwant suffix: %q\ngot:\n%s", wantHint, prompts[0])
	}
	if strings.Contains(prompts[1], "[hibernated worker on this topic:") {
		t.Fatalf("unmatched topic prompt must inject 0 candidate bytes:\n%s", prompts[1])
	}

	// Verify router delivery header parsers & screen detectors stay clean.
	if !routerUserHasDeliveryHeaders(prompts[0], []string{hit.ID}) {
		t.Fatalf("routerUserHasDeliveryHeaders rejected prompt with candidate line:\n%s", prompts[0])
	}
	if !calicoSession(firstLine(prompts[0])) {
		t.Fatalf("calicoSession rejected prompt header %q", firstLine(prompts[0]))
	}
	rendered := "❯ " + strings.TrimRight(prompts[0], "\n") + "\n❯ \n"
	if wall, hasWall, errMsg := inspectRouterScreen(rendered, []string{prompts[0]}); hasWall || errMsg != "" {
		t.Fatalf("inspectRouterScreen false-positived on candidate prompt: hasWall=%v wall=%+v err=%q", hasWall, wall, errMsg)
	}
}

// A worker's report tells the assistant when that worker needs no stop: it
// hibernates by itself, or has. One that stays, or reports trouble, has no tag.
func TestWorkerReportHeaderSaysOneShotState(t *testing.T) {
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ ", false)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	live := liveAgent{Name: routerName, Pane: mock.pane.paneID, Kind: "claude", Status: "idle", Ready: true}
	for _, tc := range []struct {
		name, text string
		done       bool
		set        func(*Worker)
		want       string
	}{
		{"plain", "all good", false, func(*Worker) {}, ""},
		{"done", "all good", true, func(*Worker) {}, " · oneshot(auto-hibernating) · 12:00\n"},
		{"done-kept", "all good", true, func(w *Worker) { w.Keep = true }, ""},
		{"done-stopped", "all good", true, func(w *Worker) { w.Stopped = true }, ""},
		{"done-failed", "all good", true, func(w *Worker) { w.Status = workerStatusError }, ""},
		{"done-again", "all good", true, func(w *Worker) { w.ReportAt = now.Add(time.Minute) }, ""},
		{"oneshot-at-work", "halfway", false, func(w *Worker) { w.OneShot = true }, ""},
		{"oneshot-going", "all good", false, func(w *Worker) { w.OneShot, w.Hibernating = true, true }, " · oneshot(auto-hibernating) · 12:00\n"},
		{"oneshot-gone", "all good", false, func(w *Worker) { w.OneShot, w.Ended = true, true }, " · oneshot(hibernated) · 12:00\n"},
		{"blocked", "BLOCKED: no access", true, func(w *Worker) { w.OneShot = true }, ""},
	} {
		sp.mu.Lock()
		sp.nowFn = func() time.Time { return now }
		sp.installWorkerGenerationLocked(&Worker{Name: tc.name, Kind: "claude", Cwd: sp.dir, Thread: mainThread, Session: "s-" + tc.name,
			Status: workerStatusWorking, CreatedAt: now.Add(-time.Minute)})
		sp.mu.Unlock()
		if err := sp.reportWorkerWithOpts(tc.name, "", tc.text, tc.done); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		tc.set(sp.st.Workers[tc.name])
		report := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.routerPendingAck = nil
		sp.mu.Unlock()
		sent := len(mock.promptTexts())
		sp.deliverWithLive(context.Background(), routerName, []*Trigger{report}, &live, false)
		prompts := mock.promptTexts()
		if len(prompts) != sent+1 {
			t.Fatalf("%s: %d prompts, want %d", tc.name, len(prompts), sent+1)
		}
		got := prompts[sent]
		if tc.want == "" && strings.Contains(got, "oneshot(") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: header of\n%s\nwant %q", tc.name, got, tc.want)
		}
		if !routerUserHasDeliveryHeaders(got, []string{report.ID}) {
			t.Errorf("%s: the delivery is not recognised:\n%s", tc.name, got)
		}
		if report.Meta[triggerMetaOneShotState] != "" {
			t.Errorf("%s: the state was kept on the report", tc.name)
		}
	}
}
