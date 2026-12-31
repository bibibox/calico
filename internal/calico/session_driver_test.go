package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// codexPaneServer is a server with a Codex in pane w1:p1 that the fake daemon
// runs, its terminal's title naming thread(); did is what herdr was told to do.
func codexPaneServer(t *testing.T, thread func() string) (s *Server, did func() []string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "sd") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var mu sync.Mutex
	var out []string
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.get":
			title := "work"
			if id := thread(); id != "" {
				title += " | " + id
			}
			return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "working", "terminal_title_stripped": title}}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": inputBoxScreen("› ")}}, nil, false
		case "agent.prompt":
			out = append(out, "typed "+p["text"].(string))
		case "pane.send_keys":
			out = append(out, fmt.Sprint("keys ", p["keys"]))
		}
		return map[string]any{}, nil, false
	})
	s = &Server{herdr: newHerdr(sock, "hub", dir), dataDir: dir}
	s.bindings.m = map[string]*paneBinding{"w1:p1": {kind: "codex", native: codexTestThread}}
	s.codexTitles = map[string]*codexTitlePane{"w1:p1": {daemon: true, id: codexTestThread}}
	s.herdr.SetBorn("w1:p1", true)
	return s, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(out)
	}
}

func driverPost(h func(http.ResponseWriter, *http.Request), body any) (int, string) {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	r.SetPathValue("target", "w1:p1")
	r.SetPathValue("id", "w1:p1")
	w := httptest.NewRecorder()
	h(w, r)
	return w.Code, w.Body.String()
}

// What the page sends and stops in a Codex the shared daemon runs goes to the
// daemon, its terminal left alone; a command of its terminal, a turn that takes
// no messages and a terminal on another thread get it typed.
func TestCodexPaneGoesByItsDaemon(t *testing.T) {
	thread, refuse, running := codexTestThread, "", "inProgress"
	var said, stopped []string
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{codexTestThread}}
		case "thread/turns/list":
			return map[string]any{"data": []any{map[string]any{"id": "t9", "status": running}}}
		case "turn/start":
			if refuse != "" {
				return codexRefusal(refuse)
			}
			in, _ := json.Marshal(p["input"])
			said = append(said, p["threadId"].(string)+string(in))
		case "turn/interrupt":
			stopped = append(stopped, p["turnId"].(string))
		}
		return map[string]any{}
	})
	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	s, did := codexPaneServer(t, func() string { mu.Lock(); defer mu.Unlock(); return thread })
	prompt := func(text string) {
		t.Helper()
		if code, body := driverPost(func(w http.ResponseWriter, r *http.Request) { s.prompt(w, r, nil) }, map[string]any{"text": text}); code != 200 {
			t.Fatalf("%q: %d %s", text, code, body)
		}
	}
	s.bindings.m["w1:p1"].native = "" // a new one's first message
	prompt("你好")
	s.bindings.m["w1:p1"].native = codexTestThread
	prompt("继续")
	if len(said) != 2 || !strings.HasPrefix(said[0], codexTestThread) || !strings.Contains(said[1], `"text":"继续"`) || len(did()) != 0 {
		t.Fatalf("daemon %q, terminal %q", said, did())
	}
	set(func() { refuse = "failed to submit turn input: ActiveTurnNotSteerable { turn_kind: Compact }" })
	prompt("压缩完再说")
	set(func() { refuse = ""; thread = "" }) // another Codex started there by hand names no thread
	prompt("给新的那个")
	set(func() { thread = codexTestThread })
	prompt("/new")
	prompt("新会话的第一句")
	if want := []string{"typed 压缩完再说", "typed 给新的那个", "typed /new", "typed 新会话的第一句"}; !slices.Equal(did(), want) || len(said) != 2 {
		t.Fatalf("typed %q, daemon %q", did(), said)
	}
	s.threads.moved = nil

	stop := func() string {
		t.Helper()
		code, body := driverPost(func(w http.ResponseWriter, r *http.Request) { s.stopTurn(w, r, "w1:p1", true) }, nil)
		if code != 200 {
			t.Fatalf("stop: %d %s", code, body)
		}
		return body
	}
	n := len(did())
	if stop(); !slices.Equal(stopped, []string{"t9"}) || len(did()) != n {
		t.Fatalf("%q, terminal %q", stopped, did()[n:])
	}
	set(func() { running = "completed" })
	if stop(); len(stopped) != 1 || len(did()) != n { // Ctrl-C would quit it
		t.Fatalf("at rest: %q, terminal %q", stopped, did()[n:])
	}
	s.bindings.m["w1:p1"].kind = "claude"
	if stop(); !slices.Equal(did()[n:], []string{"keys [ctrl+c]"}) {
		t.Fatalf("another agent: %q", did()[n:])
	}
}

