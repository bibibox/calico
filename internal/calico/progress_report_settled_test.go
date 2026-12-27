package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeJSONLLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
}

func claudeToolUseLine(ts time.Time, msgID, toolID, name string, input map[string]any) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "assistant",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{
			"id": msgID,
			"content": []map[string]any{
				{"type": "tool_use", "id": toolID, "name": name, "input": input},
			},
		},
	})
	return string(b)
}

func claudeToolResultLine(ts time.Time, toolID, content string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "user",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{
			"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": toolID, "content": content},
			},
		},
	})
	return string(b)
}

func claudeAssistantTextLine(ts time.Time, msgID, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "assistant",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{
			"id": msgID,
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
		},
	})
	return string(b)
}

func claudeUserTextLine(ts time.Time, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "user",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"message": map[string]any{
			"content": text,
		},
	})
	return string(b)
}

func agyPlannerLine(ts time.Time, content string, toolCalls []map[string]any) string {
	obj := map[string]any{
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": ts.UTC().Format(time.RFC3339),
		"content":    content,
	}
	if len(toolCalls) > 0 {
		obj["tool_calls"] = toolCalls
	}
	b, _ := json.Marshal(obj)
	return string(b)
}

func agyGenericResultLine(start, end time.Time, output string) string {
	content := fmt.Sprintf("Created At: %s\nCompleted At: %s\n%s",
		start.UTC().Format(time.RFC3339),
		end.UTC().Format(time.RFC3339),
		output,
	)
	b, _ := json.Marshal(map[string]any{
		"type":       "GENERIC",
		"created_at": end.UTC().Format(time.RFC3339),
		"content":    content,
	})
	return string(b)
}

func codexToolCallLine(ts time.Time, callID, name string, args map[string]any) string {
	rawArgs, _ := json.Marshal(args)
	b, _ := json.Marshal(map[string]any{
		"type":      "response_item",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":      "function_call",
			"call_id":   callID,
			"name":      name,
			"arguments": string(rawArgs),
		},
	})
	return string(b)
}

func codexToolOutputLine(ts time.Time, callID, output string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "response_item",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type":    "function_call_output",
			"call_id": callID,
			"output":  output,
		},
	})
	return string(b)
}

func codexAssistantLine(ts time.Time, text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":      "response_item",
		"timestamp": ts.UTC().Format(time.RFC3339Nano),
		"payload": map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []map[string]any{
				{"type": "output_text", "text": text},
			},
		},
	})
	return string(b)
}

func countFinishedTurnTriggers(trigs []*Trigger) int {
	n := 0
	for _, tr := range trigs {
		if tr != nil && strings.Contains(tr.Text, "finished a turn.") {
			n++
		}
	}
	return n
}

