package calico

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (sp *Super) testWorkerObservation(w *Worker) workerObservation {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.observeWorkerLocked(w)
}

func (sp *Super) testSettleWorker(ctx context.Context, w *Worker, blocked bool, status string, errorOnly bool) {
	sp.workerSettled(ctx, tickFinishedWorker{
		worker: sp.testWorkerObservation(w), blocked: blocked, settledStatus: status,
		errorOnly: errorOnly,
	})
}

func waitForWorkerBarrier(t *testing.T, ctx context.Context, ch <-chan struct{}, step string) {
	t.Helper()
	select {
	case <-ch:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", step, ctx.Err())
	}
}

func TestWorkerSettlementDiscardsStaleSnapshot(t *testing.T) {
	for _, change := range []string{"stop", "failed_stop", "respawn", "pane", "session", "turn", "before_execution"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			now := time.Now()
			w := &Worker{
				Name: "worker", Kind: "claude", Thread: mainThread,
				PaneID: "w1:p1", WorkspaceID: "w1", Session: "original",
				CreatedAt: now.Add(-time.Minute), Status: workerStatusWorking,
			}
			entered, release, settled := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var readOnce sync.Once
			node := &raceTestMockNode{
				panes: []gcMockPane{{name: w.Name, paneID: w.PaneID, wsID: w.WorkspaceID, kind: w.Kind, status: "blocked"}},
				onCall: func(method string, params map[string]any) (any, error, bool) {
					if method == "pane.read" && params["source"] == "detection" {
						readOnce.Do(func() { close(entered) })
						select {
						case <-release:
						case <-ctx.Done():
						}
						return map[string]any{"read": map[string]any{"text": "Please sign in to Claude Code\nRun /login to continue"}}, nil, true
					}
					if method == "workspace.close" && change == "failed_stop" {
						return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
					}
					return nil, nil, false
				},
			}
			srv, sp := newRaceTestEnv(t, node)
			srv.sup = sp
			setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
			sp.mu.Lock()
			sp.st.Settings.AskPermissions = true
			sp.authWallConfirmDelay = -1
			sp.st.Workers[w.Name] = w
			sp.workerTurnAt[w.Name] = now
			sp.mu.Unlock()
			live := map[string]liveAgent{w.Name: {Name: w.Name, Pane: w.PaneID, Kind: w.Kind, Status: workerStatusBlocked, Session: w.Session}}
			plan := sp.snapshotTickState(live, nil, map[string]bool{"": true}, true, now, now)
			if len(plan.fin) != 1 {
				t.Fatalf("settlement plan has %d entries, want 1", len(plan.fin))
			}
			runSettlement := func() {
				defer close(settled)
				sp.runWorkerTickIO(ctx, live, &plan, now)
			}
			if change != "before_execution" {
				go runSettlement()
				waitForWorkerBarrier(t, ctx, entered, "settlement screen read")
			}

			want, wantStatus := w, workerStatusBlocked
			wantPane, wantSession := "w1:p1", "original"
			switch change {
			case "stop", "failed_stop":
				code, body := srv.stopWorker(ctx, w.Name, true)
				wantCode := http.StatusOK
				if change == "stop" {
					wantStatus, wantPane = workerStatusGone, ""
				} else {
					wantCode = http.StatusConflict
				}
				if code != wantCode {
					t.Fatalf("stop status = %d (%v), want %d", code, body, wantCode)
				}
			case "respawn":
				// A replacement can reuse all externally visible identifiers.
				wantStatus = workerStatusWorking
				want = &Worker{
					Name: w.Name, Kind: w.Kind, Thread: mainThread, PaneID: wantPane,
					WorkspaceID: "w1", Session: wantSession, CreatedAt: w.CreatedAt, Status: wantStatus,
				}
				sp.mu.Lock()
				sp.st.Workers[w.Name] = want
				sp.mu.Unlock()
			case "pane", "before_execution":
				wantPane = "w2:p1"
				sp.mu.Lock()
				w.PaneID, w.WorkspaceID = wantPane, "w2"
				sp.mu.Unlock()
			case "session":
				wantSession = "new-session"
				sp.mu.Lock()
				w.Session = wantSession
				sp.mu.Unlock()
			case "turn":
				sp.mu.Lock()
				sp.workerTurnAt[w.Name] = now.Add(time.Second)
				sp.mu.Unlock()
			}
			close(release)
			if change == "before_execution" {
				runSettlement()
				select {
				case <-entered:
					t.Fatal("stale plan read a screen after the pane changed")
				default:
				}
			}
			waitForWorkerBarrier(t, ctx, settled, "settlement completion")

			sp.mu.Lock()
			defer sp.mu.Unlock()
			got := sp.st.Workers[w.Name]
			stopped := change == "stop"
			if got != want || got.Status != wantStatus || got.PaneID != wantPane || got.Session != wantSession ||
				got.Stopped != stopped || got.Ended != stopped || got.LastError != "" {
				t.Fatalf("stale settlement changed worker: %+v", got)
			}
			if len(sp.st.Triggers) != 0 || len(sp.authWallPending) != 0 {
				t.Fatalf("stale settlement published a trigger or auth candidate: %v, %v", sp.st.Triggers, sp.authWallPending)
			}
		})
	}
}