// What a running turn has not taken is lost to the daemon once it is stopped:
// it comes back to the page, or goes again as "send now" asks. Which that is,
// the daemon's own record of the turn tells, whatever Calico heard so far.
func TestCodexUntakenMessages(t *testing.T) {
	var said, took []string // ids, in order; those a turn took
	stops, gone := 0, false
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{codexTestThread}}
		case "thread/turns/list":
			if gone {
				return codexRefusal("gone")
			}
			var items []any
			for _, id := range took {
				items = append(items, map[string]any{"type": "userMessage", "clientId": id})
			}
			return map[string]any{"data": []any{map[string]any{"id": "t9", "status": "inProgress", "items": items}}}
		case "turn/start":
			said = append(said, p["clientUserMessageId"].(string))
			return map[string]any{"turn": map[string]any{"id": "t9"}}
		case "turn/interrupt":
			stops++
		}
		return map[string]any{}
	})
	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	s, did := codexPaneServer(t, func() string { return codexTestThread })
	s.threads.set(map[string]string{codexTestThread: "w1:p1"})
	send := func(text string) {
		t.Helper()
		if code, body := driverPost(func(w http.ResponseWriter, r *http.Request) { s.prompt(w, r, nil) }, map[string]any{"text": text}); code != 200 {
			t.Fatalf("%q: %d %s", text, code, body)
		}
	}
	stop := func(w http.ResponseWriter, r *http.Request) { s.stopTurn(w, r, "w1:p1", true) }
	expect := func(what string, h func(http.ResponseWriter, *http.Request), code int, body string) {
		t.Helper()
		if c, b := driverPost(h, nil); c != code || !strings.Contains(b, body) {
			t.Fatalf("%s: %d %s", what, c, b)
		}
	}

	send("取走了")
	set(func() { took = said[:1:1] })
	expect("taken, not heard of", s.sendQueuedNow, 200, `{"ok":true}`)
	if stops != 0 || s.threads.waits("w1:p1") {
		t.Fatal("a turn that took it is stopped for it")
	}
	expect("nothing waits", s.sendQueuedNow, 409, "not_queued")

	send("一")
	set(func() { took = said[:2:2] }) // and Calico has not heard
	send("二")
	send("三")
	expect("send now", s.sendQueuedNow, 200, `{"ok":true}`)
	if stops != 1 || len(said) != 6 || len(did()) != 0 {
		t.Fatalf("%d stops, %d sent, terminal %q", stops, len(said), did())
	}
	s.threads.ended(codexTestThread, "t8") // the turn before, told late
	expect("stop", stop, 200, `"unsent":["二","三"]`)
	if s.threads.waits("w1:p1") {
		t.Fatal("given back, it still waits")
	}

	send("终端里停的")
	s.threads.ended(codexTestThread, "t9")
	if s.threads.waits("w1:p1") {
		t.Fatal("its turn is over")
	}
	send("说不清")
	set(func() { gone = true })
	expect("no word of what it took", s.sendQueuedNow, 502, "gone")
	if !s.threads.waits("w1:p1") {
		t.Fatal("forgotten unsent")
	}
}

