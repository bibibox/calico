package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type stwMockPane struct {
	name          string
	paneID        string
	wsID          string
	wsLabel       string
	kind          string
	status        string
	cwd           string
	sess          string
	screen        string
	ready         bool
	launchPending bool
	omitAgent     bool
}

func TestRouterWatchdogUsesNudgeResultOnUnchangedScreen(t *testing.T) {
	for _, tc := range []struct {
		name      string
		escErr    bool
		promptErr bool
		wantCalls int
	}{
		{name: "interrupt fails", escErr: true},
		{name: "resume fails", promptErr: true, wantCalls: 1},
		{name: "resume succeeds but stalls again", wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "Waiting for a slow command", false)
			rpcError := &HerdrError{Code: "unavailable", Message: "test recovers after an RPC failure"}
			if tc.escErr {
				mock.sendKeyErr = rpcError
			}
			if tc.promptErr {
				mock.promptErr = rpcError
			}
			now := time.Now()
			resumeAt := now.Add(time.Minute)
			sp.nowFn = func() time.Time { return resumeAt }
			wantNudged := !tc.escErr && !tc.promptErr
			var askedAt, wantAskedAt, duringEscAskedAt time.Time
			if wantNudged {
				askedAt = now.Add(-5 * time.Minute)
				wantAskedAt = resumeAt
				sp.routerAskedAt = askedAt
				mock.onSendKeys = func(pane string, _ []string) {
					sp.routerSettled(t.Context(), pane)
					sp.mu.Lock()
					duringEscAskedAt = sp.routerAskedAt
					sp.mu.Unlock()
				}
			}
			live := map[string]liveAgent{
				routerName: {Pane: mock.pane.paneID, Status: "working", Kind: "claude"},
			}
			sp.watchRouter(t.Context(), live, time.Minute, false, now)
			sp.watchRouter(t.Context(), live, time.Minute, false, now.Add(time.Minute))
			waitUntil(t, 6*time.Second, "router watchdog completes nudge", func() bool {
				sp.mu.Lock()
				defer sp.mu.Unlock()
				return sp.routerNudgeInFlight == nil
			})
			sp.mu.Lock()
			gotNudged := sp.routerNudged
			gotAskedAt := sp.routerAskedAt
			entries := append([]*Entry(nil), sp.st.Entries...)
			sp.mu.Unlock()
			if wantNudged && !duringEscAskedAt.Equal(askedAt) {
				t.Fatalf("routerSettled during in-flight nudge altered routerAskedAt = %v, want %v", duringEscAskedAt, askedAt)
			}
			if gotNudged != wantNudged || !gotAskedAt.Equal(wantAskedAt) {
				t.Fatalf("nudge state = %v, asked at %v, want %v and %v", gotNudged, gotAskedAt, wantNudged, wantAskedAt)
			}
			if got := mock.promptCount(); got != tc.wantCalls {
				t.Fatalf("resume prompt calls = %d, want %d", got, tc.wantCalls)
			}
			if len(entries) != 1 {
				t.Fatalf("first watchdog result = %+v", entries)
			}
			first := entries[0]
			if wantNudged {
				if first.Tone != "info" || !strings.Contains(first.Text, "已自动打断") {
					t.Fatalf("expected a successful nudge entry, got %+v", first)
				}
			} else if first.Tone != "error" || !strings.Contains(first.Text, "自动续跑未成功") {
				t.Fatalf("expected immediate escalation, got %+v", first)
			}
			sp.watchRouter(t.Context(), live, time.Minute, false, now.Add(2*time.Minute))
			sp.watchRouter(t.Context(), live, time.Minute, false, now.Add(3*time.Minute))
			wantEntries := 1
			if wantNudged {
				wantEntries++
			}
			sp.mu.Lock()
			entries = append([]*Entry(nil), sp.st.Entries...)
			sp.mu.Unlock()
			if n := len(entries); n != wantEntries || entries[n-1].Tone != "error" {
				t.Fatalf("unchanged terminal must yield a single escalation, got %+v", entries)
			}
		})
	}
}

func TestRouterWatchdogNudgeBlocksPostEscDeliveryAndEngineSwitch(t *testing.T) {
	ctx := t.Context()
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "Waiting for a slow command", true)

	askedAt := time.Now().Add(-5 * time.Minute)
	sp.mu.Lock()
	sp.bypassVerified = map[string]bool{mock.pane.paneID: true}
	e1 := sp.addEntryLocked("user", mainThread, "请继续分析之前的构建", "", "")
	e1.At = askedAt.Add(-time.Second)
	t1 := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
	t1.At = e1.At
	t1.Status = "delivered"
	t1.Targets = nil
	sp.routerAskedAt = askedAt
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{t1.ID}
	sp.routerTurnDeliverAfter = map[string]int64{t1.ID: idNum(e1.ID)}
	sp.routerTurnPane = mock.pane.paneID
	sp.routerTurnSession = mock.session
	sp.pendingEngineSwitch = &pendingEngineSwitch{Kind: "codex", Label: "Codex"}
	sp.mu.Unlock()

	escSent := make(chan struct{})
	var escOnce sync.Once
	mock.onSendKeys = func(_ string, keys []string) {
		if slices.Contains(keys, "esc") {
			// Simulate herdr flipping the interrupted pane to idle during the 2s wait.
			mock.setStatusScreen("idle", "❯ \n")
			escOnce.Do(func() { close(escSent) })
		}
	}

	now := time.Now()
	liveWorking := map[string]liveAgent{
		routerName: {Pane: mock.pane.paneID, Status: "working", Kind: "claude", Session: mock.session},
	}
	sp.watchRouter(ctx, liveWorking, time.Minute, false, now)
	sp.watchRouter(ctx, liveWorking, time.Minute, false, now.Add(time.Minute))

	select {
	case <-escSent:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for watchdog esc")
	}

	// Queue both a new human message and a worker report while the 2s post-Esc sleep is active.
	sp.mu.Lock()
	e2 := sp.addEntryLocked("user", mainThread, "顺便再看下另一个问题", "", "")
	t2 := sp.ingestLocked("chat", mainThread, "you", e2.Text, "", routerName, e2.ID)
	t3 := sp.ingestLocked("worker", mainThread, "wk-report", "report from wk-report:\ndone", "", routerName, "wk-report")
	sp.mu.Unlock()

	// Exercise concurrent ticks during the 2s post-Esc window under -race.
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sp.tick(ctx)
		}()
	}
	wg.Wait()

	sp.mu.Lock()
	inFlight := sp.routerNudgeInFlight != nil
	gotAsked := sp.routerAskedAt
	gotTrigs := append([]string(nil), sp.routerTurnTriggers...)
	t2Status := t2.Status
	t3Status := t3.Status
	pendingSwitch := sp.pendingEngineSwitch != nil
	e1Silent := e1.SilentAck
	sp.mu.Unlock()

	if !inFlight {
		t.Fatal("expected routerNudgeInFlight to still be active during the 2s post-Esc wait")
	}
	if got := mock.promptCount(); got != 0 {
		t.Fatalf("prompts delivered during 2s post-Esc wait = %d (%q), want 0", got, mock.promptTexts())
	}
	if t2Status != "queued" || t3Status != "queued" {
		t.Fatalf("queued triggers must stay queued during post-Esc wait: t2=%q t3=%q", t2Status, t3Status)
	}
	if !slices.Equal(gotTrigs, []string{t1.ID}) {
		t.Fatalf("routerTurnTriggers overwritten during post-Esc wait: got %v, want [%s]", gotTrigs, t1.ID)
	}
	if !gotAsked.Equal(askedAt) {
		t.Fatalf("routerAskedAt changed during post-Esc wait: got %v, want %v", gotAsked, askedAt)
	}
	if !pendingSwitch {
		t.Fatal("pendingEngineSwitch must remain queued while routerNudgeInFlight is active")
	}
	if e1Silent {
		t.Fatal("stalled turn must not be marked SilentAck while routerNudgeInFlight is active")
	}

	// Wait for the watchdog resume prompt to finish cleanly before test teardown.
	waitUntil(t, 6*time.Second, "router watchdog completes resume prompt", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.routerNudgeInFlight == nil
	})

	prompts := mock.promptTexts()
	if len(prompts) != 1 || !strings.Contains(prompts[0], routerRetryMark) {
		t.Fatalf("expected only the watchdog resume prompt after post-Esc wait, got %q", prompts)
	}
	sp.mu.Lock()
	gotNudged := sp.routerNudged
	refreshedAsked := sp.routerAskedAt
	gotTrigs = append([]string(nil), sp.routerTurnTriggers...)
	sp.mu.Unlock()
	if !gotNudged {
		t.Fatal("expected routerNudged=true after resume prompt succeeded")
	}
	if !slices.Equal(gotTrigs, []string{t1.ID}) {
		t.Fatalf("routerTurnTriggers lost after resume: got %v, want [%s]", gotTrigs, t1.ID)
	}
	if !refreshedAsked.After(askedAt) || time.Since(refreshedAsked) >= 4*time.Second {
		t.Fatalf("expected routerAskedAt refreshed into 4s grace window, got %v (old %v)", refreshedAsked, askedAt)
	}

	// Also verify maybeExecutePendingEngineSwitch is blocked by routerNudgeInFlight even when routerAskedAt is zero.
	sp.mu.Lock()
	sp.routerAskedAt = time.Time{}
	sp.routerNudgeInFlight = &liveAgent{Pane: mock.pane.paneID, Kind: "claude", Session: mock.session}
	sp.pendingEngineSwitch = &pendingEngineSwitch{Kind: "codex", Label: "Codex"}
	sp.mu.Unlock()
	liveIdle := map[string]liveAgent{
		routerName: {Pane: mock.pane.paneID, Status: "idle", Kind: "claude", Session: mock.session},
	}
	if sp.maybeExecutePendingEngineSwitch(ctx, liveIdle, time.Now()) {
		t.Fatal("maybeExecutePendingEngineSwitch must not run while routerNudgeInFlight != nil")
	}
	sp.mu.Lock()
	stillQueued := sp.pendingEngineSwitch != nil
	sp.routerNudgeInFlight = nil
	sp.mu.Unlock()
	if !stillQueued {
		t.Fatal("pendingEngineSwitch was cleared while routerNudgeInFlight != nil")
	}
}

