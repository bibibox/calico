package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A machine's herdr that fails shows the last full answer it gave, from which
// nothing is gone; only both its panes and agents answering tell, a list
// begun before the kept one tells nothing, an empty full answer clears, and a
// machine taken off the Hub drops its own.
func TestHerdrSamplesKeepFailedMachine(t *testing.T) {
	kind := "claude"
	var k herdrSamples
	machines := []string{"", "mac"}
	all, local := map[string]bool{"": true, "mac": true}, map[string]bool{"": true}
	list := func(began uint64, ws, panes, agents map[string]bool, ids ...string) herdrSnapshot {
		snap := herdrSnapshot{at: time.Now()}
		for _, id := range ids {
			snap.panes = append(snap.panes, Pane{ID: id, Agent: &kind})
			snap.agents = append(snap.agents, Agent{PaneID: id, Agent: &kind})
		}
		k.merge(&snap, began, machines, ws, panes, agents)
		return snap
	}
	shown := func(snap herdrSnapshot) []string {
		var ids []string
		for _, p := range snap.panes {
			ids = append(ids, p.ID)
		}
		return ids
	}

	s := list(k.begin(), all, all, all, "w1:p1", "w2:p1@mac")
	if !s.listed[""] || !s.listed["mac"] || s.stale("mac") {
		t.Fatalf("both answered: listed=%v sampled=%v", s.listed, s.sampled)
	}
	s = list(k.begin(), local, local, local, "w1:p1")
	if !slices.Equal(shown(s), []string{"w1:p1", "w2:p1@mac"}) || !s.stale("mac") || s.sampled["mac"] != sampleKept || s.listed["mac"] || !s.listed[""] {
		t.Fatalf("mac timed out: panes=%v listed=%v sampled=%v", shown(s), s.listed, s.sampled)
	}
	if got := s.freshAgents(); len(got) != 1 || got[0].PaneID != "w1:p1" {
		t.Fatalf("fresh agents = %+v, want this computer's only", got)
	}
	slow := k.begin() // answers after the list begun next
	s = list(k.begin(), all, local, all, "w1:p1")
	if !slices.Contains(shown(s), "w2:p1@mac") || s.sampled["mac"] != sampleKept {
		t.Fatalf("mac's agents but not its panes answered: panes=%v sampled=%v", shown(s), s.sampled)
	}
	s = list(slow, local, local, local)
	if !slices.Contains(shown(s), "w1:p1") || s.listed[""] || s.stale("") {
		t.Fatalf("a slow list rolled back a newer one: panes=%v listed=%v sampled=%v", shown(s), s.listed, s.sampled)
	}
	s = list(k.begin(), all, all, all, "w1:p1")
	if !slices.Equal(shown(s), []string{"w1:p1"}) || !s.listed["mac"] {
		t.Fatalf("mac answered with nothing: panes=%v listed=%v", shown(s), s.listed)
	}
	s = list(k.begin(), local, local, local, "w1:p1")
	if !s.stale("mac") || len(shown(s)) != 1 {
		t.Fatalf("mac's empty answer was not kept: panes=%v sampled=%v", shown(s), s.sampled)
	}
	snap := herdrSnapshot{at: time.Now()}
	if gone := k.merge(&snap, k.begin(), []string{""}, local, local, local); !slices.Equal(gone, []string{"mac"}) || len(k.by) != 1 {
		t.Fatalf("mac taken off the Hub: gone=%v kept=%v", gone, k.by)
	}
}

