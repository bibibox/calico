package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	realAgyLoginSelectorScreen = `Welcome to the Antigravity CLI. You are currently not signed in.

Select login method:
> 1. Google OAuth
  2. Use a Google Cloud project

  ↑/↓ Navigate · enter Select`

	// Antigravity CLI on 2026-12-23.
	realAgySSOSelectorScreen = `     ▄▀▀▄
    ▀▀▀▀▀▀

 Welcome to the Antigravity CLI. You are currently not signed in.

 Select login method:
 > 1. Continue with Google
   2. Use enterprise SSO

   ↑/↓ Navigate · enter Select`

	realAgyOAuthWaitScreen = `⣷  Signing in...Your browser should open automatically. If not:
https://accounts.google.com/o/oauth2/auth?client_id=example&response_type=code
(1–20 of 29 lines)
shift+up/down Navigate`

	realClaudeLoginSelectorScreen = `Let's get started

Select login method:
❯ 1. Claude account with subscription
  2. Anthropic Console account`

	realCodexLoginSelectorScreen = `Welcome to Codex

1. Sign in with ChatGPT
2. Sign in with API key`
)

func TestDetectCLIAuthWall(t *testing.T) {
	t.Parallel()

	positives := []struct {
		name        string
		screen      string
		wantWaiting bool
	}{
		{
			name:        "agy login selector",
			screen:      realAgyLoginSelectorScreen,
			wantWaiting: false,
		},
		{
			name:        "agy OAuth browser wait",
			screen:      realAgyOAuthWaitScreen,
			wantWaiting: true,
		},
		{
			name:        "agy non-interactive stderr auth required",
			screen:      "Authentication required. Please visit the URL to log in:\n  https://accounts.google.com/o/oauth2/auth?client_id=example",
			wantWaiting: true,
		},
		{
			name:        "agy models stderr please sign in",
			screen:      "Error: Please sign in to view available models. Launch the CLI without arguments to sign in.",
			wantWaiting: false,
		},
		{
			name:        "claude TUI login selector",
			screen:      realClaudeLoginSelectorScreen,
			wantWaiting: false,
		},
		{
			name:        "claude slash login hint",
			screen:      "Not logged in · Please run /login",
			wantWaiting: false,
		},
		{
			name:        "claude login reached time limit and /login",
			screen:      "Login reached its time limit · Please run /login\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "claude login reached time limit standalone",
			screen:      "Login reached its time limit",
			wantWaiting: false,
		},
		{
			name:        "claude bullet login time limit",
			screen:      "⏺ Login reached its time limit · Please run /login\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "claude subline login time limit",
			screen:      "  ⎿  Login reached its time limit · Please run /login\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "claude run /login hint",
			screen:      "Run /login to authenticate",
			wantWaiting: false,
		},
		{
			name:        "zh login timeout hint",
			screen:      "登录超时，请重新登录",
			wantWaiting: false,
		},
		{
			name:        "codex TUI login selector",
			screen:      realCodexLoginSelectorScreen,
			wantWaiting: false,
		},
		{
			name:        "cursor-agent login hint",
			screen:      "Not logged in. Run 'cursor-agent login' to continue.",
			wantWaiting: false,
		},
		{
			name:        "pi bridge no api key error",
			screen:      "⚠ Error: No API key found for \"anthropic\"\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "pi provider use /login error",
			screen:      "⚠ Error: Use /login to log into a provider via OAuth or API key.\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "pi auth login hint error",
			screen:      "Error: Run 'pi auth login anthropic' to authenticate.",
			wantWaiting: false,
		},
		{
			name:        "omp bridge rpc no api key error",
			screen:      "⚠ Error: rpc error -32000: No API key configured\n❯ ",
			wantWaiting: false,
		},
		{
			name:        "pi TUI sign-in selector",
			screen:      "Sign in to Pi\n1. Use API key",
			wantWaiting: false,
		},
	}
	for _, tc := range positives {
		tc := tc
		t.Run("positive/"+tc.name, func(t *testing.T) {
			t.Parallel()
			wall, ok := detectCLIAuthWall(tc.screen)
			if !ok {
				t.Fatalf("detectCLIAuthWall(%q) = false, want true", tc.name)
			}
			if wall.Waiting != tc.wantWaiting {
				t.Fatalf("detectCLIAuthWall(%q) waiting=%v, want %v (reason=%q)", tc.name, wall.Waiting, tc.wantWaiting, wall.Reason)
			}
			if strings.TrimSpace(wall.Reason) == "" {
				t.Fatalf("detectCLIAuthWall(%q) returned empty reason", tc.name)
			}
		})
	}

	negatives := []struct {
		name   string
		screen string
	}{
		{
			name: "ordinary tool approval",
			screen: `This command requires approval:
  rm -rf build/
Do you want to proceed?
> 1. Yes
  2. No`,
		},
		{
			name: "folder trust prompt",
			screen: `Do you trust the contents of this project?
/home/user/repo
> 1. Yes, trust this folder
  2. No, exit`,
		},
		{
			name: "assistant reply discussing OAuth and agy login",
			screen: `⏺ To sign in to Antigravity, run agy in your terminal and pick Google OAuth.
❯ `,
		},
		{
			name: "tool output reading auth test fixtures",
			screen: `• Ran git diff internal/calico/cli_auth_test.go
  │ +Welcome to the Antigravity CLI. You are currently not signed in.
  │ +Select login method:
  │ +> 1. Google OAuth
  └ exit 0
❯ `,
		},
		{
			name:   "code listing with line numbers",
			screen: "12: Welcome to the Antigravity CLI. You are currently not signed in.\n13: Select login method:\n14: > 1. Google OAuth",
		},
		{
			name:   "json tool stdout",
			screen: `{"error": "not signed in", "hint": "Select login method: Google OAuth"}`,
		},
		{
			name:   "plain prose mentioning pi auth login without error prefix",
			screen: "You can configure credentials later with pi auth login if no api key found locally.",
		},
		{
			name:   "echoed user prompt mentioning /login and login time limit",
			screen: "❯ 修复 Claude 遇到 Login reached its time limit 和 Please run /login 时误标已完成的问题\n✻ Thinking…",
		},
		{
			name:   "assistant reply discussing login timeout fix",
			screen: "⏺ Fixed handling for \"Login reached its time limit · Please run /login\" and added unit tests.\n❯ ",
		},
		{
			name:   "bare prose discussing login timeout and /login",
			screen: "当 worker 遇到 /login 或 Login reached its time limit 时不要误判为已完成。",
		},
	}
	for _, tc := range negatives {
		tc := tc
		t.Run("negative/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if wall, ok := detectCLIAuthWall(tc.screen); ok {
				t.Fatalf("detectCLIAuthWall(%q) false-positived: %+v", tc.name, wall)
			}
		})
	}
}

type cliAuthMockHerdr struct {
	mu          sync.Mutex
	nextWS      int
	panes       map[string]*workerErrMockPane
	closedWS    []string
	sentKeys    []string
	prompts     []string
	startCalls  int
	startArgs   [][]string
	startMode   string // "ok" | "block" | "not_ready"
	startScreen string
	startDone   chan struct{}
}

func newCLIAuthMockHerdr() *cliAuthMockHerdr {
	return &cliAuthMockHerdr{
		panes:     map[string]*workerErrMockPane{},
		startMode: "ok",
	}
}

func (m *cliAuthMockHerdr) conn() *herdrConn {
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
				res, herr := m.handle(ctx, req.Method, req.Params)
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

func (m *cliAuthMockHerdr) handle(ctx context.Context, method string, params map[string]any) (any, error) {
	switch method {
	case "workspace.create":
		m.mu.Lock()
		m.nextWS++
		wsID := fmt.Sprintf("ws%d", m.nextWS)
		paneID := wsID + ":p1"
		cwd, _ := params["cwd"].(string)
		m.panes[paneID] = &workerErrMockPane{
			paneID: paneID,
			wsID:   wsID,
			cwd:    cwd,
			status: "starting",
			screen: m.startScreen,
		}
		m.mu.Unlock()
		return map[string]any{
			"workspace": map[string]any{"workspace_id": wsID},
			"root_pane": map[string]any{"pane_id": paneID, "workspace_id": wsID},
		}, nil

	case "agent.start":
		m.mu.Lock()
		m.startCalls++
		var args []string
		list, _ := params["args"].([]any)
		for _, a := range list {
			args = append(args, fmt.Sprint(a))
		}
		m.startArgs = append(m.startArgs, args)
		paneID, _ := params["pane_id"].(string)
		name, _ := params["name"].(string)
		kind, _ := params["kind"].(string)
		mode := m.startMode
		screen := m.startScreen
		if p := m.panes[paneID]; p != nil {
			p.name = name
			p.kind = kind
			p.screen = screen
			if mode == "ok" {
				p.status = "idle"
			} else {
				p.status = "blocked"
			}
		}
		doneCh := m.startDone
		m.mu.Unlock()
		switch mode {
		case "block":
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(10 * time.Second):
				return nil, &HerdrError{Code: "agent_not_ready", Message: "timed out waiting for agent"}
			}
		case "not_ready":
			if doneCh != nil {
				select {
				case <-doneCh:
				default:
				}
			}
			return nil, &HerdrError{Code: "agent_not_ready", Message: "agent not ready"}
		default:
			return map[string]any{"ok": true}, nil
		}

	case "agent.rename":
		target, _ := params["target"].(string)
		name, _ := params["name"].(string)
		m.mu.Lock()
		if p := m.panes[target]; p != nil {
			p.name = name
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "workspace.close":
		wsID, _ := params["workspace_id"].(string)
		m.mu.Lock()
		m.closedWS = append(m.closedWS, wsID)
		for pid, p := range m.panes {
			if p.wsID == wsID {
				delete(m.panes, pid)
			}
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "workspace.list":
		m.mu.Lock()
		wss := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			label := p.name
			if p.name == routerName {
				label = routerLabel
			}
			wss = append(wss, map[string]any{"workspace_id": p.wsID, "label": label})
		}
		m.mu.Unlock()
		return map[string]any{"workspaces": wss}, nil

	case "agent.list":
		m.mu.Lock()
		as := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.name == "" {
				continue
			}
			as = append(as, map[string]any{
				"name":              p.name,
				"pane_id":           p.paneID,
				"workspace_id":      p.wsID,
				"agent":             p.kind,
				"agent_status":      p.status,
				"cwd":               p.cwd,
				"interactive_ready": p.status == "idle" || p.status == "done",
			})
		}
		m.mu.Unlock()
		return map[string]any{"agents": as}, nil

	case "pane.get":
		pid, _ := params["pane_id"].(string)
		m.mu.Lock()
		p := m.panes[pid]
		m.mu.Unlock()
		if p == nil {
			return nil, &HerdrError{Code: "pane_not_found", Message: "not found"}
		}
		return map[string]any{"pane": map[string]any{"pane_id": p.paneID, "workspace_id": p.wsID}}, nil

	case "pane.read":
		pid, _ := params["pane_id"].(string)
		m.mu.Lock()
		p := m.panes[pid]
		var txt string
		if p != nil {
			txt = p.screen
		}
		m.mu.Unlock()
		if p == nil {
			return nil, &HerdrError{Code: "pane_not_found", Message: "not found"}
		}
		return map[string]any{"read": map[string]any{"text": txt, "revision": 1}}, nil

	case "pane.send_keys":
		m.mu.Lock()
		if ks, ok := params["keys"].([]any); ok {
			for _, k := range ks {
				m.sentKeys = append(m.sentKeys, fmt.Sprint(k))
			}
		}
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	case "agent.prompt":
		text, _ := params["text"].(string)
		m.mu.Lock()
		m.prompts = append(m.prompts, text)
		m.mu.Unlock()
		return map[string]any{"ok": true}, nil

	default:
		return map[string]any{"ok": true}, nil
	}
}

func newCLIAuthTestSuper(t *testing.T, mock *cliAuthMockHerdr, kind string) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	// Provide fake executables in <home>/.local/bin so tests pass even on hosts
	// where agy/claude/codex are not installed globally.
	binDir := filepath.Join(dir, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir fake bin: %v", err)
	}
	for _, b := range []string{"agy", "claude", "codex"} {
		if err := writeExecFile(filepath.Join(binDir, b), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", b, err)
		}
	}
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	h := newHerdr(filepath.Join(dir, "unused.sock"), "test-hub", dir)
	h.local.conn = mock.conn()
	srv := &Server{
		token:                 "cli-auth-test-tok",
		home:                  dir,
		herdr:                 h,
		engineLookup:          engineTestLookup("agy", "claude", "codex"),
		authWatchInitialDelay: 25 * time.Millisecond,
		authWatchPollInterval: 25 * time.Millisecond,
	}
	st := defaultState(dir)
	st.Settings.RouterKind = kind
	st.Settings.WorkerKind = kind
	st.Settings.DreamAt = "off" // run before dawn, a tick would start it
	sp := &Super{
		s:    srv,
		db:   db,
		bin:  "calico",
		dir:  dir,
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen: map[string]screenMark{},
		},
		deliveryQueue: deliveryQueue{
			routerDebounceDisabled: true, // auth-wall recovery tests drive immediate synchronous tick() steps
		},
	}
	srv.sup = sp
	t.Cleanup(sp.cancelRouterRetry)
	t.Cleanup(sp.cancelAllWorkerRetries)
	return srv, sp
}

