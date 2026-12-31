package calico

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func findTool(msgs []*Message, step string) *Message {
	for _, m := range msgs {
		if m.StepID == step {
			return m
		}
	}
	return nil
}

// pagedCall is the call b1 as a page of the log's first turn, its lines [0, end), shows it.
func pagedCall(t *testing.T, p string, end int64) *Message {
	t.Helper()
	msgs, _ := earlierMessages(p, "claude", 0, end, 0)
	for _, m := range msgs {
		if m.Work != nil {
			return findTool(workSteps(p, "claude", m.Work.From, m.Work.To, m.Block), "tool:b1")
		} else if m.StepID == "tool:b1" {
			return m
		}
	}
	return nil
}

// subagentPage asks writeSubagentPage for the sub-agent id of the session at p.
func subagentPage(t *testing.T, p, format, id string, ended bool) []*Message {
	t.Helper()
	w := httptest.NewRecorder()
	writeSubagentPage(w, httptest.NewRequest("GET", "/x?sub="+id, nil), p, format, ended)
	var r struct{ Messages []*Message }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatalf("page of %s: %d %s", id, w.Code, w.Body)
	}
	return r.Messages
}

// Claude Code: the card lists the session's sub-agents, and theirs, by their meta.json, the session's own on the
// call that made it; a background one runs until its notice comes, in the list and on its card in the chat.
func TestClaudeSubagents(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	appendLines(t, p,
		`{"type":"user","message":{"content":"look around"}}`,
		claudeToolUse("f1", "Agent", `{"subagent_type":"Explore","description":"Map the parser","prompt":"read it"}`),
		claudeToolResult("f1", false),
		claudeToolUse("b1", "Agent", `{"subagent_type":"general-purpose","description":"Fix the bug","prompt":"fix","run_in_background":true}`),
		`{"type":"user","message":{"content":[{"tool_use_id":"b1","type":"tool_result","content":"Async agent launched successfully."}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"ab1"}}`,
	)
	dir := claudeSubagentDir(p)
	writeFile(t, filepath.Join(dir, "agent-af1.meta.json"), `{"agentType":"Explore","description":"Map the parser","toolUseId":"f1","spawnDepth":1}`)
	writeFile(t, filepath.Join(dir, "agent-ab1.meta.json"), `{"agentType":"general-purpose","description":"Fix the bug","toolUseId":"b1","spawnDepth":1,"requestShape":"background"}`)
	writeFile(t, filepath.Join(dir, "agent-an1.meta.json"), `{"agentType":"Explore","description":"its own helper","toolUseId":"x","spawnDepth":2,"parentAgentId":"ab1"}`)

	o, _ := overviewOf(p, "claude", "")
	if len(o.Subagents) != 3 {
		t.Fatalf("rows %+v", o.Subagents)
	}
	bg, own, fg := o.Subagents[0], o.Subagents[1], o.Subagents[2] // running first
	if own.ID != "an1" || own.Parent != "ab1" || own.Call != "" || own.Status != "running" {
		t.Fatalf("a sub-agent's own %+v", own)
	}
	if bg.ID != "ab1" || bg.Status != "running" || !bg.Background || bg.Call != "tool:b1" || bg.Turn != "turn-0" || bg.Name != "Fix the bug" || bg.Type != "general-purpose" {
		t.Fatalf("background row %+v", bg)
	}
	if fg.ID != "af1" || fg.Status != "done" || fg.Background || fg.Call != "tool:f1" || fg.Type != "Explore" {
		t.Fatalf("foreground row %+v", fg)
	}
	if fg.CallAt <= fg.At || bg.CallAt <= fg.CallAt || bg.At != fg.At || own.CallAt != 0 {
		t.Fatalf("calls within a single turn need their own offsets: %+v", o.Subagents)
	}
	if again, _ := overviewOf(p, "claude", o.V); !again.Same {
		t.Fatalf("unchanged: %+v", again)
	}
	tr := newTranscript(p, "claude")
	tr.update()
	if m := findTool(tr.msgs, "tool:b1"); m == nil || m.Status != "running" || !m.Subagent.Background {
		t.Fatalf("launched card %+v", m)
	}

	// My next message closes its turn: the call runs on there, for the chat and the list alike.
	st, _ := os.Stat(p)
	appendLines(t, p, `{"type":"user","message":{"content":"next"}}`)
	if o, _ := overviewOf(p, "claude", ""); o.Subagents[0].Status != "running" {
		t.Fatalf("closed turn %+v", o.Subagents)
	}
	if m := pagedCall(t, p, st.Size()); m == nil || m.Status != "running" {
		t.Fatalf("closed turn's card %+v", m)
	}
	// Its notice: done in the list and on the card, the turn grouped again around it.
	appendLines(t, p,
		`{"type":"user","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification>\n<task-id>ab1</task-id>\n<tool-use-id>b1</tool-use-id>\n<status>completed</status>\n</task-notification>"}}`,
	)
	o2, _ := overviewOf(p, "claude", o.V)
	if o2.Same || slices.ContainsFunc(o2.Subagents, func(s subagentRow) bool { return s.Status != "done" }) { // its own with it
		t.Fatalf("after the notice %+v", o2.Subagents)
	}
	if len(o2.Turns) != 2 || o2.Turns[1].ID == "" || st.Size() == 0 {
		t.Fatalf("turns %+v", o2.Turns)
	}
	tr = newTranscript(p, "claude")
	tr.update()
	if m := findTool(tr.msgs, "tool:b1"); m.Status != "done" {
		t.Fatalf("settled card %+v", m)
	}
	// A page of the first turn alone gets its card settled by the notice logged past it.
	if call := pagedCall(t, p, st.Size()); call == nil || call.Status != "done" {
		t.Fatalf("paged card %+v", call)
	}
	// A failed one is an error; one stopped by hand is interrupted.
	for status, want := range map[string]string{"failed": "error", "killed": "interrupted"} {
		q := filepath.Join(t.TempDir(), "s.jsonl")
		appendLines(t, q,
			claudeToolUse("b2", "Agent", `{"description":"x","prompt":"y"}`),
			`{"type":"user","message":{"content":[{"tool_use_id":"b2","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched"}}`,
			`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"<task-notification><tool-use-id>b2</tool-use-id><status>`+status+`</status></task-notification>"}}`,
		)
		tq := newTranscript(q, "claude")
		tq.update()
		if m := findTool(tq.msgs, "tool:b2"); m.Status != want {
			t.Fatalf("%s: %+v", status, m)
		}
	}

	// Its own log reads as a chat: sidechain lines; a fork opens with its parent's call and directive.
	writeFile(t, filepath.Join(dir, "agent-ab1.jsonl"), strings.Join([]string{
		`{"type":"fork-context-ref","agentId":"ab1","contextLength":12}`,
		`{"parentUuid":null,"isSidechain":true,"type":"assistant","message":{"id":"m0","content":[{"type":"tool_use","id":"b1","name":"Agent","input":{"subagent_type":"fork","prompt":"fix"}}]}}`,
		`{"parentUuid":"u0","isSidechain":true,"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b1","content":"Fork started"},{"type":"text","text":"<fork-boilerplate>\nYou are a worker fork.\n</fork-boilerplate>\n\nYour directive: fix the parser"}]}}`,
		`{"parentUuid":"u1","isSidechain":true,"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"r1","name":"Read","input":{"file_path":"/w/a.go"}}]}}`,
		`{"parentUuid":"u2","isSidechain":true,"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"r1","content":"ok"}]}}`,
		`{"parentUuid":"u3","isSidechain":true,"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"fixed"}]}}`,
	}, "\n")+"\n")
	// One still running reads live: its call in flight runs, where an ended session's stopped.
	writeFile(t, filepath.Join(dir, "agent-af1.jsonl"), strings.Join([]string{
		`{"parentUuid":null,"isSidechain":true,"type":"user","message":{"content":"read it"}}`,
		`{"parentUuid":"u0","isSidechain":true,"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"r9","name":"Read","input":{"file_path":"/w/a.go"}}]}}`,
	}, "\n")+"\n")
	writeFile(t, filepath.Join(dir, "agent-af1.meta.json"), `{"agentType":"Explore","description":"Map the parser","toolUseId":"nope","spawnDepth":1}`)
	if m := findTool(subagentPage(t, p, "claude", "af1", false), "tool:r9"); m == nil || m.Status != "running" {
		t.Fatalf("running sub-agent's call %+v", m)
	}
	if m := findTool(subagentPage(t, p, "claude", "af1", true), "tool:r9"); m == nil || m.Status != "interrupted" {
		t.Fatalf("an ended session's %+v", m)
	}
	log, ok := subagentLog(p, "claude", "ab1")
	if !ok {
		t.Fatal("its log")
	}
	if _, ok := subagentLog(p, "claude", "../s"); ok {
		t.Fatal("an id is a name, never a path")
	}
	page, earlier, _ := logPage(log, "claude", 0, 0, earlierPage, false, false)
	var kinds []string
	for _, m := range page {
		kinds = append(kinds, m.Kind+":"+orStr(m.Text, m.Name))
	}
	if earlier != 0 || page[0].Kind != "user" || page[0].Text != "fix the parser" || findTool(page, "tool:b1") != nil || page[len(page)-1].Text != "fixed" {
		t.Fatalf("its own chat %v", kinds)
	}
}

