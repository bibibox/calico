package calico

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func clUser(s string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": s}})
	return string(b)
}

func clSay(id, s string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []map[string]any{{"type": "text", "text": s}}}})
	return string(b)
}

func clThink(id, s string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []map[string]any{{"type": "thinking", "thinking": s}}}})
	return string(b)
}

func clResult(id, out string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": id, "content": out}}}})
	return string(b)
}

func clCall(id string) string { return claudeToolUse(id, "Bash", `{"command":"echo `+id+`"}`) }

// The short first page and regular pages use the same offsets as a full read.
func TestGroupedHistoryTail(t *testing.T) {
	s, home := historyServer(t)
	var turns [][]string
	for i := range 39 {
		turns = append(turns, cxTurn(fmt.Sprint(i), fmt.Sprint("q", i), "ok"))
	}
	turns = append(turns, cxToolTurn(39)) // one extra message: the short page falls mid-turn
	cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), turns...)...)
	get := func(q string) ([]Message, int64) {
		t.Helper()
		var page struct {
			Messages []Message
			Earlier  int64
		}
		rec := historyGet(s.getTranscript, cxP, "&grouped=1"+q)
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 {
			t.Fatalf("page %q: %d, %v", q, rec.Code, err)
		}
		return page.Messages, page.Earlier
	}
	tail, cursor := get("&tail=1")
	if len(tail) != turnTailMsgs+1 || cursor == 0 || tail[0].Text != "q34" {
		t.Fatalf("tail: %d messages, cursor %d", len(tail), cursor)
	}
	prev, earlier := get(fmt.Sprintf("&tail=1&before=%d", cursor))
	if len(prev) != turnPageMsgs || earlier == 0 || prev[len(prev)-2].Text != "q33" {
		t.Fatalf("previous page: %d messages, cursor %d", len(prev), earlier)
	}
	jump, earlier := get("&tail=1&from=0")
	if len(jump) != 81 || earlier != 0 {
		t.Fatalf("jump: %d messages, cursor %d", len(jump), earlier)
	}
}

// A client that can continue a split turn asks for just the last part.
// A client with only whole-turn cursors must still get the entire turn.
func TestGroupedHistoryLongTail(t *testing.T) {
	s, home := historyServer(t)
	turn := cxTurn("a", "question", "first")
	lines := cxLines(cxMeta(cxP, "", "", 0, 0), turn[:4])
	for i := range maxTailTurnMessages + 8 {
		lines = append(lines, cxTurn("a", "", fmt.Sprint(i))[3])
	}
	path, _ := cxRollout(t, home, cxP, append(lines, turn[4])...)
	get := func(extra string) groupedPage {
		t.Helper()
		rec := historyGet(s.getTranscript, cxP, "&grouped=1&tail=1"+extra)
		var p groupedPage
		if err := json.Unmarshal(rec.Body.Bytes(), &p); rec.Code != 200 || err != nil {
			t.Fatalf("tail: %d %v", rec.Code, err)
		}
		return p
	}
	old, tail := get(""), get("&window=tail")
	if len(old.Messages) != maxTailTurnMessages+10 || old.Earlier != 0 || old.Continued ||
		len(tail.Messages) != 10 || !tail.Continued || tail.Earlier == 0 || tail.Log != old.Log {
		t.Fatalf("whole turn %d, last part %d at %d", len(old.Messages), len(tail.Messages), tail.Earlier)
	}
	prev := get(fmt.Sprintf("&window=1&before=%d&log=%s", tail.Earlier, tail.Log))
	if len(prev.Messages) != turnPageMsgs || prev.Messages[turnPageMsgs-1].Text != "237" || tail.Messages[0].Text != "238" {
		t.Fatal("parts do not meet")
	}
	appendLines(t, path, cxTurn("b", "next", "yes")...)
	if p := get("&window=tail"); p.Continued || p.Earlier == 0 || len(p.Messages) != 2 || p.Messages[0].Text != "next" {
		t.Fatal("the short tail included a much larger previous turn")
	}
}

