package calico

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The thread the test rollouts belong to, as their file names say.
const codexTestThread = "0193f0a2-1111-7222-8333-444455556666"

func codexTestRollout(dir string) string {
	return filepath.Join(dir, "rollout-2026-12-19T09-00-00-"+codexTestThread+".jsonl")
}

// Lines of a Codex rollout as it asks questions without stopping and gets
// answers back.
func codexAskLineOf(thread, turn, call string, titles ...string) string {
	qs := make([]string, len(titles))
	for i, t := range titles {
		qs[i] = `{"title":"` + t + `","options":["允许","保留"]}`
	}
	return `{"type":"event_msg","payload":{"type":"item_completed","thread_id":"` + thread + `","turn_id":"` + turn + `","item":{"type":"AgentMessage","id":"` + call + `","delivery":"async","questions":[` + strings.Join(qs, ",") + `]}}}` + "\n"
}

func codexAskLine(turn, call string, titles ...string) string {
	return codexAskLineOf(codexTestThread, turn, call, titles...)
}

func codexTurnLine(kind, turn string) string {
	return `{"type":"event_msg","payload":{"type":"` + kind + `","turn_id":"` + turn + `"}}` + "\n"
}

func codexUserMessageLine(text string) string {
	return `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(text) + `}]}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t9","item":{"type":"UserMessage","content":[{"type":"text","text":` + jsonString(text) + `}]}}}` + "\n"
}

// jsonString quotes s as Codex (serde_json) does: "<" is not escaped.
func jsonString(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(s)
	return strings.TrimSpace(b.String())
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func openCalls(qs []codexQuestion) string {
	var out []string
	for _, q := range qs {
		out = append(out, codexAnswerKey(q.Call, q.Index))
	}
	return strings.Join(out, ",")
}

// The reply is Codex's own: a JSON array whose questionItemId is itself JSON
// text, "<" left as is.
func TestCodexReplyText(t *testing.T) {
	t.Parallel()
	got := codexReplyText([]codexQuestion{{Call: "call_X", Index: 0, Title: "问题内容"}}, []string{"<允许>"})
	want := `<send_user_message_question_reply>[{"questionItemId":"[\"request_user_input_async\",\"call_X\",0]","question":"问题内容","answer":"<允许>"}]</send_user_message_question_reply>`
	if got != want {
		t.Fatalf("reply =\n%s\nwant\n%s", got, want)
	}
	// The chat shows the answer, not the protocol.
	msgs := parse(t, "codex", codexUserMessageLine(got))
	if len(msgs) != 1 || msgs[0].Kind != "user" || msgs[0].Text != "问题内容 → <允许>" {
		t.Fatalf("msgs = %+v, want the answer as a user message", msgs)
	}
}

// An answer sent as a message names the question it goes to, its place among all of the call's; the list of my messages
// has the answer alone. With more in the message, it reads whole.
func TestCodexReplyNamesItsQuestion(t *testing.T) {
	t.Parallel()
	reply := codexReplyText([]codexQuestion{{Call: "call_A", Index: 2, Title: "推送吗？"}}, []string{"推送"})
	log := codexUserMessageLine("开始") +
		`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","call_id":"call_A","arguments":"{\"questions\":[{\"title\":\"删掉旧分支？\"},{\"title\":\" \"},{\"title\":\"推送吗？\"}]}"}}` + "\n" +
		codexUserMessageLine(reply) +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(reply) + `},{"type":"input_text","text":"还有一件事"}]}}` + "\n"
	msgs := parse(t, "codex", log)
	if len(msgs) != 4 {
		t.Fatalf("msgs = %+v", msgs)
	}
	ask, got := msgs[1], msgs[2].Replies
	if len(got) != 1 || got[0] != (askReply{Ask: ask.StepID, Index: 2, Answer: "推送"}) || ask.QA[got[0].Index].Question != "推送吗？" || ask.Text != "删掉旧分支？\n推送吗？" {
		t.Fatalf("replies %+v to %+v", got, ask)
	}
	if msgs[3].Replies != nil || !strings.HasSuffix(msgs[3].Text, "还有一件事") {
		t.Fatalf("with more in it: %+v", msgs[3])
	}
	// The same answer to the same words asked by another call is one of its own; to the same call, one sent again.
	again := strings.Replace(reply, "call_A", "call_B", 1)
	if got := groupMsgs(parse(t, "codex", codexUserMessageLine(reply)+codexUserMessageLine(reply)+codexUserMessageLine(again)), false, true); len(got) != 2 || got[0].Repeats != 1 || got[1].Replies[0].Ask != "ask:call_B" {
		t.Fatalf("answered twice alike: %+v", got)
	}
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	appendFile(t, p, log)
	if o, _ := overviewOf(p, "codex", ""); len(o.Turns) != 3 || o.Turns[1].Text != "推送" {
		t.Fatalf("my messages: %+v", o.Turns)
	}
}

// A message of mine that began a turn of Codex's says so, there and in the pages read back; one its running turn took
// does not: where codexQuestionScan drops the questions left open.
func TestCodexMessageBeganTurn(t *testing.T) {
	t.Parallel()
	done := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"好"}]}}` + "\n"
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	appendFile(t, p, codexTurnLine("task_started", "t1")+codexUserMessageLine("开始")+
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c1","arguments":"{\"cmd\":\"make\"}"}}`+"\n"+
		codexUserMessageLine("顺便看下测试")+done+codexTurnLine("task_complete", "t1")+
		codexTurnLine("task_started", "t2")+codexUserMessageLine("继续")+done)
	began := func(msgs []*Message) (out []bool) {
		for _, m := range msgs {
			if m.Kind == "user" {
				out = append(out, m.NewTurn)
			}
		}
		return out
	}
	r := overviewReaderOf(p, "codex")
	page, _, _ := r.page(-1, 0)
	if got := began(page); !slices.Equal(got, []bool{true, false, true}) {
		t.Fatalf("began a turn: %v", got)
	}
	// The first one's command ends only now: its turn is grouped again, from its own lines.
	appendFile(t, p, `{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"ok"}}`+"\n")
	page, _, _ = r.page(-1, 0)
	if got := began(page); !slices.Equal(got, []bool{true, false, true}) || r.idx.turns[0].late == nil {
		t.Fatalf("grouped again: %v, late %v", got, r.idx.turns[0].late)
	}
}

