package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newHandoverTestSuper(t *testing.T) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	srv := &Server{token: "handover-test-tok", home: dir}
	sp := &Super{
		s:    srv,
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	srv.sup = sp
	t.Cleanup(func() { sp.waitMemorySnapshots(context.Background()) })
	return srv, sp
}

func TestRequestHandoverGuards(t *testing.T) {
	t.Parallel()

	// No herdr wired (and no live router) -> router down.
	_, sp := newHandoverTestSuper(t)
	if pct, err := sp.RequestHandover(context.Background()); !errors.Is(err, ErrHandoverRouterDown) || pct != 0 {
		t.Fatalf("down router: pct=%d err=%v, want ErrHandoverRouterDown", pct, err)
	}

	// A handover already in flight wins over the router-down check.
	sp.handover = &handover{at: time.Now(), kind: "claude", session: "s1", pct: 80}
	if _, err := sp.RequestHandover(context.Background()); !errors.Is(err, ErrHandoverInProgress) {
		t.Fatalf("in-flight handover: err=%v, want ErrHandoverInProgress", err)
	}
	sp.handover = nil

	// A dream flush in flight is treated the same as a handover.
	sp.dream = &dreamRun{}
	if _, err := sp.RequestHandover(context.Background()); !errors.Is(err, ErrHandoverInProgress) {
		t.Fatalf("dream in flight: err=%v, want ErrHandoverInProgress", err)
	}
	sp.dream = nil

	// Hub update in progress -> 503-class guard.
	sp.hubUpdating = true
	if _, err := sp.RequestHandover(context.Background()); !errors.Is(err, ErrHandoverHubUpdating) {
		t.Fatalf("hub updating: err=%v, want ErrHandoverHubUpdating", err)
	}
}

func TestSuperHandoverAPIMapping(t *testing.T) {
	t.Parallel()
	srv, sp := newHandoverTestSuper(t)
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/super/handover", nil)
		req.Header.Set("Authorization", "Bearer handover-test-tok")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Fresh isolated Super with no router: 503 router_down.
	rec := call()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("down status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	var downBody struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &downBody); err != nil {
		t.Fatal(err)
	}
	if downBody.Code != "router_down" || downBody.Error == "" {
		t.Fatalf("down body = %+v, want code router_down with message", downBody)
	}

	// In-flight handover: 409 handover_in_progress.
	sp.handover = &handover{at: time.Now(), kind: "claude", session: "s1", pct: 80}
	rec = call()
	if rec.Code != http.StatusConflict {
		t.Fatalf("in-progress status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	var busyBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &busyBody); err != nil {
		t.Fatal(err)
	}
	if busyBody.Code != "handover_in_progress" {
		t.Fatalf("in-progress code = %q, want handover_in_progress", busyBody.Code)
	}
}

func TestHandoverPromptAndUsageHelper(t *testing.T) {
	t.Parallel()
	_, sp := newHandoverTestSuper(t)

	prompt := sp.handoverPrompt(ctxUsage{Used: 156000, Window: 200000})
	for _, want := range []string{"78%", "[calico] Handover.", "standing rules/prefs", "instructions.md", "ROUTER.md", "tasks/done/"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("handover prompt missing %q:\n%s", want, prompt)
		}
	}
	if len(prompt) > 512 {
		t.Errorf("handover prompt exceeded 512 B slim budget: %d", len(prompt))
	}

	// With no transcript reachable in the temp home, usage stays zero and the
	// session id is echoed from the live agent.
	a := liveAgent{Kind: "claude", Session: "sess-xyz", Pane: "pane-1"}
	u, sess := sp.routerContextUsage(a, 200000)
	if sess != "sess-xyz" {
		t.Fatalf("session = %q, want sess-xyz", sess)
	}
	if u.Pct() != 0 {
		t.Fatalf("usage = %+v, want zero without transcript", u)
	}
}

