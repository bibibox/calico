package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
	}
}

// claudeAsking runs a PermissionRequest hook on w1:p1 as Claude does, with
// its record of the session saying it waits; said is what the hook printed,
// once it returned.
func claudeAsking(t *testing.T, s *Server, input map[string]any) (state func(status string, at int64), said chan string) {
	t.Helper()
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	os.MkdirAll(filepath.Join(config, "sessions"), 0o700)
	state = func(status string, at int64) {
		b, _ := json.Marshal(map[string]any{"sessionId": "s1", "status": status, "statusUpdatedAt": at})
		writeFileAtomic(filepath.Join(config, "sessions", strconv.Itoa(os.Getppid())+".json"), b, 0o600)
	}
	state("waiting", 1)
	in := map[string]any{"session_id": "s1", "hook_event_name": "PermissionRequest"}
	for k, v := range input {
		in[k] = v
	}
	raw, _ := json.Marshal(in)
	said = make(chan string, 1)
	go func() {
		var out bytes.Buffer
		runAsk([]string{s.claudeAskSock()}, bytes.NewReader(raw), &out)
		said <- strings.TrimSpace(out.String())
	}()
	return state, said
}

func heardOf(t *testing.T, said chan string) string {
	t.Helper()
	select {
	case out := <-said:
		return out
	case <-time.After(5 * time.Second):
		t.Fatal("the hook never returned")
		return ""
	}
}