func TestClosingReportSuppressesDuplicateTurnSettled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("direct settle after report without transcript deduplicates cleanly", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-close", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-close"] = &Worker{
			Name: "wk-close", Kind: "claude", Cwd: "/tmp", Task: "fix lint warnings",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-close"] = t0.Add(-30 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-close", "All lint warnings fixed and verified."); err != nil {
			t.Fatalf("Report: %v", err)
		}
		mock.setPane("wk-close", "done", "⏺ Bash(calico report \"All lint warnings fixed and verified.\")\n  ⎿ {\"ok\": true}\n● All done.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-close"]
		status := w.Status
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if status != "done" {
			t.Fatalf("status = %q, want done", status)
		}
		if len(trigs) != 1 || countFinishedTurnTriggers(trigs) != 0 {
			t.Fatalf("expected only the report trigger (no duplicate finished-a-turn), got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("transcript-backed closing report stays deduped across slow closing reply and plan closure", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 5, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		sid := "sess-close-agy-1"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-agy-close", paneID: "w2:p1", wsID: "w2", kind: "agy", status: "working", cwd: "/tmp", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-agy-close"] = &Worker{
			Name: "wk-agy-close", Kind: "agy", Cwd: "/tmp", Task: "ship feature",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-2 * time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-agy-close"] = t0.Add(-60 * time.Second)
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(-20*time.Second), "", []map[string]any{
				{"name": "edit_file", "args": map[string]any{"Path": "/tmp/a.go"}},
			}),
			agyGenericResultLine(t0.Add(-20*time.Second), t0.Add(-18*time.Second), "edited"),
			agyPlannerLine(t0, "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "/usr/local/bin/calico report 'Shipped feature cleanly'"}},
			}),
		})

		if err := sp.Report("wk-agy-close", "Shipped feature cleanly"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Simulate a slow multi-tick closing reply streaming (even >20s with multiple
		// screen updates) and a final update_steps bookkeeping call, with zero new
		// substantive tools after `calico report`.
		setNow(t0.Add(5 * time.Second))
		mock.setPane("wk-agy-close", "working", "Streaming closing summary part 1...")
		sp.tick(ctx)
		setNow(t0.Add(15 * time.Second))
		mock.setPane("wk-agy-close", "working", "Streaming closing summary part 2...")
		sp.tick(ctx)
		setNow(t0.Add(25 * time.Second))
		mock.setPane("wk-agy-close", "working", "Streaming closing summary part 3...")
		sp.tick(ctx)

		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(-20*time.Second), "", []map[string]any{
				{"name": "edit_file", "args": map[string]any{"Path": "/tmp/a.go"}},
			}),
			agyGenericResultLine(t0.Add(-20*time.Second), t0.Add(-18*time.Second), "edited"),
			agyPlannerLine(t0, "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "/usr/local/bin/calico report 'Shipped feature cleanly'"}},
			}),
			agyGenericResultLine(t0, t0.Add(1*time.Second), `{"ok": true}`),
			agyPlannerLine(t0.Add(2*time.Second), "", []map[string]any{
				{"name": "update_steps", "args": map[string]any{"steps": []map[string]any{{"title": "Ship", "status": "done"}}}},
			}),
			agyGenericResultLine(t0.Add(2*time.Second), t0.Add(2*time.Second), "OK"),
			agyPlannerLine(t0.Add(26*time.Second), "All done and reported.", nil),
		})
		setNow(t0.Add(27 * time.Second))
		mock.setPane("wk-agy-close", "done", "All done and reported.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		status := sp.st.Workers["wk-agy-close"].Status
		sp.mu.Unlock()
		if status != "done" {
			t.Fatalf("status = %q, want done", status)
		}
		if len(trigs) != 1 || countFinishedTurnTriggers(trigs) != 0 {
			t.Fatalf("closing report with slow streaming reply should stay deduped, got %d triggers: %+v", len(trigs), trigs)
		}
	})

	t.Run("mid-turn report followed by work and then a second closing report stays deduped", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 10, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		sid := "sess-two-reports-claude"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-two-rep", paneID: "w3:p1", wsID: "w3", kind: "claude", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-two-rep"] = &Worker{
			Name: "wk-two-rep", Kind: "claude", Cwd: "/tmp/proj", Task: "two-phase refactor",
			Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-2 * time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-two-rep"] = t0.Add(-30 * time.Second)
		sp.mu.Unlock()

		trPath := filepath.Join(s.claudeConfigDir(), "projects", "proj-two-rep", sid+".jsonl")
		lines := []string{
			claudeUserTextLine(t0.Add(-30*time.Second), "Do two-phase refactor"),
			claudeToolUseLine(t0, "m1", "tu1", "Bash", map[string]any{"command": "calico report 'Phase 1 done'"}),
			claudeToolResultLine(t0.Add(100*time.Millisecond), "tu1", `{"ok": true}`),
		}
		writeJSONLLines(t, trPath, lines)

		// Report #1 (mid-turn progress)
		if err := sp.Report("wk-two-rep", "Phase 1 done"); err != nil {
			t.Fatalf("Report #1: %v", err)
		}

		// Worker continues working on phase 2, then sends Report #2 (final)
		setNow(t0.Add(10 * time.Second))
		lines = append(lines,
			claudeToolUseLine(t0.Add(5*time.Second), "m2", "tu2", "Edit", map[string]any{"file_path": "/tmp/proj/a.go"}),
			claudeToolResultLine(t0.Add(6*time.Second), "tu2", "ok"),
			claudeToolUseLine(t0.Add(10*time.Second), "m3", "tu3", "Bash", map[string]any{"command": "calico report 'Phase 2 done; all complete'"}),
			claudeToolResultLine(t0.Add(10*time.Second+100*time.Millisecond), "tu3", `{"ok": true}`),
			claudeAssistantTextLine(t0.Add(11*time.Second), "m4", "All complete."),
		)
		writeJSONLLines(t, trPath, lines)

		if err := sp.Report("wk-two-rep", "Phase 2 done; all complete"); err != nil {
			t.Fatalf("Report #2: %v", err)
		}
		setNow(t0.Add(12 * time.Second))
		mock.setPane("wk-two-rep", "done", "● All complete.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 0 {
			t.Fatalf("expected 2 report triggers and 0 finished-a-turn after final closing report, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("no-transcript worker with single brief closing-reply tick stays deduped", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 15, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-remote-close", paneID: "w4:p1", wsID: "w4", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-remote-close"] = &Worker{
			Name: "wk-remote-close", Kind: "claude", Cwd: "/tmp", Task: "check metrics",
			Thread: mainThread, PaneID: "w4:p1", WorkspaceID: "w4",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-remote-close"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-remote-close", "Metrics healthy."); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Tick 1 (1.5s): tool result returns
		setNow(t0.Add(1500 * time.Millisecond))
		mock.setPane("wk-remote-close", "working", "⏺ Bash(calico report \"Metrics healthy.\")\n  ⎿ {\"ok\": true}\n✻ Thinking… (1s · esc to interrupt)")
		sp.tick(ctx)
		// Tick 2 (3.0s): closing text appears (1 screen change after initial post-report sample, within close grace)
		setNow(t0.Add(3 * time.Second))
		mock.setPane("wk-remote-close", "working", "⏺ Bash(calico report \"Metrics healthy.\")\n  ⎿ {\"ok\": true}\n● Metrics look healthy; reported to Calico.")
		sp.tick(ctx)
		// Tick 3 (4.5s): settles cleanly
		setNow(t0.Add(4500 * time.Millisecond))
		mock.setPane("wk-remote-close", "done", "⏺ Bash(calico report \"Metrics healthy.\")\n  ⎿ {\"ok\": true}\n● Metrics look healthy; reported to Calico.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 1 || countFinishedTurnTriggers(trigs) != 0 {
			t.Fatalf("brief closing reply on no-transcript worker must stay deduped, got %d triggers: %+v", len(trigs), trigs)
		}
	})

	t.Run("closing report settling to herdr idle transitions to sticky done across polls", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 17, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-idle-done", paneID: "w5:p1", wsID: "w5", kind: "codex", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-idle-done"] = &Worker{
			Name: "wk-idle-done", Kind: "codex", Cwd: "/tmp", Task: "fix race",
			Thread: mainThread, PaneID: "w5:p1", WorkspaceID: "w5",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-idle-done"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-idle-done", "Race fixed and verified."); err != nil {
			t.Fatalf("Report: %v", err)
		}
		// Herdr reports "idle" (sitting at prompt) after the closing report.
		setNow(t0.Add(2 * time.Second))
		mock.setPane("wk-idle-done", "idle", "● Reported.\n› ")
		sp.tick(ctx)

		sp.mu.Lock()
		st1 := sp.st.Workers["wk-idle-done"].Status
		_, trackStillPresent := sp.workerReportState["wk-idle-done"]
		sp.mu.Unlock()
		if st1 != workerStatusDone {
			t.Fatalf("status after closing report + herdr idle = %q, want done", st1)
		}
		if trackStillPresent {
			t.Fatal("workerReportState should be cleared after closing report settles")
		}

		// Subsequent ticks where herdr continues reporting "idle" must NOT revert "done" -> "idle".
		setNow(t0.Add(5 * time.Second))
		sp.tick(ctx)
		sp.mu.Lock()
		st2 := sp.st.Workers["wk-idle-done"].Status
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if st2 != workerStatusDone {
			t.Fatalf("status on subsequent idle poll = %q, want sticky done", st2)
		}
		if len(trigs) != 1 || countFinishedTurnTriggers(trigs) != 0 {
			t.Fatalf("expected only report trigger (no duplicate finished-a-turn), got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("fast-turn starting or idle worker reporting before working tick still settles to done", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 18, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-fast-start", paneID: "w6:p1", wsID: "w6", kind: "claude", status: "idle", cwd: "/tmp", screen: "● Done.\n❯ "},
			{name: "wk-fast-idle", paneID: "w7:p1", wsID: "w7", kind: "claude", status: "idle", cwd: "/tmp", screen: "● Done.\n❯ "},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-fast-start"] = &Worker{
			Name: "wk-fast-start", Kind: "claude", Cwd: "/tmp", Task: "quick check",
			Thread: mainThread, PaneID: "w6:p1", WorkspaceID: "w6",
			CreatedBy: routerName, CreatedAt: t0.Add(-10 * time.Second), Status: workerStatusStarting,
		}
		sp.st.Workers["wk-fast-idle"] = &Worker{
			Name: "wk-fast-idle", Kind: "claude", Cwd: "/tmp", Task: "quick follow-up",
			Thread: mainThread, PaneID: "w7:p1", WorkspaceID: "w7",
			CreatedBy: routerName, CreatedAt: t0.Add(-30 * time.Second), Status: workerStatusIdle,
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-fast-start"] = t0.Add(-5 * time.Second)
		sp.workerTurnAt["wk-fast-idle"] = t0.Add(-5 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-fast-start", "Quick check complete."); err != nil {
			t.Fatalf("Report fast-start: %v", err)
		}
		if err := sp.Report("wk-fast-idle", "Quick follow-up complete."); err != nil {
			t.Fatalf("Report fast-idle: %v", err)
		}

		// Tick right away settles starting -> done; after fastSettleDelay settles idle -> done.
		setNow(t0.Add(1 * time.Second))
		sp.tick(ctx)
		setNow(t0.Add(6 * time.Second))
		sp.tick(ctx)

		sp.mu.Lock()
		stStart := sp.st.Workers["wk-fast-start"].Status
		stIdle := sp.st.Workers["wk-fast-idle"].Status
		_, trStart := sp.workerReportState["wk-fast-start"]
		_, trIdle := sp.workerReportState["wk-fast-idle"]
		sp.mu.Unlock()
		if stStart != workerStatusDone || trStart {
			t.Fatalf("wk-fast-start: status=%q hasReportState=%v, want done/false", stStart, trStart)
		}
		if stIdle != workerStatusDone || trIdle {
			t.Fatalf("wk-fast-idle: status=%q hasReportState=%v, want done/false", stIdle, trIdle)
		}

		// Delivering a new follow-up prompt unsticks "done" on the next idle poll.
		sp.mu.Lock()
		follow := sp.ingestLocked("router", mainThread, routerName, "Run one more check", "", "wk-fast-idle", "")
		sp.mu.Unlock()
		sp.deliverWithLive(ctx, "wk-fast-idle", []*Trigger{follow}, nil, false)
		setNow(t0.Add(7 * time.Second))
		sp.tick(ctx)
		sp.mu.Lock()
		stAfterSend := sp.st.Workers["wk-fast-idle"].Status
		sp.mu.Unlock()
		if stAfterSend != workerStatusIdle {
			t.Fatalf("status after follow-up delivery to done worker = %q, want idle", stAfterSend)
		}
		_ = mock
	})

	t.Run("parseReport preserves backwards compatibility and supports trailing worker flag", func(t *testing.T) {
		t.Parallel()
		b1, err := parseReport([]string{"All done"}, nil, true)
		if err != nil || b1["worker"] != "" || b1["text"] != "All done" {
			t.Fatalf("parseReport plain = (%+v, %v)", b1, err)
		}
		b2, err := parseReport([]string{"--worker", "wk-1", "Phase 1 done"}, nil, true)
		if err != nil || b2["worker"] != "wk-1" || b2["text"] != "Phase 1 done" {
			t.Fatalf("parseReport leading flag = (%+v, %v)", b2, err)
		}
		b3, err := parseReport([]string{"Phase 2 done", "--worker", "wk-2"}, nil, true)
		if err != nil || b3["worker"] != "wk-2" || b3["text"] != "Phase 2 done" {
			t.Fatalf("parseReport trailing flag = (%+v, %v)", b3, err)
		}
	})
}

