package calico

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// What I send a session of mine at work waits here, in the Hub, and goes to
// its agent message by message, each once the round before it is over: a reply
// done, whatever background work runs on. A request that waits on me holds it;
// a round I stopped, or one that failed, pauses it till I say go on
// (queueOp "resume"). A waiting message can also go into the round under way
// ("insert", where the agent takes one there), or at once ("now"). Every page
// shows it from the state (AgentView.Queue).
//
// It is kept by sid in kv, so it outlives a restart; one that was going out
// just then may have arrived: it is marked unsure and never sent again by
// itself. The queue follows its terminal to another session (/clear) and its
// session to another run, paused either way: I wrote it for what was there.

const (
	queueKVKey = "session_queues"
	// ponytail: whole texts ride in every state the pages get, and each change
	// rewrites the one kv row; a list route and a table once queues get long.
	queueMaxItems = 50
	queueMaxBytes = 256 << 10
	// queueLanding is how long a message just sent may take to show as work.
	// Till then the rest a list shows is that of the round before it.
	queueLanding = 6 * time.Second
	queueRetry   = 2 * time.Second  // after its agent turned out to be at work
	queueSend    = time.Minute      // for one message to go in
	queueCutting = 10 * time.Second // for a round stopped for a message to say so in its log

	queueSending = "sending"
	queueUnsure  = "unsure"

	pausedStopped  = "stopped"
	pausedError    = "error"    // its round failed
	pausedSwitched = "switched" // another run or session than it was written for
	pausedFailed   = "failed"   // a message was refused (Why)
	pausedUnsure   = "unsure"   // a message may have gone
)

// queuedSend is a message that waits, under the operation ID it came with.
type queuedSend struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	At    int64  `json:"at"`
	State string `json:"state,omitempty"` // queueSending, queueUnsure; "" waits
	// Ahead: written once I had stopped the round, which has yet to show as
	// over. It goes then, though what waited before stays paused; whatever
	// pauses the queue next holds it too.
	Ahead bool `json:"ahead,omitempty"`
}

// queueView is a session's queue as its page shows it.
type queueView struct {
	Items  []queuedSend `json:"items"`
	Paused string       `json:"paused,omitempty"`
	Why    string       `json:"why,omitempty"`  // of pausedFailed: what refused it said,
	Code   string       `json:"code,omitempty"` // and its code
}

type sessionQueue struct {
	queueView
	// The run it was written for, and where.
	Binding  string `json:"binding"`
	Pane     string `json:"pane"`
	Terminal string `json:"terminal,omitempty"`
	// When I last said to go on, Unix ms: how a round ended before holds nothing.
	GoAt  int64 `json:"go_at,omitempty"`
	Clear bool  `json:"clear,omitempty"` // and to empty the terminal's input box first

	landing *queuedSend // sent, its round not seen yet
	busy    bool        // one is being sent
	end     time.Time   // of the round it is sent after
	retry   time.Time   // not before
}

type sessionQueues struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]*sessionQueue // by sid
	went   map[string]time.Time     // pane → when a message last got to its agent
	stops  map[string]time.Time     // sid → when I last stopped its round from a page
}

// withQueues runs f on the queues under their lock, and keeps what it changed
// when it says so. A node, which binds no session, has none; neither has a Hub
// that can't read its own: f does not run, and nothing is written over them.
func (s *Server) withQueues(f func(m map[string]*sessionQueue) (changed bool)) error {
	db := s.bindingsDB()
	if db == nil {
		return nil
	}
	q := &s.queues
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.loaded {
		var raw string
		switch err := db.QueryRow(`SELECT v FROM kv WHERE k = ?`, queueKVKey).Scan(&raw); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			log.Printf("session queues: %v", err)
			return err
		default:
			if err := json.Unmarshal([]byte(raw), &q.m); err != nil {
				log.Printf("session queues, kept as %s_bad: %v", queueKVKey, err)
				if _, err := db.Exec(upsertKVSQL, queueKVKey+"_bad", raw); err != nil {
					return err
				}
				q.m = nil
			}
		}
		if q.m == nil {
			q.m = map[string]*sessionQueue{}
		}
		for _, sq := range q.m {
			for i := range sq.Items {
				if sq.Items[i].State == queueSending { // the Hub ended on it
					sq.Items[i].State, sq.Paused = queueUnsure, pausedUnsure
				}
			}
		}
		q.loaded = true
	}
	if !f(q.m) {
		return nil
	}
	for sid, sq := range q.m {
		if len(sq.Items) == 0 {
			sq.queueView, sq.GoAt, sq.Clear = queueView{}, 0, false
			if sq.landing == nil && !sq.busy {
				delete(q.m, sid)
			}
		}
	}
	b, err := json.Marshal(q.m)
	if err == nil {
		_, err = db.Exec(upsertKVSQL, queueKVKey, string(b))
	}
	if err != nil {
		log.Printf("save session queues: %v", err)
	}
	return err
}

