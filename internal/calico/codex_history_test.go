package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	cxP = "aaaaaaaa-0000-4000-8000-000000000001"
	cxC = "aaaaaaaa-0000-4000-8000-000000000002"
	cxG = "aaaaaaaa-0000-4000-8000-000000000003"
)

// cxRollout writes id's rollout under home's sessions directory: its path and
// where each line starts, then its size.
func cxRollout(t *testing.T, home, id string, lines ...string) (string, []int64) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "12", "18")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	var offs []int64
	for _, l := range lines {
		offs = append(offs, int64(b.Len()))
		b.WriteString(l + "\n")
	}
	offs = append(offs, int64(b.Len()))
	p := filepath.Join(dir, "rollout-2026-12-18T00-00-00-"+id+".jsonl")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, offs
}

// cxMeta is a session_meta; with base, a paginated fork's taking base's
// history up to endByte / endOrd.
func cxMeta(id, from, base string, endOrd, endByte int64) string {
	p := map[string]any{"id": id, "cwd": "/w"}
	if from != "" {
		p["forked_from_id"] = from
	}
	if base != "" {
		p["history_mode"] = "paginated"
		p["history_base"] = map[string]any{"thread_id": base, "end_ordinal_exclusive": endOrd, "end_byte_offset": endByte}
	}
	b, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": p})
	return string(b)
}

const cxSettings = `{"type":"event_msg","payload":{"type":"thread_settings_applied"}}`

// cxTurn is a whole turn: started, context, question, reply, complete.
func cxTurn(turn, q, a string) []string {
	msg := func(role, text string) string {
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": "input_text", "text": text}}}})
		return string(b)
	}
	ev := func(typ string) string {
		return `{"type":"event_msg","payload":{"type":"` + typ + `","turn_id":"` + turn + `"}}`
	}
	return []string{ev("task_started"), `{"type":"turn_context","payload":{"turn_id":"` + turn + `","cwd":"/w"}}`, msg("user", q), msg("assistant", a), ev("task_complete")}
}

func cxLines(first string, rest ...[]string) []string {
	return append([]string{first}, slices.Concat(rest...)...)
}

func TestTranscriptRevalidation(t *testing.T) {
	s, home := historyServer(t)
	p, _ := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), cxToolTurn(1))...)
	read := func(tag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/transcript?kind=codex&session="+cxP+"&grouped=1", nil)
		req.Header.Set("If-None-Match", tag)
		rec := httptest.NewRecorder()
		s.getTranscript(rec, req)
		return rec
	}
	first := read("")
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("first page: %d %v", first.Code, first.Header())
	}
	if same := read("W/" + tag); same.Code != http.StatusNotModified || same.Body.Len() != 0 {
		t.Fatalf("unchanged page: %d, %d bytes", same.Code, same.Body.Len())
	}
	appendLines(t, p, cxTurn("t2", "another question", "new reply")...)
	if next := read(tag); next.Code != http.StatusOK || next.Header().Get("ETag") == tag || !strings.Contains(next.Body.String(), "new reply") {
		t.Fatalf("changed page: %d %s", next.Code, next.Body)
	}
}

// cxForkUsers reads a fork's whole history as forking does: its questions.
func cxForkUsers(path string) ([]string, error) {
	tr, err := forkEachLine(path, "codex", func(int64, []byte, []*Message, *transcript) bool { return true })
	if err != nil {
		return nil, err
	}
	return cxUsers(tr.msgs), nil
}

func cxUsers(msgs []*Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Kind == "user" {
			out = append(out, m.Text)
		}
	}
	return out
}