func TestMidTurnReportFollowedByWorkTriggersTurnSettled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("claude transcript detects post-report tool call even with zero working ticks", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 20, 0, 0, time.UTC)
		sid := "sess-claude-mid-1"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-cl-mid", paneID: "w10:p1", wsID: "w10", kind: "claude", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-cl-mid"] = &Worker{
			Name: "wk-cl-mid", Kind: "claude", Cwd: "/tmp/proj", Task: "multi-step migration",
			Thread: mainThread, PaneID: "w10:p1", WorkspaceID: "w10", Session: sid, Topic: "数据库迁移",
			CreatedBy: routerName, CreatedAt: t0.Add(-2 * time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-cl-mid"] = t0.Add(-30 * time.Second)
		sp.mu.Unlock()

		trPath := filepath.Join(s.claudeConfigDir(), "projects", "proj-mid", sid+".jsonl")
		writeJSONLLines(t, trPath, []string{
			claudeUserTextLine(t0.Add(-30*time.Second), "Run migration phase 1 and phase 2"),
			claudeToolUseLine(t0, "m1", "tu1", "Bash", map[string]any{"command": "calico report 'Phase 1 done, starting phase 2'"}),
			claudeToolResultLine(t0.Add(100*time.Millisecond), "tu1", `{"ok": true}`),
		})

		if err := sp.Report("wk-cl-mid", "Phase 1 done, starting phase 2"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Worker continues working with a new Edit tool call and settles before any
		// intermediate working tick fires.
		writeJSONLLines(t, trPath, []string{
			claudeUserTextLine(t0.Add(-30*time.Second), "Run migration phase 1 and phase 2"),
			claudeToolUseLine(t0, "m1", "tu1", "Bash", map[string]any{"command": "calico report 'Phase 1 done, starting phase 2'"}),
			claudeToolResultLine(t0.Add(100*time.Millisecond), "tu1", `{"ok": true}`),
			claudeToolUseLine(t0.Add(500*time.Millisecond), "m2", "tu2", "Edit", map[string]any{"file_path": "/tmp/proj/migrate.go"}),
			claudeToolResultLine(t0.Add(800*time.Millisecond), "tu2", "updated"),
			claudeAssistantTextLine(t0.Add(1*time.Second), "m3", "Phase 2 edits complete."),
		})
		mock.setPane("wk-cl-mid", "idle", "● Phase 2 edits complete.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-cl-mid"]
		status := w.Status
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()

		if status != "idle" {
			t.Fatalf("status = %q, want idle", status)
		}
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("expected report trigger + finished-a-turn trigger, got %d: %+v", len(trigs), trigs)
		}
		if !strings.Contains(trigs[1].Text, "Phase 2 edits complete.") {
			t.Fatalf("finished-a-turn trigger missing final message: %q", trigs[1].Text)
		}
		if trigs[1].Topic != "数据库迁移" {
			t.Fatalf("finished-a-turn trigger Topic = %q, want 数据库迁移", trigs[1].Topic)
		}
	})

	t.Run("codex transcript detects post-report tool call and does not misclassify grep calico report", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 25, 0, 0, time.UTC)
		sid := "11111111-2222-3333-4444-555555555555"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-codex-mid", paneID: "w11:p1", wsID: "w11", kind: "codex", status: "working", cwd: "/tmp/repo", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-codex-mid"] = &Worker{
			Name: "wk-codex-mid", Kind: "codex", Cwd: "/tmp/repo", Task: "audit report callers",
			Thread: mainThread, PaneID: "w11:p1", WorkspaceID: "w11", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-codex-mid"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		codexRoot := envOr("CODEX_HOME", filepath.Join(s.home, ".codex"))
		trPath := filepath.Join(codexRoot, "sessions", "2026", "12", "06", "rollout-2026-12-06T10-25-00-"+sid+".jsonl")
		writeJSONLLines(t, trPath, []string{
			codexToolCallLine(t0, "c1", "exec_command", map[string]any{"cmd": "/usr/local/bin/calico report 'Phase 1 audit done'"}),
			codexToolOutputLine(t0.Add(100*time.Millisecond), "c1", `{"ok": true}`),
		})
		if err := sp.Report("wk-codex-mid", "Phase 1 audit done"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Worker runs `git grep "calico report"` after reporting: must NOT be
		// treated as a second closing `calico report`!
		writeJSONLLines(t, trPath, []string{
			codexToolCallLine(t0, "c1", "exec_command", map[string]any{"cmd": "/usr/local/bin/calico report 'Phase 1 audit done'"}),
			codexToolOutputLine(t0.Add(100*time.Millisecond), "c1", `{"ok": true}`),
			codexToolCallLine(t0.Add(2*time.Second), "c2", "exec_command", map[string]any{"cmd": `git grep -n "calico report" internal/calico/`}),
			codexToolOutputLine(t0.Add(3*time.Second), "c2", "internal/calico/cli.go:466"),
			codexAssistantLine(t0.Add(4*time.Second), "Found 1 caller in cli.go."),
		})
		mock.setPane("wk-codex-mid", "done", "● Found 1 caller in cli.go.\n› ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("git grep 'calico report' after report must still trigger finished-a-turn, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("agy transcript detects post-report tool call and notifies router on settle", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 27, 0, 0, time.UTC)
		sid := "sess-agy-mid-1"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-agy-mid", paneID: "w11b:p1", wsID: "w11b", kind: "agy", status: "working", cwd: "/tmp/repo", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-agy-mid"] = &Worker{
			Name: "wk-agy-mid", Kind: "agy", Cwd: "/tmp/repo", Task: "implement and test",
			Thread: mainThread, PaneID: "w11b:p1", WorkspaceID: "w11b", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-agy-mid"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0, "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "calico report 'Phase 1 done'"}},
			}),
			agyGenericResultLine(t0, t0.Add(100*time.Millisecond), `{"ok": true}`),
		})
		if err := sp.Report("wk-agy-mid", "Phase 1 done"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0, "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "calico report 'Phase 1 done'"}},
			}),
			agyGenericResultLine(t0, t0.Add(100*time.Millisecond), `{"ok": true}`),
			agyPlannerLine(t0.Add(2*time.Second), "", []map[string]any{
				{"name": "edit_file", "args": map[string]any{"Path": "/tmp/repo/fix.go"}},
			}),
			agyGenericResultLine(t0.Add(2*time.Second), t0.Add(3*time.Second), "edited"),
			agyPlannerLine(t0.Add(4*time.Second), "Phase 2 edit finished.", nil),
		})
		mock.setPane("wk-agy-mid", "done", "Phase 2 edit finished.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("agy post-report edit_file must trigger finished-a-turn, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("compound command continuing well after report triggers turn settled", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
		msgs := []*Message{
			{Kind: "user", Text: "Build after progress ping", StartedAt: t0.Add(-10 * time.Second).UnixMilli()},
			{
				Kind:       "tool",
				Name:       "run_command",
				Category:   "command",
				Input:      `calico report "starting build" && ./build.sh`,
				StartedAt:  t0.UnixMilli(),
				DurationMs: (20 * time.Second).Milliseconds(),
			},
			{Kind: "assistant", Text: "Build finished with 2 warnings.", StartedAt: t0.Add(21 * time.Second).UnixMilli()},
		}
		if !transcriptHasPostReportWork(msgs, t0.Add(100*time.Millisecond), t0.Add(-10*time.Second)) {
			t.Fatalf("compound command running 20s after reportAt must be detected as post-report work")
		}
	})

	t.Run("indirect report invocation falls back to post-report tool timestamp", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 35, 0, 0, time.UTC)
		msgs := []*Message{
			{Kind: "user", Text: "Run wrapper and continue", StartedAt: t0.Add(-10 * time.Second).UnixMilli()},
			{Kind: "tool", Name: "Bash", Category: "command", Input: "./scripts/notify.sh", StartedAt: t0.Add(-500 * time.Millisecond).UnixMilli(), DurationMs: 600},
			{Kind: "tool", Name: "Edit", Category: "edit", Input: "server.go", StartedAt: t0.Add(3 * time.Second).UnixMilli(), DurationMs: 200},
			{Kind: "assistant", Text: "Updated server.go.", StartedAt: t0.Add(4 * time.Second).UnixMilli()},
		}
		if !transcriptHasPostReportWork(msgs, t0, t0.Add(-10*time.Second)) {
			t.Fatalf("tool started after indirect reportAt must be detected as post-report work")
		}
		// Without the subsequent Edit tool, indirect report stays closing (false).
		closing := []*Message{msgs[0], msgs[1], msgs[3]}
		if transcriptHasPostReportWork(closing, t0, t0.Add(-10*time.Second)) {
			t.Fatalf("indirect report with no subsequent tool must not trigger post-report work")
		}
	})

	t.Run("no-transcript worker detects post-report tool header on screen", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 40, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-scr-tool", paneID: "w12:p1", wsID: "w12", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-scr-tool"] = &Worker{
			Name: "wk-scr-tool", Kind: "claude", Cwd: "/tmp", Task: "run two stages",
			Thread: mainThread, PaneID: "w12:p1", WorkspaceID: "w12",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-scr-tool"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-scr-tool", "Stage 1 done"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Worker invokes a new Bash tool after calico report and then finishes.
		mock.setPane("wk-scr-tool", "working", strings.Join([]string{
			`⏺ Bash(calico report "Stage 1 done")`,
			`  ⎿ {"ok": true}`,
			`⏺ Bash(go test ./...)`,
			`  ⎿ Running tests...`,
		}, "\n"))
		sp.tick(ctx)

		mock.setPane("wk-scr-tool", "done", "● Stage 2 tests green.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("post-report tool header on screen must trigger finished-a-turn, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("no-transcript worker detects sustained screen progression across working ticks", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 45, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-scr-prog", paneID: "w13:p1", wsID: "w13", kind: "codex", status: "working", cwd: "/tmp", screen: "Stage 1..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.mu.Lock()
		sp.st.Workers["wk-scr-prog"] = &Worker{
			Name: "wk-scr-prog", Kind: "codex", Cwd: "/tmp", Task: "custom cli batch",
			Thread: mainThread, PaneID: "w13:p1", WorkspaceID: "w13",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-scr-prog"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-scr-prog", "Stage 1 complete"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		setNow(t0.Add(2 * time.Second))
		mock.setPane("wk-scr-prog", "working", "Stage 2: compiling module A...")
		sp.tick(ctx)
		setNow(t0.Add(4 * time.Second))
		mock.setPane("wk-scr-prog", "working", "Stage 2: linking module B...")
		sp.tick(ctx)
		setNow(t0.Add(6 * time.Second))
		mock.setPane("wk-scr-prog", "working", "Stage 2: verifying checksums...")
		sp.tick(ctx)

		setNow(t0.Add(8 * time.Second))
		mock.setPane("wk-scr-prog", "idle", "● Stage 2 finished cleanly.\n› ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("sustained working screen updates after report must trigger finished-a-turn, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("report followed by active background work waiting clears suppression when background completes", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 50, 0, 0, time.UTC)
		var clockMu sync.Mutex
		curNow := t0
		setNow := func(ts time.Time) { clockMu.Lock(); curNow = ts; clockMu.Unlock() }

		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-bg-after-rep", paneID: "w14:p1", wsID: "w14", kind: "agy", status: "working", cwd: "/tmp", screen: "Launching job..."},
		})
		sp.nowFn = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return curNow }
		sp.workerBgRecheckInterval = 5 * time.Second
		sp.mu.Lock()
		sp.st.Workers["wk-bg-after-rep"] = &Worker{
			Name: "wk-bg-after-rep", Kind: "agy", Cwd: "/tmp", Task: "run async pipeline",
			Thread: mainThread, PaneID: "w14:p1", WorkspaceID: "w14",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-bg-after-rep"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		// Worker reports that it kicked off a background job, then pauses with
		// background task footer active -> enters waiting (does not falsely become done).
		if err := sp.Report("wk-bg-after-rep", "Pipeline started; waiting for background task"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		setNow(t0.Add(2 * time.Second))
		mock.setPane("wk-bg-after-rep", "done", "● Pipeline running in background.\n❯ \n? for shortcuts · 1 task(s) · /tasks")
		sp.tick(ctx)

		sp.mu.Lock()
		waitStatus := sp.st.Workers["wk-bg-after-rep"].Status
		sp.mu.Unlock()
		if waitStatus != "waiting" {
			t.Fatalf("status after report + active background footer = %q, want waiting", waitStatus)
		}

		// Background task finishes later -> Beat 1 holds 1 silent confirmation beat, Beat 2 (+4s) emits finished-a-turn!
		setNow(t0.Add(15 * time.Second))
		mock.setPane("wk-bg-after-rep", "done", "● Pipeline completed.\n❯ \n? for shortcuts")
		sp.tick(ctx)
		setNow(t0.Add(19 * time.Second))
		sp.tick(ctx)

		sp.mu.Lock()
		finalStatus := sp.st.Workers["wk-bg-after-rep"].Status
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if finalStatus != "done" {
			t.Fatalf("final status = %q, want done", finalStatus)
		}
		if len(trigs) != 2 || countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("expected report + finished-a-turn after background work completes, got %d: %+v", len(trigs), trigs)
		}
	})

	t.Run("report followed by blocked dialog clears suppression on eventual settle", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 10, 55, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-blk-after-rep", paneID: "w15:p1", wsID: "w15", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.st.Settings.AskPermissions = true
		sp.mu.Lock()
		sp.st.Workers["wk-blk-after-rep"] = &Worker{
			Name: "wk-blk-after-rep", Kind: "claude", Cwd: "/tmp", Task: "deploy staging",
			Thread: mainThread, PaneID: "w15:p1", WorkspaceID: "w15",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-blk-after-rep"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-blk-after-rep", "Build ready, requesting deploy confirmation"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		// Enters blocked dialog after report -> proves worker kept going after report.
		mock.setPane("wk-blk-after-rep", "blocked", "Do you want to proceed?\n1. Yes\n2. No")
		sp.tick(ctx)
		// User/router answers -> worker resumes working and finishes turn.
		mock.setPane("wk-blk-after-rep", "working", "Deploying to staging...")
		sp.tick(ctx)
		mock.setPane("wk-blk-after-rep", "done", "● Deployed to staging.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if countFinishedTurnTriggers(trigs) != 1 {
			t.Fatalf("expected finished-a-turn after post-report blocked dialog and resume, got %+v", trigs)
		}
	})
}

