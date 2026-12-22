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
	"testing/fstest"
	"time"
)

type livenessMockPane struct {
	name    string
	paneID  string
	wsID    string
	kind    string
	status  string
	cwd     string
	sess    string
	title   string
	screen  string
	notLive bool // omit from pane.list (simulates vanished pane with stale name registry)
}

type livenessMockHerdr struct {
	mu           sync.Mutex
	panes        []livenessMockPane
	closedWS     []string
	createdWS    []string
	startCalls   int
	onAgentStart func(m *livenessMockHerdr, params map[string]any) (any, error)
	nextWS       int
}

func (m *livenessMockHerdr) conn() *herdrConn {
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

func (m *livenessMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "agent.list":
		as := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.name == "" && p.kind == "" {
				continue
			}
			item := map[string]any{
				"pane_id":                 p.paneID,
				"workspace_id":            p.wsID,
				"agent_status":            p.status,
				"cwd":                     p.cwd,
				"interactive_ready":       true,
				"terminal_title_stripped": p.title,
			}
			if p.name != "" {
				item["name"] = p.name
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
		return map[string]any{"type": "agent_list", "agents": as}, nil
	case "pane.list":
		ps := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.notLive {
				continue
			}
			item := map[string]any{
				"pane_id":                 p.paneID,
				"workspace_id":            p.wsID,
				"agent_status":            p.status,
				"cwd":                     p.cwd,
				"terminal_title_stripped": p.title,
			}
			if p.kind != "" {
				item["agent"] = p.kind
			} else {
				item["agent"] = nil
			}
			ps = append(ps, item)
		}
		return map[string]any{"type": "pane_list", "panes": ps}, nil
	case "pane.read":
		pid, _ := params["pane_id"].(string)
		for _, p := range m.panes {
			if p.paneID == pid && !p.notLive {
				return map[string]any{"read": map[string]any{"text": p.screen, "revision": 1}}, nil
			}
		}
		return nil, &HerdrError{Code: "pane_not_found", Message: "pane not found"}
	case "workspace.create":
		m.nextWS++
		wsID := fmt.Sprintf("ws-new-%d", m.nextWS)
		paneID := fmt.Sprintf("%s:p1", wsID)
		cwd, _ := params["cwd"].(string)
		m.createdWS = append(m.createdWS, wsID)
		m.panes = append(m.panes, livenessMockPane{
			paneID: paneID,
			wsID:   wsID,
			cwd:    cwd,
			status: "unknown",
			title:  "user@host:" + cwd,
			screen: "$ ",
		})
		return map[string]any{
			"workspace": map[string]any{"workspace_id": wsID},
			"root_pane": map[string]any{"pane_id": paneID},
		}, nil
	case "workspace.close":
		wsID, _ := params["workspace_id"].(string)
		m.closedWS = append(m.closedWS, wsID)
		kept := m.panes[:0]
		for _, p := range m.panes {
			if p.wsID != wsID {
				kept = append(kept, p)
			}
		}
		m.panes = kept
		return map[string]any{"ok": true}, nil
	case "agent.start":
		m.startCalls++
		if m.onAgentStart != nil {
			cb := m.onAgentStart
			m.mu.Unlock()
			res, err := cb(m, params)
			m.mu.Lock()
			return res, err
		}
		pid, _ := params["pane_id"].(string)
		name, _ := params["name"].(string)
		kind, _ := params["kind"].(string)
		// Enforce unique agent name just like real herdr 0.9.5.
		for _, p := range m.panes {
			if p.name == name && p.paneID != pid {
				st := p.status
				if st == "" || st == "unknown" {
					st = "Unknown"
				}
				return nil, &HerdrError{
					Code: "agent_name_taken",
					Message: fmt.Sprintf("%s is already used; candidates: terminal_id=term_%s pane_id=%s workspace_id=%s tab_id=%s:t1 cwd=%s status=%s",
						name, p.wsID, p.paneID, p.wsID, p.wsID, p.cwd, st),
				}
			}
		}
		for i := range m.panes {
			if m.panes[i].paneID == pid {
				m.panes[i].name = name
				m.panes[i].kind = kind
				m.panes[i].status = "idle"
				m.panes[i].title = kind + " --dangerously-skip-permissions"
			}
		}
		return map[string]any{"ok": true}, nil
	default:
		return map[string]any{"ok": true}, nil
	}
}

