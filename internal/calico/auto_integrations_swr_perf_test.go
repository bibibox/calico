package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func createMinimalTestPlugin(t *testing.T, calicoDir, id string) {
	t.Helper()
	dir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plugin %s: %v", id, err)
	}
	mf := LocalPluginManifest{
		ID:          id,
		Name:        "Test " + id,
		Description: "SWR test plugin",
		Kind:        "service",
		Version:     "1.0.0",
		StatusCmd:   []string{"/bin/true"},
	}
	raw, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func TestLocalPluginProbeConstantsAndPostProbeTimestamp(t *testing.T) {
	t.Parallel()
	if localPluginProbeCacheTTL < 30*time.Second || localPluginProbeCacheTTL > 60*time.Second {
		t.Fatalf("localPluginProbeCacheTTL = %v, want in [30s, 60s]", localPluginProbeCacheTTL)
	}
	if localPluginProbeConcurrency < 8 {
		t.Fatalf("localPluginProbeConcurrency = %d, want >= 8", localPluginProbeConcurrency)
	}

	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	createMinimalTestPlugin(t, calicoDir, "slow-ts")

	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	mgr.probeTTL = 300 * time.Millisecond
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	var calls atomic.Int32
	mgr.runProbeFn = func(_ context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
		calls.Add(1)
		time.Sleep(220 * time.Millisecond)
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "ok"}
	}

	start := time.Now()
	resp := mgr.List(context.Background(), false)
	if len(resp.Plugins) != 1 || resp.Plugins[0].State != "connected" {
		t.Fatalf("unexpected initial List: %+v", resp)
	}
	mgr.mu.Lock()
	cached := mgr.probeCache["slow-ts"]
	mgr.mu.Unlock()
	if cached.at.Sub(start) < 200*time.Millisecond {
		t.Fatalf("cache timestamp recorded before probe finished: at-start=%v, want >= 200ms", cached.at.Sub(start))
	}

	// Sleep 100ms after completion: start+elapsed (>320ms) exceeds the 300ms TTL,
	// so pre-probe timestamping would have expired, while post-probe timestamping
	// still has ~200ms headroom and must hit hot cache without re-probing.
	time.Sleep(100 * time.Millisecond)
	resp2 := mgr.List(context.Background(), false)
	if len(resp2.Plugins) != 1 || resp2.Plugins[0].State != "connected" {
		t.Fatalf("unexpected second List: %+v", resp2)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe count after post-probe TTL check = %d, want 1", got)
	}
}

// probeWaitSpyCtx reports each List caller that starts waiting on a probe
// flight: within List/probeOne only waitProbeFlight reads ctx.Done().
type probeWaitSpyCtx struct {
	context.Context
	waiting chan<- struct{}
}