func TestAPIErrorAndExitNeverSwallowedByReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("non-retryable 401 API error immediately after report marks error and notifies router", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-err-401", paneID: "w20:p1", wsID: "w20", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-err-401"] = &Worker{
			Name: "wk-err-401", Kind: "claude", Cwd: "/tmp", Task: "build release",
			Thread: mainThread, PaneID: "w20:p1", WorkspaceID: "w20",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-err-401"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-err-401", "Step 1 complete; running build"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		// Even with zero intermediate working ticks, a 401 API error on settle
		// must NEVER be swallowed by the prior `calico report`.
		mock.setPane("wk-err-401", "done", "API Error: 401 Unauthorized\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-err-401"]
		wStatus, wErr := w.Status, w.LastError
		foundErrTrig := false
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "stopped on an error") {
				foundErrTrig = true
				break
			}
		}
		sp.mu.Unlock()

		if wStatus != "error" || !strings.Contains(wErr, "401") {
			t.Fatalf("expected API error detection after report, got status=%q last_error=%q", wStatus, wErr)
		}
		if !foundErrTrig {
			t.Fatalf("expected router API error trigger after report")
		}
		st := s.state(ctx)
		if len(st.Agents) != 1 || st.Agents[0].Status != "error" {
			t.Fatalf("/api/state = %+v, want status=error", st.Agents)
		}
	})

	t.Run("retryable 502 API error immediately after report enters retrying", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 11, 5, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-err-502", paneID: "w21:p1", wsID: "w21", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-err-502"] = &Worker{
			Name: "wk-err-502", Kind: "claude", Cwd: "/tmp", Task: "run integration tests",
			Thread: mainThread, PaneID: "w21:p1", WorkspaceID: "w21",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-err-502"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-err-502", "Phase 1 done"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		mock.setPane("wk-err-502", "done", "API Error: 502 Bad Gateway\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-err-502"]
		wStatus, wErr, wRetries := w.Status, w.LastError, w.RetryCount
		sp.mu.Unlock()

		if wStatus != "retrying" || wRetries != 1 || !strings.Contains(wErr, "502") {
			t.Fatalf("expected retrying state after 502 post-report, got status=%q retry=%d last_error=%q", wStatus, wRetries, wErr)
		}
	})

	t.Run("transcript ERROR_MESSAGE after report is never swallowed", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 11, 10, 0, 0, time.UTC)
		sid := "sess-agy-err-after-rep"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-agy-err", paneID: "w22:p1", wsID: "w22", kind: "agy", status: "working", cwd: "/tmp", session: sid, screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-agy-err"] = &Worker{
			Name: "wk-agy-err", Kind: "agy", Cwd: "/tmp", Task: "deploy bundle",
			Thread: mainThread, PaneID: "w22:p1", WorkspaceID: "w22", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-agy-err"] = t0.Add(-20 * time.Second)
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		errLine, _ := json.Marshal(map[string]any{
			"type":       "ERROR_MESSAGE",
			"created_at": t0.Add(1 * time.Second).UTC().Format(time.RFC3339),
			"content":    "API Error: 403 Forbidden - invalid api key",
		})
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0, "", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "calico report 'Phase 1 ok'"}},
			}),
			agyGenericResultLine(t0, t0.Add(100*time.Millisecond), `{"ok": true}`),
			string(errLine),
		})

		if err := sp.Report("wk-agy-err", "Phase 1 ok"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		mock.setPane("wk-agy-err", "idle", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-agy-err"]
		wStatus, wErr := w.Status, w.LastError
		sp.mu.Unlock()
		if wStatus != "error" || !strings.Contains(wErr, "403") {
			t.Fatalf("transcript ERROR_MESSAGE after report must mark error, got status=%q last_error=%q", wStatus, wErr)
		}
	})

	t.Run("idle to done errorOnly transition after report still catches API error", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 11, 15, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-fast-err", paneID: "w23:p1", wsID: "w23", kind: "claude", status: "idle", cwd: "/tmp", screen: "❯ "},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-fast-err"] = &Worker{
			Name: "wk-fast-err", Kind: "claude", Cwd: "/tmp", Task: "quick check",
			Thread: mainThread, PaneID: "w23:p1", WorkspaceID: "w23",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "idle",
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-fast-err"] = t0.Add(-5 * time.Second)
		sp.mu.Unlock()

		if err := sp.Report("wk-fast-err", "Step 1 done"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		mock.setPane("wk-fast-err", "done", "API Error: 401 Unauthorized\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-fast-err"]
		wStatus, wErr := w.Status, w.LastError
		sp.mu.Unlock()
		if wStatus != "error" || !strings.Contains(wErr, "401") {
			t.Fatalf("idle->done errorOnly check after report must mark error, got status=%q last_error=%q", wStatus, wErr)
		}
	})

	t.Run("pane disappearance after report still emits worker exited alert", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 11, 20, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-gone", paneID: "w24:p1", wsID: "w24", kind: "claude", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.nowFn = func() time.Time { return t0 }
		sp.mu.Lock()
		sp.st.Workers["wk-gone"] = &Worker{
			Name: "wk-gone", Kind: "claude", Cwd: "/tmp", Task: "long job",
			Thread: mainThread, PaneID: "w24:p1", WorkspaceID: "w24",
			CreatedBy: routerName, CreatedAt: t0.Add(-2 * time.Minute), Status: "working",
		}
		if sp.workerSeenLive == nil {
			sp.workerSeenLive = map[string]bool{}
		}
		sp.workerSeenLive["wk-gone"] = true
		sp.mu.Unlock()

		if err := sp.Report("wk-gone", "Phase 1 done"); err != nil {
			t.Fatalf("Report: %v", err)
		}

		mock.mu.Lock()
		mock.panes = nil
		mock.mu.Unlock()

		for i := 0; i < workerMissThreshold; i++ {
			sp.tick(ctx)
		}

		sp.mu.Lock()
		w := sp.st.Workers["wk-gone"]
		wStatus, wEnded := w.Status, w.Ended
		foundExit := false
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "worker wk-gone exited") {
				foundExit = true
				break
			}
		}
		sp.mu.Unlock()
		if !wEnded || wStatus != "gone" || !foundExit {
			t.Fatalf("pane exit after report must still alert router: ended=%v status=%q foundExit=%v", wEnded, wStatus, foundExit)
		}
	})
}

