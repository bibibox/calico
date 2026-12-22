package calico

import (
	"cmp"
	"slices"
	"sync"
	"sync/atomic"
)

// A source's sample of one machine, as sessionSources tells it. Only a full
// answer says a pane or agent is gone; an error, a timeout, a paged or
// malformed answer or a lost node keeps the last full answer, shown read-only
// (AgentView.Stale), from which nothing advances: no binding, clock, release
// or reminder.
const (
	sampleFresh = "fresh" // its latest read answered in full
	sampleKept  = "kept"  // its latest read failed: the full one before stands
	sampleNone  = "none"  // no full answer yet
)

// The sources of a machine's panes: herdr its panes and agents, native its
// sessions' own logs and titles (a node's through its /api/titles, bridges
// and all), bridge the pane meta this Hub's bridges write.
const (
	sourceHerdr  = "herdr"
	sourceNative = "native"
	sourceBridge = "bridge"
)

// herdrSample is one machine's part of a herdr list.
type herdrSample struct {
	ws     []Workspace
	panes  []Pane
	agents []Agent
}

// herdrSamples keeps each machine's last full herdr answer, its panes and
// agents both listed, for the lists its herdr fails. A machine taken off the
// Hub drops it.
type herdrSamples struct {
	mu      sync.Mutex
	by      map[string]herdrSample
	last    map[string]string // each machine's sample in the latest list merged
	merged  uint64            // the turn of the latest list merged, every machine's at once
	changed uint64            // the last turn begun before a change no list then shows (dirty)
	turns   atomic.Uint64
}

// begin numbers a list as it begins, so one that answers late is known.
func (k *herdrSamples) begin() uint64 { return k.turns.Add(1) }

// dirty: Calico just changed what a list shows (a pane it launched, a machine
// joining or leaving), so no list begun till now is current.
func (k *herdrSamples) dirty() {
	k.mu.Lock()
	k.changed = k.turns.Load()
	k.mu.Unlock()
}

// current: the list begun at turn is the latest merged, and began after the
// last dirty.
func (k *herdrSamples) current(turn uint64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return turn == k.merged && turn > k.changed
}

// stale: the latest list shows machine's panes from a failed read, so what
// they show is not acted on (workerActions). Before any list, none is.
func (k *herdrSamples) stale(machine string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	st, ok := k.last[machine]
	return ok && st != sampleFresh
}

// merge takes snap's lists, begun at turn began, each with the machines that
// answered it, in: a machine whose panes and agents both answered keeps this
// one; one whose lists failed shows the kept one, or what did answer. snap
// then tells each machine's sample, and lists in full the machines it newly
// answers for. It returns the machines no longer on the Hub. A list begun
// before the latest merged, answered or not, tells nothing: snap shows what is
// kept as that one left it, listing none, and nothing is kept, dropped or
// gone.
func (k *herdrSamples) merge(snap *herdrSnapshot, began uint64, machines []string, wsOK, panesOK, agentsOK map[string]bool) (gone []string) {
	parts := make(map[string]*herdrSample, len(machines))
	part := func(id string) *herdrSample {
		p := parts[id]
		if p == nil {
			p = &herdrSample{}
			parts[id] = p
		}
		return p
	}
	for _, w := range snap.ws {
		p := part(machineOf(w.ID))
		p.ws = append(p.ws, w)
	}
	for _, x := range snap.panes {
		p := part(machineOf(x.ID))
		p.panes = append(p.panes, x)
	}
	for _, a := range snap.agents {
		p := part(machineOf(a.PaneID))
		p.agents = append(p.agents, a)
	}
	snap.sampled = make(map[string]string, len(machines))
	snap.listed = map[string]bool{}
	shown := make([]herdrSample, 0, len(machines))
	k.mu.Lock()
	if k.by == nil {
		k.by = map[string]herdrSample{}
	}
	late := began <= k.merged
	if !late {
		k.merged = began
		for id := range k.by {
			if !slices.Contains(machines, id) {
				delete(k.by, id)
				gone = append(gone, id)
			}
		}
	}
	for _, id := range machines {
		got := part(id)
		kept, has := k.by[id]
		switch full := panesOK[id] && agentsOK[id]; {
		case late:
			got = &kept // a list begun later merged meanwhile: it stands
			snap.sampled[id] = cmp.Or(k.last[id], sampleNone)
		case full:
			if !wsOK[id] && has {
				got.ws = kept.ws
			}
			k.by[id] = *got
			snap.sampled[id], snap.listed[id] = sampleFresh, true
		case has:
			got = &kept
			snap.sampled[id] = sampleKept
		default:
			snap.sampled[id] = sampleNone
		}
		shown = append(shown, *got)
	}
	if !late {
		k.last = snap.sampled
	}
	k.mu.Unlock()
	snap.ws, snap.panes, snap.agents = nil, nil, nil
	for _, p := range shown {
		snap.ws = append(snap.ws, p.ws...)
		snap.panes = append(snap.panes, p.panes...)
		snap.agents = append(snap.agents, p.agents...)
	}
	return gone
}

// stale: snap shows machine's panes from a failed read, the full one before
// or what part of it answered. A snapshot built by hand has none.
func (snap herdrSnapshot) stale(machine string) bool {
	return snap.sampled != nil && snap.sampled[machine] != sampleFresh
}

// freshAgents are snap's agents of the machines its latest read answered in full.
func (snap herdrSnapshot) freshAgents() []Agent {
	if snap.sampled == nil {
		return snap.agents
	}
	out := make([]Agent, 0, len(snap.agents))
	for _, a := range snap.agents {
		if !snap.stale(machineOf(a.PaneID)) {
			out = append(out, a)
		}
	}
	return out
}

// listedBy tells the machines snap lists in full, whose panes not in it are
// gone. One fetchHerdrSnapshot took knows; one built by hand goes by the
// machines whose herdr answered its last list.
func (snap herdrSnapshot) listedBy(h *Herdr, machines []Machine) func(machine string) bool {
	if snap.listed != nil {
		return func(m string) bool { return snap.listed[m] }
	}
	online := map[string]bool{"": h.MachineHerdrOK("")}
	for _, m := range machines {
		if !m.Local {
			online[m.ID] = m.Online && h.MachineHerdrOK(m.ID)
		}
	}
	return func(m string) bool { return online[m] }
}

// sampleSources is each machine's samples: herdr as snap holds it, native
// from its title cache, and bridge on this one.
func sampleSources(snap herdrSnapshot, machines []Machine, listed func(string) bool) sessionSources {
	out := make(sessionSources, len(machines))
	for _, m := range machines {
		herdr := snap.sampled[m.ID]
		if snap.sampled == nil {
			herdr = sampleNone
			if listed(m.ID) {
				herdr = sampleFresh
			}
		}
		native, bridge := titleSampleStates(m.ID)
		if !m.Local && !m.Online && native == sampleFresh {
			native = sampleKept // its node is away: no load since
		}
		out[m.ID] = map[string]string{sourceHerdr: herdr, sourceNative: native}
		if m.Local {
			out[m.ID][sourceBridge] = bridge
		}
	}
	return out
}

// fresh: st's sample of machine from source answered in full. A pane not in
// a fresh herdr sample is gone; one in it whose native sample is not fresh
// shows a session as last read, not to end, forget or remind by. One built
// by hand, with no sources, has every sample fresh.
func (st PaneState) fresh(machine, source string) bool {
	return st.Sources == nil || st.Sources[machine][source] == sampleFresh
}
