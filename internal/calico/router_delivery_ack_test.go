package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type routerAckMockHerdr struct {
	mu       sync.Mutex
	pane     workerErrMockPane
	session  string
	notReady bool
	columns  int
	prompts  []struct{ target, text string }
	pastes   []struct{ pane, text string }
	sentKeys []struct {
		pane string
		keys []string
	}
	onPrompt   func(callNum int, target, text string)
	onSendKeys func(pane string, keys []string)
	promptErr  error
	sendKeyErr error
}

func (m *routerAckMockHerdr) conn() *herdrConn {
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

func (m *routerAckMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	switch method {
	case "workspace.list":
		p := m.pane
		m.mu.Unlock()
		return map[string]any{"workspaces": []map[string]any{
			{"workspace_id": p.wsID, "label": p.name, "number": 1},
		}}, nil
	case "agent.list":
		p := m.pane
		sess := m.session
		ready := !m.notReady
		m.mu.Unlock()
		ag := map[string]any{
			"name":              p.name,
			"pane_id":           p.paneID,
			"workspace_id":      p.wsID,
			"agent":             p.kind,
			"agent_status":      p.status,
			"cwd":               p.cwd,
			"interactive_ready": ready,
		}
		if sess != "" {
			ag["agent_session"] = map[string]any{"kind": "id", "value": sess}
			ag["session"] = map[string]any{"kind": "id", "value": sess}
		}
		return map[string]any{"agents": []map[string]any{ag}}, nil
	case "pane.list":
		p := m.pane
		m.mu.Unlock()
		return map[string]any{"panes": []map[string]any{{
			"pane_id":      p.paneID,
			"workspace_id": p.wsID,
			"agent":        p.kind,
			"agent_status": p.status,
			"cwd":          p.cwd,
		}}}, nil
	case "pane.read":
		p := m.pane
		m.mu.Unlock()
		return map[string]any{"read": map[string]any{"text": p.screen, "revision": 1}}, nil
	case "pane.layout":
		pane, columns := m.pane.paneID, m.columns
		m.mu.Unlock()
		return map[string]any{"layout": map[string]any{"panes": []map[string]any{
			{"pane_id": pane, "rect": Rect{Width: columns, Height: 40}},
		}}}, nil
	case "agent.prompt":
		target, _ := params["target"].(string)
		text, _ := params["text"].(string)
		m.prompts = append(m.prompts, struct{ target, text string }{target: target, text: text})
		n := len(m.prompts)
		cb := m.onPrompt
		err := m.promptErr
		m.mu.Unlock()
		if cb != nil {
			cb(n, target, text)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "pane.send_text":
		m.pastes = append(m.pastes, struct{ pane, text string }{
			pane: stringVal(params["pane_id"]), text: stringVal(params["text"]),
		})
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	case "pane.send_keys":
		pane, _ := params["pane_id"].(string)
		var keys []string
		if raw, ok := params["keys"].([]any); ok {
			for _, k := range raw {
				keys = append(keys, fmt.Sprint(k))
			}
		}
		m.sentKeys = append(m.sentKeys, struct {
			pane string
			keys []string
		}{pane: pane, keys: keys})
		cb := m.onSendKeys
		err := m.sendKeyErr
		m.mu.Unlock()
		if cb != nil {
			cb(pane, keys)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	default:
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil
	}
}

func (m *routerAckMockHerdr) setStatusScreen(status, screen string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if status != "" {
		m.pane.status = status
	}
	m.pane.screen = screen
}

func (m *routerAckMockHerdr) promptCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.prompts)
}

func (m *routerAckMockHerdr) promptTexts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.prompts))
	for i, p := range m.prompts {
		out[i] = p.text
	}
	return out
}

func (m *routerAckMockHerdr) enterCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, k := range m.sentKeys {
		if slices.Contains(k.keys, "enter") {
			n++
		}
	}
	return n
}

func newRouterAckTestEnv(t *testing.T, kind, status, screen string, withClaudeTranscript bool) (*Server, *Super, *routerAckMockHerdr, string) {
	t.Helper()
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	routerDir := filepath.Join(home, "router")
	if err := os.MkdirAll(routerDir, 0o755); err != nil {
		t.Fatalf("mkdir routerDir: %v", err)
	}

	sessID := ""
	logPath := ""
	if withClaudeTranscript {
		sessID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		if kinds[strings.ToLower(strings.TrimSpace(kind))] == "agy" {
			logPath = filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessID, ".system_generated", "logs", "transcript.jsonl")
			if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
				t.Fatalf("mkdir agy log dir: %v", err)
			}
		} else {
			projDir := filepath.Join(claudeDir, "projects", claudeProjectSlug(routerDir))
			if err := os.MkdirAll(projDir, 0o755); err != nil {
				t.Fatalf("mkdir projDir: %v", err)
			}
			logPath = filepath.Join(projDir, sessID+".jsonl")
		}
	}

	mock := &routerAckMockHerdr{
		pane: workerErrMockPane{
			name:   routerName,
			paneID: "r1:p1",
			wsID:   "r1",
			kind:   kind,
			status: status,
			cwd:    routerDir,
			screen: screen,
		},
		session: sessID,
	}
	h := newHerdr(filepath.Join(home, "unused.sock"), "test-host", home)
	h.local.conn = mock.conn()
	srv := &Server{herdr: h, home: home}
	st := defaultState(home)
	st.Settings.RouterKind = kind
	st.Settings.WorkerIdleGCMinutes = -1
	st.Settings.StallMinutes = 0
	st.Settings.DreamAt = "off"
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  home,
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
		deliveryQueue: deliveryQueue{
			sayDedup:               map[string]sayReceipt{},
			routerAckDelay:         25 * time.Millisecond,
			routerDebounceDisabled: true, // ack tests drive immediate synchronous tick() steps directly
		},
	}
	srv.sup = sp
	t.Cleanup(func() {
		sp.waitMemorySnapshots(context.Background())
		sp.cancelRouterRetry()
	})
	return srv, sp, mock, logPath
}

