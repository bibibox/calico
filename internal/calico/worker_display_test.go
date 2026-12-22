package calico

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestWorkerDisplayRESTUsesSamePrecedence(t *testing.T) {
	name, kind := "task", "claude"
	s, sp := newWorkerGCTestEnv(t, &gcMockNode{
		panes: []gcMockPane{{name: name, paneID: "ws:p1", wsID: "ws", kind: kind, status: "idle", sess: "session"}},
	}, nil)
	now := time.Now()
	sp.mu.Lock()
	worker := &Worker{Name: name, Label: "task label", Kind: kind, PaneID: "ws:p1", WorkspaceID: "ws", Session: "session",
		CreatedAt: now.Add(-time.Minute), Status: workerStatusRetrying, LastError: "temporary failure", RetryCount: 2}
	sp.installWorkerGenerationLocked(worker)
	sp.mu.Unlock()

	super := httptest.NewRecorder()
	s.superSnapshot(super, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	state := httptest.NewRecorder()
	s.getState(state, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	var sv superView
	var ps PaneState
	if err := json.Unmarshal(super.Body.Bytes(), &sv); err != nil || super.Code != http.StatusOK || len(sv.Workers) != 1 {
		t.Fatalf("super response: code=%d workers=%d err=%v", super.Code, len(sv.Workers), err)
	}
	if err := json.Unmarshal(state.Body.Bytes(), &ps); err != nil || state.Code != http.StatusOK || len(ps.Agents) != 1 {
		t.Fatalf("state response: code=%d agents=%d err=%v", state.Code, len(ps.Agents), err)
	}
	w, a := sv.Workers[0], ps.Agents[0]
	if a.Status != workerStatusRetrying || w.Status != a.Status || a.DisplayStatus != a.Status || w.DisplayStatus != a.Status || a.LastError != w.LastError ||
		a.RetryCount != w.RetryCount || a.PaneID != w.PaneID || a.Session != w.Session || a.Label != w.Label {
		t.Fatalf("REST worker snapshots disagree: super=%+v state=%+v", w, a)
	}
}

func TestWorkerGroupSharedAcrossSnapshots(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	kind, snap := "codex", herdrSnapshot{at: now}
	sp.mu.Lock()
	sp.st.Workers["wk-e1"] = &Worker{Name: "wk-e1", Kind: kind, PaneID: "e1:p1", WorkspaceID: "e1", Status: workerStatusError, Topic: "Deploy API", CreatedAt: now.Add(-time.Hour)}
	sp.st.Workers["wk-e2"] = &Worker{Name: "wk-e2", Kind: kind, PaneID: "e2:p1", WorkspaceID: "e2", Status: workerStatusError, Topic: "Deploy API", CreatedAt: now.Add(-time.Hour), Ended: true}
	// A newer same-topic worker without a pane takes over wk-e1's unseen error.
	sp.st.Workers["wk-new"] = &Worker{Name: "wk-new", Kind: kind, Status: workerStatusDone, Topic: "deploy api", CreatedAt: now.Add(-time.Minute)}
	sp.mu.Unlock()
	for _, ws := range []string{"e1", "e2", "ext"} { // wk-ext is unmanaged; every pane reports done
		name, pane := "wk-"+ws, ws+":p1"
		snap.panes = append(snap.panes, Pane{ID: pane, WorkspaceID: ws, Agent: &kind, AgentStatus: workerStatusDone})
		snap.agents = append(snap.agents, Agent{Name: &name, PaneID: pane, WorkspaceID: ws, Agent: &kind})
	}
	var workers workerStateSnap
	s.superStateFromLive(t.Context(), nil, snap.workerLiveSnapshot(), superStateOpts{}, &workers)
	want := map[string]string{"e1:p1": "recent", "e2:p1": "", "ext:p1": ""} // ended and unmanaged rows get no group
	for _, ps := range []PaneState{s.stateFromSnapshotWithWorkers(t.Context(), snap, false, workers, now), s.stateFromSnapshotWithPrune(t.Context(), snap, false)} {
		got := map[string]string{}
		for _, a := range ps.Agents {
			got[a.PaneID] = a.WorkerGroup
		}
		if !maps.Equal(got, want) {
			t.Fatalf("worker groups = %v, want %v", got, want)
		}
	}
}

func TestWorkerGroupTakeover(t *testing.T) {
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	newer := base.Add(time.Millisecond)
	cand := func(name, pane string, created time.Time) *Worker {
		return &Worker{Name: name, Kind: "claude", PaneID: pane, Status: workerStatusWorking, Topic: "deploy api", CreatedAt: created}
	}
	check := func(why, row, want string, seen bool, others ...*Worker) {
		for pass := range 2 { // pass 1 adds in reverse and takes the e1:p1 row's topic and creation time from the view
			var snap workerStateSnap
			for _, w := range others {
				snap.add(w, workerDisplayStatus{display: w.Status}, w.PaneID)
			}
			wk, v := workerPaneDisplay{topic: "Deploy API", createdAt: base}, &AgentView{PaneID: "e1:p1", DisplayStatus: row, Seen: seen}
			if pass == 1 {
				wk, v.Topic, v.CreatedAt = workerPaneDisplay{}, "deploy  api", &base
			}
			if got := snap.workerGroup(wk, v); got != want {
				t.Fatalf("%s (pass %d): group = %q, want %q", why, pass, got, want)
			}
			slices.Reverse(others)
		}
	}
	relay, ended, web := cand("wk-relay", "e2:p1", newer), cand("wk-ended", "e2:p1", newer), cand("wk-web", "e2:p1", newer)
	ended.Ended, web.Topic = true, "deploy web"
	check("unseen error", workerStatusError, "active", false)
	check("seen error", workerStatusError, "recent", true)
	for row, want := range map[string]string{workerStatusDone: "active", workerStatusRetrying: "active", workerStatusIdle: "hidden", workerStatusGone: "hidden"} {
		check(row+" row", row, want, true, relay) // only errors are acknowledged or taken over
	}
	check("same millisecond", workerStatusError, "active", false, cand("wk-ms", "e2:p1", base.Add(999*time.Microsecond)))
	check("older", workerStatusError, "active", false, cand("wk-older", "e2:p1", base.Add(-time.Second)))
	check("ended", workerStatusError, "active", false, ended)
	check("router", workerStatusError, "active", false, cand(routerName, "e2:p1", newer))
	check("other topic", workerStatusError, "active", false, web)
	check("same pane", workerStatusError, "active", false, cand("wk-alias", "e1:p1", newer))
	check("same pane ahead of an older relay", workerStatusError, "active", false,
		cand("wk-alias", "e1:p1", newer.Add(2*time.Millisecond)), cand("wk-alias2", "e1:p1", newer), cand("wk-old", "x3:p1", base))
	check("same pane ahead of a newer relay", workerStatusError, "recent", false, cand("wk-alias", "e1:p1", newer.Add(time.Millisecond)), relay)
	check("relay without a pane", workerStatusError, "recent", false, cand("wk-unbound", "", newer))
	for status, want := range map[string]string{
		workerStatusError: "active", workerStatusIdle: "active", workerStatusUnknown: "active", workerStatusFailed: "active", workerStatusWorking: "recent",
		workerStatusStarting: "recent", workerStatusWaiting: "recent", workerStatusRetrying: "recent", workerStatusBlocked: "recent", workerStatusDone: "recent",
	} {
		check(status+" relay", workerStatusError, want, false, &Worker{Name: "wk-" + status, PaneID: "e2:p1", Status: status, Topic: "  DEPLOY\tAPI ", CreatedAt: newer})
	}
}

func TestWorkerDisplayStatusPrecedence(t *testing.T) {
	cases := []struct {
		name, worker, live, want, display string
		stale, quiet, ended               bool
		silenced                          bool
	}{
		{name: "retry beats idle", worker: "retrying", live: "idle", want: "retrying"},
		{name: "error beats unknown", worker: "error", live: "unknown", want: "error"},
		{name: "verified stale working", worker: "retrying", live: "working", want: "retrying", stale: true},
		{name: "fresh work", worker: "retrying", live: "working", want: "working"},
		{name: "waiting beats done", worker: "waiting", live: "done", want: "waiting"},
		{name: "live ask", worker: "retrying", live: "blocked", want: "blocked"},
		{name: "silenced ask", worker: "starting", live: "blocked", want: "blocked", display: "working", quiet: true, silenced: true},
		{name: "booting shell", worker: "", live: "shell", want: "starting"},
		{name: "startup detector drop", worker: "starting", live: "unknown", want: "starting"},
		{name: "stopped", worker: "gone", live: "working", want: "gone", ended: true},
		{name: "hibernated history", worker: "done", live: "blocked", want: "done", display: "gone", ended: true, quiet: true},
		{name: "ended failure", worker: "failed", live: "idle", want: "failed", ended: true},
		{name: "ended error", worker: "error", live: "idle", want: "error", ended: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			worker := &Worker{Kind: "claude", Status: tc.worker, Ended: tc.ended}
			got := resolveWorkerDisplayStatus(worker, tc.live, tc.stale, tc.quiet)
			display := firstNonEmpty(tc.display, tc.want)
			if got.status != tc.want || got.askSilenced != tc.silenced || got.display != display {
				t.Fatalf("display = %+v, want status=%q ask_silenced=%v display=%q", got, tc.want, tc.silenced, display)
			}
		})
	}
}

func TestWorkerDisplaySharesBindingAcrossSnapshots(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	now := time.Now()
	sp.nowFn = func() time.Time { return now }

	name, kind := "task", "claude"
	oldPane, newPane := "old:p1", "new:p1"
	old := &Worker{Name: name, Kind: kind, PaneID: oldPane, WorkspaceID: "old", Session: "old-session", CreatedAt: now.Add(-time.Minute), Status: workerStatusIdle}
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(old)
	ref := sp.workerRefLocked(old)
	if !sp.transitionWorkerAPIErrorLocked(old, "temporary failure", true, time.Hour) {
		t.Fatal("old worker did not enter retrying")
	}
	sp.workerStaleWorking[name] = workerStaleWorkingMark{paneID: oldPane}
	sp.mu.Unlock()

	pane := func(id, ws, status string) Pane {
		return Pane{ID: id, WorkspaceID: ws, Agent: &kind, AgentStatus: status}
	}
	agent := func(p Pane, session string) Agent {
		return Agent{
			Name: &name, PaneID: p.ID, WorkspaceID: p.WorkspaceID, Agent: &kind, AgentStatus: p.AgentStatus,
			Session: &struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}{Kind: "id", Value: session},
		}
	}
	makeSnap := func(at time.Time, p Pane, session string) herdrSnapshot {
		return herdrSnapshot{at: at, panes: []Pane{p}, agents: []Agent{agent(p, session)}}
	}
	assertView := func(snap herdrSnapshot, expectedPane, expectedStatus string, expectedSilence bool) PaneState {
		t.Helper()
		var workers workerStateSnap
		sv := s.superStateFromLive(t.Context(), nil, snap.workerLiveSnapshot(), superStateOpts{}, &workers)
		ps := s.stateFromSnapshotWithWorkers(t.Context(), snap, false, workers, now)
		rest := s.stateFromSnapshotWithPrune(t.Context(), snap, false)
		if len(sv.Workers) != 1 {
			t.Fatalf("super view has %d workers, want 1", len(sv.Workers))
		}
		expectedDisplay := expectedStatus
		if expectedSilence {
			expectedDisplay = workerStatusWorking
		}
		if sv.Workers[0].PaneID != expectedPane || sv.Workers[0].Status != expectedStatus ||
			sv.Workers[0].AskSilenced != expectedSilence || sv.Workers[0].DisplayStatus != expectedDisplay {
			t.Fatalf("super view = %+v, want pane=%q status=%q ask_silenced=%v display=%q", sv.Workers[0], expectedPane, expectedStatus, expectedSilence, expectedDisplay)
		}
		if len(ps.Agents) != len(rest.Agents) {
			t.Fatalf("shared view and REST have different agents: %+v / %+v", ps.Agents, rest.Agents)
		}
		for i, a := range ps.Agents {
			if a.Status != rest.Agents[i].Status || a.AskSilenced != rest.Agents[i].AskSilenced || a.DisplayStatus != rest.Agents[i].DisplayStatus ||
				a.RetryCount != rest.Agents[i].RetryCount || a.Label != rest.Agents[i].Label {
				t.Fatalf("shared view and REST state disagree: %+v / %+v", a, rest.Agents[i])
			}
			if _, ok := workers.byPane[a.PaneID]; ok && a.PaneID == expectedPane &&
				(a.Status != expectedStatus || a.AskSilenced != expectedSilence || a.DisplayStatus != expectedDisplay ||
					a.LastError != sv.Workers[0].LastError || a.RetryCount != sv.Workers[0].RetryCount ||
					a.Session != sv.Workers[0].Session || a.CreatedAt == nil || !a.CreatedAt.Equal(sv.Workers[0].CreatedAt)) {
				t.Fatalf("matched state disagrees with super: %+v / %+v", a, sv.Workers[0])
			}
		}
		return ps
	}
	oldObservation := makeSnap(now, pane(oldPane, "old", workerStatusWorking), "old-session")
	if ps := assertView(oldObservation, oldPane, workerStatusRetrying, false); ps.Agents[0].RetryCount != 1 {
		t.Fatalf("old pane lost its retry state: %+v", ps.Agents[0])
	}

	now = now.Add(time.Second)
	sp.mu.Lock()
	sp.bindWorkerLocked(old, newPane, "new", "same-generation-session")
	sp.mu.Unlock()
	if ps := assertView(oldObservation, newPane, workerStatusRetrying, false); ps.Agents[0].Status != workerStatusWorking || ps.Agents[0].RetryCount != 0 {
		t.Fatalf("old pane inherited retry overlay after rebind: %+v", ps.Agents[0])
	}

	now = now.Add(time.Second)
	sp.mu.Lock()
	stop := sp.beginWorkerStopLocked(old, now)
	sp.completeWorkerStopLocked(stop, old.Session, nil, now)
	sp.finishWorkerStopAttemptLocked(stop, 200, nil)
	fresh := &Worker{Name: name, Kind: kind, PaneID: oldPane, WorkspaceID: "old", Session: "new-session",
		Label: "new task", Model: "new model", CreatedAt: now, Status: workerStatusIdle}
	sp.installWorkerGenerationLocked(fresh)
	sp.recordWorkerBlockedAtLocked(name, now)
	if sp.workerForRefLocked(ref) != nil {
		t.Fatal("old worker reference resolves to the replacement")
	}
	sp.mu.Unlock()
	if ps := assertView(oldObservation, oldPane, workerStatusIdle, false); ps.Agents[0].Label != "" || ps.Agents[0].Status != workerStatusWorking {
		t.Fatalf("cached snapshot of reused pane inherited successor state: %+v", ps.Agents[0])
	}
	mismatchedSession := makeSnap(now, pane(oldPane, "old", workerStatusBlocked), "old-session")
	if ps := assertView(mismatchedSession, oldPane, workerStatusIdle, false); ps.Agents[0].AskSilenced || ps.Agents[0].Label != "" {
		t.Fatalf("mismatched session inherited successor state: %+v", ps.Agents[0])
	}

	current := makeSnap(now, pane(oldPane, "old", workerStatusBlocked), "new-session")
	current.panes = append(current.panes, pane(newPane, "new", workerStatusWorking))
	current.agents = append(current.agents, agent(current.panes[1], "same-generation-session"))
	ps := assertView(current, oldPane, workerStatusBlocked, true)
	for _, a := range ps.Agents {
		if a.PaneID == newPane && (a.AskSilenced || a.Label != "" || a.Model == "new model") {
			t.Fatalf("duplicate name inherited successor fields: %+v", a)
		}
	}
	sp.mu.Lock()
	persisted, _ := json.Marshal(fresh)
	status, silenced, display := fresh.Status, fresh.AskSilenced, fresh.DisplayStatus
	sp.mu.Unlock()
	if status != workerStatusIdle || silenced || display != "" {
		t.Fatalf("view mutated worker storage: %s", persisted)
	}
}

