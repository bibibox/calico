package calico

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const taskBackground = "The parser was split last week; its tests still share one fixture and fail one run in ten. Keep the public API."

var taskIDRe = regexp.MustCompile(`task_[a-z0-9]{8}`)

func taskTool(t *testing.T, s *Server, pane, name string, args map[string]any) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	return s.taskCall(t.Context(), pane, toolRequest{Name: name, Args: raw})
}

func proposal(title string) map[string]any {
	return map[string]any{"initiation": "own_initiative", "title": title, "prompt": "/fix the fixture in `parser_test.go`", "background": taskBackground}
}

// answerDesk waits for the question on w1:p1 and answers it by pick, "" for Esc.
func answerDesk(t *testing.T, s *Server, pick string) {
	t.Helper()
	until(t, "asked", func() bool { return s.desk.first("w1:p1") != nil })
	a := s.desk.first("w1:p1")
	reply := a.refuse()
	if i := slices.IndexFunc(a.choices, func(c agentChoice) bool { return c.Act == pick }); i >= 0 {
		reply = a.choices[i].reply
	}
	if err := a.answer(context.Background(), reply); err != nil {
		t.Errorf("answer %q: %v", pick, err)
	}
	until(t, "off the desk", func() bool { return s.desk.first("w1:p1") != a })
}

// A proposal is a card of its session's, once each and a few at a time, till it
// is answered, then a line without its brief, or withdrawn; nothing starts for
// it, and it outlives the Hub.
func TestSessionTaskCards(t *testing.T) {
	r := newPaneRig(t)
	s := r.h.srv
	for why, args := range map[string]map[string]any{ // refused, by what the refusal says
		"Send background":  {"initiation": "own_initiative", "title": "Fix it", "prompt": "Fix it"},
		"prompt is":        {"initiation": "user_asked", "title": "Fix it", "background": taskBackground},
		"title names":      {"initiation": "own_initiative", "title": "!rm -r x", "prompt": "p", "background": taskBackground},
		`"target"`:         {"initiation": "user_asked", "title": "Fix it", "prompt": "p", "background": taskBackground, "target": "cloud"},
		"initiation is":    {"title": "Fix it"},
		"no such proposal": {"proposal_id": "task_00000000"},
	} {
		if text, err := taskTool(t, s, "w1:p1", "start_session", args); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %q %v", why, text, err)
		}
	}
	if _, err := taskTool(t, s, "w2:p1", "start_session", proposal("Not ours")); err == nil {
		t.Error("a pane Calico did not start proposed a session")
	}
	ids := []string{}
	for _, title := range []string{"One", "Two", "Three"} {
		text, err := taskTool(t, s, "w1:p1", "start_session", proposal(title))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, taskIDRe.FindString(text))
	}
	if _, err := taskTool(t, s, "w1:p1", "start_session", proposal("one")); err == nil || !strings.Contains(err.Error(), ids[0]) {
		t.Errorf("proposed twice: %v", err)
	}
	if _, err := taskTool(t, s, "w1:p1", "start_session", proposal("Four")); err == nil || !strings.Contains(err.Error(), "3 proposals wait") {
		t.Errorf("a fourth: %v", err)
	}
	if text, err := taskTool(t, s, "w1:p1", "dismiss_task", map[string]any{"task_id": ids[0], "reason": "done here"}); err != nil || !strings.HasPrefix(text, "Withdrawn") {
		t.Errorf("withdraw: %q %v", text, err)
	}
	answer := func(id string, body map[string]any) int {
		resp, _ := r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+id, body)
		return resp.StatusCode
	}
	if a, b, c := answer(ids[0], map[string]any{"action": "start"}), answer(ids[1], map[string]any{"action": "run"}), answer(ids[1], map[string]any{"action": "here"}); a != 409 || b != 400 || c != 200 {
		t.Errorf("a withdrawn card %d, no such answer %d, done here %d", a, b, c)
	}
	if _, err := taskTool(t, s, "w1:p1", "dismiss_task", map[string]any{"task_id": ids[1]}); err == nil || !strings.Contains(err.Error(), "Not withdrawn: the user took it up in this session") {
		t.Errorf("withdrawn from under the user: %v", err)
	}
	s.tasks.loaded, s.tasks.list = false, nil // the Hub starts again
	left := s.tasksOn("w1:p1")
	if len(left) != 2 || left[0].ID != ids[1] || left[0].State != taskHere || left[0].Prompt+left[0].Background != "" ||
		left[1].ID != ids[2] || left[1].State != taskOpen || left[1].Prompt == "" {
		t.Errorf("left: %+v", left)
	}
	if other := s.tasksOn("w2:p1"); len(other) != 0 {
		t.Errorf("on another pane: %+v", other)
	}
	if sent := r.sentNow(); len(sent) != 0 {
		t.Errorf("reached herdr: %q", sent)
	}
}