// next is the index of the message to go next, -1 for none: paused, only one
// written since (Ahead).
func (sq *sessionQueue) next() int {
	return slices.IndexFunc(sq.Items, func(it queuedSend) bool { return it.State == "" && (it.Ahead || sq.Paused == "") })
}

func (sq *sessionQueue) find(id string) int {
	return slices.IndexFunc(sq.Items, func(it queuedSend) bool { return it.ID == id })
}

func (sq *sessionQueue) pause(how, why, code string) {
	sq.Paused, sq.Why, sq.Code, sq.Clear = how, why, code, false
	for i := range sq.Items {
		sq.Items[i].Ahead = false
	}
}

// goOn ends a pause at at.
func (sq *sessionQueue) goOn(at time.Time) {
	sq.pause("", "", "")
	sq.GoAt, sq.retry = at.UnixMilli(), time.Time{}
}

// queueOf is the queue a view of sid shows, nil for none: a copy.
func (s *Server) queueOf(sid string) (v *queueView) {
	if sid == "" {
		return nil
	}
	s.withQueues(func(m map[string]*sessionQueue) bool {
		if sq := m[sid]; sq != nil && (len(sq.Items) > 0 || sq.landing != nil) {
			c := sq.queueView
			c.Items = slices.Clone(sq.Items)
			if sq.landing != nil {
				c.Items = slices.Insert(c.Items, 0, *sq.landing)
			}
			v = &c
		}
		return false
	})
	return v
}

// pauseQueue: I stop the round of sid, or of what runs in pane.
func (s *Server) pauseQueue(sid, pane string) {
	if e := s.bindings.get(pane); sid == "" && e != nil {
		sid = e.sid
	}
	if sid == "" {
		return
	}
	paused := false
	s.withQueues(func(m map[string]*sessionQueue) (changed bool) {
		s.queues.stops = noteTime(s.queues.stops, sid)
		if sq := m[sid]; sq != nil && (sq.Paused == "" && len(sq.Items) > 0 || slices.ContainsFunc(sq.Items, func(it queuedSend) bool { return it.Ahead })) {
			sq.pause(pausedStopped, "", "")
			changed = true
		}
		paused = changed
		return changed
	})
	if paused {
		s.wakeState()
	}
}

// queueKeeper is the session in pane if a queue of its own can keep its
// messages: not a worker's or the Hub's own.
func (s *Server) queueKeeper(ctx context.Context, pane string) (AgentView, bool) {
	if s.bindingsDB() == nil {
		return AgentView{}, false
	}
	agents := s.paneAgents(ctx)
	i := slices.IndexFunc(agents, func(a AgentView) bool {
		return a.routeID() == pane && a.SID != "" && a.Actions != nil && a.Actions.Queue
	})
	if i < 0 {
		return AgentView{}, false
	}
	return agents[i], true
}

// requeue puts texts, what a stopped round in pane had not taken, ahead of its
// session's queue, paused; false: it has none, or they were not kept.
func (s *Server) requeue(ctx context.Context, pane string, texts []string) bool {
	a, ok := s.queueKeeper(ctx, pane)
	if !ok {
		return false
	}
	var items []queuedSend
	for _, text := range texts {
		items = append(items, queuedSend{ID: newBindingToken(), Text: text, At: time.Now().UnixMilli()})
	}
	err := s.withQueues(func(m map[string]*sessionQueue) bool {
		sq := m[a.SID]
		if sq == nil {
			sq = &sessionQueue{}
			m[a.SID] = sq
		}
		if len(sq.Items) == 0 {
			sq.Binding, sq.Pane, sq.Terminal = a.Binding, pane, a.TerminalID
		}
		sq.Items = append(items, sq.Items...)
		if sq.Paused == "" {
			sq.pause(pausedStopped, "", "")
		}
		return true
	})
	s.wakeState()
	if err != nil { // the page has them back: not here as well
		s.withQueues(func(m map[string]*sessionQueue) bool {
			if sq := m[a.SID]; sq != nil {
				sq.Items = slices.DeleteFunc(sq.Items, func(q queuedSend) bool {
					return slices.ContainsFunc(items, func(it queuedSend) bool { return it.ID == q.ID })
				})
			}
			return true
		})
	}
	return err == nil
}

