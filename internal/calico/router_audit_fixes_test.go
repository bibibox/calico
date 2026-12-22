package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMainSubprocessHelper executes Main() inside an isolated child process so
// tests can verify real os.Exit codes and stderr/stdout without side effects.
func TestMainSubprocessHelper(t *testing.T) {
	if os.Getenv("CALICO_TEST_MAIN_SUBPROCESS") != "1" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = append([]string{"calico"}, os.Args[i+1:]...)
			break
		}
	}
	if len(args) == 0 {
		args = []string{"calico"}
	}
	os.Args = args
	Main("test-dev")
	os.Exit(0)
}

func runMainSubprocess(t *testing.T, calicoHome string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmdArgs := append([]string{"-test.run=^TestMainSubprocessHelper$", "--"}, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CALICO_") || strings.HasPrefix(kv, "HERDR_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"CALICO_TEST_MAIN_SUBPROCESS=1",
		"CALICO_HOME="+calicoHome,
		"HERDR_SOCKET_PATH="+filepath.Join(calicoHome, "herdr.sock"),
	)
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err == nil {
		return outBuf.String(), errBuf.String(), 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return outBuf.String(), errBuf.String(), exitErr.ExitCode()
	}
	t.Fatalf("runMainSubprocess(%v) unexpected error: %v (stdout=%q stderr=%q)", args, err, outBuf.String(), errBuf.String())
	return "", "", -1
}

func TestMainDispatchRejectsUnknownSubcommandAndPreservesValidCommands(t *testing.T) {
	t.Parallel()

	// 1. Pure classifier unit matrix.
	cases := []struct {
		arg  string
		want mainAction
	}{
		{"serve", mainActionServe},
		{"--help", mainActionServe},
		{"-h", mainActionServe},
		{"-addr", mainActionServe},
		{"--addr=:7788", mainActionServe},
		{"version", mainActionVersion},
		{"--version", mainActionVersion},
		{"-v", mainActionVersion},
		{"node", mainActionNode},
		{"_bridge", mainActionBridge},
		{"_herdr-guard", mainActionHerdrGuard},
		{"subscribe", mainActionCLI},
		{"queue", mainActionCLI},
		{"reply", mainActionCLI},
		{"spawn", mainActionCLI},
		{"timer", mainActionCLI},
		{"sub", mainActionUnknown},
		{"unknown-cmd", mainActionUnknown},
		{"", mainActionUnknown},
	}
	for _, tc := range cases {
		if got := classifyMainArg(tc.arg); got != tc.want {
			t.Errorf("classifyMainArg(%q) = %v, want %v", tc.arg, got, tc.want)
		}
	}
	for cmd := range cliCommands {
		if cmd == "service" { // Calico refuses its installers before any CLI dispatch
			continue
		}
		if got := classifyMainArg(cmd); got != mainActionCLI {
			t.Errorf("registered cliCommands[%q] classified as %v, want mainActionCLI", cmd, got)
		}
	}
	if cliCommands["subscribe"] == nil || cliCommands["queue"] == nil {
		t.Fatal("cliCommands must register both subscribe and queue")
	}

	// 2. End-to-end subprocess checks: unknown subcommands fail fast with exit 1
	//    and never fall through into serve() or touch CALICO_HOME.
	for _, bad := range []string{"sub", "bogus-subcommand"} {
		home := t.TempDir()
		_, stderr, code := runMainSubprocess(t, home, bad)
		if code != 1 {
			t.Fatalf("calico %s exit code = %d, want 1 (stderr=%q)", bad, code, stderr)
		}
		if !strings.Contains(stderr, fmt.Sprintf("unknown command %q", bad)) {
			t.Fatalf("calico %s stderr = %q, want unknown command diagnostic", bad, stderr)
		}
		entries, err := os.ReadDir(home)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("calico %s must not enter serve() or write to CALICO_HOME, found %d entries", bad, len(entries))
		}
	}

	// 3. Valid commands keep exact behavior.
	stdout, stderr, code := runMainSubprocess(t, t.TempDir(), "version")
	if code != 0 || strings.TrimSpace(stdout) != "calico test-dev" {
		t.Fatalf("calico version = (code=%d stdout=%q stderr=%q), want (0, 'calico test-dev')", code, stdout, stderr)
	}
	for _, helpArgs := range [][]string{{"--help"}, {"serve", "--help"}} {
		_, errOut, helpCode := runMainSubprocess(t, t.TempDir(), helpArgs...)
		if strings.Contains(errOut, "unknown command") || !strings.Contains(errOut, "usage: calico [serve] [flags]") {
			t.Fatalf("calico %v = (code=%d stderr=%q), want serve usage header", helpArgs, helpCode, errOut)
		}
	}
	for _, subCmd := range []string{"subscribe", "queue"} {
		out, errOut, _ := runMainSubprocess(t, t.TempDir(), subCmd, "--help")
		combined := out + errOut
		if strings.Contains(combined, "unknown command") || strings.Contains(combined, "usage: calico [serve]") {
			t.Fatalf("calico %s --help routed wrongly: stdout=%q stderr=%q", subCmd, out, errOut)
		}
	}
}