func TestStartAgentAbortsEarlyOnCLIAuthWall(t *testing.T) {
	t.Parallel()
	mock := newCLIAuthMockHerdr()
	mock.startMode = "block"
	mock.startScreen = realAgyLoginSelectorScreen
	srv, _ := newCLIAuthTestSuper(t, mock, "antigravity")

	start := time.Now()
	paneID, wsID, err := srv.startAgent(context.Background(), "", "agy", routerName, srv.home, routerLabel, nil)
	elapsed := time.Since(start)

	var authErr *CLIAuthRequiredError
	if !errors.As(err, &authErr) {
		t.Fatalf("startAgent err = %v, want *CLIAuthRequiredError", err)
	}
	if paneID == "" || wsID == "" {
		t.Fatalf("expected paneID and wsID for cleanup, got pane=%q ws=%q", paneID, wsID)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("startAgent took %v on CLI auth wall, want fast abort < 2s", elapsed)
	}
	if !strings.Contains(authErr.Error(), "not signed in") {
		t.Fatalf("authErr.Error() = %q, want 'not signed in'", authErr.Error())
	}
}

func TestRouterAuthWallStopsRespawnLoopAndRecoversOnRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mock := newCLIAuthMockHerdr()
	mock.startMode = "block"
	mock.startScreen = realAgyLoginSelectorScreen
	_, sp := newCLIAuthTestSuper(t, mock, "antigravity")

	// Queue a human chat message.
	trig := sp.Ingest("chat", mainThread, "you", "hello calico", "", "", "e1")

	// First tick tries to wake the router -> hits unauth agy -> aborts fast,
	// closes stuck workspace, sets routerErr(code=auth, reason=not_signed_in),
	// posts one clear notice, and leaves the human trigger queued.
	sp.tick(ctx)
	waitRouterLaunchSettled(t, sp)

	sp.mu.Lock()
	rErr := sp.routerErr
	entries := append([]*Entry(nil), sp.st.Entries...)
	trigStatus := trig.Status
	sp.mu.Unlock()

	if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" || rErr.Kind != "antigravity" || rErr.LoginCmd != "agy" {
		t.Fatalf("routerErr = %+v, want code=auth reason=not_signed_in kind=antigravity login_cmd=agy", rErr)
	}
	if trigStatus != "queued" {
		t.Fatalf("human trigger status = %q, want queued until user signs in", trigStatus)
	}
	if len(entries) != 1 || entries[0].Tone != "error" || !strings.Contains(entries[0].Text, "你已登录 Calico，但底层 Antigravity CLI（agy）尚未登录") || !strings.Contains(entries[0].Text, "运行 agy") {
		t.Fatalf("unexpected main-chat entries: %+v", entries)
	}
	mock.mu.Lock()
	closedCount := len(mock.closedWS)
	firstStarts := mock.startCalls
	livePanes := len(mock.panes)
	mock.mu.Unlock()
	if closedCount == 0 || livePanes != 0 {
		t.Fatalf("stuck unauth router workspace must be closed: closed=%d live=%d", closedCount, livePanes)
	}

	// Simulate >45s passing and multiple ticks: MUST NOT respawn unauth router in a loop.
	sp.mu.Lock()
	sp.routerLaunchAt = time.Now().Add(-2 * time.Minute)
	sp.mu.Unlock()
	sp.tick(ctx)
	sp.tick(ctx)
	waitRouterLaunchSettled(t, sp)

	mock.mu.Lock()
	afterLoopStarts := mock.startCalls
	mock.mu.Unlock()
	if afterLoopStarts != firstStarts {
		t.Fatalf("tick respawned unauth router automatically (%d -> %d); expected pause until explicit retry", firstStarts, afterLoopStarts)
	}

	// User finishes `agy` sign-in in terminal and clicks "我已登录，重试" (RestartRouter).
	mock.mu.Lock()
	mock.startMode = "ok"
	mock.startScreen = "❯ "
	mock.mu.Unlock()

	if err := sp.RestartRouter(ctx); err != nil {
		t.Fatalf("RestartRouter: %v", err)
	}
	waitRouterLaunchSettled(t, sp)

	// Next tick delivers the queued message to the freshly signed-in router.
	sp.tick(ctx)

	sp.mu.Lock()
	recoveredErr := sp.routerErr
	trigStatusAfter := trig.Status
	sp.mu.Unlock()
	if recoveredErr != nil {
		t.Fatalf("routerErr after signed-in RestartRouter = %+v, want nil", recoveredErr)
	}
	if trigStatusAfter != "delivered" {
		t.Fatalf("queued human message status after recovery = %q, want delivered", trigStatusAfter)
	}
}

func TestRouterBlockedAndWorkingOAuthCaughtWithoutEscLoop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("blocked router on Select login method is held after re-scan confirm", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws1:p1"] = &workerErrMockPane{
			name:   routerName,
			paneID: "ws1:p1",
			wsID:   "ws1",
			kind:   "agy",
			status: "blocked",
			screen: realAgyLoginSelectorScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		// First tick arms the re-scan confirmation window without killing immediately.
		sp.tick(ctx)
		sp.mu.Lock()
		rErr1 := sp.routerErr
		sp.mu.Unlock()
		if rErr1 != nil {
			t.Fatalf("first tick must arm re-scan confirmation before stopping, got routerErr=%+v", rErr1)
		}

		// Second tick after 3s confirms the persistent login wall.
		now = now.Add(3 * time.Second)
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" {
			t.Fatalf("routerErr = %+v, want auth/not_signed_in", rErr)
		}
		mock.mu.Lock()
		live := len(mock.panes)
		mock.mu.Unlock()
		if live != 1 || !rErr.Held {
			t.Fatalf("expected the login-walled router held in its pane, live=%d held=%v", live, rErr.Held)
		}
	})

	t.Run("working router stuck on OAuth Signing in is held without Esc loop", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws1:p1"] = &workerErrMockPane{
			name:   routerName,
			paneID: "ws1:p1",
			wsID:   "ws1",
			kind:   "agy",
			status: "working",
			screen: realAgyOAuthWaitScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		// First tick arms confirmation without pressing Esc or sending prompts.
		sp.tick(ctx)
		// Second tick after 3s confirms the persistent OAuth wait; later ones leave it be.
		now = now.Add(3 * time.Second)
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" {
			t.Fatalf("routerErr = %+v, want auth/not_signed_in on OAuth wait", rErr)
		}
		mock.mu.Lock()
		keys := append([]string(nil), mock.sentKeys...)
		prompts := append([]string(nil), mock.prompts...)
		live := len(mock.panes)
		mock.mu.Unlock()
		if len(keys) != 0 || len(prompts) != 0 {
			t.Fatalf("OAuth wait must not trigger Esc/retry loop: keys=%v prompts=%v", keys, prompts)
		}
		if live != 1 || !rErr.Held {
			t.Fatalf("expected the OAuth router held in its pane, live=%d held=%v", live, rErr.Held)
		}
	})
}

func TestWorkerCLIAuthWallFailsCleanly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("Spawn aborts early on agy login wall and closes workspace cleanly", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.startMode = "block"
		mock.startScreen = realAgyLoginSelectorScreen
		srv, sp := newCLIAuthTestSuper(t, mock, "antigravity")

		w, started, err := sp.Spawn("antigravity", srv.home, "inspect auth", mainThread, "agy-unauth", "Inspect auth", routerName, "", "", "", false, "")
		if err != nil {
			t.Fatalf("Spawn setup err: %v", err)
		}
		select {
		case serr := <-started:
			var authErr *CLIAuthRequiredError
			if !errors.As(serr, &authErr) {
				t.Fatalf("Spawn started err = %v, want *CLIAuthRequiredError", serr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Spawn did not abort early on CLI auth wall within 3s")
		}
		sp.mu.Lock()
		status, ended, startupFailed, lastErr := w.Status, w.Ended, w.StartupFailed, w.LastError
		sp.mu.Unlock()
		if status != "failed" || !ended || !startupFailed {
			t.Fatalf("Spawn worker state = status=%q ended=%v startupFailed=%v, want failed/true/true", status, ended, startupFailed)
		}
		if !strings.Contains(lastErr, "底层 Antigravity CLI（agy）尚未登录") || !strings.Contains(lastErr, "运行 agy") {
			t.Fatalf("Spawn worker LastError = %q, want clear agy login hint", lastErr)
		}
		mock.mu.Lock()
		live := len(mock.panes)
		closed := len(mock.closedWS)
		mock.mu.Unlock()
		if live != 0 || closed == 0 {
			t.Fatalf("Spawn must close login-walled worker workspace: live=%d closed=%d", live, closed)
		}
	})

	t.Run("workerSettled blocked on claude login selector fails without calico answer", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws2:p1"] = &workerErrMockPane{
			name:   "claude-1",
			paneID: "ws2:p1",
			wsID:   "ws2",
			kind:   "claude",
			status: "blocked",
			screen: realClaudeLoginSelectorScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "claude")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		w := &Worker{
			Name:        "claude-1",
			Kind:        "claude",
			Thread:      mainThread,
			PaneID:      "ws2:p1",
			WorkspaceID: "ws2",
			Status:      "blocked",
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		// First call arms re-scan confirmation without emitting blocked/calico-answer noise.
		sp.testSettleWorker(ctx, w, true, "blocked", false)

		sp.mu.Lock()
		status1, ended1 := w.Status, w.Ended
		entries1 := len(sp.st.Entries)
		triggers1 := len(sp.st.Triggers)
		sp.mu.Unlock()
		if status1 != "blocked" || ended1 || entries1 != 0 || triggers1 != 0 {
			t.Fatalf("first workerSettled must arm confirmation quietly: status=%q ended=%v entries=%d triggers=%d", status1, ended1, entries1, triggers1)
		}

		// Second call after confirm window confirms and fails cleanly without calico answer.
		now = now.Add(3 * time.Second)
		sp.testSettleWorker(ctx, w, true, "blocked", false)

		sp.mu.Lock()
		status := w.Status
		ended := w.Ended
		lastErr := w.LastError
		triggers := append([]*Trigger(nil), sp.st.Triggers...)
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()

		if status != "error" || !ended {
			t.Fatalf("worker status=%q ended=%v, want error/true", status, ended)
		}
		if !strings.Contains(lastErr, "底层 Claude Code CLI（claude）尚未登录") || !strings.Contains(lastErr, "claude auth login") {
			t.Fatalf("worker LastError = %q, want clear CLI login hint", lastErr)
		}
		if len(entries) != 0 {
			t.Fatalf("must not emit raw '等你确认' entry on CLI login wall, got %+v", entries)
		}
		if len(triggers) != 1 || strings.Contains(triggers[0].Text, "calico answer") || !strings.Contains(triggers[0].Text, "claude auth login") {
			t.Fatalf("unexpected router trigger for auth-failed worker: %+v", triggers)
		}
		mock.mu.Lock()
		live := len(mock.panes)
		mock.mu.Unlock()
		if live != 0 {
			t.Fatalf("stuck login-walled worker workspace must be closed, live=%d", live)
		}
	})

	t.Run("watchdog catches working worker stuck on agy OAuth wait after re-scan confirm", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws3:p1"] = &workerErrMockPane{
			name:   "agy-1",
			paneID: "ws3:p1",
			wsID:   "ws3",
			kind:   "agy",
			status: "working",
			screen: realAgyOAuthWaitScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		w := &Worker{
			Name:        "agy-1",
			Kind:        "antigravity",
			Thread:      mainThread,
			PaneID:      "ws3:p1",
			WorkspaceID: "ws3",
			Status:      "working",
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		live := map[string]liveAgent{
			"agy-1": {Name: "agy-1", Pane: "ws3:p1", Kind: "agy", Status: "working"},
		}
		sp.watchdog(ctx, live, false, false)
		sp.mu.Lock()
		status1, ended1 := w.Status, w.Ended
		sp.mu.Unlock()
		if status1 != "working" || ended1 {
			t.Fatalf("first watchdog tick should arm confirmation, got status=%q ended=%v", status1, ended1)
		}

		now = now.Add(3 * time.Second)
		sp.watchdog(ctx, live, false, false)

		sp.mu.Lock()
		status, ended, lastErr := w.Status, w.Ended, w.LastError
		sp.mu.Unlock()
		if status != "error" || !ended || !strings.Contains(lastErr, "运行 agy") {
			t.Fatalf("worker after OAuth watchdog = status=%q ended=%v err=%q", status, ended, lastErr)
		}
	})
}