func appendRouterUserLog(t *testing.T, logPath, text string, ts time.Time) {
	t.Helper()
	var payload map[string]any
	if strings.HasSuffix(logPath, "transcript.jsonl") {
		payload = map[string]any{
			"type":       "USER_INPUT",
			"source":     "USER_EXPLICIT",
			"created_at": ts.Format(time.RFC3339Nano),
			"content":    text,
		}
	} else {
		payload = map[string]any{
			"type":      "user",
			"timestamp": ts.Format(time.RFC3339Nano),
			"message":   map[string]any{"role": "user", "content": text},
		}
	}
	line, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal user line: %v", err)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

func TestRouterDeliveryAck_EmptyComposerAutoRedeliverSucceeds(t *testing.T) {
	ctx := context.Background()
	// Include a prior turn's prompt in scrollback above an empty active composer
	// to verify we do not misclassify an empty composer as an unsent prompt.
	emptyComposer := "❯ [calico] 1 new event\n● Done.\n❯ \n  ? for shortcuts"
	_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", emptyComposer, true)
	appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior turn", time.Now().Add(-time.Minute))

	mock.onPrompt = func(callNum int, _, text string) {
		// Attempt 1 is silently dropped by the PTY; attempt 2 is consumed.
		if callNum == 2 {
			appendRouterUserLog(t, logPath, text, time.Now())
		}
	}

	trig := sp.Ingest("chat", mainThread, "you", "check status", "", "", "")
	if trig == nil {
		t.Fatal("expected trigger")
	}

	// Tick 1: initial delivery succeeds at herdr level but agent does not consume it.
	sp.tick(ctx)
	if mock.promptCount() != 1 {
		t.Fatalf("after tick 1 prompts = %d, want 1", mock.promptCount())
	}
	sp.mu.Lock()
	ackLen := len(sp.routerPendingAck)
	preCnt := 0
	if ackLen > 0 {
		preCnt = sp.routerPendingAck[0].PreUserCnt
	}
	sp.mu.Unlock()
	if ackLen != 1 || preCnt != 1 {
		t.Fatalf("pending ack after deliver = len:%d preUserCnt:%d, want 1/1", ackLen, preCnt)
	}

	// Wait past routerAckDelay -> Tick 2 detects unconsumed empty composer and auto re-delivers.
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.enterCount() != 0 {
		t.Fatalf("empty composer must not waste a send-enter, got %d enters", mock.enterCount())
	}
	if mock.promptCount() != 2 {
		t.Fatalf("expected automatic re-delivery on tick 2, got prompts=%d", mock.promptCount())
	}

	// Tick 3: retry wrote #<trig.ID> to transcript -> ack confirmed and cleared.
	sp.tick(ctx)
	sp.mu.Lock()
	remaining := len(sp.routerPendingAck)
	entries := len(sp.st.Entries)
	sp.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected pending ack cleared after retry consumption, still have %d", remaining)
	}
	if entries != 0 {
		t.Fatalf("successful silent auto-retry should emit 0 error entries, got %d", entries)
	}

	// Subsequent ticks past routerAckDelay must never duplicate delivery.
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.promptCount() != 2 {
		t.Fatalf("must not re-deliver after confirmation, got prompts=%d", mock.promptCount())
	}
}

func TestRouterDeliveryAck_SwallowedEnterSendsSingleEnterAndConfirms(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
	appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))

	var lastPromptText string
	mock.onPrompt = func(callNum int, _, text string) {
		lastPromptText = text
		// Simulate Enter swallowed: pasted text stays sitting in the composer box.
		mock.setStatusScreen("idle", "● Done.\n❯ [calico] 1 new event\n  ? for shortcuts")
	}
	mock.onSendKeys = func(_ string, keys []string) {
		if slices.Contains(keys, "enter") {
			appendRouterUserLog(t, logPath, lastPromptText, time.Now())
			mock.setStatusScreen("idle", "● Working done.\n❯ \n  ? for shortcuts")
		}
	}

	trig := sp.Ingest("chat", mainThread, "you", "run tests", "", "", "")
	sp.tick(ctx)
	if mock.promptCount() != 1 || trig.Status != "delivered" {
		t.Fatalf("initial delivery failed: prompts=%d status=%q", mock.promptCount(), trig.Status)
	}

	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.enterCount() != 1 {
		t.Fatalf("expected 1 supplemental Enter, got %d", mock.enterCount())
	}
	if mock.promptCount() != 1 {
		t.Fatalf("supplemental Enter must not duplicate Prompt, got prompts=%d", mock.promptCount())
	}

	// Next tick observes transcript updated by the supplemental Enter and clears ack.
	sp.tick(ctx)
	sp.mu.Lock()
	remaining := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected pending ack cleared after Enter confirmation, got %d", remaining)
	}
	if mock.promptCount() != 1 || mock.enterCount() != 1 {
		t.Fatalf("unexpected extra actions after confirmation: prompts=%d enters=%d", mock.promptCount(), mock.enterCount())
	}

	// If a supplemental Enter does not submit the draft, a second timeout must
	// escalate to Prompt re-delivery instead of looping send_keys(enter).
	t.Run("second timeout after enterSent escalates to Prompt retry", func(t *testing.T) {
		_, sp2, mock2, logPath2 := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
		appendRouterUserLog(t, logPath2, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))
		mock2.onPrompt = func(callNum int, _, text string) {
			if callNum == 1 {
				mock2.setStatusScreen("idle", "● Done.\n❯ [calico] 1 new event\n  ? for shortcuts")
			} else {
				appendRouterUserLog(t, logPath2, text, time.Now())
				mock2.setStatusScreen("idle", "● Done.\n❯ \n  ? for shortcuts")
			}
		}

		sp2.Ingest("chat", mainThread, "you", "retry after stuck enter", "", "", "")
		sp2.tick(ctx)
		time.Sleep(35 * time.Millisecond)
		sp2.tick(ctx) // sends 1 Enter; screen remains stuck
		if mock2.enterCount() != 1 || mock2.promptCount() != 1 {
			t.Fatalf("after enter timeout: enters=%d prompts=%d, want 1/1", mock2.enterCount(), mock2.promptCount())
		}

		time.Sleep(35 * time.Millisecond)
		sp2.tick(ctx) // enterSent is already true -> escalates to Prompt retry #1
		if mock2.enterCount() != 1 || mock2.promptCount() != 2 {
			t.Fatalf("after escalation: enters=%d prompts=%d, want 1/2", mock2.enterCount(), mock2.promptCount())
		}
		sp2.tick(ctx)
		sp2.mu.Lock()
		rem := len(sp2.routerPendingAck)
		sp2.mu.Unlock()
		if rem != 0 {
			t.Fatalf("expected ack cleared after escalated retry, got %d", rem)
		}
	})
}

