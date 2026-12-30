package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Forking a personal Codex / Claude Code session this Hub started (Herdr.born)
// at a message of its chat view. A turn's final reply keeps the conversation
// up to that reply; a question of the human's keeps what came before it (the
// web then puts the question in the new pane's draft, never sends it). Both
// are native: Codex forks its thread (thread/fork) in the shared daemon, else
// a short-lived stdio app-server, and confirms the new thread's last turn the
// same way (thread/turns/list); Claude Code gets a new session log holding
// the source's own entries along the branch to the cut (what the Agent SDK's
// forkSession does).
// The web names the message by its turn id ("turn-<offset of the user line>")
// and text; the cut is found in the source log itself, and a point that
// cannot be placed exactly is refused, never moved.

// ForkOrigin is the session a forked one came from.
type ForkOrigin struct {
	Kind    string    `json:"kind"`
	Session string    `json:"session"`
	Cwd     string    `json:"cwd,omitempty"`
	Title   string    `json:"title,omitempty"`
	Name    string    `json:"name,omitempty"` // the fork was given (forkSession); "" a fresh one, named as any new session
	At      time.Time `json:"at"`
	Side    string    `json:"side,omitempty"`  // a side chat (session_side.go): the question it opened with
	Start   int64     `json:"start,omitempty"` // and where its own part starts in its log (sideChatStart)
}

const maxForkOrigins = 500

// forkOrigins: by "kind:session" of the fork, persisted; a fresh Codex fork
// waits by pane until Codex names its session.
var forkOrigins = struct {
	sync.Mutex
	bySession map[string]*ForkOrigin
	byPane    map[string]pendingFork
	naming    map[string]bool // names of forks being made (forkName)
	loaded    bool
}{naming: map[string]bool{}}

type pendingFork struct {
	origin *ForkOrigin
	born   time.Time // the pane's launch it belongs to (Herdr.BornAt)
}

type forkSrc struct {
	kind, cwd, path, session, title, status string
	run                                     *[2]string
}

type forkPoint struct {
	turn  string // Codex: the native turn to fork before (a question) or after (a reply)
	tail  string // Codex: the last native turn the fork keeps
	upTo  string // Claude: uuid of the last entry kept
	fresh bool   // nothing before the point: a new empty session
	last  bool   // a reply that ends the log's last turn
}

type claudeForkEntry struct {
	off     int64
	n       int
	typ     string
	parent  string
	msg     string // assistant: message.id, shared by one response's parallel tool calls
	src     string // tool result: sourceToolAssistantUUID, the call's assistant entry
	logical string // a compact boundary's link to what came before it
}

var (
	errForkGone    = errors.New("找不到这条消息了，刷新后再试")
	errForkChanged = errors.New("这条消息和会话记录对不上了，刷新后再试")
	errForkSession = errors.New("这个窗格已经换了会话，刷新后再试")
	errForkQueued  = errors.New("这条消息是在回复进行中插入的，没法在它这里精确分叉")
	errForkNoReply = errors.New("这一轮没有最终回复，没法从这里分叉")
	errForkRunning = errors.New("这一轮还没结束，结束后再分叉")
	errForkTools   = errors.New("这段记录里的工具调用不完整，没法精确分叉")
	errForkBroken  = errors.New("这段会话记录的前后链接不完整，没法精确分叉")
	errForkMade    = errors.New("Codex 分叉出的会话和原会话对不上")
)

func isForkUUID(s string) bool { return len(s) == 36 && uuidRe.MatchString(s) }

func forkTurnOffset(id string) (int64, bool) {
	rest, ok := strings.CutPrefix(id, "turn-")
	n, err := strconv.ParseInt(rest, 10, 64)
	return n, ok && err == nil && n >= 0
}

