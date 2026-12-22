package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func callSuperStop(t *testing.T, srv *Server, worker string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"worker": worker})
	req := httptest.NewRequest(http.MethodPost, "/api/super/stop", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.superStop(rec, req)
	return rec
}

func TestStopWorkerFailedSuppressesRecoveryAndFalseAlert(t *testing.T) {
	t.Parallel()
	// Simulate a failed Antigravity worker whose bare shell pane is still reported
	// by herdr (agent=nil, status=unknown) even after workspace.close fails/lags.
	node := &gcMockNode{
		panes: []gcMockPane{
			{
				name:   "wk-failed",
				paneID: "w10:p1",
				wsID:   "w10",
				kind:   "", // agent died, bare shell left
				status: "unknown",
				cwd:    "/tmp/work",
				screen: "Error: antigravity exited unexpectedly\n$ ",
			},
		},
		onClose: func(wsID string) (bool, error) {
			// Simulate workspace.close succeeding while herdr lags/restores the pane.
			return false, nil
		},
	}
	srv, sp := newWorkerGCTestEnv(t, node, nil)
	old := time.Now().Add(-5 * time.Minute)

	sp.mu.Lock()
	sp.st.Settings.Paused = true
	sp.st.Workers["wk-failed"] = &Worker{
		Name:          "wk-failed",
		Kind:          "antigravity",
		Cwd:           "/tmp/work",
		Task:          "investigate issue",
		Thread:        mainThread,
		PaneID:        "w10:p1",
		WorkspaceID:   "w10",
		CreatedBy:     routerName,
		CreatedAt:     old,
		Status:        "failed",
		Ended:         true,
		StartupFailed: true,
	}
	sp.threadLocked(mainThread).Subscribers = append(sp.threadLocked(mainThread).Subscribers, "wk-failed")
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{
		ID:      "t-queued",
		Source:  "system",
		Thread:  mainThread,
		Text:    "follow up",
		Status:  "queued",
		Targets: []string{"wk-failed"},
	})
	sp.gc.recentCloseTTL = -1 // disable short in-memory TTL to prove Stopped + cleared PaneID hold permanently
	sp.mu.Unlock()

	rec := callSuperStop(t, srv, "wk-failed")
	if rec.Code != 200 {
		t.Fatalf("superStop status = %d, body = %s", rec.Code, rec.Body.String())
	}

	sp.mu.Lock()
	wk := sp.st.Workers["wk-failed"]
	if !wk.Stopped || !wk.Ended || wk.Status != "gone" || wk.PaneID != "" || wk.WorkspaceID != "" || wk.StartupFailed {
		sp.mu.Unlock()
		t.Fatalf("after stop: worker = %+v", wk)
	}
	if sp.st.Triggers[0].Status != "ignored" {
		sp.mu.Unlock()
		t.Fatalf("queued trigger should be ignored after stop, got %+v", sp.st.Triggers[0])
	}
	sp.mu.Unlock()

	// Run multiple ticks with the dead shell pane still visible in herdr and age noAgent past 30s.
	for i := 0; i < 3; i++ {
		sp.tick(context.Background())
		sp.mu.Lock()
		if _, hasNoAgent := sp.noAgent["wk-failed"]; hasNoAgent {
			sp.noAgent["wk-failed"] = time.Now().Add(-2 * time.Minute)
		}
		sp.mu.Unlock()
	}

	// Verify zero "is back" / "isn't running in its pane" triggers or error entries.
	sp.mu.Lock()
	for _, tr := range sp.st.Triggers {
		if strings.Contains(tr.Text, "is back") || strings.Contains(tr.Text, "isn't running in its pane") {
			sp.mu.Unlock()
			t.Fatalf("unexpected recovery/failure trigger after stop: %+v", tr)
		}
	}
	var stopEvents int
	for _, e := range sp.st.Entries {
		if e.Tone == "error" || strings.Contains(e.Text, "回来了") || strings.Contains(e.Text, "没有跑起来") {
			sp.mu.Unlock()
			t.Fatalf("unexpected recovery/error entry after stop: %+v", e)
		}
		if e.Ref == "wk-failed" && strings.Contains(e.Text, "已停止") {
			stopEvents++
		}
	}
	if stopEvents != 1 {
		sp.mu.Unlock()
		t.Fatalf("expected 1 stop event, got %d", stopEvents)
	}
	sp.mu.Unlock()

	// Repeat stop must be idempotent (no duplicate stop event).
	if rec2 := callSuperStop(t, srv, "wk-failed"); rec2.Code != 200 {
		t.Fatalf("repeat superStop status = %d", rec2.Code)
	}
	sp.mu.Lock()
	stopEvents = 0
	for _, e := range sp.st.Entries {
		if e.Ref == "wk-failed" && strings.Contains(e.Text, "已停止") {
			stopEvents++
		}
	}
	sp.mu.Unlock()
	if stopEvents != 1 {
		t.Fatalf("repeat stop should not duplicate event, got %d", stopEvents)
	}

	// Persist to SQLite and reload a fresh Super (simulating Hub restart with empty in-memory maps).
	sp.flush()
	reloaded, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatalf("loadState failed: %v", err)
	}
	sp2 := &Super{
		s:    srv,
		db:   sp.db,
		dir:  sp.dir,
		bin:  "calico",
		st:   reloaded,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
			gc: workerGCState{
				startedAt:      time.Now().Add(-10 * time.Minute),
				recentCloseTTL: -1,
			},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	sp2.tick(context.Background())
	sp2.mu.Lock()
	wk2 := sp2.st.Workers["wk-failed"]
	if wk2 == nil || !wk2.Stopped || !wk2.Ended || wk2.Status != "gone" {
		sp2.mu.Unlock()
		t.Fatalf("after reload + tick: worker = %+v", wk2)
	}
	for _, tr := range sp2.st.Triggers {
		if strings.Contains(tr.Text, "is back") || strings.Contains(tr.Text, "isn't running in its pane") {
			sp2.mu.Unlock()
			t.Fatalf("unexpected trigger after reload + tick: %+v", tr)
		}
	}
	sp2.mu.Unlock()
}