func TestRouterDeliveryAck_BlocksRouterSettledPrematureQuietTurn(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "● Done.\n❯ \n  ? for shortcuts", true)
	appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))

	trig := sp.Ingest("chat", mainThread, "you", "status please", "", "", "")
	sp.tick(ctx)

	// Backdate routerAskedAt past routerSettled's 4s gate while ack is still pending.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.routerPendingAck[0].DeliveredAt = time.Now() // not yet due for retry
	sp.mu.Unlock()

	sp.routerSettled(ctx, "r1:p1")

	sp.mu.Lock()
	asked := sp.routerAskedAt
	askedChat := sp.routerAskedChat
	turnTrigs := append([]string(nil), sp.routerTurnTriggers...)
	ackLen := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if asked.IsZero() || !askedChat || !slices.Contains(turnTrigs, trig.ID) || ackLen != 1 {
		t.Fatalf("routerSettled prematurely cleared state while pendingAck existed: askedZero=%v askedChat=%v triggers=%v ackLen=%d",
			asked.IsZero(), askedChat, turnTrigs, ackLen)
	}

	// Once transcript confirms consumption, verifyRouterPendingAck clears ack and
	// routerSettled is free to settle normally.
	appendRouterUserLog(t, logPath, mock.promptTexts()[0], time.Now())
	sp.tick(ctx)

	sp.mu.Lock()
	askedAfter := sp.routerAskedAt
	ackAfter := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if ackAfter != 0 || !askedAfter.IsZero() {
		t.Fatalf("expected ack cleared and routerSettled to finish after consumption: ack=%d askedZero=%v", ackAfter, askedAfter.IsZero())
	}

	// Screen error handoff: if an API error appears before transcript confirmation,
	// verifyRouterPendingAck hands off to routerSettled's existing error chain.
	sp.routerQuickRetryWaits = []time.Duration{time.Minute}
	sp.routerRetryWaits = []time.Duration{time.Minute}
	mock.setStatusScreen("idle", "Reply with `calico reply`.\nAPI Error: 503 Service Unavailable\n❯ \n")
	sp.Ingest("chat", mainThread, "you", "trigger error handoff", "", "", "")
	sp.tick(ctx)
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.routerPendingAck[0].DeliveredAt = time.Now().Add(-time.Second)
	sp.mu.Unlock()

	sp.tick(ctx)
	sp.mu.Lock()
	retrying := sp.routerRetrying
	retries := sp.routerRetries
	ackAfterErr := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if ackAfterErr != 0 || !retrying || retries != 1 {
		t.Fatalf("expected screen error handoff to routerSettled retry chain: ack=%d retrying=%v retries=%d", ackAfterErr, retrying, retries)
	}
}

func TestRouterDeliveryAck_ExhaustedRetriesRequeueAndAlert(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
	appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))

	trig := sp.Ingest("chat", mainThread, "you", "important command", "", "", "")

	// Tick 1: initial delivery (attempt 0).
	sp.tick(ctx)
	if mock.promptCount() != 1 || trig.Status != "delivered" {
		t.Fatalf("initial delivery: prompts=%d status=%q", mock.promptCount(), trig.Status)
	}

	// Tick 2: retry 1/2.
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.promptCount() != 2 || trig.Status != "delivered" {
		t.Fatalf("retry 1: prompts=%d status=%q", mock.promptCount(), trig.Status)
	}

	// Tick 3: retry 2/2.
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.promptCount() != 3 || trig.Status != "delivered" {
		t.Fatalf("retry 2: prompts=%d status=%q", mock.promptCount(), trig.Status)
	}

	// Tick 4: 2 retries exhausted -> requeue trigger + emit explicit alert in chat:main.
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	if mock.promptCount() != 3 {
		t.Fatalf("exhaustion tick must not send a 4th prompt immediately, got %d", mock.promptCount())
	}

	sp.mu.Lock()
	ackLen := len(sp.routerPendingAck)
	trigStatus := trig.Status
	trigTargets := append([]string(nil), trig.Targets...)
	askedZero := sp.routerAskedAt.IsZero()
	entries := append([]*Entry(nil), sp.st.Entries...)
	sp.mu.Unlock()

	if ackLen != 0 {
		t.Fatalf("expected pending ack cleared after requeue, got %d", ackLen)
	}
	if trigStatus != "queued" || !slices.Contains(trigTargets, routerName) {
		t.Fatalf("expected trigger requeued for router, got status=%q targets=%v", trigStatus, trigTargets)
	}
	if !askedZero {
		t.Fatal("expected routerAskedAt cleared after requeue so routerSettled does not log a quiet turn")
	}
	foundAlert := false
	for _, e := range entries {
		if e.Role == "event" && e.Thread == mainThread && e.Ref == routerName && e.Tone == "error" && strings.Contains(e.Text, "放回队列") {
			foundAlert = true
			break
		}
	}
	if !foundAlert {
		t.Fatalf("expected explicit error event in chat:main after retries exhausted, got entries=%+v", entries)
	}
}

func TestRouterDeliveryAck_ExhaustedRestoredBatchReleasesDelivery(t *testing.T) {
	ctx := t.Context()
	_, sp, mock, transcript := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
	sp.st.Settings.AskPermissions = true
	now := time.Now().Add(-time.Minute)
	sp.nowFn = func() time.Time { return now }
	appendRouterUserLog(t, transcript, "Previous turn", now.Add(-time.Minute))
	a := liveAgent{Pane: mock.pane.paneID, Kind: "claude", Session: mock.session, Status: "idle", Ready: true}
	first := sp.Ingest("chat", mainThread, "you", "unconfirmed message", "", routerName, "")
	sp.deliverWithLive(ctx, routerName, []*Trigger{first}, &a, false)
	if len(sp.routerPendingAck) != 1 {
		t.Fatal("first delivery must be awaiting acknowledgment")
	}
	sp.routerPendingAck[0].Attempts = maxRouterDeliveryRetries

	// Herdr consumes the next batch, but its response is lost. The hot restart
	// restores both this in-flight attempt and the earlier pending ACK.
	recovered := sp.Ingest("worker", mainThread, "worker", "report accepted before restart", "", routerName, "")
	mock.mu.Lock()
	mock.promptErr = io.ErrUnexpectedEOF
	mock.mu.Unlock()
	sp.deliverWithLive(ctx, routerName, []*Trigger{recovered}, &a, false)
	if sp.routerInterruptedDelivery == nil || recovered.Status != "queued" || mock.promptCount() != 2 {
		t.Fatal("second delivery must have an uncertain transport outcome")
	}
	appendRouterUserLog(t, transcript, mock.promptTexts()[1], now)
	mock.mu.Lock()
	mock.promptErr = nil
	mock.mu.Unlock()
	sp.mu.Lock()
	turn := sp.hubRestartCheckpointLocked(version).Turn
	turn.hotRestart = true
	sp.routerRestoredTurn = &turn
	sp.mu.Unlock()

	now = now.Add(10 * time.Second)
	sp.tickRouter(ctx)
	if len(sp.routerPendingAck) != 0 || first.Status != "queued" || recovered.Status != "delivered" {
		t.Fatalf("after recovery: acks=%d first=%s recovered=%s", len(sp.routerPendingAck), first.Status, recovered.Status)
	}
	if sp.routerDeliveryBlockedLocked() || !sp.routerAskedAt.IsZero() {
		t.Error("exhausting the last restored ACK left the Router blocked")
	}

	followup := sp.Ingest("worker", mainThread, "worker", "report after recovery", "", routerName, "")
	sp.tickRouter(ctx)
	if followup.Status != "delivered" || first.Status != "delivered" || mock.promptCount() != 3 {
		t.Fatalf("after next tick: followup=%s first=%s prompts=%d", followup.Status, first.Status, mock.promptCount())
	}
	if !sp.isRouterTriggerHandledLocked(recovered.ID) {
		t.Fatal("the recovered, consumed report must settle as handled")
	}
}

