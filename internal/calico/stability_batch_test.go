package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// stabilityMockHerdr is a configurable in-memory herdr RPC backend used to test
// Super.tick causality/debounce/PaneID rescue, superAnswer esc bypass, and
// Codex hooks review auto-continue without launching external processes.
type stabilityMockHerdr struct {
	mu          sync.Mutex
	agents      []map[string]any
	screens     map[string]string
	sentKeys    map[string][][]string
	sentText    map[string][]string
	prompts     map[string][]string
	onAgentList func()
	rawListResp string // when non-empty, returned verbatim as the RPC result for agent.list
}

func (m *stabilityMockHerdr) conn() *herdrConn {
	return &herdrConn{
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
				if err := json.Unmarshal(line, &req); err != nil {
					return
				}
				if req.Method == "agent.list" {
					m.mu.Lock()
					cb := m.onAgentList
					raw := m.rawListResp
					m.mu.Unlock()
					if cb != nil {
						cb()
					}
					if raw != "" {
						env := `{"id":"` + req.ID + `","ok":true,"result":` + raw + "}\n"
						_, _ = c2.Write([]byte(env))
						return
					}
				}
				res, rpcErr := m.handle(req.Method, req.Params)
				env := map[string]any{"id": req.ID, "ok": rpcErr == nil}
				if rpcErr != nil {
					if he, ok := rpcErr.(*HerdrError); ok {
						env["error"] = map[string]any{"code": he.Code, "message": he.Message}
					} else {
						env["error"] = map[string]any{"code": "internal", "message": rpcErr.Error()}
					}
				} else {
					env["result"] = res
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
}

func (m *stabilityMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "agent.list":
		out := make([]map[string]any, 0, len(m.agents))
		for _, a := range m.agents {
			cp := map[string]any{}
			for k, v := range a {
				cp[k] = v
			}
			out = append(out, cp)
		}
		return map[string]any{"type": "agent_list", "agents": out}, nil
	case "pane.list":
		out := make([]map[string]any, 0, len(m.agents))
		for _, a := range m.agents {
			cp := map[string]any{}
			for k, v := range a {
				cp[k] = v
			}
			out = append(out, cp)
		}
		return map[string]any{"type": "pane_list", "panes": out}, nil
	case "agent.get":
		target, _ := params["target"].(string)
		for _, a := range m.agents {
			if pid, _ := a["pane_id"].(string); pid == target {
				cp := map[string]any{}
				for k, v := range a {
					cp[k] = v
				}
				return map[string]any{"type": "agent", "agent": cp}, nil
			}
		}
		return nil, &HerdrError{Code: "agent_not_found", Message: "not found"}
	case "pane.read":
		pid, _ := params["pane_id"].(string)
		return map[string]any{"read": map[string]any{"text": m.screens[pid], "revision": 1}}, nil
	case "agent.prompt":
		target, _ := params["target"].(string)
		prompt, _ := params["text"].(string)
		if m.prompts == nil {
			m.prompts = map[string][]string{}
		}
		m.prompts[target] = append(m.prompts[target], prompt)
		return map[string]any{"ok": true}, nil
	case "pane.send_keys":
		pid, _ := params["pane_id"].(string)
		var ks []string
		if raw, ok := params["keys"].([]any); ok {
			for _, v := range raw {
				if s, ok := v.(string); ok {
					ks = append(ks, s)
				}
			}
		}
		if m.sentKeys == nil {
			m.sentKeys = map[string][][]string{}
		}
		m.sentKeys[pid] = append(m.sentKeys[pid], ks)
		return map[string]any{"ok": true}, nil
	case "pane.send_text":
		pid, _ := params["pane_id"].(string)
		txt, _ := params["text"].(string)
		if m.sentText == nil {
			m.sentText = map[string][]string{}
		}
		m.sentText[pid] = append(m.sentText[pid], txt)
		return map[string]any{"ok": true}, nil
	default:
		return map[string]any{"ok": true}, nil
	}
}

func newStabilitySuperEnv(t *testing.T, mock *stabilityMockHerdr) (*Server, *Super) {
	t.Helper()
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h := newHerdr(filepath.Join(home, "unused.sock"), "test-host", home)
	h.local.conn = mock.conn()
	s := &Server{herdr: h, home: home, token: "stability-master-token", auths: newAuth(db, "stability-master-token")}
	st := defaultState(home)
	st.Settings.WorkerIdleGCMinutes = -1
	st.Settings.StallMinutes = 0
	disableRoutinesForTest(&st.Settings)
	sp := &Super{
		s:    s,
		db:   db,
		dir:  home,
		st:   st,
		subs: map[chan struct{}]bool{},
		routerRuntime: routerRuntime{
			routerLaunching: true,
		},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	s.sup = sp
	return s, sp
}

// ── Item 1: Spawn same-second false exited/is-back + fleet JSON error ────────

func TestSuperTickSpawnCausalityDebounceAndPaneIDRescue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("stale snapshot before CreatedAt and workerReadyAt skips gone and preserves brief", func(t *testing.T) {
		t.Parallel()
		mock := &stabilityMockHerdr{screens: map[string]string{}}
		_, sp := newStabilitySuperEnv(t, mock)

		// Snapshot begins BEFORE the new worker is registered; while agent.list
		// is in-flight, spawnWorker registers the worker and queues its brief.
		mock.onAgentList = func() {
			time.Sleep(5 * time.Millisecond)
			now := time.Now()
			sp.mu.Lock()
			sp.st.Workers["wk-fresh"] = &Worker{
				Name: "wk-fresh", Kind: "codex", Cwd: "/tmp", Task: "initial task",
				Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
				CreatedBy: routerName, CreatedAt: now, Status: "working",
			}
			if sp.workerReadyAt == nil {
				sp.workerReadyAt = map[string]time.Time{}
			}
			sp.workerReadyAt["wk-fresh"] = now
			sp.st.Triggers = append(sp.st.Triggers, &Trigger{
				ID: "t1", Source: "system", Status: "queued", Action: "respond",
				Targets: []string{"wk-fresh"}, Thread: mainThread, Text: "initial workerBrief", At: now,
			})
			sp.mu.Unlock()
		}

		sp.tickWorkers(ctx, false)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-fresh"]
		if w == nil || w.Ended || w.Status != "working" {
			t.Fatalf("fresh worker must not be marked gone by stale pre-spawn snapshot: %+v", w)
		}
		if sp.workerMissed["wk-fresh"] != 0 {
			t.Fatalf("stale snapshot must not increment workerMissed, got %d", sp.workerMissed["wk-fresh"])
		}
		if len(sp.st.Triggers) != 1 || len(sp.st.Triggers[0].Targets) != 1 || sp.st.Triggers[0].Targets[0] != "wk-fresh" {
			t.Fatalf("initial workerBrief must stay targeted at wk-fresh (not rerouted), got %+v", sp.st.Triggers)
		}
	})

	t.Run("3-tick consecutive miss debounce prevents transient flicker and marks gone on tick 3", func(t *testing.T) {
		t.Parallel()
		mock := &stabilityMockHerdr{
			agents: []map[string]any{{
				"name": "wk-flaky", "pane_id": "w2:p1", "workspace_id": "w2",
				"agent": "claude", "agent_status": "working", "cwd": "/tmp", "interactive_ready": true,
			}},
			screens: map[string]string{"w2:p1": "Working..."},
		}
		_, sp := newStabilitySuperEnv(t, mock)
		sp.st.Workers["wk-flaky"] = &Worker{
			Name: "wk-flaky", Kind: "claude", Cwd: "/tmp", Task: "audit",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-3 * time.Minute), Status: "working",
		}
		// Tick 0: worker is seen live.
		sp.tick(ctx)

		// Queue a message for wk-flaky while a 2-tick transient drop happens.
		sp.mu.Lock()
		trMsg := &Trigger{
			ID: "t-msg", Source: "chat", Status: "queued", Action: "respond",
			Targets: []string{"wk-flaky"}, Thread: mainThread, Text: "follow-up", At: time.Now(),
		}
		sp.st.Triggers = append(sp.st.Triggers, trMsg)
		sp.mu.Unlock()

		mock.mu.Lock()
		mock.agents = nil
		mock.mu.Unlock()

		for i := 1; i < workerMissThreshold; i++ {
			sp.tick(ctx)
			// Even if deliver attempts to reroute during transient miss, rerouteToRouter must hold off.
			sp.mu.Lock()
			ref := sp.workerRefLocked(sp.st.Workers["wk-flaky"])
			sp.mu.Unlock()
			sp.rerouteToRouter("wk-flaky", []*Trigger{trMsg}, ref)
			sp.mu.Lock()
			w := sp.st.Workers["wk-flaky"]
			missed := sp.workerMissed["wk-flaky"]
			trigTarget := trMsg.Targets[0]
			sp.mu.Unlock()
			if w.Ended || w.Status == "gone" {
				t.Fatalf("tick %d/<%d missing must be debounced, got ended=%v status=%q", i, workerMissThreshold, w.Ended, w.Status)
			}
			if missed != i {
				t.Fatalf("tick %d: workerMissed = %d, want %d", i, missed, i)
			}
			if trigTarget != "wk-flaky" {
				t.Fatalf("tick %d: trigger was prematurely rerouted to %q during debounce", i, trigTarget)
			}
		}

		// Pane reappears before reaching threshold -> counter resets, zero exited/is-back noise.
		mock.mu.Lock()
		mock.agents = []map[string]any{{
			"name": "wk-flaky", "pane_id": "w2:p1", "workspace_id": "w2",
			"agent": "claude", "agent_status": "working", "cwd": "/tmp", "interactive_ready": true,
		}}
		mock.mu.Unlock()
		sp.tick(ctx)
		sp.mu.Lock()
		if sp.workerMissed["wk-flaky"] != 0 || sp.st.Workers["wk-flaky"].Ended {
			sp.mu.Unlock()
			t.Fatalf("reappearance must reset debounce cleanly: missed=%d worker=%+v", sp.workerMissed["wk-flaky"], sp.st.Workers["wk-flaky"])
		}
		if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].ID != "t-msg" {
			sp.mu.Unlock()
			t.Fatalf("transient flicker must not emit exited/is-back triggers: %+v", sp.st.Triggers)
		}
		sp.mu.Unlock()

		// Now truly gone for workerMissThreshold consecutive ticks -> marked gone on tick 3.
		mock.mu.Lock()
		mock.agents = nil
		mock.mu.Unlock()
		for i := 0; i < workerMissThreshold; i++ {
			sp.tick(ctx)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if !sp.st.Workers["wk-flaky"].Ended || sp.st.Workers["wk-flaky"].Status != "gone" {
			t.Fatalf("after %d consecutive misses expected ended/gone, got %+v", workerMissThreshold, sp.st.Workers["wk-flaky"])
		}
		foundExit := false
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "worker wk-flaky exited") {
				foundExit = true
			}
		}
		if !foundExit {
			t.Fatalf("expected worker wk-flaky exited trigger after %d misses, got %+v", workerMissThreshold, sp.st.Triggers)
		}
	})

	t.Run("startup grace protects never-seen worker within workerStartGrace", func(t *testing.T) {
		t.Parallel()
		mock := &stabilityMockHerdr{screens: map[string]string{}}
		_, sp := newStabilitySuperEnv(t, mock)
		sp.st.Workers["wk-starting"] = &Worker{
			Name: "wk-starting", Kind: "codex", Cwd: "/tmp", Task: "boot",
			Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-500 * time.Millisecond), Status: "working",
		}
		for i := 0; i < workerMissThreshold+2; i++ {
			sp.tick(ctx)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if sp.st.Workers["wk-starting"].Ended || sp.st.Workers["wk-starting"].Status == "gone" {
			t.Fatalf("worker within startup grace must not be marked gone: %+v", sp.st.Workers["wk-starting"])
		}
	})

	t.Run("PaneID fallback rescues unnamed pane and restores Remember mapping", func(t *testing.T) {
		t.Parallel()
		mock := &stabilityMockHerdr{
			agents: []map[string]any{{
				"name": "", "pane_id": "w9:p1", "workspace_id": "w9",
				"agent": "codex", "agent_status": "working", "cwd": "/tmp", "interactive_ready": true,
			}},
			screens: map[string]string{"w9:p1": "Working..."},
		}
		srv, sp := newStabilitySuperEnv(t, mock)
		sp.st.Workers["wk-rescue"] = &Worker{
			Name: "wk-rescue", Kind: "codex", Cwd: "/tmp", Task: "rescue",
			Thread: mainThread, PaneID: "w9:p1", WorkspaceID: "w9",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-2 * time.Minute), Status: "working",
		}
		for i := 0; i < workerMissThreshold+1; i++ {
			sp.tick(ctx)
		}
		sp.mu.Lock()
		w := sp.st.Workers["wk-rescue"]
		seen := sp.workerSeenLive["wk-rescue"]
		missed := sp.workerMissed["wk-rescue"]
		sp.mu.Unlock()
		if w.Ended || w.Status == "gone" || !seen || missed != 0 {
			t.Fatalf("PaneID fallback should keep worker alive: worker=%+v seen=%v missed=%d", w, seen, missed)
		}
		if got := srv.herdr.Name("w9:p1"); got != "wk-rescue" {
			t.Fatalf("PaneID fallback should restore herdr.Remember mapping, got %q want wk-rescue", got)
		}
	})

	t.Run("fleet fanOutWithStatus treats invalid JSON as unanswered", func(t *testing.T) {
		t.Parallel()
		// Valid outer RPC envelope whose inner "agents" value fails map[string][]json.RawMessage unmarshal.
		mock := &stabilityMockHerdr{rawListResp: `{"agents":"corrupt-not-array"}`}
		srv, _ := newStabilitySuperEnv(t, mock)
		_, answered, err := srv.herdr.fanOutWithStatus(ctx, "agent.list")
		if err == nil {
			t.Fatalf("expected error on corrupt agent.list JSON payload, got nil (answered=%+v)", answered)
		}
		if answered[""] {
			t.Fatalf("corrupt JSON response must NOT mark local machine answered=true: %+v", answered)
		}
	})

	t.Run("fleet fanOutWithStatus and agent.get accept typed herdr envelopes", func(t *testing.T) {
		t.Parallel()
		askScreen := strings.Join([]string{
			"Do you trust the files in this folder?",
			"❯ 1. Yes, I trust this folder",
			"  2. No, exit",
			"Enter to confirm · Esc to cancel",
		}, "\n")
		mock := &stabilityMockHerdr{
			agents: []map[string]any{
				{"name": routerName, "pane_id": "w1:p1", "agent": "agy", "agent_status": "done", "interactive_ready": true},
				{"pane_id": "w2:p1", "agent": "claude", "agent_status": "idle"},
			},
			screens: map[string]string{"w2:p1": askScreen},
		}
		srv, _ := newStabilitySuperEnv(t, mock)
		srv.herdr.Remember("w2:p1", "wk-typed")

		list, answered, err := srv.herdr.AgentsWithStatus(ctx)
		if err != nil || !answered[""] {
			t.Fatalf("AgentsWithStatus with typed envelope failed: err=%v answered=%+v", err, answered)
		}
		if len(list) != 2 {
			t.Fatalf("expected 2 agents, got %d: %+v", len(list), list)
		}
		view := srv.superState(ctx)
		if !view.Router.Alive || view.Router.Status != "done" {
			t.Fatalf("router should be alive/done under typed herdr envelope, got %+v", view.Router)
		}

		var got struct {
			Type  string `json:"type"`
			Agent Agent  `json:"agent"`
		}
		if err := srv.herdr.Call(ctx, "agent.get", map[string]any{"target": "w2:p1"}, &got); err != nil {
			t.Fatalf("agent.get with typed envelope failed: %v", err)
		}
		if got.Type != "agent" || deref(got.Agent.Name) != "wk-typed" || got.Agent.AgentStatus != "blocked" {
			t.Fatalf("agent.get rewrite broke under typed envelope: type=%q name=%q status=%q", got.Type, deref(got.Agent.Name), got.Agent.AgentStatus)
		}
	})
}

