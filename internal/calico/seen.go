package calico

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// herdr says "done" (finished, not looked at yet) until its own TUI focuses
// the pane. Opening it in Calico is looking at it too, so the hub keeps that
// here: a pane that finished before you last opened it reads "idle", and a
// terminal-error pane viewed by a human carries seen=true across devices and
// restarts. Asking herdr to focus it instead would move your terminal's focus.

const (
	seenPanesKVKey      = "seen_panes"
	seenPanesMaxEntries = 128
)

type seenPanesDisk struct {
	At         map[string]time.Time `json:"at,omitempty"`
	DoneSince  map[string]time.Time `json:"done_since,omitempty"`
	ErrorSince map[string]time.Time `json:"error_since,omitempty"`
	Duty       map[string]paneDuty  `json:"duty,omitempty"`
	Sent       map[string]time.Time `json:"sent,omitempty"`
	Prompted   map[string]time.Time `json:"prompted,omitempty"`
	First      map[string]paneSight `json:"first,omitempty"`
}

// paneSight is when a pane was first listed, the herdr terminal behind it
// then, and the run (binding) its clocks were last kept for: across restarts,
// the one tell of a /new no state before shows (reboundLocked).
type paneSight struct {
	At      time.Time `json:"at"`
	Term    string    `json:"term,omitempty"`
	Binding string    `json:"binding,omitempty"`
}

// A personal session this Hub started (Herdr.born) stays in 上班喵 while it
// works or holds news; once read or idle it goes to 下班喵 some time after it
// settled or a tab last showed it: as long as the settings say
// (Settings.OffDutyMinutes), offDutyMin by default. Tabs report when they show
// or leave it and beat every minute in between, so any tab still looking holds
// it and a closed one stops counting at its last beat. A session outside herdr
// this Hub lists runs the same clock under "x:"+id (observeExternal). A side
// chat, in no list to go to, waits offDutyMin from its answer, read or not.
const (
	offDutyMin  = 30 * time.Minute
	offDutyMax  = 24 * time.Hour
	offDutyStep = 15 * time.Minute
)

// undoClockOutFor is how long a clock-out ahead of the deadline can be
// undone, as long as the page's undo toast offers it.
const undoClockOutFor = 6 * time.Second

type paneDuty struct {
	Active time.Time `json:"active,omitempty"` // when it last stopped working
	Since  time.Time `json:"since,omitempty"`  // countdown start; zero while it works, holds news or runs background work
	Off    bool      `json:"off,omitempty"`    // in 下班喵 until its next round
	Early  time.Time `json:"early,omitempty"`  // off ahead of the deadline since then; names that clock-out for its undo
	Side   bool      `json:"side,omitempty"`   // a side chat's
}

type seenPanes struct {
	pinMu      sync.Mutex   // serialize pin writes with the last check and close of a released pane
	pins       []sessionKey // newest first, under mu
	mu         sync.Mutex
	persistMu  sync.Mutex
	db         *sql.DB
	at         map[string]time.Time // pane → when you last had it open in Calico
	doneSince  map[string]time.Time // pane → when it turned "done"
	errorSince map[string]time.Time // pane → when it turned "error"
	offWait    time.Duration        // the settings' wait (waitOf)
	duty       map[string]paneDuty  // own personal pane, or "x:"+id of a listed external session → its off-duty clock
	sent       map[string]time.Time // pane, or "x:"+id of an external session → when you last sent it a message from Calico
	prompted   map[string]time.Time // own Claude pane → when its hooks last told of a round starting (claude_rounds.go)
	rests      map[string]paneRest  // pane last listed at rest (claude_rounds.go); not kept on disk
	first      map[string]paneSight // agent pane → when it was first listed, across Hub restarts
	stops      map[string]time.Time // pane → when a Calico page last sent it Esc or Ctrl-C; not kept on disk
	seq, saved uint64               // snapshots taken; the newest one on disk (under persistMu)
}

// sessionStopGrace: work still seen this long after a stop was sent means the
// stop did not end the round (an Esc that only cleared the input).
const sessionStopGrace = 5 * time.Second

