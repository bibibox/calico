package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What the page may do with messages a busy agent has not taken yet: have them
// taken now (Claude Code, Codex), or take one back (Claude Code: Up takes all
// its queue back into the input box; the rest are sent again). Both go by keys
// into its terminal, so each first sees on screen that a message waits: the
// same keys mean something else when none does (Codex's Esc interrupts).

var (
	// Claude Code names the keys its terminal can tell apart and the user bound: ctrl+enter, ctrl+x ctrl+s.
	claudeQueuedRe = regexp.MustCompile(`^ *⎿ +Queued · ((?:(?:ctrl|alt|shift)\+)+[a-z0-9]+(?: (?:ctrl|alt|shift)\+[a-z0-9]+)?) to send now *$`)
	codexPendingRe = regexp.MustCompile(`^• Messages to be submitted after next tool call \(press esc to interrupt and send immediately\)`)
)

// sendNowKeys are the keys that have kind's waiting messages taken now, by
// what its screen offers right over its input box; nil: nothing waits. The
// same words quoted in the conversation have more of it below them.
func sendNowKeys(kind, screen string) []string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(screen, "\r", ""), "\u00a0", " "), "\n")
	var rules []int
	for i, l := range lines {
		if isBoxTop(l) {
			rules = append(rules, i)
		}
	}
	mark := map[string]string{"claude": "❯", "codex": "›"}[kind]
	if n := len(rules); mark == "" || n < 2 || !strings.HasPrefix(lines[rules[n-2]+1], mark) {
		return nil
	}
	over := lines[:rules[len(rules)-2]]
	for i := len(over) - 1; i >= 0; i-- {
		l := over[i]
		if kind == "claude" {
			if m := claudeQueuedRe.FindStringSubmatch(l); m != nil {
				return strings.Fields(m[1])
			}
			if strings.HasPrefix(l, "⏺") || strings.HasPrefix(l, "❯") {
				return nil
			}
			continue
		}
		if strings.HasPrefix(l, "• Messages to be submitted") {
			end := i + 1
			for end < len(over) && strings.HasPrefix(over[end], "  ") && !strings.HasPrefix(strings.TrimSpace(over[end]), "↳") {
				end++ // a narrow pane wraps the offer
			}
			if codexPendingRe.MatchString(strings.Join(strings.Fields(strings.Join(over[i:end], " ")), " ")) {
				return []string{"esc"}
			}
			return nil
		}
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "• Queued follow-up inputs") {
			return nil
		}
	}
	return nil
}

// claudeQueueShown: Claude Code's screen shows messages waiting in its queue,
// its input box empty: Up takes them back.
func claudeQueueShown(screen string) bool {
	return strings.Contains(screen, "\n❯\u00a0Press up to edit queued messages") || sendNowKeys("claude", screen) != nil
}

func nothingQueued(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": "not_queued", "error": "这条消息已经不在等待送达，可能刚被取走"})
}

// queueAgent is the agent in pane and its screen.
func (s *Server) queueAgent(ctx context.Context, pane string) (agentDetail, string, error) {
	a, err := s.agentIn(ctx, pane)
	if err != nil {
		return a, "", err
	}
	res, err := s.herdr.Read(ctx, pane, "detection", "text", 0)
	return a, res.Text, err
}

func (s *Server) paneKeys(ctx context.Context, pane string, keys ...string) error {
	return s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": keys}, nil)
}

// sendQueuedNow: POST /api/panes/{id}/send-now {}. unsent: what it took back
// from the agent and could not send again.
func (s *Server) sendQueuedNow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	done, ok := s.holdSend(w, id)
	if !ok {
		return
	}
	defer done()
	ctx := context.WithoutCancel(r.Context()) // what it takes back is nowhere else, even if the page goes
	unsent, err := s.driverOf(ctx, id).SendNow(ctx)
	switch {
	case err == errNoneQueued:
		nothingQueued(w)
		return
	case err != nil && len(unsent) == 0:
		fail(w, err)
		return
	}
	if s.sup != nil {
		s.sup.touchPaneActivity(id)
	}
	writeJSON(w, 200, sentBack(unsent, err))
}