func TestStopWorkerDoneWaitingAndRaces(t *testing.T) {
	t.Parallel()
	node := &gcMockNode{
		panes: []gcMockPane{
			{name: "wk-done", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "done", cwd: "/tmp/a"},
			{name: "wk-wait", paneID: "w2:p1", wsID: "w2", kind: "codex", status: "waiting", cwd: "/tmp/b"},
			{name: "wk-unstopped", paneID: "w3:p1", wsID: "w3", kind: "claude", status: "idle", cwd: "/tmp/c"},
		},
		onClose: func(wsID string) (bool, error) {
			// Leave pane visible for wk-done / wk-wait to test strict suppression even on close failure.
			return false, nil
		},
	}
	srv, sp := newWorkerGCTestEnv(t, node, nil)
	old := time.Now().Add(-2 * time.Minute)

	sp.mu.Lock()
	sp.st.Settings.Paused = true
	sp.gc.recentCloseTTL = -1
	sp.st.Workers["wk-done"] = &Worker{
		Name: "wk-done", Kind: "claude", Cwd: "/tmp/a", Thread: mainThread,
		PaneID: "w1:p1", WorkspaceID: "w1", CreatedBy: routerName, CreatedAt: old,
		Status: "done", Ended: false,
	}
	sp.st.Workers["wk-wait"] = &Worker{
		Name: "wk-wait", Kind: "codex", Cwd: "/tmp/b", Thread: mainThread,
		PaneID: "w2:p1", WorkspaceID: "w2", CreatedBy: routerName, CreatedAt: old,
		Status: "waiting", Ended: false,
	}
	// Control: an UNSTOPPED worker that disappeared due to herdr restart must still recover cleanly.
	sp.st.Workers["wk-unstopped"] = &Worker{
		Name: "wk-unstopped", Kind: "claude", Cwd: "/tmp/c", Thread: mainThread,
		PaneID: "w3:p1", WorkspaceID: "w3", CreatedBy: routerName, CreatedAt: old,
		Status: "gone", Ended: true, Stopped: false,
	}
	sp.mu.Unlock()

	for _, name := range []string{"wk-done", "wk-wait"} {
		if rec := callSuperStop(t, srv, name); rec.Code != 200 {
			t.Fatalf("stop %s status = %d", name, rec.Code)
		}
	}

	// Simulate in-flight workerDead / workerSettled completing right after stop.
	sp.mu.Lock()
	wDone := sp.st.Workers["wk-done"]
	wWait := sp.st.Workers["wk-wait"]
	sp.mu.Unlock()
	sp.workerDead(context.Background(), sp.testWorkerObservation(wDone).workerRef)
	sp.testSettleWorker(context.Background(), wWait, true, "blocked", false)
	sp.testSettleWorker(context.Background(), wWait, false, "idle", false)

	// Run tick: wk-done and wk-wait must stay stopped/gone, while wk-unstopped recovers.
	sp.tick(context.Background())

	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, name := range []string{"wk-done", "wk-wait"} {
		w := sp.st.Workers[name]
		if !w.Stopped || !w.Ended || w.Status != "gone" || w.PaneID != "" {
			t.Fatalf("%s drifted after stop+tick: %+v", name, w)
		}
	}
	if w := sp.st.Workers["wk-unstopped"]; w.Ended || w.Status != "idle" {
		t.Fatalf("control unstopped worker should recover on herdr pane restore, got %+v", w)
	}
	var recoveredUnstopped bool
	for _, tr := range sp.st.Triggers {
		if tr.From == "wk-done" || tr.From == "wk-wait" {
			t.Fatalf("stopped worker %s emitted unexpected trigger: %+v", tr.From, tr)
		}
		if tr.From == "wk-unstopped" && strings.Contains(tr.Text, "is back: herdr restored its pane") {
			recoveredUnstopped = true
		}
	}
	if !recoveredUnstopped {
		t.Fatalf("expected unstopped worker recovery trigger, got %+v", sp.st.Triggers)
	}
	for _, e := range sp.st.Entries {
		if (e.Ref == "wk-done" || e.Ref == "wk-wait") && (e.Tone == "error" || e.Tone == "blocked" || strings.Contains(e.Text, "回来了")) {
			t.Fatalf("stopped worker emitted unexpected entry: %+v", e)
		}
	}
}