func TestWorkerEventEntriesInheritWorkerTopicAndPreserveFrontendHideRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sp := &Super{
		s:    &Server{home: dir},
		dir:  dir,
		bin:  "calico",
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}

	sp.mu.Lock()
	extUser := sp.addEntryLocked("user", mainThread, "Please investigate the flaky build", "", "")
	extUser.SourceLabel = "Group · #eng"
	extUser.SourceURL = "https://example.com/msg/1"

	sp.st.Workers["wk-tagged"] = &Worker{
		Name:        "wk-tagged",
		Kind:        "claude",
		Thread:      mainThread,
		Status:      "working",
		OriginEntry: extUser.ID,
		Topic:       "构建稳定性排查",
		CreatedAt:   time.Now().Add(-time.Minute),
	}
	sp.st.Workers["wk-untagged"] = &Worker{
		Name:      "wk-untagged",
		Kind:      "claude",
		Thread:    mainThread,
		Status:    "working",
		CreatedAt: time.Now().Add(-time.Minute),
	}

	eSpawn := sp.addEntryLocked("event", mainThread, "派出 wk-tagged（claude）：排查构建抖动", "wk-tagged", "spawn")
	eSpawnUntagged := sp.addEntryLocked("event", mainThread, "派出 wk-untagged（claude）：普通任务", "wk-untagged", "spawn")
	eTurn := sp.ingestWorkerTurnLocked(sp.st.Workers["wk-tagged"], "Done")
	eBlocked := sp.addEntryLocked("event", mainThread, "wk-tagged 等你确认", "wk-tagged", "blocked")
	sp.mu.Unlock()

	if err := sp.Report("wk-tagged", "All green"); err != nil {
		t.Fatalf("report: %v", err)
	}
	if err := sp.Report("wk-untagged", "Plain done"); err != nil {
		t.Fatalf("untagged report: %v", err)
	}

	sp.mu.Lock()
	eTurnRow := sp.findEntryLocked(eTurn.Entry)
	if eSpawn.Topic != "构建稳定性排查" {
		t.Fatalf("spawn event Topic = %q, want 构建稳定性排查", eSpawn.Topic)
	}
	if eSpawnUntagged.Topic != "" {
		t.Fatalf("untagged spawn event Topic = %q, want empty", eSpawnUntagged.Topic)
	}
	if eTurnRow == nil || eTurnRow.Topic != "构建稳定性排查" {
		t.Fatalf("finished-turn event Topic = %+v, want 构建稳定性排查", eTurnRow)
	}
	if eBlocked.Topic != "构建稳定性排查" {
		t.Fatalf("blocked event Topic = %q, want 构建稳定性排查", eBlocked.Topic)
	}

	var doneEv, untaggedEv *Entry
	for _, e := range sp.st.Entries {
		if e.Role != "event" {
			continue
		}
		if e.Ref == "wk-tagged" && e.Tone == "done" && strings.Contains(e.Text, "All green") {
			doneEv = e
		}
		if e.Ref == "wk-untagged" && e.Tone == "done" && strings.Contains(e.Text, "Plain done") {
			untaggedEv = e
		}
	}
	if doneEv == nil || doneEv.Topic != "构建稳定性排查" {
		t.Fatalf("done report event = %+v, want Topic=构建稳定性排查", doneEv)
	}
	if untaggedEv == nil || untaggedEv.Topic != "" {
		t.Fatalf("untagged report event = %+v, want empty Topic", untaggedEv)
	}
	// The kind is stamped where the event is produced, not inferred from wording.
	if doneEv.Kind != entryKindWorkerReport || eTurnRow.Kind != entryKindWorkerNoise || eSpawn.Kind != "" {
		t.Fatalf("kinds = report %q, turn %q, spawn %q", doneEv.Kind, eTurnRow.Kind, eSpawn.Kind)
	}

	// Linked worker event entries carrying Topic must not trigger a false conflict
	// against their own originating external message.
	if sp.topicConflictsWithExternalEntryLocked("构建稳定性排查", extUser) {
		t.Fatalf("worker event entries linked via OriginEntry must not false-conflict with originating external entry")
	}
	sp.mu.Unlock()

	// Report/turn events with Topic go out hidden on the wire and the client in
	// web/js/04-calico-chat.js keeps them off chat:main; spawn events stay visible.
	if _, err := exec.LookPath("node"); err != nil {
		return
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	chatJS, err := os.ReadFile(filepath.Join(repoRoot, "web", "js", "04-calico-chat.js"))
	if err != nil {
		t.Fatalf("read 04-calico-chat.js: %v", err)
	}
	idx := strings.Index(string(chatJS), "const isSubstantiveUnread")
	if idx < 0 {
		t.Fatalf("could not locate isHiddenSuperEntry block in 04-calico-chat.js")
	}
	entriesJSON, _ := json.Marshal(mainEntries{eSpawn, doneEv, eTurnRow})
	script := `
const assert = require("assert");
const ROUTER = "calico";
` + string(chatJS[:idx]) + `
const [eSpawn, eDone, eTurn] = ` + string(entriesJSON) + `;
assert.strictEqual(isHiddenSuperEntry(eSpawn), false, "spawn event with topic must stay visible");
assert.strictEqual(isHiddenSuperEntry(eDone), true, "done report event with topic must stay hidden");
assert.strictEqual(isHiddenSuperEntry(eTurn), true, "finished-turn chatter with topic must stay hidden");
`
	if out, err := runNodeScript(t, script); err != nil {
		t.Fatalf("frontend event hide check failed: %v\n%s", err, string(out))
	}
}

