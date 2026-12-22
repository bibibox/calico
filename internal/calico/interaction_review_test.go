package calico

import (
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

// A page's answer lands only on the run its pane runs right then, as its
// herdr tells: not after the window moved to another session or terminal
// with a menu alike, nor on a showing of a binding since gone or replaced.
func TestAnswerDialogOnTheLiveRun(t *testing.T) {
	const menu = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	dir, err := os.MkdirTemp("/tmp", "ir") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var mu sync.Mutex
	term, told, sent := "t1", "sess-B", 0
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": menu}}, nil, false
		case "pane.get":
			return map[string]any{"pane": map[string]any{"pane_id": "w1:p1", "terminal_id": term, "agent": "claude"}}, nil, false
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "claude", "agent_session": map[string]any{"kind": "id", "value": told}}}, nil, false
		case "pane.send_keys", "pane.send_text":
			sent++
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "hub", dir), dataDir: dir}
	set := func(t, session string) { mu.Lock(); term, told = t, session; mu.Unlock() }
	sends := func() int { mu.Lock(); defer mu.Unlock(); return sent }
	bind := func(binding string) {
		s.bindings.mu.Lock()
		s.bindings.m = map[string]*paneBinding{}
		if binding != "" {
			s.bindings.m["w1:p1"] = &paneBinding{sid: "s1", binding: binding, kind: "claude", native: "sess-A", terminal: "t1"}
		}
		s.bindings.mu.Unlock()
	}
	now := func() Interaction {
		t.Helper()
		a, err := s.dialogNow(t.Context(), "w1:p1", "")
		if err != nil || a == nil {
			t.Fatalf("dialog = %+v, %v", a, err)
		}
		return *a.Interaction
	}
	fp := parseApproval(menu).ID
	answer := func(step string, it Interaction, code int, state string) {
		t.Helper()
		n := sends()
		if c, why := askAnswer(s, it.ID, fp, 0); c != code || why != state {
			t.Fatalf("%s: %d %q, want %d %q", step, c, why, code, state)
		}
		if code != http.StatusOK && sends() != n {
			t.Fatalf("%s: a refused answer sent keys", step)
		}
	}

	bind("b1")
	a := now()
	if a.SID != "s1" || a.Binding != "b1" {
		t.Fatalf("showing = %+v, want on its run", a)
	}
	answer("the window runs another session now", a, http.StatusConflict, askExpired)
	set("t2", "sess-A")
	answer("the pane has another terminal now", a, http.StatusConflict, askExpired)
	set("t1", "sess-A")
	answer("its own run", a, http.StatusOK, "")

	bind("b2") // a Worker run reused the pane
	b := now()
	if b.ID == a.ID || b.Binding != "b2" {
		t.Fatalf("rebound: %+v, want a new showing after %+v", b, a)
	}
	answer("a card of the run before", a, http.StatusConflict, askExpired)

	bind("") // its binding went
	c := now()
	if c.ID == b.ID || c.Binding != "" {
		t.Fatalf("unbound: %+v, want a new showing after %+v", c, b)
	}
	answer("a card of the binding gone", b, http.StatusConflict, askExpired)
	answer("a pane with no binding goes as ever", c, http.StatusOK, "")
	if sends() != 2 {
		t.Fatalf("sent %d, want 2", sends())
	}
}

