package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A sessionDriver has the agent in a pane do things, whichever agent it is:
// commands on a pane ask driverOf and never how that agent takes them. What
// the agent asks the human comes the other way, onto the desk (agent_asks.go)
// or as its questions (codex_questions.go); what it says, by its log and, as
// it writes, by its own word.
type sessionDriver interface {
	// Send says text to the agent: into the turn it runs, else as a new one.
	Send(ctx context.Context, text string) error
	// SendNow has what the turn it runs has not taken yet taken at once
	// (errNoneQueued: nothing waits). unsent: what could not be sent again.
	SendNow(ctx context.Context) (unsent []string, err error)
	// Stop ends the turn it runs; with none, nothing happens where the agent
	// can tell. unsent: what the turn had not taken, nowhere now but here. An
	// agent that keeps such messages itself keeps them, unless takeBack.
	Stop(ctx context.Context, takeBack bool) (unsent []string, err error)
}

var errNoneQueued = errors.New("nothing queued")

// driverOf is pane's: Codex's shared daemon for the thread it is known to run
// there and its terminal is on now, else its terminal.
func (s *Server) driverOf(ctx context.Context, pane string) sessionDriver {
	if r := s.personalByID(pane); r != nil {
		return s.nativeCodexDriver(r)
	}
	typed := terminalDriver{s, pane}
	if _, machine := split(pane); machine != "" {
		return typed
	}
	kind, thread := s.paneSession(pane)
	if thread == "" { // nothing was said in it yet: its title tells
		p, _ := s.codexTitleFor(pane)
		thread = p.id
	}
	if kind != "codex" || !s.onCodexDaemon(pane, thread) {
		return typed
	}
	if a, err := s.agentIn(ctx, pane); err != nil || !s.codexPaneRuns(pane, a, thread) {
		return typed
	}
	return codexDriver{s: s, pane: pane, thread: thread}
}

// driverFor is driverOf for text typed in the chat: a command of the agent's
// terminal ("/…", or "!…", a shell's) goes to that, as does what comes right
// after one, which may have put it on another thread (/new).
func (s *Server) driverFor(ctx context.Context, pane, text string) sessionDriver {
	if r := s.personalByID(pane); r != nil {
		return s.nativeCodexDriver(r)
	}
	if terminalCommand(text) || s.threads.moving(pane, time.Now()) {
		return terminalDriver{s, pane}
	}
	return s.driverOf(ctx, pane)
}

// agentIn is the agent in pane, as herdr tells right now.
func (s *Server) agentIn(ctx context.Context, pane string) (agentDetail, error) {
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info)
	return info.Agent, err
}

func terminalCommand(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "/") || strings.HasPrefix(t, "!")
}

// ---------------------------------------------------------------- its terminal

// terminalDriver types into the agent's terminal, as the human would.
type terminalDriver struct {
	s    *Server
	pane string // or its agent's name, to Send
}

func (d terminalDriver) Send(ctx context.Context, text string) error {
	if terminalCommand(text) {
		d.s.threads.typed(d.pane, time.Now())
	}
	opSending(ctx)
	return d.s.herdr.Prompt(ctx, d.pane, text)
}

func (d terminalDriver) SendNow(ctx context.Context) ([]string, error) {
	a, screen, err := d.s.queueAgent(ctx, d.pane)
	if err != nil {
		return nil, err
	}
	keys := sendNowKeys(deref(a.Agent), screen)
	if keys == nil {
		return nil, errNoneQueued
	}
	return nil, d.s.paneKeys(ctx, d.pane, keys...)
}

func (d terminalDriver) Stop(ctx context.Context, takeBack bool) ([]string, error) {
	a, _ := d.s.agentIn(ctx, d.pane)
	if canonicalSessionKind(deref(a.Agent)) == "codex" && (a.Status == workerStatusIdle || a.Status == workerStatusDone) {
		return nil, nil // the key would quit it
	}
	var unsent []string
	if takeBack && deref(a.Agent) == "claude" && a.Status == workerStatusWorking {
		unsent = d.s.takeBackQueue(ctx, d.pane, a)
	}
	opSending(ctx)
	if err := d.s.paneKeys(ctx, d.pane, "ctrl+c"); err != nil {
		return nil, err // what was taken back stays in its input box
	}
	if len(unsent) > 0 {
		if err := d.s.emptyInput(ctx, d.pane); err != nil {
			// Some of it may be left there, which holds the next message up till it is cleared.
			log.Printf("pane %s: its input box, with what was taken back at its stop: %v", d.pane, err)
		}
	}
	return unsent, nil
}

