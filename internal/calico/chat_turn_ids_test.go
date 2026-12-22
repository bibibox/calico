package calico

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A turn longer than the tail a chat opens with: what the tail and every page before it show of the
// turn carries the turn's own id (its user line's offset), as a read from the top gives it; what comes
// before the log's first user line is turn-head, never mistaken for a user line at offset 0.
func TestTurnIDsWhereverAReadBegins(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"before any ask"}]}}` + "\n")
	ask := int64(b.Len())
	b.WriteString(`{"type":"user","message":{"content":"a long turn"}}` + "\n")
	out := strings.Repeat("o", 5000)
	for i := 0; b.Len() < 6<<20; i++ {
		id := fmt.Sprintf("t%05d", i)
		b.WriteString(claudeToolUse(id, "Bash", `{"command":"echo `+id+`"}`) + "\n")
		b.WriteString(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"` + out + `"}]}}` + "\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("turn-%d", ask)

	full := newTranscript(p, "claude")
	full.limit = ask + 1 // the head and the ask only
	full.update()
	if full.msgs[0].TurnID != headTurnID || full.msgs[1].TurnID != want {
		t.Fatalf("from the top: %q then %q, want %q then %q", full.msgs[0].TurnID, full.msgs[1].TurnID, headTurnID, want)
	}

	tail := newTranscript(p, "claude")
	tail.openView()
	view := tail.view()
	if tail.began <= ask { // past the log's one user line: no user in what it reads
		t.Fatalf("the tail should begin past the ask: began %d, ask at %d", tail.began, ask)
	}
	for _, m := range view {
		if m.TurnID != want {
			t.Fatalf("tail message at %d filed under %q, want %q", m.at, m.TurnID, want)
		}
	}
	page, _ := earlierMessages(p, "claude", 0, tail.earlierCursor(), earlierPage)
	if len(page) == 0 {
		t.Fatal("no page before the tail")
	}
	for _, m := range page {
		if m.TurnID != want {
			t.Fatalf("page message at %d filed under %q, want %q", m.at, m.TurnID, want)
		}
	}
	// What the tail reads on, before a user line of its own, stays in that turn.
	appendLines(t, p, claudeToolUse("late", "Bash", `{"command":"echo late"}`))
	tail.update()
	if last := tail.msgs[len(tail.msgs)-1]; last.TurnID != want {
		t.Fatalf("appended call filed under %q", last.TurnID)
	}
}

// A step with no id of its own gets the same one whichever read sees it; every tool call has a
// category of the hub's.
func TestStepIDsAndCategoriesAreTheHubs(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"user","message":{"content":"go"}}` + "\n")
	pad := strings.Repeat("x", 3000)
	for i := 0; i < 400; i++ {
		b.WriteString(`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"step ` + fmt.Sprint(i) + ` ` + pad + `"}]}}` + "\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	full := newTranscript(p, "claude")
	full.limit = 1 << 40
	full.update()
	byAt := map[int64]string{}
	for _, m := range full.msgs {
		byAt[m.at] = m.StepID
	}
	tail := newTranscript(p, "claude")
	tail.openView()
	page, _ := earlierMessages(p, "claude", 0, tail.earlierCursor(), earlierPage)
	for _, m := range append(page, tail.view()...) {
		if m.Kind == "thought" && byAt[m.at] != m.StepID {
			t.Fatalf("thought at %d: %q from the top, %q from a later start", m.at, byAt[m.at], m.StepID)
		}
	}

	q := filepath.Join(t.TempDir(), "c.jsonl")
	appendLines(t, q, `{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("a", "TodoWrite", `{"todos":[]}`),
		claudeToolUse("b", "frobnicate", `{}`),
		claudeToolUse("c", "send_message", `{"to":"x"}`),
		claudeToolUse("d", "Bash", `{"command":"ls"}`))
	tr := newTranscript(q, "claude")
	tr.update()
	got := []string{}
	for _, m := range tr.msgs {
		if m.Kind == "tool" {
			got = append(got, m.Name+"="+m.Category)
		}
	}
	if strings.Join(got, ",") != "TodoWrite=plan,frobnicate=other,send_message=subagent,Bash=command" {
		t.Fatalf("categories %v", got)
	}

	// An ACP call is named after it is added: its category follows the name it gets, and one its kind
	// gave stays when a later update brings no kind.
	a := filepath.Join(t.TempDir(), "acp.jsonl")
	appendLines(t, a,
		`{"type":"tool","id":"t1","title":"继续处理任务中","status":"in_progress"}`,
		`{"type":"tool","id":"t1","title":"send_message","status":"completed"}`,
		`{"type":"tool","id":"t2","title":"x","kind":"read","status":"in_progress"}`,
		`{"type":"tool","id":"t2","title":"x","status":"completed"}`)
	at := newTranscript(a, "acp")
	at.update()
	got = got[:0]
	for _, m := range at.msgs {
		got = append(got, m.Name+"="+m.Category)
	}
	if strings.Join(got, ",") != "send_message=subagent,x=read" {
		t.Fatalf("ACP categories %v", got)
	}
}

