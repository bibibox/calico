package calico

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

const actionsTestSession = "0193f0a2-1111-7222-8333-444455556666"

func actionsJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// One judgment per pane: shells type, agents prompt, and personal sessions
// gain what only they can do, by where and how they run.
func TestPaneActions(t *testing.T) {
	id := actionsTestSession
	mine := paneFacts{kind: "codex", session: id, agent: true, readable: true, born: true}
	with := func(f func(*paneFacts)) paneFacts { c := mine; f(&c); return c }
	for _, c := range []struct {
		why  string
		f    paneFacts
		want string
	}{
		{"shell", paneFacts{kind: "", machine: "mac"}, `{"terminal":true,"interrupt":true}`},
		{"stale shell", paneFacts{stale: true}, `null`},
		{"stale agent only reads", with(func(f *paneFacts) { f.stale = true }), `{"read":true}`},
		{"own local Codex", mine, `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"fork":true,"rename":true,"suggest":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt","model":"reopen","permissions":["auto","auto-review","full-access"]}`},
		{"on the shared daemon", with(func(f *paneFacts) { f.daemon = true }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"fork":true,"rename":true,"suggest":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt","model":"live","permissions":["auto","auto-review","full-access"]}`},
		{"a side chat keeps its permission mode", with(func(f *paneFacts) { f.side = true }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"fork":true,"suggest":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt","model":"reopen"}`},
		{"custom command never forks", with(func(f *paneFacts) { f.custom = true }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"suggest":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt"}`},
		{"not started here", with(func(f *paneFacts) { f.born = false }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"suggest":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt"}`},
		{"worker's pane", with(func(f *paneFacts) { f.owned, f.born = true, false }), `{"read":true,"terminal":true,"interrupt":true,"approve":true,"suggest":true,"send":"prompt"}`},
		{"router", with(func(f *paneFacts) { f.owned, f.system, f.born = true, true, false }), `{"read":true,"terminal":true,"interrupt":true,"approve":true,"send":"prompt"}`},
		{"Dream", with(func(f *paneFacts) { f.system, f.born = true, false }), `{"read":true,"terminal":true,"interrupt":true,"approve":true,"echo":true,"send":"prompt"}`},
		{"another computer's Claude Code", paneFacts{kind: "claude", session: id, machine: "mac", agent: true, readable: true}, `{"read":true,"terminal":true,"interrupt":true,"approve":true,"queue":true,"insert":true,"echo":true,"remind":true,"send":"prompt"}`},
		{"on a node", with(func(f *paneFacts) { f.node = true }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"echo":true,"remind":true,"send":"prompt"}`},
		{"short Codex id names no reminder", with(func(f *paneFacts) { f.session = "0193f0a2" }), `{"read":true,"terminal":true,"interrupt":true,"answer":true,"approve":true,"fork":true,"rename":true,"suggest":true,"queue":true,"insert":true,"echo":true,"send":"prompt","model":"reopen","permissions":["auto","auto-review","full-access"]}`},
		{"Pi bridge", paneFacts{kind: "pi", session: "s1", agent: true, readable: true}, `{"read":true,"terminal":true,"interrupt":true,"approve":true,"queue":true,"remind":true,"send":"prompt"}`},
		{"unread agent: terminal only", paneFacts{kind: "gemini", agent: true}, `{"terminal":true,"interrupt":true,"approve":true,"send":"prompt"}`},
	} {
		if got := actionsJSON(t, paneActions(c.f)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.why, got, c.want)
		}
	}
}

// The state's facts behind a pane's fork: Herdr.born, and no custom command.
func TestSetPaneActionsForkFacts(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	s.herdr.remote["mac"] = &Machine{ID: "mac", Online: true, PluginAgents: []string{"foo"}}
	fork := func() bool {
		v := AgentView{PaneID: "w1:p1", Kind: "codex", IsAgent: true, Session: actionsTestSession}
		s.setPaneActions(&v, false)
		return v.Actions != nil && v.Actions.Fork
	}
	if fork() {
		t.Fatal("a pane this Hub did not start forks")
	}
	s.herdr.SetBorn("w1:p1", true)
	if !fork() {
		t.Fatal("a pane this Hub started does not fork")
	}
	s.markCustomCommandPane("w1:p1")
	if fork() {
		t.Fatal("a custom command's pane forks")
	}
	for _, c := range []struct {
		kind, machine string
		want          bool
	}{{"codex", "", true}, {"cursor-agent", "", true}, {"gemini", "", false}, {"foo", "mac", true}, {"foo", "", false}, {"bar", "mac", false}} {
		if got := s.readsTranscript(c.kind, c.machine); got != c.want {
			t.Errorf("readsTranscript(%q, %q) = %v, want %v", c.kind, c.machine, got, c.want)
		}
	}
}

// Sessions outside herdr: what their computer says, an older node's by its
// kind or process, takeover by whether something runs it, stale read only.
func TestExternalActions(t *testing.T) {
	id := actionsTestSession
	for _, c := range []struct {
		why  string
		e    External
		want string
	}{
		{"older node's Claude", External{ID: "claude-12@mac", Kind: "claude", PID: 12, Live: true, Session: id, Machine: "mac", CanSend: true},
			`{"read":true,"remind":true,"send":"external","via":"inbox"}`},
		{"older node's Codex without a process: no guess", External{ID: "cx-1", Kind: "codex", Session: id, CanSend: true},
			`{"read":true,"remind":true,"send":"external"}`},
		{"running read-only", External{ID: "codex-42", Kind: "codex", PID: 42, Live: true, Session: id, CanTakeOver: true, ReadOnly: "x"},
			`{"read":true,"remind":true,"takeover":"stop"}`},
		{"resting app conversation", External{ID: "cx-2", Kind: "codex", Session: id, CanTakeOver: true},
			`{"read":true,"remind":true,"takeover":"resume"}`},
		{"no record yet", External{ID: "codex-43", Kind: "codex", PID: 43, Live: true, CanTakeOver: true}, `null`},
		{"stale", External{ID: "claude-12@mac", Kind: "claude", Machine: "mac", Session: id, CanSend: true, Via: "inbox", CanTakeOver: true, Stale: true},
			`{"read":true}`},
		{"Claude desktop", External{ID: "cd-abc", Kind: "claude", Session: "abc", CanSend: true, Via: "inbox"},
			`{"read":true,"remind":true,"reveal":true,"send":"external","via":"inbox"}`},
		{"Codex App: no reveal", External{ID: "cx-3", Kind: "codex", Session: id, CanSend: true, Via: "app"},
			`{"read":true,"remind":true,"send":"external","via":"app"}`},
		{"Antigravity app", External{ID: "agy-c1", Kind: "agy", Session: "c1", CanSend: true, Via: "app"},
			`{"read":true,"remind":true,"send":"external","via":"agy"}`},
		{"older node's Antigravity", External{ID: "agy-c1@mac", Kind: "agy", Session: "c1", Machine: "mac", CanSend: true},
			`{"read":true,"remind":true,"send":"external","via":"agy"}`},
	} {
		e := c.e
		setExternalActions(&e)
		if got := actionsJSON(t, e.Actions); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.why, got, c.want)
		}
	}
}

// Ended sessions reopen by their own args; off duty here, a message does it.
func TestEndedActions(t *testing.T) {
	id := actionsTestSession
	for _, c := range []struct {
		why      string
		h        Ended
		personal bool
		want     string
	}{
		{"off duty here", Ended{Kind: "codex", Session: id, Reason: "off_duty"}, true,
			`{"read":true,"early":true,"remind":true,"send":"resume","resume":["resume","` + id + `"],"resume_settings":{"early":true,"echo":true,"model":true,"effort":true,"permissions":["auto","auto-review","full-access"]}}`},
		{"side chat keeps its permissions", Ended{Kind: "claude", Session: id, Reason: "off_duty", ForkedFrom: &ForkOrigin{}}, true,
			`{"read":true,"early":true,"remind":true,"send":"resume","resume":["--resume","` + id + `"],"resume_settings":{"early":true,"echo":true,"model":true,"effort":true}}`},
		{"started here", Ended{Kind: "claude", Session: id, Cwd: "/w", CalicoBorn: true}, true,
			`{"read":true,"fork":true,"rename":true,"early":true,"remind":true,"resume":["--resume","` + id + `"]}`},
		{"a fork put aside", Ended{Kind: "codex", Session: id, Cwd: "/w", CalicoBorn: true, Reason: "fork"}, true,
			`{"read":true,"rename":true,"early":true,"remind":true,"resume":["resume","` + id + `"]}`},
		{"a side chat goes by its question", Ended{Kind: "claude", Session: id, CalicoBorn: true, ForkedFrom: &ForkOrigin{}}, true,
			`{"read":true,"early":true,"remind":true,"resume":["--resume","` + id + `"]}`},
		{"off duty elsewhere", Ended{Kind: "claude", Session: id, Machine: "mac", Reason: "off_duty"}, true,
			`{"read":true,"remind":true,"resume":["--resume","` + id + `"]}`},
		{"Antigravity, Calico's", Ended{Kind: "agy", Session: "c1"}, false,
			`{"read":true,"resume":["--conversation","c1"]}`},
		{"Pi off duty here", Ended{Kind: "pi", Session: "s1", Reason: "off_duty"}, false,
			`{"read":true,"send":"resume","resume":["--resume","s1"]}`},
		{"a plugin off duty here: its continue button only", Ended{Kind: "demo", Session: "s1", Reason: "off_duty"}, false,
			`{"read":true,"resume":["--resume","s1"]}`},
	} {
		if got := actionsJSON(t, endedActions(&c.h, c.personal)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.why, got, c.want)
		}
	}
}

// A linked Hub that judges nothing reopens its ended sessions with this Hub's
// resume args for their built-in kind, which this Hub's history carries; a
// plugin's, unknown here, none.
func TestPeerResumeArgs(t *testing.T) {
	want := `{"agy":["--conversation","{session}"],"claude":["--resume","{session}"],"codex":["resume","{session}"],` +
		`"cursor":["--resume","{session}"],"doubao":["--resume","{session}"],"omp":["--resume","{session}"],` +
		`"pi":["--resume","{session}"],"windows-codex":["--resume","{session}"]}`
	if got := actionsJSON(t, peerResumeArgs()); got != want {
		t.Errorf("peerResumeArgs:\n got %s\nwant %s", got, want)
	}
	resetHistoryForTest(t)
	sp, _, _ := newPendingTestEnv(t)
	var etags []string
	for range 2 {
		rec := httptest.NewRecorder()
		sp.s.listHistory(rec, httptest.NewRequest("GET", "/api/history", nil))
		var got struct {
			PeerResume map[string][]string `json:"peer_resume"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || actionsJSON(t, got.PeerResume) != want {
			t.Fatalf("GET /api/history peer_resume = %s (%v)", rec.Body.String(), err)
		}
		etags = append(etags, rec.Header().Get("ETag"))
	}
	if etags[0] == "" || etags[0] != etags[1] {
		t.Errorf("unchanged history ETags = %q", etags)
	}
}

// Actions go on the copies the page gets, never on what is kept: a worker
// run's detail and its archived session.
func TestActionsOnViewCopies(t *testing.T) {
	resetHistoryForTest(t)
	sp, _, call := newPendingTestEnv(t)
	sp.s.herdr = newHerdr("", "local", t.TempDir())
	id := actionsTestSession
	kept := &Ended{ID: "h1", Kind: "codex", Session: id, Name: "w1", CreatedBy: "calico", Ended: time.Now()}
	history.Lock()
	history.list, history.loaded = []*Ended{kept}, true
	history.Unlock()
	sp.mu.Lock()
	sp.st.Workers["w1"] = &Worker{Name: "w1", Kind: "codex", Session: id, CreatedBy: "calico", CreatedAt: time.Now().Add(-time.Hour), Ended: true, EndedAt: time.Now()}
	sp.st.Workers["w2"] = &Worker{Name: "w2", Kind: "codex", PaneID: "w9:p1", CreatedBy: "calico", CreatedAt: time.Now()}
	sp.mu.Unlock()

	detail := func(name string) (worker, hist string) {
		t.Helper()
		var got struct {
			Worker  Worker `json:"worker"`
			History *Ended `json:"history"`
		}
		if rec := call("GET", "/api/super/worker/"+name, nil); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("worker %s = %d %s", name, rec.Code, rec.Body.String())
		}
		if got.History != nil {
			hist = actionsJSON(t, got.History.Actions)
		}
		return actionsJSON(t, got.Worker.Actions), hist
	}
	w, h := detail("w1")
	if w != `{"read":true}` {
		t.Errorf("ended worker actions = %s", w)
	}
	if h != `{"read":true,"early":true,"resume":["resume","`+id+`"]}` {
		t.Errorf("its archived session's actions = %s (no reminder: Calico's)", h)
	}
	if w, _ = detail("w2"); w != `{"read":true,"terminal":true,"interrupt":true,"approve":true,"send":"worker"}` {
		t.Errorf("live worker actions = %s", w)
	}
	sp.s.samples.mu.Lock()
	sp.s.samples.last = map[string]string{"": sampleKept} // this computer's herdr read failed
	sp.s.samples.mu.Unlock()
	if w, _ = detail("w2"); w != `{"read":true}` {
		t.Errorf("live worker on a kept sample: actions = %s, want read only", w)
	}
	sp.mu.Lock()
	for _, wk := range sp.st.Workers {
		if wk.Actions != nil {
			t.Errorf("kept worker %s got actions", wk.Name)
		}
	}
	sp.mu.Unlock()
	if kept.Actions != nil {
		t.Error("kept history entry got actions")
	}
}

// What each agent starts with, by computer: early and echo for this
// computer's Claude Code and Codex, permission modes where Calico takes them,
// a plugin by its spec, another computer's by its catalog.
func TestLaunchActions(t *testing.T) {
	acp := &AgentPluginSpec{ID: "foo", Protocol: "acp"}
	tui := &AgentPluginSpec{ID: "bar", Protocol: "tui", EffortFlag: "--effort"}
	for _, c := range []struct {
		why         string
		canon       string
		plugin      *AgentPluginSpec
		local, perm bool
		want        string
	}{
		{"local Codex", "codex", nil, true, true, `{"early":true,"echo":true,"model":true,"effort":true,"permissions":["auto","auto-review","full-access"]}`},
		{"Codex on an older node", "codex", nil, false, false, `{"model":true,"effort":true}`},
		{"Claude Code on a node", "claude", nil, false, true, `{"model":true,"effort":true,"permissions":["default","acceptEdits","plan","auto","bypassPermissions"]}`},
		{"Cursor takes an effort (ACP session/set_config_option)", "cursor", nil, true, true, `{"model":true,"effort":true}`},
		{"ACP plugin", "foo", acp, true, true, `{"model":true}`},
		{"TUI plugin with an effort flag", "bar", tui, true, true, `{"effort":true}`},
		{"another computer's plugin", "baz", nil, false, true, `{"model":true,"effort":true}`},
	} {
		if got := actionsJSON(t, launchActionsOf(c.canon, c.plugin, c.local, c.perm)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.why, got, c.want)
		}
	}

	sp, _, call := newPendingTestEnv(t)
	h := newHerdr("", "local", t.TempDir())
	h.remote["mac"] = &Machine{ID: "mac", Online: true, PluginAgents: []string{"baz"}}
	h.remote["off"] = &Machine{ID: "off"}
	sp.s.herdr = h
	var prefs struct {
		Actions map[string]map[string]json.RawMessage `json:"actions"`
	}
	if rec := call("GET", "/api/super/launch-prefs", nil); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &prefs) != nil {
		t.Fatalf("launch-prefs = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range []struct{ machine, kind, want string }{
		{"", "claude", `{"early":true,"echo":true,"model":true,"effort":true,"permissions":["default","acceptEdits","plan","auto","bypassPermissions"]}`},
		{"mac", "codex", `{"model":true,"effort":true}`},
		{"mac", "baz", `{"model":true,"effort":true}`},
	} {
		if got := string(prefs.Actions[c.machine][c.kind]); got != c.want {
			t.Errorf("actions[%q][%q] = %s, want %s", c.machine, c.kind, got, c.want)
		}
	}
	if _, ok := prefs.Actions["off"]; ok {
		t.Error("an offline computer lists launch actions")
	}
}
