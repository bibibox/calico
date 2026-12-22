package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newWorkerStatusFSMTestSuper(t *testing.T, now time.Time) *Super {
	t.Helper()
	dir := t.TempDir()
	st := defaultState(dir)
	sp := &Super{
		dir:   dir,
		bin:   "calico",
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: func() time.Time { return now },
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	sp.initWorkerRetryMapsLocked()
	return sp
}

func TestWorkerStatusFSMAllowedAndDisallowedEdges(t *testing.T) {
	allCanonical := []string{
		workerStatusStarting,
		workerStatusIdle,
		workerStatusWorking,
		workerStatusDone,
		workerStatusBlocked,
		workerStatusWaiting,
		workerStatusRetrying,
		workerStatusError,
		workerStatusUnknown,
		workerStatusGone,
		workerStatusFailed,
	}

	// 1. Canonical status validation & live herdr status normalization.
	for _, st := range allCanonical {
		if !isValidWorkerStatus(st) {
			t.Fatalf("canonical status %q must be valid", st)
		}
	}
	for _, bad := range []string{"", "stopped", "shell", "running", "hibernated", "bogus"} {
		if isValidWorkerStatus(bad) {
			t.Fatalf("non-canonical status %q must be rejected", bad)
		}
		if _, ok := normalizeLiveWorkerStatus(bad); ok {
			t.Fatalf("normalizeLiveWorkerStatus(%q) must return false", bad)
		}
	}
	for _, nonLive := range []string{workerStatusStarting, workerStatusWaiting, workerStatusRetrying, workerStatusError, workerStatusGone, workerStatusFailed} {
		if _, ok := normalizeLiveWorkerStatus(nonLive); ok {
			t.Fatalf("normalizeLiveWorkerStatus(%q) must reject non-live-herdr status", nonLive)
		}
	}
	for _, live := range []string{workerStatusIdle, workerStatusWorking, workerStatusDone, workerStatusBlocked, workerStatusUnknown} {
		got, ok := normalizeLiveWorkerStatus(live)
		if !ok || got != live {
			t.Fatalf("normalizeLiveWorkerStatus(%q) = (%q, %v), want (%q, true)", live, got, ok, live)
		}
	}

	// 2. Explicit allowed edge matrix spot-checks.
	allowed := []struct {
		from, to, reason string
	}{
		{"", workerStatusStarting, workerTransitionLiveSync},
		{"", workerStatusIdle, workerTransitionTurnSettled},
		{workerStatusStarting, workerStatusIdle, workerTransitionSpawnReady},
		{workerStatusStarting, workerStatusBlocked, workerTransitionSpawnBlocked},
		{workerStatusStarting, workerStatusWorking, workerTransitionStartupWatchdogWork},
		{workerStatusStarting, workerStatusDone, workerTransitionStartupRecoverReady},
		{workerStatusStarting, workerStatusFailed, workerTransitionStartupFailed},
		{workerStatusStarting, workerStatusError, workerTransitionCLIAuthWall},
		{workerStatusStarting, workerStatusGone, workerTransitionStopRequested},
		{workerStatusWorking, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusWorking, workerStatusRetrying, workerTransitionAPIErrorRetry},
		{workerStatusWorking, workerStatusIdle, workerTransitionTurnSettled},
		{workerStatusWorking, workerStatusDone, workerTransitionTurnSettled},
		{workerStatusWorking, workerStatusBlocked, workerTransitionLiveSync},
		{workerStatusWorking, workerStatusError, workerTransitionHardQuota},
		{workerStatusWorking, workerStatusGone, workerTransitionPaneMissing},
		{workerStatusWorking, workerStatusFailed, workerTransitionNoAgentTimeout},
		{workerStatusBlocked, workerStatusIdle, workerTransitionDialogAnswered},
		{workerStatusBlocked, workerStatusWorking, workerTransitionLiveSync},
		{workerStatusWaiting, workerStatusWorking, workerTransitionLiveWorking},
		{workerStatusWaiting, workerStatusBlocked, workerTransitionLiveBlocked},
		{workerStatusWaiting, workerStatusDone, workerTransitionWorkerReport},
		{workerStatusWaiting, workerStatusIdle, workerTransitionTurnSettled},
		{workerStatusRetrying, workerStatusRetrying, workerTransitionAPIErrorRetry},
		{workerStatusRetrying, workerStatusWorking, workerTransitionLiveWorking},
		{workerStatusRetrying, workerStatusBlocked, workerTransitionLiveBlocked},
		{workerStatusRetrying, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusRetrying, workerStatusError, workerTransitionAPIErrorFailed},
		{workerStatusRetrying, workerStatusIdle, workerTransitionManualSend},
		{workerStatusRetrying, workerStatusDone, workerTransitionWorkerReport},
		{workerStatusError, workerStatusIdle, workerTransitionManualPrompt},
		{workerStatusError, workerStatusWorking, workerTransitionStaleWorkingActive},
		{workerStatusError, workerStatusDone, workerTransitionWorkerReport},
		{workerStatusError, workerStatusBlocked, workerTransitionLiveBlocked},
		{workerStatusError, workerStatusGone, workerTransitionStopRequested},
		{workerStatusError, workerStatusFailed, workerTransitionGCReapFault},
		{workerStatusIdle, workerStatusIdle, workerTransitionGCHibernated},
		{workerStatusDone, workerStatusDone, workerTransitionGCHibernated},
		{workerStatusGone, workerStatusWorking, workerTransitionHerdrPaneRestored},
		{workerStatusGone, workerStatusIdle, workerTransitionHerdrPaneRestored},
		{workerStatusGone, workerStatusUnknown, workerTransitionHerdrPaneRestored},
		{workerStatusGone, workerStatusStarting, workerTransitionStopRollback},
		{workerStatusGone, workerStatusFailed, workerTransitionStopRollback},
		{workerStatusGone, workerStatusGone, workerTransitionStopCompleted},
		{workerStatusFailed, workerStatusGone, workerTransitionStopRequested},
		{workerStatusFailed, workerStatusFailed, workerTransitionGCReapFault},
	}
	for _, tc := range allowed {
		if !isAllowedWorkerStatusTransition(tc.from, tc.to, tc.reason) {
			t.Fatalf("expected allowed transition %q -> %q (reason=%q)", tc.from, tc.to, tc.reason)
		}
	}

	// 3. Explicit disallowed edges that catch lifecycle bugs.
	disallowed := []struct {
		from, to, reason string
	}{
		{workerStatusIdle, "", workerTransitionLiveSync},
		{workerStatusWorking, "stopped", workerTransitionLiveSync},
		{workerStatusWorking, "bogus", workerTransitionLiveSync},
		{workerStatusIdle, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusWorking, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusDone, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusBlocked, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusWaiting, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusRetrying, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusError, workerStatusStarting, workerTransitionLiveSync},
		{workerStatusStarting, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusStarting, workerStatusRetrying, workerTransitionAPIErrorRetry},
		{workerStatusBlocked, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusUnknown, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusWaiting, workerStatusUnknown, workerTransitionLiveSync},
		{workerStatusRetrying, workerStatusUnknown, workerTransitionLiveSync},
		{workerStatusError, workerStatusUnknown, workerTransitionLiveSync},
		{workerStatusError, workerStatusRetrying, workerTransitionAPIErrorRetry},
		{workerStatusError, workerStatusWaiting, workerTransitionSettledBackground},
		{workerStatusFailed, workerStatusIdle, workerTransitionLiveSync},
		{workerStatusFailed, workerStatusWorking, workerTransitionLiveWorking},
		{workerStatusFailed, workerStatusDone, workerTransitionWorkerReport},
		{workerStatusFailed, workerStatusError, workerTransitionAPIErrorFailed},
		{workerStatusFailed, workerStatusGone, workerTransitionPaneMissing},
		{workerStatusFailed, workerStatusFailed, workerTransitionStartupFailed},
		{workerStatusGone, workerStatusWorking, workerTransitionLiveSync},
		{workerStatusGone, workerStatusIdle, workerTransitionManualSend},
		{workerStatusGone, workerStatusDone, workerTransitionWorkerReport},
		{workerStatusGone, workerStatusStarting, workerTransitionHerdrPaneRestored},
		{workerStatusGone, workerStatusFailed, workerTransitionHerdrPaneRestored},
		{workerStatusGone, workerStatusGone, workerTransitionPaneMissing},
	}
	for _, tc := range disallowed {
		if isAllowedWorkerStatusTransition(tc.from, tc.to, tc.reason) {
			t.Fatalf("expected disallowed transition %q -> %q (reason=%q)", tc.from, tc.to, tc.reason)
		}
	}

	// 4. Default test mode panics on disallowed edges; hook mode rejects without mutating w.Status.
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	sp := newWorkerStatusFSMTestSuper(t, now)

	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("expected strict test-mode panic on disallowed transition failed -> working")
			}
		}()
		w := &Worker{Name: "wk-panic", Status: workerStatusFailed, Ended: true, EndedAt: now}
		sp.commitWorkerTransitionLocked(w, *w, workerStatusWorking, workerTransitionLiveSync)
	}()

	var captured []string
	restore := setWorkerStatusViolationHookForTest(func(msg string) {
		captured = append(captured, msg)
	})
	defer restore()

	w := &Worker{Name: "wk-reject", Status: workerStatusWorking}
	if ok := sp.commitWorkerTransitionLocked(w, *w, workerStatusStarting, workerTransitionLiveSync); ok {
		t.Fatal("expected disallowed transition working -> starting to return false")
	}
	if w.Status != workerStatusWorking {
		t.Fatalf("w.Status mutated on rejected transition: got %q, want %q", w.Status, workerStatusWorking)
	}
	if ok := sp.commitWorkerTransitionLocked(w, *w, "", workerTransitionLiveSync); ok {
		t.Fatal("expected empty target status to return false")
	}
	if w.Status != workerStatusWorking {
		t.Fatalf("w.Status mutated on empty target: got %q, want %q", w.Status, workerStatusWorking)
	}
	if len(captured) != 2 {
		t.Fatalf("captured violations = %d, want 2: %v", len(captured), captured)
	}
}

