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

func logSize(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func shownKinds(msgs []*Message) string {
	var b []string
	for _, m := range msgs {
		k := m.Kind
		switch {
		case m.Kind == "assistant" && m.ErrKind != "":
			k = "error:" + m.ErrKind
		case m.Kind == "assistant":
			k = m.Phase
		}
		if m.Block != "" {
			k += "@" + m.Block
		}
		b = append(b, k)
	}
	return strings.Join(b, " ")
}

// A finished turn: the steps between two pieces of prose are one run, cut by a question too, but not by the
// box the turn ends with; the agent's own word on its prose decides; an API error cuts the run before it short.
func TestGroupTurn(t *testing.T) {
	t.Parallel()
	tool := func(id, cat string, start, dur int64) *Message {
		return &Message{Kind: "tool", StepID: id, Name: id, Category: cat, Status: "done", Output: "ok", StartedAt: start, DurationMs: dur}
	}
	say := func(text, phase string) *Message { return &Message{Kind: "assistant", Text: text, Phase: phase} }
	user := &Message{Kind: "user", Text: "go", TurnID: "turn-7"}

	shown, answered := groupTurn(user, []*Message{
		say("looking", ""), tool("a", "read", 1000, 10), say("now edit", ""), {Kind: "thought", StepID: "t", Status: "done"},
		{Kind: "tool", StepID: "b", Category: "edit", Status: "done", Summary: "/w/x.go", DiffStat: &DiffStat{Added: 3, Removed: 1}, StartedAt: 2000, DurationMs: 500},
		{Kind: "ask", Name: "recap", Input: "done it"}, tool("c", "command", 2600, 400), say("done", ""),
	}, false, false)
	if got := shownKinds(shown); !answered || got != "user interim tool@a interim thought@t tool@t tool@t ask final" {
		t.Fatalf("prose between its runs: %s", got)
	}
	if w := shown[4].Work; w == nil || w.Items != 3 || w.Thoughts != 1 || w.Edit != 1 || w.Command != 1 || w.Files != 1 || w.Added != 3 || w.Removed != 1 || w.StartedAt != 2000 || w.DurationMs != 1000 {
		t.Fatalf("summary on the run's first message: %+v", shown[4].Work)
	}
	for _, m := range shown {
		if m.TurnID != "turn-7" {
			t.Fatalf("%s filed under %q", m.Kind, m.TurnID)
		}
	}

	// Collapsed, a run is one "work" message, but for a single step, which shows as itself; prose the
	// agent called final is its reply though work follows.
	shown, _ = groupTurn(user, []*Message{
		tool("a", "read", 0, 0), tool("a2", "read", 0, 0), {Kind: "ask", Text: "which?"}, tool("b", "read", 0, 0),
		say("here it is", "final"), {Kind: "thought", StepID: "c", Status: "done"},
	}, true, false)
	if got := shownKinds(shown); got != "user work@a ask tool@b final work@c" {
		t.Fatalf("collapsed runs: %s", got)
	}
	if w := shown[1]; w.StepID != "a" || w.Work == nil || w.Work.Items != 2 {
		t.Fatalf("stand-in %+v", w)
	}

	// An API error cuts the run before it short; a retry is a part of its own; a thought alone is no answer.
	shown, _ = groupTurn(user, []*Message{
		tool("a", "command", 0, 0), say("API Error: 529 overloaded", ""), {Kind: "retry", Text: "retrying"}, tool("b", "command", 0, 0), say("ok", ""),
	}, false, false)
	if got := shownKinds(shown); got != "user tool@a error:rate-limit retry tool@b final" || !shown[1].Work.Interrupted || shown[4].Work.Interrupted {
		t.Fatalf("error and retry: %s %+v", got, shown[1].Work)
	}
	if _, answered := groupTurn(user, []*Message{{Kind: "thought", Text: "hmm", Status: "done"}}, false, false); answered {
		t.Fatal("a thought alone answers nothing")
	}
	// No reply: a lone run stays as it is; a dangling step of an ended session is interrupted.
	shown, _ = groupTurn(user, []*Message{{Kind: "tool", StepID: "a", Category: "command", Status: "running"}}, false, false)
	if shown[1].Status != "interrupted" || shown[1].Block != "a" {
		t.Fatalf("lone running step: %+v", shown[1])
	}
	// Still being written: its steps are as the log has them, and its last run, still going, has no
	// summary yet; one an ask closed has its own.
	shown, _ = groupTurn(user, []*Message{tool("a", "read", 0, 0), {Kind: "ask", Text: "which?"}, {Kind: "tool", StepID: "b", Category: "command"}}, false, true)
	if got := shownKinds(shown); got != "user tool@a ask tool@b" || shown[1].Work == nil || shown[3].Work != nil || shown[3].Status != "" {
		t.Fatalf("live turn: %s %+v", got, shown[3])
	}
	// Its reply ends its run, but is final only where the agent said so; work after it makes it a note.
	for phase, want := range map[string]string{"": "user tool@a interim tool@b ", "final": "user tool@a interim tool@b final"} {
		shown, _ = groupTurn(user, []*Message{tool("a", "read", 0, 0), say("so far", ""), tool("b", "read", 0, 0), say("now", phase)}, false, true)
		if got := shownKinds(shown); got != want || shown[1].Work == nil || shown[3].Work == nil {
			t.Fatalf("live reply %q: %s", phase, got)
		}
	}
}

func TestAPIErrorKind(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"API Error: 500 upstream stream error":        "stream",
		"⚠ API Error: 429 Too Many Requests":          "rate-limit",
		"API Error: 400 bad request":                  "api",
		"Here is how an API error: works in clients":  "",
		"API Error: 500\n1\n2\n3\n4":                  "",
		"stream error: unexpected EOF":                "stream",
		"The log says API Error: 429 when it retries": "",
	} {
		if got := apiErrorKind(&Message{Kind: "assistant", Text: text}); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]string{ // the agent marked them errors
		"the request failed":         "failed",
		"429 Too Many Requests":      "rate-limit",
		"Server error mid-response.": "stream",
	} {
		if got := apiErrorKind(&Message{Kind: "assistant", Text: text, Error: true}); got != want {
			t.Errorf("marked error %q: %q, want %q", text, got, want)
		}
	}
}