func TestFailedStopPreservesWorkerRetryAndQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	now := time.Now()
	w := &Worker{
		Name: "worker", Kind: "claude", Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "session",
		Status: workerStatusRetrying, RetryCount: 1, LastError: "API Error: 502", CreatedAt: now.Add(-time.Minute),
	}
	closing, release := make(chan struct{}), make(chan struct{})
	prompted := make(chan string, 1)
	node := &raceTestMockNode{
		panes: []gcMockPane{{name: w.Name, paneID: w.PaneID, wsID: w.WorkspaceID, kind: w.Kind, status: "idle"}},
		onCall: func(method string, params map[string]any) (any, error, bool) {
			switch method {
			case "workspace.close":
				close(closing)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
			case "agent.prompt":
				prompted <- params["target"].(string)
				return map[string]any{"ok": true}, nil, true
			}
			return nil, nil, false
		},
	}
	srv, sp := newRaceTestEnv(t, node)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.threadLocked(mainThread).Subscribers = []string{w.Name}
	queued := &Trigger{ID: "queued", Source: "timer", Thread: mainThread, Status: "queued", At: now, Targets: []string{w.Name}}
	sp.st.Triggers = append(sp.st.Triggers, queued)
	sp.scheduleWorkerRetryLocked(w.Name, time.Hour, w.LastError)
	ref := sp.workerRefLocked(w)
	timer, retryGen, lastError := sp.workerRetryTimers[w.Name], sp.workerRetryGen[w.Name], w.LastError
	sp.workerTurnAt[w.Name] = now
	sp.changedLocked()
	sp.mu.Unlock()
	t.Cleanup(sp.cancelAllWorkerRetries)

	stopped := make(chan int, 1)
	go func() {
		code, _ := srv.stopWorker(ctx, w.Name, true)
		stopped <- code
	}()
	waitForWorkerBarrier(t, ctx, closing, "workspace.close")
	live := map[string]liveAgent{w.Name: {Name: w.Name, Pane: "w1:p1", Kind: "claude", Status: "idle"}}
	sp.snapshotTickState(live, nil, map[string]bool{"": true}, true, now, now)
	sp.mu.Lock()
	timerPreserved := sp.workerRetryTimers[w.Name] == timer && sp.workerRetryGen[w.Name] == retryGen
	sp.mu.Unlock()
	if !timerPreserved {
		t.Fatal("stop or tick canceled the original retry before workspace.close completed")
	}
	sp.flush()
	saved, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if savedWorker := saved.Workers[w.Name]; savedWorker == nil || savedWorker.Stopped || savedWorker.Status != workerStatusRetrying {
		t.Fatalf("flush persisted a provisional stop: %+v", savedWorker)
	}

	close(release)
	select {
	case code := <-stopped:
		if code != http.StatusConflict {
			t.Fatalf("stop status = %d, want 409", code)
		}
	case <-ctx.Done():
		t.Fatal("stop did not return")
	}
	sp.mu.Lock()
	restored := !w.Stopped && !w.Ended && w.Status == workerStatusRetrying && w.RetryCount == 1 &&
		w.LastError == lastError && sp.workerRetryTimers[w.Name] == timer && sp.workerRetryGen[w.Name] == retryGen
	queuePreserved := queued.Status == "queued" && slices.Equal(queued.Targets, []string{w.Name}) &&
		slices.Contains(sp.st.Threads[mainThread].Subscribers, w.Name)
	sp.mu.Unlock()
	if !restored || !queuePreserved {
		t.Fatalf("failed stop lost state: worker and retry restored = %v, queue and subscription preserved = %v", restored, queuePreserved)
	}

	// Fire the retained timer's callback without a time-based test wait.
	if !timer.Stop() {
		t.Fatal("expected the original backoff timer to be active")
	}
	sp.runWorkerRetry(ref, retryGen, lastError)
	select {
	case target := <-prompted:
		if target != "w1:p1" {
			t.Fatalf("retry targeted %q, want w1:p1", target)
		}
	default:
		t.Fatal("original retry did not run after failed stop")
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.workerRetrySentAt[w.Name].IsZero() {
		t.Fatal("retry did not commit its send result")
	}
}

