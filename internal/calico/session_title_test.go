package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestForkTitle(t *testing.T) {
	long := strings.Repeat("长", 80)
	taken := map[string]bool{}
	for _, c := range []struct{ from, want string }{
		{"上游 collie 更新", "上游 collie 更新（分叉）"},
		{"上游 collie 更新", "上游 collie 更新（分叉 2）"},
		{"上游 collie 更新（分叉）", "上游 collie 更新（分叉 3）"}, // numbered along with its source, never （分叉）（分叉）
		{"上游 collie 更新（分叉 2）", "上游 collie 更新（分叉 4）"},
		{"别的（草稿）", "别的（草稿）（分叉）"},
		{"", "会话（分叉）"},
		{long, strings.Repeat("长", 55) + "…（分叉）"},
	} {
		got := forkTitle(c.from, taken)
		if got != c.want || utf8.RuneCountInString(got) > maxTitleRunes || cleanTitle(got) != got {
			t.Errorf("a fork of %q: %q, want %q", c.from, got, c.want)
		}
		taken[got] = true
	}
}

// Forks made side by side get a name each; a failed one gives its back.
func TestForkNameHeld(t *testing.T) {
	isolateForkOrigins(t)
	s := newTestAPIHub(t, "hub").srv
	a, done := s.forkName("排查登录")
	b, done2 := s.forkName("排查登录（分叉）")
	done()
	c, done3 := s.forkName("排查登录")
	done2()
	done3()
	if a != "排查登录（分叉）" || b != "排查登录（分叉 2）" || c != a {
		t.Fatalf("%q, %q beside it, then %q", a, b, c)
	}
}

