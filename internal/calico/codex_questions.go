package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A Codex session can ask the human questions and keep working. Its TUI only
// counts them under the queued inputs ("? 1 question · ⇧← to answer"), so no
// screen dialog shows them; the rollout says what they ask and whether they
// are still open:
//
//	asked:    event_msg item_completed, item {type: AgentMessage, id: call_X,
//	          delivery: async, questions: [{title, options}]}
//	answered: a user message <send_user_message_question_reply>[{questionItemId,
//	          question, answer}]</send_user_message_question_reply>, whose
//	          questionItemId is the JSON text ["request_user_input_async","call_X",i]
//	dropped:  the turn that asked it was stopped (turn_aborted), or a message
//	          of the human's says something else (codexOwnWords)
//
// The tool call's own output ({"accepted":true}) is no answer.
//
// It can also ask and wait: the daemon puts such questions to Calico as it
// does its requests for leave (codex_asks.go), and takes their answers the
// same way (codexAsk). They show as the others do, ahead of them.

type codexQuestion struct {
	Call    string   `json:"call"`
	Index   int      `json:"index"`
	Title   string   `json:"title"`
	Options []string `json:"options,omitempty"`
	Details []string `json:"details,omitempty"` // what each option means, if told
	Secret  bool     `json:"secret,omitempty"`  // its answer is not to be shown
	// Interaction is its call's showing (interactions.go): a call's questions
	// are one request, answered together.
	Interaction *Interaction `json:"interaction,omitempty"`
	turn        string
	at          time.Time // when it came, zero if not told
}

const (
	codexReplyOpen  = "<send_user_message_question_reply>"
	codexReplyClose = "</send_user_message_question_reply>"
	codexAskKind    = "request_user_input_async"
)

// codexAskMethod is the daemon's request that carries questions a turn waits on.
const codexAskMethod = "item/tool/requestUserInput"

type askedID struct {
	ID     string `json:"id"`
	Secret bool   `json:"isSecret"`
}

