package calico

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// externalCommand runs the session commands on a session outside herdr:
// external-send, takeover and reveal. The row t names must still be listed as
// the page had it (externalTarget) and allow the action; once a pane of this
// Hub runs its session, its old source takes no message or takeover. Then its
// computer's own handler runs once (commandOnMachine) with the row's binding,
// and acts only on the run it finds still bound so (otherRun).
func (s *Server) externalCommand(w http.ResponseWriter, r *http.Request, action string, t commandTarget, input json.RawMessage) {
	if t.Machine != "" {
		if _, err := s.herdr.machine(t.Machine); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "machine_offline", "machine": t.Machine, "error": "所选电脑不在线"})
			return
		}
	}
	e, a := s.externalTarget(t)
	if e == nil {
		rejectCommand(w)
		return
	}
	var pattern string
	var h http.HandlerFunc
	ok := false
	switch action {
	case "external-send":
		pattern, h, ok = "POST /api/external/{id}/send", s.sendExternal, a.Send == sendInPlace
	case "takeover":
		pattern, h, ok = "POST /api/external/{id}/takeover", s.takeOverExternal, a.Takeover != ""
	case "reveal":
		pattern, h, ok = "POST /api/external/{id}/reveal", s.revealExternal, a.Reveal
	}
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "action_unavailable", "error": "这个会话现在不能从这里这样操作"})
		return
	}
	if p := s.personalByID(personalID(e.SID)); p != nil {
		writeJSON(w, 409, p.alreadyRunning())
		return
	}
	if pane, binding := s.sessionWriter(e.SID, ""); pane != "" && action != "reveal" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "session_live", "pane_id": pane, "sid": e.SID, "binding": binding, "error": "这个会话已经在运行"})
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), checkedExternal{}, e))
	s.commandOnMachine(w, r, pattern, t.ID, commandBody(action, input, e.Binding), h)
}

// checkedExternal keeps in a command's context the run externalCommand
// checked: a takeover forwarded to its node is of that run (remoteLaunchFor).
type checkedExternal struct{}

// externalTarget is the session outside herdr t names as its computer lists
// it now (externalByID, remoteExternalByID: never a stale sample) and this Hub
// shows it (hubExternalView's copy: its record, binding and actions), with
// those actions; nil when it is gone or Calico's own, or t names it otherwise,
// field for field, or names more.
func (s *Server) externalTarget(t commandTarget) (*External, sessionActions) {
	var found *External
	if _, m := split(t.ID); m == "" {
		found = s.externalByID(t.ID)
	} else {
		found = s.remoteExternalByID(t.ID)
	}
	if found == nil {
		return nil, sessionActions{}
	}
	e := *found
	if len(s.filterCalicoOwnedExternal([]*External{&e})) == 0 {
		return nil, sessionActions{}
	}
	s.withExternalSIDs([]*External{&e})
	setExternalActions(&e)
	var a sessionActions
	if e.Actions != nil {
		a = *e.Actions
	}
	if t != (commandTarget{ID: e.ID, SID: e.SID, Machine: e.Machine, Kind: e.Kind, Session: e.Session, Binding: e.Binding, Via: a.Via, Takeover: a.Takeover}) {
		return nil, sessionActions{}
	}
	return &e, a
}

// commandBody is the body action's handler gets: binding, by which it checks
// the row it finds, and a send's text; nothing else of input, so no extra
// field pushes binding past what commandBinding reads.
func commandBody(action string, input json.RawMessage, binding string) json.RawMessage {
	var b struct {
		Text    string `json:"text,omitempty"`
		Binding string `json:"binding"`
	}
	if action == "external-send" {
		json.Unmarshal(input, &b)
	}
	b.Binding = binding
	out, _ := json.Marshal(b)
	return out
}

// commandBinding is the binding r's body names (withBinding); "" when it
// names none, as the API's own callers send.
func commandBinding(r *http.Request) string {
	var body struct {
		Binding string `json:"binding"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body)
	return body.Binding
}

// otherRun: e is not the run binding names; with none named, any is e.
func otherRun(e *External, binding string) bool {
	return binding != "" && externalBinding(e) != binding
}
