package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const claudeSecurityNotesRealScreen = "" +
	"  ▐▛███▜▌   Welcome to Claude Code v2.1\n" +
	" ▝▜█████▛▘\n" +
	"   ▘▘ ▝▝\n" +
	"\n" +
	"  Security notes:\n" +
	"\n" +
	"  1. Claude can make mistakes. You should always review Claude's responses,\n" +
	"     especially when running code.\n" +
	"\n" +
	"  2. Due to prompt injection risks, only use it with code you trust.\n" +
	"\n" +
	"  Press Enter to continue\n"

func TestClaudeSecurityNotesParseAndScreenAsks(t *testing.T) {
	t.Parallel()

	if !screenAsks(claudeSecurityNotesRealScreen) {
		t.Fatal("screenAsks must return true for Claude Security notes screen so super_loop never swallows the first prompt")
	}
	if !isClaudeSecurityNotesScreen(claudeSecurityNotesRealScreen) {
		t.Fatal("isClaudeSecurityNotesScreen must match real Claude Security notes layout")
	}
	a := parseApproval(claudeSecurityNotesRealScreen)
	if len(a.Choices) != 1 {
		t.Fatalf("expected single Continue (Enter) choice, got %d choices: %+v", len(a.Choices), a.Choices)
	}
	c := a.Choices[0]
	if c.Label != "Continue (Enter)" || c.Text != "" || !c.Current || strings.Join(c.Keys, ",") != "enter" {
		t.Fatalf("unexpected single continue choice: %+v", c)
	}
	if !strings.Contains(a.Question, "Security notes:") || !strings.Contains(a.Question, "1. Claude can make mistakes.") || !strings.Contains(a.Question, "2. Due to prompt injection risks") {
		t.Fatalf("Question should preserve Security notes prose, got: %q", a.Question)
	}
	for _, art := range []string{"▝▜█████▛▘", "▘▘ ▝▝"} {
		if strings.Contains(a.Question, art) {
			t.Fatalf("Question should strip pure ASCII block-art line %q, got: %q", art, a.Question)
		}
	}

	// Pure Press Enter to proceed without any numbered notes also yields one Enter choice.
	enterOnlyNoNumbers := "  ▐▛███▜▌\n ▝▜█████▛▘\n\n  Workspace setup complete.\n\n  Press Enter to proceed\n"
	if !screenAsks(enterOnlyNoNumbers) {
		t.Fatal("screenAsks should allow pure Press Enter to proceed prompt")
	}
	a2 := parseApproval(enterOnlyNoNumbers)
	if len(a2.Choices) != 1 || strings.Join(a2.Choices[0].Keys, ",") != "enter" || strings.Contains(a2.Question, "▐▛███▜▌") {
		t.Fatalf("unexpected enter-only approval: %+v", a2)
	}

	// Stale Security notes scrolled above an idle prompt must NOT trigger.
	scrolledAboveIdle := claudeSecurityNotesRealScreen + "\n❯ \n  ? for shortcuts\n"
	if screenAsks(scrolledAboveIdle) {
		t.Fatal("Security notes above an idle prompt must not match screenAsks")
	}
	if isClaudeSecurityNotesScreen(scrolledAboveIdle) {
		t.Fatal("Security notes above an idle prompt must not match isClaudeSecurityNotesScreen")
	}

	// Subsequent real folder-trust dialog (even with Security notes still in scrollback above)
	// must parse as the 2-option cursor trust menu and NEVER match isClaudeSecurityNotesScreen.
	withFolderTrustBelow := claudeSecurityNotesRealScreen + "\n" +
		"────────────────────────────────────────\n" +
		" Quick safety check: Is this a project you created or one you trust?\n" +
		" /tmp/other-project\n" +
		" ❯ 1. Yes, I trust this folder\n" +
		"   2. No, exit\n" +
		" Enter to confirm · Esc to cancel\n"
	if isClaudeSecurityNotesScreen(withFolderTrustBelow) {
		t.Fatal("isClaudeSecurityNotesScreen must NOT match when a folder-trust menu appears below")
	}
	trustA := parseApproval(withFolderTrustBelow)
	if len(trustA.Choices) != 2 || !strings.Contains(trustA.Choices[0].Label, "Yes, I trust this folder") {
		t.Fatalf("folder-trust menu below should keep its 2 choices, got: %+v", trustA.Choices)
	}

	// ACP/Bridge cursorless numbered menu with confirm/cancel/number hint must keep digit choices.
	acpMenu := "────────────────────────────────────────\nAgent requests permission:\n  go test ./...\n\n1. Allow once\n2. Reject\nEnter number (1-2) to confirm · Esc to cancel\n"
	if !screenAsks(acpMenu) {
		t.Fatal("ACP cursorless numbered menu must stay detected by screenAsks")
	}
	acpA := parseApproval(acpMenu)
	if len(acpA.Choices) != 2 || acpA.Choices[0].Text != "1" || acpA.Choices[1].Text != "2" || len(acpA.Choices[0].Keys) != 0 {
		t.Fatalf("ACP cursorless numbered menu was corrupted: %+v", acpA.Choices)
	}
}

type sendKeysCaptureHerdr struct {
	mu       sync.Mutex
	screens  map[string]string
	sentKeys []struct {
		pane string
		keys []string
	}
}

func (m *sendKeysCaptureHerdr) conn() *herdrConn {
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
				m.mu.Lock()
				var res any = map[string]any{"ok": true}
				switch req.Method {
				case "pane.read":
					pid, _ := req.Params["pane_id"].(string)
					res = map[string]any{"read": map[string]any{"text": m.screens[pid], "revision": 1}}
				case "pane.send_keys":
					pid, _ := req.Params["pane_id"].(string)
					var ks []string
					if raw, ok := req.Params["keys"].([]any); ok {
						for _, item := range raw {
							if s, ok := item.(string); ok {
								ks = append(ks, s)
							}
						}
					}
					m.sentKeys = append(m.sentKeys, struct {
						pane string
						keys []string
					}{pane: pid, keys: ks})
				}
				m.mu.Unlock()
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
}