type codexAskedQuestion struct {
	askedID
	Question string `json:"question"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
}

// codexAsk is one such request, open till the daemon says it is over.
type codexAsk struct {
	pane, call string // call: as pages name it, never one of the rollout's
	ids        []string
	qs         []codexQuestion
	answer     func(ctx context.Context, answers []string) error // one for each of qs
	listed     atomic.Bool                                       // its card is out: its terminal's menu need not show
}

const (
	codexWaitMark = "wait:"
	codexNoteMark = "user_note: "
)

func newCodexAsk(pane, item string, asked []codexAskedQuestion) *codexAsk {
	a, now := &codexAsk{pane: pane, call: codexWaitMark + item}, time.Now()
	for i, q := range asked {
		it := codexQuestion{Call: a.call, Index: i, Title: strings.TrimSpace(q.Question), Secret: q.Secret, at: now}
		for _, o := range q.Options {
			it.Options, it.Details = append(it.Options, o.Label), append(it.Details, o.Description)
		}
		a.ids, a.qs = append(a.ids, q.ID), append(a.qs, it)
	}
	return a
}

// reply is answers as Codex takes them: an option's label, or the human's own
// words the way its terminal sends them.
func (a *codexAsk) reply(answers []string) any {
	by := map[string]any{}
	for i, s := range answers {
		if !slices.Contains(a.qs[i].Options, s) {
			s = codexNoteMark + s
		}
		by[a.ids[i]] = map[string]any{"answers": []string{s}}
	}
	return map[string]any{"answers": by}
}

// codexAnswersDisplay gives m's questions the answers out has for them (reply's
// shape), and is those in words; anything else as it is.
func codexAnswersDisplay(m *Message, out string) string {
	var r struct {
		Answers map[string]struct {
			Answers []string `json:"answers"`
		} `json:"answers"`
	}
	if json.Unmarshal([]byte(out), &r) != nil || len(r.Answers) == 0 {
		return out
	}
	var lines []string
	qa := slices.Clone(m.QA) // grouped copies of m share the one it has
	for i, q := range m.asked {
		said := slices.Clone(r.Answers[q.ID].Answers)
		for j := range said {
			if said[j] = strings.TrimPrefix(said[j], codexNoteMark); q.Secret {
				said[j] = "••••••"
			}
		}
		qa[i].Answer = strings.Join(said, "、")
		lines = append(lines, qa[i].Question+" → "+qa[i].Answer)
	}
	m.QA = qa
	return strings.Join(lines, "\n")
}

type codexWaits struct {
	mu sync.Mutex
	by map[string][]*codexAsk // local pane → oldest first
}

func (h *codexWaits) of(pane string) []*codexAsk {
	local, machine := split(pane)
	if machine != "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.by[local])
}

// listed: a card shows what pane's turn waits on.
func (h *codexWaits) listed(pane string) bool {
	return slices.ContainsFunc(h.of(pane), func(a *codexAsk) bool { return a.listed.Load() })
}

// waitingDialog is the first question v's turn waits on, as a dialog the to-do
// queue, the notifications and the reminders know one by: its card, in the
// session, takes the answer.
func waitingDialog(v *AgentView) *Approval {
	for _, q := range v.Questions {
		if strings.HasPrefix(q.Call, codexWaitMark) {
			return &Approval{ID: q.Call, Question: q.Title, Interaction: q.Interaction, InSession: true, question: true, asked: q.at}
		}
	}
	return nil
}

func (s *Server) putCodexAsk(a *codexAsk) {
	s.waits.mu.Lock()
	if s.waits.by == nil {
		s.waits.by = map[string][]*codexAsk{}
	}
	s.waits.by[a.pane] = append(s.waits.by[a.pane], a)
	s.waits.mu.Unlock()
	s.desk.tell()
}

// dropCodexAsk takes a, which is over, off; one gone already is let be.
func (s *Server) dropCodexAsk(a *codexAsk) {
	s.waits.mu.Lock()
	had := s.waits.by[a.pane]
	left := slices.DeleteFunc(slices.Clone(had), func(o *codexAsk) bool { return o == a })
	if s.waits.by[a.pane] = left; len(left) == 0 {
		delete(s.waits.by, a.pane)
	}
	s.waits.mu.Unlock()
	if len(left) < len(had) {
		s.desk.redraw(s, a.pane)
	}
}

type codexAnswer struct {
	QuestionItemID string `json:"questionItemId"`
	Question       string `json:"question"`
	Answer         string `json:"answer"`
}

// parseCodexReply reads a user message that answers questions; ok is false
// for any other message.
func parseCodexReply(text string) (rs []codexAnswer, ok bool) {
	body, ok := strings.CutPrefix(strings.TrimSpace(text), codexReplyOpen)
	if !ok {
		return nil, false
	}
	if body, ok = strings.CutSuffix(body, codexReplyClose); !ok {
		return nil, false
	}
	if json.Unmarshal([]byte(body), &rs) != nil || len(rs) == 0 {
		return nil, false
	}
	return rs, true
}

// item is the question a reply answers: its call and index.
func (r codexAnswer) item() (call string, i int, ok bool) {
	var id []json.RawMessage
	var kind string
	if json.Unmarshal([]byte(r.QuestionItemID), &id) != nil || len(id) != 3 ||
		json.Unmarshal(id[0], &kind) != nil || json.Unmarshal(id[1], &call) != nil || json.Unmarshal(id[2], &i) != nil {
		return "", 0, false
	}
	return call, i, kind == codexAskKind && call != ""
}

func codexAnswerKey(call string, i int) string { return call + "/" + strconv.Itoa(i) }

// codexReplyText is the message that answers qs, in the order given, the way
// Codex's own TUI writes it.
func codexReplyText(qs []codexQuestion, answers []string) string {
	rs := make([]codexAnswer, len(qs))
	for i, q := range qs {
		id, _ := json.Marshal([]any{codexAskKind, q.Call, q.Index})
		rs[i] = codexAnswer{QuestionItemID: string(id), Question: q.Title, Answer: answers[i]}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // as Codex writes it: "<" stays "<"
	enc.Encode(rs)
	return codexReplyOpen + strings.TrimSpace(b.String()) + codexReplyClose
}

// codexReplyDisplay is an answer message in words instead of its protocol
// text, and the questions its answers go to.
func codexReplyDisplay(text string) (shown string, to []askReply, ok bool) {
	rs, ok := parseCodexReply(text)
	if !ok {
		return "", nil, false
	}
	lines := make([]string, len(rs))
	for i, r := range rs {
		answer := strings.TrimSpace(r.Answer)
		lines[i] = strings.TrimSpace(r.Question) + " → " + answer
		call, n, _ := r.item() // one that names no question finds no card
		to = append(to, askReply{codexAskStep(call), n, answer})
	}
	return strings.Join(lines, "\n"), to, true
}

// codexAskStep is the StepID of the ask that call made.
func codexAskStep(call string) string { return "ask:" + call }

// codexQuestionScan is how far a rollout has been read for questions, which
// are still open and what answers it recorded, and for its permission mode.
type codexQuestionScan struct {
	size    int64
	mod     time.Time
	offset  int64
	partial bool   // offset may be mid-line
	thread  string // the rollout's own: questions a fork copied from another thread are not its
	turn    string // the turn its last task_started began
	open    []codexQuestion
	passed  []codexQuestion   // what the message just read ended, till the next line tells when it was sent
	answers map[string]string // codexAnswerKey → the answer recorded for it
	perm    string            // the permission mode it is in (codexLinePerm)
	copied  bool              // copied parent turns: use the pane's recorded launch permission
}

var codexQuestionScans = struct {
	sync.Mutex
	m map[string]*codexQuestionScan
}{m: map[string]*codexQuestionScan{}}

// A new rollout is read from its last 32 MB: a question asked before that and
// never answered is not seen. Read further back if long sessions miss one.
const codexQuestionScanMax = 32 << 20

// codexQuestionScanned brings the scan of the rollout at path up to date and
// hands it to f; f is not called when the rollout can't be found. A rollout
// is read once, then only what was appended since; an unchanged one is not
// read at all, so state passes can ask on every build. One lock serves all
// rollouts; make it per file if many panes queue on it.
func codexQuestionScanned(path string, f func(*codexQuestionScan)) {
	if path == "" {
		return
	}
	fi, err := tccPermGuard.stat(path)
	if err != nil {
		return
	}
	codexQuestionScans.Lock()
	defer codexQuestionScans.Unlock()
	sc := codexQuestionScans.m[path]
	if sc == nil || fi.Size() < sc.offset { // new, or rewritten
		if len(codexQuestionScans.m) >= 256 {
			clear(codexQuestionScans.m)
		}
		sc = &codexQuestionScan{offset: max(fi.Size()-codexQuestionScanMax, 0), thread: sessionID("path", path), answers: map[string]string{}}
		sc.partial = sc.offset > 0
		codexQuestionScans.m[path] = sc
	}
	if sc.size != fi.Size() || !sc.mod.Equal(fi.ModTime()) {
		if file, err := tccPermGuard.open(path); err == nil {
			sc.read(file)
			file.Close()
			sc.size, sc.mod = fi.Size(), fi.ModTime()
		}
	}
	f(sc)
}

// codexQuestionsOn is what the rollout at path asks the human and nobody
// answered yet, oldest first, for the Codex in pane, each with its call's
// showing; a call the rollout no longer holds open has closed, as its record
// tells (ended). A call some of whose questions were answered in its
// terminal is another request, the rest: its version counts them.
func (s *Server) codexQuestionsOn(pane, path string) (qs []codexQuestion) {
	collect := func(sc *codexQuestionScan) {
		var seen []askSeen
		for _, a := range s.waits.of(pane) {
			qs = append(qs, a.qs...)
			a.listed.Store(true)
		}
		qs = append(qs, sc.open...)
		for _, q := range append(slices.Clone(qs), sc.passed...) {
			if !slices.ContainsFunc(seen, func(x askSeen) bool { return x.native == q.Call }) {
				seen = append(seen, askSeen{native: q.Call, version: 1})
			}
		}
		for k := range sc.answers {
			if i := slices.IndexFunc(seen, func(x askSeen) bool { return strings.HasPrefix(k, x.native+"/") }); i >= 0 {
				seen[i].version++
			}
		}
		its := s.showAsks(pane, askNative, seen, true, sc.ended)
		for i := range qs {
			it := its[slices.IndexFunc(seen, func(x askSeen) bool { return x.native == qs[i].Call })]
			qs[i].Interaction = &it
		}
		// A message on its way ends them once the rollout has it: till then they are only not shown, their
		// showings as they were, should it not go through.
		for _, m := range s.threads.waiting(sc.thread) {
			if codexOwnWords(m.text) {
				qs = slices.DeleteFunc(qs, func(q codexQuestion) bool {
					return !strings.HasPrefix(q.Call, codexWaitMark) && !q.at.After(m.at)
				})
			}
		}
	}
	if path == "" && strings.HasPrefix(pane, "local-") {
		collect(&codexQuestionScan{})
	} else {
		codexQuestionScanned(path, collect)
	}
	return qs
}

func (s *Server) nativeCodexQuestions(id string) []codexQuestion {
	p := s.personalByID(id)
	if p == nil {
		return nil
	}
	path, _ := s.findTranscriptByExplicitID("codex", p.Session)
	return s.codexQuestionsOn(id, path)
}

// ended is how call r, no longer open as it showed, went as the rollout
// records it: answered with the reply Calico sent it (its record's answer),
// answered otherwise, in whole or part, or dropped unanswered.
func (sc *codexQuestionScan) ended(r *askRec) string {
	if strings.HasPrefix(r.Native, codexWaitMark) { // the daemon tells that it is over, not how
		return askGone
	}
	if r.answer != "" && sc.recorded(r.answer) {
		return askAnswered
	}
	for k := range sc.answers {
		if strings.HasPrefix(k, r.Native+"/") {
			return askElsewhere
		}
	}
	return askExpired
}

// recorded: the rollout records reply, a reply message (codexReplyText), as
// the answers to the questions it answers.
func (sc *codexQuestionScan) recorded(reply string) bool {
	rs, ok := parseCodexReply(reply)
	for _, r := range rs {
		call, i, _ := r.item()
		if got, seen := sc.answers[codexAnswerKey(call, i)]; !seen || got != r.Answer {
			return false
		}
	}
	return ok
}

// read takes in the complete lines from offset on; a line still being
// written is read next time.
func (sc *codexQuestionScan) read(f *os.File) {
	if sc.size == 0 || sc.offset == 0 {
		head, err := readCodexHead(f)
		sc.copied = err != nil || head.copiedFork() || head.id != "" && sc.thread != "" && head.id != sc.thread
	}
	if _, err := f.Seek(sc.offset, io.SeekStart); err != nil {
		return
	}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		sc.offset += int64(len(line))
		if sc.partial {
			sc.partial = false
			continue
		}
		sc.line(line)
	}
}

var (
	codexAskMark   = []byte(`"delivery":"async"`)
	codexReplyMark = []byte("send_user_message_question_reply") // "<" may be escaped
	codexScanMarks = [][]byte{codexAskMark, codexReplyMark, []byte(`"task_started"`), []byte(`"turn_aborted"`),
		[]byte(`"role":"user"`), []byte(`"type":"UserMessage"`)}
)

// codexOwnWords: text, sent to Codex, is the human's own words, not an answer
// to its questions or a prompt of Calico's. Whatever they say, the questions
// asked before are no longer waited on.
func codexOwnWords(text string) bool {
	_, reply := parseCodexReply(text)
	return !reply && !isSystemRetryPrompt(text)
}

func (sc *codexQuestionScan) line(line []byte) {
	passed := sc.passed
	sc.passed = nil
	if !sc.copied {
		sc.perm = cmp.Or(codexLinePerm(line), sc.perm)
	}
	if !slices.ContainsFunc(codexScanMarks, func(mark []byte) bool { return bytes.Contains(line, mark) }) {
		return
	}
	var e struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type     string          `json:"type"`
			Role     string          `json:"role"`
			ThreadID string          `json:"thread_id"`
			TurnID   string          `json:"turn_id"`
			Content  json.RawMessage `json:"content"`
			Item     struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				ClientID  string          `json:"client_id"`
				Delivery  string          `json:"delivery"`
				Content   json.RawMessage `json:"content"`
				Questions []struct {
					Title   string   `json:"title"`
					Options []string `json:"options"`
				} `json:"questions"`
			} `json:"item"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	p := e.Payload
	switch {
	case e.Type == "event_msg" && p.Type == "task_started":
		sc.turn = p.TurnID
	case e.Type == "event_msg" && p.Type == "turn_aborted":
		turn := cmp.Or(p.TurnID, sc.turn)
		sc.open = slices.DeleteFunc(sc.open, func(q codexQuestion) bool { return q.turn == turn })
	case e.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "AgentMessage" && p.Item.Delivery == "async" && p.Item.ID != "":
		if p.ThreadID != "" && sc.thread != "" && p.ThreadID != sc.thread {
			return
		}
		for i, q := range p.Item.Questions {
			title := strings.TrimSpace(q.Title)
			if title == "" || slices.ContainsFunc(sc.open, func(o codexQuestion) bool { return o.Call == p.Item.ID && o.Index == i }) {
				continue
			}
			q := codexQuestion{Call: p.Item.ID, Index: i, Title: title, Options: q.Options, turn: cmp.Or(p.TurnID, sc.turn)}
			if ms := parseTimestampMs(e.Timestamp); ms > 0 {
				q.at = time.UnixMilli(ms)
			}
			sc.open = append(sc.open, q)
		}
	case e.Type == "response_item" && p.Type == "message" && p.Role == "user":
		sc.answered(textOf(p.Content))
		var blocks []struct {
			Text string `json:"text"`
		}
		json.Unmarshal(p.Content, &blocks)
		own := false
		for _, b := range blocks {
			own = own || !noise(b.Text) && codexOwnWords(b.Text)
		}
		if own {
			sc.passed, sc.open = sc.open, nil
		}
	case e.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "UserMessage": // the same one, right after
		text := textOf(p.Item.Content)
		sc.answered(text)
		if at := codexSentAt(p.Item.ClientID); at > 0 && codexOwnWords(text) { // one asked since it was sent is still to be seen
			sc.open = slices.DeleteFunc(append(passed, sc.open...), func(q codexQuestion) bool { return q.at.UnixMilli() <= at })
		}
	}
}