func newLivenessTestEnv(t *testing.T, mock *livenessMockHerdr) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := defaultState(dir)
	st.Settings.Paused = true
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"claude", "codex", "agy"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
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
				startedAt: time.Now().Add(-10 * time.Minute),
			},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	srv.sup = sp
	return srv, sp
}

func callSuperSpawn(t *testing.T, srv *Server, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/super/spawn", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	srv.superSpawn(rec, req)
	return rec
}

// P0-1: herdr reports agent=null past 30s/45s threshold, but pane title, screen
// content, or bound transcript mtime shows the worker is still alive.
func TestP01_NoAgentLivenessCrossCheckPreventsFalseFailed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()

	t.Run("alive_by_pane_title", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{{
				name:   "wk-title",
				paneID: "w11:p1",
				wsID:   "w11",
				kind:   "", // herdr detector lost agent
				status: "unknown",
				cwd:    "/tmp/proj",
				title:  "agy --model default-model --dangerously-skip-permissions",
				screen: "Running test suite...\n",
			}},
		}
		_, sp := newLivenessTestEnv(t, mock)
		sp.mu.Lock()
		sp.st.Workers["wk-title"] = &Worker{
			Name: "wk-title", Kind: "antigravity", Cwd: "/tmp/proj", Task: "audit",
			Thread: mainThread, PaneID: "w11:p1", WorkspaceID: "w11",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "working",
		}
		sp.noAgent["wk-title"] = now.Add(-1 * time.Minute)
		sp.mu.Unlock()

		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-title"]
		if w.Ended || w.Status == "failed" {
			t.Fatalf("alive worker (agent title) was falsely marked failed: %+v", w)
		}
		if since := sp.noAgent["wk-title"]; time.Since(since) > 5*time.Second {
			t.Fatalf("expected noAgent timer reset after liveness check, got age %v", time.Since(since))
		}
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "isn't running in its pane") {
				t.Fatalf("unexpected false failure alert: %+v", tr)
			}
		}
	})

	t.Run("alive_by_screen_content", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{{
				name:   "wk-screen",
				paneID: "w12:p1",
				wsID:   "w12",
				kind:   "",
				status: "unknown",
				cwd:    "/tmp/proj",
				title:  "terminal", // generic title
				screen: "● [22:28:22] 35m timer running\n? for shortcuts   auto · high\n",
			}},
		}
		_, sp := newLivenessTestEnv(t, mock)
		sp.mu.Lock()
		sp.st.Workers["wk-screen"] = &Worker{
			Name: "wk-screen", Kind: "antigravity", Cwd: "/tmp/proj", Task: "run",
			Thread: mainThread, PaneID: "w12:p1", WorkspaceID: "w12",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "working",
		}
		sp.noAgent["wk-screen"] = now.Add(-1 * time.Minute)
		sp.mu.Unlock()

		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-screen"]
		if w.Ended || w.Status == "failed" {
			t.Fatalf("alive worker (agent screen UI) was falsely marked failed: %+v", w)
		}
		if len(sp.st.Triggers) != 0 {
			t.Fatalf("expected 0 failure triggers, got %+v", sp.st.Triggers)
		}
	})

	t.Run("alive_by_transcript_mtime", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{{
				name:   "wk-log",
				paneID: "w13:p1",
				wsID:   "w13",
				kind:   "",
				status: "unknown",
				cwd:    "/tmp/proj",
				title:  "user@host:/tmp/proj", // generic shell-like title
				screen: "building artifacts...\n",
			}},
		}
		srv, sp := newLivenessTestEnv(t, mock)
		sessID := "11111111-2222-4333-8444-555555555555"
		logsDir := filepath.Join(srv.home, ".gemini", "antigravity-cli", "brain", sessID, ".system_generated", "logs")
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		shortLog := filepath.Join(logsDir, "transcript.jsonl")
		fullLog := filepath.Join(logsDir, "transcript_full.jsonl")
		if err := os.WriteFile(shortLog, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullLog, []byte("{\"step\":1}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		oldTime := now.Add(-10 * time.Minute)
		recentTime := now.Add(-5 * time.Second)
		_ = os.Chtimes(shortLog, oldTime, oldTime)
		_ = os.Chtimes(fullLog, recentTime, recentTime)

		sp.mu.Lock()
		sp.st.Workers["wk-log"] = &Worker{
			Name: "wk-log", Kind: "antigravity", Cwd: "/tmp/proj", Task: "run",
			Thread: mainThread, PaneID: "w13:p1", WorkspaceID: "w13", Session: sessID,
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "working",
		}
		sp.noAgent["wk-log"] = now.Add(-1 * time.Minute)
		sp.mu.Unlock()

		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-log"]
		if w.Ended || w.Status == "failed" {
			t.Fatalf("alive worker (advancing transcript_full.jsonl mtime) was falsely marked failed: %+v", w)
		}
	})

	t.Run("truly_dead_shell_marks_failed", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			panes: []livenessMockPane{{
				name:   "wk-dead",
				paneID: "w14:p1",
				wsID:   "w14",
				kind:   "",
				status: "unknown",
				cwd:    "/tmp/proj",
				// Even if the shell didn't reset the terminal title, a bare shell prompt
				// with fatal error and no advancing transcript must still fail cleanly.
				title:  "agy --model default-model",
				screen: "Error: binary crashed\nuser@host:/tmp/proj$ \n",
			}},
		}
		_, sp := newLivenessTestEnv(t, mock)
		sp.mu.Lock()
		sp.st.Workers["wk-dead"] = &Worker{
			Name: "wk-dead", Kind: "antigravity", Cwd: "/tmp/proj", Task: "run",
			Thread: mainThread, PaneID: "w14:p1", WorkspaceID: "w14",
			CreatedBy: routerName, CreatedAt: now.Add(-5 * time.Minute), Status: "working",
		}
		sp.noAgent["wk-dead"] = now.Add(-1 * time.Minute)
		sp.mu.Unlock()

		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-dead"]
		if !w.Ended || w.Status != "failed" {
			t.Fatalf("truly dead worker should be marked failed, got %+v", w)
		}
		foundAlert := false
		for _, tr := range sp.st.Triggers {
			if strings.Contains(tr.Text, "not running in pane") {
				foundAlert = true
				break
			}
		}
		if !foundAlert {
			t.Fatalf("expected failure trigger for truly dead worker, got %+v", sp.st.Triggers)
		}
	})
}