func TestRequestHandoverPreservesWorkerReportAwaitingAck(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, sp, mock, transcript := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
	sp.st.Settings.AskPermissions = true
	now := time.Now().Add(-time.Minute)
	sp.nowFn = func() time.Time { return now }
	a := liveAgent{Pane: mock.pane.paneID, Kind: "claude", Session: mock.session, Status: "idle", Ready: true}
	worker := &Worker{Name: "worker", Thread: mainThread, Status: workerStatusIdle}
	sp.st.Workers[worker.Name] = worker
	if err := sp.Report(worker.Name, "report crossing the handover boundary"); err != nil {
		t.Fatal(err)
	}
	report := sp.st.Triggers[len(sp.st.Triggers)-1]

	promptInFlight := make(chan struct{})
	releasePrompt := make(chan struct{})
	release := sync.OnceFunc(func() { close(releasePrompt) })
	mock.onPrompt = func(n int, _, _ string) {
		if n == 1 {
			close(promptInFlight)
			<-releasePrompt
		}
	}
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		sp.deliverWithLive(ctx, routerName, []*Trigger{report}, &a, false)
	}()
	defer func() {
		release()
		<-delivered
	}()
	select {
	case <-promptInFlight:
	case <-ctx.Done():
		t.Fatal("the report did not reach Herdr")
	}
	if _, err := sp.RequestHandover(ctx); !errors.Is(err, ErrHandoverRouterBusy) {
		t.Errorf("handover during a delivery RPC: got %v, want router busy", err)
	}
	release()
	<-delivered
	if report.Status != "delivered" || len(sp.routerPendingAck) != 1 {
		t.Fatalf("report after delivery: status=%s acks=%d", report.Status, len(sp.routerPendingAck))
	}
	if _, err := sp.RequestHandover(ctx); !errors.Is(err, ErrHandoverRouterBusy) {
		t.Errorf("handover before consumption ACK: got %v, want router busy", err)
	}
	if sp.handover != nil || len(sp.routerPendingAck) != 1 || sp.isRouterTriggerHandledLocked(report.ID) {
		t.Fatal("handover changed the state of an unconfirmed report")
	}

	appendRouterUserLog(t, transcript, mock.promptTexts()[0], now)
	sp.tickRouter(ctx)
	if _, err := sp.RequestHandover(ctx); err != nil {
		t.Fatalf("handover after the report is consumed: %v", err)
	}
	if !sp.isRouterTriggerHandledLocked(report.ID) || mock.promptCount() != 2 {
		t.Fatal("consumed report must be handled once before handover")
	}
}

func TestNativeCodexStaleRouterDispatchAndAck(t *testing.T) {
	overrideDreamTestTimings(t)
	promptPasteEnterDelay = 0
	ctx := t.Context()
	srv, sp, mock, _ := newRouterAckTestEnv(t, "codex", "working", "› \n  ? for shortcuts", false)
	t.Setenv("CODEX_HOME", filepath.Join(sp.dir, ".codex"))
	srv.engineLookup = engineTestLookup("codex")
	sp.st.Settings.AskPermissions = true
	mock.notReady = true
	mock.promptErr = &HerdrError{Code: "agent_blocked", Message: "agent is working"}
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	report := sp.Ingest("worker", mainThread, "worker", "native Codex report", "", routerName, "")
	sp.tickRouter(ctx)
	now = now.Add(routerStaleObserveWindow)
	sp.tickRouter(ctx)
	now = now.Add(max(routerStaleScreenSettle, routerStaleReadInterval))
	sp.tickRouter(ctx)
	if report.Status != "delivered" || len(mock.pastes) != 1 || mock.enterCount() != 1 || len(sp.routerPendingAck) != 1 {
		t.Fatalf("stale Codex did not consume a direct prompt: status=%s pastes=%d enters=%d acks=%d",
			report.Status, len(mock.pastes), mock.enterCount(), len(sp.routerPendingAck))
	}

	// Herdr continues to report interactive_ready=false after the turn. The
	// idle composer and the Router's reply are enough to resolve the ACK.
	mock.setStatusScreen("idle", "› \n  ? for shortcuts")
	now = now.Add(time.Second)
	sp.mu.Lock()
	sp.addEntryLocked("calico", mainThread, "Consumed the report.", "", "").At = now
	sp.mu.Unlock()
	sp.tickRouter(ctx)
	if len(sp.routerPendingAck) != 0 || mock.promptCount() != 1 {
		t.Fatalf("native Codex idle ACK: acks=%d prompts=%d", len(sp.routerPendingAck), mock.promptCount())
	}
}