// stopsRound: one of keys ends the round of an agent at work.
func stopsRound(keys []string) bool {
	return slices.Contains(keys, "esc") || slices.Contains(keys, "ctrl+c")
}

// ---------------------------------------------------------------- sending

// queueBusy: a message for a now is to wait: its round goes on, or waits on
// me, or a message sent just before has yet to show. Any other status is none
// to wait on: its agent may never tell of an end.
func (s *Server) queueBusy(a AgentView, now time.Time) bool {
	switch o := s.paneObs(a); o.phase {
	case sessionPhaseWork, sessionPhaseConfirm:
		return true
	case sessionPhaseDone, sessionPhaseError:
		return !s.landed(a, o.end, now)
	}
	return a.foregroundStatus() == workerStatusBlocked // its dialog silenced
}

// landed: the rest a shows since end is not from before the last message sent.
func (s *Server) landed(a AgentView, end, now time.Time) bool {
	s.queues.mu.Lock()
	defer s.queues.mu.Unlock()
	return s.landedLocked(a, end, now)
}

func (s *Server) landedLocked(a AgentView, end, now time.Time) bool {
	sent := s.seen.sentAt(a.routeID()) // when it was asked for
	if t := s.queues.went[a.routeID()]; t.After(sent) {
		sent = t
	}
	return end.After(sent) || now.Sub(sent) > queueLanding
}

// noteWent: the agent in pane was just handed a message, whoever sent it.
func (s *Server) noteWent(pane string) {
	s.queues.mu.Lock()
	defer s.queues.mu.Unlock()
	s.queues.went = noteTime(s.queues.went, pane)
}

// justStoppedLocked: I stopped the round of sid, in pane, from a page moments
// ago, and nothing has gone to its agent since.
func (s *Server) justStoppedLocked(sid, pane string) bool {
	t, ok := s.queues.stops[sid]
	return ok && time.Since(t) < queueCutting && !s.queues.went[pane].After(t)
}

// noteTime has m say k was now, without what it says from long before.
func noteTime(m map[string]time.Time, k string) map[string]time.Time {
	now := time.Now()
	maps.DeleteFunc(m, func(_ string, t time.Time) bool { return now.Sub(t) > queueCutting })
	if m == nil {
		m = map[string]time.Time{}
	}
	m[k] = now
	return m
}

// sendQueues moves the queues on with st, just built: each session at rest
// gets its next message.
func (s *Server) sendQueues(st PaneState) {
	var due []AgentView
	moved, now := false, time.Now()
	s.withQueues(func(m map[string]*sessionQueue) bool {
		if len(m) == 0 {
			return false
		}
		moved = rehomeQueues(m, st.Agents)
		for _, a := range st.Agents {
			sq := m[a.SID]
			if sq == nil || a.Stale || a.SID == "" || a.held { // held: at work after all, on a compaction of its own
				continue
			}
			if sq.Binding != a.Binding {
				sq.Binding, sq.Pane, sq.Terminal, sq.landing, moved = a.Binding, a.routeID(), a.TerminalID, nil, true
				sq.pause(pausedSwitched, "", "")
			}
			o := s.paneObs(a)
			rests := o.phase == sessionPhaseDone || o.phase == sessionPhaseError
			if sq.landing != nil && (!rests || s.landedLocked(a, o.end, now)) {
				sq.landing, moved = nil, true
			}
			if !rests || sq.busy || sq.next() < 0 || now.Before(sq.retry) || !s.landedLocked(a, o.end, now) {
				continue
			}
			if o.phase == sessionPhaseError && o.end.UnixMilli() >= sq.GoAt && !(sq.Items[sq.next()].Ahead && s.justStoppedLocked(a.SID, a.routeID())) {
				sq.pause(pausedError, "", "")
				moved = true
				continue
			}
			sq.busy, sq.end = true, o.end
			due = append(due, a)
		}
		return moved
	})
	if moved {
		s.wakeState()
	}
	for _, a := range due {
		go s.sendQueued(a)
	}
}

