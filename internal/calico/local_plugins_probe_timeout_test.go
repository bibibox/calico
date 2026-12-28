package calico

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func createTestPluginWithManifest(t *testing.T, calicoDir string, mf LocalPluginManifest) string {
	t.Helper()
	dir := filepath.Join(calicoDir, "plugins", mf.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plugin %s: %v", mf.ID, err)
	}
	raw, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest %s: %v", mf.ID, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest %s: %v", mf.ID, err)
	}
	return dir
}

func waitForPluginFlightDone(t *testing.T, mgr *LocalPluginManager, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second * busyMachine)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		fl := mgr.probeFlights[id]
		mgr.mu.Unlock()
		if fl == nil {
			return
		}
		select {
		case <-fl.done:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for probe flight %q to finish", id)
}

// trueBin resolves a real `true` executable; /bin/true does not exist on macOS.
func trueBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("true")
	if err != nil {
		t.Fatalf("LookPath(true): %v", err)
	}
	return p
}

// expirePluginProbe back-dates one cached probe past the TTL so the next List
// deterministically takes the SWR path while later reads stay fresh.
func expirePluginProbe(t *testing.T, mgr *LocalPluginManager, id string) {
	t.Helper()
	ttl := mgr.effectiveProbeTTL()
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	c, ok := mgr.probeCache[id]
	if !ok {
		t.Fatalf("no cached probe for %q", id)
	}
	c.at = time.Now().Add(-2 * ttl)
	mgr.probeCache[id] = c
}

