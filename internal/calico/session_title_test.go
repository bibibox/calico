package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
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
}