// A list answering after one begun later merged tells nothing, answered or
// failed: the later one's panes and samples stand, so its failure does not
// close a Worker's actions nor its full answer reopen them, and nothing is
// listed, kept, dropped or gone, with no sample kept before or a machine taken
// off the Hub meanwhile.
func TestHerdrSamplesLateListTellsNothing(t *testing.T) {
	kind := "claude"
	var k herdrSamples
	both, here := []string{"", "mac"}, []string{""}
	all, none := map[string]bool{"": true, "mac": true}, map[string]bool{}
	list := func(began uint64, machines []string, ok map[string]bool, ids ...string) (herdrSnapshot, []string, []string) {
		snap := herdrSnapshot{at: time.Now()}
		for _, id := range ids {
			snap.panes = append(snap.panes, Pane{ID: id, Agent: &kind})
			snap.agents = append(snap.agents, Agent{PaneID: id, Agent: &kind})
		}
		gone := k.merge(&snap, began, machines, ok, ok, ok)
		var shown []string
		for _, p := range snap.panes {
			shown = append(shown, p.ID)
		}
		return snap, shown, gone
	}
	check := func(why string, snap herdrSnapshot, shown, gone []string, stale bool, want ...string) {
		t.Helper()
		if !slices.Equal(shown, want) || snap.stale("") != stale || k.stale("") != stale || len(snap.listed) != 0 || gone != nil {
			t.Fatalf("%s: panes=%v sampled=%v listed=%v gone=%v k.stale=%v; want %v, stale %v",
				why, shown, snap.sampled, snap.listed, gone, k.stale(""), want, stale)
		}
	}

	a, b := k.begin(), k.begin()
	list(b, both, none)
	s, shown, gone := list(a, both, all, "w1:p0")
	check("a full answer late, none kept", s, shown, gone, true)
	if len(k.by) != 0 || s.sampled[""] != sampleNone {
		t.Fatalf("a late answer was kept: %v, sampled=%v", k.by, s.sampled)
	}

	list(k.begin(), both, all, "w1:p1", "w2:p1@mac")
	a, b = k.begin(), k.begin()
	list(b, both, all, "w1:p2", "w2:p1@mac")
	s, shown, gone = list(a, both, none)
	check("a failure late after a full answer", s, shown, gone, false, "w1:p2", "w2:p1@mac")

	a, b = k.begin(), k.begin()
	list(b, both, none)
	s, shown, gone = list(a, both, all, "w1:p3")
	check("a full answer late after a failure", s, shown, gone, true, "w1:p2", "w2:p1@mac")
	if s.sampled["mac"] != sampleKept {
		t.Fatalf("mac late: sampled=%v", s.sampled)
	}
	s, shown, gone = list(k.begin(), both, none)
	check("a later failure", s, shown, gone, true, "w1:p2", "w2:p1@mac")

	a, b = k.begin(), k.begin()
	if _, _, gone = list(b, here, all, "w1:p2"); !slices.Equal(gone, []string{"mac"}) {
		t.Fatalf("mac taken off the Hub: gone=%v", gone)
	}
	s, shown, gone = list(a, both, all, "w1:p2", "w2:p1@mac")
	check("mac answering late once off the Hub", s, shown, gone, false, "w1:p2")
	if _, ok := k.by["mac"]; ok || s.sampled["mac"] != sampleNone || k.stale("mac") {
		t.Fatalf("mac came back late: kept=%v sampled=%v", k.by, s.sampled)
	}
	a, b = k.begin(), k.begin()
	list(b, both, all, "w1:p2", "w2:p1@mac")
	s, shown, gone = list(a, here, all, "w1:p2")
	check("a list late from before mac was on the Hub", s, shown, gone, false, "w1:p2")
	if _, ok := k.by["mac"]; !ok || k.stale("mac") {
		t.Fatalf("a late list dropped mac: kept=%v", k.by)
	}
}

// A pane its machine's failed read keeps is shown read-only as it was: its
// off-duty clock stands still while this computer's own goes on, and the
// sources say which machine's sample is kept.
func TestStaleMachinePanesHoldStill(t *testing.T) {
	resetTitlesForTest(t)
	sp, db, _ := newPendingTestEnv(t)
	t0 := time.Now()
	now := t0
	sp.nowFn = func() time.Time { return now }
	s := &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}
	s.seen.attachDB(db)
	unreachable := func(context.Context) (net.Conn, error) { return nil, errors.New("mac unreachable") }
	s.herdr.remote["mac"] = &Machine{ID: "mac", Name: "mac", Online: true, conn: &herdrConn{dial: unreachable}}
	titles.Lock()
	for _, m := range []string{"", "mac"} {
		titles.by[m] = &titleCache{at: time.Now().Add(time.Hour), ok: true, m: map[string]paneSession{}}
	}
	titles.Unlock()
	kind, mine, theirs := "claude", "w1:p1", "w2:p1@mac"
	s.herdr.SetBorn(mine, true)
	s.herdr.SetBorn(theirs, true)
	all, local := map[string]bool{"": true, "mac": true}, map[string]bool{"": true}
	pass := func(at time.Duration, answered map[string]bool, ids ...string) (PaneState, map[string]AgentView) {
		t.Helper()
		now = t0.Add(at)
		snap := herdrSnapshot{at: now}
		for _, id := range ids {
			ws, _ := split(id)
			snap.panes = append(snap.panes, Pane{ID: id, WorkspaceID: join(ws[:2], machineOf(id)), Agent: &kind, AgentStatus: workerStatusIdle, TerminalID: "t-" + id})
			snap.agents = append(snap.agents, Agent{PaneID: id, Agent: &kind, AgentStatus: workerStatusIdle})
		}
		s.samples.merge(&snap, s.samples.begin(), s.herdr.machineIDs(), answered, answered, answered)
		st := s.statePass(t.Context(), snap, true)
		views := map[string]AgentView{}
		for _, a := range st.Agents {
			views[a.PaneID] = a
		}
		return st, views
	}

	_, v := pass(0, all, mine, theirs)
	if v[theirs].Stale || v[theirs].Duty != "on" || v[mine].Duty != "on" {
		t.Fatalf("both listed: %+v", v)
	}
	st, v := pass(31*time.Minute, local, mine)
	a, ok := v[theirs]
	s.seen.mu.Lock()
	kept := s.seen.duty[theirs]
	s.seen.mu.Unlock()
	if !ok || !a.Stale || a.Duty != "on" || a.OffAt == nil || !a.OffAt.Equal(t0.Add(offDutyAfter)) || kept.Off {
		t.Fatalf("mac's herdr failed: its pane %+v (shown %v), want kept read-only, its clock as it stood", a, ok)
	}
	if v[mine].Stale || v[mine].Duty != "off" {
		t.Fatalf("this computer's pane %+v, want listed and off duty", v[mine])
	}
	if st.Sources["mac"][sourceHerdr] != sampleKept || st.Sources[""][sourceHerdr] != sampleFresh {
		t.Fatalf("sources = %+v", st.Sources)
	}
	if _, v = pass(32*time.Minute, all, mine); len(v) != 1 {
		t.Fatalf("mac answered without its pane: %+v", v)
	}
}

