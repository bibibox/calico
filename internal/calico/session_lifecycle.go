package calico

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// An agent pane's lifecycle, as the Hub alone judges it: its own phase
// (Foreground, a finish still done once read), what shows of it (Status, a
// finish read showing idle), its error read (Seen), background work
// (Background) and, for an own personal session, the off-duty clock. Each is
// judged on its own: a read moves only the read mark and what shows; while
// background work runs there is no clock (no activity time or countdown, never
// off, never released); a personal session's finish alerts as its reply ends,
// background work or not (a Worker's status is the Super's, held working on
// it: bgHeld).
//
// A state pass samples each agent pane (paneLife, on its view). Only the
// broadcaster's pass, pages open or not, takes the sample in
// (advanceLifecycle), with its rounds too short for any list (worked) and the
// alerts it marks on the same views (markPaneTransitions). Building a state for
// a read (/api/state, project lists, references, Worker views) moves no clock,
// however often it polls: it shows what they hold, a countdown or activity
// time no pass has started not made up at the read. A read, a view, a send or
// a clock-out writes as it happens (seenPane, viewingPane, noteSent, offDuty).
// First listings and send times go the same way: a read shows them
// (firstSeen), the pass keeps them and forgets those of panes gone.

// paneLife is what a pass sampled of an agent pane for its clocks.
type paneLife struct {
	fg      string    // the status its finish mark runs on, a Worker's held by background work; "" none live
	failed  bool      // its status is error
	run     time.Time // its run's start: a finish marked before is its pane's last run's
	errRun  time.Time // the same for its error
	duty    bool      // an own personal session, on the off-duty clock
	side    bool      // a side chat, whose finish holds no clock
	managed bool      // a Worker's: the Super shows its status, a finish read already
	first   bool      // its first listing is kept (seenPanes.first): every agent pane but the Hub's router
	term    string    // the herdr terminal its list names
	fresh   bool      // that list is fresh: only such tells another terminal
	over    bool      // the pass found it runs another session than its clocks held; set by each pass (advanceLifecycle)
}

// paneListing is what a fresh list showed, for the pass to forget the first
// listings and send times of the panes gone.
type paneListing struct {
	at     time.Time         // when it was taken: a pane sent a message since is not in it yet
	alive  map[string]bool   // every pane it lists, shells too
	listed func(string) bool // the machines it lists in full: another's panes are not gone
}

// paneShown is what a pane's clocks hold for its view.
type paneShown struct {
	read, seen bool // its finish read since; its error read since
	duty       paneDuty
	wait       time.Duration // what duty counts down
}

// foregroundStatus is a's own phase, a finish read or not; a view built by
// hand without one goes by its Status.
func (a AgentView) foregroundStatus() string { return cmp.Or(a.Foreground, a.Status) }

// anotherRun: a's pane runs another session than in p, one pass before (a
// /new, a worker's next run); an unknown binding tells nothing. What its
// clocks and alert held was the last run's.
func anotherRun(p, a *AgentView) bool {
	return p.Binding != "" && a.Binding != "" && p.Binding != a.Binding
}

// reboundLocked: v's pane runs another session than its clocks were last kept
// for (paneSight.Binding), both known: a /new no state before shows (a Hub
// restart, the pane missing from it). A kept sample tells nothing.
func (sp *seenPanes) reboundLocked(v *AgentView) bool {
	b := sp.first[v.routeID()].Binding
	return !v.Stale && b != "" && v.Binding != "" && b != v.Binding
}