// turnLines reads a chat's messages as the turns they show, a line each: a run of work is one line
// however it came, its steps or the stand-in a collapsed read sends, with what it did.
func turnLines(msgs []*Message) []string {
	var out []string
	for i, m := range msgs {
		if m.Block != "" {
			if i > 0 && msgs[i-1].Block == m.Block {
				continue
			}
			var w workSummary
			if m.Work != nil {
				w = *m.Work
				w.From, w.To = 0, 0
			}
			out = append(out, fmt.Sprintf("run %s %s %+v", m.TurnID, m.Block, w))
			continue
		}
		out = append(out, fmt.Sprintf("%s %s %s %s %q first=%v repeats=%d at=%d", m.Kind, m.TurnID, m.Phase, m.ErrKind, m.Text, m.First, m.Repeats, m.at))
	}
	return out
}

// The same log read live, paged back from the chat's tail, and read again as a finished conversation:
// turn by turn the same turns, runs, replies, errors, retries and compactions under the same ids, a
// collapsed run's steps read back as the live chat had them. Covers a message sent again before an
// answer, the same text as a turn of its own once answered, a turn longer than a page, pages cut in
// multi-byte text, an output logged after the next message of mine, and the turn ids a fork cuts at.
func TestLiveAndReopenedReadTheSameTurns(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	retry := "[calico] retrying after a temporary model interruption — please continue your previous task from where you left off."
	appendLines(t, p,
		clUser("fix it"), clThink("m1", "hmm"), clSay("m1b", "looking first"), clCall("a1"), clResult("a1", "ok"), clSay("m2", "done 1"),
		clUser("again"), clUser("again"), clCall("b1"), clResult("b1", "ok"), clSay("m3", "done 2"),
		clUser("again"), clSay("m4", "answered again"),
		clUser("long"))
	out := strings.Repeat("汉字🚀", 700) // ~8 KB a line, cut mid-rune by the pages' windows
	for i := 0; i < 150; i++ {
		id := fmt.Sprintf("l%03d", i)
		appendLines(t, p, clCall(id), clResult(id, out))
	}
	appendLines(t, p, clSay("m7", "long done"),
		clUser("修复 🚀 多字节"), clCall("c1"), clResult("c1", "ok"), clSay("m5", "API Error: 529 overloaded"), clUser(retry), clCall("c2"), clResult("c2", "ok"), clSay("m6", "fixed"),
		clUser("late"), clCall("z1"),
		clUser("next"), clResult("z1", "late output"),
		clUser("This session is being continued from a previous conversation that ran out of context. The summary is below."),
		clSay("m8", "after compaction"))
	for i := 0; i < 25; i++ {
		appendLines(t, p, clUser(fmt.Sprintf("filler %d", i)), clSay(fmt.Sprintf("f%d", i), "ok"))
	}

	// Live: the tail a chat opens with, then pages back to the top.
	tr := newTranscript(p, "claude")
	tr.openView()
	if tr.began == 0 {
		t.Fatal("the tail should begin mid-log")
	}
	var ms msgSync
	first := ms.patch(tr)
	live := first.Msgs
	if live[0].Kind != "user" || live[0].Text != "修复 🚀 多字节" {
		t.Fatalf("the tail starts at a turn: %s %q", live[0].Kind, live[0].Text)
	}
	pages := 0
	for cur := first.Earlier; cur > 0; pages++ {
		if pages > 5 {
			t.Fatal("paging back does not end")
		}
		page, next := earlierMessages(p, "claude", 0, cur, earlierPage)
		if len(page) == 0 || page[0].Kind != "user" {
			t.Fatalf("a page of whole turns: %s", shownKinds(page))
		}
		if pages == 0 && (page[0].Text != "long" || len(page) != 152) {
			t.Fatalf("the long turn, longer than a page, comes whole: %q, %d messages", page[0].Text, len(page))
		}
		live, cur = append(page, live...), next
	}

	// Ended: the same tail and pages as plain messages.
	ended := tr.turnView(false)
	for cur := tr.earlierCursor(); cur > 0; {
		var page []*Message
		page, cur = earlierMessages(p, "claude", 0, cur, earlierPage)
		ended = append(page, ended...)
	}
	// The one difference: the live last reply, which the agent did not call final, is not final yet.
	last, endedLast := *live[len(live)-1], ended[len(ended)-1]
	if last.Kind != "assistant" || last.Text != "ok" || last.Block != "" || last.Phase != "" || endedLast.Phase != "final" {
		t.Fatalf("the last reply: live %q %q, ended %q", last.Text, last.Phase, endedLast.Phase)
	}
	last.Phase = "final"
	live[len(live)-1] = &last
	lj, _ := json.Marshal(live)
	ej, _ := json.Marshal(ended)
	if string(lj) != string(ej) {
		t.Fatal("a finished live chat and its plain read differ")
	}

	// Reopened: the finished conversation's grouped pages, its runs collapsed.
	rd := overviewReaderOf(p, "claude")
	hist, earlier, _ := rd.page(0, 0, turnPageMsgs)
	for earlier > 0 {
		var page []*Message
		page, earlier, _ = rd.page(0, earlier, turnPageMsgs)
		hist = append(page, hist...)
	}
	lt, ht := turnLines(live), turnLines(hist)
	if strings.Join(lt, "\n") != strings.Join(ht, "\n") {
		t.Fatalf("live and reopened turns differ:\nlive:\n%s\nreopened:\n%s", strings.Join(lt, "\n"), strings.Join(ht, "\n"))
	}
	runs := map[string][]*Message{}
	for _, m := range live {
		if m.Block != "" {
			runs[m.Block] = append(runs[m.Block], m)
		}
	}
	for _, w := range hist {
		if w.Kind != "work" {
			continue
		}
		steps := workSteps(p, "claude", w.Work.From, w.Work.To, w.Block)
		sj, _ := json.Marshal(steps)
		rj, _ := json.Marshal(runs[w.Block])
		if string(sj) != string(rj) {
			t.Fatalf("run %s read back:\n%s\nlive:\n%s", w.Block, sj, rj)
		}
	}

	byText := map[string][]*Message{}
	for _, m := range live {
		if !utf8.ValidString(m.Text) || !utf8.ValidString(m.Output) {
			t.Fatalf("%s at %d cut mid-rune", m.Kind, m.at)
		}
		if m.Kind == "user" {
			byText[m.Text] = append(byText[m.Text], m)
			if at, ok := forkTurnOffset(m.TurnID); !ok || at != m.at {
				t.Fatalf("%q under %q: a fork there cuts at %d", m.Text, m.TurnID, at)
			}
		}
		if m.StepID == "tool:z1" && (m.Status != "done" || m.Output != "late output") {
			t.Fatalf("an output logged after the next message: %+v", m)
		}
	}
	if a := byText["again"]; len(a) != 2 || a[0].Repeats != 1 || a[1].Repeats != 0 {
		t.Fatalf("sent again unanswered folds; the same text once answered is a turn of its own: %d", len(a))
	}
	if !byText["fix it"][0].First || byText["again"][0].First {
		t.Fatal("only the log's first message of mine is marked")
	}
	if got := shownKinds(live[len(live)-61:][:10]); !strings.HasPrefix(got, "user tool@tool:c1 error:rate-limit retry tool@tool:c2 final user tool@tool:z1 user compaction") {
		t.Fatalf("error, retry, compaction: %s", got)
	}
}

