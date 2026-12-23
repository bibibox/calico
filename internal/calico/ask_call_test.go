package calico

import (
	"context"
	"fmt"
	"strings"
	"testing"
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
			&askCall{Kind: askCommand, Ask: proceed, Reason: "Draw a box", Detail: "cat <<'E'\n│ a │\n" + askRule + "\n" + askDashes + "\n\n\n Bash command\nE", Cut: true}},
		{"claude, warnings", claudeDialog(`rm -rf "$(cat ./p)"`, "Remove it", "\n │ Dangerous rm operation on\n   an unknown target\n ⚠ Claude Code will automatically block this request in 1:36\n"),
			&askCall{Kind: askCommand, Ask: proceed, Reason: "Remove it", Detail: `rm -rf "$(cat ./p)"`, Note: "Dangerous rm operation on an unknown target\n⚠ Claude Code will automatically block this request in 1:36"}},
		{"claude, only its end shows", claudeTall("a\nb\nc\nd", 8),
			&askCall{Ask: proceed, Detail: "c\nd", Cut: true}},
		{"claude, a file", askRule + "\n Create file\n demo.txt\n" + askDashes + "\n  1 line one\n  2 line two\n" + askDashes + "\n Do you want to create demo.txt?" + claudeMenu + claudeKeys,
			&askCall{Kind: askWrite, What: "demo.txt", Ask: "Do you want to create demo.txt?", Detail: "demo.txt\n\n 1 line one\n 2 line two"}},
		{"claude, a file's end", "  8 line eight\n  9 line nine\n" + askDashes + "\n Do you want to overwrite demo.txt?" + claudeMenu + claudeKeys,
			&askCall{Kind: askWrite, What: "demo.txt", Over: true, Ask: "Do you want to overwrite demo.txt?", Detail: "8 line eight\n9 line nine", Cut: true}},
		{"claude, another tool", askRule + "\n Fetch\n https://example.com\n" + askDashes + "\n │ a │ b\n" + askDashes + "\n Do you want to proceed?" + claudeMenu + claudeKeys, nil},
		{"claude, another tool's end", " some of its text\n │ a │ b\n" + askDashes + "\n Do you want to proceed?" + claudeMenu + claudeKeys, nil},
		{"codex", codexDialog(codexWhy, `curl -s "http://127.0.0.1/rules?page=1"`),
			&askCall{Kind: askCommand, Ask: run, Reason: codexWhy, Detail: `curl -s "http://127.0.0.1/rules?page=1"`}},
		{"codex, long, wrapped, elsewhere", strings.Replace(codexDialog("\n  沙箱读不到服务状态。可以只读查询演示\n  服务的规则吗？不改动配置。", head+"\n[… 34 lines] ^a view all"), "Environment: local", "Environment: build box", 1),
			&askCall{Kind: askCommand, Ask: run, Reason: codexWhy, Detail: head, Note: "Environment: build box", Cut: true}},
		{"codex, a reason that looks like fields", codexDialog("one\n  Reason: two\n\n  Environment: three", "ls"),
			&askCall{Kind: askCommand, Ask: run, Reason: "one Reason: two\nEnvironment: three", Detail: "ls"}},
		{"codex, a dialog inside the command", codexDialog(codexWhy, "rm -r x\ncat <<E\nWould you like to run the following command?\n\n$ ls\nE"),
			&askCall{Ask: run, Detail: "Environment: local\n\nReason: " + codexWhy + "\n\n$ rm -r x\ncat <<E\nWould you like to run the following command?\n\n$ ls\nE", Cut: true}},
		{"codex, edits", codexEditDialog("/srv/demo/a b.txt", "/srv/demo/a.txt"),
			&askCall{Kind: askEdit, Ask: "Would you like to make the following edits?", Detail: "/srv/demo/a b.txt\n/srv/demo/a.txt", Cut: true}},
		{"another question over the same words", strings.Replace(codexDialog(codexWhy, "ls"), "Yes, proceed (y)", "Allow this host", 1), nil},
		{"a trust question", " Do you trust the files in this folder?\n\n ❯ 1. Yes, proceed\n   2. No, exit\n\n Enter to confirm · Esc to cancel\n", nil},
	} {
		a, ok := screenAsk(tc.screen)
		if !ok {
			t.Errorf("%s: no dialog", tc.name)
		}
		if a.Call != nil {
			a.Call.shown = ""
		}
		if got, want := fmt.Sprintf("%+v", a.Call), fmt.Sprintf("%+v", tc.want); got != want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, want)
		}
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
	if code, _ := askAnswer(s, "", first.ID, 1); code != 200 {
		t.Fatalf("code %d", code)
	}
	set(codexDialog(codexWhy, "rm -r /srv/a\n"+tail))
	next, n := now(), len(sent())
	if next.ID != first.ID || next.Key == first.Key {
		t.Fatalf("not alike: %s %s", first.Key, next.Key)
	}
	if code, state := askAnswer(s, "", first.ID, 1); code != 409 || state != askSending || len(sent()) != n {
		t.Errorf("its second click: code %d, %q, sent %q", code, state, sent()[n:])
	}
	if code, _ := askAnswer(s, next.Interaction.ID, next.Key, 1); code != 200 || len(sent()) == n {
		t.Errorf("the next one's own: code %d", code)
	}
}

