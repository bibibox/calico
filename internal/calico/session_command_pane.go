package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// paneCommand runs a command on a herdr pane: prompt (its agent's chat),
// text and keys (typed into its terminal), interrupt (Ctrl-C there), close
// (its workspace; with archive, its session archived too: closeArchived),
// fork, side (startSideChat), model (changeModel) and rename (renamePane). It acts only on the run
// t names as the pane's herdr tells it right then (livePane), never as a list
// showed it: t's
// workspace and terminal, under the binding the pane has once herdr answered
// (none for a shell or the Hub's own), running no other agent or session
// (ranOff), and the worker run t names, if any (checkCommandWorker); and only
// as paneActions judges what runs there now (paneAllows).
func (s *Server) paneCommand(w http.ResponseWriter, r *http.Request, action string, t commandTarget, input json.RawMessage) {
	bad, away := false, false
	if action == "interrupt" || action == "close" {
		var extra map[string]json.RawMessage
		bad = json.Unmarshal(input, &extra) != nil
		if away = action == "close" && string(extra["archive"]) == "true"; away {
			delete(extra, "archive")
		}
		bad = bad || len(extra) > 0
	}
	var queue queueInput
	if action == "queue" {
		if json.Unmarshal(input, &queue) != nil {
			badCommand(w, "invalid queue input")
			return
		}
		if t.SID != "" && s.queueEdit(w, t, queue) {
			return
		}
	}
	if t.ID != "" && !bad {
		s.personalCommand(w, r, action, t, input, away)
		return
	}
	switch {
	case t.PaneID == "" || t.WorkspaceID == "" || (t.SID == "") != (t.Binding == "") || t.ID+t.Kind+t.Session+t.Via+t.Takeover != "":
		badCommand(w, "not a pane's target")
		return
	case bad:
		badCommand(w, action+" takes no such input")
		return
	}
	if s.samples.stale(t.Machine) {
		unavailableCommand(w)
		return
	}
	p, err := s.livePane(r.Context(), t, action)
	switch {
	case isHerdrNotFoundErr(err):
		rejectCommand(w)
		return
	case err != nil:
		fail(w, err)
		return
	}
	e, ok := s.boundAs(t) // after herdr answered: a list may have moved the pane on meanwhile
	if !ok || p.terminal != t.TerminalID || p.workspace != t.WorkspaceID || e != nil && s.ranOff(t.PaneID, p, e) {
		rejectCommand(w)
		return
	}
	current, ok := s.checkCommandWorker(t, action)
	if !ok {
		rejectCommand(w)
		return
	}
	if !s.paneAllows(action, t, e, p) {
		unavailableCommand(w)
		return
	}
	prompt := func(input json.RawMessage) {
		s.commandOnMachine(w, r, "POST /api/agents/{target}/prompt", t.PaneID, input, func(w http.ResponseWriter, r *http.Request) { s.prompt(w, r, current) })
	}
	switch action {
	case "prompt":
		prompt(input)
	case "queue":
		s.queueSendCommand(w, r, t, queue, prompt)
	case "text":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/text", t.PaneID, input, s.sendText)
	case "keys":
		var in struct{ Keys []string }
		if json.Unmarshal(input, &in) == nil && stopsRound(in.Keys) {
			s.pauseQueue(t.SID, "")
		}
		s.commandOnMachine(w, r, "POST /api/panes/{id}/keys", t.PaneID, input, s.sendKeys)
	case "interrupt":
		s.pauseQueue(t.SID, "")
		keeps := false
		if t.SID != "" {
			_, keeps = s.queueKeeper(r.Context(), t.PaneID)
		}
		if t.Machine == "" {
			s.stopTurn(w, r, t.PaneID, keeps)
			return
		}
		s.stopRemote(w, r, t.PaneID, keeps)
	case "send-now":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/send-now", t.PaneID, input, s.sendQueuedNow)
	case "withdraw":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/withdraw", t.PaneID, input, s.withdrawQueued)
	case "close":
		if away {
			var k sessionKey
			if e != nil {
				k = e.key()
				k[2] = cmp.Or(k[2], p.told)
			}
			s.closeArchived(w, r, t.WorkspaceID, k)
			s.samples.dirty()
			return
		}
		s.commandOnMachine(w, r, "POST /api/workspaces/{id}/close", t.WorkspaceID, input, s.closeWorkspace)
		s.samples.dirty() // no list begun before shows it gone: a command after asks its herdr
	case "fork":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/fork", t.PaneID, input, s.forkPane)
	case "side":
		s.startSideChat(w, r, t, input)
	case "model":
		s.changeModel(w, r, t, input)
		s.samples.dirty()
	case "rename":
		s.renamePane(w, r, t.PaneID, p.kind, cmp.Or(e.native, p.told), input)
	}
}

func unavailableCommand(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "action_unavailable", "error": "这个会话现在不能这样操作，刷新后再试"})
}

