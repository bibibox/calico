package calico

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A session reminder tells the human in the main chat when one of their own
// agent sessions stops and needs them: its round finished, it waits on a
// dialog, or it failed. once speaks one time and ends; always speaks once a
// round. A session in a herdr pane is followed on every state the broadcaster
// builds, the same state that shows the page the change, so its end speaks at
// once; one outside herdr on watchEndings' passes every few seconds. Both run
// whether a page is open or not; the list survives restarts in kv. A round the
// human stopped stays quiet, and so does one they saw end (on a page as it
// settled, or a failure already looked at); once is spent all the same.

const (
	sessionRemindersKVKey = "session_reminders"
	sessionRemindersMax   = 64
	// sessionReminderSettle: a session outside herdr must rest this long, over
	// at least two of watchEndings' 3s passes, so the gap between two tool
	// calls is not an end.
	sessionReminderSettle = 4 * time.Second
	// sessionViewFresh: a page says what it shows with each Seen beat (30s);
	// past this it is closed or in the background.
	sessionViewFresh = 75 * time.Second

	sessionReminderOnce   = "once"
	sessionReminderAlways = "always"

	sessionPhaseWork    = "work"
	sessionPhaseDone    = "done"
	sessionPhaseConfirm = "confirm" // a dialog that is not a question: an approval
	sessionPhaseAsk     = "ask"     // a question to answer
	sessionPhaseError   = "error"
)

// sessionReminderView is one reminder as the web sets and lists it.
type sessionReminderView struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Machine string `json:"machine"`
	Cwd     string `json:"cwd"`
	Title   string `json:"title"`
	Mode    string `json:"mode"` // once | always; "" turns it off
}

type sessionReminder struct {
	sessionReminderView
	Ref   string    `json:"ref,omitempty"`   // the session's ID (sN), for the link
	Armed bool      `json:"armed,omitempty"` // seen working since its last end
	Since time.Time `json:"since"`           // round ends up to here are handled

	wait      string    // the resting phase being settled
	waitEnd   time.Time // the end of the round it rests on
	waitSince time.Time // since when it rests so
	watched   bool      // the human saw it while it rests so
	lastWork  time.Time // last seen working
	misses    int       // passes in a row it was not listed
}

func (r *sessionReminder) key() sessionKey { return newSessionKey(r.Kind, r.Session, r.Machine) }

type sessionView struct {
	key sessionKey
	at  time.Time
}

// sessionReminders lives on Super under its mu; saveMu orders the kv writes.
type sessionReminders struct {
	list       []*sessionReminder
	views      map[string]sessionView // page client_id → the session it shows
	inPane     map[sessionKey]bool    // reminded sessions the last state found in a pane
	db         *sql.DB                // nil until loaded: a quarantined DB keeps nothing
	seq, saved uint64
	saveMu     sync.Mutex
}

// sessionObs is one pass's look at a session.
type sessionObs struct {
	phase   string    // sessionPhase…, "" when neither working nor resting on the human
	end     time.Time // when its latest round ended, where the source dates it
	aborted bool      // that round was stopped, as its log says
	seen    bool      // the human already looked at how it ended
	pane    string    // the herdr pane, for stops sent from a page
	instant bool      // a pane's status: its rest needs no settling
}

// paneObs reads a pane by its own foreground phase: a reply done ends its
// round whatever background work runs on, and reading it moves nothing; an
// error read (Seen) still ends it, quietly.
func (s *Server) paneObs(a AgentView) sessionObs {
	o := sessionObs{pane: a.routeID(), instant: true}
	switch a.foregroundStatus() {
	case workerStatusWorking, workerStatusWaiting, workerStatusRetrying:
		o.phase = sessionPhaseWork
	case workerStatusBlocked:
		if !a.AskSilenced {
			o.phase = sessionPhaseConfirm
		}
	case workerStatusDone, workerStatusIdle:
		o.phase, o.end = sessionPhaseDone, s.seen.endedAt(a.routeID())
	case workerStatusError:
		o.phase, o.end, o.seen = sessionPhaseError, s.seen.endedAt(a.routeID()), a.Seen
	}
	return o
}

