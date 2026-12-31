package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A command names a specific run, even though the address of its chat and
// its sid survive a restart. Never route keys or terminal text to a thread.
func (s *Server) personalCommand(w http.ResponseWriter, r *http.Request, action string, t commandTarget, input json.RawMessage, archive bool) {
	if t.SID == "" || t.Binding == "" || t != (commandTarget{ID: personalID(t.SID), SID: t.SID, Binding: t.Binding}) {
		badCommand(w, "not a personal session's target")
		return
	}
	p := s.personalByID(t.ID)
	if p == nil || p.Binding != t.Binding {
		rejectCommand(w)
		return
	}
	prompt := func(input json.RawMessage) {
		s.commandOnMachine(w, r, "POST /api/agents/{target}/prompt", t.ID, input, s.promptAgent)
	}
	switch action {
	case "prompt":
		prompt(input)
	case "queue":
		var in queueInput
		if json.Unmarshal(input, &in) != nil {
			badCommand(w, "invalid queue input")
			return
		}
		s.queueSendCommand(w, r, t, in, prompt)
	case "interrupt":
		s.pauseQueue(t.SID, "")
		s.stopTurn(w, r, t.ID, true)
	case "send-now":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/send-now", t.ID, input, s.sendQueuedNow)
	case "fork":
		s.commandOnMachine(w, r, "POST /api/panes/{id}/fork", t.ID, input, s.forkPane)
	case "side":
		s.startSideChat(w, r, t, input)
	case "rename":
		if s.sideChatOrigin(p.Kind, p.Session, "") != nil {
			unavailableCommand(w)
			return
		}
		s.renamePersonal(w, r, *p, input)
	case "model":
		var in struct {
			Model, Effort, Permission string
			Live                      bool
		}
		if json.Unmarshal(input, &in) != nil || !launchModelOK(in.Model, in.Effort) || in.Live {
			badCommand(w, "invalid model or effort")
			return
		}
		if _, ok := launchPermissionArgs(p.Kind, in.Permission); !ok || in.Permission != "" && s.sideChatOrigin(p.Kind, p.Session, "") != nil {
			badCommand(w, "unsupported permission mode")
			return
		}
		opt := nativeCodexOptions{Cwd: p.Cwd, Model: in.Model, Effort: in.Effort, Permission: in.Permission}
		if err := s.setNativeCodex(r.Context(), p.Session, opt); err != nil {
			refuseModel(w, err.Error())
			return
		}
		if err := s.updatePersonal(*p, func(v *personalRun) {
			v.Model, v.Effort, v.Permission = cmp.Or(in.Model, v.Model), cmp.Or(in.Effort, v.Effort), cmp.Or(in.Permission, v.Permission)
		}); err != nil {
			fail(w, err)
			return
		}
		s.wakeState()
		writeJSON(w, 200, map[string]any{"ok": true})
	case "close":
		if err := s.closePersonal(r.Context(), *p, nil, archive); err != nil {
			if errors.Is(err, errNativeBackgroundRunning) {
				writeJSON(w, http.StatusConflict, map[string]any{"code": "background_running", "error": "请先在当前会话里让 Codex 停止后台任务，再关闭会话。"})
				return
			}
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		unavailableCommand(w)
	}
}

// closePersonal and the caller's sid lock cover both explicit close and a
// duty clock. The clock must still be the one we saw. A failed unsubscribe
// leaves the run and its binding intact, with no duplicate history entry.
func (s *Server) closePersonal(ctx context.Context, p personalRun, off *time.Time, archive bool) error {
	id := personalID(p.SID)
	done, ok := s.holdPane(id, true)
	if !ok {
		return errCloseOff
	}
	defer done()
	if p.Status == workerStatusWorking || p.Status == workerStatusBlocked || len(s.nativeCodexQuestions(id)) != 0 || s.agentAskOf(id) != nil {
		return errors.New("会话仍在工作，请先停止再关闭")
	}
	e := &Ended{Kind: p.Kind, LaunchBackend: p.Kind, Cwd: p.Cwd, Name: p.Name, Title: s.personalTitle(p), Model: p.Model, Effort: p.Effort,
		Session: p.Session, CalicoBorn: true, Ended: time.Now()}
	e.TitleOnSend = p.TitleOnSend && e.Title == p.options().Name
	if off != nil {
		s.seen.pinMu.Lock()
		defer s.seen.pinMu.Unlock()
		if slices.Contains(s.seen.sessionPins(), e.key()) || !s.seen.offForGood(id, *off, s.dutyNow()) {
			return errCloseOff
		}
		e.PermissionInferred = p.Permission == ""
		e.Ended, e.Reason, e.Perm = *off, "off_duty", offDutyPerm(p.Kind, s.personalPermission(p))
	}
	if err := s.record(e, true); err != nil {
		return err
	}
	err := errCloseOff
	if current := s.personalByID(id); current != nil && *current == p && (off == nil || s.seen.offForGood(id, *off, s.dutyNow())) {
		err = s.releaseNativeCodex(ctx, p.Session)
	}
	if err == nil {
		err = s.updatePersonal(p, nil)
	}
	if err != nil {
		s.forgetSession(p.Kind, "", p.Session)
		return err
	}
	defer s.wakeState()
	if archive {
		a := archivedSession{SessionRef: SessionRef{Kind: p.Kind, Session: p.Session, Cwd: p.Cwd, Title: e.Title}, at: time.Now().Add(archiveGrace).UnixMilli()}
		if err := archiveSession(s.sup.db, a); err != nil {
			return err
		}
		return s.setSessionPin(e.key(), false)
	}
	return nil
}

func (s *Server) releasePersonal(ctx context.Context, a AgentView) bool {
	unlock, err := s.commands.lock(ctx, []string{"sid " + a.SID})
	if err != nil {
		return false
	}
	defer unlock()
	p := s.personalByID(a.ID)
	return p != nil && p.Binding == a.Binding && a.Updated != nil && s.closePersonal(ctx, *p, a.Updated, false) == nil
}

// Peer hubs use the authenticated machine routes. Scope those writes to the
// same binding and command lock as local commands, without accepting
// cross-origin calls on the Hub's own /api/session route.
func (s *Server) personalRoute(action string, pane http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := cmp.Or(r.PathValue("target"), r.PathValue("id"))
		sid, isPersonal := strings.CutPrefix(id, "local-")
		if !isPersonal || len(sid) != 16 {
			if pane == nil {
				http.NotFound(w, r)
			} else {
				pane(w, r)
			}
			return
		}
		var input json.RawMessage
		if !decode(w, r, &input) {
			return
		}
		t := commandTarget{ID: id, SID: sid, Binding: r.URL.Query().Get("binding")}
		unlock, err := s.commands.lock(r.Context(), t.lockKeys())
		if err != nil {
			return
		}
		defer unlock()
		s.paneCommand(w, r, action, t, input)
	}
}