// boundAs is a copy of the binding t's pane has, nil for none; ok: t names
// its run: its sid and binding, none for a pane with none, and its terminal
// once known.
func (s *Server) boundAs(t commandTarget) (e *paneBinding, ok bool) {
	b := &s.bindings
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := b.m[t.PaneID]
	if cur == nil {
		return nil, t.SID == ""
	}
	c := *cur
	return &c, c.sid == t.SID && c.binding == t.Binding && (c.terminal == "" || c.terminal == t.TerminalID)
}

// livePane is what runs in a pane now, as its herdr tells.
type livePane struct {
	terminal, workspace string
	name, kind          string // its agent's
	agent               bool   // an agent runs there, or is starting (knownAgentPane)
	told                string // the session its agent tells, asked for a session's target unless typing into its terminal
}

// livePane asks t's pane's herdr, here or on its node, of that pane alone.
func (s *Server) livePane(ctx context.Context, t commandTarget, action string) (livePane, error) {
	var got struct {
		Pane struct {
			Pane
			Name *string `json:"name"`
		} `json:"pane"`
	}
	if err := s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": t.PaneID}, &got); err != nil {
		return livePane{}, err
	}
	g := got.Pane
	p := livePane{terminal: g.TerminalID, workspace: g.WorkspaceID, name: deref(g.Name), kind: deref(g.Agent), agent: g.Agent != nil}
	if !p.agent {
		p.kind, _, p.agent = s.knownAgentPane(t.PaneID)
	}
	if g.Agent == nil || t.SID == "" || action == "text" || action == "keys" {
		return p, nil
	}
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": t.PaneID}, &info); err != nil && !isHerdrNotFoundErr(err) {
		return p, err
	}
	if a := info.Agent; a.Session != nil {
		p.told = strings.TrimSpace(sessionID(a.Session.Kind, a.Session.Value))
	}
	if !wholeNative(canonicalSessionKind(p.kind), p.told) {
		p.told = ""
	}
	p.name = cmp.Or(deref(info.Agent.Name), p.name)
	return p, nil
}

// ranOff: pane, bound to e, runs another run than e's now, as the next fresh
// list would bind it (syncPaneLocked): another agent, or the session herdr or
// a Codex title tells is another than e's, or one e's pane left.
func (s *Server) ranOff(pane string, p livePane, e *paneBinding) bool {
	return p.kind != "" && canonicalSessionKind(p.kind) != e.kind ||
		p.told != "" && p.told != e.native && (e.native != "" || slices.Contains(e.left, p.told)) ||
		s.codexTitleOff(pane, e.native)
}

// paneAllows: paneActions, judged on what runs in t's pane now, allows action
// there. e is its binding, nil for none: a chat or fork goes to a session's
// agent only, never a terminal; a pane with none closes only as a shell or the
// Hub's own, never a session's agent taken for a shell.
func (s *Server) paneAllows(action string, t commandTarget, e *paneBinding, p livePane) bool {
	f := paneFacts{kind: p.kind, machine: t.Machine, agent: p.agent, readable: p.agent && s.readsTranscript(p.kind, t.Machine), stale: s.samples.stale(t.Machine), node: s.node,
		owned:  t.WorkerID != "" || p.name == routerName,
		system: isHubSystemPane(AgentView{Name: p.name, WorkspaceLabel: s.samples.label(t.WorkspaceID)})}
	if e != nil {
		f.session = cmp.Or(e.native, p.told)
	}
	if t.Machine == "" && (p.kind == "claude" || p.kind == "codex") {
		f.born, f.custom = s.herdr.Born(t.PaneID), s.isCustomCommandPane(t.PaneID)
		f.side = s.sideChatOrigin(p.kind, f.session, "") != nil
	}
	a := paneActions(f)
	switch {
	case a == nil:
		return false
	case action == "prompt" || action == "send-now" || action == "withdraw":
		return e != nil && a.Send == sendPrompt
	case action == "queue":
		return e != nil && a.Queue
	case action == "fork" || action == "side":
		return e != nil && a.Fork
	case action == "model":
		return e != nil && a.Model != ""
	case action == "rename":
		return e != nil && a.Rename
	case action == "interrupt":
		return a.Interrupt
	case action == "close":
		return a.Terminal && (e != nil || !p.agent || f.system)
	}
	return a.Terminal // text, keys
}

// kindOf is pane's agent kind as the last list of its machine showed it.
func (k *herdrSamples) kindOf(pane string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range k.by[machineOf(pane)].panes {
		if p.ID == pane {
			return deref(p.Agent)
		}
	}
	return ""
}

// label is workspace ws's label as the last list of its machine showed it.
func (k *herdrSamples) label(ws string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, w := range k.by[machineOf(ws)].ws {
		if w.ID == ws {
			return w.Label
		}
	}
	return ""
}
