package calico

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What Claude Code writes shows line by line as the chat's last message, its batches in their order whatever order
// they come in, till the log brings the message, which then takes its place; what the log never brings goes.
func TestClaudeWritingShowsTillLogged(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s-1.jsonl")
	appendLines(t, p, clUser("go"), clSay("m1", "looking"), clCall("a"), clResult("a", "ok"))
	var ws claudeWritings
	now := time.Now()
	batch := func(id string, i int, delta string) {
		ws.told(claudeRequest{Pane: "w1:p1", Event: "MessageDisplay", Session: "s-1", Message: id, Index: i, Delta: delta}, now)
	}
	tr := newTranscript(p, "claude")
	tr.openView()
	var ms msgSync
	show := func() *msgPatch {
		tr.update()
		tr.setWriting(ws.of("w1:p1", p, true, now))
		return ms.patch(tr)
	}
	tail := func() string {
		v := tr.turnView(true)
		return shownKinds(v[1:]) + "|" + v[len(v)-1].Text
	}
	show()
	news := ws.next()
	batch("u1", 1, "- two\n")
	select {
	case <-news:
	default:
		t.Fatal("a batch wakes the chats that wait")
	}
	if show(); tail() != "interim tool@tool:a|" {
		t.Fatalf("nothing till the first batch is in: %s", tail())
	}
	batch("u1", 0, "one\n\n")
	if show(); tail() != "interim tool@tool:a |one\n\n- two" {
		t.Fatalf("both, in order: %q", tail())
	}
	batch("u1", 2, "- three\n")
	if d := show(); d == nil || d.AppendText != "\n- three" {
		t.Fatalf("a line more is an append: %+v", d)
	}
	batch("u1", 4, "- five")
	if d := show(); d != nil {
		t.Fatalf("a line lost before it: %+v", d)
	}
	appendLines(t, p, clSay("m2", "one\n\n- two\n- three\n- four\n- five"))
	if d := show(); d == nil || len(d.Msgs) != 1 || d.From != 3 || !strings.HasSuffix(d.Msgs[0].Text, "- five") || d.Msgs[0].Status != "" {
		t.Fatalf("the log's own in its place: %+v", d)
	}
	if d := show(); d != nil {
		t.Fatalf("once: %+v", d)
	}

	// Its next message; a late batch of the one before is none of it. Another session's, or one past waiting for, shows nowhere.
	batch("u2", 0, "next\n")
	batch("u1", 5, "late\n")
	if show(); !strings.HasSuffix(tail(), "|next") {
		t.Fatalf("the next message: %q", tail())
	}
	if text, _ := ws.of("w1:p1", filepath.Join(filepath.Dir(p), "s-2.jsonl"), true, now); text != "" {
		t.Fatalf("another session shows %q", text)
	}
	for _, c := range []struct {
		working bool
		after   time.Duration
		want    string
	}{{false, writingWait, "next\n"}, {false, writingWait + 1, ""}, {true, writingHold, "next\n"}, {true, writingHold + 1, ""}} {
		if text, _ := ws.of("w1:p1", p, c.working, now.Add(c.after)); text != c.want {
			t.Fatalf("working %v, %v on: %q", c.working, c.after, text)
		}
	}
	// Stopped, the log has what was written and says so in a message of mine.
	stopped := newTranscript(filepath.Join(t.TempDir(), "s-1.jsonl"), "claude")
	appendLines(t, stopped.path, clUser("go"), clSay("m1", "next\nand ha"), strings.Replace(clUser("stop"), `{`, `{"timestamp":"`+now.Add(time.Second).UTC().Format(time.RFC3339Nano)+`",`, 1))
	stopped.openView()
	if stopped.setWriting(ws.of("w1:p1", stopped.path, false, now)) {
		t.Fatalf("shown again under it: %+v", stopped.writing)
	}
	// An attempt that failed never gets there: the log goes on to a step without it.
	failed := newTranscript(filepath.Join(t.TempDir(), "s-1.jsonl"), "claude")
	appendLines(t, failed.path, clUser("go"), strings.Replace(clCall("b"), `{`, `{"timestamp":"`+now.Add(time.Second).UTC().Format(time.RFC3339Nano)+`",`, 1))
	failed.openView()
	if failed.setWriting(ws.of("w1:p1", failed.path, true, now)) {
		t.Fatalf("shown under the step after it: %+v", failed.writing)
	}
	ws.told(claudeRequest{Pane: "w1:p1", Event: "UserPromptSubmit"}, now)
	if show(); tail() != "interim tool@tool:a |one\n\n- two\n- three\n- four\n- five" {
		t.Fatalf("my next message ends it: %q", tail())
	}
}

// A command's row has the agent's own words for it, the command itself beside them; a compaction how large the
// context was, and that no one was there.
func TestClaudeCommandLabelAndCompaction(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p, clUser("go"), claudeToolUse("a", "Bash", `{"command":"go test ./...","description":"Run the tests"}`), clResult("a", "ok"),
		`{"type":"system","subtype":"compact_boundary","content":"Conversation compacted","compactMetadata":{"trigger":"auto","preTokens":265078}}`,
		clUser("This session is being continued from a previous conversation that ran out of context. The summary is below."))
	tr := newTranscript(p, "claude")
	tr.openView()
	var ms msgSync
	v := ms.patch(tr).Msgs
	if len(v) != 3 || v[1].Label != "Run the tests" || v[1].Summary != "go test ./..." {
		t.Fatalf("the command: %+v", v[1])
	}
	if m := buildToolMessage("run_command", json.RawMessage(`{"CommandLine":"\"ls -la\"","toolSummary":"\"List files\""}`)); m.Label != "List files" || m.Input != "ls -la" {
		t.Fatalf("agy's: %+v", m)
	}
	if v[2].Kind != "compaction" || v[2].PreTokens != 265078 || v[2].Idle {
		t.Fatalf("the compaction: %+v", v[2])
	}
	appendLines(t, p, `{"type":"system","subtype":"informational","tag":"compacted_while_away","content":"Compacted while idle, before the prompt cache expired"}`)
	tr.update()
	if d := ms.patch(tr); d == nil || len(d.Msgs) != 1 || !d.Msgs[0].Idle {
		t.Fatalf("told after it that no one was there: %+v", d)
	}
}
