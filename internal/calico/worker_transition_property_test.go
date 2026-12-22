package calico

import (
	"fmt"
	"maps"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

var workerPropertyEvents = []string{"working", "retry", "report", "settle", "stop", "rollback", "stop-complete", "gc", "gc-abort", "gc-complete", "respawn"}

func TestWorkerTransitionSequences(t *testing.T) {
	t.Run("exhaustive", func(t *testing.T) {
		// Every length-four sequence, including invalid events in each phase.
		n := len(workerPropertyEvents)
		for i := 0; i < n*n*n*n; i++ {
			runWorkerTransitionSequence(t, []int{i % n, i / n % n, i / (n * n) % n, i / (n * n * n)})
		}
	})
	t.Run("random", func(t *testing.T) {
		for _, seed := range []int64{1, 17, 53, 101, 307, 701, 997, 2026} {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				rng := rand.New(rand.NewSource(seed))
				events := make([]int, 256)
				for i := range events {
					events[i] = rng.Intn(len(workerPropertyEvents))
				}
				runWorkerTransitionSequence(t, events)
			})
		}
	})
}

func runWorkerTransitionSequence(t *testing.T, events []int) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sp := &Super{st: &State{Workers: map[string]*Worker{}, Threads: map[string]*Thread{}}}
	defer sp.cancelAllWorkerRetries()
	sp.mu.Lock()
	defer sp.mu.Unlock()

	spawn := func() *Worker {
		w := &Worker{Name: "task", Kind: "claude", PaneID: "ws:p1", WorkspaceID: "ws", Session: "session", CreatedAt: now, Status: workerStatusIdle, IdleSince: &now}
		sp.installWorkerGenerationLocked(w)
		sp.st.Threads["thread"] = &Thread{Subscribers: []string{w.Name}}
		sp.st.Triggers = nil
		return w
	}
	w := spawn()
	want, beforeStop := workerStatusIdle, ""
	var stopped, ended, hibernating, reported bool
	var stop *workerStop
	var gcRef workerRef
	var endAt time.Time
	for step, event := range events {
		now = now.Add(time.Second)
		before := cloneWorker(w)
		ref := sp.workerRefLocked(w)
		timer, retryGen := sp.workerRetryTimers[w.Name], sp.workerRetryGen[w.Name]
		accepted, legal := false, false
		live := !ended && !hibernating
		switch workerPropertyEvents[event] {
		case "working":
			legal = live
			accepted = sp.transitionWorkerLiveLocked(w, workerStatusWorking, workerTransitionLiveSync, "", now)
			if legal {
				want = workerStatusWorking
			}
		case "retry":
			legal = live
			accepted = sp.transitionWorkerAPIErrorLocked(w, "temporary failure", true, time.Hour)
			if legal {
				want = workerStatusRetrying
			}
		case "report":
			legal = true
			accepted = sp.recordWorkerReportLocked(w, "progress", now)
			reported = true
			if live && want == workerStatusRetrying {
				want = workerStatusDone
			}
		case "settle":
			legal = live
			accepted = sp.transitionWorkerSettledLocked(w, workerStatusIdle, now)
			if legal {
				want = workerStatusIdle
			}
		case "stop":
			legal = stop == nil
			if attempt := sp.beginWorkerStopLocked(w, now); attempt != nil {
				stop, accepted = attempt, true
			}
			if legal {
				beforeStop = want
				if !ended {
					endAt = now
				}
				want, stopped, ended, hibernating = workerStatusGone, true, true, false
			}
		case "rollback":
			legal = stop != nil
			if legal {
				accepted = sp.rollbackWorkerStopLocked(w, stop, "", "", nil, time.Time{})
				want, stopped, ended, hibernating = beforeStop, stop.before.Stopped, stop.before.Ended, stop.before.Hibernating
				endAt = stop.before.EndedAt
				sp.finishWorkerStopAttemptLocked(stop, 409, nil)
				stop = nil
			} else {
				accepted = sp.rollbackWorkerStopLocked(w, nil, "", "", nil, time.Time{})
			}
		case "stop-complete":
			legal = stop != nil
			if legal {
				accepted = sp.completeWorkerStopLocked(stop, stop.before.Session, nil, now)
				sp.finishWorkerStopAttemptLocked(stop, 200, nil)
				stop = nil
			}
		case "gc":
			legal = live && (want == workerStatusIdle || want == workerStatusDone)
			accepted = sp.beginWorkerHibernationLocked(w, w.Session, false)
			if legal {
				hibernating = true
				gcRef = sp.workerRefLocked(w)
			}
		case "gc-abort":
			legal = hibernating && gcRef.stopEpoch == ref.stopEpoch
			accepted = sp.abortWorkerHibernationLocked(gcRef, true, now)
			if legal {
				hibernating = false
			}
		case "gc-complete":
			legal = hibernating && gcRef.stopEpoch == ref.stopEpoch
			accepted = sp.completeWorkerHibernationLocked(gcRef, false, now, now)
			if legal {
				hibernating, ended, endAt = false, true, now
				want = workerStatusIdle
				if reported {
					want = workerStatusDone
				}
			}
		case "respawn":
			legal = ended && !hibernating
			if legal {
				w = spawn()
				accepted = true
				if stop != nil {
					if sp.completeWorkerStopLocked(stop, "", nil, now) {
						t.Fatalf("events=%v step=%d: stale stop reached successor", events, step)
					}
					sp.finishWorkerStopAttemptLocked(stop, 200, nil)
					stop = nil
				}
				if sp.workerForRefLocked(ref) != nil || sp.completeWorkerHibernationLocked(gcRef, false, now, now) {
					t.Fatalf("events=%v step=%d: replaced generation is still reachable", events, step)
				}
				want, stopped, ended, hibernating, reported = workerStatusIdle, false, false, false, false
				endAt = time.Time{}
			}
		}
		if accepted != legal {
			t.Fatalf("events=%v step=%d (%s): accepted=%v want %v (before=%+v)", events, step, workerPropertyEvents[event], accepted, legal, before)
		}
		if !accepted && (!reflect.DeepEqual(w, before) || timer != sp.workerRetryTimers[w.Name] || retryGen != sp.workerRetryGen[w.Name]) {
			t.Fatalf("events=%v step=%d (%s): rejected event changed worker or retry state", events, step, workerPropertyEvents[event])
		}
		if w.Status != want || w.Stopped != stopped || w.Ended != ended || w.Hibernating != hibernating || !w.EndedAt.Equal(endAt) {
			t.Fatalf("events=%v step=%d (%s): worker=%+v, want status=%s stopped=%v ended=%v hibernating=%v endAt=%v",
				events, step, workerPropertyEvents[event], w, want, stopped, ended, hibernating, endAt)
		}
		if errs := sp.checkWorkerStatusInvariantsLocked(w); len(errs) > 0 {
			t.Fatalf("events=%v step=%d (%s): %v", events, step, workerPropertyEvents[event], errs)
		}
		if ended && stop == nil && (w.PaneID != "" || w.WorkspaceID != "" || len(sp.st.Threads["thread"].Subscribers) != 0) {
			t.Fatalf("events=%v step=%d (%s): closed worker retains binding or subscription", events, step, workerPropertyEvents[event])
		}
	}
}