// claudeTitleOf is the title Claude Code would resume session under: its log's last.
func claudeTitleOf(t *testing.T, projects, session string) (title string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(projects, session+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(string(b)) {
		var e struct{ Type, CustomTitle, SessionID string }
		if json.Unmarshal([]byte(l), &e) != nil {
			t.Fatalf("not a log line: %q", l)
		}
		if e.Type == "custom-title" && e.SessionID == session {
			title = e.CustomTitle
		}
	}
	return title
}

// Forks of an untitled Claude Code session go by its first question, one name each.
func TestClaudeForkIsNamed(t *testing.T) {
	r, fork := taskStartRig(t)
	s, projects := r.h.srv, filepath.Join(r.h.dir, ".claude", "projects", "p")
	for _, want := range []string{"hi（分叉）", "hi（分叉 2）"} {
		r.mu.Lock()
		r.claude, r.native = "w1:p1", ""
		r.mu.Unlock()
		if code, says, _ := r.do("fork", r.mine, map[string]any{"session": paneRigNative, "turn_id": "turn-0", "msg": "assistant", "text": "hello"}); code != 200 {
			t.Fatalf("fork: %d %s", code, says)
		}
		if got, o := claudeTitleOf(t, projects, *fork), s.forkOriginOf("claude", *fork); got != want || o == nil || o.Name != want || o.Title != "hi" {
			t.Fatalf("the fork is %q, from %+v, want %q", got, o, want)
		}
		os.Remove(filepath.Join(projects, *fork+".jsonl")) // onRun takes any other log for the next
	}
}

// A Codex fork is named in Codex; one from before the first question is a new
// session, named by its own first message.
func TestCodexForkIsNamed(t *testing.T) {
	isolateForkOrigins(t)
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	s.native.ctx, s.isolated = t.Context(), true
	const parent, fork, fresh = actionsTestSession, "0193f0a2-1111-7222-8333-555555555555", "0193f0a2-1111-7222-8333-666666666666"
	names := map[string]string{}
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		id, _ := p["threadId"].(string)
		switch method {
		case "thread/start":
			id = fresh
		case "thread/fork":
			return map[string]any{"thread": map[string]any{"id": fork, "forkedFromId": parent}}
		case "thread/turns/list":
			return map[string]any{"data": []any{map[string]any{"id": "t1"}}}
		case "thread/name/set":
			names[id], _ = p["name"].(string)
		}
		return map[string]any{"thread": map[string]any{"id": id, "status": map[string]any{"type": "idle"}}}
	})
	path := writeCodexRolloutWithPrompt(t, os.Getenv("CODEX_HOME"), parent, h.dir, time.Now(), time.Now(), "", nil)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"one"}]}}
{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}
`)
	f.Close()
	run := personalRun{Kind: "codex", Session: parent, Cwd: h.dir, Label: "排查异常", Status: workerStatusIdle}
	id, err := s.reserveLaunch(newSessionKey("codex", parent, ""), "mine")
	if err != nil {
		t.Fatal(err)
	}
	defer id.settle()
	if err := s.registerPersonal(id, &run); err != nil {
		t.Fatal(err)
	}
	msgs, _, _, err := s.transcriptPage("codex", parent, h.dir, 0, 0, 10, false)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("history: %v %v", msgs, err)
	}
	target := map[string]any{"id": personalID(run.SID), "sid": run.SID, "binding": run.Binding, "machine": ""}
	for _, c := range []struct{ msg, text, session, name, title string }{
		{"assistant", "one", fork, "排查异常（分叉）", "排查异常（分叉）"},
		{"user", "first", fresh, "新对话", "新对话"},
	} {
		code, v := postSessionCommand(h, "fork", target, map[string]any{"session": parent, "turn_id": msgs[0].TurnID, "msg": c.msg, "text": c.text})
		if code != 200 || v["session"] != c.session {
			t.Fatalf("fork: %d %v", code, v)
		}
		mu.Lock()
		name := names[c.session]
		mu.Unlock()
		p := s.personalByID(v["id"].(string))
		if name != c.name || p == nil || s.personalTitle(*p) != c.title || p.TitleOnSend != (c.session == fresh) {
			t.Fatalf("the fork is %q in Codex, %+v here, want %q", name, p, c.name)
		}
	}
	if o := s.forkOriginOf("codex", fork); o == nil || o.Title != "排查异常" {
		t.Fatalf("its source: %+v", o)
	}

	// Renamed before its first message, the new one is not titled by it.
	i := slices.IndexFunc(s.personalList(), func(p personalRun) bool { return p.Session == fresh })
	p := s.personalList()[i]
	rename := func() (int, map[string]any) {
		return postSessionCommand(h, "rename", map[string]any{"id": personalID(p.SID), "sid": p.SID, "binding": p.Binding, "machine": ""}, map[string]any{"title": " 我起的  名字 "})
	}
	side := *s.forkOriginOf("codex", fork)
	side.Side = "why?"
	s.recordForkOrigin("codex", fresh, "", &side)
	if code, v := rename(); code != 409 || v["code"] != "action_unavailable" {
		t.Fatalf("a side chat: %d %v", code, v)
	}
	side.Side = ""
	if code, v := rename(); code != 200 {
		t.Fatalf("rename: %d %v", code, v)
	}
	s.startPersonalTitle(p, "第一条消息")
	mu.Lock()
	name := names[fresh]
	mu.Unlock()
	if now := s.personalByID(personalID(p.SID)); name != "我起的 名字" || s.personalTitle(*now) != name || now.TitleOnSend {
		t.Fatalf("renamed %q in Codex, %+v here", name, now)
	}
}

// A running Claude Code is renamed by its own command, typed only where that
// can go wrong nowhere, and told done once its terminal shows the name.
func TestRenameClaudePane(t *testing.T) {
	r := newPaneRig(t)
	defer func(d time.Duration) { renameWait = d }(renameWait)
	renameWait = 300 * time.Millisecond
	long := strings.Repeat("长", maxTitleRunes)
	for _, c := range []struct {
		why, title, screen string
		gone               bool
		code               int
		says, sent         string
	}{
		{"at rest or at work", " 排查  登录\n失败 ", "❯\u00a0", false, 200, "", "/rename 排查 登录 失败"},
		{"the longest", long, "❯\u00a0", false, 200, "", "/rename " + long},
		{"too long", long + "长", "❯\u00a0", false, 400, "最多 60 个字", ""},
		{"empty", " ", "❯\u00a0", false, 400, "不能为空", ""},
		{"a name for none", "Claude Code", "❯\u00a0", false, 400, "当成没有名字", ""},
		{"a path", "/usr/local/bin/x", "❯\u00a0", false, 400, "当成没有名字", ""},
		{"cut as shown", "【急】登录", "❯\u00a0", false, 400, "文字或数字开头", ""},
		{"an escape", "a\x1b[31mb", "❯\u00a0", false, 400, "不能用的字符", ""},
		{"a draft in the box", "新名字", "❯\u00a0写到一半", false, 409, "写到一半", ""},
		{"a shell command begun", "新名字", "!\u00a0echo build", false, 409, "! echo build", ""},
		{"no word of it", "没生效", "❯\u00a0", true, 409, "没能确认", "/rename 没生效"},
	} {
		r.mu.Lock()
		r.screen, r.exited = inputBoxScreen(c.screen), c.gone
		r.mu.Unlock()
		code, says, sent := r.do("rename", r.mine, map[string]any{"title": c.title})
		if want := []string{"prompt w1:p1 " + c.sent}; code != c.code || !strings.Contains(says, c.says) || !slices.Equal(sent, want[:min(len(c.sent), 1)]) {
			t.Errorf("%s: %d %s, sent %q", c.why, code, says, sent)
		}
	}
	r.mu.Lock()
	screens := map[string]string{
		"a dialog":     claudeDialog("rm x", "Remove it", ""),
		"a long panel": "  Status   Config   Usage   Stats\n\n  ⌕ Search settings…\n\n  ❯ Auto-compact                                on\n" + strings.Repeat("    Theme                                       Dark mode ›\n", 12) + "\n  ↑/↓ to navigate · space to toggle · / to search · esc to close\n",
	}
	r.mu.Unlock()
	for on, screen := range screens {
		r.mu.Lock()
		r.screen = screen
		r.mu.Unlock()
		if code, says, sent := r.do("rename", r.mine, map[string]any{"title": "新名字"}); code != 409 || !strings.Contains(says, "没有停在输入框") || len(sent) != 0 {
			t.Errorf("on %s: %d %s, sent %q", on, code, says, sent)
		}
	}
	r.mu.Lock()
	r.screen = inputBoxScreen("❯\u00a0")
	r.mu.Unlock()
	r.h.srv.desk.open = map[string][]*agentAsk{"w1:p1": {{}}} // its dialog not drawn yet
	if code, says, sent := r.do("rename", r.mine, map[string]any{"title": "新名字"}); code != 409 || !strings.Contains(says, "等你确认") || len(sent) != 0 {
		t.Errorf("a request just made: %d %s, sent %q", code, says, sent)
	}
	r.h.srv.desk.open = nil
	if code, says, sent := r.do("rename", r.shell, map[string]any{"title": "新名字"}); code != 409 || len(sent) != 0 {
		t.Errorf("a shell: %d %s, sent %q", code, says, sent)
	}
}

// An ended Claude Code session is renamed in its log, unless it runs somewhere.
func TestRenameHistory(t *testing.T) {
	h, fake := sessionCommandHub(t)
	s, cfg := h.srv, filepath.Join(h.dir, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	projects := filepath.Join(cfg, "projects", "p")
	path := sideLog(t, projects, paneRigNative, "u1 - hi", "a1 u1 hello")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"custom-title","customTi`) // cut off as it was killed
	f.Close()
	// Its folder may be gone since.
	s.remember(&Ended{ID: "h1", Kind: "claude", Session: paneRigNative, Cwd: filepath.Join(h.dir, "gone"), Title: "旧名字", Label: "启动时的名字", TitleOnSend: true, CalicoBorn: true, Ended: time.Now()})
	row := func() *Ended { return s.endedViews(s.endedSessions())[0] }
	rename := func(title string) (int, map[string]any) {
		return postSessionCommand(h, "rename-history", map[string]any{"id": "h1", "sid": row().SID, "machine": "", "kind": "claude", "session": paneRigNative}, map[string]any{"title": title})
	}
	kept := s.endedSessions()[0]
	if code, v := rename("新名字"); code != 200 {
		t.Fatalf("rename: %d %v", code, v)
	}
	if e := row(); e.Title != "新名字" || e.Label != "" || e.TitleOnSend || kept.Title != "旧名字" {
		t.Fatalf("listed as %+v; a list read before now has %q", e, kept.Title)
	}
	b, _ := os.ReadFile(path)
	if want := "\n" + `{"type":"custom-title","customTitle":"新名字","sessionId":"` + paneRigNative + `"}` + "\n"; !strings.HasSuffix(string(b), want) {
		t.Fatalf("its log ends %q", b[max(0, len(b)-200):])
	}
	os.MkdirAll(filepath.Join(cfg, "sessions"), 0o755)
	reg, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": paneRigNative})
	os.WriteFile(filepath.Join(cfg, "sessions", "1.json"), reg, 0o600)
	if code, v := rename("又一个"); code != 409 || !strings.Contains(v["error"].(string), "别处运行") {
		t.Fatalf("running elsewhere: %d %v", code, v)
	}
	if now, _ := os.ReadFile(path); string(now) != string(b) || len(fake.started())+len(fake.prompted()) != 0 {
		t.Fatal("wrote or started something")
	}
}

// A side chat goes by its question, one no title is made of too: it takes no
// fork's name.
func TestSideChatKeepsItsQuestion(t *testing.T) {
	isolateForkOrigins(t)
	s, dir := newTestAPIHub(t, "hub").srv, t.TempDir()
	src := &forkSrc{kind: "claude", session: paneRigNative, path: sideLog(t, dir, paneRigNative, "u1 - hi", "a1 u1 hello"), cwd: dir, title: "排查登录"}
	const ask = "/usr/local/bin/foo 是干嘛的"
	for _, c := range []struct{ title, side, want string }{{ask, ask, ask}, {"", "", "排查登录（分叉）"}} {
		id, o, err := s.forkSession(t.Context(), src, nil, c.title, c.side)
		if err != nil || o.Name != c.want || claudeTitleOf(t, dir, id) != c.want {
			t.Fatalf("asked %q: %+v %v, want %q", c.side, o, err, c.want)
		}
	}
}
