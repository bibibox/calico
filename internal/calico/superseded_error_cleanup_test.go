package calico

import (
	"context"
	"slices"
	"testing"
	"time"
)

func newSupersededCleanupEnv(t *testing.T) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	sp := &Super{
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	return &Server{sup: sp}, sp
}

// TestCleanupSupersededErrorWorkersStopsStaleSameTopic covers the normal path:
// a lingering same-topic error worker is stopped when a fresh relay worker
// takes over the topic.
func TestCleanupSupersededErrorWorkersStopsStaleSameTopic(t *testing.T) {
	t.Parallel()
	s, sp := newSupersededCleanupEnv(t)
	now := time.Now()
	newW := &Worker{Name: "relay-new", Kind: "claude", Thread: mainThread, Topic: "fix importer",
		CreatedBy: routerName, CreatedAt: now, Status: "idle"}
	stale := &Worker{Name: "relay-old", Kind: "claude", Thread: mainThread, Topic: "fix importer",
		CreatedBy: routerName, CreatedAt: now.Add(-10 * time.Minute), Status: "error"}
	sp.st.Workers = map[string]*Worker{"relay-new": newW, "relay-old": stale}

	stopped := s.cleanupSupersededErrorWorkers(context.Background(), sp.testWorkerObservation(newW).workerRef)
	if !slices.Equal(stopped, []string{"relay-old"}) {
		t.Fatalf("stopped = %v, want [relay-old]", stopped)
	}
	if !stale.Stopped || !stale.Ended || stale.Status != "gone" {
		t.Fatalf("stale worker = stopped=%v ended=%v status=%q, want stopped/gone", stale.Stopped, stale.Ended, stale.Status)
	}
	if newW.Stopped || newW.Ended {
		t.Fatalf("fresh relay worker was stopped by cleanup: %+v", newW)
	}
}

// TestSupersededErrorStopGuardRejectsRace exercises the atomic precondition that
// runs right before stopping a captured target. A worker that woke up, was
// replaced, changed topic, or whose fresh relay worker went away must not be
// killed by the stale snapshot.
func TestSupersededErrorStopGuardRejectsRace(t *testing.T) {
	t.Parallel()
	_, sp := newSupersededCleanupEnv(t)
	now := time.Now()
	newW := &Worker{Name: "relay-new", Kind: "claude", Thread: mainThread, Topic: "fix importer",
		CreatedBy: routerName, CreatedAt: now, Status: "idle"}
	target := &Worker{Name: "relay-old", Kind: "claude", Thread: mainThread, Topic: "fix importer",
		CreatedBy: routerName, CreatedAt: now.Add(-10 * time.Minute), Status: "error"}
	sp.st.Workers = map[string]*Worker{"relay-new": newW, "relay-old": target}

	guard := supersededErrorStopGuard(sp, sp.testWorkerObservation(target).workerRef, sp.testWorkerObservation(newW).workerRef, normalizeTopicKey(target.Topic))
	if !guard(target) {
		t.Fatal("guard rejected an unchanged error target, want true")
	}

	// The worker woke up / was revived after the snapshot: keep it alive.
	target.Status = "working"
	if guard(target) {
		t.Fatal("guard accepted a revived (working) worker, want false")
	}
	target.Status = "error"

	// The fresh relay worker went away: do not touch the old one either.
	newW.Stopped = true
	if guard(target) {
		t.Fatal("guard accepted while the fresh relay worker was stopped, want false")
	}
	newW.Stopped = false

	// The topic changed under us.
	target.Topic = "something else"
	if guard(target) {
		t.Fatal("guard accepted a target that moved to another topic, want false")
	}
	target.Topic = "fix importer"

	// The name now points at a different *Worker (replacement with same name).
	replacement := *target
	replacement.CreatedAt = target.CreatedAt.Add(time.Minute)
	if guard(&replacement) {
		t.Fatal("guard accepted a replacement worker, want false")
	}
	if !guard(target) {
		t.Fatal("guard rejected the original target after transient checks, want true")
	}
}

// TestStopWorkerGuardedSkipsWhenPreconditionFails proves the guard is evaluated
// under the lock before any state is mutated: a rejected guard returns a
// skipped result and leaves the worker untouched.
func TestStopWorkerGuardedSkipsWhenPreconditionFails(t *testing.T) {
	t.Parallel()
	s, sp := newSupersededCleanupEnv(t)
	w := &Worker{Name: "wk-race", Kind: "claude", Thread: mainThread, Status: "error", CreatedAt: time.Now()}
	sp.st.Workers = map[string]*Worker{"wk-race": w}

	code, res := s.stopWorkerGuarded(context.Background(), "wk-race", true, func(*Worker) bool { return false })
	if code != 409 {
		t.Fatalf("stopWorkerGuarded code = %d, want 409", code)
	}
	if skipped, _ := res["skipped"].(bool); !skipped {
		t.Fatalf("stopWorkerGuarded res = %v, want skipped=true", res)
	}
	if w.Stopped || w.Ended || w.Status != "error" {
		t.Fatalf("worker mutated despite skipped stop: stopped=%v ended=%v status=%q", w.Stopped, w.Ended, w.Status)
	}
}
