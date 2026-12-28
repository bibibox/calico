package calico

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// statePass builds snap's state and takes it in as the broadcaster's pass
// does: the one step that moves window clocks.
func (s *Server) statePass(ctx context.Context, snap herdrSnapshot, prune bool) PaneState {
	st := s.stateFromSnapshotWithPrune(ctx, snap, prune)
	if st.OK {
		s.advanceLifecycle(&st, nil, s.dutyNow())
	}
	return st
}

// takeIn takes pane, showing status, in as the broadcaster's pass does.
func takeIn(s *Server, pane, status string) AgentView {
	st := PaneState{OK: true, Agents: []AgentView{{PaneID: pane, IsAgent: true, Foreground: status,
		life: &paneLife{fg: status, failed: status == workerStatusError}}}}
	s.advanceLifecycle(&st, nil, time.Now())
	return st.Agents[0]
}

// A state read, a Worker's view included, shows what the clocks make of each
// pane and moves none, however often it polls: a pane no pass took in yet
// shows as the next would start it, bar off-duty times
// (TestReadMakesUpNoCountdown). Only the broadcaster's pass keeps them; a
// finish read since stays done as its own phase, and a Hub restarting shows
// what it kept before its first pass.
func TestStateReadsMoveNoClocks(t *testing.T) {
	sp, db, _ := newPendingTestEnv(t)
	t0 := time.Now()
	now := t0
	sp.nowFn = func() time.Time { return now }
	kind, mine, wk := "claude", "mine", "wk-1"
	snap := herdrSnapshot{at: t0, panes: []Pane{
		{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: workerStatusDone},
		{ID: "wk:p1", WorkspaceID: "wk", Agent: &kind, AgentStatus: workerStatusDone},
	}, agents: []Agent{
		{Name: &mine, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind},
		{Name: &wk, PaneID: "wk:p1", WorkspaceID: "wk", Agent: &kind},
	}}
	sp.mu.Lock()
	sp.st.Workers[wk] = &Worker{Name: wk, Kind: kind, PaneID: "wk:p1", WorkspaceID: "wk", Status: workerStatusWorking, CreatedAt: t0.Add(-time.Hour)}
	sp.mu.Unlock()
	restart := func() *Server {
		s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
		s.seen.attachDB(db)
		loadAgentBorn(db, s.herdr)
		return s
	}
	s := restart()
	s.herdr.SetBorn("me:p1", true)
	// away < 0: no countdown.
	read := func(why string, at time.Duration, status string, away time.Duration) {
		t.Helper()
		now = t0.Add(at)
		got := map[string]AgentView{}
		for _, a := range s.stateFromSnapshotWithPrune(t.Context(), snap, false).Agents {
			got[a.PaneID] = a
		}
		me, w := got["me:p1"], got["wk:p1"]
		if me.Status != status || w.Status != status || me.Foreground != workerStatusDone || w.Foreground != workerStatusDone ||
			me.Duty != "on" || (away < 0) != (me.Away == nil) || away >= 0 && !me.Away.Equal(t0.Add(away)) {
			t.Fatalf("%s: mine %s (%s) %s duty from %v, worker %s (%s); want %s, countdown from %v",
				why, me.Status, me.Foreground, me.Duty, me.Away, w.Status, w.Foreground, status, away)
		}
	}
	clocks := func() int {
		s.seen.mu.Lock()
		defer s.seen.mu.Unlock()
		return len(s.seen.doneSince) + len(s.seen.errorSince) + len(s.seen.duty)
	}

	for _, at := range []time.Duration{0, 31 * time.Minute, 62 * time.Minute} {
		read("never taken in", at, workerStatusDone, -1)
	}
	if n := clocks(); n != 0 {
		t.Fatalf("reads moved %d clocks", n)
	}
	s.statePass(t.Context(), snap, false)
	if n := clocks(); n != 3 { // both finishes and one off-duty clock
		t.Fatalf("the pass kept %d clocks, want 3", n)
	}
	now = t0.Add(63 * time.Minute)
	s.seenPane(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/seen", strings.NewReader(`{"pane":"me:p1"}`)))
	s.seen.mark("wk:p1")
	read("read", 64*time.Minute, workerStatusIdle, 63*time.Minute)
	s = restart()
	read("read, across a restart before any pass", 65*time.Minute, workerStatusIdle, 63*time.Minute)
}

// A session read long ago and off duty since stays so however many others
// finish and close meanwhile: the cap on the marks kept takes those of panes
// gone, never the oldest of one still open, which would show as a new finish.
func TestOpenPaneKeepsItsReadMarkPastTheCap(t *testing.T) {
	_, db, _ := newPendingTestEnv(t)
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	s.seen.attachDB(db)
	const old = "old:p1"
	s.herdr.SetBorn(old, true)
	t0 := time.Now()
	// pass takes in a list of old and other, both done, at in; it returns old.
	pass := func(in time.Duration, other string) AgentView {
		now := t0.Add(in)
		st := PaneState{OK: true, Agents: []AgentView{{PaneID: old, IsAgent: true, Foreground: workerStatusDone,
			life: &paneLife{fg: workerStatusDone, duty: true, first: true, term: "t-old", fresh: true}}},
			listing: &paneListing{at: now, alive: map[string]bool{old: true, other: true}, listed: func(string) bool { return true }}}
		if other != "" {
			st.Agents = append(st.Agents, AgentView{PaneID: other, IsAgent: true, Foreground: workerStatusDone,
				life: &paneLife{fg: workerStatusDone, managed: true, first: true, term: "t-" + other, fresh: true}})
		}
		s.advanceLifecycle(&st, nil, now)
		return st.Agents[0]
	}
	pass(0, "")
	s.seen.mark(old)
	pass(time.Minute, "")
	if v := pass(32*time.Minute, ""); v.Status != workerStatusIdle || v.Duty != "off" {
		t.Fatalf("read half an hour ago: %s, %s duty; want idle, off", v.Status, v.Duty)
	}
	for i := range seenPanesMaxEntries + 5 {
		other := fmt.Sprintf("w%d:p1", i)
		v := pass(time.Hour+time.Duration(i)*time.Minute, other)
		s.seen.mark(other)
		if v.Status != workerStatusIdle || v.Duty != "off" {
			t.Fatalf("after %d others finished: %s, %s duty; want idle, off", i+1, v.Status, v.Duty)
		}
	}
	s.seen.mu.Lock()
	defer s.seen.mu.Unlock()
	if d, a := len(s.seen.doneSince), len(s.seen.at); d > seenPanesMaxEntries+2 || a > seenPanesMaxEntries+2 {
		t.Fatalf("%d finish and %d read marks kept, want about %d", d, a, seenPanesMaxEntries)
	}
}

// A read shows an own personal session no pass has counted down on duty, with
// no countdown or activity time made up at the read, however often it polls.
// The pass's countdown, which a read then shows, is one to clock out of.
func TestReadMakesUpNoCountdown(t *testing.T) {
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	const pane = "me:p1"
	s.herdr.SetBorn(pane, true)
	idle := func() AgentView {
		return AgentView{PaneID: pane, IsAgent: true, Foreground: workerStatusIdle, life: &paneLife{fg: workerStatusIdle, duty: true}}
	}
	read := func(now time.Time) AgentView {
		v := idle()
		s.seen.look(&v, now)
		return v
	}
	t0 := time.Now()
	for _, at := range []time.Duration{0, time.Minute} {
		if v := read(t0.Add(at)); v.Duty != "on" || v.Away != nil || v.OffAt != nil || v.Updated != nil || len(s.seen.duty) != 0 {
			t.Fatalf("read %v in, before any pass: %+v", at, v)
		}
	}
	now := t0.Add(2 * time.Minute)
	st := PaneState{OK: true, Agents: []AgentView{idle()}}
	s.advanceLifecycle(&st, nil, now)
	a, v := st.Agents[0], read(now.Add(time.Second))
	if a.Away == nil || !a.Away.Equal(now) || a.Updated == nil || !a.Updated.Equal(now) || v.Away == nil || !v.Away.Equal(now) ||
		!s.seen.clockOut(pane, *v.Away, now.Add(time.Second)) {
		t.Fatalf("the pass shows %+v, a read then %+v; want the pass's countdown to clock out of", a, v)
	}
}

// An own personal session's finish alerts as its reply ends, background work
// running or not. That work keeps it on duty as work does, read or not,
// however long: no activity time to sort it by and no countdown, both starting
// once the work ends. Reading it alerts nothing more. A pane its machine's
// failed read keeps moves nothing and its episode stays open. Another run in the pane (a /new) starts its clocks
// over: an error read in the last run is news in this one.
func TestPaneLifecycleBackgroundStaleAndNewRun(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	t0 := time.Now()
	now := t0
	sp.nowFn = func() time.Time { return now }
	s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
	const pane = "me:p1"
	s.herdr.SetBorn(pane, true)
	born := s.herdr.BornAt(pane)
	var prev *PaneState
	pass := func(at time.Duration, status string, bg, stale bool, binding string) AgentView {
		t.Helper()
		now = t0.Add(at)
		st := &PaneState{OK: true, Agents: []AgentView{{PaneID: pane, IsAgent: true, Foreground: status, Background: bg, Stale: stale,
			Binding: binding, CreatedAt: &born, life: &paneLife{fg: status, failed: status == workerStatusError, run: born, errRun: born, duty: true}}}}
		s.advanceLifecycle(st, prev, now)
		s.markPaneTransitions(st, prev, nil)
		prev = st
		return st.Agents[0]
	}
	clock := func() paneDuty {
		s.seen.mu.Lock()
		defer s.seen.mu.Unlock()
		return s.seen.duty[pane]
	}
	m := time.Minute

	pass(0, workerStatusWorking, false, false, "b1")
	a := pass(m, workerStatusDone, true, false, "b1")
	if a.Status != workerStatusDone || a.Transition != transitionDone || a.Duty != "on" || a.Away != nil || a.Updated != nil {
		t.Fatalf("a reply done, its background work running: %+v", a)
	}
	episode, held := a.TransitionID, clock()
	if a = pass(m+30*time.Second, workerStatusDone, true, true, "b1"); a.TransitionID != episode || clock() != held {
		t.Fatalf("a kept sample: %+v, clock %+v; want episode %s and clock %+v as they stood", a, clock(), episode, held)
	}
	now = t0.Add(2 * m)
	s.seenPane(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/seen", strings.NewReader(`{"pane":"me:p1"}`)))
	a = pass(3*m, workerStatusDone, true, false, "b1")
	if a.Status != workerStatusIdle || a.Foreground != workerStatusDone || a.TransitionID != transitionIDNone || a.Away != nil ||
		a.Updated != nil || s.seen.clockOut(pane, t0.Add(2*m), now) {
		t.Fatalf("read, its background work running: %+v", a)
	}
	if a = pass(40*m, workerStatusDone, true, false, "b1"); a.Duty != "on" || a.Away != nil || a.Updated != nil || a.TransitionID != transitionIDNone {
		t.Fatalf("background work holds it on duty: %+v", a)
	}
	if a = pass(41*m, workerStatusDone, false, false, "b1"); a.Away == nil || !a.Away.Equal(t0.Add(41*m)) ||
		a.Updated == nil || !a.Updated.Equal(t0.Add(41*m)) || a.TransitionID != transitionIDNone {
		t.Fatalf("its background work ended: %+v", a)
	}
	if a = pass(71*m, workerStatusDone, false, false, "b1"); a.Duty != "off" {
		t.Fatalf("30 minutes after its background work ended: %+v", a)
	}

	pass(80*m, workerStatusWorking, false, false, "b1")
	if a = pass(81*m, workerStatusError, false, false, "b1"); a.Transition != transitionError || a.Seen {
		t.Fatalf("failed: %+v", a)
	}
	s.seen.mark(pane)
	if a = pass(82*m, workerStatusError, false, false, "b1"); !a.Seen || a.TransitionID != transitionIDNone {
		t.Fatalf("its error read: %+v", a)
	}
	if a = pass(83*m, workerStatusError, false, false, "b2"); a.Seen || a.Duty != "on" || a.Away != nil || a.Updated == nil || !a.Updated.Equal(t0.Add(83*m)) {
		t.Fatalf("another run's error, the last run's read: %+v", a)
	}
}

// A /new no state before shows (a Hub restart, the pane missing from the last
// one) starts the clocks over all the same: they keep the run they were kept
// for. A read shows the new run on duty with no countdown, its first pass
// counts from itself and finds nothing to release; the same run across a
// restart keeps its clock, and an unknown or kept sample loses no run known:
// the next run, the state before showing no binding, alerts nothing of the
// last run's and takes none of its rounds.
func TestPaneLifecycleReboundAcrossRestart(t *testing.T) {
	_, db, _ := newPendingTestEnv(t)
	h := newHerdr("", "local", t.TempDir())
	const pane = "me:p1"
	h.SetBorn(pane, true)
	born := h.BornAt(pane)
	restart := func() *Server {
		s := &Server{herdr: h}
		s.seen.attachDB(db)
		return s
	}
	view := func(binding string, stale bool) AgentView {
		return AgentView{PaneID: pane, IsAgent: true, Foreground: workerStatusIdle, Binding: binding, Stale: stale,
			life: &paneLife{fg: workerStatusIdle, run: born, errRun: born, duty: true, first: true, term: "t1", fresh: !stale}}
	}
	pass := func(s *Server, binding string, stale bool, now time.Time) AgentView {
		st := PaneState{OK: true, Agents: []AgentView{view(binding, stale)}}
		s.advanceLifecycle(&st, nil, now)
		return st.Agents[0]
	}
	read := func(s *Server, binding string, now time.Time) AgentView {
		v := view(binding, false)
		s.seen.look(&v, now)
		return v
	}
	t0 := time.Now()
	s := restart()
	pass(s, "b1", false, t0)
	if a := pass(s, "b1", false, t0.Add(31*time.Minute)); a.Duty != "off" {
		t.Fatalf("b1 settled 31 minutes: %+v", a)
	}
	s = restart()
	now := t0.Add(40 * time.Minute)
	if v := read(s, "b1", now); v.Duty != "off" {
		t.Fatalf("the same run across a restart: %+v", v)
	}
	if v := read(s, "b2", now); v.Duty != "on" || v.Away != nil || v.OffAt != nil || v.Updated != nil {
		t.Fatalf("a /new across a restart, read before any pass: %+v", v)
	}
	if a := pass(s, "b2", false, now); a.Duty != "on" || a.Away == nil || !a.Away.Equal(now) || a.Updated == nil ||
		!a.Updated.Equal(now) || s.seen.offForGood(pane, now, now) {
		t.Fatalf("its first pass, no state before: %+v", a)
	}
	pass(s, "", false, now.Add(time.Minute))
	pass(s, "b3", true, now.Add(time.Minute))
	if b := s.seen.first[pane].Binding; b != "b2" {
		t.Fatalf("an unknown and a kept sample left the run %q, want b2", b)
	}

	// The state before shows it working, its binding unknown; this one b4
	// done: a first look at b4, the round worked saw b2's.
	unknown := PaneState{OK: true, Agents: []AgentView{view("", false)}}
	unknown.Agents[0].Foreground, unknown.Agents[0].life.fg = workerStatusWorking, workerStatusWorking
	s.advanceLifecycle(&unknown, nil, now.Add(2*time.Minute))
	st := PaneState{OK: true, Agents: []AgentView{view("b4", false)}}
	st.Agents[0].Foreground, st.Agents[0].life.fg = workerStatusDone, workerStatusDone
	worked := map[string]bool{pane: true}
	s.advanceLifecycle(&st, &unknown, now.Add(3*time.Minute))
	s.markPaneTransitions(&st, &unknown, worked)
	if a := st.Agents[0]; a.Transition != "" || a.TransitionID != transitionIDNone || worked[pane] {
		t.Fatalf("b2, unknown working, then b4 done: %+v, worked %v; want no alert and no round of b2's", a, worked)
	}
}
