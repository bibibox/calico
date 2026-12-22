package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
	"time"
)

func setStopDrainTimingsForTest(t *testing.T, sp *Super, cfg stopDrainTimings) {
	t.Helper()
	stopDrainTimingsMu.Lock()
	stopDrainTimingsOverride[sp] = cfg
	stopDrainTimingsMu.Unlock()
	t.Cleanup(func() {
		stopDrainTimingsMu.Lock()
		delete(stopDrainTimingsOverride, sp)
		stopDrainTimingsMu.Unlock()
	})
}

func callSuperStopWithBody(t *testing.T, srv *Server, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/super/stop", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.superStop(rec, req)
	return rec
}

// stopDrainMockHerdr simulates a herdr daemon that records send_keys and
// workspace.close ordering while allowing tests to mutate pane status/screen
// live as a worker finishes its post-report closing reply.
type stopDrainMockHerdr struct {
	mu           sync.Mutex
	pane         gcMockPane
	closedWS     []string
	sentKeys     [][]string
	events       []string
	paneReadHook func(m *stopDrainMockHerdr)
}

func (m *stopDrainMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "agent.list":
		if m.pane.paneID == "" {
			return map[string]any{"agents": []any{}}, nil
		}
		a := map[string]any{
			"name":         m.pane.name,
			"pane_id":      m.pane.paneID,
			"workspace_id": m.pane.wsID,
			"agent_status": m.pane.status,
			"cwd":          m.pane.cwd,
		}
		if m.pane.kind != "" {
			a["agent"] = m.pane.kind
		}
		return map[string]any{"agents": []any{a}}, nil
	case "pane.list":
		if m.pane.paneID == "" {
			return map[string]any{"panes": []any{}}, nil
		}
		p := map[string]any{
			"pane_id":      m.pane.paneID,
			"workspace_id": m.pane.wsID,
			"agent_status": m.pane.status,
			"cwd":          m.pane.cwd,
		}
		if m.pane.kind != "" {
			p["agent"] = m.pane.kind
		}
		return map[string]any{"panes": []any{p}}, nil
	case "pane.read":
		if m.paneReadHook != nil {
			m.paneReadHook(m)
		}
		if m.pane.paneID == "" {
			return nil, &HerdrError{Code: "pane_not_found", Message: "gone"}
		}
		return map[string]any{"text": m.pane.screen}, nil
	case "pane.send_keys":
		var ks []string
		if raw, ok := params["keys"].([]any); ok {
			for _, x := range raw {
				if s, ok := x.(string); ok {
					ks = append(ks, s)
				}
			}
		}
		m.sentKeys = append(m.sentKeys, ks)
		m.events = append(m.events, "keys:"+strings.Join(ks, ","))
		return map[string]any{"ok": true}, nil
	case "workspace.close":
		wsID, _ := params["workspace_id"].(string)
		m.closedWS = append(m.closedWS, wsID)
		m.events = append(m.events, "close:"+wsID)
		if m.pane.wsID == wsID {
			m.pane.paneID = ""
		}
		return map[string]any{"ok": true}, nil
	default:
		return map[string]any{}, nil
	}
}