// externalObs reads a session outside herdr: its own error, done and retrying
// win over busy, and an unknown status is no end. A local Codex CLI says no
// status, so its rollout tells, a turn ending on an error too; undated and not
// running is no end.
func externalObs(e *External) sessionObs {
	if e.Kind == "codex" && !e.desktop && e.Live && e.Status == "" && e.path != "" && e.Machine == "" {
		running, ended, aborted, failed := codexTurn(e.path, offDutyMin)
		switch {
		case running:
			return sessionObs{phase: sessionPhaseWork}
		case ended.IsZero():
			return sessionObs{}
		case failed != "":
			return sessionObs{phase: sessionPhaseError, end: ended}
		}
		return sessionObs{phase: sessionPhaseDone, end: ended, aborted: aborted}
	}
	switch {
	case e.Status == workerStatusError:
		return sessionObs{phase: sessionPhaseError, end: e.Ended, aborted: e.Aborted}
	case e.Status == workerStatusRetrying:
		return sessionObs{phase: sessionPhaseWork}
	case e.Status == workerStatusBlocked:
		return sessionObs{phase: sessionPhaseConfirm}
	case e.Status != workerStatusDone && e.busy():
		return sessionObs{phase: sessionPhaseWork}
	case e.Status == workerStatusUnknown:
		return sessionObs{}
	}
	return sessionObs{phase: sessionPhaseDone, end: e.Ended, aborted: e.Aborted}
}

// questionDialog: the dialog is Claude's question box (AskUserQuestion), known
// by its tab bar, or its title ("Ask · Format") with one question, or a question
// a Codex turn waits on (waitingDialog); any other dialog counts as an approval.
func questionDialog(a *Approval) bool { return a != nil && a.question }

// watchSessionReminders advances the reminders of sessions in a herdr pane on
// state, just built and shown with its to-do queue. worked: panes a herdr
// event saw working since the list before, which state shows at rest. A
// blocked pane waits on the human only while the queue holds its dialog: a
// question or else an approval (nil: unread). A pane shown from a kept sample
// (Stale), or one of a machine not listed whole, leaves its reminder as it is
// and to no other pass. Without reminders it costs one lock.
func (s *Server) watchSessionReminders(st PaneState, worked map[string]bool) {
	sp := s.sup
	if sp == nil {
		return
	}
	sp.mu.Lock()
	want := make(map[sessionKey]bool, len(sp.reminders.list))
	for _, r := range sp.reminders.list {
		want[r.key()] = true
	}
	sp.mu.Unlock()
	if len(want) == 0 {
		return
	}
	asks := map[string]*Approval{}
	for _, it := range st.Todo {
		if it.Kind == "ask" {
			asks[it.PaneID] = it.Ask
		}
	}
	obs := make(map[sessionKey]sessionObs, len(want))
	between := map[sessionKey]sessionObs{} // the work a round too quick for any list did
	held := map[sessionKey]bool{}          // in a pane its machine's failed read shows: no news
	for _, a := range st.Agents {
		k := newSessionKey(a.Kind, a.Session, a.Machine)
		if _, dup := obs[k]; a.IsAgent && a.Session != "" && want[k] && !dup {
			if a.Stale || a.ID == "" && !st.fresh(a.Machine, sourceNative) {
				held[k] = true
				continue
			}
			o := s.paneObs(a)
			if o.phase == sessionPhaseConfirm {
				switch ask, ok := asks[a.routeID()]; {
				case !ok:
					o.phase = "" // the menu is gone: no rest yet, still armed
				case questionDialog(ask):
					o.phase, o.end = sessionPhaseAsk, ask.asked // told as it comes, maybe ahead of any work seen
				}
			}
			obs[k] = o
			if worked[a.routeID()] && o.phase != sessionPhaseWork {
				between[k] = sessionObs{phase: sessionPhaseWork, pane: a.routeID(), instant: true}
			}
		}
	}
	only := func(m map[sessionKey]sessionObs) func(sessionKey) bool {
		return func(k sessionKey) bool { _, ok := m[k]; return !ok }
	}
	sp.mu.Lock()
	inPane := held
	for k := range sp.reminders.inPane {
		if !st.fresh(k[1], sourceHerdr) {
			inPane[k] = true // its machine not listed whole: where it was stands
		}
	}
	for k := range obs {
		inPane[k] = true
	}
	sp.reminders.inPane = inPane
	now := sp.now()
	saveBetween := sp.observeSessionRemindersLocked(between, only(between), now)
	save := sp.observeSessionRemindersLocked(obs, only(obs), now)
	sp.mu.Unlock()
	saveBetween()
	save()
}