func TestRejectedWorkerTransitionPreservesCompanionState(t *testing.T) {
	now := time.Now()
	sp := newWorkerStatusFSMTestSuper(t, now)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := &Worker{Name: "task", Status: workerStatusRetrying, PaneID: "ws:p1", RetryCount: 1, LastError: "temporary failure"}
	sp.installWorkerGenerationLocked(w)
	sp.scheduleWorkerRetryLocked(w.Name, time.Hour, w.LastError)
	defer sp.cancelWorkerRetryLocked(w.Name)
	timer, gen := sp.workerRetryTimers[w.Name], maps.Clone(sp.workerRetryGen)
	before := cloneWorker(w)
	bad := *w
	bad.IdleSince, bad.PaneID, bad.RetryCount = &now, "other:p1", 0
	var violations int
	restore := setWorkerStatusViolationHookForTest(func(string) { violations++ })
	defer restore()
	if sp.commitWorkerTransitionLocked(w, bad, workerStatusStarting, workerTransitionLiveSync) ||
		sp.commitWorkerTransitionLocked(w, bad, workerStatusWorking, workerTransitionLiveSync) {
		t.Fatal("allowed an invalid edge or companion state")
	}
	if violations != 2 || !reflect.DeepEqual(w, before) ||
		timer != sp.workerRetryTimers[w.Name] || !maps.Equal(gen, sp.workerRetryGen) {
		t.Fatalf("rejected transition mutated the worker or retry: worker=%+v violations=%d", w, violations)
	}
}