// ---------------------------------------------------------------- Codex's daemon

// codexDriver asks the shared daemon, which tells the terminal's own Codex as
// well. What a running turn has not taken yet only the daemon holds, and it
// drops that as the turn is stopped: Calico keeps what it sent (codexThreads)
// and asks which of it a turn took (codexUntaken).
type codexDriver struct {
	s        *Server
	pane     string // empty for a native subscription
	thread   string
	personal *personalRun
}

func (s *Server) nativeCodexDriver(p *personalRun) sessionDriver {
	return codexDriver{s: s, thread: p.Session, personal: p}
}

// codexDriveWait is how long the daemon may take over one message or stop.
const codexDriveWait = 10 * time.Second

func (d codexDriver) Send(ctx context.Context, text string) error {
	ctx, cancel := context.WithTimeout(ctx, codexDriveWait)
	defer cancel()
	trimmed := strings.TrimSpace(strings.TrimPrefix(text, sideChatRules))
	if d.pane == "" && strings.HasPrefix(trimmed, "!") {
		if image := attachImageTokenRe.FindStringIndex(trimmed); image == nil || image[0] != 0 {
			return errors.New("原生 Codex 没有终端，无法执行 ! 命令，请在终端会话中使用")
		}
	}
	if d.pane == "" && strings.HasPrefix(trimmed, "/") {
		fields := strings.Fields(trimmed)
		switch fields[0] {
		case "/compact":
			if len(fields) == 1 {
				return d.s.withNativeCodex(ctx, d.thread, func(c *codexRPC) error {
					opSending(ctx)
					return c.call("thread/compact/start", map[string]any{"threadId": d.thread}, nil)
				})
			}
			fallthrough
		case "/new", "/resume", "/fork", "/clear", "/quit", "/exit", "/help", "/status", "/model",
			"/permissions", "/approvals", "/review", "/diff", "/mcp", "/plan", "/init", "/rename",
			"/logout", "/login", "/skills", "/apps", "/plugins", "/agent", "/agents", "/ps", "/stop",
			"/fast", "/theme", "/statusline", "/personality", "/experimental", "/feedback", "/copy", "/mention":
			return fmt.Errorf("原生 Codex 不支持终端命令 %s，请在终端会话中使用", fields[0])
		}
	}
	t := &d.s.threads
	m := t.sending(d.thread, text)
	var turn string
	var err error
	if d.pane == "" {
		err = d.s.withNativeCodex(ctx, d.thread, func(c *codexRPC) error {
			turn, err = c.startTurn(ctx, d.thread, text, m.id)
			if err == nil && turn != "" && d.personal.TitleOnSend {
				d.s.startPersonalTitle(*d.personal, trimmed)
			}
			return err
		})
	} else {
		turn, err = d.s.codexDaemonSend(ctx, d.thread, text, m.id, false)
	}
	if err != nil {
		t.settled(d.thread, m)
		return err
	}
	t.into(d.thread, m, turn)
	select {
	case t.news() <- struct{}{}:
	default:
	}
	return nil
}

func (d codexDriver) SendNow(ctx context.Context) ([]string, error) {
	s := d.s
	sent := s.threads.waiting(d.thread)
	left, err := s.codexUntaken(ctx, d.thread, sent)
	switch {
	case err != nil:
		return nil, err
	case len(sent) == 0: // typed there, it is that Codex's own to send
		if d.pane == "" {
			return nil, errNoneQueued
		}
		return (terminalDriver{s, d.pane}).SendNow(ctx)
	case len(left) == 0: // taken since
		s.threads.settled(d.thread, sent...)
		return nil, nil
	}
	texts, err := d.Stop(ctx, true)
	if err == nil && len(texts) == 0 {
		err = errors.New("消息刚好被取走，这一轮也停下了；再发一句，它会接着做")
	}
	for i, text := range texts {
		note := &opNote{}
		sending := context.WithValue(ctx, opNoteKey{}, note)
		err := d.Send(sending, text)
		if opSent(sending, err); err == nil {
			continue
		}
		if note.get() == "unsure" {
			return texts[i+1:], fmt.Errorf("没法确定这条是否已重新发出，请核对会话记录：%s", clip(text, 200))
		}
		return texts[i:], err
	}
	return nil, err
}

