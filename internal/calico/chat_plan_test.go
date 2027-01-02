package calico

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPlanStepsWireAndSidebar(t *testing.T) {
	// The second item begins beyond the legacy detail clip. Embedded newlines
	// in the first item's title are not extra steps either.
	title := "x\n[x] fake" + strings.Repeat("y", maxDetail)
	args := fmt.Sprintf(`{"plan":[{"step":%q,"status":"completed"},{"step":"test","status":"in_progress"}]}`, title)
	line := fmt.Sprintf(`{"type":"response_item","timestamp":"2026-12-22T03:12:00Z","payload":{"type":"function_call","call_id":"c1","name":"update_plan","arguments":%q}}`, args)
	p := filepath.Join(t.TempDir(), "codex.jsonl")
	appendLines(t, p, line)
	tr := newTranscript(p, "codex")
	tr.update()
	plan := tr.lastPlan
	if plan == nil || plan.Input != "1/2 · test" || strings.Contains(plan.Detail, "test") {
		t.Fatalf("legacy plan %+v", plan)
	}
	b, err := json.Marshal(plan)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(b, &fields) != nil {
		t.Fatalf("plan JSON: %q, %v", b, err)
	}
	want := fmt.Sprintf(`[{"content":%q,"status":"completed"},{"content":"test","status":"in_progress","started_at":1797909120000}]`, title)
	if got := string(fields["plan_steps"]); got != want {
		t.Fatalf("plan_steps %s", got)
	}
	if got := transcriptTodoProgress(p, "codex"); got == nil || *got != (TodoProgress{Done: 1, Total: 2, Step: 2, Current: "test"}) {
		t.Fatalf("sidebar %+v", got)
	}
}

func TestPlanStepsNativeStatusesAndTiming(t *testing.T) {
	tr := newTranscript("", "claude")
	add := func(at int64, status string) *Message {
		t.Helper()
		m := buildToolMessage("TodoWrite", fmt.Appendf(nil, `{"todos":[
			{"content":"read","status":%q,"activeForm":"Reading"},
			{"content":"build","status":"canceled"},
			{"content":"test","status":"error"},
			{"content":"ship"}
		]}`, status))
		m.StartedAt = at
		tr.add(m)
		return m
	}
	first := add(100, "active")
	want := []planStep{
		{Content: "read", Status: "in_progress", StartedAt: 100},
		{Content: "build", Status: "skipped"},
		{Content: "test", Status: "failed"},
		{Content: "ship", Status: "pending"},
	}
	if !slices.Equal(first.PlanSteps, want) || first.Input != "0/4 · Reading" || first.Detail != "[>] read\n[-] build\n[!] test\n[ ] ship" {
		t.Fatalf("first %+v", first)
	}
	add(120, "running")
	add(140, "done")
	got := add(160, "completed")
	if got.PlanSteps[0] != (planStep{Content: "read", Status: "completed", StartedAt: 100, EndedAt: 140}) || !slices.Equal(first.PlanSteps, want) {
		t.Fatalf("previous %+v, latest %+v", first.PlanSteps, got.PlanSteps)
	}
	if got := parseTodoProgressFromPlan(got); got == nil || *got != (TodoProgress{Done: 1, Total: 4, Step: 1, Current: "ship"}) {
		t.Fatalf("sidebar %+v", got)
	}
	add(170, "in_progress")
	tr.lineAt = 42
	tr.add(&Message{Kind: "user", Text: "again"})
	if got := add(200, "in_progress").PlanSteps[0]; got.StartedAt != 200 || got.EndedAt != 0 {
		t.Fatalf("inherited a previous turn's clock: %+v", got)
	}
}