func TestP02_ParseNameTakenCandidates(t *testing.T) {
	t.Parallel()
	msg := "fix-ui is already used; candidates: terminal_id=term_abc123 pane_id=w11P:p1 workspace_id=w11P tab_id=w11P:t1 cwd=/tmp/my project/calico status=Unknown, terminal_id=term_def456 pane_id=w12Q:p2 workspace_id=w12Q tab_id=w12Q:t1 cwd=/tmp/other status=Idle"
	got := parseNameTakenCandidates(msg, "mac")
	if len(got) != 2 {
		t.Fatalf("parsed %d candidates, want 2: %+v", len(got), got)
	}
	if got[0].TerminalID != "term_abc123" || got[0].PaneID != "w11P:p1@mac" || got[0].WorkspaceID != "w11P@mac" || got[0].TabID != "w11P:t1@mac" || got[0].Cwd != "/tmp/my project/calico" || got[0].Status != "Unknown" {
		t.Fatalf("candidate[0] mismatch: %+v", got[0])
	}
	if got[1].TerminalID != "term_def456" || got[1].PaneID != "w12Q:p2@mac" || got[1].WorkspaceID != "w12Q@mac" || got[1].Status != "Idle" {
		t.Fatalf("candidate[1] mismatch: %+v", got[1])
	}
}

// P0-2: Narrowing server.go:1107 from Contains("name") to exact "agent_name_taken"
// ensures transient non-name_taken errors whose code happens to include "name" are retried.
func TestP02_StartAgentRetriesNonNameTakenNameError(t *testing.T) {
	t.Parallel()
	calls := 0
	mock := &livenessMockHerdr{
		onAgentStart: func(m *livenessMockHerdr, params map[string]any) (any, error) {
			calls++
			if calls == 1 {
				return nil, &HerdrError{Code: "pane_name_initializing", Message: "shell still starting"}
			}
			return map[string]any{"ok": true}, nil
		},
	}
	srv, _ := newLivenessTestEnv(t, mock)
	srv.startRetryInterval = 5 * time.Millisecond
	pane, ws, err := srv.startAgentWithPrompt(context.Background(), "", "agy", "wk-retry", srv.home, "wk-retry", nil, "")
	if err != nil {
		t.Fatalf("startAgentWithPrompt should retry non-agent_name_taken error, got err=%v", err)
	}
	if calls != 2 || pane == "" || ws == "" {
		t.Fatalf("calls=%d pane=%q ws=%q, want 2 attempts and valid ids", calls, pane, ws)
	}
}

