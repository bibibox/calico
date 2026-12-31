package calico

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// inputBoxScreen draws an idle TUI around an input box whose lines are given
// raw (with ANSI), as herdr reads a pane.
func inputBoxScreen(lines ...string) string {
	rule := "\x1b[0m\x1b[38;2;128;128;128m" + strings.Repeat("─", 40) + "\x1b[0m"
	return "⏺ 好的\n\n❯\u00a0更早的一条消息\n" + rule + "\n" + strings.Join(lines, "\n") + "\n" + rule + "\n  ? for shortcuts"
}

// namedBoxScreen is inputBoxScreen in a session Claude Code shows the name of.
func namedBoxScreen(top string, lines ...string) string {
	s := inputBoxScreen(lines...)
	i := strings.Index(s, "\x1b[0m\x1b[38;2;128;128;128m") + len("\x1b[0m\x1b[38;2;128;128;128m")
	return s[:i] + strings.Replace(s[i:], strings.Repeat("─", 40), top, 1)
}

func TestPromptBox(t *testing.T) {
	for _, tc := range []struct {
		name, screen, typed, dim string
		ok                       bool
	}{
		{"claude suggestion", inputBoxScreen("❯\u00a0\x1b[0m\x1b[2m修吧，历史记录那块也一起处理\x1b[0m"), "", "修吧，历史记录那块也一起处理", true},
		{"claude suggestion in grey", inputBoxScreen("❯\u00a0\x1b[0m\x1b[7m修\x1b[0m\x1b[38;2;95;95;95m吧\x1b[0m"), "", "修吧", true},
		{"claude suggestion in grey, no cursor, on two lines", inputBoxScreen("❯\u00a0\x1b[0m\x1b[38;2;153;153;153m修吧，\x1b[0m", "  \x1b[0m\x1b[38;2;153;153;153m一起处理\x1b[0m"), "", "修吧，", true},
		{"typed in white", inputBoxScreen("❯\u00a0\x1b[0m\x1b[38;2;255;255;255m修吧\x1b[0m"), "修吧", "", true},
		{"typed in a colour, cursor at its start", inputBoxScreen("❯\u00a0\x1b[0m\x1b[7m/\x1b[0m\x1b[38;2;87;105;247mclear\x1b[0m"), "/clear", "", true},
		{"claude suggestion taken in", inputBoxScreen("❯\u00a0修吧，历史记录那块也一起处理"), "修吧，历史记录那块也一起处理", "", true},
		{"several lines", inputBoxScreen("❯\u00a0第一行", "  第二行", ""), "第一行\n第二行", "", true},
		{"a named session's", namedBoxScreen("──────── 忙碌时改的名字 with ─ English ─", "❯\u00a0写到一半"), "写到一半", "", true},
		{"a name that leaves no rule", namedBoxScreen(" "+strings.Repeat("长", 58)+" ─", "❯\u00a0写到一半"), "写到一半", "", true},
		{"a name cut short", namedBoxScreen("─ "+strings.Repeat("长", 57)+"… ─", "❯\u00a0"), "", "", true},
		{"codex placeholder", inputBoxScreen("\x1b[0m\x1b[1m›\x1b[0m \x1b[0m\x1b[2mAsk Codex to do anything\x1b[0m"), "", "Ask Codex to do anything", true},
		{"codex typed in color", inputBoxScreen("\x1b[0m\x1b[1m›\x1b[0m \x1b[38;2;200;200;200m修吧\x1b[0m"), "修吧", "", true},
		{"claude shell mode, nothing typed", inputBoxScreen("\x1b[0m\x1b[38;2;253;93;177m!\u00a0\x1b[0m\x1b[7m \x1b[0m"), "!", "", true},
		{"claude shell command, named session", namedBoxScreen("──────── 我的 会话 ─", "\x1b[0m\x1b[38;2;253;93;177m!\u00a0\x1b[0mecho 'a", "  b'"), "! echo 'a\nb'", "", true},
		{"claude shell mode over a queue", inputBoxScreen("\x1b[0m\x1b[38;2;168;168;168m!\u00a0\x1b[0m\x1b[7mP\x1b[0m\x1b[2mress up to edit queued messages\x1b[0m"), "!", "Press up to edit queued messages", true},
		{"codex shell mode, nothing typed", inputBoxScreen("\x1b[0m\x1b[1m\x1b[38;5;9m!\x1b[0m"), "!", "", true},
		{"codex shell command", inputBoxScreen("\x1b[0m\x1b[1m\x1b[38;5;9m! \x1b[0mecho build"), "! echo build", "", true},
		{"a shell command in the conversation", strings.Replace(inputBoxScreen("❯\u00a0"), "更早的一条消息", "更早的一条消息\n! echo build", 1), "", "", true},
		{"codex menu, no box", "  Hooks need review\n› 1. Review hooks\n  2. Trust all and continue", "", "", false},
	} {
		typed, dim, ok := promptBox(tc.screen)
		if typed != tc.typed || dim != tc.dim || ok != tc.ok {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q, %v)", tc.name, typed, dim, ok, tc.typed, tc.dim, tc.ok)
		}
	}
}

