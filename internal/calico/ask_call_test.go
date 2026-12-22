package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Dialogs as Claude Code 2.1.355 and Codex 0.179.0 draw them.
var (
	askRule   = strings.Repeat("─", 100)
	askDashes = strings.Repeat("╌", 100)

	claudeMenu = "\n ❯ 1. Yes\n   2. Yes, and don’t ask again for: python3 *\n   3. No\n"
	claudeKeys = "\n tab to amend · esc to cancel\n"

	askScript = "python3 - <<'PY'\nimport json\n\n" + strings.Repeat("print(json.dumps({'page': 1}))  # is it right?\n", 30) + "PY"
)

func claudeDialog(command, reason string, note string) string {
	body := " " + command
	if strings.Contains(command, "\n") {
		body = " │ " + strings.ReplaceAll(command, "\n", "\n │ ")
	}
	if note != "" {
		note = " " + note + "\n"
	}
	return "● Working on it\n\n" + askRule + "\n Bash command\n " + reason + "\n" + askDashes + "\n" + body + "\n" + askDashes + "\n" + note + " Do you want to proceed?" + claudeMenu + claudeKeys
}

// claudeTall is claudeDialog in a pane too short for it: its last rows.
func claudeTall(command string, rows int) string {
	lines := strings.Split(strings.TrimSuffix(claudeDialog(command, "Print pages", ""), claudeKeys), "\n")
	return strings.Join(lines[len(lines)-rows:], "\n") + "\n ↑ 20 more lines" + claudeKeys
}

func codexDialog(reason, command string) string {
	return "› go\n\n    ▸ Running it\n\n  Would you like to run the following command?\n\n  Environment: local\n\n  Reason: " + reason + "\n\n  $ " +
		strings.ReplaceAll(command, "\n", "\n  ") + "\n\n› 1. Yes, proceed (y)\n  2. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n"
}

const codexWhy = "沙箱读不到服务状态。可以只读查询演示服务的规则吗？不改动配置。"

func codexEditDialog(files ...string) string {
	return "  Would you like to make the following edits?\n\n  Description: Apply proposed file edits\n  Destination: " + strings.Join(files, "\n  Destination: ") +
		"\n\n› 1. Yes, proceed (y)\n  2. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n"
}

