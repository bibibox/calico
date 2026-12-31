package calico

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var agyDay = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func agyAt(sec int) string { return agyDay.Add(time.Duration(sec) * time.Second).Format(time.RFC3339) }
func agyMs(sec int) int64  { return agyDay.Add(time.Duration(sec) * time.Second).UnixMilli() }
func agyID(n int) string   { return fmt.Sprintf("%08d-0000-4000-8000-000000000000", n) }

type agyStep map[string]any

func agySay(sec int, text string, calls ...any) agyStep {
	return agyStep{"type": "PLANNER_RESPONSE", "source": "MODEL", "status": "DONE", "created_at": agyAt(sec), "content": text, "tool_calls": calls}
}

func agyCallOf(name string, args map[string]string) any { // each value JSON in a string, as agy logs them
	in := map[string]string{}
	for k, v := range args {
		b, _ := json.Marshal(v)
		in[k] = string(b)
	}
	return map[string]any{"name": name, "args": in}
}

func agyResult(sec int, out string) agyStep {
	return agyStep{"type": "GENERIC", "source": "MODEL", "status": "DONE", "created_at": agyAt(sec), "content": out}
}

func agyTold(sec int, from, text string) agyStep {
	return agyStep{"type": "SYSTEM_MESSAGE", "source": "SYSTEM", "status": "DONE", "created_at": agyAt(sec),
		"content": "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\n[Message] timestamp=" + agyAt(sec) + " sender=" + from + " priority=MESSAGE_PRIORITY_HIGH content=" + text + "\n</SYSTEM_MESSAGE>"}
}

func (s agyStep) with(k, v string) agyStep { s[k] = v; return s }

// agyLog writes steps on the end of the log at p, each numbered as its line is.
func agyLog(t *testing.T, p string, steps ...agyStep) {
	t.Helper()
	was, _ := os.ReadFile(p)
	for i, s := range steps {
		s["step_index"] = strings.Count(string(was), "\n") + i
		b, _ := json.Marshal(s)
		appendLines(t, p, string(b))
	}
}