func TestRouterDocRestoredLosslessPhrasingAndSubcommands(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	checkRouterDocBudget(t, b)
	for _, want := range []string{
		"omit `--kind`/`--model`/`--effort` unless needed.",
		`timer add [--to WORKER] [--thread T] [--topic "t"] "<spec>" "self-contained text"`,
		"(--no-copy-open receipts)",
		"More: topic/react/subscribe/queue/",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing restored guidance %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "/sub/") {
		t.Fatalf("ROUTER.md must not advertise non-existent 'sub' subcommand:\n%s", doc)
	}
}

func TestRemoteFastStateTimeoutAndCooldownIsolatedFromTickWorkers(t *testing.T) {
	t.Parallel()

	// Sanity-check production budget separation constants.
	if defaultRemoteListTimeout != 450*time.Millisecond {
		t.Fatalf("defaultRemoteListTimeout = %v, want 450ms", defaultRemoteListTimeout)
	}
	if defaultRemoteSlowCooldown != 3*time.Second {
		t.Fatalf("defaultRemoteSlowCooldown = %v, want 3s", defaultRemoteSlowCooldown)
	}
	if workerTickListBudget < 1500*time.Millisecond || workerTickListBudget > 2*time.Second {
		t.Fatalf("workerTickListBudget = %v, want in [1.5s, 2s]", workerTickListBudget)
	}

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Healthy high-latency remote node (550ms RTT > default 450ms /api/state budget,
	// well within tickWorkers' 2s workerTickListBudget). Uses REAL default 450ms timeout!
	remoteDelay := &atomic.Int64{}
	remoteDelay.Store(int64(550 * time.Millisecond))
	remoteCalls := &atomic.Int64{}

	h := newHerdr(filepath.Join(home, "herdr.sock"), "hub-host", home)
	h.local.conn = newMockPaneHerdrConn("w1:p1", "local-wk", "working", nil, nil)
	remoteID := "node-high-rtt"
	remoteConn := newMockPaneHerdrConn("w1:p2", "remote-wk", "done", remoteDelay, remoteCalls)
	h.attach(&Machine{
		ID:     remoteID,
		Name:   "wan-laptop",
		Online: true,
		conn:   remoteConn,
		client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}),
		},
	})

	srv := &Server{herdr: h, token: "tok", home: home, dataDir: dataDir, remoteTitleWait: 50 * time.Millisecond}
	sp, err := newSuper(srv, dataDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.closeReadDB()
		_ = sp.db.Close()
	})
	srv.sup = sp
	sp.st.Settings.AskPermissions = true
	sp.st.Workers["remote-wk"] = &Worker{
		Name:        "remote-wk",
		Machine:     remoteID,
		Thread:      mainThread,
		Kind:        "claude",
		PaneID:      "w1:p2@" + remoteID,
		WorkspaceID: "w1@" + remoteID,
		Status:      workerStatusWorking,
		CreatedAt:   time.Now().Add(-time.Minute),
	}

	// 1. Super.tickWorkers polls the 550ms healthy remote node cleanly using its
	//    own 2s workerTickListBudget without hitting the 450ms fast-state timeout
	//    and without entering remoteSlowUntil cooldown.
	sp.tickWorkers(context.Background(), false)
	sp.mu.Lock()
	st1 := sp.st.Workers["remote-wk"].Status
	sp.mu.Unlock()
	if st1 != workerStatusDone {
		t.Fatalf("tickWorkers did not reconcile 550ms remote worker: status = %q, want %q", st1, workerStatusDone)
	}
	if h.isRemoteSlow(remoteID, time.Now()) {
		t.Fatalf("tickWorkers must not mark healthy 550ms remote node %q as slow", remoteID)
	}

	// 2. GET /api/state fast path STILL enforces the 450ms timeout and 3s slow cooldown.
	// Slower for this step only: 100ms past the timeout is lost on a busy machine.
	remoteDelay.Store(int64(2 * time.Second))
	rec := httptest.NewRecorder()
	srv.getState(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state status = %d", rec.Code)
	}
	remoteDelay.Store(int64(550 * time.Millisecond))
	if !h.isRemoteSlow(remoteID, time.Now()) {
		t.Fatalf("expected /api/state fast path to put 550ms remote node %q into slow cooldown", remoteID)
	}

	// 3. Even WHILE /api/state holds remoteID in 3s slow cooldown, Super.tickWorkers
	//    must NOT skip remoteID and must still reconcile worker status transitions.
	sp.mu.Lock()
	sp.st.Workers["remote-wk"].Status = workerStatusWorking
	sp.mu.Unlock()
	sp.tickWorkers(context.Background(), false)
	sp.mu.Lock()
	st2 := sp.st.Workers["remote-wk"].Status
	sp.mu.Unlock()
	if st2 != workerStatusDone {
		t.Fatalf("tickWorkers skipped remote worker during /api/state slow cooldown: status = %q, want %q", st2, workerStatusDone)
	}
}

