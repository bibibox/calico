package calico

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAskOf(t *testing.T) {
	t.Parallel()
	m := askOf("AskUserQuestion", json.RawMessage(`{"questions":[{"question":"Which?","header":"H","options":[{"label":"A"},{"label":"B"}],"multiSelect":false}]}`))
	if m == nil || m.Kind != "ask" || m.Text != "Which?" || len(m.Options) != 2 {
		t.Fatalf("AskUserQuestion: %+v", m)
	}
	m = askOf("mcp__ccd_turn__wrap_up", json.RawMessage(`{"recap":"R","ask":"Go?","actions":[{"label":"Yes"},{"action":"commit","label":"x"}]}`))
	if m == nil || m.Name != "wrap_up" || m.Text != "Go?" || m.Input != "R" || len(m.Options) != 1 || m.Options[0] != "Yes" {
		t.Fatalf("wrap_up: %+v", m)
	}
	if !slices.Equal(m.Actions, []wrapAction{{Label: "Yes"}, {Action: "commit"}}) {
		t.Fatalf("its commit: %+v", m.Actions)
	}
	// One only the Claude app has keeps its place, so what comes second stays second.
	m = askOf("mcp__ccd_turn__wrap_up", json.RawMessage(`{"recap":"R","ask":"Go?","actions":[{"action":"create_pr"},{"label":"Not now"}]}`))
	if m == nil || !slices.Equal(m.Options, []string{"Not now"}) || !slices.Equal(m.Actions, []wrapAction{{Action: "create_pr"}, {Label: "Not now"}}) {
		t.Fatalf("the app's own action: %+v", m)
	}
	if m := askOf("mcp__ccd_turn__wrap_up", json.RawMessage(`{"recap":"R"}`)); m == nil || m.Name != "recap" || m.Input != "R" {
		t.Fatalf("recap only: %+v", m)
	}
	// Codex request_user_input (both object and JSON-encoded string arguments).
	m = askOf("request_user_input", json.RawMessage(`{"questions":[{"id":"q1","header":"Scope","question":"Fix which module?","options":[{"label":"Parser"},{"label":"All"}]}]}`))
	if m == nil || m.Kind != "ask" || m.Name != "request_user_input" || m.Text != "Fix which module?" || len(m.Options) != 2 || m.Options[0] != "Parser" || m.Options[1] != "All" {
		t.Fatalf("request_user_input object: %+v", m)
	}
	m = askOf("message_user:request_user_input", json.RawMessage(`"{\"questions\":[{\"question\":\"Which path is broken?\"}]}"`))
	if m == nil || m.Kind != "ask" || m.Name != "message_user:request_user_input" || m.Text != "Which path is broken?" || len(m.Options) != 0 {
		t.Fatalf("message_user:request_user_input stringified freeform: %+v", m)
	}
	// Codex request_user_input_async (questions[].title + string/object options[]).
	m = askOf("request_user_input_async", json.RawMessage(`"{\"questions\":[{\"title\":\"Proceed with deploy?\",\"options\":[\"Yes\",\"No\"]}]}"`))
	if m == nil || m.Kind != "ask" || m.Name != "request_user_input_async" || m.Text != "Proceed with deploy?" || len(m.Options) != 2 || m.Options[0] != "Yes" || m.Options[1] != "No" {
		t.Fatalf("request_user_input_async string options: %+v", m)
	}
	m = askOf("message_user:request_user_input_async", json.RawMessage(`{"questions":[{"title":"Pick target","options":[{"label":"Staging"},{"title":"Prod"}]}]}`))
	if m == nil || m.Kind != "ask" || m.Name != "message_user:request_user_input_async" || m.Text != "Pick target" || len(m.Options) != 2 || m.Options[0] != "Staging" || m.Options[1] != "Prod" {
		t.Fatalf("message_user:request_user_input_async object options: %+v", m)
	}
}

