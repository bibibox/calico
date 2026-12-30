package calico

import (
	"encoding/json"
	"net"
	"time"
)

// Claude Code compacts a long conversation nobody has touched for most of an
// hour, before its prompt cache expires. herdr shows that as work that begins
// and ends, but no one asked for it and it answers nothing: it is no round,
// and the session's read mark, off-duty clock and alerts stay as its last
// round left them.
//
// Hooks in the settings of each session Calico starts tell the two apart
// (claudeHubHooks), over the line its requests come on (claude_asks.go):
// UserPromptSubmit as a round starts, whoever starts it, and PreCompact and
// PostCompact around a compaction Claude starts by itself, one inside a round
// too. A personal session last listed at rest that herdr lists at work
// therefore stands as it was until one of them, or roundHold, says what the
// work is.

const (
	// roundHold is how long work no hook has told of may pass for rest: the
	// hook of a round is told ahead of herdr's word, give or take a list.
	roundHold = 3 * time.Second
	// compactHold is the same for work that goes on after a compaction ended,
	// as other hooks of its end run.
	compactHold = 30 * time.Second
	// roundDue is how soon work told of shows in a list: till then a round
	// asked for is one, and past it a compaction herdr never listed is none.
	roundDue = time.Minute
)

// paneRest is a pane whose last list had it at rest, whatever it did since.
type paneRest struct {
	status  string    // the rest it was listed in: done or idle
	at      time.Time // first listed so
	since   time.Time // listed at work since
	compact bool      // told: Claude compacts the idle conversation
	over    bool      // told: that ended
	told    time.Time // when either was
}

// stands: the work listed since may still pass for the rest it was in.
func (r paneRest) stands(now time.Time) bool {
	switch {
	case !r.compact:
		return r.since.IsZero() || now.Sub(r.since) < roundHold
	case r.over:
		return now.Sub(r.told) < compactHold
	}
	return !r.since.IsZero() || now.Sub(r.told) < roundDue
}

// tellClaudeRound passes on what such a hook runs for, less the prompt or
// summary it came with. Claude takes what a hook prints as its own: this one
// prints nothing. A sub-agent's compaction is its own.
func tellClaudeRound(sock string, in claudeRequest) {
	if in.Agent != "" {
		return
	}
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	json.NewEncoder(conn).Encode(in)
}

// claudeTold takes what tellClaudeRound says: what a pane's session writes, and
// of a personal one its rounds.
func (s *Server) claudeTold(in claudeRequest) {
	switch in.Event {
	case "MessageDisplay":
		s.writings.wrote(in.Pane, in.Session, in.Message, in.Index, in.Delta, in.Final, time.Now())
	case "UserPromptSubmit":
		if s.herdr != nil {
			s.unparkSubmitted(in.Pane, in.Session)
		}
		s.writings.over(in.Pane, in.Session)
	}
	if s.herdr != nil && s.herdr.Born(in.Pane) && s.seen.told(in.Pane, in.Event, s.dutyNow()) {
		s.wakeState()
	}
}

// told: a hook in pane ran for event at now; it reports whether that says
// anything of what the pane shows.
func (sp *seenPanes) told(pane, event string, now time.Time) bool {
	sp.mu.Lock()
	sp.ensureMapsLocked()
	r, rests := sp.rests[pane]
	saved, news := false, true
	switch {
	case event == "UserPromptSubmit":
		sp.prompted[pane], saved = now, true
		if r.compact { // the work listed so far was the compaction's
			r.compact, r.since = false, time.Time{}
		}
	case event == "PreCompact" && rests && !sp.askedLocked(pane, now) && (r.since.IsZero() || r.stands(now)): // else inside a round no hook told of
		r.compact, r.over, r.told = true, false, now
	case event == "PostCompact" && r.compact:
		r.over, r.told = true, now
	default:
		news = false
	}
	if rests {
		sp.rests[pane] = r
	}
	sp.unlockPersist(saved)
	return news
}

// askedLocked: a round was asked of pane just now, by a hook's word or from a
// Calico page, so the work it shows next is that one's.
func (sp *seenPanes) askedLocked(pane string, now time.Time) bool {
	return now.Sub(sp.prompted[pane]) < roundDue || now.Sub(sp.sent[pane]) < roundDue
}

// heldLocked: what herdr lists of work in pane, at rest as r, is no round, or
// may be none, as its hooks would say of one. A message sent while it compacts
// waits for that to end, and its hook then says so.
func (sp *seenPanes) heldLocked(pane string, r paneRest, now time.Time) bool {
	return r.status != "" && r.stands(now) && (r.compact || !sp.prompted[pane].IsZero() && !sp.askedLocked(pane, now))
}

// stillRests is what pane, listed at work, shows at now instead: the rest it
// was in, and whether it compacts meanwhile; "" when it does work.
func (sp *seenPanes) stillRests(pane string, now time.Time) (status string, compacting bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	r := sp.rests[pane]
	if !sp.heldLocked(pane, r, now) {
		return "", false
	}
	return r.status, r.compact && !r.over
}

// listed takes in the status a fresh list shows of pane, worked: a herdr event
// saw it at work since the list before. It returns whether a round ran that no
// list shows, so that the rest shown now is that round's end and its clocks
// start over.
func (sp *seenPanes) listed(pane, status string, worked bool, now time.Time) bool {
	sp.mu.Lock()
	sp.ensureMapsLocked()
	r, rests := sp.rests[pane]
	held, dirty := sp.heldLocked(pane, r, now), false
	switch status {
	case workerStatusDone, workerStatusIdle:
		if held && r.compact {
			if r.since.IsZero() && !worked {
				break // told ahead of herdr
			}
			// herdr marks the end of any work unseen; a rest it had shown as seen
			// is, since its round ended.
			if _, done := sp.doneSince[pane]; status == workerStatusDone && r.status == workerStatusIdle && !done {
				end := sp.duty[pane].Active
				if end.IsZero() {
					end = r.at
				}
				sp.doneSince[pane], dirty = end, true
				if sp.at[pane].Before(end) {
					sp.at[pane] = end
				}
			}
			worked = false
		} else if worked = worked || !r.since.IsZero(); worked {
			dirty = sp.forgetLocked(pane)
			rests = false
		}
		if !rests {
			r.at = now
		}
		sp.rests[pane] = paneRest{status: status, at: r.at}
	case workerStatusWorking:
		if !held {
			delete(sp.rests, pane)
			break
		}
		worked = false
		if r.since.IsZero() {
			r.since = now
			sp.rests[pane] = r
		}
	case workerStatusBlocked:
		delete(sp.rests, pane)
	}
	sp.unlockPersist(dirty)
	return worked
}