func TestWorkerDisplayEarlyExitPaths(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	sp.mu.Lock()
	sp.st.LastReadEntryID = "e99"
	sp.workerStaleWorking = map[string]workerStaleWorkingMark{}
	sp.workerBlockedAt = map[string]time.Time{}
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("wk-hist-%03d", i)
		sp.st.Workers[name] = &Worker{
			Name: name, Kind: "claude", PaneID: fmt.Sprintf("hist:p%03d", i),
			CreatedAt: now.Add(-2 * time.Hour), Ended: true, Status: workerStatusGone,
		}
		sp.workerStaleWorking[name] = workerStaleWorkingMark{paneID: fmt.Sprintf("hist:p%03d", i)}
	}
	sp.st.Workers["wk-live"] = &Worker{
		Name: "wk-live", Kind: "claude", PaneID: "live:p1", WorkspaceID: "ws1", Session: "s1",
		CreatedAt: now.Add(-time.Minute), Status: workerStatusRetrying,
	}
	sp.workerStaleWorking["wk-live"] = workerStaleWorkingMark{paneID: "live:p1"}
	sp.st.Workers["wk-ended-still-bound"] = &Worker{
		Name: "wk-ended-still-bound", Kind: "claude", PaneID: "live:p2", WorkspaceID: "ws2", Session: "s2",
		CreatedAt: now.Add(-5 * time.Minute), Ended: true, Status: workerStatusDone,
	}
	sp.st.Workers["wk-stopped"] = &Worker{
		Name: "wk-stopped", Kind: "claude", PaneID: "off:p3",
		CreatedAt: now.Add(-5 * time.Minute), Stopped: true, Status: workerStatusBlocked,
	}
	sp.workerBlockedAt["wk-stopped"] = now
	sp.mu.Unlock()

	// 1. Empty live snapshot returns early with metadata intact and empty byPane.
	emptySnap := s.workerStateSnapshot(workerLiveSnapshot{at: now}, now)
	if emptySnap.lastReadEntryID != "e99" || len(emptySnap.byPane) != 0 {
		t.Fatalf("empty live snapshot = %+v, want lastRead=e99 and empty byPane", emptySnap)
	}

	// 2. Populated live snapshot skips the 200 non-live historical workers and resolves only live panes.
	liveSnap := workerLiveSnapshot{
		at: now,
		byPane: map[string]liveAgent{
			"live:p1": {Name: "wk-live", Pane: "live:p1", Workspace: "ws1", Kind: "claude", Status: workerStatusWorking, Session: "s1"},
			"live:p2": {Name: "wk-ended-still-bound", Pane: "live:p2", Workspace: "ws2", Kind: "claude", Status: workerStatusBlocked, Session: "s2"},
		},
	}
	got := s.workerStateSnapshot(liveSnap, now)
	if len(got.byPane) != 2 {
		t.Fatalf("byPane len = %d, want 2: %+v", len(got.byPane), got.byPane)
	}
	if p1 := got.byPane["live:p1"]; p1.name != "wk-live" || p1.status != workerStatusRetrying || !p1.active {
		t.Fatalf("live:p1 = %+v, want wk-live retrying active", p1)
	}
	if p2 := got.byPane["live:p2"]; p2.name != "wk-ended-still-bound" || p2.status != workerStatusDone || p2.askSilenced || p2.active {
		t.Fatalf("live:p2 = %+v, want ended done without askSilenced", p2)
	}

	// 3. workerDisplayStatusLocked early-exit matches resolveWorkerDisplayStatus for terminal/stopped states.
	sp.mu.Lock()
	stoppedDisp := sp.workerDisplayStatusLocked(sp.st.Workers["wk-stopped"], workerStatusWorking, now)
	sp.mu.Unlock()
	if stoppedDisp.status != workerStatusBlocked || stoppedDisp.askSilenced {
		t.Fatalf("stopped worker display = %+v, want status=blocked askSilenced=false", stoppedDisp)
	}
}
