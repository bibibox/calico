package calico

import "testing"

func TestMarkPaneTransitionsEpisodes(t *testing.T) {
	s := &Server{}
	var prev *PaneState
	// step marks the next state (asks: panes with a dialog up) and returns pane → transition, id.
	step := func(agents []AgentView, asks ...string) map[string][2]string {
		st := &PaneState{OK: true, Agents: agents}
		for _, p := range asks {
			st.Todo = append(st.Todo, PendingItem{ID: "ask:" + p, Kind: "ask", PaneID: p})
		}
		st.Todo = append(st.Todo, PendingItem{ID: "e1", Kind: "opt", PaneID: "calm"}) // Calico's own items never count
		s.markPaneTransitions(st, prev, nil)
		prev = st
		out := map[string][2]string{}
		for _, a := range st.Agents {
			if a.TransitionID == "" {
				t.Fatalf("%s: a judged agent must carry a transition id", a.PaneID)
			}
			out[a.PaneID] = [2]string{a.Transition, a.TransitionID}
		}
		return out
	}
	ag := func(pane, status string) AgentView { return AgentView{PaneID: pane, Status: status, IsAgent: true} }
	seen := func(a AgentView) AgentView { a.Seen = true; return a }
	none := [2]string{"", transitionIDNone}

	// First state, and a pane first seen later: whatever they show, nothing changed yet.
	m := step([]AgentView{ag("a", "working"), ag("b", "blocked"), ag("calm", "error")}, "b")
	for p, got := range m {
		if got != none {
			t.Fatalf("first state %s = %v", p, got)
		}
	}
	m = step([]AgentView{ag("a", "done"), ag("b", "blocked"), ag("calm", "error"), ag("c", "blocked"), ag("d", "working"), ag("e", "working"), ag("f", "working")}, "b", "c")
	done := m["a"]
	if done[0] != transitionDone || done[1] == transitionIDNone || m["b"] != none || m["c"] != none {
		t.Fatalf("working → done marks one episode, a steady or new pane none: %v", m)
	}

	// Repeated: the episode keeps its id; blocked without a dialog up is no alert.
	m = step([]AgentView{ag("a", "done"), ag("c", "blocked"), ag("d", "blocked"), ag("e", "error"), seen(ag("f", "error"))}, "c")
	if m["a"] != done || m["d"] != none || m["f"] != none {
		t.Fatalf("repeat/dialog-less block/already-read error: %v", m)
	}
	errEp := m["e"]
	if errEp[0] != transitionError || errEp[1] == done[1] {
		t.Fatalf("working → unread error opens its own episode: %v", errEp)
	}

	// The dialog comes up: blocked; it flickers away and back within one block: same episode.
	m = step([]AgentView{ag("a", "done"), ag("d", "blocked"), ag("e", "error")}, "d")
	blk := m["d"]
	if blk[0] != transitionBlocked || m["e"] != errEp {
		t.Fatalf("dialog up opens blocked, unread error holds: %v", m)
	}
	m = step([]AgentView{ag("a", "done"), ag("d", "blocked"), seen(ag("e", "error"))})
	if m["d"] != blk || m["e"] != none {
		t.Fatalf("dialog flicker keeps the episode, a read error closes it: %v", m)
	}
	m = step([]AgentView{ag("a", "done"), ag("d", "blocked")}, "d")
	if m["d"] != blk {
		t.Fatalf("dialog back in the same block must not re-alert: %v", m)
	}

	// Read (done → idle) closes it; a fresh block after working is a new episode.
	m = step([]AgentView{ag("a", "idle"), ag("d", "working")})
	if m["a"] != none || m["d"] != none {
		t.Fatalf("read and resumed panes close their episodes: %v", m)
	}
	m = step([]AgentView{ag("a", "working"), ag("d", "blocked")}, "d")
	if m["d"][0] != transitionBlocked || m["d"][1] == blk[1] {
		t.Fatalf("a new block is a new episode: %v vs %v", m["d"], blk)
	}

	// working → idle (finished while watched) alerts that once, then idle holds nothing.
	m = step([]AgentView{ag("a", "idle")})
	if m["a"][0] != transitionDone {
		t.Fatalf("working → idle is done: %v", m["a"])
	}
	if m = step([]AgentView{ag("a", "idle")}); m["a"] != none {
		t.Fatalf("idle is already read: %v", m["a"])
	}

	// After an outage (no agents) nothing replays.
	step(nil)
	if m = step([]AgentView{ag("a", "done"), ag("d", "error")}); m["a"] != none || m["d"] != none {
		t.Fatalf("panes back after an outage: %v", m)
	}
}

// A round too short for any list to show it working (a herdr event saw it)
// still ends anew, once per batch, from the status the Hub corrected.
func TestMarkPaneTransitionsWorkedBetweenLists(t *testing.T) {
	s := &Server{}
	var prev *PaneState
	step := func(worked map[string]bool, agents ...AgentView) map[string][2]string {
		st := &PaneState{OK: true, Agents: agents}
		s.markPaneTransitions(st, prev, worked)
		prev = st
		out := map[string][2]string{}
		for _, a := range st.Agents {
			out[a.PaneID] = [2]string{a.Transition, a.TransitionID}
		}
		return out
	}
	ag := func(pane, status string) AgentView { return AgentView{PaneID: pane, Status: status, IsAgent: true} }
	all := map[string]bool{"i": true, "d": true, "w": true, "r": true}
	none := [2]string{"", transitionIDNone}

	if m := step(all, ag("i", "idle"), ag("d", "done")); m["i"] != none || m["d"] != none {
		t.Fatalf("the first state stays silent: %v", m)
	}
	m := step(all, ag("i", "idle"), ag("d", "done"), ag("w", "waiting"), ag("r", "working"))
	if m["i"][0] != transitionDone || m["d"][0] != transitionDone || m["i"][1] == m["d"][1] {
		t.Fatalf("idle → idle and done → done after a round are done: %v", m)
	}
	if m["w"] != none || m["r"] != none {
		t.Fatalf("a corrected waiting or a still-working pane is no ending: %v", m)
	}
	d1 := m["d"]
	if m = step(nil, ag("i", "idle"), ag("d", "done")); m["i"] != none || m["d"] != d1 {
		t.Fatalf("one batch alerts once: %v", m)
	}
	if m = step(map[string]bool{"d": true}, ag("d", "done")); m["d"][0] != transitionDone || m["d"][1] == d1[1] {
		t.Fatalf("a new round over an open done episode is a new episode: %v vs %v", m["d"], d1)
	}

	// Another run in the pane (a /new, a worker's next run) is a first look:
	// neither the last run's work nor a round between lists alerts it, and
	// that round leaves worked, which the reminders take next. Its own
	// rounds alert as ever.
	run := func(a AgentView, binding string) AgentView { a.Binding = binding; return a }
	step(nil, run(ag("n", "working"), "b1"))
	if m = step(nil, run(ag("n", "done"), "b2")); m["n"] != none {
		t.Fatalf("working in one run, done in the next: %v", m["n"])
	}
	w := map[string]bool{"n": true}
	if m = step(w, run(ag("n", "done"), "b3")); m["n"] != none || w["n"] {
		t.Fatalf("a round between lists into another run: %v, worked %v", m["n"], w)
	}
	if m = step(map[string]bool{"n": true}, run(ag("n", "done"), "b3")); m["n"][0] != transitionDone {
		t.Fatalf("a round of the same run: %v", m["n"])
	}
}
