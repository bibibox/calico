package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// launchCommand runs the session commands that start one: launch, a fresh
// session (a shell too) as POST /api/agents takes it, no args and only the
// picks launchActionsOf allows; resume and resume-send, an ended session of
// this Hub's history reopened as its actions (endedActions) say, by the args,
// cwd and kind its record has. Only resume-send may override the record's
// settings. Both start through launchAgent, here or on the node
// (commandOnMachine), its own guards and replies as they were.
func (s *Server) launchCommand(w http.ResponseWriter, r *http.Request, action string, t commandTarget, input json.RawMessage) {
	switch action {
	case "launch":
		s.launchNew(w, r, t, input)
	case "resume", "resume-send":
		s.resumeEnded(w, r, action == "resume-send", t, input)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown command"})
	}
}

func (s *Server) launchNew(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
	var in struct {
		Kind, Machine, Model, Effort, Permission string
		Args                                     []string
	}
	if json.Unmarshal(input, &in) != nil || t != (commandTarget{Machine: t.Machine}) || in.Machine != t.Machine || len(in.Args) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "新建会话的参数无效"})
		return
	}
	if in.Kind == "shell" {
		if in.Model+in.Effort+in.Permission != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "终端不支持所选的设置"})
			return
		}
	} else {
		var mc *Machine
		if t.Machine != "" {
			var err error
			if mc, err = s.herdr.machine(t.Machine); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "machine_offline", "machine": t.Machine, "error": "所选电脑不在线"})
				return
			}
		}
		canon, _, a, ok := s.launchKind(in.Kind, mc)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported agent kind"})
			return
		}
		if why := launchSettingsErr(canon, a, in.Model, in.Effort, in.Permission); why != "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": why})
			return
		}
	}
	s.commandOnMachine(w, r, "POST /api/agents", "", input, s.launchAgent)
}

// resumeEnded reopens the ended session t names. Only a session its actions
// reopen starts, and with a first message only where they send it, typed in
// once its pane is seen to run it (resumedOn); one a pane runs now
// (sessionWriter) answers that pane, its message not sent.
func (s *Server) resumeEnded(w http.ResponseWriter, r *http.Request, send bool, t commandTarget, input json.RawMessage) {
	var in struct {
		Label, Prompt             string
		Early                     bool
		Model, Effort, Permission *string // omitted keeps the record's value; "" requests the default
	}
	if json.Unmarshal(input, &in) != nil || send == (strings.TrimSpace(in.Prompt) == "") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "继续会话的消息无效"})
		return
	}
	h := s.endedTarget(t)
	if h == nil {
		rejectCommand(w)
		return
	}
	a := h.Actions
	if a == nil || a.Resume == nil || send && a.Send != sendResume {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "action_unavailable", "error": "这个会话现在不能从这里继续"})
		return
	}
	permission := ""
	if in.Permission != nil {
		permission = *in.Permission
	} else if send && h.Perm != nil && !h.PermissionInferred {
		permission = *h.Perm
	}
	if send && permission == codexCustom && h.Perm != nil && *h.Perm == codexCustom {
		permission = "" // Codex owns this profile; never translate it to a broader preset
	}
	picked := in.Model != nil || in.Effort != nil || permission != ""
	if picked {
		if !send || a.ResumeSettings == nil {
			badCommand(w, "这个会话不能在恢复时更改设置")
			return
		}
		if in.Model != nil {
			h.Model = *in.Model
		}
		if in.Effort != nil {
			h.Effort = *in.Effort
		}
		if why := launchSettingsErr(canonicalSessionKind(h.Kind), a.ResumeSettings, h.Model, h.Effort, permission); why != "" {
			badCommand(w, why)
			return
		}
	}
	if p := s.personalByID(personalID(h.SID)); p != nil {
		writeJSON(w, 409, p.alreadyRunning())
		return
	}
	if pane, binding := s.sessionWriter(h.SID, ""); pane != "" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "session_live", "pane_id": pane, "sid": h.SID, "binding": binding, "error": "这个会话已经在运行"})
		return
	}
	body, _ := json.Marshal(map[string]any{"kind": h.Kind, "machine": h.Machine, "cwd": h.Cwd, "label": cmp.Or(in.Label, h.Label),
		"args": a.Resume, "model": h.Model, "effort": h.Effort, "permission": permission, "prompt": in.Prompt, "early": in.Early && a.Early})
	if send {
		r = r.WithContext(context.WithValue(r.Context(), resumeSendKey{}, resumeSend{session: h.Session, picked: picked}))
	}
	s.commandOnMachine(w, r, "POST /api/agents", "", body, s.launchAgent)
}

// resumeSendKey carries, to launchAgent, the session resume-send reopens:
// its first message goes in only once resumedOn sees the pane run it.
type resumeSendKey struct{}

type resumeSend struct {
	session string
	picked  bool
	daemon  bool // a remote Codex resume applies the picks through its daemon
}

