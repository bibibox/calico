package calico

import (
	"testing"
	"time"
)

func switchTold(id string) *struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
} {
	if id == "" {
		return nil
	}
	return &struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}{"id", id}
}

func switchChanges(t *testing.T, r *bindingRig) int {
	t.Helper()
	var n int
	if err := r.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// switchPoll is the state of a fresh list taken at at, of one Claude pane
// named name whose agent herdr says runs told.
func switchPoll(t *testing.T, r *bindingRig, at time.Time, name, told string) AgentView {
	t.Helper()
	kind := "claude"
	st := r.s.stateFromSnapshot(t.Context(), herdrSnapshot{at: at,
		ws:     []Workspace{{ID: "w1", Number: 1, Label: "work"}},
		panes:  []Pane{{ID: "w1:p1", WorkspaceID: "w1", Agent: &kind, AgentStatus: "idle", TerminalID: "t1"}},
		agents: []Agent{{PaneID: "w1:p1", Name: &name, Agent: &kind, AgentStatus: "idle", Session: switchTold(told)}},
	})
	if len(st.Agents) != 1 {
		t.Fatalf("state = %+v", st.Agents)
	}
	return st.Agents[0]
}

// A pane id a launch here was bound by says nothing of another computer's
// pane of the same id; that pane's own session, worker and launch still do.
func TestSessionSwitchRemotePaneNative(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.s.rememberPaneSession("w1:p1", "claude", "local-thread")
	if got, _ := r.s.paneNativeOf("w1:p1@other", "claude", "", ""); got != "" {
		t.Fatalf("another computer's pane = %q, want none", got)
	}
	if got, _ := r.s.paneNativeOf("w1:p1", "claude", "", ""); got != "local-thread" {
		t.Fatalf("this computer's pane = %q, want local-thread", got)
	}
	r.s.rememberPaneSession("w2:p1@other", "claude", "remote-arg")
	for _, c := range []struct {
		worker, told, want string
		now                bool
	}{
		{"", "remote-told", "remote-told", true},
		{"remote-worker", "", "remote-worker", true},
		{"", "", "remote-arg", false},
	} {
		if got, now := r.s.paneNativeOf("w2:p1@other", "claude", c.worker, c.told); got != c.want || now != c.now {
			t.Fatalf("remote pane %+v = %q %v", c, got, now)
		}
	}
}

// herdr telling a pane aa, bb, then aa again takes it back to aa's record as
// another run; a list from before, or what its launch named, never does, and
// no view shows a sid with another run's session.
func TestSessionSwitchBackToLeftSession(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	step := func(told string) AgentView {
		t.Helper()
		r.now = r.now.Add(time.Second)
		return switchPoll(t, r, r.now, "mine", told)
	}
	a := step("aa")
	b := step("bb")
	if a.SID == "" || b.SID == "" || b.SID == a.SID || b.Binding == a.Binding || r.native(a.SID) != "aa" || r.native(b.SID) != "bb" {
		t.Fatalf("aa then bb = %+v %+v", a, b)
	}
	if v := switchPoll(t, r, r.now.Add(-500*time.Millisecond), "mine", "aa"); v.SID != b.SID || v.Binding != b.Binding {
		t.Fatalf("a list from before bb = %+v, want %s %s", v, b.SID, b.Binding)
	}
	r.s.rememberPaneSession("w1:p1", "claude", "aa")
	if v := step(""); v.SID != b.SID || v.Binding != b.Binding {
		t.Fatalf("only its launch naming aa = %+v, want %s %s", v, b.SID, b.Binding)
	}
	r.s.forgetPaneSession("w1:p1")

	back := step("aa")
	if back.SID != a.SID || back.Binding == a.Binding || back.Binding == b.Binding || r.native(b.SID) != "bb" {
		t.Fatalf("back on aa = %+v, want %s under a binding of its own (aa %s, bb %s)", back, a.SID, a.Binding, b.Binding)
	}
	r.want("w1:p1", a.SID, back.Binding, "back on aa")
	before := switchChanges(t, r)
	if v := step("aa"); v.SID != back.SID || v.Binding != back.Binding || switchChanges(t, r) != before {
		t.Fatalf("idle again = %+v, writes %d", v, switchChanges(t, r)-before)
	}

	views := []AgentView{{PaneID: "w1:p1", Session: "bb"}, {PaneID: "w1:p1", Session: "aa"}, {PaneID: "w1:p1"}}
	r.s.withBindings(views)
	if views[0].SID != "" || views[0].Binding != "" || views[1].SID != a.SID || views[2].SID != a.SID {
		t.Fatalf("views = %+v", views)
	}
}

// A Codex /new whose thread is not confirmed keeps out even herdr still
// naming the thread left; the title confirming that thread again takes the
// pane back to its record, the record made for the gap dropped.
func TestSessionSwitchCodexBackAfterNew(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	const pane = "w1:p1"
	n1, n2 := "019b2c3d-0000-7000-8000-000000000001", "019b2c3e-0000-7000-8000-000000000002"
	r.s.herdr.SetBorn(pane, true)
	title := func(prefix, id string) {
		r.s.codexTitleMu.Lock()
		if r.s.codexTitles == nil {
			r.s.codexTitles = map[string]*codexTitlePane{}
		}
		r.s.codexTitles[pane] = &codexTitlePane{prefix: prefix, id: id, retry: r.now.Add(time.Hour)}
		r.s.codexTitleMu.Unlock()
	}
	codex := func(told string) map[string]paneRun {
		native, now := r.s.paneNativeOf(pane, "codex", "", told)
		return map[string]paneRun{pane: {terminal: "t1", kind: "codex", agent: true, native: native, told: now}}
	}
	sid := r.reserve("codex", "")
	b := r.attach(pane, sid)
	title(n1[:29], n1)
	r.list(time.Second, codex(n1))
	r.want(pane, sid, b, "its thread confirmed")

	title(n2[:29], "")
	r.list(time.Second, codex(n1))
	r.list(time.Second, codex(n1))
	gap := r.view(pane)
	if gap.SID == "" || gap.SID == sid || r.native(gap.SID) != "" {
		t.Fatalf("/new, herdr still on the thread left = %+v", gap)
	}
	behind := []AgentView{{PaneID: pane, Session: n1}}
	r.s.withBindings(behind)
	if behind[0].SID != "" {
		t.Fatalf("a view naming the thread left shows %s", behind[0].SID)
	}

	title(n1[:29], n1)
	r.list(time.Second, codex(""))
	back := r.view(pane)
	if back.SID != sid || back.Binding == b || back.Binding == gap.Binding {
		t.Fatalf("back on its thread = %+v, want %s under a binding of its own", back, sid)
	}
	var n int
	if err := r.db.QueryRow(`SELECT count(*) FROM sessions WHERE id = ?`, gap.SID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the gap's record kept: %d %v", n, err)
	}
}

// switchWorkerViews are the views /api/super gives of runs: copies, each with
// its sid.
func switchWorkerViews(r *bindingRig, runs ...*Worker) []*Worker {
	r.s.sup.mu.Lock()
	views := make([]*Worker, len(runs))
	for i, w := range runs {
		views[i] = cloneWorker(w)
	}
	r.s.sup.mu.Unlock()
	r.s.withWorkerSIDs(views)
	return views
}

// A worker run after another of its name in the same pane and terminal, made
// the same instant, runs a sid and binding of its own before its session is
// told, keeps them once it is, and an idle list writes nothing. Its view shows
// no sid before a list has seen it, never the run before's, nor its own with
// the session the pane left.
func TestSessionSwitchWorkerRunSamePane(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	sp, now := r.s.sup, r.now
	old := &Worker{Session: "old-session", PaneID: "w1:p1", Name: "same", Kind: "claude", Status: workerStatusIdle, CreatedAt: now}
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(old)
	sp.mu.Unlock()
	first := switchPoll(t, r, r.now, "same", "")
	if first.SID == "" || r.native(first.SID) != "old-session" {
		t.Fatalf("first run = %+v", first)
	}
	if v := switchWorkerViews(r, old); v[0].SID != first.SID {
		t.Fatalf("first run's view = %q, want %s", v[0].SID, first.SID)
	}

	cur := &Worker{PaneID: "w1:p1", Name: "same", Kind: "claude", Status: workerStatusIdle, CreatedAt: now}
	sp.mu.Lock()
	old.markEnded(now)
	sp.installWorkerGenerationLocked(cur)
	sp.mu.Unlock()
	if v := switchWorkerViews(r, old, cur); v[0].SID != first.SID || v[1].SID != "" {
		t.Fatalf("views before the new run's first list = %q %q, want %s and none", v[0].SID, v[1].SID, first.SID)
	}
	next := switchPoll(t, r, r.now, "same", "")
	if next.SID == "" || next.SID == first.SID || next.Binding == "" || next.Binding == first.Binding || r.native(next.SID) != "" {
		t.Fatalf("new run before its session = %+v (first %+v)", next, first)
	}
	r.want("w1:p1", next.SID, next.Binding, "new run before its session")
	if v := switchWorkerViews(r, old, cur); v[0].SID != first.SID || v[1].SID != next.SID {
		t.Fatalf("views after its first list = %q %q, want %s and %s", v[0].SID, v[1].SID, first.SID, next.SID)
	}
	sp.mu.Lock()
	behind := cloneWorker(cur)
	sp.mu.Unlock()
	behind.Session = "old-session"
	if r.s.withWorkerSIDs([]*Worker{behind}); behind.SID != first.SID {
		t.Fatalf("its view naming the session the pane left = %q, want %s", behind.SID, first.SID)
	}

	sp.mu.Lock()
	cur.Session = "new-session"
	sp.mu.Unlock()
	r.now = r.now.Add(time.Second)
	told := switchPoll(t, r, r.now, "same", "")
	if told.SID != next.SID || told.Binding != next.Binding || r.native(next.SID) != "new-session" || r.native(first.SID) != "old-session" {
		t.Fatalf("its session told = %+v, want %s %s", told, next.SID, next.Binding)
	}
	if v := switchWorkerViews(r, old, cur); v[0].SID != first.SID || v[1].SID != next.SID {
		t.Fatalf("views once told = %q %q, want %s and %s", v[0].SID, v[1].SID, first.SID, next.SID)
	}
	before := switchChanges(t, r)
	r.now = r.now.Add(time.Second)
	if v := switchPoll(t, r, r.now, "same", ""); v.SID != next.SID || v.Binding != next.Binding || switchChanges(t, r) != before {
		t.Fatalf("idle again = %+v, writes %d", v, switchChanges(t, r)-before)
	}
}

// The record a list made for a run whose session is not told yet, a Codex
// /new or another worker run in the pane, stays over a restart and goes when
// its binding is replaced or let go after it.
func TestSessionSwitchMadeAfterRestart(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	kept := func(sid string) bool {
		t.Helper()
		var n int
		if err := r.db.QueryRow(`SELECT count(*) FROM sessions WHERE id = ?`, sid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	codex := func(native string) paneRun {
		return paneRun{terminal: "t1", kind: "codex", agent: true, native: native, told: native != ""}
	}
	worker := func(gen uint64, native string) paneRun {
		run := claudeRun("t2", native)
		run.worker, run.since, run.told = gen, r.now, native != ""
		return run
	}
	launched := r.reserve("codex", "")
	r.attach("w1:p1", launched)
	r.list(time.Second, map[string]paneRun{"w1:p1": codex("019b2c3d-0000-7000-8000-000000000001"), "w2:p1": worker(1, "n1")})
	r.s.herdr.SetBorn("w1:p1", true)
	r.s.codexTitleMu.Lock()
	r.s.codexTitles = map[string]*codexTitlePane{"w1:p1": {prefix: "019b2c3e-0000-7000-8000", retry: r.now.Add(time.Hour)}}
	r.s.codexTitleMu.Unlock()
	r.list(time.Second, map[string]paneRun{"w1:p1": codex(""), "w2:p1": worker(2, "")})
	gap, next := r.view("w1:p1").SID, r.view("w2:p1").SID
	if gap == "" || gap == launched || r.native(gap) != "" || next == "" || r.native(next) != "" {
		t.Fatalf("records made = %q %q (launched %s)", gap, next, launched)
	}

	r.restart()
	if !kept(gap) || !kept(next) {
		t.Fatalf("after a restart: gap %v, next %v", kept(gap), kept(next))
	}
	resumed := r.reserve("codex", "")
	b := r.attach("w1:p1", resumed)
	if kept(gap) || !kept(launched) || !kept(next) {
		t.Fatalf("pane replaced: gap kept %v, launched %v, next %v", kept(gap), kept(launched), kept(next))
	}
	r.list(time.Second, map[string]paneRun{"w1:p1": codex("")})
	if !kept(next) {
		t.Fatal("one list without its pane dropped the made record")
	}
	r.list(idleStateInterval, map[string]paneRun{"w1:p1": codex("")})
	if kept(next) || r.row("w2:p1") != "" {
		t.Fatalf("pane let go: next kept %v, row %q", kept(next), r.row("w2:p1"))
	}
	r.want("w1:p1", resumed, b, "the launch that replaced the gap")
}
