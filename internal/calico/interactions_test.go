package calico

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// askTestServer is a Hub on a fake herdr whose pane w1:p1 shows screen, and
// that records what it sends there; onSend runs on each send, under its lock.
func askTestServer(t *testing.T, screen string, onSend func(text string)) (s *Server, set func(string), sent func() []string) {
	t.Helper()
	return askTestServerRefusing(t, screen, func(text string) *HerdrError {
		if onSend != nil {
			onSend(text)
		}
		return nil
	})
}

// askTestServerRefusing is askTestServer whose herdr refuses a send onSend
// returns an error for: it records none of it.
func askTestServerRefusing(t *testing.T, screen string, onSend func(text string) *HerdrError) (s *Server, set func(string), sent func() []string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ia") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var mu sync.Mutex
	var out []string
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "pane.send_keys", "pane.send_text":
			text, _ := params["text"].(string)
			if keys, ok := params["keys"].([]any); ok {
				parts := make([]string, len(keys))
				for i, k := range keys {
					parts[i], _ = k.(string)
				}
				text = "keys:" + strings.Join(parts, " ")
			}
			if herr := onSend(text); herr != nil {
				return nil, herr, false
			}
			out = append(out, text)
		}
		return map[string]any{}, nil, false
	})
	s = &Server{herdr: newHerdr(sock, "hub", dir), dataDir: dir}
	set = func(sc string) {
		mu.Lock()
		screen = sc
		mu.Unlock()
		s.herdr.mu.Lock()
		delete(s.herdr.asks, "w1:p1") // the probe reads it again
		s.herdr.mu.Unlock()
	}
	sent = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(out)
	}
	return s, set, sent
}

// askAnswer posts an answer to the dialog on w1:p1 as a page does: the
// showing it saw (it) and the dialog's fingerprint (id). It returns the
// status and, for a refusal, what came of that showing.
func askAnswer(s *Server, it, id string, choice int) (int, string) {
	b, _ := json.Marshal(map[string]any{"pane": "w1:p1", "id": id, "interaction": it, "choice": choice})
	rec := httptest.NewRecorder()
	s.superAskAnswer(rec, httptest.NewRequest(http.MethodPost, "/api/super/ask/answer", strings.NewReader(string(b))))
	var body struct {
		State string `json:"state"`
	}
	json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.State
}