// noteStop: a page sent pane Esc or Ctrl-C at now. Marks older than a few
// minutes no longer name a round and go.
func (sp *seenPanes) noteStop(pane string, now time.Time) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	maps.DeleteFunc(sp.stops, func(_ string, at time.Time) bool { return now.Sub(at) > 10*time.Minute })
	if sp.stops == nil {
		sp.stops = map[string]time.Time{}
	}
	sp.stops[pane] = now
}

// takeStop uses up pane's stop mark and reports whether it ended the round
// that just ended: sent no earlier than sessionStopGrace before its last work
// seen (lastWork), and no message sent since.
func (sp *seenPanes) takeStop(pane string, lastWork time.Time) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	at, ok := sp.stops[pane]
	delete(sp.stops, pane)
	return ok && at.After(lastWork.Add(-sessionStopGrace)) && !sp.sent[pane].After(at)
}

// endedAt is when pane last turned done or error, zero while it does neither.
func (sp *seenPanes) endedAt(pane string) time.Time {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	d, e := sp.doneSince[pane], sp.errorSince[pane]
	if e.After(d) {
		return e
	}
	return d
}

func (sp *seenPanes) ensureMapsLocked() {
	if sp.at == nil {
		sp.at = map[string]time.Time{}
	}
	if sp.doneSince == nil {
		sp.doneSince = map[string]time.Time{}
	}
	if sp.errorSince == nil {
		sp.errorSince = map[string]time.Time{}
	}
	if sp.duty == nil {
		sp.duty = map[string]paneDuty{}
	}
	if sp.sent == nil {
		sp.sent = map[string]time.Time{}
	}
	if sp.prompted == nil {
		sp.prompted = map[string]time.Time{}
	}
	if sp.rests == nil {
		sp.rests = map[string]paneRest{}
	}
	if sp.first == nil {
		sp.first = map[string]paneSight{}
	}
}

// attachDB binds seenPanes to the hub's SQLite kv table and restores any
// persisted watermarks so seen panes survive hub restarts.
func (sp *seenPanes) attachDB(db *sql.DB) {
	if sp == nil || db == nil {
		return
	}
	var disk seenPanesDisk
	var raw string
	if db.QueryRow(`SELECT v FROM kv WHERE k = ?`, seenPanesKVKey).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &disk)
	}
	var pins []sessionKey
	if db.QueryRow(`SELECT v FROM kv WHERE k = ?`, sessionPinsKey).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &pins)
	}
	sp.mu.Lock()
	sp.pins = pins
	sp.ensureMapsLocked()
	sp.db = db
	for k, t := range disk.At {
		if k != "" && !t.IsZero() && t.After(sp.at[k]) {
			sp.at[k] = t
		}
	}
	for k, t := range disk.DoneSince {
		if k != "" && !t.IsZero() && sp.doneSince[k].IsZero() {
			sp.doneSince[k] = t
		}
	}
	for k, t := range disk.ErrorSince {
		if k != "" && !t.IsZero() && sp.errorSince[k].IsZero() {
			sp.errorSince[k] = t
		}
	}
	for k, d := range disk.Duty {
		if _, ok := sp.duty[k]; k != "" && !ok {
			sp.duty[k] = d
		}
	}
	for k, t := range disk.Sent {
		if k != "" && t.After(sp.sent[k]) {
			sp.sent[k] = t
		}
	}
	for k, t := range disk.Prompted {
		if k != "" && t.After(sp.prompted[k]) {
			sp.prompted[k] = t
		}
	}
	for k, f := range disk.First {
		if _, ok := sp.first[k]; k != "" && !f.At.IsZero() && !ok {
			sp.first[k] = f
		}
	}
	sp.mu.Unlock()
}

// pruneSeenTimeMap drops the oldest marks of m past limit, but none of a pane
// still open (its first listing kept): a finish read long ago would be news
// again.
func pruneSeenTimeMap(m map[string]time.Time, open map[string]paneSight, limit int) {
	if len(m) <= limit {
		return
	}
	type pair struct {
		k string
		t time.Time
	}
	items := make([]pair, 0, len(m))
	for k, t := range m {
		items = append(items, pair{k, t})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].t.After(items[j].t) })
	for _, it := range items[limit:] {
		if _, ok := open[it.k]; !ok {
			delete(m, it.k)
		}
	}
}

