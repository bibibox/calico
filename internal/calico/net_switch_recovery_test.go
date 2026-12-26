package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// netRebuildMockHerdr extends mock herdr handling with workspace.create,
// pane.get, and agent.start so tests can verify exact close -> resumeArgs
// rebuild -> prompt sequences for both router and workers.
type netRebuildMockHerdr struct {
	mu             sync.Mutex
	nextSeq        int
	panes          []workerErrMockPane
	closed         []string
	starts         []netRebuildStartCall
	prompts        []struct{ target, text string }
	failStartsLeft int
	onStartHook    func()
}

type netRebuildStartCall struct {
	name   string
	kind   string
	paneID string
	args   []string
}

func (m *netRebuildMockHerdr) conn() *herdrConn {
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

func (m *netRebuildMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "workspace.list":
		wss := make([]map[string]any, 0, len(m.panes))
		for i, p := range m.panes {
			wss = append(wss, map[string]any{"workspace_id": p.wsID, "label": p.name, "number": i + 1})
		}
		return map[string]any{"workspaces": wss}, nil
	case "workspace.create":
		if m.onStartHook != nil {
			hook := m.onStartHook
			m.mu.Unlock()
			hook()
			m.mu.Lock()
		}
		if m.failStartsLeft > 0 {
			m.failStartsLeft--
			return nil, &HerdrError{Code: "start_failed", Message: "dial tcp 203.0.113.10:443: network is unreachable"}
		}
		m.nextSeq++
		wsID := fmt.Sprintf("w-rebuilt-%d", m.nextSeq)
		paneID := fmt.Sprintf("%s:p1", wsID)
		cwd, _ := params["cwd"].(string)
		m.panes = append(m.panes, workerErrMockPane{
			paneID: paneID,
			wsID:   wsID,
			cwd:    cwd,
			status: "idle",
			screen: "❯ \n",
		})
		return map[string]any{
			"workspace": map[string]any{"workspace_id": wsID},
			"root_pane": map[string]any{"pane_id": paneID, "workspace_id": wsID},
		}, nil
	case "workspace.close":
		ws, _ := params["workspace_id"].(string)
		m.closed = append(m.closed, ws)
		kept := m.panes[:0]
		for _, p := range m.panes {
			if p.wsID != ws {
				kept = append(kept, p)
			}
		}
		m.panes = kept
		return map[string]any{"ok": true}, nil
	case "pane.get":
		pid, _ := params["pane_id"].(string)
		for _, p := range m.panes {
			if p.paneID == pid {
				return map[string]any{
					"pane": map[string]any{
						"pane_id":      p.paneID,
						"workspace_id": p.wsID,
					},
				}, nil
			}
		}
		return nil, &HerdrError{Code: "pane_not_found", Message: "pane not found"}
	case "agent.start":
		name, _ := params["name"].(string)
		kind, _ := params["kind"].(string)
		pid, _ := params["pane_id"].(string)
		var args []string
		if raw, ok := params["args"].([]any); ok {
			for _, a := range raw {
				if s, ok := a.(string); ok {
					args = append(args, s)
				}
			}
		}
		m.starts = append(m.starts, netRebuildStartCall{
			name:   name,
			kind:   kind,
			paneID: pid,
			args:   args,
		})
		sess := explicitSessionArg(kind, args)
		for i := range m.panes {
			if m.panes[i].paneID == pid {
				m.panes[i].name = name
				m.panes[i].kind = kind
				m.panes[i].status = "idle"
				m.panes[i].session = sess
				break
			}
		}
		return map[string]any{"ok": true}, nil
	case "agent.list":
		as := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.name == "" {
				continue
			}
			entry := map[string]any{
				"name":              p.name,
				"pane_id":           p.paneID,
				"workspace_id":      p.wsID,
				"agent":             p.kind,
				"agent_status":      p.status,
				"cwd":               p.cwd,
				"interactive_ready": true,
			}
			if p.session != "" {
				entry["agent_session"] = map[string]any{"kind": "id", "value": p.session}
			}
			as = append(as, entry)
		}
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
		return map[string]any{"panes": ps}, nil
	case "agent.get":
		target, _ := params["target"].(string)
		for _, p := range m.panes {
			if p.name == target || p.paneID == target {
				return map[string]any{
					"agent": map[string]any{
						"agent":        p.kind,
						"agent_status": p.status,
						"cwd":          p.cwd,
					},
				}, nil
			}
		}
		return nil, &HerdrError{Code: "not_found", Message: "agent not found"}
	case "pane.read":
		pid, _ := params["pane_id"].(string)
		for _, p := range m.panes {
			if p.paneID == pid {
				return map[string]any{"read": map[string]any{"text": p.screen, "revision": 1}}, nil
			}
		}
		return nil, &HerdrError{Code: "pane_not_found", Message: "pane not found"}
	case "agent.prompt":
		target, _ := params["target"].(string)
		text, _ := params["text"].(string)
		m.prompts = append(m.prompts, struct{ target, text string }{target: target, text: text})
		return map[string]any{"ok": true}, nil
	default:
		return map[string]any{"ok": true}, nil
	}
}

