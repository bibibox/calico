package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type midRespMockPane struct {
	name          string
	paneID        string
	wsID          string
	kind          string
	status        string
	cwd           string
	screen        string
	unwrapped     string
	terminalTitle string
	session       string
	blockPrompt   bool
}

type midRespMockHerdr struct {
	mu               sync.Mutex
	panes            []midRespMockPane
	prompts          []struct{ target, text string }
	sentTexts        []struct{ paneID, text string }
	sentKeys         []workerErrSentKey
	readScopes       []string
	onDirectSendText func(paneID, text string)
}

func (m *midRespMockHerdr) conn() *herdrConn {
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
				_ = json.Unmarshal(line, &req)
				res, herr := m.handle(req.Method, req.Params)
				env := map[string]any{"id": req.ID}
				if herr != nil {
					if he, ok := herr.(*HerdrError); ok {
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

func (m *midRespMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	switch method {
	case "workspace.list":
		wss := make([]map[string]any, 0, len(m.panes))
		for i, p := range m.panes {
			wss = append(wss, map[string]any{"workspace_id": p.wsID, "label": p.name, "number": i + 1})
		}
		m.mu.Unlock()
		return map[string]any{"workspaces": wss}, nil
	case "agent.list":
		as := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			entry := map[string]any{
				"name":                    p.name,
				"pane_id":                 p.paneID,
				"workspace_id":            p.wsID,
				"agent":                   p.kind,
				"agent_status":            p.status,
				"cwd":                     p.cwd,
				"interactive_ready":       true,
				"terminal_title_stripped": p.terminalTitle,
			}
			if p.session != "" {
				entry["agent_session"] = map[string]any{"kind": "id", "value": p.session}
			}
			as = append(as, entry)
		}
		m.mu.Unlock()
		return map[string]any{"agents": as}, nil
	case "pane.list":
		ps := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			ps = append(ps, map[string]any{
				"pane_id":      p.paneID,
				"workspace_id": p.wsID,
				"agent":        p.kind,
				"agent_status": p.status,
				"cwd":          p.cwd,
			})
		}
		m.mu.Unlock()
		return map[string]any{"panes": ps}, nil
	case "agent.get":
		target, _ := params["target"].(string)
		for _, p := range m.panes {
			if p.name == target || p.paneID == target {
				ag := map[string]any{
					"agent":                   p.kind,
					"agent_status":            p.status,
					"cwd":                     p.cwd,
					"name":                    p.name,
					"terminal_title_stripped": p.terminalTitle,
				}
				if p.session != "" {
					ag["agent_session"] = map[string]any{"kind": "id", "value": p.session}
				}
				m.mu.Unlock()
				return map[string]any{"agent": ag}, nil
			}
		}
		m.mu.Unlock()
		return nil, &HerdrError{Code: "not_found", Message: "agent not found"}
	case "pane.read":
		pid, _ := params["pane_id"].(string)
		source, _ := params["source"].(string)
		m.readScopes = append(m.readScopes, source)
		for _, p := range m.panes {
			if p.paneID == pid {
				txt := p.screen
				if source == "recent_unwrapped" && p.unwrapped != "" {
					txt = p.unwrapped
				}
				m.mu.Unlock()
				return map[string]any{"read": map[string]any{"text": txt, "revision": 1}}, nil
			}
		}
		m.mu.Unlock()
		return nil, &HerdrError{Code: "pane_not_found", Message: "pane not found"}
	case "agent.prompt":
		target, _ := params["target"].(string)
		text, _ := params["text"].(string)
		for _, p := range m.panes {
			if (p.name == target || p.paneID == target) && p.blockPrompt {
				m.mu.Unlock()
				return nil, &HerdrError{Code: "agent_blocked", Message: "agent is working"}
			}
		}
		m.prompts = append(m.prompts, struct{ target, text string }{target: target, text: text})
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	case "pane.send_text":
		pid, _ := params["pane_id"].(string)
		text, _ := params["text"].(string)
		m.sentTexts = append(m.sentTexts, struct{ paneID, text string }{paneID: pid, text: text})
		cb := m.onDirectSendText
		m.mu.Unlock()
		if cb != nil {
			cb(pid, text)
		}
		return map[string]any{"ok": true}, nil
	case "pane.send_keys":
		pid, _ := params["pane_id"].(string)
		if keys, ok := params["keys"].([]any); ok {
			for _, k := range keys {
				if s, ok := k.(string); ok {
					m.sentKeys = append(m.sentKeys, workerErrSentKey{paneID: pid, key: s})
				}
			}
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	default:
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	}
}

func (m *midRespMockHerdr) setPane(name, status, screen, unwrapped, title string, blockPrompt bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.panes {
		if m.panes[i].name == name {
			m.panes[i].status = status
			m.panes[i].screen = screen
			m.panes[i].unwrapped = unwrapped
			m.panes[i].terminalTitle = title
			m.panes[i].blockPrompt = blockPrompt
			return
		}
	}
}

func (m *midRespMockHerdr) directTexts() []struct{ paneID, text string } {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]struct{ paneID, text string }(nil), m.sentTexts...)
}

func (m *midRespMockHerdr) scopes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.readScopes...)
}

type midRespClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *midRespClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *midRespClock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

