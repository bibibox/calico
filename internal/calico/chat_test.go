package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, format, data string) []*Message {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(p, []byte(data), 0o600)
	tr := newTranscript(p, format)
	tr.update()
	return tr.view()
}

func TestClaudeTranscript(t *testing.T) {
	t.Parallel()
	msgs := parse(t, "claude", `{"type":"mode","mode":"x"}
{"type":"user","message":{"content":"<command-name>/clear</command-name>"}}
{"type":"user","message":{"content":"fix the tests"}}
{"type":"assistant","message":{"id":"m1","content":[{"type":"thinking","thinking":"hm"}]}}
{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"Running them."}]}}
{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./..."}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok","is_error":false}]}}
{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"All green."}]}}
{"type":"assistant","isSidechain":true,"message":{"id":"m3","content":[{"type":"text","text":"subagent"}]}}
`)
	want := []string{"user:fix the tests", "thought:hm", "assistant:Running them.", "tool:Bash", "assistant:All green."}
	if len(msgs) != len(want) {
		t.Fatalf("got %d messages: %+v", len(msgs), msgs)
	}
	for i, m := range msgs {
		got := m.Kind + ":" + m.Text
		if m.Kind == "tool" {
			got = m.Kind + ":" + m.Name
			if m.Input != "go test ./..." || m.Output != "ok" || m.Category != "command" || m.Status != "done" || m.StepID != "tool:t1" {
				t.Errorf("tool = %+v", m)
			}
		}
		if got != want[i] {
			t.Errorf("msg %d = %q, want %q", i, got, want[i])
		}
	}
	if msgs[2].Phase != "interim" || msgs[4].Phase != "" {
		t.Errorf("expected interim phase on pre-tool assistant only: msg[2]=%q msg[4]=%q", msgs[2].Phase, msgs[4].Phase)
	}
	if msgs[0].TurnID == "" || msgs[1].TurnID != msgs[0].TurnID || msgs[4].TurnID != msgs[0].TurnID {
		t.Errorf("expected shared TurnID across turn: %+v", msgs)
	}
}

func TestCodexTranscript(t *testing.T) {
	t.Parallel()
	msgs := parse(t, "codex", `{"type":"session_meta","payload":{}}
{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"sys"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"},{"type":"input_text","text":"<environment_context/>"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"list files"}]}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls -la\"}","call_id":"c1"}}
{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"a\nb"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Two files."}]}}
`)
	if len(msgs) != 3 || msgs[0].Text != "list files" || msgs[1].Input != "ls -la" || msgs[1].Output != "a\nb" || msgs[2].Text != "Two files." {
		t.Fatalf("unexpected: %+v %+v %+v", msgs[0], msgs[1], msgs[len(msgs)-1])
	}
}

func TestCodexStripsTrailingMemCitation(t *testing.T) {
	t.Parallel()
	block := "<oai-mem-citation>\n<citation_entries>\nMEMORY.md:393-393|note=[example]\n</citation_entries>\n<rollout_ids>\n11111111-2222-4333-8444-555555555555\n</rollout_ids>\n</oai-mem-citation>"
	table := "| 标签 | 含义 |\n|---|---|\n| `<oai-mem-citation>` | 记忆引用 |"
	for in, want := range map[string]string{
		"Done." + block:                   "Done.",
		"Done.\n\n" + block + "\n":        "Done.",
		table + "\n" + block:              table,
		"```\n" + block + "\n```":         "```\n" + block + "\n```",
		"Done.\n" + block + "\nok":        "Done.\n" + block + "\nok",
		"Done.\n" + block[:len(block)-19]: "Done.\n" + block[:len(block)-19],
		"Done.\n<oai-mem-citation>\n<citation_entries>\nx\n</oai-mem-citation>": "Done.\n<oai-mem-citation>\n<citation_entries>\nx\n</oai-mem-citation>",
	} {
		if got := stripCodexMemCitation(in); got != want {
			t.Errorf("strip(%q) = %q, want %q", in, got, want)
		}
	}

	line := func(role string, texts ...string) string {
		var content []map[string]string
		for _, s := range texts {
			content = append(content, map[string]string{"type": "output_text", "text": s})
		}
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": role, "content": content}})
		return string(b) + "\n"
	}
	msgs := parse(t, "codex", line("user", "看这个\n"+block)+line("assistant", "答案", block)+line("assistant", block))
	if len(msgs) != 2 || msgs[0].Text != "看这个\n"+block || msgs[1].Kind != "assistant" || msgs[1].Text != "答案" {
		t.Fatalf("unexpected: %+v", msgs)
	}
}

func TestAgyTranscript(t *testing.T) {
	t.Parallel()
	msgs := parse(t, "agy", `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>\nlist files\n</USER_REQUEST>\n<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA>"}
{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls -la\"","toolSummary":"\"List files\""}}]}
{"type":"GENERIC","source":"MODEL","content":"Created At: x\nCommand exited with code 0.\n\nCommand output:\na b"}
{"type":"SYSTEM_MESSAGE","source":"SYSTEM","content":"noise"}
{"type":"PLANNER_RESPONSE","source":"MODEL","content":"Two files."}
`)
	if len(msgs) != 3 || msgs[0].Text != "list files" || msgs[1].Input != "ls -la" || msgs[1].Error ||
		!strings.Contains(msgs[1].Output, "a b") || strings.Contains(msgs[1].Output, "Created At") || msgs[2].Text != "Two files." {
		t.Fatalf("unexpected: %+v %+v %+v", msgs[0], msgs[1], msgs[len(msgs)-1])
	}
}