func claudeAsksServer(t *testing.T) *Server {
	t.Helper()
	s, _, sent := askTestServer(t, "Working", nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		if got := sent(); len(got) != 0 {
			t.Errorf("keys sent to the terminal: %q", got)
		}
	})
	if err := s.serveClaudeAsks(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func dialogUp(t *testing.T, s *Server) *Approval {
	t.Helper()
	a, err := s.dialogNow(context.Background(), "w1:p1", "claude")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A side chat's edit is allowed or refused, never with all that follow.
func TestSideChatAskKeepsAsking(t *testing.T) {
	isolateForkOrigins(t)
	s := claudeAsksServer(t)
	edit := map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": "/w/a", "content": "x"},
		"permission_suggestions": []any{map[string]any{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}}
	for _, want := range [][]string{{askAllow, askAlways, askRefuse}, {askAllow, askRefuse}} {
		_, said := claudeAsking(t, s, edit)
		until(t, "the request", func() bool { return s.desk.first("w1:p1") != nil })
		a, acts := dialogUp(t, s), []string{}
		for _, c := range a.Choices {
			acts = append(acts, c.Act)
		}
		if !slices.Equal(acts, want) {
			t.Fatalf("choices %q, want %q", acts, want)
		}
		if code, out := askPost(s, map[string]any{"pane": "w1:p1", "id": a.ID, "interaction": a.Interaction.ID, "choice": len(want) - 1}); code != 200 {
			t.Fatalf("%d %v", code, out)
		}
		if got := heardOf(t, said); !strings.Contains(got, `"behavior":"deny"`) {
			t.Fatalf("its last choice says %s", got)
		}
		until(t, "the end of it", func() bool { return s.desk.first("w1:p1") == nil && !s.desk.redrawing("w1:p1") })
		s.recordForkOrigin("claude", "s1", "", &ForkOrigin{Kind: "claude", Session: "s0", Side: "q", At: time.Now()})
	}
}

// Each answer goes back down its request's own line, as Claude's hook output,
// and no key to the terminal.
func TestClaudeAskAnswered(t *testing.T) {
	const rule = `{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"ls:*"}],"behavior":"allow","destination":"localSettings"}`
	bash := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": askScript, "description": "Print pages"},
		"permission_suggestions": []any{json.RawMessage(rule)}}
	for _, tc := range []struct {
		name string
		pick map[string]any
		want string
	}{
		{"yes", map[string]any{"choice": 0}, `{"behavior":"allow"}`},
		{"yes, always", map[string]any{"choice": 1}, `{"behavior":"allow","updatedPermissions":[` + rule + `]}`},
		{"no", map[string]any{"choice": 2}, `{"behavior":"deny","interrupt":true}`},
		{"esc", map[string]any{"key": "esc"}, `{"behavior":"deny","interrupt":true}`},
		{"words", map[string]any{"text": "先看配置"}, `{"behavior":"deny","message":"先看配置"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := claudeAsksServer(t)
			_, said := claudeAsking(t, s, bash)
			until(t, "the request", func() bool { return s.desk.first("w1:p1") != nil })
			a := dialogUp(t, s)
			if a.Call.Detail != askScript || a.Call.Reason != "Print pages" || a.Call.Cut || a.Interaction.Source != askAgent ||
				len(a.Choices) != 3 || a.Choices[1].Act != askAlways || a.Choices[1].For != forRule || a.Choices[1].What != "ls:*" {
				t.Fatalf("%+v %+v", a, a.Call)
			}
			body := map[string]any{"pane": "w1:p1", "id": a.ID, "interaction": a.Interaction.ID}
			for k, v := range tc.pick {
				body[k] = v
			}
			if code, out := askPost(s, body); code != 200 {
				t.Fatalf("%d %v", code, out)
			}
			if got, want := heardOf(t, said), `{"hookSpecificOutput":{"decision":`+tc.want+`,"hookEventName":"PermissionRequest"}}`; got != want {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
			if code, out := askPost(s, body); code != 409 || out["state"] != askAnswered {
				t.Errorf("a second click: %d %v", code, out)
			}
		})
	}
}

// A request answered elsewhere ends its hook, which says nothing, and closes
// its card: an answer to it does nothing, to the next one's either.
func TestClaudeAskAnsweredElsewhere(t *testing.T) {
	s := claudeAsksServer(t)
	run := func(command string) map[string]any {
		return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": command}}
	}
	state, said := claudeAsking(t, s, run("ls"))
	until(t, "the request", func() bool { return s.desk.first("w1:p1") != nil })
	first := dialogUp(t, s)
	state("waiting", 2) // the next dialog is up already
	if out := heardOf(t, said); out != "" {
		t.Errorf("said %s", out)
	}
	until(t, "it closes", func() bool { return s.desk.first("w1:p1") == nil })
	if a := dialogUp(t, s); a != nil {
		t.Errorf("still up: %+v", a)
	}
	_, next := claudeAsking(t, s, run("rm -r x"))
	until(t, "the next", func() bool { return s.desk.first("w1:p1") != nil })
	if code, state := askAnswer(s, first.Interaction.ID, first.ID, 0); code != 409 || state != askElsewhere {
		t.Errorf("an answer to the first: %d %q", code, state)
	}
	if s.desk.first("w1:p1") == nil || len(next) != 0 {
		t.Error("it reached the next one")
	}
}

// With no Hub to take it, or a kind it leaves to the terminal, the hook
// returns at once and decides nothing.
func TestClaudeAskStandsAside(t *testing.T) {
	s, _, _ := askTestServer(t, "", nil)
	_, said := claudeAsking(t, s, map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}})
	if out := heardOf(t, said); out != "" {
		t.Errorf("no Hub: %s", out)
	}
	s = claudeAsksServer(t)
	_, said = claudeAsking(t, s, map[string]any{"tool_name": "AskUserQuestion", "tool_input": map[string]any{}})
	if out := heardOf(t, said); out != "" || s.desk.first("w1:p1") != nil {
		t.Errorf("a question: %s", out)
	}
}

// A sub-agent's request leaves Claude's record of the session alone; its log
// tells when its call was answered elsewhere.
func TestClaudeSubagentAskOver(t *testing.T) {
	dir := t.TempDir()
	in := claudeRequest{Agent: "a1", Transcript: filepath.Join(dir, "s1.jsonl"), Tool: "Bash", Input: json.RawMessage(`{"command":"ls", "description":"List"}`)}
	log := filepath.Join(claudeSubagentDir(in.Transcript), "agent-a1.jsonl")
	os.MkdirAll(filepath.Dir(log), 0o700)
	over, _ := claudeAskOver(in, os.Getppid(), dir)
	add := func(part string) {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintf(f, `{"message":{"content":[%s]}}`+"\n", part)
		f.Close()
	}
	for _, step := range []struct {
		part string
		want bool
	}{
		{`{"type":"tool_use","id":"t0","name":"Bash","input":{"command":"ls","description":"List"}}`, false},
		{`{"type":"tool_result","tool_use_id":"other"}`, false},
		{`{"type":"tool_result","tool_use_id":"t0"}`, true},
	} {
		if add(step.part); over() != step.want {
			t.Errorf("after %s: %v", step.part, !step.want)
		}
	}
	add(`{"type":"tool_use","id":"t1","name":"Bash","input":{"description":"List","command":"ls"}}`)
	if claudeCallDone(log, in) {
		t.Error("the same call made again is open")
	}
	add(`{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"ls","description":"List"}}`)
	if add(`{"type":"tool_result","tool_use_id":"t2"}`); claudeCallDone(log, in) {
		t.Error("two alike: one of them is open yet")
	}
	if add(`{"type":"tool_result","tool_use_id":"t1"}`); !claudeCallDone(log, in) {
		t.Error("both are done")
	}
}

func TestClaudeCallLaidOut(t *testing.T) {
	for _, tc := range []struct{ tool, input, kind, ask, detail string }{
		{"Write", `{"file_path":"/w/a.txt","content":"one\ntwo\n"}`, askWrite, "Do you want to create a.txt?", "/w/a.txt\n\n+ one\n+ two"},
		{"Edit", `{"file_path":"/w/a.go","old_string":"a\nb\nc","new_string":"a\nB\nc"}`, askEdit, "Do you want to make this edit to a.go?", "/w/a.go\n\n  a\n- b\n+ B\n  c"},
		{"NotebookEdit", `{"notebook_path":"/w/a.ipynb","cell_id":"c1","edit_mode":"delete"}`, askTool, "Do you want to use NotebookEdit?", "{\n  \"notebook_path\": \"/w/a.ipynb\",\n  \"cell_id\": \"c1\",\n  \"edit_mode\": \"delete\"\n}"},
		{"mcp__db__query", `{"sql":"select 1"}`, askTool, "Do you want to use mcp__db__query?", "{\n  \"sql\": \"select 1\"\n}"},
	} {
		c := claudeRequest{Tool: tc.tool, Input: json.RawMessage(tc.input)}.call()
		if c.Kind != tc.kind || c.Ask != tc.ask || c.Detail != tc.detail {
			t.Errorf("%s: %+v", tc.tool, c)
		}
	}
	old := filepath.Join(t.TempDir(), "old.txt")
	os.WriteFile(old, []byte("kept?"), 0o600)
	if c := (claudeRequest{Tool: "Write", Input: json.RawMessage(`{"file_path":"` + old + `","content":"x"}`)}).call(); !c.Over || c.Ask != "Do you want to overwrite old.txt?" {
		t.Errorf("in place of a file there: %+v", c)
	}
	if c, ok := claudeAlways([]claudeUpdate{{Type: "setMode", Mode: "acceptEdits"}, {Type: "addDirectories"}}); ok {
		t.Errorf("part of it is a change there are no words for: %+v", c)
	}
}

// Codex's daemon tells Calico each open request as it joins the thread and
// takes its answer; one answered elsewhere leaves the desk, and so do all
// with the connection.
func TestCodexAsks(t *testing.T) {
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	msg := func(id any, method string, p map[string]any) map[string]any {
		p["threadId"] = thread
		return map[string]any{"id": id, "method": method, "params": p}
	}
	run := msg(7, "item/commandExecution/requestApproval", map[string]any{"itemId": "c1", "reason": codexWhy, "command": "/bin/zsh -lc 'ls -l'", "environmentId": "local",
		"availableDecisions": []any{"accept", map[string]any{"acceptWithExecpolicyAmendment": map[string]any{"execpolicy_amendment": []string{"ls", "-l"}}}, map[string]any{"later": 1}, "cancel"}})
	_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{thread}}
		case "thread/resume":
			return codexReplayed{map[string]any{}, []map[string]any{run}}
		}
		return map[string]any{}
	})
	s, _, sent := askTestServer(t, "", nil)
	bound := func(native string) { s.threads.set(map[string]string{native: "w1:p1"}) }
	bound(thread)
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { s.watchCodexAsks(ctx); close(over) }()
	until(t, "the request", func() bool { return s.desk.first("w1:p1") != nil })
	a := dialogUp(t, s)
	acts := ""
	for _, c := range a.Choices {
		acts += c.Act + ":" + c.For + ":" + c.What + "|"
	}
	if a.Call.Detail != "ls -l" || a.Call.Reason != codexWhy || a.Call.Note != "" || a.Freeform || acts != "allow::|always:prefix:ls -l|refuse::|" {
		t.Fatalf("%+v %q", a.Call, acts)
	}
	if code, state := askAnswer(s, a.Interaction.ID, a.ID, 0); code != 200 || len(sent()) != 0 {
		t.Fatalf("%d %q, keys %q", code, state, sent())
	}
	until(t, "the answer reaches the daemon", func() bool { c := calls(); return c[len(c)-1] == "" })

	f := codexFollow{s: s, joined: map[string]string{thread: "w1:p1"}, open: map[string]*agentAsk{}, edits: map[string]string{}}
	take := func(m map[string]any) {
		p, _ := json.Marshal(m["params"])
		id, _ := json.Marshal(m["id"])
		f.take(codexHeard{id, m["method"].(string), p})
	}
	take(msg(nil, "item/started", map[string]any{"item": map[string]any{"id": "e1", "type": "fileChange", "changes": []any{map[string]any{"path": "/w/a", "diff": "+one\n", "kind": map[string]any{"type": "update", "move_path": "/w/b"}}}}}))
	take(msg("r-8", "item/fileChange/requestApproval", map[string]any{"itemId": "e1"}))
	if a := s.desk.first("w1:p1"); a == nil || a.call.Detail != "/w/a → /w/b\n+one" || len(a.choices) != 3 {
		t.Fatalf("an edit: %+v", a)
	}
	take(msg(nil, "serverRequest/resolved", map[string]any{"requestId": 7}))
	if s.desk.first("w1:p1") == nil {
		t.Error("another request's end closed it")
	}
	take(msg(nil, "serverRequest/resolved", map[string]any{"requestId": "r-8"}))
	if s.desk.first("w1:p1") != nil {
		t.Error("answered elsewhere, it is still up")
	}
	take(msg(9, "item/fileChange/requestApproval", map[string]any{"itemId": "never told"}))
	if s.desk.first("w1:p1") != nil {
		t.Error("an edit nothing is known of can be allowed")
	}

	// /new: the pane left the thread. What it asked before takes no answer, and nothing of it is taken after.
	take(msg(10, "item/commandExecution/requestApproval", map[string]any{"itemId": "c2", "command": "ls"}))
	old := s.desk.first("w1:p1")
	bound("01a29f79-0000-7b60-befe-c755b933675d")
	if old == nil || old.answer(context.Background(), "accept") != errAskLeft {
		t.Error("an answer for a thread the pane left")
	}
	f.unsubscribe = func(string) {}
	take(msg(11, "item/commandExecution/requestApproval", map[string]any{"itemId": "c3", "command": "rm -r x"}))
	if s.desk.first("w1:p1") != nil || len(f.joined) != 0 {
		t.Errorf("a thread the pane left asks there: %+v", s.desk.first("w1:p1"))
	}
	cancel()
	<-over
}

// A sub-agent's request, which its terminal shows nothing of and herdr calls
// working, waits on the human all the same: in the list, once the pane's
// clocks have had their say, and in the to-do queue.
func TestSubagentAskWaitsOnTheHuman(t *testing.T) {
	s, _, _ := askTestServer(t, "✻ Waiting for 2 background agents to finish", nil)
	kind := "claude"
	pass := func() (AgentView, []PendingItem) {
		t.Helper()
		st := s.statePass(t.Context(), herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "w1:p1", WorkspaceID: "w1", TerminalID: "t1", Agent: &kind, AgentStatus: workerStatusWorking}}}, true)
		if len(st.Agents) != 1 {
			t.Fatalf("%+v", st.Agents)
		}
		s.withTodo(t.Context(), &st, nil)
		return st.Agents[0], st.Todo
	}
	a := claudeRequest{Pane: "w1:p1", Agent: "a1", Tool: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}.ask()
	s.desk.put(a)
	if v, todo := pass(); v.Status != workerStatusBlocked || v.DisplayStatus != workerStatusBlocked || !v.Working || len(todo) != 1 || todo[0].Ask.Call.Detail != "ls" {
		t.Errorf("asking: %s %s working=%v todo=%+v", v.Status, v.DisplayStatus, v.Working, todo)
	}
	s.dropAsk(a)
	if v, todo := pass(); v.Status != workerStatusWorking || len(todo) != 0 {
		t.Errorf("answered: %s todo=%+v", v.Status, todo)
	}
}

// The terminal draws an answered request's dialog a moment longer, and may
// have been read then: neither shows it again. One it shows after that is its own.
func TestAnsweredAskNotReadOffTheScreen(t *testing.T) {
	s, set, sent := askTestServer(t, codexDialog(codexWhy, "ls"), nil)
	todo := func() []PendingItem {
		st := PaneState{Agents: []AgentView{{PaneID: "w1:p1", Kind: "codex", Status: workerStatusBlocked}}}
		s.withTodo(t.Context(), &st, nil)
		return st.Todo
	}
	a := codexAskParams{Command: "ls", Reason: codexWhy}.ask(false, "")
	a.pane, a.answer = "w1:p1", func(context.Context, any) error { return nil }
	s.desk.put(a)
	s.herdr.PendingAsk(t.Context(), "w1:p1") // read while it is up
	up := todo()
	if len(up) != 1 || up[0].Ask.Interaction.Source != askAgent {
		t.Fatalf("%+v", up)
	}
	if code, _ := askAnswer(s, up[0].Ask.Interaction.ID, up[0].Ask.ID, 0); code != 200 {
		t.Fatal(code)
	}
	if left := todo(); len(left) != 0 {
		t.Errorf("shown again: %+v", left[0].Ask)
	}
	set("Working")
	s.herdr.mu.Lock()
	s.herdr.asks = map[string]askCheck{"w1:p1": {at: time.Now(), read: true, asks: true, approval: &Approval{ID: "old"}}}
	s.herdr.mu.Unlock()
	until(t, "redrawn", func() bool { return !s.desk.redrawing("w1:p1") })
	if left := todo(); len(left) != 0 {
		t.Errorf("off an old reading: %+v", left[0].Ask)
	}
	set(codexDialog(codexWhy, "pwd"))
	if now := todo(); len(now) != 1 || now[0].Ask.Interaction.Source != askScreen || len(sent()) != 0 {
		t.Errorf("the next one, its screen's: %+v", now)
	}
}

// What Codex offers to allow from now on reads as its dialog has it: a
// script without its shell; none for one of several lines.
func TestCodexDecisionPrefix(t *testing.T) {
	for want, prefix := range map[string][]string{"git 'a b'": {"git", "a b"}, "ls -l | head": {"/bin/zsh", "-lc", "ls -l | head"}, "": {"/bin/zsh", "-lc", "ls\npwd"}} {
		d, _ := json.Marshal(map[string]any{"acceptWithExecpolicyAmendment": map[string]any{"execpolicy_amendment": prefix}})
		if c, ok := codexDecision(d, false); ok != (want != "") || c.What != want {
			t.Errorf("%q: %+v %v", prefix, c, ok)
		}
	}
}

// A daemon that never answers a call is left, and with it what it brought.
func TestCodexDaemonHangs(t *testing.T) {
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	defer func(d time.Duration) { codexAsksCall = d }(codexAsksCall)
	codexAsksCall = 100 * time.Millisecond
	hang := make(chan struct{})
	sock, _, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/loaded/list" {
			<-hang
		}
		return map[string]any{}
	})
	t.Cleanup(func() { close(hang) })
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	s.threads.set(map[string]string{thread: "w1:p1"})
	done := make(chan struct{})
	go func() { s.followCodexAsks(context.Background(), sock, nil); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("still waiting on it")
	}
}

// A hook that starts once its dialog is answered already brings nothing: no
// later change would tell it is over.
func TestClaudeAskOverBeforeItStarts(t *testing.T) {
	s := claudeAsksServer(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // claudeAsking makes its own; this one keeps no record
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	var out bytes.Buffer
	runAsk([]string{s.claudeAskSock()}, strings.NewReader(`{"session_id":"s1","tool_name":"Bash","tool_input":{"command":"ls"}}`), &out)
	if out.Len() != 0 || s.desk.first("w1:p1") != nil {
		t.Errorf("said %q, %+v", out.String(), s.desk.first("w1:p1"))
	}
}

// Calico allows nothing on the desk by itself, whatever its settings say by
// then, nor presses a key for it. A Claude it starts to ask nothing brings
// nothing there: its rare dialog is answered off its screen, as before.
func TestDeskIsTheHumans(t *testing.T) {
	s, _, sent := askTestServer(t, claudeDialog("ls", "List", ""), nil)
	sp := &Super{s: s, st: &State{Workers: map[string]*Worker{"wk": {ID: "w1", Name: "wk", PaneID: "w1:p1"}}}, subs: map[chan struct{}]bool{}}
	s.sup = sp
	a := claudeRequest{Pane: "w1:p1", Tool: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}.ask()
	a.answer = func(context.Context, any) error { t.Error("answered"); return nil }
	s.desk.put(a)
	if sp.answerTrust(t.Context(), "w1:p1", "/w") || s.desk.first("w1:p1") != a || len(sent()) != 0 {
		t.Errorf("answered by itself: %q", sent())
	}
	if err := s.chooseShown(t.Context(), "w1:p1", claudeDialog("ls", "List", ""), Choice{Keys: []string{"enter"}}); err == nil || len(sent()) != 0 {
		t.Error("a key for a request on the desk")
	}
	s.dropAsk(a)
	if err := s.chooseShown(t.Context(), "w1:p1", claudeDialog("ls", "List", ""), Choice{Keys: []string{"enter"}}); err == nil || len(sent()) != 0 {
		t.Error("a key for a dialog that just ended")
	}
	hooked := func(args ...string) bool {
		got, err := s.claudeSettingsArgs(t.Context(), args, t.TempDir(), false)
		return err == nil && strings.Contains(strings.Join(got, " "), "PermissionRequest")
	}
	if !hooked("--model", "opus") || !hooked("--permission-mode", "bypassPermissions") || hooked(bypassArgs("claude")...) {
		t.Error("whose requests come here")
	}
}

// The router's answer is for the one request it names, however late it comes
// and whatever it was told of since; one that names none answers none.
func TestRouterAnswersTheRequestItNames(t *testing.T) {
	s, _, sent := askTestServer(t, "Working", nil)
	sp := &Super{s: s, st: &State{Workers: map[string]*Worker{"wk": {ID: "w1", Name: "wk", PaneID: "w1:p1", Status: workerStatusBlocked}}}, subs: map[chan struct{}]bool{}}
	s.sup = sp
	var got []string
	put := func(command string) *agentAsk {
		a := claudeRequest{Pane: "w1:p1", Tool: "Bash", Input: json.RawMessage(`{"command":"` + command + `"}`)}.ask()
		a.answer = func(context.Context, any) error { got = append(got, command); return nil }
		s.desk.put(a)
		return a
	}
	answer := func(ask string) (int, string) {
		b, _ := json.Marshal(map[string]string{"worker": "wk", "choice": "1", "ask": ask})
		rec := httptest.NewRecorder()
		s.superAnswer(rec, httptest.NewRequest(http.MethodPost, "/api/super/answer", bytes.NewReader(b)))
		var out struct{ Error string }
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out.Error
	}
	a := put("ls")
	first, _ := sp.askText(t.Context(), "w1:p1")
	if !strings.Contains(first.request, "ls") || !strings.Contains(first.choices, "1. Yes") || !strings.HasSuffix(first.answerCmd("calico", "w1"), "answer w1 <choice> --ask "+first.id) {
		t.Fatalf("%+v", first)
	}
	put("rm -r x")
	s.dropAsk(a)                                // answered in its terminal
	next, _ := sp.askText(t.Context(), "w1:p1") // and the router is told of the next one
	for _, ask := range []string{first.id, ""} {
		if code, said := answer(ask); code != 409 || !strings.Contains(said, "rm -r x") || !strings.Contains(said, "--ask "+next.id) || len(got) != 0 {
			t.Fatalf("naming %q: %d %s, went to %q", ask, code, said, got)
		}
	}
	if code, said := answer(next.id); code != 200 || !slices.Equal(got, []string{"rm -r x"}) || len(sent()) != 0 {
		t.Errorf("its own: %d %s, %q", code, said, got)
	}
}

// The same for a dialog only its screen tells, Esc too: one named goes to that
// one or nowhere, and none goes to a dialog the router was not told of.
func TestRouterNamesAScreensDialog(t *testing.T) {
	one, two := codexDialog(codexWhy, "ls"), codexDialog(codexWhy, "rm -r x")
	s, set, sent := askTestServer(t, one, nil)
	sp := &Super{s: s, st: &State{Workers: map[string]*Worker{"wk": {ID: "w1", Name: "wk", PaneID: "w1:p1", Status: workerStatusBlocked}}}, subs: map[chan struct{}]bool{}}
	s.sup = sp
	answer := func(choice, ask string) (int, string) {
		b, _ := json.Marshal(map[string]string{"worker": "wk", "choice": choice, "ask": ask})
		rec := httptest.NewRecorder()
		s.superAnswer(rec, httptest.NewRequest(http.MethodPost, "/api/super/answer", bytes.NewReader(b)))
		return rec.Code, rec.Body.String()
	}
	first, _ := sp.askText(t.Context(), "w1:p1")
	set(two)
	for _, c := range [][2]string{{"esc", first.id}, {"1", first.id}, {"1", ""}, {"esc", ""}} {
		if code, said := answer(c[0], c[1]); code != 409 || !strings.Contains(said, "--ask") || strings.Contains(said, first.id) || len(sent()) != 0 {
			t.Errorf("%q naming %q: %d %s, keys %q", c[0], c[1], code, said, sent())
		}
	}
	next, _ := sp.askText(t.Context(), "w1:p1")
	if code, said := answer("1", next.id); code != 200 || len(sent()) == 0 {
		t.Errorf("its own: %d %s", code, said)
	}
	set("Working")
	n := len(sent())
	if code, _ := answer("esc", next.id); code != 409 || len(sent()) != n {
		t.Errorf("a late Esc to a pane at work again: %d, keys %q", code, sent()[n:])
	}
}

// A pane's thread is the one its title, herdr or its launch names: never one
// paired by folder or time, a worker's record of its session included.
func TestCodexPaneThreads(t *testing.T) {
	const thread, next = "01a29f79-8225-7b60-befe-c755b933675d", "01a29f79-9999-7b60-befe-c755b933675d"
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	kind, name := "codex", "wk"
	sp.st.Workers = map[string]*Worker{"wk": {ID: "w1", Name: "wk", Kind: "codex", PaneID: "w1:p1", Session: thread, Status: workerStatusWorking}}
	pass := func(told string) map[string]string {
		a := Agent{Name: &name, PaneID: "w1:p1", WorkspaceID: "w1", Agent: &kind}
		if told != "" {
			a.Session = &struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}{"id", told}
		}
		s.statePass(t.Context(), herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "w1:p1", WorkspaceID: "w1", TerminalID: "t1", Agent: &kind, AgentStatus: workerStatusWorking}}, agents: []Agent{a}, agentsOK: true, listed: map[string]bool{"": true}}, true)
		return s.codexPaneThreads()
	}
	if got := pass(""); len(got) != 0 {
		t.Errorf("its worker's record alone: %v", got)
	}
	if got := pass(thread); len(got) != 1 || got[thread] != "w1:p1" {
		t.Errorf("herdr tells: %v", got)
	}
	s.rememberPaneSession("w1:p1", "codex", next)
	if got := pass(""); len(got) != 1 || got[next] != "w1:p1" {
		t.Errorf("its launch tells: %v", got)
	}
	s.herdr.SetBorn("w1:p1", true)
	s.codexTitles = map[string]*codexTitlePane{"w1:p1": {prefix: "01a29f79-aaaa-7b60-befe-c755b"}}
	if got := s.codexPaneThreads(); len(got) != 0 {
		t.Errorf("its title names another by now: %v", got)
	}
}

// An answer whose line is gone by the time it goes says so.
func TestAgentAskLineGone(t *testing.T) {
	s, _, _ := askTestServer(t, "", nil)
	here, there := net.Pipe()
	there.Close()
	a := &agentAsk{id: "x1", pane: "w1:p1", choices: []agentChoice{{Choice{Label: "Yes", Act: askAllow}, "ok"}}, refuse: func() any { return "no" },
		answer: func(context.Context, any) error { _, err := here.Write([]byte("x")); return err }}
	s.desk.put(a)
	up := dialogUp(t, s)
	if code, state := askAnswer(s, up.Interaction.ID, up.ID, 0); code != 409 || state != askElsewhere || s.desk.first("w1:p1") != nil {
		t.Errorf("%d %q", code, state)
	}
}
