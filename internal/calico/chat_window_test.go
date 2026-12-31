package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A seek into inherited history, then pages in both directions, reconstruct
// exactly the turns before the short tail. The fork's offsets cross files.
func TestTurnWindowPages(t *testing.T) {
	s, home := historyServer(t)
	var turns [][]string
	var want []string
	for i := range 130 {
		turns = append(turns, cxToolTurn(i))
		want = append(want, fmt.Sprint("q", i))
	}
	_, offs := cxRollout(t, home, cxP, cxLines(cxMeta(cxP, "", "", 0, 0), turns...)...)
	const cut = 1 + 75*7
	path, _ := cxRollout(t, home, cxC, cxLines(cxMeta(cxC, cxP, cxP, cut, offs[cut]), turns[75:]...)...)
	var ov chatOverview
	if err := json.Unmarshal(historyGet(s.transcriptOverview, cxC, "").Body.Bytes(), &ov); err != nil || len(ov.Turns) != len(want) {
		t.Fatalf("overview: %d turns, %v", len(ov.Turns), err)
	}
	var tail turnWindow
	if err := json.Unmarshal(historyGet(s.getTranscript, cxC, "&grouped=1&tail=1").Body.Bytes(), &tail); err != nil || tail.Log == "" || tail.Log != ov.Log || tail.Earlier == 0 {
		t.Fatalf("tail log %q, overview %q: %v", tail.Log, ov.Log, err)
	}
	get := func(dir string, at int64) turnWindow {
		t.Helper()
		q := fmt.Sprintf("&window=1&log=%s&%s=%d", tail.Log, dir, at)
		if dir != "before" {
			q += fmt.Sprintf("&stop=%d", tail.Earlier)
		}
		rec := historyGet(s.getTranscript, cxC, q)
		var p turnWindow
		limit := earlierPage
		if dir == "at" {
			limit = turnPageMsgs
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != 200 || !p.Window || !p.Grouped || tokenGeneration(p.Log) != tokenGeneration(tail.Log) || p.End != p.Later || len(p.Messages) > limit {
			t.Fatalf("window %s: %d, %d messages, %v", q, rec.Code, len(p.Messages), err)
		}
		return p
	}
	const jump = 46
	target := ov.Turns[jump]
	mid := get("at", target.At)
	if mid.Start != ov.Turns[jump-turnTailMsgs/3].At || len(mid.Messages) != turnPageMsgs ||
		mid.Messages[turnTailMsgs].TurnID != target.ID || mid.Earlier != mid.Start || mid.Later >= tail.Earlier {
		t.Fatalf("jump to %d: [%d,%d), %d messages", target.At, mid.Start, mid.End, len(mid.Messages))
	}
	appendLines(t, path, cxToolTurn(130)...) // the same log, the boundary remains the tail the browser has
	all := mid.Messages
	for c := mid.Earlier; c > 0; {
		p := get("before", c)
		if c == mid.Earlier && len(p.Messages) != earlierPage {
			t.Fatalf("scroll back got %d messages, want %d", len(p.Messages), earlierPage)
		}
		if p.End != c || p.Earlier >= c {
			t.Fatalf("before %d: [%d,%d)", c, p.Start, p.End)
		}
		all = append(p.Messages, all...)
		c = p.Earlier
	}
	for c := mid.Later; c != tail.Earlier; {
		p := get("after", c)
		if c == mid.Later && len(p.Messages) != earlierPage {
			t.Fatalf("scroll forward got %d messages, want %d", len(p.Messages), earlierPage)
		}
		if p.Start != c || p.Later <= c || p.Later > tail.Earlier {
			t.Fatalf("after %d: [%d,%d)", c, p.Start, p.End)
		}
		all = append(all, p.Messages...)
		c = p.Later
	}
	all = append(all, tail.Messages...)
	if got := cxUsers(all); !slices.Equal(got, want) || len(all) != 3*len(want) {
		t.Fatalf("rejoined: %d messages, users %v", len(all), got)
	}
	if p := get("after", tail.Earlier+1); len(p.Messages) != 0 || p.End != tail.Earlier {
		t.Fatal("read through the live boundary")
	}
	for _, q := range []string{"", "&at=-1", "&at=0&before=1", "&at=0&from=0", "&after=a", "&before=2&stop=1"} {
		if rec := historyGet(s.getTranscript, cxC, "&window=1"+q); rec.Code != 400 {
			t.Errorf("bad window %q: %d", q, rec.Code)
		}
	}
	zst := cxCompress(t, path) // same fork, now compressed, with an extra turn since the initial seek
	rec := historyGet(s.getTranscript, cxC, fmt.Sprintf("&window=1&log=%s&at=%d&stop=%d", tail.Log, target.At, tail.Earlier))
	var compressed turnWindow
	if err := json.Unmarshal(rec.Body.Bytes(), &compressed); err != nil || rec.Code != 200 || !compressed.Window || compressed.Start != mid.Start || compressed.End != mid.End {
		t.Fatalf("the same window moved after compression: %d %v", rec.Code, err)
	}
	reopened := &overviewReader{path: zst, format: "codex"}
	if p, ok := reopened.window("after", compressed.End, tail.Earlier, compressed.Log); !ok || compressed.Log == "" || p.Start != mid.End {
		t.Fatal("lost the compressed fork after reopening")
	}
	appendLines(t, path+".new", cxMeta(cxC, "", "", 0, 0))
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	if rec := historyGet(s.getTranscript, cxC, "&window=1&at=0&log="+tail.Log); rec.Code != 409 || !strings.Contains(rec.Body.String(), "log_changed") {
		t.Fatalf("replaced log: %d %s", rec.Code, rec.Body)
	}
}

// Opening a session at its first line must not leave all later pages
// protected by a sample of just that line.
func TestTurnWindowTokenGrowth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, path, clUser("one"))
	hub := indexHub(t, filepath.Join(t.TempDir(), "herd.db"))
	rd := hub.overviewReaderOf(path, "claude")
	head := rd.read("").Log
	appendLines(t, path, clSay("a", "answer"))
	at := logSize(t, path)
	appendLines(t, path, clUser("two"), clCall("a"), clResult("a", "ok"), clCall("b"), clResult("b", "ok"), clUser("three"))
	p, ok := rd.window("at", at, 0, head)
	if !ok || p.Log == head || tokenGeneration(p.Log) != tokenGeneration(head) || p.Log != rd.read("").Log ||
		p.Log != rd.groupedPage(0, 0, turnTailMsgs, true).Log || len(p.Messages) != 5 || p.Messages[3].Kind != "work" {
		t.Fatal("page, overview and tail did not refresh the same generation")
	}
	// A live cursor can move past a previous overview between requests.
	fresh := &overviewReader{path: path, format: "claude"}
	if prev, ok := fresh.window("before", at, 0, head); !ok || len(prev.Messages) != 2 {
		t.Fatal("a normal append prevented reading the latest cursor")
	}
	writeFile(t, path, clUser("one")+"\n"+clUser(strings.Repeat("changed", 200))+"\n")
	work := p.Messages[3]
	reject := func(r *overviewReader, token string) {
		t.Helper()
		for _, dir := range []string{"before", "at"} {
			if _, ok := r.window(dir, at, 0, token); ok {
				t.Fatalf("accepted %s after a same-inode rewrite", dir)
			}
		}
		if _, ok := r.workSteps(work.Work.From, work.Work.To, work.Block, token); ok {
			t.Fatal("accepted stale work after a same-inode rewrite")
		}
	}
	reject(rd, head) // this reader saw the rewrite even though the first line survived
	reject(rd, p.Log)
	reject(&overviewReader{sup: hub.sup, path: path, format: "claude"}, head) // restored after replacement
	reject(&overviewReader{path: path, format: "claude"}, p.Log)              // only the token survives
}

