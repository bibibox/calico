package calico

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// A pane's binding names the session record (sid, session_index.go) it runs
// and, by a token of its own, the run: the same session reopened in another
// pane keeps its sid under another binding; a pane that moves on to another
// conversation (a Codex /new, a Claude /clear) gets another sid and binding,
// and the session it left keeps its own, with its title, drafts and project.
// session_bindings keeps each pane's for a restart; Server.bindings holds them
// in memory, read by every state pass without the database and written only
// on a change a fresh list shows. Callers never hold a transaction: the
// database has one connection.

type paneBinding struct {
	sid, binding          string
	kind, machine, native string    // the sid's record; native "" until its first bind
	terminal              string    // herdr's terminal it was first listed in
	at                    time.Time // when it last changed: a list from before says nothing of it
	agent                 bool      // listed with its agent since
	found                 bool      // found by its session in a list, not attached by a launch
	made                  bool      // its record made by a list, for a run no launch named (dropMade); kept for a restart
	worker                uint64    // the worker run (generation) it was listed under, 0 for none known: never kept
	missAt                time.Time // the first fresh list since without its pane or agent
	left                  []string  // sessions the pane ran before: a list behind may still name one
	aliases               []string  // ids its record took in (sessionIdentities)
}

func (e *paneBinding) key() sessionKey { return sessionKey{e.kind, e.machine, e.native} }

type paneBindings struct {
	write  sync.Mutex // one change at a time, its database writes included
	mu     sync.Mutex // m and gone; entries change under both
	loaded bool
	m      map[string]*paneBinding // global pane id → its run
	gone   map[string]time.Time    // pane → when its binding went: a list from before can't bring it back
}

func (b *paneBindings) get(pane string) *paneBinding {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[pane]
}

func (b *paneBindings) put(pane string, e *paneBinding) {
	b.mu.Lock()
	b.m[pane] = e
	delete(b.gone, pane)
	b.mu.Unlock()
}

func (b *paneBindings) update(e *paneBinding, f func(*paneBinding)) {
	b.mu.Lock()
	f(e)
	b.mu.Unlock()
}

// retarget points the runs on a record sid took in (aliases) at sid, as the
// merge did their rows.
func (b *paneBindings) retarget(sid string, aliases []string) {
	if len(aliases) == 0 {
		return
	}
	b.mu.Lock()
	for _, e := range b.m {
		if slices.Contains(aliases, e.sid) {
			e.sid, e.aliases = sid, aliases
		}
	}
	b.mu.Unlock()
}

// paneRun is what one list showed of a pane, for its binding.
type paneRun struct {
	terminal, kind string
	agent          bool      // its agent is listed, the human's or a worker's, none of the Hub's own
	native         string    // the session it runs, as one that knows tells (paneNativeOf)
	told           bool      // native is told now, not only what its launch named (paneNativeOf)
	worker         uint64    // the live worker run listed in it, 0 for none
	since          time.Time // when that run was made
}

// leftKept is how many sessions a pane left it remembers.
const leftKept = 8

// bindingsDB is the database bindings live in: a Hub's. A node, or a Hub
// without one, binds nothing and its views carry no sid.
func (s *Server) bindingsDB() *sql.DB {
	if s == nil || s.node || s.sup == nil {
		return nil
	}
	return s.sup.db
}

func newBindingToken() string { return randomToken()[:16] }