func TestLocalPluginStatusTimeoutManifestAndRunProbe(t *testing.T) {
	t.Parallel()

	// 1) Pure effectiveStatusTimeout fallback & upper-bound clamping.
	cases := []struct {
		name string
		mf   *LocalPluginManifest
		want time.Duration
	}{
		{"nil manifest", nil, localPluginStatusTimeout},
		{"omitted zero", &LocalPluginManifest{}, localPluginStatusTimeout},
		{"negative invalid", &LocalPluginManifest{StatusTimeoutSec: -5}, localPluginStatusTimeout},
		{"valid 1s", &LocalPluginManifest{StatusTimeoutSec: 1}, 1 * time.Second},
		{"valid 8s", &LocalPluginManifest{StatusTimeoutSec: 8}, 8 * time.Second},
		{"valid max 15s", &LocalPluginManifest{StatusTimeoutSec: 15}, 15 * time.Second},
		{"above max clamped", &LocalPluginManifest{StatusTimeoutSec: 45}, 15 * time.Second},
	}
	for _, tc := range cases {
		if got := effectiveStatusTimeout(tc.mf); got != tc.want {
			t.Fatalf("%s: effectiveStatusTimeout = %v, want %v", tc.name, got, tc.want)
		}
	}

	// 2) Manifest file parsing, normalization, clamping, and strict validate recognition.
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")

	manifestCases := []struct {
		id      string
		rawSec  string // JSON fragment or "" to omit
		wantSec int
		wantDur time.Duration
	}{
		{"t-omit", "", 0, 5 * time.Second},
		{"t-zero", `"status_timeout_sec": 0,`, 0, 5 * time.Second},
		{"t-neg", `"status_timeout_sec": -7,`, 0, 5 * time.Second},
		{"t-custom", `"status_timeout_sec": 9,`, 9, 9 * time.Second},
		{"t-clamp", `"status_timeout_sec": 99,`, 15, 15 * time.Second},
	}
	trueJSON, _ := json.Marshal(trueBin(t))
	for _, tc := range manifestCases {
		dir := filepath.Join(calicoDir, "plugins", tc.id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		raw := `{
  "id": "` + tc.id + `",
  "name": "Plugin ` + tc.id + `",
  "description": "Timeout test plugin",
  "kind": "service",
  "version": "1.0.0",
  ` + tc.rawSec + `
  "status_cmd": [` + string(trueJSON) + `]
}`
		mfPath := filepath.Join(dir, "plugin.json")
		if err := os.WriteFile(mfPath, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		mf, permErr, err := loadLocalPluginManifestFile(mfPath, tc.id)
		if err != nil || permErr != "" {
			t.Fatalf("%s: loadLocalPluginManifestFile err=%v permErr=%q", tc.id, err, permErr)
		}
		if mf.StatusTimeoutSec != tc.wantSec {
			t.Fatalf("%s: StatusTimeoutSec = %d, want %d", tc.id, mf.StatusTimeoutSec, tc.wantSec)
		}
		if got := effectiveStatusTimeout(&mf); got != tc.wantDur {
			t.Fatalf("%s: effectiveStatusTimeout = %v, want %v", tc.id, got, tc.wantDur)
		}
		if tc.id == "t-custom" {
			valRes, err := ValidatePluginDir(dir, calicoDir, home, true)
			if err != nil || len(valRes) != 1 || !valRes[0].Valid {
				t.Fatalf("ValidatePluginDir strict failed for status_timeout_sec: err=%v res=%+v", err, valRes)
			}
			for _, chk := range valRes[0].Checks {
				if chk.Name == "unknown_fields" {
					t.Fatalf("status_timeout_sec flagged as unknown field: %+v", chk)
				}
			}
		}
	}

	if runtime.GOOS == "windows" {
		return
	}

	// 3) Real runProbe honors manifest status_timeout_sec and distinguishes explicit JSON errors.
	t.Run("runProbe_honors_manifest_timeout", func(t *testing.T) {
		t.Parallel()
		subHome := t.TempDir()
		subCalico := filepath.Join(subHome, ".calico")
		subMgr := newLocalPluginManager(subCalico, subHome, nil, nil, nil)
		t.Cleanup(func() { subMgr.Stop(2 * time.Second) })

		dir := createTestPluginWithManifest(t, subCalico, LocalPluginManifest{
			ID:               "slow-1s",
			Name:             "Slow 1s",
			Description:      "Exceeds 1s status timeout",
			Kind:             "service",
			Version:          "1.0.0",
			StatusCmd:        []string{"${PLUGIN_DIR}/status.sh"},
			StatusTimeoutSec: 1,
		})
		writeTestExecutable(t, filepath.Join(dir, "status.sh"), "#!/bin/sh\nexec sleep 3\n")

		it, err := subMgr.findByID("slow-1s")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		probe := subMgr.runProbe(context.Background(), it)
		elapsed := time.Since(start)
		if elapsed > 2800*time.Millisecond {
			t.Fatalf("runProbe took %v with status_timeout_sec=1 (expected ~1s, not default 5s)", elapsed)
		}
		if probe.state != "error" || !probe.timedOut || probe.hasExplicitErrJSON {
			t.Fatalf("unexpected timeout probe: %+v", probe)
		}
		if !isTransientTimeoutProbe(probe) {
			t.Fatalf("expected transient timeout probe, got %+v", probe)
		}
	})

	t.Run("runProbe_explicit_error_json_not_transient", func(t *testing.T) {
		t.Parallel()
		subHome := t.TempDir()
		subCalico := filepath.Join(subHome, ".calico")
		subMgr := newLocalPluginManager(subCalico, subHome, nil, nil, nil)
		t.Cleanup(func() { subMgr.Stop(2 * time.Second) })

		dir := createTestPluginWithManifest(t, subCalico, LocalPluginManifest{
			ID:               "err-json-hang",
			Name:             "Err JSON Hang",
			Description:      "Outputs explicit business error JSON before hanging",
			Kind:             "service",
			Version:          "1.0.0",
			StatusCmd:        []string{"${PLUGIN_DIR}/status.sh"},
			StatusTimeoutSec: 1,
		})
		writeTestExecutable(t, filepath.Join(dir, "status.sh"), "#!/bin/sh\nprintf '{\"state\":\"error\",\"error\":\"invalid token\"}\\n'\nexec sleep 3\n")

		it, err := subMgr.findByID("err-json-hang")
		if err != nil {
			t.Fatal(err)
		}
		probe := subMgr.runProbe(context.Background(), it)
		if probe.state != "error" || !probe.timedOut || !probe.hasExplicitErrJSON {
			t.Fatalf("expected timedOut+hasExplicitErrJSON, got %+v", probe)
		}
		if isTransientTimeoutProbe(probe) {
			t.Fatalf("explicit business error JSON must NOT be classified as transient timeout: %+v", probe)
		}
	})
}

func TestLocalPluginProbeFlightDeadlineStartsAfterSemaphore(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	trueCmd := []string{trueBin(t)}
	createTestPluginWithManifest(t, calicoDir, LocalPluginManifest{
		ID:               "holder",
		Name:             "Holder",
		Description:      "Holds probe semaphore",
		Kind:             "service",
		Version:          "1.0.0",
		StatusCmd:        trueCmd,
		StatusTimeoutSec: 1,
	})
	createTestPluginWithManifest(t, calicoDir, LocalPluginManifest{
		ID:               "waiter",
		Name:             "Waiter",
		Description:      "Waits on semaphore then expects full custom timeout",
		Kind:             "service",
		Version:          "1.0.0",
		StatusCmd:        trueCmd,
		StatusTimeoutSec: 12,
	})

	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.probeSem = make(chan struct{}, 1)
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	holderEntered := make(chan struct{})
	holderRelease := make(chan struct{})
	var waiterRemaining time.Duration
	var waiterCtxErr error
	var mu sync.Mutex

	mgr.runProbeFn = func(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
		if it.id == "holder" {
			close(holderEntered)
			<-holderRelease
			return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "holder-ok"}
		}
		dl, ok := ctx.Deadline()
		mu.Lock()
		waiterCtxErr = ctx.Err()
		if ok {
			waiterRemaining = time.Until(dl)
		}
		mu.Unlock()
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "waiter-ok"}
	}

	itHolder, err := mgr.findByID("holder")
	if err != nil {
		t.Fatal(err)
	}
	itWaiter, err := mgr.findByID("waiter")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = mgr.probeOne(context.Background(), itHolder, true)
	}()
	select {
	case <-holderEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("holder never entered runProbeFn")
	}

	// Start waiter while probeSem (cap 1) is occupied by holder, then keep holder
	// occupied for 600ms so any pre-semaphore deadline would be noticeably eroded.
	var waiterRes cachedPluginProbe
	go func() {
		defer wg.Done()
		waiterRes = mgr.probeOne(context.Background(), itWaiter, true)
	}()
	time.Sleep(600 * time.Millisecond)
	close(holderRelease)
	wg.Wait()

	if waiterRes.state != "connected" || waiterRes.summary != "waiter-ok" {
		t.Fatalf("waiter probe failed: %+v", waiterRes)
	}
	mu.Lock()
	rem := waiterRemaining
	cerr := waiterCtxErr
	mu.Unlock()
	if cerr != nil {
		t.Fatalf("waiter probeCtx already errored upon entering runProbeFn: %v", cerr)
	}
	// status_timeout_sec=12 + 2s grace = 14s. Since deadline starts AFTER semaphore
	// acquisition, remaining budget should be close to 14s (certainly > 13.5s).
	if rem < 13500*time.Millisecond {
		t.Fatalf("waiter probeCtx remaining deadline = %v, want >= 13.5s (deadline must start after probeSem and honor status_timeout_sec=12)", rem)
	}
}