// taskStartRig is a session at work in w1:p1, in a mode that asks for nothing,
// its log at hand; fork is the session a fork of it opened last.
func taskStartRig(t *testing.T) (r *paneRig, fork *string) {
	t.Helper()
	historyForTest(t)
	isolateForkOrigins(t)
	r, fork = newPaneRig(t), new(string)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	stubAgentBin(t, r.h.dir, "claude")
	shortForkChecks(t)
	projects, sessions := filepath.Join(r.h.dir, ".claude", "projects", "p"), filepath.Join(r.h.dir, ".claude", "sessions")
	os.MkdirAll(sessions, 0o755)
	sideLog(t, projects, paneRigNative, "u1 - hi", "a1 u1 hello", "u2 a1 go", "b1 u2 call:t1")
	r.h.srv.herdr.RememberPerm("w1:p1", "bypassPermissions")
	r.h.srv.herdr.RememberRun("w1:p1", "opus", "high")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cwd, r.busy, r.screen = r.h.dir, true, inputBoxScreen("❯\u00a0")
	r.onRun = func(starts bool) {
		logs, _ := filepath.Glob(filepath.Join(projects, "*.jsonl"))
		for _, p := range logs {
			if id := claudeSessionID(p); starts && id != paneRigNative {
				*fork = id
				b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": id})
				os.WriteFile(filepath.Join(sessions, "1.json"), b, 0o600)
			}
		}
	}
	return r, fork
}

// A click starts the card's task once, as a session of this Hub's in the same
// folder with the same model, its brief the first message, words whatever the
// prompt starts with; the mode that asks for nothing stays behind.
func TestSessionTaskStartsOnAClick(t *testing.T) {
	r, _ := taskStartRig(t)
	s := r.h.srv
	text, err := taskTool(t, s, "w1:p1", "start_session", proposal("Fix the fixture"))
	id := taskIDRe.FindString(text)
	if err != nil || len(r.sentNow()) != 0 {
		t.Fatalf("%q %v, sent %q", text, err, r.sentNow())
	}
	resp, raw := r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+id, map[string]any{"action": "start"})
	var res struct {
		Pane string `json:"pane_id"`
		SID  string `json:"sid"`
		Sent bool   `json:"sent"`
	}
	json.Unmarshal(raw, &res)
	sent := r.sentNow()
	if resp.StatusCode != 200 || res.Pane != "w9:p1" || res.SID == "" || !res.Sent || len(sent) != 2 {
		t.Fatalf("start: %d %s, sent %q", resp.StatusCode, raw, sent)
	}
	if !strings.HasPrefix(sent[0], "start w9:p1 [--model opus --effort high --session-id ") || strings.Contains(sent[0], "bypassPermissions") ||
		!strings.Contains(sent[0], "--mcp-config=") || s.herdr.Perm("w9:p1") != "" || !s.herdr.Born("w9:p1") {
		t.Fatalf("started %q in mode %q", sent[0], s.herdr.Perm("w9:p1"))
	}
	if want := "prompt w9:p1 Fix the fixture\n\n/fix the fixture in `parser_test.go`\n\nBackground:\n" + taskBackground; sent[1] != want {
		t.Fatalf("its brief %q, want %q", sent[1], want)
	}
	if resp, _ = r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+id, map[string]any{"action": "start"}); resp.StatusCode != 409 || len(r.sentNow()) != 2 {
		t.Fatalf("a second click: %d, sent %q", resp.StatusCode, r.sentNow())
	}
	if on := s.tasksOn("w1:p1"); len(on) != 1 || on[0].State != taskStarted || on[0].SID != res.SID {
		t.Fatalf("what became of it: %+v", on)
	}
	if _, err := taskTool(t, s, "w1:p1", "start_session", map[string]any{"proposal_id": id}); err == nil || !strings.Contains(err.Error(), "the user started it") {
		t.Fatalf("started again by the model: %v", err)
	}
}

