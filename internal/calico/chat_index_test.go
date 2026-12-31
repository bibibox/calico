package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func indexHub(t *testing.T, path string) *Server {
	t.Helper()
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ro, err := openReadOnlyDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ro.Close() })
	return &Server{sup: &Super{db: db, roDB: ro}}
}

func tokenGeneration(token string) string {
	id, _, _ := strings.Cut(token, "~")
	return id
}

// Compare everything the card and every grouped page can show to an independent
// read from the top, including the latest plan and page/turn positions.
func checkIndex(t *testing.T, rd *overviewReader, logID string) {
	t.Helper()
	full := &overviewReader{path: rd.path, format: rd.format}
	got, want := rd.read(""), full.read("")
	if logID != "" && (rd.logID != tokenGeneration(logID) || tokenGeneration(got.Log) != rd.logID) {
		t.Fatal("reader did not resume its previous index")
	}
	got.Log, want.Log, got.V, want.V = "", "", "", ""
	same := func(a, b any) bool {
		x, err := json.Marshal(a)
		y, e := json.Marshal(b)
		return err == nil && e == nil && bytes.Equal(x, y)
	}
	if !same(got, want) || !slices.Equal(rd.t.pageAt, full.t.pageAt) || rd.t.offset != full.t.offset {
		t.Fatalf("overview or offsets changed: %d/%d turns, %d/%d offsets", len(got.Turns), len(want.Turns), len(rd.t.pageAt), len(full.t.pageAt))
	}
	for before := int64(0); ; {
		a, prev, p := rd.page(0, before, turnPageMsgs)
		b, earlier, plan := full.page(0, before, turnPageMsgs)
		if !same(a, b) || prev != earlier || !same(p, plan) {
			t.Fatalf("page before %d changed: %d/%d messages, earlier %d/%d", before, len(a), len(b), prev, earlier)
		}
		if prev == 0 {
			break
		}
		before = prev
	}
}

