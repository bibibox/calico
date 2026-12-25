package calico

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"strconv"
	"strings"
	"time"
)

// The page tells sessions apart by sid wherever it lists them: the panes'
// (session_bindings.go), those outside herdr, the history, the workers'. Each
// list's copies get this Hub's record of their session, those of a list found
// or made all at once (sessionIdentities), and the ids it took in, so the page
// knows one it had; never a node's or another Hub's id, nor one for a session
// told by a name, a folder or a clipped Codex id.

// sessionIDsOf reads the records of those of keys that name a session whole,
// in one call; none with no database, or when the read fails (logged).
func (s *Server) sessionIDsOf(keys []sessionKey) (map[sessionKey]string, map[string][]string) {
	return s.readSessionIDs(keys, nil)
}

// readSessionIDs is sessionIDsOf making no record for those of keys in
// readOnly (readSessionIdentities).
func (s *Server) readSessionIDs(keys []sessionKey, readOnly map[sessionKey]bool) (map[sessionKey]string, map[string][]string) {
	db := s.bindingsDB()
	if db == nil {
		return nil, nil
	}
	seen := map[sessionKey]bool{}
	var valid []sessionKey
	for _, k := range keys {
		if k[0] != "" && wholeNative(k[0], k[2]) && !seen[k] {
			seen[k] = true
			valid = append(valid, k)
		}
	}
	if len(valid) == 0 {
		return nil, nil
	}
	ids, aliases, err := readSessionIdentities(db, valid, readOnly)
	if err != nil {
		log.Printf("session records: %v", err)
		return nil, nil
	}
	return ids, aliases
}

// withExternalSIDs gives the hub's list of sessions outside herdr, copies,
// its records and bindings, and which are archived; whatever a node's list said
// goes. A session only stale copies list has its record if it has one: none is
// made for it.
func (s *Server) withExternalSIDs(list []*External) {
	keys, stale := make([]sessionKey, len(list)), make([]bool, len(list))
	for i, e := range list {
		keys[i], stale[i] = newSessionKey(e.Kind, e.Session, e.Machine), e.Stale
	}
	ids, aliases := s.readSessionIDs(keys, staleOnly(keys, stale))
	away := s.archivedNow()
	for i, e := range list {
		_, e.Archived = away[keys[i]]
		e.SID = ids[keys[i]]
		e.SIDAliases = aliases[e.SID]
		e.ForkedFrom = s.sideChatOrigin(e.Kind, e.Session, e.Machine)
		e.Binding = externalBinding(e)
	}
}

// externalBinding tells one run of a session outside herdr from another under
// its id: its process and start, conversation and app, where a message to it
// goes and how it is taken over (externalActions). Its status, title and
// activity leave it be, and so does the machine its id names, so the node it
// runs on finds the same for its own copy.
func externalBinding(e *External) string {
	local, _ := split(e.ID)
	var a sessionActions
	if p := externalActions(e); p != nil {
		a = *p
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{local, e.Kind, strconv.Itoa(e.PID), e.Started.UTC().Format(time.RFC3339Nano),
		e.Session, e.App, a.Send, a.Via, a.Takeover}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// endedViews are copies of list, history entries shared with the history
// itself, each with its session's record, whether it is archived, and its
// actions.
func (s *Server) endedViews(list []*Ended) []*Ended {
	out := make([]*Ended, len(list))
	keys := make([]sessionKey, len(list))
	for i, e := range list {
		cp := *e
		out[i], keys[i] = &cp, cp.key()
	}
	ids, aliases := s.sessionIDsOf(keys)
	away := s.archivedNow()
	for i, e := range out {
		_, e.Archived = away[keys[i]]
		e.SID = ids[keys[i]]
		e.SIDAliases = aliases[e.SID]
		e.ForkedFrom = s.sideChatOrigin(e.Kind, e.Session, e.Machine)
	}
	s.withEndedActions(out)
	return out
}

// withWorkerSIDs gives worker views, copies, the record of the session each
// run is on. A live run takes its pane's binding, if it is the run's own
// (ofRun) and on its session or one not told yet: another run of the name,
// earlier on the pane, says nothing of it. The rest take their session's
// record, all read at once; a run with no session yet and no binding has none.
func (s *Server) withWorkerSIDs(list []*Worker) {
	if s.bindingsDB() == nil || len(list) == 0 {
		return
	}
	var rest []*Worker
	var keys []sessionKey
	b := &s.bindings
	b.mu.Lock()
	for _, w := range list {
		if e := b.m[w.PaneID]; e != nil && w.PaneID != "" && !w.Ended && e.ofRun(w) && e.runs(w.Session) {
			w.SID, w.SIDAliases = e.sid, e.aliases
			continue
		}
		rest = append(rest, w)
		keys = append(keys, workerNativeKey(w))
	}
	b.mu.Unlock()
	ids, aliases := s.sessionIDsOf(keys)
	for i, w := range rest {
		w.SID = ids[keys[i]]
		w.SIDAliases = aliases[w.SID]
	}
}

// ofRun reports whether e is the binding of worker run w: one listed under a
// run is that run's alone, the same name and instant or not; one no list has
// tied to a run yet (a launch's, or kept from before a restart) only if made
// since w was.
func (e *paneBinding) ofRun(w *Worker) bool {
	if e.worker != 0 {
		return e.worker == w.generation
	}
	return !e.at.Before(w.CreatedAt)
}