// ── Item 2: Codex PermissionRequest hooks submenu esc bypass + auto-continue ─

func TestSuperAnswerEscBypassesScreenAsksAndCodexHooksAutoContinue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("superAnswer choice=esc succeeds even when screenAsks is false", func(t *testing.T) {
		t.Parallel()
		hooksSubmenu := strings.Join([]string{
			"Hooks in ~/.claude/settings.json",
			"PermissionRequest · 2 hooks",
			"  [x] /usr/local/bin/check-hook.sh",
			"  [x] /usr/local/bin/audit-hook.sh",
			"Enter to toggle · Esc to close",
		}, "\n")
		if screenAsks(hooksSubmenu) {
			t.Fatalf("precondition failed: hooks submenu should not match screenAsks()")
		}
		mock := &stabilityMockHerdr{
			screens: map[string]string{"w4:p1": hooksSubmenu},
		}
		srv, sp := newStabilitySuperEnv(t, mock)
		sp.st.Workers["wk-hooks"] = &Worker{
			Name: "wk-hooks", Kind: "codex", Cwd: "/tmp", Task: "audit",
			Thread: mainThread, PaneID: "w4:p1", WorkspaceID: "w4",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "blocked",
		}
		h := srv.Routes()

		// Non-esc choice must still be rejected when screenAsks() is false.
		rec1 := doJSONReq(t, h, http.MethodPost, "/api/super/answer", map[string]any{
			"worker": "wk-hooks", "choice": "1",
		}, "Bearer "+srv.token)
		if rec1.Code != http.StatusConflict {
			t.Fatalf("non-esc choice without screenAsks = %d, want 409: %s", rec1.Code, rec1.Body.String())
		}

		// choice="esc" MUST bypass screenAsks() and send ["esc"] cleanly.
		recEsc := doJSONReq(t, h, http.MethodPost, "/api/super/answer", map[string]any{
			"worker": "wk-hooks", "choice": "esc",
		}, "Bearer "+srv.token)
		if recEsc.Code != http.StatusOK {
			t.Fatalf("esc choice = %d, want 200: %s", recEsc.Code, recEsc.Body.String())
		}
		mock.mu.Lock()
		gotKeys := append([][]string(nil), mock.sentKeys["w4:p1"]...)
		mock.mu.Unlock()
		if len(gotKeys) != 1 || len(gotKeys[0]) != 1 || gotKeys[0][0] != "esc" {
			t.Fatalf("sentKeys = %v, want [[esc]]", gotKeys)
		}
	})

	t.Run("answerTrust bypass auto-selects Continue without trusting on Codex hooks review", func(t *testing.T) {
		t.Parallel()
		codexHooksPrompt := strings.Join([]string{
			"Hooks need review",
			"This project contains hooks that will run automatically during your session.",
			"› 1. Review hooks",
			"  2. Continue without trusting",
			"Press enter to confirm",
		}, "\n")
		mock := &stabilityMockHerdr{screens: map[string]string{"w5:p1": codexHooksPrompt}}
		_, sp := newStabilitySuperEnv(t, mock)
		sp.st.Settings.AskPermissions = false // bypass mode

		if ok := sp.answerTrust(ctx, "w5:p1", "/tmp/project"); !ok {
			t.Fatalf("expected answerTrust to handle Codex Hooks need review in bypass mode")
		}
		mock.mu.Lock()
		gotKeys := append([][]string(nil), mock.sentKeys["w5:p1"]...)
		mock.mu.Unlock()
		// Choice 2 from cursor at 1 is "down", then "enter".
		if len(gotKeys) != 2 || strings.Join(slices.Concat(gotKeys...), ",") != "down,enter" {
			t.Fatalf("expected [down enter] to select 'Continue without trusting', got %v", gotKeys)
		}

		// When 'Continue without trusting' option is absent, fall back to esc (NEVER Review hooks or Trust).
		codexHooksNoSafeOpt := strings.Join([]string{
			"Hooks need review",
			"› 1. Review hooks",
			"  2. Trust all hooks",
			"Press enter to confirm",
		}, "\n")
		mock.mu.Lock()
		mock.screens["w5:p2"] = codexHooksNoSafeOpt
		mock.mu.Unlock()
		if ok := sp.answerTrust(ctx, "w5:p2", "/tmp/project"); !ok {
			t.Fatalf("expected esc fallback on Codex Hooks need review without Continue without trusting")
		}
		mock.mu.Lock()
		gotFallback := append([][]string(nil), mock.sentKeys["w5:p2"]...)
		mock.mu.Unlock()
		if len(gotFallback) != 1 || strings.Join(gotFallback[0], ",") != "esc" {
			t.Fatalf("expected [esc] fallback, got %v", gotFallback)
		}

		// In ask-before-tool mode, answerTrust must NOT auto-answer hooks dialog.
		sp.st.Settings.AskPermissions = true
		mock.mu.Lock()
		mock.sentKeys["w5:p1"] = nil
		mock.mu.Unlock()
		if ok := sp.answerTrust(ctx, "w5:p1", "/tmp/project"); ok {
			t.Fatalf("ask-before-tool mode must not auto-answer Codex Hooks need review")
		}
		mock.mu.Lock()
		if len(mock.sentKeys["w5:p1"]) != 0 {
			mock.mu.Unlock()
			t.Fatalf("expected no keys sent in ask mode, got %v", mock.sentKeys["w5:p1"])
		}
		mock.mu.Unlock()
	})

	t.Run("BLOCKED event says how to answer a hooks review left unanswered", func(t *testing.T) {
		t.Parallel()
		const hint = `else leave for human. For Codex hooks review in bypass mode, pick "Continue without trusting" or send esc; never select "Review hooks".`
		for _, tc := range []struct {
			name, screen string
			ask, want    bool
		}{
			{"bypass", "Hooks need review\n› 1. Review hooks\n  2. Continue without trusting\nPress enter to confirm", false, true},
			{"ask", "Hooks need review\n› 1. Review hooks\n  2. Continue without trusting\nPress enter to confirm", true, false},
			{"bypass without a review choice", "Hooks need review\n 1 hook needs review before it can run.\n› 1. Trust all and continue\n  2. Continue without trusting (hooks won't run)\n  enter continue · esc back", false, true},
			{"other dialog", "Do you want to proceed?\n1. Yes\n2. No", false, false},
			{"other menu", "Which task first?\n› 1. Review hooks\n  2. Write tests\nPress enter to confirm", false, false},
		} {
			_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: "wk", paneID: "w6:p1", wsID: "w6", kind: "codex", status: "working", cwd: "/tmp", screen: "Working..."},
			})
			sp.st.Settings.AskPermissions = tc.ask
			sp.st.Workers["wk"] = &Worker{
				Name: "wk", Kind: "codex", Cwd: "/tmp", Task: "audit",
				Thread: mainThread, PaneID: "w6:p1", WorkspaceID: "w6",
				CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
			}
			sp.lastTrust = map[string]time.Time{"w6:p1": time.Now()} // answerWorkerTrust just tried this pane
			mock.setPane("wk", "blocked", tc.screen)
			sp.tick(ctx)
			sp.mu.Lock()
			trigs := slices.Clone(sp.st.Triggers)
			sp.mu.Unlock()
			if len(trigs) != 1 || !strings.Contains(trigs[0].Text, "is BLOCKED on a dialog") {
				t.Fatalf("%s: want one BLOCKED event, got %+v", tc.name, trigs)
			}
			if got := strings.Contains(trigs[0].Text, hint); got != tc.want {
				t.Fatalf("%s: hooks hint = %v, want %v:\n%s", tc.name, got, tc.want, trigs[0].Text)
			}
		}
	})
}