// Codex: a child is a rollout of its own naming its parent; the list finds it among the rollouts of the
// days around its spawn, by its head's parent and start, whatever zone named its file, compressed or
// not; reads its status off its own tail, and its chat shows only its own part, nothing while that is
// not written yet. The spawn's card shows the task by name, never the encrypted brief, and runs till
// the child's final answer.
func TestCodexSubagents(t *testing.T) {
	root := t.TempDir()
	rollout := func(at, id string, shift time.Duration) string { // named for when it began, in local time (shifted: another zone's clock)
		tm, _ := time.Parse(time.RFC3339, at)
		tm = tm.Local().Add(shift)
		return filepath.Join(root, "sessions", tm.Format("2006"), tm.Format("01"), tm.Format("02"), "rollout-"+tm.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	}
	const parentID, childID, zstID, guardID = "01a26bb3-4736-7192-82f3-3a72e61de64f", "01a26bb7-9067-7101-8011-526bece43ffe", "01a26bb7-1111-7101-8011-526bece43ffe", "01a26bb8-0000-7101-8011-526bece43ffe"
	parent := rollout("2026-12-12T19:20:41Z", parentID, 0)
	head := `{"type":"session_meta","payload":{"id":"` + parentID + `","timestamp":"2026-12-12T19:20:41Z","source":"vscode"}}`
	ask := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"parent ask"}]}}`
	spawn := func(call, task, at string) string {
		return `{"timestamp":"` + at + `","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","arguments":"{\"task_name\":\"` + task + `\",\"message\":\"gAAAAABrHZ-l6TaI_eMiJBbetIb9Ecjw\"}","call_id":"` + call + `"}}` + "\n" +
			`{"type":"response_item","payload":{"type":"function_call_output","call_id":"` + call + `","output":"{\"task_name\":\"/root/` + task + `\"}"}}`
	}
	writeFile(t, parent, strings.Join([]string{head, ask, spawn("c1", "usecases", "2026-12-12T19:25:21Z")}, "\n")+"\n")
	childHead := func(id, task, at string, ord int) string {
		return fmt.Sprintf(`{"ordinal":0,"type":"session_meta","payload":{"id":"%s","timestamp":"%s","subagent_history_start_ordinal":%d,`+
			`"source":{"subagent":{"thread_spawn":{"parent_thread_id":"%s","depth":1,"agent_path":"/root/%s","agent_nickname":"Galileo","agent_role":null}}}}}`, id, at, ord, parentID, task)
	}
	copied := []string{
		`{"ordinal":1,"type":"session_meta","payload":{"id":"` + parentID + `"}}`,
		`{"ordinal":2,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"parent ask"}]}}`,
		`{"ordinal":3,"type":"event_msg","payload":{"type":"turn_aborted"}}`, // the parent's, copied: not the child's
	}
	// Named by a clock 10 hours behind this one's: a day folder before the parent's, a name before it.
	// Its head alone at first: whether a copy follows is not known yet, and asked again.
	child := rollout("2026-12-12T19:25:22Z", childID, -10*time.Hour)
	writeFile(t, child, childHead(childID, "usecases", "2026-12-12T19:25:22Z", 4)+"\n")
	if _, ok := codexChildOf(child).ownStart(); ok {
		t.Fatal("its head alone: its own part not known yet")
	}
	appendLines(t, child, copied...)
	writeFile(t, rollout("2026-12-12T19:26:00Z", guardID, 0),
		`{"type":"session_meta","payload":{"id":"`+guardID+`","source":{"subagent":{"other":"guardian"}}}}`+"\n")

	tr := newTranscript(parent, "codex")
	tr.update()
	m := findTool(tr.msgs, "tool:c1")
	if m == nil || m.Subagent.Role != "usecases" || m.Subagent.Prompt != "" || strings.Contains(m.Summary, "gAAAA") || m.Status != "running" || m.Subagent.ID != "/root/usecases" {
		t.Fatalf("spawn card %+v %+v", m, m.Subagent)
	}

	// Its own part not written yet: it runs, with nothing of its own to show (never the parent's turns).
	o, _ := overviewOf(parent, "codex", "")
	if len(o.Subagents) != 1 {
		t.Fatalf("rows %+v", o.Subagents)
	}
	r := o.Subagents[0]
	if r.ID != childID || r.Name != "usecases" || r.Type != "Galileo" || r.Status != "running" || !r.Background || r.Call != "tool:c1" || r.StartedAt == 0 {
		t.Fatalf("row %+v", r)
	}
	if page := subagentPage(t, parent, "codex", childID, false); len(page) != 0 {
		t.Fatalf("before its own part %+v", page)
	}
	appendLines(t, child,
		`{"timestamp":"2026-12-12T19:25:30Z","ordinal":4,"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"ordinal":5,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"child work"}]}}`,
	)
	page, earlier, _ := logPage(child, "codex", 0, 0, earlierPage, false, false)
	if earlier != 0 || len(page) != 1 || page[0].Text != "child work" {
		t.Fatalf("its own part %+v", page)
	}
	if o2, _ := overviewOf(parent, "codex", ""); o2.Subagents[0].Status != "running" || o2.Subagents[0].ChangedAt != time.Date(2026, 12, 12, 19, 25, 30, 0, time.UTC).UnixMilli() {
		t.Fatalf("running since its task began %+v", o2.Subagents)
	}

	// Its finish being written: no word yet. Then far back: a long last message, and long lines past it,
	// are read back over.
	big := strings.Repeat("x", 600<<10)
	appendLog(t, child, `{"timestamp":"2026-12-12T19:28:00Z","ordinal":6,"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"`+big[:1000])
	if o, _ := overviewOf(parent, "codex", ""); o.Subagents[0].Status != "running" {
		t.Fatalf("a finish half written %+v", o.Subagents)
	}
	appendLog(t, child, big[1000:]+`"}}`+"\n")
	appendLines(t, child, `{"ordinal":7,"type":"event_msg","payload":{"type":"token_count","info":"`+big+`"}}`)
	appendLines(t, parent, `{"type":"response_item","payload":{"type":"agent_message","author":"/root/usecases","recipient":"/root","content":[{"type":"input_text","text":"Message Type: FINAL_ANSWER\nTask name: /root\nSender: /root/usecases\nPayload:\nchild work"}]}}`)
	o2, _ := overviewOf(parent, "codex", o.V)
	if o2.Same || o2.Subagents[0].Status != "done" || o2.Subagents[0].ChangedAt != time.Date(2026, 12, 12, 19, 28, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("after its answer, as of its finish %+v", o2.Subagents)
	}
	tr = newTranscript(parent, "codex")
	tr.update()
	if m := findTool(tr.msgs, "tool:c1"); m.Status != "done" {
		t.Fatalf("settled spawn %+v", m)
	}
	if log, ok := subagentLog(parent, "codex", childID); !ok || log != child {
		t.Fatalf("its log %q", log)
	}
	if _, ok := subagentLog(parent, "codex", guardID); ok {
		t.Fatal("the guardian is no sub-agent to list")
	}

	// A second child, compressed as Codex archives it: found, read and paged decompressed.
	appendLines(t, parent, spawn("c2", "review", "2026-12-12T19:30:00Z"))
	zst := rollout("2026-12-12T19:30:01Z", zstID, 0)
	writeFile(t, zst, strings.Join(append([]string{childHead(zstID, "review", "2026-12-12T19:30:01Z", 4)}, append(copied,
		`{"ordinal":4,"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"ordinal":5,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reviewed"}]}}`,
		`{"ordinal":6,"type":"event_msg","payload":{"type":"task_complete","error":{"message":"boom"}}}`)...), "\n")+"\n")
	zst = cxCompress(t, zst)
	o3, _ := overviewOf(parent, "codex", "")
	var zr *subagentRow
	for i := range o3.Subagents {
		if o3.Subagents[i].ID == zstID {
			zr = &o3.Subagents[i]
		}
	}
	if zr == nil || zr.Status != "error" || zr.Call != "tool:c2" {
		t.Fatalf("compressed child %+v", o3.Subagents)
	}
	if page := subagentPage(t, parent, "codex", zstID, false); len(page) != 2 || page[0].Text != "reviewed" {
		t.Fatalf("compressed child's own part %+v", page)
	}

	// An older Codex's child copies nothing (its start ordinal past its end, no path, its task in plain
	// text): all of it is its own, named by its nickname, its call by its thread id.
	const oldID = "01a26bb9-2222-7101-8011-526bece43ffe"
	appendLines(t, parent,
		`{"timestamp":"2026-12-12T19:40:00Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","arguments":"{\"message\":\"draw it\"}","call_id":"c3"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c3","output":"{\"agent_id\":\"`+oldID+`\"}"}}`)
	writeFile(t, rollout("2026-12-12T19:40:01Z", oldID, 0), strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"` + oldID + `","timestamp":"2026-12-12T19:40:01Z","subagent_history_start_ordinal":64,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"` + parentID + `","depth":1,"agent_path":null,"agent_nickname":"Archimedes","agent_role":"worker"}}}}}`,
		`{"ordinal":1,"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"ordinal":2,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"draw it"}]}}`,
		`{"ordinal":3,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"drawn"}]}}`,
		`{"timestamp":"2026-12-12T19:41:00Z","ordinal":4,"type":"event_msg","payload":{"type":"task_complete"}}`,
	}, "\n")+"\n")
	o4, _ := overviewOf(parent, "codex", "")
	var or *subagentRow
	for i := range o4.Subagents {
		if o4.Subagents[i].ID == oldID {
			or = &o4.Subagents[i]
		}
	}
	if or == nil || or.Name != "Archimedes" || or.Type != "worker" || or.Status != "done" || or.Call != "tool:c3" {
		t.Fatalf("an older child %+v", or)
	}
	if page := subagentPage(t, parent, "codex", oldID, false); len(page) != 2 || page[0].Text != "draw it" || page[1].Text != "drawn" {
		t.Fatalf("an older child's log %+v", page)
	}
}