func TestClaudePlanStepsPatchAndRollback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "claude.jsonl")
	tr := newTranscript(p, "claude")
	var sync msgSync
	timed := func(sec int, line string) string {
		return fmt.Sprintf(`{"timestamp":"2026-12-22T03:12:%02dZ",`, sec) + line[1:]
	}
	const start = 1797909120000
	const items = `{"intro":"Read and test","items":[{"content":"read","status":"in_progress","started_at":42},{"content":"test","status":"pending"}]}`
	appendLines(t, p, `{"type":"user","message":{"content":"go"}}`, timed(0, claudeToolUse("p1", planTool, items)))
	tr.update()
	if patch := sync.patch(tr); patch.Plan == nil || patch.Plan.PlanSteps[0].StartedAt != start {
		t.Fatalf("first patch %+v", patch)
	}
	appendLines(t, p, claudeSaid("p1", "update_plan: refused", true))
	tr.update()
	b, err := json.Marshal(sync.patch(tr))
	if err != nil || !strings.Contains(string(b), `"plan":null`) || strings.Contains(string(b), `"plan_steps"`) || tr.lastPlan != nil {
		t.Fatalf("refused plan: %s %v", b, err)
	}
	appendLines(t, p, timed(1, claudeToolUse("p2", planTool, items)), claudeToolResult("p2", false),
		timed(2, claudeToolUse("p3", planTool, `{"advance":true}`)), claudeToolResult("p3", false),
		timed(3, claudeToolUse("p4", planTool, `{"done":[2]}`)), claudeToolResult("p4", true))
	tr.update()
	want := []planStep{
		{Content: "read", Status: "completed", StartedAt: start + 1000, EndedAt: start + 2000},
		{Content: "test", Status: "in_progress", StartedAt: start + 2000},
	}
	if patch := sync.patch(tr); patch.Plan == nil || !slices.Equal(patch.Plan.PlanSteps, want) {
		t.Fatalf("wrong rollback %+v", patch)
	}
	appendLines(t, p, timed(4, claudeToolUse("w", "mcp__ccd_turn__wrap_up", `{"recap":"Done"}`)), claudeToolResult("w", false))
	tr.update()
	want[1].Status, want[1].EndedAt = "completed", start+4000
	if patch := sync.patch(tr); patch.Plan == nil || !slices.Equal(patch.Plan.PlanSteps, want) {
		t.Fatalf("wrap_up %+v", patch)
	}
	n, _ := logLen(p)
	replayed := slices.Clone(want)
	replayed[0].StartedAt = 0 // replay begins at an active item, before the observed advance
	if got := findLatestPlanBefore(p, "claude", n); got == nil || !slices.Equal(got.PlanSteps, replayed) {
		t.Fatalf("replayed plan %+v", got)
	}
	appendLines(t, p, `{"type":"user","message":{"content":"new job"}}`, timed(5, claudeToolUse("p5", planTool, `{"start":1}`)))
	tr.update()
	if !slices.Equal(tr.lastPlan.PlanSteps, want) || len(tr.msgs[len(tr.msgs)-1].PlanSteps) > 0 {
		t.Fatal("incremental call reopened a list closed by wrap_up")
	}
}

func TestPlanStepOnlyChangeSendsPatch(t *testing.T) {
	tr := newTranscript("", "agy")
	tr.lastPlan = &Message{Kind: "tool", Name: "update_steps", PlanSteps: []planStep{{Content: "test", Status: "in_progress"}}}
	var sync msgSync
	sync.patch(tr)
	tr.lastPlan.PlanSteps[0].StartedAt = 100
	if patch := sync.patch(tr); patch == nil || patch.Plan == nil || patch.Plan.PlanSteps[0].StartedAt != 100 || sync.patch(tr) != nil {
		t.Fatalf("time-only update %+v", patch)
	}
}