// A node has no persistent index. A browser can keep a page longer than
// its reader, and can then expand a block or keep paging after an append.
func TestTurnWindowReaderEviction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	appendLines(t, path, clUser("one"), clCall("a"), clResult("a", "A"), clCall("b"), clResult("b", "B"), clUser("two"))
	first := overviewReaderOf(path, "claude")
	p, ok := first.window("at", 0, 0, "")
	if !ok || p.Log == "" || len(p.Messages) != 3 || p.Messages[1].Work == nil {
		t.Fatal("no work to open")
	}
	for i := range maxOverviews {
		overviewReaderOf(filepath.Join(filepath.Dir(path), fmt.Sprint(i)), "claude")
	}
	next := overviewReaderOf(path, "claude")
	if next == first {
		t.Fatal("reader not evicted")
	}
	w := p.Messages[1]
	if steps, ok := next.workSteps(w.Work.From, w.Work.To, w.Block, p.Log); !ok || len(steps) != 2 || steps[1].Output != "B" {
		t.Fatal("could not open the original block after eviction")
	}
	appendLines(t, path, clUser("three"))
	fresh := &overviewReader{path: path, format: "claude"}
	if got, ok := fresh.window("after", w.Work.To, 0, p.Log); !ok || !slices.Equal(cxUsers(got.Messages), []string{"two", "three"}) {
		t.Fatalf("window lost after append: %v", cxUsers(got.Messages))
	}
	// A longer replacement at the same inode with the same first line
	// must fail even if the reader was evicted during the rewrite.
	writeFile(t, path, clUser("one")+"\n"+clUser(strings.Repeat("x", 1000))+"\n")
	for _, rd := range []*overviewReader{fresh, {path: path, format: "claude"}} {
		if _, ok := rd.window("at", 0, 0, p.Log); ok {
			t.Fatal("accepted a rewritten log")
		}
	}
}

func TestTurnWindowPartialAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acp.jsonl")
	appendLines(t, path, `{"type":"user","id":"u","text":"first"}`)
	read := func() *overviewReader { return &overviewReader{path: path, format: "acp"} }
	log := read().read("").Log
	appendLog(t, path, `{"type":"assistant","id":"a",`)
	if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	p, ok := read().window("at", 0, 0, log)
	if !ok || log == "" || p.Log == "" || len(p.Messages) != 1 {
		t.Fatal("partial append invalidated the previous page")
	}
	appendLines(t, path, `"text":"reply"}`)
	if full, ok := read().window("at", 0, 0, p.Log); !ok || len(full.Messages) != 2 {
		t.Fatal("could not read through the completed line")
	}
}

// One turn bigger than a page stays whole. A repeated user line in it
// locates the same turn. Neither adjacent page absorbs the oversized turn.
func TestTurnWindowLongTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, path, clUser("first"), clSay("a", "ok"), clUser("long"))
	repeat := logSize(t, path)
	lines := []string{clUser("long")}
	for i := range turnPageMsgs + 5 {
		lines = append(lines, clSay(fmt.Sprint(i), "more"))
	}
	appendLines(t, path, lines...)
	appendLines(t, path, clUser("last"))
	rd := overviewReaderOf(path, "claude")
	first, _ := rd.window("at", 0, 0, "")
	long, _ := rd.window("at", repeat, 0, first.Log)
	last, _ := rd.window("after", long.Later, 0, first.Log)
	seek, _ := rd.window("at", last.Start, 0, first.Log)
	if len(first.Messages) != 2 || first.Start != 0 || first.Earlier != 0 || first.End != long.Start ||
		len(long.Messages) != len(lines) || long.Messages[0].Repeats != 1 || long.End != last.Start ||
		len(last.Messages) != 1 || last.Messages[0].Text != "last" || last.Later != 0 || seek.Start != last.Start {
		t.Fatalf("pages: %d/%d/%d", len(first.Messages), len(long.Messages), len(last.Messages))
	}
}

