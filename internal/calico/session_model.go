package calico

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"
)

// changeModel is the page's model command {model, effort, permission, early, live}:
// the personal session here in t's pane (forkSource) goes on under another
// model and thinking effort, "" the agent's own default, and in another
// permission mode (launchPermissions), "" the one it was started in; a side
// chat's stays (sideChatArgs). A Codex the shared daemon runs takes them from
// its next turn on (thread/settings/update), "" as it has it.
// Claude Code, whose own /model would also set the default of every new
// session, and a Codex run on its own are reopened with them (reopenWith);
// live, a Claude Code goes to permission alone as it runs (cyclePerm).
func (s *Server) changeModel(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
	var in struct {
		Model, Effort, Permission string
		Early, Live               bool
	}
	if json.Unmarshal(input, &in) != nil || !launchModelOK(in.Model, in.Effort) {
		badCommand(w, "invalid model or effort")
		return
	}
	src, err := s.forkSource(r.Context(), t.PaneID)
	if err != nil {
		refuseModel(w, err.Error())
		return
	}
	if _, ok := launchPermissionArgs(src.kind, in.Permission); !ok || in.Permission != "" && s.sideChatOrigin(src.kind, src.session, "") != nil {
		badCommand(w, "unsupported permission mode")
		return
	}
	if in.Live && (src.kind != "claude" || in.Permission == "") {
		badCommand(w, "only a permission mode of Claude Code changes live")
		return
	}
	switch {
	case in.Live:
		if err := s.cyclePerm(r.Context(), t.PaneID, in.Permission); err != nil {
			code := ""
			if err == errPermRestart {
				code = "perm_restart"
			}
			writeJSON(w, http.StatusConflict, map[string]any{"code": code, "error": err.Error()})
			return
		}
		s.herdr.RememberPerm(t.PaneID, in.Permission)
		writeJSON(w, 200, map[string]any{"ok": true})
	case src.kind == "codex" && s.onCodexDaemon(t.PaneID, src.session):
		if err := s.setCodexRun(r.Context(), src, in.Model, in.Effort, in.Permission); err != nil {
			fail(w, err)
			return
		}
		var was [2]string
		if src.run != nil {
			was = *src.run
		}
		s.herdr.RememberRun(t.PaneID, cmp.Or(in.Model, was[0]), cmp.Or(in.Effort, was[1]))
		s.herdr.RememberPerm(t.PaneID, cmp.Or(in.Permission, s.herdr.Perm(t.PaneID)))
		writeJSON(w, 200, map[string]any{"ok": true})
	case src.kind == "codex" && s.codexSessionUnsure(t.PaneID, src.session):
		refuseModel(w, "有别的 Codex 会话和它同名，确认不了这个窗口里是哪一个；先给它改个名再换")
	default:
		s.reopenWith(w, r, t, src, in.Model, in.Effort, cmp.Or(in.Permission, s.herdr.Perm(t.PaneID)), in.Early)
	}
}

func refuseModel(w http.ResponseWriter, why string) {
	writeJSON(w, http.StatusConflict, map[string]any{"error": why})
}

// onCodexDaemon: pane's Codex runs session in the shared daemon, as its title
// confirms or, till then, its launch there to resume it and nothing in its
// title against that. Reopening it would wait for a thread the daemon keeps.
func (s *Server) onCodexDaemon(pane, session string) bool {
	p, ok := s.codexTitleFor(pane)
	return ok && session != "" && (p.id == session ||
		p.daemon && p.id == "" && strings.HasPrefix(session, p.prefix) && s.boundSessionFor("codex", pane) == session)
}

// setCodexRun has the shared daemon run src's thread with model, effort and
// perm from its next turn on, each "" left as it is.
func (s *Server) setCodexRun(ctx context.Context, src *forkSrc, model, effort, perm string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := dialCodex(ctx, s.codexDaemonSock())
	if err != nil {
		return err
	}
	defer c.close()
	return c.setRun(src.session, src.cwd, model, effort, perm)
}