// rehomeQueues has each queue whose session agents no longer show go with its
// terminal to the session there now, or with its record into the one that took
// it in, after what waits there.
func rehomeQueues(m map[string]*sessionQueue, agents []AgentView) (moved bool) {
	shown := map[string]bool{}
	for _, a := range agents {
		shown[a.SID] = true
	}
	for sid, sq := range m {
		if shown[sid] || sq.busy {
			continue
		}
		i := slices.IndexFunc(agents, func(a AgentView) bool {
			return a.SID != "" && !a.Stale && (slices.Contains(a.SIDAliases, sid) ||
				a.TerminalID != "" && a.TerminalID == sq.Terminal && a.routeID() == sq.Pane)
		})
		if i < 0 {
			continue
		}
		moved = true
		delete(m, sid)
		if to := m[agents[i].SID]; to != nil {
			to.Items = append(to.Items, sq.Items...)
			to.pause(pausedSwitched, "", "")
		} else {
			m[agents[i].SID] = sq // on another binding than it holds: paused as it is next looked at
		}
	}
	return moved
}

// queueCommand is a's run as its page's commands name it.
func queueCommand(a AgentView) commandTarget {
	if a.ID != "" {
		return commandTarget{SID: a.SID, Binding: a.Binding, ID: a.ID}
	}
	return commandTarget{SID: a.SID, Binding: a.Binding, Machine: a.Machine, PaneID: a.PaneID, WorkspaceID: a.WorkspaceID, TerminalID: a.TerminalID}
}

// sendQueued sends the message a's queue has next, as its page's command
// would (paneCommand's checks and all), once no other command runs there.
func (s *Server) sendQueued(a AgentView) {
	ctx, cancel := context.WithTimeout(context.Background(), queueSend)
	defer cancel()
	t := queueCommand(a)
	defer s.wakeState()
	defer s.withQueues(func(m map[string]*sessionQueue) bool {
		if sq := m[a.SID]; sq != nil {
			sq.busy = false
		}
		return true
	})
	unlock, err := s.commands.lock(ctx, t.lockKeys())
	if err != nil {
		return
	}
	defer unlock()
	var it queuedSend
	input := map[string]any{}
	err = s.withQueues(func(m map[string]*sessionQueue) bool {
		sq := m[a.SID]
		if sq == nil || sq.Binding != a.Binding || sq.next() < 0 ||
			!s.landedLocked(a, sq.end, time.Now()) { // another went in while this waited its turn
			return false
		}
		i := sq.next()
		sq.Items[i].State = queueSending
		it = sq.Items[i]
		input["text"], input["clear"] = it.Text, sq.Clear
		q := queuedPrompt{Kind: a.Kind, Session: a.Session, Since: max(it.At, sq.GoAt)}
		if it.Ahead && s.justStoppedLocked(a.SID, a.routeID()) {
			q.Since = math.MaxInt64 // the stop it came after may be logged late
		}
		input["queued"] = q
		return true
	})
	if it.ID == "" {
		return
	}
	r, asked := commandReply{delivery: "rejected"}, time.Now()
	if err != nil { // not kept as going out: after a restart it would go again
		r.Error = "这条消息没法记到本机数据库里，先没有发送：" + err.Error()
	} else if s.wakeState(); a.Machine != "" && s.queueHolds(ctx, a.PaneID, queuedPrompt{}) != "" {
		r.Code = codeTurnRuns // a node from before the queue asks nothing of a message off it
	} else {
		r = s.runCommand(ctx, "prompt", t, input)
	}
	s.withQueues(func(m map[string]*sessionQueue) bool {
		sq := m[a.SID]
		if sq == nil {
			return false
		}
		i := sq.find(it.ID)
		if i < 0 {
			return false
		}
		switch {
		case r.ok:
			sq.landing, sq.Clear, sq.GoAt = &it, false, asked.UnixMilli() // a round of its own now: how one before ended is past
			sq.Items = slices.Delete(sq.Items, i, i+1)
		case r.delivery != "rejected":
			sq.Items[i].State = queueUnsure
			sq.pause(pausedUnsure, "", "")
		default:
			sq.Items[i].State = ""
			switch r.Code {
			case codeTurnRuns, "target_changed": // the state behind it is on its way
				sq.retry = time.Now().Add(queueRetry)
			case codeTurnStopped:
				sq.pause(pausedStopped, "", "")
			case codeTurnFailed:
				sq.pause(pausedError, "", "")
			default:
				if sq.Paused == "" || it.Ahead {
					sq.pause(pausedFailed, r.Error, r.Code)
				}
			}
		}
		return true
	})
}