func TestCodexOpenQuestions(t *testing.T) {
	t.Parallel()
	path := codexTestRollout(t.TempDir())
	s := &Server{}
	open := func(why, want string) {
		t.Helper()
		if got := openCalls(s.codexQuestionsOn("w1:p1", path)); got != want {
			t.Fatalf("%s: open = %q, want %q", why, got, want)
		}
	}
	appendFile(t, path, codexTurnLine("task_started", "t1")+
		`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","call_id":"call_A","arguments":"{}"}}`+"\n"+
		codexAskLineOf("0193ffff-1111-7222-8333-444455556666", "t1", "call_F", "从原会话复制来的？")+
		codexAskLine("t1", "call_A", "删掉旧分支？", "推送吗？")+
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_A","output":"{\"accepted\":true}"}}`+"\n")
	open("asked, accepted, and a fork's copy of another thread's", "call_A/0,call_A/1")

	// Appended lines are read on. A quote of the protocol in a tool's output, a
	// reply naming another kind of item and a plain follow-up in the same turn
	// answer nothing; a real reply answers its own question only.
	quoted := codexReplyText([]codexQuestion{{Call: "call_A", Index: 1}}, []string{"x"})
	appendFile(t, path, `{"type":"response_item","payload":{"type":"function_call_output","call_id":"c2","output":`+jsonString(quoted)+`}}`+"\n"+
		codexUserMessageLine(strings.Replace(quoted, codexAskKind, "other_kind", 1))+
		codexUserMessageLine("再顺便看看测试")+
		codexUserMessageLine(codexReplyText([]codexQuestion{{Call: "call_A", Index: 0, Title: "删掉旧分支？"}}, []string{"允许"})))
	open("one answered", "call_A/1")

	// A stopped turn drops its own questions.
	appendFile(t, path, codexAskLine("t1", "call_B", "换个名字？")+codexTurnLine("turn_aborted", "t1"))
	open("its turn stopped", "")
	// A new turn leaves an earlier turn's unanswered question behind.
	appendFile(t, path, codexTurnLine("task_started", "t2")+codexAskLine("t2", "call_C", "继续？")+
		codexTurnLine("task_complete", "t2")+codexTurnLine("task_started", "t3"))
	open("a new turn began", "")

	// A line still being written waits for its end.
	appendFile(t, path, strings.TrimSuffix(codexAskLine("t3", "call_D", "继续？"), "\n"))
	open("partial line", "")
	appendFile(t, path, "\n")
	open("finished line", "call_D/0")
}

// A personal Codex session with an open question needs you while it works on,
// and opening it answers nothing; the answer lets it go.
func TestCodexQuestionHoldsSessionBlocked(t *testing.T) {
	resetTitlesForTest(t)
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	rollout := codexTestRollout(t.TempDir())
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？"))
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"me:p1": {rollout: rollout}}}
	titles.Unlock()
	kind, name := "codex", "mine"
	state := func(herdrStatus string) AgentView {
		snap := herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: herdrStatus}},
			agents: []Agent{{Name: &name, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind}}}
		return s.stateFromSnapshotWithPrune(t.Context(), snap, false).Agents[0]
	}
	for _, st := range []string{workerStatusWorking, workerStatusDone} {
		if a := state(st); a.Status != workerStatusBlocked || len(a.Questions) != 1 || a.Questions[0].Title != "删掉旧分支？" {
			t.Fatalf("herdr %s: status=%s questions=%+v, want blocked with the question", st, a.Status, a.Questions)
		}
	}
	s.seen.mark("me:p1") // opened
	if a := state(workerStatusDone); a.Status != workerStatusBlocked {
		t.Fatalf("opened: status=%s, want still blocked", a.Status)
	}
	appendFile(t, rollout, codexUserMessageLine(codexReplyText([]codexQuestion{{Call: "call_A", Title: "删掉旧分支？"}}, []string{"允许"})))
	if a := state(workerStatusWorking); a.Status != workerStatusWorking || len(a.Questions) != 0 {
		t.Fatalf("answered: status=%s questions=%+v, want working", a.Status, a.Questions)
	}
}

// Answers go into the pane that asked, as Codex's reply, only while it still
// runs that thread and shows an empty input box, only for the questions open
// right then, once per call, and count only once that reply is recorded.
func TestAnswerCodexQuestions(t *testing.T) {
	resetTitlesForTest(t)
	origDelay, origConfirm, origPoll := promptPasteEnterDelay, codexReplyConfirm, codexReplyPoll
	promptPasteEnterDelay, codexReplyConfirm, codexReplyPoll = 0, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { promptPasteEnterDelay, codexReplyConfirm, codexReplyPoll = origDelay, origConfirm, origPoll })
	dir, err := os.MkdirTemp("/tmp", "cq") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	rollout := codexTestRollout(dir)
	appendFile(t, rollout, codexTurnLine("task_started", "t1")+codexAskLine("t1", "call_A", "删掉旧分支？", "推送吗？"))
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"w1:p1": {rollout: rollout}}}
	titles.Unlock()

	var mu sync.Mutex
	screen, session, title, record := inputBoxScreen("› "), codexTestThread, "", "reply"
	var pasted []string
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.get":
			a := map[string]any{"agent": "codex", "agent_status": "blocked", "terminal_title_stripped": title}
			if session != "" {
				a["agent_session"] = map[string]any{"kind": "id", "value": session}
			}
			return map[string]any{"agent": a}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "pane.send_text":
			text := params["text"].(string)
			pasted = append(pasted, strings.TrimSuffix(strings.TrimPrefix(text, "\x1b[200~"), "\x1b[201~"))
		case "pane.send_keys": // what Codex then writes down
			switch last := pasted[len(pasted)-1]; record {
			case "reply":
				appendFile(t, rollout, codexUserMessageLine(last))
			case "other answer":
				appendFile(t, rollout, codexUserMessageLine(strings.Replace(last, `"answer":"允许"`, `"answer":"保留"`, 1)))
			case "aborted":
				appendFile(t, rollout, codexTurnLine("turn_aborted", "t1"))
			case "lost":
				os.Remove(rollout)
			}
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "hub", dir)}
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/panes/w1:p1/questions", strings.NewReader(body))
		r.SetPathValue("id", "w1:p1")
		w := httptest.NewRecorder()
		s.answerCodexQuestions(w, r)
		return w
	}
	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	long := strings.Repeat("长", 5000)
	answer := `{"call":"call_A","answers":[{"index":1,"answer":"保留"},{"index":0,"answer":"` + long + `"}]}`

	for _, tc := range []struct {
		name, body, screen, session, title, want string
	}{
		{"an empty answer", `{"call":"call_A","answers":[{"index":0,"answer":" "},{"index":1,"answer":"保留"}]}`, inputBoxScreen("› "), codexTestThread, "", "每个问题"},
		{"one question left out", `{"call":"call_A","answers":[{"index":0,"answer":"允许"}]}`, inputBoxScreen("› "), codexTestThread, "", "question_changed"},
		{"a question not open", `{"call":"call_A","answers":[{"index":0,"answer":"允许"},{"index":2,"answer":"保留"}]}`, inputBoxScreen("› "), codexTestThread, "", "question_changed"},
		{"draft in the box", answer, inputBoxScreen("› 还没发的草稿"), codexTestThread, "", "input_pending"},
		{"dialog up", answer, codexRateLimitSwitch, codexTestThread, "", "agent_blocked"},
		{"no input box seen", answer, "• Working (5s • esc to interrupt)", codexTestThread, "", "input_unready"},
		{"herdr names another session", answer, inputBoxScreen("› "), "0193ffff-1111-7222-8333-444455556666", "", "question_gone"},
		{"/new: no session, the title names another thread", answer, inputBoxScreen("› "), "", "work | 0193ffff-1111-7222-8333-444455556666", "question_gone"},
		{"nothing names the thread", answer, inputBoxScreen("› "), "", "work", "question_gone"},
	} {
		set(func() { screen, session, title = tc.screen, tc.session, tc.title })
		if w := post(tc.body); w.Code/100 != 4 || !strings.Contains(w.Body.String(), tc.want) || len(pasted) != 0 {
			t.Fatalf("%s: %d %s, pasted %q", tc.name, w.Code, w.Body, pasted)
		}
	}

	// The title's clipped thread is enough; the answers go in the questions'
	// order, whole.
	set(func() {
		screen, session, title = inputBoxScreen("› "), "", "work | 0193f0a2-1111-7222-8333-444455…"
	})
	want := codexReplyText([]codexQuestion{{Call: "call_A", Index: 0, Title: "删掉旧分支？"}, {Call: "call_A", Index: 1, Title: "推送吗？"}}, []string{long, "保留"})
	if w := post(answer); w.Code != 200 || len(pasted) != 1 || pasted[0] != want {
		t.Fatalf("answer: %d %s, pasted %d", w.Code, w.Body, len(pasted))
	}
	if w := post(answer); w.Code != 409 || !strings.Contains(w.Body.String(), "question_gone") || len(pasted) != 1 {
		t.Fatalf("answered again: %d %s, pasted %d", w.Code, w.Body, len(pasted))
	}

	// Typed in, but no record of this reply: never a success, and not typed twice.
	for i, rec := range []string{"none", "other answer", "aborted", "lost"} {
		call := "call_" + string(rune('B'+i))
		appendFile(t, rollout, codexAskLine("t1", call, "继续？"))
		set(func() { record = rec })
		b := `{"call":"` + call + `","answers":[{"index":0,"answer":"允许"}]}`
		if w := post(b); w.Code != 202 || !strings.Contains(w.Body.String(), "unconfirmed") || len(pasted) != 2+i {
			t.Fatalf("%s: %d %s, pasted %d", rec, w.Code, w.Body, len(pasted))
		}
		if rec == "none" {
			if w := post(b); w.Code != 409 || !strings.Contains(w.Body.String(), "question_sending") || len(pasted) != 2 {
				t.Fatalf("sent again: %d %s, pasted %d", w.Code, w.Body, len(pasted))
			}
		}
	}
}
