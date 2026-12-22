package calico

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// bindingRig is a Hub with its database and its own clock; its herdr is never
// reached, the lists it takes are the tests'.
type bindingRig struct {
	t    *testing.T
	path string
	db   *sql.DB
	s    *Server
	now  time.Time
}

func newBindingRig(t *testing.T) *bindingRig {
	t.Helper()
	r := &bindingRig{t: t, path: filepath.Join(t.TempDir(), "herd.db"), now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	r.restart()
	return r
}

// restart opens the database again under a new Server: all it held in memory is gone.
func (r *bindingRig) restart() {
	r.t.Helper()
	if r.db != nil {
		r.db.Close()
	}
	db, err := openDB(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { db.Close() })
	dir := r.t.TempDir()
	r.db = db
	r.s = &Server{herdr: newHerdr(filepath.Join(dir, "none.sock"), "hub", dir),
		sup: &Super{db: db, st: &State{Workers: map[string]*Worker{}}, nowFn: func() time.Time { return r.now }}}
}

func (r *bindingRig) reserve(kind, machine string) string {
	r.t.Helper()
	sid, err := reserveSession(r.db, sessionKey{kind, machine, ""})
	if err != nil || sid == "" {
		r.t.Fatalf("reserve %s: %q %v", kind, sid, err)
	}
	return sid
}

func (r *bindingRig) attach(pane, sid string) string {
	r.t.Helper()
	b, err := r.s.attachSession(pane, "test", sid, 0)
	if err != nil || b == "" {
		r.t.Fatalf("attach %s to %s: %q %v", sid, pane, b, err)
	}
	return b
}

// list takes a fresh list step after the last, of the panes in runs; the
// machines in off are not listed.
func (r *bindingRig) list(step time.Duration, runs map[string]paneRun, off ...string) {
	r.now = r.now.Add(step)
	r.s.syncBindings(r.now, runs, func(m string) bool { return !slices.Contains(off, m) })
}

// view is what a state shows of pane: its sid and binding.
func (r *bindingRig) view(pane string) AgentView {
	v := []AgentView{{PaneID: pane}}
	r.s.withBindings(v)
	return v[0]
}

func (r *bindingRig) native(sid string) string {
	r.t.Helper()
	var n string
	if err := r.db.QueryRow(`SELECT coalesce(native, '') FROM sessions WHERE id = ?`, sid).Scan(&n); err != nil {
		r.t.Fatalf("session %s: %v", sid, err)
	}
	return n
}

// row is pane's binding as session_bindings keeps it, "" for none.
func (r *bindingRig) row(pane string) string {
	r.t.Helper()
	var sid, binding string
	err := r.db.QueryRow(`SELECT sid, binding FROM session_bindings WHERE pane = ?`, pane).Scan(&sid, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return sid + " " + binding
}

func (r *bindingRig) want(pane, sid, binding, why string) {
	r.t.Helper()
	v := r.view(pane)
	if v.SID != sid || v.Binding != binding {
		r.t.Fatalf("%s: %s shows %q %q, want %q %q", why, pane, v.SID, v.Binding, sid, binding)
	}
	if row := r.row(pane); sid != "" && row != sid+" "+binding || sid == "" && row != "" {
		r.t.Fatalf("%s: %s kept as %q, want %q %q", why, pane, row, sid, binding)
	}
}

func claudeRun(terminal, native string) paneRun {
	return paneRun{terminal: terminal, kind: "claude", agent: true, native: native}
}

// A pane a launch made has its sid before its session is known, the same
// binding for the same attach, its first session bound to that sid, and all
// of it again after a restart.
func TestSessionBindingAttachFirstBindAndRestart(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	sid := r.reserve("claude", "")
	b := r.attach("w1:p1", sid)
	if again := r.attach("w1:p1", sid); again != b {
		t.Fatalf("attach again = %q, want the same run %q", again, b)
	}
	if _, err := r.s.attachSession("w1:p1@mbp", "test", sid, 0); err == nil {
		t.Fatal("a session of this computer bound to a pane of another")
	}
	r.want("w1:p1", sid, b, "attached")

	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "")})
	r.want("w1:p1", sid, b, "starting, no session yet")
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	r.want("w1:p1", sid, b, "its session told")
	if n := r.native(sid); n != "n1" {
		t.Fatalf("sid bound to %q, want n1", n)
	}

	r.restart()
	if v := r.view("w1:p1"); v.SID != "" {
		t.Fatalf("a binding shown before the first list loads them: %+v", v)
	}
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	r.want("w1:p1", sid, b, "after a restart")
	if again := r.attach("w1:p1", sid); again != b {
		t.Fatalf("attach after a restart = %q, want %q", again, b)
	}
}

