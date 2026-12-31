package calico

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sideUse(id, name, input string) string {
	return `{"parentUuid":"u","isSidechain":true,"timestamp":"2026-12-30T10:00:05Z","type":"assistant","message":{"id":"m` + id + `","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
}

// What a running Claude Code sub-agent is doing and the messages between agents come from the agents' own logs:
// the main one's, and those of its running sub-agents, read on from near their end.
func TestClaudeSubagentsLive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	launched := func(call, id string) string {
		return `{"type":"user","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"` + id + `"}}`
	}
	appendLines(t, p,
		`{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("c1", "Agent", `{"description":"Review","prompt":"x","run_in_background":true}`), launched("c1", "aa1"),
		claudeToolUse("c2", "Agent", `{"description":"Check","prompt":"y","run_in_background":true}`), launched("c2", "aa2"),
		claudeToolUse("s1", "SendMessage", `{"to":"aa1","summary":"rollback first","message":"Look at the rollback part first."}`),
		claudeToolUse("s2", "SendMessage", `{"to":"someone-else","message":"not one of them"}`),
	)
	dir := claudeSubagentDir(p)
	log := func(id string) string { return filepath.Join(dir, "agent-"+id+".jsonl") }
	for id, call := range map[string]string{"aa1": "c1", "aa2": "c2"} {
		writeFile(t, filepath.Join(dir, "agent-"+id+".meta.json"), `{"agentType":"general-purpose","description":"`+map[string]string{"aa1": "Review", "aa2": "Check"}[id]+`","toolUseId":"`+call+`","spawnDepth":1,"requestShape":"background"}`)
	}
	writeFile(t, log("aa1"), sideUse("old", "Read", `{"file_path":"/w/`+strings.Repeat("x", agentTail)+`.go"}`)+"\n") // past its tail
	appendLines(t, log("aa1"),
		sideUse("r1", "Read", `{"file_path":"/w/update.sh"}`),
		sideUse("p1", "TodoWrite", `{"todos":[{"content":"a","status":"pending"}]}`),
		sideUse("s3", "SendMessage", `{"to":"aa2","message":"## Versions match\nall three"}`),
	)
	row := func(o chatOverview, id string) subagentRow {
		for _, s := range o.Subagents {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("no %s in %+v", id, o.Subagents)
		return subagentRow{}
	}
	o, _ := overviewOf(p, "claude", "")
	if d := row(o, "aa1").Doing; d == nil || d.Category != "read" || d.What != "/w/update.sh" {
		t.Fatalf("doing: its latest call, neither its list nor a message: %+v", d)
	}
	if d := row(o, "aa2").Doing; d != nil {
		t.Fatalf("no log yet: %+v", d)
	}
	if n := o.Notes; len(n) != 2 || n[0].From != "" && n[1].From != "" || n[len(n)-1].To != "aa2" && n[0].To != "aa2" {
		t.Fatalf("notes among the agents listed: %+v", n)
	}
	for _, n := range o.Notes {
		if n.From == "" && (n.To != "aa1" || n.Text != "rollback first") || n.From == "aa1" && (n.To != "aa2" || !strings.HasPrefix(n.Text, "## Versions match")) {
			t.Fatalf("note %+v", n)
		}
	}
	if again, _ := overviewOf(p, "claude", o.V); !again.Same {
		t.Fatalf("nothing new: %+v", again)
	}

	// It moves on, and one it launches in turn stands as its log tells.
	writeFile(t, filepath.Join(dir, "agent-ab9.meta.json"), `{"agentType":"Explore","description":"Its own","toolUseId":"c9","spawnDepth":2,"parentAgentId":"aa1","requestShape":"background"}`)
	writeFile(t, log("ab9"), sideUse("g1", "Grep", `{"pattern":"rollback"}`)+"\n")
	appendLines(t, log("aa1"),
		sideUse("c9", "Agent", `{"description":"Its own","prompt":"z","run_in_background":true}`),
		`{"parentUuid":"u","isSidechain":true,"timestamp":"2026-12-30T10:00:06Z",`+strings.TrimPrefix(launched("c9", "ab9"), "{"),
		sideUse("b1", "Bash", `{"command":"go test ./...","description":"Run the tests"}`),
	)
	o2, _ := overviewOf(p, "claude", o.V)
	if d := row(o2, "aa1").Doing; o2.Same || d == nil || d.Category != "command" || d.What != "Run the tests" {
		t.Fatalf("its next call: %+v", d)
	}
	if k := row(o2, "ab9"); k.StartedAt == 0 || k.Parent != "aa1" || k.Status != "running" || k.Call != "" || k.Doing == nil || k.Doing.Category != "search" ||
		k.ChangedAt != time.Date(2026, 12, 30, 10, 0, 6, 0, time.UTC).UnixMilli() {
		t.Fatalf("its own sub-agent: %+v", k)
	}
	appendLines(t, log("aa1"), `{"parentUuid":"u","isSidechain":true,"type":"user","message":{"content":"<task-notification><task-id>ab9</task-id><tool-use-id>c9</tool-use-id><status>completed</status></task-notification>"},"origin":{"kind":"task-notification"}}`)
	if k, _ := overviewOf(p, "claude", ""); row(k, "ab9").Status != "done" || row(k, "aa1").Status != "running" {
		t.Fatalf("its own done: %+v", k.Subagents)
	}

	// Handing back as it ends: that is its answer, and nothing is doing any more.
	appendLines(t, log("aa1"), sideUse("h1", "SubagentHandback", `{"message":"No problem found."}`))
	appendLines(t, p, `{"type":"user","isMeta":true,"origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>aa1</task-id><tool-use-id>c1</tool-use-id><status>completed</status></task-notification>"}}`)
	o3, _ := overviewOf(p, "claude", "")
	delete(overviews.m, "claude\x00"+p) // read anew, its log not among those read on: it began when it did
	if o4, _ := overviewOf(p, "claude", ""); row(o4, "ab9").StartedAt != time.Date(2026, 12, 30, 10, 0, 5, 0, time.UTC).UnixMilli() || row(o4, "ab9").Status != "done" {
		t.Fatalf("its own, read anew: %+v", o4.Subagents)
	}
	if r := row(o3, "aa1"); r.Status != "done" || r.Doing != nil || r.Answer != "No problem found." || len(o3.Notes) != 2 {
		t.Fatalf("over: %+v, notes %+v", r, o3.Notes)
	}
	if r := row(o3, "ab9"); r.Answer != "" {
		t.Fatalf("one that said nothing: %+v", r)
	}
	// Asked again by the main agent, a line its chat shows nothing of, and done with no hand-back: the last it said,
	// never the run before's; that, only when it said nothing.
	asked := `{"parentUuid":"u","isSidechain":true,"type":"user","isMeta":true,"origin":{"kind":"coordinator"},"message":{"content":"The coordinator sent a message while you were working:\nonce more"}}`
	said := func(id, block string) string {
		return `{"parentUuid":"u","isSidechain":true,"type":"assistant","message":{"id":"` + id + `","content":[` + block + `]}}`
	}
	for i, step := range []struct {
		want  string
		lines []string
	}{
		{"No problem found.", []string{asked}},
		{"Still fine.", []string{said("e1", `{"type":"text","text":"Still fine."}`)}},
		{"Fixed now.", []string{asked, said("e2", `{"type":"thinking","thinking":""}`), said("e2", `{"type":"text","text":"Fixed now."}`)}},
	} {
		appendLines(t, log("aa1"), step.lines...)
		if o, _ := overviewOf(p, "claude", ""); row(o, "aa1").Answer != step.want {
			t.Fatalf("answer %d: %q, want %q", i, row(o, "aa1").Answer, step.want)
		}
	}
	// Read again only once the log grew.
	r := &overviewReader{path: p, format: "claude", answers: map[string]agentAnswer{}}
	r.answer("aa1", 0)
	r.answers["aa1"] = agentAnswer{r.answers["aa1"].size, "as read before"}
	if got := r.answer("aa1", 0); got != "as read before" {
		t.Fatalf("read anew: %q", got)
	}
	appendLines(t, log("aa1"), asked)
	if got := r.answer("aa1", 0); got != "Fixed now." {
		t.Fatalf("grown: %q", got)
	}
	if r := overviewReaderOf(p, "claude"); r.live["aa1"] != nil || len(r.live) != 0 {
		t.Fatalf("still reading %v", r.live)
	}
}

// A sub-agent's own no event tells of ends with the one that made it, however deep; one known to run does not.
func TestSettleKids(t *testing.T) {
	rows := []subagentRow{{ID: "c", Parent: "b", Status: "running"}, {ID: "b", Parent: "a", Status: "running"}, {ID: "a", Status: "stopped"},
		{ID: "d", Parent: "e", Status: "running"}, {ID: "e", Status: "running"}, {ID: "f", Parent: "gone", Status: "running"}, {ID: "g", Parent: "a", Status: "running"}}
	settleKids(rows, map[string]agentState{"g": {status: "running"}})
	got := ""
	for _, r := range rows {
		got += r.ID + ":" + r.Status + " "
	}
	if got != "c:stopped b:stopped a:stopped d:running e:running f:running g:running " {
		t.Fatal(got)
	}
}

// How a sub-agent's own stands is told in two logs: its launch in its maker's, its end often in the session's. The
// later one counts, whichever is read first, and one that outlives its maker runs on.
func TestClaudeKidsAcrossLogs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	dir := claudeSubagentDir(p)
	launch := func(call, id, at string) string {
		return `{"timestamp":"2026-12-30T` + at + `Z","parentUuid":"u","isSidechain":true,"type":"user","message":{"content":[{"tool_use_id":"` + call + `","type":"tool_result","content":"launched"}]},"toolUseResult":{"status":"async_launched","agentId":"` + id + `"}}`
	}
	notice := func(id, status, at string) string {
		return `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-30T` + at + `Z","content":"<task-notification><task-id>` + id + `</task-id><status>` + status + `</status></task-notification>"}`
	}
	appendLines(t, p, `{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("c1", "Agent", `{"description":"Maker","prompt":"x","run_in_background":true}`), strings.Replace(launch("c1", "am1", "10:00:00"), `"isSidechain":true,`, "", 1),
		notice("ak1", "completed", "10:05:00")) // logged before its maker's log is first read
	writeFile(t, filepath.Join(dir, "agent-am1.meta.json"), `{"description":"Maker","toolUseId":"c1","spawnDepth":1,"requestShape":"background"}`)
	for _, id := range []string{"ak1", "ak2"} {
		writeFile(t, filepath.Join(dir, "agent-"+id+".meta.json"), `{"description":"`+id+`","toolUseId":"t`+id+`","spawnDepth":2,"parentAgentId":"am1","requestShape":"background"}`)
	}
	writeFile(t, filepath.Join(dir, "agent-am1.jsonl"), strings.Join([]string{
		strings.Replace(sideUse("tak1", "Agent", `{"description":"ak1","prompt":"x"}`), "10:00:05", "10:01:00", 1), launch("tak1", "ak1", "10:01:00"),
		strings.Replace(sideUse("tak2", "Agent", `{"description":"ak2","prompt":"x"}`), "10:00:05", "10:02:00", 1), launch("tak2", "ak2", "10:02:00"),
	}, "\n")+"\n")
	stand := func() string {
		o, _ := overviewOf(p, "claude", "")
		st := map[string]string{}
		for _, s := range o.Subagents {
			st[s.ID] = s.Status
		}
		return st["am1"] + " " + st["ak1"] + " " + st["ak2"]
	}
	if got := stand(); got != "running done running" {
		t.Fatalf("an end told before its launch is read: %s", got)
	}
	appendLines(t, p, notice("am1", "completed", "10:06:00"))
	if got := stand(); got != "done done running" {
		t.Fatalf("outliving its maker: %s", got)
	}
	appendLines(t, p, notice("ak2", "completed", "10:07:00"))
	if got := stand(); got != "done done done" {
		t.Fatalf("then done: %s", got)
	}
}

// Codex logs what agents write each other encrypted: who and whether it is new work is known, not what it says. A
// child's final answer is plain in its own log. Its children's own are rollouts among the same days'.
func TestCodexSubagentsLive(t *testing.T) {
	root := t.TempDir()
	const parentID, childID, kidID = "01a26bb3-4736-7192-82f3-3a72e61de64f", "01a26bb7-9067-7101-8011-526bece43ffe", "01a26bb8-1111-7101-8011-526bece43ffe"
	rollout := func(at, id string) string {
		tm, _ := time.Parse(time.RFC3339, at)
		tm = tm.Local()
		return filepath.Join(root, "sessions", tm.Format("2006"), tm.Format("01"), tm.Format("02"), "rollout-"+tm.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	}
	call := func(id, name, args string) string {
		return `{"timestamp":"2026-12-12T19:26:00Z","type":"response_item","payload":{"type":"function_call","name":"` + name + `","arguments":` + args + `,"call_id":"` + id + `"}}`
	}
	head := func(id, at, up, task string) string {
		return `{"type":"session_meta","payload":{"id":"` + id + `","timestamp":"` + at + `","source":{"subagent":{"thread_spawn":{"parent_thread_id":"` + up + `","agent_path":"` + task + `"}}}}}`
	}
	parent, child, kid := rollout("2026-12-12T19:20:41Z", parentID), rollout("2026-12-12T19:25:22Z", childID), rollout("2026-12-12T19:27:00Z", kidID)
	writeFile(t, parent, strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"` + parentID + `","timestamp":"2026-12-12T19:20:41Z","source":"vscode"}}`,
		`{"timestamp":"2026-12-12T19:25:21Z","type":"response_item","payload":{"type":"function_call","name":"spawn_agent","arguments":"{\"task_name\":\"review\",\"message\":\"gAAAAx\"}","call_id":"c1"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"{\"task_name\":\"/root/review\"}"}}`,
		call("n1", "followup_task", `"{\"target\":\"review\",\"message\":\"gAAAAABrHZ\"}"`),
	}, "\n")+"\n")
	writeFile(t, child, strings.Join([]string{
		head(childID, "2026-12-12T19:25:22Z", parentID, "/root/review"),
		call("x1", "shell", `"{\"command\":[\"bash\",\"-lc\",\"go vet ./...\"]}"`),
		call("n2", "send_message", `"{\"target\":\"/root\",\"message\":\"gAAAAABrHZ\"}"`),
	}, "\n")+"\n")
	writeFile(t, kid, head(kidID, "2026-12-12T19:27:00Z", childID, "/root/review/deep")+"\n")

	o, _ := overviewOf(parent, "codex", "")
	if len(o.Subagents) != 2 || o.Subagents[0].ID != kidID || o.Subagents[0].Parent != childID || o.Subagents[0].Call != "" || o.Subagents[1].Parent != "" {
		t.Fatalf("rows %+v", o.Subagents)
	}
	if d := o.Subagents[1].Doing; d == nil || d.Category != "command" || !strings.Contains(d.What, "go vet") {
		t.Fatalf("doing %+v", d)
	}
	if n := o.Notes; len(n) != 2 || n[0].To != childID || !n[0].Task || n[1].From != childID || n[1].To != "" || n[1].Task || n[0].Text+n[1].Text != "" {
		t.Fatalf("encrypted notes say who, not what: %+v", n)
	}
	appendLines(t, child, `{"timestamp":"2026-12-12T19:28:59Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Looks good."}]}}`,
		`{"timestamp":"2026-12-12T19:29:00Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"Looks good."}}`)
	if o, _ = overviewOf(parent, "codex", o.V); len(o.Subagents) != 2 || o.Subagents[1].Status != "done" || o.Subagents[1].Answer != "Looks good." || len(o.Notes) != 2 {
		t.Fatalf("its final answer %+v", o.Subagents)
	}
}