// Start a turn at offset zero. Cross a one-tool block with thoughts, a
// wrap-up reordered past its tool, and two messages sharing a single line
// at the first three nominal cuts. The live tail cuts a later block in two.
func TestTurnWindowParts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{clUser("long")}
	prose := func(n int) {
		for range n {
			id := fmt.Sprint("note", len(lines))
			lines = append(lines, clSay(id, id))
		}
	}
	prose(turnPageMsgs - 2)
	lines = append(lines, clThink("thinking", "one step"), clCall("x"), clResult("x", "ok"))
	prose(turnPageMsgs)
	lines = append(lines, claudeToolUse("wrap", "mcp__ccd_turn__wrap_up", `{"recap":"ready"}`), claudeToolResult("wrap", false),
		clCall("y"), clResult("y", "ok"))
	prose(turnPageMsgs - 1)
	lines = append(lines, `{"type":"assistant","message":{"id":"both","content":[{"type":"text","text":"same line"},{"type":"tool_use","name":"Bash","id":"both","input":{"command":"x"}}]}}`, clResult("both", "ok"))
	for i := range 174 {
		id := fmt.Sprint("call", i)
		lines = append(lines, clSay(id, id), clCall(id), clResult(id, "ok"))
	}
	appendLines(t, path, append(lines, clSay("end", "last run"), clCall("a"), clCall("b"))...)
	stop := logSize(t, path)
	appendLines(t, path, clCall("c"), clResult("a", "late"), clResult("b", "ok"), clResult("c", "ok"), clSay("end2", "done"))
	rd := overviewReaderOf(path, "claude")
	log := rd.read("").Log
	get := func(dir string, at, stop int64) turnWindow {
		t.Helper()
		p, ok := rd.window(dir, at, stop, log)
		if !ok || len(p.Messages) == 0 || len(p.Messages) > turnPageMsgs+2 || p.End != p.Later || p.Start != p.Earlier ||
			p.Continued != (p.Start > 0) || p.End != 0 && p.End <= p.Start {
			t.Fatalf("%s %d: [%d,%d) %d messages, continued %v, ok %v", dir, at, p.Start, p.End, len(p.Messages), p.Continued, ok)
		}
		return p
	}
	turn := rd.idx.all()[0]
	if !slices.ContainsFunc(turn.shown, turnBox) {
		t.Fatal("missing wrap-up")
	}
	var joined []*Message
	var last turnWindow
	for p := get("at", 0, 0); ; p = get("after", p.End, 0) {
		if p.Start != last.End || len(joined) > 0 && p.Messages[0].Block != "" && p.Messages[0].Block == joined[len(joined)-1].Block {
			t.Fatal("gap or split block")
		}
		for _, m := range p.Messages {
			if m.Kind != "user" && m.Line != m.at {
				t.Fatal("lost the displayed segment's log offset")
			}
			if m.at < p.Start || p.End > 0 && m.at >= p.End {
				t.Fatal("split a log line or reordered box")
			}
		}
		joined = append(joined, p.Messages...)
		last = p
		if p.End == 0 {
			break
		}
		if prev := get("before", p.End, 0); !reflect.DeepEqual(prev, p) {
			t.Fatal("previous page changed on reverse read")
		}
	}
	if !reflect.DeepEqual(joined, turn.shown) {
		t.Fatal("the parts do not rejoin the indexed turn")
	}
	if ms, at := turn.lastWindowPart(); at != last.Start || !reflect.DeepEqual(ms, last.Messages) {
		t.Fatal("tail does not align with last page")
	}
	cut := get("before", stop, 0)
	if cut.End != stop || !reflect.DeepEqual(cut, get("at", stop-1, stop)) || !reflect.DeepEqual(cut, get("after", cut.Start, stop)) {
		t.Fatal("inconsistent live boundary")
	}
	w := cut.Messages[len(cut.Messages)-1]
	if w.Kind != "work" || w.Work.Items != 2 || w.Work.To != stop {
		t.Fatal("lost the partial work summary")
	}
	if steps, ok := rd.workSteps(w.Work.From, w.Work.To, w.Block, log); !ok || len(steps) != 2 || steps[0].Output != "late" {
		t.Fatal("lost the late result of a step before the cut")
	}
	end := logSize(t, path)
	appendLines(t, path, clUser("next"))
	if closed := get("before", end, 0); closed.Start != last.Start || closed.End != end || len(closed.Messages) != len(last.Messages) {
		t.Fatal("closing the turn moved the last page")
	}
}