// A log read into its turns: my message sent again before an answer folds into the first; the first
// of mine is marked; pages are whole turns whose cursor is where the turns before them start; a run's
// stand-in reads back its own steps by its range, the same as the index grouped them.
func TestTurnIndexPagesAndWork(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p, `{"type":"assistant","message":{"id":"h","content":[{"type":"text","text":"before any ask"}]}}`)
	var asks []int64
	for i := 0; i < 30; i++ {
		asks = append(asks, logSize(t, p))
		lines := []string{`{"type":"user","message":{"content":"ask ` + fmt.Sprint(i) + `"}}`}
		if i == 4 {
			lines = append(lines, `{"type":"user","message":{"content":"ask  4"}}`) // sent again, unanswered
		}
		for j := 0; j < 3; j++ {
			id := fmt.Sprintf("t%d_%d", i, j)
			lines = append(lines, claudeToolUse(id, "Bash", `{"command":"echo `+id+`"}`), claudeToolResult(id, false))
		}
		lines = append(lines, `{"type":"assistant","message":{"id":"r`+fmt.Sprint(i)+`","content":[{"type":"text","text":"done `+fmt.Sprint(i)+`"}]}}`)
		appendLines(t, p, lines...)
	}

	rd := overviewReaderOf(p, "claude")
	if o := rd.read(""); len(o.Turns) != 30 || o.Turns[4].Text != "ask 4" {
		t.Fatalf("the card lists %d messages of mine, a repeat folded", len(o.Turns))
	}
	page, earlier, _ := rd.page(0, 0, turnPageMsgs)
	if earlier == 0 || page[0].Kind != "user" || page[len(page)-1].Text != "done 29" {
		t.Fatalf("last page: earlier %d, %s", earlier, shownKinds(page))
	}
	if got := shownKinds(page[:3]); !strings.HasPrefix(got, "user work@tool:") || !strings.HasSuffix(got, " final") {
		t.Fatalf("a turn reads as my message, its run, its reply: %s", got)
	}
	var all []*Message
	all = append(page, all...)
	for pages := 0; earlier > 0; pages++ {
		if pages > 10 {
			t.Fatal("paging up does not end")
		}
		page, earlier, _ = rd.page(0, earlier, turnPageMsgs)
		all = append(page, all...)
	}
	var users []string
	for _, m := range all {
		if m.Kind == "user" {
			users = append(users, m.Text)
			if (m.Text == "ask 0") != m.First {
				t.Fatalf("%q first %v", m.Text, m.First)
			}
			if (m.Text == "ask 4") != (m.Repeats == 1) {
				t.Fatalf("%q repeats %d", m.Text, m.Repeats)
			}
		}
	}
	if len(users) != 30 || all[0].Text != "before any ask" || all[0].TurnID != headTurnID {
		t.Fatalf("paged %d turns of mine, head %q under %q", len(users), all[0].Text, all[0].TurnID)
	}

	// A jump back to ask 20: all from there on in one read.
	page, earlier, _ = rd.page(asks[20], 0, 0)
	if page[0].Text != "ask 20" || earlier != asks[20] {
		t.Fatalf("jump: first %q, earlier %d", page[0].Text, earlier)
	}
	// The run of the folded repeat's turn reads back from the range its stand-in names.
	for _, m := range all {
		if m.Kind == "work" && m.TurnID == fmt.Sprintf("turn-%d", asks[4]) {
			steps := workSteps(p, "claude", m.Work.From, m.Work.To, m.Block)
			if len(steps) != 3 || steps[0].StepID != m.Block || steps[0].Work == nil || steps[2].Output == "" {
				t.Fatalf("steps of %s [%d,%d): %s", m.Block, m.Work.From, m.Work.To, shownKinds(steps))
			}
			return
		}
	}
	t.Fatal("no run in the repeat's turn")
}