// A live chat's patches: before the first reply only my message; a step still going stays as the log
// has it and its run has no summary yet; an output updates its step alone; the reply sums the run up;
// my message sent again folds in place; as the view moves on, what was sent keeps its place.
func TestLiveTurnViewPatches(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p, clUser("go"))
	tr := newTranscript(p, "claude")
	tr.openView()
	var ms msgSync
	client := map[int]*Message{}
	apply := func(step string) *msgPatch {
		t.Helper()
		tr.update()
		pt := ms.patch(tr)
		if pt == nil {
			t.Fatalf("%s: no patch", step)
		}
		for i, m := range pt.Msgs {
			client[pt.From+i] = m
		}
		want := tr.turnView(true)
		for i, m := range want {
			wj, _ := json.Marshal(m)
			cj, _ := json.Marshal(client[pt.Base+i])
			if string(wj) != string(cj) {
				t.Fatalf("%s: at %d the chat has %s, the view %s", step, pt.Base+i, cj, wj)
			}
		}
		return pt
	}

	if pt := apply("first"); len(pt.Msgs) != 1 || !pt.Msgs[0].First || pt.Earlier != 0 {
		t.Fatalf("before the first reply: %+v", pt)
	}
	appendLines(t, p, clThink("m1", "hmm"), clCall("t1"))
	pt := apply("working")
	if pt.From != 1 || len(pt.Msgs) != 2 || pt.Msgs[1].Status != "running" || pt.Msgs[0].Block == "" || pt.Msgs[1].Block != pt.Msgs[0].Block || pt.Msgs[0].Work != nil {
		t.Fatalf("a run still going: %s %+v", shownKinds(pt.Msgs), pt.Msgs[0])
	}
	appendLines(t, p, clResult("t1", "ok"))
	if pt := apply("output"); pt.From != 2 || len(pt.Msgs) != 1 || pt.Msgs[0].Status != "done" {
		t.Fatalf("an output: %+v", pt)
	}
	appendLines(t, p, clSay("m2", "done"))
	if pt := apply("reply"); pt.From != 1 || pt.Msgs[0].Work == nil || pt.Msgs[0].Work.Items != 2 || pt.Msgs[2].Phase != "" {
		t.Fatalf("the reply, not final while its turn goes on: %s", shownKinds(pt.Msgs))
	}
	appendLines(t, p, clUser("more"), clUser("more"))
	if pt := apply("again"); pt.From != 3 || len(pt.Msgs) != 2 || pt.Msgs[0].Phase != "final" || pt.Msgs[1].Repeats != 1 {
		t.Fatalf("the reply final once its turn ended, then mine sent again: %s", shownKinds(pt.Msgs))
	}
	for i := 0; i < 80; i++ {
		appendLines(t, p, clSay(fmt.Sprintf("r%d", i), "ok"), clUser(fmt.Sprintf("q%d", i)))
		if i%10 == 9 {
			pt = apply(fmt.Sprintf("turn %d", i))
		}
	}
	if pt.Base == 0 || pt.Earlier == 0 || client[pt.Base].Kind != "user" {
		t.Fatalf("the view moved on to a turn: base %d, earlier %d", pt.Base, pt.Earlier)
	}
}