func (c probeWaitSpyCtx) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestLocalPluginProbeSWRAndSingleflight(t *testing.T) {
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
		mu      sync.Mutex
		phase   = 1
		calls   atomic.Int32
		gate    = make(chan struct{})
		entered = make(chan int, 16) // phase captured by each probe
	)
	mgr.runProbeFn = func(ctx context.Context, _ *discoveredLocalPlugin) cachedPluginProbe {
		// Capture phase and gate before signaling so the test can swap them
		// once it has seen entered without racing this probe.
		mu.Lock()
		g := gate
		p := phase
		mu.Unlock()
		calls.Add(1)
		entered <- p
		select {
		case <-g:
		case <-ctx.Done():
			return cachedPluginProbe{state: "error", rawState: "error", summary: "canceled"}
		}
		switch p {
		case 1:
			return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "v1"}
		case 2:
			return cachedPluginProbe{state: "error", rawState: "error", enabled: true, summary: "v2-err", errMsg: "boom"}
		default:
			return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "v3"}
		}
	}

	expectEntered := func(want int, what string) {
		t.Helper()
		select {
		case got := <-entered:
			if got != want {
				t.Fatalf("%s: probe ran phase %d, want %d", what, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: probe never started", what)
		}
	}
	// Joins every background flight goroutine, including the summary refresh and
	// notification that run after the flight's done channel closes.
	waitBackgroundIdle := func(what string) {
		t.Helper()
		idle := make(chan struct{})
		go func() { mgr.bgWG.Wait(); close(idle) }()
		select {
		case <-idle:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: background probe flights did not finish", what)
		}
	}

	// 1) Cold cache singleflight: 6 concurrent List(false) calls must run exactly 1 probe.
	// The gate stays shut until all 6 are waiting on a flight, so none can
	// slip in late and be served from the finished cache instead.
	const coldCallers = 6
	waiting := make(chan struct{}, coldCallers)
	waitCtx := probeWaitSpyCtx{Context: context.Background(), waiting: waiting}
	var wg sync.WaitGroup
	results := make([]LocalPluginsListResponse, coldCallers)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = mgr.List(waitCtx, false)
		}(i)
	}
	expectEntered(1, "cold probe")
	for i := 0; i < coldCallers; i++ {
		select {
		case <-waiting:
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatalf("only %d of %d cold callers joined the probe flight", i, coldCallers)
		}
	}
	close(gate)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("cold concurrent probes = %d, want 1 (singleflight)", got)
	}
	for i, r := range results {
		if len(r.Plugins) != 1 || r.Plugins[0].Summary != "v1" || r.Plugins[0].State != "connected" {
			t.Fatalf("caller %d got unexpected cold result: %+v", i, r)
		}
	}

	// 2) Stale-While-Revalidate + singleflight dedup:
	// Expire the cache, block phase-2 probe, fire 5 concurrent List(false) calls.
	// All 5 must return stale "v1" immediately without waiting for phase-2 probe,
	// and only ONE background refresh probe may be launched.
	expirePluginProbe(t, mgr, "alpha")
	swrGate := make(chan struct{})
	mu.Lock()
	phase = 2
	gate = swrGate
	mu.Unlock()
	beforeChanges := onChangeCount.Load()

	swrResults := make([]LocalPluginsListResponse, 5)
	swrDone := make(chan struct{})
	for i := range swrResults {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			swrResults[idx] = mgr.List(context.Background(), false)
		}(i)
	}
	go func() { wg.Wait(); close(swrDone) }()
	select {
	case <-swrDone:
	case <-time.After(2 * time.Second):
		close(swrGate)
		t.Fatal("SWR stale List blocked while swrGate was still closed")
	}
	for i, r := range swrResults {
		if len(r.Plugins) != 1 || r.Plugins[0].Summary != "v1" || r.Plugins[0].State != "connected" {
			t.Fatalf("SWR caller %d got %+v, want immediate stale v1", i, r)
		}
	}
	expectEntered(2, "background SWR probe")

	// Release background SWR probe. The flight itself must refresh the summary and
	// notify; check both before List, which would recompute and notify on its own.
	close(swrGate)
	waitBackgroundIdle("background SWR probe")
	if onChangeCount.Load() <= beforeChanges {
		t.Fatalf("expected onChange notification when background SWR changed plugin state")
	}
	if sum := mgr.Summary(); sum.Error != 1 || sum.Running != 0 {
		t.Fatalf("Summary() after SWR state change = %+v, want Error=1 Running=0", sum)
	}
	afterSWR := mgr.List(context.Background(), false)
	if len(afterSWR.Plugins) != 1 || afterSWR.Plugins[0].Summary != "v2-err" || afterSWR.Plugins[0].State != "error" {
		t.Fatalf("after SWR completion got %+v, want v2-err/error", afterSWR)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe calls = %d, want 2 (1 cold + 1 deduplicated background SWR, none on the fresh read)", got)
	}

	// 3) Explicit refresh=1 bypasses fresh cache and returns latest v3 synchronously.
	refreshGate := make(chan struct{})
	close(refreshGate)
	mu.Lock()
	phase = 3
	gate = refreshGate
	mu.Unlock()
	fresh := mgr.List(context.Background(), true)
	if len(fresh.Plugins) != 1 || fresh.Plugins[0].Summary != "v3" || fresh.Plugins[0].State != "connected" {
		t.Fatalf("refresh=true got %+v, want v3/connected", fresh)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls after refresh=true = %d, want 3", got)
	}
	expectEntered(3, "forced refresh probe")

	// 4) Generation guard: an older background SWR flight finishing AFTER an explicit
	// refresh must never overwrite the newer forced result in probeCache.
	expirePluginProbe(t, mgr, "alpha")
	staleSlowGate := make(chan struct{})
	mu.Lock()
	phase = 2 // would produce v2-err
	gate = staleSlowGate
	mu.Unlock()
	if stale := mgr.List(context.Background(), false); len(stale.Plugins) != 1 || stale.Plugins[0].Summary != "v3" {
		t.Fatalf("expired cache List got %+v, want stale v3 while SWR refreshes", stale)
	}
	mgr.mu.Lock()
	oldFlight := mgr.probeFlights["alpha"]
	mgr.mu.Unlock()
	if oldFlight == nil || !oldFlight.swr {
		t.Fatalf("expected a background SWR flight, got %+v", oldFlight)
	}
	expectEntered(2, "phase-2 SWR flight")
	// Now supersede with explicit refresh=true returning phase 3 (v3/connected).
	fastGate := make(chan struct{})
	close(fastGate)
	mu.Lock()
	phase = 3
	gate = fastGate
	mu.Unlock()
	forced := mgr.List(context.Background(), true)
	if len(forced.Plugins) != 1 || forced.Plugins[0].Summary != "v3" {
		t.Fatalf("forced refresh got %+v, want v3", forced)
	}
	expectEntered(3, "superseding forced refresh")
	// Release the older slow SWR flight; it really finishes with v2-err, yet the
	// cache must still hold the newer forced v3. Joining bgWG also proves no
	// stray (duplicate) background flight from any step is left to run.
	close(staleSlowGate)
	waitBackgroundIdle("after the last gate opened")
	if oldFlight.res.summary != "v2-err" {
		t.Fatalf("older SWR flight result = %+v, want v2-err", oldFlight.res)
	}
	mgr.mu.Lock()
	finalCached := mgr.probeCache["alpha"]
	mgr.mu.Unlock()
	if finalCached.summary != "v3" || finalCached.state != "connected" {
		t.Fatalf("older SWR flight overwrote newer forced cache: got %+v, want v3/connected", finalCached)
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("total probes = %d, want 5 (cold, SWR, refresh, SWR, refresh)", got)
	}
	if n := len(entered); n != 0 {
		t.Fatalf("%d unexpected probe(s) left unaccounted", n)
	}
}