var withdrawWait = 3 * time.Second

// withdrawQueued: POST /api/panes/{id}/withdraw {at, text, words}: takes the
// queued message enqueued at `at` with text back out of a Claude Code's queue
// and sends the others again, in order. words: what the page sent for some of
// them, by their time (the queue has no path of a pasted image). It runs on
// though the page goes, no other send into the pane meanwhile. unsent: those
// that could not be sent again; unsure: one that may have been; taken: the
// message was gone by then.
func (s *Server) withdrawQueued(w http.ResponseWriter, r *http.Request) {
	var body struct {
		At    int64            `json:"at"`
		Text  string           `json:"text"`
		Words map[int64]string `json:"words"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := r.PathValue("id")
	done, ok := s.holdPane(id, false)
	if !ok {
		rejectCommand(w)
		return
	}
	defer done()
	turn := s.sendTurn(id)
	turn.Lock()
	defer turn.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	a, screen, err := s.queueAgent(ctx, id)
	if err != nil {
		fail(w, err)
		return
	}
	var tr *transcript
	if deref(a.Agent) == "claude" {
		tr = s.transcriptFor(id, id, a, map[string]*transcript{})
	}
	if tr == nil {
		unavailableCommand(w)
		return
	}
	tr.openView()
	tr.popped = nil // an earlier withdrawal's, long settled
	target := queuedMsg{Text: body.Text, At: body.At}
	is := func(q queuedMsg) bool { return q.At == target.At && q.Text == target.Text }
	before := slices.Clone(tr.queued)
	if !slices.ContainsFunc(before, is) || !claudeQueueShown(screen) {
		nothingQueued(w)
		return
	}
	lost := func(q queuedMsg) bool { // an image to send again, its path, as the page sent it, unknown
		return q.Image && !is(q) && !strings.Contains(body.Words[q.At], "附件：\n")
	}
	if slices.ContainsFunc(before, lost) {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "queued_image", "error": "待送达的还有带图片的消息，撤回后没法原样重发，这次没有撤回"})
		return
	}
	// Up takes the queue back only from an empty box.
	if typed, seen, err := s.inputBox(ctx, id); err != nil {
		fail(w, err)
		return
	} else if !seen || typed != "" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "input_pending", "error": "终端输入框里已经有还没发送的文字，先处理完再撤回"})
		return
	}
	if told, err := s.popQueue(ctx, id, tr, before); err != nil {
		fail(w, err)
		return
	} else if !told {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "not_withdrawn", "error": "没能确认待送达的消息已经收回，终端里的内容没有动，请到终端核对"})
		return
	}
	popped, unsent, unsure := tr.popped, []queuedMsg{}, []queuedMsg{}
	if len(popped) == 0 { // all taken by the agent: Up brought up an earlier message, Down puts it away
		s.paneKeys(ctx, id, "down")
		writeJSON(w, 200, map[string]any{"ok": true, "taken": true, "unsent": unsent, "unsure": unsure})
		return
	}
	if slices.ContainsFunc(popped, lost) {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "not_withdrawn", "error": "收回的消息里有没法原样重发的图片，它们都留在终端输入框里，请到终端处理"})
		return
	}
	copyAt, err := keepWithdrawn(id, popped, body.Words)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "not_withdrawn", "error": "待送达的消息已经收回到终端输入框，但没能另存一份，所以留在那里没有动：" + err.Error()})
		return
	}
	err = s.emptyInput(ctx, id)
	for _, q := range popped {
		if is(q) {
			continue
		}
		if t := body.Words[q.At]; t != "" {
			q.Text = t
		}
		if err != nil { // the ones after it would go out of order
			unsent = append(unsent, q)
			continue
		}
		note := &opNote{}
		sending := context.WithValue(ctx, opNoteKey{}, note)
		opSending(sending)
		err = s.herdr.Prompt(sending, id, q.Text)
		if opSent(sending, err); err == nil {
			continue
		}
		if note.get() == "unsure" {
			unsure = append(unsure, q)
		} else {
			unsent = append(unsent, q)
		}
	}
	out := map[string]any{"ok": true, "taken": !slices.ContainsFunc(popped, is), "unsent": unsent, "unsure": unsure}
	if err == nil {
		os.Remove(copyAt)
	} else {
		out["warning"] = err.Error()
	}
	if s.sup != nil {
		s.sup.touchPaneActivity(id)
	}
	writeJSON(w, 200, out)
}

// popQueue has the Claude Code in pane put its queue, before by its log tr,
// back into its empty input box (tr.popped). told: the log says what became of
// each: taken back, or taken by the agent just before. Until it has said so of
// all, nothing in the box is to be touched.
func (s *Server) popQueue(ctx context.Context, pane string, tr *transcript, before []queuedMsg) (told bool, err error) {
	if err := s.paneKeys(ctx, pane, "up"); err != nil {
		return false, err
	}
	left := func() bool {
		return slices.ContainsFunc(before, func(q queuedMsg) bool { return slices.Contains(tr.queued, q) })
	}
	for end := time.Now().Add(withdrawWait); left() && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		tr.update()
	}
	if left() {
		return false, nil
	}
	time.Sleep(clearInputSettle) // the box after its log, and what the queue had besides (a slash command)
	tr.update()
	return true, nil
}

// takeBackQueue empties the queue of the Claude Code a in pane ahead of a
// stop: as the round ends, what waits there would start one of its own. The
// messages come back from its input box, which the caller empties once it has
// stopped the round.
// ponytail: a queue with an image is left as it is, its path is known only to
// the page that sent it: that one still goes in after the stop.
func (s *Server) takeBackQueue(ctx context.Context, pane string, a agentDetail) (texts []string) {
	tr := s.transcriptFor(pane, pane, a, map[string]*transcript{})
	if tr == nil {
		return nil
	}
	tr.openView()
	tr.popped = nil
	before := slices.Clone(tr.queued)
	if len(before) == 0 || slices.ContainsFunc(before, func(q queuedMsg) bool { return q.Image }) {
		return nil
	}
	if res, err := s.herdr.Read(ctx, pane, "detection", "text", 0); err != nil || !claudeQueueShown(res.Text) {
		return nil
	}
	if typed, seen, err := s.inputBox(ctx, pane); err != nil || !seen || typed != "" {
		return nil
	}
	if told, err := s.popQueue(ctx, pane, tr, before); err != nil || !told {
		return nil
	}
	for _, q := range tr.popped {
		texts = append(texts, q.Text)
	}
	if len(texts) == 0 { // all taken just before: Up brought up an earlier message
		s.paneKeys(ctx, pane, "down")
	}
	return texts
}

// keepWithdrawn writes the messages a withdrawal took out to a file, there
// until all are where they belong.
func keepWithdrawn(pane string, popped []queuedMsg, words map[int64]string) (string, error) {
	dir := filepath.Join(calicoDir(), "withdrawn")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(map[string]any{"pane": pane, "messages": popped, "words": words}, "", "  ")
	p := filepath.Join(dir, time.Now().Format("20060102-150405.000")+".json")
	return p, os.WriteFile(p, b, 0o600)
}

// inputBox is what is typed into pane's input box; seen: a box is on screen.
func (s *Server) inputBox(ctx context.Context, pane string) (typed string, seen bool, err error) {
	rr, err := s.herdr.Read(ctx, pane, "visible", "ansi", 0)
	if err != nil {
		return "", false, err
	}
	typed, _, seen = promptBox(rr.Text)
	return typed, seen, nil
}

// emptyInput empties pane's input box of a queue's worth of text, many lines
// a pass, until it is seen empty (clearInput takes one it cannot see for so).
func (s *Server) emptyInput(ctx context.Context, pane string) error {
	keys := []string{"ctrl+e"}
	for range 30 {
		keys = append(keys, "ctrl+u", "backspace")
	}
	for range 40 {
		if typed, seen, err := s.inputBox(ctx, pane); err != nil || seen && typed == "" {
			return err
		}
		if err := s.paneKeys(ctx, pane, keys...); err != nil {
			return err
		}
		time.Sleep(clearInputSettle)
	}
	return errors.New("没能清空终端输入框，里面还留着收回的消息")
}