// queuedPrompt marks a prompt that came off a queue: it goes in only between
// two rounds, and not after one that was stopped, at the terminal too, or
// failed since it was written or I last said to go on (Since, Unix ms). Kind
// and Session name the log that tells: a node has no bindings.
type queuedPrompt struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Since   int64  `json:"since"`
}

const (
	codeTurnRuns    = "turn_running"
	codeTurnStopped = "turn_stopped"
	codeTurnFailed  = "turn_failed"
)

// queueHolds is why q's message must not go into pane now, "" for no reason.
func (s *Server) queueHolds(ctx context.Context, pane string, q queuedPrompt) string {
	status := ""
	if p := s.personalByID(pane); p != nil {
		status = p.Status
	} else if a, err := s.agentIn(ctx, pane); err == nil {
		status = a.Status
	}
	if status == workerStatusWorking || status == workerStatusBlocked {
		return codeTurnRuns
	}
	if why, at := s.roundCut(q.Kind, q.Session); at >= q.Since {
		return why
	}
	return ""
}

// roundCut is how the last round of session was cut short, by its log here, and
// when (Unix ms): codeTurnStopped, codeTurnFailed, or "" for one that was not.
// ponytail: only Claude Code's and Codex's are read; a stop at another agent's
// own terminal, or its failure, passes for an end.
func (s *Server) roundCut(kind, session string) (why string, at int64) {
	path, format := s.findTranscriptByExplicitID(kind, session)
	fi, err := os.Stat(path)
	if path == "" || err != nil {
		return "", 0
	}
	if format == "codex" {
		switch t, ok := codexLastTurn(path); {
		case ok && t.aborted:
			return codeTurnStopped, t.ended.UnixMilli()
		case ok && t.failed != "":
			return codeTurnFailed, t.ended.UnixMilli()
		}
	}
	if format != "claude" {
		return "", 0
	}
	for _, m := range slices.Backward(logTail(path, fi.Size())) {
		switch {
		case m.Kind == "user" && strings.HasPrefix(m.Text, "[Request interrupted by user"):
			return codeTurnStopped, m.StartedAt
		case m.Kind == "assistant" && m.Error:
			return codeTurnFailed, m.StartedAt
		case m.Kind == "user" || m.Kind == "assistant" || m.Kind == "tool":
			return "", 0
		}
	}
	return "", 0
}

// ---------------------------------------------------------------- the page's part

// peerQueue: POST /api/panes/{id}/queue?binding=, a linked Hub's page on a
// session of this one's; as its own page's queue command, or its stop {op}.
func (s *Server) peerQueue(w http.ResponseWriter, r *http.Request) {
	var input json.RawMessage
	if !decode(w, r, &input) {
		return
	}
	agents := s.paneAgents(r.Context())
	i := slices.IndexFunc(agents, func(a AgentView) bool {
		return a.routeID() == r.PathValue("id") && a.SID != "" && a.Binding == r.URL.Query().Get("binding")
	})
	if i < 0 {
		rejectCommand(w)
		return
	}
	t := queueCommand(agents[i])
	unlock, err := s.commands.lock(r.Context(), t.lockKeys())
	if err != nil {
		return
	}
	defer unlock()
	var in queueInput
	if json.Unmarshal(input, &in) == nil && in.Op == "stop" { // its keys route would leave the queue going
		s.paneCommand(w, r, "interrupt", t, json.RawMessage("{}"))
		return
	}
	s.paneCommand(w, r, "queue", t, input)
}

// commandReply is what a command the Hub ran itself answered. delivery is how
// far its message got (deliveryOf).
type commandReply struct {
	Code     string   `json:"code"`
	Error    string   `json:"error"`
	Unsent   []string `json:"unsent"`   // of a stop: what its round had not taken, nowhere now but here,
	Requeued []string `json:"requeued"` // and what waits in the queue again
	ok       bool
	status   int
	delivery string
}

type replyBuffer struct {
	bytes.Buffer
	header http.Header
	code   int
}

func (b *replyBuffer) Header() http.Header { return b.header }
func (b *replyBuffer) WriteHeader(code int) {
	if b.code == 0 {
		b.code = code
	}
}