func (sp *seenPanes) snapshotDiskLocked() (*sql.DB, []byte, uint64) {
	if sp.db == nil {
		return nil, nil, 0
	}
	pruneSeenTimeMap(sp.at, sp.first, seenPanesMaxEntries)
	pruneSeenTimeMap(sp.doneSince, sp.first, seenPanesMaxEntries)
	pruneSeenTimeMap(sp.errorSince, sp.first, seenPanesMaxEntries)
	pruneSeenTimeMap(sp.sent, sp.first, seenPanesMaxEntries)
	pruneSeenTimeMap(sp.prompted, sp.first, seenPanesMaxEntries)
	disk := seenPanesDisk{
		At:         sp.at,
		DoneSince:  sp.doneSince,
		ErrorSince: sp.errorSince,
		Duty:       sp.duty,
		Sent:       sp.sent,
		Prompted:   sp.prompted,
		First:      sp.first,
	}
	b, err := json.Marshal(disk)
	if err != nil {
		return nil, nil, 0
	}
	sp.seq++
	return sp.db, b, sp.seq
}

// writeDisk saves snapshot seq unless a newer one already went out: every
// snapshot holds all the watermarks, and they are written after sp.mu is let go.
func (sp *seenPanes) writeDisk(db *sql.DB, payload []byte, seq uint64) {
	if db == nil || len(payload) == 0 {
		return
	}
	sp.persistMu.Lock()
	defer sp.persistMu.Unlock()
	if seq <= sp.saved {
		return
	}
	if _, err := db.Exec(upsertKVSQL, seenPanesKVKey, string(payload)); err == nil {
		sp.saved = seq
	}
}

// markOn is when pane's mark in m (doneSince, errorSince) turned on, zero
// while off; a new one, or one set before run, starts at wall. Only keep
// writes m; changed: m held other.
func markOn(m map[string]time.Time, pane string, on bool, run, wall time.Time, keep bool) (since time.Time, changed bool) {
	since, ok := m[pane]
	switch {
	case !on:
		if ok && keep {
			delete(m, pane)
		}
		return time.Time{}, ok
	case !ok || since.Before(run):
		if keep {
			m[pane] = wall
		}
		return wall, true
	}
	return since, false
}

// readAt: a mark set at since was read, its pane last opened at at.
func readAt(at, since time.Time) bool { return !since.IsZero() && !at.IsZero() && !at.Before(since) }

// finishRead: the finish pane shows, its run begun at run, was read, on its
// finish mark as the pass keeps it (markOn), moving none: what Worker views
// show of it.
func (sp *seenPanes) finishRead(pane string, run time.Time) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	since, _ := markOn(sp.doneSince, pane, true, run, time.Now(), false)
	return readAt(sp.at[pane], since)
}

// forgetLocked drops what pane's clocks hold of its last round or run.
func (sp *seenPanes) forgetLocked(pane string) bool {
	_, done := sp.doneSince[pane]
	_, failed := sp.errorSince[pane]
	_, duty := sp.duty[pane]
	delete(sp.doneSince, pane)
	delete(sp.errorSince, pane)
	delete(sp.duty, pane)
	delete(sp.rests, pane)
	return done || failed || duty
}

func (sp *seenPanes) setDutyLocked(pane string, d paneDuty) {
	if d == (paneDuty{}) {
		delete(sp.duty, pane)
	} else {
		sp.duty[pane] = d
	}
}

// How a pane rests, for its off-duty clock.
const (
	restUnknown = iota // the clock stands
	restBusy           // working, waiting on itself or on you, or running background work: no clock
	restNews           // an unread finish or unseen error: on duty, counting nothing
	restSettled        // read, idle or its error seen: counting down
)

// restOf: status is what shows of the pane, errSeen its error read, bg its
// background work running, which rests no more than work does.
func restOf(status string, errSeen, bg bool) int {
	switch {
	case bg || status == workerStatusWorking || status == workerStatusWaiting || status == workerStatusStarting ||
		status == workerStatusRetrying || status == workerStatusBlocked:
		return restBusy
	case status == workerStatusDone || status == workerStatusError && !errSeen:
		return restNews
	case status == workerStatusIdle || status == workerStatusError:
		return restSettled
	}
	return restUnknown
}

