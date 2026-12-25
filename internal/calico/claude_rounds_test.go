package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Claude Code compacting a conversation left idle is no round: a session's
// countdown, read mark and alerts stay as its last one left them, whichever of
// herdr and the hook speaks first. Any other work is one, told of or not.
func TestIdleCompactionIsNoRound(t *testing.T) {
	const pane = "me:p1"
	kind, name := "claude", "mine"
	sec, m := time.Second, time.Minute
	type env struct {
		t    *testing.T
		s    *Server
		t0   time.Time
		now  *time.Time
		prev *PaneState
	}
	// list is a broadcaster's pass on a fresh list; tick one on the same list again.
	pass := func(e *env, at time.Duration, status string, worked, fresh bool) AgentView {
		e.t.Helper()
		*e.now = e.t0.Add(at)
		snap := herdrSnapshot{at: *e.now, panes: []Pane{{ID: pane, WorkspaceID: "me", TerminalID: "t1", Agent: &kind, AgentStatus: status}},
			agents: []Agent{{Name: &name, PaneID: pane, WorkspaceID: "me", Agent: &kind}}, agentsOK: true, listed: map[string]bool{"": true}}
		ran := map[string]bool{}
		if fresh && e.s.seen.listed(pane, status, worked, *e.now) {
			ran[pane] = true
		}
		st := e.s.statePass(e.t.Context(), snap, false)
		e.s.advanceLifecycle(&st, e.prev, *e.now)
		e.s.markPaneTransitions(&st, e.prev, ran)
		e.prev = &st
		return st.Agents[0]
	}
	start := func(t *testing.T) *env {
		sp, db, _ := newPendingTestEnv(t)
		now := time.Now()
		e := &env{t: t, t0: now, now: &now, s: &Server{sup: sp, herdr: newHerdr("", "local", t.TempDir())}}
		sp.nowFn = func() time.Time { return now }
		e.s.seen.attachDB(db)
		e.s.herdr.SetBorn(pane, true)
		return e
	}
	list := func(e *env, at time.Duration, status string) AgentView { return pass(e, at, status, false, true) }
	tell := func(e *env, at time.Duration, event string) {
		*e.now = e.t0.Add(at)
		e.s.claudeTold(claudeRequest{Pane: pane, Event: event})
	}
	// A round told of ends at 1m, read or not.
	round := func(e *env, read bool) AgentView {
		tell(e, 0, "UserPromptSubmit")
		if a := list(e, sec, workerStatusWorking); a.Status != workerStatusWorking {
			t.Fatalf("a round told of shows %s", a.Status)
		}
		a := list(e, m, workerStatusDone)
		if read {
			e.s.seen.mark(pane)
			a = list(e, m+sec, workerStatusDone)
		}
		return a
	}
	same := func(e *env, why string, was, a AgentView, compacting bool) {
		e.t.Helper()
		at := func(p *time.Time) time.Time {
			if p == nil {
				return time.Time{}
			}
			return *p
		}
		if a.Status != was.Status || a.Duty != was.Duty || !at(a.OffAt).Equal(at(was.OffAt)) || !at(a.Updated).Equal(at(was.Updated)) ||
			a.TransitionID != was.TransitionID || a.Compacting != compacting {
			e.t.Fatalf("%s: %s duty=%s off_at=%v updated=%v alert=%s compacting=%v, want %s %s %v %v %s %v", why,
				a.Status, a.Duty, at(a.OffAt), at(a.Updated), a.TransitionID, a.Compacting, was.Status, was.Duty, at(was.OffAt), at(was.Updated), was.TransitionID, compacting)
		}
	}

	for _, read := range []bool{true, false} {
		for _, first := range []string{"herdr", "hook"} {
			t.Run(map[bool]string{true: "read", false: "unread"}[read]+", "+first+" first", func(t *testing.T) {
				e := start(t)
				was := round(e, read)
				at := 20 * m
				if first == "herdr" {
					same(e, "at work, not told why yet", was, list(e, at, workerStatusWorking), false)
					tell(e, at+sec, "PreCompact")
				} else {
					tell(e, at, "PreCompact")
					same(e, "told ahead of herdr", was, list(e, at, workerStatusDone), false)
					list(e, at+sec, workerStatusWorking)
				}
				same(e, "it compacts", was, list(e, at+m, workerStatusWorking), true)
				tell(e, at+2*m, "PostCompact")
				same(e, "just over", was, list(e, at+2*m, workerStatusWorking), false)
				same(e, "back at rest", was, list(e, at+2*m+sec, workerStatusDone), false)
				if a := list(e, m+30*m+2*sec, workerStatusDone); read != (a.Duty == "off") {
					t.Fatalf("30 minutes after it was read (%v): duty %s", read, a.Duty)
				}
			})
		}
	}

	t.Run("one herdr had shown as seen", func(t *testing.T) {
		e := start(t)
		tell(e, 0, "UserPromptSubmit")
		list(e, sec, workerStatusWorking)
		list(e, m, workerStatusIdle)
		was := list(e, m+sec, workerStatusIdle)
		e.s.seen.mu.Lock()
		clear(e.s.seen.rests) // as across a Hub restart
		e.s.seen.mu.Unlock()
		list(e, 10*m, workerStatusIdle)
		list(e, 20*m, workerStatusWorking)
		tell(e, 20*m, "PreCompact")
		same(e, "it compacts", was, list(e, 21*m, workerStatusWorking), true)
		tell(e, 21*m, "PostCompact")
		same(e, "herdr calls the end unseen", was, list(e, 21*m, workerStatusDone), false)
		if end := e.s.seen.endedAt(pane); !end.Equal(*was.Updated) { // a later one would fire its reminder
			t.Fatalf("its round ended at %v, want %v", end, was.Updated)
		}
	})

	t.Run("work no hook tells of", func(t *testing.T) {
		e := start(t)
		was := round(e, true)
		same(e, "waits for word", was, list(e, 20*m, workerStatusWorking), false)
		if a := pass(e, 20*m+roundHold, workerStatusWorking, false, false); a.Status != workerStatusWorking {
			t.Fatalf("none came: %s, want it at work", a.Status)
		}
		tell(e, 20*m+roundHold+sec, "PreCompact") // inside it
		if a := pass(e, 20*m+roundHold+sec, workerStatusWorking, false, false); a.Status != workerStatusWorking || a.Compacting {
			t.Fatalf("it compacts midway: %s compacting=%v", a.Status, a.Compacting)
		}
		if a := list(e, 21*m, workerStatusDone); a.Status != workerStatusDone || a.Transition != transitionDone {
			t.Fatalf("its end: %s, alert %q", a.Status, a.Transition)
		}
	})

	t.Run("over before word was due", func(t *testing.T) {
		e := start(t)
		was := round(e, true)
		same(e, "waits for word", was, list(e, 20*m, workerStatusWorking), false)
		if a := list(e, 20*m+sec, workerStatusDone); a.Status != workerStatusDone || a.Transition != transitionDone || !a.Updated.Equal(*e.now) {
			t.Fatalf("a short round's end is news: %s, alert %q, updated %v", a.Status, a.Transition, a.Updated)
		}
	})

	t.Run("a message while it compacts", func(t *testing.T) {
		e := start(t)
		round(e, true)
		list(e, 20*m, workerStatusWorking)
		tell(e, 20*m, "PreCompact")
		tell(e, 20*m+sec, "UserPromptSubmit")
		if a := list(e, 20*m+2*sec, workerStatusWorking); a.Status != workerStatusWorking || a.Compacting {
			t.Fatalf("%s compacting=%v, want a round", a.Status, a.Compacting)
		}
	})

	t.Run("a compaction inside a round", func(t *testing.T) {
		e := start(t)
		round(e, true)
		tell(e, 20*m, "UserPromptSubmit")
		tell(e, 20*m, "PreCompact") // before any list shows the round
		if a := list(e, 20*m+sec, workerStatusWorking); a.Status != workerStatusWorking || a.Compacting {
			t.Fatalf("%s compacting=%v, want a round", a.Status, a.Compacting)
		}
		if a := list(e, 25*m, workerStatusDone); a.Transition != transitionDone {
			t.Fatalf("its end raises %q", a.Transition)
		}
	})

	t.Run("a message from a Calico page", func(t *testing.T) {
		e := start(t)
		round(e, true)
		*e.now = e.t0.Add(20 * m)
		e.s.seen.noteSent(pane, *e.now)
		tell(e, 20*m+sec, "UserPromptSubmit")
		pass(e, 20*m+2*sec, workerStatusDone, false, false) // the word's own pass, on the list before
		list(e, 20*m+2*sec, workerStatusDone)
		tell(e, 20*m+3*sec, "PreCompact")
		if a := list(e, 20*m+3*sec, workerStatusWorking); a.Status != workerStatusWorking || a.Compacting {
			t.Fatalf("%s compacting=%v, want a round at once", a.Status, a.Compacting)
		}
	})

	t.Run("a page's message while it compacts", func(t *testing.T) {
		e := start(t)
		alert := round(e, true).TransitionID
		tell(e, 20*m, "PreCompact")
		list(e, 20*m, workerStatusWorking)
		*e.now = e.t0.Add(20*m + sec)
		e.s.seen.noteSent(pane, *e.now)
		if a := list(e, 20*m+2*sec, workerStatusWorking); !a.Compacting {
			t.Fatalf("%s, want it still compacting: the message waits", a.Status)
		}
		tell(e, 21*m, "PostCompact")
		pass(e, 21*m, workerStatusWorking, false, false)
		if a := pass(e, 21*m+sec, workerStatusDone, true, true); a.TransitionID != alert {
			t.Fatalf("the compaction's end raises %q", a.Transition)
		}
		tell(e, 21*m+sec, "UserPromptSubmit")
		if a := list(e, 21*m+2*sec, workerStatusWorking); a.Status != workerStatusWorking {
			t.Fatalf("the message's round shows %s", a.Status)
		}
	})

	t.Run("at rest without a clock", func(t *testing.T) { // as with background work running
		e := start(t)
		tell(e, 0, "UserPromptSubmit")
		list(e, sec, workerStatusWorking)
		list(e, 2*m, workerStatusIdle)
		e.s.seen.mu.Lock()
		delete(e.s.seen.duty, pane)
		e.s.seen.mu.Unlock()
		tell(e, 20*m, "PreCompact")
		if a := list(e, 20*m+sec, workerStatusWorking); a.Status != workerStatusIdle || !a.Compacting {
			t.Fatalf("%s compacting=%v", a.Status, a.Compacting)
		}
	})

	t.Run("a slow end", func(t *testing.T) {
		e := start(t)
		was := round(e, true)
		tell(e, 20*m, "PreCompact")
		list(e, 20*m, workerStatusWorking)
		tell(e, 21*m, "PostCompact")
		same(e, "other hooks still run", was, list(e, 21*m+10*sec, workerStatusWorking), false)
		if a := list(e, 21*m+compactHold, workerStatusWorking); a.Status != workerStatusWorking {
			t.Fatalf("work that goes on shows %s", a.Status)
		}
	})

	t.Run("a compaction that never ran", func(t *testing.T) {
		e := start(t)
		round(e, true)
		tell(e, 20*m, "PreCompact")
		list(e, 20*m+sec, workerStatusDone)
		list(e, 25*m, workerStatusDone)
		if a := list(e, 26*m, workerStatusWorking); a.Compacting {
			t.Fatal("later work passes for it")
		}
		if a := list(e, 26*m+roundHold, workerStatusWorking); a.Status != workerStatusWorking {
			t.Fatalf("later work shows %s", a.Status)
		}
	})

	t.Run("a session whose hooks never spoke", func(t *testing.T) {
		e := start(t)
		list(e, 0, workerStatusIdle)
		if a := list(e, 20*m, workerStatusWorking); a.Status != workerStatusWorking {
			t.Fatalf("shows %s, want it at work at once", a.Status)
		}
	})
}