func TestChatIndexResume(t *testing.T) {
	for _, kind := range []string{"claude", "codex"} {
		t.Run(kind, func(t *testing.T) {
			d := t.TempDir()
			db, path := filepath.Join(d, "herd.db"), filepath.Join(d, "s.jsonl")
			now := time.Unix(1700000000, 0)
			ask, say, call, result := clUser, clSay, clCall, clResult
			if kind == "codex" {
				ask = func(s string) string { return cxTurn("t", s, "ok")[2] }
				say = func(_, s string) string { return codexAssistantLine(now, s) }
				call = func(id string) string {
					return codexToolCallLine(now, id, "exec_command", map[string]any{"cmd": "echo"})
				}
				result = func(id, s string) string { return codexToolOutputLine(now.Add(time.Second), id, s) }
			}
			var lines []string
			lines = append(lines, ask("a"), ask("a"), call("a"), result("a", "ok"), call("late"))
			for j := range indexTurns * 2 {
				id := fmt.Sprint(j)
				lines = append(lines, ask("q"+id), say(id, "ok"))
			}
			if kind == "claude" {
				lines = append(lines, claudeToolUse("plan", "TodoWrite", `{"todos":[{"content":"testing","status":"in_progress"}]}`))
			} else {
				lines = append(lines, codexToolCallLine(now, "plan", "update_plan", map[string]any{"plan": []planStep{{Content: "testing", Status: "in_progress"}}}))
			}
			lines = append(lines, result("plan", "ok"), say("last", "yes"))
			rest := say("last", "more")
			writeFile(t, path, strings.Join(lines, "\n")+"\n"+rest[:8])
			hub := indexHub(t, db)
			rd := hub.overviewReaderOf(path, kind)
			o := rd.read("")
			if rd.index.saved == 0 || len(o.Turns) != indexTurns*2+1 || rd.t.lastPlan == nil || rd.t.offset != logSize(t, path)-8 {
				t.Fatalf("first index: saved %v, %d turns, plan %v", rd.index.saved != 0, len(o.Turns), rd.t.lastPlan != nil)
			}
			hub.sup.closeReadDB()
			hub.sup.db.Close()
			hub = indexHub(t, db)
			rd = hub.overviewReaderOf(path, kind)
			checkIndex(t, rd, o.Log)
			if len(rd.t.msgs) >= indexTurns {
				t.Fatal("replayed the entire log")
			}
			// Updating the first block for a late output and adding a turn past
			// the second must not replace the unaffected second block.
			row := func() int64 {
				var n int64
				if err := hub.sup.db.QueryRow("SELECT rowid FROM chat_index WHERE part=1").Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			id := row()
			appendLines(t, path, rest[8:], result("late", "Process exited with code 1"), ask("next"), say("n", "done"))
			checkIndex(t, rd, o.Log)
			if row() != id || rd.index.offset != logSize(t, path) {
				t.Fatal("did not write just the changed blocks")
			}
			for i := range maxOverviews {
				hub.overviewReaderOf(fmt.Sprint(i), kind)
			}
			after := hub.overviewReaderOf(path, kind)
			if after == rd {
				t.Fatal("reader was not evicted")
			}
			checkIndex(t, after, o.Log)
			w := after.idx.turns[0].shown[1]
			steps, ok := after.workSteps(w.Work.From, w.Work.To, w.Block, o.Log)
			if !ok || len(steps) != 2 || steps[1].Output != "Process exited with code 1" {
				t.Fatal("late result lost after restoring its closed turn")
			}
		})
	}
}

func TestChatIndexClaudeBackground(t *testing.T) {
	d := t.TempDir()
	path, db := filepath.Join(d, "s.jsonl"), filepath.Join(d, "herd.db")
	appendLines(t, path, clUser("go"),
		claudeToolUse("run", "Agent", `{"description":"look", "run_in_background":true}`),
		clUser("await"),
		claudeToolUse("cmd", "Bash", `{"run_in_background":true,"command":"echo hi"}`),
		clUser("next"))
	writeFile(t, filepath.Join(claudeSubagentDir(path), "agent-ab1.meta.json"), `{"agentType":"Explore","toolUseId":"run","spawnDepth":1}`)
	o := indexHub(t, db).overviewReaderOf(path, "claude").read("")
	// The launch comes back after another user turn. The call still runs,
	// and keeps that launch as well as the final notice on a later read.
	appendLines(t, path, `{"type":"user","message":{"content":[{"tool_use_id":"run","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"ab1"}}`)
	rd := indexHub(t, db).overviewReaderOf(path, "claude")
	checkIndex(t, rd, o.Log)
	if call := rd.idx.turns[0].shown[1]; call.Status != "running" || !call.Subagent.Background {
		t.Fatal("lost a background launch logged after the turn")
	}
	// Only ab1's log knows that its own worker is running. Write a new
	// checkpoint while it runs, then let both finish with the hub offline.
	dir := claudeSubagentDir(path)
	child := filepath.Join(dir, "agent-ab1.jsonl")
	writeFile(t, filepath.Join(dir, "agent-ab2.meta.json"), `{"toolUseId":"child","spawnDepth":2,"parentAgentId":"ab1"}`)
	writeFile(t, child, sideUse("child", "Agent", `{"description":"help"}`)+"\n")
	appendLines(t, child, `{"type":"user","isSidechain":true,"message":{"content":[{"tool_use_id":"child","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"ab2"}}`)
	rd.read("")
	appendLines(t, path, clUser("checkpoint"))
	if got := rd.read(""); len(got.Subagents) != 2 || rd.index.offset != logSize(t, path) {
		t.Fatal("missing nested agent or checkpoint")
	}
	appendLines(t, child, `{"type":"user","isSidechain":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>ab2</task-id><tool-use-id>child</tool-use-id><status>completed</status></task-notification>"}}`)
	appendLines(t, path,
		`{"type":"user","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>ab1</task-id><tool-use-id>run</tool-use-id><status>completed</status></task-notification>"}}`,
		`{"type":"user","message":{"content":[{"tool_use_id":"cmd","type":"tool_result","content":"ok"}]},"toolUseResult":{"backgroundTaskId":"test123"}}`)
	rd = indexHub(t, db).overviewReaderOf(path, "claude")
	checkIndex(t, rd, o.Log)
	rd = indexHub(t, db).overviewReaderOf(path, "claude")
	checkIndex(t, rd, o.Log)
	if c := rd.command("test123"); c == nil || c.full != "echo hi" || len(rd.calls) != 1 || rd.calls[0].Status != "done" {
		t.Fatal("pending launch and completed agent did not survive restart")
	}
}

func TestChatIndexInvalidation(t *testing.T) {
	d := t.TempDir()
	path, db := filepath.Join(d, "s.jsonl"), filepath.Join(d, "herd.db")
	hub := indexHub(t, db)
	fresh := func() *overviewReader { return (&Server{sup: &Super{db: hub.sup.db}}).overviewReaderOf(path, "claude") }
	log := func(s string) string { return clUser(s) + "\n" + clUser("end") + "\n" }
	writeFile(t, path, log("old"))
	rd := fresh()
	token := rd.read("").Log
	replace := func(rd *overviewReader, want string) {
		t.Helper()
		changed := rd.read("")
		if tokenGeneration(token) == tokenGeneration(changed.Log) || len(changed.Turns) == 0 || changed.Turns[0].Text != want {
			t.Fatal("reused stale log")
		}
		token = changed.Log
	}
	writeFile(t, path, log("new"))
	if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	replace(rd, "new")
	writeFile(t, path, log("longer"))
	replace(fresh(), "longer")
	writeFile(t, path, log("x"))
	replace(fresh(), "x")
	writeFile(t, path+".new", log("z"))
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	replace(fresh(), "z")
	if _, err := hub.sup.db.Exec("UPDATE chat_index SET data=x'01' WHERE part=0"); err != nil {
		t.Fatal(err)
	}
	rebuilt, restored := fresh(), fresh()
	checkIndex(t, rebuilt, token)
	checkIndex(t, restored, token)
	if rebuilt.index.saved == 0 || restored.index.saved != rebuilt.index.saved {
		t.Fatal("did not repair and reuse the corrupted block")
	}
	if _, err := hub.sup.db.Exec("DROP TABLE chat_index"); err != nil {
		t.Fatal(err)
	}
	replace(fresh(), "z")
}

// An mtime change warrants a fresh read, but does not by itself establish
// that the writer replaced the bytes the browser saw.
func TestChatIndexTouchAndAppend(t *testing.T) {
	for _, mode := range []string{"warm", "cold", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			d := t.TempDir()
			path := filepath.Join(d, "s.jsonl")
			hub := indexHub(t, filepath.Join(d, "herd.db"))
			fresh := func() *overviewReader { return &overviewReader{sup: hub.sup, path: path, format: "claude"} }
			appendLines(t, path, clUser("first"))
			rd := fresh()
			head := rd.read("").Log
			appendLines(t, path, clUser("middle"))
			rd.read("")
			gen, saved := rd.gen, rd.index.saved
			if mode == "corrupt" {
				if _, err := hub.sup.db.Exec("UPDATE chat_index SET data=x'01' WHERE part=0"); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
			if mode != "warm" {
				rd = fresh()
			}
			rd.read("")
			if rd.gen == gen || rd.index.saved == 0 || rd.index.saved == saved || rd.logID != tokenGeneration(head) {
				t.Fatal("the rescan must rebuild the index and keep the log identity")
			}
			appendLines(t, path, clUser("second"))
			for _, r := range []*overviewReader{rd, fresh()} {
				if p, ok := r.window("at", 0, 0, head); !ok || !slices.Equal(cxUsers(p.Messages), []string{"first", "middle", "second"}) {
					t.Fatal("a rescan retired the original token after an append")
				}
			}
			writeFile(t, path, clUser("first")+"\n"+clUser(strings.Repeat("changed", 100))+"\n")
			for _, r := range []*overviewReader{rd, fresh()} {
				if _, ok := r.readOverview("", head); ok {
					t.Fatal("an intervening rescan hid the later rewrite from the first token")
				}
			}
		})
	}
}