// A bridge restarted in its pane counts its requests from 1 again: the card of
// the one before never answers the new one's first, alike; Calico's answer
// names the process. Its meta unreadable just now is never its screen's keys.
func TestBridgeRequestsOfAnotherProcess(t *testing.T) {
	const screen = "Pick one\n› 1. Not this\n  2. Nor this\nEnter to confirm · Esc to cancel"
	var s *Server
	var mu sync.Mutex
	var meta acpPaneMeta
	write := func(pid int, m acpPaneMeta) {
		m.PaneID, m.SessionID, m.PID = "w1:p1", "sess-1", pid
		mu.Lock()
		meta = m
		mu.Unlock()
		if err := writeACPPaneMeta(s.bridgeTranscriptDir("cursor"), m); err != nil {
			t.Error(err)
		}
	}
	s, _, sent := askTestServer(t, screen, func(text string) {
		mu.Lock()
		m := meta
		mu.Unlock()
		if q := m.Ask; q != nil && strings.HasPrefix(text, strings.TrimSuffix(bridgeAnswer(m.PID, q.Seq, ""), "\x1b\\")) {
			write(m.PID, acpPaneMeta{Asks: bridgeAsksVersion, AskEnd: &bridgeAskEnd{Seq: q.Seq, By: bridgeByCalico}})
		}
	})
	kind := "cursor"
	s.samples.by = map[string]herdrSample{"": {panes: []Pane{{ID: "w1:p1", Agent: &kind}}}}
	q := bridgeAsk{Seq: 1, ID: "41", Header: "Cursor 请求执行权限：Shell", Detail: "rm -rf build", Options: []string{"Allow once", "Reject"}}
	now := func() (*Approval, error) { return s.dialogNow(t.Context(), "w1:p1", "cursor") }

	write(os.Getpid(), acpPaneMeta{Asks: bridgeAsksVersion - 1, Ask: &q})
	if a, _ := now(); a == nil || a.Interaction.Source != askScreen {
		t.Fatalf("a bridge of the protocol before: %+v, want its screen", a)
	}
	write(os.Getpid(), acpPaneMeta{Asks: bridgeAsksVersion, Ask: &q})
	a1, _ := now()
	write(os.Getppid(), acpPaneMeta{Asks: bridgeAsksVersion, Ask: &q}) // restarted: its first, alike
	a2, _ := now()
	menu, _ := renderBridgeMenu(q.Header, q.Detail, q.Options)
	if a1 == nil || a2 == nil || a2.Interaction.ID == a1.Interaction.ID || a2.Interaction.Version != 1 || a2.ID == parseApproval(menu).ID {
		t.Fatalf("restarted: %+v after %+v, want a new showing, fingerprinted apart from a screen's", a2, a1)
	}
	if code, why := askAnswer(s, a1.Interaction.ID, a1.ID, 0); code != http.StatusConflict || why != askExpired || len(sent()) != 0 {
		t.Fatalf("the card of the process before = %d %q, sent %q", code, why, sent())
	}
	if code, _ := askAnswer(s, a2.Interaction.ID, a2.ID, 0); code != http.StatusOK || !slices.Equal(sent(), []string{bridgeAnswer(os.Getppid(), 1, "1")}) {
		t.Fatalf("answer = %d, sent %q", code, sent())
	}

	// Unreadable just now: nothing known, no keys on its screen.
	os.WriteFile(acpPaneMetaPath(s.bridgeTranscriptDir("cursor"), "w1:p1"), []byte("{"), 0o600)
	if a, err := now(); a != nil || err == nil {
		t.Fatalf("unreadable meta: %+v, %v", a, err)
	}
	sa, _ := screenAsk(screen)
	if code, _ := askAnswer(s, "", sa.ID, 0); code != http.StatusConflict || len(sent()) != 1 {
		t.Fatalf("unreadable meta answered by its screen: %d, sent %q", code, sent())
	}
	if err := s.chooseShown(t.Context(), "w1:p1", screen, sa.Choices[0]); err == nil || len(sent()) != 1 {
		t.Fatalf("Calico's own answer typed on a bridge's screen: %v, sent %q", err, sent())
	}
}

// A bridge takes Calico's answer only for its own process's request and a
// choice it has; never a number out of range as its first option.
func TestBridgeReplyTakesOnlyItsOwn(t *testing.T) {
	valid := func(c string) bool { _, ok := bridgeNumber(c, 2); return ok }
	calico := func(pid int, seq int64, choice string) string {
		return bridgeCalicoReply + bridgeAskKey(pid, seq) + ";" + choice
	}
	for raw, want := range map[string]bool{
		calico(os.Getpid(), 1, "2"):   true,
		calico(os.Getpid(), 1, "esc"): true,
		calico(os.Getpid()+1, 1, "2"): false, // the process before, its first request
		calico(os.Getpid(), 2, "2"):   false,
		calico(os.Getpid(), 1, "3"):   false,
		calico(os.Getpid(), 1, "0"):   false,
		"1":                           true, // a key in its terminal
		"esc":                         true,
		"9":                           false,
	} {
		if _, _, ok := bridgeReply(raw, 1, valid); ok != want {
			t.Errorf("bridgeReply(%q) = %v, want %v", raw, ok, want)
		}
	}
}