func (c *codexRPC) setRun(thread, cwd, model, effort, perm string) error {
	params := map[string]any{"threadId": thread}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	if perm != "" {
		set, err := codexPermParams(c, cwd, perm)
		if err != nil {
			return err
		}
		maps.Copy(params, set)
	}
	return c.call("thread/settings/update", params, nil)
}

// reopenWith ends src's run in t's pane and reopens the same conversation with
// model and effort in a new pane (launchAgent, which answers), in permission
// mode perm. It must be at rest, alone in its workspace, with nothing typed in
// its terminal. It is in history before its pane closes, and there again to go
// on from (history_id) should the old run linger or the new one not start.
func (s *Server) reopenWith(w http.ResponseWriter, r *http.Request, t commandTarget, src *forkSrc, model, effort, perm string, early bool) {
	ctx := r.Context()
	release, ok := s.holdPane(t.PaneID, true)
	if !ok {
		refuseModel(w, "有消息正在发给这个会话，稍后再换")
		return
	}
	defer release()
	panes, err := s.herdr.PanesOnMachine(ctx, "")
	if err != nil {
		fail(w, err)
		return
	}
	inWS, rest := 0, false
	for _, p := range panes {
		if p.WorkspaceID == t.WorkspaceID {
			inWS++
		}
		if p.ID == t.PaneID {
			rest = p.AgentStatus == workerStatusIdle || p.AgentStatus == workerStatusDone || p.AgentStatus == workerStatusError
		}
	}
	switch typed, err := s.paneInput(ctx, t.PaneID); {
	case !rest:
		refuseModel(w, "这一轮还没结束，结束后再换")
		return
	case inWS != 1:
		refuseModel(w, "这个会话的窗口里还开着别的终端，先关掉它们再换")
		return
	case err != nil:
		refuseModel(w, "终端没有停在输入框上（开着对话框或面板，或读不到屏幕），处理后再换")
		return
	case typed != "":
		refuseModel(w, "终端输入框里还有没发送的文字：「"+clip(typed, 200)+"」，先发送或清空它再换")
		return
	}
	e := &Ended{Kind: src.kind, Cwd: src.cwd, Title: src.title, Reason: "model", CalicoBorn: true, Session: src.session, Ended: time.Now()}
	if src.run != nil {
		e.Model, e.Effort = src.run[0], src.run[1]
	}
	ctx = context.WithoutCancel(ctx) // once its pane closes it finishes, even if the page goes
	if err := s.closeToHistory(ctx, t.PaneID, t.WorkspaceID, e, func() bool { return r.Context().Err() == nil }); err != nil {
		if !errors.Is(err, errCloseOff) {
			fail(w, err)
		}
		return
	}
	s.detachSession(t.PaneID, t.SID, t.Binding) // closed: it writes the session no more
	if !s.runGone(src) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "原来的进程还没退出，先不重开。" + inHistory, "history_id": e.ID})
		return
	}
	body, _ := json.Marshal(map[string]any{"kind": src.kind, "cwd": src.cwd, "args": resumeArgs(src.kind, src.session),
		"model": model, "effort": effort, "early": early})
	r = r.Clone(context.WithValue(ctx, reopeningKey{}, &reopening{perm, e}))
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	s.launchAgent(w, r)
}

const inHistory = "会话在历史记录里，可以从那里继续"

// reopening is what reopenWith has launchAgent keep: the permission mode, and
// the history entry it goes back to unless it is seen running (reopenAsideMsg).
type reopening struct {
	perm  string
	entry *Ended
}

type reopeningKey struct{}

func reopenAsideMsg(why error) string {
	return strings.ReplaceAll(why.Error(), "分叉出的会话", "这个会话") + "。" + inHistory
}

var runGoneWait = 10 * time.Second

// runGone waits a moment for src's run to be gone once its pane closed: two at
// once would write one log.
func (s *Server) runGone(src *forkSrc) bool {
	for end := time.Now().Add(runGoneWait); ; time.Sleep(200 * time.Millisecond) {
		held := src.kind == "codex" && s.codexThreadLocked(src.session)
		for _, reg := range s.claudeRegs() {
			held = held || src.kind == "claude" && reg.SessionID == src.session
		}
		if !held || time.Now().After(end) {
			return !held
		}
	}
}