// A local title load whose herdr fails keeps what the one before read; one
// that cannot read a bridge's meta keeps that pane's entry while it runs the
// same session; a full answer with no agents clears.
func TestLocalTitlesKeptThroughErrors(t *testing.T) {
	resetTitlesForTest(t)
	var fail, empty atomic.Bool
	const ses = "ses_pi-01"
	sp, _ := newFakeHerdrSuper(t, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		if fail.Load() {
			return nil, &HerdrError{Code: "server_error", Message: "herdr restarting"}, false
		}
		switch {
		case method == "agent.list" && empty.Load():
			return map[string]any{"agents": []any{}}, nil, false
		case method == "agent.list":
			return map[string]any{"agents": []map[string]any{
				{"name": "pi-1", "pane_id": "w1:p1", "agent": "pi", "agent_status": "idle", "agent_session": map[string]any{"kind": "id", "value": ses}},
			}}, nil, false
		case method == "pane.list":
			return map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1", "terminal_id": "t1"}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	s := sp.s
	dir := s.bridgeTranscriptDir("pi")
	if err := writeACPPaneMeta(dir, acpPaneMeta{PaneID: "w1:p1", SessionID: ses, Title: "Fix the build", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	reload := func() map[string]paneSession {
		t.Helper()
		titles.Lock()
		titles.by[""].at = time.Now().Add(-time.Minute)
		titles.Unlock()
		s.titlesFor("", t.Context())
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			titles.Lock()
			busy, m := titles.by[""].loading, titles.by[""].m
			titles.Unlock()
			if !busy {
				return m
			}
			if time.Now().After(deadline) {
				t.Fatal("title load still running")
			}
		}
	}
	check := func(why string, m map[string]paneSession, title, native, bridge string) {
		t.Helper()
		ps, ok := m["w1:p1"]
		n, b := titleSampleStates("")
		if title != "" && (!ok || ps.Title != title || ps.Session != ses) || title == "" && ok || n != native || b != bridge {
			t.Fatalf("%s: %+v (listed %v), native %s bridge %s; want %q, %s, %s", why, ps, ok, n, b, title, native, bridge)
		}
	}

	check("first load", s.titlesFor("", t.Context()), "Fix the build", sampleFresh, sampleFresh)
	fail.Store(true)
	check("herdr failing", reload(), "Fix the build", sampleKept, sampleKept)
	fail.Store(false)
	if err := os.WriteFile(acpPaneMetaPath(dir, "w1:p1"), []byte(`{"session_id":"ses_pi`), 0o600); err != nil {
		t.Fatal(err)
	}
	check("its bridge mid-write", reload(), "Fix the build", sampleFresh, sampleKept)
	empty.Store(true)
	check("no agents left", reload(), "", sampleFresh, sampleFresh)
}

// One machine's answer that is no whole list (its key missing, more to page,
// an item not read as one) keeps that machine's last full sample, and the
// other machine's stands as it answered; a null list is an empty one.
func TestHerdrListWholeByMachine(t *testing.T) {
	var mu sync.Mutex
	replies := map[string]map[string]string{}
	set := func(machine, method, raw string) { mu.Lock(); replies[machine][method] = raw; mu.Unlock() }
	conn := func(machine string) *herdrConn {
		return &herdrConn{dial: func(context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct{ ID, Method string }
				_ = json.Unmarshal(line, &req)
				mu.Lock()
				res := replies[machine][req.Method]
				mu.Unlock()
				fmt.Fprintf(c2, "{\"id\":%q,\"result\":%s}\n", req.ID, res)
			}()
			return c1, nil
		}}
	}
	const panes = `{"panes":[{"pane_id":"w1:p1","workspace_id":"w1","agent":"pi","agent_status":"working"}]}`
	const agents = `{"agents":[{"pane_id":"w1:p1","agent":"pi","agent_status":"working"}]}`
	for _, m := range []string{"", "mac"} {
		replies[m] = map[string]string{"workspace.list": `{"workspaces":[]}`, "pane.list": panes, "agent.list": agents}
	}
	h := newHerdr("", "local", t.TempDir())
	h.local.conn = conn("")
	h.remote["mac"] = &Machine{ID: "mac", Name: "mac", Online: true, conn: conn("mac")}
	s := &Server{herdr: h}
	check := func(why, here, mac string, shown ...string) {
		t.Helper()
		snap := s.fetchHerdrSnapshot(t.Context())
		var got []string
		for _, p := range snap.panes {
			got = append(got, p.ID)
		}
		if snap.sampled[""] != here || snap.sampled["mac"] != mac || !slices.Equal(got, shown) || snap.panesErr != nil || !h.local.Online {
			t.Fatalf("%s: sampled=%v panes=%v err=%v online=%v", why, snap.sampled, got, snap.panesErr, h.local.Online)
		}
	}

	check("both whole", sampleFresh, sampleFresh, "w1:p1", "w1:p1@mac")
	set("", "pane.list", `{}`)
	set("", "agent.list", `{"agents":[]}`)
	check("this computer's panes without their key", sampleKept, sampleFresh, "w1:p1", "w1:p1@mac")
	set("", "pane.list", panes)
	set("", "agent.list", agents)
	set("mac", "pane.list", `{"panes":[{"pane_id":7}]}`)
	check("an item of mac's not a pane", sampleFresh, sampleKept, "w1:p1", "w1:p1@mac")
	set("mac", "pane.list", `{"panes":[],"has_more":true}`)
	check("mac's first page", sampleFresh, sampleKept, "w1:p1", "w1:p1@mac")
	set("", "pane.list", `{"panes":null}`)
	set("", "agent.list", `{"agents":null}`)
	set("mac", "pane.list", panes)
	check("nothing left here", sampleFresh, sampleFresh, "w1:p1@mac")
}

// A node's /api/titles answering other than 200, whatever its body says,
// keeps what it told before.
func TestNodeTitlesKeptThroughErrors(t *testing.T) {
	resetTitlesForTest(t)
	var code atomic.Int32
	code.Store(http.StatusOK)
	answer := func(*http.Request) (*http.Response, error) {
		body := `{"sessions":{"w1:p1":{"title":"Fix the build","session":"ses-1"}}}`
		if code.Load() != http.StatusOK {
			body = `{"sessions":{}}`
		}
		return &http.Response{StatusCode: int(code.Load()), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	h := newHerdr("", "local", t.TempDir())
	h.remote["mac"] = &Machine{ID: "mac", Name: "mac", Online: true, client: &http.Client{Transport: roundTripFunc(answer)}}
	s := &Server{herdr: h}
	if m := s.titlesFor("mac", t.Context()); m["w1:p1"].Session != "ses-1" {
		t.Fatalf("first load: %+v", m)
	}
	code.Store(http.StatusServiceUnavailable)
	titles.Lock()
	titles.by["mac"].at = time.Now().Add(-time.Minute)
	titles.Unlock()
	s.titlesFor("mac", t.Context())
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		titles.Lock()
		busy, m := titles.by["mac"].loading, titles.by["mac"].m
		titles.Unlock()
		if native, _ := titleSampleStates("mac"); !busy {
			if m["w1:p1"].Session != "ses-1" || native != sampleKept {
				t.Fatalf("503: %+v, native %s; want the last list kept", m, native)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("title load still running")
		}
	}
}

// A pane its machine's failed read shows (Stale), or with its session from a
// failed native read, neither speaks, ends, takes its history nor goes off
// duty; another machine listed whole goes on, and one not listed whole
// counts nothing missing.
func TestStalePanesAdvanceNothing(t *testing.T) {
	prevList, prevLoaded := history.list, history.loaded
	history.list, history.loaded = []*Ended{{Kind: "claude", Session: "ses-here", Ended: time.Now()}}, true
	t.Cleanup(func() { history.list, history.loaded = prevList, prevLoaded })
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	here := AgentView{PaneID: "w1:p1", WorkspaceID: "w1", Kind: "claude", Session: "ses-here", IsAgent: true, Status: workerStatusIdle, Stale: true}
	there := AgentView{PaneID: "w2:p1@mac", WorkspaceID: "w2@mac", Machine: "mac", Kind: "claude", Session: "ses-mac", IsAgent: true, Status: workerStatusIdle}
	machines := []Machine{{Local: true}, {ID: "mac", Online: true}}
	state := func(here, mac string, agents ...AgentView) PaneState {
		return PaneState{OK: true, Agents: agents, Machines: machines, Sources: sessionSources{
			"": {sourceHerdr: here, sourceNative: sampleFresh}, "mac": {sourceHerdr: mac, sourceNative: sampleFresh}}}
	}
	prev, retry := map[string]*endingSeen{}, map[string]time.Time{}
	s.observeEndings(t.Context(), state(sampleKept, sampleFresh, here, there), prev, retry)
	if len(history.list) != 1 || prev[here.PaneID] != nil {
		t.Fatalf("a kept pane was taken as listed: history=%+v seen=%v", history.list, prev[here.PaneID])
	}
	listed := here
	listed.Stale = false
	st := state(sampleFresh, sampleFresh, listed, there)
	st.Sources[""][sourceNative] = sampleKept // its session as the titles last read it
	if s.observeEndings(t.Context(), st, prev, retry); len(history.list) != 1 || prev[here.PaneID] != nil {
		t.Fatalf("a session from a failed native read was taken as news: history=%+v seen=%v", history.list, prev[here.PaneID])
	}
	if !s.observeEndings(t.Context(), state(sampleKept, sampleFresh, here), prev, retry) {
		t.Fatal("mac's agent gone from its full list must wait to end while this computer's read fails")
	}
	if s.observeEndings(t.Context(), state(sampleFresh, sampleKept), prev, retry) || prev[there.PaneID] == nil || !prev[there.PaneID].missAt.IsZero() {
		t.Fatalf("mac not listed whole: its agent %+v counted missing", prev[there.PaneID])
	}

	at := time.Now().Add(-time.Hour)
	s.seen.observeDuty(here.PaneID, workerStatusIdle, false, at)
	if !s.seen.clockOut(here.PaneID, at, at.Add(time.Second)) {
		t.Fatal("clock out")
	}
	off := here
	off.Stale, off.Duty, off.Updated = false, "off", &at
	kept := map[string]*endingSeen{off.PaneID: {}}
	if _, ok := s.offDutyRelease(PaneState{Agents: []AgentView{off}}, kept, nil, time.Now()); !ok {
		t.Fatal("listed off duty for good: want it picked")
	}
	off.Stale = true
	if _, ok := s.offDutyRelease(PaneState{Agents: []AgentView{off}}, kept, nil, time.Now()); ok {
		t.Fatal("a kept pane went off duty")
	}

	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": "claude", "session": "ses-here", "title": "ses-here", "mode": "always"}); rec.Code != 200 {
		t.Fatalf("set reminder: %d %s", rec.Code, rec.Body)
	}
	pane := func(status string, stale bool, worked map[string]bool) int {
		t.Helper()
		a := here
		a.Status, a.Stale = status, stale
		st := state(sampleFresh, sampleFresh, a)
		if stale {
			st = state(sampleKept, sampleFresh, a)
		}
		sp.s.watchSessionReminders(st, worked)
		sp.mu.Lock()
		defer sp.mu.Unlock()
		n := 0
		for _, e := range sp.st.Entries {
			if e.Kind == entryKindReminder {
				n++
			}
		}
		if !sp.reminders.inPane[newSessionKey("claude", "ses-here", "")] {
			t.Fatalf("%s pane (stale %v) left its reminder to the pass outside herdr", status, stale)
		}
		return n
	}
	if pane(workerStatusWorking, false, nil) != 0 || pane(workerStatusIdle, true, map[string]bool{here.PaneID: true}) != 0 {
		t.Fatal("a kept idle pane, worked or not, spoke")
	}
	if n := pane(workerStatusDone, false, nil); n != 1 {
		t.Fatalf("its round ended on a full list: %d reminders, want 1", n)
	}
}