func TestScreenCall(t *testing.T) {
	const proceed, run = "Do you want to proceed?", "Would you like to run the following command?"
	head := strings.Join(strings.Split(askScript, "\n")[:20], "\n")
	for _, tc := range []struct {
		name, screen string
		want         *askCall
	}{
		{"claude, one line", claudeDialog(`curl -s "http://127.0.0.1/rules?page=1" | head`, "Read the rules", ""),
			&askCall{Kind: askCommand, Ask: proceed, Reason: "Read the rules", Detail: `curl -s "http://127.0.0.1/rules?page=1" | head`}},
		{"claude, its own lines and boxes", claudeDialog("cat <<'E'\n│ a │\n"+askRule+"\n"+askDashes+"\n\n\n Bash command\nE", "Draw a box", ""),
			&askCall{Kind: askCommand, Ask: proceed, Reason: "Draw a box", Detail: "cat <<'E'\n│ a │\n" + askRule + "\n" + askDashes + "\n\n\n Bash command\nE"}},
		{"claude, warnings", claudeDialog(`rm -rf "$(cat ./p)"`, "Remove it", "\n │ Dangerous rm operation on\n   an unknown target\n ⚠ Claude Code will automatically block this request in 1:36\n"),
			&askCall{Kind: askCommand, Ask: proceed, Reason: "Remove it", Detail: `rm -rf "$(cat ./p)"`, Note: "Dangerous rm operation on an unknown target\n⚠ Claude Code will automatically block this request in 1:36"}},
		{"claude, only its end shows", claudeTall("a\nb\nc\nd", 8),
			&askCall{Ask: proceed, Detail: "c\nd", Cut: true, end: true}},
		{"claude, a file", askRule + "\n Create file\n demo.txt\n" + askDashes + "\n  1 line one\n  2 line two\n" + askDashes + "\n Do you want to create demo.txt?" + claudeMenu + claudeKeys,
			&askCall{Kind: askEdit, Ask: "Do you want to create demo.txt?", Detail: "demo.txt\n\n 1 line one\n 2 line two"}},
		{"claude, a file's end", "  8 line eight\n  9 line nine\n" + askDashes + "\n Do you want to overwrite demo.txt?" + claudeMenu + claudeKeys,
			&askCall{Kind: askEdit, Ask: "Do you want to overwrite demo.txt?", Detail: "8 line eight\n9 line nine", Cut: true, end: true}},
		{"claude, another tool", askRule + "\n Fetch\n https://example.com\n" + askDashes + "\n │ a │ b\n" + askDashes + "\n Do you want to proceed?" + claudeMenu + claudeKeys, nil},
		{"claude, another tool's end", " some of its text\n │ a │ b\n" + askDashes + "\n Do you want to proceed?" + claudeMenu + claudeKeys, nil},
		{"codex", codexDialog(codexWhy, `curl -s "http://127.0.0.1/rules?page=1"`),
			&askCall{Kind: askCommand, Ask: run, Reason: codexWhy, Detail: `curl -s "http://127.0.0.1/rules?page=1"`}},
		{"codex, long, wrapped, elsewhere", strings.Replace(codexDialog("\n  沙箱读不到服务状态。可以只读查询演示\n  服务的规则吗？不改动配置。", head+"\n[… 34 lines] ^a view all"), "Environment: local", "Environment: build box", 1),
			&askCall{Kind: askCommand, Ask: run, Reason: codexWhy, Detail: head, Note: "Environment: build box", Cut: true}},
		{"codex, a reason that looks like fields", codexDialog("one\n  Reason: two\n\n  Environment: three", "ls"),
			&askCall{Kind: askCommand, Ask: run, Reason: "one Reason: two\nEnvironment: three", Detail: "ls"}},
		{"codex, a dialog inside the command", codexDialog(codexWhy, "rm -r x\ncat <<E\nWould you like to run the following command?\n\n$ ls\nE"),
			&askCall{Ask: run, Detail: "Environment: local\n\nReason: " + codexWhy + "\n\n$ rm -r x\ncat <<E\nWould you like to run the following command?\n\n$ ls\nE"}},
		{"codex, edits", codexEditDialog("/srv/demo/a b.txt", "/srv/demo/a.txt"),
			&askCall{Kind: askEdit, Ask: "Would you like to make the following edits?", Detail: "/srv/demo/a b.txt\n/srv/demo/a.txt"}},
		{"another question over the same words", strings.Replace(codexDialog(codexWhy, "ls"), "Yes, proceed (y)", "Allow this host", 1), nil},
		{"a trust question", " Do you trust the files in this folder?\n\n ❯ 1. Yes, proceed\n   2. No, exit\n\n Enter to confirm · Esc to cancel\n", nil},
	} {
		a, ok := screenAsk(tc.screen)
		if !ok {
			t.Errorf("%s: no dialog", tc.name)
		}
		if a.Call != nil {
			a.Call.shown, a.Call.files = "", ""
		}
		if got, want := fmt.Sprintf("%+v", a.Call), fmt.Sprintf("%+v", tc.want); got != want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, want)
		}
	}
}