// watchExternalReminders advances the reminders of sessions no pane held in
// the last state, on watchExternal's sample of the list outside herdr (list,
// sources): the one its clocks moved on. A stale sample, or no listing while
// a source of its kind on its machine isn't fresh, is no news: its reminder
// stays as it is.
func (s *Server) watchExternalReminders(list []*External, sources sessionSources) {
	sp := s.sup
	if sp == nil {
		return
	}
	sp.mu.Lock()
	want := map[sessionKey]bool{}
	for _, r := range sp.reminders.list {
		if !sp.reminders.inPane[r.key()] {
			want[r.key()] = true
		}
	}
	sp.mu.Unlock()
	if len(want) == 0 {
		return
	}
	obs := make(map[sessionKey]sessionObs, len(want))
	held := map[sessionKey]bool{}
	for _, e := range list {
		k := newSessionKey(e.Kind, e.Session, e.Machine)
		if _, dup := obs[k]; !want[k] || e.Session == "" || dup {
			continue
		}
		if e.Stale {
			held[k] = true
			continue
		}
		obs[k] = externalObs(e)
	}
	sp.mu.Lock()
	save := sp.observeSessionRemindersLocked(obs, func(k sessionKey) bool {
		_, listed := obs[k]
		return sp.reminders.inPane[k] || !listed && (held[k] || !sources.whole(k[1], k[0]))
	}, sp.now())
	sp.mu.Unlock()
	save()
}

// observeSessionRemindersLocked advances each reminder skip leaves (nil: all)
// on its session's look (absent: not listed) and posts the ones whose round
// just ended.
func (sp *Super) observeSessionRemindersLocked(obs map[sessionKey]sessionObs, skip func(sessionKey) bool, now time.Time) (save func()) {
	if sp.workerRecoveryBlocked {
		return func() {}
	}
	dirty := false
	kept := sp.reminders.list[:0]
	for _, r := range sp.reminders.list {
		if skip != nil && skip(r.key()) {
			kept = append(kept, r)
			continue
		}
		o, listed := obs[r.key()]
		if !listed {
			// Gone a while (closed, or resumed elsewhere later): its round can't be followed.
			if r.wait, r.misses = "", r.misses+1; r.misses >= 2 && r.Armed {
				r.Armed, dirty = false, true
			}
			kept = append(kept, r)
			continue
		}
		if r.misses >= 2 && o.phase != sessionPhaseWork {
			r.Since, dirty = now, true // back after being gone: what it shows ended out of sight
		}
		r.misses = 0
		switch o.phase {
		case "":
			r.wait = ""
		case sessionPhaseWork:
			r.wait, r.lastWork = "", now
			if !r.Armed {
				r.Armed, dirty = true, true
			}
		default:
			if r.wait != o.phase || !r.waitEnd.Equal(o.end) { // a new rest, or a new round ending
				r.wait, r.waitEnd, r.waitSince, r.watched = o.phase, o.end, now, false
			}
			r.watched = r.watched || o.seen || sp.viewingLocked(r.key(), now)
			if !o.instant && now.Sub(r.waitSince) < sessionReminderSettle || !(r.Armed || o.end.After(r.Since)) {
				break
			}
			r.Armed, r.Since, dirty = false, now, true
			// Stopped by the human (its log says so, or a page sent Esc or
			// Ctrl-C), or seen ending on a page: no news, and the round is spent.
			stopped := o.aborted || (o.pane != "" && sp.s != nil && sp.s.seen.takeStop(o.pane, r.lastWork))
			if !stopped && !r.watched {
				sp.postReminderLocked(r.text(o.phase))
			}
			if r.Mode == sessionReminderOnce {
				continue
			}
		}
		kept = append(kept, r)
	}
	clear(sp.reminders.list[len(kept):])
	if len(kept) != len(sp.reminders.list) {
		dirty = true
	}
	sp.reminders.list = kept
	if !dirty {
		return func() {}
	}
	return sp.saveSessionRemindersLocked()
}

func (r *sessionReminder) text(phase string) string {
	label := strings.Join(strings.Fields(strings.NewReplacer("[", " ", "]", " ").Replace(r.Title)), " ")
	if label == "" {
		label = r.Kind
	}
	if rs := []rune(label); len(rs) > 60 {
		label = string(rs[:60]) + "…"
	}
	if r.Ref != "" {
		label = "[" + label + "](#" + r.Ref + ")"
	}
	switch phase {
	case sessionPhaseAsk:
		return "等你回复 " + label
	case sessionPhaseConfirm:
		return "等你审批 " + label
	case sessionPhaseError:
		return "执行失败 " + label
	}
	return "已完成 " + label
}

// viewingLocked: a page in front of the human shows the session now.
func (sp *Super) viewingLocked(k sessionKey, now time.Time) bool {
	for id, v := range sp.reminders.views {
		if now.Sub(v.at) >= sessionViewFresh {
			delete(sp.reminders.views, id)
		} else if v.key == k {
			return true
		}
	}
	return false
}