// A question a Codex turn waits on shows with the others in place of its
// terminal's menu, takes its answers over the daemon's line, and goes once it
// is answered anywhere.
func TestCodexTurnWaitsOnAnswers(t *testing.T) {
	resetTitlesForTest(t)
	dir := t.TempDir()
	rollout := codexTestRollout(dir)
	appendFile(t, rollout, codexTurnLine("task_started", "t1"))
	s, _, sent := askTestServer(t, codexDialog(codexWhy, "ls"), nil)
	s.herdr.SetBorn("w1:p1", true)
	s.threads.set(map[string]string{codexTestThread: "w1:p1"})
	f := codexFollow{s: s, joined: map[string]string{codexTestThread: "w1:p1"}, open: map[string]*agentAsk{}, asked: map[string]*codexAsk{}, edits: map[string]string{}, writing: map[string]int{}}
	take := func(id any, method string, p map[string]any) {
		p["threadId"] = codexTestThread
		params, _ := json.Marshal(p)
		raw, _ := json.Marshal(id)
		f.take(codexHeard{raw, method, params})
	}
	ask := map[string]any{"itemId": "call_1", "questions": []any{
		map[string]any{"id": "order", "question": "先做哪个？", "options": []any{map[string]any{"label": "甲", "description": "先甲"}, map[string]any{"label": "乙", "description": "先乙"}}},
		map[string]any{"id": "name", "question": "叫什么？", "isSecret": true},
	}}
	menu := func() (*Approval, bool) {
		return s.dialogOf("w1:p1", "codex", func() (*Approval, bool) { return &Approval{ID: "menu"}, true })
	}
	take(3, codexAskMethod, ask)
	if a, _ := menu(); a == nil {
		t.Error("its terminal's menu is gone with no card out yet")
	}
	qs := s.codexQuestionsOn("w1:p1", rollout)
	if len(qs) != 2 || qs[0].Title != "先做哪个？" || qs[0].Options[1] != "乙" || qs[0].Details[1] != "先乙" || !qs[1].Secret || qs[0].Interaction == nil {
		t.Fatalf("%+v", qs)
	}
	if a, told := menu(); a != nil || !told {
		t.Errorf("its terminal's menu shows as well: %+v", a)
	}
	st := PaneState{Agents: []AgentView{{PaneID: "w1:p1", Kind: "codex", Status: workerStatusBlocked, Questions: qs}}}
	if s.withTodo(t.Context(), &st, nil); len(st.Todo) != 1 || st.Todo[0].Ask == nil || st.Todo[0].Ask.Question != "先做哪个？" || !questionDialog(st.Todo[0].Ask) || !askPanes(&st)["w1:p1"] {
		t.Errorf("it waits on me nowhere but in its session: %+v", st.Todo)
	}
	w := s.waits.of("w1:p1")[0]
	got, _ := json.Marshal(w.reply([]string{"乙", "小猫"}))
	if string(got) != `{"answers":{"name":{"answers":["user_note: 小猫"]},"order":{"answers":["乙"]}}}` {
		t.Errorf("%s", got)
	}
	m := askOf("request_user_input", json.RawMessage(`{"questions":[{"id":"order","question":"先做哪个？"},{"id":"name","question":"叫什么？","isSecret":true}]}`))
	if shown := codexAnswersDisplay(m, string(got)); shown != "先做哪个？ → 乙\n叫什么？ → ••••••" {
		t.Errorf("in the chat: %q", shown)
	}
	if !slices.Equal(m.QA, []askQA{{"先做哪个？", "乙"}, {"叫什么？", "••••••"}}) {
		t.Errorf("on its card: %+v", m.QA)
	}
	take(nil, "serverRequest/resolved", map[string]any{"requestId": 3})
	if len(s.codexQuestionsOn("w1:p1", rollout)) != 0 || len(sent()) != 0 {
		t.Error("answered in its terminal, it still shows")
	}
	s.herdr.SetBorn("w1:p1", false)
	take(4, codexAskMethod, ask)
	if len(s.waits.of("w1:p1")) != 0 {
		t.Error("a worker's question is taken off its screen")
	}
}