func TestRouterWatchdogNudgePostResumeIdleGraceWindow(t *testing.T) {
	ctx := t.Context()
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "Waiting for a slow command", true)

	askedAt := time.Now().Add(-5 * time.Minute)
	sp.mu.Lock()
	sp.bypassVerified = map[string]bool{mock.pane.paneID: true}
	e1 := sp.addEntryLocked("user", mainThread, "帮我定位这个超时问题", "", "")
	e1.At = askedAt.Add(-time.Second)
	t1 := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
	t1.At = e1.At
	t1.Status = "delivered"
	t1.Targets = nil
	sp.routerAskedAt = askedAt
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{t1.ID}
	sp.routerTurnDeliverAfter = map[string]int64{t1.ID: idNum(e1.ID)}
	sp.routerTurnPane = mock.pane.paneID
	sp.routerTurnSession = mock.session
	sp.mu.Unlock()

	// Keep the pane reporting "idle" even after the resume prompt returns,
	// simulating the brief window before herdr flips status back to "working".
	mock.onSendKeys = func(_ string, keys []string) {
		if slices.Contains(keys, "esc") {
			mock.setStatusScreen("idle", "❯ \n")
		}
	}

	now := time.Now()
	liveWorking := map[string]liveAgent{
		routerName: {Pane: mock.pane.paneID, Status: "working", Kind: "claude", Session: mock.session},
	}
	sp.watchRouter(ctx, liveWorking, time.Minute, false, now)
	sp.watchRouter(ctx, liveWorking, time.Minute, false, now.Add(time.Minute))

	waitUntil(t, 6*time.Second, "router watchdog completes resume prompt", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.routerNudgeInFlight == nil
	})

	// Queue a background worker event during the post-resume idle grace window.
	sp.mu.Lock()
	tBg := sp.ingestLocked("worker", mainThread, "wk-bg", "report from wk-bg:\nbackground ok", "", routerName, "wk-bg")
	sp.mu.Unlock()

	// Tick while herdr STILL reports "idle": must NOT settle, must NOT clear routerNudged,
	// and must NOT let a background trigger hijack or wipe the resumed turn's triggers.
	sp.tick(ctx)

	sp.mu.Lock()
	gotNudged := sp.routerNudged
	gotAsked := sp.routerAskedAt
	gotTrigs := append([]string(nil), sp.routerTurnTriggers...)
	e1Silent := e1.SilentAck
	tBgStatus := tBg.Status
	sp.mu.Unlock()

	if gotAsked.IsZero() || !gotAsked.After(askedAt) {
		t.Fatalf("routerSettled prematurely cleared routerAskedAt during post-resume grace window: got %v", gotAsked)
	}
	if !gotNudged {
		t.Fatal("watchRouter prematurely cleared routerNudged during post-resume idle->working grace window")
	}
	if !slices.Equal(gotTrigs, []string{t1.ID}) {
		t.Fatalf("routerTurnTriggers altered during post-resume grace window: got %v, want [%s]", gotTrigs, t1.ID)
	}
	if e1Silent {
		t.Fatal("stalled user entry must not be marked SilentAck during post-resume grace window")
	}
	if tBgStatus != "queued" {
		t.Fatalf("background trigger should wait during post-resume grace window, got status=%q", tBgStatus)
	}
	if got := mock.promptCount(); got != 1 {
		t.Fatalf("expected only the resume prompt during grace window, got %d prompts", got)
	}

	// A human follow-up arriving during the post-resume idle grace window may deliver
	// mid-turn, but must append to routerTurnTriggers instead of overwriting t1.
	sp.mu.Lock()
	e2 := sp.addEntryLocked("user", mainThread, "补充一条复现日志", "", "")
	t2 := sp.ingestLocked("chat", mainThread, "you", e2.Text, "", routerName, e2.ID)
	sp.mu.Unlock()

	sp.tick(ctx)

	sp.mu.Lock()
	gotTrigs = append([]string(nil), sp.routerTurnTriggers...)
	gotNudged = sp.routerNudged
	sp.mu.Unlock()
	if !slices.Equal(gotTrigs, []string{t1.ID, t2.ID}) {
		t.Fatalf("mid-turn human follow-up during post-resume grace window must preserve prior triggers: got %v, want [%s %s]", gotTrigs, t1.ID, t2.ID)
	}
	if !gotNudged {
		t.Fatal("routerNudged must remain true while resumed turn is still active")
	}

	// Once the turn actually finishes past the 4s grace window, routerSettled clears
	// routerAskedAt and watchRouter resets routerNudged for the next turn.
	sp.mu.Lock()
	sp.routerPendingAck = nil
	sp.routerAskedAt = time.Now().Add(-5 * time.Second)
	sp.mu.Unlock()

	liveIdle := map[string]liveAgent{
		routerName: {Pane: mock.pane.paneID, Status: "idle", Kind: "claude", Session: mock.session},
	}
	sp.routerSettled(ctx, mock.pane.paneID)
	sp.watchRouter(ctx, liveIdle, time.Minute, false, time.Now())

	sp.mu.Lock()
	finalAskedZero := sp.routerAskedAt.IsZero()
	finalNudged := sp.routerNudged
	sp.mu.Unlock()
	if !finalAskedZero || finalNudged {
		t.Fatalf("after real settlement past 4s grace window: routerAskedAt.IsZero()=%v routerNudged=%v, want true/false", finalAskedZero, finalNudged)
	}
}

type stwMockHerdr struct {
	mu           sync.Mutex
	panes        []stwMockPane
	extraWS      []Workspace
	createdWS    []string
	closedWS     []string
	renamed      [][2]string
	sentKeys     []string
	sentTexts    []string
	promptCalls  int
	promptErr    error
	closeErr     map[string]error
	onCreateWS   func(m *stwMockHerdr, wsID, paneID, label string)
	onAgentStart func(ctx context.Context, m *stwMockHerdr, params map[string]any) (any, error)
	nextWS       int
	offline      bool
}

