package calico

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"
)

// The shared Codex server is an optional backend for local personal
// launches only. Never change how a plugin, wrapper, worker or node starts.
func (s *Server) nativePersonal(kind string, plugin *AgentPluginSpec) bool {
	if kind != "codex" || plugin != nil || s.native.ctx == nil || s.bindingsDB() == nil {
		return false
	}
	_, _, custom := s.effectiveEngineOverride(kind)
	return !custom
}

// Older history and sessions last seen in a pane require a fresh Herdr
// listing. A confirmed native run may reopen without it only if this Hub
// has no outstanding binding to a pane, including before its first poll.
func (s *Server) canResumeNative(id *launchSID, kind, thread string) bool {
	if kind != "codex" || id.sid == "" || id.placeholder {
		return false
	}
	for _, h := range s.endedSessions() {
		if h.CalicoBorn && h.LaunchBackend == kind && h.key() == newSessionKey(kind, thread, "") {
			var bound bool
			return s.bindingsDB().QueryRow("SELECT EXISTS(SELECT 1 FROM session_bindings WHERE sid=?)", id.sid).Scan(&bound) == nil && !bound
		}
	}
	return false
}

func (p personalRun) alreadyRunning() map[string]any {
	v := p.reply()
	v["code"], v["error"] = "session_live", "这个会话已经在运行"
	return v
}

// startPersonal lets an unavailable backend fall back before it accepts
// anything. After an open, including an ambiguous failure, never launch a
// second writer or retry the first prompt through a terminal.
func (s *Server) startPersonal(ctx context.Context, a agentRun, thread string, reply func(int, map[string]any), started func(string, bool) string) bool {
	if !a.born || a.id.sid == "" || (!a.fresh && thread == "") || !s.nativePersonal(a.canon, a.plugin) {
		return false
	}
	failed := func(code int, err error) {
		if a.fork == nil {
			reply(code, map[string]any{"error": err.Error()})
			return
		}
		aside := a.aside
		if aside == nil {
			aside = forkAsideMsg
		}
		reply(409, map[string]any{"code": "fork_unwritable", "error": aside(err), "history_id": s.putForkAside("", "", a.fork), "session": a.fork.Session})
	}
	if thread != "" {
		if a.id.placeholder {
			return false
		}
		if pane, _ := s.sessionWriter(a.id.sid, ""); pane != "" {
			if a.fork != nil {
				failed(409, errForkHeld)
			} else {
				reply(409, map[string]any{"code": "session_live", "pane_id": pane, "error": "这个会话已经在运行"})
			}
			return true
		}
		if s.externalCodexWriter(ctx, thread) {
			failed(409, errors.New("这个会话已在其他客户端打开，未重新启动"))
			return true
		}
	}
	p := personalRun{Kind: a.canon, Name: a.name, Label: a.label, Cwd: a.cwd, Model: a.launch.model, Effort: a.launch.effort, Permission: a.perm, Created: time.Now(), Status: workerStatusIdle}
	if p.Label == p.Name {
		p.Label = ""
	}
	if thread == "" {
		p.TitleOnSend = a.fresh && a.userPrompt && a.fork == nil && p.Label == ""
	} else {
		for _, e := range s.endedSessions() {
			if e.key() == newSessionKey(p.Kind, thread, "") {
				// The history page sends its displayed title back as the label.
				p.Label = cmp.Or(p.Label, e.Title)
				p.TitleOnSend = e.TitleOnSend && e.LaunchBackend == p.Kind && a.userPrompt && a.fork == nil && p.Label == e.Title
				break
			}
		}
		if p.Label == "" {
			if path, _ := s.findTranscriptByExplicitID(p.Kind, thread); path != "" {
				p.Label = sideChatTitle(codexRolloutMetaFull(path, nil).firstPrompt)
			}
		}
	}
	if p.Label == "" {
		p.Label = sideChatTitle(a.prompt)
	}
	var err error
	opts := p.options()
	opts.draft = a.draft
	p.Session, err = s.openNativeCodex(ctx, thread, opts)
	if errors.Is(err, errNativeUnavailable) {
		return false
	}
	if err == nil {
		if p.Session == "" || thread != "" && p.Session != thread {
			err = errors.New("Codex 返回了另一个会话，已取消发送")
		} else {
			defaults := s.nativeCodexDefaults(p.Session)
			p.Model, p.Effort = cmp.Or(p.Model, defaults.Model), cmp.Or(p.Effort, defaults.Effort)
			p.DisplayPermission = defaults.Permission
			err = s.registerPersonal(a.id, &p)
		}
		if err != nil && p.Session != "" {
			_ = s.releaseNativeCodex(ctx, p.Session)
		}
	}
	if err != nil {
		failed(502, err)
		return true
	}
	s.activateNativeCodex(p.Session)
	if thread != "" {
		s.forgetSession(p.Kind, "", thread)
	}
	v, code := p.reply(), 200
	var warnings []string
	sent := false
	if task := strings.TrimSpace(a.prompt); task != "" {
		asked := time.Now()
		err = s.nativeCodexDriver(&p).Send(ctx, task)
		opSent(ctx, err)
		sent = err == nil
		if sent {
			s.seen.noteSent(personalID(p.SID), asked)
		} else {
			warnings = append(warnings, "已启动，但第一个任务发送失败："+err.Error())
		}
		v["sent"] = sent
	}
	if started != nil {
		if warn := started("", sent); warn != "" {
			warnings = append(warnings, warn)
		}
	}
	if len(warnings) > 0 {
		v["warning"], code = strings.Join(warnings, "；"), 202
	}
	s.wakeState()
	reply(code, v)
	return true
}

// A folder match is a discovery hint, never proof that the local CLI owns
// this thread. A standalone writer holds the lock outside the shared daemon.
// The daemon itself refuses a live turn when the new subscription opens.
func (s *Server) externalCodexWriter(ctx context.Context, thread string) bool {
	if s.codexThreadLocked(thread) {
		loaded, err := s.codexLoadedNow(ctx)
		if err != nil || !loaded[thread] {
			return true
		}
	}
	for _, e := range s.externalSessions() {
		if e.Kind == "codex" && e.Session == thread && e.Live && !e.guessed && !s.checkDesktopLock(e) {
			return true
		}
	}
	return false
}