// Codex's rate-limit model switch, as herdr 0.9.5 reads it while still
// calling the pane idle and interactive_ready.
const codexRateLimitSwitch = "• 改好了。\n\n" +
	"  Approaching rate limits\n" +
	"  Switch to gpt-6-luna for lower credit usage?\n" +
	"\x1b[0m\x1b[36m›\x1b[0m \x1b[36m1. Switch to gpt-6-luna\x1b[0m                   \x1b[2mFast and affordable model for easier tasks.\x1b[0m\n" +
	"  2. Keep current model\n" +
	"  3. Keep current model (never show again)  \x1b[2mHide future rate limit reminders about switching models\x1b[0m\n" +
	"  \x1b[2menter select · esc back\x1b[0m"

// Claude Code 2.1.355's /config: too many rows for a dialog, and herdr calls the pane idle.
var claudeConfigPanel = "  Settings  Status   Config   Usage   Stats\n\n  ⌕ Search settings…\n\n  ❯ Auto-compact                                on\n" +
	strings.Repeat("    Theme                                       Dark mode ›\n", 12) + "\n  ↑/↓ to navigate · space to toggle · / to search · esc to close\n"

// A message goes only into an input box: joined to a shell mode's command it
// would run, and on another screen its keys do something else there. One still
// starting has no box yet, and screen reader mode never.
func TestPromptAgentOnlyIntoInputBox(t *testing.T) {
	defer func(d time.Duration) { clearInputSettle = d }(clearInputSettle)
	clearInputSettle = 0
	r := newPaneRig(t)
	shell := func(cmd string) string { return inputBoxScreen("!\u00a0" + cmd) }
	r.onKeys = func(string) { // ctrl+e ctrl+u empties the line, backspace leaves shell mode
		if strings.Contains(r.screen, "!\u00a0") {
			r.screen = inputBoxScreen("❯\u00a0")
		}
	}
	const keys = "keys w1:p1 [ctrl+e ctrl+u backspace]"
	for _, c := range []struct {
		on, screen string
		bottom     string // what "recent" reads
		back       int
		starting   bool
		clear      bool
		code       int
		says       string
		sent       []string
	}{
		{"a shell command begun", shell("echo build"), "", 0, false, false, 409, "! echo build", nil},
		{"shell mode, nothing typed", shell(""), "", 0, false, false, 409, "shell 模式", nil},
		{"a shell command, cleared", shell("echo build"), "", 0, false, true, 200, "", []string{keys, "prompt w1:p1 普通消息"}},
		{"shell mode, cleared", shell(""), "", 0, false, true, 200, "", []string{keys, "prompt w1:p1 普通消息"}},
		{"a long panel", claudeConfigPanel, "", 0, false, false, 409, "agent_blocked", nil},
		{"a long panel, cleared", claudeConfigPanel, "", 0, false, true, 409, "agent_blocked", nil},
		{"the transcript", "● 好的\n\n" + strings.Repeat("─", 40) + "\n  Showing detailed transcript · ctrl+o to toggle · ↑/↓ to scroll", "", 0, false, false, 409, "agent_blocked", nil},
		{"its list of agents, a box for a new one", inputBoxScreen("❯ \x1b[2mdescribe a task for a new session\x1b[0m"), "", 0, false, false, 409, "agent_blocked", nil},
		{"starting, no box yet", "$ claude --resume x\n", "", 0, true, false, 200, "", []string{"prompt w1:p1 普通消息"}},
		{"screen reader mode", "claude: 好的\nauto mode on (shift+tab to cycle)\n$\n", "", 0, false, false, 200, "", []string{"prompt w1:p1 普通消息"}},
		{"screen reader mode, a shell command begun", "claude: 好的\n! for shell mode\nls\n", "", 0, false, false, 409, "agent_blocked", nil},
		{"a dialog with blank rows under it", claudeDialog("rm x", "Remove it", ""), "\n", 0, true, false, 409, "showing a question", nil},
		{"scrolled back", "❯ 更早的一条\n\n● 好的", inputBoxScreen("❯\u00a0"), 30, false, false, 200, "", []string{"prompt w1:p1 普通消息"}},
		{"scrolled back over a shell command", "❯ 更早的一条\n\n● 好的", shell("echo build"), 30, false, false, 409, "! echo build", nil},
	} {
		r.mu.Lock()
		r.screen, r.bottom, r.back, r.starting = c.screen, c.bottom, c.back, c.starting
		r.mu.Unlock()
		in := map[string]any{"text": "普通消息"}
		if c.clear {
			in["clear"] = true
		}
		if code, says, sent := r.do("prompt", r.mine, in); code != c.code || !strings.Contains(says, c.says) || !slices.Equal(sent, c.sent) {
			t.Errorf("%s: %d %s, sent %q", c.on, code, says, sent)
		}
	}
}