// The hooks reach this Hub over its request line: silent to Claude, without
// the words they come with, a sub-agent's not at all.
func TestClaudeTellHooks(t *testing.T) {
	s := claudeAsksServer(t)
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	s.herdr.SetBorn("w1:p1", true)
	run := func(in map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		var out bytes.Buffer
		runAsk([]string{s.claudeAskSock()}, bytes.NewReader(raw), &out)
		if out.Len() != 0 {
			t.Fatalf("%v printed %q", in, out.String())
		}
	}
	prompted := func() time.Time {
		s.seen.mu.Lock()
		defer s.seen.mu.Unlock()
		return s.seen.prompted["w1:p1"]
	}
	run(map[string]any{"hook_event_name": "UserPromptSubmit", "agent_id": "a1"})
	run(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "s1", "prompt": "secret"})
	for end := time.Now().Add(5 * time.Second); prompted().IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the Hub never heard of the prompt")
		}
	}
	run(map[string]any{"hook_event_name": "MessageDisplay", "session_id": "s1", "turn_id": "t1", "message_id": "m1", "index": 0, "final": false, "delta": "one\n"})
	run(map[string]any{"hook_event_name": "MessageDisplay", "session_id": "s1", "turn_id": "t1", "message_id": "m1", "index": 1, "final": true, "delta": "two"})
	run(map[string]any{"hook_event_name": "MessageDisplay", "session_id": "s1", "agent_id": "a1", "message_id": "m2", "index": 0, "final": true, "delta": "a sub-agent's"})
	until(t, "what it writes", func() bool {
		text, _ := s.writings.of("w1:p1", "s1.jsonl", true, time.Now())
		return text == "one\ntwo"
	})
	if b, _ := json.Marshal(claudeRequest{}); strings.Contains(string(b), `"prompt"`) {
		t.Fatalf("a request carries the prompt: %s", b)
	}
	// With no Hub it says nothing either, and doesn't hold Claude up.
	begun := time.Now()
	var out bytes.Buffer
	runAsk([]string{filepath.Join(t.TempDir(), "none.sock")}, strings.NewReader(`{"hook_event_name":"PreCompact","trigger":"auto"}`), &out)
	if out.Len() != 0 || time.Since(begun) > time.Second {
		t.Fatalf("without a Hub: %q after %v", out.String(), time.Since(begun))
	}

	hooks := func(args ...string) string {
		got, err := s.claudeSettingsArgs(context.Background(), args, t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, " ")
	}
	for _, args := range [][]string{nil, {"--dangerously-skip-permissions"}} {
		for _, event := range []string{"UserPromptSubmit", "PreCompact", "PostCompact"} {
			if !strings.Contains(hooks(args...), event) {
				t.Errorf("a launch with %q has no %s hook", args, event)
			}
		}
	}
}