func TestRouterDeliveryAck_NormalConsumptionAndMidTurnConsecutiveSends(t *testing.T) {
	ctx := context.Background()

	t.Run("normal consumption never duplicates delivery", func(t *testing.T) {
		_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n  ? for shortcuts", true)
		appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))
		mock.onPrompt = func(_ int, _, text string) {
			appendRouterUserLog(t, logPath, text, time.Now())
		}

		sp.Ingest("chat", mainThread, "you", "hello router", "", "", "")
		sp.tick(ctx)
		sp.tick(ctx)
		time.Sleep(40 * time.Millisecond)
		sp.tick(ctx)

		sp.mu.Lock()
		ackLen := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if mock.promptCount() != 1 || mock.enterCount() != 0 || ackLen != 0 {
			t.Fatalf("normal consumption mismatch: prompts=%d enters=%d ackLen=%d, want 1/0/0",
				mock.promptCount(), mock.enterCount(), ackLen)
		}
	})

	t.Run("mid-turn consecutive sends do not overwrite and recover partial drop", func(t *testing.T) {
		_, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "working", "✻ Thinking… (esc to interrupt)", true)
		appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  turn 0", time.Now().Add(-time.Minute))
		// Freeze the ack clock so the retry deadline depends on explicit steps, not machine speed.
		start := time.Now()
		now := start
		sp.nowFn = func() time.Time { return now }
		wait := sp.routerAckWait()

		// Human sends two messages consecutively while Router is mid-turn working.
		t1 := sp.Ingest("chat", mainThread, "you", "first mid-turn note", "", "", "")
		sp.tick(ctx)
		t2 := sp.Ingest("chat", mainThread, "you", "second mid-turn note", "", "", "")
		sp.tick(ctx)

		sp.mu.Lock()
		ackCount := len(sp.routerPendingAck)
		var ids0, ids1 []string
		var mid0, mid1 bool
		if ackCount == 2 {
			ids0, mid0 = append([]string(nil), sp.routerPendingAck[0].TriggerIDs...), sp.routerPendingAck[0].WasMidTurn
			ids1, mid1 = append([]string(nil), sp.routerPendingAck[1].TriggerIDs...), sp.routerPendingAck[1].WasMidTurn
		}
		sp.mu.Unlock()
		if ackCount != 2 || !slices.Contains(ids0, t1.ID) || !slices.Contains(ids1, t2.ID) || !mid0 || !mid1 {
			t.Fatalf("mid-turn sends must enqueue independently without overwriting: count=%d ids0=%v(mid=%v) ids1=%v(mid=%v)",
				ackCount, ids0, mid0, ids1, mid1)
		}

		// Router finishes Turn 0, consumes ONLY t1 (writes #t1 to transcript), drops t2, and goes idle.
		prompts := mock.promptTexts()
		appendRouterUserLog(t, logPath, prompts[0], time.Now())
		mock.setStatusScreen("idle", "● Replied to first.\n❯ \n  ? for shortcuts")

		// Tick right after idle: t1 is confirmed via #t1; t2 MUST remain pending with bumped preUserCnt.
		sp.tick(ctx)
		sp.mu.Lock()
		remCount := len(sp.routerPendingAck)
		remIDs := []string(nil)
		remPre := 0
		if remCount > 0 {
			remIDs = append([]string(nil), sp.routerPendingAck[0].TriggerIDs...)
			remPre = sp.routerPendingAck[0].PreUserCnt
		}
		sp.mu.Unlock()
		if remCount != 1 || !slices.Contains(remIDs, t2.ID) || remPre != 2 {
			t.Fatalf("after t1 confirmed, t2 must stay pending with preUserCnt=2: count=%d ids=%v pre=%d", remCount, remIDs, remPre)
		}
		if got := mock.promptCount(); got != 2 {
			t.Fatalf("t2 must not be re-delivered at idle before routerAckDelay, got prompts=%d", got)
		}

		// A second tick just before routerAckDelay must NOT falsely confirm t2 from t1's userCount=2.
		now = start.Add(wait - time.Millisecond)
		sp.tick(ctx)
		sp.mu.Lock()
		stillCount := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if stillCount != 1 {
			t.Fatalf("t2 must not be falsely confirmed on second tick by t1's transcript line, got count=%d", stillCount)
		}
		if got := mock.promptCount(); got != 2 {
			t.Fatalf("t2 must not be re-delivered before routerAckDelay elapses, got prompts=%d", got)
		}

		// Once routerAckDelay elapses, t2 is automatically re-delivered (and NOT t1).
		mock.onPrompt = func(callNum int, _, text string) {
			if callNum == 3 {
				appendRouterUserLog(t, logPath, text, time.Now())
			}
		}
		now = start.Add(wait)
		sp.tick(ctx)
		if mock.promptCount() != 3 {
			t.Fatalf("expected t2 auto re-delivery as prompt #3, got prompts=%d", mock.promptCount())
		}
		p3 := mock.promptTexts()[2]
		if !hasTriggerIDMarker(p3, t2.ID) || hasTriggerIDMarker(p3, t1.ID) {
			t.Fatalf("retry prompt should contain only #%s (not #%s), got:\n%s", t2.ID, t1.ID, p3)
		}

		// Next tick confirms t2 via transcript.
		sp.tick(ctx)
		sp.mu.Lock()
		finalLen := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if finalLen != 0 {
			t.Fatalf("expected all pending acks cleared after t2 retry consumed, got %d", finalLen)
		}
		if got := mock.promptCount(); got != 3 {
			t.Fatalf("t2 ACK must not trigger another delivery, got prompts=%d", got)
		}
	})

	t.Run("no-transcript engine confirms on non-stale working or real calico reply", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "custom-tui", "idle", "❯ \n", false)

		// 1) Confirm via non-stale working status.
		sp.Ingest("chat", mainThread, "you", "no-transcript working check", "", "", "")
		sp.tick(ctx)
		mock.setStatusScreen("working", "Working...")
		sp.tick(ctx)
		sp.mu.Lock()
		afterWorking := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if afterWorking != 0 {
			t.Fatalf("no-transcript engine should confirm on working status, got %d pending", afterWorking)
		}

		// 2) peer-note entry (Tone="peer-note") must NOT falsely confirm; real calico reply confirms.
		mock.setStatusScreen("idle", "❯ \n")
		sp.Ingest("chat", mainThread, "you", "no-transcript reply check", "", "", "")
		sp.tick(ctx)
		sp.mu.Lock()
		sp.addEntryLocked("calico", mainThread, "fyi note", "peer:p1:note", "peer-note")
		sp.mu.Unlock()
		sp.tick(ctx)
		sp.mu.Lock()
		afterPeerNote := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if afterPeerNote != 1 {
			t.Fatalf("peer-note must not falsely confirm router delivery ack, got %d pending", afterPeerNote)
		}

		sp.Reply(mainThread, "收到，已处理", "", nil)
		sp.tick(ctx)
		sp.mu.Lock()
		afterReply := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if afterReply != 0 {
			t.Fatalf("real calico reply should confirm no-transcript router delivery ack, got %d pending", afterReply)
		}
	})

	t.Run("non-transcript backend clears on actively working screen but never on dialog", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "custom-tui", "idle", "✻ Thinking… (esc to interrupt)", false)
		sp.st.Settings.AskPermissions = true

		sp.Ingest("chat", mainThread, "you", "active screen check", "", "", "")
		sp.tick(ctx)
		time.Sleep(35 * time.Millisecond)
		sp.tick(ctx)

		sp.mu.Lock()
		remActive := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if remActive != 0 || mock.promptCount() != 1 || mock.enterCount() != 0 {
			t.Fatalf("non-transcript actively working screen must clear ack without retrying: rem=%d prompts=%d enters=%d", remActive, mock.promptCount(), mock.enterCount())
		}

		// Active confirmation dialog (screenAsks) must NEVER ACK even without a transcript.
		dialogScreen := strings.Join([]string{
			"Allow access to this file?",
			"  /tmp/outside.txt",
			"  Reason: outside workspace",
			"",
			"  1. Yes, allow access",
			"  2. Yes, and always allow non-workspace access",
			"  3. No, deny access",
			"",
			"  ↑/↓ Navigate · enter Confirm",
		}, "\n")
		mock.setStatusScreen("idle", "❯ \n")
		sp.s.herdr.invalidateScreenProbe(mock.pane.paneID)
		sp.Ingest("chat", mainThread, "you", "dialog no-ack check", "", "", "")
		sp.tick(ctx)
		if mock.promptCount() != 2 {
			t.Fatalf("expected initial delivery prompt #2, got %d", mock.promptCount())
		}
		mock.setStatusScreen("idle", dialogScreen)
		// Keep probe cache warm from the prior tick so verifyRouterPendingAck directly hits screenAsks.
		time.Sleep(35 * time.Millisecond)
		sp.tick(ctx)

		sp.mu.Lock()
		remDialog := len(sp.routerPendingAck)
		attempts := -1
		if remDialog > 0 {
			attempts = sp.routerPendingAck[0].Attempts
		}
		sp.mu.Unlock()
		if remDialog != 1 || attempts != 0 || mock.promptCount() != 2 || mock.enterCount() != 0 {
			t.Fatalf("screenAsks must never ACK, retry, or send Enter: rem=%d attempts=%d prompts=%d enters=%d",
				remDialog, attempts, mock.promptCount(), mock.enterCount())
		}
	})

	for _, backend := range []string{"agy", "claude"} {
		t.Run("transcript-backed "+backend+" never false-ACKs on spinner or dialog and recovers", func(t *testing.T) {
			_, sp, mock, logPath := newRouterAckTestEnv(t, backend, "idle", "❯ \n  ? for shortcuts", true)
			sp.st.Settings.AskPermissions = true
			appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))

			t1 := sp.Ingest("chat", mainThread, "you", "spinner and dialog safety", "", "", "")
			sp.tick(ctx)
			if mock.promptCount() != 1 {
				t.Fatalf("expected prompt #1, got %d", mock.promptCount())
			}

			// 1) Active working spinner with frozen transcript must NOT clear ACK or duplicate-prompt.
			mock.setStatusScreen("idle", "✻ Thinking… (esc to interrupt)")
			time.Sleep(35 * time.Millisecond)
			sp.tick(ctx)
			sp.mu.Lock()
			remSpinner := len(sp.routerPendingAck)
			sp.mu.Unlock()
			if remSpinner != 1 || mock.promptCount() != 1 || mock.enterCount() != 0 {
				t.Fatalf("%s transcript-backed spinner must keep ACK pending without duplicate prompt: rem=%d prompts=%d enters=%d",
					backend, remSpinner, mock.promptCount(), mock.enterCount())
			}

			// 2) Active confirmation dialog with frozen transcript must NOT clear ACK or send Enter.
			dialogScreen := strings.Join([]string{
				"Allow access to this file?",
				"  /tmp/outside.txt",
				"  Reason: outside workspace",
				"",
				"  1. Yes, allow access",
				"  2. Yes, and always allow non-workspace access",
				"  3. No, deny access",
				"",
				"  ↑/↓ Navigate · enter Confirm",
			}, "\n")
			mock.setStatusScreen("idle", dialogScreen)
			time.Sleep(35 * time.Millisecond)
			sp.tick(ctx)
			sp.mu.Lock()
			remDialog := len(sp.routerPendingAck)
			attempts := -1
			if remDialog > 0 {
				attempts = sp.routerPendingAck[0].Attempts
			}
			sp.mu.Unlock()
			if remDialog != 1 || attempts != 0 || mock.promptCount() != 1 || mock.enterCount() != 0 {
				t.Fatalf("%s transcript-backed dialog must keep ACK pending without burning attempts: rem=%d attempts=%d prompts=%d enters=%d",
					backend, remDialog, attempts, mock.promptCount(), mock.enterCount())
			}

			// 3) Once screen returns to idle with frozen transcript, delivery retries and requeues if unconsumed.
			mock.setStatusScreen("idle", "❯ \n  ? for shortcuts")
			sp.s.herdr.invalidateScreenProbe(mock.pane.paneID)
			sp.tick(ctx) // retry 1/2
			if mock.promptCount() != 2 {
				t.Fatalf("%s expected retry 1/2 after returning idle, got prompts=%d", backend, mock.promptCount())
			}
			time.Sleep(35 * time.Millisecond)
			sp.tick(ctx) // retry 2/2
			if mock.promptCount() != 3 {
				t.Fatalf("%s expected retry 2/2, got prompts=%d", backend, mock.promptCount())
			}
			time.Sleep(35 * time.Millisecond)
			sp.tick(ctx) // retries exhausted -> requeued
			sp.mu.Lock()
			remAfterRequeue := len(sp.routerPendingAck)
			t1Status := t1.Status
			sp.mu.Unlock()
			if remAfterRequeue != 0 || t1Status != "queued" {
				t.Fatalf("%s unconsumed trigger must requeue after retries: rem=%d status=%q", backend, remAfterRequeue, t1Status)
			}

			// 4) Companion check: once transcript records #<triggerID>, ACK clears cleanly without duplicate prompt.
			mock.onPrompt = func(_ int, _, text string) {
				// Simulate delayed consumption while spinner is visible, then flushed to transcript.
				mock.setStatusScreen("idle", "✻ Thinking… (esc to interrupt)")
			}
			sp.tick(ctx) // re-delivers requeued t1 as prompt #4
			if mock.promptCount() != 4 {
				t.Fatalf("%s expected re-delivery of requeued trigger as prompt #4, got %d", backend, mock.promptCount())
			}
			time.Sleep(35 * time.Millisecond)
			sp.tick(ctx) // spinner defers without duplicate prompt
			if mock.promptCount() != 4 {
				t.Fatalf("%s spinner must not duplicate prompt, got %d", backend, mock.promptCount())
			}
			appendRouterUserLog(t, logPath, mock.promptTexts()[3], time.Now())
			sp.tick(ctx)
			sp.mu.Lock()
			finalRem := len(sp.routerPendingAck)
			sp.mu.Unlock()
			if finalRem != 0 || mock.promptCount() != 4 {
				t.Fatalf("%s transcript confirmation must clear ACK cleanly without duplicate prompt: rem=%d prompts=%d",
					backend, finalRem, mock.promptCount())
			}
		})
	}

	t.Run("auth wall hands off to router error path", func(t *testing.T) {
		_, sp, _, logPath := newRouterAckTestEnv(t, "claude", "idle", "Select login method:\n1. Claude account with subscription\n2. Anthropic Console account", true)
		appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#t0 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))

		sp.Ingest("chat", mainThread, "you", "auth wall check", "", "", "")
		sp.tick(ctx)
		sp.mu.Lock()
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerPendingAck[0].DeliveredAt = time.Now().Add(-time.Second)
		sp.mu.Unlock()
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		remAuth := len(sp.routerPendingAck)
		sp.mu.Unlock()
		if remAuth != 0 || rErr == nil || rErr.Code != "auth" {
			t.Fatalf("auth wall should clear pending ack and record auth routerErr, got rem=%d err=%+v", remAuth, rErr)
		}
	})

	t.Run("trigger ID marker respects token boundaries", func(t *testing.T) {
		if hasTriggerIDMarker("[calico] 1 new event\n\n#t10 · chat:main · chat", "t1") {
			t.Fatal("#t1 must not match #t10")
		}
		if !hasTriggerIDMarker("[calico] 1 new event\n\n#t10 · chat:main\n#t1 · chat:main", "t1") {
			t.Fatal("#t1 must match exact #t1 token")
		}
	})
}