func TestWorkerStatusFSMCompanionInvariants(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	idleAt := now.Add(-time.Minute)

	cases := []struct {
		name       string
		setup      func(sp *Super) *Worker
		next       string
		reason     string
		wantSubstr string
		runtime    bool
	}{
		{
			name: "stopped_requires_ended",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w1", Status: workerStatusWorking, Stopped: true, Ended: false}
			},
			next:       workerStatusGone,
			reason:     workerTransitionStopRequested,
			wantSubstr: "Stopped=true requires Ended=true",
		},
		{
			name: "ended_requires_non_zero_ended_at",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w2", Status: workerStatusStarting, Ended: true}
			},
			next:       workerStatusFailed,
			reason:     workerTransitionStartupFailed,
			wantSubstr: "Ended=true requires non-zero EndedAt",
		},
		{
			name: "active_must_have_zero_ended_at",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w3", Status: workerStatusIdle, Ended: false, EndedAt: now}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionLiveSync,
			wantSubstr: "Ended=false must have zero EndedAt",
		},
		{
			name: "terminal_status_requires_ended",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w4", Status: workerStatusWorking, Ended: false}
			},
			next:       workerStatusFailed,
			reason:     workerTransitionNoAgentTimeout,
			wantSubstr: `terminal status "failed" requires Ended=true`,
		},
		{
			name: "non_terminal_status_forbids_ended",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w5", Status: workerStatusIdle, Ended: true, EndedAt: now}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionLiveSync,
			wantSubstr: `non-terminal status "working" cannot have Ended=true`,
		},
		{
			name: "ended_done_requires_cleared_binding",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w6", Status: workerStatusError, Ended: true, EndedAt: now, PaneID: "w1:p1"}
			},
			next:       workerStatusDone,
			reason:     workerTransitionWorkerReport,
			wantSubstr: "must clear PaneID/WorkspaceID",
		},
		{
			name: "hibernated_requires_cleared_pane_and_ws",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w7", Status: workerStatusIdle, Ended: true, EndedAt: now, PaneID: "w1:p1", WorkspaceID: "w1"}
			},
			next:       workerStatusIdle,
			reason:     workerTransitionGCHibernated,
			wantSubstr: "must clear PaneID/WorkspaceID",
		},
		{
			name: "working_forbids_idle_since",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w8", Status: workerStatusIdle, IdleSince: &idleAt}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionLiveSync,
			wantSubstr: `status="working" must have IdleSince==nil`,
		},
		{
			name: "leaving_retrying_forbids_active_retry_timer",
			setup: func(sp *Super) *Worker {
				sp.workerRetryInFlight["w9"] = true
				return &Worker{Name: "w9", Status: workerStatusRetrying}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionLiveWorking,
			wantSubstr: "must not retain retry timer/in-flight/sentAt state",
			runtime:    true,
		},
		{
			name: "leaving_blocked_forbids_blocked_at",
			setup: func(sp *Super) *Worker {
				sp.recordWorkerBlockedAtLocked("w10", now)
				return &Worker{Name: "w10", Status: workerStatusBlocked}
			},
			next:       workerStatusIdle,
			reason:     workerTransitionDialogAnswered,
			wantSubstr: "must clear workerBlockedAt/workerBlockedSurfaced",
			runtime:    true,
		},
		{
			name: "leaving_waiting_forbids_bg_check_at",
			setup: func(sp *Super) *Worker {
				sp.workerBgCheckAt["w11"] = now
				return &Worker{Name: "w11", Status: workerStatusWaiting}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionLiveWorking,
			wantSubstr: "must clear workerBgCheckAt",
			runtime:    true,
		},
		{
			name: "leaving_starting_forbids_spawn_cancel_and_warned",
			setup: func(sp *Super) *Worker {
				w := &Worker{Name: "w12", Status: workerStatusStarting}
				sp.registerWorkerSpawnLocked(sp.workerRefLocked(w), func() {})
				sp.workerStartupWarned = map[string]time.Time{"w12": now}
				return w
			},
			next:       workerStatusIdle,
			reason:     workerTransitionSpawnReady,
			wantSubstr: "must clear workerStartupWarned",
			runtime:    true,
		},
		{
			name: "leaving_error_forbids_stale_working_mark",
			setup: func(sp *Super) *Worker {
				sp.workerStaleWorking["w13"] = workerStaleWorkingMark{paneID: "w1:p1", since: now}
				return &Worker{Name: "w13", Status: workerStatusError}
			},
			next:       workerStatusIdle,
			reason:     workerTransitionManualSend,
			wantSubstr: "must clear workerStaleWorking",
			runtime:    true,
		},
		{
			name: "ended_worker_forbids_pending_ack_and_watchdog",
			setup: func(sp *Super) *Worker {
				sp.workerPendingAck["w14"] = pendingWorkerDelivery{deliveredAt: now, prompt: "hi"}
				sp.workerWatchdog = map[string]workerWatchdogState{"w14": {alerts: 1}}
				return &Worker{Name: "w14", Status: workerStatusWorking, Ended: true, EndedAt: now}
			},
			next:       workerStatusGone,
			reason:     workerTransitionPaneMissing,
			wantSubstr: "must clear workerPendingAck",
			runtime:    true,
		},
		{
			name: "herdr_restore_forbids_stopped_worker",
			setup: func(sp *Super) *Worker {
				return &Worker{Name: "w15", Status: workerStatusGone, Stopped: true, Ended: false}
			},
			next:       workerStatusWorking,
			reason:     workerTransitionHerdrPaneRestored,
			wantSubstr: "requires !Stopped && !Ended",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			restore := setWorkerStatusViolationHookForTest(func(msg string) {
				got = msg
			})
			defer restore()

			sp := newWorkerStatusFSMTestSuper(t, now)
			w := tc.setup(sp)
			if tc.runtime {
				w.Status = tc.next
				got = strings.Join(sp.checkWorkerStatusInvariantsLocked(w), "; ")
			} else {
				sp.commitWorkerTransitionLocked(w, *w, tc.next, tc.reason)
			}
			if got == "" || !strings.Contains(got, tc.wantSubstr) {
				t.Fatalf("violation = %q, want substring %q", got, tc.wantSubstr)
			}
		})
	}
}