// Where the turn a message is in starts: at my message before it, or back at the first of mine sent
// again before an answer; unknown when what is read begins before that.
func TestTurnStart(t *testing.T) {
	t.Parallel()
	u := func(s string) *Message { return &Message{Kind: "user", Text: s} }
	tool := &Message{Kind: "tool"}
	thought := &Message{Kind: "thought"}
	blank := &Message{Kind: "assistant", Text: " "}
	for name, c := range map[string]struct {
		msgs  []*Message
		i     int
		start int
		sure  bool
	}{
		"its own":            {[]*Message{u("a"), tool, u("b"), tool}, 3, 2, true},
		"sent again":         {[]*Message{u("a"), tool, u("b"), thought, blank, u(" b "), tool}, 6, 2, true},
		"answered, its own":  {[]*Message{u("b"), tool, u("b"), tool}, 3, 2, true},
		"another text":       {[]*Message{u("a"), u("b")}, 1, 1, true},
		"read begins in it":  {[]*Message{thought, u("b"), tool}, 2, 1, false},
		"none read":          {[]*Message{tool, tool}, 1, -1, false},
		"again at the start": {[]*Message{u("b"), u("b"), tool}, 2, 0, false},
		"nothing read":       {nil, 0, -1, false},
	} {
		if start, sure := turnStart(c.msgs, c.i); start != c.start || sure != c.sure {
			t.Errorf("%s: %d %v, want %d %v", name, start, sure, c.start, c.sure)
		}
	}
	var ms msgSync // a log with nothing in it yet
	none := newTranscript(filepath.Join(t.TempDir(), "none.jsonl"), "claude")
	if pt := ms.patch(none); pt == nil || len(pt.Msgs) != 0 || pt.Earlier != 0 {
		t.Fatalf("an empty view: %+v", pt)
	}
	if pt := ms.patch(none); pt != nil {
		t.Fatalf("still empty, nothing to send: %+v", pt)
	}
}
