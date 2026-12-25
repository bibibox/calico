package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"slices"
)

// launchSID is the Hub's ID (sid) for the session one launch starts or
// reopens: reserved once the request is checked, before anything answers, and
// attached to the pane the session runs in before a reply names that pane. A
// launch that names its native session in full gets that session's own sid;
// any other, one made for it, dropped should the launch fail. A node and a
// server without its database keep none: every method is then a no-op.
type launchSID struct {
	s           *Server
	sid, name   string // name: the agent name its pane runs under
	placeholder bool   // made for this launch, with no native session yet
	worker      uint64 // the worker run (generation) it launches, 0 for none
	pane        string // attached, "" before
	binding     string // its run in pane
	kept        bool   // the launch runs: the sid stays
}

// reserveLaunch reserves the sid of a launch of k: k[2] the full native
// session it reopens, else "" (a Codex one by a short id counts as unknown).
// It never returns nil, an error included, so a launch that goes on without a
// sid can.
func (s *Server) reserveLaunch(k sessionKey, name string) (*launchSID, error) {
	l := &launchSID{s: s, name: name}
	if s.node || s.sup == nil || s.sup.db == nil {
		return l, nil
	}
	if s.partialCodexRef(SessionRef{Kind: k[0], Session: k[2]}) {
		k[2] = ""
	}
	if _, ok := s.archivedNow()[k]; ok {
		s.endedFirst(k) // its pane takes it out of the archive, even one that then fails to start
	}
	sid, err := reserveSession(s.sup.db, k)
	if err != nil {
		return l, err
	}
	l.sid, l.placeholder = sid, k[2] == ""
	return l, nil
}

// attach ties the sid to pane, letting go of the pane attached before. Once
// attached to pane it leaves that pane's binding be: the pane may have moved
// on to another session, or another launch may have taken it over, since. No
// herdr list begun before shows the pane on its sid (herdrSamples.dirty).
func (l *launchSID) attach(pane string) {
	if l.sid == "" || pane == "" || pane == l.pane {
		return
	}
	l.leave(pane)
	b, err := l.s.attachSession(pane, l.name, l.sid, l.worker)
	l.s.samples.dirty()
	if err != nil {
		log.Printf("launch %s: attach session %s to %s: %v", l.name, l.sid, pane, err)
		return
	}
	l.pane, l.binding = pane, b
}

// leave lets go of the pane attached unless it is pane: a launch re-bound to
// another closed the one it made.
func (l *launchSID) leave(pane string) {
	if l.pane != "" && l.pane != pane {
		l.s.detachSession(l.pane, l.sid, l.binding)
		l.pane, l.binding = "", ""
	}
}

// tag attaches the pane reply v names and adds the sid and binding to v.
func (l *launchSID) tag(v map[string]any) map[string]any {
	pane, _ := v["pane_id"].(string)
	l.attach(pane)
	if pane != "" && pane == l.pane {
		v["sid"], v["binding"] = l.sid, l.binding
	}
	return v
}

// keep attaches pane, where the launch runs, its first task sent or not, on a
// dialog too: the sid stays.
func (l *launchSID) keep(pane string) {
	l.kept = l.sid != ""
	l.attach(pane)
}

// answer is tag for the reply of a launch that runs (keep).
func (l *launchSID) answer(v map[string]any) map[string]any {
	l.kept = l.sid != ""
	return l.tag(v)
}

// settle, deferred by each launch, lets the sid go unless the launch ran: the
// pane it was attached to no longer runs it, and one made for the launch is
// dropped. A native session's sid and history stay.
func (l *launchSID) settle() {
	if l.sid == "" || l.kept {
		return
	}
	l.leave("")
	if l.placeholder {
		if err := discardSession(l.s.sup.db, l.sid); err != nil {
			log.Printf("launch %s: discard session %s: %v", l.name, l.sid, err)
		}
	}
}

// A node keeps no sids: the hub reserves them for the launches it forwards
// (routed), once the node answers with the pane, by the pane's hub-wide id.
type remoteLaunchKey struct{}

type remoteLaunch struct {
	k    sessionKey
	name string // "" when the node picks it
}

// remoteLaunchFor keeps in r's context the session a launch forwarded to
// machine starts or reopens there: what POST /api/agents names, or for a
// takeover the session that node lists under the id, the run a command
// checked (checkedExternal) unless the list now has another there. One its
// list no longer has is answered here as the node would. false: answered.
func (s *Server) remoteLaunchFor(w http.ResponseWriter, r *http.Request, machine string, body []byte) (*http.Request, bool) {
	var l remoteLaunch
	switch r.Pattern {
	case "POST /api/agents":
		var b struct {
			Kind, Name string
			Args       []string
		}
		json.Unmarshal(body, &b)
		kind := canonicalSessionKind(b.Kind)
		if kind == "shell" {
			return r, true
		}
		native := ""
		if len(b.Args) == 2 && slices.Equal(b.Args, resumeArgs(kind, b.Args[1])) {
			native = b.Args[1]
		}
		l = remoteLaunch{newSessionKey(kind, native, machine), b.Name}
	case "POST /api/external/{id}/takeover":
		e := s.remoteExternalByID(r.PathValue("id"))
		if e == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "这个会话已经结束了"})
			return r, false
		}
		if checked, ok := r.Context().Value(checkedExternal{}).(*External); ok {
			if externalBinding(e) != checked.Binding {
				rejectCommand(w)
				return r, false
			}
			e = checked
		}
		l.k = newSessionKey(e.Kind, e.Session, machine)
	default:
		return r, true
	}
	return r.WithContext(context.WithValue(r.Context(), remoteLaunchKey{}, l)), true
}

// answerRemoteLaunch adds the sid and binding to a node's reply b (pane ids
// hub-wide) to a launch remoteLaunchFor kept, once it runs or a pane there
// already runs its session; b as it is for anything else.
func (s *Server) answerRemoteLaunch(r *http.Request, code int, b []byte) []byte {
	l, ok := r.Context().Value(remoteLaunchKey{}).(remoteLaunch)
	var v map[string]any
	if !ok || json.Unmarshal(b, &v) != nil {
		return b
	}
	if pane, _ := v["pane_id"].(string); pane == "" || code != http.StatusOK && code != http.StatusAccepted && v["code"] != "session_live" {
		return b
	}
	name, _ := v["name"].(string) // a takeover's
	id, err := s.reserveLaunch(l.k, cmp.Or(l.name, name))
	if err != nil {
		log.Printf("forwarded launch on %s: reserve session: %v", l.k[1], err)
		return b
	}
	out, err := json.Marshal(id.answer(v))
	if err != nil {
		return b
	}
	return out
}

// remoteExternalByID is session id (a node's, its machine joined) as the
// hub's copy of that node's list has it, asked for anew when the copy lacks
// it, or has only a stale sample of it and was not just asked. One the node
// marks stale is none to act on, as externalByID's.
func (s *Server) remoteExternalByID(id string) *External {
	_, machine := split(id)
	find := func(list []*External) *External {
		for _, e := range list {
			if e.ID == id {
				return e
			}
		}
		return nil
	}
	list, fresh := remoteExternal.get(machine)
	e := find(list)
	if e == nil || e.Stale && !fresh {
		e = find(s.refreshRemoteExternal(Machine{ID: machine}))
	}
	if e == nil || e.Stale {
		return nil
	}
	return e
}