// The children of a parent are looked for incrementally: a day's folder is listed again only once it
// changes, and the heads read stay bounded, one going at a time, never all of them.
func TestCodexChildrenIncremental(t *testing.T) {
	day := filepath.Join(t.TempDir(), "sessions", "2026", "12", "13")
	const parentID = "01a26bb3-4736-7192-82f3-3a72e61de64f"
	parent := filepath.Join(day, "rollout-2026-12-13T03-20-41-"+parentID+".jsonl")
	writeFile(t, parent, `{"type":"session_meta","payload":{"id":"`+parentID+`","source":"vscode"}}`+"\n")
	kid := func(id string) string {
		p := filepath.Join(day, "rollout-2026-12-13T03-25-21-"+id+".jsonl")
		writeFile(t, p, `{"type":"session_meta","payload":{"id":"`+id+`","timestamp":"2026-12-12T19:25:22Z","source":{"subagent":{"thread_spawn":{"parent_thread_id":"`+parentID+`","agent_path":"/root/x"}}}}}`+"\n")
		return p
	}
	since := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)
	kid("01a26bb7-0000-7101-8011-000000000001")
	quiet := time.Now().Add(-time.Hour) // one changed just now is listed again whatever its time
	if err := os.Chtimes(day, quiet, quiet); err != nil {
		t.Fatal(err)
	}
	if n := len(codexChildren(parent, since)); n != 1 {
		t.Fatalf("children %d", n)
	}
	st, _ := os.Stat(day)
	kid("01a26bb7-0000-7101-8011-000000000002")
	if err := os.Chtimes(day, st.ModTime(), st.ModTime()); err != nil { // the folder as last listed
		t.Fatal(err)
	}
	if n := len(codexChildren(parent, since)); n != 1 {
		t.Fatalf("an unchanged folder is not listed again: %d", n)
	}
	later := st.ModTime().Add(time.Second)
	if err := os.Chtimes(day, later, later); err != nil {
		t.Fatal(err)
	}
	if n := len(codexChildren(parent, since)); n != 2 {
		t.Fatalf("a changed folder is: %d", n)
	}
	// One compressed stays, read from its new file; one removed goes.
	first := filepath.Join(day, "rollout-2026-12-13T03-25-21-01a26bb7-0000-7101-8011-000000000001.jsonl")
	zst := cxCompress(t, first)
	os.Remove(filepath.Join(day, "rollout-2026-12-13T03-25-21-01a26bb7-0000-7101-8011-000000000002.jsonl"))
	bump := later.Add(time.Second)
	os.Chtimes(day, bump, bump)
	if kids := codexChildren(parent, since); len(kids) != 1 || kids[0].path != zst {
		t.Fatalf("after compressing one and removing one: %+v", kids)
	}
	// Seen under both names in one listing (its compressed one read last), then that one gone: still there,
	// by the other.
	plain := kid("01a26bb7-0000-7101-8011-000000000003")
	body, _ := os.ReadFile(plain)
	both := cxCompress(t, plain)
	writeFile(t, plain, string(body))
	bump = bump.Add(time.Second)
	os.Chtimes(day, bump, bump)
	if kids := codexChildren(parent, since); len(kids) != 2 || kids[1].path != both {
		t.Fatalf("one thread under two names: %+v", kids)
	}
	os.Remove(both)
	bump = bump.Add(time.Second)
	os.Chtimes(day, bump, bump)
	if kids := codexChildren(parent, since); len(kids) != 2 || kids[1].path != plain {
		t.Fatalf("its compressed one gone: %+v", kids)
	}
	// Its other name another parent's (or begun before): never taken for it. Gone, it goes.
	const fourth = "01a26bb7-0000-7101-8011-000000000004"
	other := filepath.Join(day, "rollout-2026-12-13T03-25-21-"+fourth+".jsonl")
	writeFile(t, other, `{"type":"session_meta","payload":{"id":"`+fourth+`","timestamp":"2026-12-12T19:25:22Z","source":{"subagent":{"thread_spawn":{"parent_thread_id":"01a26bb3-ffff-7192-82f3-3a72e61de64f","agent_path":"/root/y"}}}}}`+"\n")
	ours := cxCompress(t, kid(fourth))
	writeFile(t, other, `{"type":"session_meta","payload":{"id":"`+fourth+`","timestamp":"2026-12-12T19:25:22Z","source":{"subagent":{"thread_spawn":{"parent_thread_id":"01a26bb3-ffff-7192-82f3-3a72e61de64f","agent_path":"/root/y"}}}}}`+"\n")
	bump = bump.Add(time.Second)
	os.Chtimes(day, bump, bump)
	if kids := codexChildren(parent, since); len(kids) != 3 || kids[2].path != ours {
		t.Fatalf("its own, compressed: %+v", kids)
	}
	os.Remove(ours)
	bump = bump.Add(time.Second)
	os.Chtimes(day, bump, bump)
	if kids := codexChildren(parent, since); len(kids) != 2 {
		t.Fatalf("another parent's log taken for it: %+v", kids[len(kids)-1])
	}

	codexHeads.Lock()
	saved := codexHeads.m
	codexHeads.m = map[string]*codexChild{}
	for i := range maxCodexHeads {
		codexHeads.m[fmt.Sprint("/none/", i)] = nil
	}
	codexHeads.Unlock()
	t.Cleanup(func() { codexHeads.Lock(); codexHeads.m = saved; codexHeads.Unlock() })
	if c := codexChildOf(parent); c != nil {
		t.Fatalf("a thread of its own: %+v", c)
	}
	codexHeads.Lock()
	n := len(codexHeads.m)
	codexHeads.Unlock()
	if n != maxCodexHeads {
		t.Fatalf("heads kept: %d", n)
	}
}