func TestDoubaoTranscript(t *testing.T) {
	t.Parallel()
	msgs := parse(t, "doubao", `{"type":"user","text":"check sample.txt"}
{"type":"assistant_chunk","id":"m1","text":"我先"}
{"type":"assistant_chunk","id":"m1","text":"看看。"}
{"type":"tool","id":"t1","title":"继续处理任务中","kind":"read","status":"in_progress"}
{"type":"tool","id":"t1","title":"已读取 sample.txt","kind":"read","status":"completed","locations":["/tmp/sample.txt"],"output":"magic=42\n"}
{"type":"assistant_chunk","id":"m2","text":"结果是 42"}
{"type":"error","text":"rate limit"}
`)
	if len(msgs) != 5 {
		t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
	}
	if msgs[0].Kind != "user" || msgs[0].Text != "check sample.txt" {
		t.Errorf("msg[0] = %+v", msgs[0])
	}
	if msgs[1].Kind != "assistant" || msgs[1].Text != "我先看看。" {
		t.Errorf("msg[1] = %+v", msgs[1])
	}
	if msgs[2].Kind != "tool" || msgs[2].Name != "已读取 sample.txt" || msgs[2].Input != "/tmp/sample.txt" || msgs[2].Output != "magic=42" || msgs[2].Error {
		t.Errorf("msg[2] = %+v", msgs[2])
	}
	if msgs[3].Kind != "assistant" || msgs[3].Text != "结果是 42" {
		t.Errorf("msg[3] = %+v", msgs[3])
	}
	if msgs[4].Kind != "assistant" || msgs[4].Text != "⚠ rate limit" {
		t.Errorf("msg[4] = %+v", msgs[4])
	}
}

func TestDoubaoApprovalMenuParsed(t *testing.T) {
	t.Parallel()
	screen := "────────────────────────────────────────\nDoubao 请求执行权限：Bash\n  echo hello\n\n1. Allow once\n2. Reject\nEnter number (1-2) to confirm · Esc to cancel\n"
	if !screenAsks(screen) {
		t.Fatal("screenAsks should detect doubao permission menu")
	}
	a := parseApproval(screen)
	if len(a.Choices) != 2 || a.Choices[0].Text != "1" || a.Choices[0].Label != "Allow once" || a.Choices[1].Text != "2" || a.Choices[1].Label != "Reject" {
		t.Fatalf("choices = %+v", a.Choices)
	}
	if !strings.Contains(a.Question, "echo hello") || a.Hint == "" {
		t.Fatalf("question=%q hint=%q", a.Question, a.Hint)
	}
}

func TestCursorTranscriptAndApprovalMenu(t *testing.T) {
	t.Parallel()
	msgs := parse(t, "cursor", `{"type":"user","text":"inspect build"}
{"type":"tool","id":"tc1","title":"Run shell command","kind":"execute","status":"in_progress"}
{"type":"tool","id":"tc1","title":"Run shell command","kind":"execute","status":"completed","locations":["/tmp/repo"],"output":"PASS\n"}
{"type":"assistant_chunk","id":"m1","text":"All "}
{"type":"assistant_chunk","id":"m1","text":"green."}
`)
	if len(msgs) != 3 {
		t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
	}
	if msgs[0].Kind != "user" || msgs[0].Text != "inspect build" {
		t.Errorf("msg[0] = %+v", msgs[0])
	}
	if msgs[1].Kind != "tool" || msgs[1].Name != "Run shell command" || msgs[1].Input != "/tmp/repo" || msgs[1].Output != "PASS" {
		t.Errorf("msg[1] = %+v", msgs[1])
	}
	if msgs[2].Kind != "assistant" || msgs[2].Text != "All green." {
		t.Errorf("msg[2] = %+v", msgs[2])
	}

	screen := "────────────────────────────────────────\nCursor 提问：Choose target\n  Which environment?\n\n1. Staging\n2. Production\n3. Skip\nEnter number (1-3) to confirm · Esc to cancel\n"
	if !screenAsks(screen) {
		t.Fatal("screenAsks should detect cursor ask_question menu")
	}
	a := parseApproval(screen)
	if len(a.Choices) != 3 || a.Choices[1].Text != "2" || a.Choices[1].Label != "Production" {
		t.Fatalf("choices = %+v", a.Choices)
	}
}

func TestApprovalNumbered(t *testing.T) {
	t.Parallel()
	a := parseApproval("╭────╮\n│ Bash command\n│   git push origin main\n│ Do you want to proceed?\n│ ❯ 1. Yes\n│   2. Yes, and don't ask again\n│   3. No, and tell Claude what to do differently (esc)\n╰────╯")
	if len(a.Choices) != 3 || a.Choices[0].Text != "1" || !a.Choices[0].Current || a.Choices[1].Label != "Yes, and don't ask again" {
		t.Fatalf("choices = %+v", a.Choices)
	}
	if !strings.Contains(a.Question, "git push origin main") || !strings.Contains(a.Question, "proceed?") {
		t.Fatalf("question = %q", a.Question)
	}
}

func TestApprovalCursorMenu(t *testing.T) {
	t.Parallel()
	a := parseApproval(" Quick safety check: Is this a project you trust?\n\n ❯ No, exit\n   Yes, I trust this folder\n\n Enter to confirm · Esc to cancel")
	if len(a.Choices) != 2 || a.Choices[0].Label != "No, exit" || a.Choices[1].Label != "Yes, I trust this folder" {
		t.Fatalf("choices = %+v", a.Choices)
	}
	if got := strings.Join(a.Choices[1].Keys, ","); got != "down,enter" {
		t.Fatalf("keys = %s", got)
	}
	if !strings.Contains(a.Question, "trust?") || a.Hint == "" {
		t.Fatalf("question=%q hint=%q", a.Question, a.Hint)
	}
}