func TestLaidOut(t *testing.T) {
	for _, tc := range []struct {
		text, shown string
		part, want  bool
	}{
		{"a b\n\n\tc", "a b\n\n    c", false, true},
		{"echo one two", "echo one\n  two", false, true},      // wrapped at a space
		{"/srv/demo/a.txt", "/srv/de\nmo/a.txt", false, true}, // and inside a word
		{"printf 'a b'", "printf 'ab'", false, false},
		{"printf 'ab'", "printf 'a b'", false, false},
		{"printf 'a  b'", "printf 'a b'", false, false},
		{"rm x\ny", "rm x y", false, false},
		{"one two three", "one two", true, true},
		{"one two three", "one two", false, false},
		{"one two", "one two three", true, false},
	} {
		if got := laidOut([]rune(tc.text), []rune(tc.shown), tc.part); got != tc.want {
			t.Errorf("laidOut(%q, %q, %v) = %v", tc.text, tc.shown, tc.part, got)
		}
	}
}

// inSession has the test's panes run sessions, as the titles tell.
func inSession(t *testing.T, sessions map[string]paneSession) {
	t.Helper()
	titles.Lock()
	was := titles.by
	titles.by = map[string]*titleCache{"": {m: sessions}}
	titles.Unlock()
	t.Cleanup(func() { titles.Lock(); titles.by = was; titles.Unlock() })
}

// callOn is the call of the dialog on screen as a card of pane shows it,
// asked anew.
func callOn(t *testing.T, s *Server, pane, kind, screen string) *askCall {
	t.Helper()
	a, ok := screenAsk(screen)
	if !ok || a.Call == nil {
		t.Fatalf("no call on\n%s", screen)
	}
	shown := *a.Call
	got := s.wholeCall(pane, kind, &a, true).Call
	if *a.Call != shown {
		t.Fatal("the screen's own call changed")
	}
	return got
}

// Claude Code logs a call before its dialog shows and its result once it is
// answered: the card shows whole the open one its dialog shows, no other.
func TestClaudeCallFromLog(t *testing.T) {
	const session = "0b7c2f4e-8a1d-4c3b-9e5f-6a7b8c9d0e1f"
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	inSession(t, map[string]paneSession{"w1:p1": {Session: session}, "w1:p2": {Session: "1c7c2f4e-8a1d-4c3b-9e5f-6a7b8c9d0e1f"}})
	log := filepath.Join(root, "projects", "-srv-demo", session+".jsonl")
	agent := filepath.Join(strings.TrimSuffix(log, ".jsonl"), "subagents", "agent-a1b2.jsonl")
	os.MkdirAll(filepath.Dir(agent), 0o700)
	write := func(path string, side bool, lines ...map[string]any) {
		t.Helper()
		var b strings.Builder
		for _, l := range lines {
			l["isSidechain"] = side
			j, _ := json.Marshal(l)
			b.Write(append(j, '\n'))
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	use := func(message, id, command, why string) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"id": message, "content": []any{
			map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": command, "description": why}}}}}
	}
	result := func(id string) map[string]any {
		return map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "ok"}}}}
	}
	other := map[string]any{"type": "queue-operation"}
	s := &Server{home: root}
	tall := claudeTall(askScript, 24)
	card := func(screen string) *askCall { t.Helper(); return callOn(t, s, "w1:p1", "claude", screen) }

	if c := card(tall); !c.Cut || c.Kind != "" {
		t.Fatalf("nothing logged: %+v", c)
	}
	write(log, false, use("m1", "t1", askScript, "Print pages"), other)
	if c := card(tall); c.Cut || c.Kind != askCommand || c.Detail != askScript || c.Reason != "Print pages" {
		t.Fatalf("the whole command: %+v", c)
	}
	if c := card(claudeDialog(askScript, "Print pages", "Careful")); c.Detail != askScript || c.Note != "Careful" {
		t.Fatalf("the dialog's own warning stays: %+v", c)
	}
	for _, pane := range []string{"w1:p2", "w1:p1@mac"} {
		if c := callOn(t, s, pane, "claude", tall); !c.Cut {
			t.Errorf("%s took w1:p1's: %+v", pane, c)
		}
	}
	if c := card(claudeDialog("python3 /srv/ab", "Run", "")); c.Detail != "python3 /srv/ab" {
		t.Errorf("another command: %+v", c)
	}

	// One alike but for its unseen head: the last one, answered or left behind by an earlier message, is never shown for it.
	next := strings.Replace(askScript, "import json", "import json, os", 1)
	for name, lines := range map[string][]map[string]any{
		"answered":           {use("m1", "t1", askScript, "Print pages"), result("t1")},
		"an earlier message": {use("m1", "t1", askScript, "Print pages"), use("m2", "t2", "ls", "List")},
	} {
		if write(log, false, lines...); !card(tall).Cut {
			t.Errorf("%s: shown as the one open", name)
		}
	}
	write(log, false, use("m1", "t1", askScript, "Print pages"), result("t1"), use("m2", "t2", next, "Print pages"))
	if c := card(tall); c.Detail != next {
		t.Errorf("the one open: %+v", c)
	}
	// Of one message's calls, those with a result are done; two still open that both fit tell nothing.
	write(log, false, use("m1", "t1", askScript, "Print pages"), use("m1", "t2", next, "Print pages"))
	if c := card(tall); !c.Cut || strings.Contains(c.Detail, "import") {
		t.Errorf("two that both fit: %+v", c)
	}
	write(log, false, use("m1", "t1", askScript, "Print pages"), use("m1", "t2", next, "Print pages"), result("t1"))
	if c := card(tall); c.Detail != next {
		t.Errorf("the other is done: %+v", c)
	}
	write(log, false, use("m1", "t1", askScript, "Print pages"), use("m1", "t2", askScript, "Print pages"))
	if c := card(tall); !c.Cut || c.req != "" {
		t.Errorf("the same command twice, which is not told: %+v", c)
	}
	// A sub-agent's dialog shows in its session's pane.
	write(log, false, use("m1", "t1", "ls", "List"))
	write(agent, true, use("m9", "t9", askScript, "Print pages"))
	if c := card(tall); c.Detail != askScript {
		t.Errorf("a sub-agent's: %+v", c)
	}
	write(log, false, use("m1", "t1", next, "Print pages"))
	if c := card(tall); !c.Cut {
		t.Errorf("its session's and a sub-agent's both fit: %+v", c)
	}
}