// The turn a read is in at a point, read back: a user line starting exactly where a chunk starts is
// found; an ACP message that became a retry prompt as its chunks came in still moved the turn on, as
// a read from the top has it.
func TestTurnBeforeEdges(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"user","message":{"content":"first"}}` + "\n")
	pad := strings.Repeat("x", 1000)
	for b.Len() < 1<<20 {
		b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"` + pad + `"}]}}` + "\n")
	}
	ask := int64(b.Len())
	b.WriteString(`{"type":"user","message":{"content":"second"}}` + "\n")
	for b.Len() < 6<<20 {
		b.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"` + pad + `"}]}}` + "\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("turn-%d", ask)
	if got := newTranscript(p, "claude").turnBefore(ask + 4<<20); got != want {
		t.Fatalf("user line at a chunk's start: %q, want %q", got, want)
	}

	a := filepath.Join(t.TempDir(), "acp.jsonl")
	var c strings.Builder
	c.WriteString(`{"type":"user","id":"u1","text":"go"}` + "\n")
	c.WriteString(`{"type":"assistant","id":"a0","text":"ok"}` + "\n")
	c.WriteString(`{"type":"user","id":"r","text":"[calico] retrying after a temporary"}` + "\n")
	c.WriteString(`{"type":"user","id":"r","text":" model interruption — please continue your previous task from where you left off."}` + "\n")
	for i := 0; c.Len() < 2<<20; i++ {
		fmt.Fprintf(&c, `{"type":"assistant","id":"a%d","text":"%s"}`+"\n", i+1, strings.Repeat("y", 3000))
	}
	if err := os.WriteFile(a, []byte(c.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	full := newTranscript(a, "acp")
	full.limit = 1 << 40
	full.update()
	ids := map[int64]string{}
	for _, m := range full.msgs {
		ids[m.at] = m.TurnID
	}
	tail := newTranscript(a, "acp")
	tail.openView()
	if v := tail.view(); tail.began <= 0 || v[0].TurnID != ids[v[0].at] {
		t.Fatalf("ACP tail head %q, a read from the top %q", v[0].TurnID, ids[v[0].at])
	}
}

// A cursor store is read whole each time: its tail keeps the ids of a read from the top, a head before
// any user message of its included, never the turn after it.
func TestCursorStoreTailKeepsItsIDs(t *testing.T) {
	now := time.Now().UnixMilli()
	msgs := []map[string]any{{"role": "user", "content": []map[string]any{{"type": "text", "text": "<html>a pasted page, no user_query</html>"}}}}
	for i := 0; i < 70; i++ {
		msgs = append(msgs, map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": fmt.Sprintf("step %d", i)}}})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\nsecond\n</user_query>"}}})
	for i := 0; i < 10; i++ {
		msgs = append(msgs, map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": fmt.Sprintf("after %d", i)}}})
	}
	store := writeTestCursorStore(t, filepath.Join(t.TempDir(), "chat"), "44444444-4444-4444-4444-444444444444", "Head", now-5000, now, msgs, false)
	full, ok := readCursorStoreTranscript(store)
	if !ok {
		t.Fatal("read the store")
	}
	ids := map[int64]string{}
	for _, m := range full.msgs {
		ids[m.at] = m.TurnID
	}
	tr := newTranscript(store, "cursor-store")
	tr.openView()
	for _, m := range tr.msgs {
		if m.TurnID != ids[m.at] {
			t.Fatalf("%s at %d: %q, a whole read %q", m.Kind, m.at, m.TurnID, ids[m.at])
		}
	}
}