// ── Item 3: Cross-port Cookie isolation, legacy compat & local-ui restore ────

func TestCrossPortCookieIsolationLegacyCompatAndLocalUIRestore(t *testing.T) {
	t.Setenv("CALICO_HOME", t.TempDir())

	const masterA = "hub-alpha-master-secret-1111"
	const masterB = "hub-beta-master-secret-2222"
	srvA, _, hA := newTestAuthServer(t, masterA)
	srvB, _, hB := newTestAuthServer(t, masterB)

	cnA, cnB := srvA.cookieName(), srvB.cookieName()
	if cnA == cnB || !strings.HasPrefix(cnA, cookieName+"_") || !strings.HasPrefix(cnB, cookieName+"_") {
		t.Fatalf("expected distinct scoped cookie names, got A=%q B=%q", cnA, cnB)
	}

	// Sign into Hub A and Hub B; simulate a single browser cookie jar sending
	// cookies from BOTH ports on 127.0.0.1 to each hub.
	loginA := doJSONReq(t, hA, http.MethodPost, "/api/login", map[string]any{"token": masterA}, "")
	loginB := doJSONReq(t, hB, http.MethodPost, "/api/login", map[string]any{"token": masterB}, "")
	cA := findCookie(loginA, cnA)
	cB := findCookie(loginB, cnB)
	if cA == nil || cB == nil {
		t.Fatalf("missing scoped login cookies: cA=%+v cB=%+v", cA, cB)
	}
	if r := doJSONReq(t, hA, http.MethodGet, "/api/session", nil, "", cB, cA); r.Code != http.StatusOK {
		t.Fatalf("Hub A rejected request carrying both Hub A and Hub B cookies: %d", r.Code)
	}
	if r := doJSONReq(t, hB, http.MethodGet, "/api/session", nil, "", cA, cB); r.Code != http.StatusOK {
		t.Fatalf("Hub B rejected request carrying both Hub A and Hub B cookies: %d", r.Code)
	}

	// Logout on Hub B only clears cnB, leaving Hub A's session untouched.
	outB := doJSONReq(t, hB, http.MethodPost, "/api/logout", nil, "", cA, cB)
	if outB.Code != http.StatusOK {
		t.Fatalf("Hub B logout = %d", outB.Code)
	}
	if findCookie(outB, cnA) != nil {
		t.Fatalf("Hub B logout must NOT touch Hub A cookie %s", cnA)
	}
	if clearedB := findCookie(outB, cnB); clearedB == nil || clearedB.MaxAge >= 0 {
		t.Fatalf("Hub B logout must expire %s, got %+v", cnB, clearedB)
	}

	// Legacy calico_token still authenticates Hub A and smoothly migrates to cnA on /api/session.
	legacyA := &http.Cookie{Name: cookieName, Value: masterA}
	migRec := doJSONReq(t, hA, http.MethodGet, "/api/session", nil, "", legacyA)
	if migRec.Code != http.StatusOK {
		t.Fatalf("legacy calico_token on Hub A = %d, want 200", migRec.Code)
	}
	if migC := findCookie(migRec, cnA); migC == nil || migC.Value != masterA || !migC.HttpOnly {
		t.Fatalf("GET /api/session with legacy cookie must migrate to %s, got %+v", cnA, migC)
	}
	// Hub B logout with Hub A's legacy cookie must NOT clear Hub A's legacy cookie.
	outBLegacy := doJSONReq(t, hB, http.MethodPost, "/api/logout", nil, "", legacyA)
	if findCookie(outBLegacy, cookieName) != nil {
		t.Fatalf("Hub B logout must not clear legacy cookie belonging to Hub A")
	}
	// Hub A logout with Hub A's legacy cookie DOES clear it.
	outALegacy := doJSONReq(t, hA, http.MethodPost, "/api/logout", nil, "", legacyA)
	if lc := findCookie(outALegacy, cookieName); lc == nil || lc.MaxAge >= 0 {
		t.Fatalf("Hub A logout should clear its own legacy cookie, got %+v", lc)
	}

	// Loopback POST /api/local-ui/restore security & outage semantics.
	ts := httptest.NewServer(hA)
	defer ts.Close()
	mintRec := doJSONReq(t, hA, http.MethodPost, "/api/pair/new", map[string]any{"kind": "machine"}, "Bearer "+masterA)
	var mc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(mintRec.Body.Bytes(), &mc)
	pairRec := doJSONReq(t, hA, http.MethodPost, "/api/pair", map[string]any{
		"code": mc.Code, "kind": "machine", "name": "node-restore",
	}, "")
	var mp struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	_ = json.Unmarshal(pairRec.Body.Bytes(), &mp)
	target, _ := url.Parse(ts.URL)
	proxy := newLocalUIProxy(ts.URL, mp.Token, "", target)

	// Loopback Host + Origin succeeds with 200, sets HttpOnly scoped cookie, leaks no token in JSON.
	reqOK := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqOK.Host = "127.0.0.1:17788"
	reqOK.Header.Set("Origin", "http://127.0.0.1:17788")
	recOK := httptest.NewRecorder()
	proxy.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("loopback restore = %d: %s", recOK.Code, recOK.Body.String())
	}
	rc := findCookie(recOK, cnA)
	if rc == nil || !rc.HttpOnly || rc.Value == "" {
		t.Fatalf("loopback restore missing HttpOnly %s cookie: %+v", cnA, recOK.Result().Cookies())
	}
	if strings.Contains(recOK.Body.String(), rc.Value) {
		t.Fatalf("loopback restore JSON body must never leak cookie token")
	}

	// Foreign Host or Origin is rejected with 403.
	reqBadHost := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqBadHost.Host = "evil.example:17788"
	recBadHost := httptest.NewRecorder()
	proxy.ServeHTTP(recBadHost, reqBadHost)
	if recBadHost.Code != http.StatusForbidden {
		t.Fatalf("foreign Host restore = %d, want 403", recBadHost.Code)
	}
	reqBadOrig := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqBadOrig.Host = "127.0.0.1:17788"
	reqBadOrig.Header.Set("Origin", "https://evil.example")
	recBadOrig := httptest.NewRecorder()
	proxy.ServeHTTP(recBadOrig, reqBadOrig)
	if recBadOrig.Code != http.StatusForbidden {
		t.Fatalf("foreign Origin restore = %d, want 403", recBadOrig.Code)
	}

	// Revoking node token causes 401 (true revocation).
	delRec := doJSONReq(t, hA, http.MethodPost, "/api/devices/"+mp.ID+"/delete", nil, "Bearer "+masterA)
	if delRec.Code != http.StatusOK {
		t.Fatalf("revoke node = %d", delRec.Code)
	}
	reqRevoked := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqRevoked.Host = "127.0.0.1:17788"
	recRevoked := httptest.NewRecorder()
	proxy.ServeHTTP(recRevoked, reqRevoked)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("revoked node restore = %d, want 401", recRevoked.Code)
	}

	// Unreachable hub returns 502 Bad Gateway (transient, never 401).
	ts.Close()
	reqDown := httptest.NewRequest(http.MethodPost, "/api/local-ui/restore", nil)
	reqDown.Host = "127.0.0.1:17788"
	recDown := httptest.NewRecorder()
	proxy.ServeHTTP(recDown, reqDown)
	if recDown.Code != http.StatusBadGateway {
		t.Fatalf("hub-down restore = %d, want 502", recDown.Code)
	}
}

