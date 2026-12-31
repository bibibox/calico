package calico

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func appendLines(t *testing.T, p string, lines ...string) {
	t.Helper()
	appendLog(t, p, strings.Join(lines, "\n")+"\n")
}

func claudeToolUse(id, name, input string) string {
	return `{"type":"assistant","message":{"id":"a-` + id + `","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
}

func claudeToolResult(id string, isErr bool) string {
	return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"%s","is_error":%t,"content":"ok"}]}}`, id, isErr)
}

func TestOverviewRenewsPageToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, path, clUser("one"))
	s := &Server{}
	poll := func(prev chatOverview, status int) chatOverview {
		t.Helper()
		rec := httptest.NewRecorder()
		q := url.Values{"v": {prev.V}, "log": {prev.Log}}
		s.writeOverview(rec, httptest.NewRequest("GET", "/overview?"+q.Encode(), nil), path, "claude")
		var o chatOverview
		if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &o) != nil {
			t.Fatalf("got %d %s", rec.Code, rec.Body)
		}
		return o
	}
	first := poll(chatOverview{}, 200)
	appendLines(t, path, clSay("a", "reply"))
	same := poll(first, 200)
	appendLines(t, path, clUser("two"))
	next := poll(same, 200)
	if first.Log == "" || !same.Same || first.Log == same.Log || same.Log == next.Log || next.Same || len(next.Turns) != 2 {
		t.Fatal("both a new reply and a new turn must renew the page token")
	}
	writeFile(t, path, clUser("replacement")+"\n")
	poll(next, 409)
}

// The card lists my messages over the whole log under the chat's own turn ids; reading on
// picks up only what was appended.
func TestOverviewClaude(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p,
		`{"type":"user","timestamp":"2026-12-22T03:12:00Z","message":{"content":"first ask"}}`,
		claudeToolUse("e1", "Edit", `{"file_path":"/w/a.go","old_string":"x\ny","new_string":"x\nz\nw"}`),
		claudeToolResult("e1", false),
		claudeToolUse("e2", "Edit", `{"file_path":"/w/b.go","old_string":"nope","new_string":"q"}`),
		claudeToolResult("e2", true), // a tool's result comes back on a user line: not a message of mine
		claudeToolUse("e3", "Write", `{"file_path":"/w/c.md","content":"1\n2\n3\n"}`),
		claudeToolResult("e3", false),
	)
	o, _ := overviewOf(p, "claude", "")
	if len(o.Turns) != 1 || o.Turns[0].Text != "first ask" || o.Turns[0].ID != "turn-0" || o.Turns[0].StartedAt != 1797909120000 {
		t.Fatalf("turns %+v", o.Turns)
	}
	if again, _ := overviewOf(p, "claude", o.V); !again.Same || again.Turns != nil {
		t.Fatalf("unchanged log: %+v", again)
	}

	st, _ := os.Stat(p)
	appendLines(t, p,
		`{"type":"user","message":{"content":"second ask"}}`,
		claudeToolUse("e4", "MultiEdit", `{"file_path":"/w/a.go","edits":[{"old_string":"z","new_string":"z2"},{"old_string":"w","new_string":""}]}`),
		claudeToolResult("e4", false),
	)
	o2, _ := overviewOf(p, "claude", o.V)
	if o2.Same || len(o2.Turns) != 2 || o2.Turns[1].ID != fmt.Sprintf("turn-%d", st.Size()) {
		t.Fatalf("turns after append %+v", o2.Turns)
	}
	// The ids are the ones the chat's own read gives those messages.
	tr := newTranscript(p, "claude")
	tr.update()
	var ids []string
	for _, m := range tr.msgs {
		if m.Kind == "user" {
			ids = append(ids, m.TurnID)
		}
	}
	if strings.Join(ids, ",") != o2.Turns[0].ID+","+o2.Turns[1].ID {
		t.Fatalf("chat ids %v, card ids %+v", ids, o2.Turns)
	}

	// A rewritten log is listed again from the top: cut shorter, or another file put in its place.
	os.WriteFile(p, []byte(`{"type":"user","message":{"content":"fresh"}}`+"\n"), 0o600)
	o3, _ := overviewOf(p, "claude", o2.V)
	if len(o3.Turns) != 1 || o3.Turns[0].Text != "fresh" || o3.V == o2.V {
		t.Fatalf("rewritten log: %+v", o3)
	}
	tmp := p + ".new"
	os.WriteFile(tmp, []byte(strings.Repeat(`{"type":"user","message":{"content":"swapped in"}}`+"\n", 3)), 0o600)
	os.Rename(tmp, p)
	if o4, _ := overviewOf(p, "claude", o3.V); len(o4.Turns) != 1 || o4.Turns[0].Text != "swapped in" { // sent three times, never answered
		t.Fatalf("replaced log: %+v", o4.Turns)
	}

	// Another log with the same shape never reads as this one's version.
	q := filepath.Join(t.TempDir(), "other.jsonl")
	appendLines(t, q, `{"type":"user","message":{"content":"fresh"}}`)
	if oq, _ := overviewOf(q, "claude", ""); oq.V == o3.V {
		t.Fatalf("two logs share version %s", oq.V)
	}
	// A session kept in a database has no overview to show.
	if _, ok := overviewOf(q, "cursor-store", ""); ok {
		t.Fatal("cursor-store")
	}
}