// A pane that moves on to another session (/new, /clear) runs that one's
// record under a new binding; the session it left keeps its own, its title
// included, and neither a list from before nor one behind brings it back.
func TestSessionBindingNewSessionInPaneGetsItsOwn(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	first := r.view("w1:p1")
	if first.SID == "" || first.Binding == "" || r.native(first.SID) != "n1" {
		t.Fatalf("a listed pane with its session = %+v, want it found by its record", first)
	}
	if _, err := r.db.Exec(`UPDATE sessions SET title = 'old work' WHERE id = ?`, first.SID); err != nil {
		t.Fatal(err)
	}

	r.s.syncBindings(r.now.Add(-time.Second), map[string]paneRun{"w1:p1": claudeRun("t1", "n9")}, func(string) bool { return true })
	r.want("w1:p1", first.SID, first.Binding, "a list from before the binding")

	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n2")})
	next := r.view("w1:p1")
	if next.SID == "" || next.SID == first.SID || next.Binding == first.Binding {
		t.Fatalf("after /new = %+v, want a sid and binding of its own (was %+v)", next, first)
	}
	if r.native(first.SID) != "n1" || r.native(next.SID) != "n2" {
		t.Fatalf("records = %q %q, want n1 kept and n2 its own", r.native(first.SID), r.native(next.SID))
	}
	var title string
	if err := r.db.QueryRow(`SELECT title FROM sessions WHERE id = ?`, next.SID).Scan(&title); err != nil || title != "" {
		t.Fatalf("new session's title = %q %v, want none of the old", title, err)
	}

	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	r.want("w1:p1", next.SID, next.Binding, "a list behind still naming the old session")
}

// A pane gone from two lists idleStateInterval apart lets its binding go, the
// record staying; a list from before that brings nothing back, and the session
// reopened in another pane keeps its sid under a new binding. An agent that
// left a pane still listed lets go the same way; one still starting does not.
func TestSessionBindingReleaseAndResume(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	sid := r.reserve("claude", "")
	b := r.attach("w1:p1", sid)
	runs := map[string]paneRun{"w1:p1": claudeRun("t1", "n1")}
	r.list(time.Second, runs)

	r.list(time.Second, nil)
	r.want("w1:p1", sid, b, "gone from one list")
	r.list(time.Second, nil)
	r.want("w1:p1", sid, b, "gone from a second too soon after")
	r.list(2*time.Second, nil)
	r.want("w1:p1", "", "", "gone from two lists apart")
	if r.native(sid) != "n1" {
		t.Fatal("letting the pane go dropped its session's record")
	}
	r.s.syncBindings(r.now.Add(-2*time.Second), runs, func(string) bool { return true })
	r.want("w1:p1", "", "", "a list from before it went")

	b2 := r.attach("w2:p1", sid)
	if b2 == b {
		t.Fatal("reopened in another pane under the same binding")
	}
	r.list(time.Second, map[string]paneRun{"w2:p1": claudeRun("t2", "n1")})
	r.want("w2:p1", sid, b2, "reopened")

	starting := r.attach("w3:p1", r.reserve("claude", ""))
	shell := paneRun{terminal: "t3", kind: "claude"}
	r.list(time.Second, map[string]paneRun{"w2:p1": {terminal: "t2"}, "w3:p1": shell})
	r.list(5*time.Second, map[string]paneRun{"w2:p1": {terminal: "t2"}, "w3:p1": shell})
	r.want("w2:p1", "", "", "its agent left the pane")
	if v := r.view("w3:p1"); v.Binding != starting {
		t.Fatalf("a launch whose agent isn't listed yet lost its binding: %+v", v)
	}

	r.s.detachSession("w3:p1", "another", starting)
	if v := r.view("w3:p1"); v.Binding != starting {
		t.Fatal("detaching another session let this run go")
	}
	r.s.detachSession("w3:p1", r.view("w3:p1").SID, "another")
	if v := r.view("w3:p1"); v.Binding != starting {
		t.Fatal("detaching another run of this session let this run go")
	}
	r.s.detachSession("w3:p1", r.view("w3:p1").SID, starting)
	r.want("w3:p1", "", "", "its launch failed")
}