// A call's output logged after my next message, however far past it: once read, read cold or reading
// on, its turn's run counts it and opens to it from the range its stand-in names, nothing past that.
func TestTurnIndexLateOutput(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p, clUser("one"), clCall("a0"), clResult("a0", "ok"), clCall("a1"), clUser("two"))
	first := func(rd *overviewReader, errors int) *Message {
		t.Helper()
		page, _, _ := rd.page(0, 0, turnPageMsgs)
		if len(page) < 3 || page[0].Text != "one" || page[1].Kind != "work" || page[1].Work.Errors != errors {
			t.Fatalf("the first turn, %d errors: %s %+v", errors, shownKinds(page), page[1].Work)
		}
		return page[1]
	}
	opens := func(w *Message, status, output string) {
		t.Helper()
		s := workSteps(p, "claude", w.Work.From, w.Work.To, w.Block)
		if len(s) != 2 || s[1].StepID != "tool:a1" || s[1].Status != status || s[1].Error != (status == "error") || s[1].Output != output {
			t.Fatalf("the run opened: %d steps, %+v", len(s), s)
		}
	}
	warm := overviewReaderOf(p, "claude")
	opens(first(warm, 0), "interrupted", "")

	filler := `{"type":"progress","data":"` + strings.Repeat("x", 1<<20+64) + `"}`
	appendLines(t, p, filler, claudeToolResult("a1", true), clCall("a1"), clResult("a1", "another")) // the same id again, past the range
	opens(first(warm, 1), "error", "ok")                                                             // reading on
	opens(first(&overviewReader{path: p, format: "claude"}, 1), "error", "ok")                       // read cold
	overviews.Lock()
	delete(overviews.m, "claude\x00"+p)
	overviews.Unlock()
	opens(first(warm, 1), "error", "ok") // opened with no reader yet

	// The page before a chat's view, its first turn, reads it too, though it came past where the page reads on to.
	for i := range 58 {
		appendLines(t, p, clUser(fmt.Sprint("later ", i)))
	}
	tail := newTranscript(p, "claude")
	tail.openView()
	if page, _ := earlierMessages(p, "claude", 0, tail.earlierCursor(), earlierPage); len(page) != 3 || page[2].StepID != "tool:a1" || page[2].Status != "error" || page[2].Output != "ok" {
		t.Fatalf("the page before the view: %s", shownKinds(page))
	}
}