// A fork Codex 0.178 makes without copying (only its session_meta and its own
// lines) shows the history it continues: read from the end and paged up on
// demand, its offsets the parent's own, with the parent's later turns left
// out; live appends read the fork's own log only.
func TestCodexPaginatedForkReadsItsBaseOnDemand(t *testing.T) {
	home := t.TempDir()
	filler := strings.Repeat("x", 8<<10)
	var turns [][]string
	for i := range 200 {
		turns = append(turns, cxTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("q%d", i), fmt.Sprintf("a%d %s", i, filler)))
	}
	parent, po := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), turns...)...)
	const cut = 1 + 150*5 // the fork keeps the first 150 turns
	child, co := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, cxP, cut, po[cut]), []string{cxSettings}, cxTurn("t200", "child q", "child a"))...)

	if qs, err := cxForkUsers(child); err != nil || len(qs) != 151 {
		t.Fatalf("questions in the fork: %d %v, want 151", len(qs), err)
	}

	tr := newTranscript(child, "codex")
	tr.openTail()
	view := tr.view()
	if tr.began <= 0 || tr.began >= po[cut] || view[len(view)-1].Text != "child a" {
		t.Fatalf("tail began at %d (base ends %d), last %q", tr.began, po[cut], view[len(view)-1].Text)
	}
	q149 := 1 + 149*5 + 2
	if i := slices.IndexFunc(view, func(m *Message) bool { return m.Text == "q149" }); i < 0 || view[i].at != po[q149] || view[i].TurnID != fmt.Sprintf("turn-%d", po[q149]) {
		t.Fatalf("an inherited question must keep the parent's offset %d: %+v", po[q149], view)
	}
	if i := slices.IndexFunc(view, func(m *Message) bool { return m.Text == "child q" }); i < 0 || view[i].at != po[cut]+co[4] {
		t.Fatalf("the fork's own question sits after its base")
	}

	msgs := slices.Clone(view)
	for cursor, pages := tr.earlierCursor(), 0; cursor != 0; pages++ {
		if pages > 20 {
			t.Fatal("paging up does not end")
		}
		var page []*Message
		page, cursor = earlierMessages(child, "codex", 0, cursor, earlierPage)
		msgs = append(page, msgs...)
	}
	want := []string{}
	for i := range 150 {
		want = append(want, fmt.Sprintf("q%d", i))
	}
	if got := cxUsers(msgs); !slices.Equal(got, append(want, "child q")) {
		t.Fatalf("paged history: %v", got)
	}
	// A jump back to an inherited question: all of it from that line down to the view, in one read.
	q3 := po[1+3*5+2]
	if page, cursor := earlierMessages(child, "codex", q3, tr.earlierCursor(), 0); cursor != q3 || !slices.Equal(append(cxUsers(page), cxUsers(view)...), append(want[3:], "child q")) {
		t.Fatalf("jump to q3: cursor %d (want %d), %v", cursor, q3, cxUsers(page))
	}

	// The base is never read again once the view is past it.
	if err := os.Rename(parent, parent+".gone"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(child, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(strings.Join(cxTurn("t201", "child q2", "child a2"), "\n") + "\n")
	f.Close()
	fi, _ := os.Stat(child)
	if !tr.update() || tr.msgs[len(tr.msgs)-1].Text != "child a2" || tr.offset != po[cut]+fi.Size() {
		t.Fatalf("live append: offset %d, want %d", tr.offset, po[cut]+fi.Size())
	}
}

// A fork of a fork, taken from its own lines (end_byte_offset of its own
// rollout, ordinals counting the whole history) or from what it inherited
// (the base names the thread holding the cut), and the native turns a fork
// at a point keeps.
func TestCodexPaginatedForkChainsAndChecks(t *testing.T) {
	home := t.TempDir()
	_, po := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), cxTurn("t1", "q1", "a1"), cxTurn("t2", "q2", "a2"), cxTurn("t3", "q3", "a3"))...)
	child, co := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, cxP, 11, po[11]), []string{cxSettings}, cxTurn("t4", "q4", "a4"))...)
	grand, _ := cxRollout(t, home, cxG, cxLines(cxMeta(cxG, cxC, cxC, 11+7, co[7]), cxTurn("t5", "q5", "a5"))...)

	tr := newTranscript(grand, "codex")
	tr.update()
	q4 := slices.IndexFunc(tr.msgs, func(m *Message) bool { return m.Text == "q4" })
	if got := cxUsers(tr.msgs); !slices.Equal(got, []string{"q1", "q2", "q4", "q5"}) || q4 < 0 || tr.msgs[q4].at != po[11]+co[4] {
		t.Fatalf("grandchild reads %v", got)
	}
	if qs, err := cxForkUsers(grand); err != nil || len(qs) != 4 {
		t.Fatalf("grandchild questions %v %v", qs, err)
	}

	// Native turn ids carry over: before an inherited question the last turn kept is the parent's.
	before, err := codexForkPoint(child, po[8], true, "q2")
	if err != nil || before.turn != "t2" || before.tail != "t1" {
		t.Fatalf("before an inherited question: %+v %v", before, err)
	}
	after, err := codexForkPoint(child, po[11]+co[4], false, "a4")
	if err != nil || after.turn != "t4" || after.tail != "t4" {
		t.Fatalf("after the fork's own reply: %+v %v", after, err)
	}
}

