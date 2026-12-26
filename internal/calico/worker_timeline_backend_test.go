package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWorkerTimelineCrossEngineParsing(t *testing.T) {
	t.Parallel()

	t.Run("antigravity_thinking_timing_diff_interim", func(t *testing.T) {
		msgs := parse(t, "agy", strings.Join([]string{
			`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-02T02:00:00Z","content":"<USER_REQUEST>\nfix cache key\n</USER_REQUEST>"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","created_at":"2026-12-02T02:00:01Z","thinking":"Inspect pager.go key construction.\nCheck cursor hashing.","content":"Checking pager.go now.","tool_calls":[{"name":"edit_file","args":{"Path":"\"internal/cache/pager.go\"","Target":"\"return prefix\"","Replacement":"\"h := fnv.New64a()\\nreturn prefix + hash\""}}]}`,
			`{"type":"GENERIC","source":"MODEL","created_at":"2026-12-02T02:00:04Z","content":"Created At: 2026-12-02T02:00:03Z\nCompleted At: 2026-12-02T02:00:04Z\nEdited file successfully."}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","created_at":"2026-12-02T02:00:05Z","thought":"Double check tests passed.","content":"Fixed cache key collision."}`,
		}, "\n")+"\n")

		if len(msgs) != 6 {
			t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
		}
		if msgs[0].Kind != "user" || msgs[0].TurnID == "" {
			t.Fatalf("msg[0] = %+v", msgs[0])
		}
		if msgs[1].Kind != "thought" || msgs[1].Summary != "Inspect pager.go key construction." || msgs[1].DurationMs != 2000 {
			t.Fatalf("msg[1] thought = %+v", msgs[1])
		}
		if msgs[2].Kind != "assistant" || msgs[2].Phase != "interim" || msgs[2].Text != "Checking pager.go now." {
			t.Fatalf("msg[2] interim assistant = %+v", msgs[2])
		}
		tool := msgs[3]
		if tool.Kind != "tool" || tool.Category != "edit" || tool.Status != "done" || tool.DurationMs != 1000 {
			t.Fatalf("msg[3] tool = %+v", tool)
		}
		if tool.DiffStat == nil || tool.DiffStat.Added != 2 || tool.DiffStat.Removed != 1 || !strings.Contains(tool.Diff, "+return prefix + hash") {
			t.Fatalf("msg[3] diff = %q stat = %+v", tool.Diff, tool.DiffStat)
		}
		if msgs[4].Kind != "thought" || msgs[4].Summary != "Double check tests passed." {
			t.Fatalf("msg[4] legacy thought field = %+v", msgs[4])
		}
		if msgs[5].Kind != "assistant" || msgs[5].Phase != "" || msgs[5].Text != "Fixed cache key collision." {
			t.Fatalf("msg[5] final assistant = %+v", msgs[5])
		}
	})

	t.Run("claude_thinking_edit_diff_duration_interim", func(t *testing.T) {
		msgs := parse(t, "claude", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-02T02:10:00Z","message":{"content":"patch lru"}}`,
			`{"type":"assistant","timestamp":"2026-12-02T02:10:01Z","message":{"id":"m1","content":[{"type":"thinking","thinking":"Check PurgeExpired lock scope."},{"type":"text","text":"Patching lru.go."},{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"internal/cache/lru.go","old_string":"stale := c.collect()","new_string":"evicted := c.detach()\ncb := c.onEvict"}}]}}`,
			`{"type":"user","timestamp":"2026-12-02T02:10:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"ok","is_error":false}]}}`,
			`{"type":"assistant","timestamp":"2026-12-02T02:10:04Z","message":{"id":"m2","content":[{"type":"text","text":"Race fixed."}]}}`,
		}, "\n")+"\n")

		if len(msgs) != 5 {
			t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
		}
		if msgs[1].Kind != "thought" || msgs[1].StepID != "thought:m1:0" || msgs[1].Summary != "Check PurgeExpired lock scope." {
			t.Fatalf("msg[1] = %+v", msgs[1])
		}
		if msgs[2].Kind != "assistant" || msgs[2].Phase != "interim" {
			t.Fatalf("msg[2] = %+v", msgs[2])
		}
		if msgs[3].Kind != "tool" || msgs[3].Category != "edit" || msgs[3].DurationMs != 2000 || msgs[3].DiffStat == nil || msgs[3].DiffStat.Added != 2 || msgs[3].DiffStat.Removed != 1 {
			t.Fatalf("msg[3] = %+v", msgs[3])
		}
		if msgs[4].Kind != "assistant" || msgs[4].Phase != "" {
			t.Fatalf("msg[4] = %+v", msgs[4])
		}
	})

	t.Run("claude_narration", func(t *testing.T) {
		// What the agent said between its calls comes as a thinking block signed "narration": prose on the way, apart
		// from its thoughts and from the reply. Without words it is nothing.
		const thinking, narration = "CAQSEgoQCCQYAjgBQgh0aGlua2luZw==", "CAQSEwoRCCQYAjgBQgluYXJyYXRpb24="
		block := func(sig, text string) string {
			return `{"type":"assistant","timestamp":"2026-12-02T02:15:01Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"thinking","signature":"` + sig + `","thinking":"` + text + `"}]}}`
		}
		msgs := parse(t, "claude", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-02T02:15:00Z","message":{"content":"will they come along?"}}`,
			block(thinking, "They ask about the flags."),
			block(narration, "They come with the web part.\\n\\n"),
			block(narration, ""),
			`{"type":"assistant","timestamp":"2026-12-02T02:15:02Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"git status"}}]}}`,
			`{"type":"user","timestamp":"2026-12-02T02:15:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"ok"}]}}`,
			strings.ReplaceAll(block(narration, "Wrapping up."), "m1", "m2"),
			`{"type":"assistant","timestamp":"2026-12-02T02:15:04Z","message":{"id":"m2","content":[{"type":"text","text":"Ported."}]}}`,
		}, "\n")+"\n")
		var got []string
		for _, m := range msgs {
			got = append(got, m.Kind+" "+m.Phase+" "+m.Text)
		}
		want := []string{"user  will they come along?", "thought  They ask about the flags.", "assistant interim They come with the web part.",
			"tool  ", "assistant interim Wrapping up.", "assistant  Ported."}
		if !slices.Equal(got, want) {
			t.Fatalf("got %q\nwant %q", got, want)
		}
	})

	t.Run("codex_reasoning_apply_patch_duration_interim", func(t *testing.T) {
		patchStr := "*** Begin Patch\n*** Update File: internal/cache/lru.go\n@@ -10,2 +10,3 @@\n keep\n-old line\n+new line 1\n+new line 2\n*** End Patch"
		patchJSON, _ := json.Marshal(patchStr)
		msgs := parse(t, "codex", strings.Join([]string{
			`{"type":"response_item","timestamp":"2026-12-02T02:20:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"update lru"}]}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:01Z","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Snapshot evicted items under lock."}]}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:02Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Applying patch now."}]}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:03Z","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"call_9","input":` + string(patchJSON) + `}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:05Z","payload":{"type":"custom_tool_call_output","call_id":"call_9","output":"Success. Updated the following files:\nM internal/cache/lru.go"}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:06Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]}}`,
		}, "\n")+"\n")

		if len(msgs) != 5 {
			t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
		}
		if msgs[1].Kind != "thought" || msgs[1].Summary != "Snapshot evicted items under lock." {
			t.Fatalf("msg[1] = %+v", msgs[1])
		}
		if msgs[2].Kind != "assistant" || msgs[2].Phase != "interim" {
			t.Fatalf("msg[2] = %+v", msgs[2])
		}
		tool := msgs[3]
		if tool.Kind != "tool" || tool.Category != "edit" || tool.Input != "internal/cache/lru.go" || tool.DurationMs != 2000 || tool.Status != "done" {
			t.Fatalf("msg[3] = %+v", tool)
		}
		if tool.DiffStat == nil || tool.DiffStat.Added != 2 || tool.DiffStat.Removed != 1 {
			t.Fatalf("msg[3] diffStat = %+v diff = %q", tool.DiffStat, tool.Diff)
		}
		if msgs[4].Kind != "assistant" || msgs[4].Phase != "" || msgs[4].Text != "Done." {
			t.Fatalf("msg[4] = %+v", msgs[4])
		}
	})

	t.Run("codex_message_phase", func(t *testing.T) {
		// A trailing commentary with no tool after it must stay interim, so a live
		// turn never folds early; the event_msg echo must not duplicate prose.
		msgs := parse(t, "codex", strings.Join([]string{
			`{"type":"response_item","timestamp":"2026-12-02T02:20:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"check lru"}]}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:02Z","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Reading the cache first."}]}}`,
			`{"type":"event_msg","timestamp":"2026-12-02T02:20:02Z","payload":{"type":"agent_message","phase":"commentary","message":"Reading the cache first."}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:03Z","payload":{"type":"function_call","name":"shell","call_id":"c1","arguments":"{\"command\":[\"cat\",\"lru.go\"]}"}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:04Z","payload":{"type":"function_call_output","call_id":"c1","output":"ok"}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:05Z","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Looks fine, summarizing."}]}}`,
		}, "\n")+"\n")
		if len(msgs) != 4 || msgs[1].Phase != "interim" || msgs[3].Kind != "assistant" || msgs[3].Phase != "interim" {
			t.Fatalf("commentary msgs = %+v", msgs)
		}
		msgs = parse(t, "codex", strings.Join([]string{
			`{"type":"response_item","timestamp":"2026-12-02T02:20:00Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"check lru"}]}}`,
			`{"type":"response_item","timestamp":"2026-12-02T02:20:09Z","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"LRU is correct."}]}}`,
		}, "\n")+"\n")
		if len(msgs) != 2 || msgs[1].Phase != "final" || msgs[1].Text != "LRU is correct." {
			t.Fatalf("final msgs = %+v", msgs)
		}
	})

	t.Run("acp_thought_chunk_streaming_diff_and_router_isolation", func(t *testing.T) {
		// Verify acpBridge handleNotification unlocks agent_thought_chunk cleanly,
		// honors skipReplayLog, extracts diff content, and never prints thought to PTY.
		tmp := t.TempDir()
		lp := filepath.Join(tmp, "sess-acp.jsonl")
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		var ptyOut bytes.Buffer
		b := &acpBridge{
			provider:   cursorProvider{},
			stdout:     &ptyOut,
			logPath:    lp,
			logFile:    f,
			toolTitles: map[string]string{},
			turnSeq:    1,
		}
		sendUpd := func(upd map[string]any) {
			raw, _ := json.Marshal(map[string]any{"sessionId": "s1", "update": upd})
			b.handleNotification(rpcFrame{Method: "session/update", Params: raw})
		}
		b.appendLog(acpLogEntry{Type: "user", Text: "fix cursor bug"})
		// Replayed thought while skipReplayLog=true must be skipped!
		b.skipReplayLog = true
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "replayed thought"}})
		b.skipReplayLog = false

		// Live streaming thought chunks merge into a single thought block
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Step 1: inspect "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "cache key logic."}})
		// Interim assistant note before tool call
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m-pre", "content": map[string]any{"type": "text", "text": "Editing file now."}})
		// Tool call with ACP diff content
		sendUpd(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc-edit",
			"title":         "Edit pager.go",
			"kind":          "edit",
			"status":        "in_progress",
			"locations":     []map[string]any{{"path": "internal/cache/pager.go"}},
		})
		sendUpd(map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc-edit",
			"title":         "Edit pager.go",
			"kind":          "edit",
			"status":        "completed",
			"content": []map[string]any{{
				"type":    "diff",
				"path":    "internal/cache/pager.go",
				"oldText": "return prefix",
				"newText": "return prefix + cursor",
			}},
		})
		// Final assistant reply
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m-final", "content": map[string]any{"type": "text", "text": "All fixed."}})
		_ = f.Close()

		if strings.Contains(ptyOut.String(), "Step 1: inspect") {
			t.Fatalf("thought leaked into PTY stdout: %q", ptyOut.String())
		}
		rawBytes, _ := os.ReadFile(lp)
		if strings.Contains(string(rawBytes), "replayed thought") {
			t.Fatalf("skipReplayLog failed to suppress replayed thought")
		}

		tr := newTranscript(lp, "acp")
		tr.update()
		msgs := tr.view()
		if len(msgs) != 5 {
			t.Fatalf("got %d msgs: %+v", len(msgs), msgs)
		}
		if msgs[1].Kind != "thought" || msgs[1].Text != "Step 1: inspect cache key logic." || msgs[1].Status != "done" {
			t.Fatalf("msg[1] thought = %+v", msgs[1])
		}
		if msgs[2].Kind != "assistant" || msgs[2].Phase != "interim" || msgs[2].Text != "Editing file now." {
			t.Fatalf("msg[2] interim = %+v", msgs[2])
		}
		if msgs[3].Kind != "tool" || msgs[3].Category != "edit" || msgs[3].Status != "done" || msgs[3].DiffStat == nil || msgs[3].DiffStat.Added != 1 || msgs[3].DiffStat.Removed != 1 {
			t.Fatalf("msg[3] tool = %+v", msgs[3])
		}
		if msgs[4].Kind != "assistant" || msgs[4].Phase != "" || msgs[4].Text != "All fixed." {
			t.Fatalf("msg[4] final = %+v", msgs[4])
		}

		// Router / lastMessage MUST return only assistant text, NEVER thought (even when thought is the last message).
		lpThoughtLast := filepath.Join(tmp, "thought-last.jsonl")
		_ = os.WriteFile(lpThoughtLast, []byte(strings.Join([]string{
			`{"type":"user","text":"hi"}`,
			`{"type":"assistant","text":"visible reply"}`,
			`{"type":"thought_chunk","id":"th-9","text":"private chain of thought"}`,
		}, "\n")+"\n"), 0o600)
		node := &gcMockNode{
			panes: []gcMockPane{{name: "wk-acp", paneID: "w1:p1", wsID: "w1", kind: "cursor", status: "idle", cwd: tmp}},
		}
		srv, sp := newWorkerGCTestEnv(t, node, nil)
		// Point pane to lpThoughtLast via agent.get mock? Simpler: test lastMessage scan contract directly + via /last endpoint if path resolved.
		tr2 := newTranscript(lpThoughtLast, "acp")
		tr2.update()
		var latestAssistant string
		for i := len(tr2.view()) - 1; i >= 0; i-- {
			if tr2.view()[i].Kind == "assistant" {
				latestAssistant = tr2.view()[i].Text
				break
			}
		}
		if latestAssistant != "visible reply" || strings.Contains(latestAssistant, "private chain of thought") {
			t.Fatalf("latestAssistant = %q, want visible reply", latestAssistant)
		}
		// Verify lastMessage HTTP endpoint also respects Kind=="assistant" when reading via bridge pane meta.
		td := srv.bridgeTranscriptDir("cursor")
		_ = os.MkdirAll(td, 0o700)
		_ = writeACPPaneMeta(td, acpPaneMeta{PaneID: "w1:p1", SessionID: "s-last", Path: lpThoughtLast})
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w1:p1/last", nil)
		req.SetPathValue("id", "w1:p1")
		rec := httptest.NewRecorder()
		srv.lastMessage(rec, req)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "private chain of thought") {
			t.Fatalf("lastMessage leaked thought or failed: code=%d body=%s", rec.Code, rec.Body.String())
		}
		_ = sp
	})

	t.Run("acp_same_message_id_multi_segment_thought_unique_step_ids", func(t *testing.T) {
		tmp := t.TempDir()
		lp := filepath.Join(tmp, "sess-same-mid.jsonl")
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		var ptyOut bytes.Buffer
		b := &acpBridge{
			provider:   cursorProvider{},
			stdout:     &ptyOut,
			logPath:    lp,
			logFile:    f,
			toolTitles: map[string]string{},
			turnSeq:    1,
		}
		sendUpd := func(upd map[string]any) {
			raw, _ := json.Marshal(map[string]any{"sessionId": "s-same", "update": upd})
			b.handleNotification(rpcFrame{Method: "session/update", Params: raw})
		}
		b.appendLog(acpLogEntry{Type: "user", Text: "audit multi-step turn"})
		// Three separate thought blocks separated by tool calls, all reusing the exact same messageId.
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "acp-shared-thought", "content": map[string]any{"type": "text", "text": "**Phase 1**: "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "acp-shared-thought", "content": map[string]any{"type": "text", "text": "inspect config."}})
		sendUpd(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Read config", "kind": "read", "status": "completed"})
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "acp-shared-thought", "content": map[string]any{"type": "text", "text": "**Phase 2**: patch parser."}})
		sendUpd(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-2", "title": "Edit parser", "kind": "edit", "status": "completed"})
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "messageId": "acp-shared-thought", "content": map[string]any{"type": "text", "text": "**Phase 3**: run tests."}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "m-done", "content": map[string]any{"type": "text", "text": "Done."}})
		_ = f.Close()

		tr := newTranscript(lp, "acp")
		tr.update()
		var thoughtIDs []string
		var thoughtTexts []string
		for _, m := range tr.view() {
			if m.Kind == "thought" {
				thoughtIDs = append(thoughtIDs, m.StepID)
				thoughtTexts = append(thoughtTexts, m.Text)
			}
		}
		if len(thoughtIDs) != 3 {
			t.Fatalf("got %d thought blocks (%v), want 3", len(thoughtIDs), thoughtIDs)
		}
		if thoughtTexts[0] != "**Phase 1**: inspect config." {
			t.Fatalf("consecutive chunks failed to merge: %q", thoughtTexts[0])
		}
		seen := map[string]bool{}
		for _, id := range thoughtIDs {
			if id == "" || seen[id] {
				t.Fatalf("duplicate or empty thought step_id %q in %v", id, thoughtIDs)
			}
			seen[id] = true
		}

		// Legacy JSONL already on disk with identical raw IDs across non-consecutive thoughts
		// must also get globally unique, byte-offset-disambiguated StepIDs.
		lpLegacy := filepath.Join(tmp, "legacy-dup-id.jsonl")
		_ = os.WriteFile(lpLegacy, []byte(strings.Join([]string{
			`{"type":"user","text":"go"}`,
			`{"type":"thought_chunk","id":"acp-dup","text":"block A part 1 "}`,
			`{"type":"thought_chunk","id":"acp-dup","text":"part 2"}`,
			`{"type":"tool","id":"t1","title":"Bash","kind":"command","status":"completed","output":"ok"}`,
			`{"type":"thought_chunk","id":"acp-dup","text":"block B"}`,
			`{"type":"tool","id":"t2","title":"Bash","kind":"command","status":"completed","output":"ok"}`,
			`{"type":"thought_chunk","id":"acp-dup","text":"block C"}`,
			`{"type":"assistant","text":"finished"}`,
		}, "\n")+"\n"), 0o600)
		trLeg := newTranscript(lpLegacy, "acp")
		trLeg.update()
		legSeen := map[string]bool{}
		legCount := 0
		for _, m := range trLeg.view() {
			if m.Kind != "thought" {
				continue
			}
			legCount++
			if m.StepID == "" || legSeen[m.StepID] {
				t.Fatalf("legacy duplicate thought step_id %q", m.StepID)
			}
			legSeen[m.StepID] = true
		}
		if legCount != 3 {
			t.Fatalf("legacy thought count = %d, want 3", legCount)
		}
	})

	t.Run("code_mode_tool_summary_strips_exec_directives_and_scaffolding", func(t *testing.T) {
		// 1) Direct formatACPToolInput / buildToolMessage skips leading // @exec directive headers.
		gotExec := formatACPToolInput(json.RawMessage(`{"code":"// @exec: {\"yield_time_ms\": 800000, \"max_output_tokens\": 50000}\npython3 check_build.py --fast"}`))
		if gotExec != "python3 check_build.py --fast" {
			t.Fatalf("formatACPToolInput with @exec header = %q, want intent line", gotExec)
		}
		gotExecOnly := formatACPToolInput(json.RawMessage(`{"code":"// @exec: {\"max_output_tokens\": 50000}"}`))
		if gotExecOnly != "" {
			t.Fatalf("formatACPToolInput directive-only = %q, want empty", gotExecOnly)
		}
		gotBlockComment := formatACPToolInput(json.RawMessage(`{"code":"/* @exec {\"timeout\": 30} */\n// helper comment\ngo test ./internal/..."}`))
		if gotBlockComment != "go test ./internal/..." {
			t.Fatalf("formatACPToolInput block comment = %q, want go test ./internal/...", gotBlockComment)
		}
		gotPlain := buildToolMessage("exec", json.RawMessage(`"// @exec: {\"yield_time_ms\": 1000}\nmake lint"`))
		if gotPlain.Input != "make lint" || !strings.Contains(gotPlain.Detail, "@exec") {
			t.Fatalf("plain @exec buildToolMessage = %+v", gotPlain)
		}

		// 2) ACP JSONL (including legacy logs already on disk) replaces Code Mode boilerplate with clean semantic title.
		tmp := t.TempDir()
		lp := filepath.Join(tmp, "code-mode.jsonl")
		_ = os.WriteFile(lp, []byte(strings.Join([]string{
			`{"type":"user","text":"inspect build"}`,
			`{"type":"tool","id":"t1","title":"Read: SUMMARY.md (+4)","kind":"read","status":"completed","input":"code: // @exec: {\"max_output_tokens\": 50000}","locations":["/tmp/SUMMARY.md"]}`,
			`{"type":"tool","id":"t2","title":"Bash: go test -race ./... (+2)","kind":"execute","status":"completed","input":"code: const [a, b] = await Promise.all([tools.bash({command:\"go test\"})]);","output":"PASS"}`,
			`{"type":"tool","id":"t3","title":"Read: config.go","kind":"read","status":"completed","input":"const home = \"/tmp\";","locations":["/tmp/config.go"]}`,
			`{"type":"tool","id":"t4","title":"exec","kind":"execute","status":"completed","input":"code: // @exec: {\"yield_time_ms\": 800000}\npytest -q tests/"}`,
			`{"type":"tool","id":"t5","title":"exec","kind":"execute","status":"completed","input":"code: // @exec: {\"yield_time_ms\": 800000}"}`,
			`{"type":"tool","id":"t6","title":"Bash","kind":"execute","status":"completed","input":"git status --short","output":"M app.js"}`,
			`{"type":"assistant","text":"Done."}`,
		}, "\n")+"\n"), 0o600)
		tr := newTranscript(lp, "acp")
		tr.update()
		var tools []*Message
		for _, m := range tr.view() {
			if m.Kind == "tool" {
				tools = append(tools, m)
			}
		}
		if len(tools) != 6 {
			t.Fatalf("got %d tools, want 6", len(tools))
		}
		if tools[0].Summary != "SUMMARY.md (+4)" || strings.Contains(tools[0].Summary, "@exec") {
			t.Fatalf("tool[0] summary = %q, want SUMMARY.md (+4)", tools[0].Summary)
		}
		if tools[1].Summary != "go test -race ./... (+2)" || strings.Contains(tools[1].Summary, "const [a") {
			t.Fatalf("tool[1] summary = %q, want go test -race ./... (+2)", tools[1].Summary)
		}
		if tools[2].Summary != "config.go" {
			t.Fatalf("tool[2] summary = %q, want config.go", tools[2].Summary)
		}
		if tools[3].Summary != "pytest -q tests/" {
			t.Fatalf("tool[3] summary = %q, want pytest -q tests/", tools[3].Summary)
		}
		if tools[4].Summary != "" || strings.Contains(tools[4].Input, "@exec") {
			t.Fatalf("tool[4] directive-only = %+v, want clean empty summary", tools[4])
		}
		if tools[5].Summary != "git status --short" {
			t.Fatalf("tool[5] plain bash summary = %q, want git status --short", tools[5].Summary)
		}
	})

	t.Run("claude_thinking_truncation_and_honest_zero_duration", func(t *testing.T) {
		// 5000-byte thought fits inside raised 8000-byte limit without truncation.
		midThought := strings.Repeat("Check edge case carefully. ", 185) // ~4995 bytes
		// 9500-byte thought exceeds maxThought=8000 and sets Truncated=true.
		longThought := strings.Repeat("Inspect concurrency invariant carefully. ", 235) // ~9635 bytes
		midJSON, _ := json.Marshal(midThought)
		longJSON, _ := json.Marshal(longThought)

		msgs := parse(t, "claude", strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-02T03:00:00Z","message":{"content":"audit locking"}}`,
			`{"type":"assistant","timestamp":"2026-12-02T03:00:02Z","message":{"id":"m-mid","content":[{"type":"thinking","thinking":` + string(midJSON) + `}]}}`,
			`{"type":"assistant","timestamp":"2026-12-02T03:00:05Z","message":{"id":"m-long","content":[{"type":"thinking","thinking":` + string(longJSON) + `},{"type":"text","text":"Audit done."}]}}`,
		}, "\n")+"\n")

		var thoughts []*Message
		for _, m := range msgs {
			if m.Kind == "thought" {
				thoughts = append(thoughts, m)
			}
		}
		if len(thoughts) != 2 {
			t.Fatalf("got %d claude thoughts, want 2", len(thoughts))
		}
		if thoughts[0].Truncated || thoughts[0].DurationMs != 0 {
			t.Fatalf("mid thought = truncated:%v dur:%d, want false/0", thoughts[0].Truncated, thoughts[0].DurationMs)
		}
		if !thoughts[1].Truncated || thoughts[1].DurationMs != 0 {
			t.Fatalf("long thought = truncated:%v dur:%d, want true/0", thoughts[1].Truncated, thoughts[1].DurationMs)
		}
		if len(thoughts[1].Text) > maxThought+16 || !strings.HasSuffix(thoughts[1].Text, "…") {
			t.Fatalf("long thought clipped unexpectedly: len=%d suffix=%q", len(thoughts[1].Text), thoughts[1].Text[len(thoughts[1].Text)-8:])
		}
		rawWire, _ := json.Marshal(thoughts[1])
		if strings.Contains(string(rawWire), `"duration_ms"`) || !strings.Contains(string(rawWire), `"truncated":true`) {
			t.Fatalf("long thought wire JSON = %s, want omitted duration_ms and truncated:true", string(rawWire))
		}
	})
}

