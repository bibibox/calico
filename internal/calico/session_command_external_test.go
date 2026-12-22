package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A row's binding holds while only its status, title or activity move, and is
// the same on the hub's copy of a node's row as on the node; another process,
// start, conversation, way in or takeover is another run.
func TestExternalBinding(t *testing.T) {
	start := time.Date(2026, 12, 20, 9, 0, 0, 123456789, time.FixedZone("cst", 8*3600))
	base := External{ID: "claude-12", Kind: "claude", PID: 12, Started: start, Session: "n12", App: "iTerm2", Live: true, CanSend: true, Via: "inbox", CanTakeOver: true}
	b := externalBinding(&base)

	same := base
	same.Status, same.Title, same.Updated, same.SID = "working", "renamed", start.Add(time.Hour), "s-1"
	raw, _ := json.Marshal(base)
	var hub External
	json.Unmarshal(raw, &hub)
	hub.ID, hub.Machine = join(base.ID, "mbp"), "mbp"
	for _, e := range []*External{&same, &hub} {
		if got := externalBinding(e); got != b {
			t.Errorf("%+v: binding %s, want %s", e, got, b)
		}
	}
	for why, f := range map[string]func(*External){
		"pid":       func(e *External) { e.PID = 13 },
		"start":     func(e *External) { e.Started = start.Add(time.Minute) },
		"session":   func(e *External) { e.Session = "n13" },
		"read only": func(e *External) { e.CanSend = false },
		"way in":    func(e *External) { e.Via = "daemon" },
		"resting":   func(e *External) { e.Live = false },
		"stale":     func(e *External) { e.Stale = true },
	} {
		e := base
		f(&e)
		if externalBinding(&e) == b {
			t.Errorf("%s: binding unchanged", why)
		}
	}
}

// A live session keeps the start it was first listed with through ps's
// rounding, a desktop process first seen now always; a reused pid starts anew.
func TestKeepStarted(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	first, reused := now.Add(-time.Hour), now.Add(-time.Minute)
	prev := map[string]time.Time{"claude-1": first, "claude-2": first, "claude-3": first, "codex-4": first}
	list := []*External{
		{ID: "claude-1", Live: true, Started: first.Add(time.Second)},
		{ID: "claude-2", Live: true, Started: reused},
		{ID: "claude-3", Live: true, Started: now, desktop: true},
		{ID: "codex-4", Started: now},
	}
	kept := keepStarted(list, prev, now)
	for i, want := range []time.Time{first, reused, first, now} {
		if !list[i].Started.Equal(want) {
			t.Errorf("%s started %v, want %v", list[i].ID, list[i].Started, want)
		}
	}
	if _, resting := kept["codex-4"]; len(kept) != 3 || resting || !kept["claude-2"].Equal(reused) {
		t.Errorf("kept %v", kept)
	}
}