// An Antigravity session's sub-agents, and theirs: who made whom, how each stands, what it is doing and says, and its
// log to read, all from the folders of the conversations themselves.
func TestAgySubagents(t *testing.T) {
	brain := filepath.Join(t.TempDir(), "brain")
	id, ms, say, call, result, told := agyID, agyMs, agySay, agyCallOf, agyResult, agyTold
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	sys := func(n int, sub ...string) string {
		return filepath.Join(append([]string{brain, id(n), ".system_generated"}, sub...)...)
	}
	log := func(n int) string { return sys(n, "logs", "transcript.jsonl") }
	for _, n := range []int{1, 2, 3, 4, 9} {
		os.MkdirAll(sys(n, "logs"), 0o700)
	}
	card := func(maker, n int, typ, role, state string, sec int) {
		p := sys(maker, "subagents", id(n)+".json")
		writeFile(t, p, js(map[string]any{"conversationId": id(n), "subagentDescriptor": map[string]string{"typeName": typ, "role": role}, "state": "SUBAGENT_STATE_" + state}))
		if err := os.Chtimes(p, agyDay, time.UnixMilli(ms(sec))); err != nil {
			t.Fatal(err)
		}
	}
	mail := func(to int, name string, sec int, text string) {
		writeFile(t, sys(to, "messages", name+".json"), js(map[string]string{"sender": "system", "timestamp": agyAt(sec), "content": text}))
	}
	read := func() (map[string]subagentRow, chatOverview) {
		o, _ := overviewOf(log(1), "agy", "")
		rows := map[string]subagentRow{}
		for _, s := range o.Subagents {
			rows[s.ID] = s
		}
		return rows, o
	}

	agyLog(t, log(1),
		agyStep{"type": "USER_INPUT", "source": "USER_EXPLICIT", "created_at": agyAt(0), "content": "<USER_REQUEST>\ngo\n</USER_REQUEST>"},
		say(1, "", call("invoke_subagent", map[string]string{"Role": "Code Researcher", "TypeName": "research", "Prompt": "Look"}),
			call("swarm", map[string]string{"action": "add", "name": "reviewer", "brief": "Review"})),
		result(2, `Created the following subagent: {"conversationId":  "`+id(2)+`"}`),
		result(3, `{"status":"added","name":"reviewer","conversation_id":"`+id(3)+`"}`),
		say(4, "", call("send_message", map[string]string{"Recipient": id(2), "Message": "Start with the parser."})),
	)
	if rows, _ := read(); len(rows) != 0 {
		t.Fatalf("none has a card yet: %+v", rows)
	}
	card(1, 2, "research", "Code Researcher", "ALIVE", 2)
	card(1, 3, "worker", "Swarm Worker (reviewer)", "ALIVE", 3)
	agyLog(t, log(2), told(2, id(1), "Look at </SYSTEM_MESSAGE> tags"),
		say(5, "", call("read_file", map[string]string{"Path": "/w/parser.go"})), result(6, "ok"),
		say(7, "", call("invoke_subagent", map[string]string{"Role": "Test Finder", "TypeName": "self", "Prompt": "Find"})), result(8, `{"conversationId": "`+id(4)+`"}`),
		say(9, "", call("run_command", map[string]string{"CommandLine": "go test ./...", "toolSummary": "Run the tests"})))
	card(2, 4, "self", "Test Finder", "ALIVE", 8)
	agyLog(t, log(4), told(8, id(2), "Find"), say(9, "", call("send_message", map[string]string{"Recipient": id(2), "Message": "Two so far."})))

	rows, o := read()
	r := rows[id(2)]
	if len(rows) != 3 || o.Kind != "agy" || r.Name != "Code Researcher" || r.Type != "research" || r.Status != "running" || r.Parent != "" || r.StartedAt != ms(2) || r.ChangedAt != ms(2) || r.Turn != "turn-0" || !strings.HasSuffix(r.Call, ":0") {
		t.Fatalf("%d rows, %+v", len(rows), r)
	}
	if r.Doing == nil || r.Doing.Category != "command" || r.Doing.What != "Run the tests" {
		t.Fatalf("doing %+v", r.Doing)
	}
	if w := rows[id(3)]; w.Name != "reviewer" || w.Type != "worker" || w.Status != "running" || w.StartedAt == 0 || !strings.HasSuffix(w.Call, ":1") {
		t.Fatalf("a swarm's, with no log yet: %+v", w)
	}
	if k := rows[id(4)]; k.Parent != id(2) || k.Status != "running" || k.Call != "" || k.StartedAt != ms(8) {
		t.Fatalf("its own sub-agent: %+v", k)
	}
	notes := func(o chatOverview) (s string) {
		for _, n := range o.Notes {
			s += strings.TrimLeft(strings.SplitN(n.From, "-", 2)[0], "0") + ">" + strings.TrimLeft(strings.SplitN(n.To, "-", 2)[0], "0") + ":" + n.Text + "\n"
		}
		return s
	}
	if got := notes(o); got != ">2:Start with the parser.\n4>2:Two so far.\n" {
		t.Fatalf("notes:\n%s", got)
	}

	// Each ends its own way: a reply that calls nothing, a failure the system tells of, killed by its swarm's coordinator.
	agyLog(t, log(4), say(12, "Found two."))
	agyLog(t, log(2), result(10, "ok"), told(12, id(4), "Two."), say(13, "", call("send_message", map[string]string{"Recipient": id(1), "Message": "The parser is fine."})), result(14, "sent"), say(14, "Reported."))
	agyLog(t, log(3), told(4, id(1), "[swarm] new board message #1"), told(4, id(1), "Review"),
		say(15, "", call("post_message", map[string]string{"text": "@coordinator [done] One problem."})), result(16, "posted"))
	rows, o = read()
	for n, end := range map[int]int{2: 14, 4: 12} {
		if s := rows[id(n)]; s.Status != "done" || s.ChangedAt != ms(end) || s.Doing != nil {
			t.Fatalf("done: %+v", s)
		}
	}
	if got := notes(o); !strings.HasSuffix(got, "2>:The parser is fine.\n3>:[done] One problem.\n") {
		t.Fatalf("notes:\n%s", got)
	}
	if got := rows[id(2)].Answer; got != "The parser is fine." { // what it sent its maker, not that it did
		t.Fatalf("answer %q", got)
	}
	agyLog(t, log(2), told(16, id(4), "That is all."), say(17, "Nothing new."))
	if rows, _ = read(); rows[id(2)].Status != "done" || rows[id(2)].Answer != "Nothing new." { // woken by another: never the run before's
		t.Fatalf("answer of the next run %+v", rows[id(2)])
	}
	agyLog(t, log(2), say(18, "", call("send_message", map[string]string{"Recipient": id(1), "Message": "One more thing."})), result(18, "sent"), told(18, id(4), "Me too."), say(19, "Reported again."))
	if rows, _ = read(); rows[id(2)].Answer != "One more thing." { // told by another before it ended: the same run
		t.Fatalf("answer of a run told something meanwhile %+v", rows[id(2)])
	}
	agyLog(t, log(2), told(21, id(4), "Bye."), say(22, "", call("swarm_wait", nil)), result(23, "waiting"))
	if rows, _ = read(); rows[id(2)].Status != "done" || rows[id(2)].Answer != "One more thing." { // on, saying nothing: as before, not that it had reported
		t.Fatalf("answer after a silent run %+v", rows[id(2)])
	}
	agyLog(t, log(2), told(24, id(4), "Still there?"), say(25, "Yes."), told(26, id(4), "Good."), say(27, "", call("swarm_wait", nil)), result(28, "waiting"))
	if rows, _ = read(); rows[id(2)].Answer != "Yes." { // the last run that said something, never one before it
		t.Fatalf("answer after a reply and a silent run %+v", rows[id(2)])
	}
	card(1, 3, "worker", "Swarm Worker (reviewer)", "KILLED", 20)
	if rows, _ = read(); rows[id(3)].Status != "stopped" || rows[id(3)].ChangedAt != ms(20) {
		t.Fatalf("killed: %+v", rows[id(3)])
	}
	mail(1, "m1", 17, `The subagent Swarm Worker (reviewer) (worker) with id "`+id(3)+`" encountered an error and has either stopped or failed to start execution: 429`)
	if rows, _ = read(); rows[id(3)].Status != "error" || rows[id(3)].ChangedAt != ms(17) {
		t.Fatalf("failed before it was killed: %+v", rows[id(3)])
	}

	agyLog(t, log(3), told(21, id(3)+"/task-9", `Task id "`+id(3)+`/task-9" finished with result:`), say(22, "", call("read_file", map[string]string{"Path": "/w/b.go"})))
	if rows, _ = read(); rows[id(3)].Status != "stopped" {
		t.Fatalf("on by itself after it failed, killed all the same: %+v", rows[id(3)])
	}
	card(1, 3, "worker", "Swarm Worker (reviewer)", "ALIVE", 23)
	if rows, _ = read(); rows[id(3)].Status != "running" || rows[id(3)].Doing == nil {
		t.Fatalf("on by itself after it failed: %+v", rows[id(3)])
	}

	// Told more, two run on; agy restarting stops both, theirs too, till told something again.
	agyLog(t, log(2), told(30, id(1), "One more"), say(31, "", call("read_file", map[string]string{"Path": "/w/a.go"})))
	agyLog(t, log(4), told(32, id(2), "Again"))
	if rows, _ = read(); rows[id(2)].Status != "running" || rows[id(2)].ChangedAt != ms(30) || rows[id(2)].StartedAt != ms(2) || rows[id(4)].Status != "running" {
		t.Fatalf("resumed: %+v", rows)
	}
	mail(1, "m2", 40, "[Notice] All your subagents and background tasks have been stopped due to server restart.")
	agyLog(t, log(2), result(41, "canceled"))
	if rows, _ = read(); rows[id(2)].Status != "stopped" || rows[id(2)].ChangedAt != ms(40) || rows[id(4)].Status != "stopped" || rows[id(3)].Status != "stopped" {
		t.Fatalf("all stopped: %+v", rows)
	}
	agyLog(t, log(2), told(50, id(1), "Go on"))
	if rows, _ = read(); rows[id(2)].Status != "running" || rows[id(2)].ChangedAt != ms(50) || rows[id(4)].Status != "stopped" {
		t.Fatalf("one told to go on: %+v", rows)
	}
	agyLog(t, log(4), told(52, id(2), "You too"))
	if rows, _ = read(); rows[id(4)].Status != "running" || rows[id(4)].ChangedAt != ms(52) {
		t.Fatalf("its own told to go on: %+v", rows[id(4)])
	}
	card(1, 2, "research", "Code Researcher", "KILLED", 55)
	if rows, _ = read(); rows[id(2)].Status != "stopped" || rows[id(4)].Status != "stopped" || rows[id(4)].ChangedAt != ms(55) {
		t.Fatalf("killed with its own: %+v", rows)
	}
	mail(1, "m3", 58, "[Notice] All your subagents and background tasks have been stopped due to server restart.")
	if rows, _ = read(); rows[id(2)].ChangedAt != ms(55) || rows[id(4)].ChangedAt != ms(55) {
		t.Fatalf("a restart later on moves neither: %+v", rows)
	}

	// Its process opens with what it was asked; no other conversation is read through it.
	if msgs := subagentPage(t, log(1), "agy", id(3), false); len(msgs) != 3 || msgs[0].Kind != "user" || msgs[0].Text != "Review" || msgs[1].Name != "post_message" {
		t.Fatal(js(msgs))
	}
	if msgs := subagentPage(t, log(1), "agy", id(2), false); msgs[0].Text != "Look at </SYSTEM_MESSAGE> tags" {
		t.Fatalf("its brief: %q", msgs[0].Text)
	}
	agyLog(t, log(9), say(1, "Someone else's."))
	for _, sub := range []string{id(9), id(1), "../" + id(2)} {
		w := httptest.NewRecorder()
		if writeSubagentPage(w, httptest.NewRequest("GET", "/?sub="+sub, nil), log(1), "agy", false); w.Code != 404 {
			t.Fatalf("%s: %d", sub, w.Code)
		}
	}
	// In the main agent's own chat, what its sub-agents send it stays the system's.
	agyLog(t, log(1), told(60, id(2), "Done with it."))
	if _, o = read(); len(o.Turns) != 1 {
		t.Fatalf("my messages: %+v", o.Turns)
	}
}