func TestClaudeSecurityNotesAnswerTrustAutoEnter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	workDir := filepath.Join(home, "repo")
	screenWithDirInBanner := "  ▐▛███▜▌   Welcome to Claude Code · " + workDir + "\n" + claudeSecurityNotesRealScreen
	mock := &sendKeysCaptureHerdr{
		screens: map[string]string{
			"w1:router": claudeSecurityNotesRealScreen,
			"w2:worker": screenWithDirInBanner,
			"w3:setup":  "  Terminal setup\n  ❯ 1. Use recommended settings\n    2. Skip\n  Enter to confirm · Esc to cancel\n",
		},
	}
	h := newHerdr(filepath.Join(home, "unused.sock"), "test-host", home)
	h.local.conn = mock.conn()
	s := &Server{herdr: h, home: home}
	st := defaultState(home)
	st.Settings.AskPermissions = true
	sp := &Super{
		s:    s,
		db:   db,
		dir:  home,
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastTrust: map[string]time.Time{},
		},
	}

	// 1. Router (via trustOwnDir) auto-presses Enter even when AskPermissions == true,
	//    and honors the 5s lastTrust[pane] throttle on immediate re-check.
	sp.trustOwnDir(ctx, "w1:router")
	sp.trustOwnDir(ctx, "w1:router")
	mock.mu.Lock()
	if len(mock.sentKeys) != 1 || mock.sentKeys[0].pane != "w1:router" || strings.Join(mock.sentKeys[0].keys, ",") != "enter" {
		t.Fatalf("router trustOwnDir sentKeys = %+v, want 1x enter on w1:router", mock.sentKeys)
	}
	mock.mu.Unlock()

	// 2. Non-bypass worker (AskPermissions == true) does NOT auto-dismiss Security notes.
	if sp.answerTrust(ctx, "w2:worker", workDir) {
		t.Fatal("non-bypass worker should not auto-dismiss Security notes when AskPermissions == true")
	}

	// 3. Bypass worker (AskPermissions == false) auto-presses Enter even when dir appears
	//    in the welcome banner above "only use it with code you trust".
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	delete(sp.lastTrust, "w2:worker")
	sp.mu.Unlock()
	if !sp.answerTrust(ctx, "w2:worker", workDir) {
		t.Fatal("bypass worker should auto-press Enter on Claude Security notes screen")
	}
	mock.mu.Lock()
	if len(mock.sentKeys) != 2 || mock.sentKeys[1].pane != "w2:worker" || strings.Join(mock.sentKeys[1].keys, ",") != "enter" {
		t.Fatalf("bypass worker sentKeys = %+v, want enter on w2:worker", mock.sentKeys)
	}
	mock.mu.Unlock()

	// 4. Subsequent unrelated terminal setup dialog is never touched by answerTrust.
	if sp.answerTrust(ctx, "w3:setup", workDir) {
		t.Fatal("answerTrust must not touch unrelated terminal setup dialog")
	}
}

func TestReadDialogFiltersBlockArtLogoJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webBundle = require("./scripts/web-bundle.cjs");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webAppSrc = webBundle.readWebAppJS();

{
  const label = "web/app.js", appSrc = webAppSrc;
  const ctx = vm.createContext({
    console, Map, Set, Array, Object, String, Number, Boolean, RegExp, JSON, Math,
    navigator: { language: "zh-CN" },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  });
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.runInContext(i18nSrc, ctx);

  // Extract readDialog + its helper regexes/function cleanly.
  const start = appSrc.indexOf("const CJK =");
  const end = appSrc.indexOf("// Under the router's dialog, where the Hub says", start);
  assert.ok(start > 0 && end > start, label + ": readDialog slice located");
  const slice = appSrc.slice(start, end) + "\nwindow.__readDialog = readDialog;";
  ctx.tx = (k, fb) => fb;
  vm.runInContext(slice, ctx);

  // Column-0 ASCII block art + dot-matrix art above indented Security notes must not become title or turn prose into code blocks.
  const raw = [
    "▐▛███▜▌",
    "▝▜█████▛▘",
    "  ▘▘ ▝▝",
    "... * * * * ...",
    "",
    "  Security notes:",
    "",
    "  1. Claude can make mistakes.",
    "",
    "  2. Due to prompt injection risks, only use it with code you trust.",
  ].join("\n");
  const parsed = ctx.__readDialog(raw);
  assert.equal(/[▐▛█▜▌▝▘░▒▓▀▄]/.test(parsed.q), false, label + ": title must never contain block-art glyphs: " + parsed.q);
  assert.ok(parsed.q.includes("prompt injection") || parsed.q.includes("Security notes"), label + ": title uses real prose: " + parsed.q);
  assert.equal(parsed.blocks.some((b) => b.code), false, label + ": column-0 logo must not force indented prose into code blocks");
  assert.equal(parsed.blocks.some((b) => /[▐▛█▜▌▝▘░▒▓▀▄]|\* \* \* \*/.test(b.text)), false, label + ": block-art paragraphs must be stripped from blocks");

  // Pure block-art fallback uses generic continue prompt instead of art glyphs.
  const artOnly = ctx.__readDialog("▐▛███▜▌\n▝▜█████▛▘\n  ▘▘ ▝▝");
  assert.equal(/[▐▛█▜▌▝▘]/.test(artOnly.q), false, label + ": art-only fallback must not leak art glyphs");
}
console.log("READ_DIALOG_BLOCK_ART_OK");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("readDialog JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "READ_DIALOG_BLOCK_ART_OK") {
		t.Fatalf("missing marker:\n%s", string(out))
	}
}