func (m *stwMockHerdr) conn() *herdrConn {
	return &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			m.mu.Lock()
			off := m.offline
			m.mu.Unlock()
			if off {
				return nil, errors.New("mock herdr offline")
			}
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
				res, herr := m.handle(ctx, req.Method, req.Params)
				env := map[string]any{"id": req.ID}
				if herr != nil {
					var he *HerdrError
					if errors.As(herr, &he) {
						env["error"] = he
					} else {
						return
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

func (m *stwMockHerdr) handle(ctx context.Context, method string, params map[string]any) (any, error) {
	if method == "agent.start" {
		m.mu.Lock()
		fn := m.onAgentStart
		m.mu.Unlock()
		if fn != nil {
			return fn(ctx, m, params)
		}
	}

	m.mu.Lock()
	switch method {
	case "workspace.create":
		m.nextWS++
		wsID := fmt.Sprintf("ws-%d", m.nextWS)
		paneID := fmt.Sprintf("%s:p1", wsID)
		label, _ := params["label"].(string)
		cwd, _ := params["cwd"].(string)
		m.createdWS = append(m.createdWS, wsID)
		m.panes = append(m.panes, stwMockPane{
			paneID:  paneID,
			wsID:    wsID,
			wsLabel: label,
			cwd:     cwd,
			status:  "starting",
			screen:  "$ ",
		})
		cb := m.onCreateWS
		m.mu.Unlock()
		if cb != nil {
			cb(m, wsID, paneID, label)
		}
		return map[string]any{
			"workspace": map[string]any{"workspace_id": wsID},
			"root_pane": map[string]any{"pane_id": paneID},
		}, nil

	case "workspace.close":
		wsID, _ := params["workspace_id"].(string)
		if err := m.closeErr[wsID]; err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.closedWS = append(m.closedWS, wsID)
		kept := m.panes[:0]
		for _, p := range m.panes {
			if p.wsID != wsID {
				kept = append(kept, p)
			}
		}
		m.panes = kept
		keptWS := m.extraWS[:0]
		for _, ws := range m.extraWS {
			if ws.ID != wsID {
				keptWS = append(keptWS, ws)
			}
		}
		m.extraWS = keptWS
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "workspace.list":
		seen := map[string]bool{}
		wss := make([]map[string]any, 0, len(m.panes)+len(m.extraWS))
		for _, p := range m.panes {
			if p.wsID == "" || seen[p.wsID] {
				continue
			}
			seen[p.wsID] = true
			lbl := p.wsLabel
			if lbl == "" {
				lbl = p.name
			}
			wss = append(wss, map[string]any{
				"workspace_id": p.wsID,
				"label":        lbl,
				"agent_status": p.status,
				"pane_count":   1,
			})
		}
		for _, ws := range m.extraWS {
			if ws.ID == "" || seen[ws.ID] {
				continue
			}
			seen[ws.ID] = true
			wss = append(wss, map[string]any{
				"workspace_id": ws.ID,
				"label":        ws.Label,
				"agent_status": ws.AgentStatus,
				"pane_count":   ws.PaneCount,
			})
		}
		m.mu.Unlock()
		return map[string]any{"workspaces": wss}, nil

	case "pane.list":
		ps := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			item := map[string]any{
				"pane_id":      p.paneID,
				"workspace_id": p.wsID,
				"agent_status": p.status,
				"cwd":          p.cwd,
			}
			if p.kind != "" {
				item["agent"] = p.kind
			} else {
				item["agent"] = nil
			}
			ps = append(ps, item)
		}
		m.mu.Unlock()
		return map[string]any{"panes": ps}, nil

	case "agent.list":
		as := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.omitAgent || (p.name == "" && p.kind == "") {
				continue
			}
			item := map[string]any{
				"pane_id":           p.paneID,
				"workspace_id":      p.wsID,
				"agent_status":      p.status,
				"cwd":               p.cwd,
				"interactive_ready": p.ready,
				"launch_pending":    p.launchPending,
			}
			if p.name != "" {
				item["name"] = p.name
			} else {
				item["name"] = nil
			}
			if p.kind != "" {
				item["agent"] = p.kind
			} else {
				item["agent"] = nil
			}
			if p.sess != "" {
				item["agent_session"] = map[string]any{"kind": "id", "value": p.sess}
			}
			as = append(as, item)
		}
		m.mu.Unlock()
		return map[string]any{"agents": as}, nil

	case "agent.get":
		target, _ := params["target"].(string)
		for _, p := range m.panes {
			if p.paneID == target || (p.name != "" && p.name == target) {
				item := map[string]any{
					"pane_id":           p.paneID,
					"workspace_id":      p.wsID,
					"agent_status":      p.status,
					"cwd":               p.cwd,
					"interactive_ready": p.ready,
					"launch_pending":    p.launchPending,
				}
				if p.name != "" {
					item["name"] = p.name
				} else {
					item["name"] = nil
				}
				if p.kind != "" {
					item["agent"] = p.kind
				} else {
					item["agent"] = nil
				}
				m.mu.Unlock()
				return map[string]any{"agent": item}, nil
			}
		}
		m.mu.Unlock()
		return nil, &HerdrError{Code: "agent_not_found", Message: "not found"}

	case "agent.rename":
		target, _ := params["target"].(string)
		name, _ := params["name"].(string)
		m.renamed = append(m.renamed, [2]string{target, name})
		for i := range m.panes {
			if m.panes[i].paneID == target {
				m.panes[i].name = name
			}
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "agent.start":
		pid, _ := params["pane_id"].(string)
		name, _ := params["name"].(string)
		kind, _ := params["kind"].(string)
		for i := range m.panes {
			if m.panes[i].paneID == pid {
				m.panes[i].name = name
				m.panes[i].kind = kind
				m.panes[i].status = "idle"
				m.panes[i].ready = true
			}
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "agent.prompt":
		m.promptCalls++
		err := m.promptErr
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil

	case "pane.read":
		pid, _ := params["pane_id"].(string)
		for _, p := range m.panes {
			if p.paneID == pid {
				screen := p.screen
				m.mu.Unlock()
				return map[string]any{"read": map[string]any{"text": screen, "revision": 1}}, nil
			}
		}
		m.mu.Unlock()
		return nil, &HerdrError{Code: "pane_not_found", Message: "pane not found"}

	case "pane.send_keys":
		if ks, ok := params["keys"].([]any); ok {
			parts := make([]string, 0, len(ks))
			for _, k := range ks {
				parts = append(parts, fmt.Sprint(k))
			}
			m.sentKeys = append(m.sentKeys, strings.Join(parts, ","))
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "pane.send_text":
		txt, _ := params["text"].(string)
		m.sentTexts = append(m.sentTexts, txt)
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "pane.send_input":
		txt, _ := params["text"].(string)
		m.sentTexts = append(m.sentTexts, txt)
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	default:
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	}
}

func newStartupTrustWatchdogEnv(t *testing.T, localMock *stwMockHerdr, remotes map[string]*stwMockHerdr) (*Server, *Super, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := defaultState(dir)
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"claude", "codex", "agy"}, conn: localMock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
		customCmd:  map[string]bool{},
	}
	for id, rm := range remotes {
		h.remote[id] = &Machine{ID: id, Name: id, Home: dir, Online: true, Agents: []string{"claude", "codex", "agy"}, conn: rm.conn()}
		h.lastListOK[id] = true
	}
	srv := &Server{
		herdr: h,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  dir,
		bin:  "calico",
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
			gc: workerGCState{
				startedAt:      time.Now().Add(-10 * time.Minute),
				recentCloseTTL: -1,
			},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	srv.sup = sp
	return srv, sp, dir
}

// ---------------------------------------------------------------- Fix 2 tests

func TestTrustClaudeFolderAtomicMergeAndSymlink(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	realDir := filepath.Join(home, "real-project")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(home, "link-project")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	resolvedReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}

	statePath := claudeStateFile(home)
	seed := `{
  "numStartups": 17,
  "installMethod": "global",
  "oauthAccount": { "email": "dev@example.com" },
  "projects": {
    "/other/project": { "allowedTools": ["Read"], "hasTrustDialogAccepted": false },
    "` + filepath.ToSlash(linkDir) + `": { "allowedTools": ["Bash"], "lastCost": 1.25 }
  }
}`
	if err := os.WriteFile(statePath, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := trustClaudeFolder(home, linkDir); err != nil {
		t.Fatalf("trustClaudeFolder first call: %v", err)
	}
	fi1, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi1.Mode().Perm(); perm != 0o600 {
		t.Fatalf("~/.claude.json perm = %o, want 0600", perm)
	}

	var parsed map[string]any
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal ~/.claude.json: %v", err)
	}
	if parsed["numStartups"] != float64(17) || parsed["installMethod"] != "global" {
		t.Fatalf("top-level keys damaged: %s", raw)
	}
	oa, _ := parsed["oauthAccount"].(map[string]any)
	if oa["email"] != "dev@example.com" {
		t.Fatalf("oauthAccount damaged: %s", raw)
	}
	projs, _ := parsed["projects"].(map[string]any)
	otherProj, _ := projs["/other/project"].(map[string]any)
	if otherProj["hasTrustDialogAccepted"] != false {
		t.Fatalf("unrelated project mutated: %s", raw)
	}
	linkProj, _ := projs[linkDir].(map[string]any)
	if linkProj["hasTrustDialogAccepted"] != true || linkProj["lastCost"] != float64(1.25) {
		t.Fatalf("link project not merged cleanly: %s", raw)
	}
	if tools, _ := linkProj["allowedTools"].([]any); len(tools) != 1 || tools[0] != "Bash" {
		t.Fatalf("link project allowedTools damaged: %s", raw)
	}
	realProj, _ := projs[resolvedReal].(map[string]any)
	if realProj["hasTrustDialogAccepted"] != true {
		t.Fatalf("resolved symlink target missing hasTrustDialogAccepted=true: %s", raw)
	}

	// Second call must be a no-op (idempotent, mtime unchanged).
	past := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(statePath, past, past); err != nil {
		t.Fatal(err)
	}
	if err := trustClaudeFolder(home, linkDir); err != nil {
		t.Fatalf("trustClaudeFolder second call: %v", err)
	}
	fi2, _ := os.Stat(statePath)
	if !fi2.ModTime().Equal(past) {
		t.Fatalf("second trustClaudeFolder rewrote unchanged file: mtime=%v want=%v", fi2.ModTime(), past)
	}

	// Fresh home with no existing ~/.claude.json.
	freshHome := t.TempDir()
	freshDir := filepath.Join(freshHome, "repo")
	if err := os.MkdirAll(freshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := trustClaudeFolder(freshHome, freshDir); err != nil {
		t.Fatalf("trustClaudeFolder fresh home: %v", err)
	}
	if fi, err := os.Stat(claudeStateFile(freshHome)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("fresh ~/.claude.json stat=%v err=%v", fi, err)
	}

	// Corrupt JSON must return an error and never clobber the file.
	corruptHome := t.TempDir()
	corruptFile := claudeStateFile(corruptHome)
	if err := os.WriteFile(corruptFile, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := trustClaudeFolder(corruptHome, freshDir); err == nil {
		t.Fatal("expected error for corrupt ~/.claude.json")
	}
	if got, _ := os.ReadFile(corruptFile); string(got) != "{not-json" {
		t.Fatalf("corrupt file was overwritten: %q", got)
	}
}

func TestTrustForStartGatesOnBypassFlagAndSupportsRemote(t *testing.T) {
	t.Parallel()
	localMock := &stwMockHerdr{}
	srv, _, home := newStartupTrustWatchdogEnv(t, localMock, nil)
	workDir := filepath.Join(home, "proj-a")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Safety redline: without --dangerously-skip-permissions (AskPermissions == true),
	// trustForStart MUST NOT write ~/.claude.json or agy settings.json.
	srv.trustForStart(context.Background(), "", "claude", workDir, []string{"--model", "sonnet"})
	if _, err := os.Stat(claudeStateFile(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claude trust file must not be written without bypass flag, err=%v", err)
	}
	srv.trustForStart(context.Background(), "", "agy", workDir, []string{"--model", "default"})
	if _, err := os.Stat(agySettings(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agy trust file must not be written without bypass flag, err=%v", err)
	}

	// With --dangerously-skip-permissions, local claude pre-trust writes ~/.claude.json.
	srv.trustForStart(context.Background(), "", "claude", workDir, []string{"--dangerously-skip-permissions"})
	raw, err := os.ReadFile(claudeStateFile(home))
	if err != nil {
		t.Fatalf("expected ~/.claude.json to be written in bypass mode: %v", err)
	}
	if !strings.Contains(string(raw), `"hasTrustDialogAccepted": true`) {
		t.Fatalf("unexpected ~/.claude.json contents: %s", raw)
	}

	// Remote node trustFolder / trustRemote support for claude + strict bypass gate.
	remoteHome := t.TempDir()
	remoteWorkDir := filepath.Join(remoteHome, "remote-repo")
	if err := os.MkdirAll(remoteWorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	remoteSrv := &Server{home: remoteHome}
	var remoteHits int
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		remoteHits++
		rec := httptest.NewRecorder()
		remoteSrv.trustFolder(rec, req)
		return rec.Result(), nil
	})
	srv.herdr.remote["node1"] = &Machine{
		ID:     "node1",
		Name:   "node1",
		Home:   remoteHome,
		Online: true,
		client: &http.Client{Transport: rt},
	}

	// Ask mode (no bypass flag): zero remote HTTP calls.
	srv.trustForStart(context.Background(), "node1", "claude", remoteWorkDir, []string{"--model", "opus"})
	if remoteHits != 0 {
		t.Fatalf("remote /api/trust called %d times without bypass flag, want 0", remoteHits)
	}
	// Bypass mode: calls remote /api/trust with kind=claude and updates remote ~/.claude.json.
	srv.trustForStart(context.Background(), "node1", "claude", remoteWorkDir, []string{"--dangerously-skip-permissions"})
	if remoteHits != 1 {
		t.Fatalf("remote /api/trust calls = %d, want 1", remoteHits)
	}
	if b, err := os.ReadFile(claudeStateFile(remoteHome)); err != nil || !strings.Contains(string(b), `"hasTrustDialogAccepted": true`) {
		t.Fatalf("remote ~/.claude.json not updated: err=%v body=%s", err, b)
	}

	// trustFolder rejects unsupported kinds.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/trust", bytes.NewBufferString(`{"kind":"codex","dir":"/tmp"}`))
	remoteSrv.trustFolder(rec, req)
	if rec.Code != 400 {
		t.Fatalf("trustFolder unsupported kind status = %d, want 400", rec.Code)
	}
}

const realUnnumberedClaudeTrust = `──────────────────────────────────────────────────────
 Accessing workspace:

 /work/projects/very-long-workspace-
 folder-name

 Quick safety check: Is this a project you created or
 one you trust?

 Claude Code'll be able to read, edit, and execute
 files here.

 Security guide

 ❯ No, exit
   Yes, I trust this folder

 Enter to confirm · Esc to cancel
`

func TestFixStatusRewritesStartingAndUnknownOnScreenAsks(t *testing.T) {
	t.Parallel()
	localMock := &stwMockHerdr{
		panes: []stwMockPane{
			{name: "wk-start", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "starting", screen: realUnnumberedClaudeTrust},
			{name: "wk-unk", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "unknown", screen: realUnnumberedClaudeTrust},
			{name: "wk-idle", paneID: "w3:p1", wsID: "w3", kind: "claude", status: "idle", screen: realUnnumberedClaudeTrust},
			{name: "wk-boot", paneID: "w4:p1", wsID: "w4", kind: "claude", status: "starting", screen: "Claude Code booting...\nLoading workspace..."},
			{name: "wk-shell", paneID: "w5:p1", wsID: "w5", kind: "", status: "unknown", screen: realUnnumberedClaudeTrust},
		},
	}
	srv, _, home := newStartupTrustWatchdogEnv(t, localMock, nil)

	agents, err := srv.herdr.Agents(context.Background())
	if err != nil {
		t.Fatalf("Agents: %v", err)
	}
	got := map[string]string{}
	for _, a := range agents {
		if a.Name != nil {
			got[*a.Name] = a.AgentStatus
		}
	}
	for _, name := range []string{"wk-start", "wk-unk", "wk-idle"} {
		if got[name] != "blocked" {
			t.Errorf("%s status = %q, want blocked", name, got[name])
		}
	}
	if got["wk-boot"] != "starting" {
		t.Errorf("wk-boot without dialog status = %q, want starting", got["wk-boot"])
	}
	if got["wk-shell"] != "unknown" {
		t.Errorf("wk-shell with empty kind status = %q, want unknown", got["wk-shell"])
	}

	// Verify startCustomCommandAgentWithPrompt exits immediately on "starting" + dialog
	// instead of waiting 60s.
	customMock := &stwMockHerdr{
		onCreateWS: func(m *stwMockHerdr, wsID, paneID, label string) {
			m.mu.Lock()
			for i := range m.panes {
				if m.panes[i].paneID == paneID {
					m.panes[i].kind = "claude"
					m.panes[i].status = "starting"
					m.panes[i].screen = realUnnumberedClaudeTrust
				}
			}
			m.mu.Unlock()
		},
	}
	srv2, _, _ := newStartupTrustWatchdogEnv(t, customMock, nil)
	ov := EngineLaunchOverride{Command: "/bin/sh", DetectAs: "claude"}
	start := time.Now()
	pID, wID, err := srv2.startCustomCommandAgentWithPrompt(context.Background(), "", "claude-custom", ov, "wk-early", home, "wk-early", nil, "")
	elapsed := time.Since(start)
	var he *HerdrError
	if !errors.As(err, &he) || he.Code != "agent_not_ready" {
		t.Fatalf("startCustomCommandAgentWithPrompt err = %v, want agent_not_ready", err)
	}
	if pID == "" || wID == "" {
		t.Fatalf("expected non-empty pane/ws, got pane=%q ws=%q", pID, wID)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected early exit on starting dialog, took %v", elapsed)
	}
}

func TestUnnumberedNoExitYesTrustRegressionAndAskRedline(t *testing.T) {
	t.Parallel()
	// 1. Wrapped path + unnumbered No, exit / Yes, I trust this folder parsing.
	if !screenAsks(realUnnumberedClaudeTrust) {
		t.Fatal("real unnumbered Claude trust dialog not detected by screenAsks")
	}
	ap := parseApproval(realUnnumberedClaudeTrust)
	if len(ap.Choices) != 2 || ap.Choices[0].Label != "No, exit" || !ap.Choices[0].Current ||
		ap.Choices[1].Label != "Yes, I trust this folder" || strings.Join(ap.Choices[1].Keys, ",") != "down,enter" {
		t.Fatalf("unexpected parsed choices: %+v", ap.Choices)
	}
	if !trustDialogFor(realUnnumberedClaudeTrust, "/work/projects/very-long-workspace-folder-name", "~/projects/very-long-workspace-folder-name") {
		t.Fatal("trustDialogFor failed to match line-wrapped path")
	}
	if trustDialogFor(realUnnumberedClaudeTrust, "/work/projects/very-long-workspace-folder-name-other", "") {
		t.Fatal("trustDialogFor falsely matched prefix-similar path")
	}
	if trustDialogFor(realUnnumberedClaudeTrust, "/work/projects/unrelated", "") {
		t.Fatal("trustDialogFor falsely matched unrelated path")
	}

	// 2. Symlink target with a different basename.
	tmp := t.TempDir()
	realDir := filepath.Join(tmp, "actual-target-dir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(tmp, "alias-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	resolvedReal, _ := filepath.EvalSymlinks(realDir)
	symlinkScreen := fmt.Sprintf(" Accessing workspace:\n\n %s\n\n Quick safety check: Is this a project you trust?\n\n ❯ No, exit\n   Yes, I trust this folder\n\n Enter to confirm · Esc to cancel\n", resolvedReal)
	if !trustDialogFor(symlinkScreen, linkDir, "") {
		t.Fatalf("trustDialogFor failed to match symlink %s -> %s", linkDir, resolvedReal)
	}

	// 3. Safety redline: AskPermissions == true MUST refuse to answer non-router dirs (zero keys).
	mock := &stwMockHerdr{
		panes: []stwMockPane{
			{paneID: "w1:p1", wsID: "w1", kind: "claude", status: "blocked", screen: symlinkScreen},
			{paneID: "w2:p1", wsID: "w2", kind: "claude", status: "blocked", screen: symlinkScreen},
		},
	}
	_, sp, _ := newStartupTrustWatchdogEnv(t, mock, nil)
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = true
	sp.mu.Unlock()

	if sp.answerTrust(context.Background(), "w1:p1", linkDir) {
		t.Fatal("answerTrust MUST return false for worker dir when AskPermissions == true")
	}
	mock.mu.Lock()
	if len(mock.sentKeys) != 0 || len(mock.sentTexts) != 0 {
		mock.mu.Unlock()
		t.Fatalf("AskPermissions == true sent keys/texts: keys=%v texts=%v", mock.sentKeys, mock.sentTexts)
	}
	mock.mu.Unlock()

	// 4. Bypass mode: answerTrust MUST select "Yes, I trust this folder" via "down", then "enter", NOT "No, exit"!
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.mu.Unlock()
	if !sp.answerTrust(context.Background(), "w1:p1", linkDir) {
		t.Fatal("answerTrust should answer folder trust dialog in bypass mode")
	}
	mock.mu.Lock()
	if !slices.Equal(mock.sentKeys, []string{"down", "enter"}) {
		mock.mu.Unlock()
		t.Fatalf("bypass answerTrust sent keys = %v, want down, then enter", mock.sentKeys)
	}
	mock.mu.Unlock()

	// 5. Quoted trust dialog above an idle prompt (screenAsks == false) MUST NOT send keys even in bypass mode.
	quotedTrust := symlinkScreen + "\n────────────────────────────────────────\n❯ \n────────────────────────────────────────\n? for shortcuts\n"
	mock.mu.Lock()
	mock.panes[1].screen = quotedTrust
	mock.sentKeys = nil
	mock.mu.Unlock()
	if sp.answerTrust(context.Background(), "w2:p1", linkDir) {
		t.Fatal("answerTrust must not fire when screenAsks is false (quoted dialog)")
	}
	mock.mu.Lock()
	if len(mock.sentKeys) != 0 {
		mock.mu.Unlock()
		t.Fatalf("quoted trust dialog sent keys = %v, want none", mock.sentKeys)
	}
	mock.mu.Unlock()

	// 6. Router's own directory in AskPermissions == true mode is still allowed when screenAsks == true.
	routerCwd := sp.routerDir()
	if err := os.MkdirAll(routerCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	routerTrustScreen := fmt.Sprintf(" Accessing workspace:\n\n %s\n\n Quick safety check: Is this a project you trust?\n\n ❯ No, exit\n   Yes, I trust this folder\n\n Enter to confirm · Esc to cancel\n", routerCwd)
	mock.mu.Lock()
	mock.panes = append(mock.panes, stwMockPane{paneID: "w3:p1", wsID: "w3", kind: "claude", status: "blocked", screen: routerTrustScreen})
	mock.sentKeys = nil
	mock.mu.Unlock()
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = true
	sp.mu.Unlock()
	if !sp.answerTrust(context.Background(), "w3:p1", routerCwd) {
		t.Fatal("answerTrust should still trust routerDir() even when AskPermissions == true")
	}
	mock.mu.Lock()
	if !slices.Equal(mock.sentKeys, []string{"down", "enter"}) {
		mock.mu.Unlock()
		t.Fatalf("routerDir answerTrust sent keys = %v, want down, then enter", mock.sentKeys)
	}
	mock.mu.Unlock()
}

// ------------------------------------------------------------ Fix 1 & 4 tests

func TestSpawnBindsPaneImmediatelyAndRetainsFailedCloseWS(t *testing.T) {
	t.Parallel()
	startEntered := make(chan struct{})
	releaseStart := make(chan struct{})
	remoteMock := &stwMockHerdr{
		onAgentStart: func(ctx context.Context, m *stwMockHerdr, params map[string]any) (any, error) {
			close(startEntered)
			select {
			case <-releaseStart:
				pid, _ := params["pane_id"].(string)
				name, _ := params["name"].(string)
				kind, _ := params["kind"].(string)
				m.mu.Lock()
				for i := range m.panes {
					if m.panes[i].paneID == pid {
						m.panes[i].name = name
						m.panes[i].kind = kind
						m.panes[i].status = "idle"
						m.panes[i].ready = true
					}
				}
				m.mu.Unlock()
				return map[string]any{"ok": true}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	localMock := &stwMockHerdr{}
	srv, sp, dir := newStartupTrustWatchdogEnv(t, localMock, map[string]*stwMockHerdr{"box": remoteMock})
	workDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	w, started, err := sp.Spawn("claude", workDir, "inspect startup", mainThread, "wk-bind", "", routerName, "box", "", "", false, "")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	startedCh := make(chan error, 1)
	go func() { startedCh <- <-started }()

	select {
	case <-startEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agent.start to begin")
	}

	// While still in "starting" (agent.start blocked), PaneID, WorkspaceID, herdr.Name,
	// and persisted herd.db state MUST already be populated!
	sp.mu.Lock()
	gotPane, gotWS, gotStatus := w.PaneID, w.WorkspaceID, w.Status
	gotHist := append([]string(nil), w.WorkspaceHistory...)
	sp.mu.Unlock()
	if gotStatus != "starting" {
		t.Fatalf("status while agent.start blocked = %q, want starting", gotStatus)
	}
	if gotPane != "ws-1:p1@box" || gotWS != "ws-1@box" || !slices.Contains(gotHist, "ws-1@box") {
		t.Fatalf("early bind missing: pane=%q ws=%q hist=%v", gotPane, gotWS, gotHist)
	}
	if nm := srv.herdr.Name(gotPane); nm != "wk-bind" {
		t.Fatalf("herdr.Name(%q) = %q, want wk-bind", gotPane, nm)
	}
	persisted, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if pw := persisted.Workers["wk-bind"]; pw == nil || pw.PaneID != gotPane || pw.WorkspaceID != gotWS {
		t.Fatalf("herd.db did not persist early bind: %+v", pw)
	}

	close(releaseStart)
	select {
	case serr := <-startedCh:
		if serr != nil {
			t.Fatalf("spawn finished with error: %v", serr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for spawn to finish")
	}

	// Normal failure branch: if workspace.close fails on startup error, retain PaneID/WorkspaceID
	// so a follow-up stop does not lose the leaked workspace.
	failMock := &stwMockHerdr{
		closeErr: map[string]error{"ws-1": &HerdrError{Code: "close_busy", Message: "busy"}},
		onAgentStart: func(ctx context.Context, m *stwMockHerdr, params map[string]any) (any, error) {
			return nil, errors.New("launch crashed")
		},
	}
	_, sp2, dir2 := newStartupTrustWatchdogEnv(t, &stwMockHerdr{}, map[string]*stwMockHerdr{"box": failMock})
	w2, started2, err := sp2.Spawn("claude", dir2, "fail launch", mainThread, "wk-fail-retain", "", routerName, "box", "", "", false, "")
	if err != nil {
		t.Fatalf("Spawn fail-retain: %v", err)
	}
	started2Ch := make(chan error, 1)
	go func() { started2Ch <- <-started2 }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		sp2.mu.Lock()
		done := w2.Ended
		sp2.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for failed spawn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-started2Ch:
	default:
	}
	sp2.mu.Lock()
	if w2.Status != "failed" || !w2.Ended || w2.WorkspaceID != "ws-1@box" || w2.PaneID != "ws-1:p1@box" {
		sp2.mu.Unlock()
		t.Fatalf("failed spawn with failed close lost pane/ws: %+v", w2)
	}
	sp2.mu.Unlock()

	// startBridgeAgent also calls Remember + onCreated right after CreateWorkspace.
	bridgeMock := &stwMockHerdr{}
	srv3, _, dir3 := newStartupTrustWatchdogEnv(t, bridgeMock, nil)
	var cbPane, cbWS, rememberedInCB string
	bctx, bcancel := context.WithCancel(context.Background())
	bctx = withWorkspaceCreatedCallback(bctx, func(pID, wID string) {
		cbPane, cbWS = pID, wID
		rememberedInCB = srv3.herdr.Name(pID)
		bcancel() // exit immediately after CreateWorkspace without waiting 45s
	})
	_, _, _ = srv3.startBridgeAgent(bctx, "", "cursor", "wk-bridge", dir3, "wk-bridge", nil)
	if cbPane != "ws-1:p1" || cbWS != "ws-1" || rememberedInCB != "wk-bridge" {
		t.Fatalf("startBridgeAgent early bind failed: pane=%q ws=%q remembered=%q", cbPane, cbWS, rememberedInCB)
	}
}

func TestStopDuringStartingCancelsSpawnAndFallbackProtectsOthers(t *testing.T) {
	t.Parallel()
	// Subtest A: stop while agent.start is in-flight cancels spawnCtx and closes workspace.
	startEntered := make(chan struct{})
	startCancelled := make(chan struct{})
	remoteMock := &stwMockHerdr{
		onAgentStart: func(ctx context.Context, m *stwMockHerdr, params map[string]any) (any, error) {
			close(startEntered)
			<-ctx.Done()
			close(startCancelled)
			return nil, ctx.Err()
		},
	}
	srv, sp, dir := newStartupTrustWatchdogEnv(t, &stwMockHerdr{}, map[string]*stwMockHerdr{"box": remoteMock})
	_, started, err := sp.Spawn("claude", dir, "cancel me", mainThread, "wk-cancel", "", routerName, "box", "", "", false, "")
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	startedCh := make(chan error, 1)
	go func() { startedCh <- <-started }()
	select {
	case <-startEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agent.start")
	}

	code, body := srv.stopWorker(context.Background(), "wk-cancel", true)
	if code != 200 {
		t.Fatalf("stopWorker code=%d body=%v", code, body)
	}
	select {
	case <-startCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("stopWorker did not cancel in-flight spawn goroutine")
	}
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("spawn goroutine did not exit after cancel")
	}
	remoteMock.mu.Lock()
	closed := append([]string(nil), remoteMock.closedWS...)
	remoteMock.mu.Unlock()
	if !slices.Contains(closed, "ws-1") {
		t.Fatalf("expected ws-1 to be closed on stop, got closed=%v", closed)
	}

	// Subtest A2: race where CreateWorkspace completes AFTER stop already set w.Stopped = true.
	// The onCreated callback must immediately close the newly created workspace.
	createEntered := make(chan struct{})
	releaseCreate := make(chan struct{})
	raceMock := &stwMockHerdr{
		onCreateWS: func(m *stwMockHerdr, wsID, paneID, label string) {
			close(createEntered)
			<-releaseCreate
		},
	}
	srvA2, spA2, dirA2 := newStartupTrustWatchdogEnv(t, &stwMockHerdr{}, map[string]*stwMockHerdr{"box": raceMock})
	_, startedA2, err := spA2.Spawn("claude", dirA2, "stop during create", mainThread, "wk-race-stop", "", routerName, "box", "", "", false, "")
	if err != nil {
		t.Fatalf("Spawn race-stop: %v", err)
	}
	startedA2Ch := make(chan error, 1)
	go func() { startedA2Ch <- <-startedA2 }()
	select {
	case <-createEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for workspace.create")
	}
	// Mark stopped before CreateWorkspace returns to SpawnWithTopic's onCreated callback.
	spA2.mu.Lock()
	if cur := spA2.st.Workers["wk-race-stop"]; cur != nil {
		cur.Stopped = true
		cur.Ended = true
		cur.Status = "gone"
	}
	spA2.mu.Unlock()
	close(releaseCreate)
	select {
	case <-startedA2Ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for race-stop spawn goroutine to exit")
	}
	_ = srvA2
	raceMock.mu.Lock()
	raceClosed := append([]string(nil), raceMock.closedWS...)
	raceMock.mu.Unlock()
	if !slices.Contains(raceClosed, "ws-1") {
		t.Fatalf("onCreated failed to close workspace when w.Stopped was already true: closed=%v", raceClosed)
	}

	// Subtest B: stop fallback closes orphan workspace matching ws.Label == wk.Name && machine match
	// when PaneID/WorkspaceID are empty, while NEVER closing other machines or other active workers' workspaces.
	localMock := &stwMockHerdr{
		panes: []stwMockPane{
			{paneID: "w-orphan:p1", wsID: "w-orphan", wsLabel: "wk-orphan", kind: "claude", status: "starting"},
			{paneID: "w-other:p1", wsID: "w-other", wsLabel: "wk-other", name: "wk-other", kind: "claude", status: "working"},
			{paneID: "w-shared:p1", wsID: "w-shared", wsLabel: "wk-orphan", name: "wk-owner", kind: "claude", status: "working"},
		},
	}
	otherMachineMock := &stwMockHerdr{
		panes: []stwMockPane{
			{paneID: "w-remote:p1", wsID: "w-remote", wsLabel: "wk-orphan", kind: "claude", status: "starting"},
		},
	}
	srvB, spB, _ := newStartupTrustWatchdogEnv(t, localMock, map[string]*stwMockHerdr{"mac": otherMachineMock})
	spB.mu.Lock()
	spB.st.Workers["wk-orphan"] = &Worker{
		Name:      "wk-orphan",
		Kind:      "claude",
		Machine:   "",
		Thread:    mainThread,
		Status:    "starting",
		CreatedAt: time.Now().Add(-2 * time.Minute),
	}
	spB.st.Workers["wk-other"] = &Worker{
		Name:        "wk-other",
		Kind:        "claude",
		Machine:     "",
		Thread:      mainThread,
		Status:      "working",
		PaneID:      "w-other:p1",
		WorkspaceID: "w-other",
		CreatedAt:   time.Now().Add(-2 * time.Minute),
	}
	spB.st.Workers["wk-owner"] = &Worker{
		Name:        "wk-owner",
		Kind:        "claude",
		Machine:     "",
		Thread:      mainThread,
		Status:      "working",
		PaneID:      "w-shared:p1",
		WorkspaceID: "w-shared",
		CreatedAt:   time.Now().Add(-2 * time.Minute),
	}
	spB.mu.Unlock()

	codeB, bodyB := srvB.stopWorker(context.Background(), "wk-orphan", true)
	if codeB != 200 {
		t.Fatalf("stopWorker orphan code=%d body=%v", codeB, bodyB)
	}
	localMock.mu.Lock()
	localClosed := append([]string(nil), localMock.closedWS...)
	localMock.mu.Unlock()
	otherMachineMock.mu.Lock()
	remoteClosed := append([]string(nil), otherMachineMock.closedWS...)
	otherMachineMock.mu.Unlock()

	if !slices.Equal(localClosed, []string{"w-orphan"}) {
		t.Fatalf("local closed workspaces = %v, want only [w-orphan] (must not kill others)", localClosed)
	}
	if len(remoteClosed) != 0 {
		t.Fatalf("remote workspaces were closed across machine boundary: %v", remoteClosed)
	}
}

// ---------------------------------------------------------------- Fix 3 tests

func TestRecoverStartingWorkersOnRestart(t *testing.T) {
	t.Parallel()
	authScreen := "Select login method:\n\n ❯ 1. Claude account with subscription\n   2. Anthropic Console account\n\nEnter to confirm"
	localMock := &stwMockHerdr{
		panes: []stwMockPane{
			// 1. Unnamed pane surviving in workspace labeled "wk-dialog" sitting on unnumbered trust dialog.
			{paneID: "w1:p1", wsID: "w1", wsLabel: "wk-dialog", kind: "claude", status: "starting", screen: realUnnumberedClaudeTrust, omitAgent: true},
			// 2. Pane with bound PaneID stuck on auth wall.
			{paneID: "w2:p1", wsID: "w2", wsLabel: "wk-auth", kind: "claude", status: "starting", screen: authScreen},
			// 3. Pane already working after restart.
			{paneID: "w3:p1", wsID: "w3", wsLabel: "wk-live", kind: "claude", status: "working", screen: "Working on tests… (esc to interrupt)"},
		},
	}
	offlineRemote := &stwMockHerdr{offline: true}
	srv, sp, _ := newStartupTrustWatchdogEnv(t, localMock, map[string]*stwMockHerdr{"mac": offlineRemote})

	sp.mu.Lock()
	sp.st.Settings.AskPermissions = true // verify recovery respects AskPermissions redline (zero keys!)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	sp.st.Workers["wk-dialog"] = &Worker{
		Name: "wk-dialog", Kind: "claude", Cwd: "/work/projects/very-long-workspace-folder-name",
		Thread: mainThread, Status: "starting", CreatedAt: now.Add(-40 * time.Second),
	}
	sp.st.Workers["wk-auth"] = &Worker{
		Name: "wk-auth", Kind: "claude", Cwd: "/work/auth",
		PaneID: "w2:p1", WorkspaceID: "w2",
		Thread: mainThread, Status: "starting", CreatedAt: now.Add(-40 * time.Second),
	}
	sp.st.Workers["wk-live"] = &Worker{
		Name: "wk-live", Kind: "claude", Cwd: "/work/live",
		Thread: mainThread, Status: "starting", CreatedAt: now.Add(-40 * time.Second),
	}
	sp.st.Workers["wk-gone"] = &Worker{
		Name: "wk-gone", Kind: "claude", Cwd: "/work/gone",
		Thread: mainThread, Status: "starting", CreatedAt: now.Add(-40 * time.Second),
	}
	sp.st.Workers["wk-remote"] = &Worker{
		Name: "wk-remote", Kind: "claude", Machine: "mac", Cwd: "/work/remote",
		Thread: mainThread, Status: "starting", CreatedAt: now.Add(-40 * time.Second),
	}
	sp.mu.Unlock()

	// First recovery pass arms auth-wall re-scan confirmation for wk-auth
	// without killing on a single sample, while converging the other workers.
	sp.recoverStartingWorkers(context.Background())

	sp.mu.Lock()
	wAuthFirst := sp.st.Workers["wk-auth"]
	firstPending := sp.startingRecoveryPending
	sp.mu.Unlock()
	if wAuthFirst.Ended || wAuthFirst.Status != "starting" || !firstPending {
		t.Fatalf("wk-auth must await re-scan confirmation on first recovery pass: w=%+v pending=%v", wAuthFirst, firstPending)
	}

	// Second pass after confirm window confirms persistent auth wall on wk-auth.
	now = now.Add(3 * time.Second)
	sp.recoverStartingWorkers(context.Background())

	sp.mu.Lock()
	wDialog := sp.st.Workers["wk-dialog"]
	wAuth := sp.st.Workers["wk-auth"]
	wLive := sp.st.Workers["wk-live"]
	wGone := sp.st.Workers["wk-gone"]
	wRemote := sp.st.Workers["wk-remote"]
	pending := sp.startingRecoveryPending
	var triggers []string
	for _, tr := range sp.st.Triggers {
		triggers = append(triggers, tr.From+":"+tr.Text)
	}
	sp.mu.Unlock()

	// 1. Dialog worker bound, renamed, remembered, escalated to blocked, zero keys sent.
	if wDialog.Status != "blocked" || wDialog.PaneID != "w1:p1" || wDialog.WorkspaceID != "w1" {
		t.Fatalf("wk-dialog after recovery = %+v", wDialog)
	}
	if srv.herdr.Name("w1:p1") != "wk-dialog" {
		t.Fatalf("herdr did not remember recovered pane w1:p1")
	}
	localMock.mu.Lock()
	sentKeys := append([]string(nil), localMock.sentKeys...)
	renamed := append([][2]string(nil), localMock.renamed...)
	closedWS := append([]string(nil), localMock.closedWS...)
	localMock.mu.Unlock()
	if len(sentKeys) != 0 {
		t.Fatalf("AskPermissions=true recovery sent keys: %v", sentKeys)
	}
	if !slices.Contains(renamed, [2]string{"w1:p1", "wk-dialog"}) {
		t.Fatalf("expected agent.rename for w1:p1, got %v", renamed)
	}

	// 2. Auth wall worker failed & closed.
	if !wAuth.Ended || !wAuth.StartupFailed || wAuth.Status != "error" {
		t.Fatalf("wk-auth after recovery = %+v", wAuth)
	}
	if !slices.Contains(closedWS, "w2") {
		t.Fatalf("expected auth-wall workspace w2 closed, got %v", closedWS)
	}

	// 3. Live worker adopted cleanly as working.
	if wLive.Status != "working" || wLive.PaneID != "w3:p1" || wLive.WorkspaceID != "w3" {
		t.Fatalf("wk-live after recovery = %+v", wLive)
	}

	// 4. Vanished worker converged to failed/StartupFailed=true and notified Router.
	if wGone.Status != "failed" || !wGone.Ended || !wGone.StartupFailed {
		t.Fatalf("wk-gone after recovery = %+v", wGone)
	}
	foundGoneNotif, foundDialogNotif := false, false
	for _, s := range triggers {
		if strings.HasPrefix(s, "wk-gone:") && strings.Contains(s, "failed to start") {
			foundGoneNotif = true
		}
		if strings.HasPrefix(s, "wk-dialog:") && strings.Contains(s, "BLOCKED") {
			foundDialogNotif = true
		}
	}
	if !foundGoneNotif {
		t.Fatalf("missing Router notification for vanished worker wk-gone: %v", triggers)
	}
	if !foundDialogNotif {
		t.Fatalf("missing Router notification for blocked worker wk-dialog: %v", triggers)
	}

	// 5. Offline remote worker must NOT be falsely failed; pending flag stays armed.
	if wRemote.Ended || wRemote.Status != "starting" || !pending {
		t.Fatalf("offline remote worker = %+v, pending = %v", wRemote, pending)
	}
}

func TestStartupWatchdogSoftAndHardThresholds(t *testing.T) {
	t.Parallel()
	unknownDialog := " Custom workspace setup\n\n Select default profile:\n\n ❯ Minimal profile\n   Full profile\n\n Enter to confirm · Esc to cancel\n"
	bootScreen := "Launching agent runtime...\nWaiting for transport handshake...\n"
	authScreen := "Select login method:\n\n ❯ 1. Claude account with subscription\n   2. Anthropic Console account\n\nEnter to confirm"

	localMock := &stwMockHerdr{
		panes: []stwMockPane{
			{paneID: "w1:p1", wsID: "w1", wsLabel: "wk-unknown-dlg", kind: "claude", status: "starting", screen: unknownDialog},
			{paneID: "w2:p1", wsID: "w2", wsLabel: "wk-stuck-boot", kind: "", status: "unknown", screen: bootScreen, omitAgent: true},
			{paneID: "w3:p1", wsID: "w3", wsLabel: "wk-auth-soft", kind: "claude", status: "starting", screen: authScreen},
		},
	}
	_, sp, _ := newStartupTrustWatchdogEnv(t, localMock, nil)

	baseNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false // bypass mode: unknown dialogs MUST STILL NOT receive keys!
	sp.workerStartupSoftTimeout = 60 * time.Second
	sp.workerStartupHardTimeout = 3 * time.Minute
	sp.st.Workers["wk-unknown-dlg"] = &Worker{
		Name: "wk-unknown-dlg", Kind: "claude", Cwd: "/work/a",
		PaneID: "w1:p1", WorkspaceID: "w1",
		Thread: mainThread, Status: "starting", CreatedAt: baseNow,
	}
	sp.st.Workers["wk-stuck-boot"] = &Worker{
		Name: "wk-stuck-boot", Kind: "claude", Cwd: "/work/b",
		PaneID: "w2:p1", WorkspaceID: "w2",
		Thread: mainThread, Status: "starting", CreatedAt: baseNow,
	}
	sp.st.Workers["wk-auth-soft"] = &Worker{
		Name: "wk-auth-soft", Kind: "claude", Cwd: "/work/d",
		PaneID: "w3:p1", WorkspaceID: "w3",
		Thread: mainThread, Status: "starting", CreatedAt: baseNow,
	}
	sp.st.Workers["wk-vanished"] = &Worker{
		Name: "wk-vanished", Kind: "claude", Cwd: "/work/c",
		Thread: mainThread, Status: "starting", CreatedAt: baseNow,
	}
	sp.mu.Unlock()

	live := map[string]liveAgent{
		"wk-unknown-dlg": {Name: "wk-unknown-dlg", Pane: "w1:p1", Kind: "claude", Status: "starting"},
		"wk-auth-soft":   {Name: "wk-auth-soft", Pane: "w3:p1", Kind: "claude", Status: "starting"},
	}

	// 1. At +30s (< 60s soft threshold): nothing triggers yet.
	sp.watchdogAt(context.Background(), live, true, false, baseNow.Add(30*time.Second))
	sp.mu.Lock()
	if sp.st.Workers["wk-unknown-dlg"].Status != "starting" ||
		sp.st.Workers["wk-stuck-boot"].Status != "starting" ||
		sp.st.Workers["wk-vanished"].Status != "starting" ||
		len(sp.st.Triggers) != 0 {
		sp.mu.Unlock()
		t.Fatalf("watchdog fired before soft threshold: triggers=%d", len(sp.st.Triggers))
	}
	sp.mu.Unlock()

	// 2. At +75s (>= 60s soft, < 3m hard):
	//    - wk-unknown-dlg → blocked + Router notified + ZERO keys sent!
	//    - wk-stuck-boot → deduplicated startup watchdog warning with screen tail!
	//    - wk-vanished → no live pane past soft threshold → failed + StartupFailed=true + Router notified!
	sp.watchdogAt(context.Background(), live, true, false, baseNow.Add(75*time.Second))
	// Run a second time at +90s to verify soft warning dedup!
	sp.watchdogAt(context.Background(), live, true, false, baseNow.Add(90*time.Second))

	sp.mu.Lock()
	wDlg := sp.st.Workers["wk-unknown-dlg"]
	wBoot := sp.st.Workers["wk-stuck-boot"]
	wAuthSoft := sp.st.Workers["wk-auth-soft"]
	wVanished := sp.st.Workers["wk-vanished"]
	var dlgBlockedNotifs, bootWarnNotifs, vanishedFailNotifs int
	var bootWarnText string
	for _, tr := range sp.st.Triggers {
		switch {
		case tr.From == "wk-unknown-dlg" && strings.Contains(tr.Text, "BLOCKED"):
			dlgBlockedNotifs++
		case tr.From == "watchdog" && strings.Contains(tr.Text, "wk-stuck-boot") && strings.Contains(tr.Text, "starting"):
			bootWarnNotifs++
			bootWarnText = tr.Text
		case tr.From == "wk-vanished" && strings.Contains(tr.Text, "failed to start"):
			vanishedFailNotifs++
		}
	}
	sp.mu.Unlock()

	if wDlg.Status != "blocked" || dlgBlockedNotifs != 1 {
		t.Fatalf("wk-unknown-dlg status=%q notifs=%d, want blocked/1", wDlg.Status, dlgBlockedNotifs)
	}
	localMock.mu.Lock()
	if len(localMock.sentKeys) != 0 || len(localMock.sentTexts) != 0 {
		localMock.mu.Unlock()
		t.Fatalf("unknown dialog MUST NEVER receive auto keys in bypass mode: keys=%v texts=%v", localMock.sentKeys, localMock.sentTexts)
	}
	localMock.mu.Unlock()

	if wBoot.Status != "starting" || bootWarnNotifs != 1 {
		t.Fatalf("wk-stuck-boot status=%q warnNotifs=%d, want starting/1 (deduped)", wBoot.Status, bootWarnNotifs)
	}
	if !strings.Contains(bootWarnText, "Waiting for transport handshake") {
		t.Fatalf("startup watchdog warning missing screen tail: %q", bootWarnText)
	}
	if wVanished.Status != "failed" || !wVanished.Ended || !wVanished.StartupFailed || vanishedFailNotifs != 1 {
		t.Fatalf("wk-vanished status=%q ended=%v startupFailed=%v notifs=%d", wVanished.Status, wVanished.Ended, wVanished.StartupFailed, vanishedFailNotifs)
	}
	if wAuthSoft.Status != "error" || !wAuthSoft.Ended || !wAuthSoft.StartupFailed {
		t.Fatalf("wk-auth-soft should fail on auth wall past soft threshold: %+v", wAuthSoft)
	}
	localMock.mu.Lock()
	if !slices.Contains(localMock.closedWS, "w3") {
		localMock.mu.Unlock()
		t.Fatalf("expected w3 closed on auth wall, got closed=%v", localMock.closedWS)
	}
	localMock.mu.Unlock()

	// 3. At +3m5s (>= 3m hard threshold): wk-stuck-boot has no active agent -> converges to failed & closes workspace!
	sp.watchdogAt(context.Background(), live, true, false, baseNow.Add(3*time.Minute+5*time.Second))
	sp.mu.Lock()
	wBootAfter := sp.st.Workers["wk-stuck-boot"]
	hardFailNotifs := 0
	for _, tr := range sp.st.Triggers {
		if tr.From == "wk-stuck-boot" && strings.Contains(tr.Text, "failed to start") {
			hardFailNotifs++
		}
	}
	sp.mu.Unlock()
	if wBootAfter.Status != "failed" || !wBootAfter.Ended || !wBootAfter.StartupFailed || hardFailNotifs != 1 {
		t.Fatalf("wk-stuck-boot hard timeout: status=%q ended=%v startupFailed=%v notifs=%d", wBootAfter.Status, wBootAfter.Ended, wBootAfter.StartupFailed, hardFailNotifs)
	}
	localMock.mu.Lock()
	if !slices.Contains(localMock.closedWS, "w2") {
		localMock.mu.Unlock()
		t.Fatalf("expected w2 closed on hard startup timeout, got closed=%v", localMock.closedWS)
	}
	localMock.mu.Unlock()
}

func TestReconcileMissingStartingWorkerConvergesOnTick(t *testing.T) {
	t.Parallel()
	localMock := &stwMockHerdr{}
	_, sp, _ := newStartupTrustWatchdogEnv(t, localMock, nil)
	baseNow := time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return baseNow.Add(90 * time.Second) }

	sp.mu.Lock()
	sp.st.Settings.Paused = true // even when paused, reconcileMissingWorkerLocked + Phase 3 cleans vanished starting workers
	sp.workerStartupSoftTimeout = 60 * time.Second
	sp.st.Workers["wk-missing-tick"] = &Worker{
		Name: "wk-missing-tick", Kind: "claude", Cwd: "/work/m",
		Thread: mainThread, Status: "starting", CreatedAt: baseNow,
	}
	sp.mu.Unlock()

	sp.tick(context.Background())

	sp.mu.Lock()
	w := sp.st.Workers["wk-missing-tick"]
	sp.mu.Unlock()
	if w.Status != "failed" || !w.Ended || !w.StartupFailed {
		t.Fatalf("missing starting worker past soft threshold should converge to failed on tick: %+v", w)
	}
}

func TestRunRouterNudgeFallsBackToPromptPaneDirectOnBlockedIdleScreen(t *testing.T) {
	t.Parallel()

	t.Run("idle_screen_falls_back_to_direct_dispatch", func(t *testing.T) {
		t.Parallel()
		mock := &stwMockHerdr{
			panes: []stwMockPane{{
				name:   routerName,
				paneID: "w1:p1",
				wsID:   "w1",
				kind:   "agy-acp",
				status: "working",
				screen: "已完成排查：\n* 耗时 (12s)\n❯ \n",
			}},
			promptErr: &HerdrError{Code: "agent_not_ready", Message: "pane busy"},
		}
		_, sp, _ := newStartupTrustWatchdogEnv(t, mock, nil)
		attempt := &liveAgent{Pane: "w1:p1", Kind: "agy-acp", Status: "working"}
		sp.mu.Lock()
		sp.routerNudgeInFlight = attempt
		sp.hubDeliveries++
		sp.mu.Unlock()

		if err := sp.runRouterNudge(context.Background(), attempt, 12, false, false); err != nil {
			t.Fatalf("runRouterNudge returned unexpected error on idle screen: %v", err)
		}

		mock.mu.Lock()
		promptCalls := mock.promptCalls
		sentTexts := append([]string(nil), mock.sentTexts...)
		sentKeys := append([]string(nil), mock.sentKeys...)
		mock.mu.Unlock()

		if promptCalls != 1 {
			t.Fatalf("agent.prompt calls = %d, want 1", promptCalls)
		}
		if len(sentTexts) != 1 || !strings.Contains(sentTexts[0], routerRetryMark) {
			t.Fatalf("expected direct bracketed paste containing %q, got %v", routerRetryMark, sentTexts)
		}
		if !slices.Contains(sentKeys, "enter") {
			t.Fatalf("expected direct dispatch enter key, got %v", sentKeys)
		}
		sp.mu.Lock()
		nudged := sp.routerNudged
		inFlight := sp.routerNudgeInFlight
		sp.mu.Unlock()
		if !nudged || inFlight != nil {
			t.Fatalf("routerNudged=%v routerNudgeInFlight=%v, want true/nil", nudged, inFlight)
		}
	})

	t.Run("actively_working_screen_does_not_fall_back", func(t *testing.T) {
		t.Parallel()
		mock := &stwMockHerdr{
			panes: []stwMockPane{{
				name:   routerName,
				paneID: "w1:p1",
				wsID:   "w1",
				kind:   "agy-acp",
				status: "working",
				screen: "✻ Thinking… (12s · esc to interrupt)\n❯ \n",
			}},
			promptErr: &HerdrError{Code: "agent_not_ready", Message: "pane busy"},
		}
		_, sp, _ := newStartupTrustWatchdogEnv(t, mock, nil)
		attempt := &liveAgent{Pane: "w1:p1", Kind: "agy-acp", Status: "working"}
		sp.mu.Lock()
		sp.routerNudgeInFlight = attempt
		sp.hubDeliveries++
		sp.mu.Unlock()

		err := sp.runRouterNudge(context.Background(), attempt, 12, false, false)
		if !isAgentBlockedWorkingErr(err) {
			t.Fatalf("runRouterNudge err = %v, want agent_blocked working error", err)
		}

		mock.mu.Lock()
		promptCalls := mock.promptCalls
		sentTexts := append([]string(nil), mock.sentTexts...)
		sentKeys := append([]string(nil), mock.sentKeys...)
		mock.mu.Unlock()

		if promptCalls != 1 {
			t.Fatalf("agent.prompt calls = %d, want 1", promptCalls)
		}
		if len(sentTexts) != 0 || len(sentKeys) != 0 {
			t.Fatalf("must not direct-paste while screen is actively working: texts=%v keys=%v", sentTexts, sentKeys)
		}
		sp.mu.Lock()
		nudged := sp.routerNudged
		inFlight := sp.routerNudgeInFlight
		sp.mu.Unlock()
		if nudged || inFlight != nil {
			t.Fatalf("routerNudged=%v routerNudgeInFlight=%v, want false/nil", nudged, inFlight)
		}
	})
}