// A command acts only on the run the page had, as its actions allow, and not
// on the old source of a session a pane of this Hub runs; one that checks out
// runs its handler, which checks the row it finds by the binding again, as a
// node's does. Nothing here sends or stops anything.
func TestExternalCommand(t *testing.T) {
	r := newBindingRig(t)
	s := r.s
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	// An Antigravity its handler turns down (no app to send by), a terminal
	// Claude to take over, and one of Calico's own.
	agy := &External{ID: "agy-cmd-1", Kind: "agy", Session: "cmd-agy-1", Started: start, Live: true, CanSend: true}
	cl := &External{ID: "claude-4242", Kind: "claude", PID: 4242, Session: "cmd-claude-1", Started: start, Live: true, CanTakeOver: true, ReadOnly: "x"}
	own := &External{ID: "claude-4343", Kind: "claude", PID: 4343, Session: "cmd-claude-2", Started: start, Live: true, CanTakeOver: true, Title: "[calico] 1 new event"}
	externalCache.Lock()
	externalCache.snapshot.Store(&externalSnapshot{at: time.Now().Add(time.Hour), list: []*External{agy, cl, own}})
	externalCache.Unlock()
	t.Cleanup(forgetExternalSessions)

	target := func(e *External) commandTarget {
		v := *e
		s.withExternalSIDs([]*External{&v})
		a := externalActions(&v)
		return commandTarget{ID: v.ID, SID: v.SID, Kind: v.Kind, Session: v.Session, Binding: v.Binding, Via: a.Via, Takeover: a.Takeover}
	}
	do := func(action string, tg commandTarget) (int, string, string) {
		w := httptest.NewRecorder()
		s.externalCommand(w, httptest.NewRequest("POST", "/api/session/"+action, nil), action, tg, json.RawMessage(`{"text":"hi"}`))
		var body struct{ Code, Error string }
		json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Code, body.Error
	}
	ta, tc := target(agy), target(cl)
	moved, resume := ta, tc
	moved.Binding, resume.Takeover = "old", takeoverResume
	for _, c := range []struct {
		why, action string
		t           commandTarget
		want        string
	}{
		{"another run", "external-send", moved, "target_changed"},
		{"a resting one's takeover of a running one", "takeover", resume, "target_changed"},
		{"Calico's own", "takeover", target(own), "target_changed"},
		{"read only", "external-send", tc, "action_unavailable"},
		{"no desktop app", "reveal", ta, "action_unavailable"},
	} {
		if code, got, _ := do(c.action, c.t); code != 409 || got != c.want {
			t.Errorf("%s: %d %q, want 409 %q", c.why, code, got, c.want)
		}
	}
	if code, _, msg := do("external-send", ta); code != 409 || !strings.Contains(msg, "Antigravity") {
		t.Errorf("checked send: %d %q, want its handler's own answer", code, msg)
	}

	// The handlers: a body naming another run is turned down before anything
	// is sent or stopped; one naming none is their own API's, as before.
	handle := func(id, body string, takeover bool) (int, string) {
		req := httptest.NewRequest("POST", "/api/external/"+id, strings.NewReader(body))
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		if takeover {
			s.takeOverExternal(w, req)
		} else {
			s.sendExternal(w, req)
		}
		var b struct{ Code string }
		json.Unmarshal(w.Body.Bytes(), &b)
		return w.Code, b.Code
	}
	if code, c := handle(agy.ID, `{"text":"hi","binding":"old"}`, false); code != 409 || c != "target_changed" {
		t.Errorf("send to another run: %d %q", code, c)
	}
	if code, c := handle(agy.ID, `{"text":"hi"}`, false); code != 409 || c != "" {
		t.Errorf("send naming no run: %d %q", code, c)
	}
	if code, c := handle(cl.ID, `{"binding":"old"}`, true); code != 409 || c != "target_changed" {
		t.Errorf("takeover of another run: %d %q", code, c)
	}

	// Taken over into a pane here: its old source takes no more.
	if _, err := s.attachSession("w1:p1", "cmd", tc.SID, 0); err != nil {
		t.Fatal(err)
	}
	if code, c, _ := do("takeover", tc); code != 409 || c != "session_live" {
		t.Errorf("taken over: %d %q, want 409 session_live", code, c)
	}
}

// A takeover forwarded to a node is of the run its command checked: should the
// hub's list have another under the id by then (a pid reused), it goes
// nowhere. The handler gets the binding and a send's text, nothing more.
func TestExternalTakeoverForwardsCheckedRun(t *testing.T) {
	s := newBindingRig(t).s
	node := "cmd-node"
	id := join("claude-77", node)
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	was := External{ID: id, Machine: node, Kind: "claude", PID: 77, Session: "cmd-old", Started: start, Live: true, CanTakeOver: true}
	now := was
	now.Session, now.Started = "cmd-new", start.Add(time.Minute)
	remoteExternal.Lock()
	remoteExternal.m[node] = &remoteList{at: time.Now(), tried: time.Now(), list: []*External{&now}}
	remoteExternal.Unlock()
	t.Cleanup(func() {
		remoteExternal.Lock()
		delete(remoteExternal.m, node)
		remoteExternal.Unlock()
	})

	takeover := func(checked External) (*httptest.ResponseRecorder, bool, remoteLaunch, string) {
		checked.Binding = externalBinding(&checked)
		req := httptest.NewRequest("POST", "/api/external/"+id+"/takeover", bytes.NewReader(commandBody("takeover", json.RawMessage(`{}`), checked.Binding)))
		req.Pattern = "POST /api/external/{id}/takeover"
		req.SetPathValue("id", id)
		req = req.WithContext(context.WithValue(req.Context(), checkedExternal{}, &checked))
		w := httptest.NewRecorder()
		out, ok := s.remoteLaunchFor(w, req, node, nil)
		l, _ := out.Context().Value(remoteLaunchKey{}).(remoteLaunch)
		body, _ := io.ReadAll(out.Body)
		return w, ok, l, string(body)
	}
	if w, ok, _, _ := takeover(was); ok || w.Code != 409 || !strings.Contains(w.Body.String(), "target_changed") {
		t.Errorf("another run under the id: forwarded %v, %d %s", ok, w.Code, w.Body)
	}
	b := externalBinding(&now)
	if _, ok, l, body := takeover(now); !ok || l.k != newSessionKey("claude", "cmd-new", node) || body != `{"binding":"`+b+`"}` {
		t.Errorf("the run checked: forwarded %v as %v with %s", ok, l.k, body)
	}

	pad := strings.Repeat("x", 5<<10)
	in := json.RawMessage(`{"aaa":"` + pad + `","text":"hi","binding":"old"}`)
	if got := string(commandBody("takeover", in, b)); got != `{"binding":"`+b+`"}` {
		t.Errorf("takeover body %s", got)
	}
	if got := string(commandBody("external-send", in, b)); got != `{"text":"hi","binding":"`+b+`"}` {
		t.Errorf("send body %s", got)
	}
}
