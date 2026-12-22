package calico

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// My messages waiting in Claude Code's queue, line by line as it logs them (2.1.354).
func TestClaudeQueuedMessages(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	op := func(op, text string) string {
		m := map[string]any{"type": "queue-operation", "operation": op, "timestamp": "2026-12-22T05:14:33.443Z"}
		if text != "" {
			m["content"] = text
		}
		return string(jsonNoEscape(m))
	}
	user := func(text string) string {
		return string(jsonNoEscape(map[string]any{"type": "user", "timestamp": "2026-12-22T05:15:00Z", "message": map[string]any{"role": "user", "content": text}}))
	}
	taken := func(text string) string {
		return string(jsonNoEscape(map[string]any{"type": "attachment", "timestamp": "2026-12-22T05:15:00Z",
			"attachment": map[string]any{"type": "queued_command", "prompt": text, "commandMode": "prompt", "origin": map[string]any{"kind": "human"}}}))
	}
	notice := `<task-notification><task-id>b1</task-id><status>completed</status></task-notification>`
	writeFile(t, p, user("go")+"\n")
	tr := newTranscript(p, "claude")
	tr.update()
	var ms msgSync
	if first := ms.patch(tr); first.Queued != nil {
		t.Fatalf("nothing queued: %+v", *first.Queued)
	}
	step := func(name string, lines []string, want ...string) {
		t.Helper()
		appendLines(t, p, lines...)
		tr.update()
		got := []string{}
		for _, q := range tr.queued {
			got = append(got, q.Text)
		}
		if a, b := string(jsonNoEscape(got)), string(jsonNoEscape(append([]string{}, want...))); a != b {
			t.Fatalf("%s: queued %s, want %s", name, a, b)
		}
	}
	step("enqueued", []string{op("enqueue", "one"), op("enqueue", notice), op("enqueue", "/compact"),
		op("enqueue", `<pasted_content id="2563">two</pasted_content id="2563">`)}, "one", "two")
	patch := ms.patch(tr)
	if patch == nil || patch.Queued == nil || len(*patch.Queued) != 2 || len(patch.Msgs) != 0 {
		t.Fatalf("a queue change alone is a patch: %+v", patch)
	}
	if ms.patch(tr) != nil {
		t.Fatal("an unchanged queue is none")
	}
	step("taken mid-turn", []string{op("remove", "one"), taken("one")}, "two")
	step("a notice delivered takes none", []string{op("dequeue", ""), user(notice)}, "two")
	step("interrupted", []string{user("[Request interrupted by user]")}, "two")
	step("delivered as the next turn", []string{op("dequeue", ""), user("two")})
	b, _ := json.Marshal(ms.patch(tr))
	var sent struct{ Queued *[]queuedMsg }
	if json.Unmarshal(b, &sent); sent.Queued == nil || len(*sent.Queued) != 0 {
		t.Fatalf("an emptied queue is told: %s", b)
	}
	step("withdrawn into the input box", []string{op("enqueue", "a"), op("enqueue", "b"), op("popAll", "a"), op("popAll", "b")})
	if got := fmt.Sprint(tr.popped); !strings.Contains(got, "{a ") || !strings.Contains(got, "{b ") {
		t.Fatalf("withdrawn: %s", got)
	}
	tr.popped = nil
	step("an image alone", []string{op("enqueue", "[Image #1]"), op("enqueue", "after")}, "", "after")
	step("taken", []string{op("remove", "[Image #1]"), op("remove", "after")})
	step("an image whose words read like a tag", []string{op("enqueue", "[Image #2] <div> why")}, "<div> why")
	step("taken", []string{op("remove", "[Image #2] <div> why")})
	step("a slash command withdrawn", []string{op("enqueue", "/compact"), op("popAll", "/compact")})
	if len(tr.popped) != 1 || tr.popped[0].Text != "/compact" {
		t.Fatalf("withdrawn: %+v", tr.popped)
	}
	step("a later one delivered: the earlier is gone", []string{op("enqueue", "a"), op("enqueue", "b"), op("enqueue", "c"), user("b")}, "c")
	step("a schedule's prompt", []string{op("enqueue", "tick"), op("dequeue", ""),
		string(jsonNoEscape(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"content": "tick"}}))}, "c")
	step("an ended run's leftover goes with the next turn", []string{op("enqueue", "lost"), user("something else")})
}