func TestLocalPluginProbeSWRTransientTimeoutTolerance(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	createMinimalTestPlugin(t, calicoDir, "alpha")

	var onChangeCount atomic.Int32
	mgr := newLocalPluginManager(calicoDir, home, nil, nil, func() {
		onChangeCount.Add(1)
	})
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	var (
		mu   sync.Mutex
		next cachedPluginProbe
	)
	setNext := func(p cachedPluginProbe) {
		mu.Lock()
		next = p
		mu.Unlock()
	}
	mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
		mu.Lock()
		p := next
		mu.Unlock()
		return p
	}

	// 1) Initial healthy connected cache.
	setNext(cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "healthy-v1"})
	r0 := mgr.List(context.Background(), false)
	if len(r0.Plugins) != 1 || r0.Plugins[0].State != "connected" || r0.Plugins[0].Summary != "healthy-v1" {
		t.Fatalf("initial List = %+v", r0)
	}
	changesAfterInit := onChangeCount.Load()

	// 2) First SWR transient timeout keeps healthy connected cache and increments streak to 1.
	expirePluginProbe(t, mgr, "alpha")
	setNext(cachedPluginProbe{
		state:    "error",
		rawState: "error",
		enabled:  true,
		summary:  "command timed out after 5s",
		errMsg:   "command timed out after 5s",
		timedOut: true,
	})
	_ = mgr.List(context.Background(), false)
	waitForPluginFlightDone(t, mgr, "alpha")

	r1 := mgr.List(context.Background(), false)
	if len(r1.Plugins) != 1 || r1.Plugins[0].State != "connected" || r1.Plugins[0].Summary != "healthy-v1" {
		t.Fatalf("after 1st transient timeout expected preserved healthy-v1/connected, got %+v", r1)
	}
	if onChangeCount.Load() != changesAfterInit {
		t.Fatalf("1st transient timeout must not emit state-change notification")
	}
	mgr.mu.Lock()
	streak1 := mgr.probeCache["alpha"].consecutiveTimeouts
	mgr.mu.Unlock()
	if streak1 != 1 {
		t.Fatalf("consecutiveTimeouts after 1st timeout = %d, want 1", streak1)
	}

	// 3) Next SWR succeeds -> resets consecutiveTimeouts back to 0.
	expirePluginProbe(t, mgr, "alpha")
	setNext(cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "healthy-v2"})
	_ = mgr.List(context.Background(), false)
	waitForPluginFlightDone(t, mgr, "alpha")

	r2 := mgr.List(context.Background(), false)
	if len(r2.Plugins) != 1 || r2.Plugins[0].State != "connected" || r2.Plugins[0].Summary != "healthy-v2" {
		t.Fatalf("after recovery expected healthy-v2/connected, got %+v", r2)
	}
	mgr.mu.Lock()
	streakRecovered := mgr.probeCache["alpha"].consecutiveTimeouts
	mgr.mu.Unlock()
	if streakRecovered != 0 {
		t.Fatalf("consecutiveTimeouts after recovery = %d, want 0", streakRecovered)
	}

	// 4) Isolated timeout after recovery is tolerated again (streak=1), then 2nd consecutive
	// timeout crosses threshold (2) and switches cached state to error.
	expirePluginProbe(t, mgr, "alpha")
	setNext(cachedPluginProbe{
		state:    "error",
		rawState: "error",
		enabled:  true,
		summary:  "command timed out after 5s",
		errMsg:   "command timed out after 5s",
		timedOut: true,
	})
	_ = mgr.List(context.Background(), false)
	waitForPluginFlightDone(t, mgr, "alpha")

	r3 := mgr.List(context.Background(), false)
	if len(r3.Plugins) != 1 || r3.Plugins[0].State != "connected" || r3.Plugins[0].Summary != "healthy-v2" {
		t.Fatalf("1st timeout after recovery should still preserve healthy-v2, got %+v", r3)
	}

	expirePluginProbe(t, mgr, "alpha")
	_ = mgr.List(context.Background(), false)
	waitForPluginFlightDone(t, mgr, "alpha")

	r4 := mgr.List(context.Background(), false)
	if len(r4.Plugins) != 1 || r4.Plugins[0].State != "error" || !strings.Contains(r4.Plugins[0].Error, "timed out") {
		t.Fatalf("2nd consecutive transient timeout must switch to error, got %+v", r4)
	}
	if sum := mgr.Summary(); sum.Error != 1 || sum.Running != 0 {
		t.Fatalf("Summary after 2nd timeout = %+v, want Error=1 Running=0", sum)
	}
	if onChangeCount.Load() <= changesAfterInit {
		t.Fatalf("expected onChange notification when 2nd consecutive timeout switched state to error")
	}

	// 5) Explicit business error JSON must switch to error immediately (even when timedOut=true).
	setNext(cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "healthy-v3"})
	_ = mgr.List(context.Background(), true)

	expirePluginProbe(t, mgr, "alpha")
	setNext(cachedPluginProbe{
		state:              "error",
		rawState:           "error",
		enabled:            true,
		summary:            "auth rejected",
		errMsg:             "auth rejected",
		timedOut:           true,
		hasExplicitErrJSON: true,
	})
	_ = mgr.List(context.Background(), false)
	waitForPluginFlightDone(t, mgr, "alpha")

	r5 := mgr.List(context.Background(), false)
	if len(r5.Plugins) != 1 || r5.Plugins[0].State != "error" || r5.Plugins[0].Error != "auth rejected" {
		t.Fatalf("explicit business error JSON must not be suppressed on 1st SWR failure, got %+v", r5)
	}
}