// setOffDutyWait takes the settings' wait, for the countdowns under way too;
// a session already off stays so.
func (sp *seenPanes) setOffDutyWait(wait time.Duration) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.offWait = wait
}

// waitLocked is how long d counts down.
func (sp *seenPanes) waitLocked(d paneDuty) time.Duration {
	if d.Side {
		return offDutyMin
	}
	return cmp.Or(sp.offWait, offDutyMin)
}

func (sp *seenPanes) waitOf(d paneDuty) time.Duration {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.waitLocked(d)
}

// take moves the clock on how its pane rests, off once wait is up. News after a
// countdown is a new round's end; one first seen settled counts from now.
func (d paneDuty) take(rest int, now time.Time, wait time.Duration) paneDuty {
	switch rest {
	case restBusy:
		d = paneDuty{}
	case restNews:
		if d.Active.IsZero() || !d.Since.IsZero() {
			d.Active = now
		}
		d = paneDuty{Active: d.Active}
	case restSettled:
		if d.Active.IsZero() {
			d.Active = now
		}
		if d.Since.IsZero() {
			d.Since = now
		}
	}
	d.settle(now, wait)
	return d
}

// observeExternal advances the clocks of the sessions outside herdr this Hub
// lists ("x:"+id) on the hub's own sample (watchExternal) and returns them in
// list order; a list a page reads only shows them (externalDuties). They hold
// no unread news, so a settled one counts down from its round's end (Ended
// where its log dates it, else its last write): one long settled is off at
// first sight, and a newer end is a new round, even one begun and finished
// between two samples. Working clears the clock, as on a pane. A clock no
// longer listed goes once due; listed again, it reads off. A stale one
// (External.Stale) tells nothing new: its clock stands as it is, neither moved
// nor gone.
func (sp *seenPanes) observeExternal(list []*External, now time.Time) []paneDuty {
	sp.mu.Lock()
	sp.ensureMapsLocked()
	out := make([]paneDuty, len(list))
	listed := make(map[string]bool, len(list))
	dirty := false
	for i, e := range list {
		listed["x:"+e.ID] = true
		d, changed := sp.keepExternalLocked(e, now)
		out[i] = d
		dirty = dirty || changed
	}
	for k, d := range sp.duty {
		if strings.HasPrefix(k, "x:") && !listed[k] && now.Sub(d.Since) >= sp.waitLocked(d) {
			delete(sp.duty, k)
			dirty = true
		}
	}
	sp.unlockPersist(dirty)
	return out
}

// adoptExternal keeps e's clock as observeExternal keeps each listed one,
// before a page's explicit action on it (Server.adoptExternalDuty): a
// countdown a read showed ahead of the hub's own pass can then be viewed,
// clocked out of and undone. The same sample decides, so a page's countdown
// of an earlier round, of one working again, or that only a stale sample would
// support still finds none to act on.
func (sp *seenPanes) adoptExternal(e *External, now time.Time) {
	sp.mu.Lock()
	sp.ensureMapsLocked()
	_, changed := sp.keepExternalLocked(e, now)
	sp.unlockPersist(changed)
}

// keepExternalLocked keeps e's clock after a look at e at now, and reports
// whether it changed.
func (sp *seenPanes) keepExternalLocked(e *External, now time.Time) (paneDuty, bool) {
	k := "x:" + e.ID
	old, ok := sp.duty[k]
	d := sp.externalDutyLocked(old, ok, e, now)
	switch {
	case d == old:
		return d, false
	case d == (paneDuty{}):
		delete(sp.duty, k)
	default:
		sp.duty[k] = d
	}
	return d, true
}

// externalDuties is what observeExternal would make of list's clocks now,
// moving none: a read shows a session first listed, or one whose round ended
// since the last sample, as the next sample keeps it.
func (sp *seenPanes) externalDuties(list []*External, now time.Time) []paneDuty {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	out := make([]paneDuty, len(list))
	for i, e := range list {
		d, ok := sp.duty["x:"+e.ID]
		out[i] = sp.externalDutyLocked(d, ok, e, now)
		// An unpin restarts a settled clock at the next sample. Until it
		// lands, a read cannot offer a stable timestamp for clockOut.
		if ok && d.Since.IsZero() && !d.Active.IsZero() {
			out[i].Since = time.Time{}
		}
	}
	return out
}