// Lines changed are counted from the patch the agent applied: each file a Codex FileChange touched is
// an edit step (a declined one none), and a Claude edit takes the count of the patch Claude Code kept
// with its result; a run sums them up.
func TestEditLinesFromPatches(t *testing.T) {
	t.Parallel()
	lines := func(p, format string) map[string][2]int {
		tr := newTranscript(p, format)
		tr.update()
		got := map[string][2]int{}
		var steps []*Message
		for _, m := range tr.msgs {
			if m.Kind == "tool" && m.Category == "edit" {
				st := [2]int{}
				if m.DiffStat != nil {
					st = [2]int{m.DiffStat.Added, m.DiffStat.Removed}
				}
				got[m.Summary] = st
			}
			if m.Kind != "user" {
				steps = append(steps, m)
			}
		}
		w := summarizeWork(steps, false)
		got["run"] = [2]int{w.Files, w.Added*100 + w.Removed}
		return got
	}

	c := filepath.Join(t.TempDir(), "rollout.jsonl")
	item := func(status, changes string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","id":"exec-1","status":"` + status + `","changes":{` + changes + `}}}}`
	}
	appendLines(t, c,
		`{"type":"session_meta","payload":{"id":"s1","cwd":"/w"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix it"}]}}`,
		item("completed", `"/w/a.go":{"type":"update","unified_diff":"@@ -1,2 +1,2 @@\n-old\n+new\n+more\n ctx"},"/w/n.go":{"type":"add","content":"a\nb\n"}`),
		item("declined", `"/w/x.go":{"type":"update","unified_diff":"@@ -1 +1 @@\n-a\n+b"}`),
		item("completed", `"/w/gone.go":{"type":"delete","content":"1\n2\n3"},"/w/old.go":{"type":"update","unified_diff":"@@ -1 +1 @@\n---flag\n+b","move_path":"/w/moved.go"}`),
	)
	if got := fmt.Sprint(lines(c, "codex")); got != fmt.Sprint(map[string][2]int{"/w/a.go": {2, 1}, "/w/n.go": {2, 0}, "/w/gone.go": {0, 3}, "/w/moved.go": {1, 1}, "run": {4, 505}}) {
		t.Fatalf("codex: %s", got)
	}

	cl := filepath.Join(t.TempDir(), "s.jsonl")
	result := func(id, patch string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"ok"}]},"toolUseResult":{"filePath":"/w/a.go","structuredPatch":` + patch + `}}`
	}
	appendLines(t, cl,
		`{"type":"user","message":{"content":"rename foo"}}`,
		claudeToolUse("r1", "Edit", `{"file_path":"/w/a.go","old_string":"foo","new_string":"bar","replace_all":true}`),
		result("r1", `[{"lines":["-foo()","+bar()"," x","-foo","+bar"]},{"lines":["-a foo","+a bar"]}]`),
		claudeToolUse("w1", "Write", `{"file_path":"/w/new.md","content":"1\n2\n"}`),
		result("w1", `[]`), // a new file: no patch, its content counts
	)
	if got := fmt.Sprint(lines(cl, "claude")); got != fmt.Sprint(map[string][2]int{"/w/a.go": {3, 3}, "/w/new.md": {2, 0}, "run": {2, 503}}) {
		t.Fatalf("claude: %s", got)
	}
}

// A reply a safety classifier stopped is told of in one row, cutting the run it fell in: tried again by the same
// model, or handed to another, which the row then names even where the retry was noted first. What the agent had said
// stays a note on the way, never the reply, and what it was still writing goes; its stopped call keeps its result.
func TestRefusalRow(t *testing.T) {
	t.Parallel()
	at := func(sec int, line string) string {
		return fmt.Sprintf(`{"timestamp":"2026-12-25T06:00:%02dZ",`, sec) + line[1:]
	}
	since := func(sec int) time.Time { return time.Date(2026, 12, 25, 6, 0, sec, 0, time.UTC) }
	notice := `{"type":"system","subtype":"informational","level":"notice","content":"Opus 5.6's safeguards stopped the response above · continuing once with that noted"}`
	stopped := `{"refusalRetry":true,` + clResult("s", "Not run")[1:]
	retry := `{"type":"user","isMeta":true,"refusalRetry":true,"message":{"role":"user","content":"Your response above was stopped by a safety classifier"}}`
	handed := func(direction, model string) string {
		return `{"type":"system","subtype":"model_refusal_fallback","direction":"` + direction + `","originalModel":"claude/claude-opus-5-6","fallbackModel":"` + model + `","content":"flagged"}`
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	tr := newTranscript(p, "claude")
	step := func(want, model string, lines ...string) {
		t.Helper()
		appendLines(t, p, lines...)
		tr.update()
		shown := tr.turnView(false)
		if got := shownKinds(shown); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
		if i := slices.IndexFunc(shown, func(m *Message) bool { return m.Kind == "refusal" }); i >= 0 && shown[i].Name != model {
			t.Fatalf("went on with %q, want %q", shown[i].Name, model)
		}
	}
	writes := func(text string, sec int, want bool) {
		t.Helper()
		tr.setWriting(text, since(sec))
		if got := tr.writing != nil; got != want {
			t.Fatalf("%q, begun at %d, shows: %v", text, sec, got)
		}
		tr.writing = nil
	}
	const row = "user interim tool@tool:s refusal"
	step("user interim tool@tool:s", "", at(1, clUser("go")), at(2, clSay("m1", "reading")), at(3, clCall("s")))
	writes("cut sho", 5, true)
	step(row, "", at(10, stopped), at(10, notice), at(10, retry))
	if m := tr.msgs[2]; m.Output != "Not run" {
		t.Fatalf("the stopped call's result: %+v", m)
	}
	writes("cut sho", 5, false)
	writes("once more", 15, true)
	step(row, "claude-opus-5-5", at(25, handed("retry", "claude-opus-5-5")))
	writes("once more", 15, false)
	step(row, "claude-opus-5-5", at(26, handed("revert", "claude-opus-5-6")))
	step(row+" tool@tool:b", "claude-opus-5-5", at(30, clCall("b")), at(31, clResult("b", "ok")))
	step(row+" tool@tool:b interim refusal", "claude-opus-5-5", at(33, clSay("m2", "so far")), at(35, handed("retry", "claude-opus-5")))
	step(row+" tool@tool:b interim refusal final", "claude-opus-5-5", at(40, clSay("m3", "done")))
	if m := tr.msgs[len(tr.msgs)-2]; m.Name != "claude-opus-5" {
		t.Fatalf("the later one went on with %q", m.Name)
	}
}

// ACP fills a message of mine in over several lines. One that turns out a retry prompt is no turn of
// its own, and a turn that shows nothing (a blank head) takes in nothing; one that starts as a retry
// prompt and turns out mine is a turn of its own from its line on, its reply under it.
func TestTurnIndexACPChunks(t *testing.T) {
	t.Parallel()
	users := func(page []*Message) (out []string) {
		for _, m := range page {
			if m.Kind == "user" {
				out = append(out, m.Text)
			}
		}
		return out
	}
	p := filepath.Join(t.TempDir(), "acp.jsonl")
	appendLines(t, p,
		`{"type":"assistant","id":"a0","text":" "}`,
		`{"type":"user","id":"u1","text":"[calico] retrying after a temporary"}`,
		`{"type":"user","id":"u1","text":" model interruption — please continue your previous task from where you left off."}`,
		`{"type":"assistant","id":"a1","text":"ok"}`,
		`{"type":"user","id":"u2","text":"next"}`,
		`{"type":"assistant","id":"a2","text":"done"}`)
	rd := overviewReaderOf(p, "acp")
	for i, want := range []string{"[next]", "[next more]"} { // the open turn, then closed by another message of mine
		page, _, _ := rd.page(0, 0, turnPageMsgs)
		if got := users(page); fmt.Sprint(got) != want || !strings.HasPrefix(shownKinds(page), "retry final user") || !page[2].First {
			t.Fatalf("after a blank head and a retry: %s %v", shownKinds(page), got)
		}
		if i == 0 {
			appendLines(t, p, `{"type":"user","id":"u3","text":"more"}`)
		}
	}

	q := filepath.Join(t.TempDir(), "acp.jsonl")
	appendLines(t, q, `{"type":"user","id":"u1","text":"go"}`, `{"type":"assistant","id":"a1","text":"answer one"}`)
	second := logSize(t, q)
	appendLines(t, q,
		`{"type":"user","id":"u2","text":"[calico] retrying after a temporary model interruption — please continue your previous task from where you left off."}`,
		`{"type":"user","id":"u2","text":" and also please rename foo"}`,
		`{"type":"assistant","id":"a2","text":"answer two"}`)
	want := fmt.Sprintf("turn-%d", second)
	tr := newTranscript(q, "acp")
	tr.update()
	if last := tr.msgs[len(tr.msgs)-1]; tr.msgs[2].Kind != "user" || tr.msgs[2].TurnID != want || last.TurnID != want {
		t.Fatalf("the read: %s %q, its reply %q, want %q", tr.msgs[2].Kind, tr.msgs[2].TurnID, last.TurnID, want)
	}
	page, _, _ := overviewReaderOf(q, "acp").page(0, 0, turnPageMsgs)
	if got := shownKinds(page); got != "user final user final" || page[2].TurnID != want || page[3].TurnID != want {
		t.Fatalf("grouped: %s, %q", got, page[2].TurnID)
	}
	vt := newTranscript(q, "acp") // a chat's view reads the same turns, its last reply not final while it goes on
	vt.openView()
	view := vt.turnView(true)
	if len(view) != 4 || view[3].Phase != "" {
		t.Fatalf("the chat's view: %s", shownKinds(view))
	}
	view[3].Phase = "final"
	if shownKinds(view) != shownKinds(page) || view[2].TurnID != want {
		t.Fatalf("the chat's view: %s", shownKinds(view))
	}
}

// A jump to a line past every turn brings none, its cursor that line: what is before it still to read.
func TestTurnPageJumpPastTheEnd(t *testing.T) {
	t.Parallel()
	turns := []*indexedTurn{{at: 10, shown: []*Message{{Kind: "user"}}}, {at: 20, shown: []*Message{{Kind: "user"}}}}
	if p := turnPage(turns, 25, 0, 0, false); len(p.Messages) != 0 || p.Earlier != 25 {
		t.Fatalf("past the end: %d messages, earlier %d", len(p.Messages), p.Earlier)
	}
	if p := turnPage(turns, 15, 0, 0, false); len(p.Messages) != 1 || p.Earlier != 20 {
		t.Fatalf("to the last turn: %d messages, earlier %d", len(p.Messages), p.Earlier)
	}
}

// Claude Code's reply (it stopped there: end_turn) stays one when a background task's notice wakes it to work on
// in the same turn: that work is a run of its own, whether the chat is live, ended or collapsed.
func TestClaudeReplyStaysWhenWokenAgain(t *testing.T) {
	t.Parallel()
	stop := func(line, reason string) string {
		return strings.Replace(line, `"message":{`, `"message":{"stop_reason":"`+reason+`",`, 1)
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p, clUser("go"), stop(clSay("m1", "looking"), "tool_use"), clCall("a"), clResult("a", "ok"), stop(clSay("m2", "all done"), "end_turn"),
		`{"type":"user","origin":{"kind":"task-notification"},"message":{"content":"<task-notification><status>completed</status></task-notification>"}}`,
		clCall("b"), clResult("b", "ok"), stop(clSay("m3", "one more"), "tool_use"), clCall("c"), clResult("c", "ok"))
	view := func(live bool) string {
		tr := newTranscript(p, "claude")
		tr.openView()
		return shownKinds(tr.turnView(live))
	}
	// What a worker's work came to: the reply before it was woken is not what the work since did.
	outcome := func() string {
		tr := newTranscript(p, "claude")
		tr.update()
		text, _, _, _ := selectAssistantAfterBaseline(tr.view(), workerTurnBaseline{lastTurnID: "turn-before"})
		return text
	}
	const first = "user interim tool@tool:a final "
	if got := view(true); got != first+"tool@tool:b interim tool@tool:c" || outcome() != "" {
		t.Fatalf("woken, at work: %s, outcome %q", got, outcome())
	}
	appendLines(t, p, stop(clSay("m4", "checked too"), "end_turn"))
	if got := outcome(); got != "checked too" {
		t.Fatalf("outcome %q", got)
	}
	// Woken to ask, or to work after a compaction, it goes on after that reply too.
	ask := claudeToolUse("k", "AskUserQuestion", `{"questions":[{"question":"which?","options":[{"label":"x"}]}]}`)
	compacted := clUser("This session is being continued from a previous conversation that ran out of context. The summary is below.")
	whole := p
	for name, lines := range map[string][]string{"ask": {ask}, "compaction": {compacted, clCall("d"), clResult("d", "ok")}} {
		p = filepath.Join(t.TempDir(), name+".jsonl")
		appendLines(t, p, clUser("go"), clCall("a"), clResult("a", "ok"), stop(clSay("m1", "which first?"), "tool_use"),
			strings.Replace(ask, `"k"`, `"j"`, 1), clResult("j", "x"), stop(clSay("m2", "all done"), "end_turn"))
		if got := outcome(); got != "all done" {
			t.Fatalf("%s: outcome before %q", name, got)
		}
		appendLines(t, p, lines...)
		if got := outcome(); got != "" {
			t.Fatalf("%s: outcome %q", name, got)
		}
		// Nor is it, once a message of mine typed meanwhile has gone the same way, that turn's reply before it or not.
		appendLines(t, p, clUser("and this"), stop(clSay("m3", "on it"), "end_turn"), ask)
		if got := outcome(); got != "" {
			t.Fatalf("%s: outcome after two turns %q", name, got)
		}
		p = filepath.Join(t.TempDir(), name+"2.jsonl")
		appendLines(t, p, clUser("go"), clCall("a"), clResult("a", "ok"), stop(clSay("m1", "started it"), "end_turn"),
			clUser("and this"), clCall("b"), clResult("b", "ok"), stop(clSay("m2", "on it"), "end_turn"))
		if got := outcome(); got != "on it" {
			t.Fatalf("%s: the later turn's outcome %q", name, got)
		}
		appendLines(t, p, lines...)
		if got := outcome(); got != "" {
			t.Fatalf("%s: outcome %q, a turn back", name, got)
		}
		p = filepath.Join(t.TempDir(), name+"3.jsonl")
		appendLines(t, p, append([]string{clUser("go"), clCall("a"), clResult("a", "ok"), stop(clSay("m1", "started it"), "end_turn"), clUser("and this")}, lines...)...)
		if got := outcome(); got != "" {
			t.Fatalf("%s: outcome %q, the turn since having none", name, got)
		}
	}
	p = whole
	for _, live := range []bool{true, false} {
		if got := view(live); got != first+"tool@tool:b interim tool@tool:c final" {
			t.Fatalf("live %v: %s", live, got)
		}
	}
	page, _, _ := overviewReaderOf(p, "claude").page(0, 0, turnPageMsgs)
	if got := shownKinds(page); got != first+"tool@tool:b interim tool@tool:c final" { // single steps show as themselves
		t.Fatalf("collapsed: %s", got)
	}
	// A page that ends before a question, a compaction before it or not, holds what led up to it, no final reply;
	// one that ends with its turn does.
	q := filepath.Join(t.TempDir(), "q.jsonl")
	appendLines(t, q, clUser("go"), clCall("a"), clResult("a", "ok"), clSay("m1", "which one?"))
	cut := logSize(t, q)
	appendLines(t, q, compacted)
	cut2 := logSize(t, q)
	appendLines(t, q, ask, clResult("k", "x"), clSay("m2", "done"))
	end := logSize(t, q)
	appendLines(t, q, clUser("next"))
	for before, want := range map[int64]string{cut: "user tool@tool:a ", cut2: "user tool@tool:a  compaction", end: "user tool@tool:a  compaction ask final"} {
		msgs, _ := earlierMessages(q, "claude", 0, before, 0)
		if got := shownKinds(msgs); got != want {
			t.Fatalf("page up to %d: %q, want %q", before, got, want)
		}
	}
	// The question further on than the read past the page goes: not told, so no final reply.
	r := filepath.Join(t.TempDir(), "r.jsonl")
	appendLines(t, r, clUser("go"), clCall("a"), clResult("a", "ok"), clSay("m1", "which one?"))
	cut = logSize(t, r)
	appendLines(t, r, `{"type":"progress","data":"`+strings.Repeat("x", 2<<20)+`"}`, ask)
	if msgs, _ := earlierMessages(r, "claude", 0, cut, 0); shownKinds(msgs) != "user tool@tool:a " {
		t.Fatalf("a page before a long gap: %q", shownKinds(msgs))
	}
}

func TestACPReusedToolCallID(t *testing.T) {
	t.Parallel()

	t.Run("acpLine resets status, artifacts, and timing on reused tool_call_id reentry and stays running across statusless updates", func(t *testing.T) {
		t.Parallel()
		tr := newTranscript("", "acp")
		lines := []string{
			`{"type":"user","text":"run multi-step job","ts":1000}`,
			`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"in_progress","input":"{\"command\":\"echo step1 && echo detail\",\"description\":\"step 1\"}","ts":2000}`,
			`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"completed","output":"phase 1 ok","diff":"--- a/file.go\n+++ b/file.go\n@@ -1 +1 @@\n-old\n+new\n","ts":3000}`,
		}
		for _, line := range lines {
			tr.acpLine([]byte(line))
		}
		msgs := tr.view()
		var toolMsg *Message
		for _, m := range msgs {
			if m != nil && m.Kind == "tool" {
				toolMsg = m
			}
		}
		if toolMsg == nil {
			t.Fatalf("expected tool message in parsed transcript, got %+v", msgs)
		}
		if toolMsg.Status != "done" || toolMsg.Output == "" || toolMsg.Diff == "" || toolMsg.DiffStat == nil || toolMsg.DurationMs != 1000 {
			t.Fatalf("pre-reentry state unexpected: status=%q out=%q diff=%q stat=%+v dur=%d",
				toolMsg.Status, toolMsg.Output, toolMsg.Diff, toolMsg.DiffStat, toolMsg.DurationMs)
		}
		// Seed Detail to verify reentry clears it alongside Output/Diff/DiffStat.
		toolMsg.Detail = "prior command detail"

		// Reenter with same tool_call_id -> must clear prior artifacts and reset timing.
		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"in_progress","ts":4000}`))
		if toolMsg.Status != "running" || toolMsg.Error ||
			toolMsg.Output != "" || toolMsg.Diff != "" || toolMsg.DiffStat != nil || toolMsg.Detail != "" ||
			toolMsg.StartedAt != 4000 || toolMsg.DurationMs != 0 {
			t.Fatalf("reentered tool_call_id not cleanly reset: %+v", toolMsg)
		}
		if !workerTranscriptHasActiveTool(tr.view()) || !tr.hasRunningToolInCurrentTurn() {
			t.Fatalf("active tool detection = (%v, %v) after reentry, want (true, true)",
				workerTranscriptHasActiveTool(tr.view()), tr.hasRunningToolInCurrentTurn())
		}

		// Subsequent update without status field must keep Status="running" (never flip to "done" via stale Output)
		// and compute DurationMs relative to the new StartedAt.
		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step (phase 2)","kind":"execute","ts":4650}`))
		if toolMsg.Status != "running" || toolMsg.Error || toolMsg.StartedAt != 4000 || toolMsg.DurationMs != 650 {
			t.Fatalf("statusless update after reentry corrupted state: status=%q error=%v start=%d dur=%d",
				toolMsg.Status, toolMsg.Error, toolMsg.StartedAt, toolMsg.DurationMs)
		}
		if !workerTranscriptHasActiveTool(tr.view()) || !tr.hasRunningToolInCurrentTurn() {
			t.Fatalf("active tool detection lost after statusless update")
		}

		// Error -> pending resets error/artifacts/timing; error -> completed clears m.Error.
		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"failed","error":true,"output":"boom","ts":5000}`))
		if toolMsg.Status != "error" || !toolMsg.Error {
			t.Fatalf("expected error state before reentry, got status=%q error=%v", toolMsg.Status, toolMsg.Error)
		}
		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"pending","ts":6000}`))
		if toolMsg.Status != "running" || toolMsg.Error || toolMsg.Output != "" || toolMsg.StartedAt != 6000 || toolMsg.DurationMs != 0 {
			t.Fatalf("reentered after error not cleanly reset: %+v", toolMsg)
		}
		if !workerTranscriptHasActiveTool(tr.view()) {
			t.Fatalf("workerTranscriptHasActiveTool = false after error -> pending reentry, want true")
		}

		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"failed","error":true,"ts":6200}`))
		tr.acpLine([]byte(`{"type":"tool","id":"call-shared","title":"remote_step","kind":"execute","status":"completed","output":"recovered","ts":6500}`))
		if toolMsg.Status != "done" || toolMsg.Error {
			t.Fatalf("completed after error should clear Error flag: status=%q error=%v", toolMsg.Status, toolMsg.Error)
		}
	})

	t.Run("acpLine isolates reused tool_call_id across user turns without mutating prior turn", func(t *testing.T) {
		t.Parallel()
		tr := newTranscript("", "acp")
		lines := []string{
			`{"type":"user","text":"turn 1 task","ts":1000}`,
			`{"type":"tool","id":"call-fixed","title":"step_one","kind":"execute","status":"in_progress","ts":1100}`,
			`{"type":"tool","id":"call-fixed","title":"step_one","kind":"execute","status":"completed","output":"turn 1 output","ts":1500}`,
			`{"type":"assistant","text":"turn 1 finished","ts":1600}`,
			`{"type":"turn_end","ts":1700}`,
			`{"type":"user","text":"turn 2 task","ts":2000}`,
			`{"type":"tool","id":"call-fixed","title":"step_two","kind":"execute","status":"in_progress","ts":2100}`,
		}
		for i, line := range lines {
			tr.lineAt = int64(i) // a turn is told by where its line starts
			tr.acpLine([]byte(line))
		}
		msgs := tr.view()
		var tools []*Message
		for _, m := range msgs {
			if m != nil && m.Kind == "tool" {
				tools = append(tools, m)
			}
		}
		if len(tools) != 2 {
			t.Fatalf("expected 2 isolated tool messages across 2 turns, got %d (%+v)", len(tools), tools)
		}
		if tools[0].Name != "step_one" || tools[0].Status != "done" || tools[0].Output != "turn 1 output" || tools[0].StartedAt != 1100 || tools[0].DurationMs != 400 {
			t.Fatalf("turn 1 tool was mutated by turn 2 reuse: %+v", tools[0])
		}
		if tools[0].StepID == tools[1].StepID {
			t.Fatalf("two calls share the step id %q: their steps open and load as one", tools[0].StepID)
		}
		if tools[1].Name != "step_two" || tools[1].Status != "running" || tools[1].Output != "" || tools[1].StartedAt != 2100 || tools[1].DurationMs != 0 {
			t.Fatalf("turn 2 tool unexpected: %+v", tools[1])
		}
		if !workerTranscriptHasActiveTool(msgs) || !tr.hasRunningToolInCurrentTurn() {
			t.Fatalf("active tool detection after cross-turn reuse = (%v, %v), want (true, true)",
				workerTranscriptHasActiveTool(msgs), tr.hasRunningToolInCurrentTurn())
		}
	})

	t.Run("a late end settles the call of an earlier turn, ended cleanly or not", func(t *testing.T) {
		t.Parallel()
		for _, end := range []string{`{"type":"turn_end","status":"done","ts":1200}`, `{"type":"turn_end","status":"canceled","error":true,"ts":1200}`} {
			for _, title := range []string{"", `"title":"slow_step",`} {
				tr := newTranscript("", "acp")
				for i, line := range []string{
					`{"type":"user","text":"turn 1","ts":1000}`,
					`{"type":"tool","id":"bg","title":"slow_step","kind":"execute","status":"in_progress","ts":1100}`,
					end,
					`{"type":"user","text":"turn 2","ts":2000}`,
					`{"type":"tool","id":"bg",` + title + `"status":"completed","output":"late","ts":2100}`,
				} {
					tr.lineAt = int64(i)
					tr.acpLine([]byte(line))
				}
				msgs := tr.view()
				if len(msgs) != 3 || msgs[1].Kind != "tool" || msgs[1].Status != "done" || msgs[1].Output != "late" {
					t.Errorf("%s title=%q: late completion must land on turn 1's call, got %+v", end, title, msgs)
				}
			}
		}
	})

	t.Run("later lines without a title or a status go to the right call", func(t *testing.T) {
		t.Parallel()
		const first = `{"type":"tool","id":"c","title":"one","kind":"execute","status":"in_progress","output":"part","ts":1100}`
		for name, tc := range map[string]struct {
			lines []string
			want  string // each call: name status output
		}{
			"a begun call without a title leaves the ended one alone": {[]string{first,
				`{"type":"tool","id":"c","status":"completed","output":"all","ts":1200}`, `{"type":"turn_end","ts":1300}`,
				`{"type":"user","text":"two","ts":2000}`, `{"type":"tool","id":"c","kind":"execute","status":"in_progress","ts":2100}`},
				"one done all|execute running "},
			"a begun call without a status is no word on one whose end was not told": {[]string{first, `{"type":"turn_end","ts":1300}`,
				`{"type":"user","text":"two","ts":2000}`, `{"type":"tool","id":"c","title":"two","kind":"execute","ts":2100}`,
				`{"type":"tool","id":"c","status":"completed","output":"second","ts":2200}`},
				"one done part|two done second"},
			"a call taken as ended goes on with what it has": {[]string{first, `{"type":"turn_end","ts":1300}`,
				`{"type":"tool","id":"c","status":"in_progress","ts":1400}`},
				"one running part"},
		} {
			tr := newTranscript("", "acp")
			for i, line := range append([]string{`{"type":"user","text":"one","ts":1000}`}, tc.lines...) {
				tr.lineAt = int64(i)
				tr.acpLine([]byte(line))
			}
			var got []string
			for _, m := range tr.view() {
				if m.Kind == "tool" {
					got = append(got, m.Name+" "+m.Status+" "+m.Output)
				}
			}
			if s := strings.Join(got, "|"); s != tc.want {
				t.Errorf("%s: got %q, want %q", name, s, tc.want)
			}
		}
	})

	t.Run("a clean turn end settles calls left running, a failed one does not", func(t *testing.T) {
		t.Parallel()
		for end, want := range map[string]string{
			`{"type":"turn_end","status":"done","ts":3000}`:                  "done",
			`{"type":"turn_end","status":"canceled","error":true,"ts":3000}`: "running",
		} {
			tr := newTranscript("", "acp")
			for _, line := range []string{
				`{"type":"user","text":"go","ts":1000}`,
				`{"type":"tool","id":"c","title":"step","kind":"execute","status":"in_progress","ts":1100}`,
				`{"type":"assistant","text":"finished","ts":1600}`,
			} {
				tr.acpLine([]byte(line))
			}
			changed := tr.acpLine([]byte(end))
			if got := tr.view()[1].Status; got != want || changed != (want == "done") || tr.turnEndClean != (want == "done") {
				t.Errorf("%s: status=%q changed=%v clean=%v, want status %q", end, got, changed, tr.turnEndClean, want)
			}
		}
	})
}