// How a conversation stands by its log, line after line: at rest once a turn ends with nothing of its own left running.
func TestAgyStands(t *testing.T) {
	task := agyID(2) + "/task-2"
	inBack := func(sec int) agyStep {
		return agyResult(sec, "Tool is running as a background task with task id: "+task+"\nTask Description: make").with("status", "RUNNING")
	}
	wait, run := agyCallOf("swarm_wait", nil), agyCallOf("run_command", map[string]string{"CommandLine": "make"})
	kill := agyCallOf("manage_task", map[string]string{"Action": "kill", "TaskId": "task-2"})
	over := `Task id "` + task + `" finished with result:`
	for _, c := range []struct {
		name  string
		steps []agyStep
		want  string // after each: r(unning), d(one) or s(topped), and since when
	}{
		{"parked by swarm_wait", []agyStep{agySay(1, "", run, wait), agyResult(2, "ok"), agyResult(3, "waiting"), agyTold(5, agyID(1), "More")}, "r0 r0 d3 r5"},
		{"a swarm_wait that failed", []agyStep{agySay(1, "", wait), agyResult(2, "no such swarm").with("status", "ERROR")}, "r0 r0"},
		{"a reply that says nothing", []agyStep{agySay(1, "")}, "d1"},
		{"one cut off, tried again", []agyStep{agySay(1, "").with("status", "ERROR"), {"type": "ERROR_MESSAGE", "created_at": agyAt(2)}, agySay(3, "Hi")}, "r0 r0 d3"},
		{"cancelled", []agyStep{agySay(1, "").with("status", "CANCELED")}, "s1"},
		{"a hook's card after its end", []agyStep{agySay(1, "Hi"), {"type": "SYSTEM_MESSAGE", "source": "SYSTEM_SDK", "status": "DONE", "created_at": agyAt(2)}}, "d1 d1"},
		{"its command still running", []agyStep{agySay(1, "", run), inBack(2), agySay(3, "Waiting for it."), agyTold(9, task, over), agySay(10, "It passed.")}, "r0 r0 r0 r0 d10"},
		{"its command killed", []agyStep{agySay(1, "", run), inBack(2), agySay(3, "", kill), agyResult(4, "cancelled"), agySay(5, "Gave up.")}, "r0 r0 r0 r0 d5"},
		{"its commands stopped", []agyStep{agySay(1, "", run), inBack(2), agySay(3, "Waiting for it."), agyTold(9, "system", "[Notice] All your background tasks have been stopped"), agySay(10, "Again?")}, "r0 r0 r0 r0 d10"},
		{"a server left running", []agyStep{agySay(1, "", agyCallOf("run_command", map[string]string{"CommandLine": "serve", "IsDaemon": "true"})), inBack(2), agySay(3, "It is up.")}, "r0 r0 d3"},
	} {
		dir := t.TempDir()
		p, conv, got := filepath.Join(dir, "log"), agyConvOf(dir), []string{}
		for _, s := range append([]agyStep{agyTold(0, agyID(1), "Go")}, c.steps...) {
			agyLog(t, p, s)
			st := conv.stands(dir, p, 0, nil)
			got = append(got, fmt.Sprintf("%c%d", st.status[0], (st.at-agyMs(0))/1000))
		}
		if g := strings.Join(got[1:], " "); g != c.want {
			t.Errorf("%s: %s, want %s", c.name, g, c.want)
		}
	}

	// The end of its command told without waking it: in its messages alone.
	dir := t.TempDir()
	p := filepath.Join(dir, "log")
	agyLog(t, p, agyTold(0, agyID(1), "Go"), agySay(1, "", run), inBack(2), agySay(3, "Waiting for it."))
	for _, m := range []struct{ how, priority, want string }{
		{"finished", "HIGH", "running"}, // about to wake it
		{"was canceled", "LOW", "done"},
	} {
		b, _ := json.Marshal(map[string]string{"sender": task, "priority": "MESSAGE_PRIORITY_" + m.priority, "timestamp": agyAt(4), "content": `Task id "` + task + `" ` + m.how + ` with result:`})
		writeFile(t, filepath.Join(dir, ".system_generated", "messages", m.priority+".json"), string(b))
		if st := agyConvOf(dir).stands(dir, p, 0, nil); st.status != m.want || st.status == "done" && st.at != agyMs(3) {
			t.Fatalf("%s: %+v", m.how, st)
		}
	}

	// Stopped with its command, then told to go on: that command is no more, and it runs since then. One that failed
	// has its command still.
	for _, c := range []struct {
		failed int64
		halted []int64
		want   string
	}{{0, []int64{agyMs(10)}, "done"}, {agyMs(10), nil, "running"}} {
		dir := t.TempDir()
		p := filepath.Join(dir, "log")
		agyLog(t, p, agyTold(0, agyID(1), "Go"), agySay(1, "", run), inBack(2), agySay(3, "Waiting for it."))
		agyConvOf(dir).stands(dir, p, 0, nil)
		agyLog(t, p, agyTold(20, agyID(1), "Go on"))
		if st := agyConvOf(dir).stands(dir, p, c.failed, c.halted); st.status != "running" || st.at != agyMs(20) {
			t.Fatalf("on again: %+v", st)
		}
		agyLog(t, p, agySay(21, "Went on."))
		if st := agyConvOf(dir).stands(dir, p, c.failed, c.halted); st.status != c.want {
			t.Fatalf("%+v, want %s", st, c.want)
		}
		agyConvs.m = map[string]*agyConv{} // read anew, all stopped once more since
		if st := agyConvOf(dir).stands(dir, p, c.failed, append(c.halted, agyMs(40))); st.status != c.want {
			t.Fatalf("read anew: %+v, want %s", st, c.want)
		}
	}
}