// Codex's daemon replays its open requests to a client that joins the thread:
// the card's call is taken from them, and none is answered.
func TestCodexCallFromDaemon(t *testing.T) {
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	ask := func(method, item string, p map[string]any) map[string]any {
		p["threadId"], p["itemId"] = thread, item
		return map[string]any{"id": 7, "method": method, "params": p}
	}
	run := func(command string) map[string]any {
		return ask("item/commandExecution/requestApproval", "c1", map[string]any{"reason": codexWhy, "command": command})
	}
	edit := func(item string, files ...string) []map[string]any { // path, diff, …
		var changes []any
		for i := 0; i < len(files); i += 2 {
			changes = append(changes, map[string]any{"path": files[i], "diff": files[i+1]})
		}
		return []map[string]any{
			{"method": "item/started", "params": map[string]any{"threadId": thread, "item": map[string]any{"id": item, "type": "fileChange", "changes": changes}}},
			ask("item/fileChange/requestApproval", item, map[string]any{"reason": nil}),
		}
	}
	loaded, open := []string{thread}, []map[string]any(nil)
	_, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": loaded}
		case "thread/resume":
			return codexReplayed{map[string]any{}, append([]map[string]any{{"method": "thread/goal/cleared", "params": map[string]any{"threadId": thread}}}, open...)}
		}
		return map[string]any{}
	})
	inSession(t, map[string]paneSession{"w1:p1": {Session: thread}})
	call := func(screen string, now ...map[string]any) *askCall {
		t.Helper()
		mu.Lock()
		open = now
		mu.Unlock()
		return callOn(t, &Server{}, "w1:p1", "codex", screen)
	}

	shown := strings.Join(strings.Split(askScript, "\n")[:12], "\n")
	long := codexDialog(codexWhy, shown+"\n[… 35 lines] ^a view all")
	quoted := "/usr/bin/zsh -lc \"" + strings.NewReplacer(`"`, `\"`, `$`, `\$`).Replace(askScript) + "\""
	if c := call(long, run("/bin/zsh -lc ls"), run(quoted)); c.Cut || c.Detail != askScript || c.Reason != codexWhy {
		t.Errorf("the whole command: %+v", c)
	}
	if c := call(long, run(strings.Replace(quoted, "json.dumps", "json.dump", 1))); !c.Cut || c.Detail != shown {
		t.Errorf("another command: %+v", c)
	}
	if c := call(long, run(quoted), run(quoted+"\n\"echo more\"")); c.Cut {
		t.Errorf("one that is not this shell's script is no match: %+v", c)
	}
	if c := call(long, run(quoted), run(strings.Replace(quoted, "PY\"", "PY2\"", 1))); !c.Cut {
		t.Errorf("two that both fit: %+v", c)
	}
	const a, b = "/srv/demo/a.txt", "/srv/demo/b c.txt"
	for _, tc := range []struct {
		name, screen string
		open         []map[string]any
		want         string
	}{
		{"an edit", codexEditDialog(a), append(edit("e1", a, "@@ -1 +1 @@\n-one\n+two\n"), edit("e2", "/srv/demo/a", "x")...), a + "\n@@ -1 +1 @@\n-one\n+two"},
		{"of two files", codexEditDialog(b, a), edit("e1", a, "one", b, "two"), a + "\none\n\n" + b + "\ntwo"},
		{"of one more file than shown", codexEditDialog(a), edit("e1", a, "one", b, "two"), a},
		{"of one less", codexEditDialog(a, b), edit("e1", a, "one"), a + "\n" + b},
		{"of a file wrapped", codexEditDialog("/srv/demo/a very long na\n  me.txt"), edit("e1", "/srv/demo/a very long name.txt", "one"), "/srv/demo/a very long name.txt\none"},
		{"of two files for one wrapped", codexEditDialog("/srv/demo\n  /a.txt"), edit("e1", "/srv/demo", "one", "/a.txt", "two"), "/srv/demo\n/a.txt"},
		{"another whose files are not told", codexEditDialog(a), append(edit("e1", a, "one"), edit("e2", a, "two")[1]), a},
		{"two of one file", codexEditDialog(a), append(edit("e1", a, "one"), edit("e2", a, "two")...), a},
	} {
		if c := call(tc.screen, tc.open...); c.Detail != tc.want {
			t.Errorf("%s: %+v", tc.name, c)
		}
	}
	if slices.Contains(calls(), "") {
		t.Errorf("answered a request: %q", calls())
	}

	// A thread the daemon doesn't run is never resumed there.
	mu.Lock()
	loaded = nil
	mu.Unlock()
	n := len(calls())
	if c := call(long, run(quoted)); !c.Cut || slices.Contains(calls()[n:], "thread/resume") {
		t.Errorf("a thread not loaded: %+v, calls %q", c, calls()[n:])
	}
}