// P0-2 (live candidate re-bind) + P0-3 (close unused new workspace):
// Reproduces the exact incident where the original worker pane is still alive
// (agent=null, status=Unknown, live agy title/screen) when resume hits agent_name_taken.
func TestP02_NameTakenRebindsAliveOriginalPaneAndClosesUnusedWS(t *testing.T) {
	t.Parallel()
	sessID := "11111111-2222-4333-8444-555555555555"
	mock := &livenessMockHerdr{
		panes: []livenessMockPane{{
			name:   "wk-live",
			paneID: "w11P:p1",
			wsID:   "w11P",
			kind:   "", // detector lost agent, status Unknown — exact incident state
			status: "unknown",
			cwd:    "",
			sess:   sessID,
			title:  "agy --model default-model --dangerously-skip-permissions",
			screen: "? for shortcuts   auto · xhigh\n",
		}},
	}
	srv, sp := newLivenessTestEnv(t, mock)
	mock.panes[0].cwd = srv.home

	sp.mu.Lock()
	sp.st.Workers["wk-live"] = &Worker{
		Name: "wk-live", Kind: "antigravity", Cwd: srv.home, Task: "initial",
		Thread: mainThread, PaneID: "w11P:p1", WorkspaceID: "w11P", Session: sessID,
		CreatedBy: routerName, CreatedAt: time.Now().Add(-10 * time.Minute),
		Status: "failed", Ended: true,
	}
	sp.mu.Unlock()

	rec := callSuperSpawn(t, srv, map[string]any{
		"resume": "wk-live",
		"task":   "continue verification",
	})
	if rec.Code != 202 {
		t.Fatalf("resume with alive candidate status=%d body=%s, want 202 re-bind", rec.Code, rec.Body.String())
	}

	sp.mu.Lock()
	w := sp.st.Workers["wk-live"]
	if w.Ended || w.PaneID != "w11P:p1" || w.WorkspaceID != "w11P" || w.Session != sessID {
		sp.mu.Unlock()
		t.Fatalf("worker after re-bind = %+v, want active binding to w11P:p1/w11P with session %s", w, sessID)
	}
	sp.mu.Unlock()

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if mock.startCalls != 1 {
		t.Fatalf("expected 1 agent.start call (skipping duplicate start on re-bind), got %d", mock.startCalls)
	}
	// Newly created temporary workspace ws-new-1 must be closed; original w11P must stay open.
	if !slices.Contains(mock.closedWS, "ws-new-1") {
		t.Fatalf("expected unused new workspace ws-new-1 to be closed, closedWS=%v", mock.closedWS)
	}
	if slices.Contains(mock.closedWS, "w11P") {
		t.Fatalf("must NOT close live original workspace w11P, closedWS=%v", mock.closedWS)
	}
}

// P0-2 (dead candidate cleanup): when agent_name_taken points to a dead stale
// binding (status=Unknown and exited shell), close that workspace and retry agent.start.
func TestP02_NameTakenClosesDeadCandidateAndRetries(t *testing.T) {
	t.Parallel()
	mock := &livenessMockHerdr{
		panes: []livenessMockPane{{
			name:   "wk-stale",
			paneID: "w11D:p1",
			wsID:   "w11D",
			kind:   "",
			status: "unknown",
			title:  "user@host:/tmp",
			screen: "Error: exited\n$ \n",
		}},
	}
	srv, sp := newLivenessTestEnv(t, mock)
	srv.nameTakenDelay = 5 * time.Millisecond
	srv.startRetryInterval = 5 * time.Millisecond
	mock.panes[0].cwd = srv.home

	sp.mu.Lock()
	sp.st.Workers["wk-stale"] = &Worker{
		Name: "wk-stale", Kind: "antigravity", Cwd: srv.home, Task: "old",
		Thread: mainThread, PaneID: "w11D:p1", WorkspaceID: "w11D", Session: "sess-old",
		CreatedBy: routerName, CreatedAt: time.Now().Add(-10 * time.Minute),
		Status: "failed", Ended: true,
	}
	sp.mu.Unlock()

	rec := callSuperSpawn(t, srv, map[string]any{
		"resume": "wk-stale",
		"task":   "resume after crash",
	})
	if rec.Code != 202 {
		t.Fatalf("resume after dead candidate status=%d body=%s, want 202", rec.Code, rec.Body.String())
	}

	sp.mu.Lock()
	w := sp.st.Workers["wk-stale"]
	if w.Ended || w.WorkspaceID != "ws-new-1" || w.PaneID != "ws-new-1:p1" {
		sp.mu.Unlock()
		t.Fatalf("worker after dead-candidate cleanup = %+v, want ws-new-1", w)
	}
	sp.mu.Unlock()

	mock.mu.Lock()
	defer mock.mu.Unlock()
	if !slices.Contains(mock.closedWS, "w11D") {
		t.Fatalf("expected dead candidate workspace w11D to be closed, closedWS=%v", mock.closedWS)
	}
	if mock.startCalls != 2 {
		t.Fatalf("expected 2 agent.start calls (initial name_taken + retry after cleanup), got %d", mock.startCalls)
	}
}