// A computer that drops off says nothing of its panes: their bindings wait
// for it, and a list with the pane again clears what went before.
func TestSessionBindingMachineOfflineKeepsIt(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	pane := "w1:p1@mbp"
	r.list(time.Second, map[string]paneRun{pane: claudeRun("t1", "n1")})
	v := r.view(pane)
	if v.SID == "" {
		t.Fatal("a node's pane with its session found no record")
	}
	var machine string
	if err := r.db.QueryRow(`SELECT machine FROM sessions WHERE id = ?`, v.SID).Scan(&machine); err != nil || machine != "mbp" {
		t.Fatalf("record machine = %q %v, want mbp", machine, err)
	}
	for range 3 {
		r.list(5*time.Second, nil, "mbp")
	}
	r.want(pane, v.SID, v.Binding, "its computer not listed")
	r.list(time.Second, nil)
	r.list(time.Second, map[string]paneRun{pane: claudeRun("t1", "n1")})
	r.list(5*time.Second, nil)
	r.want(pane, v.SID, v.Binding, "one miss since it was listed again")
	r.list(5*time.Second, nil)
	r.want(pane, "", "", "two misses")
}

// herdr giving a pane id to another terminal ends the run there: what runs in
// the new one is found by its own session, or has nothing till one is told.
func TestSessionBindingTerminalReuse(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	old := r.view("w1:p1")
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t2", "n2")})
	now := r.view("w1:p1")
	if now.SID == old.SID || now.Binding == old.Binding || r.native(now.SID) != "n2" || r.native(old.SID) != "n1" {
		t.Fatalf("another terminal = %+v, want its own run (was %+v)", now, old)
	}
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t3", "")})
	r.want("w1:p1", "", "", "a third terminal, no session told")
}

// A Codex /new: from the title naming another thread till that thread's whole
// ID is confirmed, the pane runs a record of its own with no session, which a
// list still naming the old thread never binds; the confirmed thread binds it
// under the same binding. A clipped Codex ID names nothing.
func TestSessionBindingCodexNewWaitsForWholeThread(t *testing.T) {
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
		native, _ := r.s.paneNativeOf(pane, "codex", "", told)
		return map[string]paneRun{pane: {terminal: "t1", kind: "codex", agent: true, native: native}}
	}
	if got, _ := r.s.paneNativeOf("w2:p1", "codex", "", n1[:29]); got != "" {
		t.Fatalf("a clipped Codex id = %q, want none", got)
	}

	sid := r.reserve("codex", "")
	b := r.attach(pane, sid)
	title(n1[:29], n1)
	r.list(time.Second, codex(n1))
	r.want(pane, sid, b, "its thread confirmed")
	if r.native(sid) != n1 {
		t.Fatalf("bound to %q, want %s", r.native(sid), n1)
	}

	title(n2[:29], "") // /new: the title names a thread the daemon hasn't confirmed
	r.list(time.Second, codex(n1))
	gap := r.view(pane)
	if gap.SID == "" || gap.SID == sid || gap.Binding == b || r.native(gap.SID) != "" {
		t.Fatalf("in the gap = %+v (native %q), want a record of its own, unbound", gap, r.native(gap.SID))
	}
	r.list(time.Second, codex(n1))
	r.want(pane, gap.SID, gap.Binding, "the gap again")

	title(n2[:29], n2)
	r.list(time.Second, codex(n1))
	r.want(pane, gap.SID, gap.Binding, "the new thread confirmed")
	if r.native(gap.SID) != n2 || r.native(sid) != n1 {
		t.Fatalf("records = %q %q, want %s and %s", r.native(sid), r.native(gap.SID), n1, n2)
	}
}

// A session found outside herdr before its launch's pane told it: the launch's
// sid stays, takes in the other, and every list naming it shows the one sid
// with the other among its aliases.
func TestSessionBindingFirstBindTakesInFound(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	k := sessionKey{"claude", "", "n5"}
	ids, _, err := sessionIdentities(r.db, []sessionKey{k})
	if err != nil || ids[k] == "" {
		t.Fatalf("found: %v %v", ids, err)
	}
	found := ids[k]
	r.list(time.Second, map[string]paneRun{"w9:p1": claudeRun("t9", "n5")})
	if v := r.view("w9:p1"); v.SID != found {
		t.Fatalf("another pane on it = %+v, want %s", v, found)
	}

	sid := r.reserve("claude", "")
	b := r.attach("w1:p1", sid)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n5"), "w9:p1": claudeRun("t9", "n5")})
	v := r.view("w1:p1")
	if v.SID != sid || v.Binding != b || !slices.Contains(v.SIDAliases, found) {
		t.Fatalf("launched pane = %+v, want %s %s with alias %s", v, sid, b, found)
	}
	if o := r.view("w9:p1"); o.SID != sid || r.row("w9:p1") != sid+" "+o.Binding {
		t.Fatalf("other pane = %+v (%q), want it on %s", o, r.row("w9:p1"), sid)
	}
	ext := []*External{{Kind: "claude", Session: "n5"}}
	r.s.withExternalSIDs(ext)
	if ext[0].SID != sid || !slices.Contains(ext[0].SIDAliases, found) {
		t.Fatalf("listed outside herdr = %+v, want %s with alias %s", ext[0], sid, found)
	}
}