func TestDetectCLIAuthWallHardeningAndAntiContagion(t *testing.T) {
	t.Parallel()

	t.Run("sanitized trigger text never echoes raw login banner and cannot self-trigger", func(t *testing.T) {
		t.Parallel()
		trig := formatWorkerCLIAuthTrigger("wk-agy", "antigravity", "Welcome to the Antigravity CLI. You are currently not signed in.")
		if !strings.Contains(trig, "rule=login_banner") || !strings.Contains(trig, "kind=antigravity") || !strings.Contains(trig, "`agy`") {
			t.Fatalf("sanitized trigger missing rule/kind/cmd: %q", trig)
		}
		if strings.Contains(trig, "Welcome to the Antigravity CLI") || strings.Contains(trig, "currently not signed in") || strings.Contains(trig, "(screen:") {
			t.Fatalf("sanitized trigger must not leak raw banner text: %q", trig)
		}
		if wall, ok := detectCLIAuthWall(trig); ok {
			t.Fatalf("sanitized trigger must never trip detectCLIAuthWall: %+v", wall)
		}
	})

	t.Run("relayed trigger batch with wrapped raw banner does not false-trigger router", func(t *testing.T) {
		t.Parallel()
		relayScreen := strings.Join([]string{
			"> [calico] 2 new events (batched)",
			"",
			"#t30095 · chat:main · worker · from wk-alpha · 13:39",
			"  report from wk-alpha: all checks green.",
			"",
			"#t30099 · chat:main · worker · from wk-beta · 13:39",
			"  worker wk-beta stopped because the underlying Antigravity CLI (agy) is not",
			"  signed in or its login timed out on its machine (screen: Welcome to the",
			"Antigravity CLI. You are currently not signed in.) (this is the CLI login, NOT",
			"  Calico itself).",
			"",
			"Use `calico reply` only when the human needs a response (usually ≤180 chars for plain updates).",
			"✻ Thinking… (2s · esc to interrupt)",
		}, "\n")
		if wall, ok := detectCLIAuthWall(relayScreen); ok {
			t.Fatalf("relayed trigger screen false-positived: %+v", wall)
		}
		if wall, ok := detectCLIAuthWallEx(relayScreen, cliAuthDetectOptions{AnchorAfterRouterPrompt: true}); ok {
			t.Fatalf("router-anchored relay screen false-positived: %+v", wall)
		}
		if msg := routerScreenError(relayScreen); msg != "" {
			t.Fatalf("routerScreenError false-positived on relay screen: %q", msg)
		}
	})

	t.Run("detector regex source, grep file:line output, and checkmark tool headers never trip", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			screen string
		}{
			{
				name: "rg output showing detector regex source",
				screen: strings.Join([]string{
					`internal/calico/cli_auth.go:105: ` + "`welcome\\s+to\\s+the\\s+antigravity\\s+cli\\.?\\s+you\\s+are\\s+currently\\s+not\\s+signed\\s+in|` +",
					`internal/calico/cli_auth.go:143: cliAuthNotLoggedRe = regexp.MustCompile("(?i)\\b(?:not\\s+logged\\s+in|not\\s+signed\\s+in)\\b")`,
					`internal/calico/cli_auth.go:329: "worker %s stopped ... /login"`,
				}, "\n"),
			},
			{
				name: "checkmark Bash header with wrapped alternation query",
				screen: strings.Join([]string{
					`✓ Bash: rg -n "Welcome to the Antigravity CLI|You are currently not signed`,
					`in|Please run /login|尚未登录|detect_as" internal/calico/`,
					`internal/calico/cli_auth.go:106: you are currently not signed in`,
					`Welcome to the Antigravity CLI. You are currently not signed in.`,
					`❯ `,
				}, "\n"),
			},
			{
				name: "checkmark Command header with wrapped output",
				screen: strings.Join([]string{
					`✓ Command: git show HEAD:internal/calico/cli_auth_test.go`,
					`Select login method:`,
					`> 1. Google OAuth`,
					`❯ `,
				}, "\n"),
			},
			{
				name: "failed cross Bash header with wrapped login phrase",
				screen: strings.Join([]string{
					`✗ Bash: rg -n "Not logged in|Please run /login" internal/calico/`,
					`Not logged in · Please run /login`,
					`❯ `,
				}, "\n"),
			},
			{
				name: "Claude Bash tool call with hard-wrapped command and output",
				screen: strings.Join([]string{
					`⏺ Bash(rg -n "Welcome to the Antigravity CLI. You are currently`,
					`not signed in." internal/calico/cli_auth_test.go)`,
					`  ⎿  internal/calico/cli_auth_test.go:20: realAgyLoginSelectorScreen = Welcome to the Antigravity CLI.`,
					`You are currently not signed in.`,
					`❯ `,
				}, "\n"),
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if wall, ok := detectCLIAuthWall(tc.screen); ok {
					t.Fatalf("%s false-positived: %+v", tc.name, wall)
				}
			})
		}
	})

	t.Run("IgnoreSpans excludes wrapped delivered prompt while catching real wall after prompt", func(t *testing.T) {
		t.Parallel()
		delivered := "Please audit why Welcome to the Antigravity CLI. You are currently not signed in. happened in the relay path."
		echoedOnly := strings.Join([]string{
			"Please audit why Welcome to the Antigravity CLI. You are currently",
			"not signed in. happened in the relay path.",
			"✻ Thinking…",
		}, "\n")
		if wall, ok := detectCLIAuthWallEx(echoedOnly, cliAuthDetectOptions{IgnoreSpans: []string{delivered}}); ok {
			t.Fatalf("echoed delivered prompt false-positived despite IgnoreSpans: %+v", wall)
		}

		// Real auth wall printed AFTER the delivered router prompt must still be detected.
		routerWithRealWall := strings.Join([]string{
			"[calico] 1 new event",
			"#t42 · chat:main · chat · 14:00",
			"  " + delivered,
			"Use `calico reply` only when the human needs a response (usually ≤180 chars for plain updates).",
			"⏺ Login reached its time limit · Please run /login",
			"❯ ",
		}, "\n")
		wall, ok := detectCLIAuthWallEx(routerWithRealWall, cliAuthDetectOptions{
			IgnoreSpans:             []string{delivered},
			AnchorAfterRouterPrompt: true,
		})
		if !ok || wall.Rule != cliAuthRuleLoginTimeout {
			t.Fatalf("real post-prompt auth wall missed: ok=%v wall=%+v", ok, wall)
		}
	})
}

func TestCLIAuthIntegrationRelaySourceSearchTransientAndDetectAs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("router screen showing relayed auth trigger never stops router", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		relayPrompt := "[calico] 1 new event\n\n#t30099 · chat:main · worker · from wk-agy · 13:39\n  " +
			"worker wk-agy stopped (screen: Welcome to the Antigravity CLI. You are currently not signed in.)\n\n" +
			"Use `calico reply` only when the human needs a response (usually ≤180 chars for plain updates)."
		mock.panes["ws1:p1"] = &workerErrMockPane{
			name:   routerName,
			paneID: "ws1:p1",
			wsID:   "ws1",
			kind:   "claude",
			status: "working",
			screen: relayPrompt + "\n✻ Thinking…",
		}
		_, sp := newCLIAuthTestSuper(t, mock, "claude")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		sp.mu.Lock()
		sp.recordRouterPromptLocked(relayPrompt)
		sp.mu.Unlock()

		sp.tick(ctx)
		now = now.Add(4 * time.Second)
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		mock.mu.Lock()
		live := len(mock.panes)
		mock.mu.Unlock()
		if rErr != nil || live != 1 {
			t.Fatalf("relay screen must never stop router: routerErr=%+v live=%d", rErr, live)
		}
	})

	t.Run("working worker running source regex search via checkmark Bash is never killed", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws2:p1"] = &workerErrMockPane{
			name:   "audit-wk",
			paneID: "ws2:p1",
			wsID:   "ws2",
			kind:   "claude",
			status: "working",
			screen: strings.Join([]string{
				`✓ Bash: rg -n "Welcome to the Antigravity CLI|You are currently not signed`,
				`in|Please run /login" internal/calico/`,
				`internal/calico/cli_auth.go:106: you\s+are\s+currently\s+not\s+signed\s+in`,
				`Welcome to the Antigravity CLI. You are currently not signed in.`,
			}, "\n"),
		}
		_, sp := newCLIAuthTestSuper(t, mock, "claude")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		w := &Worker{Name: "audit-wk", Kind: "claude", Thread: mainThread, PaneID: "ws2:p1", WorkspaceID: "ws2", Status: "working"}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		live := map[string]liveAgent{"audit-wk": {Name: "audit-wk", Pane: "ws2:p1", Kind: "claude", Status: "working"}}
		sp.watchdog(ctx, live, false, false)
		now = now.Add(4 * time.Second)
		sp.watchdog(ctx, live, false, false)

		sp.mu.Lock()
		status, ended := w.Status, w.Ended
		sp.mu.Unlock()
		if status != "working" || ended {
			t.Fatalf("worker running source search must stay alive: status=%q ended=%v", status, ended)
		}
	})

	t.Run("transient auth-like screen cleared before re-scan window does not kill worker", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws3:p1"] = &workerErrMockPane{
			name:   "wk-transient",
			paneID: "ws3:p1",
			wsID:   "ws3",
			kind:   "claude",
			status: "working",
			screen: "Not logged in · Please run /login",
		}
		_, sp := newCLIAuthTestSuper(t, mock, "claude")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }
		w := &Worker{Name: "wk-transient", Kind: "claude", Thread: mainThread, PaneID: "ws3:p1", WorkspaceID: "ws3", Status: "working"}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		live := map[string]liveAgent{"wk-transient": {Name: "wk-transient", Pane: "ws3:p1", Kind: "claude", Status: "working"}}
		// Tick 1 hits and arms confirmation.
		sp.watchdog(ctx, live, false, false)
		// Output scrolls off before 2.5s confirmation.
		mock.mu.Lock()
		mock.panes["ws3:p1"].screen = "⏺ Continuing work on unit tests...\n✻ Working…"
		mock.mu.Unlock()
		now = now.Add(3 * time.Second)
		sp.watchdog(ctx, live, false, false)

		sp.mu.Lock()
		status, ended, pending := w.Status, w.Ended, len(sp.authWallPending)
		sp.mu.Unlock()
		if status != "working" || ended || pending != 0 {
			t.Fatalf("transient hit must clear without killing: status=%q ended=%v pending=%d", status, ended, pending)
		}
	})

	t.Run("standalone TUI plugin with detect_as=claude still detects real Claude login wall", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws4:p1"] = &workerErrMockPane{
			name:   routerName,
			paneID: "ws4:p1",
			wsID:   "ws4",
			kind:   "claude", // live kind mapped from plugin detect_as="claude"
			status: "blocked",
			screen: realClaudeLoginSelectorScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "custom-claude-bridge")
		// Install a local standalone TUI plugin declaring detect_as="claude".
		plugDir := filepath.Join(sp.dir, "plugins", "custom-claude-bridge")
		if err := os.MkdirAll(plugDir, 0o755); err != nil {
			t.Fatalf("mkdir plugin: %v", err)
		}
		manifest := `{"id":"custom-claude-bridge","name":"Custom Claude Bridge","kind":"agent","agent":{"protocol":"tui","command":"claude","detect_as":"claude"}}`
		if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(manifest), 0o644); err != nil {
			t.Fatalf("write plugin.json: %v", err)
		}
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		sp.tick(ctx)
		now = now.Add(3 * time.Second)
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" || rErr.Kind != "claude" || rErr.LoginCmd != "claude auth login" {
			t.Fatalf("detect_as=claude real wall routerErr = %+v, want claude/claude auth login", rErr)
		}
		if len(entries) != 1 || !strings.Contains(entries[0].Text, "Claude Code CLI（claude）") {
			t.Fatalf("detect_as=claude real wall notice = %+v", entries)
		}
	})
}