func (m *stopDrainMockHerdr) conn() *herdrConn {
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

func newStopDrainTestEnv(t *testing.T, mock *stopDrainMockHerdr) (*Server, *Super) {
	t.Helper()
	home := t.TempDir()
	h := &Herdr{
		local:      &Machine{ID: "", Name: "test-host", Home: home, Local: true, Online: true, Agents: []string{"claude", "codex", "agy"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{home: home, herdr: h}
	dir := filepath.Join(home, "calico")
	os.MkdirAll(dir, 0o700)
	sp := &Super{
		s:    srv,
		dir:  dir,
		bin:  "calico",
		st:   &State{Threads: map[string]*Thread{}, Workers: map[string]*Worker{}},
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
			gc:          workerGCState{startedAt: time.Now().Add(-10 * time.Minute)},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	srv.sup = sp
	return srv, sp
}

func writeAgyTranscriptFiles(t *testing.T, home, sessionID string, shortLines, fullLines []string) (shortPath, fullPath string) {
	t.Helper()
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatalf("mkdir agy logs: %v", err)
	}
	shortPath = filepath.Join(logsDir, "transcript.jsonl")
	fullPath = filepath.Join(logsDir, "transcript_full.jsonl")
	if shortLines != nil {
		if err := os.WriteFile(shortPath, []byte(strings.Join(shortLines, "\n")+"\n"), 0o600); err != nil {
			t.Fatalf("write transcript.jsonl: %v", err)
		}
	}
	if fullLines != nil {
		if err := os.WriteFile(fullPath, []byte(strings.Join(fullLines, "\n")+"\n"), 0o600); err != nil {
			t.Fatalf("write transcript_full.jsonl: %v", err)
		}
	}
	return shortPath, fullPath
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func TestSuperStopPostReportDrainsAgyReplyWithoutEscTruncation(t *testing.T) {
	t.Parallel()
	sessionID := "11111111-2222-3333-4444-555555555555"
	mock := &stopDrainMockHerdr{
		pane: gcMockPane{
			name:   "wk-release",
			paneID: "w1:p1",
			wsID:   "w1",
			kind:   "agy",
			status: "working",
			cwd:    "/tmp/project",
			screen: "⠋ Writing final summary… (12s · esc to cancel)\n",
		},
	}
	srv, sp := newStopDrainTestEnv(t, mock)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{
		freshWindow: 90 * time.Second,
		maxWait:     2 * time.Second,
		poll:        15 * time.Millisecond,
		idleSettle:  60 * time.Millisecond,
		escSettle:   5 * time.Millisecond,
	})

	preLines := []string{
		`{"step_index":0,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-03T02:34:39Z","content":"Run release checks and report."}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-03T02:45:37Z","content":"Reporting status.","tool_calls":[{"name":"run_command","args":{"CommandLine":"calico report \"all checks passed\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-03T02:45:43Z","content":"Command exited with code 0.\n{\"ok\":true}"}`,
	}
	shortPath, fullPath := writeAgyTranscriptFiles(t, srv.home, sessionID, preLines, preLines)

	sp.mu.Lock()
	sp.st.Workers["wk-release"] = &Worker{
		Name:        "wk-release",
		Kind:        "antigravity",
		Cwd:         "/tmp/project",
		Task:        "Run release checks",
		Thread:      mainThread,
		PaneID:      "w1:p1",
		WorkspaceID: "w1",
		Session:     sessionID,
		CreatedBy:   routerName,
		CreatedAt:   time.Now().Add(-5 * time.Minute),
		Status:      "working",
	}
	sp.mu.Unlock()

	if err := sp.Report("wk-release", "Release verified and ready."); err != nil {
		t.Fatalf("Report: %v", err)
	}

	fullReply := "Release checks finished cleanly.\n\n### Summary\n- **API health**: 200 OK\n- **Page verification**: " + strings.Repeat("all checks passed cleanly; ", 140) + "**done**."
	finalPayload, _ := json.Marshal(map[string]any{
		"step_index": 3,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"content":    fullReply,
	})

	// Simulate Antigravity finishing its closing stream 60ms after superStop starts.
	var stream sync.WaitGroup
	t.Cleanup(stream.Wait) // the stop may settle on the first file, before the second is written
	stream.Go(func() {
		time.Sleep(60 * time.Millisecond)
		appendLine(t, fullPath, string(finalPayload))
		appendLine(t, shortPath, string(finalPayload))
		mock.mu.Lock()
		mock.pane.status = "idle"
		mock.pane.screen = "> \n? for shortcuts\n"
		mock.mu.Unlock()
	})

	rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-release"})
	if rec.Code != 200 {
		t.Fatalf("superStop status=%d body=%s", rec.Code, rec.Body.String())
	}

	mock.mu.Lock()
	sentKeys := append([][]string(nil), mock.sentKeys...)
	closedWS := append([]string(nil), mock.closedWS...)
	mock.mu.Unlock()

	if len(sentKeys) != 0 {
		t.Fatalf("expected zero Esc interrupts when post-report reply settled cleanly, got sentKeys=%v", sentKeys)
	}
	if !slices.Contains(closedWS, "w1") {
		t.Fatalf("expected workspace w1 to be closed after drain, got closedWS=%v", closedWS)
	}

	// Verify the worker drawer transcript endpoint returns the complete closing reply.
	req := httptest.NewRequest(http.MethodGet, "/api/transcript?kind=antigravity&session="+sessionID, nil)
	trec := httptest.NewRecorder()
	srv.getTranscript(trec, req)
	if trec.Code != 200 {
		t.Fatalf("getTranscript status=%d body=%s", trec.Code, trec.Body.String())
	}
	var resp struct {
		Messages []*Message `json:"messages"`
	}
	if err := json.Unmarshal(trec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode transcript response: %v", err)
	}
	var lastAssistant *Message
	for _, m := range resp.Messages {
		if m.Kind == "assistant" {
			lastAssistant = m
		}
	}
	if lastAssistant == nil || lastAssistant.Text != fullReply {
		t.Fatalf("expected untruncated final reply (%d bytes), got %+v", len(fullReply), lastAssistant)
	}
	if lastAssistant.Status == "canceled" {
		t.Fatalf("final reply must not be marked canceled: %+v", lastAssistant)
	}
}

func TestSuperStopPostReportBridgesBriefIdleFlickerOnPendingAgyTranscript(t *testing.T) {
	t.Parallel()
	sessionID := "22222222-3333-4444-5555-666666666666"
	var reads int
	mock := &stopDrainMockHerdr{
		pane: gcMockPane{
			name:   "wk-flicker",
			paneID: "w2:p1",
			wsID:   "w2",
			kind:   "agy",
			status: "idle", // momentary idle flicker right after tool result
			cwd:    "/tmp/project",
			screen: "> \n",
		},
	}
	srv, sp := newStopDrainTestEnv(t, mock)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{
		freshWindow: 90 * time.Second,
		maxWait:     2 * time.Second,
		poll:        15 * time.Millisecond,
		idleSettle:  120 * time.Millisecond,
		escSettle:   5 * time.Millisecond,
	})

	preLines := []string{
		`{"step_index":0,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-03T02:34:39Z","content":"Task brief"}`,
		`{"step_index":1,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-03T02:45:43Z","content":"{\"ok\":true}"}`,
	}
	shortPath, fullPath := writeAgyTranscriptFiles(t, srv.home, sessionID, preLines, preLines)

	replyText := "All verification items completed cleanly with **balanced bold**."
	finalLine, _ := json.Marshal(map[string]any{
		"step_index": 2,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"content":    replyText,
	})
	var stream sync.WaitGroup
	t.Cleanup(stream.Wait)
	mock.paneReadHook = func(m *stopDrainMockHerdr) {
		reads++
		if reads == 2 {
			// Transition back to working while streaming closing reply.
			m.pane.status = "working"
			m.pane.screen = "⠋ Streaming reply… (esc to cancel)\n"
			stream.Go(func() {
				time.Sleep(45 * time.Millisecond)
				appendLine(t, fullPath, string(finalLine))
				appendLine(t, shortPath, string(finalLine))
				m.mu.Lock()
				m.pane.status = "idle"
				m.pane.screen = "> \n? for shortcuts\n"
				m.mu.Unlock()
			})
		}
	}

	sp.mu.Lock()
	sp.st.Workers["wk-flicker"] = &Worker{
		Name:        "wk-flicker",
		Kind:        "antigravity",
		Cwd:         "/tmp/project",
		Thread:      mainThread,
		PaneID:      "w2:p1",
		WorkspaceID: "w2",
		Session:     sessionID,
		CreatedBy:   routerName,
		CreatedAt:   time.Now().Add(-3 * time.Minute),
		Status:      "working",
	}
	sp.mu.Unlock()

	if err := sp.Report("wk-flicker", "Done."); err != nil {
		t.Fatalf("Report: %v", err)
	}

	rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-flicker"})
	if rec.Code != 200 {
		t.Fatalf("superStop status=%d body=%s", rec.Code, rec.Body.String())
	}

	mock.mu.Lock()
	sentKeys := append([][]string(nil), mock.sentKeys...)
	closedWS := append([]string(nil), mock.closedWS...)
	mock.mu.Unlock()

	if len(sentKeys) != 0 {
		t.Fatalf("idle flicker before closing reply should not trigger Esc, got sentKeys=%v", sentKeys)
	}
	if !slices.Contains(closedWS, "w2") {
		t.Fatalf("expected w2 closed, got %v", closedWS)
	}
	tr := newTranscript(shortPath, "agy")
	tr.update()
	msgs := tr.view()
	if len(msgs) == 0 || msgs[len(msgs)-1].Text != replyText {
		t.Fatalf("expected complete closing reply %q, got %+v", replyText, msgs)
	}
}

func TestSuperStopDrainGuardsForceStaleFollowUpTimeoutAndConcurrent(t *testing.T) {
	t.Parallel()

	t.Run("force_skips_drain", func(t *testing.T) {
		t.Parallel()
		mock := &stopDrainMockHerdr{
			pane: gcMockPane{name: "wk-force", paneID: "w3:p1", wsID: "w3", kind: "agy", status: "working", cwd: "/tmp/p"},
		}
		srv, sp := newStopDrainTestEnv(t, mock)
		setStopDrainTimingsForTest(t, sp, stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  60 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		})
		sp.mu.Lock()
		sp.st.Workers["wk-force"] = &Worker{
			Name: "wk-force", Kind: "antigravity", Cwd: "/tmp/p", Thread: mainThread,
			PaneID: "w3:p1", WorkspaceID: "w3", CreatedBy: routerName,
			CreatedAt: time.Now().Add(-time.Minute), Status: "working",
			ReportAt: time.Now(), LastReport: "done",
		}
		sp.mu.Unlock()

		start := time.Now()
		rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-force", "force": true})
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("force stop should not wait for drain, took %v", elapsed)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 1 || !slices.Equal(mock.sentKeys[0], []string{"esc"}) {
			t.Fatalf("force stop should send esc immediately, got %v", mock.sentKeys)
		}
	})

	t.Run("stale_report_skips_drain", func(t *testing.T) {
		t.Parallel()
		mock := &stopDrainMockHerdr{
			pane: gcMockPane{name: "wk-stale", paneID: "w4:p1", wsID: "w4", kind: "agy", status: "working", cwd: "/tmp/p"},
		}
		srv, sp := newStopDrainTestEnv(t, mock)
		setStopDrainTimingsForTest(t, sp, stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  60 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		})
		sp.mu.Lock()
		sp.st.Workers["wk-stale"] = &Worker{
			Name: "wk-stale", Kind: "antigravity", Cwd: "/tmp/p", Thread: mainThread,
			PaneID: "w4:p1", WorkspaceID: "w4", CreatedBy: routerName,
			CreatedAt: time.Now().Add(-10 * time.Minute), Status: "working",
			ReportAt: time.Now().Add(-5 * time.Minute), LastReport: "earlier update",
		}
		sp.mu.Unlock()

		start := time.Now()
		rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-stale"})
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("stale report should not drain, took %v", elapsed)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 1 || !slices.Equal(mock.sentKeys[0], []string{"esc"}) {
			t.Fatalf("stale report stop should send esc, got %v", mock.sentKeys)
		}
	})

	t.Run("followup_trigger_after_report_skips_drain", func(t *testing.T) {
		t.Parallel()
		mock := &stopDrainMockHerdr{
			pane: gcMockPane{name: "wk-next", paneID: "w5:p1", wsID: "w5", kind: "agy", status: "working", cwd: "/tmp/p"},
		}
		srv, sp := newStopDrainTestEnv(t, mock)
		setStopDrainTimingsForTest(t, sp, stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  60 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		})
		reportAt := time.Now().Add(-5 * time.Second)
		sp.mu.Lock()
		sp.st.Workers["wk-next"] = &Worker{
			Name: "wk-next", Kind: "antigravity", Cwd: "/tmp/p", Thread: mainThread,
			PaneID: "w5:p1", WorkspaceID: "w5", CreatedBy: routerName,
			CreatedAt: time.Now().Add(-2 * time.Minute), Status: "working",
			ReportAt: reportAt, LastReport: "phase 1 done",
		}
		sp.st.Triggers = append(sp.st.Triggers, &Trigger{
			ID:      "t-followup",
			Source:  "router",
			Thread:  mainThread,
			Text:    "start phase 2",
			At:      reportAt.Add(2 * time.Second),
			Status:  "delivered",
			Targets: []string{"wk-next"},
		})
		sp.mu.Unlock()

		start := time.Now()
		rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-next"})
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("follow-up task after report should not drain, took %v", elapsed)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 1 || !slices.Equal(mock.sentKeys[0], []string{"esc"}) {
			t.Fatalf("follow-up stop should send esc, got %v", mock.sentKeys)
		}
	})

	t.Run("drain_timeout_falls_back_to_esc_and_close", func(t *testing.T) {
		t.Parallel()
		mock := &stopDrainMockHerdr{
			pane: gcMockPane{name: "wk-stuck", paneID: "w6:p1", wsID: "w6", kind: "agy", status: "working", cwd: "/tmp/p"},
		}
		srv, sp := newStopDrainTestEnv(t, mock)
		setStopDrainTimingsForTest(t, sp, stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     80 * time.Millisecond,
			poll:        15 * time.Millisecond,
			idleSettle:  40 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		})
		sp.mu.Lock()
		sp.st.Workers["wk-stuck"] = &Worker{
			Name: "wk-stuck", Kind: "antigravity", Cwd: "/tmp/p", Thread: mainThread,
			PaneID: "w6:p1", WorkspaceID: "w6", CreatedBy: routerName,
			CreatedAt: time.Now().Add(-2 * time.Minute), Status: "working",
			ReportAt: time.Now(), LastReport: "progress update",
		}
		sp.mu.Unlock()

		start := time.Now()
		rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-stuck"})
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
			t.Fatalf("expected bounded drain wait before fallback Esc, elapsed=%v", elapsed)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 1 || !slices.Equal(mock.sentKeys[0], []string{"esc"}) {
			t.Fatalf("timed-out drain should fall back to esc, got %v", mock.sentKeys)
		}
		if !slices.Contains(mock.closedWS, "w6") {
			t.Fatalf("expected w6 closed after timeout, got %v", mock.closedWS)
		}
	})

	t.Run("concurrent_stop_waits_for_active_drain", func(t *testing.T) {
		t.Parallel()
		sessionID := "33333333-4444-5555-6666-777777777777"
		mock := &stopDrainMockHerdr{
			pane: gcMockPane{name: "wk-race", paneID: "w7:p1", wsID: "w7", kind: "agy", status: "working", cwd: "/tmp/p"},
		}
		srv, sp := newStopDrainTestEnv(t, mock)
		setStopDrainTimingsForTest(t, sp, stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  60 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		})
		preLines := []string{
			`{"step_index":0,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-03T02:45:43Z","content":"{\"ok\":true}"}`,
		}
		shortPath, fullPath := writeAgyTranscriptFiles(t, srv.home, sessionID, preLines, preLines)

		sp.mu.Lock()
		sp.st.Workers["wk-race"] = &Worker{
			Name: "wk-race", Kind: "antigravity", Cwd: "/tmp/p", Thread: mainThread,
			PaneID: "w7:p1", WorkspaceID: "w7", Session: sessionID, CreatedBy: routerName,
			CreatedAt: time.Now().Add(-2 * time.Minute), Status: "working",
			ReportAt: time.Now(), LastReport: "finished",
		}
		sp.mu.Unlock()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-race"}); rec.Code != 200 {
				t.Errorf("first stop status=%d", rec.Code)
			}
		}()
		time.Sleep(25 * time.Millisecond)
		go func() {
			defer wg.Done()
			if rec := callSuperStopWithBody(t, srv, map[string]any{"worker": "wk-race"}); rec.Code != 200 {
				t.Errorf("second stop status=%d", rec.Code)
			}
		}()

		// Finish final reply 70ms after first stop started; second stop must NOT have closed w7 early.
		time.Sleep(55 * time.Millisecond)
		mock.mu.Lock()
		earlyClosed := len(mock.closedWS)
		mock.mu.Unlock()
		if earlyClosed != 0 {
			t.Fatalf("concurrent duplicate stop closed workspace prematurely before drain settled")
		}
		doneLine, _ := json.Marshal(map[string]any{
			"step_index": 1,
			"source":     "MODEL",
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": time.Now().UTC().Format(time.RFC3339),
			"content":    "Clean closing reply.",
		})
		appendLine(t, fullPath, string(doneLine))
		appendLine(t, shortPath, string(doneLine))
		mock.mu.Lock()
		mock.pane.status = "idle"
		mock.mu.Unlock()

		wg.Wait()
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 0 {
			t.Fatalf("expected no Esc sent during coordinated concurrent stop, got %v", mock.sentKeys)
		}
	})
}