// ── Item 6 (Backend): Auth.save() -race safety + identity() Bearer fallback ──

func TestAuthSaveConcurrencyRaceAndIdentityBearerFallback(t *testing.T) {
	t.Parallel()

	const master = "race-master-secret-token"
	dbDir := t.TempDir()
	db, err := openDB(filepath.Join(dbDir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	auths := newAuth(db, master)
	srv := &Server{
		herdr: newHerdr(filepath.Join(dbDir, "missing.sock"), "hub", dbDir),
		token: master,
		home:  dbDir,
		auths: auths,
	}
	h := srv.Routes()
	wantCookie := srv.cookieName()

	// 1. Concurrent redeem / rename / who / remove / list / save stress under -race.
	var wg sync.WaitGroup
	const workers = 10
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				code, _ := auths.newCode("browser")
				dev, tok, err := auths.redeem(code, "browser", "Browser", "macOS")
				if err != nil {
					t.Errorf("redeem failed: %v", err)
					return
				}
				if masterOK, d := auths.who(tok); masterOK || d == nil {
					t.Errorf("who(%s) failed: master=%v dev=%v", dev.ID, masterOK, d)
					return
				}
				auths.rename(dev.ID, "Alias")
				auths.save()
				_ = auths.list()
				if j%2 == 0 {
					auths.remove(dev.ID)
					auths.save()
				}
			}
		}(i)
	}
	wg.Wait()
	auths.save()

	// Persisted SQLite snapshot must exactly match in-memory device count.
	reloaded := newAuth(auths.db, master)
	memList := auths.list()
	dbList := reloaded.list()
	if len(memList) != len(dbList) || len(memList) == 0 {
		t.Fatalf("persisted devices mismatch after concurrent saves: mem=%d db=%d", len(memList), len(dbList))
	}

	// 2. identity() fallback: empty/stale/foreign cookie MUST NOT mask valid Bearer or scoped cookie.
	emptyScoped := &http.Cookie{Name: wantCookie, Value: ""}
	staleScoped := &http.Cookie{Name: wantCookie, Value: "expired-garbage-token"}
	staleLegacy := &http.Cookie{Name: cookieName, Value: "other-hub-stale-token"}
	validScoped := &http.Cookie{Name: wantCookie, Value: master}

	if r := doJSONReq(t, h, http.MethodGet, "/api/session", nil, "Bearer "+master, emptyScoped); r.Code != http.StatusOK {
		t.Fatalf("empty scoped cookie masked valid Bearer: %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/session", nil, "Bearer "+master, staleScoped, staleLegacy); r.Code != http.StatusOK {
		t.Fatalf("stale cookies masked valid Bearer: %d", r.Code)
	}
	if r := doJSONReq(t, h, http.MethodGet, "/api/session", nil, "", staleLegacy, validScoped); r.Code != http.StatusOK {
		t.Fatalf("stale legacy cookie masked valid scoped cookie: %d", r.Code)
	}
}