func (d codexDriver) Stop(ctx context.Context, _ bool) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, codexDriveWait)
	defer cancel()
	s := d.s
	sent := s.threads.waiting(d.thread) // before the end of its turn is heard, which settles them
	var err error
	if d.pane == "" {
		err = s.withNativeCodex(ctx, d.thread, func(c *codexRPC) error {
			opSending(ctx)
			return c.interrupt(d.thread)
		})
	} else {
		err = s.codexInterrupt(ctx, d.thread)
	}
	if err != nil {
		return nil, err
	}
	left, err := s.codexUntaken(ctx, d.thread, sent)
	if err != nil {
		return nil, fmt.Errorf("已停止，但没法确认等着的消息有没有被取走，请核对会话记录：%w", err)
	}
	s.threads.settled(d.thread, sent...)
	var texts []string
	for _, m := range left {
		texts = append(texts, m.text)
	}
	return texts, nil
}

// codexUntaken is which of sent no turn of thread has taken, as the daemon tells.
func (s *Server) codexUntaken(ctx context.Context, thread string, sent []codexSent) ([]codexSent, error) {
	if len(sent) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, codexDriveWait)
	defer cancel()
	c, err := dialCodex(ctx, s.codexDaemonSock())
	if err != nil {
		return nil, err
	}
	defer c.close()
	left, _, err := c.untaken(thread, sent)
	return left, err
}