// lifeLocked judges pane's clocks on l, this pass's sample, and bg: read
// marks at wall (mark's clock), the off-duty clock at now (the Hub's). One
// shown from a kept sample (stale) moves nothing and shows as it stands; over:
// the pane runs another session than they hold, so they start over. Only with
// keep do the clocks hold what a fresh sample moves; changed: they did.
// Without it, the off-duty clock shows no time first made now: a read's
// countdown would drift with each poll and find nothing to clock out of.
func (sp *seenPanes) lifeLocked(v *AgentView, over, keep bool, wall, now time.Time) (r paneShown, changed bool) {
	pane, l, bg, stale := v.routeID(), v.life, v.Background, v.Stale
	if over && keep {
		changed = sp.forgetLocked(pane)
	}
	done, failed, d, at := sp.doneSince[pane], sp.errorSince[pane], sp.duty[pane], sp.at[pane]
	if over { // a read shows what a keep starts: no clock, nothing of it read
		d, at = paneDuty{}, time.Time{}
	}
	if !stale {
		var c bool
		if l.fg != "" {
			done, c = markOn(sp.doneSince, pane, l.fg == workerStatusDone, l.run, wall, keep)
			changed = changed || c
		}
		failed, c = markOn(sp.errorSince, pane, l.failed, l.errRun, wall, keep)
		changed = changed || c
	}
	r.read = l.fg == workerStatusDone && readAt(at, done)
	r.seen = l.failed && readAt(at, failed)
	if l.duty && !stale {
		shows := l.fg
		if r.read {
			shows = workerStatusIdle
		}
		rest, side := restOf(shows, r.seen, bg), l.side || d.Side
		if !side && rest != restBusy && slices.Contains(sp.pins, newSessionKey(v.Kind, v.Session, v.Machine)) {
			rest = restNews
		}
		if side && rest == restNews {
			rest = restSettled
		}
		if v.Queue != nil && rest != restBusy { // what I wrote it waits here: it is not off for good
			rest = restNews
		}
		next := d.take(rest, now, sp.waitLocked(paneDuty{Side: side}))
		if next != (paneDuty{}) {
			next.Side = side
		}
		switch {
		case keep && next != d:
			sp.setDutyLocked(pane, next)
		case !keep:
			if next.Active != d.Active {
				next.Active = time.Time{}
			}
			if next.Since != d.Since {
				next.Since = time.Time{}
			}
		}
		changed, d = changed || next != d, next
	}
	r.duty, r.wait = d, sp.waitLocked(d)
	return r, changed
}

// look shows v, its binding given (withBindings), what its pane's clocks make
// of this pass's sample, moving none.
func (sp *seenPanes) look(v *AgentView, now time.Time) {
	sp.mu.Lock()
	over := sp.reboundLocked(v)
	if v.life.first {
		_, other := sp.sightLocked(v.routeID(), v.life, now)
		over = over || other
	}
	r, _ := sp.lifeLocked(v, over, false, time.Now(), now)
	sp.mu.Unlock()
	v.showLife(r)
}

// showLife puts what its clocks hold on v: a personal session's finish read
// shows idle (a Worker's the Super showed so already), an error read is Seen,
// and an own personal session shows its off-duty clock.
func (v *AgentView) showLife(r paneShown) {
	if !v.life.managed {
		v.Status = v.Foreground
		if r.read {
			v.Status = workerStatusIdle
		}
		v.DisplayStatus = v.Status
	}
	v.Seen = r.seen
	if v.life.duty {
		v.Duty, v.Away, v.OffAt = r.duty.shown(r.wait)
		v.Updated = nil
		if active := r.duty.Active; !active.IsZero() {
			v.Updated = &active
		}
	}
}

// advanceLifecycle takes st, the state the broadcaster just built, in at now:
// the one step that moves agent panes' clocks and first listings, all under
// one lock and one write, each view then showing what they hold. A pane whose
// run changed since prev, the state before, or since its clocks were last kept
// (reboundLocked), or that a fresh list shows in another terminal, starts its
// clocks over and its alerts too (paneLife.over); a known run, not from a kept sample, is kept as theirs. A fresh list
// forgets the first listings and send times of panes gone ("x:" ones age out
// by the cap), and clocks of panes no longer this Hub's own personal sessions
// go ("x:" ones age out in observeExternal).
func (s *Server) advanceLifecycle(st *PaneState, prev *PaneState, now time.Time) {
	var before map[string]*AgentView
	if prev != nil {
		before = agentsByPane(prev)
	}
	sp, wall := &s.seen, time.Now()
	sp.mu.Lock()
	sp.ensureMapsLocked()
	dirty := false
	if l := st.listing; l != nil {
		dirty = sp.forgetPanesLocked(func(p string, at time.Time) bool {
			_, m := split(p)
			return strings.HasPrefix(p, "x:") || l.alive[p] || !l.listed(m) || at.After(l.at)
		})
	}
	for i := range st.Agents {
		v := &st.Agents[i]
		if v.life == nil {
			continue
		}
		p := before[v.routeID()]
		over := p != nil && !v.Stale && anotherRun(p, v) || sp.reboundLocked(v)
		if v.life.first {
			run := v.Binding
			if v.Stale {
				run = ""
			}
			other, changed := sp.sightedLocked(v.routeID(), v.life, run, now)
			over, dirty = over || other, dirty || changed
		}
		v.life.over = over
		r, changed := sp.lifeLocked(v, over, true, wall, now)
		dirty = dirty || changed
		v.showLife(r)
	}
	for p := range sp.duty {
		if strings.HasPrefix(p, "local-") {
			if st.listing != nil && !st.listing.alive[p] {
				dirty = sp.forgetLocked(p) || dirty
			}
			continue
		}
		if !strings.HasPrefix(p, "x:") && !s.herdr.Born(p) {
			delete(sp.duty, p)
			dirty = true
		}
	}
	sp.unlockPersist(dirty)
}