func TestSystemRetryWatchdogMatchesNewAutoAndManualNudgesAndColdSwitchFiltersThem(t *testing.T) {
	t.Parallel()

	autoNudge := fmt.Sprintf("%s: screen unchanged for 12m; interrupted. Resume your pending events.", routerRetryMark)
	manualNudge := fmt.Sprintf("%s: interrupted by human after 4m without progress. Resume your pending events.", routerRetryMark)
	legacyNudge := fmt.Sprintf("%s: nothing on your screen changed for 15 min, so Calico interrupted it. Carry on with what you were doing; the events you had are still yours to handle. A command that hangs is a job for a worker: hand it over.", routerRetryMark)

	for _, tc := range []struct {
		name string
		text string
	}{
		{"legacy watchdog nudge", legacyNudge},
		{"new auto watchdog nudge", autoNudge},
		{"new manual human nudge", manualNudge},
		{"new manual human nudge 0m", fmt.Sprintf("%s: interrupted by human after 0m without progress. Resume your pending events.", routerRetryMark)},
	} {
		if !isSystemRetryPrompt(tc.text) {
			t.Errorf("isSystemRetryPrompt(%s) = false, want true for %q", tc.name, tc.text)
		}
		if got := cleanColdSwitchUserMessage(tc.text, nil); got != "" {
			t.Errorf("cleanColdSwitchUserMessage(%s) = %q, want empty", tc.name, got)
		}
	}

	// Negative boundaries: human quoting or appending text must NOT match.
	for _, neg := range []string{
		"为什么日志里出现了 " + autoNudge,
		"排查一下 " + manualNudge,
		autoNudge + " Also check tests.",
		manualNudge + " Please explain why.",
	} {
		if isSystemRetryPrompt(neg) {
			t.Errorf("isSystemRetryPrompt falsely matched %q", neg)
		}
		if got := cleanColdSwitchUserMessage(neg, nil); got == "" {
			t.Errorf("cleanColdSwitchUserMessage dropped genuine human message %q", neg)
		}
	}

	// Transcript parsers classify both new nudges as Kind="retry" (never "user")
	// and do not bump userCount.
	tr := newTranscript("", "codex")
	lines := []string{
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-18T10:00:00Z",
			"payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"text": "检查发布状态"}}},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-18T10:05:00Z",
			"payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"text": autoNudge}}},
		}),
		mustJSON(t, map[string]any{
			"type": "response_item", "timestamp": "2026-12-18T10:09:00Z",
			"payload": map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"text": manualNudge}}},
		}),
	}
	for i, ln := range lines {
		tr.lineAt = int64(i * 100)
		tr.line([]byte(ln))
	}
	if tr.userCount != 1 {
		t.Fatalf("userCount = %d, want 1 (nudges must not count as user turns)", tr.userCount)
	}
	if len(tr.msgs) != 3 || tr.msgs[0].Kind != "user" || tr.msgs[1].Kind != "retry" || tr.msgs[2].Kind != "retry" {
		t.Fatalf("parsed transcript kinds = [%s, %s, %s], want [user, retry, retry]",
			tr.msgs[0].Kind, tr.msgs[1].Kind, tr.msgs[2].Kind)
	}
}