func TestTimerSpecs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.Local)
	if n, _ := parseSpec("weekly sat,mon 09:00", now); n.Weekday() != time.Saturday && n.Weekday() != time.Monday {
		t.Fatalf("weekly = %v", n)
	}
	if n, _ := parseSpec("weekdays 09:00", now); n.Weekday() == time.Saturday || n.Weekday() == time.Sunday || !n.After(now) {
		t.Fatalf("weekdays = %v", n)
	}
	wt := &Timer{Spec: "weekdays 09:00", Enabled: true}
	wt.NextRun, _ = parseSpec(wt.Spec, now)
	for i := 0; i < 7; i++ {
		prev := wt.NextRun
		wt.advance(prev)
		if !wt.NextRun.After(prev) || wt.NextRun.Weekday() == time.Saturday || wt.NextRun.Weekday() == time.Sunday || wt.NextRun.Hour() != 9 {
			t.Fatalf("weekdays advance %v -> %v", prev, wt.NextRun)
		}
	}
	if _, err := parseSpec("weekly xyz 09:00", now); err == nil {
		t.Fatal("bad weekday accepted")
	}
	if n, _ := parseSpec("daily 09:00", now); n.Day() != 18 || n.Hour() != 9 {
		t.Fatalf("daily = %v", n)
	}
	if n, _ := parseSpec("every 30m", now); n.Sub(now) != 30*time.Minute {
		t.Fatalf("every = %v", n)
	}
	tm := &Timer{Spec: "in 5m", NextRun: now, Enabled: true}
	tm.advance(now)
	if tm.Enabled {
		t.Fatal("one-shot timer should disable after firing")
	}
	if _, err := parseSpec("every 10s", now); err == nil {
		t.Fatal("sub-minute intervals should be rejected")
	}
}

func TestMsgSyncPatches(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	line := func(text string) string {
		return `{"type":"user","message":{"content":"` + text + `"}}` + "\n"
	}
	os.WriteFile(p, []byte(line("one")+line("two")), 0o600)
	tr := newTranscript(p, "claude")
	tr.update()
	var ms msgSync
	first := ms.patch(tr)
	if first == nil || first.From != first.Base || len(first.Msgs) != 2 {
		t.Fatalf("first patch = %+v", first)
	}
	if ms.patch(tr) != nil {
		t.Fatal("no change should send nothing")
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line("three"))
	f.Close()
	tr.update()
	next := ms.patch(tr)
	if next == nil || next.From != 2 || len(next.Msgs) != 1 || next.Msgs[0].Text != "three" {
		t.Fatalf("append patch = %+v", next)
	}
	tr.msgs[0].Text = "changed" // a message filled in later (a tool's output)
	if p := ms.patch(tr); p == nil || p.From != 0 || len(p.Msgs) != 3 {
		t.Fatalf("change patch = %+v", p)
	}
}