// What a Codex call written as code does: its command or its file, never the code.
func TestCodexCodeDoing(t *testing.T) {
	for code, want := range map[string]agentDoing{
		"text(await tools.exec_command({cmd:`rg -n 'a' web\ngit status`,workdir:'/w'}))":             {"command", "rg -n 'a' web"},
		"await eval(load('w'))(`git status -sb; git log -1":                                          {"command", "git status -sb; git log -1"},
		`text((await tools.exec_command({cmd:"go test ./..."})).output)`:                             {"command", "go test ./..."},
		"text(await tools.apply_patch(`*** Begin Patch\n*** Update File: web/js/a.js\n@@\n-x":        {"edit", "web/js/a.js"},
		"text(await tools.exec_command({cmd:`cd ${load('home')} && python3 ${load(\"tmp\")}/a.py`})": {"command", "python3 …/a.py"},
		`text(await tools.exec_command({cmd:"echo ${HOME}"}))`:                                       {"command", "echo ${HOME}"},
		"text([load('w'),load('edit')])":                                                             {"command", ""},
	} {
		if got := codexCodeDoing(code); got == nil || *got != want {
			t.Errorf("%s: %+v, want %+v", code, got, want)
		}
	}
	if got := codexCodeDoing("text(await tools.write_stdin({session_id:1,chars:'',yield_time_ms:9}))"); got != nil {
		t.Errorf("waiting for the one before: %+v", got)
	}
}