// Answered in its terminal while the page's answer read the screen: the
// rollout, checked right before the keys go, refuses it.
func TestCodexAnswerRechecksRightBeforeSending(t *testing.T) {
	resetTitlesForTest(t)
	dir, err := os.MkdirTemp("/tmp", "cr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	rollout := codexTestRollout(dir)
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？"))
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"w1:p1": {rollout: rollout}}}
	titles.Unlock()
	var pasted int
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "working", "agent_session": map[string]any{"kind": "id", "value": codexTestThread}}}, nil, false
		case "pane.read": // the human answers in the terminal meanwhile
			appendFile(t, rollout, codexUserMessageLine(codexReplyText([]codexQuestion{{Call: "call_A", Title: "删掉旧分支？"}}, []string{"保留"})))
			return map[string]any{"read": map[string]any{"text": inputBoxScreen("› ")}}, nil, false
		case "pane.send_text", "pane.send_keys":
			pasted++
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "hub", dir)}
	r := httptest.NewRequest("POST", "/api/panes/w1:p1/questions", strings.NewReader(`{"call":"call_A","answers":[{"index":0,"answer":"允许"}]}`))
	r.SetPathValue("id", "w1:p1")
	w := httptest.NewRecorder()
	s.answerCodexQuestions(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"elsewhere"`) || pasted != 0 {
		t.Fatalf("%d %s, pasted %d", w.Code, w.Body, pasted)
	}
}

// Some of a call's questions answered in its terminal make the rest another
// request: a card for the whole answers none, and Calico's answer to the
// rest counts as its own.
func TestCodexCallAnsweredInPart(t *testing.T) {
	rollout := codexTestRollout(t.TempDir())
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？", "推送吗？"))
	s := &Server{}
	qs := s.codexQuestionsOn("w1:p1", rollout)
	whole := *qs[0].Interaction
	appendFile(t, rollout, codexUserMessageLine(codexReplyText(qs[:1], []string{"允许"})))
	qs = s.codexQuestionsOn("w1:p1", rollout)
	if len(qs) != 1 || qs[0].Index != 1 || qs[0].Interaction.ID == whole.ID || qs[0].Interaction.Version != 2 {
		t.Fatalf("the rest = %+v, want another showing after %+v", qs, whole)
	}
	rest := *qs[0].Interaction
	if why := s.asks.claim(whole.ID, rest, time.Now()); why != askElsewhere {
		t.Fatalf("a card of the whole call: %q", why)
	}
	if why := s.asks.claim(rest.ID, rest, time.Now()); why != "" {
		t.Fatalf("claim the rest: %q", why)
	}
	reply := codexReplyText(qs, []string{"保留"})
	s.asks.settle(rest.ID, reply, "", time.Now())
	appendFile(t, rollout, codexUserMessageLine(reply))
	if qs := s.codexQuestionsOn("w1:p1", rollout); len(qs) != 0 || s.asks.gone(rest.ID) != askAnswered {
		t.Fatalf("open %+v, the rest closed %q, want answered", qs, s.asks.gone(rest.ID))
	}
}

// A Codex question while its turn runs: blocked, as ever, and still working,
// its progress shown; its first frame names the run its pane was just bound to.
func TestCodexQuestionWhileWorking(t *testing.T) {
	resetTitlesForTest(t)
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	rollout := codexTestRollout(t.TempDir())
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？"))
	todo := &TodoProgress{Done: 1, Total: 3}
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"me:p1": {rollout: rollout, Todo: todo}}}
	titles.Unlock()
	kind, name := "codex", "mine"
	state := func(herdrStatus string) AgentView {
		a := Agent{Name: &name, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind}
		a.Session = &struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}{"id", codexTestThread}
		snap := herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "me:p1", WorkspaceID: "me", TerminalID: "t1", Agent: &kind, AgentStatus: herdrStatus}}, agents: []Agent{a}}
		return s.stateFromSnapshotWithPrune(t.Context(), snap, true).Agents[0]
	}
	v := state(workerStatusWorking)
	if v.Status != workerStatusBlocked || !v.Working || v.Todo == nil || len(v.Questions) != 1 {
		t.Fatalf("working: status=%s working=%v todo=%v questions=%+v", v.Status, v.Working, v.Todo, v.Questions)
	}
	if it := v.Questions[0].Interaction; v.Binding == "" || it.SID != v.SID || it.Binding != v.Binding {
		t.Fatalf("first frame: view on %s/%s, its question on %+v", v.SID, v.Binding, it)
	}
	if v := state(workerStatusDone); v.Status != workerStatusBlocked || v.Working || v.Todo != nil {
		t.Fatalf("done: status=%s working=%v todo=%v", v.Status, v.Working, v.Todo)
	}
}