// An answer goes to the request its card shows and to the menu as it is when
// the keys go: never to one alike that came after, nor by where the cursor was
// before the agent told. When the agent can't tell, a card that may show more
// than the screen answers nothing.
func TestAnswerGoesToTheCallShown(t *testing.T) {
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	yes := codexDialog(codexWhy, strings.Join(strings.Split(askScript, "\n")[:12], "\n")+"\n[… 35 lines] ^a view all")
	no := strings.NewReplacer("› 1. Yes", "  1. Yes", "  2. No", "› 2. No").Replace(yes)
	var (
		s      *Server
		set    func(string)
		item   = "c1"
		script = askScript
		during func()
		hang   bool
	)
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{thread}}
		case "thread/resume":
			if during != nil {
				during()
			}
			if hang {
				return map[string]any{}
			}
			return codexReplayed{map[string]any{}, []map[string]any{{"id": 1, "method": "item/commandExecution/requestApproval", "params": map[string]any{
				"threadId": thread, "itemId": item, "reason": codexWhy, "command": "/bin/zsh -lc \"" + strings.ReplaceAll(script, `"`, `\"`) + "\""}}}}
		}
		return map[string]any{}
	})
	daemon := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	inSession(t, map[string]paneSession{"w1:p1": {Session: thread}})
	s, set, sent := askTestServer(t, yes, nil)
	kind := "codex"
	s.samples.by = map[string]herdrSample{"": {panes: []Pane{{ID: "w1:p1", Agent: &kind}}}}
	page := func() *Approval { // as a state pass shows it
		t.Helper()
		st := PaneState{Agents: []AgentView{{PaneID: "w1:p1", Kind: kind, Status: "blocked"}}}
		s.withTodo(context.Background(), &st, nil)
		if len(st.Todo) != 1 || st.Todo[0].Ask == nil {
			t.Fatalf("todo %+v", st.Todo)
		}
		return st.Todo[0].Ask
	}

	first := page()
	if first.Call.Detail != askScript || page().Interaction.ID != first.Interaction.ID {
		t.Fatalf("%+v", first.Call)
	}
	// The cursor moves to No while the daemon tells: Yes is one up from there.
	daemon(func() { during = func() { set(no) } })
	if code, _ := askAnswer(s, first.Interaction.ID, first.ID, 0); code != 200 || !slices.Equal(sent(), []string{"keys:up", "keys:enter"}) {
		t.Fatalf("code %d, sent %q", code, sent())
	}
	daemon(func() { during = nil })

	// Its terminal shows the next one alike at once: only the part out of sight differs, or only its spaces.
	set("Working")
	s.dialogNow(context.Background(), "w1:p1", kind)
	set(yes)
	for i, next := range []string{strings.Replace(askScript, "\nPY", "\nimport os\nPY", 1), askScript, strings.Replace(askScript, "\nPY", "\nx = 'a b'\nPY", 1), strings.Replace(askScript, "\nPY", "\nx = 'ab'\nPY", 1)} {
		shown, n := page(), len(sent())
		daemon(func() { item, script = fmt.Sprint("next", i), next })
		if code, state := askAnswer(s, shown.Interaction.ID, shown.ID, 0); code != 409 || state == "" || len(sent()) != n {
			t.Fatalf("%d: the last one's answer: code %d, %q, sent %q", i, code, state, sent()[n:])
		}
		if now := page(); now.Call.Detail != next || now.ID != shown.ID || now.Interaction.ID == shown.Interaction.ID {
			t.Fatalf("%d: then shown %+v", i, now)
		}
	}

	// An older page names no showing: with one alike up right after an answer from here, its click may be the last one's.
	code, _ := askAnswer(s, page().Interaction.ID, first.ID, 0)
	n := len(sent())
	daemon(func() { item, script = "after", strings.Replace(askScript, "\nPY", "\nlast()\nPY", 1) })
	next := page()
	if again, state := askAnswer(s, "", first.ID, 0); code != 200 || again != 409 || state != askSending || len(sent()) != n {
		t.Fatalf("codes %d %d, %q, sent %q", code, again, state, sent()[n:])
	}
	daemon(func() { item = "after that" })
	page()
	if again, state := askAnswer(s, "", first.ID, 0); again != 409 || state != askSending || len(sent()) != n {
		t.Fatalf("two dialogs on: code %d, %q", again, state)
	}
	// Seen at work in between, it is asked about anew at once, not shown the last one's.
	st := PaneState{Agents: []AgentView{{PaneID: "w1:p1", Kind: kind, Status: workerStatusWorking}}}
	s.withTodo(context.Background(), &st, nil)
	daemon(func() { item, script = "anew", askScript })
	if now := page(); now.Call.Detail != askScript || now.Interaction.ID == next.Interaction.ID {
		t.Fatalf("after work: %+v", now)
	}
	if code, state := askAnswer(s, "", first.ID+"/another", 0); code != 409 || state != askChanged {
		t.Fatalf("other lines out of the menu's reach: code %d, %q", code, state)
	}

	// The daemon tells nothing now: the showing stays the same one, its card what was told last, and no answer goes.
	shown := page()
	n = len(sent())
	daemon(func() { hang = true })
	if code, _ := askAnswer(s, shown.Interaction.ID, shown.ID, 0); code != 409 || len(sent()) != n {
		t.Fatalf("not told: code %d, sent %q", code, sent()[n:])
	}
	if now := page(); now.Interaction.ID != shown.Interaction.ID {
		t.Fatalf("another showing: %+v", now.Interaction)
	}
	daemon(func() { hang = false })
	if code, _ := askAnswer(s, shown.Interaction.ID, shown.ID, 1); code != 200 || !slices.Equal(sent()[n:], []string{"keys:down", "keys:enter"}) {
		t.Fatalf("told again: code %d, sent %q", code, sent()[n:])
	}
}