func TestCalicoReportCommandMatchingPrecision(t *testing.T) {
	t.Parallel()

	shouldMatch := []string{
		`calico report "All done"`,
		`/usr/local/bin/calico report "Done"`,
		`/opt/bin/calico report --worker wk-1 "Done"`,
		`CALICO_HOME=/tmp/c calico report "Done"`,
		`env "CALICO_HOME=/tmp/c" /opt/bin/calico report "Done"`,
		`git status && /usr/local/bin/calico report "Done"`,
		`printf 'ok\n' | calico report -`,
		`bash -lc "calico report 'Done'"`,
		`wsl.exe --distribution Ubuntu --exec env "CALICO_HOME=/tmp" '/opt/bin/calico' report --worker 'wk-1' 'Done'`,
	}
	for _, cmd := range shouldMatch {
		m := &Message{Kind: "tool", Name: "Bash", Category: "command", Input: cmd}
		if !isCalicoReportTool(m) {
			t.Fatalf("isCalicoReportTool(%q) = false, want true", cmd)
		}
	}

	shouldNotMatch := []struct {
		name string
		cat  string
		in   string
	}{
		{"Bash", "command", `git grep -n "calico report" internal/calico/`},
		{"Bash", "command", `go test -run TestCalicoReport ./...`},
		{"Bash", "command", `echo "calico report done"`},
		{"Bash", "command", `calico status`},
		{"Read", "read", `calico report "All done"`},
		{"Edit", "edit", `calico report "All done"`},
	}
	for _, tc := range shouldNotMatch {
		m := &Message{Kind: "tool", Name: tc.name, Category: tc.cat, Input: tc.in}
		if isCalicoReportTool(m) {
			t.Fatalf("isCalicoReportTool(%s: %q) = true, want false", tc.name, tc.in)
		}
	}

	if !screenLineIsCalicoReport(`⏺ Bash(/usr/local/bin/calico report "Done")`) {
		t.Fatalf("expected Claude Bash calico report header to match")
	}
	if !screenLineIsCalicoReport(`• Ran calico report "Phase 1"`) {
		t.Fatalf("expected Codex Ran calico report header to match")
	}
	if screenLineIsCalicoReport(`⏺ Bash(git grep "calico report" internal/calico/)`) {
		t.Fatalf("expected git grep calico report header NOT to match")
	}
}
