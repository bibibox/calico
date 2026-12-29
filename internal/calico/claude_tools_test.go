package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// toolCalls runs one of Calico's tool servers on msgs and returns its answers
// by request id.
func toolCalls(t *testing.T, args []string, msgs ...string) map[string]map[string]any {
	t.Helper()
	var out bytes.Buffer
	runTools(args, strings.NewReader(strings.Join(msgs, "\n")+"\n"), &out)
	got := map[string]map[string]any{}
	for line := range strings.Lines(out.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got[fmt.Sprint(m["id"])] = m
	}
	return got
}

// said is what a call's answer says, and whether it refused the call.
func said(m map[string]any) (text string, refused bool) {
	res, _ := m["result"].(map[string]any)
	refused, _ = res["isError"].(bool)
	if parts, _ := res["content"].([]any); len(parts) == 1 {
		text, _ = parts[0].(map[string]any)["text"].(string)
	}
	return text, refused
}

func callTool(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

// Both servers list tools Claude Code takes as they are: it cuts a description
// at 2 KB.
func TestToolServersList(t *testing.T) {
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	for _, c := range []struct {
		args  []string
		about bool
		names []string
	}{
		{[]string{"turn"}, false, []string{"update_plan", "wrap_up"}},
		{[]string{"session", "/nowhere.sock"}, true, []string{"start_session", "dismiss_task"}},
	} {
		got := toolCalls(t, c.args, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{}}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`)
		hello, _ := got["1"]["result"].(map[string]any)
		if about, _ := hello["instructions"].(string); hello["protocolVersion"] != "2025-03-26" || (about != "") != c.about || len(about) >= 2048 || got["3"]["error"] == nil || len(got) != 3 {
			t.Fatalf("%q: %v", c.args, got)
		}
		b, _ := json.Marshal(got["2"]["result"])
		var list struct {
			Tools []struct {
				Name, Description string
				InputSchema       map[string]any
			}
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range list.Tools {
			names = append(names, tool.Name)
			if n := len(tool.Description); n == 0 || n >= 2048 || tool.InputSchema["type"] != "object" {
				t.Errorf("%s: a description of %d bytes, schema %v", tool.Name, n, tool.InputSchema["type"])
			}
		}
		if !slices.Equal(names, c.names) {
			t.Errorf("%q lists %q", c.args, names)
		}
	}
}

// The turn's tools say what the page will show: a call that is wrong, or asks
// for a button Calico does not have, is refused with why, and changes nothing.
func TestTurnTools(t *testing.T) {
	t.Chdir(t.TempDir()) // no repository, so nothing to commit
	calls := []struct {
		name, args string
		refused    bool
		says       string
	}{
		{"update_plan", `{"advance":true}`, true, "there is none"},
		{"update_plan", `{"items":[{"content":"Read","status":"in_progress"}],"scope":"first_task"}`, true, "intro"},
		{"update_plan", `{"intro":"i","items":[{"content":"Read","status":"in_progress"}]}`, true, "scope"},
		{"update_plan", `{"intro":"i","scope":"first_task","items":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`, true, "only one"},
		{"update_plan", `{"intro":"i","scope":"first_task","items":[{"content":"Read","status":"in_progress"},{"content":"Build","status":"pending"},{"content":"Ship","status":"pending"}]}`, false, "0 of 3 steps done; now: Read. App actions wrap_up can offer: archive, new_session."},
		{"update_plan", `{"advance":true}`, false, "1 of 3 steps done; now: Build."},
		{"update_plan", `{"done":[4]}`, true, "no step 4"},
		{"update_plan", `{"done":[0]}`, true, "no step 0"},
		{"update_plan", `{"done":[3],"start":1}`, false, "1 of 3 steps done; now: Read."}, // Build waits again
		{"wrap_up", `{"ask":"Go on?","actions":[{"label":"Yes"}]}`, true, "recap is missing"},
		{"wrap_up", `{"recap":"r","ask":"Go on?"}`, true, "needs 1 or 2 actions"},
		{"wrap_up", `{"recap":"r","blocked":true}`, true, "go with a question"},
		{"wrap_up", `{"recap":"r","ask":"Commit?","actions":[{"action":"commit"}]}`, true, `cannot do "commit"`},
		{"wrap_up", `{"recap":"r","ask":"Go on?","actions":[{"label":"/clear"}]}`, true, "would run as a command"},
		{"wrap_up", `{"recap":"r","ask":"Go on?","actions":[{"label":"Yes"},{"label":"Yes"}]}`, true, "the same"},
		{"wrap_up", `{"recap":"` + strings.Repeat("长", 301) + `"}`, true, "301 characters"},
		{"update_plan", `{"start":2}`, false, "1 of 3 steps done; now: Build."}, // a refused wrap_up checked nothing off
		{"wrap_up", `{"recap":"r","ask":"Commit?","actions":"[{\"label\":\"Commit it\"},{\"action\":\"archive\"}]"}`, false, "The update_plan list is checked off."},
		{"wrap_up", `{"recap":"r"}`, false, "Nothing is pending, so no question shows; the recap goes to the session list."},
	}
	var msgs []string
	for i, c := range calls {
		msgs = append(msgs, callTool(i, c.name, c.args))
	}
	got := toolCalls(t, []string{"turn"}, msgs...)
	for i, c := range calls {
		text, refused := said(got[fmt.Sprint(i)])
		if refused != c.refused || !strings.Contains(text, c.says) || c.refused && c.name == "wrap_up" && !strings.HasPrefix(text, wrapRefused) {
			t.Errorf("%s %s: refused %t, %q", c.name, c.args, refused, text)
		}
	}
}

// commit is offered, and shown, only while the repository the session's folder
// is in has changes, asked of git at each call; a folder without one, or a git
// that fails or is out of time, has none.
func TestTurnToolsCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	sub, file := filepath.Join(repo, "sub"), filepath.Join(repo, "a.txt")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const plan, wrap = `{"intro":"i","scope":"first_task","items":[{"content":"Read","status":"in_progress"}]}`,
		`{"recap":"r","ask":"Commit?","actions":[{"action":"commit"},{"label":"Not now"}]}`
	tools := &turnTools{dir: sub}
	check := func(why string, want bool) {
		t.Helper()
		text, err := tools.call(t.Context(), "update_plan", json.RawMessage(plan))
		if err != nil || strings.HasSuffix(text, "can offer: archive, new_session, commit.") != want || !strings.Contains(text, "can offer: archive, new_session") {
			t.Errorf("%s: the plan says %q %v", why, text, err)
		}
		text, err = tools.call(t.Context(), "wrap_up", json.RawMessage(wrap))
		if want && (err != nil || !strings.HasPrefix(text, "Shown")) || !want && (err == nil || !strings.HasPrefix(err.Error(), wrapRefused)) {
			t.Errorf("%s: the box says %q %v", why, text, err)
		}
	}
	check("no repository", false)
	runProjectGit(t, repo, "init", "-q")
	check("an empty one", false)
	write("one")
	check("a new file", true)
	t.Chdir(sub) // as Claude Code starts it
	if text, refused := said(toolCalls(t, []string{"turn"}, callTool(1, "wrap_up", wrap))["1"]); refused {
		t.Errorf("from the server's own folder: %q", text)
	}
	runProjectGit(t, repo, "add", "a.txt")
	check("one staged", true)
	runProjectGit(t, repo, "commit", "-q", "-m", "one")
	check("all committed", false)
	write("two")
	check("a change", true)
	late, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	if canCommit(late, repo) {
		t.Error("a git out of time has changes")
	}
	t.Setenv("PATH", t.TempDir())
	check("no git", false)
}

// A background is counted in characters, whatever they take in bytes; a card
// proposed as a fork without one does not start fresh, and stays.
func TestSessionTaskBackground(t *testing.T) {
	for n, ok := range map[int]bool{minBackground - 1: false, minBackground: true} {
		if err := (&sessionTask{Prompt: "p", Background: strings.Repeat("长", n)}).checkBrief(); (err == nil) != ok {
			t.Errorf("%d characters: %v", n, err)
		}
	}
	r := newPaneRig(t)
	s := r.h.srv
	text, err := taskTool(t, s, "w1:p1", "start_session", map[string]any{"initiation": "own_initiative", "title": "Split it", "prompt": "Split it", "context": "fork"})
	if err != nil {
		t.Fatal(err)
	}
	resp, raw := r.h.doOwner(http.MethodPost, "/api/panes/w1:p1/tasks/"+taskIDRe.FindString(text), map[string]any{"action": "start", "context": "fresh"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "背景说明") || len(r.sentNow()) != 0 {
		t.Errorf("started fresh: %d %s, sent %q", resp.StatusCode, raw, r.sentNow())
	}
	if left := s.tasksOn("w1:p1"); len(left) != 1 || left[0].State != taskOpen || left[0].Context != "fork" {
		t.Errorf("its card: %+v", left)
	}
}

// A session with no pane never reaches the Hub.
func TestSessionToolsWithNoPane(t *testing.T) {
	dir, err := os.MkdirTemp("", "calico") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := passToolCall(sock, "")(t.Context(), "start_session", nil); err == nil || !strings.Contains(err.Error(), "nothing was proposed") {
		t.Errorf("with no pane: %v", err)
	}
	ln.(*net.UnixListener).SetDeadline(time.Now().Add(50 * time.Millisecond))
	if conn, err := ln.Accept(); err == nil {
		conn.Close()
		t.Error("it dialed the Hub")
	}
}

func TestClaudeInitialTools(t *testing.T) {
	home := t.TempDir()
	s := &Server{home: home, dataDir: home, sup: &Super{bin: filepath.Join(home, "calico")}}
	dir := must(os.MkdirTemp(home, claudeLaunchPrefix))
	ctx, env := claudeToolsEnv(t.Context(), map[string]string{"KEEP": "1"}, must(s.claudeToolArgs(nil, true)), dir)
	settings := func(ctx context.Context) string {
		args := must(s.claudeSettingsArgs(ctx, nil, home, false))
		return args[slices.Index(args, "--settings")+1]
	}
	if env["KEEP"] != "1" || env[claudeToolDirEnv] != dir || !strings.Contains(settings(ctx), "_tools wait") {
		t.Fatal("a prompt at startup must wait for this launch's tools")
	}
	plain, _ := claudeToolsEnv(t.Context(), nil, nil, dir)
	if strings.Contains(settings(plain), "_tools wait") || strings.Contains(settings(t.Context()), "_tools wait") {
		t.Fatal("an ordinary launch must not wait for tools")
	}

	t.Setenv(claudeToolDirEnv, dir)
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	toolCalls(t, []string{"turn"}, list)
	toolCalls(t, []string{"session", "/unused"}, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	synctest.Test(t, func(t *testing.T) {
		go func() {
			time.Sleep(250 * time.Millisecond)
			toolCalls(t, []string{"session", "/unused"}, list)
		}()
		start := time.Now()
		toolCalls(t, []string{"wait"})
		if d := time.Since(start); d < 250*time.Millisecond || d >= time.Second {
			t.Fatalf("waited %v for two tool lists", d)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("launch directory left behind: %v", err)
	}
	waitBudget := func(t *testing.T) {
		start := time.Now()
		toolCalls(t, []string{"wait"})
		if d := time.Since(start); d != time.Second {
			t.Fatalf("waited %v without both tool lists", d)
		}
	}
	// A long trust dialog outlived the directory: wait without recreating it.
	synctest.Test(t, waitBudget)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expired launch directory recreated: %v", err)
	}
	// One server disabled: let the prompt through, with the one that listed.
	t.Setenv(claudeToolDirEnv, must(os.MkdirTemp(home, claudeLaunchPrefix)))
	toolCalls(t, []string{"turn"}, list)
	synctest.Test(t, waitBudget)
}

// The launch line must fit in a shell even when the prompt does not.
func TestClaudeToolArgs(t *testing.T) {
	isolateForkOrigins(t)
	dir := filepath.Join(t.TempDir(), "calico data")
	s := &Server{home: dir, dataDir: dir, sup: &Super{bin: filepath.Join(dir, "calico")}}
	read := func(args []string) (servers []string, allowed, file string) {
		t.Helper()
		for _, a := range args {
			flag, v, ok := strings.Cut(a, "=")
			var cfg struct {
				Servers map[string]struct {
					Command string
					Args    []string
					Env     map[string]string
				} `json:"mcpServers"`
			}
			switch {
			case !ok:
				t.Fatalf("%q would take the flag after it", a)
			case flag == "--mcp-config":
				if err := json.Unmarshal([]byte(v), &cfg); err != nil {
					t.Fatal(err)
				}
				for name, c := range cfg.Servers {
					servers = append(servers, name)
					if name == taskServer && (c.Args[2] != filepath.Join(dir, "asks.sock") || c.Env["HERDR_PANE_ID"] == "") || c.Command == "" || c.Args[0] != "_tools" {
						t.Fatalf("%s: %+v", name, c)
					}
				}
				slices.Sort(servers)
			case flag == "--allowedTools":
				allowed = v
			case flag == "--append-system-prompt-file":
				file = v
			default:
				t.Fatalf("flag %q", a)
			}
		}
		return servers, allowed, file
	}
	holds := func(file, want string) {
		t.Helper()
		if got := string(must(os.ReadFile(file))); got != want {
			t.Fatalf("%s holds %q, want %q", file, got, want)
		}
	}
	args := must(s.claudeToolArgs([]string{"--session-id", "x"}, true))
	line := strings.Join(args, " ")
	servers, allowed, file := read(args)
	if !slices.Equal(servers, []string{taskServer, turnServer}) || strings.Contains(line, "\n") || len(line) > 2900 ||
		allowed != "mcp__ccd_turn__update_plan,mcp__ccd_turn__wrap_up,mcp__ccd_session__start_session,mcp__ccd_session__dismiss_task" {
		t.Fatalf("%d bytes: %q", len(line), args)
	}
	servers, allowed, turnFile := read(must(s.claudeToolArgs(nil, false, "my-claude", "--verbose")))
	if !slices.Equal(servers, []string{turnServer}) || strings.Contains(allowed, taskServer) {
		t.Fatalf("a wrapper's: %q %q", servers, allowed)
	}
	if !strings.Contains(claudeTurnPrompt, planTool) || strings.Contains(claudeTurnPrompt, taskServer) ||
		!strings.Contains(claudeTaskPrompt, "mcp__"+taskServer+"__start_session") {
		t.Fatal("each prompt must refer only to tools available for its launch")
	}
	holds(turnFile, claudeTurnPrompt)
	holds(file, claudeTurnPrompt+claudeTaskPrompt) // the wrapper's left it alone
	t.Chdir(dir)
	s.dataDir = "."
	if _, _, got := read(must(s.claudeToolArgs(nil, false))); got != turnFile {
		t.Errorf("from a relative data directory: %q, want %q", got, turnFile)
	}
	s.dataDir = dir

	was := must(os.Stat(file))
	must(s.claudeToolArgs(nil, true))
	if !os.SameFile(was, must(os.Stat(file))) {
		t.Error("the same prompt was written again")
	}
	if err := os.WriteFile(file, []byte("an older one"), 0o600); err != nil {
		t.Fatal(err)
	}
	must(s.claudeToolArgs(nil, true))
	holds(file, claudeTurnPrompt+claudeTaskPrompt)
	s.dataDir = file
	if got, err := s.claudeToolArgs(nil, true); err == nil || got != nil {
		t.Errorf("with no place for the file: %q %v", got, err)
	}
	s.dataDir = dir

	for _, got := range [][]string{
		must(s.claudeToolArgs(nil, true, "env", "-S", `claude --append-system-prompt "Be brief"`)),
		must(s.claudeToolArgs([]string{"--append-system-prompt-file=mine.md"}, true)),
	} {
		if servers, _, file := read(got); len(servers) != 2 || file != "" {
			t.Errorf("over a prompt of its own: %q", got)
		}
	}
	s.recordForkOrigin("claude", paneRigNative, "", &ForkOrigin{Kind: "claude", Session: "src", Side: "why?"})
	for why, got := range map[string][]string{
		"its own settings": must(s.claudeToolArgs([]string{"--settings", "team.json"}, true)),
		"a wrapper's":      must(s.claudeToolArgs(nil, true, "claude", "--settings=team.json")),
		"a side chat":      must(s.claudeToolArgs([]string{"--resume", paneRigNative}, true)),
		"a node's":         must((&Server{node: true, home: dir, dataDir: dir}).claudeToolArgs(nil, true)),
	} {
		if got != nil {
			t.Errorf("%s: %q", why, got)
		}
	}
}

func claudeSaid(id, text string, isErr bool) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": isErr, "content": []any{map[string]any{"type": "text", "text": text}}}}}})
	return string(b)
}

// The list follows the calls that only say what changed, a refused one
// changing nothing, wherever a read of the log begins; the end-of-turn box
// shows once its call was taken, one refused never, and checks the list off.
func TestTurnToolsInTheLog(t *testing.T) {
	const plan, wrap = planTool, "mcp__ccd_turn__wrap_up"
	p := filepath.Join(t.TempDir(), "s.jsonl")
	tr := newTranscript(p, "claude")
	size := int64(0)
	step := func(want, current string, done int, lines ...string) {
		t.Helper()
		appendLines(t, p, lines...)
		tr.update()
		if tr.lastPlan == nil || tr.lastPlan.Detail != want || tr.lastPlan.Text != "Look first" {
			t.Fatalf("plan %+v, want %q", tr.lastPlan, want)
		}
		if got := transcriptTodoProgress(p, "claude"); got == nil || got.Done != done || got.Current != current {
			t.Fatalf("sidebar %+v, want %d done, at %q", got, done, current)
		}
		if size > 0 && strings.Contains(lines[0], plan) { // a read that began past the list
			late := newTranscript(p, "claude")
			late.offset, late.partial = size-1, true
			if late.update(); late.lastPlan == nil || late.lastPlan.Detail != want {
				t.Fatalf("read from %d: %+v, want %q", size, late.lastPlan, want)
			}
		}
		n, _ := logLen(p)
		size = n
	}
	step("[>] read\n[ ] build\n[ ] ship", "read", 0, `{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("p1", plan, `{"intro":"Look first","scope":"first_task","items":[{"content":"read","status":"in_progress"},{"content":"build","status":"pending"},{"content":"ship","status":"pending"}]}`),
		claudeSaid("p1", "update_plan: 0 of 3 steps done; now: read.", false))
	step("[x] read\n[>] build\n[ ] ship", "build", 1, claudeToolUse("p2", plan, `{"advance":true}`), claudeSaid("p2", "update_plan: 1 of 3 steps done; now: build.", false))
	step("[x] read\n[>] build\n[ ] ship", "build", 1, claudeToolUse("p3", plan, `{"done":[2],"start":9}`), claudeSaid("p3", "update_plan: Task list not changed: there is no step 9.", true))
	asks := func() (out []*Message) {
		for _, m := range tr.msgs {
			if m.Kind == "ask" {
				out = append(out, m)
			}
		}
		return out
	}
	step("[x] read\n[>] build\n[ ] ship", "build", 1,
		claudeToolUse("w1", wrap, `{"recap":"R","ask":"Commit?","actions":[{"action":"commit"}]}`), claudeSaid("w1", "Not shown: commit does not hold right now.", false), // the desktop app's, no error
		claudeToolUse("w2", wrap, `{"recap":"R","ask":"Commit?","actions":[{"action":"merge"}]}`), claudeSaid("w2", "Not shown: no such button.", true),
		claudeToolUse("w3", wrap, `{"recap":"Built","ask":"Commit it?","blocked":true,"actions":[{"label":"Commit it"},{"label":"!rm x"},{"action":"archive"}]}`))
	if got := asks(); len(got) != 0 {
		t.Fatalf("shown before it was taken: %+v", got[0])
	}
	step("[x] read\n[x] build\n[x] ship", "", 3, claudeSaid("w3", "Shown. The update_plan list is checked off.", false),
		`{"type":"assistant","message":{"id":"end","stop_reason":"end_turn","content":[{"type":"text","text":"All built."}]}}`)
	got := asks()
	if len(got) != 1 || got[0].Text != "Commit it?" || got[0].Input != "Built" || !got[0].Blocked || !slices.Equal(got[0].Options, []string{"Commit it"}) ||
		!slices.Equal(got[0].Actions, []wrapAction{{Label: "Commit it"}, {Action: "archive"}}) {
		t.Fatalf("the box: %+v", got)
	}
	// The next turn's box leaves an older turn's list as it was.
	appendLines(t, p, claudeToolUse("late", wrap, `{"recap":"Earlier","ask":"Go?","actions":[{"label":"Go"}]}`),
		`{"type":"user","message":{"content":"more"}}`,
		claudeToolUse("p4", plan, `{"intro":"Again","scope":"continuation","items":[{"content":"test","status":"in_progress"}]}`), claudeSaid("p4", "update_plan: 0 of 1 steps done; now: test.", false),
		claudeSaid("late", "Shown.", false))
	if tr.update(); tr.lastPlan.Detail != "[>] test" || len(asks()) != 1 {
		t.Fatal("a previous turn's late result closed the new list or left a question")
	}
	appendLines(t, p,
		`{"type":"user","message":{"content":"never mind"}}`, claudeToolUse("w4", wrap, `{"recap":"Left it"}`), claudeSaid("w4", "Nothing is pending.", false))
	if tr.update(); tr.lastPlan.Detail != "[>] test" || tr.msgs[len(tr.msgs)-1].Name != "recap" {
		t.Fatalf("%+v, last %+v", tr.lastPlan, tr.msgs[len(tr.msgs)-1])
	}
}