// An offer waits for the user: a new session then starts once its brief comes,
// here as a fork of the conversation; one they want here, close or that is
// taken back starts nothing. What the model says the user asked for is asked.
func TestSessionTaskOffer(t *testing.T) {
	r, fork := taskStartRig(t)
	s := r.h.srv
	ask := func(pick string, args map[string]any) (string, error) {
		done := make(chan struct{})
		go func() { defer close(done); answerDesk(t, s, pick) }()
		text, err := taskTool(t, s, "w1:p1", "start_session", args)
		<-done
		return text, err
	}
	offer := map[string]any{"initiation": "offer", "title": "Split the parser"}
	if text, err := ask(actHere, offer); err != nil || !strings.Contains(text, "done here") {
		t.Fatalf("here: %q %v", text, err)
	}
	if text, err := ask("", offer); err != nil || !strings.HasPrefix(text, "Nothing was started") {
		t.Fatalf("closed: %q %v", text, err)
	}
	asked := proposal("Split the parser")
	asked["initiation"] = "user_asked"
	if text, err := ask("", asked); err != nil || !strings.HasPrefix(text, "Nothing was started") {
		t.Fatalf("the user had not asked: %q %v", text, err)
	}
	text, err := ask(actSession, offer)
	id := taskIDRe.FindString(text)
	if err != nil || id == "" || len(r.sentNow()) != 0 {
		t.Fatalf("a new session: %q %v, sent %q", text, err, r.sentNow())
	}
	if _, err := taskTool(t, s, "w1:p1", "start_session", map[string]any{"proposal_id": id, "prompt": "Split it"}); err == nil || !strings.Contains(err.Error(), "background") {
		t.Fatalf("fresh with no background: %v", err)
	}
	text, err = taskTool(t, s, "w1:p1", "start_session", map[string]any{"proposal_id": id, "prompt": "Split it", "context": "fork"})
	sent := r.sentNow()
	if err != nil || !strings.HasPrefix(text, "Started:") || len(sent) != 2 || *fork == "" {
		t.Fatalf("start: %q %v, sent %q", text, err, sent)
	}
	if want := "start w9:p1 [--model opus --effort high --resume " + *fork; !strings.HasPrefix(sent[0], want) || sent[1] != "prompt w9:p1 Split the parser\n\nSplit it" {
		t.Fatalf("sent %q, want %q first", sent, want)
	}
	if o := s.forkOriginOf("claude", *fork); o == nil || o.Session != paneRigNative || o.Side != "" {
		t.Fatalf("its source: %+v", o)
	}
}

