package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// When an agent exits (its pane closes, or the program quits back to the
// shell) its conversation is still on disk. The hub remembers those sessions
// so they can be read and continued later.

type Ended struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // claude | codex | agy | doubao | cursor
	Machine     string    `json:"machine,omitempty"`
	Cwd         string    `json:"cwd"`
	Title       string    `json:"title,omitempty"`
	Name        string    `json:"name,omitempty"`
	Label       string    `json:"label,omitempty"`
	Model       string    `json:"model,omitempty"`
	Effort      string    `json:"effort,omitempty"`
	Perm        *string   `json:"perm,omitempty"` // off duty: nil for older records, "" for the agent's own setting
	Thread      string    `json:"thread,omitempty"`
	CreatedBy   string    `json:"created_by,omitempty"`
	Subscribers []string  `json:"subscribers,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	Unflushed   bool      `json:"unflushed,omitempty"`
	CalicoBorn  bool      `json:"calico_born,omitempty"` // the conversation started here, in a pane or directly
	Draft       string    `json:"draft,omitempty"`       // a fork put aside: the question it was forked at, as the chat view showed it
	Session     string    `json:"session"`
	Ended       time.Time `json:"ended"`
	// LaunchBackend identifies a run this Hub opened without a pane.
	LaunchBackend string `json:"launch_backend,omitempty"`
	// A fresh personal thread can be closed before its first prompt.
	TitleOnSend bool `json:"title_on_send,omitempty"`
	// PermissionInferred marks a displayed mode that must not be applied on resume.
	PermissionInferred bool `json:"permission_inferred,omitempty"`
	// SID: on the list's copies only (endedViews), the hub's record of the
	// session and the ids it took in; never kept.
	SID        string   `json:"sid,omitempty"`
	SIDAliases []string `json:"sid_aliases,omitempty"`
	// ForkedFrom: on those copies too, where a side chat belongs.
	ForkedFrom *ForkOrigin `json:"forked_from,omitempty"`
	// Archived: on those copies too, put away by hand (session_archive.go).
	Archived bool `json:"archived,omitempty"`
	// Actions: on those copies too, what the page can do with it (session_actions.go).
	Actions *sessionActions `json:"actions,omitempty"`
}

const maxEnded = 200

var history = struct {
	sync.Mutex
	list   []*Ended
	loaded bool
}{}

func (s *Server) healEndedEntryLocked(e *Ended) bool {
	if e == nil || !isDirtyTerminalTitle(e.Title) {
		return false
	}
	e.Title = ""
	if lbl := cleanWorkerLabel(e.Label); lbl != "" {
		e.Title = lbl
		return true
	}
	if e.Name != "" && s != nil {
		if wLabel, ok := s.sup.storedWorkerLabel(e.Name); ok {
			if lbl := cleanWorkerLabel(wLabel); lbl != "" {
				e.Label = lbl
				e.Title = lbl
			}
		}
	}
	return true
}

func (s *Server) loadHistory() {
	if history.loaded {
		return
	}
	history.loaded = true
	if raw, ok := s.sup.loadKV("ended_sessions"); ok {
		json.Unmarshal([]byte(raw), &history.list)
		healed := false
		for _, e := range history.list {
			if s.healEndedEntryLocked(e) {
				healed = true
			}
		}
		if healed {
			s.saveHistory()
		}
	}
}

// saveHistory writes the history to the database, if the hub has one.
func (s *Server) saveHistory() error {
	if !s.sup.hasDB() {
		return nil
	}
	b, _ := json.Marshal(history.list)
	err := saveKVSessions(s.sup.db, "ended_sessions", string(b))
	if err != nil {
		log.Printf("save ended sessions: %v", err)
	}
	return err
}

func mergeEndedMeta(dst, prev *Ended) {
	if dst == nil || prev == nil {
		return
	}
	if isDirtyTerminalTitle(dst.Title) {
		dst.Title = ""
	}
	if dst.Cwd == "" {
		dst.Cwd = prev.Cwd
	}
	if dst.Name == "" {
		dst.Name = prev.Name
	}
	if dst.Label == "" {
		dst.Label = prev.Label
	}
	if dst.Title == "" {
		if prev.Title != "" && !isDirtyTerminalTitle(prev.Title) {
			dst.Title = prev.Title
		} else if lbl := cleanWorkerLabel(dst.Label); lbl != "" {
			dst.Title = lbl
		}
	}
	if dst.Model == "" {
		dst.Model = prev.Model
	}
	if dst.Effort == "" {
		dst.Effort = prev.Effort
	}
	if dst.Thread == "" {
		dst.Thread = prev.Thread
	}
	if dst.CreatedBy == "" {
		dst.CreatedBy = prev.CreatedBy
	}
	if len(dst.Subscribers) == 0 && len(prev.Subscribers) > 0 {
		dst.Subscribers = append([]string(nil), prev.Subscribers...)
	}
	if dst.Reason == "" {
		dst.Reason = prev.Reason
	}
	if !dst.Unflushed && prev.Unflushed {
		dst.Unflushed = true
	}
	if dst.Draft == "" {
		dst.Draft = prev.Draft
	}
	dst.CalicoBorn = dst.CalicoBorn || prev.CalicoBorn
}

func (s *Server) remember(e *Ended) { s.record(e, false) }

// record puts e first in history and saves it. A save that fails keeps e for
// the next one, or with undo puts the history back as it was and says why.
func (s *Server) record(e *Ended, undo bool) error {
	if e == nil {
		return nil
	}
	if isDirtyTerminalTitle(e.Title) {
		e.Title = ""
	}
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	old, kept := history.list, []*Ended(nil)
	var prevID string
	for _, x := range history.list {
		if x.key() == e.key() {
			if prevID == "" && x.ID != "" {
				prevID = x.ID
			}
			mergeEndedMeta(e, x)
			continue
		}
		kept = append(kept, x)
	}
	if e.Title == "" {
		if lbl := cleanWorkerLabel(e.Label); lbl != "" {
			e.Title = lbl
		}
	}
	if prevID != "" {
		e.ID = prevID
	} else if e.ID == "" { // one put back after its pane forgot it keeps its id
		e.ID = randomToken()[:10]
	}
	history.list = append([]*Ended{e}, kept...)
	if len(history.list) > maxEnded { // side chats have a cap of their own: none pushes a listed session out; the archived have none
		n, away := map[bool]int{}, s.archivedNow()
		pins := s.seen.sessionPins()
		history.list = slices.DeleteFunc(history.list, func(x *Ended) bool {
			if _, ok := away[x.key()]; ok || slices.Contains(pins, x.key()) {
				return false
			}
			side := s.sideChatOrigin(x.Kind, x.Session, x.Machine) != nil
			n[side]++
			return n[side] > maxEnded
		})
	}
	if err := s.saveHistory(); err != nil && undo {
		history.list = old
		return err
	}
	return nil
}

// findEndedByName returns the archived session of a worker no longer kept,
// by its name alone: the one conversation (native key, kind and session) under
// it, or nil. A conversation the human started in a Calico pane is theirs,
// whatever its name; of two under one name, say two machines', neither.
func (s *Server) findEndedByName(name string) *Ended {
	if s == nil || name == "" {
		return nil
	}
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	var best *Ended
	for _, x := range history.list {
		if x == nil || x.Name != name || x.CalicoBorn {
			continue
		}
		k := x.key()
		if k[0] == "" || k[2] == "" {
			continue
		}
		if best != nil && best.key() != k {
			return nil
		}
		if best == nil || x.Ended.After(best.Ended) {
			best = x
		}
	}
	if best == nil {
		return nil
	}
	cp := *best
	if len(best.Subscribers) > 0 {
		cp.Subscribers = append([]string(nil), best.Subscribers...)
	}
	return &cp
}

// findEndedForWorker returns the archived session of a worker run: its
// session's, by native key alone. A run with no session yet takes the one
// archive under its name, of its machine and kind, ended since it was created
// and not the human's (CalicoBorn); none when it lacks a name, kind or creation
// time, or more than one would do: never an earlier generation's, another
// machine's, or a guess.
func (s *Server) findEndedForWorker(wk *Worker) *Ended {
	if s == nil || wk == nil {
		return nil
	}
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	want := workerNativeKey(wk)
	bySession := want[0] != "" && want[2] != ""
	byName := want[0] != "" && want[2] == "" && wk.Name != "" && !wk.CreatedAt.IsZero()
	var best *Ended
	for _, x := range history.list {
		if x == nil || x.Session == "" {
			continue
		}
		k := x.key()
		switch {
		case bySession && k == want:
		case byName && x.Name == wk.Name && k[0] == want[0] && k[1] == want[1] && !x.CalicoBorn && !x.Ended.Before(wk.CreatedAt):
			if best != nil && best.key() != k {
				return nil
			}
		default:
			continue
		}
		if best == nil || x.Ended.After(best.Ended) {
			best = x
		}
	}
	if best == nil {
		return nil
	}
	cp := *best
	if len(best.Subscribers) > 0 {
		cp.Subscribers = append([]string(nil), best.Subscribers...)
	}
	return &cp
}

// forgetSession drops a session that is live again (it was continued).
func (s *Server) forgetSession(kind, machine, session string) {
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	k := newSessionKey(kind, session, machine)
	kept := history.list[:0]
	for _, x := range history.list {
		if x.key() != k {
			kept = append(kept, x)
		}
	}
	if len(kept) != len(history.list) {
		history.list = kept
		s.saveHistory()
	}
}

// continuesCalicoBorn: args resume a conversation Calico started on this
// machine (the web's "continue this session" on its history entry).
func (s *Server) continuesCalicoBorn(args []string) bool {
	if len(args) == 0 {
		return false
	}
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	for _, h := range history.list {
		if h.CalicoBorn && h.Machine == "" && slices.Equal(args, resumeArgs(h.Kind, h.Session)) {
			return true
		}
	}
	return false
}

// endingSeen is an agent watchEndings saw listed, and since when it is not;
// closed: the time off (Updated) it went to history in, its pane closed by
// this loop (releaseOffDuty), kept until a full list no longer shows it.
type endingSeen struct {
	Ended
	missAt, closed time.Time
}

// watchEndings records the agents that went away and lets off-duty sessions
// go, on each state the broadcaster builds from a fresh herdr list (never on
// one built again from an older list); beside it, until ctx ends, its own loop
// follows the sessions outside herdr, their clocks and reminders
// (watchExternalLoop), and another the archived ones (watchArchivedLoop).
func (s *Server) watchEndings(ctx context.Context) {
	b := s.broadcaster()
	prev := map[string]*endingSeen{}
	retry := map[string]time.Time{} // an own pane's time off (releaseKey) → no try to put it in history before then
	go s.watchExternalLoop(ctx)
	go s.watchArchivedLoop(ctx)
	go s.backfillOffDutyPerms(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case st := <-b.fresh:
			b.recheck.Store(s.observeEndings(ctx, st, prev, retry))
		}
	}
}

// observeEndings takes one fresh state; pending: an agent missing from it
// waits on a later list to count as gone. A pane shown from a kept sample
// (Stale), or with its session from a native read that failed, stays as
// last seen, and one of a machine not listed whole is not missing: neither
// ends, is forgotten from history or goes off duty.
func (s *Server) observeEndings(ctx context.Context, st PaneState, prev map[string]*endingSeen, retry map[string]time.Time) (pending bool) {
	now := map[string]bool{}
	seenAt := time.Now()
	for _, a := range st.Agents {
		if a.ID != "" {
			continue
		}
		// A pane this loop closed, in a list taken before the close however late
		// it comes, shows its session in that time off, or none where a list
		// since dropped its birth: it neither takes the entry back nor goes
		// again. Another session or time off under its id is another run.
		if p := prev[a.PaneID]; p != nil && !p.closed.IsZero() {
			if (a.Session == "" || a.Session == p.Session) && (a.Updated == nil || a.Updated.Equal(p.closed)) {
				now[a.PaneID] = true
				continue
			}
			delete(prev, a.PaneID)
		}
		// Skip panes that GC is closing or just closed, or that just went to
		// history (releaseOffDuty, putForkAside), so an in-flight poll cannot
		// call forgetSession and wipe the freshly archived entry.
		if s.sup != nil && s.sup.isPaneGCProtected(a.PaneID, seenAt) {
			delete(prev, a.PaneID)
			continue
		}
		now[a.PaneID] = true
		if a.Stale || !st.fresh(a.Machine, sourceNative) {
			continue
		}
		// Calico's own session isn't one to reopen.
		if isHubSystemPane(a) || a.Session == "" {
			delete(prev, a.PaneID)
			continue
		}
		kind := a.Kind
		if kind == "antigravity" {
			kind = "agy"
		}
		title := a.Topic
		if isDirtyTerminalTitle(title) {
			title = ""
		}
		label := cleanWorkerLabel(a.Label)
		if title == "" {
			title = label
		}
		if old := prev[a.PaneID]; old != nil {
			if label == "" {
				label = old.Label
			}
			if title == "" && !isDirtyTerminalTitle(old.Title) {
				title = old.Title
			}
		}
		model, effort := strings.TrimSpace(a.Model), cleanEffortForView(a.Effort)
		if a.Run != nil {
			if model == "" {
				model = strings.TrimSpace(a.Run[0])
			}
			if effort == "" {
				effort = cleanEffortForView(a.Run[1])
			}
		}
		prev[a.PaneID] = &endingSeen{Ended: Ended{Kind: kind, Machine: a.Machine, Cwd: a.Cwd, Title: title, Name: a.Name, Label: label, Model: model, Effort: effort, CalicoBorn: s.herdr.Born(a.PaneID), Session: a.Session}}
		s.forgetSession(kind, a.Machine, a.Session)
	}
	// One off-duty session a pass goes to history, from this loop: beside it,
	// the loop would forget the entry of a pane it still lists.
	maps.DeleteFunc(retry, func(_ string, at time.Time) bool { return !seenAt.Before(at) })
	if a, ok := s.offDutyRelease(st, prev, retry, seenAt); ok {
		rc, rcancel := context.WithTimeout(ctx, 20*time.Second)
		if a.ID != "" {
			if !s.releasePersonal(rc, a) {
				retry[releaseKey(a)] = time.Now().Add(releaseRetry)
			}
		} else if p := prev[a.PaneID]; s.releaseOffDuty(rc, a, p.Ended) {
			p.closed = *a.Updated
		} else {
			retry[releaseKey(a)] = time.Now().Add(releaseRetry)
		}
		rcancel()
	}
	if st.Error != "" { // only native sessions listed: no news of any pane
		return false
	}
	for id, p := range prev {
		if now[id] || !st.fresh(p.Machine, sourceHerdr) {
			p.missAt = time.Time{} // listed, or its machine went away, not the agent
			continue
		}
		// Missing a while: herdr can briefly drop an agent while it restarts.
		if p.missAt.IsZero() {
			p.missAt = seenAt
		}
		if seenAt.Sub(p.missAt) < idleStateInterval {
			pending = true
			continue
		}
		delete(prev, id)
		if !p.closed.IsZero() {
			continue // gone as closed: in history since
		}
		e := p.Ended
		e.Ended = time.Now()
		s.remember(&e)
	}
	return pending
}

// releaseRetry is how long an off-duty session that could not go to history
// waits before the next try, in the same time off.
const releaseRetry = 2 * time.Minute

// releaseKey names a's time off by when it last stopped working (Updated): a
// send starts a new one (noteSent), which an earlier failed try never holds up.
func releaseKey(a AgentView) string { return a.routeID() + " " + a.Updated.Format(time.RFC3339Nano) }

// offDutyRelease picks one of this Hub's own personal sessions off duty for
// good (offForGood) to go to history: on this computer, idle or with its error
// read (a side chat's end needs no reading), no background work, alone in its workspace, with a session to reopen,
// and not waiting out an earlier try in this time off; never one a failed read
// shows (Stale, or its session from a native read that failed), nor one
// observeEndings left out of prev or holds as closed (GC closing or just
// closed it, or it went to history).
func (s *Server) offDutyRelease(st PaneState, prev map[string]*endingSeen, retry map[string]time.Time, now time.Time) (AgentView, bool) {
	inWS := map[string]int{}
	for _, v := range slices.Concat(st.Agents, st.Shells) {
		inWS[v.WorkspaceID]++
	}
	for _, a := range st.Agents {
		if p := prev[a.PaneID]; a.ID == "" && (p == nil || !p.closed.IsZero()) {
			continue
		}
		if a.Duty == "off" && !a.Stale && !a.held && !a.Background && (a.ID != "" || st.fresh(a.Machine, sourceNative) && inWS[a.WorkspaceID] == 1) && a.Updated != nil && a.Machine == "" && a.Session != "" &&
			(a.Status == workerStatusIdle || a.Status == workerStatusError && (a.Seen || a.sideChat()) || a.Status == workerStatusDone && a.sideChat()) &&
			!now.Before(retry[releaseKey(a)]) && s.seen.offForGood(a.routeID(), *a.Updated, s.dutyNow()) {
			return a, true
		}
	}
	return AgentView{}, false
}

// releaseOffDuty puts a's session, kept as e, in history and closes its
// workspace, which ends its process; a message from its history entry later
// resumes the same conversation. Its conversation must be on disk and its
// screen and processes quiet; then, with sends held off (holdPane), a fresh
// look must still find this launch's pane, in the terminal it was first listed
// with, settled with no news since a showed it, alone in its workspace, in the
// same time off, losing nothing (paneKeepsWork) and running the run a was
// picked in (ownRun), a personal one (no Worker group). History is saved
// before the close so a crash in between keeps it (a pane still alive forgets
// it on the next pass); a save that fails keeps the pane, and a failed close,
// or a message or another run by the time the save is done, takes the entry
// back.
func (s *Server) releaseOffDuty(ctx context.Context, a AgentView, e Ended) bool {
	if a.WorkerGroup != "" || resumeArgs(e.Kind, e.Session) == nil || a.CreatedAt == nil || a.Updated == nil || !e.CalicoBorn ||
		e.Kind == "codex" && s.codexSessionUnsure(a.PaneID, e.Session) {
		return false
	}
	if path, _ := s.findTranscript(e.Kind, "id", e.Session, "", e.Cwd); path == "" {
		return false
	}
	rr, err := s.herdr.Read(ctx, a.PaneID, "detection", "text", 0)
	if err != nil || screenHasActiveWork(rr.Text) || s.paneHasLocalWork(ctx, a.PaneID, a.Kind) {
		return false
	}
	done, ok := s.holdPane(a.PaneID, true)
	if !ok {
		return false
	}
	defer done()
	panes, err := s.herdr.PanesOnMachine(ctx, "")
	if err != nil {
		return false
	}
	inWS, settled, term, fg := 0, false, s.seen.firstTerm(a.PaneID), a.foregroundStatus()
	for _, p := range panes {
		if p.WorkspaceID == a.WorkspaceID {
			inWS++
			// A finish only where a showed one (a Codex error its log tells may
			// list as done), an error only the one a showed read: one since is
			// unread news, whatever a's read said.
			st := p.AgentStatus
			settled = settled || p.ID == a.PaneID && p.TerminalID == term && (st == workerStatusIdle ||
				st == workerStatusDone && fg != workerStatusIdle || st == workerStatusError && fg == workerStatusError && a.Seen)
		}
	}
	still := func() bool {
		return !slices.Contains(s.seen.sessionPins(), e.key()) && s.seen.offForGood(a.PaneID, *a.Updated, s.dutyNow()) && s.ownRun(a, e.Session, term)
	}
	if inWS != 1 || !settled || !s.herdr.BornAt(a.PaneID).Equal(*a.CreatedAt) || !still() ||
		s.paneKeepsWork(ctx, a, e.Session) || ctx.Err() != nil {
		return false
	}
	s.seen.pinMu.Lock()
	defer s.seen.pinMu.Unlock()
	e.Reason, e.Ended = "off_duty", *a.Updated // by when it last worked, where its off-duty row sat
	// State prefers the mode seen in the running agent, falling back to the
	// launch choice (all we have for agy). Claude's screen here is newer.
	mode := a.Perm
	if e.Kind == "claude" {
		if current := claudeScreenPerm(rr.Text); current != "" {
			mode = current
		}
	}
	e.Perm = offDutyPerm(e.Kind, mode)
	if err := s.closeToHistory(ctx, a.PaneID, a.WorkspaceID, &e, still); err != nil {
		if err != errCloseOff {
			log.Printf("off duty: keeping %s: %v", a.PaneID, err)
		}
		return false
	}
	s.excludeSession(e.Kind, e.Session) // no new pane here guesses it is theirs
	log.Printf("off duty: %s (%s %s) went to history", a.PaneID, e.Kind, e.Session)
	return true
}

var errCloseOff = errors.New("the session moved on")

// closeToHistory saves e, the session in pane, in history, then closes its
// workspace ws. still, asked once more after the save and right before the
// close, holding no lock across it, calls it off (errCloseOff). Whatever fails
// leaves the pane open and no entry.
func (s *Server) closeToHistory(ctx context.Context, pane, ws string, e *Ended, still func() bool) (err error) {
	if s.sup != nil {
		// A list taken before the close, however soon after the save it lands,
		// must neither forget the entry nor pick the pane again; the loop that
		// closed it holds it as closed (endingSeen) for as long as lists still
		// show it.
		mark := func(closed bool) {
			s.sup.mu.Lock()
			defer s.sup.mu.Unlock()
			if s.sup.recordRecentlyClosedPaneLocked(pane, time.Now()); !closed {
				delete(s.sup.gc.recentlyClosed, pane)
			}
		}
		mark(true)
		defer func() { mark(err == nil) }()
	}
	if err := s.record(e, true); err != nil {
		return err
	}
	if !still() {
		s.forgetSession(e.Kind, "", e.Session)
		return errCloseOff
	}
	if err := s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws}, nil); err != nil && !isHerdrNotFoundErr(err) {
		s.forgetSession(e.Kind, "", e.Session)
		return fmt.Errorf("close workspace %s: %w", ws, err)
	}
	return nil
}

// paneKeepsWork: closing a's pane would lose something, as herdr names another
// session in it, or its Claude Code or Codex has text typed into the input box
// (a dim suggestion or placeholder is not). herdr often names no session or
// even agent, so a's own kind says whose box to read.
func (s *Server) paneKeepsWork(ctx context.Context, a AgentView, session string) bool {
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": a.PaneID}, &info); err != nil && !isHerdrNotFoundErr(err) {
		return true
	}
	if as := info.Agent.Session; as != nil {
		if id := sessionID(as.Kind, as.Value); id != "" && id != session {
			return true
		}
	}
	if a.Kind != "claude" && a.Kind != "codex" {
		return false
	}
	rr, err := s.herdr.Read(ctx, a.PaneID, "visible", "ansi", 0)
	typed, _, _ := promptBox(rr.Text)
	return err != nil || typed != ""
}

// ownRun: a's pane still runs the personal run a was picked in, on session in
// terminal term: no worker's, and the run its binding names now
// (session_bindings.go), the record and native key (kind as canonical) a
// showed, read under the bindings' lock as syncBindings may change it. A pane
// with no binding, as on a Hub without its database, goes by the other
// checks; a view that had none while the pane has one named a session the
// pane left.
func (s *Server) ownRun(a AgentView, session, term string) bool {
	if _, _, managed := s.sup.knownWorkerPane(a.PaneID, a.PaneID, ""); managed {
		return false
	}
	b := &s.bindings
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.m[a.PaneID]
	if e == nil {
		return a.Binding == ""
	}
	return e.sid == a.SID && e.binding == a.Binding && e.key() == newSessionKey(a.Kind, session, a.Machine) &&
		e.worker == 0 && (e.terminal == "" || e.terminal == term)
}

// holdPane holds pane for a send, or with release for releaseOffDuty, which
// waits for no send under way and refuses new ones until done is called.
func (s *Server) holdPane(pane string, release bool) (done func(), ok bool) {
	d := 1
	if release {
		d = -1
	}
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if n := s.holds[pane]; n < 0 || (release && n > 0) {
		return nil, false
	}
	if s.holds == nil {
		s.holds = map[string]int{}
	}
	s.holds[pane] += d
	return func() {
		s.holdMu.Lock()
		defer s.holdMu.Unlock()
		if s.holds[pane] -= d; s.holds[pane] == 0 {
			delete(s.holds, pane)
		}
	}, true
}

// holdSend holds pane for a send, answering 409 when it is going to history.
func (s *Server) holdSend(w http.ResponseWriter, pane string) (func(), bool) {
	done, ok := s.holdPane(pane, false)
	if !ok {
		writeJSON(w, 409, map[string]any{"code": "pane_released", "error": "这个会话正在下班转成历史，消息没有发出"})
		return nil, false
	}
	turn := s.sendTurn(pane)
	turn.RLock()
	return func() { turn.RUnlock(); done() }, true
}

// sendTurn keeps sends into pane out while its queue is taken apart and sent
// again (withdrawQueued); otherwise they go as they come.
func (s *Server) sendTurn(pane string) *sync.RWMutex {
	m, _ := s.sendTurns.LoadOrStore(pane, &sync.RWMutex{})
	return m.(*sync.RWMutex)
}

// endedSessions is a copy of the ended sessions the hub remembers.
func (s *Server) endedSessions() []*Ended {
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	return append([]*Ended{}, history.list...)
}

func (s *Server) listHistory(w http.ResponseWriter, r *http.Request) {
	writeList(w, r, &s.histVersion, func() any {
		list := s.endedViews(s.endedSessions())
		sort.SliceStable(list, func(i, j int) bool { return list[i].Ended.After(list[j].Ended) })
		// peer_resume: for the page's linked Hubs' lists (peerResumeArgs), unchanging, so the ETag stays.
		return map[string]any{"sessions": list, "peer_resume": peerResumeArgs()}
	})
}

func (s *Server) deleteHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	history.Lock()
	s.loadHistory()
	kept := history.list[:0]
	for _, x := range history.list {
		if x.ID != id {
			kept = append(kept, x)
		}
	}
	history.list = kept
	s.saveHistory()
	history.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// settleEndedTranscriptMessages closes any dangling in-flight tool or thought
// steps left behind when a session was interrupted or terminated mid-step.
func settleEndedTranscriptMessages(msgs []*Message) []*Message {
	for _, m := range msgs {
		if m == nil {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(m.Status))
		switch m.Kind {
		case "tool":
			if m.Subagent != nil && m.Subagent.Background { // runs past its turn: its own notice settles it
				continue
			}
			if st == "running" || st == "in_progress" || st == "pending" ||
				(st == "" && !m.Error && m.Output == "" && m.Diff == "") {
				m.Status = "interrupted"
			}
		case "thought":
			if st == "running" || st == "in_progress" || st == "pending" {
				m.Status = "interrupted"
			}
		}
	}
	return msgs
}

func (s *Server) transcriptKindForHistory(kind string) string {
	return s.resolveTranscriptKind(kind)
}

// getTranscript reads a finished conversation on this machine.
func (s *Server) getTranscript(w http.ResponseWriter, r *http.Request) {
	// A browser switching back can reuse its page, but only after this Hub
	// has checked access and the content (including any late tool results).
	w.Header().Set("Cache-Control", "private, no-cache")
	q := r.URL.Query()
	kind, session := q.Get("kind"), q.Get("session")
	kind = s.transcriptKindForHistory(kind)
	if !validHistorySession(session) {
		writeJSON(w, 400, map[string]any{"error": "bad session"})
		return
	}
	path, format, err := s.historyTranscript(kind, session, s.expand(q.Get("cwd")))
	if err != nil {
		writeHistoryErr(w, err)
		return
	}
	if q.Get("window") == "1" && s.writeTurnWindow(w, r, path, format) {
		return
	}
	from, want := queryFrom(r)
	before := queryOffset(r)
	// grouped=1: whole turns, their runs collapsed (chat_turns.go), from the log's reader.
	// A session kept in a database has no reader: its plain page (whole turns, runs as their steps) answers, without grouped.
	if q.Get("grouped") == "1" {
		if rd := s.overviewReaderOf(path, format); rd != nil {
			tail := want > 0 && before == 0 && q.Get("tail") == "1"
			if tail {
				want = turnTailMsgs
			} else if want > 0 {
				want = turnPageMsgs
			}
			resp := rd.groupedPage(from, before, want, tail && q.Get("window") == "tail")
			if !tail {
				resp.Log = ""
			}
			if before != 0 {
				resp.Plan = nil
			}
			writeJSONETag(w, r, resp)
			return
		}
	}
	// raw=1: the log's own messages, ungrouped (sessionRefPage's); a node before it ignores it and sends those anyway.
	msgs, earlier, plan := s.logPage(path, format, from, before, want, q.Get("raw") == "1", false)
	resp := map[string]any{"messages": msgs, "earlier": earlier}
	if plan != nil {
		resp["plan"] = plan
	}
	writeJSONETag(w, r, resp)
}

// writeHistoryErr answers a read historyTranscript refused: 404 when the log
// is gone from this machine, never an empty conversation for a broken one.
func writeHistoryErr(w http.ResponseWriter, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, 404, map[string]any{"error": "这台电脑上找不到这个会话的记录了"})
		return
	}
	writeJSON(w, 500, map[string]any{"error": err.Error()})
}

func validHistorySession(session string) bool {
	return session != "" && !strings.ContainsAny(session, "/\\*?[")
}

// historyTranscript finds the log of a conversation on this machine by kind
// and session id: fs.ErrNotExist when there is none, an error when the one
// there cannot be read.
func (s *Server) historyTranscript(kind, session, cwd string) (path, format string, err error) {
	if !validHistorySession(session) {
		return "", "", fs.ErrNotExist
	}
	path, format = s.findTranscript(kind, "id", session, "", cwd)
	if path == "" {
		kind = s.resolveTranscriptKind(kind)
		if kind == "codex" { // Codex compressed it (codex_zstd.go)
			if root, name := codexZstRollout(s.codexHome(), session); root != "" {
				path = filepath.Join(root, name)
				_, err = logLen(path)
				return path, "codex", err
			}
		}
		// Some sessions only discovery can place (Cursor CLI's store.db, the
		// Cursor IDE's transcripts): read the listed one with this exact kind and id.
		if e := s.viewable(func(e *External) bool {
			return e.Kind == kind && e.Session == session && e.path != "" && tccPermGuard.isFile(e.path)
		}); e != nil {
			path, format = e.path, e.format
		} else if kind == "cursor" {
			// Past the sidebar's newest (projectHistory): found and checked as
			// there, archived ones left out.
			// ponytail: rescans Cursor's dirs per read (stores cached by fingerprint); index by id if that gets slow.
			for _, d := range s.cursorRows(time.Time{}, -1) {
				if d.session == session && !d.archived {
					path, format = d.path, d.format
					break
				}
			}
		}
	}
	if path == "" {
		return "", "", fs.ErrNotExist
	}
	return path, format, nil
}

// transcriptPage reads one page of a conversation logged on this machine, its
// turns grouped as a chat shows an ended one, or raw: the log's own messages,
// for those who read what was said (sessionRefPage): its tail (with the latest
// plan) when before is 0, else the turns before that offset that earlierLog
// reads. earlier is the cursor for the page before. err is historyTranscript's.
func (s *Server) transcriptPage(kind, session, cwd string, from, before int64, want int, raw bool) (msgs []*Message, earlier int64, plan *Message, err error) {
	path, format, err := s.historyTranscript(kind, session, cwd)
	if err != nil {
		return nil, 0, nil, err
	}
	msgs, earlier, plan = s.logPage(path, format, from, before, want, raw, false)
	return msgs, earlier, plan, nil
}

// logPage is transcriptPage's read of the log at path; live: its last turn is still being written.
func (s *Server) logPage(path, format string, from, before int64, want int, raw, live bool) (msgs []*Message, earlier int64, plan *Message) {
	if before > 0 {
		if raw {
			msgs, _, earlier = s.earlierLog(path, format, from, before, want)
		} else {
			msgs, earlier = s.earlierMessages(path, format, from, before, want)
		}
		if msgs == nil {
			msgs = []*Message{}
		}
		return msgs, earlier, nil
	}
	tr := newTranscript(path, format)
	tr.openView()
	if raw {
		return tr.msgs[tr.webStart():], tr.earlierCursor(), tr.lastPlan
	}
	return tr.turnView(live), tr.earlierCursor(), tr.lastPlan
}

// earlierPage is about how many older messages one "load earlier" brings: whole turns.
const earlierPage = 120

func queryOffset(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	return n
}

// queryFrom: a page of earlierPage messages, or with ?from= (a jump back to
// the message whose line starts there) all of them from there on.
func queryFrom(r *http.Request) (from int64, want int) {
	from, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	if err != nil || from < 0 { // none, or not an offset: a plain page
		return 0, earlierPage
	}
	return from, 0
}

func (s *Server) writeEarlier(w http.ResponseWriter, r *http.Request, path, format string) {
	if r.URL.Query().Get("window") == "1" && s.writeTurnWindow(w, r, path, format) {
		return
	}
	from, want := queryFrom(r)
	msgs, cursor := s.earlierMessages(path, format, from, queryOffset(r), want)
	if msgs == nil {
		msgs = []*Message{}
	}
	writeJSON(w, 200, map[string]any{"messages": msgs, "earlier": cursor})
}

// externalEarlier: older messages of a session running elsewhere on this computer.
func (s *Server) externalEarlier(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "这个会话没有记录"})
		return
	}
	s.writeEarlier(w, r, e.path, e.format)
}

// paneEarlier: older messages of the agent in a herdr pane.
func (s *Server) paneEarlier(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.paneTranscript(w, r)
	if !ok {
		return
	}
	if tr == nil {
		writeJSON(w, 404, map[string]any{"error": "这个 agent 没有会话记录"})
		return
	}
	s.writeEarlier(w, r, tr.path, tr.format)
}

// paneTranscript is the log of the agent in the herdr pane {id}, nil while it
// has none. No agent there: the 404 is written and ok is false. herdr failing
// to say (a timeout, a restart, its machine offline) is a 503, to ask again.
func (s *Server) paneTranscript(w http.ResponseWriter, r *http.Request) (tr *transcript, ok bool) {
	id := r.PathValue("id")
	if p := s.personalByID(id); p != nil {
		return s.personalTranscript(*p), true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &info); err != nil && !isHerdrNotFoundErr(err) {
		if r.Context().Err() == nil { // not the reader gone
			log.Printf("%s: agent.get: %v", r.URL.Path, err)
		}
		writeJSON(w, 503, map[string]any{"error": "暂时查不到这个窗格里的 agent"})
		return nil, false
	}
	if info.Agent.Agent == nil {
		writeJSON(w, 404, map[string]any{"error": "这个窗格里没有 agent", "code": "pane_agent_gone"})
		return nil, false
	}
	return s.transcriptFor(id, id, info.Agent, map[string]*transcript{}), true
}