func TestLocalPluginForceRefreshTimeoutRetry(t *testing.T) {
	t.Parallel()

	t.Run("action_check_retries_once_and_recovers", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "flaky")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.probeRetryBackoff = 10 * time.Millisecond
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var calls atomic.Int32
		mgr.runProbeFn = func(ctx context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			if ctx.Err() != nil {
				t.Errorf("attempt received already-expired context: %v", ctx.Err())
			}
			n := calls.Add(1)
			if n == 1 {
				return cachedPluginProbe{
					state:    "error",
					rawState: "error",
					enabled:  true,
					summary:  "command timed out after 5s",
					errMsg:   "command timed out after 5s",
					timedOut: true,
				}
			}
			return cachedPluginProbe{
				state:    "connected",
				rawState: "running",
				enabled:  true,
				summary:  "recovered-on-retry",
			}
		}

		view, _, err := mgr.Action(context.Background(), "flaky", "check")
		if err != nil {
			t.Fatalf("Action(check) error = %v", err)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("Action(check) probe attempts = %d, want 2", got)
		}
		if view.State != "connected" || view.Summary != "recovered-on-retry" {
			t.Fatalf("Action(check) view = %+v, want connected/recovered-on-retry", view)
		}
	})

	t.Run("force_refresh_still_timeout_reports_error", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "stuck")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.probeRetryBackoff = 10 * time.Millisecond
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var mode atomic.Int32 // 0 = healthy, 1 = always timeout
		var calls atomic.Int32
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			calls.Add(1)
			if mode.Load() == 0 {
				return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "initial-ok"}
			}
			return cachedPluginProbe{
				state:    "error",
				rawState: "error",
				enabled:  true,
				summary:  "command timed out after 5s",
				errMsg:   "command timed out after 5s",
				timedOut: true,
			}
		}

		// Seed healthy cache first.
		initResp := mgr.List(context.Background(), false)
		if len(initResp.Plugins) != 1 || initResp.Plugins[0].State != "connected" {
			t.Fatalf("seed List = %+v", initResp)
		}

		// Manual force refresh: must retry once (2 total calls) and report error when retry also times out.
		mode.Store(1)
		before := calls.Load()
		resp := mgr.List(context.Background(), true)
		if got := calls.Load() - before; got != 2 {
			t.Fatalf("List(refresh=true) timeout attempts = %d, want 2", got)
		}
		if len(resp.Plugins) != 1 || resp.Plugins[0].State != "error" {
			t.Fatalf("List(refresh=true) after double timeout = %+v, want error", resp)
		}
	})

	t.Run("force_refresh_does_not_retry_explicit_error_json", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "biz-err")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.probeRetryBackoff = 10 * time.Millisecond
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var calls atomic.Int32
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			calls.Add(1)
			return cachedPluginProbe{
				state:              "error",
				rawState:           "error",
				enabled:            true,
				summary:            "quota exhausted",
				errMsg:             "quota exhausted",
				timedOut:           true,
				hasExplicitErrJSON: true,
			}
		}

		view, _, err := mgr.Action(context.Background(), "biz-err", "check")
		if err != nil {
			t.Fatalf("Action(check) error = %v", err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("explicit business error JSON triggered %d calls, want 1 (no retry)", got)
		}
		if view.State != "error" || view.Error != "quota exhausted" {
			t.Fatalf("unexpected view: %+v", view)
		}
	})
}