// loadBindingsLocked reads session_bindings once, with b.write held; rows
// whose record is gone go too.
func (s *Server) loadBindingsLocked(db *sql.DB) error {
	b := &s.bindings
	if b.loaded {
		return nil
	}
	if _, err := db.Exec(`DELETE FROM session_bindings WHERE sid NOT IN (SELECT id FROM sessions)`); err != nil {
		return err
	}
	rs, err := db.Query(`SELECT b.pane, b.sid, b.binding, b.terminal, b.at, b.made, s.kind, s.machine, coalesce(s.native, '')
		FROM session_bindings b JOIN sessions s ON s.id = b.sid`)
	if err != nil {
		return err
	}
	m := map[string]*paneBinding{}
	var keys []sessionKey
	for rs.Next() {
		var pane string
		var at int64
		e := &paneBinding{}
		if err := rs.Scan(&pane, &e.sid, &e.binding, &e.terminal, &at, &e.made, &e.kind, &e.machine, &e.native); err != nil {
			rs.Close()
			return err
		}
		e.at = time.Unix(0, at)
		m[pane] = e
		if e.native != "" {
			keys = append(keys, e.key())
		}
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	if len(keys) > 0 {
		_, aliases, err := sessionIdentities(db, keys)
		if err != nil {
			return err
		}
		for _, e := range m {
			e.aliases = aliases[e.sid]
		}
	}
	b.mu.Lock()
	b.m, b.gone, b.loaded = m, map[string]time.Time{}, true
	b.mu.Unlock()
	return nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// saveBinding binds pane to e's session, which goes on there: archived, it is
// no longer (session_archive.go).
func saveBinding(x execer, pane string, e *paneBinding) error {
	if _, err := x.Exec(`INSERT OR REPLACE INTO session_bindings (pane, sid, binding, terminal, at, made) VALUES (?, ?, ?, ?, ?, ?)`,
		pane, e.sid, e.binding, e.terminal, e.at.UnixNano(), e.made); err != nil {
		return err
	}
	_, err := x.Exec(`UPDATE sessions SET archived = 0 WHERE id = ? AND archived > 0`, e.sid)
	return err
}

// aliasesOf are the ids sid's record, k's, took in; none when the read fails
// (logged): they only let a page know an id it had.
func (s *Server) aliasesOf(db *sql.DB, k sessionKey, sid string) []string {
	_, aliases, err := sessionIdentities(db, []sessionKey{k})
	if err != nil {
		log.Printf("session aliases of %s: %v", sid, err)
		return nil
	}
	return aliases[sid]
}

// leave is left with native, the session a pane ran till now, added and next,
// the one it runs from now, taken out: the latest leftKept.
func leave(left []string, native, next string) []string {
	out := slices.DeleteFunc(slices.Clone(left), func(n string) bool { return n == native || n == next })
	if native != "" && native != next {
		out = append(out, native)
	}
	return out[max(0, len(out)-leftKept):]
}

// attachSession binds pane, a global pane id, to record sid as a new run of
// worker (the worker run's generation, 0 for a launch of none) and returns the
// run's binding; again with the same pane and sid, the binding it gave, unless
// another worker run resumes the session there: that one is a new run.
// Creating, resuming and taking over call it before the launch's callback and
// reply. The record's machine must be the pane's. A node, or a Hub without its
// database, binds nothing: "".
func (s *Server) attachSession(pane, name, sid string, worker uint64) (string, error) {
	db := s.bindingsDB()
	if db == nil {
		return "", nil
	}
	if pane == "" || sid == "" {
		return "", fmt.Errorf("bind %s: a pane and a session are needed", name)
	}
	b := &s.bindings
	b.write.Lock()
	defer b.write.Unlock()
	if err := s.loadBindingsLocked(db); err != nil {
		return "", err
	}
	old := b.get(pane)
	if old != nil && old.sid == sid && (worker == 0 || worker == old.worker) {
		return old.binding, nil
	}
	e := &paneBinding{sid: sid, binding: newBindingToken(), at: s.dutyNow(), worker: worker}
	err := db.QueryRow(`SELECT kind, machine, coalesce(native, '') FROM sessions WHERE id = ?`, sid).Scan(&e.kind, &e.machine, &e.native)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("bind %s to %s: no session %s", name, pane, sid)
	}
	if err != nil {
		return "", err
	}
	if _, machine := split(pane); machine != e.machine {
		return "", fmt.Errorf("bind %s: pane %s is not on the computer of session %s", name, pane, sid)
	}
	if old != nil && !old.found {
		// The run this one follows on the pane: what it ran is not this run's.
		// A run found by its session may be this launch's own, seen first.
		e.left = leave(old.left, old.native, e.native)
	}
	if err := saveBinding(db, pane, e); err != nil {
		return "", err
	}
	if e.native != "" {
		e.aliases = s.aliasesOf(db, e.key(), sid)
	}
	b.put(pane, e)
	s.dropMade(db, old) // e.g. one a list made for this launch's worker run, seen first
	return e.binding, nil
}

// detachSession lets go of the run attachSession gave pane for sid as binding,
// its launch failed: the binding only, the record and what it keeps stay.
// Another run on the pane since, even of sid, or none, is left be.
func (s *Server) detachSession(pane, sid, binding string) {
	db := s.bindingsDB()
	if db == nil || pane == "" || sid == "" {
		return
	}
	b := &s.bindings
	b.write.Lock()
	defer b.write.Unlock()
	if err := s.loadBindingsLocked(db); err != nil {
		log.Printf("unbind %s: %v", pane, err)
		return
	}
	if e := b.get(pane); e != nil && e.sid == sid && e.binding == binding {
		s.releaseLocked(db, pane, e, s.dutyNow())
	}
}

func (s *Server) releaseLocked(db *sql.DB, pane string, e *paneBinding, at time.Time) bool {
	if _, err := db.Exec(`DELETE FROM session_bindings WHERE pane = ? AND binding = ?`, pane, e.binding); err != nil {
		log.Printf("unbind %s: %v", pane, err)
		return false
	}
	b := &s.bindings
	b.mu.Lock()
	delete(b.m, pane)
	b.gone[pane] = at
	b.mu.Unlock()
	s.dropMade(db, e)
	return true
}

// dropMade lets go of the record a list made for e's run (leaveNativeLocked)
// once e's binding is gone, its session never told: nothing else names it.
func (s *Server) dropMade(db *sql.DB, e *paneBinding) {
	if e != nil && e.made && e.native == "" {
		if err := discardSession(db, e.sid); err != nil {
			log.Printf("discard %s: %v", e.sid, err)
		}
	}
}

// syncBindings takes a fresh list, taken at at, on the bindings: runs are the
// panes it lists, listed tells the machines it lists in full. A run's session,
// once told, binds its record (bindSession); a session the pane moved on to
// has a record and binding of its own, and a Codex terminal whose title names
// a thread not confirmed yet waits on a new record. A pane nothing bound gets
// its session's record once told. A binding goes when two lists
// idleStateInterval apart lack its pane or its agent, or at once when its
// pane id shows in another terminal; a machine not listed, or a list from
// before a binding's last change, says nothing of it.
func (s *Server) syncBindings(at time.Time, runs map[string]paneRun, listed func(machine string) bool) {
	db := s.bindingsDB()
	if db == nil {
		return
	}
	b := &s.bindings
	b.write.Lock()
	defer b.write.Unlock()
	if err := s.loadBindingsLocked(db); err != nil {
		log.Printf("pane bindings: %v", err)
		return
	}
	for pane, r := range runs {
		if err := s.syncPaneLocked(db, pane, r, at); err != nil {
			log.Printf("bind %s: %v", pane, err)
		}
	}
	b.mu.Lock()
	var missing []string
	for pane := range b.m {
		if _, ok := runs[pane]; !ok {
			missing = append(missing, pane)
		}
	}
	maps.DeleteFunc(b.gone, func(_ string, t time.Time) bool { return at.Sub(t) > time.Minute })
	b.mu.Unlock()
	for _, pane := range missing {
		if _, m := split(pane); listed(m) {
			s.missLocked(db, pane, b.get(pane), at)
		}
	}
}

func (s *Server) syncPaneLocked(db *sql.DB, pane string, r paneRun, at time.Time) error {
	b := &s.bindings
	e := b.get(pane)
	if e != nil && at.Before(e.at) {
		return nil
	}
	if e != nil && e.terminal != "" && r.terminal != "" && r.terminal != e.terminal {
		// herdr gave the pane id to another terminal: that run is over.
		if !s.releaseLocked(db, pane, e, at) {
			return nil
		}
		e = nil
	}
	if e == nil {
		b.mu.Lock()
		gone := b.gone[pane]
		b.mu.Unlock()
		if !r.agent || r.kind == "" || r.native == "" || at.Before(gone) {
			return nil
		}
		return s.findLocked(db, pane, r, nil, at)
	}
	if e.terminal == "" && r.terminal != "" {
		next := *e
		next.terminal = r.terminal
		if err := saveBinding(db, pane, &next); err != nil {
			return err
		}
		b.update(e, func(e *paneBinding) { e.terminal = r.terminal })
	}
	switch {
	case r.agent && (r.kind == "" || r.kind == e.kind):
		b.update(e, func(e *paneBinding) { e.agent, e.missAt = true, time.Time{} })
	case e.agent || r.agent: // its agent left the pane, or another runs there
		s.missLocked(db, pane, e, at)
		return nil
	default:
		return nil // still starting
	}
	if r.worker != 0 && r.worker != e.worker {
		if e.worker != 0 || e.at.Before(r.since) {
			return s.nextRunLocked(db, pane, e, r, at) // another worker run, its terminal the same
		}
		b.update(e, func(e *paneBinding) { e.worker = r.worker }) // its launch's, or kept from before a restart
	}
	native := r.native
	if !r.told && slices.Contains(e.left, native) {
		native = "" // what its launch named, the pane moved on since
	}
	switch {
	case native != "" && native != e.native:
		return s.bindNativeLocked(db, pane, e, native, at)
	case native == "" && e.native != "" && s.codexTitleOff(pane, e.native):
		return s.leaveNativeLocked(db, pane, e, e.worker, at)
	}
	return nil
}

// nextRunLocked: another worker run took pane over, e's run there over. The
// new one runs its session's record under a binding of its own once told; a
// session e's run had, only told anew. Else a record made for it waits on its
// session (leaveNativeLocked).
func (s *Server) nextRunLocked(db *sql.DB, pane string, e *paneBinding, r paneRun, at time.Time) error {
	var err error
	if r.native == "" || !r.told && (r.native == e.native || slices.Contains(e.left, r.native)) {
		err = s.leaveNativeLocked(db, pane, e, r.worker, at)
	} else {
		r.kind = e.kind
		err = s.findLocked(db, pane, r, leave(e.left, e.native, r.native), at)
	}
	if err == nil {
		s.dropMade(db, e)
	}
	return err
}

// missLocked counts a fresh list without pane's run; the second,
// idleStateInterval after the first, lets the binding go.
func (s *Server) missLocked(db *sql.DB, pane string, e *paneBinding, at time.Time) {
	switch {
	case e == nil || at.Before(e.at):
	case e.missAt.IsZero() || at.Before(e.missAt):
		s.bindings.update(e, func(e *paneBinding) { e.missAt = at })
	case at.Sub(e.missAt) >= idleStateInterval:
		s.releaseLocked(db, pane, e, at)
	}
}

// bindNativeLocked binds pane's run to native: its record's first bind, which
// may leave the run on the record of native launched before (the same session
// resumed, its sid taken in); or, the run on a session already or back on one
// it left, native's own record as the pane's next run, the session left as it
// is.
func (s *Server) bindNativeLocked(db *sql.DB, pane string, e *paneBinding, native string, at time.Time) error {
	k := sessionKey{e.kind, e.machine, native}
	from := e.sid
	if slices.Contains(e.left, native) {
		from = "" // never the record of the run it went back from
	}
	next := *e
	next.native, next.at, next.missAt, next.aliases = native, at, time.Time{}, nil
	err := inTx(db, func(tx *sql.Tx) error {
		sid, err := bindSession(tx, from, k)
		if err != nil {
			return err
		}
		next.sid = sid
		if e.native != "" || from == "" { // moved on (/new) or back: another run
			next.binding, next.found, next.left = newBindingToken(), false, leave(e.left, e.native, native)
		}
		return saveBinding(tx, pane, &next)
	})
	if err != nil {
		return err
	}
	next.aliases = s.aliasesOf(db, k, next.sid)
	s.bindings.put(pane, &next)
	s.bindings.retarget(next.sid, next.aliases)
	if next.sid != e.sid {
		s.dropMade(db, e)
	}
	return nil
}

// leaveNativeLocked: pane moved on from e's run to a session not told yet, a
// Codex /new before its thread is confirmed, or a worker run's start. The run it
// starts has a new record, bound once that session's whole id is known; till
// then a list behind binds nothing to it.
func (s *Server) leaveNativeLocked(db *sql.DB, pane string, e *paneBinding, worker uint64, at time.Time) error {
	sid, err := reserveSession(db, sessionKey{e.kind, e.machine, ""})
	if err != nil {
		return err
	}
	next := &paneBinding{sid: sid, binding: newBindingToken(), kind: e.kind, machine: e.machine, terminal: e.terminal,
		at: at, agent: e.agent, made: true, worker: worker, left: leave(e.left, e.native, "")}
	if err := saveBinding(db, pane, next); err != nil {
		if derr := discardSession(db, sid); derr != nil {
			log.Printf("discard %s: %v", sid, derr)
		}
		return err
	}
	s.bindings.put(pane, next)
	return nil
}

// findLocked binds a pane, listed with its session, to that session's record
// as a new run, the sessions it left before it left.
func (s *Server) findLocked(db *sql.DB, pane string, r paneRun, left []string, at time.Time) error {
	_, machine := split(pane)
	e := &paneBinding{binding: newBindingToken(), kind: r.kind, machine: machine, native: r.native, terminal: r.terminal,
		at: at, agent: true, found: true, worker: r.worker, left: left}
	err := inTx(db, func(tx *sql.Tx) (err error) {
		if e.sid, err = bindSession(tx, "", e.key()); err != nil {
			return err
		}
		return saveBinding(tx, pane, e)
	})
	if err != nil {
		return err
	}
	e.aliases = s.aliasesOf(db, e.key(), e.sid)
	s.bindings.put(pane, e)
	s.bindings.retarget(e.sid, e.aliases)
	return nil
}

// withBindings gives each agent of a state the sid and binding of the run its
// pane has, unless the session the view names is another run's.
func (s *Server) withBindings(views []AgentView) {
	b := &s.bindings
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range views {
		if e := b.m[views[i].PaneID]; e != nil && e.runs(views[i].Session) {
			views[i].SID, views[i].Binding, views[i].SIDAliases = e.sid, e.binding, e.aliases
		}
	}
}

// runs reports whether native, the session a view of e's pane names, may be
// e's run's: a view from a list or titles behind may name one the pane left,
// and never shows e's sid with it.
func (e *paneBinding) runs(native string) bool {
	return native == "" || native == e.native || e.native == "" && !slices.Contains(e.left, native)
}

// paneNativeOf is the session pane runs as one that knows tells it: its
// worker's, the thread a Codex title confirmed, herdr's agent_session (told),
// or the one its launch named; never one paired by folder, name or timing,
// nor one a pane of another computer, its id the same, was launched with. A
// Codex id must be whole, and the thread its title names. now: it is told
// now, by its worker, a confirmed title or herdr; only its launch's may be one
// the pane moved on from.
func (s *Server) paneNativeOf(pane, kind, worker, told string) (native string, now bool) {
	kind = canonicalSessionKind(kind)
	native, now = worker, true
	if native == "" {
		if p, ok := s.codexTitleFor(pane); ok {
			native = p.id
		}
	}
	if native == "" {
		native = told
	}
	if native == "" {
		native, now = s.boundSessionFor(kind, pane), false
	}
	if native = strings.TrimSpace(native); !wholeNative(kind, native) || s.codexTitleOff(pane, native) {
		return "", false
	}
	return native, now
}

// wholeNative: native names one session of kind: no path, and a Codex thread
// ID whole, never the clipped one a title shows.
func wholeNative(kind, native string) bool {
	if native == "" || strings.ContainsAny(native, `/\`) {
		return false
	}
	return kind != "codex" && kind != windowsCodexKind || len(native) == 36 && uuidRe.MatchString(native)
}