// A message sent from the chat view must not go out glued to text already in
// the agent's input box: it is refused until the user asks to clear the box.
// Nor may its Enter answer a dialog drawn in place of the box.
func TestPromptAgentAsksBeforeClearingInput(t *testing.T) {
	orig := clearInputSettle
	clearInputSettle = 0
	t.Cleanup(func() { clearInputSettle = orig })
	dir, err := os.MkdirTemp("/tmp", "pi") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	var mu sync.Mutex
	kind, status, box, dialog, keys := "claude", "idle", []string{"修吧，历史记录那块也一起处理", "第二行"}, "", 0
	var readErr *HerdrError
	var prompts []string
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": kind, "agent_status": status}}, nil, false
		case "pane.read":
			if readErr != nil {
				return nil, readErr, false
			}
			if dialog != "" {
				return map[string]any{"read": map[string]any{"text": dialog}}, nil, false
			}
			return map[string]any{"read": map[string]any{"text": inputBoxScreen("❯\u00a0" + strings.Join(box, "\n  "))}}, nil, false
		case "pane.send_keys": // ctrl+e ctrl+u backspace takes the last line
			box = box[:max(len(box)-1, 0)]
			keys++
		case "agent.prompt":
			prompts = append(prompts, params["text"].(string))
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "hub", dir)}
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/agents/w1:p1/prompt", strings.NewReader(body))
		r.SetPathValue("target", "w1:p1")
		w := httptest.NewRecorder()
		s.promptAgent(w, r)
		return w
	}

	w := post(`{"text":"1. 这个重复项"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "input_pending") || !strings.Contains(w.Body.String(), "修吧") || len(prompts) != 0 {
		t.Fatalf("pending input: %d %s, prompts %q", w.Code, w.Body, prompts)
	}
	if !s.seen.sentAt("w1:p1").IsZero() {
		t.Fatal("a refused prompt dates the session for 上班喵")
	}
	if w = post(`{"text":"1. 这个重复项","clear":true}`); w.Code != 200 || len(box) != 0 || len(prompts) != 1 || prompts[0] != "1. 这个重复项" {
		t.Fatalf("clear and send: %d %s, box %q, prompts %q", w.Code, w.Body, box, prompts)
	}
	if s.seen.sentAt("w1:p1").IsZero() {
		t.Fatal("a sent prompt leaves the session undated for 上班喵")
	}

	// Other agents draw their screens their own way: never read as an input box.
	mu.Lock()
	kind, box = "custom-acp", []string{"历史输出里的示例"}
	mu.Unlock()
	if w = post(`{"text":"2"}`); w.Code != 200 || len(prompts) != 2 {
		t.Fatalf("other agent: %d %s, prompts %q", w.Code, w.Body, prompts)
	}

	// The prompt's Enter would pick "Switch to gpt-6-luna": refused as blocked
	// (the chat view says so and keeps the draft) whether herdr calls the pane
	// idle or, lagging the screen, still working; an unreadable screen may be
	// showing it. With or without clear, nothing is typed into the pane.
	for _, tc := range []struct {
		status string
		err    *HerdrError
		want   string
	}{
		{"idle", nil, "agent_blocked"},
		{"working", nil, "agent_blocked"},
		{"idle", &HerdrError{Code: "read_failed", Message: "pane.read timed out"}, "read_failed"},
	} {
		mu.Lock()
		kind, status, dialog, readErr, keys = "codex", tc.status, codexRateLimitSwitch, tc.err, 0
		mu.Unlock()
		for _, body := range []string{`{"text":"3"}`, `{"text":"3","clear":true}`} {
			if w = post(body); w.Code != 409 || !strings.Contains(w.Body.String(), tc.want) || len(prompts) != 2 || keys != 0 {
				t.Fatalf("%s %v %s: %d %s, prompts %q, keys %d", tc.status, tc.err, body, w.Code, w.Body, prompts, keys)
			}
		}
	}
	// An offer over the box that stays in sight: the Enter would accept it.
	mu.Lock()
	kind, status, dialog, readErr = "claude", "done", offerOverBox, nil
	mu.Unlock()
	if w = post(`{"text":"修掉"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "agent_blocked") || len(prompts) != 2 || keys != 0 {
		t.Fatalf("offer over the box: %d %s, prompts %q, keys %d", w.Code, w.Body, prompts, keys)
	}
	// A working agent showing its input box takes a follow-up, even with the
	// dialog left in the history above it.
	mu.Lock()
	kind = "codex"
	status, dialog, readErr = "working", codexRateLimitSwitch+"\n"+inputBoxScreen("› "), nil
	mu.Unlock()
	if w = post(`{"text":"3"}`); w.Code != 200 || len(prompts) != 3 {
		t.Fatalf("working with box: %d %s, prompts %q", w.Code, w.Body, prompts)
	}
	// Codex 0.179 shades its box, with no rules, in a terminal that tells its background.
	mu.Lock()
	status, dialog = "idle", "• 改好了。\n\n\x1b[0m\x1b[1m\x1b[48;2;57;57;57m›\x1b[0m\x1b[48;2;57;57;57m \x1b[2mAsk Codex to do anything\x1b[0m\n\n  gpt-6 default · ~/proj"
	mu.Unlock()
	if w = post(`{"text":"4"}`); w.Code != 200 || len(prompts) != 4 {
		t.Fatalf("a shaded box: %d %s, prompts %q", w.Code, w.Body, prompts)
	}
}