func TestRouterDeliveryAck_TranscriptBackedIgnoresPriorTurnCalicoReply(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, logPath := newRouterAckTestEnv(t, "agy", "idle", "❯ \n", true)
	sp.st.Settings.AskPermissions = true

	baseAt := time.Now().Add(-2 * time.Minute)
	for i := 1; i <= 49; i++ {
		appendRouterUserLog(t, logPath, fmt.Sprintf("[calico] 1 new event\n\n#p%d · chat:main · chat · 10:00\n  prior %d", i, i), baseAt.Add(time.Duration(i)*time.Second))
	}

	t1 := sp.Ingest("chat", mainThread, "you", "urgent follow-up", "", "", "")
	sp.tick(ctx)
	if mock.promptCount() != 1 {
		t.Fatalf("expected prompt #1, got %d", mock.promptCount())
	}
	sp.mu.Lock()
	if len(sp.routerPendingAck) != 1 || sp.routerPendingAck[0].PreUserCnt != 49 || sp.routerPendingAck[0].WasMidTurn {
		t.Fatalf("unexpected initial pending ack: %+v", sp.routerPendingAck)
	}
	sp.mu.Unlock()

	// Delayed calico reply from the prior turn arrives AFTER DeliveredAt while
	// transcript stays frozen at 49 user messages.
	sp.Reply(mainThread, "prior turn answer", "", nil)
	sp.tick(ctx)

	sp.mu.Lock()
	remAfterReply := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if remAfterReply != 1 {
		t.Fatalf("prior-turn calico reply must NOT ACK transcript-backed trigger, got rem=%d", remAfterReply)
	}

	// Handover must stay blocked while the trigger awaits consumption.
	if _, err := sp.RequestHandover(ctx); !errors.Is(err, ErrHandoverRouterBusy) {
		t.Fatalf("RequestHandover with unconsumed trigger = %v, want ErrHandoverRouterBusy", err)
	}

	// Exhaust retries -> trigger requeues safely instead of silently dropping.
	for attempt := 1; attempt <= maxRouterDeliveryRetries; attempt++ {
		time.Sleep(35 * time.Millisecond)
		sp.tick(ctx)
		if mock.promptCount() != 1+attempt {
			t.Fatalf("expected retry %d (prompts=%d), got %d", attempt, 1+attempt, mock.promptCount())
		}
	}
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)

	sp.mu.Lock()
	remFinal := len(sp.routerPendingAck)
	t1Status := t1.Status
	sp.mu.Unlock()
	if remFinal != 0 || t1Status != "queued" {
		t.Fatalf("expected trigger requeued after retries exhausted: rem=%d status=%q", remFinal, t1Status)
	}
}