// P0-2 (anchor preservation + stop unconditional cleanup) + P0-3 (close failed new ws):
// When spawn fails after creating a new workspace, it closes the empty new workspace,
// preserves the prior pane/workspace anchor & history, and `calico stop` closes every
// associated and herdr-named candidate workspace.
func TestP02_P03_SpawnFailureReclaimsNewWS_PreservesAnchor_AndStopCleansAll(t *testing.T) {
	t.Parallel()
	mock := &livenessMockHerdr{
		panes: []livenessMockPane{
			{
				// An unrelated live agent holding the same name (or unrecoverable name conflict):
				// fresh non-resume spawn must NOT kill it, must reclaim newly created ws-new-1,
				// must keep prior anchor, and return 409.
				name:   "wk-conflict",
				paneID: "w99:p1",
				wsID:   "w99",
				kind:   "claude",
				status: "working",
				cwd:    "/tmp/other-repo",
				sess:   "other-sess",
				title:  "⠋ Claude Code",
				screen: "Esc to interrupt\n",
			},
		},
	}
	srv, sp := newLivenessTestEnv(t, mock)

	// Seed a previously ended worker whose anchor was w88:p1 / w88 (different from w99).
	sp.mu.Lock()
	sp.st.Workers["wk-conflict"] = &Worker{
		Name: "wk-conflict", Kind: "agy", Cwd: srv.home, Task: "prev",
		Thread: mainThread, PaneID: "w88:p1", WorkspaceID: "w88",
		WorkspaceHistory: []string{"w87"},
		CreatedBy:        routerName, CreatedAt: time.Now().Add(-10 * time.Minute),
		Status: "failed", Ended: true,
	}
	sp.mu.Unlock()

	rec := callSuperSpawn(t, srv, map[string]any{
		"name": "wk-conflict",
		"kind": "agy",
		"cwd":  srv.home,
		"task": "fresh task",
	})
	if rec.Code != 409 {
		t.Fatalf("unresolved agent_name_taken status=%d body=%s, want 409", rec.Code, rec.Body.String())
	}

	// Verify P0-3: newly created empty workspace ws-new-1 was closed immediately,
	// and live unrelated w99 was NOT killed.
	mock.mu.Lock()
	closedAfterSpawn := append([]string(nil), mock.closedWS...)
	mock.mu.Unlock()
	if !slices.Contains(closedAfterSpawn, "ws-new-1") {
		t.Fatalf("P0-3 failed: newly created workspace ws-new-1 was not reclaimed, closedWS=%v", closedAfterSpawn)
	}
	if slices.Contains(closedAfterSpawn, "w99") {
		t.Fatalf("unrelated live workspace w99 must not be closed by spawn, closedWS=%v", closedAfterSpawn)
	}

	// Verify P0-2: failed spawn did NOT overwrite/lose prior anchor w88:p1 / w88 / w87.
	sp.mu.Lock()
	w := sp.st.Workers["wk-conflict"]
	if w.PaneID != "w88:p1" || w.WorkspaceID != "w88" || !slices.Contains(w.WorkspaceHistory, "w87") || !slices.Contains(w.WorkspaceHistory, "w88") {
		sp.mu.Unlock()
		t.Fatalf("P0-2 anchor lost after failed spawn: %+v", w)
	}
	sp.mu.Unlock()

	// Verify P0-2 + generation safety: `calico stop` closes current WorkspaceID (w88),
	// history (w87), and candidate workspace recorded in Note (w86), while skipping
	// unknown live same-name workspace w99 that is not captured in PaneID/WorkspaceHistory/Note.
	sp.mu.Lock()
	sp.st.Workers["wk-conflict"].Note = "agent_name_taken: wk-conflict is already used; candidates: terminal_id=term_86 pane_id=w86:p1 workspace_id=w86 status=Unknown"
	sp.mu.Unlock()
	stopRec := callSuperStop(t, srv, "wk-conflict")
	if stopRec.Code != 200 {
		t.Fatalf("superStop status=%d body=%s", stopRec.Code, stopRec.Body.String())
	}
	mock.mu.Lock()
	closedAfterStop := append([]string(nil), mock.closedWS...)
	mock.mu.Unlock()
	for _, wantWS := range []string{"w86", "w87", "w88"} {
		if !slices.Contains(closedAfterStop, wantWS) {
			t.Fatalf("calico stop missed captured workspace %s; closedWS=%v", wantWS, closedAfterStop)
		}
	}
	if slices.Contains(closedAfterStop, "w99") {
		t.Fatalf("calico stop must not sweep unknown live same-name workspace w99; closedWS=%v", closedAfterStop)
	}
}

