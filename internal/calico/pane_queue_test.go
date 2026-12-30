package calico

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testRule = "\n────────────────────\n"

// The screens as Claude Code 2.1.354 and Codex 0.179.0 draw them.
func TestSendNowKeys(t *testing.T) {
	t.Parallel()
	offer := "• Messages to be submitted after next tool call (press esc to interrupt and send immediately)\n"
	for _, c := range []struct{ name, kind, screen, want string }{
		{"claude", "claude", "❯ hi\n  ⎿ \u00a0Queued · ctrl+enter to send now\n✽ Coalescing… (10s)" + testRule + "❯\u00a0" + testRule, "[ctrl+enter]"},
		{"claude, two chords", "claude", "❯ hi\n  ⎿  Queued · ctrl+x ctrl+s to send now\n✽ Coalescing… (10s)\n  ⎿ \u00a0Tip: x" + testRule + "❯\u00a0" + testRule, "[ctrl+x ctrl+s]"},
		{"claude, a named session", "claude", "❯ hi\n  ⎿ \u00a0Queued · ctrl+enter to send now\n✽ Coalescing… (10s)\n──────── 它的名字 ─\n❯\u00a0" + testRule, "[ctrl+enter]"},
		{"claude, none waiting", "claude", "✽ Coalescing… (10s)" + testRule + "❯\u00a0" + testRule, "[]"},
		{"claude, quoted", "claude", "❯ hi\n  ⎿  Queued · ctrl+enter to send now" + testRule + "❯ x" + testRule + "⏺ That is its screen.\n✽ Coalescing…" + testRule + "❯ " + testRule, "[]"},
		{"codex", "codex", "• Working (17s • esc to interrupt)\n\n" + offer + "  ↳ one\n    two\n" + testRule + "› " + testRule, "[esc]"},
		{"codex, narrow, one queued too", "codex", "• Working (17s • esc to interrupt)\n• Messages to be submitted after next tool call (press\n  esc to interrupt and send immediately)\n  ↳ one\n\n• Queued follow-up inputs\n  ↳ two\n" + testRule + "› " + testRule, "[esc]"},
		{"codex, none waiting", "codex", "• Working (17s • esc to interrupt)\n" + testRule, "[]"},
		{"codex, quoted above its status", "codex", offer + "  ↳ one\n" + testRule + "› " + testRule + "\n• Working (17s • esc to interrupt)\n" + testRule + "› " + testRule, "[]"},
		{"codex, only its own queue", "codex", "• Queued follow-up inputs\n  ↳ two\n" + testRule, "[]"},
		{"another agent", "agy", offer + "  ↳ one\n" + testRule, "[]"},
	} {
		if got := fmt.Sprint(sendNowKeys(c.kind, c.screen)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// Taking a queued message back: the queue comes into the input box, is emptied out of it, and the others go again in
// order, in the page's words; whatever stops it short leaves no message without a place.
func TestWithdrawQueued(t *testing.T) {
	r := newPaneRig(t)
	wait := withdrawWait
	withdrawWait = 200 * time.Millisecond
	t.Cleanup(func() { withdrawWait = wait })
	p := filepath.Join(r.h.srv.claudeConfigDir(), "projects", "x", paneRigNative+".jsonl")
	op := func(op, text string, at int) string {
		return string(jsonNoEscape(map[string]any{"type": "queue-operation", "operation": op, "content": text, "timestamp": fmt.Sprintf("2026-12-22T05:14:%02d.000Z", at)}))
	}
	at := func(sec int) int64 { return parseTimestampMs(fmt.Sprintf("2026-12-22T05:14:%02d.000Z", sec)) }
	box := func(s string) string { return testRule + "❯\u00a0" + s + testRule }
	empty := "❯ hi\n  ⎿  Queued · ctrl+enter to send now" + box("")
	const image = "[Image #1] look\n附件："
	reset := func(up string) {
		writeFile(t, p, strings.Join([]string{`{"type":"user","message":{"content":"go"}}`, op("enqueue", "one", 1), op("enqueue", "two", 2), op("enqueue", image, 3)}, "\n")+"\n")
		r.mu.Lock()
		defer r.mu.Unlock()
		r.promptErr, r.screen = nil, empty
		r.onKeys = func(keys string) {
			switch {
			case keys == "[up]" && (up == "all" || up == "unseen"):
				appendLines(t, p, op("popAll", "one", 9), op("popAll", "two", 9), op("popAll", image, 9))
				r.screen = box("one\n  two\n  look")
			case keys == "[up]" && up == "taken":
				appendLines(t, p, op("remove", "one", 9), op("remove", "two", 9), op("remove", image, 9))
				r.screen = box("an older message")
			case keys == "[up]" && up == "half":
				appendLines(t, p, op("popAll", "one", 9))
				r.screen = box("one\n  two\n  look")
			case strings.Contains(keys, "ctrl+u") && up == "unseen":
				r.screen = "nothing like a box"
			case strings.Contains(keys, "ctrl+u"):
				r.screen = box("")
			}
		}
	}
	words := map[string]any{fmt.Sprint(at(3)): "look\n\n附件：\n/tmp/a.png"}
	do := func(text string, sec int, words map[string]any) (int, map[string]any, []string) {
		t.Helper()
		n := len(r.sentNow())
		code, body := postSessionCommand(r.h, "withdraw", r.mine, map[string]any{"at": at(sec), "text": text, "words": words})
		return code, body, slices.DeleteFunc(r.sentNow()[n:], func(s string) bool { return strings.Contains(s, "ctrl+u") })
	}
	kept := func() int { l, _ := os.ReadDir(filepath.Join(calicoDir(), "withdrawn")); return len(l) }
	base := kept()

	reset("all")
	code, body, sent := do("two", 2, words)
	if want := []string{"keys w1:p1 [up]", "prompt w1:p1 one", "prompt w1:p1 look\n\n附件：\n/tmp/a.png"}; code != 200 || body["taken"] != false || !slices.Equal(sent, want) {
		t.Fatalf("withdraw: %d %v %q", code, body, sent)
	}
	if kept() != base {
		t.Fatal("its copy goes once the others are sent")
	}

	// Again on the same log: the first one's lines are in it, and what they took back stays back.
	appendLines(t, p, op("enqueue", "one", 11), op("enqueue", "three", 12))
	r.mu.Lock()
	r.screen = empty
	r.onKeys = func(keys string) {
		if keys == "[up]" {
			appendLines(t, p, op("popAll", "one", 13), op("popAll", "three", 13))
			r.screen = box("one\n  three")
		} else if strings.Contains(keys, "ctrl+u") {
			r.screen = box("")
		}
	}
	r.mu.Unlock()
	if code, body, sent = do("three", 12, nil); code != 200 || !slices.Equal(sent, []string{"keys w1:p1 [up]", "prompt w1:p1 one"}) {
		t.Fatalf("a second withdrawal: %d %v %q", code, body, sent)
	}

	reset("all")
	if code, body, sent = do("two", 2, map[string]any{fmt.Sprint(at(3)): "look"}); code != 409 || body["code"] != "queued_image" || len(sent) > 0 {
		t.Fatalf("words without its image: %d %v %q", code, body, sent)
	}
	if code, body, sent = do("two", 2, nil); code != 409 || body["code"] != "queued_image" || len(sent) > 0 {
		t.Fatalf("an image nobody has: %d %v %q", code, body, sent)
	}
	if code, body, sent = do("gone", 2, words); code != 409 || body["code"] != "not_queued" || len(sent) > 0 {
		t.Fatalf("not queued: %d %v %q", code, body, sent)
	}
	r.mu.Lock()
	r.screen = strings.TrimSuffix(empty, box("")) + box("half a thought")
	r.mu.Unlock()
	if code, body, sent = do("two", 2, words); code != 409 || body["code"] != "input_pending" || len(sent) > 0 {
		t.Fatalf("text in the terminal: %d %v %q", code, body, sent)
	}

	reset("taken")
	if code, body, sent = do("two", 2, words); code != 200 || body["taken"] != true || !slices.Equal(sent, []string{"keys w1:p1 [up]", "keys w1:p1 [down]"}) {
		t.Fatalf("taken meanwhile: %d %v %q", code, body, sent)
	}
	for _, up := range []string{"", "half"} { // the log tells of none, or not all: the terminal is left as it is
		reset(up)
		n := len(r.sentNow())
		if code, body, _ = do("two", 2, words); code != 409 || body["code"] != "not_withdrawn" || len(r.sentNow()) != n+1 {
			t.Fatalf("unclear (%q): %d %v %q", up, code, body, r.sentNow()[n:])
		}
	}
	reset("all")
	r.mu.Lock()
	r.screen = box("")
	r.mu.Unlock()
	if code, body, sent = do("two", 2, words); code != 409 || body["code"] != "not_queued" || len(sent) > 0 {
		t.Fatalf("its screen shows no queue: %d %v %q", code, body, sent)
	}
	settle := clearInputSettle
	clearInputSettle = time.Millisecond
	reset("unseen")
	code, body, sent = do("two", 2, words)
	clearInputSettle = settle
	if l, _ := body["unsent"].([]any); code != 200 || len(l) != 2 || len(sent) != 1 {
		t.Fatalf("a box not seen empty takes nothing: %d %v %q", code, body, sent)
	}
	base = kept()

	reset("all")
	r.mu.Lock()
	r.promptErr = &HerdrError{Code: "agent_blocked", Message: "asks"}
	r.mu.Unlock()
	code, body, _ = do("two", 2, words)
	if l, _ := body["unsent"].([]any); code != 200 || len(l) != 2 || body["warning"] == nil {
		t.Fatalf("the others not sent: %d %v", code, body)
	}
	if kept() != base+1 {
		t.Fatal("a copy of what was not sent stays")
	}
}