func TestDetectCLIAuthWallAssistantReplyAndCodeFences(t *testing.T) {
	t.Parallel()

	longReplyLines := []string{"⏺ Summary of cli_auth.go audit findings:"}
	for i := 1; i <= 34; i++ {
		longReplyLines = append(longReplyLines, fmt.Sprintf("  - Reviewed check #%d in screen scanner.", i))
	}
	longReplyLines = append(longReplyLines,
		"  35. Note that Not logged in paired with /login triggers rule=not_logged_in.",
		"  36. Welcome to the Antigravity CLI. You are currently not signed in. triggers rule=login_banner.",
	)

	negatives := []struct {
		name   string
		screen string
	}{
		{
			name: "multi-line Claude bullet reply discussing auth rules and numbered items",
			screen: strings.Join([]string{
				"⏺ I audited cli_auth.go and found three root causes:",
				"",
				"1. Multi-line prose mentioning Not logged in together with /login",
				"   currently falls through and trips rule=not_logged_in.",
				"2. Mentioning Welcome to the Antigravity CLI. You are currently not signed in.",
				"   or Please sign in to continue in continuation lines trips rule=login_banner.",
				"3. Confirm window during cold start should be widened.",
				"❯ ",
			}, "\n"),
		},
		{
			name: "multi-line dot bullet reply discussing login banners",
			screen: strings.Join([]string{
				"● Here is the summary of auth-wall patterns:",
				"  Not logged in · Please run /login",
				"  Select login method:",
				"  > 1. Google OAuth",
				"  Authentication required. Please visit the URL to log in",
			}, "\n"),
		},
		{
			name: "opening assistant bullet quoting strong banner mid-sentence",
			screen: strings.Join([]string{
				`⏺ Fixed false positive when summarizing "Welcome to the Antigravity CLI. You are currently not signed in."`,
				"  Also confirmed Not logged in + /login no longer triggers in continuation prose.",
			}, "\n"),
		},
		{
			name:   "long multi-line assistant reply exceeding 32-line tail",
			screen: strings.Join(longReplyLines, "\n"),
		},
		{
			name: "assistant reply with markdown table followed by continuation prose",
			screen: strings.Join([]string{
				"⏺ Auth rule breakdown:",
				"│ Rule         │ Example phrase                                                  │",
				"├──────────────┼─────────────────────────────────────────────────────────────────┤",
				"│ login_banner │ Welcome to the Antigravity CLI. You are currently not signed in.│",
				"└──────────────┴─────────────────────────────────────────────────────────────────┘",
				"In addition, Not logged in combined with /login maps to rule=not_logged_in.",
			}, "\n"),
		},
		{
			name: "assistant reply with fenced backtick code block containing real login fixtures",
			screen: strings.Join([]string{
				"⏺ Example fixtures from cli_auth_test.go:",
				"```text",
				"Welcome to the Antigravity CLI. You are currently not signed in.",
				"",
				"Select login method:",
				"> 1. Google OAuth",
				"  2. Use a Google Cloud project",
				"⏺ Login reached its time limit · Please run /login",
				"❯ ",
				"```",
				"Both fixtures are kept as positive unit tests.",
			}, "\n"),
		},
		{
			name: "standalone fenced backtick code block without visible bullet",
			screen: strings.Join([]string{
				"Here are the test fixtures:",
				"```text",
				realAgyLoginSelectorScreen,
				"",
				realClaudeLoginSelectorScreen,
				"```",
				"All existing tests remain unchanged.",
			}, "\n"),
		},
		{
			name: "standalone fenced tilde code block with OAuth wait and login timeout",
			screen: strings.Join([]string{
				"Fixture snippet:",
				"~~~",
				realAgyOAuthWaitScreen,
				"Not logged in · Please run /login",
				"~~~",
				"End of snippet.",
			}, "\n"),
		},
		{
			name: "unclosed streaming fenced code block",
			screen: strings.Join([]string{
				"Fixture preview:",
				"```go",
				"Welcome to the Antigravity CLI. You are currently not signed in.",
				"Select login method:",
				"> 1. Google OAuth",
			}, "\n"),
		},
		{
			name: "fenced code block with Press Esc to cancel before Please sign in to continue",
			screen: strings.Join([]string{
				"⏺ Here is the exact terminal sequence captured in the fixture:",
				"```text",
				"Press Esc to cancel",
				"Please sign in to continue",
				"```",
				"The worker should keep running normally.",
			}, "\n"),
		},
		{
			name: "unclosed fenced code block with Press Esc to cancel before Please sign in to continue",
			screen: strings.Join([]string{
				"⏺ Streaming fixture snippet:",
				"```text",
				"Press Esc to cancel",
				"Please sign in to continue",
			}, "\n"),
		},
		{
			name: "fenced code block with quoted TUI footer lines before Please sign in to continue",
			screen: strings.Join([]string{
				"Example TUI transcript:",
				"~~~text",
				"? for shortcuts",
				"✻ Thinking… (2s · esc to interrupt)",
				"esc to cancel        auto · Model",
				"Please sign in to continue",
				"~~~",
			}, "\n"),
		},
		{
			name: "multi-line assistant prose mentioning Press Esc to cancel before Please sign in to continue",
			screen: strings.Join([]string{
				"⏺ The prompt footer reads:",
				"  Press Esc to cancel",
				"  Please sign in to continue",
			}, "\n"),
		},
	}
	for _, tc := range negatives {
		tc := tc
		t.Run("negative/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if wall, ok := detectCLIAuthWall(tc.screen); ok {
				t.Fatalf("detectCLIAuthWall(%q) false-positived: %+v", tc.name, wall)
			}
		})
	}

	positives := []struct {
		name     string
		screen   string
		wantRule string
	}{
		{
			name: "real single-line structured session timeout after multi-line assistant reply",
			screen: strings.Join([]string{
				"⏺ I checked the repository and prepared the patch.",
				"  1. Updated helper functions.",
				"  2. Ready to run the test suite.",
				"⏺ Login reached its time limit · Please run /login",
				"❯ ",
			}, "\n"),
			wantRule: cliAuthRuleLoginTimeout,
		},
		{
			name: "real Claude subline session timeout after assistant reply",
			screen: strings.Join([]string{
				"⏺ Running verification checks now.",
				"  ⎿  Login reached its time limit · Please run /login",
				"❯ ",
			}, "\n"),
			wantRule: cliAuthRuleLoginTimeout,
		},
		{
			name: "real explicit error prefix banner after assistant reply",
			screen: strings.Join([]string{
				"⏺ Reviewing config files.",
				"■ Login reached its time limit · Please run /login",
			}, "\n"),
			wantRule: cliAuthRuleLoginTimeout,
		},
		{
			name: "real standalone login wall after user prompt closes assistant reply",
			screen: strings.Join([]string{
				"⏺ Previous task completed cleanly.",
				"  All checks passed.",
				"❯ start next task",
				realAgyLoginSelectorScreen,
			}, "\n"),
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "real standalone login selector after TUI footer closes assistant reply",
			screen: strings.Join([]string{
				"⏺ Finished turn.",
				"  Summary line.",
				"? for shortcuts",
				realClaudeLoginSelectorScreen,
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "real standalone login wall after fenced code block and footer",
			screen: strings.Join([]string{
				"```text",
				"example line",
				"```",
				"85% left · shift+tab to cycle",
				realCodexLoginSelectorScreen,
			}, "\n"),
			wantRule: cliAuthRuleSignInChooser,
		},
		{
			name: "real login wall after closed fence that contained Press Esc to cancel",
			screen: strings.Join([]string{
				"```text",
				"Press Esc to cancel",
				"```",
				"Please sign in to continue",
			}, "\n"),
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "real standalone login wall with Press Esc to cancel hint below it",
			screen: strings.Join([]string{
				"Please sign in to continue",
				"Press Esc to cancel",
			}, "\n"),
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "real login wall after truncated tool output containing unclosed backtick fence",
			screen: strings.Join([]string{
				"✓ Command: head -n 5 README.md",
				"  ```text",
				"  sample output",
				"",
				"Please sign in to continue",
			}, "\n"),
			wantRule: cliAuthRuleLoginBanner,
		},
	}
	for _, tc := range positives {
		tc := tc
		t.Run("positive/"+tc.name, func(t *testing.T) {
			t.Parallel()
			wall, ok := detectCLIAuthWall(tc.screen)
			if !ok {
				t.Fatalf("detectCLIAuthWall(%q) = false, want true (rule=%s)", tc.name, tc.wantRule)
			}
			if wall.Rule != tc.wantRule {
				t.Fatalf("detectCLIAuthWall(%q) rule=%q, want %q (reason=%q)", tc.name, wall.Rule, tc.wantRule, wall.Reason)
			}
		})
	}
}

func TestCLIAuthFencePressEscDoesNotStopHealthyWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mock := newCLIAuthMockHerdr()
	mock.panes["ws-fence:p1"] = &workerErrMockPane{
		name:   "wk-fence-ok",
		paneID: "ws-fence:p1",
		wsID:   "ws-fence",
		kind:   "claude",
		status: "working",
		screen: strings.Join([]string{
			"⏺ Inspecting login prompt fixture:",
			"```text",
			"Press Esc to cancel",
			"Please sign in to continue",
			"```",
			"Working on the next step.",
		}, "\n"),
	}
	_, sp := newCLIAuthTestSuper(t, mock, "claude")
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := t0
	sp.nowFn = func() time.Time { return now }

	w := &Worker{
		Name:        "wk-fence-ok",
		Kind:        "claude",
		Thread:      mainThread,
		PaneID:      "ws-fence:p1",
		WorkspaceID: "ws-fence",
		Status:      "working",
		CreatedAt:   t0.Add(-5 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.mu.Unlock()

	live := map[string]liveAgent{
		"wk-fence-ok": {Name: "wk-fence-ok", Pane: "ws-fence:p1", Kind: "claude", Status: "working"},
	}

	// Cross the confirmation window across multiple ticks; healthy worker must stay alive.
	for _, dt := range []time.Duration{0, 3 * time.Second, 10 * time.Second} {
		now = t0.Add(dt)
		sp.watchdog(ctx, live, false, false)
	}

	sp.mu.Lock()
	status, ended, lastErr, pending := w.Status, w.Ended, w.LastError, len(sp.authWallPending)
	sp.mu.Unlock()
	if status != "working" || ended || lastErr != "" || pending != 0 {
		t.Fatalf("healthy worker falsely stopped on fenced Press Esc + Please sign in: status=%q ended=%v err=%q pending=%d", status, ended, lastErr, pending)
	}
	mock.mu.Lock()
	livePanes := len(mock.panes)
	mock.mu.Unlock()
	if livePanes != 1 {
		t.Fatalf("healthy worker workspace must stay open, livePanes=%d", livePanes)
	}
}

func TestCLIAuthColdStartAndUnifiedConfirmation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("cold-start transient hit cleared before 6s window does not false-kill past 2.5s", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws1:p1"] = &workerErrMockPane{
			name:   "wk-cold-transient",
			paneID: "ws1:p1",
			wsID:   "ws1",
			kind:   "agy",
			status: "working",
			screen: realAgyLoginSelectorScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		now := t0
		sp.nowFn = func() time.Time { return now }

		w := &Worker{
			Name:        "wk-cold-transient",
			Kind:        "antigravity",
			Thread:      mainThread,
			PaneID:      "ws1:p1",
			WorkspaceID: "ws1",
			Status:      "working",
			CreatedAt:   t0,
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		live := map[string]liveAgent{"wk-cold-transient": {Name: "wk-cold-transient", Pane: "ws1:p1", Kind: "agy", Status: "working"}}

		// First hit at +2s arms 6s cold-start confirmation window.
		now = t0.Add(2 * time.Second)
		sp.watchdog(ctx, live, false, false)

		// At +5.5s (+3.5s after first hit — past old 2.5s window, still < 6s): must NOT kill!
		now = t0.Add(5500 * time.Millisecond)
		sp.watchdog(ctx, live, false, false)
		sp.mu.Lock()
		statusMid, endedMid := w.Status, w.Ended
		sp.mu.Unlock()
		if statusMid != "working" || endedMid {
			t.Fatalf("cold-start worker killed prematurely at +3.5s: status=%q ended=%v", statusMid, endedMid)
		}

		// Credentials finish loading at +6.5s (+4.5s after first hit) -> clears pending cleanly.
		mock.mu.Lock()
		mock.panes["ws1:p1"].screen = "⏺ Ready to work.\n✻ Working…"
		mock.mu.Unlock()
		now = t0.Add(6500 * time.Millisecond)
		sp.watchdog(ctx, live, false, false)

		sp.mu.Lock()
		statusEnd, endedEnd, pending := w.Status, w.Ended, len(sp.authWallPending)
		sp.mu.Unlock()
		if statusEnd != "working" || endedEnd || pending != 0 {
			t.Fatalf("cold-start transient hit should clear cleanly: status=%q ended=%v pending=%d", statusEnd, endedEnd, pending)
		}
	})

	t.Run("cold-start persistent auth wall confirms and fails cleanly after 6s", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.panes["ws2:p1"] = &workerErrMockPane{
			name:   "wk-cold-persist",
			paneID: "ws2:p1",
			wsID:   "ws2",
			kind:   "agy",
			status: "working",
			screen: realAgyLoginSelectorScreen,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		now := t0
		sp.nowFn = func() time.Time { return now }

		w := &Worker{
			Name:        "wk-cold-persist",
			Kind:        "antigravity",
			Thread:      mainThread,
			PaneID:      "ws2:p1",
			WorkspaceID: "ws2",
			Status:      "working",
			CreatedAt:   t0,
		}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		live := map[string]liveAgent{"wk-cold-persist": {Name: "wk-cold-persist", Pane: "ws2:p1", Kind: "agy", Status: "working"}}

		// Hit 1 at +2s -> arms 6s confirmation.
		now = t0.Add(2 * time.Second)
		sp.watchdog(ctx, live, false, false)
		// Hit 2 at +5.5s (+3.5s) -> still waiting.
		now = t0.Add(5500 * time.Millisecond)
		sp.watchdog(ctx, live, false, false)
		sp.mu.Lock()
		if w.Ended {
			sp.mu.Unlock()
			t.Fatalf("cold-start worker must not fail before 6s confirmation window")
		}
		sp.mu.Unlock()

		// Hit 3 at +8.5s (+6.5s >= 6s, total 8.5s < 10s) -> confirms and fails cleanly.
		now = t0.Add(8500 * time.Millisecond)
		sp.watchdog(ctx, live, false, false)

		sp.mu.Lock()
		status, ended, lastErr := w.Status, w.Ended, w.LastError
		sp.mu.Unlock()
		if status != "error" || !ended || !strings.Contains(lastErr, "运行 agy") {
			t.Fatalf("persistent cold-start auth wall = status=%q ended=%v err=%q, want error/true", status, ended, lastErr)
		}
		mock.mu.Lock()
		liveCount := len(mock.panes)
		mock.mu.Unlock()
		if liveCount != 0 {
			t.Fatalf("confirmed cold-start auth wall must close workspace, live=%d", liveCount)
		}
	})

	t.Run("cold-start grace delay stays locked when candidate starts near 15s boundary", func(t *testing.T) {
		t.Parallel()
		_, sp := newCLIAuthTestSuper(t, newCLIAuthMockHerdr(), "antigravity")
		t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		w := &Worker{Name: "wk-boundary", Kind: "antigravity", Thread: mainThread, PaneID: "w1:p1", Status: "working", CreatedAt: t0}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		sp.mu.Unlock()

		wall := cliAuthWall{Rule: cliAuthRuleLoginBanner, Reason: "not signed in"}
		// Candidate first seen at CreatedAt+14s (< 15s grace): locked to 6s delay.
		if sp.confirmAuthWall(w.Name, w.PaneID, wall, t0.Add(14*time.Second)) {
			t.Fatal("first hit must arm confirmation")
		}
		// At CreatedAt+17s (+3s elapsed, > 15s since CreatedAt): must STILL wait for locked 6s delay.
		if sp.confirmAuthWall(w.Name, w.PaneID, wall, t0.Add(17*time.Second)) {
			t.Fatal("cold-start delay must not shrink mid-window past 15s boundary")
		}
		// At CreatedAt+20.5s (+6.5s elapsed): confirms.
		if !sp.confirmAuthWall(w.Name, w.PaneID, wall, t0.Add(20500*time.Millisecond)) {
			t.Fatal("expected confirmation after full 6s cold-start delay")
		}
	})

	t.Run("Spawn agent_not_ready uses workerAuthDetectOptions and confirmAuthWall", func(t *testing.T) {
		t.Parallel()
		// 1) Echoed task brief containing login-wall phrasing must not trigger auth failure.
		mockEcho := newCLIAuthMockHerdr()
		mockEcho.startMode = "not_ready"
		taskText := "Audit why Welcome to the Antigravity CLI. You are currently not signed in. happened on startup."
		mockEcho.startScreen = taskText
		srvEcho, spEcho := newCLIAuthTestSuper(t, mockEcho, "antigravity")

		wEcho, startedEcho, err := spEcho.Spawn("antigravity", srvEcho.home, taskText, mainThread, "wk-echo-task", "Audit startup", routerName, "", "", "", false, "")
		if err != nil {
			t.Fatalf("Spawn echo setup err: %v", err)
		}
		select {
		case serr := <-startedEcho:
			if serr != nil {
				t.Fatalf("Spawn with echoed task brief must stay blocked without auth error, got %v", serr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Spawn echo timed out")
		}
		spEcho.mu.Lock()
		echoStatus, echoEnded := wEcho.Status, wEcho.Ended
		spEcho.mu.Unlock()
		if echoStatus != "blocked" || echoEnded {
			t.Fatalf("Spawn with echoed task brief = status=%q ended=%v, want blocked/false", echoStatus, echoEnded)
		}

		// 2) Cold-start transient login screen on agent_not_ready arms confirmation
		//    rather than killing immediately; clearing screen keeps worker alive.
		mockFlash := newCLIAuthMockHerdr()
		mockFlash.startMode = "not_ready"
		mockFlash.startScreen = realAgyLoginSelectorScreen
		srvFlash, spFlash := newCLIAuthTestSuper(t, mockFlash, "antigravity")
		now := time.Now()
		spFlash.nowFn = func() time.Time { return now }

		wFlash, startedFlash, err := spFlash.Spawn("antigravity", srvFlash.home, "normal task", mainThread, "wk-flash-start", "Normal task", routerName, "", "", "", false, "")
		if err != nil {
			t.Fatalf("Spawn flash setup err: %v", err)
		}
		select {
		case serr := <-startedFlash:
			if serr != nil {
				t.Fatalf("cold-start transient agent_not_ready must arm confirmation rather than fail immediately, got %v", serr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Spawn flash timed out")
		}
		spFlash.mu.Lock()
		flashStatus, flashEnded, hasPending := wFlash.Status, wFlash.Ended, len(spFlash.authWallPending)
		paneID := wFlash.PaneID
		spFlash.mu.Unlock()
		if flashStatus != "blocked" || flashEnded || hasPending == 0 {
			t.Fatalf("expected blocked + pending auth confirm on first cold-start hit: status=%q ended=%v pending=%d", flashStatus, flashEnded, hasPending)
		}

		// Screen clears before 6s confirmation window -> next tick clears pending without killing.
		mockFlash.mu.Lock()
		if p := mockFlash.panes[paneID]; p != nil {
			p.screen = "❯ "
			p.status = "blocked"
		}
		mockFlash.mu.Unlock()
		now = now.Add(3 * time.Second)
		spFlash.tick(ctx)

		spFlash.mu.Lock()
		flashEndedAfter := wFlash.Ended
		pendingAfter := len(spFlash.authWallPending)
		spFlash.mu.Unlock()
		if flashEndedAfter || pendingAfter != 0 {
			t.Fatalf("cleared cold-start screen must not kill worker: ended=%v pending=%d", flashEndedAfter, pendingAfter)
		}
	})

	t.Run("startAgent watcher ignores transient single-poll flash during startup", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		mock.startMode = "block"
		mock.startScreen = realAgyLoginSelectorScreen
		srv, _ := newCLIAuthTestSuper(t, mock, "antigravity")
		srv.authWatchInitialDelay = 20 * time.Millisecond
		srv.authWatchPollInterval = 40 * time.Millisecond

		// Clear the transient auth banner right after the first poll (~35ms),
		// before the consecutive confirmation poll (~60ms), then cancel ctx.
		ctxRun, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		go func() {
			time.Sleep(35 * time.Millisecond)
			mock.mu.Lock()
			for _, p := range mock.panes {
				p.screen = "❯ "
			}
			mock.mu.Unlock()
		}()

		_, _, err := srv.startAgent(ctxRun, "", "agy", "wk-transient-boot", srv.home, "wk-transient-boot", nil)
		var authErr *CLIAuthRequiredError
		if errors.As(err, &authErr) {
			t.Fatalf("transient single-poll startup flash must not trigger CLIAuthRequiredError: %v", authErr)
		}
	})
}

func TestParseAgyUsageOutputUnauthenticated(t *testing.T) {
	t.Parallel()
	q := parseAgyUsageOutput(nil, "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.\n", 1, "2026-12-03T00:00:00Z")
	if q.Status != "degraded" || q.Plan != "未登录" || !strings.Contains(q.Note, "agy") {
		t.Fatalf("parseAgyUsageOutput unauth = %+v, want degraded/未登录 with agy hint", q)
	}
}

func TestWebCLIAuthNoticeAndSuperAskNodeMatrix(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();

assert.ok(/if \(act === "copy-cli-cmd"\) \{[\s\S]{0,240}?const ok = await copyText\(cmd\);\s*reportCopy\(btn, ok\);/.test(appSrc), "copy-cli-cmd must report through the shared reportCopy toast");
assert.ok(cssSrc.includes(".router-auth-note .ra-copy[data-copied] { color: var(--ok-fg); background: var(--ok-tint); border-color: transparent; }"), "copy button keeps its data-copied state style");
assert.ok(!cssSrc.includes(".ra-copy-tip") && !appSrc.includes("ra-copy-tip"), "copy button must not render or style an extra placeholder tip");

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
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [],
    selectedOptions: [], options: [], scrollTop: 0, scrollHeight: 1200, clientHeight: 600,
    scrollWidth: 400, clientWidth: 400, offsetWidth: 400, offsetHeight: 98, _qs: {},
    style: { setProperty() {}, getPropertyValue() { return ""; }, removeProperty() {} },
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, f) { const on = f === undefined ? !attrs.has(k) : !!f; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll() { return []; },
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, after() {},
    appendChild(c) { el.children.push(c); return c; }, append(...cs) { el.children.push(...cs); }, remove() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const els = new Map();
const getEl = (s) => {
  const k = String(s || "");
  if (!els.has(k)) {
    const el = makeEl(k);
    el.parentElement = makeEl(k + ":parent");
    els.set(k, el);
  }
  return els.get(k);
};
const ls = new Map();
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"), hidden: false, title: "",
  activeElement: null,
  querySelector: (s) => getEl(s), querySelectorAll: () => [], getElementById: (id) => getEl("#" + id),
  addEventListener() {}, removeEventListener() {},
  createElement: (tag) => { const e = makeEl(); e.tagName = String(tag).toUpperCase(); return e; },
};
const sandbox = {
  console, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  Promise, URL, URLSearchParams, Map, Set, WeakMap, Date, Math, JSON, RegExp, Error, Object, Array, Number, String, Boolean, Proxy,
  Intl, Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  location: { hash: "#/calico", href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: null, replaceState() {}, pushState() {}, back() {} },
  fetch: async () => {
    const obj = { ok: true, agents: [], shells: [], machines: [], router: { status: "idle", alive: true }, workers: [], entries: [], pending: [], models: [], efforts: [] };
    return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(obj), json: async () => obj };
  },
  document: doc,
  crypto: { randomUUID: () => "cli-auth-test-uuid" },
  CustomEvent: class CustomEvent { constructor(type, init) { this.type = type; this.detail = init?.detail; } },
  Event: class Event { constructor(type) { this.type = type; } },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  performance: { now: () => Date.now() },
  CSS: { escape: (s) => String(s), supports: () => true },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: { permission: "denied" },
};
sandbox.window = sandbox;
sandbox.self = sandbox;
sandbox.globalThis = sandbox;

const ctx = vm.createContext(sandbox);
vm.runInContext(i18nSrc, ctx);
const instrumented = appSrc.replace(
  /\n\}\)\(\);\s*$/,
  "\n  globalThis.__cliAuthTest = { renderRouterAuthNotice, chpHeadState, resolveSuperBusy, onbRenderFail, onb, setSup: (s) => { sup = normSup(s); }, locEv };\n})();\n"
);
vm.runInContext(instrumented, ctx);
const T = sandbox.__cliAuthTest;
const I18N = sandbox.CalicoI18n;

const agyAuthRouter = {
  alive: false,
  status: "asleep",
  kind: "agy",
  error: {
    code: "auth",
    reason: "not_signed_in",
    kind: "antigravity",
    login_cmd: "agy",
    detail: "Welcome to the Antigravity CLI. You are currently not signed in.",
    at: "2026-12-03T12:00:00Z",
  },
};

// 1. ZH main-chat auth notice, header state, and busy suppression.
I18N.setLang("zh");
T.setSup({ router: agyAuthRouter, entries: [{ id: "e1", role: "user", text: "你好", at: "2026-12-03T12:00:00Z" }], workers: [] });

const zhNotice = T.renderRouterAuthNotice(agyAuthRouter);
assert.ok(zhNotice.includes("你已登录 Calico，但底层 Antigravity CLI（agy）尚未登录"), "zh notice must distinguish Calico vs agy CLI");
assert.ok(zhNotice.includes('<code class="ask-login-cmd">agy</code>'), "zh notice must show verified bare agy cmd");
assert.ok(!zhNotice.includes("agy auth login"), "zh notice must not show broken agy auth login");
assert.ok(zhNotice.includes('data-act="copy-cli-cmd"') && zhNotice.includes('aria-label="复制终端登录命令 agy"') && !zhNotice.includes("ra-copy-tip"), "zh notice must provide accessible copy button without an empty status tip");
assert.ok(zhNotice.includes('data-act="login-retry"') && zhNotice.includes("我已登录，重试"), "zh notice must include retry button");
assert.ok(zhNotice.includes('data-act="open-engine-pop"') && zhNotice.includes("切换引擎"), "zh notice must include switch engine button");

const zhHead = T.chpHeadState(agyAuthRouter);
assert.equal(zhHead.dot, "blocked");
assert.equal(zhHead.human, "底层引擎待登录");

assert.equal(T.resolveSuperBusy(agyAuthRouter, [{ id: "e1", role: "user", text: "你好" }], { immediate: true }), null,
  "resolveSuperBusy must return null when stopped on auth error");

// Its process still runs: held at what reads as the sign-in page it shows the same, any other error of a live one does not.
const held = (h, status = "idle") => ({ ...agyAuthRouter, alive: true, status, error: { ...agyAuthRouter.error, held: h } });
assert.equal(T.renderRouterAuthNotice(held(true, "blocked")), zhNotice);
assert.equal(T.renderRouterAuthNotice(held(false)), "");
for (const st of ["idle", "blocked", "working"]) assert.equal(T.chpHeadState(held(true, st)).human, "底层引擎待登录");
assert.equal(T.resolveSuperBusy(held(true), [{ id: "e1", role: "user", text: "你好" }], { immediate: true }), null);

// Verify claude, codex, pi, omp, and oh-my-pi command mapping too.
const claudeNotice = T.renderRouterAuthNotice({ alive: false, status: "asleep", kind: "claude", error: { code: "auth", reason: "not_signed_in", kind: "claude" } });
assert.ok(claudeNotice.includes('<code class="ask-login-cmd">claude auth login</code>'), "claude notice uses claude auth login");
const codexNotice = T.renderRouterAuthNotice({ alive: false, status: "asleep", kind: "codex", error: { code: "auth", reason: "not_signed_in", kind: "codex" } });
assert.ok(codexNotice.includes('<code class="ask-login-cmd">codex login</code>'), "codex notice uses codex login");
const piNotice = T.renderRouterAuthNotice({ alive: false, status: "asleep", kind: "pi", error: { code: "auth", reason: "not_signed_in", kind: "pi" } });
assert.ok(piNotice.includes('data-router-auth-kind="pi"') && piNotice.includes("Pi CLI（pi）") && piNotice.includes('<code class="ask-login-cmd">pi</code>'), "pi notice uses Pi CLI + pi cmd");
const ompNotice = T.renderRouterAuthNotice({ alive: false, status: "asleep", kind: "oh-my-pi", error: { code: "auth", reason: "not_signed_in", kind: "oh-my-pi" } });
assert.ok(ompNotice.includes('data-router-auth-kind="omp"') && ompNotice.includes("Oh My Pi CLI（omp）") && ompNotice.includes('<code class="ask-login-cmd">omp</code>'), "oh-my-pi notice normalizes to omp + Oh My Pi CLI");

// 2. EN parity + localizeEventText.
I18N.setLang("en");
const enNotice = T.renderRouterAuthNotice(agyAuthRouter);
assert.ok(enNotice.includes("You&#39;re signed in to Calico, but the underlying Antigravity CLI (agy) isn&#39;t signed in"), "en notice distinguishes Calico vs agy CLI");
assert.ok(enNotice.includes("Signed in — Retry") && enNotice.includes("Switch engine"), "en actions localized");
const enHead = T.chpHeadState(agyAuthRouter);
assert.equal(enHead.human, "CLI sign-in needed");
const enEvent = T.locEv("你已登录 Calico，但底层 Antigravity CLI（agy）尚未登录：请在终端运行 agy 完成登录，再点「我已登录，重试」，或在左上角切换其他引擎");
assert.ok(enEvent.includes("You're signed in to Calico") && enEvent.includes("underlying Antigravity CLI (agy)") && enEvent.includes("agy"), "en localizeEventText translates CLI auth notice");

assert.equal(T.locEv("Calico 停在的登录页已经消失，接着运行了"), "Calico is past the sign-in page and carries on.");

// 3. Style A onboarding not_signed_in variant.
I18N.setLang("zh");
T.onb.data = { current: "antigravity", clis: [], engines: [{ kind: "antigravity", label: "Antigravity" }, { kind: "claude", label: "Claude Code" }], error: agyAuthRouter.error };
const zhOnb = T.onbRenderFail("");
assert.ok(zhOnb.includes("底层引擎未登录") && zhOnb.includes("底层 Antigravity CLI 尚未登录") && zhOnb.includes('<code class="tech-cmd">agy</code>'), "zh onboarding not_signed_in copy");
I18N.setLang("en");
const enOnb = T.onbRenderFail("");
assert.ok(enOnb.includes("CLI not signed in") && enOnb.includes("Underlying Antigravity CLI isn&#39;t signed in") && enOnb.includes('<code class="tech-cmd">agy</code>'), "en onboarding not_signed_in copy");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node CLI auth matrix failed: %v\n%s", err, string(out))
	}
}