// Lists outside herdr and the history give each copy the hub's record: a
// node's own id goes, a clipped Codex id or no session gets none, and the
// history's own entries stay as they were.
func TestSessionIdentityViews(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	k := sessionKey{"claude", "", "n1"}
	ids, _, err := sessionIdentities(r.db, []sessionKey{k})
	if err != nil {
		t.Fatal(err)
	}
	ext := []*External{
		{Kind: "claude", Session: "n1"},
		{Kind: "claude", Session: "n1", Machine: "mbp", SID: "node-own", SIDAliases: []string{"x"}},
		{Kind: "codex", Session: "019b2c3d-0000-7000-8000"},
		{Kind: "claude", SID: "node-own"},
	}
	r.s.withExternalSIDs(ext)
	if ext[0].SID != ids[k] || ext[1].SID == "" || ext[1].SID == "node-own" || ext[1].SID == ext[0].SID ||
		slices.Contains(ext[1].SIDAliases, "x") || ext[2].SID != "" || ext[3].SID != "" {
		b, _ := json.Marshal(ext)
		t.Fatalf("external sids = %s", b)
	}

	kept := &Ended{Kind: "claude", Session: "n1", Title: "t"}
	views := r.s.endedViews([]*Ended{kept, {Kind: "claude"}})
	if views[0] == kept || views[0].SID != ids[k] || kept.SID != "" || views[1].SID != "" {
		t.Fatalf("history views = %+v %+v, kept %+v", views[0], views[1], kept)
	}
	b, _ := json.Marshal(kept)
	if strings.Contains(string(b), `"sid`) {
		t.Fatalf("history kept a sid: %s", b)
	}

	node := &Server{node: true}
	if b, err := node.attachSession("w1:p1", "test", "x", 0); b != "" || err != nil {
		t.Fatalf("a node bound %q %v", b, err)
	}
	ext = []*External{{Kind: "claude", Session: "n1", SID: "node-own"}}
	(&Server{}).withExternalSIDs(ext)
	if ext[0].SID != "" {
		t.Fatalf("no hub database, sid %q", ext[0].SID)
	}
}

// Worker views: a live run takes its pane's binding, made since the run was;
// an earlier run of the same name, ended, keeps its own session's record; a
// run with no session yet and only an older binding on the pane has none, and
// a list behind naming the run before's session never binds the new one.
func TestSessionBindingWorkerRuns(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r1 := &Worker{ID: "r1", Name: "fix", Kind: "claude", PaneID: "w1:p1", Session: "n1", CreatedAt: r.now}
	sid1 := r.reserve("claude", "")
	r.attach("w1:p1", sid1)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	r.s.withWorkerSIDs([]*Worker{r1})
	if r1.SID != sid1 {
		t.Fatalf("live run = %q, want %s", r1.SID, sid1)
	}
	r1.Ended = true
	r.now = r.now.Add(time.Second)
	r2 := &Worker{ID: "r2", Name: "fix", Kind: "claude", PaneID: "w1:p1", CreatedAt: r.now}
	r.s.withWorkerSIDs([]*Worker{r1, r2})
	if r1.SID != sid1 || r2.SID != "" {
		t.Fatalf("runs = %q %q, want %s and none", r1.SID, r2.SID, sid1)
	}

	sid2 := r.reserve("claude", "")
	r.now = r.now.Add(time.Second)
	b2 := r.attach("w1:p1", sid2)
	r.s.withWorkerSIDs([]*Worker{r1, r2})
	if r1.SID != sid1 || r2.SID != sid2 {
		t.Fatalf("after the new run's attach = %q %q, want %s and %s", r1.SID, r2.SID, sid1, sid2)
	}
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n1")})
	r.want("w1:p1", sid2, b2, "the run before's session, a list behind")
	if r.native(sid2) != "" || r.native(sid1) != "n1" {
		t.Fatal("the new run took the session of the run before")
	}
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n2")})
	r.want("w1:p1", sid2, b2, "its own session told")
	r2.Session = "n2"
	r.s.withWorkerSIDs([]*Worker{r1, r2})
	if r2.SID != sid2 || r.native(sid2) != "n2" || r1.SID != sid1 {
		t.Fatalf("its session told = %q (%q), r1 %q", r2.SID, r.native(sid2), r1.SID)
	}
}