func TestCodexRateLimitAndContextWindowErrors(t *testing.T) {
	t.Parallel()

	ctxWindowLine := `■ {"error":{"code":"InvalidParameter","message":"Your input exceeds the context window of this model. Please adjust your input and try again.","param":"","type":"BadRequest"}}`
	ctxWindowWrapped := "■ {\"error\":{\"code\":\"InvalidParameter\",\"message\":\"Your input exceeds the\n" +
		"context window of this model. Please adjust your input and try again.\",\"param\":\"\"\n" +
		",\"type\":\"BadRequest\"}}\n\n› Ask Codex to do anything\n\n  gpt-5.4 · 12% left · ~/repo\n"
	retry429Line := `■ exceeded retry limit, last status: 429 Too Many Requests`
	retry429Wrapped := "■ exceeded retry limit, last status:\n429 Too Many Requests\n\n› Ask Codex to do anything\n\n  gpt-5.4 · 80% left · ~/repo\n"

	// 1. Direct detection + classification (context window is permanent; 429 retry limit is rate-limit retryable).
	for _, tc := range []struct {
		name          string
		screen        string
		want          string
		wantRetryable bool
		wantRateLimit bool
	}{
		{"context window unwrapped", ctxWindowLine + "\n\n› Ask Codex to do anything\n", "exceeds the context window", false, false},
		{"context window wrapped", ctxWindowWrapped, "exceeds the context window", false, false},
		{"429 exceeded retry limit unwrapped", retry429Line + "\n\n› Ask Codex to do anything\n", "429 Too Many Requests", true, true},
		{"429 exceeded retry limit wrapped", retry429Wrapped, "429 Too Many Requests", true, true},
	} {
		t.Run("detect/"+tc.name, func(t *testing.T) {
			msg := agentStopLine(tc.screen, "")
			if msg == "" || !strings.Contains(msg, tc.want) {
				t.Fatalf("agentStopLine() = %q, want substring %q", msg, tc.want)
			}
			cls := classifyWorkerAPIError(msg)
			if cls.Message == "" || cls.Retryable != tc.wantRetryable || cls.RateLimit != tc.wantRateLimit {
				t.Fatalf("classifyWorkerAPIError(%q) = %+v, want retryable=%v rateLimit=%v", msg, cls, tc.wantRetryable, tc.wantRateLimit)
			}
		})
	}

	// 2. Codex rollout event_msg error parsing (both samples + ignores transient Reconnecting).
	rolloutMsgs := parse(t, "codex",
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"analyze dataset"}]}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"error","message":"Reconnecting... 1/5"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"error","message":"exceeded retry limit, last status: 429 Too Many Requests"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"error","message":"{\"error\":{\"code\":\"InvalidParameter\",\"message\":\"Your input exceeds the context window of this model. Please adjust your input and try again.\",\"param\":\"\",\"type\":\"BadRequest\"}}"}}`+"\n")
	if len(rolloutMsgs) != 3 {
		t.Fatalf("codex rollout error msgs = %d, want 3 (1 user + 2 fatal errors, ignoring Reconnecting): %+v", len(rolloutMsgs), rolloutMsgs)
	}
	if !strings.Contains(rolloutMsgs[1].Text, "429 Too Many Requests") || !strings.Contains(rolloutMsgs[2].Text, "InvalidParameter: Your input exceeds the context window") {
		t.Fatalf("unexpected codex rollout error texts: %q | %q", rolloutMsgs[1].Text, rolloutMsgs[2].Text)
	}
	if got := workerSummaryError(rolloutMsgs[2].Text); !strings.Contains(got, "exceeds the context window") {
		t.Fatalf("workerSummaryError on rollout context error = %q", got)
	}

	// 3. End-to-end Super.tick + /api/state + /api/super for BOTH real Codex error screens.
	for _, tc := range []struct {
		name       string
		initStatus string
		screen     string
		wantSubstr string
		wantStatus string
	}{
		{"working->done context window", "working", "• Checking tables\n" + ctxWindowLine + "\n\n› Ask Codex to do anything\n  gpt-5.4 · 5% left · ~/repo\n", "exceeds the context window", "error"},
		{"working->done 429 retry limit", "working", "• Running check\n" + retry429Line + "\n\n› Ask Codex to do anything\n  gpt-5.4 · 80% left · ~/repo\n", "429 Too Many Requests", "retrying"},
		{"idle->done fast 429 retry limit", "idle", retry429Line + "\n\n› Ask Codex to do anything\n", "429 Too Many Requests", "retrying"},
	} {
		t.Run("e2e/"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: "wk-codex-err", paneID: "w1:p1", wsID: "w1", kind: "codex", status: tc.initStatus, cwd: "/tmp", screen: "Working..."},
			})
			sp.st.Workers["wk-codex-err"] = &Worker{
				Name: "wk-codex-err", Kind: "codex", Cwd: "/tmp", Task: "audit pipeline",
				Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
				CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: tc.initStatus,
			}

			mock.setPane("wk-codex-err", "done", tc.screen)
			sp.tick(ctx)

			sp.mu.Lock()
			w := sp.st.Workers["wk-codex-err"]
			if w.Status != tc.wantStatus || !strings.Contains(w.LastError, tc.wantSubstr) {
				t.Fatalf("worker state = (status=%q last_error=%q), want %q containing %q", w.Status, w.LastError, tc.wantStatus, tc.wantSubstr)
			}
			if tc.wantStatus == "error" {
				if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "stopped on an error") || !strings.Contains(sp.st.Triggers[0].Text, tc.wantSubstr) {
					t.Fatalf("expected router error trigger containing %q, got %+v", tc.wantSubstr, sp.st.Triggers)
				}
			} else if len(sp.st.Triggers) != 0 {
				t.Fatalf("retrying 429 must not wake router before backoff retries exhaust, got %+v", sp.st.Triggers)
			}
			sp.mu.Unlock()

			st := s.state(ctx)
			if len(st.Agents) != 1 || st.Agents[0].Status != tc.wantStatus || !strings.Contains(st.Agents[0].LastError, tc.wantSubstr) {
				t.Fatalf("/api/state = %+v, want %q containing %q", st.Agents, tc.wantStatus, tc.wantSubstr)
			}
			sv := s.superState(ctx)
			if len(sv.Workers) != 1 || sv.Workers[0].Status != tc.wantStatus || !strings.Contains(sv.Workers[0].LastError, tc.wantSubstr) {
				t.Fatalf("/api/super = %+v, want %q containing %q", sv.Workers, tc.wantStatus, tc.wantSubstr)
			}
		})
	}

	// 4. Normal Codex completion (including prose mentioning context window / 429) must remain "done".
	t.Run("e2e/normal codex completion remains done", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-codex-ok", paneID: "w2:p1", wsID: "w2", kind: "codex", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.st.Workers["wk-codex-ok"] = &Worker{
			Name: "wk-codex-ok", Kind: "codex", Cwd: "/tmp", Task: "fix rate limit handling",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}
		mock.setPane("wk-codex-ok", "done", "• Added handling for 429 Too Many Requests and exceeds the context window errors; all tests pass.\n\n› Ask Codex to do anything\n  gpt-5.4 · 90% left · ~/repo\n")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-codex-ok"]
		if w.Status != "done" || w.LastError != "" {
			t.Fatalf("normal codex worker = (status=%q last_error=%q), want done/empty", w.Status, w.LastError)
		}
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "finished a turn") {
			t.Fatalf("expected normal turn-finished trigger, got %+v", sp.st.Triggers)
		}
		sp.mu.Unlock()

		st := s.state(ctx)
		if len(st.Agents) != 1 || st.Agents[0].Status != "done" {
			t.Fatalf("/api/state = %+v, want done", st.Agents)
		}
	})
}

func TestClaudeBackgroundShellKeepsWorkingStatus(t *testing.T) {
	t.Parallel()

	// 1. Unit checks for hasClaudeBackgroundShell & hasBackground.
	bgCases := []struct {
		name   string
		screen string
		want   bool
	}{
		{"1 shell still running", "❯ \n  1 shell still running\n", true},
		{"2 shells still running with bypass bar", "Done starting job.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n  2 shells still running\n", true},
		{"footer manage 1 shell", "────\n❯ \n────\n  ⏵⏵ bypass permissions on · 1 shell · ↓ to manage\n", true},
		{"footer manage 3 shells", "────\n❯ \n────\n  ⏵⏵ bypass permissions on · 3 shells · ↓ to manage\n", true},
		{"zero shells still running", "────\n❯ \n────\n  0 shells still running\n", false},
		{"prose mentioning 1 shell still running above footer", "● Fixed handling for 1 shell still running in status bar.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n", false},
		{"normal idle claude footer", "● All checks passed.\n────\n❯ \n────\n  ? for shortcuts\n", false},
		{"footer manage 1 monitor", "────\n❯ \n────\n  ⏵⏵ bypass permissions on · 1 monitor · ↓ to manage\n", true},
		{"done footer 1 monitor still running", "✻ Churned for 4s · done 5:41 PM · 1 monitor still running\n", true},
		{"2 monitors still running", "────\n❯ \n────\n  2 monitors still running\n", true},
		{"mixed counts still running", "❯ \n  1 shell, 1 monitor still running\n", true},
		{"mixed counts without a hint", "❯ \n  2 shells, 1 monitor\n", true},
		{"mixed counts with manage hint", "❯ \n  ⏵⏵ bypass permissions on · 2 shells, 1 monitor · ↓ to manage\n", true},
		{"one nonzero count", "❯ \n  0 shells, 1 monitor\n", true},
		{"zero mixed counts", "❯ \n  0 shells, 0 monitors still running\n", false},
		{"quoted mixed counts above footer", "● The footer used to say 2 shells, 1 monitor.\n❯ \n  ? for shortcuts", false},
		{"bare counts in scrollback", "2 shells, 1 monitor\n❯ ", false},
		{"zero monitors still running", "────\n❯ \n────\n  0 monitors still running\n", false},
		{"zero monitors manage footer", "────\n❯ \n────\n  ⏵⏵ bypass permissions on · 0 monitors · ↓ to manage\n", false},
		{"prose mentioning 1 monitor still running above footer", "● Fixed handling for 1 monitor still running in status bar.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n", false},
	}
	for _, tc := range bgCases {
		t.Run("detect/"+tc.name, func(t *testing.T) {
			if got := hasClaudeBackgroundShell(tc.screen); got != tc.want {
				t.Fatalf("hasClaudeBackgroundShell() = %v, want %v\nscreen:\n%s", got, tc.want, tc.screen)
			}
			if tc.want && !hasBackground(tc.screen) {
				t.Fatalf("hasBackground() = false, want true for %q", tc.name)
			}
		})
	}

	// 2. End-to-end Herdr.fixStatus + Super.tick + /api/state: Claude with background shell
	//    stays "working" (never "done" / never idle), then transitions to "done" once cleared.
	for _, tc := range []struct {
		name      string
		rawStatus string
		screen    string
	}{
		{"done + 1 shell still running", "done", "● Monitoring job.\n────\n❯ \n────\n  1 shell still running\n"},
		{"idle + 2 shells still running", "idle", "● Monitoring 2 jobs.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on\n  2 shells still running\n"},
		{"done + footer 1 shell manage", "done", "● Watching task.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on · 1 shell · ↓ to manage\n"},
		{"done + footer 1 monitor manage", "done", "● Watching task.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on · 1 monitor · ↓ to manage\n"},
		{"done + 1 monitor still running", "done", "✻ Churned for 4s · done 5:41 PM · 1 monitor still running\n"},
		{"idle + mixed counts", "idle", "❯ \n  2 shells, 1 monitor\n"},
	} {
		t.Run("e2e/"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: "wk-claude-bg", paneID: "w1:p1", wsID: "w1", kind: "claude", status: tc.rawStatus, cwd: "/tmp", screen: tc.screen},
			})
			sp.st.Workers["wk-claude-bg"] = &Worker{
				Name: "wk-claude-bg", Kind: "claude", Cwd: "/tmp", Task: "monitor batch job",
				Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
				CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
			}

			sp.tick(ctx)
			sp.mu.Lock()
			w := sp.st.Workers["wk-claude-bg"]
			if w.Status != "working" || w.IdleSince != nil {
				t.Fatalf("worker with active bg shell = (status=%q idle=%v), want working/nil", w.Status, w.IdleSince)
			}
			if len(sp.st.Triggers) != 0 {
				t.Fatalf("expected 0 premature triggers while bg shell runs, got %+v", sp.st.Triggers)
			}
			sp.mu.Unlock()

			st := s.state(ctx)
			if len(st.Agents) != 1 || st.Agents[0].Status != "working" {
				t.Fatalf("/api/state = %+v, want status=working", st.Agents)
			}

			// Once the background shell exits and the footer clears, status settles cleanly to done.
			s.herdr.mu.Lock()
			delete(s.herdr.asks, "w1:p1")
			s.herdr.mu.Unlock()
			mock.setPane("wk-claude-bg", "done", "● Batch job completed.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n")
			sp.tick(ctx)

			sp.mu.Lock()
			if w.Status != "done" || w.IdleSince == nil {
				t.Fatalf("after bg shell clears = (status=%q idle=%v), want done/non-nil", w.Status, w.IdleSince)
			}
			if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "finished a turn") {
				t.Fatalf("expected 1 turn-finished trigger after bg shell clears, got %+v", sp.st.Triggers)
			}
			sp.mu.Unlock()
		})
	}

	// 3. Control: normal completed Claude worker (no background shell) remains "done".
	t.Run("e2e/normal completed claude stays done", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s, sp, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-claude-done", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "done", cwd: "/tmp", screen: "● All done.\n────\n❯ \n────\n  ? for shortcuts\n"},
		})
		sp.st.Workers["wk-claude-done"] = &Worker{
			Name: "wk-claude-done", Kind: "claude", Cwd: "/tmp", Task: "quick check",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-claude-done"]
		if w.Status != "done" || w.IdleSince == nil {
			t.Fatalf("normal completed claude worker = (status=%q idle=%v), want done/non-nil", w.Status, w.IdleSince)
		}
		sp.mu.Unlock()

		st := s.state(ctx)
		if len(st.Agents) != 1 || st.Agents[0].Status != "done" {
			t.Fatalf("/api/state = %+v, want done", st.Agents)
		}
	})

	// 4. A personal session finished its reply: it reads "done" while a live
	//    monitor only sets the background flag, without holding the state
	//    stream on its screen (no full polling).
	for _, tc := range []struct {
		name, screen string
		bg           bool
	}{
		{"done + 1 monitor still running", "✻ Churned for 4s · done 5:41 PM · 1 monitor still running\n", true},
		{"done + footer 1 monitor manage", "● Watching task.\n────\n❯ \n────\n  ⏵⏵ bypass permissions on · 1 monitor · ↓ to manage\n", true},
		{"done + 0 monitors still running", "✻ Churned for 4s · done 5:41 PM · 0 monitors still running\n", false},
	} {
		t.Run("state/"+tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, _, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: "adopted-monitor", paneID: "wmon:p1", wsID: "wmon", kind: "claude", status: "done", cwd: "/tmp", screen: tc.screen},
			})
			s.state(ctx) // starts the background probe off the state path
			waitUntil(t, 3*time.Second, "background probe", func() bool {
				s.herdr.mu.RLock()
				defer s.herdr.mu.RUnlock()
				_, probed := s.herdr.asks["wmon:p1"]
				return probed && !s.herdr.probing["wmon:p1"]
			})
			st := s.state(ctx)
			if len(st.Agents) != 1 || st.Agents[0].Status != "done" || st.Agents[0].Background != tc.bg {
				t.Fatalf("/api/state = %+v, want status=done background=%v", st.Agents, tc.bg)
			}
			if s.herdr.screenHeld([]Pane{{ID: "wmon:p1"}}) {
				t.Fatal("background work alone must not hold the state stream on the screen")
			}
		})
	}
}

func TestIPadMainChatUpwardScrollNoFlickerJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webBundle = require("./scripts/web-bundle.cjs");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webAppSrc = webBundle.readWebAppJS();
const webCSS = webBundle.readWebAppCSS();

// CSS contracts: preserve .is-earlier-entering, keep bounded #super-thread free of
// content-visibility: auto (zero intrinsic-size collapse), and keep #td-list WebKit-excluded.
{
  const label = "web/app.css", css = webCSS;
  assert.ok(css.includes("#super-thread > .is-earlier-entering"), label + ": preserves #super-thread > .is-earlier-entering rule");
  assert.ok(
    !/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(css)
      && css.includes("#super-thread > .say, #super-thread > .mine, #super-thread > .event { contain: layout style; }")
      && css.includes("#super-thread > .is-layout-parked"),
    label + ": bounded #super-thread must not use content-visibility: auto while preserving contain: layout style and .is-layout-parked",
  );
  assert.ok(
    css.includes("@supports (content-visibility: auto) and (not (-webkit-touch-callout: none)) and (not (hanging-punctuation: first)) {\n  #td-list > .td-node:nth-last-child(n+31),")
      && css.includes("@supports (content-visibility: auto) and (not (-webkit-touch-callout: none)) and (not (hanging-punctuation: first)) {\n    #td-list > .td-node:nth-last-child(n+6) {"),
    label + ": #td-list content-visibility: auto must exclude Safari/WebKit in both desktop and mobile rules",
  );
}

(async () => {
{
  const label = "web/app.js", appSrc = webAppSrc;
  // Static contract guards
  assert.equal(appSrc.includes("now - lastMidAnchorAt >= 48"), false, label + ": 48ms sync captureCalicoAnchor inside scroll handler must be removed");
  assert.ok(appSrc.includes("Math.abs(curTop - calicoProgScrollExpect.top) > 16"), label + ": non-bottom programmatic scroll escape (>16px) present");
  assert.ok(appSrc.includes("if (curTop >= 0 && ("), label + ": programmatic scroll escape must require curTop >= 0 to ignore top rubber-band");
  assert.equal(appSrc.includes("liveScroller.scrollTop > 40"), false, label + ": loadOlder must not have scrollTop > 40 momentum bypass loophole");
  assert.equal(appSrc.includes("sc.scrollTop <= 40) flushPendingOlderBatch"), false, label + ": maybePrefetchOlder must not force-flush pendingOlderCommit at scrollTop <= 40");
  assert.equal(appSrc.includes("(!calicoScrolling || (sc && sc.scrollTop <= 40))"), false, label + ": touchend must not force-flush pendingOlderCommit during momentum at scrollTop <= 40");
  assert.ok(appSrc.includes("const earlierPrepend = added && !bgFetch && !!hadRow;"), label + ": silent prefetch disables earlierPrepend flash");
  assert.ok(appSrc.includes("if (calicoScrolling || calicoTouchActive) {\n        scheduleSuperWorkingRotate(320);"), label + ": working rotate defers while scrolling/touching");

  let fakeNow = 20000;
  let timerSeq = 1;
  const timers = new Map();
  let rafSeq = 1;
  const rafs = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, due: fakeNow + (Number(ms) || 0), cancelled: false });
    return id;
  };
  const fakeClearTimeout = (id) => {
    const t = timers.get(id);
    if (t) { t.cancelled = true; timers.delete(id); }
  };
  const fakeRAF = (fn) => { const id = rafSeq++; rafs.set(id, fn); return id; };
  const fakeCancelRAF = (id) => rafs.delete(id);
  const flushRAF = (dt = 16) => {
    fakeNow += dt;
    const batch = [...rafs.entries()];
    rafs.clear();
    for (const [, fn] of batch) fn(fakeNow);
  };
  const advanceTimers = (delta) => {
    const target = fakeNow + delta;
    while (true) {
      const next = [...timers.values()].filter((t) => !t.cancelled && t.due <= target).sort((a, b) => a.due - b.due)[0];
      if (!next) break;
      next.cancelled = true;
      timers.delete(next.id);
      fakeNow = Math.max(fakeNow, next.due);
      next.fn();
    }
    fakeNow = target;
  };

  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map(), listeners = new Map(), props = new Map();
    let _scrollTop = 0;
    const el = {
      id, tagName: tag.toUpperCase(), nodeType: 1, hidden: false, disabled: false, readOnly: false,
      value: "", _className: "", textContent: "", _innerHTML: "", dataset: {}, children: [],
      scrollHeight: 6000, clientHeight: 800, clientWidth: 1000, offsetHeight: 6000, offsetParent: {}, isConnected: true,
      _scrollTopWrites: 0,
      get scrollTop() { return _scrollTop; },
      set scrollTop(v) { el._scrollTopWrites++; _scrollTop = v; },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); },
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      style: {
        height: "", width: "", transform: "", transition: "", opacity: "",
        setProperty(k, v) { props.set(k, String(v)); },
        removeProperty(k) { props.delete(k); },
        getPropertyValue(k) { return props.has(k) ? props.get(k) : ""; },
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(c) { if (c) { c.parentNode = el; c.parentElement = el; el.children.push(c); } return c; },
      insertBefore(c, ref) {
        if (!c) return c;
        c.parentNode = el; c.parentElement = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, c); else el.children.push(c);
        return c;
      },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) { const e = { type: t, target: el, ...ev }; for (const fn of listeners.get(t) || []) fn(e); },
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el || el.children.includes(x); },
      querySelector(sel) { return sel && sel.startsWith("#") ? getEl(sel) : null; },
      querySelectorAll() { return []; },
      getBoundingClientRect: () => ({ top: 60, bottom: 860, left: 0, right: 1000, width: 1000, height: 800 }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel.replace(/^[#.]/, ""), "DIV"));
    return els.get(sel);
  };
  const scroller = makeEl("calico-scroller", "DIV");
  const superThread = getEl("#super-thread");
  scroller.appendChild(superThread);
  getEl("#v-calico").appendChild(scroller);
  const msgAnchor = makeEl("msg-10", "DIV");
  msgAnchor.className = "msg calico";
  msgAnchor.dataset = { id: "e10" };
  msgAnchor.matches = (s) => s.includes(".msg[data-id]");
  msgAnchor.closest = (s) => (s.includes(".msg[data-id]") ? msgAnchor : null);
  let anchorDocY = 1200;
  msgAnchor.getBoundingClientRect = () => ({ top: 60 + (anchorDocY - scroller.scrollTop), bottom: 120 + (anchorDocY - scroller.scrollTop), left: 0, right: 800, width: 800, height: 60 });
  superThread.appendChild(msgAnchor);
  superThread.querySelector = (s) => (s.includes("e10") ? msgAnchor : null);

  let efpCalls = 0;
  let earlierFetchCalls = 0;
  let earlierResolve = null;
  let renderSuperCalls = [];

  const sandbox = {
    console,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: fakeRAF,
    cancelAnimationFrame: fakeCancelRAF,
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: { language: "zh-CN", platform: "iPad", userAgent: "iPad", maxTouchPoints: 5, clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    innerWidth: 1194, innerHeight: 834, scrollY: 0, scrollX: 0, scrollTo() {},
    visualViewport: { width: 1194, height: 834, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    fetch: async (url) => {
      if (String(url).includes("/api/super/earlier")) {
        earlierFetchCalls++;
        const data = await new Promise((res) => { earlierResolve = res; });
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => data, text: async () => JSON.stringify(data) };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
    },
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      hidden: false, title: "Calico", activeElement: null,
      head: makeEl("head", "HEAD"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      elementsFromPoint: () => { efpCalls++; return [msgAnchor]; },
      addEventListener() {}, removeEventListener() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    onscrollend: null,
  };
  sandbox.window = sandbox; sandbox.self = sandbox; sandbox.globalThis = sandbox;
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);

  const marker = "boot();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": boot() marker found");
  let onEarlierRender = null;
  const patched = appSrc.slice(0, idx) +
    "const __origRenderSuper = renderSuper;\n" +
    "renderSuper = function(opts) { renderSuperCalls.push(opts || {}); if (opts && Object.prototype.hasOwnProperty.call(opts, 'earlierPrepend') && typeof __onEarlierRender === 'function') __onEarlierRender(opts); return __origRenderSuper.apply(this, arguments); };\n" +
    "window.__FIX5 = {\n" +
    "  setViewCalico: () => {\n" +
    "    view = 'calico';\n" +
    "    sup = { router: { status: 'working', alive: true, turn_kind: 'chat', replied: false }, entries: [{ id: 'e10', role: 'calico', text: 'msg 10' }, { id: 'e11', role: 'user', text: 'msg 11' }], workers: [], pending: [], pinned: [], earlier: true };\n" +
    "    olderMore = true;\n" +
    "  },\n" +
    "  loadOlder: (...a) => loadOlder(...a),\n" +
    "  showOlderRowIfAtTop: (...a) => showOlderRowIfAtTop(...a),\n" +
    "  consumeProg: () => consumeCalicoProgrammaticScroll(__testScroller),\n" +
    "  markNonBottomProg: (top) => { __testScroller.scrollTop = top; markProgrammaticScroll(120); noteCalicoProgScrollPos(__testScroller, false); },\n" +
    "  withAnchor: (fn) => withCalicoStreamScrollAnchor(__testSuperThread, fn),\n" +
    "  scheduleLiveSuper: () => scheduleLiveUpdates(LIVE_SUPER),\n" +
    "  startWorkingRotate: () => { superBusyShown = { text: 'thinking', cls: 'working-row say working', rotating: true, phase: 'working' }; superWorkingTurnActive = true; scheduleSuperWorkingRotate(); },\n" +
    "  endScroll: () => endCalicoUserScroll(false),\n" +
    "  setOlderMore: (v) => { olderMore = !!v; },\n" +
    "  getState: () => ({ touch: calicoTouchActive, momentum: calicoTouchMomentum, scrolling: calicoScrolling, pendingOlder: !!pendingOlderCommit, olderLen: older.length, olderShowRow, deferredScrollMask, progUntil: programmaticScrollUntil, chainLatch: olderCommitChainLatch }),\n" +
    "};\n" +
    appSrc.slice(idx + marker.length);
  sandbox.renderSuperCalls = renderSuperCalls;
  sandbox.__onEarlierRender = (opts) => { if (onEarlierRender) onEarlierRender(opts); };
  sandbox.__testScroller = scroller;
  sandbox.__testSuperThread = superThread;
  vm.runInContext(patched, ctx);

  const F = sandbox.__FIX5;
  F.setViewCalico();

  // 1) Non-bottom programmatic scroll escape (>16px upward user drag)
  F.markNonBottomProg(2000);
  scroller.scrollTop = 1970; // moved 30px > 16px
  assert.equal(F.consumeProg(), false, label + ": non-bottom >16px user scroll escapes programmatic scroll guard");
  assert.equal(F.getState().progUntil, 0, label + ": programmaticScrollUntil reset to 0 on non-bottom escape");

  // 2) Scroll handler does NOT run 48ms synchronous captureCalicoAnchor (0 elementsFromPoint during scroll events!)
  scroller.scrollTop = 1500;
  efpCalls = 0;
  for (let i = 0; i < 6; i++) {
    fakeNow += 60;
    scroller.scrollTop -= 50;
    scroller.dispatch("scroll");
  }
  assert.equal(efpCalls, 0, label + ": scroll handler must perform 0 synchronous elementsFromPoint layout reads");
  // After 60ms settle debounce, anchor IS sampled once.
  advanceTimers(70);
  assert.ok(efpCalls >= 1, label + ": debounced anchor capture runs after scroll settles");

  // 3) Active touch drag defers loadOlder DOM prepend, blocks showOlderRowIfAtTop, blocks LIVE_SUPER cap flush,
  //    defers working quip rotate, and suppresses withCalicoStreamScrollAnchor scrollTop writes!
  F.endScroll();
  scroller.scrollTop = 300;
  scroller.dispatch("touchstart", { touches: [{ clientY: 500 }] });
  scroller.dispatch("scroll");
  assert.equal(F.getState().touch, true, label + ": calicoTouchActive=true on touchstart");
  assert.equal(F.getState().momentum, true, label + ": calicoTouchMomentum=true on touchstart");

  // withCalicoStreamScrollAnchor must NOT force-write scrollTop during touch/scroll
  const writesBefore = scroller._scrollTopWrites;
  let mutated = false;
  F.withAnchor(() => { mutated = true; anchorDocY += 200; scroller.scrollHeight += 200; });
  assert.equal(mutated, true, label + ": mutateFn still executes during touch");
  assert.equal(scroller._scrollTopWrites, writesBefore, label + ": withCalicoStreamScrollAnchor must not write scrollTop while touching/scrolling");

  // calicoScrollCapTimer (600ms) must NOT force-flush LIVE_SUPER while finger is down
  renderSuperCalls.length = 0;
  F.scheduleLiveSuper();
  advanceTimers(650);
  assert.equal(renderSuperCalls.length, 0, label + ": calicoScrollCapTimer must not force-flush LIVE_SUPER while calicoTouchActive");

  // scheduleSuperWorkingRotate must NOT renderSuper while finger is down / scrolling
  F.startWorkingRotate();
  advanceTimers(3600);
  assert.equal(renderSuperCalls.length, 0, label + ": scheduleSuperWorkingRotate must defer while touching/scrolling");

  // loadOlder() during touch drag: network starts immediately, showOlderRowIfAtTop suppressed, DOM commit deferred!
  const pOlder = F.loadOlder(true);
  advanceTimers(200);
  assert.equal(earlierFetchCalls, 1, label + ": network prefetch starts eagerly during touch");
  assert.equal(F.getState().olderShowRow, false, label + ": showOlderRowIfAtTop suppressed during calicoTouchActive");
  earlierResolve({ entries: [{ id: "e8", role: "user", text: "old 8" }, { id: "e9", role: "calico", text: "old 9" }], has_older: true });
  await pOlder;
  assert.equal(F.getState().pendingOlder, true, label + ": batch stashed in pendingOlderCommit while touching");
  assert.equal(F.getState().olderLen, 0, label + ": DOM/older not mutated while finger is down");

  // Finger lifts while still momentum-scrolling with scrollTop=200 (> 40): stays stashed until scrollTop<=40 or settle
  scroller.scrollTop = 200;
  scroller.dispatch("scroll");
  scroller.dispatch("touchend");
  assert.equal(F.getState().touch, false);
  assert.equal(F.getState().pendingOlder, true, label + ": batch remains stashed during momentum coasting at scrollTop=200 > 40");

  // Momentum settles (endCalicoUserScroll) -> commits deferred batch cleanly WITHOUT earlierPrepend flash!
  renderSuperCalls.length = 0;
  advanceTimers(200);
  assert.equal(F.getState().scrolling, false);
  assert.equal(F.getState().pendingOlder, false, label + ": pendingOlderCommit flushed on scroll settle");
  assert.equal(F.getState().olderLen, 2, label + ": deferred 2 older entries committed once settled");
  const commitCall = renderSuperCalls.find((o) => o && Object.prototype.hasOwnProperty.call(o, "earlierPrepend"));
  assert.ok(commitCall, label + ": renderSuper called for deferred older commit");
  assert.equal(commitCall.earlierPrepend, false, label + ": silent prefetch commit must set earlierPrepend=false (no white flash)");

  // After settle, deferred working quip rotation resumes within 320ms
  renderSuperCalls.length = 0;
  advanceTimers(350);
  assert.ok(renderSuperCalls.some((o) => o && o.wkRotate), label + ": working quip rotation resumes cleanly after scroll settles");

  // 4) Pause-at-top with visible loading row (hadRow=true) STILL plays earlierPrepend=true!
  scroller.scrollTop = 0;
  renderSuperCalls.length = 0;
  const pTop = F.loadOlder(true);
  advanceTimers(120); // triggers olderRowTimer -> showOlderRowIfAtTop -> olderShowRow=true
  assert.equal(F.getState().olderShowRow, true, label + ": stationary pause at scrollTop=0 shows loading row");
  earlierResolve({ entries: [{ id: "e6", role: "user", text: "old 6" }, { id: "e7", role: "calico", text: "old 7" }], has_older: false });
  await pTop;
  const topCommitCall = renderSuperCalls.find((o) => o && Object.prototype.hasOwnProperty.call(o, "earlierPrepend"));
  assert.ok(topCommitCall, label + ": pause-at-top commit triggers renderSuper");
  assert.equal(topCommitCall.earlierPrepend, true, label + ": pause-at-top with visible loading row keeps earlierPrepend=true");

  // 5) Negative top rubber-band (scrollTop = -60) must NOT break programmaticScrollUntil
  F.markNonBottomProg(2000);
  scroller.scrollTop = -60;
  assert.equal(F.consumeProg(), true, label + ": negative rubber-band scrollTop=-60 stays programmatic");
  assert.ok(F.getState().progUntil > fakeNow, label + ": programmaticScrollUntil preserved on negative rubber-band");
  advanceTimers(150);

  // 6) iPadOS 26 rubber-band overscroll (scrollTop = -60):
  //    - During momentum hitting scrollTop = 30 -> 0 -> -60, pendingOlderCommit stays deferred and 0 earlier-row inserted.
  //    - While scrollTop < 0, endCalicoUserScroll defers commit via ~80ms retry without mutating DOM.
  //    - Once rebounded to scrollTop = 0 and settled, commits ONCE with exact 0px anchor drift.
  //    - 1-frame rAF recheck heals compositor snap-back to scrollTop = 0 back to exact anchor.
  //    - System forcing scrollTop = 0 after commit with NO new user gesture must NOT self-excite a 2nd loadOlder().
  F.setOlderMore(true);
  F.endScroll();
  flushRAF();
  anchorDocY = 120;
  scroller.scrollHeight = 6000;
  scroller.scrollTop = 260;
  const olderBeforeRB = F.getState().olderLen;
  const fetchesBeforeRB = earlierFetchCalls;

  // Flick upward via touchstart -> scroll -> touchend, coasting into top rubber-band (-60)
  scroller.dispatch("touchstart", { touches: [{ clientY: 600 }] });
  scroller.scrollTop = 180;
  scroller.dispatch("scroll");
  flushRAF();
  assert.equal(earlierFetchCalls, fetchesBeforeRB + 1, label + ": upward touch flick prefetches 1 page");
  scroller.dispatch("touchend");

  // Coast through 30 -> 0 -> -60 while fetch is in flight; showOlderRowIfAtTop must stay blocked!
  scroller.scrollTop = 30;
  scroller.dispatch("scroll");
  flushRAF();
  scroller.scrollTop = -60;
  scroller.dispatch("scroll");
  flushRAF();
  advanceTimers(120); // olderRowTimer fires during rubber-band/momentum -> must NOT show loading row
  assert.equal(F.getState().olderShowRow, false, label + ": earlier-row suppressed during momentum & scrollTop=-60 rubber-band");

  // Fetch resolves while in rubber-band (scrollTop = -60) -> stashed in pendingOlderCommit, 0 DOM mutation!
  earlierResolve({ entries: [{ id: "e4", role: "user", text: "old 4" }, { id: "e5", role: "calico", text: "old 5" }], has_older: true });
  for (let k = 0; k < 8; k++) await Promise.resolve();
  assert.equal(F.getState().pendingOlder, true, label + ": batch stays deferred in pendingOlderCommit at scrollTop=-60");
  assert.equal(F.getState().olderLen, olderBeforeRB, label + ": older[] untouched while scrollTop=-60");

  // Even if touchend/scroll/scrollend/endCalicoUserScroll fire while scrollTop < 0, commit MUST stay deferred!
  scroller.dispatch("scroll");
  flushRAF();
  scroller.dispatch("scrollend");
  advanceTimers(200); // endCalicoUserScroll fires while still at scrollTop=-60 -> schedules 80ms retry
  assert.equal(F.getState().pendingOlder, true, label + ": endCalicoUserScroll defers commit while scrollTop=-60");
  assert.equal(F.getState().olderLen, olderBeforeRB, label + ": 0 rows inserted while still at scrollTop=-60");

  // Still rebounding at scrollTop=-20 after 85ms -> retry defers again, still 0 commit
  scroller.scrollTop = -20;
  advanceTimers(85);
  assert.equal(F.getState().pendingOlder, true, label + ": 80ms retry stays deferred while scrollTop=-20");
  assert.equal(F.getState().olderLen, olderBeforeRB, label + ": 0 rows inserted while scrollTop=-20");

  // Rubber-band finishes back to scrollTop = 0 and stops -> single commit with exact 0px anchor drift!
  scroller.scrollTop = 0;
  const anchorTopBeforeCommit = msgAnchor.getBoundingClientRect().top; // 60 + 120 = 180
  let earlierCommitCount = 0;
  onEarlierRender = () => {
    earlierCommitCount++;
    anchorDocY += 2400;
    scroller.scrollHeight += 2400;
  };
  advanceTimers(90);
  onEarlierRender = null;
  assert.equal(earlierCommitCount, 1, label + ": pendingOlderCommit commits exactly once after rebounding to 0");
  assert.equal(F.getState().pendingOlder, false, label + ": pendingOlderCommit cleared after commit");
  assert.equal(F.getState().olderLen, olderBeforeRB + 2, label + ": 2 older entries committed once settled at 0");
  assert.equal(scroller.scrollTop, 2400, label + ": scrollTop compensated exact +2400px prepended height");
  assert.equal(msgAnchor.getBoundingClientRect().top, anchorTopBeforeCommit, label + ": anchor offset drift is 0px after commit");
  assert.equal(F.getState().chainLatch, true, label + ": anti-chain cooldown latch armed after commit");

  // 7) 1-frame rAF recheck heals iOS compositor snapping scrollTop back to 0,
  //    AND forcing scrollTop = 0 without a new user gesture must NOT self-excite a 2nd loadOlder()!
  const fetchesAfterCommit = earlierFetchCalls;
  scroller.scrollTop = 0;
  scroller.dispatch("scroll");
  flushRAF();
  assert.equal(scroller.scrollTop, 2400, label + ": 1-frame rAF recheck restores scrollTop=2400 after compositor reset to 0");
  assert.equal(msgAnchor.getBoundingClientRect().top, anchorTopBeforeCommit, label + ": anchor drift remains 0px after rAF recheck");
  assert.equal(earlierFetchCalls, fetchesAfterCommit, label + ": no 2nd loadOlder during immediate compositor bounce");

  // Even after programmaticScrollUntil expires, if system slams scrollTop=0 with no new user gesture, still 0 self-excitation!
  advanceTimers(200);
  scroller.scrollTop = 0;
  scroller.dispatch("scroll");
  flushRAF();
  scroller.dispatch("scrollend");
  advanceTimers(120);
  assert.equal(earlierFetchCalls, fetchesAfterCommit, label + ": system resetting scrollTop=0 after commit must NOT self-excite 2nd loadOlder");

  // A genuine new user gesture (touchstart) unlocks the anti-chain latch and fetches normally!
  scroller.dispatch("touchstart", { touches: [{ clientY: 500 }] });
  assert.equal(F.getState().chainLatch, false, label + ": new user touchstart clears anti-chain latch");
  scroller.scrollTop = 100;
  scroller.dispatch("scroll");
  flushRAF();
  assert.equal(earlierFetchCalls, fetchesAfterCommit + 1, label + ": genuine new user gesture triggers next loadOlder cleanly");
  earlierResolve({ entries: [], has_older: false });
  for (let k = 0; k < 8; k++) await Promise.resolve();
  scroller.dispatch("touchend");
  F.endScroll();
}

console.log("IPAD_MAIN_CHAT_UPWARD_SCROLL_OK");
})().catch((e) => { console.error(e); process.exit(1); });
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("iPad main chat upward scroll test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "IPAD_MAIN_CHAT_UPWARD_SCROLL_OK") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