func (m *netRebuildMockHerdr) setPane(nameOrPane, status, screen string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.panes {
		if m.panes[i].name == nameOrPane || m.panes[i].paneID == nameOrPane {
			m.panes[i].status = status
			m.panes[i].screen = screen
			return
		}
	}
}

func (m *netRebuildMockHerdr) snapshot() (closed []string, starts []netRebuildStartCall, prompts []struct{ target, text string }) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.closed...), append([]netRebuildStartCall(nil), m.starts...), append([]struct{ target, text string }(nil), m.prompts...)
}

func newNetRebuildTestEnv(t *testing.T, panes []workerErrMockPane) (*Server, *Super, *netRebuildMockHerdr) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock := &netRebuildMockHerdr{panes: panes}
	h := newHerdr(filepath.Join(dir, "unused.sock"), "test-hub", dir)
	h.local.conn = mock.conn()
	srv := &Server{
		token:                 "net-switch-test-tok",
		home:                  dir,
		herdr:                 h,
		engineLookup:          engineTestLookup("agy", "claude", "codex"),
		authWatchInitialDelay: time.Hour,
	}
	sp := &Super{
		s:    srv,
		db:   db,
		bin:  "calico",
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:       map[string]screenMark{},
			workerRetryWaits: []time.Duration{15 * time.Millisecond, 15 * time.Millisecond, 15 * time.Millisecond},
		},
		deliveryQueue: deliveryQueue{
			routerDebounceDisabled: true,
		},
	}
	sp.st.Settings.RouterKind = "claude"
	srv.sup = sp
	return srv, sp, mock
}

func TestRouterNetworkRetryScheduleAndLosslessRebuildFromSecondAttempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Verify production network retry backoff schedule is 10s -> 25s -> 60s.
	wantSchedule := []time.Duration{10 * time.Second, 25 * time.Second, 60 * time.Second}
	if !slices.Equal(routerNetworkRetryWait, wantSchedule) {
		t.Fatalf("routerNetworkRetryWait = %v, want %v", routerNetworkRetryWait, wantSchedule)
	}

	netScreen := "Reply with `calico reply`.\n⚠ Error: dial tcp 203.0.113.10:443: connect: network is unreachable\n❯ \n"
	_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
		{
			name:    routerName,
			paneID:  "w-old:p1",
			wsID:    "w-old",
			kind:    "claude",
			status:  "idle",
			cwd:     t.TempDir(),
			screen:  netScreen,
			session: "sess-router-net-1",
		},
	})
	t.Cleanup(sp.cancelRouterRetry)

	// Verify default 1st delay on code=="network" is ~10s (not 20s server default).
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.routerAskedChat = true
	sp.routerTurnSession = "sess-router-net-1"
	sp.mu.Unlock()

	beforeDefault := time.Now()
	sp.routerSettled(ctx, "w-old:p1")
	sp.mu.Lock()
	delay1 := sp.routerRetryNextAt.Sub(beforeDefault)
	needsRebuild1 := sp.routerNeedsNetRebuild
	sp.mu.Unlock()
	if delay1 < 8*time.Second || delay1 > 12*time.Second {
		t.Fatalf("1st network retry default delay = %v, want ~10s", delay1)
	}
	if needsRebuild1 {
		t.Fatal("1st network retry must stay in-place without rebuilding")
	}

	// Reset and drive all 3 retries with fast test waits.
	sp.cancelRouterRetry()
	sp.mu.Lock()
	sp.routerRetries = 0
	sp.routerNetworkRetryWaits = []time.Duration{15 * time.Millisecond, 15 * time.Millisecond, 15 * time.Millisecond}
	trig := sp.ingestLocked("chat", mainThread, "you", "帮我看下构建日志", "", routerName, "e-net-1")
	trig.Status = "delivered"
	trig.Targets = nil
	sp.routerTurnTriggers = []string{trig.ID}
	sp.routerTurnSession = "sess-router-net-1"
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.routerAskedChat = true
	sp.mu.Unlock()

	// Attempt #1 -> in-place light retry (no workspace close, no agent.start).
	sp.routerSettled(ctx, "w-old:p1")
	waitUntil(t, 2*time.Second, "network retry #1 prompt", func() bool {
		_, _, prompts := mock.snapshot()
		return len(prompts) >= 1
	})
	waitForRouterRetryIdle(t, sp, 2*time.Second)
	closed, starts, prompts := mock.snapshot()
	if len(closed) != 0 || len(starts) != 0 {
		t.Fatalf("retry #1 must not rebuild pane: closed=%v starts=%+v", closed, starts)
	}
	if len(prompts) != 1 || !strings.HasPrefix(prompts[0].text, routerRetryMark) {
		t.Fatalf("retry #1 prompts = %+v", prompts)
	}

	// Attempt #2 -> closes w-old, relaunches via resumeArgs(claude, sess-router-net-1), prompts new pane.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w-old:p1")
	waitUntil(t, 2*time.Second, "network retry #2 rebuild + prompt", func() bool {
		_, _, pr := mock.snapshot()
		return len(pr) >= 2
	})
	waitForRouterRetryIdle(t, sp, 2*time.Second)

	closed, starts, prompts = mock.snapshot()
	if !slices.Contains(closed, "w-old") {
		t.Fatalf("retry #2 must close old router workspace w-old, closed=%v", closed)
	}
	if len(starts) != 1 {
		t.Fatalf("retry #2 expected 1 agent.start, got %+v", starts)
	}
	if starts[0].kind != "claude" || len(starts[0].args) < 2 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-router-net-1" {
		t.Fatalf("retry #2 start args = %+v, want leading --resume sess-router-net-1", starts[0])
	}
	if prompts[1].target != starts[0].paneID {
		t.Fatalf("retry #2 prompt targeted %q, want rebuilt pane %q", prompts[1].target, starts[0].paneID)
	}

	// Attempt #3 -> rebuilds again on the new pane.
	pane2 := starts[0].paneID
	mock.setPane(pane2, "idle", netScreen)
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, pane2)
	waitUntil(t, 2*time.Second, "network retry #3 rebuild + prompt", func() bool {
		_, _, pr := mock.snapshot()
		return len(pr) >= 3
	})
	waitForRouterRetryIdle(t, sp, 2*time.Second)
	_, starts, _ = mock.snapshot()
	if len(starts) != 2 {
		t.Fatalf("retry #3 expected 2nd rebuild, got starts=%+v", starts)
	}

	// Final failure after 3 retries -> sets routerErr.Code="network" & records routerBlockedTriggers.
	pane3 := starts[1].paneID
	mock.setPane(pane3, "idle", netScreen)
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, pane3)

	sp.mu.Lock()
	rErr := sp.routerErr
	blocked := slices.Clone(sp.routerBlockedTriggersLocked())
	sp.mu.Unlock()
	if rErr == nil || rErr.Code != "network" || rErr.Retries != 3 {
		t.Fatalf("after 3 failed network retries: routerErr = %+v, want code=network retries=3", rErr)
	}
	if !slices.Contains(blocked, trig.ID) {
		t.Fatalf("routerBlockedTriggers = %v, want to contain %s", blocked, trig.ID)
	}
}