// answered closes the questions a user message answers and keeps its answers.
func (sc *codexQuestionScan) answered(text string) {
	rs, ok := parseCodexReply(text)
	if !ok {
		return
	}
	for _, r := range rs {
		if call, i, ok := r.item(); ok {
			sc.open = slices.DeleteFunc(sc.open, func(q codexQuestion) bool { return q.Call == call && q.Index == i })
			sc.answers[codexAnswerKey(call, i)] = r.Answer
		}
	}
}

// codexPaneRollout is a local Codex pane's rollout: a pane Calico started
// follows its title's thread (none yet after /new), never the titles
// snapshot's older rollout.
func (s *Server) codexPaneRollout(local string, titles map[string]paneSession) string {
	if path, bound := s.codexTitleTranscript(local); bound {
		return path
	}
	return titles[local].rollout
}

// codexPaneOn reports whether the Codex in pane, as agent.get says now, runs
// rollout's thread: herdr's session for it or the thread its title ends with
// (maybe clipped) names it, nothing names another, and a thread confirmed for
// the pane is the same one.
func (s *Server) codexPaneOn(pane string, a agentDetail, rollout string) bool {
	return s.codexPaneRuns(pane, a, sessionID("path", rollout))
}

// codexPaneRuns is codexPaneOn for a thread by its id.
func (s *Server) codexPaneRuns(pane string, a agentDetail, thread string) bool {
	if canonicalSessionKind(deref(a.Agent)) != "codex" || thread == "" {
		return false
	}
	if p, ok := s.codexTitleFor(pane); ok && p.id != "" && p.id != thread {
		return false
	}
	sess := ""
	if a.Session != nil {
		sess = sessionID(a.Session.Kind, a.Session.Value)
	}
	_, prefix := codexTitleThread(a.TerminalTitle)
	return (sess != "" || prefix != "") && (sess == "" || sess == thread) && strings.HasPrefix(thread, prefix)
}