// An older page names a dialog by its menu's last lines alone. Its second
// click, for the one just answered from here, never goes to the next one,
// whose first lines are others; a page that names the showing answers it.
func TestSecondClickOfAnOlderPage(t *testing.T) {
	tail := strings.Repeat("echo same\n", 20)
	s, set, sent := askTestServer(t, codexDialog(codexWhy, "ls /srv/a\n"+tail), nil)
	now := func() *Approval {
		t.Helper()
		a, err := s.dialogNow(context.Background(), "w1:p1", "codex")
		if err != nil || a == nil {
			t.Fatalf("%+v %v", a, err)
		}
		return a
	}
	first := now()
	if code, _ := askAnswer(s, "", first.ID, 0); code != 200 {
		t.Fatalf("code %d", code)
	}
	set(codexDialog(codexWhy, "rm -r /srv/a\n"+tail))
	next, n := now(), len(sent())
	if next.ID != first.ID || next.Key == first.Key {
		t.Fatalf("not alike: %s %s", first.Key, next.Key)
	}
	if code, state := askAnswer(s, "", first.ID, 0); code != 409 || state != askSending || len(sent()) != n {
		t.Errorf("its second click: code %d, %q, sent %q", code, state, sent()[n:])
	}
	if code, _ := askAnswer(s, next.Interaction.ID, next.Key, 0); code != 200 || len(sent()) == n {
		t.Errorf("the next one's own: code %d", code)
	}
}