// runCommand runs a page's command on t, whose lock the caller holds.
func (s *Server) runCommand(ctx context.Context, action string, t commandTarget, input any) (r commandReply) {
	note := &opNote{}
	w := &replyBuffer{header: http.Header{}}
	req, _ := http.NewRequestWithContext(context.WithValue(ctx, opNoteKey{}, note), http.MethodPost, "/api/session/"+action, http.NoBody)
	in, _ := json.Marshal(input)
	s.paneCommand(w, req, action, t, in)
	code := cmp.Or(w.code, http.StatusOK)
	var v opReply
	json.Unmarshal(w.Bytes(), &v)
	json.Unmarshal(w.Bytes(), &r)
	r.status, r.delivery = code, (&opWriter{note: note, code: code}).deliveryOf(v)
	r.ok = code < 300 && w.Len() > 0 && r.delivery != "rejected" && r.delivery != "unknown"
	if !r.ok && r.Error == "" {
		r.Error = "没能发出这条消息"
	}
	return r
}

// queueInput is what a page asks of a session's queue: add {id, text}, or for
// one that waits (id) take (off, its text back), move {before}, insert or now
// {clear}; or resume {clear}.
type queueInput struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Text   string `json:"text"`
	Before string `json:"before"`
	Clear  bool   `json:"clear"`
}

func queueGone(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "not_queued", "error": "这条消息已经不在队列里，可能刚被发出"})
}

// queueKept answers a change of sid's queue by whether it was kept, with the
// queue as it now is and more.
func (s *Server) queueKept(w http.ResponseWriter, sid string, err error, more map[string]any) {
	s.wakeState()
	code, out := http.StatusOK, map[string]any{"ok": true, "queue": s.queueOf(sid)}
	if err != nil {
		code, out = http.StatusInternalServerError, map[string]any{"code": "queue_unsaved", "error": "队列没能保存：" + err.Error()}
	}
	maps.Copy(out, more)
	writeJSON(w, code, out)
}

// queueEdit runs the parts of in that ask nothing of the agent, so they work
// while its machine is away; handled is false for the others.
func (s *Server) queueEdit(w http.ResponseWriter, t commandTarget, in queueInput) (handled bool) {
	found, text := false, ""
	var err error
	var changed *sessionQueue
	var was sessionQueue
	switch in.Op {
	case "take", "move":
		err = s.withQueues(func(m map[string]*sessionQueue) bool {
			sq := m[t.SID]
			if sq == nil {
				return false
			}
			i := sq.find(in.ID)
			if i < 0 || sq.Items[i].State == queueSending {
				return false
			}
			found, changed, was = true, sq, *sq
			was.Items = slices.Clone(sq.Items)
			it := sq.Items[i]
			text = it.Text
			sq.Items = slices.Delete(sq.Items, i, i+1)
			if in.Op == "move" {
				to := sq.find(in.Before)
				if to < 0 {
					to = len(sq.Items)
				} else if sq.Items[to].State == queueSending {
					to++
				}
				sq.Items = slices.Insert(sq.Items, to, it)
			}
			return true
		})
		if err != nil && found { // as the database still has it
			s.withQueues(func(m map[string]*sessionQueue) bool {
				*changed = was
				m[t.SID] = changed
				return false
			})
		}
	case "resume":
		err = s.withQueues(func(m map[string]*sessionQueue) bool {
			sq := m[t.SID]
			if found = sq != nil && slices.ContainsFunc(sq.Items, func(it queuedSend) bool { return it.State == "" }); !found {
				return false
			}
			sq.goOn(time.Now())
			delete(s.queues.stops, t.SID)
			sq.Clear = in.Clear
			return true
		})
	default:
		return false
	}
	switch {
	case !found && err != nil:
		s.queueKept(w, t.SID, err, nil)
	case !found:
		queueGone(w)
	case in.Op == "take" && err == nil:
		s.queueKept(w, t.SID, err, map[string]any{"text": text})
	default:
		s.queueKept(w, t.SID, err, nil)
	}
	return true
}