func forkUnder(p, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

type forkRequest struct {
	TurnID  string `json:"turn_id"`
	Msg     string `json:"msg"`     // user: up to just before it; assistant: up to its turn's final reply
	Text    string `json:"text"`    // the message as the chat view shows it
	Session string `json:"session"` // the session the chat view showed it in
	Early   bool   `json:"early"`   // the pane first, as launchAgent's
}

// A history fork only launches the branch. Resolve the source from the same
// history record as resume, under the session command lock shared with it.
func (s *Server) forkHistory(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
	h := s.endedTarget(t)
	if h == nil {
		rejectCommand(w)
		return
	}
	if h.Actions == nil || !h.Actions.Fork {
		unavailableCommand(w)
		return
	}
	if pane, _ := s.sessionWriter(h.SID, ""); pane != "" || s.personalByID(personalID(h.SID)) != nil {
		rejectCommand(w)
		return
	}
	var body forkRequest
	if json.Unmarshal(input, &body) != nil {
		badCommand(w, "bad fork request")
		return
	}
	s.forkMessage(w, r, body, h)
}

// forkPane: POST /api/panes/{id}/fork {turn_id, msg: user|assistant, text, session, early}.
func (s *Server) forkPane(w http.ResponseWriter, r *http.Request) {
	var body forkRequest
	if decode(w, r, &body) {
		s.forkMessage(w, r, body, nil)
	}
}

func (s *Server) forkMessage(w http.ResponseWriter, r *http.Request, body forkRequest, h *Ended) {
	at, ok := forkTurnOffset(body.TurnID)
	if !ok || (body.Msg != "user" && body.Msg != "assistant") {
		writeJSON(w, 400, map[string]any{"error": "bad fork point"})
		return
	}
	var src *forkSrc
	var err error
	if h == nil {
		src, err = s.forkSource(r.Context(), r.PathValue("id"))
	} else {
		path, format, e := s.historyTranscript(h.Kind, h.Session, h.Cwd)
		if e != nil {
			writeHistoryErr(w, e)
			return
		}
		src = &forkSrc{kind: h.Kind, cwd: h.Cwd, path: path, run: &[2]string{h.Model, h.Effort}}
		if format != h.Kind || !s.validForkLog(src) || src.session != h.Session {
			rejectCommand(w)
			return
		}
		src.goesBy(firstNonEmpty(h.Title, h.Label))
	}
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if body.Session == "" || body.Session != src.session {
		writeJSON(w, 409, map[string]any{"error": errForkSession.Error()})
		return
	}
	base := r.Context()
	if body.Early {
		base = context.WithoutCancel(base)
	}
	ctx, cancel := context.WithTimeout(base, 90*time.Second)
	defer cancel()
	reply := func(code int, v map[string]any) { writeJSON(w, code, v) } // early once the branch has its sid, before any pane
	newID, origin, err := s.forkSession(ctx, src, &forkCut{at, body.Msg == "user", body.Text}, "", "")
	fresh := newID == ""
	var model, effort string
	if src.run != nil {
		model, effort = src.run[0], src.run[1]
	}
	// A branch made but not opened (no pane came, or the one that did doesn't
	// run and write it) goes to history with its origin and draft: never forked again.
	aside := func(code int, pane, ws string, why error) {
		branch := &Ended{Kind: src.kind, Cwd: src.cwd, Title: origin.Name, Model: model, Effort: effort, Session: newID}
		if body.Msg == "user" {
			branch.Draft = body.Text
		}
		log.Printf("fork %s %s at %s: %s not opened: %v", src.kind, src.session, body.TurnID, newID, why)
		reply(code, map[string]any{"error": forkAsideMsg(why), "session": newID, "history_id": s.putForkAside(pane, ws, branch)})
	}
	if err != nil {
		if newID != "" {
			aside(409, "", "", err)
			return
		}
		reply(409, map[string]any{"error": err.Error()})
		return
	}
	var args []string
	switch {
	case !fresh:
		args = resumeArgs(src.kind, newID)
	case src.kind == "claude":
		newID = newUUIDv4() // a fresh session's own id, so it can name where it came from
		args = []string{"--session-id", newID}
		s.recordForkOrigin(src.kind, newID, "", origin)
	}
	launch := manualLaunch(src.kind, src.kind, nil, model, effort, args, s.engineDefaultEfforts())
	var name string
	if s.nativePersonal(src.kind, nil) {
		name = "codex-" + newBindingToken()
	} else {
		name = s.freeName(ctx, src.kind)
	}
	// The branch is a session of its own, never its source's: its own sid, by
	// its id when it has one; a fresh session's comes once it runs.
	native := newID
	if fresh {
		native = ""
	}
	id, err := s.reserveLaunch(newSessionKey(src.kind, native, ""), name)
	if err != nil {
		log.Printf("fork %s %s: reserve session: %v", src.kind, src.session, err) // the branch is made: it opens all the same
	}
	defer id.settle()
	if err == nil && src.kind == "codex" {
		run := agentRun{canon: src.kind, name: name, cwd: src.cwd, label: origin.Name, launch: launch, fresh: fresh, born: true, id: id, userPrompt: fresh}
		if !fresh {
			run.fork = &Ended{Kind: src.kind, Cwd: src.cwd, Title: origin.Name, Model: model, Effort: effort, Session: newID}
			if body.Msg == "user" {
				run.fork.Draft = body.Text
			}
		}
		if s.startPersonal(ctx, run, native, func(code int, v map[string]any) {
			if fresh && code == 200 {
				if session, _ := v["session"].(string); session != "" {
					s.recordForkOrigin(src.kind, session, "", origin)
				}
			}
			reply(code, v)
		}, nil) {
			return
		}
	}
	if body.Early {
		ctx, reply = earlyLaunchReply(ctx, w, id, src.cwd)
	}
	// Claude's fresh launch only adds its prompt suggestions; Codex resumes as a history continue does.
	paneID, wsID, rebound, err := s.startAgentWithAnchor(ctx, "", src.kind, name, src.cwd, name, launch.flags, "", startAgentAnchor{fresh: fresh || src.kind == "claude", born: true})
	if paneID != "" {
		s.herdr.RememberRun(paneID, launch.model, launch.effort)
		s.herdr.SetBorn(paneID, true)
		if newID == "" {
			s.recordForkOrigin(src.kind, "", paneID, origin)
		}
	}
	made := paneID // the pane this launch made, to close if it fails; a re-bind's is another's
	if rebound {
		made = ""
	}
	// On a dialog (agent_not_ready) the agent is up: it is checked all the same.
	var he *HerdrError
	if stuck := errors.As(err, &he) && he.Code == "agent_not_ready"; err != nil && !stuck {
		if !fresh {
			aside(502, made, wsID, err)
			return
		}
		reply(502, map[string]any{"error": err.Error(), "pane_id": paneID, "workspace_id": wsID})
		return
	}
	// A fresh Codex fork names its thread later (forkOriginFor); any other must show it runs its own.
	if newID != "" {
		if err := s.forkLaunchCheck(ctx, src.kind, paneID, newID); err != nil {
			if !fresh {
				aside(409, made, wsID, err)
				return
			}
			s.putForkAside(made, wsID, nil) // nothing was kept yet: forking again is the same
			reply(409, map[string]any{"error": err.Error()})
			return
		}
	}
	log.Printf("fork %s %s at %s (%s) → pane %s session %s", src.kind, src.session, body.TurnID, body.Msg, paneID, newID)
	if err != nil {
		reply(202, id.answer(map[string]any{"pane_id": paneID, "workspace_id": wsID, "warning": "agent 启动时停在了一个对话框上，请在页面里处理"}))
		return
	}
	reply(200, id.answer(map[string]any{"pane_id": paneID, "workspace_id": wsID}))
}

// forkSource checks the pane holds a personal local Codex / Claude Code
// session this Hub started, and finds its log.
func (s *Server) forkSource(ctx context.Context, pane string) (*forkSrc, error) {
	notOurs := errors.New("只能分叉这台电脑上自己开的 Codex / Claude Code 会话")
	if p := s.personalByID(pane); p != nil {
		tr := s.personalTranscript(*p)
		if tr == nil || tr.format != p.Kind {
			return nil, notOurs
		}
		src := &forkSrc{kind: p.Kind, cwd: p.Cwd, path: tr.path, status: p.Status, run: &[2]string{p.Model, p.Effort}}
		if !s.validForkLog(src) || src.session != p.Session {
			return nil, notOurs
		}
		src.goesBy(s.personalTitle(*p))
		return src, nil
	}
	local, machine := split(pane)
	if s.node || pane == "" || machine != "" || s.herdr == nil || !s.herdr.Born(local) || s.isCustomCommandPane(pane) {
		return nil, notOurs
	}
	if _, _, ok := s.sup.knownWorkerPane(pane, local, machine); ok {
		return nil, notOurs
	}
	gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(gctx, "agent.get", map[string]any{"target": pane}, &info); err != nil || info.Agent.Agent == nil {
		return nil, errors.New("这个窗格里没有 agent")
	}
	a := info.Agent
	kind := deref(a.Agent)
	if (kind != "claude" && kind != "codex") || isHubSystemName(deref(a.Name)) {
		return nil, notOurs
	}
	tr := s.transcriptFor(pane, pane, a, map[string]*transcript{})
	if tr == nil || tr.format != kind {
		return nil, errors.New("找不到这个会话的记录")
	}
	src := &forkSrc{kind: kind, cwd: deref(a.Cwd), path: tr.path, status: a.Status}
	if !s.validForkLog(src) {
		return nil, errors.New("这个会话的记录不在预期的位置，不能分叉")
	}
	src.run, _ = s.herdr.Run(pane)
	src.goesBy(s.titlesFor("", ctx)[local].Title)
	return src, nil
}

// goesBy titles src as its agent does, else by its first question: never by
// the name Calico gave its pane.
func (src *forkSrc) goesBy(title string) {
	src.title = firstNonEmpty(cleanTitle(title), cleanTitle(firstUserLine(src.path, src.kind)))
}

// Both live and ended sources must be native logs under this Hub's own roots.
func (s *Server) validForkLog(src *forkSrc) bool {
	switch src.kind {
	case "claude":
		if filepath.Dir(filepath.Dir(filepath.Clean(src.path))) != filepath.Join(s.claudeConfigDir(), "projects") {
			return false
		}
		src.session = claudeSessionID(src.path)
	case "codex":
		if !forkUnder(src.path, s.codexHome()) || !isCodexRolloutPath(src.path) {
			return false
		}
		if isZstLog(src.path) {
			src.session = zstThread(src.path)
		} else {
			src.session = codexSessionID(src.path)
		}
	}
	return isForkUUID(src.session) && isDir(src.cwd)
}

// forkCut is the message of the chat view a fork is cut at.
type forkCut struct {
	at     int64  // where its turn starts in the log (forkTurnOffset)
	before bool   // a question: what came before it; else a turn, up to its final reply
	text   string // as the view shows it
}

// forkSession forks src, names the fork and records where it came from, what
// every way of forking a session does before the fork opens: at cut, or with
// nil as src stands. title is the fork's own, "" its source's as a fork
// (forkName); side, a side chat's question. The id is "" when there is
// nothing to keep (a question that starts the conversation): the fork is then
// a new session, unnamed and not recorded. A Codex thread made but not
// matching the cut still comes back by id, with the error.
func (s *Server) forkSession(ctx context.Context, src *forkSrc, cut *forkCut, title, side string) (id string, o *ForkOrigin, err error) {
	name := cmp.Or(cleanTitle(title), title)
	if name == "" {
		var done func()
		name, done = s.forkName(src.title)
		defer done()
	}
	o = &ForkOrigin{Kind: src.kind, Session: src.session, Cwd: src.cwd, Title: src.title, At: time.Now(), Side: side}
	if src.kind == "codex" {
		if id, err = s.copyCodexThread(ctx, src, cut); id != "" {
			if err := s.nameCodexThread(ctx, id, name); err != nil { // it goes by its source's then
				log.Printf("fork codex %s: name: %v", id, err)
			}
		}
	} else {
		id, err = copyClaudeSession(src, cut, name)
	}
	if id == "" {
		return "", o, err
	}
	o.Name = name
	if side != "" {
		for end := time.Now().Add(2 * time.Second); o.Start == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			path, format := s.findTranscript(src.kind, "id", id, "", src.cwd)
			o.Start, _ = newTranscript(path, format).size()
		}
	}
	s.recordForkOrigin(src.kind, id, "", o)
	return id, o, err
}