func TestIntegrationsErrorStylesUseSemanticDangerNotAccent(t *testing.T) {
	t.Parallel()
	mustRead := func(rel ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, rel...)...))
		if err != nil {
			t.Fatalf("read %v: %v", rel, err)
		}
		return string(b)
	}

	intCSS := mustRead("web", "css", "04-integrations.css")
	tokensCSS := mustRead("web", "css", "00-tokens-layout.css")

	// Extract every rule block for a selector and assert semantic danger tokens
	// instead of theme accent tokens (--attn / --attn-soft).
	const fileName = "web/css/04-integrations.css"
	checkRule := func(selector string, wantSubstrings []string) {
		t.Helper()
		re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`)
		m := re.FindStringSubmatch(intCSS)
		if len(m) < 2 {
			t.Fatalf("%s: selector %q rule not found", fileName, selector)
		}
		body := m[1]
		if strings.Contains(body, "--attn") {
			t.Fatalf("%s: selector %q still references theme accent token (--attn): %s", fileName, selector, strings.TrimSpace(body))
		}
		for _, want := range wantSubstrings {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: selector %q missing %q in rule body: %s", fileName, selector, want, strings.TrimSpace(body))
			}
		}
	}

	checkRule(".sdot.error", []string{"var(--danger)"})
	checkRule(".int-card.is-error", []string{"var(--danger)"})
	checkRule(".int-status.is-error .int-state-lbl", []string{"var(--danger)"})
	checkRule(".int-card.is-error .int-act", []string{"var(--danger)"})
	checkRule(".int-modal-alert", []string{"var(--danger)", "var(--danger-soft)"})
	checkRule(".int-modal-alert strong", []string{"var(--danger)"})

	// Verify legacy data-accent presets are removed and no coat theme overrides semantic --danger.
	if strings.Contains(tokensCSS, `data-accent="`) {
		t.Fatal("web/css/00-tokens-layout.css must not retain legacy data-accent override blocks")
	}
	coatRe := regexp.MustCompile(`(?s):root(?:\[data-theme="dark"\]|:not\(\[data-theme="light"\]\))?\[data-coat="[^"]+"\]\s*\{([^}]*)\}`)
	coatMatches := coatRe.FindAllStringSubmatch(tokensCSS, -1)
	if len(coatMatches) == 0 {
		t.Fatal("web/css/00-tokens-layout.css missing :root[data-coat=...] blocks")
	}
	for _, m := range coatMatches {
		if strings.Contains(m[1], "--danger") {
			t.Fatalf("coat theme block must not override semantic --danger token: %s", m[1])
		}
	}
	if !strings.Contains(tokensCSS, "--danger: #b42318;") || !strings.Contains(tokensCSS, "--danger-soft: #fdf3f2;") {
		t.Fatal("00-tokens-layout.css missing semantic red --danger / --danger-soft root definitions")
	}
}