// externalDutyLocked is e's clock d (ok: it has one) after a look at e at now.
func (sp *seenPanes) externalDutyLocked(d paneDuty, ok bool, e *External, now time.Time) paneDuty {
	wait := sp.waitLocked(d)
	if e.Stale {
		return d
	}
	at := e.Ended
	if at.IsZero() {
		at = e.Updated
	}
	switch {
	case e.busy():
		d = paneDuty{}
	case slices.Contains(sp.pins, newSessionKey(e.Kind, e.Session, e.Machine)):
		return paneDuty{Active: cmp.Or(at, d.Active, now)}
	case ok && d.Since.IsZero() && !d.Active.IsZero(): // first settled sample after unpinning
		d.Since = now
	case !ok || at.After(d.Since): // settled here, so Since is its end or a later view
		if at.IsZero() {
			at = now // nothing written to date it by
		}
		d = paneDuty{Active: at, Since: at}
	}
	d.settle(now, wait)
	return d
}

func (d *paneDuty) settle(now time.Time, wait time.Duration) {
	if !d.Since.IsZero() && now.Sub(d.Since) >= wait {
		d.Off = true
	}
}

// shown is what a page gets of a clock: on or off duty and, while it counts
// wait down, since when and until when.
func (d paneDuty) shown(wait time.Duration) (duty string, away, offAt *time.Time) {
	switch {
	case d.Off:
		return "off", nil, nil
	case d.Since.IsZero():
		return "on", nil, nil
	}
	off := d.Since.Add(wait)
	return "on", &d.Since, &off
}

// clockOut puts pane off duty now, ahead of its deadline, while since is the
// countdown it runs; now then names this clock-out for its undo. A stale page,
// a new round, a reused pane or a repeat names another countdown or finds it
// off, and changes nothing. Activity time and countdown stay, so an undo
// resumes it.
func (sp *seenPanes) clockOut(pane string, since, now time.Time) bool {
	sp.mu.Lock()
	d, ok := sp.duty[pane]
	ok = ok && !d.Off && !since.IsZero() && d.Since.Equal(since) && now.Before(since.Add(sp.waitLocked(d)))
	if ok {
		d.Off, d.Early = true, now
		sp.duty[pane] = d
	}
	sp.unlockPersist(ok)
	return ok
}

// undoClockOut puts pane back on the countdown it left at the clock-out early
// names, within undoClockOutFor of it and ahead of the deadline. A replay, an
// earlier clock-out's undo, a late one or one after a new round finds no such
// clock-out and changes nothing.
func (sp *seenPanes) undoClockOut(pane string, early, now time.Time) bool {
	sp.mu.Lock()
	d, ok := sp.duty[pane]
	ok = ok && d.Off && !early.IsZero() && d.Early.Equal(early) &&
		now.Before(early.Add(undoClockOutFor)) && now.Before(d.Since.Add(sp.waitLocked(d)))
	if ok {
		d.Off, d.Early = false, time.Time{}
		sp.duty[pane] = d
	}
	sp.unlockPersist(ok)
	return ok
}

// offForGood: pane is off duty in the time off round (its Active) names, past
// any undo of an early clock-out, so its session may go to history
// (releaseOffDuty).
func (sp *seenPanes) offForGood(pane string, round, now time.Time) bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	d := sp.duty[pane]
	return d.Off && d.Active.Equal(round) && !now.Before(d.Early.Add(undoClockOutFor))
}

// view: a tab shows pane, beats while it does, or just left it; read: it just
// read the news pane held. Either restarts a settled pane's countdown, and a
// read starts it, so leaving right away counts from then even if no state pass
// ran in between. One already off duty stays there. It returns the clock now.
func (sp *seenPanes) view(pane string, now time.Time, read bool) paneDuty {
	sp.mu.Lock()
	d, ok := sp.duty[pane]
	old := d
	if ok && (read || !d.Since.IsZero()) {
		d.settle(now, sp.waitLocked(d)) // a report after the deadline doesn't pull it back
		if !d.Off {
			d.Since = now
		}
		sp.duty[pane] = d
	}
	sp.unlockPersist(d != old)
	return d
}