// Claude Code opens a message's text with an "[Image #N]" for each of its images, a queued one too: the log's
// reader drops those, one per image, and nothing the user wrote, so the card's clipped text never opens with one.
func TestClaudeImageMarksDropped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var lines []string
	for i, m := range []struct {
		text string
		imgs int
	}{
		{"[Image #1] [Image #2] \n\n请检查" + strings.Repeat("这段文字", 40) + "\n\n附件：\n", 2},
		{"[Image #1] [Image #2] [Image #3] [Image #4] [Image #5] [Image #6] \n\n附件：\n", 6},
		{"[Image #2] [Image #1] 和这张有什么区别？", 1},
		{"[Image #2] 对比 [Image #1] 和 [Image #2] 的差异", 1},
		// Told from a compaction by the text as logged, the mark still on it.
		{"[Image #1] This session is being continued from a previous conversation that ran out of context. 看图", 1},
	} {
		blocks := []any{map[string]string{"type": "text", "text": m.text}}
		for range m.imgs {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{}}) // no data: "[image]", nothing written
		}
		b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": blocks}})
		lines = append(lines, string(b), fmt.Sprintf(`{"type":"assistant","message":{"id":"a-%d","content":[{"type":"text","text":"ok"}]}}`, i))
	}
	// Queued ones too, filtered as logged: one opening with a tag once its mark goes is still mine.
	queued := `{"type":"attachment","attachment":{"type":"queued_command","prompt":[{"type":"text","text":%q},{"type":"image","source":{}}],"origin":{"kind":"human"}}}`
	appendLines(t, p, append(lines, fmt.Sprintf(queued, "[Image #3] 再看这张"), `{"type":"assistant","message":{"id":"a-q","content":[{"type":"text","text":"ok"}]}}`,
		fmt.Sprintf(queued, "[Image #1] <div> 为什么溢出？"))...)
	o, _ := overviewOf(p, "claude", "")
	want := []string{"请检查这段文字", "附件：\n\n[image]\n[image]\n[image]\n[image]\n[image]\n[image]", "[Image #1] 和这张有什么区别？\n[image]",
		"对比 [Image #1] 和 [Image #2] 的差异\n[image]", "This session is being continued from a previous conversation that ran out of context. 看图\n[image]",
		"再看这张\n[image]", "<div> 为什么溢出？\n[image]"}
	if len(o.Turns) != len(want) {
		t.Fatalf("turns %+v", o.Turns)
	}
	for i, w := range want {
		if !strings.HasPrefix(o.Turns[i].Text, w) || i > 0 && o.Turns[i].Text != w {
			t.Fatalf("turn %d = %q, want %q", i, o.Turns[i].Text, w)
		}
	}
	if !strings.HasSuffix(o.Turns[0].Text, " …") {
		t.Fatalf("long message not clipped: %q", o.Turns[0].Text)
	}
}

// A Codex rollout's messages of mine, under the chat's own turn ids too.
func TestOverviewCodex(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	appendLines(t, p,
		`{"type":"session_meta","payload":{"id":"s1","cwd":"/w"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix it"}]}}`,
	)
	o, _ := overviewOf(p, "codex", "")
	if len(o.Turns) != 1 || o.Turns[0].Text != "fix it" {
		t.Fatalf("turns %+v", o.Turns)
	}
}

// Complete records only, including blocks with escaped newlines. A malformed
// record or a partial write cannot move the next user's jump to the wrong line.
func TestOverviewLogRecords(t *testing.T) {
	const content = `[{"type":"text","text":"hello\n\u4e16\u754c\ud83d\udc31\ud800\u0021"}]`
	for kind, line := range map[string]string{
		"codex":  `{"TYPE":"response_item","Payload":{"type":"message","role":"user","Content":` + content + `}}`,
		"claude": `{"TYPE":"user","Message":{"Content":` + content + `}}`,
	} {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		bad := line + " junk\n" + line[:len(line)-1] + "\n"
		appendLog(t, p, bad+line[:len(line)/2])
		o, _ := overviewOf(p, kind, "")
		if len(o.Turns) != 0 {
			t.Fatalf("%s accepted incomplete record: %+v", kind, o)
		}
		appendLog(t, p, line[len(line)/2:]+"\n")
		next, _ := overviewOf(p, kind, o.V)
		if len(next.Turns) != 1 || next.Turns[0].At != int64(len(bad)) || next.Turns[0].Text != "hello\n世界🐱\uFFFD!" {
			t.Fatalf("%s after append: %+v", kind, next)
		}
	}
}