func TestCodexLineRequestUserInputAndAsyncAck(t *testing.T) {
	t.Parallel()
	tr := newTranscript("", "codex")

	// 1) Synchronous request_user_input emits Kind="ask" and records the user's answer in Output.
	if !tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:00:00Z","payload":{"type":"function_call","name":"request_user_input","call_id":"call_sync","arguments":"{\"questions\":[{\"question\":\"Fix both tool and skill?\",\"options\":[{\"label\":\"Yes\"},{\"label\":\"No\"}]}]}"}}`)) {
		t.Fatal("request_user_input function_call not parsed")
	}
	if len(tr.msgs) != 1 || tr.msgs[0].Kind != "ask" || tr.msgs[0].Text != "Fix both tool and skill?" || len(tr.msgs[0].Options) != 2 || tr.msgs[0].Output != "" {
		t.Fatalf("sync ask msg = %+v", tr.msgs)
	}
	if !tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:00:05Z","payload":{"type":"function_call_output","call_id":"call_sync","output":"{\"answers\":{\"q1\":{\"answers\":[\"Yes\"]}}}"}}`)) {
		t.Fatal("sync request_user_input answer not attached")
	}
	if tr.msgs[0].Output == "" {
		t.Fatalf("sync ask Output should record user answer, got %+v", tr.msgs[0])
	}

	// 2) Asynchronous request_user_input_async emits Kind="ask" and MUST ignore {"accepted":true} ack so it stays unanswered.
	if !tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:01:00Z","payload":{"type":"function_call","name":"message_user:request_user_input_async","call_id":"call_async","arguments":"{\"questions\":[{\"title\":\"Which path needs fixing?\",\"options\":[\"skills\",\"tools\"]}]}"}}`)) {
		t.Fatal("request_user_input_async function_call not parsed")
	}
	if tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:01:01Z","payload":{"type":"function_call_output","call_id":"call_async","output":"{\"accepted\":true}"}}`)) {
		t.Fatal("request_user_input_async {\"accepted\":true} ack must not mutate ask Output")
	}
	if len(tr.msgs) != 2 || tr.msgs[1].Kind != "ask" || tr.msgs[1].Text != "Which path needs fixing?" || len(tr.msgs[1].Options) != 2 || tr.msgs[1].Output != "" {
		t.Fatalf("async ask msg after accepted ack = %+v", tr.msgs[1])
	}

	// 3) An async failure/non-accepted output still attaches cleanly.
	if !tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:02:00Z","payload":{"type":"function_call","name":"request_user_input_async","call_id":"call_async_err","arguments":"{\"questions\":[{\"title\":\"Confirm?\"}]}"}}`)) {
		t.Fatal("request_user_input_async error case call not parsed")
	}
	if !tr.codexLine([]byte(`{"type":"response_item","timestamp":"2026-12-21T01:02:01Z","payload":{"type":"function_call_output","call_id":"call_async_err","output":"{\"accepted\":false,\"error\":\"cancelled\"}"}}`)) {
		t.Fatal("non-accepted async output should attach")
	}
	if tr.msgs[2].Output == "" {
		t.Fatalf("non-accepted async output missing on msg: %+v", tr.msgs[2])
	}
}

// Claude Code's own record of the answers settles the card, with what I wrote beside a pick; a refusal, or a record
// with words of mine that go to no question, leaves the result's text to show.
func TestClaudeAskAnswers(t *testing.T) {
	t.Parallel()
	ask := claudeToolUse("a1", "AskUserQuestion", `{"questions":[{"question":"哪个库？ ","options":[{"label":"A"}]},{"question":"现在做？"}]}`) + "\n"
	result := func(more string) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a1","content":"Your questions have been answered: ..."}]}` + more + `}` + "\n"
	}
	msgs := parse(t, "claude", ask+result(`,"toolUseResult":{"questions":[],"answers":{"哪个库？ ":"A","现在做？":"明天"}}`))
	if len(msgs) != 1 || !slices.Equal(msgs[0].QA, []askQA{{"哪个库？", "A"}, {"现在做？", "明天"}}) {
		t.Fatalf("%+v", msgs[0])
	}
	msgs = parse(t, "claude", ask+result(`,"toolUseResult":{"answers":{"哪个库？ ":["A","B"],"现在做？":"明天"},"annotations":{"现在做？":{"preview":"x","notes":"上午"}}}`))
	if len(msgs) != 1 || !slices.Equal(msgs[0].QA, []askQA{{"哪个库？", "A、B"}, {"现在做？", "明天\n上午"}}) {
		t.Fatalf("several picks and a note: %+v", msgs[0])
	}
	for _, r := range []string{`"Error: rejected"`, `{"answers":{"现在做？":"明天"},"wrote":"先别动线上"}`} {
		msgs = parse(t, "claude", ask+result(`,"toolUseResult":`+r))
		if len(msgs) != 1 || slices.ContainsFunc(msgs[0].QA, func(q askQA) bool { return q.Answer != "" }) || msgs[0].Output == "" {
			t.Fatalf("%s: %+v", r, msgs[0])
		}
	}
}

func TestQueuedCommand(t *testing.T) {
	t.Parallel()
	tr := newTranscript("", "claude")
	if !tr.claudeLine([]byte(`{"type":"attachment","attachment":{"type":"queued_command","prompt":"还有些消息看不到","origin":{"kind":"human"}}}`)) {
		t.Fatal("human queued command not taken")
	}
	tr.claudeLine([]byte(`{"type":"attachment","attachment":{"type":"queued_command","prompt":[{"type":"image","source":{}},{"type":"text","text":"看图"}],"origin":{"kind":"human"}}}`))
	if tr.claudeLine([]byte(`{"type":"attachment","attachment":{"type":"queued_command","prompt":"x","origin":{"kind":"task-notification"}}}`)) {
		t.Fatal("non-human queued command shown")
	}
	if len(tr.msgs) != 2 || tr.msgs[0].Text != "还有些消息看不到" || tr.msgs[1].Text != "[image]\n看图" {
		t.Fatalf("%+v %+v", tr.msgs[0], tr.msgs[len(tr.msgs)-1])
	}
}