func TestRouterNetworkErrorAutoRebuildsOnNewMessageAndResend(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("new user message via /api/super/say rebuilds router pane once before delivery", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{
				name:    routerName,
				paneID:  "w-stale:p1",
				wsID:    "w-stale",
				kind:    "claude",
				status:  "idle",
				cwd:     t.TempDir(),
				screen:  "❯ \n",
				session: "sess-net-say",
			},
		})
		sp.mu.Lock()
		sp.routerErr = classifyRouterError("claude", "dial tcp 203.0.113.10:443: connect: network is unreachable", 3)
		sp.mu.Unlock()

		req := httptest.NewRequest(http.MethodPost, "/api/super/say", strings.NewReader(`{"text":"网络恢复了，继续看这个问题"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.superSay(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("superSay status=%d body=%s", rec.Code, rec.Body.String())
		}

		sp.mu.Lock()
		needsRebuild := sp.routerNeedsNetRebuild
		errKept := sp.routerErr != nil && sp.routerErr.Code == "network"
		sp.recordBlockedTriggersLocked([]string{"stale-blocked-trig"})
		sp.mu.Unlock()
		if !needsRebuild || !errKept {
			t.Fatalf("before rebuild succeeds: needsRebuild=%v errKept=%v, want true/true", needsRebuild, errKept)
		}

		// Failed rebuild must keep routerErr, routerNeedsNetRebuild, and routerBlockedTriggers intact.
		mock.mu.Lock()
		mock.failStartsLeft = 1
		mock.mu.Unlock()
		sp.tickRouter(ctx)
		sp.mu.Lock()
		if !sp.routerNeedsNetRebuild || sp.routerErr == nil || sp.routerErr.Code != "network" || len(sp.routerBlockedTriggersLocked()) == 0 {
			t.Fatalf("failed new-message rebuild lost recovery state: needs=%v err=%+v blocked=%v", sp.routerNeedsNetRebuild, sp.routerErr, sp.routerBlockedTriggersLocked())
		}
		sp.mu.Unlock()

		// Re-seed live pane & let next recovery tick succeed -> clears routerErr, routerNeedsNetRebuild, and routerBlockedTriggers.
		mock.mu.Lock()
		mock.panes = append(mock.panes, workerErrMockPane{
			name: routerName, paneID: "w-stale-2:p1", wsID: "w-stale-2",
			kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n", session: "sess-net-say",
		})
		mock.mu.Unlock()
		sp.tickRouter(ctx)

		closed, starts, prompts := mock.snapshot()
		if !slices.Contains(closed, "w-stale") {
			t.Fatalf("expected old workspace w-stale closed before delivery, closed=%v", closed)
		}
		if len(starts) != 1 || len(starts[0].args) < 2 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-net-say" {
			t.Fatalf("expected lossless resume rebuild, starts=%+v", starts)
		}
		if len(prompts) != 1 || prompts[0].target != starts[0].paneID || !strings.Contains(prompts[0].text, "网络恢复了") {
			t.Fatalf("expected new message delivered to rebuilt pane %q, got prompts=%+v", starts[0].paneID, prompts)
		}

		sp.mu.Lock()
		stillNeeds := sp.routerNeedsNetRebuild
		stillErr := sp.routerErr
		stillBlocked := slices.Clone(sp.routerBlockedTriggersLocked())
		sp.mu.Unlock()
		if stillNeeds || stillErr != nil || len(stillBlocked) != 0 {
			t.Fatalf("after successful rebuild: needs=%v err=%+v blocked=%v, want false/nil/empty", stillNeeds, stillErr, stillBlocked)
		}
	})

	t.Run("manual resend via ResendEntry rebuilds router pane before delivery", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{
				name:    routerName,
				paneID:  "w-resend:p1",
				wsID:    "w-resend",
				kind:    "claude",
				status:  "idle",
				cwd:     t.TempDir(),
				screen:  "❯ \n",
				session: "sess-net-resend",
			},
		})
		sp.mu.Lock()
		e := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "重发这条消息", At: time.Now().Add(-time.Minute)}
		sp.st.Entries = append(sp.st.Entries, e)
		orig := sp.ingestLocked("chat", mainThread, "you", e.Text, "", routerName, e.ID)
		orig.Status = "delivered"
		orig.Targets = nil
		sp.recordBlockedTriggersLocked([]string{orig.ID})
		sp.routerErr = classifyRouterError("claude", "Error: fetch failed", 3)
		sp.mu.Unlock()

		_, state, alreadyActive, err := sp.ResendEntry(e.ID)
		if err != nil || alreadyActive || state != "queued" {
			t.Fatalf("ResendEntry = (%q, %v, %v), want queued/false/nil", state, alreadyActive, err)
		}

		sp.tickRouter(ctx)

		closed, starts, prompts := mock.snapshot()
		if !slices.Contains(closed, "w-resend") {
			t.Fatalf("resend must close old pane w-resend, closed=%v", closed)
		}
		if len(starts) != 1 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-net-resend" {
			t.Fatalf("resend must resume sess-net-resend, starts=%+v", starts)
		}
		if len(prompts) != 1 || prompts[0].target != starts[0].paneID || !strings.Contains(prompts[0].text, "重发这条消息") {
			t.Fatalf("resent message must deliver to rebuilt pane %q, got %+v", starts[0].paneID, prompts)
		}
	})
}

func TestWorkerNetworkRegexCoverageAndSecondRetryLosslessRebuild(t *testing.T) {
	t.Parallel()

	networkCases := []string{
		"⚠ Error: dial tcp 203.0.113.10:443: connect: connection refused",
		"⚠ Error: dial tcp: lookup api.example.com: no such host",
		"Error: getaddrinfo ENOTFOUND api.example.com",
		"Error: connect ECONNREFUSED 127.0.0.1:7890",
		"⚠ Error: network is unreachable",
		"Error: connect ENETUNREACH 203.0.113.10:443",
		"Error: connect EHOSTUNREACH 203.0.113.10:443",
		"⚠ Error: fetch failed",
		"Error: socket hang up",
		"Error: connect ETIMEDOUT 203.0.113.10:443",
		"⚠ Error: request timed out",
		"Error: upstream timed out after 30s",
		"⚠ Error: connection closed before response completed",
		"■ API Error: connection reset by peer",
	}
	for _, msg := range networkCases {
		detected := workerSummaryError(msg)
		if detected == "" {
			t.Errorf("workerSummaryError(%q) = empty, want detected", msg)
			continue
		}
		cls := classifyWorkerAPIError(detected)
		if !cls.Retryable || !cls.Network {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=true Network=true", msg, cls)
		}
	}

	// Non-transient auth / login timeout / quota / 429 must NOT be misclassified.
	nonNetworkChecks := []struct {
		msg       string
		retryable bool
		rateLimit bool
	}{
		{"API Error: 401 Unauthorized: token expired", false, false},
		{"Login timed out · Please run /login", false, false},
		{"Authentication timed out, please sign in", false, false},
		{"You've hit your usage limit · resets in 4h", false, false},
		{"API Error: 429 Too Many Requests", true, true},
		{"API Error: 503 Service Unavailable", true, false},
	}
	for _, tc := range nonNetworkChecks {
		cls := classifyWorkerAPIError(tc.msg)
		if cls.Retryable != tc.retryable || cls.RateLimit != tc.rateLimit || cls.Network {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want retryable=%v rateLimit=%v network=false", tc.msg, cls, tc.retryable, tc.rateLimit)
		}
	}

	// Normal prose or command-timeout mentions must NOT pollute workerQuotaRe or workerSummaryError.
	for _, benign := range []string{
		"⏺ Fixed the fetch failed and connection refused handling; all tests passed.",
		"⏺ The curl test timed out after 5s, so I bumped the timeout.",
		"Error: bash command timed out after 30s",
		"connection closed gracefully by peer script",
	} {
		if got := workerSummaryError(benign); got != "" {
			t.Fatalf("benign line false-positived as error (%q): %q", benign, got)
		}
	}
	for _, broad := range []string{"fetch failed", "connection closed", "timed out"} {
		if workerQuotaRe.MatchString(broad) {
			t.Fatalf("workerQuotaRe must not match unconstrained broad phrase %q", broad)
		}
	}

	// End-to-end: worker hits network error -> 1st retry in-place, 2nd retry closes old pane & --resume rebuilds.
	ctx := context.Background()
	_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
		{
			name:    "wk-net",
			paneID:  "w-wk1:p1",
			wsID:    "w-wk1",
			kind:    "claude",
			status:  "working",
			cwd:     t.TempDir(),
			screen:  "Working...",
			session: "sess-wk-net-1",
		},
	})
	sp.st.Workers["wk-net"] = &Worker{
		Name: "wk-net", Kind: "claude", Cwd: t.TempDir(), Task: "audit module",
		Thread: mainThread, PaneID: "w-wk1:p1", WorkspaceID: "w-wk1", Session: "sess-wk-net-1",
		CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
	}

	// 1st network failure -> retry #1 in-place (no rebuild).
	mock.setPane("wk-net", "done", "⚠ Error: fetch failed\n❯ ")
	sp.tickWorkers(ctx, false)
	waitUntil(t, 2*time.Second, "worker retry #1 prompt", func() bool {
		_, _, pr := mock.snapshot()
		return len(pr) >= 1
	})
	closed, starts, _ := mock.snapshot()
	if len(closed) != 0 || len(starts) != 0 {
		t.Fatalf("worker retry #1 must be in-place: closed=%v starts=%+v", closed, starts)
	}

	// Retry #1 works then fails again on ECONNREFUSED -> retry #2 must close w-wk1, --resume rebuild, then prompt new pane.
	mock.setPane("wk-net", "working", "❯ "+workerRetryPrompt+"\nThinking...")
	sp.tickWorkers(ctx, false)
	mock.setPane("wk-net", "done", "❯ "+workerRetryPrompt+"\n⚠ Error: connect ECONNREFUSED 127.0.0.1:7890\n❯ ")
	sp.tickWorkers(ctx, false)

	waitUntil(t, 2*time.Second, "worker retry #2 rebuild + prompt", func() bool {
		_, _, pr := mock.snapshot()
		return len(pr) >= 2
	})
	closed, starts, prompts := mock.snapshot()
	if !slices.Contains(closed, "w-wk1") {
		t.Fatalf("worker retry #2 must close w-wk1, closed=%v", closed)
	}
	if len(starts) != 1 || starts[0].kind != "claude" || len(starts[0].args) < 2 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-wk-net-1" {
		t.Fatalf("worker retry #2 must relaunch with --resume sess-wk-net-1, got starts=%+v", starts)
	}
	if prompts[1].target != starts[0].paneID || !strings.Contains(prompts[1].text, workerRetryMark) {
		t.Fatalf("worker retry #2 prompt = %+v, want target %q", prompts[1], starts[0].paneID)
	}
	sp.mu.Lock()
	gotPane := sp.st.Workers["wk-net"].PaneID
	gotSess := sp.st.Workers["wk-net"].Session
	sp.mu.Unlock()
	if gotPane != starts[0].paneID || gotSess != "sess-wk-net-1" {
		t.Fatalf("worker binding after rebuild: pane=%q sess=%q, want %q / sess-wk-net-1", gotPane, gotSess, starts[0].paneID)
	}
}

func TestRebuildFailureBackoffAndConcurrencyGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("router retry #2 rebuild failure still runs retry #3 and recovers losslessly", func(t *testing.T) {
		t.Parallel()
		netScreen := "Reply with `calico reply`.\n⚠ Error: dial tcp 203.0.113.10:443: connect: network is unreachable\n❯ \n"
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{
				name: routerName, paneID: "w-old:p1", wsID: "w-old",
				kind: "claude", status: "idle", cwd: t.TempDir(), screen: netScreen, session: "sess-r-fail2",
			},
		})
		t.Cleanup(sp.cancelRouterRetry)
		sp.mu.Lock()
		sp.routerNetworkRetryWaits = []time.Duration{15 * time.Millisecond, 15 * time.Millisecond, 15 * time.Millisecond}
		sp.routerRetries = 1
		trig := sp.ingestLocked("chat", mainThread, "you", "继续排查", "", routerName, "e-r-fail2")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerTurnSession = "sess-r-fail2"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.mu.Unlock()

		// Fail retry #2's agent.start once -> must NOT prompt dead pane, must schedule retry #3 and succeed on #3.
		mock.mu.Lock()
		mock.failStartsLeft = 1
		mock.mu.Unlock()

		sp.routerSettled(ctx, "w-old:p1")
		waitUntil(t, 3*time.Second, "retry #3 rebuild + prompt after #2 rebuild failure", func() bool {
			_, starts, prompts := mock.snapshot()
			return len(starts) == 1 && len(prompts) == 1
		})
		waitForRouterRetryIdle(t, sp, 2*time.Second)

		_, starts, prompts := mock.snapshot()
		if len(starts) != 1 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-r-fail2" {
			t.Fatalf("retry #3 must resume sess-r-fail2, starts=%+v", starts)
		}
		if len(prompts) != 1 || prompts[0].target != starts[0].paneID {
			t.Fatalf("must only prompt rebuilt pane after recovery (never dead pane), prompts=%+v", prompts)
		}
	})

	t.Run("router rebuild exhaustion preserves routerErr, routerBlockedTriggers, and routerNeedsNetRebuild without backticks", func(t *testing.T) {
		t.Parallel()
		netScreen := "Reply with `calico reply`.\n⚠ Error: dial tcp 203.0.113.10:443: connect: network is unreachable\n❯ \n"
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{
				name: routerName, paneID: "w-exh:p1", wsID: "w-exh",
				kind: "claude", status: "idle", cwd: t.TempDir(), screen: netScreen, session: "sess-r-exh",
			},
		})
		t.Cleanup(sp.cancelRouterRetry)
		sp.mu.Lock()
		sp.routerNetworkRetryWaits = []time.Duration{15 * time.Millisecond, 15 * time.Millisecond, 15 * time.Millisecond}
		sp.routerRetries = 1
		trig := sp.ingestLocked("chat", mainThread, "you", "别丢这条", "", routerName, "e-r-exh")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerTurnSession = "sess-r-exh"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.mu.Unlock()

		mock.mu.Lock()
		mock.failStartsLeft = 5
		mock.mu.Unlock()

		sp.routerSettled(ctx, "w-exh:p1")
		waitUntil(t, 3*time.Second, "router rebuild retries exhausted", func() bool {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return sp.routerErr != nil && !sp.routerRetrying
		})

		sp.mu.Lock()
		rErr := sp.routerErr
		needsRebuild := sp.routerNeedsNetRebuild
		blocked := slices.Clone(sp.routerBlockedTriggersLocked())
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "network" || rErr.Retries != 3 {
			t.Fatalf("routerErr = %+v, want network retries=3", rErr)
		}
		if !needsRebuild || !slices.Contains(blocked, trig.ID) {
			t.Fatalf("needsRebuild=%v blocked=%v, want true and contain %s", needsRebuild, blocked, trig.ID)
		}
		if _, _, prompts := mock.snapshot(); len(prompts) != 0 {
			t.Fatalf("failed rebuilds must never prompt dead pane, got prompts=%+v", prompts)
		}
		for _, e := range entries {
			if e.Role == "event" && e.Tone == "error" && strings.Contains(e.Text, "`") {
				t.Fatalf("error event must never contain backtick command: %q", e.Text)
			}
		}
	})

	t.Run("rebuild without a session to resume gives the turn to the new one again", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-nosess:p1", wsID: "w-nosess", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n"},
		})
		sp.mu.Lock()
		trig := sp.ingestLocked("chat", mainThread, "you", "看下构建日志", "", routerName, "e-nosess")
		trig.Status, trig.Targets = "delivered", nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerRetrying, sp.routerRetryGen, sp.routerRetries, sp.routerNeedsNetRebuild = true, 3, 2, true
		sp.mu.Unlock()

		sp.runRouterRetry(3, true)
		_, starts, prompts := mock.snapshot()
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(starts) != 1 || slices.Contains(starts[0].args, "--resume") || len(prompts) != 0 {
			t.Fatalf("starts=%+v prompts=%+v, want one new session and no retry prompt", starts, prompts)
		}
		if !sp.routerFresh || sp.routerRetrying || trig.Status != "queued" || len(sp.routerBlockedTriggersLocked()) != 0 {
			t.Fatalf("fresh=%v retrying=%v trigger=%s blocked=%v", sp.routerFresh, sp.routerRetrying, trig.Status, sp.routerBlockedTriggersLocked())
		}
	})

	t.Run("the retry after a failed rebuild outlives the ticks that find no router", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, nil)
		t.Cleanup(sp.cancelRouterRetry)
		sp.mu.Lock()
		trig := sp.ingestLocked("chat", mainThread, "you", "看下构建日志", "", routerName, "e-gone")
		trig.Status, trig.Targets = "delivered", nil
		sp.routerTurnTriggers, sp.routerTurnSession = []string{trig.ID}, "sess-gone"
		sp.routerRetries, sp.routerNeedsNetRebuild = 3, true
		sp.scheduleRouterRetryLocked(400*time.Millisecond, true)
		sp.ingestLocked("timer", mainThread, "timer", "每日检查", "", routerName, "")
		sp.mu.Unlock()

		sp.tickRouter(ctx)
		sp.mu.Lock()
		kept := sp.routerRetrying && slices.Equal(sp.routerTurnTriggers, []string{trig.ID})
		sp.mu.Unlock()
		if _, starts, _ := mock.snapshot(); !kept || len(starts) != 0 {
			t.Fatalf("after a tick: retry kept=%v starts=%+v, want it kept and nothing started ahead of it", kept, starts)
		}
		waitUntil(t, 3*time.Second, "the retry's rebuild and prompt", func() bool {
			_, starts, prompts := mock.snapshot()
			return len(starts) == 1 && slices.Contains(starts[0].args, "sess-gone") && len(prompts) == 1
		})
	})

	t.Run("a message never closes a router with a turn on", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-busy:p1", wsID: "w-busy", kind: "claude", status: "working", cwd: t.TempDir(), screen: "✻ Working… (3s · esc to interrupt)\n", session: "sess-busy"},
		})
		sp.mu.Lock()
		sp.routerErr = classifyRouterError("claude", "Error: fetch failed", 3)
		sp.routerNeedsNetRebuild = true
		sp.routerAskedAt = time.Now()
		sp.routerTurnTriggers = []string{"t-background"}
		sp.ingestLocked("chat", mainThread, "you", "好了吗？", "", routerName, "e-busy")
		sp.mu.Unlock()
		sp.tickRouter(ctx)
		if closed, starts, _ := mock.snapshot(); len(closed) != 0 || len(starts) != 0 {
			t.Fatalf("closed=%v starts=%+v, want the working router left alone", closed, starts)
		}
	})

	t.Run("a Hub update during a rebuild takes the retry along", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-upd:p1", wsID: "w-upd", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n", session: "sess-upd"},
		})
		mock.onStartHook = func() {
			sp.mu.Lock()
			sp.hubUpdating = true
			sp.mu.Unlock()
		}
		sp.mu.Lock()
		sp.routerRetrying, sp.routerRetryGen, sp.routerRetries, sp.routerNeedsNetRebuild = true, 4, 2, true
		sp.routerTurnPane, sp.routerTurnSession, sp.routerTurnTriggers = "w-upd:p1", "sess-upd", []string{"t-upd"}
		sp.mu.Unlock()
		sp.runRouterRetry(4, true)
		sp.mu.Lock()
		defer sp.mu.Unlock()
		cp := sp.hubRestartCheckpointLocked("dev")
		if cp.RetryAt.IsZero() || cp.NetRebuild || !slices.Equal(cp.Turn.Triggers, []string{"t-upd"}) || cp.Turn.PaneID == "w-upd:p1" {
			t.Fatalf("checkpoint = %+v, want the retry, on the rebuilt pane", cp)
		}
		if _, _, prompts := mock.snapshot(); len(prompts) != 0 {
			t.Fatalf("prompted during the update: %+v", prompts)
		}
	})

	t.Run("runRouterRetry leaves a retry to the Hub update, and clears routerRetrying once superseded", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-sup:p1", wsID: "w-sup", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n", session: "sess-sup"},
		})
		sub := make(chan struct{}, 8)
		sp.mu.Lock()
		sp.subs[sub] = true
		sp.routerRetrying = true
		sp.routerRetryGen = 7
		sp.hubUpdating = true
		sp.mu.Unlock()

		sp.runRouterRetry(7, true)
		sp.mu.Lock()
		retrying1 := sp.routerRetrying
		sp.hubUpdating = false
		sp.mu.Unlock()
		if !retrying1 {
			t.Fatal("a retry due during a Hub update must stay for its checkpoint")
		}

		// Mid-rebuild superseded (!routerAskedAt.IsZero()) must also clear routerRetrying & broadcast SSE.
		mock.mu.Lock()
		mock.onStartHook = func() {
			sp.mu.Lock()
			sp.routerAskedAt = time.Now()
			sp.mu.Unlock()
		}
		mock.mu.Unlock()
		sp.mu.Lock()
		sp.routerRetrying = true
		sp.routerRetryGen = 8
		sp.routerRetries = 2
		sp.routerNeedsNetRebuild = true
		sp.routerTurnPane = "w-sup:p1"
		sp.routerTurnSession = "sess-sup"
		sp.mu.Unlock()

		sp.runRouterRetry(8, true)
		sp.mu.Lock()
		retrying2 := sp.routerRetrying
		sp.mu.Unlock()
		if retrying2 {
			t.Fatal("superseded post-rebuild return must reset routerRetrying=false")
		}
		select {
		case <-sub:
		default:
			t.Fatal("superseded post-rebuild return must broadcast SSE")
		}
	})

	t.Run("same-engine model switch clears routerNeedsNetRebuild without RestartRouter", func(t *testing.T) {
		t.Parallel()
		srv, sp, _ := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-mod:p1", wsID: "w-mod", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n"},
		})
		sp.mu.Lock()
		sp.routerNeedsNetRebuild = true
		sp.mu.Unlock()

		req := httptest.NewRequest(http.MethodPost, "/api/super/router/engine", strings.NewReader(`{"kind":"claude","model":"claude-sonnet-4-5","confirm":true}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.superSwitchRouterEngine(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("same-engine model switch status=%d body=%s", rec.Code, rec.Body.String())
		}
		sp.mu.Lock()
		stillNeeds := sp.routerNeedsNetRebuild
		sp.mu.Unlock()
		if stillNeeds {
			t.Fatal("same-engine model switch must clear routerNeedsNetRebuild")
		}
	})

	t.Run("a new engine or model takes over the message waiting for its retry", func(t *testing.T) {
		t.Parallel()
		for path, body := range map[string]string{
			"/api/super/router/engine":      `{"kind":"codex","confirm":true,"force":true}`,
			"/api/super/router/engine?same": `{"kind":"claude","model":"claude-sonnet-4-5","confirm":true,"force":true}`,
			"/api/super/settings":           `{"router_model":"claude-sonnet-4-5"}`,
		} {
			for _, gone := range []bool{false, true} {
				var panes []workerErrMockPane
				if !gone {
					panes = []workerErrMockPane{{name: routerName, paneID: "w-sw:p1", wsID: "w-sw", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n", session: "sess-sw"}}
				}
				srv, sp, mock := newNetRebuildTestEnv(t, panes)
				sp.mu.Lock()
				chat := sp.ingestLocked("chat", mainThread, "you", "看下构建日志", "", routerName, "e-switch")
				timer := sp.ingestLocked("timer", mainThread, "timer", "每日检查", "", routerName, "")
				report := sp.ingestLocked("worker", mainThread, "wk", "report from wk:\n完成", "", routerName, "")
				for _, tr := range []*Trigger{chat, timer, report} {
					tr.Status, tr.Targets = "delivered", nil
				}
				sp.routerTurnTriggers = []string{chat.ID, timer.ID, report.ID}
				sp.routerRetries, sp.routerNeedsNetRebuild = 3, true
				sp.scheduleRouterRetryLocked(time.Hour, true)
				sp.mu.Unlock()

				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				rec := httptest.NewRecorder()
				if strings.HasSuffix(path, "settings") {
					srv.superPatchSettings(rec, req)
				} else {
					srv.superSwitchRouterEngine(rec, req)
				}
				waitUntil(t, 5*time.Second, path+": a new router", func() bool {
					sp.mu.Lock()
					defer sp.mu.Unlock()
					_, starts, _ := mock.snapshot()
					return len(starts) == 1 && !sp.routerLaunching
				})
				sp.mu.Lock()
				if rec.Code/100 != 2 || sp.routerRetrying || chat.Status != "queued" || report.Status != "queued" || timer.Status == "queued" {
					t.Errorf("%s gone=%v: HTTP %d retrying=%v chat=%s report=%s timer=%s, want all but the timer queued for the new router", path, gone, rec.Code, sp.routerRetrying, chat.Status, report.Status, timer.Status)
				}
				sp.mu.Unlock()
				if _, _, prompts := mock.snapshot(); len(prompts) != 0 {
					t.Errorf("%s gone=%v: prompted the old router: %+v", path, gone, prompts)
				}
			}
		}
	})

	t.Run("a new model saved during a rebuild leaves the retry to finish", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w-mid:p1", wsID: "w-mid", kind: "claude", status: "idle", cwd: t.TempDir(), screen: "❯ \n", session: "sess-mid"},
		})
		mock.onStartHook = func() {
			rec := httptest.NewRecorder()
			srv.superPatchSettings(rec, httptest.NewRequest(http.MethodPatch, "/api/super/settings", strings.NewReader(`{"router_model":"claude-sonnet-4-5"}`)))
			if rec.Code != http.StatusOK {
				t.Errorf("save settings: HTTP %d %s", rec.Code, rec.Body.String())
			}
		}
		sp.mu.Lock()
		sp.routerRetrying, sp.routerRetryGen, sp.routerRetries, sp.routerNeedsNetRebuild = true, 5, 2, true
		sp.routerTurnPane, sp.routerTurnSession, sp.routerTurnTriggers = "w-mid:p1", "sess-mid", []string{"t-mid"}
		sp.mu.Unlock()
		sp.runRouterRetry(5, true)
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if _, _, prompts := mock.snapshot(); len(prompts) != 1 || sp.routerAskedAt.IsZero() || !slices.Equal(sp.routerTurnTriggers, []string{"t-mid"}) {
			t.Fatalf("prompts=%+v asked=%v turn=%v, want the turn carried on and watched", prompts, sp.routerAskedAt, sp.routerTurnTriggers)
		}
	})

	t.Run("worker retry #2 rebuild failure keeps retry #3 alive and recovers losslessly", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newNetRebuildTestEnv(t, []workerErrMockPane{
			{
				name: "wk-fail2", paneID: "w-wkf:p1", wsID: "w-wkf",
				kind: "claude", status: "working", cwd: t.TempDir(), screen: "Working...", session: "sess-wk-fail2",
			},
		})
		t.Cleanup(sp.cancelAllWorkerRetries)
		sp.st.Workers["wk-fail2"] = &Worker{
			Name: "wk-fail2", Kind: "claude", Cwd: t.TempDir(), Task: "retry rebuild",
			Thread: mainThread, PaneID: "w-wkf:p1", WorkspaceID: "w-wkf", Session: "sess-wk-fail2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working", RetryCount: 1,
		}

		// Fail rebuild once (retry #2) -> must NOT prompt dead pane or mark error; retry #3 succeeds!
		mock.mu.Lock()
		mock.failStartsLeft = 1
		mock.mu.Unlock()

		mock.setPane("wk-fail2", "done", "⚠ Error: connect ECONNREFUSED 127.0.0.1:7890\n❯ ")
		sp.tickWorkers(ctx, false)

		waitUntil(t, 3*time.Second, "worker retry #3 rebuild + prompt", func() bool {
			_, starts, prompts := mock.snapshot()
			return len(starts) == 1 && len(prompts) == 1
		})

		_, starts, prompts := mock.snapshot()
		if len(starts) != 1 || starts[0].args[0] != "--resume" || starts[0].args[1] != "sess-wk-fail2" {
			t.Fatalf("worker retry #3 must resume sess-wk-fail2, starts=%+v", starts)
		}
		if len(prompts) != 1 || prompts[0].target != starts[0].paneID {
			t.Fatalf("worker must not prompt dead pane on rebuild failure, prompts=%+v", prompts)
		}
		sp.mu.Lock()
		w := sp.st.Workers["wk-fail2"]
		st, rc, pane := w.Status, w.RetryCount, w.PaneID
		sp.mu.Unlock()
		if st == "error" || rc != 3 || pane != starts[0].paneID {
			t.Fatalf("worker after retry #3 recovery: status=%q retryCount=%d pane=%q", st, rc, pane)
		}
	})
}