func TestCLIAuthPiAndOmpSpecClassificationAndBridgeAnchor(t *testing.T) {
	t.Parallel()

	piSpec := cliAuthSpecFor("pi")
	if piSpec.WebKind != "pi" || piSpec.DisplayName != "Pi" || piSpec.Bin != "pi" || piSpec.LoginCmd != "pi" {
		t.Fatalf("cliAuthSpecFor(pi) = %+v", piSpec)
	}
	for _, k := range []string{"omp", "oh-my-pi"} {
		ompSpec := cliAuthSpecFor(k)
		if ompSpec.WebKind != "omp" || ompSpec.DisplayName != "Oh My Pi" || ompSpec.Bin != "omp" || ompSpec.LoginCmd != "omp" {
			t.Fatalf("cliAuthSpecFor(%q) = %+v", k, ompSpec)
		}
	}

	piErr := classifyRouterError("pi", `No API key found for "anthropic"`, 0)
	if piErr.Code != "auth" || piErr.Reason != "not_signed_in" || piErr.LoginCmd != "pi" {
		t.Fatalf("classifyRouterError(pi) = %+v", piErr)
	}
	ompErr := classifyRouterError("oh-my-pi", "omp authentication or model error (check ~/.omp login state or provider API key): rpc error -32000: No API key configured", 0)
	if ompErr.Code != "auth" || ompErr.Reason != "not_signed_in" || ompErr.LoginCmd != "omp" {
		t.Fatalf("classifyRouterError(oh-my-pi) = %+v", ompErr)
	}

	// Bridge prompt anchor (`> [calico]`) excludes stale auth errors from prior turns
	// while still catching fresh post-prompt errors.
	staleThenClean := strings.Join([]string{
		`⚠ Error: No API key found for "anthropic"`,
		`> [calico] 1 new event · #t42`,
		`All done.`,
		`❯ `,
	}, "\n")
	if wall, ok := detectCLIAuthWallEx(staleThenClean, cliAuthDetectOptions{AnchorAfterRouterPrompt: true}); ok {
		t.Fatalf("stale pre-prompt pi auth error false-positived after bridge anchor: %+v", wall)
	}
	freshAfterAnchor := strings.Join([]string{
		`> [calico] 1 new event · #t43`,
		`⚠ Error: No API key found for "anthropic"`,
		`❯ `,
	}, "\n")
	if wall, ok := detectCLIAuthWallEx(freshAfterAnchor, cliAuthDetectOptions{AnchorAfterRouterPrompt: true}); !ok || wall.Rule != cliAuthRuleLoginBanner {
		t.Fatalf("fresh post-prompt pi auth error missed: ok=%v wall=%+v", ok, wall)
	}
}