func TestRouterDeliveryAck_BoundedReadTimeoutDoesNotFallbackWhenPreUserPositive(t *testing.T) {
	ctx := context.Background()
	_, sp, mock, logPath := newRouterAckTestEnv(t, "agy", "idle", "❯ \n", true)
	sp.st.Settings.AskPermissions = true

	appendRouterUserLog(t, logPath, "[calico] 1 new event\n\n#p1 · chat:main · chat · 10:00\n  prior", time.Now().Add(-time.Minute))
	sp.Ingest("chat", mainThread, "you", "bounded timeout test", "", "", "")
	sp.tick(ctx)
	sp.mu.Lock()
	if len(sp.routerPendingAck) != 1 || sp.routerPendingAck[0].PreUserCnt != 1 {
		t.Fatalf("unexpected pending ack: %+v", sp.routerPendingAck)
	}
	sp.routerPendingAck[0].PreUserCnt = 49
	sp.mu.Unlock()

	// Hold the baseline-read slot so readRouterTranscriptSnapBounded immediately
	// degrades to empty routerTranscriptSnap{hasTranscript: false} as on timeout.
	key := "router:" + mock.pane.paneID
	if !sp.tryStartBaselineRead(key) {
		t.Fatalf("expected to lock baseline read key %s", key)
	}
	defer sp.finishBaselineRead(key)

	// 1) Delayed calico-reply must NOT fallback-ACK when PreUserCnt > 0.
	sp.Reply(mainThread, "prior turn reply during timeout", "", nil)
	sp.tick(ctx)
	sp.mu.Lock()
	rem1 := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if rem1 != 1 {
		t.Fatalf("bounded read timeout must not allow calico-reply fallback when PreUserCnt>0: rem=%d", rem1)
	}

	// 2) Working status must NOT fallback-ACK when PreUserCnt > 0.
	mock.setStatusScreen("working", "✻ Thinking…")
	sp.tick(ctx)
	sp.mu.Lock()
	rem2 := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if rem2 != 1 {
		t.Fatalf("bounded read timeout must not allow working fallback when PreUserCnt>0: rem=%d", rem2)
	}

	// 3) Idle status + actively working screen must NOT fallback-ACK via screen-active when PreUserCnt > 0.
	mock.setStatusScreen("idle", "✻ Thinking… (esc to interrupt)")
	time.Sleep(35 * time.Millisecond)
	sp.tick(ctx)
	sp.mu.Lock()
	rem3 := len(sp.routerPendingAck)
	sp.mu.Unlock()
	if rem3 != 1 || mock.promptCount() != 1 {
		t.Fatalf("bounded read timeout must not allow screen-active fallback when PreUserCnt>0: rem=%d prompts=%d", rem3, mock.promptCount())
	}
}