// queueSendCommand runs the parts that send, t's run checked by paneCommand and its
// lock held. prompt sends its input as this command's own answer.
func (s *Server) queueSendCommand(w http.ResponseWriter, r *http.Request, t commandTarget, in queueInput, prompt func(input json.RawMessage)) {
	pane := cmp.Or(t.PaneID, t.ID)
	agents := s.paneAgents(r.Context())
	i := slices.IndexFunc(agents, func(a AgentView) bool { return a.routeID() == pane && a.Binding == t.Binding })
	switch in.Op {
	case "add":
		if strings.TrimSpace(in.Text) == "" {
			badCommand(w, "empty message")
			return
		}
		s.queueAdd(w, r, t, pane, in, i >= 0 && s.queueBusy(agents[i], time.Now()), prompt)
	case "insert", "now":
		if i < 0 || agents[i].Actions == nil {
			unavailableCommand(w)
			return
		}
		s.queueJump(w, t, pane, in, agents[i])
	default:
		badCommand(w, "unknown queue op")
	}
}

// agentCommandRe: a command of the agent's terminal, a plugin's included.
var agentCommandRe = regexp.MustCompile(`^\s*(?:/[\w:-]+(?:\s|$)|!)`)

// queueAdd puts in's message last in t's queue, or sends it at once where it
// has nothing to wait for. A command of the agent's terminal never waits here.
func (s *Server) queueAdd(w http.ResponseWriter, r *http.Request, t commandTarget, pane string, in queueInput, busy bool, prompt func(json.RawMessage)) {
	ran, full, waits := false, false, false
	command := agentCommandRe.MatchString(in.Text)
	it := queuedSend{ID: in.ID, Text: in.Text, At: time.Now().UnixMilli()} // the page's own name for it: it knows it by that when no answer comes
	if !opIDRe.MatchString(it.ID) {
		it.ID = newBindingToken()
	}
	err := s.withQueues(func(m map[string]*sessionQueue) bool {
		ran = true
		sq := m[t.SID]
		waits = !command && (busy || sq != nil && (sq.busy || sq.landing != nil || sq.next() >= 0))
		if !waits {
			return false
		}
		if sq == nil {
			sq = &sessionQueue{}
		}
		n := len(in.Text)
		for _, q := range sq.Items {
			n += len(q.Text)
		}
		if sq.find(it.ID) >= 0 { // asked for twice
			return false
		}
		if full = len(sq.Items) >= queueMaxItems || n > queueMaxBytes; full {
			return false
		}
		if len(sq.Items) == 0 {
			sq.Binding, sq.Pane, sq.Terminal = t.Binding, pane, t.TerminalID
		}
		at := len(sq.Items)
		if it.Ahead = s.justStoppedLocked(t.SID, pane); it.Ahead {
			if i := slices.IndexFunc(sq.Items, func(q queuedSend) bool { return q.State == "" && !q.Ahead }); i >= 0 {
				at = i
			}
		}
		sq.Items = slices.Insert(sq.Items, at, it)
		m[t.SID] = sq
		return true
	})
	switch {
	case !ran && err != nil && !command:
		s.queueKept(w, t.SID, err, nil)
	case full:
		writeJSON(w, http.StatusConflict, map[string]any{"code": "queue_full", "error": "排队的消息太多或太长了，先等前面的发出，或直接插入这一条"})
	case !waits:
		b, _ := json.Marshal(map[string]any{"text": in.Text})
		prompt(b)
	default:
		if err != nil { // the page keeps it as a draft: not here as well
			s.withQueues(func(m map[string]*sessionQueue) bool {
				if sq := m[t.SID]; sq != nil {
					sq.Items = slices.DeleteFunc(sq.Items, func(q queuedSend) bool { return q.ID == it.ID })
				}
				return true
			})
			s.queueKept(w, t.SID, err, nil)
			return
		}
		s.queueKept(w, t.SID, err, map[string]any{"queued": it.ID})
	}
}