func TestLocalPluginStartWarmupAndConcurrency(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	const numPlugins = 8
	for i := 0; i < numPlugins; i++ {
		createMinimalTestPlugin(t, calicoDir, "p"+string(rune('a'+i)))
	}

	mgr := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	t.Cleanup(func() { mgr.Stop(2 * time.Second) })

	var inFlight, peakInFlight, calls atomic.Int32
	warmRelease := make(chan struct{})
	allStarted := make(chan struct{})
	var closeOnce sync.Once
	mgr.runProbeFn = func(ctx context.Context, it *discoveredLocalPlugin) cachedPluginProbe {
		calls.Add(1)
		cur := inFlight.Add(1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		if cur >= numPlugins {
			closeOnce.Do(func() { close(allStarted) })
		}
		select {
		case <-warmRelease:
		case <-ctx.Done():
		}
		inFlight.Add(-1)
		return cachedPluginProbe{state: "connected", rawState: "running", enabled: true, summary: "warm-" + it.id}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// StartWarmup must return immediately even while all probes are blocked on warmRelease.
	mgr.StartWarmup(ctx)

	// Wait until all 8 plugins run concurrently in warmup while warmRelease is still closed.
	select {
	case <-allStarted:
	case <-time.After(2 * time.Second):
		close(warmRelease)
		t.Fatalf("expected all %d plugins to probe concurrently; peakInFlight=%d", numPlugins, peakInFlight.Load())
	}
	if peak := peakInFlight.Load(); peak < 8 {
		close(warmRelease)
		t.Fatalf("peak concurrent probes = %d, want >= 8", peak)
	}
	close(warmRelease)

	// Wait for warmup List to store all 8 cache entries.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		n := len(mgr.probeCache)
		hasSum := mgr.hasSummary
		mgr.mu.Unlock()
		if n == numPlugins && hasSum {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// First user List(false) must hit hot cache with 0 extra probes even if runProbeFn would block.
	beforeCalls := calls.Load()
	resp := mgr.List(context.Background(), false)
	if len(resp.Plugins) != numPlugins || resp.Summary.Running != numPlugins {
		t.Fatalf("unexpected warm List response: len=%d summary=%+v", len(resp.Plugins), resp.Summary)
	}
	if afterCalls := calls.Load(); afterCalls != beforeCalls {
		t.Fatalf("warm List(false) ran %d extra probes, want 0", afterCalls-beforeCalls)
	}
}

func TestAutoIntegrationsDecoupledRender(t *testing.T) {
	t.Parallel()

	// 1) Static contracts.
	mustRead := func(rel ...string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(append([]string{"..", ".."}, rel...)...))
		if err != nil {
			t.Fatalf("read %v: %v", rel, err)
		}
		return string(b)
	}
	autoJS := mustRead("web", "js", "07a-automation.js") +
		mustRead("web", "js", "07b-integrations.js") +
		mustRead("web", "js", "07c-local-plugins.js")
	authJS := mustRead("web", "js", "01-auth-state-notify.js")
	bootJS := mustRead("web", "js", "20-input-menus-boot.js")
	appJS := mustRead("web", "app.js") + "\n" + mustRead("web", "app-panels.js")
	superLoop := mustRead("internal", "calico", "super_loop.go")
	if !strings.Contains(superLoop, "sp.plugins.StartWarmup(ctx)") {
		t.Fatal("super_loop.go must asynchronously warm up sp.plugins on Super.Run")
	}

	for _, needle := range []string{
		"function fetchAutoPlugins()",
		"function patchLocalPluginsSection(",
		"function localPluginsSectionHTML(",
		`id="int-plugins-sec"`,
		"25000);",
		`if (intPayload) fetchAutoPlugins();`,
		`el._pluginsSig = "";`,
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("web/app.js missing %q", needle)
		}
	}
	if strings.Contains(autoJS, `if (autoTab === "integrations") autoTimer = setInterval(() => { if (!document.hidden && !$("#int-modal")?.open && !isLoginVisible()) loadAuto(); }, 6000);`) {
		t.Fatal("07a-automation.js/07b-integrations.js/07c-local-plugins.js still uses aggressive 6000ms integrations polling")
	}
	if !strings.Contains(authJS, `if (intPayload) fetchAutoPlugins();`) {
		t.Fatal("01-auth-state-notify.js missing incremental plugins_summary SSE refresh")
	}
	if !strings.Contains(bootJS, `warmAutoIntegrations();`) {
		t.Fatal("20-input-menus-boot.js missing early warmAutoIntegrations() in boot()")
	}
	// Verify boot() calls warmAutoIntegrations() right after /api/session and before live route().
	bootIdx := strings.Index(bootJS, "async function runBoot()")
	if bootIdx < 0 {
		t.Fatal("boot() not found in 20-input-menus-boot.js")
	}
	bootBody := bootJS[bootIdx:]
	sessionIdx := strings.Index(bootBody, `api("/api/session"`)
	if sessionIdx < 0 {
		t.Fatal(`api("/api/session") not found in boot()`)
	}
	// The saved view may route while /api/session is in flight. Only the
	// authenticated route may start a live integrations load.
	checkedIdx := strings.Index(bootBody, "await sessionP")
	if checkedIdx <= sessionIdx || strings.Contains(bootBody[:checkedIdx], "warmAutoIntegrations();") {
		t.Fatal("boot() must await the session check before warming integrations")
	}
	postSession := bootBody[checkedIdx:]
	warmIdx := strings.Index(postSession, "warmAutoIntegrations();")
	liveRouteIdx := strings.Index(postSession, "route();")
	if warmIdx < 0 || liveRouteIdx < 0 || warmIdx > liveRouteIdx {
		t.Fatalf("boot() must invoke warmAutoIntegrations() after /api/session and before live route() (warm=%d liveRoute=%d)", warmIdx, liveRouteIdx)
	}

	// 2) Behavioral Node VM contracts against the real assembled web/app.js.
	requireNode(t)
	script := `
const assert = require("node:assert/strict");
const vm = require("node:vm");
const { readWebAppJS, readWebAppPanelsJS } = require("./scripts/web-bundle.cjs");
const appSrc = readWebAppJS(".");
const panelsSrc = readWebAppPanelsJS(".");

function makeHarness({ initialHash = "#/auto", initialAutoTab = "integrations", holdSuper = false } = {}) {
  const storage = new Map([["calico.autoTab", JSON.stringify(initialAutoTab)]]);
  const elements = new Map();
  const fetchLog = [];
  const intervals = [];
  let pendingPluginsResolve = null;
  let pendingSuperResolve = null;
  let pluginsMode = "pending"; // "pending" | "immediate"
  let pluginsResp = {
    plugins: [
      { id: "alpha", name: "Alpha Service", kind: "service", version: "1.2.0", state: "connected", enabled: true, summary: "运行正常", capabilities: { toggle: true } },
      { id: "beta", name: "Beta Bridge", kind: "bridge", version: "0.9.0", state: "connected", enabled: true, summary: "ACP 就绪", capabilities: { toggle: true } },
    ],
    errors: [],
    summary: { total: 2, running: 2, stopped: 0, error: 0 },
  };
  let pluginsEtag = '"plg-v1"';
  let bodyInnerHTMLWrites = 0;
  let pluginsSecInnerHTMLWrites = 0;

  const pluginsSecEl = {
    id: "int-plugins-sec",
    _html: "",
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v); pluginsSecInnerHTMLWrites++; },
  };
  const summaryStatEl = { textContent: "" };

  function makeClassList() {
    const s = new Set();
    return {
      add(...xs) { xs.forEach((x) => s.add(x)); },
      remove(...xs) { xs.forEach((x) => s.delete(x)); },
      toggle(x, f) { if (f === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; } if (f) { s.add(x); return true; } s.delete(x); return false; },
      contains(x) { return s.has(x); },
    };
  }
  function makeEl(id, tag = "DIV") {
    const attrs = new Map();
    const qs = Object.create(null);
    const el = {
      id, tagName: tag, hidden: false, open: false, value: "", textContent: "",
      _html: "", _qs: qs,
      style: { setProperty() {}, removeProperty() {} },
      dataset: {},
      classList: makeClassList(),
      children: [],
      scrollTop: 0, scrollHeight: 0, clientHeight: 600, clientWidth: 1000,
      isConnected: true,
      get innerHTML() { return this._html; },
      set innerHTML(v) {
        this._html = String(v);
        if (id === "#auto-body") {
          bodyInnerHTMLWrites++;
          const m = this._html.match(/<div id="int-plugins-sec">([\s\S]*?)<\/div>\s*<details/);
          pluginsSecEl._html = m ? m[1] : "";
          const sm = this._html.match(/<span class="int-summary-stat">([^<]*)<\/span>/);
          summaryStatEl.textContent = sm ? sm[1] : "";
        }
      },
      addEventListener() {}, removeEventListener() {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      querySelector(sel) {
        if (id === "#auto-body") {
          if (sel === "#int-plugins-sec") return this._html.includes('id="int-plugins-sec"') ? pluginsSecEl : null;
          if (sel === ".int-summary-stat") return this._html.includes('class="int-summary-stat"') ? summaryStatEl : null;
          return null;
        }
        if (Object.prototype.hasOwnProperty.call(qs, sel)) return qs[sel];
        const child = makeEl(id + ":" + sel);
        qs[sel] = child;
        return child;
      },
      querySelectorAll() { return []; },
      closest() { return null; },
      contains() { return false; },
      append() {}, appendChild() {}, remove() {}, after() {}, insertAdjacentHTML() {},
      focus() {}, blur() {}, click() {}, scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 600, left: 0, right: 1000, height: 600, width: 1000 }),
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }
  function getEl(sel) {
    if (!elements.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      if (sel === "#login") el.hidden = true;
      elements.set(sel, el);
    }
    return elements.get(sel);
  }
  const doc = {
    hidden: false, activeElement: null,
    hasFocus: () => true,
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  let rafId = 0;
  const rafQueue = [];
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn) => { return 1; }, clearTimeout() {},
    setInterval: (fn, ms) => { intervals.push(ms); return intervals.length; }, clearInterval() {},
    queueMicrotask,
    requestAnimationFrame: (fn) => { rafQueue.push(fn); return ++rafId; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: initialHash, origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/" + initialHash, pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID: () => "swr-test-uuid" },
    performance: { now: () => Date.now() },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, opts) => {
      const u = String(url);
      fetchLog.push(u);
      const makeResp = (obj, etag = "") => ({
        ok: true, status: 200,
        headers: { get: (k) => (String(k).toLowerCase() === "etag" ? etag : "") },
        text: async () => JSON.stringify(obj),
      });
      if (u.startsWith("/api/session")) return makeResp({ ok: true });
      if (u.startsWith("/api/super/integrations")) {
        return makeResp({
          integrations: [
            { kind: "feishu", name: "飞书机器人", subtitle: "双向消息", description: "长连接", enabled: true, configured: true, health: { state: "connected" } },
          ],
          notify: {},
          hook_key: "hk-1",
        }, '"int-v1"');
      }
      if (u.startsWith("/api/super/plugins")) {
        if (pluginsMode === "pending") {
          return await new Promise((res) => {
            pendingPluginsResolve = () => res(makeResp(pluginsResp, pluginsEtag));
          });
        }
        return makeResp(pluginsResp, pluginsEtag);
      }
      if (u === "/api/super") {
        if (holdSuper) {
          return await new Promise((res) => {
            pendingSuperResolve = () => res(makeResp({ entries: [], workers: [], queued: 0, plugins_summary: { total: 2, running: 2, stopped: 0, error: 0 } }));
          });
        }
        return makeResp({ entries: [], workers: [], queued: 0, plugins_summary: { total: 2, running: 2, stopped: 0, error: 0 } });
      }
      if (u.startsWith("/api/state")) return makeResp({ panes: [], agents: [], shells: [] });
      if (u.startsWith("/api/hubs")) return makeResp({ hubs: [] });
      return makeResp({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__T = { boot, openAuto, loadAuto, warmAutoIntegrations, fetchAutoPlugins, autoCache, mountAppPanelsIfRegistered, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, setSup: (s) => { sup = normSup(s); }, getBody: () => $(\"#auto-body\"), resetIntCache: () => { autoCache.integrations = null; intPayload = null; pluginsPayload = null; } };\n})();"
  );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
  vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
  ctx.__T.mountAppPanelsIfRegistered();
  const tick = async () => {
    for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r));
  };
  const flushRAF = () => {
    const fns = rafQueue.splice(0, rafQueue.length);
    for (const fn of fns) fn();
  };
  return {
    T: ctx.__T, fetchLog, intervals, pluginsSecEl, summaryStatEl,
    getBodyWrites: () => bodyInnerHTMLWrites,
    getPluginSecWrites: () => pluginsSecInnerHTMLWrites,
    resolvePlugins: () => { const fn = pendingPluginsResolve; pendingPluginsResolve = null; if (fn) fn(); },
    hasPendingPlugins: () => !!pendingPluginsResolve,
    resolveSuper: () => { const fn = pendingSuperResolve; pendingSuperResolve = null; if (fn) fn(); },
    setPluginsResp: (r, etag) => { pluginsResp = r; if (etag) pluginsEtag = etag; },
    setPluginsMode: (m) => { pluginsMode = m; },
    tick, flushRAF,
  };
}

(async () => {
  // A) Cold openAuto("integrations") renders built-in integrations immediately while /api/super/plugins is still pending,
  //    then incrementally patches ONLY #int-plugins-sec when /api/super/plugins resolves.
  const h = makeHarness();
  h.T.setSup({ plugins_summary: { total: 2, running: 2, stopped: 0, error: 0 } });
  h.T.setView("auto");
  h.T.setAutoTab("integrations");
  h.intervals.length = 0;
  h.T.openAuto();
  await h.tick();

  assert.equal(h.hasPendingPlugins(), true, "/api/super/plugins must still be pending");
  const body = h.T.getBody();
  assert.equal(body.classList.contains("is-integrations"), true, "built-in integrations must mount immediately without waiting for plugins");
  assert.ok(!body.innerHTML.includes('id="peer-int-card"'), "the retired integration must stay absent");
  assert.ok(body.innerHTML.includes("飞书机器人"), "built-in integration card must already be rendered");
  assert.ok(body.innerHTML.includes("data-plugins-loading"), "local plugins area must show lightweight loading placeholder while pending");
  assert.equal(h.intervals.length, 1, "openAuto(integrations) must register one polling timer");
  assert.ok(h.intervals[0] >= 20000 && h.intervals[0] <= 30000, "integrations polling interval must be 20-30s, got " + h.intervals[0]);

  const bodyWritesBeforePlugins = h.getBodyWrites();
  const secWritesBeforePlugins = h.getPluginSecWrites();

  // Resolve slow /api/super/plugins -> must patch ONLY #int-plugins-sec, NOT rewrite full #auto-body!
  h.resolvePlugins();
  await h.tick();

  assert.equal(h.getBodyWrites(), bodyWritesBeforePlugins, "plugins arrival must NOT rewrite entire #auto-body");
  assert.equal(h.getPluginSecWrites(), secWritesBeforePlugins + 1, "plugins arrival must incrementally patch #int-plugins-sec");
  assert.ok(h.pluginsSecEl.innerHTML.includes('data-plugin-card="alpha"'), "patched section must include alpha plugin card");
  assert.ok(h.pluginsSecEl.innerHTML.includes('data-plugin-card="beta"'), "patched section must include beta plugin card");
  assert.ok(!h.pluginsSecEl.innerHTML.includes("data-plugins-loading"), "loading placeholder must be cleared once plugins arrive");

  // B) Revisit from another tab renders cached plugins in Frame 0 (no loading placeholder flash),
  //    then incrementally updates #int-plugins-sec when refreshed plugins change.
  h.T.setAutoTab("memory");
  body._renderedTab = "memory";
  h.setPluginsResp({
    plugins: [
      { id: "alpha", name: "Alpha Service", kind: "service", version: "1.2.0", state: "connected", enabled: true, summary: "运行正常", capabilities: { toggle: true } },
      { id: "beta", name: "Beta Bridge", kind: "bridge", version: "0.9.0", state: "error", enabled: true, summary: "连接失败", capabilities: { toggle: true } },
    ],
    errors: [],
    summary: { total: 2, running: 1, stopped: 0, error: 1 },
  }, '"plg-v2"');
  h.T.setAutoTab("integrations");
  h.T.openAuto();
  // Frame 0 synchronous render from cache!
  assert.ok(body.innerHTML.includes('data-plugin-card="alpha"'), "revisit must render cached plugins synchronously in Frame 0");
  assert.ok(!body.innerHTML.includes("data-plugins-loading"), "revisit with cached plugins must not flash loading placeholder");
  h.flushRAF();
  await h.tick();
  assert.equal(h.hasPendingPlugins(), true, "background refresh for plugins must be in flight");
  const writesBeforeDelta = h.getBodyWrites();
  const secBeforeDelta = h.getPluginSecWrites();
  h.resolvePlugins();
  await h.tick();
  assert.equal(h.getBodyWrites(), writesBeforeDelta, "plugins state delta must not rebuild entire #auto-body");
  assert.equal(h.getPluginSecWrites(), secBeforeDelta + 1, "plugins state delta must patch #int-plugins-sec incrementally");
  assert.ok(h.pluginsSecEl.innerHTML.includes("连接失败"), "incremental patch must reflect updated plugin error state");

  // C) warmAutoIntegrations() resolves on integrations without waiting for slow /api/super/plugins.
  const hWarm = makeHarness();
  const warmP = hWarm.T.warmAutoIntegrations();
  await hWarm.tick();
  assert.equal(hWarm.hasPendingPlugins(), true, "warmAutoIntegrations must launch plugins fetch in background");
  const warmRes = await warmP;
  assert.ok(warmRes && warmRes.intData, "warmAutoIntegrations must resolve as soon as integrations finish");
  assert.equal(hWarm.hasPendingPlugins(), true, "warmAutoIntegrations resolved while /api/super/plugins was still pending");
  hWarm.resolvePlugins();
  await hWarm.tick();
  assert.ok(hWarm.T.autoCache.integrations.pluginsData?.plugins?.length === 2, "background plugins fetch updates autoCache.integrations once finished");

  // D) boot() on #/auto + tab=integrations eagerly warms integrations BEFORE /api/super finishes and BEFORE route().
  const hBootAuto = makeHarness({ initialHash: "#/auto", initialAutoTab: "integrations", holdSuper: true });
  const bootP = hBootAuto.T.boot();
  await hBootAuto.tick();
  assert.ok(hBootAuto.fetchLog.includes("/api/super/integrations"), "boot on #/auto+integrations must warm /api/super/integrations before route()");
  assert.ok(!hBootAuto.fetchLog.includes("/api/super/peers"), "boot must not query the retired API");
  assert.ok(hBootAuto.fetchLog.includes("/api/super/plugins"), "boot on #/auto+integrations must warm /api/super/plugins before route()");
  hBootAuto.resolveSuper();
  hBootAuto.resolvePlugins();
  await bootP;

  // Contrast: boot() on #/calico must NOT eagerly block/request integrations before route().
  const hBootCalico = makeHarness({ initialHash: "#/calico", initialAutoTab: "integrations", holdSuper: true });
  const bootCalicoP = hBootCalico.T.boot();
  await hBootCalico.tick();
  assert.ok(!hBootCalico.fetchLog.includes("/api/super/integrations"), "boot on #/calico must not eagerly warm integrations before route()");
  hBootCalico.resolveSuper();
  hBootCalico.resolvePlugins();
  await bootCalicoP;

  console.log("ALL AUTO INTEGRATIONS DECOUPLED RENDER & BOOT WARMUP CONTRACTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node decoupled integrations contract failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL AUTO INTEGRATIONS DECOUPLED RENDER & BOOT WARMUP CONTRACTS PASSED") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