func TestPlanStepsBridgeLog(t *testing.T) {
	const input = `{"steps":[{"title":"read","status":"done","other":"private"},{"title":"test","status":"running"}],"description":"private"}`
	for _, format := range []string{"acp", "pi"} {
		p := filepath.Join(t.TempDir(), format+".jsonl")
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if format == "acp" {
			b := &acpBridge{provider: cursorProvider{}, stdout: io.Discard, logFile: f, toolTitles: map[string]string{}}
			b.handleNotification(rpcFrame{Method: "session/update", Params: []byte(`{"update":{"sessionUpdate":"tool_call","toolCallId":"p","title":"update_steps"}}`)})
			b.handleNotification(rpcFrame{Method: "session/update", Params: []byte(`{"update":{"sessionUpdate":"tool_call_update","toolCallId":"p","rawInput":` + input + `,"status":"completed"}}`)})
		} else {
			b := &piRPCBridge{stdout: io.Discard, logFile: f, toolNames: map[string]string{}}
			b.handleEvent("tool_execution_start", []byte(`{"toolCallId":"p","toolName":"update_steps","args":`+input+`}`))
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(p); err != nil || strings.Contains(string(data), "private") {
			t.Fatalf("%s stored unrelated arguments: %s, %v", format, data, err)
		}
		tr := newTranscript(p, format)
		tr.update()
		if m := tr.lastPlan; m == nil || len(m.PlanSteps) != 2 || m.PlanSteps[1].StartedAt == 0 || m.Detail != "[x] read\n[>] test" {
			t.Fatalf("%s bridge plan %+v", format, m)
		}
	}
}

func TestPlanStepsBeforePartialRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "claude.jsonl")
	appendLines(t, p, `{"type":"user","message":{"content":"first"}}`, claudeToolUse("p", "TodoWrite", `{"todos":[{"content":"run","status":"in_progress"}]}`))
	for _, anotherTurn := range []bool{false, true} {
		if anotherTurn {
			appendLines(t, p, `{"type":"user","message":{"content":"next"}}`)
		}
		from, _ := logLen(p)
		appendLines(t, p, `{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}`)
		tr := newTranscript(p, "claude")
		tr.offset, tr.partial = from-1, true
		tr.update()
		tr.seekPlan()
		tr.fillHeadTurn()
		if m := tr.lastPlan; m == nil || (m.TurnID == tr.curTurnID()) == anotherTurn {
			t.Fatalf("another turn %t, current %q, plan %+v", anotherTurn, tr.curTurnID(), m)
		}
	}
}