// Each Antigravity line starts with a thought immediately after the
// preceding line's tool. They must not tie all the lines into one part.
func TestTurnWindowLinkedSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := []string{`{"type":"USER_INPUT","content":"go"}`}
	for i := range 100 {
		lines = append(lines, fmt.Sprintf(`{"type":"PLANNER_RESPONSE","thinking":"think %d","content":"say %d","tool_calls":[{"name":"run_command","args":{"CommandLine":"ls"}}]}`, i, i),
			fmt.Sprintf(`{"type":"GENERIC","content":"output %d"}`, i))
	}
	appendLines(t, path, lines...)
	rd := overviewReaderOf(path, "agy")
	log := rd.read("").Log
	whole := rd.idx.all()[0].shown
	if len(whole) != 301 || whole[3].Block == "" || whole[3].Block == whole[4].Block ||
		whole[3].Kind != "tool" || whole[4].Work == nil || whole[4].Work.Thoughts != 1 {
		t.Fatal("the thought belongs with its own line, separate from the preceding tool")
	}
	var joined []*Message
	var p turnWindow
	for at := int64(0); ; at = p.End {
		var ok bool
		p, ok = rd.window("after", at, 0, log)
		if !ok || len(p.Messages) == 0 || len(p.Messages) > turnPageMsgs+2 || p.Start != at || p.Continued != (at > 0) || p.End != 0 && p.End <= at {
			t.Fatalf("page at %d: [%d,%d) with %d messages", at, p.Start, p.End, len(p.Messages))
		}
		joined = append(joined, p.Messages...)
		if p.End == 0 {
			break
		}
		if prev, ok := rd.window("before", p.End, 0, log); !ok || !reflect.DeepEqual(prev, p) {
			t.Fatal("reverse pagination changed the page")
		}
		if live, ok := rd.window("at", p.Start, p.End, log); !ok || !reflect.DeepEqual(live, p) || live.Messages[len(live.Messages)-1].at >= p.End {
			t.Fatal("the live boundary took a thought from the next line")
		}
		if empty, ok := rd.window("after", p.End, p.End, log); !ok || empty.Start != p.End || empty.End != p.End || len(empty.Messages) > 0 {
			t.Fatal("zero-width window read into the next line")
		}
	}
	if !reflect.DeepEqual(joined, whole) {
		t.Fatal("steps missing or duplicated")
	}
	tail := rd.groupedPage(0, 0, turnTailMsgs, true)
	if !tail.Continued || tail.Earlier != p.Start || !reflect.DeepEqual(tail.Messages, p.Messages) {
		t.Fatal("history tail did not keep the last part")
	}
	live := newTranscript(path, "agy")
	live.openView()
	stop := live.earlierCursor()
	prev, ok := rd.window("before", stop, 0, log)
	next := live.turnView(true)
	if !ok || !prev.Continued || len(prev.Messages) == 0 || prev.End != stop || next[0].Kind != "thought" ||
		prev.Messages[len(prev.Messages)-1].at >= stop || next[0].at != stop {
		t.Fatal("the live seam split a planner line")
	}
	if part, ok := rd.window("after", prev.Start, stop, log); !ok || !reflect.DeepEqual(part, prev) {
		t.Fatal("forward page did not meet the live tail")
	}
}

