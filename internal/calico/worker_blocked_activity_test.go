package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type blockedActivityMockPane struct {
	name     string
	paneID   string
	wsID     string
	kind     string
	status   string
	cwd      string
	screen   string
	revision uint64
	readErr  error
}

type blockedActivityMockHerdr struct {
	mu    sync.Mutex
	panes []*blockedActivityMockPane
	sent  []map[string]any // pane.send_keys / pane.send_text params
}

func (m *blockedActivityMockHerdr) set(name, status, screen string, rev uint64, readErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.panes {
		if p.name == name {
			p.status = status
			p.screen = screen
			p.revision = rev
			p.readErr = readErr
			return
		}
	}
}

func newBlockedActivityTestEnv(t *testing.T, initial []blockedActivityMockPane, startNow time.Time) (*Server, *Super, *blockedActivityMockHerdr, func(time.Time)) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock := &blockedActivityMockHerdr{}
	for i := range initial {
		cp := initial[i]
		mock.panes = append(mock.panes, &cp)
	}

	h := newHerdr(filepath.Join(dir, "mock.sock"), "hub", dir)
	h.local.conn = &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)

				mock.mu.Lock()
				var res any
				var rpcErr map[string]any
				switch req.Method {
				case "agent.list":
					agents := make([]map[string]any, 0, len(mock.panes))
					for _, p := range mock.panes {
						agents = append(agents, map[string]any{
							"pane_id":           p.paneID,
							"workspace_id":      p.wsID,
							"name":              p.name,
							"agent":             p.kind,
							"agent_status":      p.status,
							"interactive_ready": p.status == "idle" || p.status == "done",
							"cwd":               p.cwd,
						})
					}
					res = map[string]any{"agents": agents}
				case "agent.get":
					target, _ := req.Params["target"].(string)
					for _, p := range mock.panes {
						if p.paneID == target || p.name == target {
							res = map[string]any{
								"agent": map[string]any{
									"pane_id":      p.paneID,
									"workspace_id": p.wsID,
									"name":         p.name,
									"agent":        p.kind,
									"agent_status": p.status,
									"cwd":          p.cwd,
								},
							}
							break
						}
					}
					if res == nil {
						rpcErr = map[string]any{"code": "not_found", "message": "pane not found"}
					}
				case "pane.read":
					pid, _ := req.Params["pane_id"].(string)
					for _, p := range mock.panes {
						if p.paneID == pid {
							if p.readErr != nil {
								rpcErr = map[string]any{"code": "read_failed", "message": p.readErr.Error()}
							} else {
								res = map[string]any{
									"read": map[string]any{
										"text":     p.screen,
										"revision": p.revision,
									},
								}
							}
							break
						}
					}
					if res == nil && rpcErr == nil {
						res = map[string]any{"read": map[string]any{"text": "", "revision": 0}}
					}
				case "pane.process_info":
					pid, _ := req.Params["pane_id"].(string)
					res = map[string]any{"process_info": map[string]any{"pane_id": pid}}
				case "workspace.close":
					res = map[string]any{"ok": true}
				case "pane.send_keys", "pane.send_text":
					mock.sent = append(mock.sent, req.Params)
					res = map[string]any{"ok": true}
				default:
					res = map[string]any{"ok": true}
				}
				mock.mu.Unlock()

				var frame map[string]any
				if rpcErr != nil {
					frame = map[string]any{"id": req.ID, "error": rpcErr}
				} else {
					frame = map[string]any{"id": req.ID, "result": res}
				}
				b, _ := json.Marshal(frame)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}

	var nowMu sync.Mutex
	curNow := startNow
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}
	setNow := func(next time.Time) {
		nowMu.Lock()
		curNow = next
		nowMu.Unlock()
	}

	st := defaultState(dir)
	st.Settings.Paused = true // Reconcile workers without launching a router for test triggers.
	st.Settings.AskPermissions = false
	srv := &Server{
		herdr: h,
		home:  dir,
		token: "test-tok",
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{
		s:     srv,
		db:    db,
		dir:   dir,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: getNow,
		workerRuntime: workerRuntime{
			bypassBlockedGraceOverride: 28 * time.Second,
			workerBlockedActivity:      map[string]workerBlockedActivity{},
			workerSeenLive:             map[string]bool{},
			workerMissed:               map[string]int{},
			workerTurnAt:               map[string]time.Time{},
			workerPromptAt:             map[string]time.Time{},
			workerBaseline:             map[string]workerTurnBaseline{},
			workerPendingAck:           map[string]pendingWorkerDelivery{},
			lastScreen:                 map[string]screenMark{},
			workerWatchdog:             map[string]workerWatchdogState{},
		},
	}
	srv.sup = sp
	return srv, sp, mock, setNow
}