// forgetDuty drops the clocks of panes keep rejects, so a reused or gone pane
// starts over.
func (sp *seenPanes) forgetDuty(keep func(pane string) bool) {
	sp.mu.Lock()
	n := len(sp.duty)
	for p := range sp.duty {
		if !keep(p) {
			delete(sp.duty, p)
		}
	}
	sp.unlockPersist(len(sp.duty) != n)
}

// sightLocked is pane's first listing as l, its list's sample at now, shows
// it, and whether that is another session than the one kept: another terminal
// under the same pane id, which starts over. Only a fresh list says so; a
// cached one may be older than the last.
func (sp *seenPanes) sightLocked(pane string, l *paneLife, now time.Time) (f paneSight, other bool) {
	f, ok := sp.first[pane]
	switch {
	case ok && (f.Term == l.term || l.term == "" || !l.fresh):
		return f, false
	case ok && f.Term == "":
		f.Term = l.term // listed before its terminal was known
		return f, false
	case !l.fresh:
		return paneSight{At: now}, false // a cached list may name the terminal a relaunch replaced; the next fresh one fills it in
	}
	return paneSight{At: now, Term: l.term}, ok
}

// firstSeen is when pane was first listed, kept across Hub restarts, and when
// it was last sent a message from Calico, as l, its list's sample at now,
// shows them, moving neither: another terminal's session has neither of the
// last one's. Only the broadcaster's pass keeps them (sightedLocked).
func (sp *seenPanes) firstSeen(pane string, l *paneLife, now time.Time) (first, sent time.Time) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	f, other := sp.sightLocked(pane, l, now)
	if !other {
		sent = sp.sent[pane]
	}
	return f.At, sent
}

// sightedLocked keeps pane's first listing as l, its list's sample at now,
// shows it, with run, the binding its clocks are now kept for ("" unknown or
// from a kept sample: the last known one stays). Another session there drops
// the last one's send time, unless sent after this sample (to it); its other
// clocks start over with the pass (lifeLocked). It reports whether that is
// another session, and whether anything changed.
func (sp *seenPanes) sightedLocked(pane string, l *paneLife, run string, now time.Time) (other, changed bool) {
	f, other := sp.sightLocked(pane, l, now)
	f.Binding = cmp.Or(run, f.Binding)
	if t, ok := sp.sent[pane]; ok && other && !t.After(now) {
		delete(sp.sent, pane)
		changed = true
	}
	if t, ok := sp.prompted[pane]; ok && other && !t.After(now) {
		delete(sp.prompted, pane)
		changed = true
	}
	if old, ok := sp.first[pane]; !ok || old != f {
		sp.first[pane] = f
		changed = true
	}
	return other, changed
}

// firstTerm is the herdr terminal pane was first listed with, "" if unknown.
func (sp *seenPanes) firstTerm(pane string) string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.first[pane].Term
}

// forgetPanes drops the send and first-seen times keep rejects, so a reused or
// gone pane starts over.
func (sp *seenPanes) forgetPanes(keep func(pane string, at time.Time) bool) {
	sp.mu.Lock()
	sp.unlockPersist(sp.forgetPanesLocked(keep))
}

func (sp *seenPanes) forgetPanesLocked(keep func(pane string, at time.Time) bool) bool {
	n := len(sp.sent) + len(sp.prompted) + len(sp.first)
	maps.DeleteFunc(sp.sent, func(p string, at time.Time) bool { return !keep(p, at) })
	maps.DeleteFunc(sp.prompted, func(p string, at time.Time) bool { return !keep(p, at) })
	maps.DeleteFunc(sp.rests, func(p string, r paneRest) bool { return !keep(p, r.at) })
	maps.DeleteFunc(sp.first, func(p string, f paneSight) bool { return !keep(p, f.At) })
	return len(sp.sent)+len(sp.prompted)+len(sp.first) != n
}

// unlockPersist releases sp.mu, saving the watermarks first if dirty.
func (sp *seenPanes) unlockPersist(dirty bool) {
	var db *sql.DB
	var payload []byte
	var seq uint64
	if dirty {
		db, payload, seq = sp.snapshotDiskLocked()
	}
	sp.mu.Unlock()
	sp.writeDisk(db, payload, seq)
}