// A Claude sub-agent stands as its latest event in the parent's log says, by its id: launched or resumed
// (SendMessage's resumedAgentId) it runs, its notice (by task id, whichever call it names) ends it, unless
// the notice says it waits on its own background work. A message only queued for it changes nothing. Each
// row's time is its latest change (a run's start while it runs); running ones first, then the newest.
func TestClaudeSubagentResumes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	dir := claudeSubagentDir(p)
	writeFile(t, filepath.Join(dir, "agent-ab1.meta.json"), `{"agentType":"general-purpose","description":"Fix it","toolUseId":"b1","spawnDepth":1,"requestShape":"background","finished":true}`)
	writeFile(t, filepath.Join(dir, "agent-ab2.meta.json"), `{"agentType":"Explore","description":"Old one","spawnDepth":1,"finished":true}`)
	writeFile(t, filepath.Join(dir, "agent-ab3.meta.json"), `{"agentType":"Explore","description":"Other","toolUseId":"b3","spawnDepth":1,"requestShape":"background"}`)
	ts := func(min int) string { return fmt.Sprintf("2026-12-21T16:%02d:00Z", min) }
	ms := func(min int) int64 { t, _ := time.Parse(time.RFC3339, ts(min)); return t.UnixMilli() }
	launch := func(call, agent string, min int) []string {
		return []string{
			`{"type":"assistant","timestamp":"` + ts(min) + `","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"Agent","input":{"description":"x","prompt":"y","run_in_background":true}}]}}`,
			`{"type":"user","timestamp":"` + ts(min) + `","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"Async agent launched successfully."}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"` + agent + `"}}`,
		}
	}
	send := func(call, to string, min int, result string) []string {
		return []string{
			`{"type":"assistant","timestamp":"` + ts(min) + `","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"SendMessage","input":{"to":"` + to + `","summary":"more","message":"go on"}}]}}`,
			`{"type":"user","timestamp":"` + ts(min) + `","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"ok"}]},"toolUseResult":` + result + `}`,
		}
	}
	notice := func(call, agent, status, summary string, min int) string {
		return `{"type":"user","timestamp":"` + ts(min) + `","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification>\n<task-id>` + agent +
			`</task-id>\n<tool-use-id>` + call + `</tool-use-id>\n<status>` + status + `</status>\n<summary>` + strings.ReplaceAll(summary, `"`, `\"`) + `</summary>\n</task-notification>"}}`
	}
	resumed := func(agent string) string {
		return `{"success":true,"message":"Resuming agent","resumedAgentId":"` + agent + `"}`
	}
	row := func(id string) subagentRow {
		t.Helper()
		o, _ := overviewOf(p, "claude", "")
		for _, r := range o.Subagents {
			if r.ID == id {
				return r
			}
		}
		t.Fatalf("no row %s", id)
		return subagentRow{}
	}
	call := func() *Message {
		tr := newTranscript(p, "claude")
		tr.update()
		return findTool(tr.msgs, "tool:b1")
	}
	step := func(what, status string, at int64, lines ...string) {
		t.Helper()
		appendLines(t, p, lines...)
		if r := row("ab1"); r.Status != status || r.ChangedAt != at {
			t.Fatalf("%s: %s at %d, want %s at %d", what, r.Status, r.ChangedAt, status, at)
		}
	}
	appendLines(t, p, `{"type":"user","timestamp":"`+ts(0)+`","message":{"content":"go"}}`)
	appendLines(t, p, launch("b3", "ab3", 2)...)
	step("launched", "running", ms(3), launch("b1", "ab1", 3)...)
	step("waiting on its own work", "running", ms(3), notice("b1", "ab1", "completed", `Agent "Fix it" is waiting on its own background work`, 4))
	if m := call(); m.Status != "running" {
		t.Fatalf("its call settled by a notice that it waits: %+v", m)
	}
	step("finished", "done", ms(5), notice("b1", "ab1", "completed", `Agent "Fix it" finished`, 5))
	if m := call(); m.Status != "done" {
		t.Fatalf("its call %+v", m)
	}
	step("resumed", "running", ms(6), send("s1", "ab1", 6, resumed("ab1"))...)
	step("a message queued for it", "running", ms(6), send("s2", "ab1", 7, `{"success":true,"message":"Message queued for delivery to ab1."}`)...)
	step("its resumed run waits on its own work", "running", ms(6), notice("s1", "ab1", "completed", `Agent "Fix it" is waiting on its own background work`, 8))
	if o, _ := overviewOf(p, "claude", ""); o.Subagents[0].ID != "ab1" || o.Subagents[1].ID != "ab3" || o.Subagents[2].ID != "ab2" {
		t.Fatalf("running, the latest begun first: %+v", o.Subagents)
	}
	step("finished again", "done", ms(9), notice("s1", "ab1", "completed", `Agent "Fix it" finished`, 9))
	step("resumed again", "running", ms(10), send("s3", "ab1", 10, resumed("ab1"))...)
	step("failed", "error", ms(11), notice("s3", "ab1", "failed", `Agent "Fix it" failed`, 11))
	if o, _ := overviewOf(p, "claude", ""); o.Subagents[0].ID != "ab3" || o.Subagents[1].ID != "ab1" || o.Subagents[2].ID != "ab2" || o.Subagents[2].Status != "done" {
		t.Fatalf("running first, then the latest change: %+v", o.Subagents)
	}
	// A message to a sub-agent says who for: the chat's card names it.
	tr := newTranscript(p, "claude")
	tr.update()
	if m := findTool(tr.msgs, "tool:s2"); m == nil || m.To != "ab1" {
		t.Fatalf("SendMessage %+v", m)
	}
}