// Passes that ask at about the same time ask the agent once, and one at a
// time; one that hangs holds none of them up, nor another pane's.
func TestAgentsAskedApart(t *testing.T) {
	var k askTellings
	shown, asked := askCall{Kind: askCommand, Detail: "ls -l"}, make(chan string, 16)
	tells := func(name string) func(context.Context) []askCall {
		return func(context.Context) []askCall {
			asked <- name
			return []askCall{{Kind: askCommand, Detail: "ls -l", req: name}}
		}
	}
	free := make(chan struct{})
	hangs := func(name string) func(context.Context) []askCall {
		return func(context.Context) []askCall { asked <- name; <-free; return nil } // deaf to its context, as a disk
	}
	told := func(pane, session string, c askCall, open func(context.Context) []askCall, fresh bool) string {
		if call := k.told(pane, session, c, open, fresh); call != nil {
			return call.req
		}
		return ""
	}
	for range 3 {
		if got := told("w1:p1", "s1", shown, tells("first"), false); got != "first" {
			t.Fatalf("told %q", got)
		}
	}
	if got := told("w1:p1", "s1", shown, tells("fresh"), true); got != "fresh" {
		t.Errorf("an answer took %q", got)
	}
	k.by["w1:p1"].until = time.Now().Add(-time.Second)
	began := time.Now()
	if got := told("w1:p1", "s1", shown, hangs("hangs"), false); got != "fresh" {
		t.Errorf("while it is asked again: %q", got)
	}
	if got := told("w1:p2", "s2", shown, tells("other pane"), false); got != "other pane" {
		t.Errorf("another pane: %q", got)
	}
	k.drop("w1:p1")
	if got := told("w1:p1", "s1", shown, tells("too soon"), false); got != "" {
		t.Errorf("one alike took the last one's: %q", got)
	}
	if took := time.Since(began); took > 3*askTellWait {
		t.Errorf("took %v", took)
	}
	close(free)
	if got := told("w1:p1", "s1", askCall{Kind: askCommand, Detail: "ls -l"}, tells("at last"), true); got != "at last" {
		t.Errorf("once it is back: %q", got)
	}
	var got []string
	for range len(asked) {
		got = append(got, <-asked)
	}
	if want := []string{"first", "fresh", "hangs", "other pane", "at last"}; !slices.Equal(got, want) {
		t.Errorf("asked %q, want %q", got, want)
	}
}