func TestSupersedesPlainFYIDismissesDreamSkillInsteadOfRebinding(t *testing.T) {
	t.Parallel()

	seedDreamCard := func(t *testing.T) (*Super, *Entry, func(string, map[string]any) (int, map[string]any)) {
		t.Helper()
		sp, mux, _ := newDupOptHarness(t)
		day := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
		morning := &RoutineConfig{Enabled: true, At: "09:30"}
		if err := sp.applyDreamSkillUpdates([]byte(`{"fix:release-check":"Check release checklist"}`), "dreams/test.md", day); err != nil {
			t.Fatal(err)
		}
		sp.checkDreamSkillsAt(day, morning)
		trigs := routineTriggers(sp, dreamSkillsRef)
		if len(trigs) != 1 {
			t.Fatalf("expected 1 dream skill trigger, got %d", len(trigs))
		}
		deliverRouterTurnForTest(sp, trigs[0].ID)
		card, _ := sp.Reply(mainThread, "Update the release skill?", "#"+trigs[0].ID, []string{"Apply", "Skip"})
		// Simulate the surfacing turn finishing before a later turn supersedes the card.
		sp.mu.Lock()
		sp.routerTurnTriggers = nil
		sp.mu.Unlock()

		postJSON := func(path string, payload map[string]any) (int, map[string]any) {
			t.Helper()
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
			req.Header.Set("Authorization", "Bearer test-tok")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			var out map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode %s (%d): %v", path, rec.Code, err)
			}
			return rec.Code, out
		}
		return sp, card, postJSON
	}

	t.Run("plain FYI supersedes dream-skill card -> resolves as dismissed", func(t *testing.T) {
		t.Parallel()
		sp, card, postJSON := seedDreamCard(t)
		code, resp := postJSON("/api/super/reply", map[string]any{
			"text":       "This skill was already updated manually; no action needed.",
			"supersedes": []string{card.ID},
		})
		if code != http.StatusOK {
			t.Fatalf("plain FYI supersede HTTP %d: %+v", code, resp)
		}
		fyiID, _ := resp["entry"].(string)
		sp.mu.Lock()
		items := sp.loadDreamSkillStoreLocked().Items
		sp.mu.Unlock()
		if len(items) != 1 {
			t.Fatalf("dream skill items = %+v, want 1", items)
		}
		if items[0].Status != dreamSkillStatusResolved || items[0].ResolvedReason != "dismissed" {
			t.Fatalf("dream skill after plain FYI supersede = %+v, want status=resolved resolved_reason=dismissed", items[0])
		}
		if items[0].SurfacedEntry == fyiID {
			t.Fatalf("dream skill must not rebind to non-pending FYI entry %s", fyiID)
		}
	})

	t.Run("new open option card supersedes dream-skill card -> rebinds to newer card", func(t *testing.T) {
		t.Parallel()
		sp, card, postJSON := seedDreamCard(t)
		code, resp := postJSON("/api/super/reply", map[string]any{
			"text":       "Updated proposal for release skill; confirm?",
			"options":    []string{"Apply v2", "Skip"},
			"supersedes": []string{card.ID},
		})
		if code != http.StatusOK {
			t.Fatalf("open option supersede HTTP %d: %+v", code, resp)
		}
		newCardID, _ := resp["entry"].(string)
		sp.mu.Lock()
		items := sp.loadDreamSkillStoreLocked().Items
		sp.mu.Unlock()
		if len(items) != 1 || items[0].Status != dreamSkillStatusSurfaced || items[0].SurfacedEntry != newCardID {
			t.Fatalf("dream skill after option-card supersede = %+v, want surfaced rebound to %s", items, newCardID)
		}
	})
}

func TestQuotaColdSwitchHandoverPromptAlignsWithReplyFirstRule(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		prev       *routerUnflushedPrev
		hasExcerpt bool
	}{
		{
			name: "with excerpt and transcript ref",
			prev: &routerUnflushedPrev{
				Reason:     routerUnflushedReasonQuotaSwitch,
				Transcript: "/tmp/prev.jsonl",
				Session:    "sess-1",
			},
			hasExcerpt: true,
		},
		{
			name: "with excerpt only",
			prev: &routerUnflushedPrev{
				Reason: routerUnflushedReasonQuotaSwitch,
			},
			hasExcerpt: true,
		},
		{
			name: "without excerpt with history ref",
			prev: &routerUnflushedPrev{
				Reason:     routerUnflushedReasonQuotaSwitch,
				HistoryRef: "hist-1",
			},
			hasExcerpt: false,
		},
	}
	for _, tc := range cases {
		note := tc.prev.startNoteWithExcerpt("memory", tc.hasExcerpt)
		if !strings.Contains(note, "while or after handling the events below") {
			t.Errorf("%s: note missing reply-first phrasing 'while or after handling the events below': %q", tc.name, note)
		}
		if strings.Contains(note, "before or while handling") {
			t.Errorf("%s: note still contains old 'before or while handling': %q", tc.name, note)
		}
	}
}