func TestWorkerStatusFSMRegressionFailStartingSetsEndedAtAndClearsRuntime(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	sp := newWorkerStatusFSMTestSuper(t, now)

	w := &Worker{
		Name:        "wk-start-fail",
		Kind:        "claude",
		Thread:      mainThread,
		Status:      workerStatusStarting,
		CreatedAt:   now.Add(-4 * time.Minute),
		PaneID:      "w1:p1",
		WorkspaceID: "w1",
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.workerPendingAck[w.Name] = pendingWorkerDelivery{deliveredAt: now.Add(-time.Minute), prompt: "task"}
	sp.workerWatchdog = map[string]workerWatchdogState{w.Name: {alerts: 1}}
	sp.workerStartupWarned = map[string]time.Time{w.Name: now.Add(-time.Minute)}
	sp.authWallPending = map[string]authWallPendingHit{w.Name: {paneID: "w1:p1", firstAt: now}}
	sp.noAgent[w.Name] = now.Add(-time.Minute)
	sp.mu.Unlock()

	sp.failStartingWorker(sp.testWorkerObservation(w).workerRef, "startup timed out", "Error: fatal crash", false, now)

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Status != workerStatusFailed || !w.Ended || !w.EndedAt.Equal(now) || !w.StartupFailed {
		t.Fatalf("bad failed starting worker state: %+v", w)
	}
	if _, ok := sp.workerPendingAck[w.Name]; ok {
		t.Fatal("workerPendingAck must be cleared on failStartingWorker")
	}
	if _, ok := sp.authWallPending[w.Name]; ok {
		t.Fatal("authWallPending must be cleared on failStartingWorker")
	}
	if _, ok := sp.workerWatchdog[w.Name]; ok {
		t.Fatal("workerWatchdog must be cleared on failStartingWorker")
	}
}

func TestWorkerStatusFSMRegressionReportDoesNotClobberEndedErrorWorker(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 10, 0, 0, time.UTC)
	sp := newWorkerStatusFSMTestSuper(t, now)

	// 1. Terminal auth-wall/hard-quota worker (Ended=true, Status="error") must not be clobbered by a late Report().
	endedErr := &Worker{
		Name:      "wk-auth-ended",
		Kind:      "claude",
		Thread:    mainThread,
		Status:    workerStatusWorking,
		PaneID:    "w1:p1",
		CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[endedErr.Name] = endedErr
	sp.mu.Unlock()
	sp.failWorkerCLIAuthWall(sp.testWorkerObservation(endedErr), cliAuthWall{Rule: "login_banner", Reason: "please sign in"})

	if !endedErr.Ended || endedErr.Status != workerStatusError || endedErr.LastError == "" {
		t.Fatalf("expected ended error worker after failWorkerCLIAuthWall, got %+v", endedErr)
	}
	origErr := endedErr.LastError

	if err := sp.Report(endedErr.Name, "late partial progress"); err != nil {
		t.Fatalf("Report() error: %v", err)
	}
	sp.mu.Lock()
	if endedErr.Status != workerStatusError || !endedErr.Ended || endedErr.LastError != origErr {
		sp.mu.Unlock()
		t.Fatalf("late Report() clobbered ended error worker: %+v", endedErr)
	}
	if _, ok := sp.workerReportState[endedErr.Name]; ok {
		sp.mu.Unlock()
		t.Fatal("late Report() must not populate workerReportState for an ended worker")
	}
	sp.mu.Unlock()

	// 2. Active (non-ended) error worker with workerStaleWorking mark transitions cleanly to "done" and clears stale mark.
	liveErr := &Worker{
		Name:      "wk-live-err",
		Kind:      "claude",
		Thread:    mainThread,
		Status:    workerStatusError,
		LastError: "API Error: 502",
		PaneID:    "w2:p1",
		CreatedAt: now.Add(-3 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[liveErr.Name] = liveErr
	sp.workerStaleWorking[liveErr.Name] = workerStaleWorkingMark{paneID: "w2:p1", since: now}
	sp.mu.Unlock()

	if err := sp.Report(liveErr.Name, "recovered and finished"); err != nil {
		t.Fatalf("Report(liveErr) error: %v", err)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if liveErr.Status != workerStatusDone || liveErr.LastError != "" || liveErr.IdleSince == nil {
		t.Fatalf("expected active error worker -> done cleanly, got %+v", liveErr)
	}
	if _, ok := sp.workerStaleWorking[liveErr.Name]; ok {
		t.Fatal("Report() must clear workerStaleWorking when leaving error/retrying")
	}
}

func TestWorkerStatusFSMRegressionLiveSyncAndHerdrRestore(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 20, 0, 0, time.UTC)
	idleAt := now.Add(-2 * time.Minute)
	sp := newWorkerStatusFSMTestSuper(t, now)

	// 1. Raw invalid/terminal/starting herdr statuses must never corrupt Worker.Status.
	wLive := &Worker{Name: "wk-live", Kind: "claude", Thread: mainThread, PaneID: "w1:p1", Status: workerStatusWorking}
	sp.mu.Lock()
	sp.st.Workers[wLive.Name] = wLive
	plan := tickPlan{deliveries: map[string][]*Trigger{}}
	for _, bogus := range []string{"", workerStatusStarting, workerStatusFailed, workerStatusGone, "bogus"} {
		sp.reconcileWorkerStatusChangeLocked(wLive, liveAgent{Name: wLive.Name, Pane: "w1:p1", Kind: "claude", Status: bogus}, wLive.Status, now, &plan)
		if wLive.Status != workerStatusWorking {
			sp.mu.Unlock()
			t.Fatalf("reconcileWorkerStatusChangeLocked(%q) corrupted w.Status to %q", bogus, wLive.Status)
		}
	}

	// 2. Herdr restore of an unstopped "gone" worker clears stale IdleSince when restoring to "working",
	//    and degrades empty herdr status to "unknown" instead of "".
	wRestore := &Worker{
		Name:      "wk-restore-work",
		Kind:      "claude",
		Thread:    mainThread,
		PaneID:    "w2:p1",
		Status:    workerStatusGone,
		Ended:     true,
		EndedAt:   now.Add(-time.Minute),
		IdleSince: &idleAt, // legacy stale IdleSince before fix
	}
	wRestoreEmpty := &Worker{
		Name:    "wk-restore-empty",
		Kind:    "claude",
		Thread:  mainThread,
		PaneID:  "w3:p1",
		Status:  workerStatusGone,
		Ended:   true,
		EndedAt: now.Add(-time.Minute),
	}
	wStopped := &Worker{
		Name:    "wk-stopped",
		Kind:    "claude",
		Thread:  mainThread,
		PaneID:  "w4:p1",
		Status:  workerStatusGone,
		Ended:   true,
		Stopped: true,
		EndedAt: now.Add(-time.Minute),
	}
	sp.st.Workers[wRestore.Name] = wRestore
	sp.st.Workers[wRestoreEmpty.Name] = wRestoreEmpty
	sp.st.Workers[wStopped.Name] = wStopped

	live := map[string]liveAgent{
		wRestore.Name:      {Name: wRestore.Name, Pane: "w2:p1", Kind: "claude", Status: workerStatusWorking},
		wRestoreEmpty.Name: {Name: wRestoreEmpty.Name, Pane: "w3:p1", Kind: "", Status: ""},
		wStopped.Name:      {Name: wStopped.Name, Pane: "w4:p1", Kind: "claude", Status: workerStatusWorking},
	}
	answered := map[string]bool{"": true}
	sp.reconcileWorkersTickLocked(live, map[string]liveAgent{}, answered, now, now, &plan)

	if wRestore.Ended || !wRestore.EndedAt.IsZero() || wRestore.Status != workerStatusWorking || wRestore.IdleSince != nil {
		sp.mu.Unlock()
		t.Fatalf("restored working worker bad state: %+v", wRestore)
	}
	if !sp.workerTurnAt[wRestore.Name].Equal(now) {
		sp.mu.Unlock()
		t.Fatalf("restored working worker missing noteWorkerEnteredWorkingLocked turnAt: %v", sp.workerTurnAt[wRestore.Name])
	}
	if wRestoreEmpty.Ended || wRestoreEmpty.Status != workerStatusUnknown {
		sp.mu.Unlock()
		t.Fatalf("restored empty-status worker = %+v, want Ended=false Status=unknown", wRestoreEmpty)
	}
	if !wStopped.Ended || !wStopped.Stopped || wStopped.Status != workerStatusGone {
		sp.mu.Unlock()
		t.Fatalf("explicitly stopped worker must never be resurrected: %+v", wStopped)
	}
	sp.mu.Unlock()
}

func TestWorkerStatusFSMRegressionSuperSendClearsStaleWorking(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	sp.st.Workers["wk-send"] = &Worker{
		Name:       "wk-send",
		Kind:       "claude",
		Thread:     mainThread,
		PaneID:     "w1:p1",
		Status:     workerStatusRetrying,
		LastError:  "API Error: 503",
		RetryCount: 1,
		CreatedAt:  now.Add(-time.Minute),
	}
	sp.initWorkerRetryMapsLocked()
	sp.workerStaleWorking["wk-send"] = workerStaleWorkingMark{paneID: "w1:p1", since: now}
	sp.mu.Unlock()

	rec := call(http.MethodPost, "/api/super/send", map[string]any{"to": "wk-send", "text": "try another approach"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/super/send status=%d body=%s", rec.Code, rec.Body.String())
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.st.Workers["wk-send"]
	if w.Status != workerStatusIdle || w.LastError != "" || w.RetryCount != 0 {
		t.Fatalf("superSend worker bad state: %+v", w)
	}
	if _, ok := sp.workerStaleWorking["wk-send"]; ok {
		t.Fatal("superSend must clear workerStaleWorking when leaving error/retrying")
	}
}

func TestWorkerStatusFSMRegressionWorkerSettledGuards(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 30, 0, 0, time.UTC)

	// 1. workerSettled(blocked=false, errorOnly=false) must not clobber a worker
	//    that concurrently transitioned into "error".
	_, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "wk-err-race", paneID: "w1:p1", kind: "claude", status: "idle", screen: "❯ "},
	})
	wErr := &Worker{
		Name:      "wk-err-race",
		Kind:      "claude",
		Thread:    mainThread,
		PaneID:    "w1:p1",
		Status:    workerStatusError,
		LastError: "API Error: 401 Unauthorized",
		CreatedAt: now.Add(-2 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[wErr.Name] = wErr
	sp.mu.Unlock()

	sp.testSettleWorker(context.Background(), wErr, false, workerStatusIdle, false)

	sp.mu.Lock()
	if wErr.Status != workerStatusError || wErr.LastError != "API Error: 401 Unauthorized" {
		sp.mu.Unlock()
		t.Fatalf("workerSettled clobbered error worker: %+v", wErr)
	}
	sp.mu.Unlock()

	// 2. Stale-working retrying worker settling into "waiting" (active background work)
	//    must clear workerStaleWorking cleanly.
	_, sp2, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "wk-bg-stale", paneID: "w2:p1", kind: "claude", status: "idle", screen: "❯ \n1 background task running"},
	})
	wBg := &Worker{
		Name:       "wk-bg-stale",
		Kind:       "claude",
		Thread:     mainThread,
		PaneID:     "w2:p1",
		Status:     workerStatusRetrying,
		LastError:  "API Error: 502",
		RetryCount: 1,
		CreatedAt:  now.Add(-2 * time.Minute),
	}
	sp2.mu.Lock()
	sp2.st.Workers[wBg.Name] = wBg
	sp2.initWorkerRetryMapsLocked()
	sp2.workerStaleWorking[wBg.Name] = workerStaleWorkingMark{paneID: "w2:p1", since: now}
	sp2.mu.Unlock()

	sp2.testSettleWorker(context.Background(), wBg, false, workerStatusIdle, false)

	sp2.mu.Lock()
	defer sp2.mu.Unlock()
	if wBg.Status != workerStatusWaiting || wBg.IdleSince != nil || wBg.LastError != "" || wBg.RetryCount != 0 {
		t.Fatalf("expected clean retrying -> waiting transition, got %+v", wBg)
	}
	if _, ok := sp2.workerStaleWorking[wBg.Name]; ok {
		t.Fatal("workerSettled hasBg branch must clear workerStaleWorking")
	}
}