func TestPlanAcrossClaudeInterjection(t *testing.T) {
	p := filepath.Join(t.TempDir(), "claude.jsonl")
	appendLines(t, p,
		`{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("p1", planTool, `{"intro":"Read and test","items":[{"content":"read","status":"in_progress"},{"content":"test","status":"pending"}]}`),
		claudeToolResult("p1", false),
		`{"type":"attachment","attachment":{"type":"queued_command","origin":{"kind":"human"},"prompt":"also test"}}`,
		claudeToolUse("p2", planTool, `{"advance":true}`), claudeToolResult("p2", false))
	tr := newTranscript(p, "claude")
	tr.update()
	if got := tr.lastPlan; tr.userCount != 2 || got == nil || got.TurnID != tr.curTurnID() || got.Detail != "[x] read\n[>] test" {
		t.Fatalf("advance after interjection: %+v", got)
	}
	appendLines(t, p, `{"type":"user","message":{"content":"[Request interrupted by user]"}}`,
		claudeToolUse("p3", planTool, `{"done":[2],"start":1}`), claudeToolResult("p3", false))
	tr.update()
	if got := tr.lastPlan; got == nil || got.TurnID != tr.curTurnID() || got.Detail != "[>] read\n[x] test" {
		t.Fatalf("out-of-order update after interrupt: %+v", got)
	}
	if got := transcriptTodoProgress(p, "claude"); got == nil || got.Done != 1 || got.Current != "read" {
		t.Fatalf("sidebar %+v", got)
	}
}

func TestPlanLiveFinal(t *testing.T) {
	for _, tc := range []struct{ format, body, end string }{
		{"agy", `{"type":"USER_INPUT","content":"go"}`, `{"type":"PLANNER_RESPONSE","content":"done"}`},
		{"acp", `{"type":"assistant_chunk","text":"done"}`, `{"type":"turn_end","status":"completed"}`},
	} {
		p := filepath.Join(t.TempDir(), tc.format+".jsonl")
		appendLines(t, p, tc.body)
		tr := newTranscript(p, tc.format)
		var sync msgSync
		tr.update()
		sync.patch(tr)
		appendLines(t, p, tc.end)
		if !tr.update() {
			t.Errorf("%s did not notify", tc.format)
		}
		patch := sync.patch(tr)
		if patch == nil || len(patch.Msgs) == 0 || patch.Msgs[len(patch.Msgs)-1].Phase != "final" || tr.msgs[len(tr.msgs)-1].Phase != "" {
			t.Errorf("%s final patch %+v", tc.format, patch)
		}
	}
	for _, status := range []string{"failed", "canceled", "error"} {
		tr := newTranscript("", "acp")
		tr.line([]byte(`{"type":"assistant_chunk","text":"partial"}`))
		tr.line(fmt.Appendf(nil, `{"type":"turn_end","status":%q}`, status))
		if tr.turnView(true)[0].Phase == "final" {
			t.Fatalf("marked %s final", status)
		}
	}
}

func TestPlanPartialReadDoesNotInventStart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agy.jsonl")
	const read = `{"type":"PLANNER_RESPONSE","created_at":"2026-12-22T03:12:%02dZ","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"test","status":"running"}]}}]}`
	appendLines(t, p, `{"type":"USER_INPUT","content":"go"}`, fmt.Sprintf(read, 1), `{"type":"GENERIC","content":"ok"}`)
	from, _ := logLen(p)
	appendLines(t, p, fmt.Sprintf(read, 2), `{"type":"GENERIC","content":"Created At: 2026-12-22T03:12:03Z"}`)
	n, _ := logLen(p)
	tr := newTranscript(p, "agy")
	tr.offset, tr.partial = from-1, true
	tr.update()
	for _, m := range []*Message{tr.lastPlan, findLatestPlanBefore(p, "agy", n)} {
		if m == nil || (m.PlanSteps[0].StartedAt != 0 && m.PlanSteps[0].StartedAt != 1797909121000) {
			t.Fatalf("invented start %+v", m)
		}
	}
}

func TestPlanNativeFailureAndRetry(t *testing.T) {
	for _, name := range []string{"claude", "acp", "acp told of progress first"} {
		t.Run(name, func(t *testing.T) {
			format, progress, _ := strings.Cut(name, " ")
			p := filepath.Join(t.TempDir(), format+".jsonl")
			tr := newTranscript(p, format)
			call := func(id, title string, at int) string {
				if format == "claude" {
					return fmt.Sprintf(`{"timestamp":"2026-12-22T03:12:%02dZ",`, at) + claudeToolUse(id, "TodoWrite", fmt.Sprintf(`{"todos":[{"content":%q,"status":"in_progress"}]}`, title))[1:]
				}
				return fmt.Sprintf(`{"type":"tool","id":%q,"title":"update_steps","ts":%d,"input":%q}`, id, 1797909120000+at*1000, fmt.Sprintf(`[{"title":%q,"status":"running"}]`, title))
			}
			failure := claudeToolResult("p2", true)
			if format == "acp" {
				failure = `{"type":"tool","id":"p2","status":"failed"}`
				if progress != "" {
					failure = `{"type":"tool","id":"p2","status":"in_progress"}` + "\n" + failure
				}
			}
			appendLines(t, p, call("p1", "read", 1), call("p2", "test", 2))
			tr.update()
			if got := transcriptTodoProgress(p, format); got == nil || got.Current != "test" {
				t.Fatal(got)
			}
			start, _ := logLen(p)
			appendLines(t, p, strings.Repeat(`{"type":"padding","text":"`+strings.Repeat("x", 8192)+`"}`+"\n", 80), failure)
			tr.update()
			late := newTranscript(p, format)
			late.offset, late.partial = start-1, true
			late.update()
			late.seekPlan()
			if m := late.lastPlan; m == nil || m.callKey() != "tool:p1" {
				t.Errorf("partial rollback %+v", m)
			}
			if m := tr.lastPlan; m == nil || m.callKey() != "tool:p1" {
				t.Errorf("live rollback %+v", m)
			}
			if got := transcriptTodoProgress(p, format); got == nil || got.Current != "read" {
				t.Errorf("sidebar rollback %+v", got)
			}
			n, _ := logLen(p)
			if m := findLatestPlanBefore(p, format, n); m == nil || m.callKey() != "tool:p1" {
				t.Errorf("cold rollback %+v", m)
			}
			appendLines(t, p, call("p3", "test", 4))
			tr.update()
			if m := tr.lastPlan; m == nil || m.PlanSteps[0].StartedAt != 1797909124000 {
				t.Errorf("retry %+v", m)
			}
		})
	}
}

func TestClaudeReplayedItemsDoNotResetStart(t *testing.T) {
	const first = `{"items":[{"content":"read","status":"in_progress"}]}`
	const next = `{"items":[{"content":"read","status":"in_progress"},{"content":"test","status":"pending"}]}`
	p := filepath.Join(t.TempDir(), "claude.jsonl")
	appendLines(t, p, `{"timestamp":"2026-12-22T03:12:01Z",`+claudeToolUse("a", planTool, first)[1:], `{"timestamp":"2026-12-22T03:12:02Z",`+claudeToolUse("b", planTool, next)[1:])
	tr := newTranscript(p, "claude")
	tr.update()
	if full := tr.lastPlan; full == nil || full.PlanSteps[0].StartedAt != 1797909121000 {
		t.Fatalf("full plan %+v", full)
	}
	if tail := findLatestPlanBefore(p, "claude", tr.offset); tail == nil || tail.StepID != "tool:b" || tail.PlanSteps[0].StartedAt != 0 {
		t.Fatalf("partial plan %+v", tail)
	}
}

func TestPlanFailureMatchesFieldValue(t *testing.T) {
	for _, tc := range []struct {
		format, line string
		failed       bool
	}{
		{"claude", `{"is_error":false,"other":true,"content":"true"}`, false},
		{"claude", `[{"is_error":false},{"is_error" : true}]`, true},
		{"acp", `{"error":false,"other":true,"status":"completed","output":"failed"}`, false},
		{"acp", `{"error" : true}`, true},
		{"acp", `{"status" : "failed"}`, true},
		{"acp", `{"status":"error"}`, true},
	} {
		if got := planFailure(tc.format, []byte(tc.line)); got != tc.failed {
			t.Errorf("%s: got %v for %s", tc.format, got, tc.line)
		}
	}
}

// An ACP call that fails says nothing of an earlier turn's plan made under the same id.
func TestPlanKeptWhenACPIDReused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "acp.jsonl")
	appendLines(t, p,
		`{"type":"user","text":"one","ts":1797909120000}`,
		`{"type":"tool","id":"call_1","title":"update_steps","ts":1797909121000,"input":"[{\"title\":\"read\",\"status\":\"running\"}]"}`,
		`{"type":"tool","id":"call_1","status":"completed","ts":1797909122000}`,
		`{"type":"user","text":"two","ts":1797909123000}`,
		`{"type":"tool","id":"call_1","title":"Bash","kind":"execute","status":"in_progress","ts":1797909124000}`,
		`{"type":"tool","id":"call_1","status":"failed","ts":1797909125000}`)
	tr := newTranscript(p, "acp")
	tr.update()
	n, _ := logLen(p)
	for name, m := range map[string]*Message{"whole read": tr.lastPlan, "cold read": findLatestPlanBefore(p, "acp", n)} {
		if m == nil || len(m.PlanSteps) != 1 {
			t.Errorf("%s lost the plan: %+v", name, m)
		}
	}
}