// ── Items 4, 5 & 6 (Frontend): restoreSessionState / boot offline / SSE ──────

func TestWebAuthResilienceAndSSEReconnectContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	out, err := runNodeTest(t, filepath.Join("..", ".."), webAuthResilienceScript)
	if err != nil {
		t.Fatalf("web auth resilience & SSE contract failed: %v\n%s", err, string(out))
	}
}

const webAuthResilienceScript = `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");
process.on("unhandledRejection", () => {});

const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "") {
  const listeners = new Map(), attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    style: { setProperty() {}, getPropertyValue: () => "", removeProperty() {} },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel.startsWith("#")) return getEl(sel);
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    append(child) { el.children.push(child); }, appendChild(child) { el.children.push(child); },
    remove() { el.removed = true; }, focus() {}, select() {}, click() {},
    getBoundingClientRect() { return { top: 0, bottom: 20, left: 0, right: 100, width: 100, height: 20 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
// Match web/index.html initial state: both #login and #app start hidden.
getEl("#login").hidden = true;
getEl("#app").hidden = true;

let timerSeq = 1;
const timers = new Map();
const intervals = new Map();
function fakeSetTimeout(fn, ms = 0) {
  const id = timerSeq++;
  timers.set(id, { id, fn, ms });
  return id;
}
function fakeClearTimeout(id) { timers.delete(id); }
function fakeSetInterval(fn, ms = 0) {
  const id = timerSeq++;
  intervals.set(id, { id, fn, ms });
  return id;
}
function fakeClearInterval(id) { intervals.delete(id); }
async function drainMicrotasks() {
  for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
}
async function flushTimers(predicate) {
  const list = [...timers.values()].filter((t) => !predicate || predicate(t));
  for (const t of list) {
    if (!timers.has(t.id)) continue;
    timers.delete(t.id);
    await t.fn();
    await drainMicrotasks();
  }
  await drainMicrotasks();
}

const esList = [];
class MockEventSource {
  constructor(url) {
    this.url = url;
    this.readyState = 1;
    this.closed = false;
    this.ls = {};
    esList.push(this);
  }
  addEventListener(type, fn) { (this.ls[type] ||= []).push(fn); }
  close() { this.closed = true; this.readyState = 2; }
}
MockEventSource.CONNECTING = 0;
MockEventSource.OPEN = 1;
MockEventSource.CLOSED = 2;

const storage = new Map();
let mockBehavior = {
  sessionStatus: 200,
  sessionHeaders: {},
  loginStatus: 200,
  loginThrow: false,
  loginHeaders: {},
  customFetch: null,
};

function mkResp(status, bodyObj, hdrs = {}) {
  const lower = {};
  for (const [k, v] of Object.entries(hdrs)) lower[k.toLowerCase()] = v;
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 200 ? "OK" : "ERR",
    headers: { get: (k) => lower[String(k || "").toLowerCase()] ?? null },
    json: async () => bodyObj,
    text: async () => JSON.stringify(bodyObj),
  };
}

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => { const e = makeEl(tag); if (tag === "section") bySel.set("#boot-offline", e); return e; },
  getElementById: (id) => bySel.get("#" + id) || null,
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout,
  setInterval: fakeSetInterval, clearInterval: fakeClearInterval,
  queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://192.168.1.10:7788", hostname: "192.168.1.10", href: "http://192.168.1.10:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", userAgent: "Chrome/120", maxTouchPoints: 0, language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: { closedBy: "any" } },
  HTMLElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "auth-resilience-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: MockEventSource,
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    if (mockBehavior.customFetch) {
      const r = await mockBehavior.customFetch(u, init);
      if (r) return r;
    }
    if (u === "/api/login") {
      if (mockBehavior.loginThrow) throw new TypeError("Failed to fetch");
      const hdrs = mockBehavior.loginStatus === 401 && Object.keys(mockBehavior.loginHeaders || {}).length === 0
        ? { "X-Calico-Auth": "revoked" }
        : mockBehavior.loginHeaders;
      return mkResp(mockBehavior.loginStatus, mockBehavior.loginStatus === 200 ? { ok: true } : { error: "invalid token" }, hdrs);
    }
    if (u === "/api/session") {
      return mkResp(mockBehavior.sessionStatus, mockBehavior.sessionStatus === 200 ? { ok: true } : { error: "unauthorized" }, mockBehavior.sessionHeaders);
    }
    if (u === "/api/super") return mkResp(200, { router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [] });
    if (u === "/api/state") return mkResp(200, { ok: true, agents: [], shells: [], machines: [] });
    if (u === "/api/hubs") return mkResp(200, { hubs: [] });
    if (u === "/api/version") return mkResp(200, { version: "dev-test", latest: "dev-test" });
    if (u === "/api/external" || u === "/api/history") return mkResp(200, { sessions: [] });
    return mkResp(200, { ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__authTest = {",
  "    api, boot, connect, showLogin, restoreSessionState, isLocalAuth401, authBackup,",
  "    openStream, closeStream, openWorkerDrawerStream, closeWorkerDrawerStream,",
  "    setPaneState: (id, modeName) => { view = 'pane'; current = id; mode = modeName; state = { ok: true, agents: [{ pane_id: id, name: 'wk', kind: 'claude', status: 'working', is_agent: true }], shells: [], machines: [] }; $('#gone').hidden = true; },",
  "    setWdState: (id, modeName) => { activeWorkerKey = 'wk'; wdWorkerName = 'wk'; wdPaneId = id; wdMode = modeName; $('#worker-drawer').hidden = false; state = { ok: true, agents: [{ pane_id: id, name: 'wk', kind: 'claude', status: 'working', is_agent: true }], shells: [], machines: [] }; },",
  "    getState: () => ({ booted, liveEv, stream, wdStream, paneChat: $('#thread')._chatView, wdChat: $('#wd-thread')._chatView, offlineBootPending, sessionRecoverTimer, bootRetryTimer }),",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__authTest;

(async () => {
  // ── 4c) Cold-start boot() hitting 502 with NO cache must show #boot-offline (NOT white screen, NOT #login), then auto-recover!
  mockBehavior.sessionStatus = 502;
  mockBehavior.sessionHeaders = {};
  await T.boot();
  assert.equal(getEl("#login").hidden, true, "cold-start 502 must NOT lock into #login");
  assert.equal(getEl("#app").hidden, true, "#app still hidden during cold-start outage");
  assert.equal(T.getState().offlineBootPending, true, "offlineBootPending set on cold-start 502");
  const offlineBox = bySel.get("#boot-offline");
  assert.ok(offlineBox && offlineBox.hidden === false, "cold-start 502 renders #boot-offline recovery overlay");
  assert.ok(T.getState().bootRetryTimer > 0, "cold-start 502 schedules exponential backoff retry");

  // Service recovers -> scheduled boot retry succeeds, overlay disappears, #app mounts!
  mockBehavior.sessionStatus = 200;
  await flushTimers();
  assert.equal(getEl("#app").hidden, false, "#app mounts after transient boot recovery");
  assert.equal(getEl("#login").hidden, true, "#login stays hidden after recovery");
  assert.equal(T.getState().offlineBootPending, false, "offlineBootPending cleared");
  assert.equal(offlineBox.hidden, true, "#boot-offline hidden after recovery");

  // ── 4a) Signed-in session hits local 401 while /api/login returns 502 -> transient, NO #login, backup kept, auto-recovers!
  T.authBackup.set("saved-device-token");
  mockBehavior.loginStatus = 502;
  mockBehavior.customFetch = async (u) => {
    if (u === "/api/probe") return mkResp(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
    return null;
  };
  let threw = false;
  try { await T.api("/api/probe"); } catch { threw = true; }
  assert.equal(threw, true, "transient 401->502 rejects caller without kicking to login");
  assert.equal(getEl("#login").hidden, true, "transient 502 during restore MUST NOT show #login");
  assert.equal(getEl("#app").hidden, false, "#app MUST remain visible during transient outage");
  assert.equal(T.authBackup.get(), "saved-device-token", "authBackup MUST NOT be wiped on 502");
  assert.ok(T.getState().sessionRecoverTimer > 0, "backoff recovery timer scheduled");

  // Backoff retry succeeds when /api/login returns 200.
  mockBehavior.loginStatus = 200;
  mockBehavior.customFetch = null;
  await flushTimers();
  assert.equal(getEl("#login").hidden, true, "auto-recovery keeps user signed in");
  assert.equal(T.getState().sessionRecoverTimer, 0, "recovery timer cleared on success");

  // ── 5) Remote peer 401 without X-Calico-Auth: required must NOT trigger local auth logout!
  assert.equal(T.isLocalAuth401(mkResp(401, { error: "名片密钥无效或已重置" }, {}), { error: "名片密钥无效或已重置" }), false, "remote peer 401 message without X-Calico-Auth must not be treated as local auth failure");
  assert.equal(T.isLocalAuth401(mkResp(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" }), { error: "unauthorized" }), true, "local 401 with X-Calico-Auth: required recognized");

  // ── 6) SSE leak prevention & onerror backoff reconnect for liveEv, stream, wdStream ──
  esList.length = 0;
  T.connect();
  const ev1 = T.getState().liveEv;
  assert.ok(ev1 && !ev1.closed, "first liveEv created");
  T.connect();
  const ev2 = T.getState().liveEv;
  assert.equal(ev1.closed, true, "connect() closes previous liveEv before opening a new EventSource");
  assert.notStrictEqual(ev1, ev2, "connect() assigns fresh liveEv");

  // liveEv permanently closes (readyState=CLOSED) -> onerror schedules reconnect timer -> fresh EventSource opened.
  ev2.readyState = MockEventSource.CLOSED;
  await ev2.onerror();
  await flushTimers();
  const ev3 = T.getState().liveEv;
  assert.notStrictEqual(ev3, ev2, "liveEv onerror(CLOSED) reconnects with fresh EventSource");

  // Pane chat & worker drawer chat (one feed for the one pane) reconnect on onerror(CLOSED).
  T.setPaneState("w1:p1", "chat");
  T.openStream();
  const s1 = T.getState().paneChat?.feed?.es;
  assert.ok(s1 && T.getState().stream === null, "pane chat opened on its feed");
  s1.readyState = MockEventSource.CLOSED;
  await s1.onerror();
  await flushTimers();
  const s2 = T.getState().paneChat?.feed?.es;
  assert.ok(s2 && s2 !== s1 && s1.closed, "pane chat closes dead handle and reconnects on onerror(CLOSED)");

  T.setWdState("w1:p1", "chat");
  const opened = esList.length;
  T.openWorkerDrawerStream();
  const w1 = T.getState().wdChat?.feed?.es;
  assert.ok(w1 && w1 === s2 && esList.length === opened, "worker drawer chat joins the pane's open feed, no second SSE");
  w1.readyState = MockEventSource.CLOSED;
  await w1.onerror();
  await flushTimers();
  const w2 = T.getState().wdChat?.feed?.es;
  assert.ok(w2 && w2 !== w1 && w1.closed && T.getState().paneChat?.feed?.es === w2, "the shared feed closes dead handle and reconnects once for both views");

  // ── 4b) Genuine 401 revocation clears authBackup, closes SSE streams, stops timers, shows #login ──
  mockBehavior.loginStatus = 401;
  mockBehavior.customFetch = async (u) => {
    if (u === "/api/probe") return mkResp(401, { error: "unauthorized" }, { "X-Calico-Auth": "required" });
    return null;
  };
  try { await T.api("/api/probe"); } catch {}
  assert.equal(getEl("#login").hidden, false, "genuine 401 revocation shows #login");
  assert.equal(getEl("#app").hidden, true, "genuine 401 revocation hides #app");
  assert.equal(T.authBackup.get(), "", "genuine 401 revocation clears stale authBackup");
  assert.equal(T.getState().liveEv, null, "showLogin closes liveEv");
  assert.equal(T.getState().stream, null, "showLogin closes pane stream");
  assert.equal(T.getState().wdStream, null, "showLogin closes wdStream");
  assert.equal(T.getState().paneChat, null, "showLogin closes pane chat");
  assert.equal(T.getState().wdChat, null, "showLogin closes worker drawer chat");
  assert.ok(w2.closed, "and their feed's SSE with the last of them");

  console.log("OK: web auth resilience & SSE reconnect contracts passed");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
