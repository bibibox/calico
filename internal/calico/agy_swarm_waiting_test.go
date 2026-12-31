package calico

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHasBackgroundAgySwarmAndSubagentFixtures(t *testing.T) {
	t.Parallel()

	const divider = "───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────"

	cases := []struct {
		name     string
		screen   string
		wantBg   bool
		wantIdle bool
	}{
		{
			name: "live agy swarm capture with 1 subagent and active Agent + Swarm tray",
			screen: strings.Join([]string{
				"● Used 9 tools (PostMessage ×2, SwarmWait ×3, ReadBoard ×2, +1) (ctrl+o to expand)",
				divider,
				">",
				divider,
				"  ● Swarm(Release Checklist)  backend-author: @coordinator [done] tests green… · 10 posts · alt+s board · alt+x dismiss",
				"  ● Agent(worker: Swarm Worker (ui-author))  Editing files · 10m59s",
				divider,
				"? for shortcuts                                                               Gemini Neon · high · 1 subagent · /agents",
			}, "\n"),
			wantBg:   true,
			wantIdle: false,
		},
		{
			name: "narrow terminal truncating /agents below real prompt still matches plural subagents",
			screen: strings.Join([]string{
				divider,
				">",
				divider,
				"? for shortcuts   Gemini Neon · high · 2 subagents",
			}, "\n"),
			wantBg:   true,
			wantIdle: false,
		},
		{
			name: "active Agent tray row below real prompt without status-line subagent count",
			screen: strings.Join([]string{
				divider,
				">",
				divider,
				"  ● Agent(worker: Swarm Worker (verifier))  Running command · 17s",
				divider,
				"? for shortcuts                                                               Gemini Neon · high",
			}, "\n"),
			wantBg:   true,
			wantIdle: false,
		},
		{
			name: "4+ concurrent Agent tray rows push real prompt past 5 lines (within 10-line scan window)",
			screen: strings.Join([]string{
				"● Dispatched 4 swarm workers.",
				divider,
				">",
				divider,
				"  ● Swarm(Release Checklist (v2))  coordinator: @verifier check all · 12 posts · alt+s board · alt+x dismiss",
				"  ● Agent(worker: Swarm Worker (ui-author))  Editing files · 4m12s",
				"  ● Agent(worker: Swarm Worker (backend-author))  Running command · 3m05s",
				"  ● Agent(worker: Swarm Worker (verifier))  Generating · 1m10s",
				"  ● Agent(worker: Swarm Worker (monitor))  Thinking · 25s",
				divider,
				"? for shortcuts                                                               Gemini Neon · high",
			}, "\n"),
			wantBg:   true,
			wantIdle: false,
		},
		{
			name: "prompt pushed past 10 lines still matches promptless status line with /agents",
			screen: strings.Join([]string{
				"  ● Agent(worker: Swarm Worker (w1))  Editing · 1m",
				"  ● Agent(worker: Swarm Worker (w2))  Editing · 1m",
				"  ● Agent(worker: Swarm Worker (w3))  Editing · 1m",
				"  ● Agent(worker: Swarm Worker (w4))  Editing · 1m",
				"  ● Agent(worker: Swarm Worker (w5))  Editing · 1m",
				"  ● Agent(worker: Swarm Worker (w6))  Editing · 1m",
				"? for shortcuts                                                               Gemini Neon · high · 6 subagents · /agents",
			}, "\n"),
			wantBg:   true,
			wantIdle: false,
		},
		{
			name: "active Swarm tray alone with zero running subagents does NOT trigger hasBackground",
			screen: strings.Join([]string{
				divider,
				">",
				divider,
				"  ● Swarm(Release Checklist)  ui-author: @coordinator [done] review ready… · 11 posts · alt+s board · alt+x dismiss",
				divider,
				"? for shortcuts                                                               Gemini Neon · high",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name: "finished Swarm tray showing Done never triggers waiting",
			screen: strings.Join([]string{
				divider,
				">",
				divider,
				"  ● Swarm(Release Checklist)  Done · 15 posts · alt+s board · alt+x dismiss",
				divider,
				"? for shortcuts                                                               Gemini Neon · high",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name: "truncated Swarm tray below real prompt sets footer boundary without crossing prompt",
			screen: strings.Join([]string{
				"1 background task running",
				">",
				"  ● Swarm(Very long title…",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name: "zero subagents is not waiting",
			screen: strings.Join([]string{
				divider,
				">",
				divider,
				"? for shortcuts                                                               Gemini Neon · high · 0 subagents · /agents",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name:     "promptless markdown table mentioning 1 subagent is ignored",
			screen:   "| Item | Status |\n| 1 subagent | ok |\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name:     "markdown blockquote followed by markdown table mentioning 1 subagent is ignored",
			screen:   "> Summary:\n| 1 subagent | ok |\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name:     "markdown blockquote followed by bullet mimicking Agent tray row is ignored",
			screen:   "> Captured tray:\n● Agent(worker: demo) finished.\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name:     "markdown blockquote followed by middle-dot subagent text without /agents is ignored",
			screen:   "> Summary:\n· 1 subagent\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name:     "pipe-delimited subagent text even below real prompt is ignored",
			screen:   ">\n| 1 subagent | ok |\n",
			wantBg:   false,
			wantIdle: true,
		},
		{
			name:     "promptless prose mentioning 2 subagents is ignored",
			screen:   "Summary:\n1. Launched 2 subagents earlier and both exited cleanly.\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name:     "promptless bullet mimicking Agent tray row is ignored without prompt boundary",
			screen:   "● Agent(worker: Swarm Worker (demo)) finished its checks.\n",
			wantBg:   false,
			wantIdle: false,
		},
		{
			name: "assistant prose above prompt quoting subagent footer and Agent/Swarm tray is ignored",
			screen: strings.Join([]string{
				"● Swarm(Demo)  coordinator: hello · 3 posts · alt+s board",
				"● Agent(worker: demo)  Editing files · 10s",
				"Footer showed: Gemini Neon · high · 1 subagent · /agents",
				divider,
				">",
				divider,
				"? for shortcuts                                                               Gemini Neon · high",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name: "prose above footerless bare prompt mentioning 1 subagent is ignored",
			screen: strings.Join([]string{
				"1 subagent · /agents",
				"> ",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
		{
			name: "prose above bare prompt below finished Swarm tray does not cross prompt boundary",
			screen: strings.Join([]string{
				"1 background task running",
				">",
				"  ● Swarm(Demo)  Done · alt+x dismiss",
			}, "\n"),
			wantBg:   false,
			wantIdle: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasBackground(tc.screen); got != tc.wantBg {
				t.Fatalf("hasBackground() = %v, want %v\nscreen:\n%s", got, tc.wantBg, tc.screen)
			}
			if got := screenLooksIdle(tc.screen); got != tc.wantIdle {
				t.Fatalf("screenLooksIdle() = %v, want %v\nscreen:\n%s", got, tc.wantIdle, tc.screen)
			}
			if hasClaudeBackgroundShell(tc.screen) {
				t.Fatalf("hasClaudeBackgroundShell() must be false for agy screen:\n%s", tc.screen)
			}
			if tc.wantBg && !screenHasActiveWork(tc.screen) {
				t.Fatalf("hierarchy violation: hasBackground=true but screenHasActiveWork=false\nscreen:\n%s", tc.screen)
			}
		})
	}
}

func writeAgySwarmTranscript(t *testing.T, home, sessionID string, lines []string) string {
	t.Helper()
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(logsDir, "transcript.jsonl")
	writeJSONLLines(t, path, lines)
	return path
}

func TestAgySwarmActiveSubagentWaitingLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const (
		divider          = "────────────────────────────────────────────────────────────────────────"
		swarmActiveAgent = "● Used SwarmWait (Waiting for @mentions after #10)\n" + divider + "\n>\n" + divider +
			"\n  ● Swarm(Release Checklist)  backend-author: @coordinator [done] tests green… · 10 posts · alt+s board · alt+x dismiss" +
			"\n  ● Agent(worker: Swarm Worker (ui-author))  Editing files · 10m59s\n" + divider +
			"\n? for shortcuts                                    Gemini Neon · high · 1 subagent · /agents\n"
		swarmFinishedDone = "All deliverables verified.\n" + divider + "\n>\n" + divider +
			"\n  ● Swarm(Release Checklist)  Done · 15 posts · alt+s board · alt+x dismiss\n" + divider +
			"\n? for shortcuts                                    Gemini Neon · high\n"
	)

	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "swarm-coord", paneID: "w1:p1", wsID: "w1", kind: "antigravity", status: "working", cwd: "/tmp/proj", screen: "Working..."},
	})
	sp.workerFlushGrace = -1
	sp.workerBgRecheckInterval = 20 * time.Millisecond
	sp.workerWaitingConfirmDelay = 20 * time.Millisecond

	sid := "10000000-0000-4000-8000-000000000001"
	t0 := time.Date(2026, 12, 29, 13, 14, 0, 0, time.UTC)
	logPath := writeAgySwarmTranscript(t, sp.s.home, sid, []string{
		`{"step_index":0,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-29T13:06:31Z","content":"<USER_REQUEST>/swarm run checklist</USER_REQUEST>"}`,
		`{"step_index":55,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-29T13:14:27Z","tool_calls":[{"name":"post_message","args":{"text":"@verifier check"}},{"name":"swarm_wait","args":{"since":"10"}}]}`,
		`{"step_index":56,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-29T13:14:31Z","content":"Created At: 2026-12-29T13:14:31Z\nCompleted At: 2026-12-29T13:14:31Z\n{\"status\":\"posted\",\"seq\":11}"}`,
		`{"step_index":57,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-29T13:14:31Z","content":"Created At: 2026-12-29T13:14:31Z\nCompleted At: 2026-12-29T13:14:31Z\nWaiting for a message that calls on you by name, or on @all posted after #10."}`,
	})

	sp.st.Workers["swarm-coord"] = &Worker{
		Name: "swarm-coord", Kind: "antigravity", Cwd: "/tmp/proj", Task: "/swarm run checklist",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
		CreatedBy: routerName, CreatedAt: t0.Add(-10 * time.Minute), Status: workerStatusWorking,
	}
	sp.mu.Lock()
	sp.initWorkerRetryMapsLocked()
	sp.workerTurnAt["swarm-coord"] = t0
	sp.workerBaseline["swarm-coord"] = workerTurnBaseline{deliveredAt: t0}
	sp.mu.Unlock()

	// Coordinator finishes swarm_wait while subagent is running in LLM mode (no child shell).
	mock.setPane("swarm-coord", "done", swarmActiveAgent)
	sp.tick(ctx)

	sp.mu.Lock()
	w := sp.st.Workers["swarm-coord"]
	if w.Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
		sp.mu.Unlock()
		t.Fatalf("expected status=waiting with 0 alerts during active swarm, got status=%q triggers=%+v", w.Status, sp.st.Triggers)
	}
	sp.mu.Unlock()

	// Periodic waiting recheck while subagent keeps running -> must stay waiting.
	time.Sleep(30 * time.Millisecond)
	sp.tick(ctx)
	sp.mu.Lock()
	if w.Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
		sp.mu.Unlock()
		t.Fatalf("expected worker to remain waiting across recheck, got status=%q triggers=%+v", w.Status, sp.st.Triggers)
	}
	sp.mu.Unlock()

	// Subagent reports back -> coordinator wakes, submits closing report, outputs final reply.
	mock.setPane("swarm-coord", "working", "Finalizing release...")
	sp.tick(ctx)
	if err := sp.Report("swarm-coord", "Release checklist landed and verified."); err != nil {
		t.Fatalf("Report: %v", err)
	}
	writeJSONLLines(t, logPath, []string{
		`{"step_index":0,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-29T13:06:31Z","content":"<USER_REQUEST>/swarm run checklist</USER_REQUEST>"}`,
		`{"step_index":55,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-29T13:14:27Z","tool_calls":[{"name":"post_message","args":{"text":"@verifier check"}},{"name":"swarm_wait","args":{"since":"10"}}]}`,
		`{"step_index":56,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-29T13:14:31Z","content":"Created At: 2026-12-29T13:14:31Z\nCompleted At: 2026-12-29T13:14:31Z\n{\"status\":\"posted\",\"seq\":11}"}`,
		`{"step_index":57,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-29T13:14:31Z","content":"Created At: 2026-12-29T13:14:31Z\nCompleted At: 2026-12-29T13:14:31Z\nWaiting for a message that calls on you by name, or on @all posted after #10."}`,
		`{"step_index":58,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-29T13:25:00Z","content":"Release checklist landed and verified."}`,
	})
	mock.setPane("swarm-coord", "done", swarmFinishedDone)
	sp.tick(ctx)

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Status != workerStatusDone {
		t.Fatalf("expected status=done after closing report and Swarm Done, got %q", w.Status)
	}
	if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "Release checklist landed and verified.") {
		t.Fatalf("expected exactly 1 closing report trigger, got %+v", sp.st.Triggers)
	}
}