// Dialogs slow to tell are read at once: a list waits for one, not for each.
func TestTodoReadsDialogsAtOnce(t *testing.T) {
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	fakeCodexDaemon(t, func(string, map[string]any) any { return map[string]any{} }) // runs no thread it says
	s, _, _ := askTestServer(t, codexDialog(codexWhy, "ls"), nil)
	sessions, st := map[string]paneSession{}, PaneState{}
	stop := make(chan struct{})
	defer close(stop)
	for i := range 8 {
		pane := fmt.Sprintf("w%d:p1", i+1)
		sessions[pane] = paneSession{Session: thread}
		st.Agents = append(st.Agents, AgentView{PaneID: pane, Kind: "codex", Status: "blocked"})
		s.calls.put(pane, &askTelling{done: stop}) // one on its way that hangs
	}
	inSession(t, sessions)
	began := time.Now()
	s.withTodo(context.Background(), &st, nil)
	if took := time.Since(began); len(st.Todo) != 8 || took > 3*askTellWait {
		t.Errorf("%d dialogs in %v", len(st.Todo), took)
	}
}

// A daemon that goes before all of its requests are in, or sends one that
// can't be read, has told none.
func TestCodexCallsCutShort(t *testing.T) {
	for _, odd := range []string{"", `{"id":{},"method":7}`} {
		codexCutShort(t, odd)
	}
}

func codexCutShort(t *testing.T, odd string) {
	t.Helper()
	const thread = "01a29f79-8225-7b60-befe-c755b933675d"
	var srv *http.Server
	home, err := os.MkdirTemp("/tmp", "cx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	sock := filepath.Join(home, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		joined := false
		for {
			_, b, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var m struct {
				ID     *int64 `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(b, &m); m.ID == nil {
				continue
			}
			ws.Write(r.Context(), websocket.MessageText, fmt.Appendf(nil, `{"id":%d,"result":{"data":[%q]}}`, *m.ID, thread))
			if joined && odd == "" {
				return // after the call that follows the joining
			}
			if joined = m.Method == "thread/resume"; joined {
				ws.Write(r.Context(), websocket.MessageText, fmt.Appendf(nil, `{"id":1,"method":"item/commandExecution/requestApproval","params":{"threadId":%q,"itemId":"c1","command":"ls"}}`, thread))
				if odd != "" {
					ws.Write(r.Context(), websocket.MessageText, []byte(odd))
				}
			}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if open := codexOpenCalls(ctx, sock, thread); open != nil || ctx.Err() != nil {
		t.Errorf("told %+v, %v", open, ctx.Err())
	}
}
