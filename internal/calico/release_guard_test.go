package calico

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A send that went through voids the time off it found, even one asked before
// a send noted earlier: that candidate is not picked again, and a failed try in
// it never holds up the next time off.
func TestSendStartsNewTimeOff(t *testing.T) {
	s := &Server{}
	const pane = "w1:p1"
	off := func(at time.Time) AgentView { // idle from at, clocked out a second later
		s.seen.observeDuty(pane, workerStatusIdle, false, at)
		if !s.seen.clockOut(pane, at, at.Add(time.Second)) {
			t.Fatal("clock out")
		}
		return AgentView{PaneID: pane, WorkspaceID: "w1", Status: workerStatusIdle, Duty: "off", Session: "s1", Updated: &at}
	}
	picked := func(a AgentView, retry map[string]time.Time) bool {
		_, ok := s.offDutyRelease(PaneState{Agents: []AgentView{a}}, map[string]*endingSeen{pane: {}}, retry, time.Now())
		return ok
	}
	t0 := time.Now().Add(-time.Hour)
	s.seen.noteSent(pane, time.Now()) // a later send, noted first
	a := off(t0)
	failed := map[string]time.Time{releaseKey(a): time.Now().Add(releaseRetry)}
	if picked(a, failed) || !picked(a, nil) {
		t.Fatal("a failed try should hold up only its own time off")
	}
	s.seen.noteSent(pane, t0) // asked earlier, through only now
	if picked(a, nil) {
		t.Fatal("a send left the old time off to go to history")
	}
	if !picked(off(t0.Add(10*time.Minute)), failed) {
		t.Fatal("the next time off waits out a failed try in the last one")
	}
}

// Right before closing, the pane must still be this launch's terminal with
// no other session, nothing typed and no news since it was picked, running the
// personal run it was picked in, still so once history is saved; herdr naming
// no agent or session, or a dim suggestion in the box, does not keep it.
func TestReleaseOffDutyGuards(t *testing.T) {
	prevList, prevLoaded := history.list, history.loaded
	history.list, history.loaded = nil, true
	t.Cleanup(func() { history.list, history.loaded = prevList, prevLoaded })

	const pane, ws, sess = "w1:p1", "w1", "0b6f3c2e-1111-4222-8333-aaaabbbbcccc"
	rule := strings.Repeat("─", 20)
	box := func(line string) string {
		return "⏺ done\n" + rule + "\n" + line + "\n" + rule + "\n  ? for shortcuts"
	}
	idle := box("❯\u00a0\x1b[2mTry \"fix lint\"\x1b[0m")
	var mu sync.Mutex
	term, named, screen, closed, status := "term_a", "", idle, 0, workerStatusIdle
	var onGet func() // a change landing as the pane is looked at, before history is saved
	sp, _ := newFakeHerdrSuper(t, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "pane.read":
			if p["format"] != "ansi" {
				return map[string]any{"read": map[string]any{"text": stripANSI(screen)}}, nil, false
			}
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "agent.get":
			if onGet != nil {
				onGet()
				onGet = nil
			}
			ag := map[string]any{"agent": nil}
			if named != "" {
				ag["agent_session"] = map[string]any{"kind": "id", "value": named}
			}
			return map[string]any{"agent": ag}, nil, false
		case "pane.list":
			return map[string]any{"panes": []Pane{{ID: pane, WorkspaceID: ws, AgentStatus: status, TerminalID: term}}}, nil, false
		case "workspace.close":
			closed++
			return map[string]any{}, nil, false
		}
		return nil, &HerdrError{Code: "not_found"}, false
	})
	s := sp.s
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
	tr := filepath.Join(s.home, ".claude", "projects", "-proj", sess+".jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte(`{"type":"user","sessionId":"`+sess+`"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.herdr.SetBorn(pane, true)
	born, t0 := s.herdr.BornAt(pane), time.Now().Add(-time.Hour)
	s.seen.first = map[string]paneSight{pane: {At: t0, Term: "term_a"}}
	s.seen.observeDuty(pane, workerStatusIdle, false, t0)
	s.seen.observeDuty(pane, workerStatusIdle, false, t0.Add(offDutyAfter))
	a := AgentView{PaneID: pane, WorkspaceID: ws, Kind: "claude", Status: workerStatusIdle, Duty: "off", Session: sess, CreatedAt: &born, Updated: &t0}
	e := Ended{Kind: "claude", Cwd: "/proj", CalicoBorn: true, Session: sess}
	s.remember(&Ended{Kind: "codex", Session: "older", Ended: t0})

	release := func(why string, want bool, f func()) {
		t.Helper()
		mu.Lock()
		f()
		mu.Unlock()
		if got := s.releaseOffDuty(t.Context(), a, e); got != want {
			t.Fatalf("%s: released = %v, want %v", why, got, want)
		}
	}
	release("text typed in the box", false, func() { screen = box("❯\u00a0half a thought") })
	release("herdr names another session", false, func() { screen, named = idle, "0b6f3c2e-1111-4222-8333-ddddeeeeffff" })
	release("another terminal under the pane id", false, func() { named, term = sess, "term_b" })

	db := sp.db
	bad, err := openDB(filepath.Join(t.TempDir(), "bad.db"))
	if err != nil {
		t.Fatal(err)
	}
	bad.Close()
	sp.db = bad
	release("history not saved", false, func() { term = "term_a" })
	if h := s.endedSessions(); closed != 0 || len(h) != 1 || h[0].Session != "older" {
		t.Fatalf("closed %d, history %+v, want it as it was", closed, h)
	}
	sp.db = db

	// It must still run the run it was picked in (session_bindings.go): a view
	// without the binding its pane has, a /new since or a worker run keeps it.
	run := &paneBinding{sid: "s1", binding: "b1", kind: "claude", native: sess, terminal: "term_a"}
	s.bindings.m = map[string]*paneBinding{pane: run}
	release("a view without the pane's binding", false, func() {})
	a.SID, a.Binding = "s1", "b1"
	release("moved on to another session", false, func() { run.binding, run.native = "b2", "0b6f3c2e-1111-4222-8333-ddddeeeeffff" })
	release("a worker run's", false, func() { run.binding, run.native, run.worker = "b1", sess, 7 })
	run.worker = 0

	// The same snapshot under a Worker group, a fresh list showing an error
	// since it was picked idle, or another run once all was checked keeps it.
	release("a Worker's group", false, func() { a.WorkerGroup = "active" })
	release("an error since, unread", false, func() { a.WorkerGroup, status = "", workerStatusError })
	release("another run while it saved", false, func() {
		status = workerStatusIdle
		onGet = func() { s.bindings.update(run, func(e *paneBinding) { e.binding = "b2" }) }
	})
	if h := s.endedSessions(); closed != 0 || len(h) != 1 || h[0].Session != "older" {
		t.Fatalf("closed %d, history %+v, want it as it was", closed, h)
	}

	release("off duty for good", true, func() {
		named = ""
		s.bindings.update(run, func(e *paneBinding) { e.binding = "b1" })
	})
	if h := s.endedSessions(); closed != 1 || len(h) != 2 || h[0].Session != sess || h[0].Reason != "off_duty" || !h[0].Ended.Equal(t0) {
		t.Fatalf("closed %d, history %+v", closed, h)
	}
}