func TestChatIndexMissingLog(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "s.jsonl")
	hub := indexHub(t, filepath.Join(d, "herd.db"))
	rd := hub.overviewReaderOf(path, "claude")
	appendLines(t, path, clUser("head"))
	head := rd.read("").Log
	appendLines(t, path, clUser("middle"))
	rd.read("")
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	if got := rd.read(""); got.Log != "" || len(got.Turns) > 0 {
		t.Fatal("kept a missing file's messages")
	}
	// Bring back the original inode with only the first line intact.
	writeFile(t, path+".away", clUser("head")+"\n"+clUser("a longer replacement")+"\n")
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*overviewReader{rd, {sup: hub.sup, path: path, format: "claude"}} {
		if _, ok := r.readOverview("", head); ok {
			t.Fatal("a missing log's first token was revived")
		}
	}
}

// Preserve the first line through two changes. Old tokens must not revive
// when a second replacement or a broken cache block forces another scan.
func TestChatIndexPriorTokens(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "s.jsonl")
	hub := indexHub(t, filepath.Join(d, "herd.db"))
	fresh := func() *overviewReader { return &overviewReader{sup: hub.sup, path: path, format: "claude"} }
	rd := fresh()
	appendLines(t, path, clUser("head"))
	head := rd.read("").Log
	appendLines(t, path, clUser("middle"))
	end := logSize(t, path)
	appendLog(t, path, `{"type":"user"`)
	rd.read("")
	if err := os.Truncate(path, end); err != nil {
		t.Fatal(err)
	}
	// Even dropping only a partial line is a shrink, not an append.
	if _, ok := rd.window("at", 0, 0, head); ok {
		t.Fatal("partial-line truncation accepted the old generation")
	}
	cold := fresh()
	writeFile(t, path, clUser("head")+"\n"+clUser("longer replacement")+"\n")
	for _, r := range []*overviewReader{cold, rd} {
		if _, ok := r.window("at", 0, 0, head); ok {
			t.Errorf("a second replacement revived the first token")
		}
	}
	current := rd.read("").Log
	if _, err := hub.sup.db.Exec("UPDATE chat_index SET data=x'' WHERE part=0"); err != nil {
		t.Fatal(err)
	}
	rebuilt := fresh()
	if _, ok := rebuilt.window("at", 0, 0, current); !ok || rebuilt.logID != rd.logID || rebuilt.index.saved == 0 || rebuilt.index.saved == rd.index.saved {
		t.Fatal("a cache failure should rescan the unchanged log")
	}
	if _, ok := rebuilt.window("at", 0, 0, head); ok {
		t.Fatal("discarding a corrupt block revived the first token")
	}
}