// A thought on the first live line cannot be hidden in the preceding
// page's collapsed steps: opening that block would display it twice.
func TestTurnWindowLinkedWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := []string{`{"type":"USER_INPUT","content":"go"}`}
	for i := range 75 {
		lines = append(lines, fmt.Sprintf(`{"type":"PLANNER_RESPONSE","thinking":"think %d","content":"say %d","tool_calls":[{"name":"run_command","args":{"CommandLine":"ls"}},{"name":"run_command","args":{"CommandLine":"pwd"}}]}`, i, i),
			`{"type":"GENERIC","content":"ok"}`, `{"type":"GENERIC","content":"ok"}`)
	}
	appendLines(t, path, lines...)
	live := newTranscript(path, "agy")
	live.openView()
	stop := live.earlierCursor()
	if head := live.turnView(true)[0]; stop == 0 || head.Kind != "thought" || head.at != stop {
		t.Fatal("expected a live tail starting with a thought")
	}
	rd := overviewReaderOf(path, "agy")
	prev, ok := rd.window("before", stop, 0, "")
	if !ok || len(prev.Messages) == 0 {
		t.Fatal("missing page before the live tail")
	}
	last := prev.Messages[len(prev.Messages)-1]
	if last.Work == nil || last.Work.Items != 2 || last.Work.Thoughts != 0 {
		t.Fatalf("work includes a step from the next line: %+v", last.Work)
	}
	steps, ok := rd.workSteps(last.Work.From, last.Work.To, last.Block, prev.Log)
	if !ok || len(steps) != 2 || steps[1].at >= stop {
		t.Fatal("expanding the block duplicated a live step")
	}
}

// The last run of a 241-message turn folds into one message as soon as
// its second tool arrives. Cursors issued before the fold must still work.
func TestTurnWindowShrinkingRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{clUser("go")}
	for i := range maxTailTurnMessages - 2 {
		lines = append(lines, clSay(fmt.Sprint(i), "text"))
	}
	appendLines(t, path, append(lines, clThink("t", "one"), clCall("a"))...)
	rd := overviewReaderOf(path, "claude")
	first, ok := rd.window("at", 0, 0, "")
	if !ok || len(first.Messages) != turnPageMsgs || first.Later <= 0 {
		t.Fatal("expected the first part")
	}
	appendLines(t, path, clCall("b"))
	full, ok := rd.window("at", 0, 0, first.Log)
	if !ok || len(full.Messages) != maxTailTurnMessages || full.Messages[maxTailTurnMessages-1].Kind != "work" {
		t.Fatal("expected a whole turn after its trailing run collapsed")
	}
	joined := first.Messages
	for at := first.Later; at != 0; {
		p, ok := rd.window("after", at, 0, first.Log)
		if !ok || !p.Continued || p.Earlier != at || len(p.Messages) != turnPageMsgs || p.End != 0 && p.End <= at {
			t.Fatalf("could not continue at %d after the fold", at)
		}
		if seek, ok := rd.window("at", at, 0, p.Log); !ok || !reflect.DeepEqual(seek, p) {
			t.Fatal("restored part changed")
		}
		if prev, ok := rd.window("before", at, 0, p.Log); !ok || len(prev.Messages) != turnPageMsgs || prev.End != at {
			t.Fatal("reverse cursor lost")
		}
		joined = append(joined, p.Messages...)
		at = p.Later
	}
	if !reflect.DeepEqual(joined, full.Messages) {
		t.Fatal("the fold lost or repeated a step")
	}
	if _, ok := rd.window("after", first.Later+1, 0, first.Log); ok {
		t.Fatal("accepted an offset inside a line")
	}
}

// Cursor stores use one-based message ordinals, with no indexed overview.
func TestTurnWindowStoreFallback(t *testing.T) {
	var lines []map[string]any
	for _, q := range []string{"first", "second"} {
		lines = append(lines, map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "<user_query>\n" + q + "\n</user_query>"}}})
	}
	path := writeTestCursorStore(t, t.TempDir(), cxP, "chat", 1, 2, lines, false)
	read := func(extra string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		(&Server{}).writeEarlier(rec, httptest.NewRequest("GET", "/earlier?before=2"+extra, nil), path, "cursor-store")
		return rec
	}
	got, old := read("&window=1"), read("")
	if got.Code != 200 || got.Body.String() != old.Body.String() || !strings.Contains(got.Body.String(), "first") {
		t.Fatalf("store page: %d %s", got.Code, got.Body)
	}
	if read("&window=1&log=old").Code != 409 {
		t.Fatal("a cursor store cannot continue a window from another log")
	}
}