func TestLocalPluginSelfHealBackoffAndRecovery(t *testing.T) {
	t.Parallel()
	// The bubble's fake clock only advances when every goroutine is blocked, so
	// probe timestamps land exactly on the scheduled backoff steps.
	synctest.Test(t, func(t *testing.T) {
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "alpha")

		var onChangeCount atomic.Int32
		mgr := newLocalPluginManager(calicoDir, home, nil, nil, func() {
			onChangeCount.Add(1)
		})
		schedule := []time.Duration{25 * time.Millisecond, 70 * time.Millisecond, 120 * time.Millisecond}
		mgr.selfHealSchedule = schedule
		mgr.selfHealJitter = 0
		mgr.updateDisabled = true // keep the update-check loop out of the bubble
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var (
			mu    sync.Mutex
			times []time.Time
		)
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			mu.Lock()
			times = append(times, time.Now())
			n := len(times)
			mu.Unlock()
			if n <= 3 {
				return cachedPluginProbe{
					state:    "error",
					rawState: "error",
					enabled:  true,
					summary:  "command timed out after 5s",
					errMsg:   "command timed out after 5s",
					timedOut: true,
				}
			}
			return cachedPluginProbe{
				state:    "connected",
				rawState: "running",
				enabled:  true,
				summary:  "healed-v1",
			}
		}
		probeTimes := func() []time.Time {
			mu.Lock()
			defer mu.Unlock()
			return append([]time.Time(nil), times...)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr.StartWarmup(ctx)

		// Warmup probe (timeout) + 3 self-heal attempts; the last one recovers.
		// Sleeping past the whole schedule lets every due timer fire.
		time.Sleep(time.Second)
		synctest.Wait()

		ts := probeTimes()
		if len(ts) != 4 {
			t.Fatalf("probe calls = %d, want 4 (1 warmup + 3 self-heal)", len(ts))
		}
		for i, want := range schedule {
			if gap := ts[i+1].Sub(ts[i]); gap != want {
				t.Fatalf("self-heal attempt %d ran %v after the previous probe, want %v (gaps must follow the schedule)", i, gap, want)
			}
		}

		mgr.mu.Lock()
		activeHeal := mgr.selfHeals["alpha"]
		mgr.mu.Unlock()
		if activeHeal != nil {
			t.Fatal("self-heal still active after recovery")
		}
		r := mgr.List(context.Background(), false)
		if len(r.Plugins) != 1 || r.Plugins[0].State != "connected" || r.Plugins[0].Summary != "healed-v1" {
			t.Fatalf("after self-heal List = %+v, want connected/healed-v1", r)
		}
		if sum := mgr.Summary(); sum.Running != 1 || sum.Error != 0 {
			t.Fatalf("Summary after self-heal = %+v, want Running=1 Error=0", sum)
		}
		if onChangeCount.Load() < 2 {
			t.Fatalf("expected onChange notifications for error and recovery, got %d", onChangeCount.Load())
		}

		// Recovery clears the backoff: far beyond the remaining attempts
		// (default max 6 at the 120ms tail step) nothing probes again.
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := len(probeTimes()); got != 4 {
			t.Fatalf("expected no extra probes after recovery; calls=%d, want 4", got)
		}
	})
}