func (sp *seenPanes) mark(pane string) {
	if pane == "" {
		return
	}
	sp.mu.Lock()
	sp.ensureMapsLocked()
	sp.at[pane] = time.Now()
	db, payload, seq := sp.snapshotDiskLocked()
	sp.mu.Unlock()
	sp.writeDisk(db, payload, seq)
}

// noteSent: a message you sent pane from a Calico page at now (when asked) went
// through. 上班喵 lists the session you last talked to first; its own output
// never moves it. Each send starts a new round, so the countdown or time off
// it had is gone, even if a later send was noted first.
func (sp *seenPanes) noteSent(pane string, now time.Time) {
	if pane == "" {
		return
	}
	sp.mu.Lock()
	sp.ensureMapsLocked()
	later := now.After(sp.sent[pane]) // a slow send must not pass a later one
	if later {
		sp.sent[pane] = now
	}
	_, had := sp.duty[pane]
	delete(sp.duty, pane)
	sp.unlockPersist(later || had)
}

func (sp *seenPanes) sentAt(pane string) time.Time {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.sent[pane]
}

// seenPane: the page has this pane open in front of you.
func (s *Server) seenPane(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pane string `json:"pane"`
	}
	if !decode(w, r, &body) || body.Pane == "" {
		return
	}
	s.seen.mark(body.Pane)
	s.seen.view(body.Pane, s.dutyNow(), true)
	s.wakeState()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// wakeState has the state stream rebuild now rather than on its next tick,
// and retires cached views built before the change (stateCacheKey).
func (s *Server) wakeState() {
	s.stateRev.Add(1)
	if s.sup != nil {
		s.sup.mu.Lock()
		s.sup.broadcastSSELocked()
		s.sup.mu.Unlock()
	}
}

// offDuty: from the countdown a page showed (since), move one of this Hub's
// own personal sessions, or a session outside herdr it lists ("x:"+id), to
// 下班喵 now; the reply's early names that clock-out, and sending it back as
// undo puts the session back on that countdown. Only clocks this Hub runs can
// move, and one a stale sample shows only goes back.
func (s *Server) offDuty(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pane  string    `json:"pane"`
		Since time.Time `json:"since"`
		Undo  time.Time `json:"undo"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Pane == "" {
		writeJSON(w, 400, map[string]any{"error": "pane required"})
		return
	}
	now, undo := s.dutyNow(), !body.Undo.IsZero()
	stale := s.adoptExternalDuty(body.Pane, now)
	if !(strings.HasPrefix(body.Pane, "x:") || s.personalByID(body.Pane) != nil || s.herdr.Born(body.Pane)) || (undo && !s.seen.undoClockOut(body.Pane, body.Undo, now)) ||
		(!undo && (stale || !s.seen.clockOut(body.Pane, body.Since, now))) {
		writeJSON(w, 409, map[string]any{"error": "countdown changed"})
		return
	}
	s.wakeState()
	res := map[string]any{"ok": true}
	if !undo {
		res["early"] = now
	}
	writeJSON(w, 200, res)
}

// viewingPane: a tab shows one of this Hub's own personal sessions, or a
// session outside herdr it lists ("x:"+id), still does, or just left it. Only
// a settled one's clock moves, never one a stale sample shows, and the next
// state pass or session list shows any change, so nothing is broadcast here.
// The reply names the countdown it now runs (away, off_at), so the tab can
// clock out of it without waiting.
func (s *Server) viewingPane(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pane string `json:"pane"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Pane == "" {
		writeJSON(w, 400, map[string]any{"error": "pane required"})
		return
	}
	res := map[string]any{"ok": true}
	now := s.dutyNow()
	if !s.adoptExternalDuty(body.Pane, now) {
		d := s.seen.view(body.Pane, now, false)
		if _, away, offAt := d.shown(s.seen.waitOf(d)); away != nil {
			res["away"], res["off_at"] = away, offAt
		}
	}
	writeJSON(w, 200, res)
}

// dutyNow is the Hub's clock, the one its state passes run the off-duty
// countdown on.
func (s *Server) dutyNow() time.Time {
	if s.sup != nil {
		return s.sup.now()
	}
	return time.Now()
}