// A remote live tail can start halfway through a single run of tools. The
// page up to that cut opens to exactly its own steps, including late results.
func TestTurnWindowLiveWork(t *testing.T) {
	node, home := historyServer(t)
	turn := cxTurn("t", "long", "done")
	lines := cxLines(cxMeta(cxP, "", "", 0, 0), turn[:3], cxToolTurn(0)[3:4], cxToolTurn(1)[3:5])
	// A two-file patch produces two steps on the same line. A live page
	// cut at a multiple of maxMessages falls between them here.
	const patches = 165
	const tools = 2 + patches*2
	for i := range patches {
		lines = append(lines, fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","id":"patch-%d","status":"completed","changes":{"a":{},"b":{}}}}}`, i))
	}
	lines = append(lines, cxToolTurn(0)[4]) // tool 0's output arrives past the cut
	path, _ := cxRollout(t, home, cxP, append(lines, turn[3:]...)...)
	if raw, _ := node.earlierMessages(path, "codex", 0, logSize(t, path), 2); len(raw) != 3 || raw[0].at != raw[1].at {
		t.Fatal("legacy page split the last patch")
	}
	tail := newTranscript(path, "codex")
	tail.openView()
	stop := tail.earlierCursor()
	live := tail.turnView(true)
	if stop == 0 || live[0].Kind != "tool" || live[0].Line != stop {
		t.Fatal("expected a tail starting inside the run")
	}
	whole, ok := node.overviewReaderOf(path, "codex").window("at", stop, 0, "")
	if !ok || len(whole.Messages) < 2 || whole.Messages[1].Work == nil ||
		whole.Messages[1].Line == 0 || whole.Messages[1].Line >= stop || whole.Messages[1].Work.LastLine < stop {
		t.Fatal("the full block must cover the line where the live tail started")
	}
	node.personal.byID = map[string]personalRun{"local-card": {Kind: "codex", Session: cxP}}
	prev := externalCache.snapshot.Swap(&externalSnapshot{at: time.Now(), list: []*External{{ID: "ext", path: path, format: "codex"}}})
	defer externalCache.snapshot.Store(prev)
	api := node.NodeRoutes()
	hub := &Server{herdr: newHerdr("", "hub", home)}
	hub.herdr.attach(&Machine{ID: "mac", Online: true, client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec.Result(), nil
	})}})
	mux := http.NewServeMux()
	hub.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return hub.routed(h) })
	get := func(path string, status int) turnWindow {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var p turnWindow
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != status {
			t.Fatalf("%s: %d, %v", path, rec.Code, err)
		}
		return p
	}
	for base, q := range map[string]string{"/api/panes/local-card@mac": "at=0&stop=", "/api/external/ext@mac": "before="} {
		p := get(base+"/earlier?window=1&"+q+fmt.Sprint(stop), 200)
		if !p.Window || p.End != stop || len(p.Messages) != 2 || p.Messages[1].Kind != "work" || !p.Messages[0].First {
			t.Fatalf("live window %s: %s, end %d", base, shownKinds(p.Messages), p.End)
		}
		w := p.Messages[1]
		if w.Work.To != stop || w.Work.Items+len(live)-1 != tools {
			t.Fatalf("cut at %d: %+v, live %d", stop, w.Work, len(live))
		}
		work := fmt.Sprintf("%s/work?from=%d&to=%d&block=%s&log=", base, w.Work.From, w.Work.To, url.QueryEscape(w.Block))
		steps := get(work+p.Log, 200).Messages
		if len(steps) != w.Work.Items || steps[0].Output != "ok 0" || steps[len(steps)-1].StepID == live[0].StepID {
			t.Fatalf("expanded %d of %d steps, want tool 0's late output and no overlap", len(steps), w.Work.Items)
		}
		get(work+"stale", 409)
	}
}