// What the screen's stock choices do, read here once for every page.
func TestScreenChoice(t *testing.T) {
	for label, want := range map[string]string{
		"Yes": "allow::", "Yes, proceed (y)": "allow::", "No": "refuse::", "No, and tell Codex what to do differently (esc)": "refuse::",
		"Yes, and don’t ask again for: cat O’Brien 'x'":                        "always:rule:cat O’Brien 'x'",
		"Yes, and don't ask again for commands that start with `git push` (p)": "always:prefix:git push",
		"Yes, and allow this host in the future":                               "::",
	} {
		if c := screenChoice(Choice{Label: label}); c.Act+":"+c.For+":"+c.What != want || c.Label != label {
			t.Errorf("%s: %+v", label, c)
		}
	}
}

// Two dialogs are one only when all they show is: a line that reads like a
// countdown inside the command hides none of what follows it.
func TestScreenKeyTakesInAllItShows(t *testing.T) {
	key := func(screen string) string {
		a, ok := screenAsk(screen)
		if !ok || a.Call == nil {
			t.Fatal("no dialog")
		}
		return a.key()
	}
	const count = "echo x\n⚠ Claude Code will automatically block this request in 1:36\n"
	if key(codexDialog(codexWhy, count+"rm -r a")) == key(codexDialog(codexWhy, count+"rm -r b")) {
		t.Error("two commands")
	}
	left := func(at string) string {
		return key(claudeDialog("rm x", "Remove it", "\n ⚠ Claude Code will automatically block this request in "+at+"\n"))
	}
	if left("1:36") != left("1:35") {
		t.Error("the same one a second later")
	}
}

// What the terminal shows a part of can be refused from here, never allowed:
// another call that ends alike would pass for it.
func TestPartShownIsNotAllowed(t *testing.T) {
	s, set, sent := askTestServer(t, claudeTall("a\nb\nc\nd", 8), nil)
	up := func() *Approval {
		a, err := s.dialogNow(t.Context(), "w1:p1", "claude")
		if err != nil || a == nil || a.Call == nil || !a.Call.Cut {
			t.Fatalf("%+v %v", a, err)
		}
		return a
	}
	a := up()
	for _, pick := range []map[string]any{{"choice": 0}, {"choice": 1}, {"key": "enter"}} {
		body := map[string]any{"pane": "w1:p1", "id": a.key(), "interaction": a.Interaction.ID}
		for k, v := range pick {
			body[k] = v
		}
		if code, out := askPost(s, body); code != 409 || out["code"] != "ask_cut" || len(sent()) != 0 {
			t.Errorf("%v: %d %v, keys %q", pick, code, out, sent())
		}
	}
	if code, _ := askAnswer(s, a.Interaction.ID, a.key(), 2); code != 200 || len(sent()) == 0 {
		t.Errorf("refusing it: %d", code)
	}
	set(codexEditDialog("/srv/demo/a.txt")) // its files alone: not what changes in them
	n := len(sent())
	a = up()
	if code, state := askAnswer(s, a.Interaction.ID, a.key(), 0); code != 409 || len(sent()) != n {
		t.Errorf("an edit not shown: %d %s", code, state)
	}
	set(claudeDialog("ls", "List", ""))
	n = len(sent())
	whole, _ := s.dialogNow(t.Context(), "w1:p1", "claude")
	if code, _ := askAnswer(s, whole.Interaction.ID, whole.key(), 0); code != 200 || len(sent()) == n {
		t.Errorf("one shown whole: %d", code)
	}
}

// A command of several lines is not to the letter on any screen: these two run
// otherwise and look the same. One line, whole, is.
func TestScreenCommandToTheLetter(t *testing.T) {
	for _, d := range []func(string) string{func(c string) string { return codexDialog(codexWhy, c) }, func(c string) string { return claudeDialog(c, "Try it", "") }} {
		for command, part := range map[string]bool{"echo preview \\\ntouch marker": true, "echo preview \\ \ntouch marker": true, "touch marker": false, `grep -F report\`: true} {
			if a, ok := screenAsk(d(command)); !ok || a.Call == nil || a.Call.Cut != part {
				t.Errorf("%q: %+v", command, a.Call)
			}
		}
	}
}