// What a Codex writes shows as it writes it, from a message heard from its
// start on, and goes when its turn is stopped.
func TestCodexWriting(t *testing.T) {
	s, _, _ := askTestServer(t, "", nil)
	s.threads.set(map[string]string{codexTestThread: "w1:p1"})
	f := codexFollow{s: s, joined: map[string]string{codexTestThread: "w1:p1"}, open: map[string]*agentAsk{}, asked: map[string]*codexAsk{}, edits: map[string]string{}, writing: map[string]int{}}
	take := func(method, params string) {
		f.take(codexHeard{nil, method, json.RawMessage(`{"threadId":"` + codexTestThread + `",` + params + `}`)})
	}
	written := func() string {
		text, _ := s.writings.of("w1:p1", codexTestRollout("/r"), true, time.Now())
		return text
	}
	take("item/agentMessage/delta", `"itemId":"m0","delta":"的后半句"`)
	if written() != "" {
		t.Errorf("joined halfway through a message: %q", written())
	}
	take("item/started", `"item":{"type":"agentMessage","id":"m1"}`)
	for _, d := range []string{"第一", "段", "。"} {
		take("item/agentMessage/delta", `"itemId":"m1","delta":"`+d+`"`)
	}
	if written() != "第一段。" {
		t.Errorf("%q", written())
	}
	s.threads.set(nil) // a list behind: a piece not shown is a gap, what follows it waits for the log
	take("item/agentMessage/delta", `"itemId":"m1","delta":"不要"`)
	s.threads.set(map[string]string{codexTestThread: "w1:p1"})
	take("item/agentMessage/delta", `"itemId":"m1","delta":"删除"`)
	if written() != "第一段。" {
		t.Errorf("joined over a gap: %q", written())
	}
	take("item/completed", `"item":{"type":"agentMessage","id":"m1"}`)
	take("turn/completed", `"turn":{"status":"completed"}`)
	if written() != "第一段。" || len(f.writing) != 0 {
		t.Errorf("till its log has it: %q", written())
	}
	take("turn/completed", `"turn":{"status":"interrupted"}`)
	if written() != "" {
		t.Errorf("stopped: %q", written())
	}
}

// The answer goes back over the line the question came on.
func TestAnswerCodexTurn(t *testing.T) {
	resetTitlesForTest(t)
	dir, err := os.MkdirTemp("/tmp", "cq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	rollout := codexTestRollout(dir)
	appendFile(t, rollout, codexTurnLine("task_started", "t1"))
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"w1:p1": {rollout: rollout}}}
	titles.Unlock()
	sock := dir + "/herdr.sock"
	startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		if method != "agent.get" {
			t.Errorf("%s: its terminal is left alone", method)
		}
		return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "blocked", "agent_session": map[string]any{"kind": "id", "value": codexTestThread}}}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "hub", dir)}
	q := newCodexAsk("w1:p1", "call_1", []codexAskedQuestion{{askedID: askedID{ID: "a"}, Question: "继续？"}})
	var got []string
	left := error(nil)
	q.answer = func(_ context.Context, answers []string) error { got = answers; return left }
	post := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"call":"wait:call_1","answers":[{"index":0,"answer":"好"}]}`))
		r.SetPathValue("id", "w1:p1")
		w := httptest.NewRecorder()
		s.answerCodexQuestions(w, r)
		return w
	}
	s.putCodexAsk(q)
	if w := post(); w.Code != 200 || !slices.Equal(got, []string{"好"}) || len(s.waits.of("w1:p1")) != 0 {
		t.Fatalf("%d %s %q", w.Code, w.Body, got)
	}
	if w := post(); w.Code != 409 {
		t.Fatalf("answered twice: %d %s", w.Code, w.Body)
	}
	s.putCodexAsk(q)
	left = errAskLeft
	if w := post(); w.Code != 409 || !strings.Contains(w.Body.String(), "question_gone") {
		t.Fatalf("its turn let go of it: %d %s", w.Code, w.Body)
	}
}