// A launch whose agent a list found by its session before the launch attached
// its pane keeps the launch's sid, the found record taken in, the run's
// binding unchanged; one that turns out to reopen a session launched before
// runs on that session's record, its own sid taken in, the binding the same.
func TestSessionBindingLaunchSeenFirst(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n7")})
	found := r.view("w1:p1").SID
	sid := r.reserve("claude", "")
	b := r.attach("w1:p1", sid)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n7")})
	if v := r.view("w1:p1"); v.SID != sid || v.Binding != b || !slices.Contains(v.SIDAliases, found) || r.native(sid) != "n7" {
		t.Fatalf("launch seen first = %+v, want %s %s taking in %s", v, sid, b, found)
	}

	earlier, err := reserveSession(r.db, sessionKey{"claude", "", "n8"})
	if err != nil {
		t.Fatal(err)
	}
	fresh := r.reserve("claude", "")
	b2 := r.attach("w2:p1", fresh)
	r.list(time.Second, map[string]paneRun{"w1:p1": claudeRun("t1", "n7"), "w2:p1": claudeRun("t2", "n8")})
	if v := r.view("w2:p1"); v.SID != earlier || v.Binding != b2 || !slices.Contains(v.SIDAliases, fresh) {
		t.Fatalf("reopening a launched session = %+v, want %s %s taking in %s", v, earlier, b2, fresh)
	}
	r.want("w2:p1", earlier, b2, "kept")
}

// The state of a fresh list shows each agent's sid and binding, found by the
// session herdr names, the same on the next list without a write.
func TestSessionBindingInState(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	kind, name := "claude", "mine"
	snap := func() herdrSnapshot {
		return herdrSnapshot{at: r.now,
			ws:    []Workspace{{ID: "w1", Number: 1, Label: "work"}},
			panes: []Pane{{ID: "w1:p1", WorkspaceID: "w1", Agent: &kind, AgentStatus: "idle", TerminalID: "t1"}},
			agents: []Agent{{PaneID: "w1:p1", Name: &name, Agent: &kind, AgentStatus: "idle", Session: &struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}{"id", "n1"}}},
		}
	}
	st := r.s.stateFromSnapshot(t.Context(), snap())
	if len(st.Agents) != 1 || st.Agents[0].SID == "" || st.Agents[0].Binding == "" {
		t.Fatalf("state = %+v", st.Agents)
	}
	a := st.Agents[0]
	if r.native(a.SID) != "n1" {
		t.Fatalf("record of %s = %q, want n1", a.SID, r.native(a.SID))
	}
	b, _ := json.Marshal(a)
	if !strings.Contains(string(b), `"sid":"`+a.SID+`"`) || !strings.Contains(string(b), `"binding":"`+a.Binding+`"`) {
		t.Fatalf("json = %s", b)
	}
	r.now = r.now.Add(time.Second)
	if again := r.s.stateFromSnapshot(t.Context(), snap()).Agents; len(again) != 1 || again[0].SID != a.SID || again[0].Binding != a.Binding {
		t.Fatalf("next state = %+v, want %s %s", again, a.SID, a.Binding)
	}
}

// A worker run's attach ties its binding to that run before any list does:
// the next run of the name, made the same instant in the same pane, is not
// shown it, and resuming the same session there is a run of its own.
func TestSessionBindingWorkerAttachBeforeList(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	sid := r.reserve("claude", "")
	attach := func(worker uint64) string {
		t.Helper()
		b, err := r.s.attachSession("w1:p1", "w", sid, worker)
		if err != nil || b == "" {
			t.Fatalf("attach run %d: %q %v", worker, b, err)
		}
		return b
	}
	b1 := attach(1)
	prev := &Worker{Name: "w", Kind: "claude", PaneID: "w1:p1", CreatedAt: r.now, generation: 1}
	next := &Worker{Name: "w", Kind: "claude", PaneID: "w1:p1", CreatedAt: r.now, generation: 2}
	r.s.withWorkerSIDs([]*Worker{prev, next})
	if prev.SID != sid || next.SID != "" {
		t.Fatalf("before a list: run 1 %q, run 2 %q, want %q and none", prev.SID, next.SID, sid)
	}
	if again := attach(1); again != b1 {
		t.Fatalf("run 1 again = %q, want %q", again, b1)
	}
	b2 := attach(2)
	if b2 == b1 || attach(2) != b2 || attach(0) != b2 {
		t.Fatalf("run 2 on the same session = %q after %q, want a binding of its own, kept", b2, b1)
	}
	r.want("w1:p1", sid, b2, "the next run resumed")
}