func TestDetectCLIAuthWallMultiCLIMatrix(t *testing.T) {
	t.Parallel()

	positives := []struct {
		name        string
		screen      string
		opts        cliAuthDetectOptions
		wantRule    string
		wantWaiting bool
	}{
		{
			name: "codex first-run banner box with unnumbered cursor and api key/device code",
			screen: strings.Join([]string{
				"╭─────────────────────────────────────────────────────────╮",
				"│ >_ OpenAI Codex (v0.45.0)                               │",
				"╰─────────────────────────────────────────────────────────╯",
				"",
				"Choose how you want to use Codex.",
				"",
				"› Sign in with ChatGPT",
				"  Sign in with Device Code",
				"  Use an API key",
				"",
				"Press Enter to continue",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "codex first-run inside closed unicode box frame",
			screen: strings.Join([]string{
				"╭─────────────────────────────────────────────────────────╮",
				"│ Choose how you want to use Codex.                       │",
				"│                                                         │",
				"│ › Sign in with ChatGPT                                  │",
				"│   Use an API key                                        │",
				"╰─────────────────────────────────────────────────────────╯",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "codex unnumbered cursor chooser without title (Use an API key)",
			screen: strings.Join([]string{
				"› Sign in with ChatGPT",
				"  Use an API key",
			}, "\n"),
			wantRule: cliAuthRuleSignInChooser,
		},
		{
			name: "codex unnumbered cursor chooser without title (Device code)",
			screen: strings.Join([]string{
				"› Sign in with ChatGPT",
				"  Sign in with Device Code",
			}, "\n"),
			wantRule: cliAuthRuleSignInChooser,
		},
		{
			name: "codex device code OAuth wait screen",
			screen: strings.Join([]string{
				"Follow these steps to sign in with ChatGPT using device code:",
				"1. Open this link in your browser",
				"   https://auth.openai.com/codex/device",
				"2. Enter this one-time code",
				"   ABCD-1234",
			}, "\n"),
			wantRule:    cliAuthRuleOAuthWait,
			wantWaiting: true,
		},
		{
			name: "claude unnumbered cursor login selector",
			screen: strings.Join([]string{
				"Select login method:",
				"❯ Claude account with subscription",
				"  Anthropic Console account",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "claude unnumbered chooser without title",
			screen: strings.Join([]string{
				"❯ Claude account with subscription",
				"  Anthropic Console account",
			}, "\n"),
			wantRule: cliAuthRuleSignInChooser,
		},
		{
			name:     "claude invalid api key with slash login hint",
			screen:   "Invalid API key · Please run /login\n❯ ",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "antigravity boxed unnumbered cursor login selector",
			screen: strings.Join([]string{
				"╭───────────────────────────────────────────────╮",
				"│ Select login method:                          │",
				"│ › Google OAuth                                │",
				"│   Use a Google Cloud project                  │",
				"╰───────────────────────────────────────────────╯",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "gemini boxed first-run authenticate selector with bullet cursor",
			screen: strings.Join([]string{
				"╭──────────────────────────────────────────────────────────────╮",
				"│ Get started                                                  │",
				"│                                                              │",
				"│ How would you like to authenticate for this project?         │",
				"│                                                              │",
				"│ ● 1. Login with Google                                       │",
				"│   2. Use Gemini API Key                                      │",
				"│   3. Vertex AI                                               │",
				"│                                                              │",
				"│ (Use Enter to select)                                        │",
				"╰──────────────────────────────────────────────────────────────╯",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "gemini unnumbered bullet chooser without title",
			screen: strings.Join([]string{
				"● Login with Google",
				"  Use Gemini API Key",
			}, "\n"),
			wantRule: cliAuthRuleSignInChooser,
		},
		{
			name: "gemini OAuth browser wait screen",
			screen: strings.Join([]string{
				"Opening authentication page in your browser.",
				"URL: https://accounts.google.com/o/oauth2/auth?client_id=example",
			}, "\n"),
			wantRule:    cliAuthRuleOAuthWait,
			wantWaiting: true,
		},
		{
			name:     "cursor bridge wrapped authentication required error",
			screen:   "⚠ Error: cursor authentication required: run 'cursor-agent login' (or 'NO_OPEN_BROWSER=1 cursor-agent login' on headless Linux) or set CURSOR_API_KEY (rpc error -32000)",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name:     "cursor native authentication required error",
			screen:   "Authentication required. Please run 'agent login' first, then call authenticate() with methodId 'cursor_login'.",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "cursor OAuth waiting screen",
			screen: strings.Join([]string{
				"Waiting for login...",
				"Go to: https://cursor.com/loginDeepControl?challenge=example",
			}, "\n"),
			wantRule:    cliAuthRuleOAuthWait,
			wantWaiting: true,
		},
		{
			name:     "omp bridge wrapped auth error",
			screen:   "⚠ Error: omp authentication or model error (check ~/.omp login state or provider API key): rpc error -32000: No API key configured\n❯ ",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "pi unnumbered cursor provider sign-in selector",
			screen: strings.Join([]string{
				"Sign in to Pi",
				"▸ Use an API key",
				"  Sign in with OAuth",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name: "opencode boxed connect a provider selector with triangle cursor",
			screen: strings.Join([]string{
				"╭──────────────────────────────────────────╮",
				"│ Connect a provider                       │",
				"│                                          │",
				"│ ▸ Claude Pro/Max                         │",
				"│   Manually enter API Key                 │",
				"╰──────────────────────────────────────────╯",
			}, "\n"),
			wantRule: cliAuthRuleLoginSelector,
		},
		{
			name:     "opencode no providers configured banner",
			screen:   "No providers configured. Run 'opencode auth login' to connect a provider.",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name:     "doubao expired qr login banner",
			screen:   "登录二维码已过期，请重新扫码",
			wantRule: cliAuthRuleLoginTimeout,
		},
		{
			name:     "doubao chinese not logged in banner",
			screen:   "未登录，请扫码登录",
			wantRule: cliAuthRuleLoginBanner,
		},
		{
			name: "codex first-run screen after router prompt anchor",
			screen: strings.Join([]string{
				"[calico] 1 new event",
				"#t101 · chat:main · chat · 10:00",
				"  hello codex",
				"Use `calico reply` only when the human needs a response.",
				"Choose how you want to use Codex.",
				"› Sign in with ChatGPT",
				"  Use an API key",
			}, "\n"),
			opts:     cliAuthDetectOptions{AnchorAfterRouterPrompt: true},
			wantRule: cliAuthRuleLoginSelector,
		},
	}

	for _, tc := range positives {
		tc := tc
		t.Run("positive/"+tc.name, func(t *testing.T) {
			t.Parallel()
			wall, ok := detectCLIAuthWallEx(tc.screen, tc.opts)
			if !ok {
				t.Fatalf("detectCLIAuthWallEx(%q) = false, want true (rule=%s)", tc.name, tc.wantRule)
			}
			if wall.Rule != tc.wantRule {
				t.Fatalf("detectCLIAuthWallEx(%q) rule=%q, want %q (reason=%q)", tc.name, wall.Rule, tc.wantRule, wall.Reason)
			}
			if wall.Waiting != tc.wantWaiting {
				t.Fatalf("detectCLIAuthWallEx(%q) waiting=%v, want %v (reason=%q)", tc.name, wall.Waiting, tc.wantWaiting, wall.Reason)
			}
			if gotClass := classifyCLIAuthRule(wall.Reason); gotClass == cliAuthRuleGeneric {
				t.Fatalf("classifyCLIAuthRule(%q) fell back to generic for %s", wall.Reason, tc.name)
			}
		})
	}

	negatives := []struct {
		name   string
		screen string
	}{
		{
			name: "ordinary boxed tool approval with unnumbered cursor",
			screen: strings.Join([]string{
				"╭──────────────────────────────────────────────────────╮",
				"│ Would you like to run the following command?         │",
				"│                                                      │",
				"│ $ go test ./...                                      │",
				"│                                                      │",
				"│ › Yes, proceed                                       │",
				"│   No, and tell Codex what to do differently          │",
				"╰──────────────────────────────────────────────────────╯",
			}, "\n"),
		},
		{
			name: "ordinary gemini tool approval with bullet cursor",
			screen: strings.Join([]string{
				"╭──────────────────────────────────────────────────────╮",
				"│ Allow execution of: 'git status'?                    │",
				"│ ● 1. Yes, allow once                                 │",
				"│   2. Yes, allow always                               │",
				"│   3. No (esc)                                        │",
				"╰──────────────────────────────────────────────────────╯",
			}, "\n"),
		},
		{
			name: "multi-column markdown table outside assistant bullet containing auth banner",
			screen: strings.Join([]string{
				"│ CLI   │ Sample prompt                                                  │",
				"├───────┼────────────────────────────────────────────────────────────────┤",
				"│ codex │ Choose how you want to use Codex.                              │",
				"│ agy   │ Welcome to the Antigravity CLI. You are currently not signed in│",
				"└───────┴────────────────────────────────────────────────────────────────┘",
			}, "\n"),
		},
		{
			name: "echoed user prompt asking about codex first-run login wall",
			screen: strings.Join([]string{
				"❯ Please sign in to continue when Choose how you want to use Codex appears",
				"✻ Thinking…",
			}, "\n"),
		},
		{
			name: "left-only tool diff output inside codex ran block",
			screen: strings.Join([]string{
				"• Ran git diff internal/calico/cli_auth.go",
				"  │ +Choose how you want to use Codex.",
				"  │ +› Sign in with ChatGPT",
				"  │ +  Use an API key",
				"  └ exit 0",
				"❯ ",
			}, "\n"),
		},
		{
			name: "single standalone option without header or paired key option",
			screen: strings.Join([]string{
				"Choose a model for this session:",
				"› Use an API key",
				"  Cancel",
			}, "\n"),
		},
		{
			name: "assistant bullet prose discussing gemini and opencode login",
			screen: strings.Join([]string{
				"● Checked all CLI sign-in screens:",
				"  How would you like to authenticate for this project?",
				"  ● 1. Login with Google",
				"  Connect a provider",
				"  Run 'opencode auth login'",
			}, "\n"),
		},
	}

	for _, tc := range negatives {
		tc := tc
		t.Run("negative/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if wall, ok := detectCLIAuthWallEx(tc.screen, cliAuthDetectOptions{}); ok {
				t.Fatalf("detectCLIAuthWallEx(%q) false-positived: %+v", tc.name, wall)
			}
		})
	}

	// Verify explicit specs for newly covered CLIs without altering existing ones.
	if spec := cliAuthSpecFor("gemini"); spec.WebKind != "gemini" || spec.DisplayName != "Gemini CLI" || spec.Bin != "gemini" || spec.LoginCmd != "gemini" {
		t.Fatalf("cliAuthSpecFor(gemini) = %+v", spec)
	}
	if spec := cliAuthSpecFor("opencode"); spec.WebKind != "opencode" || spec.DisplayName != "OpenCode" || spec.Bin != "opencode" || spec.LoginCmd != "opencode auth login" {
		t.Fatalf("cliAuthSpecFor(opencode) = %+v", spec)
	}
	if spec := cliAuthSpecFor(windowsCodexKind); spec.Bin != "codex.exe" || spec.LoginCmd != "codex.exe login" {
		t.Fatalf("cliAuthSpecFor(windows-codex) = %+v", spec)
	}
}

func TestRouterCodexFirstRunAuthWallEntersAuthCard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mock := newCLIAuthMockHerdr()
	mock.startMode = "block"
	mock.startScreen = strings.Join([]string{
		"╭─────────────────────────────────────────────────────────╮",
		"│ >_ OpenAI Codex (v0.45.0)                               │",
		"╰─────────────────────────────────────────────────────────╯",
		"",
		"Choose how you want to use Codex.",
		"",
		"› Sign in with ChatGPT",
		"  Sign in with Device Code",
		"  Use an API key",
	}, "\n")
	_, sp := newCLIAuthTestSuper(t, mock, "codex")
	sp.Ingest("chat", mainThread, "you", "hello codex", "", "", "e1")

	sp.tick(ctx)
	waitRouterLaunchSettled(t, sp)

	sp.mu.Lock()
	rErr := sp.routerErr
	sp.mu.Unlock()
	if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" || rErr.Kind != "codex" || rErr.LoginCmd != "codex login" {
		t.Fatalf("codex first-run routerErr = %+v, want code=auth reason=not_signed_in kind=codex login_cmd='codex login'", rErr)
	}
}

func TestDetectCLIAuthWallVerificationRequired(t *testing.T) {
	t.Parallel()

	positives := []struct {
		name       string
		screen     string
		opts       cliAuthDetectOptions
		wantReason string
	}{
		{
			name: "agy boxed modal with Google URL",
			screen: "╭────────────────────────────────────────────────────────╮\n" +
				"│ ⚠ Verification Required                                │\n" +
				"│ Verify your account to continue using Antigravity.     │\n" +
				"│ Open in browser:                                       │\n" +
				"│ https://accounts.google.com/signin/continue?sarp=1     │\n" +
				"│ Press Enter to retry or Esc to close.                  │\n" +
				"╰────────────────────────────────────────────────────────╯",
		},
		{
			name:   "agy unboxed warning with Verify account URL",
			screen: "⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
		},
		{
			name:       "agy emoji warning icon with variation selector U+FE0F",
			screen:     "⚠️ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
			wantReason: "Verification Required",
		},
		{
			name:   "agy browser verification prompt with AccountChooser URL",
			screen: "Verification Required\n\nPlease verify your account in your browser to continue:\nhttps://accounts.google.com/AccountChooser?continue=https%3A%2F%2Fantigravity.google",
		},
		{
			name:   "agy single-line browser verification error",
			screen: "⚠ Error: Verification required. Please complete verification in your browser to continue.",
		},
		{
			name:   "agy boxed modal with account guidance only",
			screen: "╭───────────────────────────────────────────╮\n│ ⚠ Verification Required                   │\n│ Verify your account to continue using     │\n│ Antigravity.                              │\n╰───────────────────────────────────────────╯",
		},
		{
			name:   "agy myaccount verification URL with Open prefix",
			screen: "Verification Required\nOpen: https://myaccount.google.com/interstitials/verify",
		},
		{
			name:   "agy v3 signin URL with Open in browser prefix",
			screen: "Verification Required\nOpen in browser: https://accounts.google.com/v3/signin/identifier?flowName=GlifWebSignIn",
		},
		{
			name:   "agy challenge URL standalone line",
			screen: "Verification Required\nhttps://accounts.google.com/challenge/pwd?TL=abc",
		},
		{
			name:   "agy explicit Verify account shortlink",
			screen: "Verification Required\nVerify account: https://g.co/verifyaccount",
		},
		{
			name:   "agy header phrased with to continue",
			screen: "Verification required to continue.\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
		},
		{
			name:   "agy header phrased with before",
			screen: "Account verification required before using Antigravity.\nOpen: https://accounts.google.com/ServiceLogin?continue=https%3A%2F%2Fantigravity.google",
		},
		{
			name:   "agy header phrased with for",
			screen: "Verification required for this account.\nPlease complete verification in your browser.",
		},
		{
			name:   "agy verification wall after router prompt anchor",
			screen: "[calico] 1 new event\n#t102 · chat:main · chat · 17:00\n  check build status\nUse `calico reply` only when the human needs a response.\nVerification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
			opts:   cliAuthDetectOptions{AnchorAfterRouterPrompt: true},
		},
		{
			name:   "agy mid-turn warning modal after assistant reply",
			screen: "⏺ Checking workspace status.\n  Inspecting open tasks.\n⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
		},
		{
			name: "agy mid-turn boxed modal with warning icon after assistant reply",
			screen: "⏺ Checking workspace status.\n" +
				"  Inspecting open tasks.\n" +
				"╭────────────────────────────────────────────────────────╮\n" +
				"│ ⚠ Verification Required                                │\n" +
				"│ Verify your account to continue using Antigravity.     │\n" +
				"│ Open in browser:                                       │\n" +
				"│ https://accounts.google.com/signin/continue?sarp=1     │\n" +
				"│ Press Enter to retry or Esc to close.                  │\n" +
				"╰────────────────────────────────────────────────────────╯",
		},
		{
			name: "agy mid-turn boxed modal without warning icon after assistant reply",
			screen: "⏺ Checking workspace status.\n" +
				"  Inspecting open tasks.\n" +
				"╭────────────────────────────────────────────────────────╮\n" +
				"│ Verification Required                                  │\n" +
				"│ Verify your account to continue using Antigravity.     │\n" +
				"│ https://accounts.google.com/signin/continue?sarp=1     │\n" +
				"╰────────────────────────────────────────────────────────╯",
		},
		{
			name: "agy mid-turn unboxed unprefixed modal after assistant reply",
			screen: "⏺ Checking workspace status.\n" +
				"  Inspecting open tasks.\n" +
				"Verification Required\n\n" +
				"Please verify your account in your browser to continue:\n" +
				"https://accounts.google.com/AccountChooser?continue=https%3A%2F%2Fantigravity.google",
		},
	}
	for _, tc := range positives {
		tc := tc
		t.Run("positive/"+tc.name, func(t *testing.T) {
			t.Parallel()
			wall, ok := detectCLIAuthWallEx(tc.screen, tc.opts)
			if !ok || wall.Rule != cliAuthRuleLoginBanner || wall.Waiting {
				t.Fatalf("detectCLIAuthWallEx(%q) = (%+v, %v), want rule=%q waiting=false", tc.name, wall, ok, cliAuthRuleLoginBanner)
			}
			if tc.wantReason != "" && wall.Reason != tc.wantReason {
				t.Fatalf("detectCLIAuthWallEx(%q) reason = %q, want %q", tc.name, wall.Reason, tc.wantReason)
			}
			if got := classifyCLIAuthRule(wall.Reason); got != cliAuthRuleLoginBanner {
				t.Fatalf("classifyCLIAuthRule(%q) = %q, want %q", wall.Reason, got, cliAuthRuleLoginBanner)
			}
		})
	}

	t.Run("trimVerifyLine_strips_variation_selector", func(t *testing.T) {
		t.Parallel()
		for _, in := range []string{"⚠️ Verification Required", "⚠\ufe0e Verification Required", "  ⚠️  Verification Required  "} {
			if got := trimVerifyLine(in); got != "Verification Required" {
				t.Fatalf("trimVerifyLine(%q) = %q (hex %x), want %q", in, got, got, "Verification Required")
			}
		}
		if got := classifyCLIAuthRule("⚠️ Verification Required"); got != cliAuthRuleLoginBanner {
			t.Fatalf("classifyCLIAuthRule(⚠️ Verification Required) = %q, want %q", got, cliAuthRuleLoginBanner)
		}
	})

	t.Run("an agent's closing words led by the emoji are no error", func(t *testing.T) {
		t.Parallel()
		for _, said := range []string{"⚠️ 登录态已过期，worker 停在登录页，等你登录后再继续。", "⚠️ 额度已用完，worker 已停。", "⚠️ Rate limit 触发，worker 稍后重试。"} {
			screen := "reply with calico reply if needed.\n⏺ " + said + "\n\n❯ \n"
			if wall, ok := detectCLIAuthWallEx(screen, cliAuthDetectOptions{}); ok {
				t.Errorf("%q reads as a sign-in page: %+v", said, wall)
			}
			if got := routerScreenError(screen); got != "" {
				t.Errorf("%q reads as the error %q", said, got)
			}
		}
	})

	delivered := "[calico] 1 new event\n#t102 · chat:main · chat · 17:00\n  Fix Verification Required\n  Verify account: https://accounts.google.com/signin/continue?sarp=1"
	negatives := []struct {
		name   string
		screen string
		opts   cliAuthDetectOptions
	}{
		{name: "bare Verification Required without URL or guidance", screen: "Verification Required\nPlease confirm the deployment checksum before continuing."},
		{name: "Verification required to continue without cue", screen: "Verification required to continue.\nPlease confirm the deployment checksum."},
		{name: "standalone Google URL without header", screen: "Open https://accounts.google.com/signin/continue?sarp=1 in your browser."},
		{name: "ordinary antigravity install link paired with Verification required", screen: "Verification required:\nhttps://antigravity.google/cli/install.sh"},
		{name: "ordinary g.co link paired with Verification required", screen: "Verification required:\nhttps://g.co/antigravity"},
		{name: "non-verification accounts.google.com path", screen: "Verification required:\nhttps://accounts.google.com/about"},
		{name: "unprefixed prose containing Google signin URL", screen: "Verification required: review sign-in flow\nSee https://accounts.google.com/signin/continue for details."},
		{name: "distant header and cue beyond proximity bound", screen: "Verification required: confirm deployment checksum.\nstep 1\nstep 2\nstep 3\nstep 4\nstep 5\nstep 6\nhttps://accounts.google.com/signin/continue?sarp=1"},
		{name: "header and cue separated by fenced code block", screen: "Verification required: review snippet.\n```text\nline 1\nline 2\nline 3\nline 4\nline 5\n```\nVerify account: https://accounts.google.com/signin/continue?sarp=1"},
		{name: "prose article discussing Verification Required", screen: "When Antigravity hits Verification Required and prints Verify your account to continue using Antigravity. (https://accounts.google.com/signin/continue?sarp=1), Calico stops the worker."},
		{name: "git diff tool output", screen: "• Ran git diff internal/calico/cli_auth_test.go\n  │ +⚠ Verification Required\n  │ +Verify account: https://accounts.google.com/signin/continue?sarp=1\n  └ exit 0\n❯ "},
		{name: "fenced code block", screen: "Fixture:\n```text\n⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1\n```"},
		{name: "assistant bullet reply quoting modal", screen: "⏺ Audited Verification Required modal:\n  Verification Required\n  Verify your account to continue using Antigravity.\n  https://accounts.google.com/signin/continue?sarp=1"},
		{name: "assistant bullet reply quoting indented warning modal", screen: "⏺ Audited Verification Required modal:\n  ⚠ Verification Required\n  Verify account: https://accounts.google.com/signin/continue?sarp=1"},
		{
			name: "assistant bullet reply quoting indented boxed modal",
			screen: "⏺ Audited Verification Required modal:\n" +
				"  ╭────────────────────────────────────────────────────────╮\n" +
				"  │ ⚠ Verification Required                                │\n" +
				"  │ Verify your account to continue using Antigravity.     │\n" +
				"  │ https://accounts.google.com/signin/continue?sarp=1     │\n" +
				"  ╰────────────────────────────────────────────────────────╯",
		},
		{name: "go test output", screen: "=== RUN   TestDetectCLIAuthWallVerificationRequired\n    cli_auth_test.go:180: Verification Required\n    cli_auth_test.go:181: Verify account: https://accounts.google.com/signin/continue?sarp=1\n--- PASS: TestDetectCLIAuthWallVerificationRequired (0.00s)"},
		{name: "calico relay envelope echoing prompt", screen: delivered, opts: cliAuthDetectOptions{IgnoreSpans: []string{delivered}}},
		{name: "numbered code listing and JSON stdout", screen: "12: Verification Required\n13: Verify account: https://accounts.google.com/signin/continue?sarp=1\n{\"error\":\"Verification Required\",\"url\":\"https://accounts.google.com/signin/continue\"}"},
	}
	for _, tc := range negatives {
		tc := tc
		t.Run("negative/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if wall, ok := detectCLIAuthWallEx(tc.screen, tc.opts); ok {
				t.Fatalf("detectCLIAuthWallEx(%q) false-positived: %+v", tc.name, wall)
			}
		})
	}

	t.Run("router_error_and_turn_classification", func(t *testing.T) {
		t.Parallel()
		for _, detail := range []string{
			"Verification required. Please complete verification in your browser to continue.",
			"Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
			"⚠️ Verification Required\nPlease verify your account in your browser to continue.",
		} {
			if !isCLIAuthNotSignedIn(detail) {
				t.Fatalf("isCLIAuthNotSignedIn(%q) = false, want true", detail)
			}
			if got := classifyRouterErrorCode(detail); got != "auth" {
				t.Fatalf("classifyRouterErrorCode(%q) = %q, want auth", detail, got)
			}
			v := classifyRouterError("antigravity", detail, 0)
			if v == nil || v.Code != "auth" || v.Reason != "not_signed_in" || v.LoginCmd != "agy" {
				t.Fatalf("classifyRouterError(%q) = %+v, want code=auth reason=not_signed_in login_cmd=agy", detail, v)
			}
			if cls := classifyRouterTurnError(detail); cls != routerErrPermanent {
				t.Fatalf("classifyRouterTurnError(%q) = %v, want routerErrPermanent", detail, cls)
			}
		}
		unrelated := "Verification Required\nPlease confirm the deployment checksum before continuing."
		if isCLIAuthNotSignedIn(unrelated) {
			t.Fatalf("isCLIAuthNotSignedIn(%q) false-positived", unrelated)
		}
		if got := classifyRouterErrorCode(unrelated); got == "auth" {
			t.Fatalf("classifyRouterErrorCode(%q) = auth, want non-auth", unrelated)
		}
		if cls := classifyRouterTurnError(unrelated); cls == routerErrPermanent {
			t.Fatalf("classifyRouterTurnError(%q) = routerErrPermanent, want non-permanent", unrelated)
		}
	})

	t.Run("inspect_router_screen_mid_turn_and_boxed", func(t *testing.T) {
		t.Parallel()
		promptPrefix := "[calico] 1 new event\n#t102 · chat:main · chat · 17:00\n  check build status\nUse `calico reply` only when the human needs a response.\n"

		boxedMidTurn := promptPrefix +
			"⏺ Checking workspace status.\n" +
			"  Inspecting open tasks.\n" +
			"╭────────────────────────────────────────────────────────╮\n" +
			"│ ⚠ Verification Required                                │\n" +
			"│ Verify your account to continue using Antigravity.     │\n" +
			"│ Open in browser:                                       │\n" +
			"│ https://accounts.google.com/signin/continue?sarp=1     │\n" +
			"╰────────────────────────────────────────────────────────╯"
		if wall, hasWall, errMsg := inspectRouterScreen(boxedMidTurn, nil); !hasWall || wall.Rule != cliAuthRuleLoginBanner || errMsg != "" {
			t.Fatalf("inspectRouterScreen(boxed mid-turn) = (%+v, %v, %q), want auth wall", wall, hasWall, errMsg)
		}
		if gotErr := routerScreenError(boxedMidTurn); !strings.Contains(gotErr, "Verification Required") || !strings.Contains(gotErr, "Verify your account") {
			t.Fatalf("routerScreenError(boxed mid-turn) = %q, want unwrapped boxed error", gotErr)
		}

		unprefixedMidTurn := promptPrefix +
			"⏺ Checking workspace status.\n" +
			"  Inspecting open tasks.\n" +
			"Verification Required\n\n" +
			"Please verify your account in your browser to continue:\n" +
			"https://accounts.google.com/AccountChooser?continue=https%3A%2F%2Fantigravity.google"
		if wall, hasWall, errMsg := inspectRouterScreen(unprefixedMidTurn, nil); !hasWall || wall.Rule != cliAuthRuleLoginBanner || errMsg != "" {
			t.Fatalf("inspectRouterScreen(unprefixed mid-turn) = (%+v, %v, %q), want auth wall", wall, hasWall, errMsg)
		}

		boxedNonAuthErr := promptPrefix +
			"⏺ Checking workspace status.\n" +
			"  Inspecting open tasks.\n" +
			"╭────────────────────────────────────────────────────────╮\n" +
			"│ ⚠ Error: 401 Unauthorized                              │\n" +
			"│ Token expired.                                         │\n" +
			"╰────────────────────────────────────────────────────────╯"
		if wall, hasWall, errMsg := inspectRouterScreen(boxedNonAuthErr, nil); hasWall || errMsg != "⚠ Error: 401 Unauthorized Token expired." {
			t.Fatalf("inspectRouterScreen(boxed 401) = (%+v, %v, %q), want non-wall boxed error", wall, hasWall, errMsg)
		}

		indentedBoxedQuote := promptPrefix +
			"⏺ Audited Verification Required modal:\n" +
			"  ╭────────────────────────────────────────────────────────╮\n" +
			"  │ ⚠ Verification Required                                │\n" +
			"  │ Verify your account to continue using Antigravity.     │\n" +
			"  │ https://accounts.google.com/signin/continue?sarp=1     │\n" +
			"  ╰────────────────────────────────────────────────────────╯"
		if wall, hasWall, errMsg := inspectRouterScreen(indentedBoxedQuote, nil); hasWall || errMsg != "" {
			t.Fatalf("inspectRouterScreen(indented boxed quote) false-positived: wall=%+v hasWall=%v err=%q", wall, hasWall, errMsg)
		}

		indentedUnboxedQuote := promptPrefix +
			"⏺ Audited Verification Required modal:\n" +
			"  Verification Required\n" +
			"  Verify your account to continue using Antigravity.\n" +
			"  https://accounts.google.com/signin/continue?sarp=1"
		if wall, hasWall, errMsg := inspectRouterScreen(indentedUnboxedQuote, nil); hasWall || errMsg != "" {
			t.Fatalf("inspectRouterScreen(indented unboxed quote) false-positived: wall=%+v hasWall=%v err=%q", wall, hasWall, errMsg)
		}
	})

	t.Run("router_mid_turn_verification_wall_e2e", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		mock := newCLIAuthMockHerdr()
		midTurnBoxed := strings.Join([]string{
			"[calico] 1 new event",
			"#t102 · chat:main · chat · 17:00",
			"  check build status",
			"Use `calico reply` only when the human needs a response.",
			"⏺ Checking workspace status.",
			"  Inspecting open tasks.",
			"╭────────────────────────────────────────────────────────╮",
			"│ ⚠ Verification Required                                │",
			"│ Verify your account to continue using Antigravity.     │",
			"│ Open in browser:                                       │",
			"│ https://accounts.google.com/signin/continue?sarp=1     │",
			"╰────────────────────────────────────────────────────────╯",
		}, "\n")
		mock.panes["ws1:p1"] = &workerErrMockPane{
			name:   routerName,
			paneID: "ws1:p1",
			wsID:   "ws1",
			kind:   "agy",
			status: "blocked",
			screen: midTurnBoxed,
		}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		now := time.Now()
		sp.nowFn = func() time.Time { return now }

		// First tick arms confirmation; second tick confirms and holds the router.
		sp.tick(ctx)
		sp.mu.Lock()
		rErr1 := sp.routerErr
		sp.mu.Unlock()
		if rErr1 != nil {
			t.Fatalf("first tick must arm re-scan confirmation, got routerErr=%+v", rErr1)
		}

		now = now.Add(3 * time.Second)
		sp.tick(ctx)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "auth" || rErr.Reason != "not_signed_in" || rErr.Kind != "antigravity" || rErr.LoginCmd != "agy" {
			t.Fatalf("routerErr = %+v, want code=auth reason=not_signed_in kind=antigravity login_cmd=agy", rErr)
		}
		mock.mu.Lock()
		live := len(mock.panes)
		keys := append([]string(nil), mock.sentKeys...)
		mock.mu.Unlock()
		if live != 1 || len(keys) != 0 { // held, for me to verify there
			t.Fatalf("expected verification-walled router held without keys: live=%d keys=%v", live, keys)
		}
	})

	t.Run("worker_confirm_and_fail_pipeline", func(t *testing.T) {
		t.Parallel()
		mock := newCLIAuthMockHerdr()
		screen := "⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1"
		mock.panes["ws-verify:p1"] = &workerErrMockPane{name: "wk-agy-verify", paneID: "ws-verify:p1", wsID: "ws-verify", kind: "antigravity", status: "blocked", screen: screen}
		_, sp := newCLIAuthTestSuper(t, mock, "antigravity")
		t0 := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
		now := t0
		sp.nowFn = func() time.Time { return now }
		w := &Worker{Name: "wk-agy-verify", Kind: "antigravity", Thread: mainThread, PaneID: "ws-verify:p1", WorkspaceID: "ws-verify", Status: "working", CreatedAt: t0.Add(-5 * time.Minute)}
		sp.mu.Lock()
		sp.st.Workers[w.Name] = w
		obs := sp.observeWorkerLocked(w)
		sp.mu.Unlock()

		if matched, confirmed := sp.handleWorkerScreenAuthWall(obs, w.PaneID, screen, now); !matched || confirmed {
			t.Fatalf("first tick = (%v, %v), want (true, false)", matched, confirmed)
		}
		now = t0.Add(defaultAuthWallConfirmDelay + 200*time.Millisecond)
		if matched, confirmed := sp.handleWorkerScreenAuthWall(obs, w.PaneID, screen, now); !matched || !confirmed {
			t.Fatalf("second tick = (%v, %v), want (true, true)", matched, confirmed)
		}
		sp.mu.Lock()
		status := sp.st.Workers[w.Name].Status
		sp.mu.Unlock()
		if status != "error" || len(mock.closedWS) != 1 || mock.closedWS[0] != "ws-verify" {
			t.Fatalf("status=%q closedWS=%v, want error + [ws-verify]", status, mock.closedWS)
		}
	})
}