func TestLocalPluginSelfHealStaggerAndSWRConcurrencyCap(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	ids := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"}
	for _, id := range ids {
		createMinimalTestPlugin(t, calicoDir, id)
	}

	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.probeTTL = 30 * time.Millisecond
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	// 1) Deterministic stagger spreads sibling plugins across [base, base*(1+jitter)].
	seenDelays := map[time.Duration]bool{}
	base := defaultLocalPluginSelfHealSchedule[0]
	maxAllowed := base + time.Duration(float64(base)*mgr.selfHealJitter)
	for _, id := range ids {
		d := mgr.nextSelfHealDelay(id, 0)
		if d < base || d > maxAllowed {
			t.Fatalf("stagger delay for %s = %v, want in [%v, %v]", id, d, base, maxAllowed)
		}
		seenDelays[d] = true
	}
	if len(seenDelays) < 3 {
		t.Fatalf("expected distinct staggered delays across plugins, got only %d distinct values", len(seenDelays))
	}

	// 2) Background SWR probes must respect localPluginSWRProbeConcurrency (<= 2)
	// even when all 6 plugins expire simultaneously.
	var (
		phase        atomic.Int32
		inFlight     atomic.Int32
		peakSWR      atomic.Int32
		swrCompleted atomic.Int32
	)
	mgr.runProbeFn = func(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
		if phase.Load() == 0 {
			return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "init-" + it.id}
		}
		cur := inFlight.Add(1)
		for {
			prev := peakSWR.Load()
			if cur <= prev || peakSWR.CompareAndSwap(prev, cur) {
				break
			}
		}
		// Verify timeout budget was NOT eroded while waiting in swrProbeSem.
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 4*time.Second {
			t.Errorf("SWR probe %s deadline eroded while queued: remaining=%v", it.id, time.Until(dl))
		}
		time.Sleep(45 * time.Millisecond)
		inFlight.Add(-1)
		swrCompleted.Add(1)
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "swr-" + it.id}
	}

	// Seed healthy cache via initial cold List.
	r0 := mgr.List(context.Background(), false)
	if len(r0.Plugins) != len(ids) {
		t.Fatalf("initial List count = %d, want %d", len(r0.Plugins), len(ids))
	}

	// Expire cache and trigger simultaneous SWR refreshes for all 6 plugins.
	time.Sleep(45 * time.Millisecond)
	phase.Store(1)
	_ = mgr.List(context.Background(), false)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if int(swrCompleted.Load()) >= len(ids) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := int(swrCompleted.Load()); got != len(ids) {
		t.Fatalf("SWR completed = %d, want %d", got, len(ids))
	}
	if peak := int(peakSWR.Load()); peak > localPluginSWRProbeConcurrency || peak < 1 {
		t.Fatalf("peak concurrent background SWR probes = %d, want in [1, %d]", peak, localPluginSWRProbeConcurrency)
	}
}

func TestLocalPluginSelfHealManualCheckClearsAndResetsBackoff(t *testing.T) {
	t.Parallel()

	t.Run("manual_check_recovers_and_cancels_self_heal", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "alpha")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.selfHealSchedule = []time.Duration{10 * time.Second}
		mgr.selfHealJitter = 0
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var healthy atomic.Bool
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			if !healthy.Load() {
				return cachedPluginProbe{
					state:    "error",
					rawState: "error",
					enabled:  true,
					summary:  "command timed out after 5s",
					errMsg:   "command timed out after 5s",
					timedOut: true,
				}
			}
			return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "manual-ok"}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr.StartWarmup(ctx)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mgr.mu.Lock()
			hasHeal := mgr.selfHeals["alpha"] != nil
			mgr.mu.Unlock()
			if hasHeal {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mgr.mu.Lock()
		if mgr.selfHeals["alpha"] == nil {
			mgr.mu.Unlock()
			t.Fatal("expected active self-heal goroutine after warmup timeout")
		}
		mgr.mu.Unlock()

		healthy.Store(true)
		view, _, err := mgr.Action(context.Background(), "alpha", "check")
		if err != nil {
			t.Fatalf("Action(check) error = %v", err)
		}
		if view.State != "connected" || view.Summary != "manual-ok" {
			t.Fatalf("Action(check) view = %+v, want connected/manual-ok", view)
		}
		mgr.mu.Lock()
		remainingHeal := mgr.selfHeals["alpha"]
		mgr.mu.Unlock()
		if remainingHeal != nil {
			t.Fatal("expected manual check recovery to clear active self-heal")
		}
	})

	t.Run("manual_check_resets_long_backoff_to_first_step", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "beta")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.probeRetryBackoff = 5 * time.Millisecond
		mgr.selfHealSchedule = []time.Duration{25 * time.Millisecond, 10 * time.Second}
		mgr.selfHealJitter = 0
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var calls atomic.Int32
		var healAfterManual atomic.Bool
		recovered := make(chan struct{})
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			n := calls.Add(1)
			if healAfterManual.Load() && n >= 5 {
				select {
				case <-recovered:
				default:
					close(recovered)
				}
				return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "fast-reset-ok"}
			}
			return cachedPluginProbe{
				state:    "error",
				rawState: "error",
				enabled:  true,
				summary:  "command timed out after 5s",
				errMsg:   "command timed out after 5s",
				timedOut: true,
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr.StartWarmup(ctx)

		// Wait until call 1 (warmup) + call 2 (self-heal attempt 0 = 25ms) complete so
		// self-heal is now sleeping on attempt 1 (10s).
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && calls.Load() < 2 {
			time.Sleep(10 * time.Millisecond)
		}
		if calls.Load() < 2 {
			t.Fatalf("expected warmup + attempt 0 before manual check, got calls=%d", calls.Load())
		}

		// Manual check still times out (calls 3 & 4 due to single forced fast retry),
		// but must reset self-heal back to step 0 (25ms) rather than sleeping 10s.
		healAfterManual.Store(true)
		start := time.Now()
		_, _, err := mgr.Action(context.Background(), "beta", "check")
		if err != nil {
			t.Fatalf("Action(check) error = %v", err)
		}
		select {
		case <-recovered:
		case <-time.After(1500 * time.Millisecond):
			t.Fatalf("self-heal did not reset backoff to 25ms after manual check (elapsed=%v, calls=%d)", time.Since(start), calls.Load())
		}
	})
}