func TestAgyTranscriptLiveUpgradeFromCompactToFullAndEarlierOffset(t *testing.T) {
	t.Parallel()

	t.Run("live_upgrade_replaces_truncated_compact_content", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		shortPath := filepath.Join(dir, "transcript.jsonl")
		fullPath := filepath.Join(dir, "transcript_full.jsonl")

		truncatedContent := "First part of reply - **section"
		fullContent := "First part of reply - **section complete**: " + strings.Repeat("detailed findings ", 180) + "end."

		shortLine, _ := json.Marshal(map[string]any{
			"step_index":       1,
			"source":           "MODEL",
			"type":             "PLANNER_RESPONSE",
			"status":           "DONE",
			"created_at":       "2026-12-03T02:45:43Z",
			"truncated_fields": []string{"content"},
			"content":          truncatedContent,
		})
		fullLine, _ := json.Marshal(map[string]any{
			"step_index": 1,
			"source":     "MODEL",
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-03T02:45:43Z",
			"content":    fullContent,
		})

		// Initially only compact transcript.jsonl exists.
		if err := os.WriteFile(shortPath, append(shortLine, '\n'), 0o600); err != nil {
			t.Fatalf("write short: %v", err)
		}
		tr := newTranscript(shortPath, "agy")
		if tr.path != shortPath {
			t.Fatalf("expected initial path %s, got %s", shortPath, tr.path)
		}
		var syncer msgSync
		if !tr.update() {
			t.Fatalf("expected initial update true")
		}
		p1 := syncer.patch(tr)
		if p1 == nil || len(p1.Msgs) != 1 || p1.Msgs[0].Text != truncatedContent {
			t.Fatalf("unexpected initial patch: %+v", p1)
		}

		// Sibling transcript_full.jsonl appears later; next update() upgrades seamlessly.
		if err := os.WriteFile(fullPath, append(fullLine, '\n'), 0o600); err != nil {
			t.Fatalf("write full: %v", err)
		}
		if !tr.update() {
			t.Fatalf("expected upgrade update() to report changed")
		}
		if tr.path != fullPath {
			t.Fatalf("expected upgraded path %s, got %s", fullPath, tr.path)
		}
		p2 := syncer.patch(tr)
		if p2 == nil {
			t.Fatalf("expected non-nil patch after upgrade to full transcript")
		}
		var gotText string
		if p2.Pos != nil && *p2.Pos == 0 && p2.AppendText != "" {
			gotText = truncatedContent + p2.AppendText
		} else if len(p2.Msgs) == 1 {
			gotText = p2.Msgs[0].Text
		} else {
			t.Fatalf("expected patch to deliver full content (%d bytes), got %+v", len(fullContent), p2)
		}
		if gotText != fullContent {
			t.Fatalf("reconstructed upgraded text len=%d, want %d", len(gotText), len(fullContent))
		}
	})

	t.Run("earlierMessages_stats_full_file_when_given_compact_path", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		shortPath := filepath.Join(dir, "transcript.jsonl")
		fullPath := filepath.Join(dir, "transcript_full.jsonl")

		var shortBuf, fullBuf bytes.Buffer
		// Write 80 assistant messages where full lines are ~4KB each (>320KB total)
		// while compact lines are ~100 bytes each (~8KB total), a message of mine
		// before every tenth: pages are whole turns.
		for i := 0; i < 80; i++ {
			if i%10 == 0 {
				ul, _ := json.Marshal(map[string]any{"type": "USER_INPUT", "source": "USER_EXPLICIT", "content": fmt.Sprintf("<USER_REQUEST>\nask-%02d\n</USER_REQUEST>", i)})
				shortBuf.Write(append(ul, '\n'))
				fullBuf.Write(append(ul, '\n'))
			}
			sl, _ := json.Marshal(map[string]any{
				"step_index": i,
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"status":     "DONE",
				"content":    fmt.Sprintf("msg-%02d short", i),
			})
			fl, _ := json.Marshal(map[string]any{
				"step_index": i,
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"status":     "DONE",
				"content":    fmt.Sprintf("msg-%02d full %s", i, strings.Repeat("x", 4000)),
			})
			shortBuf.Write(sl)
			shortBuf.WriteByte('\n')
			fullBuf.Write(fl)
			fullBuf.WriteByte('\n')
		}
		if err := os.WriteFile(shortPath, shortBuf.Bytes(), 0o600); err != nil {
			t.Fatalf("write short: %v", err)
		}
		if err := os.WriteFile(fullPath, fullBuf.Bytes(), 0o600); err != nil {
			t.Fatalf("write full: %v", err)
		}

		tr := newTranscript(shortPath, "agy")
		tr.openTail()
		before := tr.earlierCursor()
		shortFI, _ := os.Stat(shortPath)
		if before <= shortFI.Size() {
			t.Fatalf("test setup invariant failed: expected full cursor %d > short file size %d", before, shortFI.Size())
		}

		// Calling earlierMessages with shortPath (just like history.go does) must
		// stat transcript_full.jsonl and return msg-19 right before msg-20, in
		// the whole turn of ask-10.
		older, _ := earlierMessages(shortPath, "agy", 0, before, 10)
		if len(older) != 11 || older[0].Kind != "user" || older[0].Text != "ask-10" {
			t.Fatalf("expected the turn of ask-10, got %s", shownKinds(older))
		}
		if !strings.HasPrefix(older[len(older)-1].Text, "msg-19 full ") {
			t.Fatalf("expected last earlier message to be msg-19 full, got %q", clip(older[len(older)-1].Text, 40))
		}
	})

	t.Run("canceled_status_and_full_only_lookup", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sessionID := "44444444-5555-6666-7777-888888888888"
		canceledLine := `{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"CANCELED","created_at":"2026-12-03T02:45:43Z","content":"Partial reply - **cut"}`
		_, fullPath := writeAgyTranscriptFiles(t, home, sessionID, nil, []string{canceledLine})

		srv := &Server{home: home}
		gotPath, gotFmt := srv.findTranscript("agy", "id", sessionID, "", "")
		if gotPath != fullPath || gotFmt != "agy" {
			t.Fatalf("findTranscript full-only fallback = (%q, %q), want (%q, agy)", gotPath, gotFmt, fullPath)
		}
		tr := newTranscript(gotPath, gotFmt)
		tr.update()
		msgs := tr.view()
		if len(msgs) != 1 || msgs[0].Kind != "assistant" || msgs[0].Status != "canceled" || msgs[0].Text != "Partial reply - **cut" {
			t.Fatalf("unexpected canceled message parse: %+v", msgs)
		}
	})
}

func TestParseStopCLI(t *testing.T) {
	t.Parallel()
	b1, err := parseStop([]string{"wk-1"})
	if err != nil || b1["worker"] != "wk-1" || b1["force"] != nil {
		t.Fatalf("parseStop basic = (%v, %v)", b1, err)
	}
	b2, err := parseStop([]string{"--force", "wk-2"})
	if err != nil || b2["worker"] != "wk-2" || b2["force"] != true {
		t.Fatalf("parseStop --force first = (%v, %v)", b2, err)
	}
	b3, err := parseStop([]string{"wk-3", "--force"})
	if err != nil || b3["worker"] != "wk-3" || b3["force"] != true {
		t.Fatalf("parseStop --force trailing = (%v, %v)", b3, err)
	}
	if _, err := parseStop(nil); err == nil {
		t.Fatalf("expected error on missing worker arg")
	}
}