// Background commands: one row per command the log ran in the background, running from its launch till its
// notice (its exit code from it) or its stop. Its output is read only where its own session's tasks go, a
// regular file, its last 64 KiB from a line's start; a sub-agent's linked output is no command.
func TestClaudeBackgroundCommands(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CODE_TMPDIR", root) // Claude Code's temp folder here
	const slug, sess = "-w-proj", "5e551000-0000-4000-8000-000000000001"
	p := filepath.Join(root, "projects", slug, sess+".jsonl")
	tasks := filepath.Join(root, fmt.Sprintf("claude-%d", os.Getuid()), slug, sess, "tasks")
	ts := func(min int) string { return fmt.Sprintf("2026-12-21T17:%02d:00Z", min) }
	ms := func(min int) int64 { t, _ := time.Parse(time.RFC3339, ts(min)); return t.UnixMilli() }
	launch := func(call, id, desc, cmd, path string, min int) []string {
		return []string{
			`{"type":"assistant","timestamp":"` + ts(min) + `","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"Bash","input":{"command":"` + cmd + `","description":"` + desc + `","run_in_background":true}}]}}`,
			`{"type":"user","timestamp":"` + ts(min) + `","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"Command running in background with ID: ` + id + `. Output is being written to: ` + path + `. You will be notified"}]},"toolUseResult":{"backgroundTaskId":"` + id + `","backgroundOutputPath":"` + path + `"}}`,
		}
	}
	notice := func(id, status, summary string, min int) string {
		return `{"type":"user","timestamp":"` + ts(min) + `","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification>\n<task-id>` + id +
			`</task-id>\n<status>` + status + `</status>\n<summary>` + strings.ReplaceAll(summary, `"`, `\"`) + `</summary>\n</task-notification>"}}`
	}
	out := func(id string) string { return filepath.Join(tasks, id+".output") }
	writeFile(t, out("bok123"), "built\n")
	writeFile(t, out("bfail1"), "boom\n")
	big := strings.Repeat("line of output\n", 6000) + "last line\n" // ~90 KiB
	writeFile(t, out("brun12"), big)
	// A sub-agent's output in the same folder is a link to its log.
	writeFile(t, filepath.Join(root, "agent.jsonl"), "{}\n")
	if err := os.Symlink(filepath.Join(root, "agent.jsonl"), out("aagent1")); err != nil {
		t.Fatal(err)
	}
	// Another session's tasks: a path the log names that is not this session's.
	elsewhere := filepath.Join(root, fmt.Sprintf("claude-%d", os.Getuid()), slug, "other-session", "tasks", "bevil1.output")
	writeFile(t, elsewhere, "secret\n")
	lines := []string{`{"type":"user","timestamp":"` + ts(0) + `","message":{"content":"go"}}`}
	lines = append(lines, launch("u1", "bok123", "Build it", "go build ./...", out("bok123"), 1)...)
	lines = append(lines, launch("u2", "bfail1", "Test it", "go test ./...", out("bfail1"), 2)...)
	lines = append(lines, launch("u3", "bstop1", "", "sleep 600\\necho done", out("bstop1"), 3)...)
	lines = append(lines, launch("u4", "brun12", "Watch it", "tail -f x", out("brun12"), 4)...)
	lines = append(lines, launch("u5", "aagent1", "an agent", "x", out("aagent1"), 5)...)
	lines = append(lines, launch("u6", "bevil1", "Elsewhere", "cat", elsewhere, 6)...)
	lines = append(lines,
		notice("bok123", "completed", `Background command "Build it" completed (exit code 0)`, 7),
		notice("bfail1", "failed", `Background command "Test it" failed with exit code 2`, 8),
		`{"type":"assistant","timestamp":"`+ts(9)+`","message":{"id":"a-u7","content":[{"type":"tool_use","id":"u7","name":"TaskStop","input":{"task_id":"bstop1"}}]}}`,
		`{"type":"user","timestamp":"`+ts(9)+`","message":{"content":[{"tool_use_id":"u7","type":"tool_result","content":"{\"message\":\"Successfully stopped task: bstop1\"}"}]}}`,
	)
	writeFile(t, p, strings.Join(lines, "\n")+"\n")

	o, _ := overviewOf(p, "claude", "")
	got := map[string]commandRow{}
	var order []string
	for _, c := range o.Commands {
		got[c.ID], order = c, append(order, c.ID)
	}
	if _, ok := got["aagent1"]; ok || len(o.Commands) != 5 {
		t.Fatalf("a sub-agent's linked output listed as a command: %v", order)
	}
	exit := func(c commandRow) int {
		if c.Exit == nil {
			return -1
		}
		return *c.Exit
	}
	for id, want := range map[string]struct {
		status string
		exit   int
		at     int64
	}{
		"bok123": {"done", 0, ms(7)}, "bfail1": {"error", 2, ms(8)}, "bstop1": {"stopped", -1, ms(9)}, "brun12": {"running", -1, ms(4)}, "bevil1": {"running", -1, ms(6)},
	} {
		if c := got[id]; c.Status != want.status || exit(c) != want.exit || c.ChangedAt != want.at {
			t.Fatalf("%s: %+v (exit %d), want %+v", id, c, exit(c), want)
		}
	}
	if got["bstop1"].Command != "sleep 600" || got["bok123"].Description != "Build it" || got["bok123"].StartedAt != ms(1) {
		t.Fatalf("rows %+v", got)
	}
	if order[0] != "bevil1" || order[1] != "brun12" || order[2] != "bstop1" {
		t.Fatalf("running first, then the latest change: %v", order)
	}
	page := func(id string) (int, map[string]any) {
		w := httptest.NewRecorder()
		writeSubagentPage(w, httptest.NewRequest("GET", "/x?task="+id, nil), p, "claude", false)
		var r map[string]any
		json.Unmarshal(w.Body.Bytes(), &r)
		return w.Code, r
	}
	if code, r := page("bok123"); code != 200 || r["output"] != "built\n" || r["truncated"] != false || r["command"] != "go build ./..." || r["exit"] != float64(0) {
		t.Fatalf("a command's page: %d %v", code, r)
	}
	if _, r := page("brun12"); r["truncated"] != true || !strings.HasPrefix(r["output"].(string), "line of output\n") || !strings.HasSuffix(r["output"].(string), "last line\n") || len(r["output"].(string)) > taskOutputTail {
		t.Fatalf("a long output: its end, from a line's start: %v %d", r["truncated"], len(r["output"].(string)))
	}
	if code, r := page("bevil1"); code != 200 || r["output"] != "" {
		t.Fatalf("an output elsewhere is never read: %v", r)
	}
	if code, _ := page("aagent1"); code != 404 {
		t.Fatalf("no command: %d", code)
	}
	if claudeTaskOutput(p, "bok123", filepath.Join(tasks, "..", "tasks", "bok123.output")) != out("bok123") || claudeTaskOutput(p, "bok123", out("bfail1")) != "" || claudeTaskOutput(p, "../x12", out("bok123")) != "" {
		t.Fatal("output paths")
	}
	// The same tree under a folder Claude Code keeps no temp files in: never read.
	other := t.TempDir()
	odd := filepath.Join(other, fmt.Sprintf("claude-%d", os.Getuid()), slug, sess, "tasks", "bok123.output")
	writeFile(t, odd, "x\n")
	if claudeTaskOutput(p, "bok123", odd) != "" {
		t.Fatal("a root that is no Claude temp folder")
	}
	// A tasks folder that is a link (to the right place, even): never read through.
	t.Setenv("CLAUDE_CODE_TMPDIR", other)
	real := filepath.Join(other, "elsewhere")
	writeFile(t, filepath.Join(real, "bok123.output"), "x\n")
	os.RemoveAll(filepath.Dir(odd))
	if err := os.Symlink(real, filepath.Dir(odd)); err != nil {
		t.Fatal(err)
	}
	if claudeTaskOutput(p, "bok123", odd) != "" {
		t.Fatal("a linked tasks folder")
	}
	// A long output whose last 64 KiB start right at a line: that line kept whole.
	whole := filepath.Join(t.TempDir(), "o")
	rec := strings.Repeat("y", taskOutputTail-1) + "\n"
	writeFile(t, whole, "x\n"+rec)
	if got, cut, ok := readTaskOutput(whole); !ok || !cut || got != rec {
		t.Fatalf("a window starting at a line: %d bytes, cut %v", len(got), cut)
	}
}