func waitWorkerRetrySent(t *testing.T, sp *Super, name string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sp.mu.Lock()
		sent := !sp.workerRetrySentAt[name].IsZero()
		sp.mu.Unlock()
		if sent {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for workerRetrySentAt[%s] to be recorded", name)
}

func newMidRespTestEnv(t *testing.T, panes []midRespMockPane, clock *midRespClock) (*Server, *Super, *midRespMockHerdr) {
	t.Helper()
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mock := &midRespMockHerdr{panes: panes}
	h := newHerdr(filepath.Join(home, "unused.sock"), "test-host", home)
	h.local.conn = mock.conn()
	s := &Server{herdr: h, home: home}
	st := defaultState(home)
	st.Settings.WorkerIdleGCMinutes = -1
	st.Settings.StallMinutes = 0
	sp := &Super{
		s:     s,
		db:    db,
		dir:   home,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: clock.now,
		routerRuntime: routerRuntime{
			routerLaunching: true,
		},
		deliveryQueue: deliveryQueue{
			routerDebounceDisabled: true,
			sayDedup:               map[string]sayReceipt{},
		},
		workerRuntime: workerRuntime{
			lastScreen:                map[string]screenMark{},
			workerWatchdog:            map[string]workerWatchdogState{},
			workerStaleWorking:        map[string]workerStaleWorkingMark{},
			transcripts:               map[string]*transcript{},
			noAgent:                   map[string]time.Time{},
			workerRetryWaits:          []time.Duration{25 * time.Millisecond, 35 * time.Millisecond},
			workerRateLimitRetryWaits: []time.Duration{30 * time.Millisecond, 45 * time.Millisecond},
			workerFastSettleDelay:     4 * time.Second,
			authWallConfirmDelay:      2500 * time.Millisecond,
		},
	}
	s.sup = sp
	t.Cleanup(func() { sp.cancelAllWorkerRetries() })
	return s, sp, mock
}

func TestClaudeMidResponseAPIErrorTranscriptParsing(t *testing.T) {
	t.Parallel()

	tr := newTranscript("", "claude")
	lines := []string{
		`{"type":"user","timestamp":"2026-12-06T08:00:00Z","message":{"content":"Audit the handler"}}`,
		// Earlier thought + tool call (must stay Status="done", NOT interrupted)
		`{"type":"assistant","timestamp":"2026-12-06T08:00:02Z","message":{"id":"m1","content":[{"type":"thinking","thinking":"First read the file."}]}}`,
		`{"type":"assistant","timestamp":"2026-12-06T08:00:03Z","message":{"id":"m1","content":[{"type":"tool_use","id":"tu1","name":"Read","input":{"file_path":"a.go"}}]}}`,
		`{"type":"user","timestamp":"2026-12-06T08:00:04Z","message":{"content":[{"type":"tool_result","tool_use_id":"tu1","content":"package main"}]}}`,
		// Trailing thought right before mid-response API error (must become Status="interrupted" with DurationMs=4500)
		`{"type":"assistant","timestamp":"2026-12-06T08:00:05.000Z","message":{"id":"m2","content":[{"type":"thinking","thinking":"Analyzing the root cause deeply..."}]}}`,
		`{"type":"assistant","timestamp":"2026-12-06T08:00:09.500Z","isApiErrorMessage":true,"message":{"id":"m2","content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]}}`,
		// Normal retry followed by tool call (must NOT turn the API error into Phase="interim")
		`{"type":"user","timestamp":"2026-12-06T08:00:25Z","message":{"content":"` + workerRetryPrompt + `"}}`,
		`{"type":"assistant","timestamp":"2026-12-06T08:00:26Z","message":{"id":"m3","content":[{"type":"text","text":"Continuing from where I left off."}]}}`,
		`{"type":"assistant","timestamp":"2026-12-06T08:00:27Z","message":{"id":"m3","content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"go test"}}]}}`,
	}
	var off int64
	for _, ln := range lines {
		tr.lineAt = off
		tr.line([]byte(ln))
		off += int64(len(ln)) + 1
	}

	// Expected messages:
	// 0: user
	// 1: thought (earlier, before tool -> stays done)
	// 2: tool (tu1)
	// 3: thought (tail before API error -> interrupted, duration 4500ms)
	// 4: assistant (Error: true, Phase: "")
	// 5: retry
	// 6: assistant (Phase: "interim" because tu2 followed)
	// 7: tool (tu2)
	if len(tr.msgs) != 8 {
		t.Fatalf("parsed %d msgs, want 8: %+v", len(tr.msgs), tr.msgs)
	}
	if tr.msgs[1].Kind != "thought" || tr.msgs[1].Status != "done" {
		t.Fatalf("earlier thought before tool = %+v, want Status=done", tr.msgs[1])
	}
	if tr.msgs[3].Kind != "thought" || tr.msgs[3].Status != "interrupted" || tr.msgs[3].DurationMs != 4500 {
		t.Fatalf("tail thought before API error = %+v, want Status=interrupted DurationMs=4500", tr.msgs[3])
	}
	if tr.msgs[4].Kind != "assistant" || !tr.msgs[4].Error || tr.msgs[4].Phase != "" {
		t.Fatalf("API error assistant msg = %+v, want Error=true Phase=''", tr.msgs[4])
	}
	if tr.msgs[6].Kind != "assistant" || tr.msgs[6].Error || tr.msgs[6].Phase != "interim" {
		t.Fatalf("normal assistant before tool = %+v, want Error=false Phase=interim", tr.msgs[6])
	}

	// Verify API error does NOT merge with a preceding normal assistant message even with the same message ID,
	// and interruptTailThoughts does NOT backfill duration >= 60m.
	tr2 := newTranscript("", "claude")
	tr2.line([]byte(`{"type":"user","timestamp":"2026-12-06T08:00:00Z","message":{"content":"Hi"}}`))
	tr2.line([]byte(`{"type":"assistant","timestamp":"2026-12-06T08:00:01Z","message":{"id":"same","content":[{"type":"text","text":"Partial answer"}]}}`))
	tr2.line([]byte(`{"type":"assistant","timestamp":"2026-12-06T08:00:02Z","isApiErrorMessage":true,"message":{"id":"same","content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]}}`))
	if len(tr2.msgs) != 3 {
		t.Fatalf("normal + API error with same ID merged unexpectedly: %d msgs", len(tr2.msgs))
	}
	if tr2.msgs[1].Error || !tr2.msgs[2].Error {
		t.Fatalf("expected msgs[1].Error=false and msgs[2].Error=true, got %v / %v", tr2.msgs[1].Error, tr2.msgs[2].Error)
	}
	// MarkTurnAssistantsInterim must skip the error message even without a retry in between.
	tr2.line([]byte(`{"type":"assistant","timestamp":"2026-12-06T08:00:03Z","message":{"id":"m4","content":[{"type":"tool_use","id":"tu3","name":"Read","input":{"file_path":"b.go"}}]}}`))
	if tr2.msgs[2].Phase != "" {
		t.Fatalf("API error msg Phase = %q, want empty", tr2.msgs[2].Phase)
	}
	if tr2.msgs[1].Phase != "interim" {
		t.Fatalf("preceding normal assistant msg Phase = %q, want interim", tr2.msgs[1].Phase)
	}

	// >= 60m duration must NOT be backfilled
	tr3 := newTranscript("", "claude")
	tr3.line([]byte(`{"type":"user","timestamp":"2026-12-06T08:00:00Z","message":{"content":"Long pause"}}`))
	tr3.line([]byte(`{"type":"assistant","timestamp":"2026-12-06T08:00:01Z","message":{"id":"m1","content":[{"type":"thinking","thinking":"Thinking..."}]}}`))
	tr3.line([]byte(`{"type":"assistant","timestamp":"2026-12-06T09:05:00Z","isApiErrorMessage":true,"message":{"id":"m2","content":[{"type":"text","text":"API Error: Server error mid-response."}]}}`))
	if tr3.msgs[1].Status != "interrupted" || tr3.msgs[1].DurationMs != 0 {
		t.Fatalf("thought >= 60m gap = %+v, want Status=interrupted DurationMs=0", tr3.msgs[1])
	}
}

func TestMidResponseScreenLooksIdleAndDetectionGuards(t *testing.T) {
	resendOnlyScreen := strings.Join([]string{
		"────────────────────────────────────────────────────────",
		"❯ Resend your message to try again",
		"────────────────────────────────────────────────────────",
	}, "\n")
	if !screenLooksIdle(resendOnlyScreen) {
		t.Fatalf("screenLooksIdle must recognize '❯ Resend your message to try again'")
	}
	if !screenHasResendPrompt(resendOnlyScreen) {
		t.Fatalf("screenHasResendPrompt must match resend prompt")
	}

	activeScreen := strings.Join([]string{
		"⎿  API Error: Server error mid-response. The response above may be incomplete.",
		"✻ Thinking… (8s · esc to interrupt)",
		"❯ Resend your message to try again",
	}, "\n")
	if screenLooksIdle(activeScreen) {
		t.Fatalf("screenLooksIdle must be false when active working cue is visible")
	}

	midRespErr := "API Error: Server error mid-response. The response above may be incomplete."
	info := classifyWorkerAPIError(midRespErr)
	if !info.Retryable || info.Message == "" {
		t.Fatalf("classifyWorkerAPIError(%q) = %+v, want Retryable=true", midRespErr, info)
	}
	if cls := classifyRouterTurnError(midRespErr); cls != routerErrServerTransient {
		t.Fatalf("classifyRouterTurnError(%q) = %v, want routerErrServerTransient", midRespErr, cls)
	}
	for _, s := range []string{
		"API Error: Server error",
		"Internal Server Error",
		"The response above may be incomplete.",
	} {
		if got := classifyWorkerAPIError(s); !got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q).Retryable = false, want true", s)
		}
	}

	clk := &midRespClock{t: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
	_, sp, mock := newMidRespTestEnv(t, []midRespMockPane{
		{
			name:          "w1",
			paneID:        "p1",
			wsID:          "ws1",
			kind:          "claude",
			status:        "working",
			cwd:           "/tmp/proj",
			screen:        activeScreen,
			unwrapped:     "⎿  " + midRespErr + "\n❯ ",
			terminalTitle: "⠋ Claude Code",
		},
	}, clk)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(sp.s.home, ".claude"))
	w := &Worker{Name: "w1", PaneID: "p1", Kind: "claude", Cwd: "/tmp/proj", Status: "working", Task: "Fix API Error: Server error mid-response in worker_error.go"}

	// 1. Active working screen: MUST return false with ZERO secondary herdr reads.
	if _, ok := sp.detectWorkerStaleAPIError(context.Background(), w, activeScreen, "⠋ Claude Code"); ok {
		t.Fatalf("active working screen must never trigger stale API error")
	}
	if len(mock.scopes()) != 0 {
		t.Fatalf("active working screen performed secondary reads: %v", mock.scopes())
	}

	// 2. False-positive guards: normal reply discussing the error, code/diff lines, task echo, background tasks.
	falsePositiveScreens := []struct {
		name   string
		screen string
	}{
		{
			name: "code diff mentioning mid-response error",
			screen: strings.Join([]string{
				"⏺ Edit(worker_error.go)",
				`+ // handle API Error: Server error mid-response. The response above may be incomplete.`,
				"⏺ Updated error classifier and tests.",
				"❯ ",
			}, "\n"),
		},
		{
			name: "task brief echo above idle prompt",
			screen: strings.Join([]string{
				"❯ Fix API Error: Server error mid-response in worker_error.go",
				"⏺ Done reviewing the code.",
				"❯ ",
			}, "\n"),
		},
		{
			name: "background task active",
			screen: strings.Join([]string{
				"⎿  API Error: Server error mid-response. The response above may be incomplete.",
				"1 background task running · ↓ to view",
				"❯ ",
			}, "\n"),
		},
	}
	for _, tc := range falsePositiveScreens {
		if got, ok := sp.detectWorkerStaleAPIError(context.Background(), w, tc.screen, "✳ Claude Code"); ok {
			t.Errorf("false positive on %s: got %+v", tc.name, got)
		}
	}

	// 3. Resend-only screen fallback constructs retryable workerAPIError.
	mock.setPane("w1", "working", resendOnlyScreen, resendOnlyScreen, "⠋ Claude Code", true)
	gotResend, ok := sp.detectWorkerStaleAPIError(context.Background(), w, resendOnlyScreen, "⠋ Claude Code")
	if !ok || !gotResend.Retryable || gotResend.Message == "" {
		t.Fatalf("resend-only fallback = (%+v, %v), want retryable error", gotResend, ok)
	}

	// 4. Idle prompt + stale spinner title + recent_unwrapped(40) confirmation.
	plainIdle := "────────────────\n❯ \n? for shortcuts"
	mock.setPane("w1", "working", plainIdle, "⎿  "+midRespErr+"\n❯ \n? for shortcuts", "⠋ Claude Code", true)
	gotUnwrapped, ok := sp.detectWorkerStaleAPIError(context.Background(), w, plainIdle, "⠋ Claude Code")
	if !ok || !gotUnwrapped.Retryable || !strings.Contains(gotUnwrapped.Message, "Server error mid-response") {
		t.Fatalf("unwrapped secondary read = (%+v, %v), want mid-response retryable error", gotUnwrapped, ok)
	}

	// 5. Local transcript tail confirmation when screen has only plain idle prompt and static title.
	projDir := filepath.Join(sp.s.home, "proj-local")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeProj := filepath.Join(sp.s.home, ".claude", "projects", claudeProjectSlug(projDir))
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	sessID := "11111111-2222-3333-4444-555555555555"
	txPath := filepath.Join(claudeProj, sessID+".jsonl")
	txContent := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-06T09:59:50Z","message":{"content":"Run checks"}}`,
		`{"type":"assistant","timestamp":"2026-12-06T09:59:55Z","isApiErrorMessage":true,"message":{"id":"err1","content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(txPath, []byte(txContent), 0o600); err != nil {
		t.Fatal(err)
	}
	wLocal := &Worker{Name: "w-local", PaneID: "p-local", Kind: "claude", Cwd: projDir, Session: sessID, Status: "working"}
	gotTx, ok := sp.detectWorkerStaleAPIError(context.Background(), wLocal, plainIdle, "Claude Code")
	if !ok || !gotTx.Retryable || !strings.Contains(gotTx.Message, "Server error mid-response") {
		t.Fatalf("local transcript tail confirmation = (%+v, %v), want retryable mid-response error", gotTx, ok)
	}
}

func TestMidResponseStaleWorkingEndToEndRecovery(t *testing.T) {
	origDelay := promptPasteEnterDelay
	promptPasteEnterDelay = 0
	t.Cleanup(func() { promptPasteEnterDelay = origDelay })

	clk := &midRespClock{t: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
	midErrScreen := strings.Join([]string{
		"⏺ Checking the codebase...",
		"⎿  API Error: Server error mid-response. The response above may be incomplete.",
		"────────────────────────────────────────────────────────",
		"❯ Resend your message to try again",
	}, "\n")
	activeScreen := strings.Join([]string{
		"✻ Thinking… (2s · esc to interrupt)",
		"────────────────────────────────────────────────────────",
	}, "\n")
	doneScreen := strings.Join([]string{
		"⏺ All tasks completed cleanly.",
		"❯ ",
		"? for shortcuts",
	}, "\n")

	s, sp, mock := newMidRespTestEnv(t, []midRespMockPane{
		{
			name:          "w1",
			paneID:        "p1",
			wsID:          "ws1",
			kind:          "claude",
			status:        "working",
			cwd:           "/tmp/proj",
			screen:        midErrScreen,
			terminalTitle: "⠋ Claude Code",
			blockPrompt:   true,
		},
	}, clk)

	sp.mu.Lock()
	sp.st.Workers["w1"] = &Worker{
		Name:        "w1",
		PaneID:      "p1",
		WorkspaceID: "ws1",
		Kind:        "claude",
		Cwd:         "/tmp/proj",
		Thread:      mainThread,
		Status:      "working",
		CreatedAt:   clk.now().Add(-time.Minute),
	}
	sp.mu.Unlock()

	directCh := make(chan string, 4)
	mock.onDirectSendText = func(paneID, text string) {
		mock.setPane("w1", "working", activeScreen, activeScreen, "⠋ Claude Code", false)
		directCh <- text
	}

	// Tick 1: first detection records double-tick debounce hit; status stays working.
	sp.tick(context.Background())
	sp.mu.Lock()
	if got := sp.st.Workers["w1"].Status; got != "working" {
		sp.mu.Unlock()
		t.Fatalf("after 1st tick status = %q, want working (awaiting double-tick confirm)", got)
	}
	sp.mu.Unlock()

	// Tick 2 (+3s): confirms stale-working API error -> enters retrying with OverrideWorking=true.
	clk.advance(3 * time.Second)
	sp.tick(context.Background())
	sp.mu.Lock()
	wStatus := sp.st.Workers["w1"].Status
	wRetries := sp.st.Workers["w1"].RetryCount
	sp.mu.Unlock()
	if wStatus != "retrying" || wRetries != 1 {
		t.Fatalf("after 2nd tick status=%q retries=%d, want retrying/1", wStatus, wRetries)
	}

	// Status overlays for both /api/state and /stream/chat must override herdr's stale "working".
	if view, ok := sp.workerPaneDisplay(liveAgent{Pane: "p1", Status: workerStatusWorking}, time.Time{}, sp.now()); !ok || view.status != workerStatusRetrying {
		t.Fatalf("workerPaneDisplay = (%+v, %v), want status=retrying over live working", view, ok)
	}
	stView := s.state(context.Background())
	if len(stView.Agents) != 1 || stView.Agents[0].Status != "retrying" || stView.Agents[0].RetryCount != 1 {
		t.Fatalf("/api/state agent status/retry_count = %+v, want retrying/1", stView.Agents)
	}

	// Wait for backoff retry timer to fire and dispatch via PromptPaneDirect fallback.
	select {
	case txt := <-directCh:
		if !strings.Contains(txt, workerRetryPrompt) {
			t.Fatalf("PromptPaneDirect text = %q, want %q", txt, workerRetryPrompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for PromptPaneDirect auto-retry dispatch")
	}
	waitWorkerRetrySent(t, sp, "w1")

	// Tick 3: Phase 3 observes active working screen -> clears stale mark and returns to working (keeping RetryCount=1).
	clk.advance(1 * time.Second)
	sp.tick(context.Background())
	sp.mu.Lock()
	wStatus = sp.st.Workers["w1"].Status
	wRetries = sp.st.Workers["w1"].RetryCount
	_, stillStale := sp.workerStaleWorking["w1"]
	sp.mu.Unlock()
	if wStatus != "working" || wRetries != 1 || stillStale {
		t.Fatalf("after recovery tick status=%q retries=%d stillStale=%v, want working/1/false", wStatus, wRetries, stillStale)
	}

	// Tick 4: worker completes cleanly -> settles to done with RetryCount=0.
	mock.setPane("w1", "done", doneScreen, doneScreen, "✳ Claude Code", false)
	clk.advance(2 * time.Second)
	sp.tick(context.Background())
	sp.mu.Lock()
	wStatus = sp.st.Workers["w1"].Status
	wRetries = sp.st.Workers["w1"].RetryCount
	wErr := sp.st.Workers["w1"].LastError
	sp.mu.Unlock()
	if wStatus != "done" || wRetries != 0 || wErr != "" {
		t.Fatalf("after clean settle status=%q retries=%d err=%q, want done/0/''", wStatus, wRetries, wErr)
	}
}

func TestMidResponseStaleWorkingExhaustsRetriesToErrorAndDirectSend(t *testing.T) {
	origDelay := promptPasteEnterDelay
	promptPasteEnterDelay = 0
	t.Cleanup(func() { promptPasteEnterDelay = origDelay })

	clk := &midRespClock{t: time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)}
	midErrScreen := strings.Join([]string{
		"⎿  API Error: Server error mid-response. The response above may be incomplete.",
		"────────────────────────────────────────────────────────",
		"❯ Resend your message to try again",
	}, "\n")
	// Screen after retry #2 stays completely stuck (no idle prompt recognized -> exercises 10s stuck fallback).
	frozenScreen := "Stuck partial frame without spinner or prompt"

	s, sp, mock := newMidRespTestEnv(t, []midRespMockPane{
		{
			name:          "w1",
			paneID:        "p1",
			wsID:          "ws1",
			kind:          "claude",
			status:        "working",
			cwd:           "/tmp/proj",
			screen:        midErrScreen,
			terminalTitle: "⠋ Claude Code",
			blockPrompt:   true,
		},
	}, clk)

	sp.mu.Lock()
	sp.st.Workers["w1"] = &Worker{
		Name:        "w1",
		PaneID:      "p1",
		WorkspaceID: "ws1",
		Kind:        "claude",
		Cwd:         "/tmp/proj",
		Thread:      mainThread,
		Status:      "working",
		CreatedAt:   clk.now().Add(-time.Minute),
	}
	sp.mu.Unlock()

	directCh := make(chan string, 8)
	mock.onDirectSendText = func(paneID, text string) {
		directCh <- text
	}

	// Double-tick confirm -> Retry #1 scheduled.
	sp.tick(context.Background())
	clk.advance(3 * time.Second)
	sp.tick(context.Background())

	// Wait for Retry #1 direct dispatch.
	select {
	case <-directCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Retry #1 direct dispatch")
	}
	waitWorkerRetrySent(t, sp, "w1")

	// Screen remains idle on mid-response error >= fastSettleDelay (4s) -> advances to Retry #2.
	clk.advance(5 * time.Second)
	sp.tick(context.Background())
	sp.mu.Lock()
	stAfter1 := sp.st.Workers["w1"].Status
	rcAfter1 := sp.st.Workers["w1"].RetryCount
	sp.mu.Unlock()
	if stAfter1 != "retrying" || rcAfter1 != 2 {
		t.Fatalf("after retry #1 failed status=%q retries=%d, want retrying/2", stAfter1, rcAfter1)
	}

	// Wait for Retry #2 direct dispatch, then switch pane to frozen non-idle screen.
	select {
	case <-directCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Retry #2 direct dispatch")
	}
	waitWorkerRetrySent(t, sp, "w1")
	// Make screen frozen (unchanged hash) for >= 10s to verify the 10s stuck fallback never wedges.
	mock.setPane("w1", "working", frozenScreen, frozenScreen, "⠋ Claude Code", true)
	sp.mu.Lock()
	mark := sp.workerStaleWorking["w1"]
	mark.hash = progressHash(frozenScreen)
	sp.workerStaleWorking["w1"] = mark
	sp.mu.Unlock()

	clk.advance(11 * time.Second)
	sp.tick(context.Background())

	sp.mu.Lock()
	wStatus := sp.st.Workers["w1"].Status
	wErr := sp.st.Workers["w1"].LastError
	_, hasStale := sp.workerStaleWorking["w1"]
	var routerWakeFound bool
	for _, trig := range sp.st.Triggers {
		if trig != nil && trig.Source == "worker" && trig.From == "w1" && strings.Contains(trig.Text, "stopped on an error") {
			routerWakeFound = true
			break
		}
	}
	sp.mu.Unlock()

	if wStatus != "error" || !strings.Contains(wErr, "Server error mid-response") {
		t.Fatalf("after retries exhausted status=%q err=%q, want error + mid-response msg", wStatus, wErr)
	}
	if !hasStale {
		t.Fatalf("workerStaleWorking must be preserved in error state (cancelWorkerRetryLocked must not clear it)")
	}
	if !routerWakeFound {
		t.Fatalf("expected router trigger on exhausted retries")
	}
	// /api/state must still override herdr's stale "working" with "error".
	stView := s.state(context.Background())
	if len(stView.Agents) != 1 || stView.Agents[0].Status != "error" {
		t.Fatalf("/api/state after exhausted retries = %+v, want error", stView.Agents)
	}

	// Now simulate `calico send w1 "please continue manually"` while herdr still blocks agent.prompt with agent_blocked(working).
	mock.setPane("w1", "working", midErrScreen, midErrScreen, "⠋ Claude Code", true)
	sentTrig := sp.Ingest("router", mainThread, routerName, "please continue manually", "", "w1", "w1")
	clk.advance(1 * time.Second)
	sp.tick(context.Background())

	select {
	case txt := <-directCh:
		if !strings.Contains(txt, "please continue manually") {
			t.Fatalf("calico send direct dispatch text = %q, want follow-up text", txt)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for calico send direct dispatch")
	}

	sp.mu.Lock()
	_, staleAfterSend := sp.workerStaleWorking["w1"]
	var trigStatus string
	for _, trig := range sp.st.Triggers {
		if trig != nil && sentTrig != nil && trig.ID == sentTrig.ID {
			trigStatus = trig.Status
			break
		}
	}
	wErrAfterSend := sp.st.Workers["w1"].LastError
	wRcAfterSend := sp.st.Workers["w1"].RetryCount
	sp.mu.Unlock()

	if trigStatus != "delivered" {
		t.Fatalf("calico send trigger status = %q, want delivered", trigStatus)
	}
	if staleAfterSend {
		t.Fatalf("workerStaleWorking must be cleared after direct calico send")
	}
	if wErrAfterSend != "" || wRcAfterSend != 0 {
		t.Fatalf("after calico send LastError=%q RetryCount=%d, want ''/0", wErrAfterSend, wRcAfterSend)
	}
}

func TestWebMidResponseDrawerRenderingAndContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebInlinedAppJS(rootDir);
const cssSrc = bundle.readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. CSS & i18n contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    /\.tl-sys-note\s*\{[^}]*align-self:\s*flex-start;[^}]*border:\s*0;[^}]*background:\s*transparent;[^}]*color:\s*var\(--fg-3\);/s.test(src),
    name + " must keep base .tl-sys-note rule intact"
  );
  assert.ok(src.includes(".tl-sys-note.is-api-err"), name + " must style .tl-sys-note.is-api-err");
  assert.ok(src.includes(".tl-sys-note.is-api-err.is-retrying"), name + " must style .is-retrying");
  assert.ok(src.includes(".tl-sys-note.is-api-err.is-retried"), name + " must style .is-retried");
  assert.ok(src.includes(".tl-capsule.is-done.is-interrupted"), name + " must style .tl-capsule.is-done.is-interrupted");
}

{
  const name = "web/i18n.js", src = i18nSrc;
  const sbox = { window: {}, globalThis: {}, localStorage: { getItem: () => null, setItem() {} } };
  vm.runInNewContext(src, sbox, { filename: name });
  const D = sbox.globalThis.CalicoI18n.D;
  for (const key of [
    "thread.apiErrStreamRetrying",
    "thread.apiErrStreamRetried",
    "thread.apiErrStreamInterrupted",
    "thread.apiErrFailed",
    "tl.doneInterrupted",
    "tl.doneInterrupted",
    "worker.shortErrStreamInterrupted",
  ]) {
    assert.ok(D.zh[key] && D.en[key], name + " missing bilingual key: " + key);
  }
  assert.equal(D.zh["worker.shortErrStreamInterrupted"], "上游流式中断");
  assert.equal(D.en["worker.shortErrStreamInterrupted"], "Stream interrupted");
}

// ─── 2. Runtime VM verification: 3 states, no done checkmark on interrupted capsule, short err, prewarm skip, in-place patch ───
function makeClassList(owner) {
  const s = new Set();
  const sync = () => { if (owner) owner._cls = Array.from(s).join(" "); };
  return {
    add: (...cs) => { cs.forEach((c) => c && s.add(c)); sync(); },
    remove: (...cs) => { cs.forEach((c) => s.delete(c)); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !s.has(c) : !!f; if (on) s.add(c); else s.delete(c); sync(); return on; },
    contains: (c) => s.has(c),
    _setFromStr: (str) => { s.clear(); String(str || "").split(/\s+/).filter(Boolean).forEach((c) => s.add(c)); sync(); },
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", title: "", _cls: "",
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 600, clientWidth: 600,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    style: { setProperty: (k, v) => styles.set(k, String(v)), getPropertyValue: (k) => styles.get(k) || "", removeProperty: (k) => styles.delete(k) },
    get className() { return el._cls; },
    set className(v) { el.classList._setFromStr(v); },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "class") el.className = v; if (k === "title") el.title = String(v); },
    getAttribute: (k) => (k === "title" ? (attrs.has("title") ? attrs.get("title") : el.title || null) : (attrs.has(k) ? attrs.get(k) : null)),
    removeAttribute: (k) => { attrs.delete(k); if (k === "title") el.title = ""; },
    hasAttribute: (k) => attrs.has(k),
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    querySelector(sel) { return sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel); },
    querySelectorAll() { return []; },
    closest() { return null; },
    contains: (n) => n === el,
    append() {}, appendChild(c) { el.children.push(c); return c; }, removeChild(c) { return c; },
    insertBefore(c) { el.children.push(c); return c; },
    remove() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 600, bottom: 600, width: 600, height: 600 }; },
  };
  el.classList = makeClassList(el);
  return el;
}
const bySel = new Map();
const getEl = (sel) => { if (!bySel.has(sel)) bySel.set(sel, makeEl(sel.replace(/^#/, ""))); return bySel.get(sel); };
const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: {
    documentElement: makeEl("html", "HTML"), body: makeEl("body", "BODY"), hidden: false, visibilityState: "visible",
    querySelector: getEl, querySelectorAll: () => [], getElementById: (id) => getEl("#" + id),
    createElement: (t) => makeEl("", t.toUpperCase()), addEventListener() {}, removeEventListener() {},
  },
  innerWidth: 1440, innerHeight: 900, scrollY: 0, devicePixelRatio: 2,
  visualViewport: { width: 1440, height: 900, offsetTop: 0, scale: 1, addEventListener() {} },
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: {}, replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px" }),
  performance: { now: () => 1000 },
  requestAnimationFrame: () => 1, cancelAnimationFrame() {}, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: () => new Promise(() => {}),
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s) },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const probe = "\nwindow.__MR = { drawThread, groupThreadMsgs, renderTurnBlock, renderTurnTimelineSegment, renderApiErrorNoticeHtml, wdShortErrText, tlDoneCheckSvg, tlInterruptIconSvg, ensureTlState, patchCapsuleInPlace, patchTurnInPlace, mdCache, prewarmWdThreadMd, bindLazyToolRuns };\n";
vm.runInNewContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
const M = ctx.__MR;

const errText = "API Error: Server error mid-response. The response above may be incomplete.";
const retryText = "Retrying after a temporary model interruption — please continue your previous task from where you left off.";

// Which prose is an API error is the hub's word (err_kind: apiErrorKind, chat_turns_test.go); the chat draws it.

// wdShortErrText bilingual mapping
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
assert.equal(M.wdShortErrText(errText), "上游流式中断");
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
assert.equal(M.wdShortErrText(errText), "Stream interrupted");

// Three states rendering + interrupted capsule without green/done checkmark. As the hub sends them: the run the
// error cut off says so (work.interrupted), the error its err_kind.
const baseMsgs = [
  { kind: "user", turn_id: "turn-1", text: "Check worker status", first: true },
  { kind: "tool", turn_id: "turn-1", block: "s-1", step_id: "s-1", name: "Bash", category: "command", status: "done", input: "git log", output: "ok",
    work: { items: 3, command: 2, thoughts: 1, duration_ms: 4200, interrupted: true, from: 0 } },
  { kind: "tool", turn_id: "turn-1", block: "s-1", step_id: "s-2", name: "Bash", category: "command", status: "done", input: "git diff", output: "ok" },
  { kind: "thought", turn_id: "turn-1", block: "s-1", step_id: "th-1", status: "interrupted", duration_ms: 4200, summary: "分析状态机", text: "检查状态流转。" },
  { kind: "assistant", turn_id: "turn-1", text: errText, error: true, err_kind: "stream", started_at: 1000 },
];
const doneCheckPath = "M5.6 8.2l1.6 1.6 3.4-3.6";

// State 1: Auto-retrying
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const el1 = getEl("#wd-thread");
const gRetrying = M.groupThreadMsgs(baseMsgs, { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: true, isEnded: false });
assert.equal(gRetrying[0].segments[0].kind, "steps");
assert.equal(gRetrying[0].segments[0].interrupted, true);
assert.equal(gRetrying[0].segments[1].kind, "api-error");
const htmlRetryingZh = M.renderTurnBlock(gRetrying[0], baseMsgs, el1, { fullTask: "", tlState: M.ensureTlState(el1), foldEnabled: true, liveCtx: { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: true, isEnded: false } });
assert.ok(htmlRetryingZh.includes('class="tl-capsule is-done is-interrupted"'), "interrupted capsule class missing: " + htmlRetryingZh);
assert.ok(htmlRetryingZh.includes("运行 2 条命令 · 已中断"), "interrupted capsule summary missing: " + htmlRetryingZh);
assert.ok(!htmlRetryingZh.includes(doneCheckPath), "interrupted capsule must NOT render done checkmark");
assert.ok(htmlRetryingZh.includes('class="tl-sys-note is-api-err is-retrying"'), "retrying notice class missing");
assert.ok(htmlRetryingZh.includes('data-api-err-state="retrying"'), "retrying data attr missing");
assert.ok(htmlRetryingZh.includes(">上游流式中断，正在自动续跑…<"), "retrying zh text missing");
assert.ok(!htmlRetryingZh.includes('class="msg assistant"'), "API error must not render as plain assistant bubble");

// State 1 (English)
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
const htmlRetryingEn = M.renderTurnBlock(gRetrying[0], baseMsgs, el1, { fullTask: "", tlState: M.ensureTlState(el1), foldEnabled: true, liveCtx: { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: true, isEnded: false } });
assert.ok(htmlRetryingEn.includes("ran 2 commands · Interrupted"), "interrupted capsule en summary missing: " + htmlRetryingEn);
assert.ok(htmlRetryingEn.includes(">Stream interrupted · auto-retrying…<"), "retrying en text missing");

// State 2: Already retried (followed by retry + new run + final reply; the first run keeps its interrupted flag)
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const retriedMsgs = [
  ...baseMsgs,
  { kind: "retry", turn_id: "turn-1", text: retryText, started_at: 2000 },
  { kind: "tool", turn_id: "turn-1", block: "s-3", step_id: "s-3", name: "Bash", category: "command", status: "done", input: "go test", output: "ok",
    work: { items: 1, command: 1, duration_ms: 1500, from: 0 } },
  { kind: "assistant", turn_id: "turn-1", phase: "final", text: "全部检查通过。", started_at: 3000 },
];
const gRetried = M.groupThreadMsgs(retriedMsgs, { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded: false });
const htmlRetried = M.renderTurnBlock(gRetried[0], retriedMsgs, el1, { fullTask: "", tlState: M.ensureTlState(el1), foldEnabled: true, liveCtx: { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded: false } });
assert.ok(htmlRetried.includes('class="tl-capsule is-done is-interrupted"'), "first capsule must keep is-interrupted after fold");
assert.ok(htmlRetried.includes('class="tl-sys-note is-api-err is-retried"'), "retried notice class missing");
assert.ok(htmlRetried.includes('data-api-err-state="retried"'), "retried state attr missing");
assert.ok(htmlRetried.includes(">上游流式中断，已触发续跑<"), "retried zh text missing");
assert.ok(htmlRetried.includes(doneCheckPath), "recovered second capsule should render normal done check");
assert.ok(htmlRetried.includes("全部检查通过。"), "final reply missing");

// State 3: Interrupted (not retrying, e.g. retries exhausted / error)
const gInterrupted = M.groupThreadMsgs(baseMsgs, { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded: false });
const htmlInterrupted = M.renderTurnBlock(gInterrupted[0], baseMsgs, el1, { fullTask: "", tlState: M.ensureTlState(el1), foldEnabled: true, liveCtx: { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded: false } });
assert.ok(htmlInterrupted.includes('class="tl-sys-note is-api-err is-interrupted"'), "interrupted notice class missing");
assert.ok(htmlInterrupted.includes('data-api-err-state="interrupted"'), "interrupted state attr missing");
assert.ok(htmlInterrupted.includes(">上游流式中断，回复未完成<"), "interrupted zh text missing");

// In-place patch checks: patchCapsuleInPlace toggles is-interrupted; patchTurnInPlace updates err: node in-place
const curCap = makeEl("c1"); curCap.className = "tl-capsule is-live";
const nextCap = makeEl("c2"); nextCap.className = "tl-capsule is-done is-interrupted";
curCap.querySelector = () => null; nextCap.querySelector = () => null;
assert.equal(M.patchCapsuleInPlace(curCap, nextCap, false), true);
assert.equal(curCap.classList.contains("is-interrupted"), true);
assert.equal(curCap.classList.contains("is-done"), true);
assert.equal(curCap.classList.contains("is-live"), false);

const curErrNode = makeEl("e1");
curErrNode.className = "tl-sys-note is-api-err is-retrying";
curErrNode.dataset = { segKey: "err:0", anchorKey: "err:abc" };
curErrNode.setAttribute("data-sys-note", "api-error");
curErrNode.setAttribute("data-api-err-state", "retrying");
curErrNode.innerHTML = "<span>retrying</span>";

const nextErrNode = makeEl("e2");
nextErrNode.className = "tl-sys-note is-api-err is-interrupted";
nextErrNode.dataset = { segKey: "err:0", anchorKey: "err:abc" };
nextErrNode.setAttribute("data-sys-note", "api-error");
nextErrNode.setAttribute("data-api-err-state", "interrupted");
nextErrNode.setAttribute("title", errText);
nextErrNode.innerHTML = "<span>interrupted</span>";

const curTurn = makeEl("t1");
curTurn.children = [curErrNode];
curTurn.firstElementChild = curErrNode;
const nextTurn = makeEl("t2");
nextTurn.children = [nextErrNode];
nextTurn.dataset = { turnStatus: "done" };
assert.equal(M.patchTurnInPlace(curTurn, nextTurn, false), true);
assert.equal(curErrNode.classList.contains("is-interrupted"), true);
assert.equal(curErrNode.classList.contains("is-retrying"), false);
assert.equal(curErrNode.getAttribute("data-api-err-state"), "interrupted");
assert.equal(curErrNode.innerHTML, "<span>interrupted</span>");

// Markdown prewarm skips API error messages
assert.equal(M.mdCache.has(errText), false, "API error text must not be in mdCache");

// ─── 3. A Codex turn that failed: a clear failure that opens to its time and raw text ───
{
  const raw = " This content was flagged for possible cybersecurity risk.\n  keep   these  spaces\n<b onclick=\"x()\">not markup</b> & \\u003c 'q' " + "y".repeat(300) + "\n  ";
  const at = Date.UTC(2026, 11, 18, 9, 0, 3);
  // As the hub sends it: the note before the failure a run of its own, the failure err_kind "failed".
  const msgs = [
    { kind: "user", turn_id: "turn-9", text: "audit the host", first: true },
    { kind: "assistant", turn_id: "turn-9", block: "work:1", phase: "interim", text: "Looking at the open ports first.", started_at: at - 1000, work: { items: 1, notes: 1, from: 0 } },
    { kind: "assistant", turn_id: "turn-9", text: "⚠ " + raw, error: true, err_kind: "failed", started_at: at },
  ];
  const idle = { isWorking: false, isLiveWorking: false, isWaiting: false, isRetrying: false, isEnded: false };
  const g = M.groupThreadMsgs(msgs, idle);
  assert.equal(g[0].segments.at(-1).kind, "api-error");
  assert.equal(g[0].replies.length, 0, "a failure is not the turn's reply");
  const elF = getEl("#fail-thread");
  const render = () => M.renderTurnBlock(g[0], msgs, elF, { fullTask: "", tlState: M.ensureTlState(elF), foldEnabled: true, liveCtx: idle });
  ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
  let html = render();
  const tag = /<details class="tl-sys-note is-api-err is-interrupted is-failed"[^>]*>/.exec(html);
  assert.ok(tag, "failure note missing: " + html);
  assert.ok(!/\sopen[\s>]/.test(tag[0]), "a failure starts folded");
  assert.ok(html.includes(">模型请求失败<"), "zh failure label missing");
  assert.ok(html.includes('<time datetime="2026-12-18T09:00:03.000Z">'), "failure time missing");
  assert.ok(html.includes("data-copy-code"), "raw text copy missing");
  assert.ok(!html.includes("<b onclick"), "raw text must never become markup");
  const body = /<pre><code>([\s\S]*?)<\/code><\/pre>/.exec(html)[1];
  const unesc = body.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, "&");
  assert.equal(unesc, raw, "raw text kept as written, without the ⚠ mark");
  ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
  assert.ok(render().includes(">Model request failed<"), "en failure label missing");
  ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });

  // A later message of the user's, or the agent working on, is no retry: it stays a failure.
  const working = { ...idle, isWorking: true, isLiveWorking: true };
  const later = [...msgs, { kind: "user", turn_id: "turn-10", text: "啥情况" }];
  for (const [turn, all] of [[M.groupThreadMsgs(later, working)[0], later], [M.groupThreadMsgs(msgs, working)[0], msgs]]) {
    const elW = getEl("#fail-thread-w");
    const h = M.renderTurnBlock(turn, all, elW, { fullTask: "", tlState: M.ensureTlState(elW), foldEnabled: true, liveCtx: working });
    assert.ok(/<details class="tl-sys-note is-api-err is-interrupted is-failed"/.test(h) && h.includes(">模型请求失败<"), "a failure must not read as retried: " + h);
  }

  // Opening it survives a redraw and a live patch.
  const handlers = {};
  const host = { addEventListener: (t, fn) => { handlers[t] = fn; }, closest: () => null };
  M.bindLazyToolRuns(host);
  const key = /data-compact-key="([^"]+)"/.exec(tag[0])[1];
  const det = { open: true, dataset: { sysNote: "api-error", compactKey: key }, classList: { contains: () => false, remove() {} } };
  handlers.toggle({ target: det });
  assert.ok(host._openCompactKeys?.has(key), "opening the note is remembered");
  elF._openCompactKeys = host._openCompactKeys;
  assert.ok(/<details class="tl-sys-note is-api-err is-interrupted is-failed"[^>]*\sopen>/.test(render()), "a redraw keeps it open");
  const cur = makeEl("f1"); cur.className = "tl-sys-note is-api-err is-retrying"; cur.dataset = { segKey: "err:0", anchorKey: "err:f" }; cur.open = true; cur.innerHTML = "<summary>retrying</summary>";
  const next = makeEl("f2"); next.className = "tl-sys-note is-api-err is-interrupted is-failed"; next.dataset = { segKey: "err:0", anchorKey: "err:f" }; next.innerHTML = "<summary>failed</summary>";
  const curT = makeEl("ft1"); curT.children = [cur]; curT.firstElementChild = cur;
  const nextT = makeEl("ft2"); nextT.children = [next]; nextT.dataset = { turnStatus: "done" };
  assert.equal(M.patchTurnInPlace(curT, nextT, false), true);
  assert.equal(cur.open, true, "a live patch must not fold it");
  assert.equal(cur.innerHTML, "<summary>failed</summary>");
  det.open = false;
  handlers.toggle({ target: det });
  assert.ok(!host._openCompactKeys.has(key), "folding it is remembered");
}
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node web mid-response test failed: %v\n%s", err, string(out))
	}
}