// untaken: running, a turn of thread is under way, which may still take them.
func (c *codexRPC) untaken(thread string, sent []codexSent) (left []codexSent, running bool, err error) {
	var turns struct {
		Data []struct {
			Status string `json:"status"`
			Items  []struct {
				ClientID string `json:"clientId"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := c.call("thread/turns/list", map[string]any{"threadId": thread, "limit": 3, "itemsView": "full"}, &turns); err != nil {
		return nil, false, err
	}
	for _, t := range turns.Data {
		running = running || t.Status == "inProgress"
	}
	return slices.DeleteFunc(slices.Clone(sent), func(m codexSent) bool {
		for _, t := range turns.Data {
			for _, it := range t.Items {
				if it.ClientID == m.id {
					return true
				}
			}
		}
		return false
	}), running, nil
}

// notSteerable: a turn that takes no messages (/compact, /review) refused one,
// which its terminal keeps till that is over.
func notSteerable(err error) bool {
	var ce *codexError
	return errors.As(err, &ce) && strings.Contains(ce.Message, "ActiveTurnNotSteerable")
}

// ---------------------------------------------------------------- the threads

// codexThreads is the thread each of this computer's Codex panes was last
// listed on, as its title, herdr or its launch names it: never one paired by
// folder or time, which a worker's own record of its session may be.
type codexThreads struct {
	mu    sync.Mutex
	on    map[string]string      // thread → pane
	said  chan struct{}          // something was sent to one: a new thread can be joined only from then on
	sent  map[string][]codexSent // thread → what its running turn is not known to have taken
	moved map[string]time.Time   // pane → when a command was last typed there, which may put it on another thread
	seq   uint64
}

// codexSent is a message Calico sent, under the id the daemon tells its taking
// by, when, and the turn it went into, once told.
type codexSent struct {
	id, text, turn string
	at             time.Time
}

// codexMoveWait is how long a pane's thread is not to be told by its title
// after a command typed there (/new).
const codexMoveWait = 2 * time.Second

func (t *codexThreads) set(on map[string]string) {
	t.mu.Lock()
	t.on = on
	t.mu.Unlock()
}

func (t *codexThreads) news() chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.said
}

func (t *codexThreads) typed(pane string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.moved == nil {
		t.moved = map[string]time.Time{}
	}
	t.moved[pane] = now
}

func (t *codexThreads) moving(pane string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return now.Sub(t.moved[pane]) < codexMoveWait
}

func (t *codexThreads) sending(thread, text string) codexSent {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sent == nil {
		t.sent = map[string][]codexSent{}
	}
	t.seq++
	now := time.Now()
	m := codexSent{id: askIDBase + "m" + strconv.FormatUint(t.seq, 36) + "." + strconv.FormatInt(now.UnixMilli(), 36), text: text, at: now}
	t.sent[thread] = append(t.sent[thread], m)
	return m
}

var codexSentRe = regexp.MustCompile(`^q[0-9a-z]+\.m[0-9a-z]+\.([0-9a-z]+)$`)

// codexSentAt is when a Calico sent the message with client id (sending), in
// Unix ms: the rollout keeps the id by it. 0 for one sent otherwise.
func codexSentAt(id string) int64 {
	if m := codexSentRe.FindStringSubmatch(id); m != nil {
		ms, _ := strconv.ParseInt(m[1], 36, 64)
		return ms
	}
	return 0
}

func (t *codexThreads) waiting(thread string) []codexSent {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.sent[thread])
}

func (t *codexThreads) into(thread string, m codexSent, turn string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i := slices.IndexFunc(t.sent[thread], func(o codexSent) bool { return o.id == m.id }); i >= 0 {
		t.sent[thread][i].turn = turn
	}
}

// ended: turn takes nothing more. What it left, once stopped from its terminal,
// the page shows as not confirmed.
func (t *codexThreads) ended(thread, turn string) {
	t.settled(thread, slices.DeleteFunc(t.waiting(thread), func(m codexSent) bool { return m.turn != turn })...)
}

// settled: ms wait no more, taken or not.
func (t *codexThreads) settled(thread string, ms ...codexSent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	left := slices.DeleteFunc(t.sent[thread], func(m codexSent) bool {
		return slices.ContainsFunc(ms, func(o codexSent) bool { return o.id == m.id })
	})
	if len(left) == 0 {
		delete(t.sent, thread)
		return
	}
	t.sent[thread] = left
}

// waits: the turn pane's thread runs is not known to have taken something.
func (t *codexThreads) waits(pane string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for thread := range t.sent {
		if t.on[thread] == pane {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- HTTP

// stopTurn ends the turn the agent in a pane here runs. The messages that turn
// had not taken wait in the session's queue (requeued), paused, or, where it
// has none, go back to the page (unsent). takeBack: they have where to wait, so
// what the agent keeps of them comes along (sessionDriver.Stop).
func (s *Server) stopTurn(w http.ResponseWriter, r *http.Request, pane string, takeBack bool) {
	done, ok := s.holdSend(w, pane)
	if !ok {
		return
	}
	defer done()
	ctx := context.WithoutCancel(r.Context()) // what it gives back is nowhere else, even if the page goes
	unsent, err := s.driverOf(ctx, pane).Stop(ctx, takeBack)
	kept := len(unsent) > 0 && s.requeue(ctx, pane, unsent)
	if opSent(ctx, err); err != nil {
		fail(w, err)
		return
	}
	if s.sup != nil {
		s.sup.touchPaneActivity(pane)
	}
	s.seen.noteStop(pane, s.dutyNow()) // a round this ends is not news (session_reminders.go)
	if kept {
		writeJSON(w, 200, map[string]any{"ok": true, "requeued": unsent})
		return
	}
	writeJSON(w, 200, sentBack(unsent, nil))
}

// stopPane: POST /api/panes/{id}/interrupt {take_back}, on the computer the
// pane is on.
func (s *Server) stopPane(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TakeBack bool `json:"take_back"`
	}
	if decode(w, r, &body) {
		s.stopTurn(w, r, r.PathValue("id"), body.TakeBack)
	}
}

// stopRemote is stopTurn for a pane of another computer, whose node hands back
// what the round had not taken; one from before that gets the key alone.
func (s *Server) stopRemote(w http.ResponseWriter, r *http.Request, pane string, takeBack bool) {
	in, _ := json.Marshal(map[string]any{"take_back": takeBack})
	b := &replyBuffer{header: http.Header{}}
	ctx, cancel := context.WithTimeout(context.Background(), queueSend) // what it hands back is nowhere else, even if the page goes
	defer cancel()
	s.commandOnMachine(b, r.WithContext(ctx), "POST /api/panes/{id}/interrupt", pane, in, s.stopPane)
	var got struct {
		Unsent []string `json:"unsent"`
	}
	switch json.Unmarshal(b.Bytes(), &got); {
	case b.code == http.StatusNotFound:
		s.commandOnMachine(w, r, "POST /api/panes/{id}/keys", pane, json.RawMessage(`{"keys":["ctrl+c"]}`), s.sendKeys)
	case len(got.Unsent) > 0 && s.requeue(ctx, pane, got.Unsent):
		writeJSON(w, 200, map[string]any{"ok": true, "requeued": got.Unsent})
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(cmp.Or(b.code, http.StatusOK))
		w.Write(b.Bytes())
	}
}

func sentBack(unsent []string, why error) map[string]any {
	out := map[string]any{"ok": true}
	if len(unsent) > 0 {
		out["unsent"] = unsent
	}
	if why != nil {
		out["warning"] = why.Error()
	}
	return out
}