// P0-3: Any non-retryable spawn error after workspace.create reclaims the newly
// created empty workspace; agent_not_ready keeps it open as blocked.
func TestP03_SpawnNonRetryableErrorReclaimsNewWorkspace(t *testing.T) {
	t.Parallel()
	t.Run("non_retryable_closes_ws", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			onAgentStart: func(m *livenessMockHerdr, params map[string]any) (any, error) {
				// Non-HerdrError (e.g. transport/hard failure) breaks out immediately.
				return nil, fmt.Errorf("fatal start failure")
			},
		}
		srv, sp := newLivenessTestEnv(t, mock)
		rec := callSuperSpawn(t, srv, map[string]any{
			"name": "wk-boom",
			"kind": "agy",
			"cwd":  srv.home,
			"task": "test cleanup",
		})
		if rec.Code != 502 {
			t.Fatalf("status=%d body=%s, want 502", rec.Code, rec.Body.String())
		}
		mock.mu.Lock()
		closed := append([]string(nil), mock.closedWS...)
		rem := len(mock.panes)
		mock.mu.Unlock()
		if !slices.Contains(closed, "ws-new-1") || rem != 0 {
			t.Fatalf("expected ws-new-1 reclaimed with 0 panes remaining; closed=%v rem=%d", closed, rem)
		}
		sp.mu.Lock()
		w := sp.st.Workers["wk-boom"]
		if w == nil || w.Status != "failed" || !w.Ended || w.WorkspaceID != "" || w.PaneID != "" {
			sp.mu.Unlock()
			t.Fatalf("failed fresh worker should have empty pane/ws after reclaim: %+v", w)
		}
		sp.mu.Unlock()
	})

	t.Run("agent_not_ready_keeps_ws_open", func(t *testing.T) {
		t.Parallel()
		mock := &livenessMockHerdr{
			onAgentStart: func(m *livenessMockHerdr, params map[string]any) (any, error) {
				return nil, &HerdrError{Code: "agent_not_ready", Message: "waiting on folder trust"}
			},
		}
		srv, sp := newLivenessTestEnv(t, mock)
		rec := callSuperSpawn(t, srv, map[string]any{
			"name": "wk-trust",
			"kind": "agy",
			"cwd":  srv.home,
			"task": "test blocked",
		})
		if rec.Code != 202 {
			t.Fatalf("status=%d body=%s, want 202", rec.Code, rec.Body.String())
		}
		mock.mu.Lock()
		closed := append([]string(nil), mock.closedWS...)
		mock.mu.Unlock()
		if len(closed) != 0 {
			t.Fatalf("agent_not_ready must NOT close workspace, closed=%v", closed)
		}
		sp.mu.Lock()
		w := sp.st.Workers["wk-trust"]
		if w == nil || w.Ended || w.Status != "blocked" || w.WorkspaceID != "ws-new-1" {
			sp.mu.Unlock()
			t.Fatalf("expected active blocked worker with ws-new-1, got %+v", w)
		}
		sp.mu.Unlock()
	})
}