// Verify the immediate source and the last retained turn. Even if verification
// fails, the caller needs the new ID to recover the same branch.
func TestForkCodexThreadConfirmsNatively(t *testing.T) {
	const made = "aaaaaaaa-0000-4000-8000-000000000100"
	prev, had := binCache.Load("codex")
	binCache.Store("codex", writeExecutable(t, t.TempDir(), "codex", `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) echo '{"id":1,"result":{}}' ;;
    *'"tools.update_plan.enabled"'*) exit 1 ;;
    *'"id":2'*) echo '{"id":2,"result":{"thread":{"id":"`+made+`"}}}' ;;
  esac
done
`))
	t.Cleanup(func() {
		if had {
			binCache.Store("codex", prev)
		} else {
			binCache.Delete("codex")
		}
	})
	var from, last string
	var listed map[string]any
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/fork":
			if cfg, _ := p["config"].(map[string]any); cfg["tools.update_plan.enabled"] != true || p["beforeTurnId"] != "t2" {
				t.Errorf("native fork params %v", p)
			}
			return map[string]any{"thread": map[string]any{"id": made, "forkedFromId": from}}
		case "thread/turns/list":
			listed = p
			if last == "" {
				return map[string]any{"data": []any{}}
			}
			return map[string]any{"data": []any{map[string]any{"id": last}}}
		}
		return map[string]any{}
	})
	s := newBindingRig(t).s
	s.home, s.native.ctx = t.TempDir(), t.Context()
	src, pt := &forkSrc{session: cxC, cwd: "/w"}, forkPoint{turn: "t2", tail: "t1"}
	for _, c := range []struct {
		name, from, last string
		ok               bool
	}{
		{"from the source, ending on the kept turn", cxC, "t1", true},
		{"no source named", "", "t1", true},
		{"from another thread", cxP, "t1", false},
		{"cut after the next turn began", cxC, "t2", false},
		{"no turns", cxC, "", false},
	} {
		mu.Lock()
		from, last = c.from, c.last
		mu.Unlock()
		if id, err := s.forkCodexThread(context.Background(), src, pt, true); id != made || (err == nil) != c.ok || (!c.ok && !errors.Is(err, errForkMade)) {
			t.Errorf("%s: %s %v", c.name, id, err)
		}
	}
	mu.Lock()
	if listed["threadId"] != made || listed["limit"] != float64(1) || listed["itemsView"] != "notLoaded" {
		t.Errorf("turns asked with %v", listed)
	}
	mu.Unlock()

	t.Setenv("CODEX_HOME", t.TempDir()) // The stdio stub returns a thread ID but no turn data.
	if id, err := s.forkCodexThread(context.Background(), src, pt, true); id != made || err == nil {
		t.Fatalf("no daemon: %s %v", id, err)
	}
}

// A base that cannot be read as the fork took it is refused for forking, never
// read short; a view shows a notice, then the fork's own lines.
func TestCodexPaginatedForkRefusesABrokenBase(t *testing.T) {
	home := t.TempDir()
	_, po := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), cxTurn("t1", "q1", "a1"), cxTurn("t2", "q2", "a2"))...)
	const other, loop = "aaaaaaaa-0000-4000-8000-0000000000aa", "aaaaaaaa-0000-4000-8000-0000000000bb"
	cxRollout(t, home, other, cxMeta(cxP, "", "", 0, 0)) // filed as other, but names the parent
	_, lo := cxRollout(t, home, loop, cxMeta(loop, cxC, cxC, 1, 1))
	for _, c := range []struct {
		name, base     string
		endOrd, endOff int64
	}{
		{"missing", "aaaaaaaa-0000-4000-8000-0000000000ff", 6, po[6]},
		{"not the thread it is filed as", other, 1, 1},
		{"shorter than when forked", cxP, 6, po[11] + 10},
		{"cut inside a line", cxP, 6, po[6] - 1},
		{"cut inside its session_meta", cxP, 1, 5},
		{"a loop", loop, 2, lo[1]},
	} {
		child, co := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, c.base, c.endOrd, c.endOff), cxTurn("t3", "q3", "a3"))...)
		if _, err := codexHistoryBase(child); !errors.Is(err, errForkBroken) {
			t.Errorf("%s: %v", c.name, err)
		}
		if _, err := codexForkPoint(child, co[3], true, "q3"); !errors.Is(err, errForkBroken) {
			t.Errorf("%s: fork point %v", c.name, err)
		}
		tr := newTranscript(child, "codex")
		ok := tr.update() && len(tr.msgs) > 0 && strings.HasPrefix(tr.msgs[0].Text, "⚠ 继承的历史记录不可用")
		if q3 := slices.IndexFunc(tr.msgs, func(m *Message) bool { return m.Text == "q3" }); !ok || q3 < 0 || tr.msgs[q3].at != co[3] || !slices.Equal(cxUsers(tr.msgs), []string{"q3"}) {
			t.Errorf("%s: view %+v", c.name, tr.msgs)
		}
	}

	// Bytes and ordinals that disagree: the offsets mean something else.
	child, _ := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, cxP, 7, po[6]), cxTurn("t3", "q3", "a3"))...)
	if _, err := cxForkUsers(child); !errors.Is(err, errForkBroken) {
		t.Fatalf("ordinals off by one: %v", err)
	}

	// A session_meta still being written: nothing yet, then the whole history.
	meta := cxMeta(cxC, cxP, cxP, 6, po[6])
	if err := os.WriteFile(child, []byte(meta[:20]), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := newTranscript(child, "codex")
	if tr.update() || len(tr.msgs) > 0 {
		t.Fatal("a half-written session_meta reads as nothing yet")
	}
	os.WriteFile(child, []byte(meta+"\n"), 0o600)
	if !tr.update() || !slices.Equal(cxUsers(tr.msgs), []string{"q1"}) {
		t.Fatalf("then its base: %v", cxUsers(tr.msgs))
	}
}