// copyCodexThread has Codex fork src's thread.
func (s *Server) copyCodexThread(ctx context.Context, src *forkSrc, cut *forkCut) (string, error) {
	if cut == nil {
		// No turn named: Codex keeps what the running one has written and marks it interrupted, in the fork alone.
		// Side chats alone fork Codex so. A thread the daemon has loaded takes no settings from the resume that
		// follows, so theirs go here too.
		return s.forkCodex(ctx, map[string]any{"threadId": src.session, "cwd": src.cwd, "excludeTurns": true,
			"sandbox": "workspace-write", "approvalPolicy": "on-request", "approvalsReviewer": "auto_review"})
	}
	pt, err := codexForkPoint(src.path, cut.at, cut.before, cut.text)
	if err == nil {
		err = src.settled(pt)
	}
	if err != nil || pt.fresh {
		return "", err
	}
	return s.forkCodexThread(ctx, src, pt, cut.before)
}

// copyClaudeSession writes the fork's log beside src's own.
func copyClaudeSession(src *forkSrc, cut *forkCut, name string) (string, error) {
	var pt forkPoint
	var chain []claudeForkEntry
	var err error
	if cut == nil {
		chain, err = claudeForkTip(src.path)
	} else if pt, chain, err = claudeForkPoint(src.path, cut.at, cut.before, cut.text); err == nil {
		err = src.settled(pt)
	}
	if err != nil || pt.fresh {
		return "", err
	}
	id := newUUIDv4()
	if _, err := writeClaudeFork(src.path, chain, src.session, id, name); err != nil {
		if errors.Is(err, errForkTools) {
			return "", err
		}
		return "", fmt.Errorf("写分叉记录失败：%w", err)
	}
	return id, nil
}