// queueJump sends message in.ID ahead of the others: into the round under way
// (insert), or at once (now); at rest it just goes, a paused queue staying so.
// Now, Claude Code has it by its own send-now key,
// which leaves running what can go on in the background; another agent's round
// is stopped, and the message goes first as that ends (sendQueues), so that it
// never lands in the round being stopped.
func (s *Server) queueJump(w http.ResponseWriter, t commandTarget, pane string, in queueInput, a AgentView) {
	// Off the queue it is nowhere else, even if the page goes.
	ctx, cancel := context.WithTimeout(context.Background(), queueSend)
	defer cancel()
	busy := s.queueBusy(a, time.Now())
	switch {
	case busy && in.Op == "now" && !(a.Actions.Insert && a.Kind == "claude"):
		s.queueCutIn(w, ctx, t, pane, in.ID)
		return
	case busy && !a.Actions.Insert:
		unavailableCommand(w)
		return
	}
	at, it := -1, queuedSend{}
	err := s.withQueues(func(m map[string]*sessionQueue) bool {
		if sq := m[t.SID]; sq != nil {
			if at = sq.find(in.ID); at >= 0 && sq.Items[at].State == "" {
				sq.Items[at].State, sq.busy = queueSending, true
				it = sq.Items[at]
				return true
			}
		}
		return false
	})
	if it.ID == "" {
		queueGone(w)
		return
	}
	got := commandReply{delivery: "rejected"}
	if err != nil {
		got.Error, got.status = "队列没能保存："+err.Error(), http.StatusInternalServerError
	} else {
		got = s.runCommand(ctx, "prompt", t, map[string]any{"text": it.Text, "clear": in.Clear})
	}
	err = s.withQueues(func(m map[string]*sessionQueue) bool {
		sq := m[t.SID]
		if sq == nil {
			return false
		}
		sq.busy = false
		switch i := sq.find(it.ID); {
		case i < 0:
		case got.ok:
			sq.Items = slices.Delete(sq.Items, i, i+1)
		case got.delivery == "rejected":
			sq.Items[i].State = ""
		default:
			sq.Items[i].State = queueUnsure
			sq.pause(pausedUnsure, "", "")
		}
		return true
	})
	if !got.ok {
		s.wakeState()
		writeJSON(w, max(got.status, http.StatusConflict), map[string]any{"code": got.Code, "error": got.Error, "delivery": got.delivery})
		return
	}
	if busy && in.Op == "now" {
		s.hurryClaude(ctx, t, pane)
	}
	s.queueKept(w, t.SID, err, nil)
}

var hurryStep = 300 * time.Millisecond

// hurryClaude has the Claude Code in pane take the message just typed there at
// once. Its key only does so once the message has left the input box, whatever
// the screen offers for one sent earlier; it is pressed again while the screen
// still offers it. A message never offered was taken before that.
func (s *Server) hurryClaude(ctx context.Context, t commandTarget, pane string) {
	pressed := false
	for end, quiet := time.Now().Add(5*time.Second), 0; time.Now().Before(end); time.Sleep(hurryStep) {
		if typed, seen, err := s.inputBox(ctx, pane); err != nil || !seen || typed != "" {
			continue
		}
		r := s.runCommand(ctx, "send-now", t, struct{}{})
		switch {
		case r.Code == "not_queued":
			if quiet++; pressed || quiet >= 4 {
				return
			}
		case !r.ok:
			return
		default:
			pressed = true
			time.Sleep(hurryStep) // its screen follows
		}
	}
}

// queueCutIn stops the round under way and has message id go first after it,
// then what that round had not taken yet (requeue), then the others.
func (s *Server) queueCutIn(w http.ResponseWriter, ctx context.Context, t commandTarget, pane, id string) {
	waits := false
	s.withQueues(func(m map[string]*sessionQueue) bool {
		if sq := m[t.SID]; sq != nil {
			i := sq.find(id)
			waits = i >= 0 && sq.Items[i].State == ""
		}
		return false
	})
	if !waits {
		queueGone(w)
		return
	}
	var stopped commandReply
	if s.queueHolds(ctx, pane, queuedPrompt{}) == codeTurnRuns { // at rest its Ctrl-C would quit some agents
		if stopped = s.runCommand(ctx, "interrupt", t, struct{}{}); stopped.status >= 300 {
			writeJSON(w, stopped.status, map[string]any{"code": stopped.Code, "error": stopped.Error})
			return
		}
	}
	found := false
	err := s.withQueues(func(m map[string]*sessionQueue) bool {
		sq := m[t.SID]
		if sq == nil {
			return false
		}
		i := sq.find(id)
		if found = i >= 0; !found {
			return false
		}
		it := sq.Items[i]
		sq.Items = slices.Insert(slices.Delete(sq.Items, i, i+1), 0, it)
		sq.goOn(time.Now().Add(queueCutting)) // the stop just made holds nothing either,
		delete(s.queues.stops, t.SID)         // and what I write next waits behind the others
		return true
	})
	if !found {
		queueGone(w)
		return
	}
	s.queueKept(w, t.SID, err, map[string]any{"requeued": stopped.Requeued, "unsent": stopped.Unsent})
}