func TestOpenTail(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	pad := strings.Repeat("x", 60000)
	for i := 0; b.Len() < 9<<20; i++ {
		b.WriteString(`{"type":"user","message":{"content":"m` + strings.Repeat("0", 6-len(itoa(i))) + itoa(i) + ` ` + pad + `"}}` + "\n")
	}
	os.WriteFile(p, []byte(b.String()), 0o600)
	full := newTranscript(p, "claude")
	full.update()
	tail := newTranscript(p, "claude")
	tail.openTail()
	if tail.offset != full.offset {
		t.Fatalf("tail stopped at %d, file ends at %d", tail.offset, full.offset)
	}
	fv, tv := full.view(), tail.view()
	if len(tv) < maxMessages/2 || fv[len(fv)-1].Text != tv[len(tv)-1].Text {
		t.Fatalf("tail view %d msgs, last %q", len(tv), tv[len(tv)-1].Text[:8])
	}
	for _, m := range tv {
		if !strings.HasPrefix(m.Text, "m") {
			t.Fatalf("partial line parsed: %q", m.Text[:20])
		}
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestEarlierMessagesWalkBack(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	pad := strings.Repeat("y", 3000)
	n := 0
	for ; b.Len() < 9<<20; n++ {
		b.WriteString(`{"type":"user","message":{"content":"m` + fmt.Sprintf("%06d", n) + ` ` + pad + `"}}` + "\n")
	}
	os.WriteFile(p, []byte(b.String()), 0o600)

	tr := newTranscript(p, "claude")
	tr.openTail()
	var got []string
	for _, m := range tr.view() {
		got = append(got, m.Text[:7])
	}
	cursor := tr.earlierCursor()
	// A jump back: from message 5's line, all of them down to the tail in one read; from 0, the whole log.
	line, tailAt := int64(strings.IndexByte(b.String(), '\n')+1), len(tr.view())
	if msgs, next := earlierMessages(p, "claude", 5*line, cursor, 0); next != 5*line || len(msgs) != n-tailAt-5 || msgs[0].Text[:7] != "m000005" {
		t.Fatalf("jump to m000005: %d msgs, cursor %d", len(msgs), next)
	}
	if msgs, next := earlierMessages(p, "claude", 0, cursor, 0); next != 0 || len(msgs) != n-tailAt || msgs[0].Text[:7] != "m000000" {
		t.Fatalf("jump to the top: %d msgs, cursor %d", len(msgs), next)
	}
	// Nothing before from comes back: from 1 leaves message 0 for the next page; an empty range reads nothing.
	if msgs, next := earlierMessages(p, "claude", 1, cursor, 0); next != line || msgs[0].Text[:7] != "m000001" {
		t.Fatalf("from 1: first %q, cursor %d", msgs[0].Text[:7], next)
	}
	if msgs, next := earlierMessages(p, "claude", cursor+1, cursor, 0); len(msgs) != 0 || next != cursor {
		t.Fatalf("an empty range: %d msgs, cursor %d", len(msgs), next)
	}
	for pages := 0; cursor > 0; pages++ {
		if pages > 100 {
			t.Fatal("never reached the top")
		}
		msgs, next := earlierMessages(p, "claude", 0, cursor, earlierPage)
		if len(msgs) == 0 || next >= cursor {
			t.Fatalf("page %d: %d msgs, cursor %d → %d", pages, len(msgs), cursor, next)
		}
		var page []string
		for _, m := range msgs {
			page = append(page, m.Text[:7])
		}
		got, cursor = append(page, got...), next
	}
	if len(got) != n {
		t.Fatalf("walked back %d messages, the log has %d", len(got), n)
	}
	for i, s := range got {
		if s != fmt.Sprintf("m%06d", i) {
			t.Fatalf("message %d is %q", i, s)
		}
	}
}

func TestEarlierCursorShortLog(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(p, []byte(`{"type":"user","message":{"content":"hi"}}`+"\n"), 0o600)
	tr := newTranscript(p, "claude")
	tr.openTail()
	if c := tr.earlierCursor(); c != 0 {
		t.Fatalf("a short log has nothing earlier, got cursor %d", c)
	}
}

func TestActivityLine(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		// counters without a key hint (newer Claude)
		"✻ Pondering… (42s · ↓ 1.8k tokens)\n❯ ": "Pondering…|42s · ↓ 1.8k tokens",
		// Claude being interrupted (the screenshot)
		"✻ Interrupting Claude…\n\n────────\n❯ \n────────\n  ⏵⏵ auto mode on · esc to interrupt": "Interrupting Claude…",
		// Claude thinking, with the timing parenthetical
		"● Earlier output line\n\n✶ Thinking… (12s · ↓ 1.2k tokens · esc to interrupt)\n\n╭──────╮\n│ > draft │\n╰──────╯\n  ? for shortcuts": "Thinking…|12s · ↓ 1.2k tokens",
		// Codex
		// agy (from a real screen)
		"● Explored 2 files (index.md, df-check.md) (ctrl+o to expand)\n⣻  Memory structure appears clean. Creating a note file...\n────\n> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)\n────\nesc to cancel        auto · Gemini 4 Carbon · high": "Memory structure appears clean. Creating a note file...",
		"• Working (5s • esc to interrupt)\n\n› Ask Codex to do anything\n\n  ⏎ send   ⇧⏎ newline":                            "Working|5s",
		"• Working (1m 05s • esc to interrupt) · 1 background terminal running · /ps to view · /stop to close\n\n› Ask Codex": "Working|1m 05s",
		// Claude thinking/phase word appended to counters inside parens (IMG_4807 regression)
		"✻ Osmosing... (1m 49s · ↓ 38.0k tokens · thinking)\n❯ ":               "Osmosing...|1m 49s · ↓ 38.0k tokens|thinks",
		"✶ Pondering… (12s · ↑ 420 tokens · reasoning · esc to interrupt)\n❯ ": "Pondering…|12s · ↑ 420 tokens|thinks",
		// (from real screens) it says so in more words, and what it has thought is no thinking
		"✻ Osmosing… (9s · ↓ 93 tokens · thinking with xhigh effort)\n❯ ": "Osmosing…|9s · ↓ 93 tokens|thinks",
		"✻ Osmosing… (9s · ↓ 93 tokens · thought for 2s)\n❯ ":             "Osmosing…|9s · ↓ 93 tokens · thought for 2s",
		"✻ Thinking… (9s · ctrl+t to hide thinking)\n❯ ":                  "Thinking…|9s",
		"✻ Osmosing… (thinking)\n❯ ":                                      "Osmosing… (thinking)|thinks",
		// the rule over the box has the session's name in it
		"● 读了三个文件\n\n──────────────── 排查登录（分叉） ─\n❯\u00a0\n────────────────────────────\n": "读了三个文件",
		// a parenthetical of words stays in the text
		"✻ Reading (src/main.go)\n❯ ": "Reading (src/main.go)",
	}
	for in, want := range cases {
		text, meta, thinks := activityLine(in)
		got := text
		if meta != "" {
			got += "|" + meta
		}
		if thinks {
			got += "|thinks"
		}
		if got != want {
			t.Errorf("activityLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBridgeTranscriptPiAndOmp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{home: dir, sup: &Super{dir: dir}}
	for _, kind := range []string{"pi", "omp"} {
		td := srv.bridgeTranscriptDir(kind)
		if err := os.MkdirAll(td, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := kind + "-sess-1"
		lp := filepath.Join(td, sid+".jsonl")
		lines := strings.Join([]string{
			`{"type":"user","text":"hello ` + kind + `"}`,
			`{"type":"tool","id":"t1","title":"read","status":"in_progress","input":"README.md"}`,
			`{"type":"tool","id":"t1","title":"read","status":"completed","output":"ok"}`,
			`{"type":"assistant_chunk","id":"m1","text":"hi "}`,
			`{"type":"assistant_chunk","id":"m1","text":"there"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(lp, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeACPPaneMeta(td, acpPaneMeta{PaneID: "w1:p1", SessionID: sid, Path: lp}); err != nil {
			t.Fatal(err)
		}
		gotPath, gotFmt := srv.findTranscript(kind, "id", sid, "", dir)
		if gotPath != lp || gotFmt != kind {
			t.Fatalf("%s findTranscript(id) = %q, %q", kind, gotPath, gotFmt)
		}
		gotPath2, gotFmt2 := srv.findTranscript(kind, "", "", "w1:p1", dir)
		if gotPath2 != lp || gotFmt2 != kind {
			t.Fatalf("%s findTranscript(pane) = %q, %q", kind, gotPath2, gotFmt2)
		}
		tr := newTranscript(lp, gotFmt)
		tr.update()
		msgs := tr.view()
		if len(msgs) != 3 || msgs[0].Text != "hello "+kind || msgs[1].Name != "read" || msgs[1].Output != "ok" || msgs[2].Text != "hi there" {
			t.Fatalf("%s transcript msgs = %+v", kind, msgs)
		}
	}
}

func TestUnwrapPastedContent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text unchanged", "fix the tests", "fix the tests"},
		{"other harness xml untouched", "<system-reminder>\nCodebase instructions\n</system-reminder>", "<system-reminder>\nCodebase instructions\n</system-reminder>"},
		{"command tag untouched", "<command-name>/clear</command-name>", "<command-name>/clear</command-name>"},
		{
			"real brief shape with id on both tags and outer whitespace",
			"\n\n<pasted_content id=\"25c2\">\n按 SKILL.md 阶段一修复硬伤（#t16416）。\n</pasted_content id=\"25c2\">\n",
			"按 SKILL.md 阶段一修复硬伤（#t16416）。",
		},
		{
			"queued follow shape without outer whitespace",
			"<pasted_content id=\"25c2\">\n[calico] Follow-up for this task\n\n#t16491 · 15:54\n去掉角标点。\n</pasted_content id=\"25c2\">",
			"[calico] Follow-up for this task\n\n#t16491 · 15:54\n去掉角标点。",
		},
		{"idless tags", "<pasted_content>\nhello\n</pasted_content>", "hello"},
		{
			"multiple envelopes concatenated",
			"<pasted_content id=\"1\">\nA\n</pasted_content><pasted_content id=\"2\">\nB\n</pasted_content>",
			"A\n\nB",
		},
		{"text around envelopes preserved", "before <pasted_content id=\"1\">mid</pasted_content> after", "before mid after"},
		{"unclosed envelope left intact", "<pasted_content id=\"1\">oops", "<pasted_content id=\"1\">oops"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := unwrapPastedContent(tc.in); got != tc.want {
				t.Errorf("unwrapPastedContent() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestClaudePastedContentMessages reproduces the #t16525 regression from the
// real fix-opt-click-jitter transcript: Calico's herdr delivers the first task
// brief and later `calico send` follow-ups through bracketed paste, which
// Claude Code logs wrapped in <pasted_content>. noise() used to swallow the
// whole wrapped string because it starts with "<", so the worker drawer showed
// neither the brief nor any follow-up.
func TestClaudePastedContentMessages(t *testing.T) {
	t.Parallel()

	briefBody := "按 ~/.gemini/config/skills/calico-release-upgrade/SKILL.md 的阶段一修复硬伤（#t16525）。\n\n" +
		"Local collaboration notes for worker \"fix-claude-pasted-msg\" (thread chat:main):\n" +
		"- When the task is done, report the outcome with calico report.\n" +
		"- Follow-up messages for this thread arrive as plain messages starting with `[calico]`."
	followBody := "[calico] Follow-up for this task\n\n#t16491 · 15:54\n顺手去掉角标点，只保留圆环自身变色。"
	blockBody := "用户手动多行粘贴的内容\n第二行"

	wrapUser := func(id, body string) string {
		return "\n\n<pasted_content id=\"" + id + "\">\n" + body + "\n</pasted_content id=\"" + id + "\">\n"
	}
	wrapQueued := func(id, body string) string {
		return "<pasted_content id=\"" + id + "\">\n" + body + "\n</pasted_content id=\"" + id + "\">"
	}

	records := []any{
		// Harness XML that must still be filtered by noise().
		map[string]any{"type": "user", "message": map[string]any{"content": "<command-name>/clear</command-name>"}},
		map[string]any{"type": "user", "message": map[string]any{"content": "<system-reminder>\nCodebase and user instructions\n</system-reminder>"}},
		// First Calico task brief: user message with a plain string content.
		map[string]any{"type": "user", "message": map[string]any{"content": wrapUser("9035", briefBody)}},
		map[string]any{"type": "assistant", "message": map[string]any{"id": "m1", "content": []any{
			map[string]any{"type": "text", "text": "收到任务，开始修复。"},
		}}},
		// Mid-turn calico send follow-up: queued_command attachment, string prompt.
		map[string]any{"type": "attachment", "attachment": map[string]any{
			"type":   "queued_command",
			"origin": map[string]any{"kind": "human"},
			"prompt": wrapQueued("25c2", followBody),
		}},
		// Manually pasted multi-line text as content blocks.
		map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "text", "text": wrapQueued("7", blockBody)},
		}}},
		// Same queued follow-up shape but with block-form prompt.
		map[string]any{"type": "attachment", "attachment": map[string]any{
			"type":   "queued_command",
			"origin": map[string]any{"kind": "human"},
			"prompt": []any{map[string]any{"type": "text", "text": wrapQueued("8", "block 形式的追发")}},
		}},
	}

	lines := make([]string, 0, len(records))
	for _, r := range records {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	msgs := parse(t, "claude", strings.Join(lines, "\n")+"\n")

	var users []*Message
	for _, m := range msgs {
		if m.Kind == "user" {
			users = append(users, m)
		}
	}
	if len(users) != 4 {
		t.Fatalf("user messages = %d (%+v), want 4: brief, string follow-up, block paste, block queued follow-up", len(users), users)
	}

	want := []string{
		strings.TrimSpace(briefBody),
		strings.TrimSpace(followBody),
		blockBody,
		"block 形式的追发",
	}
	for i, w := range want {
		if users[i].Text != w {
			t.Errorf("user[%d].Text = %q, want %q", i, users[i].Text, w)
		}
		if strings.Contains(users[i].Text, "<pasted_content") || strings.HasPrefix(strings.TrimSpace(users[i].Text), "<") {
			t.Errorf("user[%d].Text still carries harness wrapper/tag: %q", i, users[i].Text)
		}
	}

	// The brief keeps its Calico collaboration footer for the frontend envelope
	// parser to fold into the "任务指令" card; only the paste tags are stripped.
	if !strings.Contains(users[0].Text, "#t16525") || !strings.Contains(users[0].Text, `Local collaboration notes for worker "fix-claude-pasted-msg"`) {
		t.Errorf("brief body lost its task/footer content: %q", users[0].Text)
	}
	if !strings.HasPrefix(users[1].Text, "[calico] Follow-up for this task") || !strings.Contains(users[1].Text, "#t16491 · 15:54") {
		t.Errorf("follow-up body not restored correctly: %q", users[1].Text)
	}

	// The assistant turn between brief and follow-up must survive in order.
	if len(msgs) != 5 || msgs[1].Kind != "assistant" || msgs[1].Text != "收到任务，开始修复。" {
		t.Fatalf("full message order = %+v, want user(brief), assistant, user(follow), user(block), user(block-queued)", msgs)
	}
}

func TestChunkHasPlanMarkerCaseInsensitiveAndZeroAlloc(t *testing.T) {
	// Not parallel: verifies zero allocations with testing.AllocsPerRun.
	cases := []struct {
		name string
		in   []byte
		want bool
	}{
		{name: "nil", in: nil, want: false},
		{name: "empty", in: []byte{}, want: false},
		{name: "shorter_than_min_marker", in: []byte("todowrit"), want: false},
		{name: "update_steps_lower", in: []byte(`{"name":"update_steps"}`), want: true},
		{name: "update_steps_upper", in: []byte(`{"name":"UPDATE_STEPS"}`), want: true},
		{name: "update_steps_mixed", in: []byte(`prefix UpDaTe_StEpS`), want: true},
		{name: "todowrite_camel", in: []byte(`{"name":"TodoWrite"}`), want: true},
		{name: "todowrite_upper_at_end", in: []byte(`xxxTODOWRITE`), want: true},
		{name: "todo_write_mixed", in: []byte(`ToDo_WrItE`), want: true},
		{name: "update_plan_mixed_at_end", in: []byte(`abcUpdate_Plan`), want: true},
		{name: "false_prefix_before_hit_u", in: []byte(`uupdate_steps`), want: true},
		{name: "false_prefix_before_hit_t", in: []byte(`ttodowrite`), want: true},
		{name: "update_followed_by_todowrite", in: []byte(`update_todowrite`), want: true},
		{name: "utf8_surrounding_hit", in: []byte("步骤记录：TodoWrite完成"), want: true},
		{name: "near_miss_update_step", in: []byte(`{"name":"update_step"}`), want: false},
		{name: "near_miss_update_pla", in: []byte(`{"name":"update_pla"}`), want: false},
		{name: "near_miss_todo_double_underscore", in: []byte(`{"name":"todo__write"}`), want: false},
		{name: "near_miss_del_not_underscore_update", in: []byte("update\x7fsteps"), want: false},
		{name: "near_miss_del_not_underscore_todo", in: []byte("todo\x7fwrite"), want: false},
		{name: "plain_json_miss", in: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"running tests and updating code"}]}}`), want: false},
	}

	for _, tc := range cases {
		if got := chunkHasPlanMarker(tc.in); got != tc.want {
			t.Errorf("chunkHasPlanMarker(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Verify 0 heap allocations per call on realistic 512 KiB chunks (miss & tail hit).
	missBuf := bytes.Repeat([]byte(`{"type":"assistant","text":"regular tool output"}`+"\n"), (512<<10)/50)
	hitBuf := append(append([]byte(nil), missBuf...), []byte(`{"name":"ToDo_WrItE"}`)...)

	if chunkHasPlanMarker(missBuf) {
		t.Fatal("expected 512 KiB non-plan chunk to return false")
	}
	if !chunkHasPlanMarker(hitBuf) {
		t.Fatal("expected 512 KiB tail-hit chunk to return true")
	}

	if allocs := testing.AllocsPerRun(20, func() {
		if chunkHasPlanMarker(missBuf) {
			t.Fatal("unexpected hit")
		}
	}); allocs != 0 {
		t.Fatalf("chunkHasPlanMarker(miss 512 KiB) allocs = %.1f, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		if !chunkHasPlanMarker(hitBuf) {
			t.Fatal("unexpected miss")
		}
	}); allocs != 0 {
		t.Fatalf("chunkHasPlanMarker(hit 512 KiB) allocs = %.1f, want 0", allocs)
	}
}

func TestTranscriptTodoProgressIncrementalAppendAndNoHeadRescan(t *testing.T) {
	t.Parallel()

	claudePlanLine := func(id, s1Status, s2Status, s2Title string) string {
		return fmt.Sprintf(
			`{"type":"assistant","timestamp":"2026-12-06T01:00:00Z","message":{"id":%q,"role":"assistant","content":[{"type":"tool_use","id":"tu-%s","name":"TodoWrite","input":{"todos":[{"content":"Step A","status":%q},{"content":%q,"status":%q}]}}]}}`+"\n",
			id, id, s1Status, s2Title, s2Status,
		)
	}
	padLine := `{"type":"assistant","timestamp":"2026-12-06T01:00:01Z","message":{"id":"pad","role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 32<<10) + `"}]}}` + "\n"

	t.Run("pure_append_reuses_cache_without_rescanning_head_and_truncation_rescans", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "claude-incr.jsonl")

		planHeadOrig := claudePlanLine("p1", "completed", "in_progress", "OrigTask")
		planHeadMut := claudePlanLine("p1", "completed", "in_progress", "HeadEdit")
		if len(planHeadOrig) != len(planHeadMut) {
			t.Fatalf("test invariant violated: head plan lengths differ (%d vs %d)", len(planHeadOrig), len(planHeadMut))
		}

		// Write >1.2 MiB file so head is well outside any incremental tail window.
		var sb strings.Builder
		sb.WriteString(planHeadOrig)
		for i := 0; i < 40; i++ {
			sb.WriteString(padLine)
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		// 1. Initial cold scan reads head plan and caches watermark.
		got := transcriptTodoProgress(path, "claude")
		if got == nil || got.Done != 1 || got.Total != 2 || got.Step != 2 || got.Current != "OrigTask" {
			t.Fatalf("initial = %+v, want OrigTask (1/2)", got)
		}

		// 2. Mutate the head in place (same byte length) AND append a non-plan line.
		// Incremental scan must only read the appended tail, reuse cached OrigTask,
		// and NEVER re-scan byte 0 (otherwise it would see HeadEdit).
		f, err := os.OpenFile(path, os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte(planHeadMut), 0); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if _, err := f.Seek(0, 2); err != nil {
			f.Close()
			t.Fatal(err)
		}
		nonPlanTail := `{"type":"assistant","timestamp":"2026-12-06T01:02:00Z","message":{"id":"tail1","role":"assistant","content":[{"type":"text","text":"still working"}]}}` + "\n"
		if _, err := f.WriteString(nonPlanTail); err != nil {
			f.Close()
			t.Fatal(err)
		}
		fiAfterAppend, err := f.Stat()
		if err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()

		gotAfterNoPlanAppend := transcriptTodoProgress(path, "claude")
		if gotAfterNoPlanAppend == nil || gotAfterNoPlanAppend.Current != "OrigTask" {
			t.Fatalf("pure append without new plan = %+v, want cached OrigTask (head must not be re-scanned)", gotAfterNoPlanAppend)
		}

		// Verify cache watermark advanced to the new file size.
		todoCache.Lock()
		ent := todoCache.m[path]
		todoCache.Unlock()
		if ent.size != fiAfterAppend.Size() {
			t.Fatalf("cache watermark size = %d, want %d", ent.size, fiAfterAppend.Size())
		}

		// 3. Append a new plan split across two writes (incomplete trailing line then finish).
		planNew := claudePlanLine("p2", "completed", "completed", "ShipFix!")
		half := len(planNew) / 2

		f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(planNew[:half]); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()

		gotMidLine := transcriptTodoProgress(path, "claude")
		if gotMidLine == nil || gotMidLine.Current != "OrigTask" {
			t.Fatalf("mid-line partial append = %+v, want cached OrigTask until line completes", gotMidLine)
		}

		f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(planNew[half:]); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()

		gotNewPlan := transcriptTodoProgress(path, "claude")
		if gotNewPlan == nil || gotNewPlan.Done != 2 || gotNewPlan.Total != 2 || gotNewPlan.Step != 2 || gotNewPlan.Current != "" {
			t.Fatalf("after completing appended plan = %+v, want done=2 total=2 step=2 current=\"\"", gotNewPlan)
		}

		// 4. Truncate the file shorter than cached watermark -> must fall back to full scan
		// and discover the edited head plan (HeadEdit).
		truncSize := int64(len(planHeadMut) + len(padLine)*10)
		if err := os.Truncate(path, truncSize); err != nil {
			t.Fatal(err)
		}
		gotAfterTrunc := transcriptTodoProgress(path, "claude")
		if gotAfterTrunc == nil || gotAfterTrunc.Done != 1 || gotAfterTrunc.Total != 2 || gotAfterTrunc.Current != "HeadEdit" {
			t.Fatalf("after truncation = %+v, want full-scan HeadEdit (1/2)", gotAfterTrunc)
		}

		// 5. Same-size rewrite with different mtime must fall back to full scan.
		if err := os.WriteFile(path, []byte(planHeadOrig+strings.Repeat(padLine, 10)), 0o600); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(5 * time.Second)
		if err := os.Chtimes(path, future, future); err != nil {
			t.Fatal(err)
		}
		gotSameSize := transcriptTodoProgress(path, "claude")
		if gotSameSize == nil || gotSameSize.Current != "OrigTask" {
			t.Fatalf("same-size mtime change = %+v, want full-scan OrigTask", gotSameSize)
		}

		// 5b. Format change must fall back to full scan even when the file grows.
		f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","created_at":"2026-12-06T01:05:00Z","content":"plain agy note"}` + "\n")
		f.Close()
		if gotFormatChange := transcriptTodoProgress(path, "agy"); gotFormatChange != nil {
			t.Fatalf("format change claude->agy = %+v, want nil (must not reuse claude cache)", gotFormatChange)
		}
		// Switching back to claude must full-scan and recover OrigTask from the head.
		if gotBackToClaude := transcriptTodoProgress(path, "claude"); gotBackToClaude == nil || gotBackToClaude.Current != "OrigTask" {
			t.Fatalf("format change agy->claude = %+v, want full-scan OrigTask", gotBackToClaude)
		}

		// 6. Truncating to 0 bytes must evict cached todo so a subsequent larger rewrite
		// without plans never resurrects stale todo progress.
		if err := os.Truncate(path, 0); err != nil {
			t.Fatal(err)
		}
		if gotEmpty := transcriptTodoProgress(path, "claude"); gotEmpty != nil {
			t.Fatalf("empty file = %+v, want nil", gotEmpty)
		}
		if err := os.WriteFile(path, []byte(strings.Repeat(padLine, 15)), 0o600); err != nil {
			t.Fatal(err)
		}
		if gotRewritten := transcriptTodoProgress(path, "claude"); gotRewritten != nil {
			t.Fatalf("rewritten larger file after zero-truncate = %+v, want nil", gotRewritten)
		}
	})

	t.Run("nil_cached_todo_skips_head_rescan_on_pure_append_and_detects_new_plan", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "claude-nil-cache.jsonl")

		planInjected := claudePlanLine("p0", "completed", "in_progress", "Injected")
		headPlaceholder := `{"type":"assistant","timestamp":"2026-12-06T01:00:00Z","message":{"id":"h0","role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("h", len(planInjected)-140) + `"}]}}` + "\n"
		// Ensure exact same byte length for in-place head replacement.
		diff := len(planInjected) - len(headPlaceholder)
		if diff > 0 {
			headPlaceholder = strings.TrimSuffix(headPlaceholder, `"}]}}`+"\n") + strings.Repeat("h", diff) + `"}]}}` + "\n"
		} else if diff < 0 {
			t.Fatalf("unexpected headPlaceholder longer than planInjected by %d", -diff)
		}

		var sb strings.Builder
		sb.WriteString(headPlaceholder)
		for i := 0; i < 40; i++ {
			sb.WriteString(padLine)
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		if got := transcriptTodoProgress(path, "claude"); got != nil {
			t.Fatalf("initial no-plan log = %+v, want nil", got)
		}

		// Overwrite head with a valid plan AND append a non-plan line at tail.
		f, err := os.OpenFile(path, os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte(planInjected), 0); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if _, err := f.Seek(0, 2); err != nil {
			f.Close()
			t.Fatal(err)
		}
		_, _ = f.WriteString(`{"type":"assistant","timestamp":"2026-12-06T01:03:00Z","message":{"id":"t2","role":"assistant","content":[{"type":"text","text":"noise"}]}}` + "\n")
		f.Close()

		if got := transcriptTodoProgress(path, "claude"); got != nil {
			t.Fatalf("pure append on nil-cached log = %+v, want nil (must not re-scan head)", got)
		}

		// Appending a real plan at the tail must immediately be picked up.
		f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(claudePlanLine("p3", "in_progress", "pending", "TailStep"))
		f.Close()

		got := transcriptTodoProgress(path, "claude")
		if got == nil || got.Done != 0 || got.Total != 2 || got.Step != 1 || got.Current != "Step A" {
			t.Fatalf("tail plan append = %+v, want done=0 total=2 step=1 current=Step A", got)
		}
	})
}

func TestTranscriptTodoProgressACPCrossBoundaryOverlap(t *testing.T) {
	t.Parallel()

	acpChunkLine := func(id string, payloadBytes int) string {
		return fmt.Sprintf(`{"type":"assistant_chunk","id":%q,"ts":1700000000000,"text":%q}`+"\n", id, strings.Repeat("a", payloadBytes))
	}

	t.Run("incremental_append_looks_back_64KiB_for_acp_tool_call_header", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "acp-incr-overlap.jsonl")

		var sb strings.Builder
		// Leading ~120 KiB prefix so start-of-file is well outside the 64 KiB lookback.
		for i := 0; i < 30; i++ {
			sb.WriteString(acpChunkLine(fmt.Sprintf("pre-%d", i), 4000))
		}
		// ACP tool start line declares title="update_steps" without input yet.
		sb.WriteString(`{"type":"tool","id":"plan-incr","ts":1700000001000,"title":"update_steps","status":"running"}` + "\n")
		// ~40 KiB of intermediate chunks before the cached watermark (within 64 KiB overlap).
		for i := 0; i < 10; i++ {
			sb.WriteString(acpChunkLine(fmt.Sprintf("mid-%d", i), 4000))
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		// Cold scan sees no completed plan input yet and caches watermark.
		if got := transcriptTodoProgress(path, "acp"); got != nil {
			t.Fatalf("before completion line = %+v, want nil", got)
		}

		// Append completion line that references id="plan-incr" with input, WITHOUT repeating "update_steps".
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString(`{"type":"tool","id":"plan-incr","ts":1700000002000,"status":"completed","input":"[{\"title\":\"Inspect\",\"status\":\"done\"},{\"title\":\"Patch\",\"status\":\"in_progress\"},{\"title\":\"Test\",\"status\":\"pending\"}]"}` + "\n")
		f.Close()
		if err != nil {
			t.Fatal(err)
		}

		got := transcriptTodoProgress(path, "acp")
		if got == nil || got.Done != 1 || got.Total != 3 || got.Step != 2 || got.Current != "Patch" {
			t.Fatalf("acp incremental overlap = %+v, want done=1 total=3 step=2 current=Patch", got)
		}
	})

	t.Run("cross_512KiB_chunk_boundary_overlap_for_acp_and_doubao", func(t *testing.T) {
		t.Parallel()
		for _, format := range []string{"acp", "doubao"} {
			format := format
			t.Run(format, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), format+"-chunk-overlap.jsonl")

				var sb strings.Builder
				// Prefix (~100 KiB) so the tool start isn't at offset 0.
				for i := 0; i < 25; i++ {
					sb.WriteString(acpChunkLine(fmt.Sprintf("p-%d", i), 4000))
				}
				// Tool start line (~16 KiB before the 512 KiB chunk split).
				sb.WriteString(`{"type":"tool","id":"plan-split","ts":1700000001000,"title":"update_steps","status":"running"}` + "\n")
				// ~32 KiB between start and completion so the 512 KiB chunk boundary
				// falls strictly between them.
				for i := 0; i < 8; i++ {
					sb.WriteString(acpChunkLine(fmt.Sprintf("gap-%d", i), 4000))
				}
				// Tool completion line WITHOUT repeating title="update_steps".
				sb.WriteString(`{"type":"tool","id":"plan-split","ts":1700000002000,"status":"completed","input":"[{\"title\":\"Alpha\",\"status\":\"done\"},{\"title\":\"Beta\",\"status\":\"done\"},{\"title\":\"Gamma\",\"status\":\"in_progress\"}]"}` + "\n")
				// ~496 KiB trailing chunks so completion lands near the start of Chunk 1
				// ([size-512KiB, size)) while the start line sits in Chunk 2.
				for i := 0; i < 124; i++ {
					sb.WriteString(acpChunkLine(fmt.Sprintf("tail-%d", i), 4000))
				}
				if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
					t.Fatal(err)
				}

				got := transcriptTodoProgress(path, format)
				if got == nil || got.Done != 2 || got.Total != 3 || got.Step != 3 || got.Current != "Gamma" {
					t.Fatalf("%s cross-512KiB-chunk scan = %+v, want done=2 total=3 step=3 current=Gamma", format, got)
				}

				// Appending >512 KiB with a new split plan across chunks must also work on incremental scan.
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				var delta strings.Builder
				delta.WriteString(`{"type":"tool","id":"plan-split-2","ts":1700000003000,"title":"update_steps","status":"running"}` + "\n")
				for i := 0; i < 8; i++ {
					delta.WriteString(acpChunkLine(fmt.Sprintf("gap2-%d", i), 4000))
				}
				delta.WriteString(`{"type":"tool","id":"plan-split-2","ts":1700000004000,"status":"completed","input":"[{\"title\":\"Alpha\",\"status\":\"done\"},{\"title\":\"Beta\",\"status\":\"done\"},{\"title\":\"Gamma\",\"status\":\"done\"}]"}` + "\n")
				for i := 0; i < 124; i++ {
					delta.WriteString(acpChunkLine(fmt.Sprintf("tail2-%d", i), 4000))
				}
				_, err = f.WriteString(delta.String())
				f.Close()
				if err != nil {
					t.Fatal(err)
				}

				got2 := transcriptTodoProgress(path, format)
				if got2 == nil || got2.Done != 3 || got2.Total != 3 || got2.Step != 3 || got2.Current != "" {
					t.Fatalf("%s incremental cross-512KiB-chunk scan = %+v, want done=3 total=3 step=3 current=\"\"", format, got2)
				}
			})
		}
	})
}