// A task goes by the session that proposed it, in whichever pane, and stays off
// its pane once that is on another; the run of the pane stands in only where
// one side names no session. How its start went is kept wherever the pane is.
func TestSessionTaskOwner(t *testing.T) {
	born := time.Now()
	for _, c := range []struct {
		why, had, pane string
		born           time.Time
		session        string
		want           bool
	}{
		{"its session", "A", "w1:p1", born, "A", true},
		{"its session in another pane", "A", "w2:p1", born.Add(time.Hour), "A", true},
		{"its pane, on another session", "A", "w1:p1", born, "B", false},
		{"its pane, no session known yet", "A", "w1:p1", born, "", true},
		{"proposed before its session was known", "", "w1:p1", born, "A", true},
		{"another run of its pane", "", "w1:p1", born.Add(time.Hour), "A", false},
		{"another pane, no session known", "A", "w2:p1", born, "", false},
	} {
		if got := (&sessionTask{Pane: "w1:p1", Born: born, Session: c.had}).of(c.pane, c.born, c.session); got != c.want {
			t.Errorf("%s: %v", c.why, got)
		}
	}

	r := newPaneRig(t)
	s := r.h.srv
	text, err := taskTool(t, s, "w1:p1", "start_session", proposal("Fix the fixture"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, _, ok := s.moveTask("w1:p1", taskIDRe.FindString(text), []string{taskOpen}, taskStarting, nil)
	other, err := reserveSession(r.h.sup.db, sessionKey{"claude", "", "22222222-2222-4222-8222-222222222222"})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	on := func(sid string) []sessionTask {
		t.Helper()
		if _, err := s.attachSession("w1:p1", "mine", sid, 0); err != nil {
			t.Fatal(err)
		}
		return s.tasksOn("w1:p1")
	}
	if left := on(other); len(left) != 0 {
		t.Fatalf("on the pane's next session: %+v", left)
	}
	r.mu.Lock()
	r.claude = "" // nothing to start from
	r.mu.Unlock()
	if _, err := s.runTask(t.Context(), "w1:p1", claimed); err == nil {
		t.Fatal("started from a pane with no agent")
	}
	if back := on(r.sid); len(back) != 1 || back[0].State != taskOpen {
		t.Fatalf("back on its session, not started: %+v", back)
	}
}

// The pane is on another session, the binding still behind: a task of the one
// before never starts from the other's folder and history, the other's chat
// shows no card of it, its log there yet or not, and the card works again once
// the pane is back.
func TestSessionTaskPaneMovedOn(t *testing.T) {
	r, _ := taskStartRig(t)
	s := r.h.srv
	text, err := taskTool(t, s, "w1:p1", "start_session", proposal("Fix the fixture"))
	if err != nil {
		t.Fatal(err)
	}
	id, next := taskIDRe.FindString(text), "22222222-2222-4222-8222-222222222222"
	on := func(native string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.native = native
	}
	cards := func() (sent string) { // as the pane's chat gets them first
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w1:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w1:p1")
		rec, done := newSSETestRecorder(), make(chan struct{})
		go func() { defer close(done); s.streamChat(rec, req) }()
		defer func() { cancel(); <-done }()
		until(t, "its cards sent", func() bool {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			_, after, ok := strings.Cut(rec.buf.String(), "event: tasks\ndata: ")
			sent, _, _ = strings.Cut(after, "\n")
			return ok
		})
		return sent
	}
	start := func(how string) (int, string) {
		resp, raw := r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+id, map[string]any{"action": "start", "context": how})
		return resp.StatusCode, string(raw)
	}

	on(next)
	if _, err := taskTool(t, s, "w1:p1", "start_session", proposal("Work for the new session")); err == nil || !strings.Contains(err.Error(), "session changed") {
		t.Fatalf("proposal while the binding is behind: %v", err)
	}
	if got := cards(); got != "[]" {
		t.Fatalf("before the other's log is there: %s", got)
	}
	log := sideLog(t, filepath.Join(r.h.dir, ".claude", "projects", "p"), next, "u1 - other", "a1 u1 hello")
	if got := cards(); got != "[]" {
		t.Fatalf("in the other's chat: %s", got)
	}
	for _, how := range []string{"fresh", "fork"} {
		if code, says := start(how); code != http.StatusBadGateway || !strings.Contains(says, "另一个会话") || len(r.sentNow()) != 0 {
			t.Fatalf("%s from the other: %d %s, sent %q", how, code, says, r.sentNow())
		}
		if _, bound := s.paneSession("w1:p1"); bound != paneRigNative {
			t.Fatalf("the binding caught up: %q", bound)
		}
		if left := s.tasksOn("w1:p1"); len(left) != 1 || left[0].ID != id || left[0].State != taskOpen {
			t.Fatalf("its card after %s: %+v", how, left)
		}
	}

	os.Remove(log)
	on("")
	if got := cards(); !strings.Contains(got, id) {
		t.Fatalf("back on its session: %s", got)
	}
	if code, says := start("fresh"); code != http.StatusOK || len(r.sentNow()) != 2 {
		t.Fatalf("start: %d %s, sent %q", code, says, r.sentNow())
	}
}

// A session that is up without its brief (it stopped on a dialog, or its box
// was gone) is never said to be at work: a click gets the brief back as a
// draft, the model hears it is not running, and neither starts it again. One
// taken as a draft to edit is not said to have started either.
func TestSessionTaskUnsent(t *testing.T) {
	refused := func(t *testing.T, s *Server, id, why string) {
		t.Helper()
		if _, err := taskTool(t, s, "w1:p1", "start_session", map[string]any{"proposal_id": id}); err == nil || !strings.Contains(err.Error(), why) || strings.Contains(err.Error(), "started it") {
			t.Fatalf("again by the model: %v, want %q", err, why)
		}
	}
	click := func(t *testing.T, code string) {
		r, _ := taskStartRig(t)
		s := r.h.srv
		r.mu.Lock()
		r.startErr = &HerdrError{Code: code, Message: "start interrupted"}
		r.mu.Unlock()
		ids := []string{}
		for _, title := range []string{"Fix the fixture", "Split the parser"} {
			text, err := taskTool(t, s, "w1:p1", "start_session", proposal(title))
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, taskIDRe.FindString(text))
		}
		answer := func(id, action string) (int, map[string]any) {
			resp, raw := r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+id, map[string]any{"action": action})
			var res map[string]any
			json.Unmarshal(raw, &res)
			return resp.StatusCode, res
		}
		if code, res := answer(ids[1], "edit"); code != 200 || res["draft"] != nil {
			t.Fatalf("to edit: %d %v", code, res)
		}
		refused(t, s, ids[1], "as a draft to edit")
		status, res := answer(ids[0], "start")
		if want := "Fix the fixture\n\n/fix the fixture in `parser_test.go`\n\nBackground:\n" + taskBackground; status != 200 || res["pane_id"] != "w9:p1" || res["sent"] != false || res["warning"] == nil || res["draft"] != want {
			t.Fatalf("pane already created: %d %v", status, res)
		}
		if code, res := answer(ids[0], "start"); code != 409 || len(r.sentNow()) != 0 {
			t.Fatalf("a second click: %d %v, sent %q", code, res, r.sentNow())
		}
		refused(t, s, ids[0], "its brief did not go in")
	}
	t.Run("click", func(t *testing.T) { click(t, "agent_not_ready") })
	t.Run("error after pane creation", func(t *testing.T) { click(t, "agent_name_taken") })
	t.Run("model", func(t *testing.T) {
		r, _ := taskStartRig(t)
		s := r.h.srv
		r.mu.Lock()
		r.promptErr = &HerdrError{Code: "input_gone", Message: "输入框不见了"}
		r.mu.Unlock()
		asked := proposal("Fix the fixture")
		asked["initiation"] = "user_asked"
		done := make(chan struct{})
		go func() { defer close(done); answerDesk(t, s, actSession) }()
		text, err := taskTool(t, s, "w1:p1", "start_session", asked)
		<-done
		if err != nil || !strings.HasPrefix(text, "Not running yet:") || !strings.Contains(text, "w9:p1") || !strings.Contains(text, "输入框不见了") {
			t.Fatalf("its box gone: %q %v", text, err)
		}
		// paneRig reports one agent at a time. The next call comes from the original one.
		r.mu.Lock()
		r.claude = "w1:p1"
		r.mu.Unlock()
		if _, err := taskTool(t, s, "w1:p1", "start_session", proposal("Fix the fixture")); err == nil || !strings.Contains(err.Error(), "its brief did not go in") {
			t.Fatalf("proposed again: %v", err)
		}
	})
}