// A notice belongs to the run it names: one of a run before the latest resume (delivered after it, as
// d744ae02's was) only ends that run; one naming none is ordered by when it was sent (its enqueue's time)
// against the latest resume. A notice only enqueued, never delivered, is taken in all the same, once with
// its later delivery, and starts no turn of the chat.
func TestClaudeTaskNoticeOrder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeFile(t, filepath.Join(claudeSubagentDir(p), "agent-ag1.meta.json"), `{"agentType":"general-purpose","description":"Fix it","toolUseId":"c0","spawnDepth":1,"requestShape":"background"}`)
	at := func(s string) int64 { t, _ := time.Parse(time.RFC3339, "2026-12-21T"+s+"Z"); return t.UnixMilli() }
	body := func(id, call, status, summary string) string {
		n := `<task-notification>\n<task-id>` + id + `</task-id>\n`
		if call != "" {
			n += `<tool-use-id>` + call + `</tool-use-id>\n`
		}
		return n + `<status>` + status + `</status>\n<summary>` + strings.ReplaceAll(summary, `"`, `\"`) + `</summary>\n</task-notification>`
	}
	enqueue := func(when, b string) string {
		return `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-21T` + when + `Z","content":"` + b + `"}`
	}
	delivered := func(when, b string) string { // as a queued command: stamped when it was sent
		return `{"type":"attachment","timestamp":"2026-12-21T` + when + `Z","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"` + b + `"}}`
	}
	resume := func(call, when string) []string {
		return []string{
			`{"type":"assistant","timestamp":"2026-12-21T` + when + `Z","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"SendMessage","input":{"to":"ag1","message":"go on"}}]}}`,
			`{"type":"user","timestamp":"2026-12-21T` + when + `Z","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"ok"}]},"toolUseResult":{"success":true,"resumedAgentId":"ag1"}}`,
		}
	}
	state := func(what, status string, when int64) {
		t.Helper()
		o, _ := overviewOf(p, "claude", "")
		for _, r := range o.Subagents {
			if r.ID == "ag1" && (r.Status != status || r.ChangedAt != when) {
				t.Fatalf("%s: %s at %d, want %s at %d", what, r.Status, r.ChangedAt, status, when)
			}
		}
	}
	finished := `Agent "Fix it" finished`
	appendLines(t, p,
		`{"type":"user","timestamp":"2026-12-21T09:00:00Z","message":{"content":"go"}}`,
		`{"type":"assistant","timestamp":"2026-12-21T09:00:01Z","message":{"id":"a-c0","content":[{"type":"tool_use","id":"c0","name":"Agent","input":{"description":"Fix it","prompt":"x","run_in_background":true}}]}}`,
		`{"type":"user","timestamp":"2026-12-21T09:00:01Z","message":{"content":[{"tool_use_id":"c0","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"ag1"}}`,
	)
	appendLines(t, p, resume("s1", "10:14:52")...)
	state("resumed", "running", at("10:14:52"))
	// s1's run ends (enqueued 10:15:14); s2 resumes it (10:15:30); then s1's notice is delivered.
	appendLines(t, p, enqueue("10:15:14", body("ag1", "s1", "completed", finished)))
	state("its run ended", "done", at("10:15:14"))
	appendLines(t, p, resume("s2", "10:15:30")...)
	appendLines(t, p, delivered("10:15:14", body("ag1", "s1", "completed", finished)))
	state("the last run's notice, delivered after a resume", "running", at("10:15:30"))
	// The same, delivered with no enqueue before it: still the last run's, by the call it names.
	appendLines(t, p, delivered("10:15:20", body("ag1", "s1", "completed", `Agent "Fix it" finished again`)))
	state("a notice naming an earlier run", "running", at("10:15:30"))
	// One naming no call, sent before the latest resume: an earlier run's too.
	appendLines(t, p, delivered("10:15:25", body("ag1", "", "completed", `Agent "Fix it" done`)))
	state("a notice naming none, sent before the resume", "running", at("10:15:30"))
	// s2's run ends.
	appendLines(t, p, enqueue("10:34:09", body("ag1", "s2", "completed", finished)), delivered("10:34:09", body("ag1", "s2", "completed", finished)))
	state("its latest run ended", "done", at("10:34:09"))

	// Commands whose notices were only enqueued: killed, completed. One enqueued then delivered counts once,
	// from its enqueue; none starts a turn of the chat.
	q := filepath.Join(t.TempDir(), "q.jsonl")
	bash := func(call, id, when string) []string {
		return []string{
			`{"type":"assistant","timestamp":"2026-12-21T` + when + `Z","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"Bash","input":{"command":"sleep 9","description":"` + id + `","run_in_background":true}}]}}`,
			`{"type":"user","timestamp":"2026-12-21T` + when + `Z","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"started"}]},"toolUseResult":{"backgroundTaskId":"` + id + `","backgroundOutputPath":"/nowhere/` + id + `.output"}}`,
		}
	}
	lines := []string{`{"type":"user","timestamp":"2026-12-21T11:00:00Z","message":{"content":"go"}}`}
	lines = append(lines, bash("k1", "bkill1", "11:00:01")...)
	lines = append(lines, bash("k2", "bdone1", "11:00:02")...)
	lines = append(lines, bash("k3", "btwice", "11:00:03")...)
	lines = append(lines,
		enqueue("11:01:00", body("bkill1", "k1", "killed", `Background command "bkill1" was stopped`)),
		enqueue("11:02:00", body("bdone1", "k2", "completed", `Background command "bdone1" completed (exit code 0)`)),
		enqueue("11:03:00", body("btwice", "k3", "completed", `Background command "btwice" completed (exit code 0)`)),
		`{"type":"assistant","timestamp":"2026-12-21T11:03:01Z","message":{"id":"m9","content":[{"type":"text","text":"still mine"}]}}`,
		`{"type":"user","timestamp":"2026-12-21T11:09:00Z","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"`+body("btwice", "k3", "completed", `Background command "btwice" completed (exit code 0)`)+`"}}`,
	)
	writeFile(t, q, strings.Join(lines, "\n")+"\n")
	o, _ := overviewOf(q, "claude", "")
	got := map[string]commandRow{}
	for _, c := range o.Commands {
		got[c.ID] = c
	}
	if got["bkill1"].Status != "stopped" || got["bdone1"].Status != "done" || got["btwice"].Status != "done" || got["btwice"].ChangedAt != at("11:03:00") {
		t.Fatalf("enqueued notices %+v", got)
	}
	tr := newTranscript(q, "claude")
	tr.update()
	if len(tr.enqueued) != 2 {
		t.Fatalf("retained %d task notices, want only the two still queued", len(tr.enqueued))
	}
	for _, m := range tr.msgs {
		if m.Text == "still mine" && m.background {
			t.Fatal("an enqueued notice started a turn of its own")
		}
	}
}