// A checkpoint can lag a growing open turn. Its bytes still match after a
// rewrite of the newer lines, but the browser already saw those lines.
func TestChatIndexTokenBeyondCheckpoint(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "s.jsonl")
	hub := indexHub(t, filepath.Join(d, "herd.db"))
	rd := hub.overviewReaderOf(path, "claude")
	appendLines(t, path, clUser("first"))
	original := rd.read("")
	saved := rd.index.saved
	rd.index.next = time.Now().Add(time.Hour)
	appendLines(t, path, clSay("a", "original reply"))
	latest := rd.read(original.V)
	if !latest.Same || original.Log == latest.Log || saved == 0 || rd.index.saved != saved {
		t.Fatal("expected an updated token without another checkpoint")
	}
	writeFile(t, path, clUser("first")+"\n"+clSay("a", "a longer replacement reply")+"\n")
	restored := &overviewReader{sup: hub.sup, path: path, format: "claude"}
	if _, ok := restored.window("at", 0, 0, latest.Log); ok || restored.logID != rd.logID {
		t.Fatal("an earlier checkpoint cannot validate later lines")
	}
}

// A writer may replace the bytes read from the buffered file before a
// checkpoint gets to sample them. A new prefix cannot attest to the old turns.
func TestChatIndexRewriteDuringRead(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "s.jsonl")
	writeFile(t, path, clUser("first")+"\n")
	rd := indexHub(t, filepath.Join(d, "herd.db")).overviewReaderOf(path, "claude")
	rd.reset(false)
	rd.t.limit = logSize(t, path) // the buffered old line ends this read
	add := rd.t.onAdd
	rd.t.onAdd = func(m *Message) {
		add(m)
		writeFile(t, path, clUser("a longer replacement")+"\n")
		rd.t.onAdd = add
	}
	rd.read("")
	if rd.index.saved != 0 {
		t.Fatal("persisted the old turn with the replacement's signature")
	}
	if got := rd.read(""); len(got.Turns) != 1 || got.Turns[0].Text != "a longer replacement" || rd.index.saved == 0 {
		t.Fatal("did not rebuild from the replacement")
	}
}