func TestLocalPluginSelfHealMaxAttemptsAndExplicitErrorIgnored(t *testing.T) {
	t.Parallel()

	t.Run("max_attempts_stops_storm", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "stuck")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.selfHealSchedule = []time.Duration{15 * time.Millisecond}
		mgr.selfHealJitter = 0
		mgr.selfHealMaxAttempts = 3
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var calls atomic.Int32
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			calls.Add(1)
			return cachedPluginProbe{
				state:    "error",
				rawState: "error",
				enabled:  true,
				summary:  "command timed out after 5s",
				errMsg:   "command timed out after 5s",
				timedOut: true,
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr.StartWarmup(ctx)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mgr.mu.Lock()
			active := mgr.selfHeals["stuck"] != nil
			mgr.mu.Unlock()
			if calls.Load() >= 4 && !active {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := calls.Load(); got != 4 {
			t.Fatalf("calls = %d, want 4 (1 warmup + 3 max self-heal attempts)", got)
		}
		time.Sleep(100 * time.Millisecond)
		if got := calls.Load(); got != 4 {
			t.Fatalf("self-heal continued past max attempts: calls=%d, want 4", got)
		}
	})

	t.Run("explicit_business_error_not_self_healed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		calicoDir := filepath.Join(home, ".calico")
		createMinimalTestPlugin(t, calicoDir, "bizerr")

		mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
		mgr.selfHealSchedule = []time.Duration{15 * time.Millisecond}
		mgr.selfHealJitter = 0
		t.Cleanup(func() { mgr.Stop(2 * time.Second) })

		var calls atomic.Int32
		mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
			calls.Add(1)
			return cachedPluginProbe{
				state:              "error",
				rawState:           "error",
				enabled:            true,
				summary:            "invalid credentials",
				errMsg:             "invalid credentials",
				timedOut:           false,
				hasExplicitErrJSON: true,
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		mgr.StartWarmup(ctx)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && calls.Load() < 1 {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		if got := calls.Load(); got != 1 {
			t.Fatalf("explicit business error triggered %d calls, want 1", got)
		}
		mgr.mu.Lock()
		active := mgr.selfHeals["bizerr"] != nil
		mgr.mu.Unlock()
		if active {
			t.Fatal("explicit business error must not schedule self-heal")
		}
	})
}

func TestLocalPluginSelfHealCancelStopsCleanly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		createMinimalTestPlugin(t, calicoDir, id)
	}

	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.selfHealSchedule = []time.Duration{10 * time.Second}
	mgr.selfHealJitter = 0

	mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
		return cachedPluginProbe{
			state:    "error",
			rawState: "error",
			enabled:  true,
			summary:  "command timed out after 5s",
			errMsg:   "command timed out after 5s",
			timedOut: true,
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	mgr.StartWarmup(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		n := len(mgr.selfHeals)
		mgr.mu.Unlock()
		if n == 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mgr.mu.Lock()
	activeBefore := len(mgr.selfHeals)
	mgr.mu.Unlock()
	if activeBefore != 4 {
		cancel()
		mgr.Stop(time.Second)
		t.Fatalf("expected 4 active self-heal goroutines, got %d", activeBefore)
	}

	stopStart := time.Now()
	cancel()
	mgr.Stop(time.Second)
	if elapsed := time.Since(stopStart); elapsed > 500*time.Millisecond {
		t.Fatalf("Stop took %v waiting on canceled self-heal goroutines (want <500ms)", elapsed)
	}
	mgr.mu.Lock()
	activeAfter := len(mgr.selfHeals)
	mgr.mu.Unlock()
	if activeAfter != 0 {
		t.Fatalf("expected 0 active self-heal goroutines after Stop, got %d", activeAfter)
	}
}
