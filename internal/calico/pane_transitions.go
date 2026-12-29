package calico

import (
	"strconv"
	"sync/atomic"
	"time"
)

// Attention transitions are the Hub's one judgment of when a session newly
// needs you: blocked on a real dialog, errored, or done after working. An
// episode keeps its id while it holds (blocked or unread done/error), so each
// client alerts it once: a repeated or missed snapshot, a reconnect or a read
// never sends it again.
const (
	transitionBlocked = workerStatusBlocked
	transitionError   = workerStatusError
	transitionDone    = workerStatusDone
	// transitionIDNone marks an agent the Hub judged with no episode open, so
	// clients tell it from an older Hub that leaves them to judge.
	transitionIDNone = "-"
)

// Unique across restarts, so a page that outlives one never mistakes a new episode for one it alerted.
var (
	transitionIDBase = strconv.FormatInt(time.Now().UnixNano(), 36) + "."
	transitionIDSeq  atomic.Uint64
)

// markPaneTransitions marks st's agents against prev, the state it last
// marked (nil at first), on their own phase (foregroundStatus): a read or
// background work starting or ending alerts nothing. st already has its to-do
// queue and clocks (advanceLifecycle); prev is read-only. worked: panes a
// herdr event saw working since prev's list, each batch once. One shown from
// a kept sample (Stale) tells nothing new: an episode open stands, none opens.
// A pane running another session than in prev (anotherRun) or than its clocks
// held (paneLife.over: prev may show no binding, or not the pane) is a first
// look: the work worked saw there is the last run's, so it leaves worked, and
// the reminders, which take worked next, see no round of it either.
func (s *Server) markPaneTransitions(st *PaneState, prev *PaneState, worked map[string]bool) {
	var before map[string]*AgentView
	var askedBefore map[string]bool
	if prev != nil {
		before, askedBefore = agentsByPane(prev), askPanes(prev)
	}
	asked := askPanes(st)
	for i := range st.Agents {
		a := &st.Agents[i]
		a.Transition, a.TransitionID = "", transitionIDNone
		p := before[a.routeID()]
		if a.life != nil && a.life.over || p != nil && anotherRun(p, a) {
			delete(worked, a.routeID())
			p = nil
		}
		if p == nil {
			continue // the first look at it, or at its run: nothing has changed yet
		}
		fg := a.foregroundStatus()
		read := a.Status == workerStatusIdle || (a.Status == workerStatusError && a.Seen)
		same := p.Transition != "" && !read && p.foregroundStatus() == fg // the same episode
		kind := ""
		switch {
		case a.Stale:
		case worked[a.routeID()] && (fg == workerStatusDone || fg == workerStatusIdle):
			kind, same = transitionDone, false // a round begun and ended between two lists, however alike they look
		case !same:
			kind = paneTransition(p, a, askedBefore[a.routeID()], asked[a.routeID()])
		}
		switch {
		case same:
			a.Transition, a.TransitionID = p.Transition, p.TransitionID
		case kind != "":
			if kind == transitionDone && a.Machine == "" && a.IsAgent && a.Session != "" && !isHubSystemPane(*a) {
				s.queueOutputCapture([]AgentView{*a}, nil)
			}
			a.Transition, a.TransitionID = kind, transitionIDBase+strconv.FormatUint(transitionIDSeq.Add(1), 36)
		}
	}
}

// paneTransition is the alert a's change from p raises, if any. asked: its
// dialog is in the to-do queue (blocked, not silenced, menu really up).
func paneTransition(p, a *AgentView, askedBefore, asked bool) string {
	was, now := p.foregroundStatus(), a.foregroundStatus()
	switch {
	case asked:
		if was != now || !askedBefore {
			return transitionBlocked
		}
	case was == now:
	case now == workerStatusError:
		if !a.Seen {
			return transitionError
		}
	case was == workerStatusWorking && (now == workerStatusDone || now == workerStatusIdle):
		return transitionDone
	}
	return ""
}

func agentsByPane(st *PaneState) map[string]*AgentView {
	m := make(map[string]*AgentView, len(st.Agents))
	for i := range st.Agents {
		m[st.Agents[i].routeID()] = &st.Agents[i]
	}
	return m
}

func askPanes(st *PaneState) map[string]bool {
	m := map[string]bool{}
	for _, t := range st.Todo {
		if t.Kind == "ask" {
			m[t.PaneID] = true
		}
	}
	return m
}