// resumedOn waits, until until, for pane, reopened with a first message, to
// be seen running native by what runs there now: herdr's agent_session, the
// thread a Codex title confirms, its agent process's own argv
// (launchedSession); never by what its launch recorded. One naming another
// session stops it; the pane must still be the run id attached, no other
// pane writing id's sid. "" then; else why the message stays out, never sent
// later.
func (s *Server) resumedOn(ctx context.Context, kind, pane, native string, id *launchSID, until time.Time) string {
	id.attach(pane)
	for {
		var info struct {
			Agent agentDetail `json:"agent"`
		}
		told := ""
		if s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) == nil && info.Agent.Session != nil {
			told = sessionID(info.Agent.Session.Kind, info.Agent.Session.Value)
		}
		title, _ := s.codexTitleFor(pane)
		argv := s.launchedSession(kind, pane)
		switch {
		case !s.writesAlone(id, pane):
			return "这个会话已不在这个窗口里运行"
		case told != "" && told != native, argv != "" && argv != native, s.codexTitleOff(pane, native):
			return "窗口里运行的是另一个会话"
		case told == native, title.id == native, argv == native:
			return ""
		case !time.Now().Before(until):
			return "没能确认窗口里运行的是这个会话"
		}
		select {
		case <-ctx.Done():
			return "没能确认窗口里运行的是这个会话"
		case <-time.After(forkCheckEvery):
		}
	}
}

// writesAlone: pane still runs id's sid under the binding id attached, and no
// other pane runs that sid now (sessionWriter).
func (s *Server) writesAlone(id *launchSID, pane string) bool {
	b := &s.bindings
	b.mu.Lock()
	e := b.m[pane]
	mine := id.sid != "" && e != nil && e.sid == id.sid && e.binding == id.binding
	b.mu.Unlock()
	other, _ := s.sessionWriter(id.sid, pane)
	return mine && other == ""
}

// endedTarget is the ended session t names as this Hub's history lists it
// now (endedViews: its sid and actions), or nil when t names it otherwise,
// field for field, or names more.
func (s *Server) endedTarget(t commandTarget) *Ended {
	list := s.endedSessions()
	i := slices.IndexFunc(list, func(e *Ended) bool { return e.ID == t.ID })
	if t.ID == "" || i < 0 {
		return nil
	}
	h := s.endedViews(list[i : i+1])[0]
	if t != (commandTarget{ID: h.ID, SID: h.SID, Machine: h.Machine, Kind: h.Kind, Session: h.Session}) {
		return nil
	}
	return h
}

// restingEnded is the ended session t names, to change as its actions allow
// while nothing here runs it; else nil, the refusal answered.
func (s *Server) restingEnded(w http.ResponseWriter, t commandTarget, allow func(*sessionActions) bool) *Ended {
	h := s.endedTarget(t)
	if h == nil {
		rejectCommand(w)
		return nil
	}
	if h.Actions == nil || !allow(h.Actions) {
		unavailableCommand(w)
		return nil
	}
	if pane, _ := s.sessionWriter(h.SID, ""); pane != "" || s.personalByID(personalID(h.SID)) != nil {
		rejectCommand(w)
		return nil
	}
	return h
}

// sessionWriter is a pane but exceptPane on record sid now, and its binding:
// one its agent is listed in, or a launch (a takeover's, an early one's)
// attached before any list shows its agent, not missed since; "" for none.
func (s *Server) sessionWriter(sid, exceptPane string) (pane, binding string) {
	if sid == "" {
		return "", ""
	}
	b := &s.bindings
	b.mu.Lock()
	defer b.mu.Unlock()
	for p, e := range b.m {
		if p != exceptPane && e.sid == sid && e.missAt.IsZero() {
			return p, e.binding
		}
	}
	return "", ""
}

// launchKind resolves kind (an alias too) as a launch on mc (nil: this
// computer) takes it: canonical, a local standalone plugin's spec, a node's
// own plugin by its id; and what starting it takes (launchActionsOf).
func (s *Server) launchKind(kind string, mc *Machine) (canon string, plugin *AgentPluginSpec, a *launchActions, ok bool) {
	q := strings.ToLower(strings.TrimSpace(kind))
	if mc == nil {
		canon, plugin, ok = s.canonicalAgentKind(q)
	} else if canon, ok = kinds[q]; !ok && slices.Contains(mc.PluginAgents, q) {
		canon, ok = q, true
	}
	if !ok {
		return "", nil, nil, false
	}
	return canon, plugin, launchActionsOf(canon, plugin, mc == nil, mc == nil || mc.LaunchPerm), true
}

// launchSettingsErr says why a launch a judges can't start with model, effort
// and permission, or "". A running session's settings never change here.
// launchSettingsErr says why picks a launch's actions a don't take, "" when
// they all do. A built-in kind's model may set its own effort (a Cursor model
// with effort=…, an Agy suffixed one): an effort picked as well is refused,
// not dropped.
func launchSettingsErr(kind string, a *launchActions, model, effort, permission string) string {
	ownEffort := kinds[kind] != "" && !strings.EqualFold(strings.TrimSpace(effort), "default") && effectiveEffort(kind, model, effort) == ""
	switch {
	case model != "" && !a.Model, effort != "" && (!a.Effort || ownEffort):
		return "这个 Agent 不支持所选的模型或思考深度"
	case permission != "" && !slices.Contains(a.Permissions, permission):
		return "这个 Agent 不支持所选的权限模式"
	}
	return ""
}