func TestSuperStopCloseErrorPreservesTrackingAndAllowsRetry(t *testing.T) {
	t.Parallel()
	t.Run("herdr_error_preserves_tracking_then_retry_succeeds", func(t *testing.T) {
		t.Parallel()
		failClose := true
		node := &gcMockNode{
			panes: []gcMockPane{
				{name: "wk-codex", paneID: "w20:p1", wsID: "w20", kind: "codex", status: "done", cwd: "/tmp/codex"},
			},
			onClose: func(wsID string) (bool, error) {
				if failClose {
					return false, &HerdrError{Code: "busy", Message: "workspace busy"}
				}
				return true, nil
			},
		}
		srv, sp := newWorkerGCTestEnv(t, node, nil)
		old := time.Now().Add(-5 * time.Minute)
		sp.mu.Lock()
		sp.st.Settings.Paused = true
		sp.st.Workers["wk-codex"] = &Worker{
			Name: "wk-codex", Kind: "codex", Cwd: "/tmp/codex", Thread: mainThread,
			PaneID: "w20:p1", WorkspaceID: "w20", WorkspaceHistory: []string{"w19", "w20"},
			Session: "sess-codex-1", CreatedBy: routerName, CreatedAt: old,
			Status: "done", Ended: false,
		}
		sp.threadLocked(mainThread).Subscribers = append(sp.threadLocked(mainThread).Subscribers, "wk-codex")
		sp.mu.Unlock()

		rec := callSuperStop(t, srv, "wk-codex")
		if rec.Code != http.StatusConflict {
			t.Fatalf("superStop on busy workspace.close status = %d, want 409; body = %s", rec.Code, rec.Body.String())
		}
		var errResp struct {
			Error            string   `json:"error"`
			FailedWorkspaces []string `json:"failed_workspaces"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("unmarshal error response: %v", err)
		}
		if !strings.Contains(errResp.Error, "workspace busy") {
			t.Fatalf("unexpected error message: %q", errResp.Error)
		}
		if len(errResp.FailedWorkspaces) == 0 {
			t.Fatalf("expected non-empty failed_workspaces, got %+v", errResp)
		}

		sp.mu.Lock()
		wk := sp.st.Workers["wk-codex"]
		if wk.Stopped || wk.Ended || !wk.EndedAt.IsZero() || wk.Status != "done" || wk.WorkspaceID != "w20" || wk.PaneID != "w20:p1" || wk.IdleSince == nil {
			sp.mu.Unlock()
			t.Fatalf("failed close must preserve tracking info & non-stopped state, got %+v", wk)
		}
		if len(wk.WorkspaceHistory) == 0 {
			sp.mu.Unlock()
			t.Fatalf("failed close must retain WorkspaceHistory for retry, got %+v", wk)
		}
		for _, e := range sp.st.Entries {
			if e.Ref == "wk-codex" && strings.Contains(e.Text, "已停止") {
				sp.mu.Unlock()
				t.Fatalf("failed close must not emit stopped event: %+v", e)
			}
		}
		sp.mu.Unlock()

		// Retry once workspace.close recovers: must cleanly close, clear tracking, and emit 1 stop event.
		failClose = false
		rec2 := callSuperStop(t, srv, "wk-codex")
		if rec2.Code != http.StatusOK {
			t.Fatalf("retry superStop status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
		}
		sp.mu.Lock()
		wk2 := sp.st.Workers["wk-codex"]
		if !wk2.Stopped || !wk2.Ended || wk2.EndedAt.IsZero() || wk2.Status != "gone" || wk2.PaneID != "" || wk2.WorkspaceID != "" || len(wk2.WorkspaceHistory) != 0 {
			sp.mu.Unlock()
			t.Fatalf("after successful retry: worker = %+v", wk2)
		}
		stopEvents := 0
		for _, e := range sp.st.Entries {
			if e.Ref == "wk-codex" && strings.Contains(e.Text, "已停止") {
				stopEvents++
			}
		}
		sp.mu.Unlock()
		if stopEvents != 1 {
			t.Fatalf("expected 1 stop event after retry, got %d", stopEvents)
		}
	})

	t.Run("transport_error_returns_502_and_not_found_succeeds_on_retry", func(t *testing.T) {
		t.Parallel()
		phase := 0
		node := &gcMockNode{
			panes: []gcMockPane{
				{name: "wk-net", paneID: "w21:p1", wsID: "w21", kind: "claude", status: "idle", cwd: "/tmp/net"},
			},
			onClose: func(wsID string) (bool, error) {
				if phase == 0 {
					return false, context.DeadlineExceeded
				}
				return true, &HerdrError{Code: "not_found", Message: "workspace not found"}
			},
		}
		srv, sp := newWorkerGCTestEnv(t, node, nil)
		old := time.Now().Add(-5 * time.Minute)
		sp.mu.Lock()
		sp.st.Settings.Paused = true
		sp.st.Workers["wk-net"] = &Worker{
			Name: "wk-net", Kind: "claude", Cwd: "/tmp/net", Thread: mainThread,
			PaneID: "w21:p1", WorkspaceID: "w21", CreatedBy: routerName, CreatedAt: old,
			Status: "idle", Ended: false,
		}
		sp.mu.Unlock()

		rec := callSuperStop(t, srv, "wk-net")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("superStop on transport error status = %d, want 502; body = %s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		wk := sp.st.Workers["wk-net"]
		if wk.Stopped || wk.Ended || wk.WorkspaceID != "w21" || wk.PaneID != "w21:p1" {
			sp.mu.Unlock()
			t.Fatalf("transport error must keep WorkspaceID/PaneID intact: %+v", wk)
		}
		sp.mu.Unlock()

		// not_found on retry means workspace is already gone -> must succeed with 200 and clear tracking.
		phase = 1
		rec2 := callSuperStop(t, srv, "wk-net")
		if rec2.Code != http.StatusOK {
			t.Fatalf("superStop on not_found status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
		}
		sp.mu.Lock()
		wk2 := sp.st.Workers["wk-net"]
		if !wk2.Stopped || !wk2.Ended || wk2.Status != "gone" || wk2.WorkspaceID != "" || wk2.PaneID != "" {
			sp.mu.Unlock()
			t.Fatalf("after not_found stop: worker = %+v", wk2)
		}
		sp.mu.Unlock()
	})
}

func TestSuperStopCloseErrorAllowsGCFallback(t *testing.T) {
	t.Parallel()
	failClose := true
	node := &gcMockNode{
		panes: []gcMockPane{
			{name: "wk-gc-fb", paneID: "w22:p1", wsID: "w22", kind: "codex", status: "done", cwd: "/tmp/gcf"},
		},
		onClose: func(wsID string) (bool, error) {
			if failClose {
				return false, &HerdrError{Code: "busy", Message: "temporary lock"}
			}
			return true, nil
		},
	}
	srv, sp := newWorkerGCTestEnv(t, node, nil)
	old := time.Now().Add(-3 * time.Hour)
	idleAt := time.Now().Add(-150 * time.Minute)
	sp.mu.Lock()
	sp.st.Settings.Paused = false
	sp.st.Workers["wk-gc-fb"] = &Worker{
		Name: "wk-gc-fb", Kind: "codex", Cwd: "/tmp/gcf", Thread: mainThread,
		PaneID: "w22:p1", WorkspaceID: "w22", Session: "sess-gcf-1",
		CreatedBy: routerName, CreatedAt: old, IdleSince: &idleAt,
		Status: "done", Ended: false,
	}
	sp.gc.startedAt = old
	sp.gc.gracePeriod = -1
	sp.gc.activityCooldown = -1
	sp.mu.Unlock()

	rec := callSuperStop(t, srv, "wk-gc-fb")
	if rec.Code != http.StatusConflict {
		t.Fatalf("first superStop status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}

	// Once herdr recovers, idle worker GC must still be able to reclaim the preserved workspace.
	failClose = false
	live := map[string]liveAgent{
		"wk-gc-fb": {Name: "wk-gc-fb", Pane: "w22:p1", Status: "done", Kind: "codex", Session: "sess-gcf-1"},
	}
	closed := sp.runWorkerGCSweep(context.Background(), live, map[string]bool{"": true}, time.Now())
	if closed != 1 {
		t.Fatalf("runWorkerGCSweep closed = %d, want 1 (GC fallback must reclaim failed-stop worker)", closed)
	}
	sp.mu.Lock()
	wk := sp.st.Workers["wk-gc-fb"]
	sp.mu.Unlock()
	if !wk.Ended || wk.Hibernating {
		t.Fatalf("after GC fallback hibernation: worker = %+v", wk)
	}
}

func TestStopWorkerDistinguishesAbortedVsCompleted(t *testing.T) {
	resetHistoryForTest(t)

	node := &gcMockNode{
		panes: []gcMockPane{
			{name: "wk-reported-done", paneID: "w30:p1", wsID: "w30", kind: "codex", status: "done", cwd: "/tmp/r1"},
			{name: "wk-reported-draining", paneID: "w31:p1", wsID: "w31", kind: "codex", status: "working", cwd: "/tmp/r2"},
			{name: "wk-working-aborted", paneID: "w32:p1", wsID: "w32", kind: "codex", status: "working", cwd: "/tmp/r3"},
			{name: "wk-retrying-aborted", paneID: "w33:p1", wsID: "w33", kind: "codex", status: "retrying", cwd: "/tmp/r4"},
			{name: "wk-blocked-report", paneID: "w34:p1", wsID: "w34", kind: "codex", status: "idle", cwd: "/tmp/r5"},
			{name: "wk-followup-aborted", paneID: "w35:p1", wsID: "w35", kind: "codex", status: "working", cwd: "/tmp/r6"},
		},
	}
	srv, sp := newWorkerGCTestEnv(t, node, nil)
	stopDrainTimingsMu.Lock()
	stopDrainTimingsOverride[sp] = stopDrainTimings{
		freshWindow: 90 * time.Second,
		maxWait:     10 * time.Millisecond,
		poll:        5 * time.Millisecond,
		idleSettle:  5 * time.Millisecond,
		escSettle:   0,
	}
	stopDrainTimingsMu.Unlock()
	t.Cleanup(func() {
		stopDrainTimingsMu.Lock()
		delete(stopDrainTimingsOverride, sp)
		stopDrainTimingsMu.Unlock()
	})

	now := time.Now()
	created := now.Add(-10 * time.Minute)
	reportedAt := now.Add(-2 * time.Second)

	sp.mu.Lock()
	sp.st.Settings.Paused = true
	sp.st.Workers["wk-reported-done"] = &Worker{
		Name: "wk-reported-done", Kind: "codex", Cwd: "/tmp/r1", Thread: mainThread,
		PaneID: "w30:p1", WorkspaceID: "w30", Session: "sess-done-1",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusDone,
		LastReport: "All checks passed.", ReportAt: reportedAt,
	}
	sp.st.Workers["wk-reported-draining"] = &Worker{
		Name: "wk-reported-draining", Kind: "codex", Cwd: "/tmp/r2", Thread: mainThread,
		PaneID: "w31:p1", WorkspaceID: "w31", Session: "sess-done-2",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusWorking,
		LastReport: "Finished implementation and verified tests.", ReportAt: reportedAt,
	}
	sp.st.Workers["wk-working-aborted"] = &Worker{
		Name: "wk-working-aborted", Kind: "codex", Cwd: "/tmp/r3", Thread: mainThread,
		PaneID: "w32:p1", WorkspaceID: "w32", Session: "sess-abort-1",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusWorking,
	}
	sp.st.Workers["wk-retrying-aborted"] = &Worker{
		Name: "wk-retrying-aborted", Kind: "codex", Cwd: "/tmp/r4", Thread: mainThread,
		PaneID: "w33:p1", WorkspaceID: "w33", Session: "sess-abort-2",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusRetrying,
		LastError: "rate limit exceeded",
	}
	sp.st.Workers["wk-blocked-report"] = &Worker{
		Name: "wk-blocked-report", Kind: "codex", Cwd: "/tmp/r5", Thread: mainThread,
		PaneID: "w34:p1", WorkspaceID: "w34", Session: "sess-abort-3",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusIdle,
		LastReport: "BLOCKED: awaiting user approval", ReportAt: reportedAt,
	}
	sp.st.Workers["wk-followup-aborted"] = &Worker{
		Name: "wk-followup-aborted", Kind: "codex", Cwd: "/tmp/r6", Thread: mainThread,
		PaneID: "w35:p1", WorkspaceID: "w35", Session: "sess-abort-4",
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusWorking,
		LastReport: "Phase 1 complete.", ReportAt: now.Add(-3 * time.Minute),
	}
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{
		ID:      "t-followup",
		Source:  "router",
		Thread:  mainThread,
		At:      now.Add(-1 * time.Minute),
		Text:    "Now run phase 2",
		Status:  "delivered",
		Targets: []string{"wk-followup-aborted"},
	})
	// Failed worker (never stopped): must stay error/failed and NOT aborted.
	sp.st.Workers["wk-failed-unstopped"] = &Worker{
		Name: "wk-failed-unstopped", Kind: "codex", Cwd: "/tmp/r7", Thread: mainThread,
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusFailed,
		Ended: true, EndedAt: now.Add(-1 * time.Minute), LastError: "launch failed",
	}
	// Legacy stopped rows (pre-Aborted field) for backward compatibility.
	sp.st.Workers["wk-legacy-aborted"] = &Worker{
		Name: "wk-legacy-aborted", Kind: "codex", Cwd: "/tmp/r8", Thread: mainThread,
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusGone,
		Ended: true, EndedAt: now.Add(-1 * time.Minute), Stopped: true,
	}
	sp.st.Workers["wk-legacy-done"] = &Worker{
		Name: "wk-legacy-done", Kind: "codex", Cwd: "/tmp/r9", Thread: mainThread,
		CreatedBy: routerName, CreatedAt: created, Status: workerStatusGone,
		Ended: true, EndedAt: now.Add(-1 * time.Minute), Stopped: true,
		LastReport: "Done cleanly.", ReportAt: reportedAt,
	}
	sp.mu.Unlock()

	for _, name := range []string{
		"wk-reported-done",
		"wk-reported-draining",
		"wk-working-aborted",
		"wk-retrying-aborted",
		"wk-blocked-report",
		"wk-followup-aborted",
	} {
		if rec := callSuperStop(t, srv, name); rec.Code != http.StatusOK {
			t.Fatalf("stop %s: status=%d body=%s", name, rec.Code, rec.Body.String())
		}
	}

	// Verify stored fields, archive reasons, CLI display text, snapshot & index views.
	cases := []struct {
		name        string
		wantAborted bool
		wantReason  string
		wantText    string
		wantStatus  string
	}{
		{"wk-reported-done", false, "stopped", workerStatusGone, workerStatusGone},
		{"wk-reported-draining", false, "stopped", workerStatusGone, workerStatusGone},
		{"wk-working-aborted", true, "aborted", "stopped", workerStatusGone},
		{"wk-retrying-aborted", true, "aborted", "stopped", workerStatusGone},
		{"wk-blocked-report", true, "aborted", "stopped", workerStatusGone},
		{"wk-followup-aborted", true, "aborted", "stopped", workerStatusGone},
		{"wk-failed-unstopped", false, "", workerStatusFailed, workerStatusFailed},
		{"wk-legacy-aborted", true, "", "stopped", workerStatusGone},
		{"wk-legacy-done", false, "", workerStatusGone, workerStatusGone},
	}

	view := srv.superStateWithOpts(context.Background(), superStateOpts{allWorkers: true})
	viewByName := make(map[string]*Worker, len(view.Workers))
	for _, w := range view.Workers {
		viewByName[w.Name] = w
	}

	for _, tc := range cases {
		sp.mu.Lock()
		w := sp.st.Workers[tc.name]
		gotAborted := isWorkerAborted(w)
		gotText := workerDisplayStatusText(w)
		idx := endedWorkerIndexEntry(w)
		sp.mu.Unlock()

		if gotAborted != tc.wantAborted {
			t.Errorf("%s: isWorkerAborted = %v, want %v (stopped=%v aborted=%v status=%q reportAt=%v)",
				tc.name, gotAborted, tc.wantAborted, w.Stopped, w.Aborted, w.Status, w.ReportAt)
		}
		if gotText != tc.wantText {
			t.Errorf("%s: workerDisplayStatusText = %q, want %q", tc.name, gotText, tc.wantText)
		}
		if idx.Aborted != tc.wantAborted {
			t.Errorf("%s: endedWorkerIndexEntry.Aborted = %v, want %v", tc.name, idx.Aborted, tc.wantAborted)
		}
		vw := viewByName[tc.name]
		if vw == nil {
			t.Fatalf("%s missing from superView.Workers", tc.name)
		}
		if vw.Status != tc.wantStatus || vw.Aborted != tc.wantAborted {
			t.Errorf("%s: superView worker = (status=%q aborted=%v), want (status=%q aborted=%v)",
				tc.name, vw.Status, vw.Aborted, tc.wantStatus, tc.wantAborted)
		}
		if tc.wantReason != "" {
			arch := srv.findEndedByName(tc.name)
			if arch == nil {
				t.Errorf("%s: expected archived session, got nil", tc.name)
			} else if arch.Reason != tc.wantReason {
				t.Errorf("%s: archived Reason = %q, want %q", tc.name, arch.Reason, tc.wantReason)
			}
		}
	}

	// Verify FSM invariant rejects Aborted=true without Stopped=true.
	if errs := workerFieldViolations(&Worker{Name: "bad", Status: workerStatusGone, Ended: true, EndedAt: now, Stopped: false, Aborted: true}, ""); len(errs) == 0 {
		t.Fatal("workerFieldViolations must reject Aborted=true with Stopped=false")
	}
}