// askPost posts body to the ask route as a page does; it returns the status
// and the reply.
func askPost(s *Server, body map[string]any) (int, map[string]any) {
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	s.superAskAnswer(rec, httptest.NewRequest(http.MethodPost, "/api/super/ask/answer", strings.NewReader(string(b))))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// A question answered by typing (Codex's: no options, or notes on its current
// option, Tab first; Claude's: the row that is an input box) takes the page's text through its showing as a menu
// takes a choice: once, only while it is the one the page saw, on its run;
// its text, then Enter. One line only, never control sequences; never typed
// into a menu, notes it doesn't say Tab takes, or a box that already holds
// text typed in the terminal. A send lost after the first went holds the
// showing, so nothing goes twice.
func TestTypedAnswerToAQuestion(t *testing.T) {
	const (
		question   = "Question 1/1\nWhich config file should we patch?\n\n› Type your answer (optional)\n\nenter to submit answer · esc to interrupt"
		bare       = "Question 1/1\nWhich test should we run first?\n\n›\n\nenter to submit answer · esc to interrupt"
		typedIn    = "Question 1/1\nWhich config file should we patch?\n\n› conf\n\nenter to submit answer · esc to interrupt"
		notes      = "Question 1/1\nWhich files first?\n\n› 1. Core tools\n  2. Skills\n\n  › Add notes\n\ntab to add notes · enter to submit answer · esc to interrupt"
		notes2     = "Question 1/1\nWhich skills first?\n\n› 1. Router\n  2. Drawer\n\n  › Add notes\n\ntab to add notes · enter to submit answer · esc to interrupt"
		notesIn    = "Question 1/1\nWhich files first?\n\n› 1. Core tools\n  2. Skills\n\n  › paths\n\ntab to add notes · enter to submit answer · esc to interrupt"
		notesNoTab = "Question 1/1\nWhich files first?\n\n› 1. Core tools\n  2. Skills\n\n  › Add notes\n\nenter to submit answer · esc to interrupt"
		notesFirst = "Question 1/1\nWhich files first?\n\n› 1. Core tools\n  2. Skills\n\n  › Select an option to add notes\n\ntab to add notes · enter to submit answer · esc to interrupt"
		menu       = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	)
	var mu sync.Mutex
	refuse := map[string]bool{}  // herdr refuses the next send of these
	var during func(text string) // while herdr takes a send
	s, set, sent := askTestServerRefusing(t, question, func(text string) *HerdrError {
		if during != nil {
			during(text)
		}
		mu.Lock()
		defer mu.Unlock()
		if refuse[text] {
			delete(refuse, text)
			return &HerdrError{Code: "pane_busy", Message: "busy"}
		}
		return nil
	})
	fail := func(text string) { mu.Lock(); refuse[text] = true; mu.Unlock() }
	now := func(screen string) *Approval {
		t.Helper()
		set(screen)
		a, err := s.dialogNow(t.Context(), "w1:p1", "")
		if err != nil || a == nil {
			t.Fatalf("dialog = %+v, %v", a, err)
		}
		return a
	}
	typed := func(a *Approval, text string) (int, map[string]any) {
		return askPost(s, map[string]any{"pane": "w1:p1", "id": a.ID, "interaction": a.Interaction.ID, "text": text})
	}
	refused := func(step string, a *Approval, code int, want string) {
		t.Helper()
		n := len(sent())
		got, body := typed(a, "config.toml")
		if why, _ := cmp.Or(body["state"], body["code"]).(string); got != code || why != want {
			t.Fatalf("%s: %d %v, want %d %q", step, got, body, code, want)
		}
		if len(sent()) != n {
			t.Fatalf("%s: a refused answer sent %q", step, sent()[n:])
		}
	}
	bind := func(binding string) {
		s.bindings.mu.Lock()
		s.bindings.m = map[string]*paneBinding{}
		if binding != "" {
			s.bindings.m["w1:p1"] = &paneBinding{sid: "s1", binding: binding, kind: "codex", native: "sess-A", terminal: "t1"}
		}
		s.bindings.mu.Unlock()
	}

	// A card of a run since gone answers nothing.
	bind("b1")
	old := now(question)
	bind("")
	a1 := now(question)
	if !a1.Freeform || len(a1.Choices) != 0 || a1.Interaction.ID == old.Interaction.ID {
		t.Fatalf("question = %+v / %+v, want a typed-answer one, a new showing after %+v", a1, a1.Interaction, old.Interaction)
	}
	refused("a card of the run before", old, http.StatusConflict, askExpired)
	// Not one line of text, or with a choice or key besides: refused before anything.
	for _, body := range []map[string]any{
		{"text": ""}, {"text": " \t "}, {"text": "a\x1b[2J"}, {"text": "a\nb"}, {"text": "a\rb"}, {"text": "\u009b2J"}, {"text": "a\x7f"},
		{"text": "x", "key": "enter"}, {"text": "x", "choice": 0},
	} {
		body["pane"], body["id"], body["interaction"] = "w1:p1", a1.ID, a1.Interaction.ID
		if code, _ := askPost(s, body); code != http.StatusBadRequest {
			t.Fatalf("answer %q = %d, want 400", body, code)
		}
	}
	if len(sent()) != 0 {
		t.Fatalf("a refused answer sent %q", sent())
	}
	// Herdr refuses its text: nothing went, it is open again; then it goes, text then Enter.
	fail("config.toml")
	if code, _ := typed(a1, "  config.toml "); code != http.StatusConflict || len(sent()) != 0 {
		t.Fatalf("refused by herdr = %d, sent %q", code, sent())
	}
	if code, _ := typed(a1, "  config.toml "); code != http.StatusOK || !slices.Equal(sent(), []string{"config.toml", "keys:enter"}) {
		t.Fatalf("answer = %d, sent %q", code, sent())
	}
	refused("second tab", a1, http.StatusConflict, askSending)
	if code, body := askPost(s, map[string]any{"pane": "w1:p1", "id": a1.ID, "interaction": a1.Interaction.ID, "key": "enter"}); code != http.StatusConflict || body["state"] != askSending {
		t.Fatalf("a key while it is on its way = %d %v", code, body)
	}
	// Answered, then another question: the stale card answers nothing.
	a2 := now(bare)
	refused("stale card", a1, http.StatusConflict, askAnswered)
	// The Enter after its text is lost: held, never typed again.
	fail("keys:enter")
	if code, body := typed(a2, "TestTyped"); code != http.StatusBadGateway || body["code"] != "ask_unsubmitted" || !slices.Equal(sent()[2:], []string{"TestTyped"}) {
		t.Fatalf("lost Enter = %d %v, sent %q", code, body, sent())
	}
	refused("again after a lost Enter", a2, http.StatusConflict, askSending)
	if a := now(bare); a.Interaction.ID != a2.Interaction.ID || a.Interaction.State != askSending {
		t.Fatalf("after a lost Enter: %+v, want the same showing, held", a.Interaction)
	}

	// Never typed where it would not be the whole answer; a menu still takes its choice.
	p := now(typedIn)
	if !p.Freeform || p.ID != a1.ID {
		t.Fatalf("typed in the terminal: %+v, want the same question, fingerprint and all", p)
	}
	refused("text typed in the terminal", p, http.StatusConflict, "ask_text_unavailable")

	// Notes on the current option: Tab there, its text, Enter; once.
	n1 := now(notes)
	if code, _ := typed(n1, "check paths"); code != http.StatusOK || !slices.Equal(sent()[3:], []string{"keys:tab", "check paths", "keys:enter"}) {
		t.Fatalf("notes = %d, sent %q", code, sent())
	}
	refused("notes again", n1, http.StatusConflict, askSending)
	// Its text lost after Tab went: held, Tab never pressed again.
	n2 := now(notes2)
	fail("router first")
	if code, body := typed(n2, "router first"); code != http.StatusBadGateway || body["code"] != "ask_unsubmitted" || !slices.Equal(sent()[6:], []string{"keys:tab"}) {
		t.Fatalf("text lost after Tab = %d %v, sent %q", code, body, sent())
	}
	refused("notes again after a lost send", n2, http.StatusConflict, askSending)
	for _, c := range []struct{ step, screen string }{{"notes typed in the terminal", notesIn}, {"notes without its Tab hint", notesNoTab}, {"notes before an option", notesFirst}} {
		refused(c.step, now(c.screen), http.StatusConflict, "ask_text_unavailable")
	}
	// Claude's: the cursor to its input row, the text, Enter. Picking that row alone answers nothing.
	q := now(askOne)
	n := len(sent())
	if code, _ := askAnswer(s, q.Interaction.ID, q.ID, 2); code != http.StatusBadRequest || len(sent()) != n {
		t.Fatalf("its input row picked = %d, sent %q", code, sent()[n:])
	}
	at := time.Now() // each send gets time to show: an Enter right after long text would be part of it
	if code, _ := typed(q, "都留着"); code != http.StatusOK || !slices.Equal(sent()[n:], []string{"keys:down down", "都留着", "keys:enter"}) || time.Since(at) < 3*menuEnterDelay {
		t.Fatalf("its input row = %d after %v, sent %q", code, time.Since(at), sent()[n:])
	}
	refused("its input row again", q, http.StatusConflict, askSending)
	// One that takes several answers: Down leaves the row, as Enter may untick it. Half typed, it is the same showing still.
	n = len(sent())
	ticks := now(askOldTicks)
	mid := make(chan *Approval, 1)
	during = func(text string) {
		if text == "中号" {
			a, _ := s.dialogOf("w1:p1", "", func() (*Approval, bool) { t.Error("its half typed screen is read"); return nil, false })
			mid <- a
		}
	}
	if code, _ := typed(ticks, "中号"); code != http.StatusOK || !slices.Equal(sent()[n:], []string{"keys:down down", "中号", "keys:down"}) {
		t.Fatalf("its input row, several answers = %d, sent %q", code, sent()[n:])
	}
	during = nil
	if a := <-mid; a == nil || a.Interaction.ID != ticks.Interaction.ID || a.Interaction.State != askSending {
		t.Fatalf("half typed: %+v, want the same showing, on its way", a)
	}
	refused("its input row, typed in the terminal", now(strings.NewReplacer("❯ 1.", "  1.", "  3. Type something else", "❯ 3. 都").Replace(askOne)), http.StatusConflict, "ask_text_unavailable")
	m := now(menu)
	refused("a menu", m, http.StatusConflict, "ask_text_unavailable")
	if code, _ := askAnswer(s, m.Interaction.ID, m.ID, 1); code != http.StatusOK || !slices.Equal(sent()[len(sent())-2:], []string{"keys:down", "keys:enter"}) {
		t.Fatalf("its choice after refused text = %d, sent %q", code, sent())
	}
}

// One menu, from the moment it shows to its answers, as the to-do queue, the
// ask route, pages and the terminal see it: each showing has one ID they all
// give; an answer lands on it once; a second tab, an answer given in the
// terminal, or an earlier showing of a menu alike never answers a later one.
func TestDialogShowingsReplay(t *testing.T) {
	const menu = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	s, set, sent := askTestServer(t, menu, nil)
	ctx := t.Context()
	todo := func(status string) *Approval {
		t.Helper()
		st := PaneState{Agents: []AgentView{{PaneID: "w1:p1", Name: "asker", Status: status}}}
		s.withTodo(ctx, &st, nil)
		if len(st.Todo) == 0 {
			return nil
		}
		if a := st.Todo[0].Ask; a == nil || a.Interaction == nil || a.Interaction.Source != askScreen {
			t.Fatalf("todo ask = %+v, want a menu with its showing", a)
		}
		return st.Todo[0].Ask
	}
	refused := func(step string, a *Approval, want string) {
		t.Helper()
		n := len(sent())
		if code, why := askAnswer(s, a.Interaction.ID, a.ID, 0); code != http.StatusConflict || why != want {
			t.Fatalf("%s: answer = %d %q, want 409 %q", step, code, why, want)
		}
		if len(sent()) != n {
			t.Fatalf("%s: a refused answer sent %v", step, sent()[n:])
		}
	}

	// It shows: the queue and the ask route give the same showing.
	a1 := todo("blocked")
	if now, err := s.dialogNow(ctx, "w1:p1", ""); err != nil || now.Interaction.ID != a1.Interaction.ID || a1.Interaction.Version != 1 {
		t.Fatalf("ask route = %+v %v, want the queue's showing %+v", now, err, a1.Interaction)
	}
	// One tab answers (the cursor first, then Enter on its own: Claude Code may drop one in the same burst); a second, or a page naming no showing, is refused while it is on its way.
	if code, _ := askAnswer(s, a1.Interaction.ID, a1.ID, 1); code != http.StatusOK || !slices.Equal(sent(), []string{"keys:down", "keys:enter"}) {
		t.Fatalf("answer = %d, sent %v", code, sent())
	}
	refused("second tab", a1, askSending)
	if code, why := askAnswer(s, "", a1.ID, 1); code != http.StatusConflict || why != askSending {
		t.Fatalf("page naming no showing = %d %q, want 409 sending", code, why)
	}
	if a := todo("blocked"); a.Interaction.ID != a1.Interaction.ID || a.Interaction.State != askSending {
		t.Fatalf("still on screen: %+v, want the same showing, sending", a.Interaction)
	}
	// It closes, answered; the same menu back is another showing a stale card never answers.
	set("plain output")
	if a := todo("blocked"); a != nil {
		t.Fatalf("menu gone, todo %+v", a)
	}
	refused("closed", a1, askAnswered)
	set(menu)
	a2 := todo("blocked")
	if a2.Interaction.ID == a1.Interaction.ID || a2.Interaction.Version != 2 || a2.ID != a1.ID {
		t.Fatalf("back: %+v, want a second showing of the same menu after %+v", a2.Interaction, a1.Interaction)
	}
	refused("stale card on a menu alike", a1, askAnswered)
	// Answered in its terminal: gone, and the next alike is its own.
	set("plain output")
	todo("blocked")
	set(menu)
	a3 := todo("blocked")
	refused("answered in the terminal", a2, askGone)
	// A list kept from before herdr missed the menu still says idle: the menu its probe sees stays up.
	todo(workerStatusIdle)
	if a := todo("blocked"); a.Interaction.ID != a3.Interaction.ID {
		t.Fatalf("listed idle: %+v, want the showing %+v", a.Interaction, a3.Interaction)
	}
	// A pane at work shows no menu.
	todo(workerStatusWorking)
	if a4 := todo("blocked"); a4.Interaction.ID == a3.Interaction.ID || a4.Interaction.Version != 4 {
		t.Fatalf("after work: %+v, want a new showing after %+v", a4.Interaction, a3.Interaction)
	}
	refused("closed by work", a3, askGone)
	refused("one this Hub no longer holds", &Approval{ID: a1.ID, Interaction: &Interaction{ID: askIDBase + "zz"}}, askHistory)
	// Another's showing (a node's, a Hub's before a restart) takes none of this
	// Hub's, however alike; a page naming none goes by the menu's content, once.
	refused("another's showing", &Approval{ID: a1.ID, Interaction: &Interaction{ID: "q-node.1"}}, askHistory)
	if code, _ := askAnswer(s, "", a1.ID, 0); code != http.StatusOK || len(sent()) != 3 {
		t.Fatalf("a page naming no showing = %d, sent %v", code, sent())
	}
	refused("named none, again", &Approval{ID: a1.ID, Interaction: &Interaction{}}, askSending)
}

// A bridge that tells its requests has its dialogs read from its pane meta,
// never its screen, by request and sequence; Calico's answer names that
// sequence, and what the bridge says of it is what the page hears.
func TestBridgeDialogByItsRequest(t *testing.T) {
	const other = "Pick one\n› 1. Not this\n  2. Nor this\nEnter to confirm · Esc to cancel"
	var s *Server
	var mu sync.Mutex // the fake bridge's state, which takes answers on herdr's side
	var meta acpPaneMeta
	var takeBy string // whose answer the bridge takes when Calico's comes: calico, or a key typed first
	write := func(m acpPaneMeta) {
		m.PaneID, m.SessionID, m.PID = "w1:p1", "sess-1", os.Getpid()
		mu.Lock()
		defer mu.Unlock()
		meta = m
		if err := writeACPPaneMeta(s.bridgeTranscriptDir("cursor"), m); err != nil {
			t.Error(err)
		}
	}
	by := func(who string) { mu.Lock(); takeBy = who; mu.Unlock() }
	s, _, sent := askTestServer(t, other, func(text string) {
		mu.Lock()
		q, who := meta.Ask, takeBy
		mu.Unlock()
		if q != nil && strings.HasPrefix(text, strings.TrimSuffix(bridgeAnswer(os.Getpid(), q.Seq, ""), "\x1b\\")) {
			write(acpPaneMeta{Asks: bridgeAsksVersion, AskEnd: &bridgeAskEnd{Seq: q.Seq, By: who}})
		}
	})
	kind := "cursor"
	s.samples.by = map[string]herdrSample{"": {panes: []Pane{{ID: "w1:p1", Agent: &kind}}}}
	ask := func(seq int64) acpPaneMeta {
		return acpPaneMeta{Asks: bridgeAsksVersion, Ask: &bridgeAsk{Seq: seq, ID: "41", Header: "Cursor 请求执行权限：Shell", Detail: "rm -rf build", Options: []string{"Allow once", "Reject"}}}
	}
	now := func() *Approval {
		t.Helper()
		a, err := s.dialogNow(t.Context(), "w1:p1", s.paneKind("w1:p1"))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	// An older bridge tells none: its screen is read.
	write(acpPaneMeta{})
	if a := now(); a == nil || a.Interaction.Source != askScreen {
		t.Fatalf("older bridge: %+v, want its screen's menu", a)
	}
	// This one holds request 41 as its third: that is the dialog, not the screen's.
	write(ask(3))
	a3 := now()
	if it := a3.Interaction; it.Source != askBridge || it.Native != "41" || it.Version != 3 ||
		len(a3.Choices) != 2 || a3.Choices[1].Label != "Reject" || !strings.Contains(a3.Question, "rm -rf build") {
		t.Fatalf("bridge dialog = %+v / %+v", a3, a3.Interaction)
	}
	if code, body := askPost(s, map[string]any{"pane": "w1:p1", "id": a3.ID, "interaction": a3.Interaction.ID, "text": "2"}); code != http.StatusConflict || body["code"] != "ask_text_unavailable" || len(sent()) != 0 {
		t.Fatalf("text to a bridge = %d %v, sent %q", code, body, sent())
	}
	by(bridgeByCalico)
	if code, _ := askAnswer(s, a3.Interaction.ID, a3.ID, 1); code != http.StatusOK || !slices.Equal(sent(), []string{bridgeAnswer(os.Getpid(), 3, "2")}) {
		t.Fatalf("answer = %d, sent %q", code, sent())
	}
	// Its next request alike is its fourth: the card of the third answers nothing.
	write(ask(4))
	a4 := now()
	if a4.Interaction.ID == a3.Interaction.ID || a4.Interaction.Version != 4 || a4.ID != a3.ID {
		t.Fatalf("next alike = %+v", a4.Interaction)
	}
	if code, why := askAnswer(s, a3.Interaction.ID, a3.ID, 0); code != http.StatusConflict || why != askAnswered || len(sent()) != 1 {
		t.Fatalf("stale card = %d %q, sent %q", code, why, sent())
	}
	// A key typed in its terminal took it first: the page hears so.
	by(bridgeByTerminal)
	if code, why := askAnswer(s, a4.Interaction.ID, a4.ID, 0); code != http.StatusConflict || why != askElsewhere {
		t.Fatalf("taken in the terminal = %d %q", code, why)
	}
	// Answered in its terminal before the page tried: nothing goes.
	write(ask(5))
	a5 := now()
	write(acpPaneMeta{Asks: bridgeAsksVersion, AskEnd: &bridgeAskEnd{Seq: 5, By: bridgeByTerminal}})
	if code, why := askAnswer(s, a5.Interaction.ID, a5.ID, 0); code != http.StatusConflict || why != askElsewhere || len(sent()) != 2 {
		t.Fatalf("answered in the terminal = %d %q, sent %q", code, why, sent())
	}
}

// The ACP bridge writes the request it holds to its pane meta before its
// menu shows, takes Calico's answer only for that very request, and tells how
// each one ended: by Calico, or by a key in its terminal.
func TestACPBridgeTellsAndTakesItsRequests(t *testing.T) {
	dir := t.TempDir()
	acpInR, acpInW := io.Pipe()
	defer acpInW.Close()
	outcomes := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(acpInR)
		for sc.Scan() {
			var f struct {
				Result struct {
					Outcome struct {
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			if json.Unmarshal(sc.Bytes(), &f) == nil {
				outcomes <- f.Result.Outcome.OptionID
			}
		}
	}()
	b := &acpBridge{provider: cursorProvider{}, paneID: "w9:p1", transcriptDir: dir, acpIn: acpInW, stdout: io.Discard, stderr: io.Discard,
		toolTitles: map[string]string{}, toolInputs: map[string]string{}, permReply: make(chan string, 4), done: make(chan struct{}),
		sessionID: "sess-1", promptQueue: make(chan string, 4)}
	defer close(b.done)
	perm := func(id string) {
		params, _ := json.Marshal(map[string]any{"sessionId": "sess-1", "toolCall": map[string]any{"toolCallId": "tc", "title": "Run build", "kind": "execute"},
			"options": []acpPermOption{{OptionID: "allow-once", Name: "Allow once", Kind: "allow_once"}, {OptionID: "reject-once", Name: "Reject", Kind: "reject_once"}}})
		b.dispatchACP(rpcFrame{JSONRPC: "2.0", ID: json.RawMessage(id), Method: "session/request_permission", Params: params})
	}
	meta := func(ok func(acpPaneMeta) bool) acpPaneMeta {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if m, _ := readACPPaneMeta(dir, "w9:p1"); ok(m) {
				return m
			}
		}
		m, _ := readACPPaneMeta(dir, "w9:p1")
		t.Fatalf("pane meta = %+v", m)
		return m
	}
	outcome := func() string {
		t.Helper()
		select {
		case o := <-outcomes:
			return o
		case <-time.After(3 * time.Second):
			t.Fatal("no outcome")
			return ""
		}
	}

	perm("41")
	m := meta(func(m acpPaneMeta) bool { return m.Ask != nil })
	if q := m.Ask; m.Asks != bridgeAsksVersion || q.Seq != 1 || q.ID != "41" || !slices.Equal(q.Options, []string{"Allow once", "Reject"}) || !strings.Contains(q.Header, "Run build") {
		t.Fatalf("open request = %+v / %+v", m, m.Ask)
	}
	// Its input: an answer for another request lands on none; this one's picks Reject.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.stdin = strings.NewReader(bridgeAnswer(os.Getpid(), 7, "1") + bridgeAnswer(os.Getpid(), 1, "2"))
	go b.inputLoop(ctx, cancel, nil)
	if o := outcome(); o != "reject-once" {
		t.Fatalf("outcome = %q, want Calico's answer to its own request", o)
	}
	if m := meta(func(m acpPaneMeta) bool { return m.AskEnd != nil && m.AskEnd.Seq == 1 }); m.Ask != nil || m.AskEnd.By != bridgeByCalico {
		t.Fatalf("after Calico's answer: %+v / %+v", m.Ask, m.AskEnd)
	}
	// The next is answered by a key in its terminal.
	perm("42")
	meta(func(m acpPaneMeta) bool { return m.Ask != nil && m.Ask.Seq == 2 })
	b.permReply <- "1"
	if o := outcome(); o != "allow-once" {
		t.Fatalf("outcome = %q", o)
	}
	if m := meta(func(m acpPaneMeta) bool { return m.AskEnd != nil && m.AskEnd.Seq == 2 }); m.AskEnd.By != bridgeByTerminal {
		t.Fatalf("after a key: %+v", m.AskEnd)
	}
}

// A Codex call's questions are one request with one showing; how a call
// closed is what its rollout records: answered in the terminal, dropped
// with its turn.
func TestCodexQuestionShowings(t *testing.T) {
	rollout := codexTestRollout(t.TempDir())
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？", "推送吗？")+codexAskLine("t1", "call_B", "继续？"))
	s := &Server{}
	qs := s.codexQuestionsOn("w1:p1", rollout)
	if len(qs) != 3 || qs[0].Interaction.ID != qs[1].Interaction.ID || qs[0].Interaction.ID == qs[2].Interaction.ID ||
		qs[0].Interaction.Source != askNative || qs[0].Interaction.Native != "call_A" {
		t.Fatalf("questions = %+v", qs)
	}
	a, b := *qs[0].Interaction, *qs[2].Interaction
	if again := s.codexQuestionsOn("w1:p1", rollout); again[0].Interaction.ID != a.ID {
		t.Fatalf("read again: %+v, want the same showing", again[0].Interaction)
	}
	appendFile(t, rollout, codexUserMessageLine(codexReplyText(qs[:2], []string{"允许", "保留"}))+codexTurnLine("turn_aborted", "t1"))
	if qs := s.codexQuestionsOn("w1:p1", rollout); len(qs) != 0 {
		t.Fatalf("open = %+v", qs)
	}
	if got := []string{s.asks.gone(a.ID), s.asks.gone(b.ID)}; !slices.Equal(got, []string{askElsewhere, askExpired}) {
		t.Fatalf("closed as %v, want answered in the terminal, then dropped", got)
	}
	if why := s.asks.claim(a.ID, b, time.Now()); why != askElsewhere {
		t.Fatalf("an answer to the call answered in the terminal: %q", why)
	}
}