func TestWorkerPendingAck_TranscriptBackedDoesNotClearOnDialogOrSpinner(t *testing.T) {
	ctx := context.Background()

	dialogScreen := strings.Join([]string{
		"Allow access to this file?",
		"  /tmp/outside.txt",
		"  Reason: outside workspace",
		"",
		"  1. Yes, allow access",
		"  2. Yes, and always allow non-workspace access",
		"  3. No, deny access",
		"",
		"  ↑/↓ Navigate · enter Confirm",
	}, "\n")

	t.Run("local transcript-backed worker defers on dialog and spinner until transcript confirms", func(t *testing.T) {
		_, sp, mock, logPath := newRouterAckTestEnv(t, "agy", "idle", dialogScreen, true)
		appendRouterUserLog(t, logPath, "initial brief", time.Now().Add(-time.Minute))

		w := &Worker{
			Name:    "wk-agy",
			Kind:    "agy",
			Cwd:     mock.pane.cwd,
			Thread:  mainThread,
			PaneID:  mock.pane.paneID,
			Session: mock.session,
			Status:  workerStatusIdle,
		}
		deliveredAt := time.Now().Add(-10 * time.Second)
		ack := pendingWorkerDelivery{
			deliveredAt: deliveredAt,
			prompt:      "follow-up ref #t42",
			paneID:      w.PaneID,
			preUserCnt:  1,
			triggerIDs:  []string{"t42"},
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.workerPendingAck = map[string]pendingWorkerDelivery{w.Name: ack}
		sp.mu.Unlock()

		obs := sp.testWorkerObservation(w)
		la := liveAgent{Name: w.Name, Pane: w.PaneID, Kind: w.Kind, Session: w.Session, Status: "idle", Ready: true}

		// 1) Active dialog must NOT clear workerPendingAck or retry/send Enter.
		sp.verifyWorkerPendingAck(ctx, obs, ack, la)
		sp.mu.Lock()
		_, stillDialog := sp.workerPendingAck[w.Name]
		sp.mu.Unlock()
		if !stillDialog || mock.promptCount() != 0 || mock.enterCount() != 0 {
			t.Fatalf("dialog must keep workerPendingAck intact: still=%v prompts=%d enters=%d", stillDialog, mock.promptCount(), mock.enterCount())
		}

		// 2) Active spinner with frozen transcript must NOT clear workerPendingAck.
		mock.setStatusScreen("idle", "✻ Thinking… (esc to interrupt)")
		sp.verifyWorkerPendingAck(ctx, obs, ack, la)
		sp.mu.Lock()
		_, stillSpinner := sp.workerPendingAck[w.Name]
		sp.mu.Unlock()
		if !stillSpinner || mock.promptCount() != 0 || mock.enterCount() != 0 {
			t.Fatalf("spinner with frozen transcript must keep workerPendingAck intact: still=%v prompts=%d enters=%d",
				stillSpinner, mock.promptCount(), mock.enterCount())
		}

		// 3) Once transcript records #t42, ACK clears cleanly.
		appendRouterUserLog(t, logPath, "follow-up ref #t42", time.Now())
		sp.verifyWorkerPendingAck(ctx, obs, ack, la)
		sp.mu.Lock()
		_, afterConfirm := sp.workerPendingAck[w.Name]
		sp.mu.Unlock()
		if afterConfirm || mock.promptCount() != 0 {
			t.Fatalf("transcript confirmation must clear workerPendingAck without retrying: still=%v prompts=%d", afterConfirm, mock.promptCount())
		}
	})

	t.Run("non-transcript local worker clears on spinner but never on dialog", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "custom-tui", "idle", dialogScreen, false)
		w := &Worker{
			Name:   "wk-custom",
			Kind:   "custom-tui",
			Cwd:    mock.pane.cwd,
			Thread: mainThread,
			PaneID: mock.pane.paneID,
			Status: workerStatusIdle,
		}
		ack := pendingWorkerDelivery{
			deliveredAt: time.Now().Add(-10 * time.Second),
			prompt:      "follow-up ref #t99",
			paneID:      w.PaneID,
			preUserCnt:  0,
			triggerIDs:  []string{"t99"},
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.workerPendingAck = map[string]pendingWorkerDelivery{w.Name: ack}
		sp.mu.Unlock()

		obs := sp.testWorkerObservation(w)
		la := liveAgent{Name: w.Name, Pane: w.PaneID, Kind: w.Kind, Status: "idle", Ready: true}

		sp.verifyWorkerPendingAck(ctx, obs, ack, la)
		sp.mu.Lock()
		_, stillDialog := sp.workerPendingAck[w.Name]
		sp.mu.Unlock()
		if !stillDialog {
			t.Fatal("non-transcript worker must NEVER clear workerPendingAck on screenAsks dialog")
		}

		mock.setStatusScreen("idle", "✻ Thinking… (esc to interrupt)")
		sp.verifyWorkerPendingAck(ctx, obs, ack, la)
		sp.mu.Lock()
		_, stillSpinner := sp.workerPendingAck[w.Name]
		sp.mu.Unlock()
		if stillSpinner {
			t.Fatal("non-transcript worker should still clear workerPendingAck on actively working spinner")
		}
	})
}