func TestEarlierWindowFromOverview(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var log strings.Builder
	for i := range earlierPage + 10 {
		fmt.Fprintf(&log, `{"type":"user","message":{"content":"ask %d"}}`+"\n", i)
	}
	log.WriteString(`{"ignored":"` + strings.Repeat("x", 2<<20) + `"}` + "\n")
	before := int64(log.Len())
	log.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"a","name":"Bash"}]}}` + "\n")
	appendLog(t, p, log.String())
	tr := newTranscript(p, "claude")
	cold, cursor := earlierMessages(p, "claude", 0, before, earlierPage)
	r := overviewReaderOf(p, "claude")
	r.read("")
	const extra = `{"type":"user","message":{"content":"later"}}` + "\n"
	appendLog(t, p, extra)
	log.WriteString(extra)
	size := int64(log.Len())
	if win := tr.earlierWindow(size, 0, before, earlierPage); win != 8<<20 {
		t.Fatalf("first window %d, want to skip the two smaller windows", win)
	}
	warm, next := earlierMessages(p, "claude", 0, before, earlierPage)
	a, _ := json.Marshal(cold)
	b, _ := json.Marshal(warm)
	if next != cursor || len(warm) != earlierPage || string(a) != string(b) {
		t.Fatalf("warm page %d/%d differs from cold %d/%d", len(warm), next, len(cold), cursor)
	}
	if tr.earlierWindow(size, 0, before+1, earlierPage) != 512<<10 || tr.earlierWindow(size, 1, before, 0) != 512<<10 {
		t.Fatal("used a hint for an unknown cursor or a jump")
	}
	r.read("")
	appendLog(t, p+".new", log.String())
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	if tr.earlierWindow(size, 0, before, earlierPage) != 512<<10 {
		t.Fatal("used the previous file's offsets for a replacement of the same size")
	}
}

func TestEarlierWindowCountsCodexPatchFiles(t *testing.T) {
	// A partial read without the original tool call emits both edits.
	tr := newTranscript("", "codex")
	tr.pageAt = []int64{}
	tr.tools["e"] = &Message{DiffStat: &DiffStat{}}
	tr.lineAt = 42
	change := []byte(`{"type":"FileChange","id":"e","status":"completed","changes":{"a":{},"b":{}}}`)
	if tr.codexFileChange(change, 0) || len(tr.pageAt) != 2 || tr.pageAt[0] != 42 || tr.pageAt[1] != 42 {
		t.Fatal("a suppressed patch must still count towards the earlier page window")
	}
}

func TestLogMixedBlockTypes(t *testing.T) {
	const content = `[{"type":"text","text":42},{"type":"text","text":"kept"}]`
	for kind, line := range map[string]string{
		"codex":  `{"type":"response_item","payload":{"type":"message","role":"user","content":` + content + `}}`,
		"claude": `{"type":"user","message":{"content":` + content + `}}`,
	} {
		tr := newTranscript("", kind)
		buf := []byte(line)
		tr.line(buf)
		clear(buf)
		if len(tr.msgs) != 1 || tr.msgs[0].Text != "kept" {
			t.Fatalf("%s lost the valid block after a type error", kind)
		}
	}
	if textOf([]byte(content)) != "kept" || textOf([]byte(`[{"text":"partial"},`)) != "" {
		t.Fatal("tool output must keep valid blocks on a type error but reject incomplete JSON")
	}
}

// The Claude desktop app's plan tool is a plan like TodoWrite, its steps under "items".
func TestClaudeDesktopPlan(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p,
		`{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("p1", "mcp__ccd_turn__update_plan", `{"items":[{"content":"read","status":"completed"},{"content":"build","status":"in_progress"},{"content":"ship","status":"pending"}],"scope":"first_task"}`),
	)
	tr := newTranscript(p, "claude")
	tr.update()
	if tr.lastPlan == nil || tr.lastPlan.Detail != "[x] read\n[>] build\n[ ] ship" {
		t.Fatalf("plan %+v", tr.lastPlan)
	}
	if tp := parseTodoProgressFromPlan(tr.lastPlan); tp == nil || tp.Done != 1 || tp.Total != 3 || tp.Current != "build" {
		t.Fatalf("sidebar progress %+v", tp)
	}
}

// My message sent again before an answer is listed once, as the chat folds it; sent again after one,
// it is a turn of its own. A repeat still being answered folds too, before my next message closes it.
func TestOverviewRepeat(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p,
		`{"type":"user","message":{"content":"rename foo"}}`,
		`{"type":"user","message":{"content":"rename  foo"}}`, // unanswered repeat
		`{"type":"assistant","message":{"id":"a","content":[{"type":"text","text":"renamed"}]}}`,
	)
	if o, _ := overviewOf(p, "claude", ""); len(o.Turns) != 1 {
		t.Fatalf("unanswered repeat: %+v", o.Turns)
	}
	for range 2 { // folded on each read, the turn it folds into left as it was
		if page, _, _ := overviewReaderOf(p, "claude").page(0, 0, turnPageMsgs); page[0].Repeats != 1 || shownKinds(page) != "user final" {
			t.Fatalf("page: %s, repeats %d", shownKinds(page), page[0].Repeats)
		}
	}
	appendLines(t, p, `{"type":"user","message":{"content":"rename foo"}}`)
	if o, _ := overviewOf(p, "claude", ""); len(o.Turns) != 2 || o.Turns[0].Text != o.Turns[1].Text {
		t.Fatalf("sent again after an answer: %+v", o.Turns)
	}
}