// An answer typed into a pane holds its call's showing (askLedger.claim)
// until Codex records it or codexReplyHold runs out, so a second click or
// tab can't send it twice.
var (
	codexReplyHold    = 2 * time.Minute
	codexReplyConfirm = 8 * time.Second
	codexReplyPoll    = 300 * time.Millisecond
)

// answerCodexQuestions sends the answers to one call's open questions to the
// Codex that asked them, as Codex's own reply message (typed into its pane,
// unless the shared daemon runs it), and waits for the rollout to record that
// reply: 200 once it has, 202 when it went but no such record shows yet. A
// turn that waits on them (codexAsk) takes them itself. It refuses unless, as
// things are just before, the pane's actions take answers (paneActions), it runs
// the thread that asked, the answers are for exactly the questions of that
// call still open, on the showing the page saw (interaction, if it names
// one), none was already sent (claim), and, to type it, the screen shows an
// empty input box (no dialog, no draft to glue it to). Commands on its session
// wait their turn.
func (s *Server) answerCodexQuestions(w http.ResponseWriter, r *http.Request) {
	type pick struct {
		Index  int    `json:"index"`
		Answer string `json:"answer"`
	}
	var body struct {
		Call        string `json:"call"`
		Interaction string `json:"interaction"`
		Answers     []pick `json:"answers"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	local, machine := split(id)
	if machine != "" || body.Call == "" || len(body.Answers) == 0 ||
		slices.ContainsFunc(body.Answers, func(a pick) bool { return strings.TrimSpace(a.Answer) == "" }) {
		writeJSON(w, 400, map[string]any{"error": "每个问题都需要一个回答"})
		return
	}
	done, ok := s.holdSend(w, id)
	if !ok {
		return
	}
	defer done()
	ctx := r.Context()
	unlock, err := s.lockPane(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	refuse := func(code int, key, msg, why string) {
		body := map[string]any{"code": key, "error": msg}
		if why != "" {
			body["state"] = why
		}
		writeJSON(w, code, body)
	}
	refused := func(why string) {
		code := map[string]string{askSending: "question_sending", askChanged: "question_changed"}[why]
		refuse(409, cmp.Or(code, "question_gone"), askSaid[why], why)
	}

	var rollout string
	if strings.HasPrefix(id, "local-") {
		p := s.personalByID(id)
		if p == nil || p.Kind != "codex" {
			unavailableCommand(w)
			return
		}
		rollout, _ = s.findTranscriptByExplicitID("codex", p.Session)
	} else {
		var info struct {
			Agent agentDetail `json:"agent"`
		}
		if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": id}, &info); err != nil {
			fail(w, err)
			return
		}
		if !s.answersHere(id, info.Agent) {
			unavailableCommand(w)
			return
		}
		rollout = s.codexPaneRollout(local, s.titlesFor("", ctx))
		if !s.codexPaneOn(id, info.Agent, rollout) {
			refuse(409, "question_gone", "这个终端已经不在提问的 Codex 会话里，回答没有发送", askGone)
			return
		}
	}
	// Exactly the questions of the call open now, each answered once.
	open := func() (qs []codexQuestion, answers []string, why string) {
		for _, q := range s.codexQuestionsOn(id, rollout) {
			if q.Call == body.Call {
				qs = append(qs, q)
			}
		}
		if len(qs) == 0 {
			return nil, nil, s.asks.gone(cmp.Or(body.Interaction, s.asks.last(id, askNative, body.Call)))
		}
		answers = make([]string, len(qs))
		for i, q := range qs {
			j := slices.IndexFunc(body.Answers, func(a pick) bool { return a.Index == q.Index })
			if j < 0 || len(body.Answers) != len(qs) {
				return nil, nil, askChanged
			}
			answers[i] = body.Answers[j].Answer
		}
		return qs, answers, ""
	}
	qs, answers, why := open()
	if why != "" {
		refused(why)
		return
	}
	var wait *codexAsk
	for _, a := range s.waits.of(id) {
		if a.call == body.Call {
			wait = a
		}
	}
	drv := s.driverOf(ctx, id)
	_, pasted := drv.(terminalDriver)
	if pasted && wait == nil {
		// Only into an input box seen empty: a dialog, a draft, or a box not
		// seen at all (one it can't read) is left alone.
		rr, err := s.herdr.Read(ctx, id, "visible", "ansi", 0)
		if err != nil {
			fail(w, err)
			return
		}
		switch typed, _, box := promptBox(rr.Text); {
		case !box && screenAsks(stripANSI(rr.Text)):
			refuse(409, "agent_blocked", "终端正在显示审批或菜单，先处理它再回答", "")
			return
		case !box:
			refuse(409, "input_unready", "终端里没看到 Codex 的输入框，回答没有发送", "")
			return
		case typed != "":
			refuse(409, "input_pending", "终端输入框里有还没发送的文字：「"+clip(typed, 200)+"」，为免改动它，回答没有发送", "")
			return
		}
	}
	// The human may have answered in the terminal while its screen was read:
	// as the rollout tells right before the keys go, on the showing seen above.
	want := cmp.Or(body.Interaction, qs[0].Interaction.ID)
	if qs, answers, why = open(); why != "" {
		refused(why)
		return
	}
	it := *qs[0].Interaction
	if why := s.asks.claim(want, it, time.Now()); why != "" {
		refused(why)
		return
	}
	asked := time.Now()
	went := func() {
		unlock()
		s.seen.noteSent(id, asked)
		if s.sup != nil {
			s.sup.touchPaneActivity(id)
		}
	}
	if wait != nil {
		if wait.answer(ctx, answers) != nil { // no one took it
			s.asks.settle(it.ID, "", askAgain, time.Now())
			s.dropCodexAsk(wait)
			refused(askGone)
			return
		}
		s.asks.settle(it.ID, "", askAnswered, time.Now())
		s.dropCodexAsk(wait)
		went()
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if noteOf(ctx) == nil { // to tell a paste refused from one that went in before its Enter failed
		ctx = context.WithValue(ctx, opNoteKey{}, &opNote{})
	}
	reply := codexReplyText(qs, answers)
	if pasted {
		opSending(ctx)
		err = s.herdr.sendBracketedPrompt(ctx, id, reply)
	} else {
		err = drv.Send(ctx, reply)
	}
	if err != nil {
		if sendRefused(err) && !opWrote(ctx) || noteOf(ctx).get() == "" {
			s.asks.settle(it.ID, "", askAgain, time.Now())
		}
		fail(w, err)
		return
	}
	s.asks.settle(it.ID, reply, "", time.Now())
	went()
	// Delivered only once the rollout records this very reply.
	recorded := func() (ok bool) {
		codexQuestionScanned(rollout, func(sc *codexQuestionScan) { ok = sc.recorded(reply) })
		return ok
	}
	for deadline := time.Now().Add(codexReplyConfirm); time.Now().Before(deadline); {
		if recorded() {
			s.asks.settle(it.ID, "", askAnswered, time.Now())
			s.wakeState()
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(codexReplyPoll):
		}
	}
	writeJSON(w, 202, map[string]any{"ok": false, "code": "unconfirmed", "error": "回答已送出，Codex 还没记录它；记录后问题会自动消失"})
}

// answersHere: pane's actions, as the Codex herdr tells there runs now,
// take its questions (paneActions' Answer: a local personal Codex).
func (s *Server) answersHere(pane string, a agentDetail) bool {
	name := deref(a.Name)
	owned := name == routerName
	if sp := s.sup; sp != nil {
		sp.mu.Lock()
		owned = owned || sp.st != nil && sp.paneWorkerLocked(pane) != nil
		sp.mu.Unlock()
	}
	f := paneFacts{kind: deref(a.Agent), machine: machineOf(pane), agent: true, owned: owned, system: isHubSystemName(name), node: s.node}
	acts := paneActions(f)
	return acts != nil && acts.Answer
}