func TestSearchHitIncludesTopic(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now().UTC()
	sp.mu.Lock()
	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "calico", Thread: "chat:main", Topic: "worker-drawer-polish", Text: "Optimized cold load transition for worker drawer.", At: now},
		{ID: "e2", Role: "user", Thread: "chat:main", InPlace: true, Re: &Quote{Entry: "e1", Who: "Calico"}, Text: "Followup hidden detail about cross-dissolve veil.", At: now.Add(time.Second)},
	}
	sp.mu.Unlock()
	rec := call("GET", "/api/super/search?q=transition", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/search = %d: %s", rec.Code, rec.Body.String())
	}
	var out SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 || out.Results[0].Topic != "worker-drawer-polish" {
		t.Fatalf("search results = %+v, want 1 hit with topic worker-drawer-polish", out.Results)
	}
	rec2 := call("GET", "/api/super/search?q=cross-dissolve", nil)
	if rec2.Code != 200 {
		t.Fatalf("GET /api/super/search in_place = %d: %s", rec2.Code, rec2.Body.String())
	}
	var out2 SearchResult
	if err := json.Unmarshal(rec2.Body.Bytes(), &out2); err != nil {
		t.Fatal(err)
	}
	if len(out2.Results) != 1 || !out2.Results[0].InPlace || out2.Results[0].TargetID != "e1" || out2.Results[0].Topic != "worker-drawer-polish" {
		t.Fatalf("in_place search results = %+v, want topic inherited from parent e1", out2.Results)
	}
}