// settled refuses a reply that ends the log while its turn may still go on.
func (src *forkSrc) settled(pt forkPoint) error {
	if pt.last && (src.status == workerStatusWorking || src.status == workerStatusBlocked) {
		return errForkRunning
	}
	return nil
}

// forkEachLine feeds a log's complete lines — a paginated Codex fork's whole
// history — to a fresh transcript, calling fn with each line, where it starts,
// and the messages it added; fn returns false to stop. It returns the
// transcript as read. A base part must hold as many lines as its ordinals
// say, or the fork's offsets do not mean what Codex meant.
func forkEachLine(path, format string, fn func(at int64, line []byte, added []*Message, tr *transcript) bool) (*transcript, error) {
	f, _, err := openLog(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := newTranscript(path, format)
	var src io.Reader = f
	if format == "codex" {
		if tr.base, err = codexHistoryBase(path); err != nil {
			return nil, err
		}
		tr.baseRead = true
		if tr.base != nil {
			h := &histFile{base: tr.base, leaf: f}
			defer h.Close()
			src = h
		}
	}
	r := bufio.NewReaderSize(src, 1<<20)
	var off, end, lines int64 // end: of the base part being read, holding lines so far
	part := 0
	if len(tr.base) > 0 {
		end = tr.base[0].n
	}
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			return tr, nil // an unfinished last line is not part of the log yet
		}
		if err != nil {
			return tr, err
		}
		at := off
		off += int64(len(line))
		for ; part < len(tr.base) && at >= end; part, lines = part+1, 0 {
			if lines != tr.base[part].lines {
				return tr, codexBaseErr("原会话 %s 的记录和分叉记下的行数对不上", tr.base[part].thread)
			}
			if part+1 < len(tr.base) {
				end += tr.base[part+1].n
			}
		}
		if part < len(tr.base) {
			lines++
		}
		tr.lineAt = at
		n := len(tr.msgs)
		tr.line(line)
		if !fn(at, line, tr.msgs[n:], tr) {
			return tr, nil
		}
	}
}