// Over the line a session's own server keeps to the Hub: a call Claude cancels
// takes its question off the desk, and with no Hub nothing is proposed.
func TestSessionToolsOverTheLine(t *testing.T) {
	r := newPaneRig(t)
	s := r.h.srv
	if err := s.serveClaudeAsks(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if got := r.sentNow(); len(got) != 0 {
			t.Errorf("sent to the terminal: %q", got)
		}
	})
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	in, send := io.Pipe()
	heard, out := io.Pipe()
	go func() { runTools([]string{"session", s.claudeAskSock()}, in, out); out.Close() }()
	t.Cleanup(func() { send.Close() })
	dec := json.NewDecoder(heard)
	answer := func() (string, bool) {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return said(m)
	}
	io.WriteString(send, callTool(1, "start_session", `{"initiation":"offer","title":"Split the parser"}`)+"\n")
	until(t, "asked", func() bool { return s.desk.first("w1:p1") != nil })
	if d := dialogUp(t, s); d == nil || d.Call.Kind != askSession || d.Call.What != "Split the parser" || len(d.Choices) != 2 {
		t.Fatalf("asked %+v", d)
	}
	io.WriteString(send, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`+"\n")
	until(t, "taken back", func() bool { return s.desk.first("w1:p1") == nil })
	args, _ := json.Marshal(proposal("Fix the fixture"))
	io.WriteString(send, callTool(2, "start_session", string(args))+"\n")
	if text, refused := answer(); refused || !strings.Contains(text, s.tasksOn("w1:p1")[0].ID) {
		t.Fatalf("proposed: %q", text)
	}
	got := toolCalls(t, []string{"turn"}, callTool(1, "start_session", `{}`))
	if text, refused := said(got["1"]); !refused || !strings.Contains(text, "unknown tool") {
		t.Fatalf("another server's tool: %q", text)
	}
	if text, err := passToolCall(filepath.Join(t.TempDir(), "gone.sock"), "w1:p1")(t.Context(), "start_session", nil); err == nil || !strings.Contains(err.Error(), "nothing was proposed") {
		t.Fatalf("with no Hub: %q %v", text, err)
	}
}