func countBlockedCards(sp *Super, workerName string) int {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	n := 0
	for _, e := range sp.st.Entries {
		if e != nil && e.Tone == "blocked" && e.Ref == workerName {
			n++
		}
	}
	return n
}

func TestCodexQueuedQuestions(t *testing.T) {
	t.Parallel()
	const working = "• Working (5s • esc to interrupt)\n"
	const header = "Queued follow-up inputs\n"
	const question = "  ? 1 question · shift+← to answer"
	const queued = header + question
	const messages = "  ↳ Check whether the build is working\n    on a clean checkout\n" +
		"  ↳ Explain the message\n    • Working...\n" +
		"  ↳ Document how to use\n    esc to interrupt\n"
	const composer = "  ↑ edit last queued message\n› Ask Codex to do anything\n  ? for shortcuts"
	// The progress line is exactly twelve non-empty lines from the bottom.
	const fullQueue = queued + "\n" + messages + composer
	const menu = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	// A question queued while Codex works waits on the human: it stays blocked
	// (never "working"), and only a real menu is a dialog to answer by keys.
	for _, tc := range []struct {
		name, kind, screen, status string
		asking                     bool
	}{
		{"collapsed", "codex", working + queued, "blocked", false},
		{"bulleted queue", "codex", working + "• " + queued, "blocked", false},
		{"wrapped inputs", "codex", working + fullQueue, "blocked", false},
		{"menu takes priority", "codex", working + queued + "\n" + menu, "blocked", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const pane = "w1:p1"
			srv, _, _, _ := newBlockedActivityTestEnv(t, []blockedActivityMockPane{{
				name: "worker", paneID: pane, kind: tc.kind, status: "blocked", screen: tc.screen,
			}}, time.Now())
			agents, err := srv.herdr.Agents(context.Background())
			if err != nil || len(agents) != 1 || agents[0].AgentStatus != tc.status {
				t.Errorf("agents = %+v, err = %v, want status %q", agents, err, tc.status)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/panes/"+pane+"/ask", nil)
			req.SetPathValue("id", pane)
			rec := httptest.NewRecorder()
			srv.paneAsk(rec, req)
			var reply map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusOK || reply["asking"] != tc.asking || (reply["approval"] != nil) != tc.asking {
				t.Fatalf("unexpected ask response: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestWorkerBlockedActivityBaselineBypassEscalation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const asyncWidgetScreenA = "Running unit tests (step 1)...\nQuestion: Which format do you prefer?\n1. Compact\n2. Detailed"
	const asyncWidgetScreenB = "Applying patch to super_loop.go...\nQuestion: Which format do you prefer?\n1. Compact\n2. Detailed"

	t.Run("active revision past grace stays silenced then surfaces once after stillness and clears on working", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		srv, sp, mock, setNow := newBlockedActivityTestEnv(t, []blockedActivityMockPane{
			{
				name: "wk-codex", paneID: "w1:p1", wsID: "w1", kind: "codex",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 10,
			},
		}, t0)
		sp.st.Workers["wk-codex"] = &Worker{
			Name: "wk-codex", Kind: "codex", Cwd: "/tmp/repo", Task: "run checks",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		// Transition working -> blocked at t=0 with revision=10.
		mock.set("wk-codex", "blocked", asyncWidgetScreenA, 10, nil)
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-codex"); got != 0 {
			t.Fatalf("t=0: blocked cards = %d, want 0", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || !sv.Workers[0].AskSilenced {
			t.Fatalf("t=0: expected AskSilenced=true, got %+v", sv.Workers)
		}

		// Keep advancing past 28s grace (t=15s, 30s, 45s) while revision keeps growing -> NEVER escalates!
		for i, stepSec := range []int{15, 30, 45} {
			setNow(t0.Add(time.Duration(stepSec) * time.Second))
			mock.set("wk-codex", "blocked", asyncWidgetScreenA, uint64(11+i), nil)
			sp.tick(ctx)
			if got := countBlockedCards(sp, "wk-codex"); got != 0 {
				t.Fatalf("t=%ds (active rev=%d): blocked cards = %d, want 0", stepSec, 11+i, got)
			}
			sv := srv.superStateWithLive(map[string]liveAgent{})
			if len(sv.Workers) != 1 || !sv.Workers[0].AskSilenced {
				t.Fatalf("t=%ds (active rev=%d): expected AskSilenced=true, got %+v", stepSec, 11+i, sv.Workers)
			}
		}

		// Also verify text hash change refreshes lastActiveAt even when revision stays flat.
		setNow(t0.Add(60 * time.Second))
		mock.set("wk-codex", "blocked", asyncWidgetScreenB, 13, nil)
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-codex"); got != 0 {
			t.Fatalf("t=60s (text changed): blocked cards = %d, want 0", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || !sv.Workers[0].AskSilenced {
			t.Fatalf("t=60s (text changed): expected AskSilenced=true, got %+v", sv.Workers)
		}

		// Static for 27s (< 28s grace) -> still silenced, still 0 cards.
		setNow(t0.Add(87 * time.Second))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-codex"); got != 0 {
			t.Fatalf("t=87s (27s static): blocked cards = %d, want 0", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || !sv.Workers[0].AskSilenced {
			t.Fatalf("t=87s (27s static): expected AskSilenced=true, got %+v", sv.Workers)
		}

		// Static for full 28s (t=88s) -> surfaces ONCE and AskSilenced clears!
		setNow(t0.Add(88 * time.Second))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-codex"); got != 1 {
			t.Fatalf("t=88s (28s static): blocked cards = %d, want 1", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || sv.Workers[0].AskSilenced {
			t.Fatalf("t=88s (28s static): expected AskSilenced=false, got %+v", sv.Workers)
		}

		// Subsequent static tick (t=95s) must NOT emit a duplicate card.
		setNow(t0.Add(95 * time.Second))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-codex"); got != 1 {
			t.Fatalf("t=95s (still static): blocked cards = %d, want 1 (no duplicate)", got)
		}

		// Transition back to working clears all blocked tracking maps.
		setNow(t0.Add(100 * time.Second))
		mock.set("wk-codex", "working", "Continuing execution...", 14, nil)
		sp.tick(ctx)
		sp.mu.Lock()
		_, hasAt := sp.workerBlockedAt["wk-codex"]
		_, hasSurf := sp.workerBlockedSurfaced["wk-codex"]
		_, hasAct := sp.workerBlockedActivity["wk-codex"]
		sp.mu.Unlock()
		if hasAt || hasSurf || hasAct {
			t.Fatalf("transition to working must clear blocked tracking: at=%v surf=%v act=%v", hasAt, hasSurf, hasAct)
		}
	})

	t.Run("pane read error fails open to first-blocked timing and never swallows escalation", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
		srv, sp, mock, setNow := newBlockedActivityTestEnv(t, []blockedActivityMockPane{
			{
				name: "wk-err-read", paneID: "w2:p1", wsID: "w2", kind: "codex",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
		}, t0)
		sp.st.Workers["wk-err-read"] = &Worker{
			Name: "wk-err-read", Kind: "codex", Cwd: "/tmp/repo", Task: "audit",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		// Enter blocked while pane.read fails.
		mock.set("wk-err-read", "blocked", "", 0, errors.New("herdr rpc timeout"))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-err-read"); got != 0 {
			t.Fatalf("t=0 on read error: blocked cards = %d, want 0", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || !sv.Workers[0].AskSilenced {
			t.Fatalf("t=0 on read error: expected AskSilenced=true, got %+v", sv.Workers)
		}

		// At t=28s with pane.read still failing -> fails open using workerBlockedAt and escalates once!
		setNow(t0.Add(28 * time.Second))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-err-read"); got != 1 {
			t.Fatalf("t=28s on read error: blocked cards = %d, want 1 (fail-open)", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || sv.Workers[0].AskSilenced {
			t.Fatalf("t=28s on read error: expected AskSilenced=false, got %+v", sv.Workers)
		}
	})

	t.Run("AskPermissions=true escalates immediately even when screen is active", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		srv, sp, mock, _ := newBlockedActivityTestEnv(t, []blockedActivityMockPane{
			{
				name: "wk-ask", paneID: "w3:p1", wsID: "w3", kind: "codex",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
		}, t0)
		sp.st.Settings.AskPermissions = true
		sp.st.Workers["wk-ask"] = &Worker{
			Name: "wk-ask", Kind: "codex", Cwd: "/tmp/repo", Task: "edit",
			Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		mock.set("wk-ask", "blocked", asyncWidgetScreenA, 2, nil)
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-ask"); got != 1 {
			t.Fatalf("AskPermissions=true: blocked cards = %d, want 1 immediately", got)
		}
		if sv := srv.superStateWithLive(map[string]liveAgent{}); len(sv.Workers) != 1 || sv.Workers[0].AskSilenced {
			t.Fatalf("AskPermissions=true: AskSilenced must be false, got %+v", sv.Workers)
		}
	})

	t.Run("noteAnsweredLocked and stop clear blocked activity tracking", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
		srv, sp, mock, _ := newBlockedActivityTestEnv(t, []blockedActivityMockPane{
			{
				name: "wk-ans", paneID: "w4:p1", wsID: "w4", kind: "codex",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
			{
				name: "wk-stop", paneID: "w5:p1", wsID: "w5", kind: "codex",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
		}, t0)
		sp.st.Workers["wk-ans"] = &Worker{
			Name: "wk-ans", Kind: "codex", Cwd: "/tmp/repo", Task: "t1",
			Thread: mainThread, PaneID: "w4:p1", WorkspaceID: "w4",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.st.Workers["wk-stop"] = &Worker{
			Name: "wk-stop", Kind: "codex", Cwd: "/tmp/repo", Task: "t2",
			Thread: mainThread, PaneID: "w5:p1", WorkspaceID: "w5",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		mock.set("wk-ans", "blocked", asyncWidgetScreenA, 2, nil)
		mock.set("wk-stop", "blocked", asyncWidgetScreenA, 2, nil)
		sp.tick(ctx)

		sp.mu.Lock()
		if _, ok := sp.workerBlockedActivity["wk-ans"]; !ok {
			sp.mu.Unlock()
			t.Fatal("expected wk-ans in workerBlockedActivity")
		}
		if _, ok := sp.workerBlockedActivity["wk-stop"]; !ok {
			sp.mu.Unlock()
			t.Fatal("expected wk-stop in workerBlockedActivity")
		}
		sp.noteAnsweredLocked(sp.st.Workers["wk-ans"])
		_, hasAnsAct := sp.workerBlockedActivity["wk-ans"]
		_, hasAnsAt := sp.workerBlockedAt["wk-ans"]
		sp.mu.Unlock()
		if hasAnsAct || hasAnsAt {
			t.Fatalf("noteAnsweredLocked must clear wk-ans blocked state: at=%v act=%v", hasAnsAt, hasAnsAct)
		}

		// Stop wk-stop via /api/super/stop and confirm immediate cleanup.
		handler := srv.Routes()
		body, _ := json.Marshal(map[string]any{"worker": "wk-stop", "force": true})
		req := httptest.NewRequest(http.MethodPost, "/api/super/stop", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/stop = %d: %s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		_, hasStopAct := sp.workerBlockedActivity["wk-stop"]
		_, hasStopAt := sp.workerBlockedAt["wk-stop"]
		_, hasStopSurf := sp.workerBlockedSurfaced["wk-stop"]
		sp.mu.Unlock()
		if hasStopAct || hasStopAt || hasStopSurf {
			t.Fatalf("stop must clear wk-stop blocked tracking: at=%v surf=%v act=%v", hasStopAt, hasStopSurf, hasStopAct)
		}
	})

	t.Run("Super.Report with BLOCKED prefix produces done entry only and zero blocked cards", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
		_, sp, _, _ := newBlockedActivityTestEnv(t, nil, t0)
		sp.st.Workers["wk-rep"] = &Worker{
			Name: "wk-rep", Kind: "codex", Cwd: "/tmp/repo", Task: "deploy",
			Thread: mainThread, PaneID: "w6:p1", WorkspaceID: "w6",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		if err := sp.Report("wk-rep", "BLOCKED: need confirmation on rollout target"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		var doneCount, blockedCount int
		for _, e := range sp.st.Entries {
			if e == nil || e.Ref != "wk-rep" {
				continue
			}
			if e.Tone == "done" && strings.Contains(e.Text, "BLOCKED:") {
				doneCount++
			}
			if e.Tone == "blocked" {
				blockedCount++
			}
		}
		if doneCount != 1 || blockedCount != 0 {
			t.Fatalf("Report(BLOCKED:): doneCount=%d blockedCount=%d, want 1 and 0; entries=%+v", doneCount, blockedCount, sp.st.Entries)
		}
	})
}