func TestWorkerStatusFSMRegressionSuperAnswerRaceAndGenerationGuard(t *testing.T) {
	now := time.Now()
	_, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "wk-ans", paneID: "w1:p1", kind: "claude", status: "blocked", screen: "Allow tool?\n❯ 1. Yes\n  2. No"},
	})
	srv := sp.s

	// Verify noteAnsweredLocked marks dirty and guards against Ended workers.
	w1 := &Worker{
		Name:      "wk-ans",
		Kind:      "claude",
		Thread:    mainThread,
		PaneID:    "w1:p1",
		Status:    workerStatusBlocked,
		CreatedAt: now.Add(-time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[w1.Name] = w1
	sp.recordWorkerBlockedAtLocked(w1.Name, now)
	sp.dirty = false
	sp.noteAnsweredLocked(w1)
	if w1.Status != workerStatusIdle || !sp.dirty {
		sp.mu.Unlock()
		t.Fatalf("noteAnsweredLocked failed: status=%q dirty=%v", w1.Status, sp.dirty)
	}
	// Reset to blocked for concurrent HTTP /api/super/answer + stop race test.
	sp.transitionWorkerLiveLocked(w1, workerStatusBlocked, workerTransitionLiveSync, "", now)
	sp.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		body, _ := json.Marshal(map[string]any{"worker": "wk-ans", "choice": "esc"})
		req := httptest.NewRequest(http.MethodPost, "/api/super/answer", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.superAnswer(rec, req)
	}()
	go func() {
		defer wg.Done()
		sp.mu.Lock()
		if stop := sp.beginWorkerStopLocked(w1, now); stop != nil {
			sp.completeWorkerStopLocked(stop, "", nil, now)
			sp.finishWorkerStopAttemptLocked(stop, http.StatusOK, nil)
		}
		sp.mu.Unlock()
	}()
	wg.Wait()

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if !w1.Ended || !w1.Stopped || w1.Status != workerStatusGone {
		t.Fatalf("stopped worker must stay gone after concurrent superAnswer: %+v", w1)
	}
}

func TestWorkerStatusFSMRegressionMemGuardStopCleanupAndRollback(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Now().UTC().Truncate(time.Second)

	// A failed memory-guard close keeps the retry and its queued work.
	localFail := &gcMockNode{
		panes: []gcMockPane{
			{name: "wk-mg-rb", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", sess: "s-rb", screen: "Working"},
		},
		closeErr: errors.New("rpc timeout"),
	}
	_, spFail := newWorkerGCTestEnv(t, localFail, nil)
	spFail.s.herdr.local.conn = newRSSMockConn(localFail, map[string]int{"w1:p1": 2001})
	wRB := &Worker{
		Name:          "wk-mg-rb",
		Kind:          "claude",
		Thread:        mainThread,
		PaneID:        "w1:p1",
		WorkspaceID:   "w1",
		CreatedBy:     routerName,
		CreatedAt:     now.Add(-5 * time.Minute),
		Status:        workerStatusRetrying,
		StartupFailed: true, // synthetic flag to verify rollback preserves it
		Session:       "s-rb",
		RetryCount:    1,
		LastError:     "temporary failure",
	}
	spFail.mu.Lock()
	spFail.st.Workers[wRB.Name] = wRB
	spFail.scheduleWorkerRetryLocked(wRB.Name, time.Hour, wRB.LastError)
	retryTimer, retryGen := spFail.workerRetryTimers[wRB.Name], spFail.workerRetryGen[wRB.Name]
	queued := &Trigger{ID: "queued", Status: "queued", Targets: []string{wRB.Name}}
	spFail.st.Triggers = append(spFail.st.Triggers, queued)
	spFail.threadLocked(mainThread).Subscribers = []string{wRB.Name}
	spFail.mu.Unlock()
	t.Cleanup(spFail.cancelAllWorkerRetries)

	stopped, _ := spFail.stopRunawayWorker(context.Background(), workerRSSStat{
		Worker: wRB, Name: wRB.Name, PaneID: "w1:p1", WorkspaceID: "w1",
		CreatedAt: wRB.CreatedAt, ShellPID: 2001, SampledAt: now,
	}, now)
	if stopped {
		t.Fatal("expected stopRunawayWorker to roll back on closeErr")
	}
	spFail.mu.Lock()
	if wRB.Stopped || wRB.Ended || !wRB.EndedAt.IsZero() || wRB.Status != workerStatusRetrying || !wRB.StartupFailed || wRB.PaneID != "w1:p1" {
		spFail.mu.Unlock()
		t.Fatalf("mem_guard rollback bad state: %+v", wRB)
	}
	if retryTimer == nil || spFail.workerRetryTimers[wRB.Name] != retryTimer || spFail.workerRetryGen[wRB.Name] != retryGen ||
		queued.Status != "queued" || !contains(queued.Targets, wRB.Name) ||
		!contains(spFail.st.Threads[mainThread].Subscribers, wRB.Name) {
		spFail.mu.Unlock()
		t.Fatal("failed memory-guard close discarded retry, queued work or subscription")
	}
	spFail.mu.Unlock()

	// 2. Successful mem_guard stop clears all transient runtime maps (pendingAck, watchdog, staleWorking, etc.).
	localOK := &gcMockNode{
		panes: []gcMockPane{
			{name: "wk-mg-ok", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "working", sess: "s-ok", screen: "Working"},
		},
	}
	_, spOK := newWorkerGCTestEnv(t, localOK, nil)
	spOK.s.herdr.local.conn = newRSSMockConn(localOK, map[string]int{"w2:p1": 2002})
	wOK := &Worker{
		Name:        "wk-mg-ok",
		Kind:        "claude",
		Thread:      mainThread,
		PaneID:      "w2:p1",
		WorkspaceID: "w2",
		CreatedBy:   routerName,
		CreatedAt:   now.Add(-5 * time.Minute),
		Status:      workerStatusWorking,
		Session:     "s-ok",
	}
	spOK.mu.Lock()
	spOK.st.Workers[wOK.Name] = wOK
	spOK.initWorkerRetryMapsLocked()
	spOK.workerPendingAck[wOK.Name] = pendingWorkerDelivery{deliveredAt: now, prompt: "run"}
	spOK.workerWatchdog = map[string]workerWatchdogState{wOK.Name: {alerts: 1}}
	spOK.workerStaleWorking[wOK.Name] = workerStaleWorkingMark{paneID: "w2:p1", since: now}
	spOK.authWallPending = map[string]authWallPendingHit{wOK.Name: {paneID: "w2:p1", firstAt: now}}
	spOK.mu.Unlock()

	stopped, archived := spOK.stopRunawayWorker(context.Background(), workerRSSStat{
		Worker: wOK, Name: wOK.Name, PaneID: "w2:p1", WorkspaceID: "w2",
		CreatedAt: wOK.CreatedAt, ShellPID: 2002, SampledAt: now,
	}, now)
	if !stopped || !archived {
		t.Fatalf("expected stopped=true archived=true, got %v %v", stopped, archived)
	}
	spOK.mu.Lock()
	defer spOK.mu.Unlock()
	if !wOK.Stopped || !wOK.Ended || wOK.Status != workerStatusGone || wOK.PaneID != "" || wOK.WorkspaceID != "" {
		t.Fatalf("mem_guard stop bad final state: %+v", wOK)
	}
	if _, ok := spOK.workerPendingAck[wOK.Name]; ok {
		t.Fatal("mem_guard stop must clear workerPendingAck")
	}
	if _, ok := spOK.workerStaleWorking[wOK.Name]; ok {
		t.Fatal("mem_guard stop must clear workerStaleWorking")
	}
	if _, ok := spOK.workerWatchdog[wOK.Name]; ok {
		t.Fatal("mem_guard stop must clear workerWatchdog")
	}
}

func TestWorkerStatusFSMRegressionRecoverStartingTOCTOU(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{
			name:   "wk-rec-race",
			paneID: "w1:p1",
			wsID:   "w1",
			kind:   "claude",
			status: "blocked",
			screen: "Allow tool?\n❯ 1. Yes\n  2. No",
		},
	})
	w := &Worker{
		Name:        "wk-rec-race",
		Kind:        "claude",
		Thread:      mainThread,
		PaneID:      "w1:p1",
		WorkspaceID: "w1",
		Status:      workerStatusStarting,
		CreatedAt:   now.Add(-2 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.mu.Unlock()

	// Intercept pane.read during recoverStartingWorkers and concurrently
	// transition w from starting -> working to simulate a TOCTOU race.
	var flipMu sync.Mutex
	var flipped bool
	sp.s.herdr.local.conn = &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				if req.Method == "pane.read" {
					flipMu.Lock()
					if !flipped {
						flipped = true
						sp.mu.Lock()
						sp.transitionWorkerLiveLocked(w, workerStatusWorking, workerTransitionLiveSync, "", now)
						sp.mu.Unlock()
					}
					flipMu.Unlock()
				}
				res, herr := mock.handle(req.Method, req.Params)
				env := map[string]any{"id": req.ID}
				if herr != nil {
					env["error"] = map[string]any{"code": "internal", "message": herr.Error()}
				} else {
					env["result"] = res
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}

	sp.recoverStartingWorkers(context.Background())

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Status != workerStatusWorking {
		t.Fatalf("recoverStartingWorkers clobbered worker that already left starting: got %q, want %q", w.Status, workerStatusWorking)
	}
}

type fastFSMTestImporter struct {
	std types.Importer
}

func (f fastFSMTestImporter) Import(path string) (*types.Package, error) {
	if pkg, err := f.std.Import(path); err == nil {
		return pkg, nil
	}
	name := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		name = path[i+1:]
	}
	if strings.HasPrefix(name, "v") && len(name) > 1 && name[1] >= '0' && name[1] <= '9' {
		parts := strings.Split(path, "/")
		if len(parts) >= 2 {
			name = parts[len(parts)-2]
		}
	}
	return types.NewPackage(path, name), nil
}

// TestWorkerStatusSingleWriteEntrypoint enforces statically that no non-test
// Go file writes durable Worker lifecycle fields outside the FSM. Detached
// view copies may populate the fields used by their JSON responses.
func TestWorkerStatusSingleWriteEntrypoint(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.HasSuffix(name, "_darwin.go") || strings.HasSuffix(name, "_windows.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		files = append(files, f)
	}

	info := &types.Info{
		Types: make(map[ast.Expr]types.TypeAndValue),
	}
	conf := types.Config{
		Importer: fastFSMTestImporter{std: importer.Default()},
		Error:    func(error) {},
	}
	pkg, _ := conf.Check("calico", fset, files, info)
	workerObj := pkg.Scope().Lookup("Worker")
	if workerObj == nil {
		t.Fatal("Worker type not found in package calico")
	}
	workerType := workerObj.Type()
	isWorkerType := func(typ types.Type) bool {
		if typ == nil {
			return false
		}
		if ptr, ok := typ.(*types.Pointer); ok {
			typ = ptr.Elem()
		}
		return types.Identical(typ, workerType)
	}

	nodeStr := func(n ast.Node) string {
		var sb strings.Builder
		_ = printer.Fprint(&sb, fset, n)
		return sb.String()
	}

	var violations []string
	var allowedWrites int
	lifecycleFields := map[string]bool{
		"Status": true, "Ended": true, "EndedAt": true, "Stopped": true, "Hibernating": true,
		"StartupFailed": true, "IdleSince": true, "PaneID": true, "WorkspaceID": true,
		"WorkspaceHistory": true, "Machine": true, "Session": true, "RetryCount": true,
		"ReportAt": true, "LastReport": true, "LastError": true, "Note": true, "stopEpoch": true, "bindingAt": true,
	}
	for _, f := range files {
		fname := filepath.Base(fset.Position(f.Pos()).Filename)
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fnName := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				fnName = "(" + nodeStr(fd.Recv.List[0].Type) + ")." + fnName
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				for _, lhs := range as.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || !lifecycleFields[sel.Sel.Name] {
						continue
					}
					if !isWorkerType(info.Types[sel.X].Type) {
						continue
					}
					pos := fset.Position(sel.Pos())
					if fname == "worker_status_fsm.go" && fnName == "(*Super).commitWorkerTransitionLocked" {
						if sel.Sel.Name == "Status" {
							allowedWrites++
						}
						continue
					}
					if fname == "worker_transitions.go" ||
						(fname == "worker_display.go" && fnName == "cloneWorkerForDisplay") {
						continue
					}
					if fname == "super.go" && fnName == "cloneWorker" && sel.Sel.Name != "Status" {
						continue
					}
					if (fname == "superapi_worker_stop.go" && sel.Sel.Name == "Session") ||
						(fname == "superapi.go" && fnName == "slimEndedWorkerView") ||
						(fname == "superapi_workers.go" && fnName == "(*Server).superWorker" && sel.Sel.Name == "Session") ||
						(fname == "mem_guard.go" && fnName == "(*Super).stopRunawayWorker" && sel.Sel.Name == "Session") {
						continue
					}
					violations = append(violations, pos.String()+" in "+fnName+": "+nodeStr(as))
				}
				return true
			})
		}
	}

	if allowedWrites != 2 {
		t.Fatalf("expected a candidate and a committed status write in commitWorkerTransitionLocked, found %d", allowedWrites)
	}
	if len(violations) > 0 {
		t.Fatalf("direct Worker lifecycle writes outside the FSM:\n%s", strings.Join(violations, "\n"))
	}
}