func TestWorkerRetryDiscardsResultAfterRebind(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	node := &raceTestMockNode{onCall: func(method string, params map[string]any) (any, error, bool) {
		if method != "agent.prompt" || params["target"] != "w1:p1" {
			return nil, nil, false
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return map[string]any{"ok": true}, nil, true
	}}
	_, sp := newRaceTestEnv(t, node)
	w := &Worker{
		Name: "worker", PaneID: "w1:p1", WorkspaceID: "w1", Session: "old", Kind: "claude",
		Status: workerStatusRetrying, RetryCount: 1, LastError: "API Error: 502",
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.workerRetryGen[w.Name] = 1
	ref := sp.workerRefLocked(w)
	sp.mu.Unlock()
	go func() {
		defer close(done)
		sp.runWorkerRetry(ref, 1, "API Error: 502")
	}()
	waitForWorkerBarrier(t, ctx, entered, "retry prompt")
	turnAt := time.Now()
	sp.mu.Lock()
	w.PaneID, w.WorkspaceID, w.Session = "w2:p1", "w2", "new"
	sp.workerTurnAt[w.Name] = turnAt
	sp.mu.Unlock()
	close(release)
	waitForWorkerBarrier(t, ctx, done, "retry completion")
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if !sp.workerTurnAt[w.Name].Equal(turnAt) || !sp.workerRetrySentAt[w.Name].IsZero() || sp.workerRetryInFlight[w.Name] {
		t.Fatal("an old retry result updated the rebound worker")
	}
}

func TestFailedStopKeepsInFlightRetryResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	prompting, releasePrompt, retried := make(chan struct{}), make(chan struct{}), make(chan struct{})
	closing, releaseClose := make(chan struct{}), make(chan struct{})
	node := &raceTestMockNode{onCall: func(method string, params map[string]any) (any, error, bool) {
		switch method {
		case "agent.prompt":
			close(prompting)
			select {
			case <-releasePrompt:
			case <-ctx.Done():
			}
			return map[string]any{"ok": true}, nil, true
		case "workspace.close":
			close(closing)
			select {
			case <-releaseClose:
			case <-ctx.Done():
			}
			return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
		}
		return nil, nil, false
	}}
	srv, sp := newRaceTestEnv(t, node)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	w := &Worker{
		Name: "worker", PaneID: "w1:p1", WorkspaceID: "w1", Session: "session", Kind: "claude",
		Status: workerStatusRetrying, RetryCount: 1, LastError: "API Error: 502",
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.workerRetryGen[w.Name] = 1
	ref := sp.workerRefLocked(w)
	sp.mu.Unlock()
	go func() {
		defer close(retried)
		sp.runWorkerRetry(ref, 1, "API Error: 502")
	}()
	waitForWorkerBarrier(t, ctx, prompting, "retry prompt")
	stopResult := make(chan int, 1)
	go func() {
		code, _ := srv.stopWorker(ctx, w.Name, true)
		stopResult <- code
	}()
	waitForWorkerBarrier(t, ctx, closing, "workspace.close")

	sp.mu.Lock()
	retained := sp.workerRetryInFlight[w.Name] && sp.workerRetryGen[w.Name] == 1
	sp.mu.Unlock()
	if !retained {
		t.Fatal("the stop canceled an in-flight retry before closing its workspace")
	}
	close(releasePrompt)
	close(releaseClose)
	select {
	case code := <-stopResult:
		if code != http.StatusConflict {
			t.Fatalf("stop status = %d, want 409", code)
		}
	case <-ctx.Done():
		t.Fatal("stop did not return")
	}
	waitForWorkerBarrier(t, ctx, retried, "retry completion")
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Stopped || w.Status != workerStatusRetrying || sp.workerRetrySentAt[w.Name].IsZero() {
		t.Fatal("retry send result was lost after the failed stop")
	}
}

func TestWorkerDeliveryCompletesAcrossFailedStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	prompting, releasePrompt, delivered := make(chan struct{}), make(chan struct{}), make(chan struct{})
	closing, releaseClose := make(chan struct{}), make(chan struct{})
	node := &raceTestMockNode{onCall: func(method string, params map[string]any) (any, error, bool) {
		switch method {
		case "agent.prompt":
			close(prompting)
			select {
			case <-releasePrompt:
			case <-ctx.Done():
			}
			return map[string]any{"ok": true}, nil, true
		case "workspace.close":
			close(closing)
			select {
			case <-releaseClose:
			case <-ctx.Done():
			}
			return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
		}
		return nil, nil, false
	}}
	srv, sp := newRaceTestEnv(t, node)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	w := &Worker{
		Name: "worker", PaneID: "w1:p1", WorkspaceID: "w1", Session: "session", Kind: "claude",
		Status: workerStatusIdle, Thread: mainThread,
	}
	trig := &Trigger{ID: "followup", Thread: mainThread, Status: "queued", Targets: []string{w.Name}}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.st.Triggers = append(sp.st.Triggers, trig)
	sp.mu.Unlock()
	go func() {
		defer close(delivered)
		sp.deliverWithLive(ctx, w.Name, []*Trigger{trig}, nil, false)
	}()
	waitForWorkerBarrier(t, ctx, prompting, "worker prompt")
	stopResult := make(chan int, 1)
	go func() {
		code, _ := srv.stopWorker(ctx, w.Name, true)
		stopResult <- code
	}()
	waitForWorkerBarrier(t, ctx, closing, "workspace.close")
	close(releasePrompt)
	waitForWorkerBarrier(t, ctx, delivered, "delivery commit")
	close(releaseClose)
	select {
	case code := <-stopResult:
		if code != http.StatusConflict {
			t.Fatalf("stop status = %d, want 409", code)
		}
	case <-ctx.Done():
		t.Fatal("stop did not return")
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if trig.Status != "delivered" || len(trig.Targets) != 0 || w.Status != workerStatusIdle || w.Stopped {
		t.Fatalf("failed stop left an accepted prompt eligible for re-delivery: trigger=%+v worker=%+v", trig, w)
	}
}

func TestStopPartialCloseCommitsClosedActivePane(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w := &Worker{
		Name: "worker", PaneID: "w1:p1", WorkspaceID: "w1", Session: "session", Kind: "claude",
		Thread: mainThread, Status: workerStatusRetrying, WorkspaceHistory: []string{"history", "w1"},
	}
	var failHistory atomic.Bool
	failHistory.Store(true)
	node := &raceTestMockNode{
		panes: []gcMockPane{{name: w.Name, paneID: w.PaneID, wsID: w.WorkspaceID, kind: w.Kind}},
		onCall: func(method string, params map[string]any) (any, error, bool) {
			if method == "workspace.close" && params["workspace_id"] == "history" && failHistory.Load() {
				return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
			}
			return nil, nil, false
		},
	}
	srv, sp := newRaceTestEnv(t, node)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.scheduleWorkerRetryLocked(w.Name, time.Hour, "API Error: 502")
	sp.mu.Unlock()
	t.Cleanup(sp.cancelAllWorkerRetries)

	if code, body := srv.stopWorker(ctx, w.Name, true); code != http.StatusConflict {
		t.Fatalf("first stop status = %d (%v), want 409", code, body)
	}
	sp.mu.Lock()
	committed := w.Stopped && w.Ended && w.PaneID == "" && w.WorkspaceID == "" &&
		slices.Equal(w.WorkspaceHistory, []string{"history"}) && sp.workerRetryTimers[w.Name] == nil
	sp.mu.Unlock()
	if !committed {
		t.Fatal("stop failed to commit the active pane close or retain cleanup targets")
	}
	failHistory.Store(false)
	if code, body := srv.stopWorker(ctx, w.Name, true); code != http.StatusOK {
		t.Fatalf("second stop status = %d (%v), want 200", code, body)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if len(w.WorkspaceHistory) != 0 {
		t.Fatalf("workspace history after cleanup = %v", w.WorkspaceHistory)
	}
}

func TestFailedStopKeepsReboundActiveWorkspace(t *testing.T) {
	w := &Worker{
		Name: "worker", PaneID: "w2:p1", WorkspaceID: "w1", Session: "session",
		Kind: "claude", Thread: mainThread, Status: workerStatusRetrying,
	}
	node := &raceTestMockNode{
		panes: []gcMockPane{{name: w.Name, paneID: w.PaneID, wsID: "w2", kind: w.Kind}},
		onCall: func(method string, params map[string]any) (any, error, bool) {
			if method == "workspace.close" && params["workspace_id"] == "w2" {
				return nil, &HerdrError{Code: "busy", Message: "workspace busy"}, true
			}
			return nil, nil, false
		},
	}
	srv, sp := newRaceTestEnv(t, node)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.scheduleWorkerRetryLocked(w.Name, time.Hour, "API Error: 502")
	sp.mu.Unlock()
	t.Cleanup(sp.cancelAllWorkerRetries)

	if code, body := srv.stopWorker(t.Context(), w.Name, true); code != http.StatusConflict {
		t.Fatalf("stop status = %d (%v), want 409", code, body)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Stopped || w.Ended || w.Status != workerStatusRetrying || w.PaneID != "w2:p1" ||
		!slices.Equal(w.WorkspaceHistory, []string{"w2"}) || sp.workerRetryTimers[w.Name] == nil {
		t.Fatalf("failed stop did not keep the active workspace and its retry: %+v", w)
	}
}