// Each notice counts once, its enqueue and its own delivery together (the delivery bears the enqueue's
// time: sentAtMs, or a queued command's timestamp): two runs ending alike both count. A message of mine
// queued with a task's tags in it is no notice. A command's notice enqueued before its launch's result is
// in waits for it. An output one byte over the end shown is cut.
func TestClaudeTaskNoticeInstances(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeFile(t, filepath.Join(claudeSubagentDir(p), "agent-ag2.meta.json"), `{"agentType":"general-purpose","description":"Twice","toolUseId":"c0","spawnDepth":1,"requestShape":"background"}`)
	writeFile(t, filepath.Join(claudeSubagentDir(p), "agent-ag3.meta.json"), `{"agentType":"general-purpose","description":"Quoted","toolUseId":"c9","spawnDepth":1,"requestShape":"background"}`)
	stamp := func(s string) string { return "2026-12-21T" + s + "Z" }
	ms := func(s string) int64 { t, _ := time.Parse(time.RFC3339, stamp(s)); return t.UnixMilli() }
	note := `<task-notification>\n<task-id>ag2</task-id>\n<status>completed</status>\n<summary>Agent \"Twice\" finished</summary>\n</task-notification>`
	enqueue := func(when, b string) string {
		return `{"type":"queue-operation","operation":"enqueue","timestamp":"` + stamp(when) + `","content":"` + b + `"}`
	}
	deliver := func(when, sent, b string) string {
		return fmt.Sprintf(`{"type":"user","timestamp":"%s","sentAtMs":%d,"isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"%s"}}`, stamp(when), ms(sent), b)
	}
	launch := func(call, agent, when string) []string {
		return []string{
			`{"type":"assistant","timestamp":"` + stamp(when) + `","message":{"id":"a-` + call + `","content":[{"type":"tool_use","id":"` + call + `","name":"Agent","input":{"description":"x","prompt":"y","run_in_background":true}}]}}`,
			`{"type":"user","timestamp":"` + stamp(when) + `","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"` + agent + `"}}`,
		}
	}
	row := func(id string) subagentRow {
		o, _ := overviewOf(p, "claude", "")
		for _, r := range o.Subagents {
			if r.ID == id {
				return r
			}
		}
		return subagentRow{}
	}
	appendLines(t, p, `{"type":"user","timestamp":"`+stamp("09:00:00")+`","message":{"content":"go"}}`)
	appendLines(t, p, launch("c0", "ag2", "09:00:01")...)
	appendLines(t, p, launch("c9", "ag3", "09:00:02")...)
	appendLines(t, p, enqueue("09:10:00", note), deliver("09:10:05", "09:10:00", note))
	if r := row("ag2"); r.Status != "done" || r.ChangedAt != ms("09:10:00") {
		t.Fatalf("its first run's end: %+v", r)
	}
	appendLines(t, p,
		`{"type":"assistant","timestamp":"`+stamp("09:20:00")+`","message":{"id":"a-s1","content":[{"type":"tool_use","id":"s1","name":"SendMessage","input":{"to":"ag2","message":"again"}}]}}`,
		`{"type":"user","timestamp":"`+stamp("09:20:00")+`","message":{"content":[{"tool_use_id":"s1","type":"tool_result","content":"ok"}]},"toolUseResult":{"success":true,"resumedAgentId":"ag2"}}`,
	)
	if r := row("ag2"); r.Status != "running" {
		t.Fatalf("resumed: %+v", r)
	}
	appendLines(t, p, enqueue("09:30:00", note), deliver("09:30:04", "09:30:00", note))
	if r := row("ag2"); r.Status != "done" || r.ChangedAt != ms("09:30:00") {
		t.Fatalf("its second run's end, worded the same: %+v", r)
	}
	// Waiting on its own background work, then reported complete by a task_status (as a59f3712's was): done.
	// One reported before the latest resume is that run's.
	status := func(when, st string) string {
		return `{"type":"attachment","timestamp":"` + stamp(when) + `","attachment":{"type":"task_status","taskId":"ag2","taskType":"local_agent","status":"` + st + `"}}`
	}
	wait := `<task-notification>\n<task-id>ag2</task-id>\n<status>completed</status>\n<summary>Agent \"Twice\" is waiting on its own background work</summary>\n</task-notification>`
	appendLines(t, p,
		`{"type":"assistant","timestamp":"`+stamp("09:40:00")+`","message":{"id":"a-s2","content":[{"type":"tool_use","id":"s2","name":"SendMessage","input":{"to":"ag2","message":"more"}}]}}`,
		`{"type":"user","timestamp":"`+stamp("09:40:00")+`","message":{"content":[{"tool_use_id":"s2","type":"tool_result","content":"ok"}]},"toolUseResult":{"success":true,"resumedAgentId":"ag2"}}`,
		status("09:35:00", "completed"), enqueue("09:41:00", wait), status("09:41:30", "running"))
	if r := row("ag2"); r.Status != "running" || r.ChangedAt != ms("09:40:00") {
		t.Fatalf("waiting on its own work: %+v", r)
	}
	appendLines(t, p, status("09:45:00", "completed"))
	if r := row("ag2"); r.Status != "done" || r.ChangedAt != ms("09:45:00") {
		t.Fatalf("reported complete: %+v", r)
	}
	appendLines(t, p, status("09:50:00", "completed")) // a snapshot of its state, told again
	if r := row("ag2"); r.Status != "done" || r.ChangedAt != ms("09:45:00") {
		t.Fatalf("a finish told again moved its time: %+v", r)
	}
	// A message of mine, queued while it worked, quoting a task's tags: no notice.
	appendLines(t, p, enqueue("09:31:00", `帮我分析 <task-id>ag3</task-id><status>failed</status>`))
	if r := row("ag3"); r.Status != "running" {
		t.Fatalf("a queued message of mine taken for a notice: %+v", r)
	}

	// A command's notice enqueued between its call and the result that names it.
	q := filepath.Join(t.TempDir(), "q.jsonl")
	cnote := `<task-notification>\n<task-id>bearly1</task-id>\n<tool-use-id>k1</tool-use-id>\n<status>completed</status>\n<summary>Background command \"x\" completed (exit code 0)</summary>\n</task-notification>`
	writeFile(t, q, strings.Join([]string{
		`{"type":"user","timestamp":"` + stamp("10:00:00") + `","message":{"content":"go"}}`,
		`{"type":"assistant","timestamp":"` + stamp("10:00:01") + `","message":{"id":"a-k1","content":[{"type":"tool_use","id":"k1","name":"Bash","input":{"command":"true","description":"x","run_in_background":true}}]}}`,
		enqueue("10:00:02", cnote),
		`{"type":"user","timestamp":"` + stamp("10:00:03") + `","message":{"content":[{"tool_use_id":"k1","type":"tool_result","content":"started"}]},"toolUseResult":{"backgroundTaskId":"bearly1","backgroundOutputPath":"/nowhere/bearly1.output"}}`,
		deliver("10:00:09", "10:00:02", cnote),
	}, "\n")+"\n")
	o, _ := overviewOf(q, "claude", "")
	if len(o.Commands) != 1 || o.Commands[0].Status != "done" || o.Commands[0].ChangedAt != ms("10:00:02") {
		t.Fatalf("a notice before its launch's result: %+v", o.Commands)
	}
	for _, r := range o.Subagents {
		if r.ID == "bearly1" {
			t.Fatal("a command taken for a sub-agent")
		}
	}

	// One byte over the end shown: cut, and never longer than it.
	over := filepath.Join(t.TempDir(), "o")
	writeFile(t, over, strings.Repeat("z", taskOutputTail)+"\n")
	if got, cut, ok := readTaskOutput(over); !ok || !cut || got != strings.Repeat("z", taskOutputTail-1)+"\n" {
		t.Fatalf("an output one byte over, no whole line after the cut: its tail (%d bytes), cut %v", len(got), cut)
	}
	// Cut in the middle of a character, no line after it: from the next character's start.
	wide := filepath.Join(t.TempDir(), "w")
	writeFile(t, wide, "\n"+strings.Repeat("中", 30000))
	if got, cut, _ := readTaskOutput(wide); !cut || !utf8.ValidString(got) || len(got) != taskOutputTail-1 || !strings.HasSuffix(got, "中") {
		t.Fatalf("a cut inside a character: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}

	// Every notice of a command before its launch's result counts (a status report, then its end), and it
	// starts when its call was made: never ending before it began. Its end told again keeps its time.
	r := filepath.Join(t.TempDir(), "r.jsonl")
	end := `<task-notification>\n<task-id>bearly2</task-id>\n<tool-use-id>k5</tool-use-id>\n<status>completed</status>\n<summary>Background command \"y\" completed (exit code 0)</summary>\n</task-notification>`
	writeFile(t, r, strings.Join([]string{
		`{"type":"user","timestamp":"` + stamp("14:33:00") + `","message":{"content":"go"}}`,
		`{"type":"assistant","timestamp":"` + stamp("14:33:13") + `","message":{"id":"a-k5","content":[{"type":"tool_use","id":"k5","name":"Bash","input":{"command":"true","description":"y","run_in_background":true}}]}}`,
		`{"type":"attachment","timestamp":"` + stamp("14:33:14") + `","attachment":{"type":"task_status","taskId":"bearly2","taskType":"local_bash","status":"running"}}`,
		enqueue("14:33:16", end),
		`{"type":"user","timestamp":"` + stamp("14:33:17") + `","message":{"content":[{"tool_use_id":"k5","type":"tool_result","content":"started"}]},"toolUseResult":{"backgroundTaskId":"bearly2","backgroundOutputPath":"/nowhere/bearly2.output"}}`,
		deliver("14:40:00", "14:33:16", end),
		`{"type":"attachment","timestamp":"` + stamp("14:41:00") + `","attachment":{"type":"task_status","taskId":"bearly2","taskType":"local_bash","status":"completed"}}`,
	}, "\n")+"\n")
	o2, _ := overviewOf(r, "claude", "")
	if len(o2.Commands) != 1 || o2.Commands[0].Status != "done" || o2.Commands[0].StartedAt != ms("14:33:13") || o2.Commands[0].ChangedAt != ms("14:33:16") {
		t.Fatalf("a command's notices before its launch's result: %+v", o2.Commands)
	}
}