// isForkReply: an answer of the agent's own, not an error or a mid-turn note.
func isForkReply(m *Message) bool {
	return m.Kind == "assistant" && !m.Error && m.Phase != "interim" && !strings.HasPrefix(strings.TrimSpace(m.Text), "⚠")
}

// turnFinalReply is the last reply of a turn, the one its chat view shows last.
func turnFinalReply(tr *transcript, turn string) *Message {
	for i := len(tr.msgs) - 1; i >= 0; i-- {
		if m := tr.msgs[i]; m.TurnID == turn && isForkReply(m) {
			return m
		}
	}
	return nil
}

// codexForkPoint maps a chat view point to Codex's own turn ids: the turn a
// question starts (thread/fork beforeTurnId) or the one a turn's final reply
// ends (lastTurnId). A question that went into a running turn has no point
// of its own, so it is refused either way it is asked.
func codexForkPoint(path string, at int64, beforeUser bool, text string) (forkPoint, error) {
	var pt forkPoint
	var target *Message
	var cur, prev string // native turn being logged, and the one before it
	inputs, users := 0, 0
	next := false
	ended := map[string]bool{}
	var stop error
	tr, err := forkEachLine(path, "codex", func(_ int64, line []byte, added []*Message, _ *transcript) bool {
		if bytes.Contains(line, []byte(`"turn_id"`)) {
			var e struct {
				Type    string `json:"type"`
				Payload struct {
					Type   string `json:"type"`
					TurnID string `json:"turn_id"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &e) == nil && e.Payload.TurnID != "" {
				switch {
				case e.Type == "turn_context" || (e.Type == "event_msg" && e.Payload.Type == "task_started"):
					if e.Payload.TurnID != cur {
						prev, cur, inputs = cur, e.Payload.TurnID, 0
					}
				case e.Type == "event_msg" && (e.Payload.Type == "task_complete" || e.Payload.Type == "turn_aborted"):
					ended[e.Payload.TurnID] = true
				}
			}
		}
		for _, m := range added {
			switch m.Kind {
			case "user", "retry":
				if target == nil && m.Kind == "user" && m.at == at {
					target = m
					if beforeUser {
						if cur == "" || inputs > 0 {
							stop = errForkQueued
						} else {
							pt.turn, pt.tail, pt.fresh = cur, prev, users == 0
						}
						return false
					}
				} else if target != nil && m.Kind == "user" {
					next = true
					if inputs > 0 || cur == pt.turn {
						stop = errForkQueued // it went into the reply's own turn
					}
					return false
				}
				inputs++
				if target == nil && m.Kind == "user" {
					users++
				}
			case "assistant":
				if target != nil && isForkReply(m) {
					pt.turn, pt.tail = cur, cur
				}
			}
		}
		return true
	})
	if err != nil {
		return pt, err
	}
	if stop != nil {
		return pt, stop
	}
	if target == nil {
		return pt, errForkGone
	}
	if beforeUser {
		if target.Text != text {
			return pt, errForkChanged
		}
		return pt, nil
	}
	reply := turnFinalReply(tr, target.TurnID)
	if reply == nil || pt.turn == "" {
		return pt, errForkNoReply
	}
	if reply.Text != text {
		return pt, errForkChanged
	}
	pt.last = !next
	if !next && !ended[pt.turn] {
		return pt, errForkRunning
	}
	return pt, nil
}

// claudeForkPoint finds the Claude Code entry to cut at: a turn's final reply
// text, or the parent of a question's prompt. It returns the branch (by
// parentUuid, across compact boundaries) from the start of the log up to it.
func claudeForkPoint(path string, at int64, beforeUser bool, text string) (forkPoint, []claudeForkEntry, error) {
	var pt forkPoint
	var target *Message
	entries := map[string]claudeForkEntry{}
	next, afterReply := false, false
	var stop error
	tr, err := forkEachLine(path, "claude", func(off int64, line []byte, added []*Message, _ *transcript) bool {
		var e struct {
			Type      string  `json:"type"`
			UUID      string  `json:"uuid"`
			Parent    *string `json:"parentUuid"`
			Logical   string  `json:"logicalParentUuid"`
			Source    string  `json:"sourceToolAssistantUUID"`
			Sidechain bool    `json:"isSidechain"`
			IsMeta    bool    `json:"isMeta"`
			APIError  bool    `json:"isApiErrorMessage"`
			Message   struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain {
			return true
		}
		parent := deref(e.Parent)
		if e.UUID != "" {
			entries[e.UUID] = claudeForkEntry{off: off, n: len(line), typ: e.Type, parent: parent, logical: e.Logical, msg: e.Message.ID, src: e.Source}
		}
		for _, m := range added {
			if m.Kind != "user" {
				continue
			}
			if target == nil && m.at == at {
				target = m
				if beforeUser {
					// Only a prompt of its own: one typed while Claude was busy is
					// logged mid-turn (a queued command), with no turn edge before it.
					if e.Type != "user" || e.IsMeta || e.UUID == "" {
						stop = errForkQueued
					}
					pt.upTo = firstNonEmpty(parent, e.Logical)
					return false
				}
			} else if target != nil {
				next = true
				return false
			}
		}
		if target != nil && e.Type == "assistant" {
			if hasText, work := claudeContentHas(e.Message.Content); hasText && !e.APIError {
				pt.upTo, afterReply = e.UUID, work
			} else if pt.upTo != "" && (work || e.APIError) {
				afterReply = true // the text was not the turn's last word
			}
		}
		return true
	})
	if err != nil {
		return pt, nil, err
	}
	if stop != nil {
		return pt, nil, stop
	}
	if target == nil {
		return pt, nil, errForkGone
	}
	if beforeUser {
		if target.Text != text {
			return pt, nil, errForkChanged
		}
	} else {
		reply := turnFinalReply(tr, target.TurnID)
		if reply == nil || pt.upTo == "" || afterReply {
			return pt, nil, errForkNoReply
		}
		if reply.Text != text {
			return pt, nil, errForkChanged
		}
		pt.last = !next
	}
	chain, err := claudeForkChain(entries, pt.upTo)
	if err != nil {
		return pt, nil, err
	}
	if beforeUser {
		pt.fresh = !slices.ContainsFunc(chain, func(c claudeForkEntry) bool { return c.typ == "assistant" })
		if pt.fresh {
			return pt, nil, nil
		}
	}
	return pt, chain, nil
}

func claudeContentHas(raw json.RawMessage) (text, work bool) {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		var s string
		return json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "", false
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			text = text || strings.TrimSpace(b.Text) != ""
		case "tool_use", "server_tool_use", "thinking", "redacted_thinking":
			work = true
		}
	}
	return text, work
}

// claudeForkChain walks from leaf to the root as Claude Code loads a session:
// by parentUuid, through a compact boundary's logicalParentUuid, to an entry
// with neither. A link to an entry the log does not hold, or a loop, is a
// broken log, never cut short (it could pass for a fresh session). In log order.
func claudeForkChain(entries map[string]claudeForkEntry, leaf string) ([]claudeForkEntry, error) {
	var chain []claudeForkEntry
	seen := map[string]bool{}
	for id := leaf; id != ""; {
		e, ok := entries[id]
		if !ok || seen[id] {
			return nil, errForkBroken
		}
		seen[id] = true
		chain = append(chain, e)
		id = firstNonEmpty(e.parent, e.logical)
	}
	chain = append(chain, claudeForkParallel(entries, chain)...)
	sort.Slice(chain, func(i, j int) bool { return chain[i].off < chain[j].off })
	return chain, nil
}

// claudeForkParallel finds the parallel tool calls a chain skips. Claude Code
// logs one response's tool_use blocks as a run of assistant entries sharing
// message.id, parents each result to its own entry and goes on from whichever
// result came last, so the other calls and results hang off the chain; on load
// it takes them back. These are the chain's message.id siblings and their
// results (by sourceToolAssistantUUID), logged before the chain's end.
func claudeForkParallel(entries map[string]claudeForkEntry, chain []claudeForkEntry) []claudeForkEntry {
	in, msgs := map[int64]bool{}, map[string]bool{}
	var end int64
	for _, c := range chain {
		in[c.off], end = true, max(end, c.off)
		if c.typ == "assistant" && c.msg != "" {
			msgs[c.msg] = true
		}
	}
	asst := map[string]bool{}
	for id, e := range entries {
		if e.typ == "assistant" && msgs[e.msg] && e.off < end {
			asst[id] = true
		}
	}
	var out []claudeForkEntry
	for id, e := range entries {
		if e.off < end && !in[e.off] && (asst[id] || asst[e.src]) {
			out = append(out, e)
		}
	}
	return out
}

// writeClaudeFork writes the branch as a new session log next to its source:
// the source's own entries, uuids and parents kept, under the new sessionId
// with forkedFrom naming the original, then name as its title: Claude Code
// titles a session at its first message only, which a fork is past. The
// source's titles, summaries and anything after the cut stay behind. It never
// writes over a log.
func writeClaudeFork(src string, chain []claudeForkEntry, srcID, newID, name string) (string, error) {
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer f.Close()
	dir := filepath.Dir(src)
	dst := filepath.Join(dir, newID+".jsonl")
	tmp, err := os.CreateTemp(dir, ".calico-fork-*") // 0600
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close() // a no-op after the Close below
	w := bufio.NewWriterSize(tmp, 256<<10)
	uses, results := map[string]bool{}, map[string]bool{}
	for _, c := range chain {
		line := make([]byte, c.n)
		if _, err := f.ReadAt(line, c.off); err != nil {
			return "", err
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(line, &obj); err != nil {
			return "", err
		}
		var e struct {
			UUID    string `json:"uuid"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		json.Unmarshal(line, &e)
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ToolUseID string `json:"tool_use_id"`
		}
		json.Unmarshal(e.Message.Content, &blocks)
		for _, b := range blocks {
			switch {
			case b.Type == "tool_use" && b.ID != "":
				uses[b.ID] = true
			case b.Type == "tool_result" && b.ToolUseID != "":
				results[b.ToolUseID] = true
			}
		}
		obj["sessionId"] = jsonNoEscape(newID)
		obj["forkedFrom"] = jsonNoEscape(map[string]string{"sessionId": srcID, "messageUuid": e.UUID})
		w.Write(jsonNoEscape(obj)) // a write error sticks: Flush reports it
		w.WriteByte('\n')
	}
	if !maps.Equal(uses, results) {
		return "", errForkTools
	}
	w.Write(claudeTitleLine(newID, name))
	if err := w.Flush(); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Link(tmp.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

// forkCodexThread forks the thread, then has Codex confirm the new one's last
// native turn is the one the point keeps (codexForkHolds). A thread Codex made
// comes back by id even when it does not match.
func (s *Server) forkCodexThread(ctx context.Context, src *forkSrc, pt forkPoint, beforeUser bool) (string, error) {
	// excludeTurns: the answer leaves out the thread's turns, which a long session makes huge.
	params := map[string]any{"threadId": src.session, "cwd": src.cwd, "excludeTurns": true}
	if beforeUser {
		params["beforeTurnId"] = pt.turn
	} else {
		params["lastTurnId"] = pt.turn
	}
	id, err := s.forkCodex(ctx, params)
	if err != nil {
		return id, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return id, s.codexForkHolds(cctx, id, pt.tail)
}

// forkCodex has Codex fork params' thread: the new thread's id, also with an
// error when it says it came from another.
func (s *Server) forkCodex(ctx context.Context, params map[string]any) (string, error) {
	bin := findBin("codex", s.home)
	if bin == "" {
		return "", errors.New("这台电脑上找不到 codex")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, err := s.callCodexFork(ctx, bin, params)
	if err != nil {
		return "", fmt.Errorf("Codex 分叉失败：%w", err)
	}
	var res struct {
		Thread struct {
			ID           string `json:"id"`
			ForkedFromID string `json:"forkedFromId"`
		} `json:"thread"`
	}
	from := params["threadId"]
	if json.Unmarshal(raw, &res) != nil || !isForkUUID(res.Thread.ID) || res.Thread.ID == from {
		return "", errors.New("Codex 没有给出分叉后的会话")
	}
	if of := res.Thread.ForkedFromID; of != "" && of != from {
		return res.Thread.ID, errForkMade
	}
	return res.Thread.ID, nil
}

// codexForkHolds asks Codex for thread id's last native turn, which must be
// tail (askCodex, which reads it by id without loading it). It only asks:
// nothing is forked or resumed again.
func (s *Server) codexForkHolds(ctx context.Context, id, tail string) error {
	var turns struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.askCodex(ctx, "thread/turns/list", map[string]any{"threadId": id, "limit": 1, "itemsView": "notLoaded"}, &turns); err != nil {
		return fmt.Errorf("没能确认分叉出的会话：%w", err)
	}
	if tail == "" || len(turns.Data) == 0 || turns.Data[0].ID != tail {
		return errForkMade
	}
	return nil
}

// codexAppServerCall makes one request of a short-lived `codex app-server
// --listen stdio://` of its own: no desktop app or daemon, no writer shared
// with one. experimental turns on the experimental API (thread/fork's
// beforeTurnId). Stdin closes after, so the server ends, flushing what it
// wrote, before it would be killed.
func codexAppServerCall(ctx context.Context, bin string, experimental bool, method string, params any) (json.RawMessage, error) {
	cmd := exec.CommandContext(ctx, bin, "app-server", "--listen", "stdio://")
	if d := darwinSafeSubprocessDir(""); d != "" { // never start in a TCC-protected folder
		cmd.Dir = d
	}
	cmd.WaitDelay = 500 * time.Millisecond
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		in.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()

	send := func(v any) error {
		_, e := in.Write(append(jsonNoEscape(v), '\n'))
		return e
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 256<<10), 64<<20)
	wait := func(id int) (json.RawMessage, error) {
		for sc.Scan() {
			var m struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil || *m.ID != id || m.Method != "" {
				continue
			}
			if m.Error != nil {
				return nil, errors.New(m.Error.Message)
			}
			return m.Result, nil
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, io.EOF
	}

	hello := map[string]any{"clientInfo": map[string]any{"name": "calico", "version": "1"}}
	if experimental {
		hello["capabilities"] = map[string]any{"experimentalApi": true}
	}
	if err := send(map[string]any{"id": 1, "method": "initialize", "params": hello}); err != nil {
		return nil, err
	}
	if _, err := wait(1); err != nil {
		return nil, err
	}
	if err := send(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return nil, err
	}
	if err := send(map[string]any{"id": 2, "method": method, "params": params}); err != nil {
		return nil, err
	}
	return wait(2)
}

// ---------------------------------------------------------------- origins

func (s *Server) loadForkOriginsLocked() {
	if forkOrigins.loaded {
		return
	}
	forkOrigins.loaded = true
	forkOrigins.byPane = map[string]pendingFork{}
	if raw, ok := s.sup.loadKV("forked_sessions"); ok {
		json.Unmarshal([]byte(raw), &forkOrigins.bySession)
	}
	if forkOrigins.bySession == nil {
		forkOrigins.bySession = map[string]*ForkOrigin{}
	}
	maps.DeleteFunc(forkOrigins.bySession, func(_ string, o *ForkOrigin) bool { return o == nil })
}

func (s *Server) saveForkOriginsLocked() {
	m := forkOrigins.bySession
	if len(m) > maxForkOrigins {
		// Side chats have a cap of their own: one forgotten would be an ordinary session, listed and in its agent's own
		// permission mode.
		n := map[bool]int{}
		for _, k := range slices.SortedFunc(maps.Keys(m), func(a, b string) int { return m[b].At.Compare(m[a].At) }) {
			side := m[k].Side != ""
			if n[side]++; n[side] > maxForkOrigins {
				delete(m, k)
			}
		}
	}
	if !s.sup.hasDB() {
		return
	}
	b, _ := json.Marshal(m)
	if err := saveKVSessions(s.sup.db, "forked_sessions", string(b)); err != nil {
		log.Printf("save forked sessions: %v", err)
	}
}

// recordForkOrigin remembers where the fork in session (or, not named yet,
// the one pane was just born with) came from.
func (s *Server) recordForkOrigin(kind, session, pane string, o *ForkOrigin) {
	var born time.Time
	if session == "" {
		born = s.herdr.BornAt(pane)
	}
	forkOrigins.Lock()
	defer forkOrigins.Unlock()
	s.loadForkOriginsLocked()
	if session == "" {
		forkOrigins.byPane[pane] = pendingFork{origin: o, born: born}
		return
	}
	forkOrigins.bySession[sessionExcludeKey(kind, session)] = o
	s.saveForkOriginsLocked()
}

// forkName names a fork of a session that goes by from (forkTitle) past the
// names forks were given, those since renamed too: a number goes to one fork
// only. The name is held until done, by when the fork is recorded or failed.
func (s *Server) forkName(from string) (name string, done func()) {
	forkOrigins.Lock()
	defer forkOrigins.Unlock()
	s.loadForkOriginsLocked()
	taken := maps.Clone(forkOrigins.naming)
	for _, o := range forkOrigins.bySession {
		taken[o.Name] = true
	}
	name = forkTitle(from, taken)
	forkOrigins.naming[name] = true
	return name, func() {
		forkOrigins.Lock()
		defer forkOrigins.Unlock()
		delete(forkOrigins.naming, name)
	}
}

// forkOriginOf is where session was forked from, or nil.
func (s *Server) forkOriginOf(kind, session string) *ForkOrigin {
	key := sessionExcludeKey(kind, session)
	forkOrigins.Lock()
	defer forkOrigins.Unlock()
	s.loadForkOriginsLocked()
	return forkOrigins.bySession[key]
}

// forkOriginFor is where the session in pane was forked from, or nil. A fresh
// Claude Code fork logs nothing, so shows no session, until its first message:
// its --session-id names it here meanwhile. A fresh Codex fork waits by pane,
// for as long as the pane keeps the launch it was born with (Herdr reuses
// pane ids; BornAt is renewed by a launch and dropped with the pane).
func (s *Server) forkOriginFor(pane, kind, session string) *ForkOrigin {
	if session == "" && s.herdr.Born(pane) {
		session = s.boundSessionFor(kind, pane)
	}
	key := sessionExcludeKey(kind, session)
	born := s.herdr.BornAt(pane)
	forkOrigins.Lock()
	defer forkOrigins.Unlock()
	s.loadForkOriginsLocked()
	o := forkOrigins.bySession[key]
	p, pending := forkOrigins.byPane[pane]
	if !pending {
		return o
	}
	if born.IsZero() || !born.Equal(p.born) || p.origin.Kind != canonicalSessionKind(kind) {
		delete(forkOrigins.byPane, pane) // the pane runs something else now
		return o
	}
	if key == "" {
		return p.origin
	}
	delete(forkOrigins.byPane, pane)
	if o == nil {
		o = p.origin
		forkOrigins.bySession[key] = o
		s.saveForkOriginsLocked()
	}
	return o
}