// seeSession notes which session page client shows; nil (or not a session)
// means none.
func (sp *Super) seeSession(client string, view *SessionRef) {
	if client == "" || len(client) > 64 {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	now := sp.now()
	sp.viewingLocked(sessionKey{}, now) // drop closed pages
	if view == nil || !tidySessionRef(view) {
		delete(sp.reminders.views, client)
		return
	}
	if sp.reminders.views == nil {
		sp.reminders.views = map[string]sessionView{}
	}
	sp.reminders.views[client] = sessionView{newSessionKey(view.Kind, view.Session, view.Machine), now}
}

// setSessionReminderLocked sets ref's mode, "" removing it. A new one counts
// rounds that end from now; one already set keeps its round.
func (sp *Super) setSessionReminderLocked(ref SessionRef, mode string, now time.Time) bool {
	k := newSessionKey(ref.Kind, ref.Session, ref.Machine)
	for i, r := range sp.reminders.list {
		if r.key() != k {
			continue
		}
		if mode == "" {
			sp.reminders.list = append(sp.reminders.list[:i], sp.reminders.list[i+1:]...)
		} else {
			r.Mode, r.Title, r.Cwd = mode, ref.Title, ref.Cwd
			r.Ref = cmp.Or(ref.ID, r.Ref)
		}
		return true
	}
	if mode == "" {
		return true
	}
	if len(sp.reminders.list) >= sessionRemindersMax {
		return false
	}
	sp.reminders.list = append(sp.reminders.list, &sessionReminder{
		sessionReminderView: sessionReminderView{Kind: ref.Kind, Session: ref.Session, Machine: ref.Machine, Cwd: ref.Cwd, Title: ref.Title, Mode: mode},
		Ref:                 ref.ID, Since: now,
	})
	return true
}

func (sp *Super) sessionReminderItemsLocked() []sessionReminderView {
	items := make([]sessionReminderView, 0, len(sp.reminders.list))
	for _, r := range sp.reminders.list {
		items = append(items, r.sessionReminderView)
	}
	return items
}

// loadSessionReminders restores the list and from then on keeps it in kv.
func (sp *Super) loadSessionReminders() {
	var raw string
	var list []*sessionReminder
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, sessionRemindersKVKey).Scan(&raw) == nil {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			log.Printf("session reminders: %v", err)
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.reminders.db = sp.db
	for _, r := range list {
		if r != nil && len(sp.reminders.list) < sessionRemindersMax {
			sp.reminders.list = append(sp.reminders.list, r)
		}
	}
}

// saveSessionRemindersLocked snapshots the list; call what it returns once
// sp.mu is let go. A newer snapshot already written wins.
func (sp *Super) saveSessionRemindersLocked() func() {
	rs := &sp.reminders
	if rs.db == nil {
		return func() {}
	}
	b, err := json.Marshal(rs.list)
	if err != nil {
		return func() {}
	}
	rs.seq++
	db, seq := rs.db, rs.seq
	return func() {
		rs.saveMu.Lock()
		defer rs.saveMu.Unlock()
		if seq <= rs.saved {
			return
		}
		if err := saveKVSessions(db, sessionRemindersKVKey, string(b)); err != nil {
			log.Printf("save session reminders: %v", err)
			return
		}
		rs.saved = seq
	}
}

// superSessionReminders: GET lists the reminders.
func (s *Server) superSessionReminders(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	sp.mu.Lock()
	items := sp.sessionReminderItemsLocked()
	sp.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// superSetSessionReminder: POST {kind,session,machine,cwd,title,mode} sets a
// session's reminder; mode "" removes it.
func (s *Server) superSetSessionReminder(w http.ResponseWriter, r *http.Request) {
	var body sessionReminderView
	if !decode(w, r, &body) {
		return
	}
	ref := SessionRef{Kind: body.Kind, Session: body.Session, Machine: body.Machine, Cwd: body.Cwd, Title: body.Title}
	if !tidySessionRef(&ref) || (body.Mode != "" && (s.partialCodexRef(ref) || body.Mode != sessionReminderOnce && body.Mode != sessionReminderAlways)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind, session and machine must name one agent session (Codex by its full id), and mode be once, always or empty"})
		return
	}
	sp := s.sup
	if body.Mode != "" {
		id, err := sp.sessionID(ref) // the reminder's link
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session id: " + err.Error()})
			return
		}
		ref.ID = id
	}
	sp.mu.Lock()
	ok := sp.setSessionReminderLocked(ref, body.Mode, sp.now())
	items := sp.sessionReminderItemsLocked()
	save := sp.saveSessionRemindersLocked()
	sp.mu.Unlock()
	save()
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "too many session reminders"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