func TestRouterContextUsageAndHandoverBridgeAndACPPlugin(t *testing.T) {
	t.Parallel()
	srv, sp := newHandoverTestSuper(t)

	// Register a local standalone ACP plugin and a standalone TUI plugin.
	agentsDir := filepath.Join(sp.dir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "custom-acp.json"),
		[]byte(`{"id":"custom-acp","label":"Custom ACP","protocol":"acp","command":"/bin/true"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "custom-tui.json"),
		[]byte(`{"id":"custom-tui","label":"Custom TUI","protocol":"tui","command":"/bin/true"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if !isACPBridgeRouterKind(srv, "cursor") {
		t.Fatal("cursor must be treated as an ACP bridge router kind")
	}
	if !isACPBridgeRouterKind(srv, "pi") {
		t.Fatal("pi must be treated as an ACP bridge router kind")
	}
	if !isACPBridgeRouterKind(srv, "omp") {
		t.Fatal("omp must be treated as an ACP bridge router kind")
	}
	if !isACPBridgeRouterKind(srv, "custom-acp") {
		t.Fatal("standalone ACP plugin must be treated as an ACP bridge router kind")
	}
	if isACPBridgeRouterKind(srv, "custom-tui") {
		t.Fatal("standalone TUI plugin must not be treated as an ACP bridge router kind")
	}
	if isACPBridgeRouterKind(srv, "claude") {
		t.Fatal("native claude must not be treated as an ACP bridge router kind")
	}

	// 1) Built-in Cursor router with empty a.Session backfills session from .panes
	// and computes non-zero usage percentage from bridge JSONL.
	curSID := "cur-ho-001"
	curDir := filepath.Join(sp.dir, "transcripts", "cursor")
	if err := os.MkdirAll(curDir, 0o700); err != nil {
		t.Fatal(err)
	}
	curLog := filepath.Join(curDir, curSID+".jsonl")
	if err := os.WriteFile(curLog, []byte(`{"type":"usage","used":140000,"window":200000}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(curDir, acpPaneMeta{
		PaneID:    "w1:p-cur",
		SessionID: curSID,
		Path:      curLog,
		Cwd:       sp.routerDir(),
	}); err != nil {
		t.Fatal(err)
	}
	uCur, sessCur := sp.routerContextUsage(liveAgent{Kind: "cursor-agent", Pane: "w1:p-cur"}, 200000)
	if sessCur != curSID || uCur.Used != 140000 || uCur.Window != 200000 || uCur.Pct() != 70 {
		t.Fatalf("cursor routerContextUsage = (%+v, %q), want used=140000 window=200000 pct=70 sid=%q", uCur, sessCur, curSID)
	}

	// 2) Local standalone ACP plugin router with empty a.Session backfills session
	// from .panes and computes real context usage via format="acp".
	plugSID := "plug-ho-002"
	plugDir := filepath.Join(sp.dir, "transcripts", "custom-acp")
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	plugLog := filepath.Join(plugDir, plugSID+".jsonl")
	if err := os.WriteFile(plugLog, []byte(`{"type":"usage","input_tokens":150000,"output_tokens":4000}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(plugDir, acpPaneMeta{
		PaneID:    "w2:p-plug",
		SessionID: plugSID,
		Path:      plugLog,
		Cwd:       sp.routerDir(),
	}); err != nil {
		t.Fatal(err)
	}
	uPlug, sessPlug := sp.routerContextUsage(liveAgent{Kind: "custom-acp", Pane: "w2:p-plug"}, 200000)
	if sessPlug != plugSID || uPlug.Used != 154000 || uPlug.Window != 200000 || uPlug.Pct() != 77 {
		t.Fatalf("acp plugin routerContextUsage = (%+v, %q), want used=154000 window=200000 pct=77 sid=%q", uPlug, sessPlug, plugSID)
	}

	// 3) Cursor routerWindowLocked never bleeds ~/.claude/settings.json 1M setting
	// onto standard Cursor models, while honoring Cursor's context=1m parameter.
	if err := os.MkdirAll(filepath.Join(srv.home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv.home, ".claude", "settings.json"),
		[]byte(`{"model":"claude-opus[1m]"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.st.Settings.RouterKind = "cursor"
	sp.st.Settings.RouterModel = "gpt-5.3-codex"
	if win := sp.routerWindowLocked(); win != 200000 {
		t.Fatalf("cursor standard model window = %d, want 200000 (must not bleed claude settings)", win)
	}
	sp.st.Settings.RouterModel = "claude-opus-4-8[context=1m,effort=high,fast=false]"
	if win := sp.routerWindowLocked(); win != 1000000 {
		t.Fatalf("cursor context=1m model window = %d, want 1000000", win)
	}

	// 4) Built-in Pi and Oh My Pi routers backfill session from .panes, parse
	// usage from bridge JSONL (including explicit contextWindow / usage_update),
	// never bleed ~/.claude/settings.json 1M, and qualify for auto handover.
	for _, tc := range []struct {
		liveKind   string
		dirKind    string
		paneID     string
		sid        string
		usageLine  string
		wantUsed   int
		wantWindow int
		wantPct    int
	}{
		{
			liveKind:   "pi",
			dirKind:    "pi",
			paneID:     "w3:p-pi",
			sid:        "pi-ho-003",
			usageLine:  `{"type":"usage","used":198000,"window":256000,"input_tokens":12000,"output_tokens":900}` + "\n",
			wantUsed:   198000,
			wantWindow: 256000,
			wantPct:    77,
		},
		{
			liveKind:   "oh-my-pi",
			dirKind:    "omp",
			paneID:     "w4:p-omp",
			sid:        "omp-ho-004",
			usageLine:  `{"type":"usage","used":154000,"window":200000}` + "\n",
			wantUsed:   154000,
			wantWindow: 200000,
			wantPct:    77,
		},
	} {
		tDir := filepath.Join(sp.dir, "transcripts", tc.dirKind)
		if err := os.MkdirAll(tDir, 0o700); err != nil {
			t.Fatal(err)
		}
		tLog := filepath.Join(tDir, tc.sid+".jsonl")
		if err := os.WriteFile(tLog, []byte(tc.usageLine), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeACPPaneMeta(tDir, acpPaneMeta{
			PaneID:    tc.paneID,
			SessionID: tc.sid,
			Path:      tLog,
			Cwd:       sp.routerDir(),
		}); err != nil {
			t.Fatal(err)
		}
		u, sess := sp.routerContextUsage(liveAgent{Kind: tc.liveKind, Pane: tc.paneID}, 200000)
		if sess != tc.sid || u.Used != tc.wantUsed || u.Window != tc.wantWindow || u.Pct() != tc.wantPct {
			t.Fatalf("%s routerContextUsage = (%+v, %q), want used=%d window=%d pct=%d sid=%q", tc.liveKind, u, sess, tc.wantUsed, tc.wantWindow, tc.wantPct, tc.sid)
		}
		if rotate, why := shouldRotateForSize(u, defaultRotatePct); !rotate || why != "pct" {
			t.Fatalf("%s shouldRotateForSize = (%v, %q), want (true, pct)", tc.liveKind, rotate, why)
		}
		sp.st.Settings.RouterKind = tc.dirKind
		sp.st.Settings.RouterModel = "anthropic/claude-sonnet-4-5"
		if win := sp.routerWindowLocked(); win != 200000 {
			t.Fatalf("%s routerWindowLocked = %d, want 200000 (must not bleed claude settings)", tc.dirKind, win)
		}
	}
}

func TestHandoverDynamicWindowAndCopyContract(t *testing.T) {
	t.Parallel()
	if defaultRotatePct != 75 {
		t.Fatalf("defaultRotatePct = %d, want 75", defaultRotatePct)
	}
	if defaultRotateMaxTokens != 272000 {
		t.Fatalf("defaultRotateMaxTokens = %d, want 272000", defaultRotateMaxTokens)
	}
	// 1M window: default 272K anti-rot soft ceiling caps handover at 272K (reason="tokens");
	// disabling the soft cap restores dynamic 75% (750K).
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 271999, Window: 1000000}, defaultRotatePct); ok {
		t.Fatal("271999/1M must not rotate before 272K soft ceiling")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 272000, Window: 1000000}, defaultRotatePct); !ok || why != "tokens" {
		t.Fatalf("272000/1M = (%v, %q), want (true, tokens)", ok, why)
	}
	if ok, _ := shouldRotateForSizeWithCap(ctxUsage{Used: 749999, Window: 1000000}, defaultRotatePct, 0); ok {
		t.Fatal("749999/1M with soft cap disabled should not rotate before 75%")
	}
	if ok, why := shouldRotateForSizeWithCap(ctxUsage{Used: 750000, Window: 1000000}, defaultRotatePct, 0); !ok || why != "pct" {
		t.Fatalf("750000/1M with soft cap disabled = (%v, %q), want (true, pct)", ok, why)
	}
	// 200K window: default 75% rotates at 150K, while explicit 60% still rotates at 120K.
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 149999, Window: 200000}, defaultRotatePct); ok {
		t.Fatal("149999/200K should not rotate at default 75%")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 150000, Window: 200000}, defaultRotatePct); !ok || why != "pct" {
		t.Fatalf("150000/200K at 75%% = (%v, %q), want (true, pct)", ok, why)
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 120000, Window: 200000}, 60); !ok || why != "pct" {
		t.Fatalf("120000/200K at explicit 60%% = (%v, %q), want (true, pct)", ok, why)
	}
	// Unknown model window (Window == 0): safe fallback uses 200K * rotate_pct.
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 149999}, defaultRotatePct); ok {
		t.Fatal("149999/unknown should not rotate before 200K*75% fallback")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 150000}, defaultRotatePct); !ok || why != "tokens" {
		t.Fatalf("150000/unknown = (%v, %q), want (true, tokens)", ok, why)
	}

	_, sp := newHandoverTestSuper(t)
	// rotateAtLocked: unset (0) -> default 75, negative (-1) -> disabled (0), explicit values preserved verbatim.
	sp.st.Settings.RotatePct = 0
	if got := sp.rotateAtLocked(); got != 75 {
		t.Fatalf("rotateAtLocked(0) = %d, want 75", got)
	}
	sp.st.Settings.RotatePct = -1
	if got := sp.rotateAtLocked(); got != 0 {
		t.Fatalf("rotateAtLocked(-1) = %d, want 0", got)
	}
	for _, explicit := range []int{50, 60, 70, 75, 80, 85} {
		sp.st.Settings.RotatePct = explicit
		if got := sp.rotateAtLocked(); got != explicit {
			t.Fatalf("rotateAtLocked(%d) = %d, want %d (must preserve explicit user setting)", explicit, got, explicit)
		}
	}

	if p := sp.handoverPrompt(ctxUsage{Used: 150000, Window: 200000}); strings.Contains(p, "150K tokens") || !strings.Contains(p, "75% full") {
		t.Fatalf("handover prompt for normal 200K pct rotation unexpected:\n%s", p)
	}
	if p := sp.handoverPrompt(ctxUsage{Used: 272000, Window: 1000000}); !strings.Contains(p, "272K tokens") {
		t.Fatalf("handover prompt at 272K soft cap missing token hint:\n%s", p)
	}
	sp.st.Settings.RotateMaxTokens = -1
	if p := sp.handoverPrompt(ctxUsage{Used: 750000, Window: 1000000}); strings.Contains(p, "750K tokens") || !strings.Contains(p, "75% full") {
		t.Fatalf("handover prompt with soft cap disabled for 1M pct rotation unexpected:\n%s", p)
	}
	if p := sp.handoverPrompt(ctxUsage{Used: 336000, Window: 512000, AutoCompactWindow: 409600}); !strings.Contains(p, "336K tokens") {
		t.Fatalf("handover prompt at safe auto-compact headroom missing token hint:\n%s", p)
	}
	sp.st.Settings.RotateMaxTokens = 0
	if p := sp.handoverPrompt(ctxUsage{Used: 150000}); !strings.Contains(p, "about 150K tokens") {
		t.Fatalf("handover prompt for unknown window missing token hint:\n%s", p)
	}

	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	i18n := read("web/i18n.js")
	for _, want := range []string{
		`"calico.head.autoRotate": "自动交接 {pct}%"`,
		`"set.rotateHelp": "按当前模型的窗口计算，默认最多用到 272K"`,
		`"calico.head.autoRotate": "Auto handover {pct}%"`,
		`"set.rotateHelp": "Of the active model's window, up to 272K by default"`,
	} {
		if !strings.Contains(i18n, want) {
			t.Errorf("web/i18n.js missing %s", want)
		}
	}
	app := read("web/app.js") + "\n" + read("web/app-panels.js")
	for _, want := range []string{
		`tx("calico.head.autoRotate", "自动交接 {pct}%"`,
		`tx("set.rotateHelp", "按当前模型的窗口计算，默认最多用到 272K")`,
		`const cur = s.rotate_pct || 75;`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("web/app.js missing %s", want)
		}
	}
}

// An engine change saved via 自动化 → 设置 after a failure (routerErr already
// cleared, messages still blocked) must not ask the broken engine for a
// memory handover: it restarts directly and re-queues the blocked messages.
func TestPendingSwitchOnFailedEngineRestartsWithoutHandover(t *testing.T) {
	t.Parallel()
	mock := newRaceMockHerdr(nil)
	_, sp := newRaceTestSuper(t, t.TempDir(), mock)
	wakeRouterAndWait(t, sp)
	panes, _, _ := mock.snapshot()
	old := panes[0]

	sp.mu.Lock()
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: "t-503", Source: "chat", Entry: "e-503", Text: "hi", Status: "delivered"})
	sp.recordBlockedTriggersLocked([]string{"t-503"})
	sp.st.Settings.RouterKind = "claude"
	sp.mu.Unlock()

	live := map[string]liveAgent{routerName: {Pane: old.paneID, Kind: old.kind, Status: "idle", Session: old.sess}}
	sp.checkHandoverAt(t.Context(), live, false, time.Now())
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	h, blocked, status := sp.handover, len(sp.routerBlockedTriggersLocked()), sp.st.trigger("t-503").Status
	sp.mu.Unlock()
	_, closed, started := mock.snapshot()
	if h != nil {
		t.Fatal("a failed engine must not be asked for a memory handover")
	}
	if len(closed) != 1 || closed[0] != old.wsID || len(started) != 2 || blocked != 0 || status != "queued" {
		t.Fatalf("closed=%v started=%d blocked=%d status=%q, want a direct restart re-queuing the blocked message", closed, len(started), blocked, status)
	}
}

func TestHandoverBackgroundQueueStarvation(t *testing.T) {
	t.Parallel()

	newEnv := func(t *testing.T, used, window int, launchedAgo time.Duration) (*Super, *workerErrMockHerdr, map[string]liveAgent, time.Time) {
		t.Helper()
		now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "cursor", status: "idle", cwd: "/tmp", screen: "❯ "},
		})
		sp.nowFn = func() time.Time { return now }
		sp.routerLaunching = false
		sp.routerLaunchAt = now.Add(-launchedAgo)
		sp.st.Settings.RouterKind = "cursor"
		sp.st.Settings.RotatePct = 60 // 60% of 512K window = 307.2K

		sid := "cur-queue-starve"
		curDir := filepath.Join(sp.dir, "transcripts", "cursor")
		if err := os.MkdirAll(curDir, 0o700); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(curDir, sid+".jsonl")
		body := fmt.Sprintf("{\"type\":\"usage\",\"used\":%d,\"window\":%d}\n", used, window)
		if err := os.WriteFile(logPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeACPPaneMeta(curDir, acpPaneMeta{
			PaneID: "w0:p0", SessionID: sid, Path: logPath, Cwd: sp.routerDir(),
		}); err != nil {
			t.Fatal(err)
		}
		sp.routerUsage = ctxUsage{Used: used, Window: window}
		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w0:p0", Kind: "cursor", Status: "idle", Session: sid},
		}
		return sp, mock, live, now
	}

	t.Run("background worker and timer queue does not starve handover and stays queued", func(t *testing.T) {
		t.Parallel()
		sp, mock, live, now := newEnv(t, 310000, 512000, 10*time.Minute)
		workerTrig := &Trigger{
			ID: "t-worker-1", Source: "worker", Status: "queued",
			Targets: []string{routerName}, At: now.Add(-10 * time.Second), Text: "worker done",
		}
		timerTrig := &Trigger{
			ID: "t-timer-1", Source: "timer", Status: "queued",
			Targets: []string{routerName}, At: now.Add(-9 * time.Second), Text: "timer tick",
		}
		sp.st.Triggers = []*Trigger{workerTrig, timerTrig}

		// dispatchRouterTick must defer background delivery once router crossed cap.
		sp.dispatchRouterTick(context.Background(), context.Background(), live, []*Trigger{workerTrig, timerTrig}, false, now)
		if mock.promptCount() != 0 {
			t.Fatalf("dispatchRouterTick delivered background events despite handover threshold: prompts=%d", mock.promptCount())
		}

		// checkHandoverAt proceeds immediately and leaves both background triggers queued.
		sp.checkHandoverAt(context.Background(), live, true, now)
		if sp.handover == nil {
			t.Fatal("expected handover to start despite queued background events")
		}
		if mock.promptCount() != 1 {
			t.Fatalf("expected 1 handover prompt, got %d", mock.promptCount())
		}
		if _, text := mock.lastPrompt(); !strings.Contains(text, "[calico] Handover.") {
			t.Fatalf("unexpected prompt delivered: %q", text)
		}
		if workerTrig.Status != "queued" || timerTrig.Status != "queued" {
			t.Fatalf("queued background triggers must stay queued for the new router: worker=%q timer=%q", workerTrig.Status, timerTrig.Status)
		}
	})

	t.Run("queued human message still defers handover", func(t *testing.T) {
		t.Parallel()
		sp, mock, live, now := newEnv(t, 310000, 512000, 10*time.Minute)
		humanTrig := &Trigger{
			ID: "t-human-1", Source: "chat", Status: "queued",
			Targets: []string{routerName}, At: now.Add(-5 * time.Second), Text: "hi calico",
		}
		sp.st.Triggers = []*Trigger{humanTrig}

		sp.checkHandoverAt(context.Background(), live, true, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatalf("handover must defer while a human message is queued (handover=%+v prompts=%d)", sp.handover, mock.promptCount())
		}
		if humanTrig.Status != "queued" {
			t.Fatalf("human trigger status = %q, want queued", humanTrig.Status)
		}
	})

	t.Run("below threshold or within launch cooldown does not defer or hand over", func(t *testing.T) {
		t.Parallel()
		spLow, mockLow, liveLow, nowLow := newEnv(t, 150000, 512000, 10*time.Minute)
		bgLow := &Trigger{
			ID: "t-bg-low", Source: "worker", Status: "queued",
			Targets: []string{routerName}, At: nowLow.Add(-10 * time.Second), Text: "done",
		}
		spLow.st.Triggers = []*Trigger{bgLow}
		if spLow.shouldDeferBackgroundForHandover(nowLow) {
			t.Fatal("shouldDeferBackgroundForHandover must be false below rotate threshold")
		}
		spLow.checkHandoverAt(context.Background(), liveLow, true, nowLow)
		if spLow.handover != nil || mockLow.promptCount() != 0 {
			t.Fatalf("below threshold must not trigger handover (handover=%+v prompts=%d)", spLow.handover, mockLow.promptCount())
		}

		spCool, mockCool, liveCool, nowCool := newEnv(t, 310000, 512000, 2*time.Minute)
		bgCool := &Trigger{
			ID: "t-bg-cool", Source: "timer", Status: "queued",
			Targets: []string{routerName}, At: nowCool.Add(-10 * time.Second), Text: "tick",
		}
		spCool.st.Triggers = []*Trigger{bgCool}
		if spCool.shouldDeferBackgroundForHandover(nowCool) {
			t.Fatal("shouldDeferBackgroundForHandover must be false within 5m launch cooldown")
		}
		spCool.checkHandoverAt(context.Background(), liveCool, true, nowCool)
		if spCool.handover != nil || mockCool.promptCount() != 0 {
			t.Fatalf("within 5m launch cooldown must not trigger handover (handover=%+v prompts=%d)", spCool.handover, mockCool.promptCount())
		}
	})
}
