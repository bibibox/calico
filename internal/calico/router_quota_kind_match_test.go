package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"
)

func writeTestQuotaBridgePlugin(t *testing.T, calicoDir, id, binPath, detectAs, quotaKind, statusJSON string) {
	t.Helper()
	plugDir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	agentObj := map[string]any{
		"id":       id,
		"protocol": "tui",
		"command":  binPath,
	}
	if detectAs != "" {
		agentObj["detect_as"] = detectAs
	}
	if quotaKind != "" {
		agentObj["quota_kind"] = quotaKind
	}
	manifest := map[string]any{
		"schema_version": 2,
		"id":             id,
		"name":           "Bridge " + id,
		"description":    "Generic TUI proxy bridge plugin for quota matching tests",
		"kind":           "bridge",
		"version":        "1.0.0",
		"agent":          agentObj,
	}
	if statusJSON != "" {
		statusScript := filepath.Join(plugDir, "status.sh")
		scriptBody := "#!/bin/sh\ncat <<'JSON'\n" + statusJSON + "\nJSON\n"
		if err := writeExecFile(statusScript, []byte(scriptBody), 0o700); err != nil {
			t.Fatal(err)
		}
		manifest["status_cmd"] = []string{"${PLUGIN_DIR}/status.sh"}
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeTestQuotaServicePlugin(t *testing.T, calicoDir, id, name, statusJSON string) {
	t.Helper()
	plugDir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statusScript := filepath.Join(plugDir, "status.sh")
	scriptBody := "#!/bin/sh\ncat <<'JSON'\n" + statusJSON + "\nJSON\n"
	if err := writeExecFile(statusScript, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"schema_version": 2,
		"id":             id,
		"name":           name,
		"description":    "Generic gateway service plugin for quota matching tests",
		"kind":           "service",
		"version":        "1.0.0",
		"status_cmd":     []string{"${PLUGIN_DIR}/status.sh"},
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newQuotaMatchTestServer(t *testing.T, dir string, st *State) (*Server, *Super, *LocalPluginManager, *quotaManager) {
	t.Helper()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	pm := newLocalPluginManager(dir, dir, nil, nil, nil)
	qm := newQuotaManager(dir, dir)
	qm.pluginMgr = pm
	qm.retryBackoff = 5 * time.Millisecond

	sup := &Super{
		db:      db,
		st:      st,
		dir:     dir,
		plugins: pm,
		subs:    map[chan struct{}]bool{},
	}
	srv := &Server{
		token:    "tok",
		home:     dir,
		dataDir:  dir,
		quotaDir: dir,
		sup:      sup,
		quota:    qm,
		herdr:    newHerdr(filepath.Join(dir, "missing.sock"), "hub", dir),
		web:      fstest.MapFS{"index.html": {Data: []byte("ok")}, "app.js": {Data: []byte("")}, "app.css": {Data: []byte("")}},
	}
	sup.s = srv
	return srv, sup, pm, qm
}

func TestRouterQuotaKindMatchNativeEngines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapperBin := writeExecutable(t, binDir, "proxy-claude-cli", "#!/bin/sh\nexit 0\n")

	// Installing an unrelated detect_as=claude proxy plugin must NEVER hijack native claude's quota_kind.
	writeTestQuotaBridgePlugin(t, dir, "proxy-claude", wrapperBin, "claude", "", `{
		"state": "ready",
		"quota": {
			"kind": "shared-gw",
			"name": "Shared Gateway",
			"status": "ok",
			"windows": [{"id": "5h", "label": "5h", "remaining_pct": 88}]
		}
	}`)

	st := defaultState(dir)
	st.Settings.RouterKind = "claude"
	srv, sup, _, qm := newQuotaMatchTestServer(t, dir, st)
	qm.detect = func() []string { return []string{"claude"} }
	qm.collectors["claude"] = func(ctx context.Context) AgentQuota {
		return AgentQuota{
			Kind: "claude", Name: "Claude Code", Plan: "API / 网关模式", Status: "degraded",
			Source: "auth-status", Note: "当前走 API 通道，无订阅周期窗口",
		}
	}
	_ = qm.Get(context.Background(), true)

	// 1. Live native claude stays on quota_kind="claude".
	sup.mu.Lock()
	sup.setRouterLaunch(routerLaunchOf(st.Settings))
	sup.mu.Unlock()
	v := srv.superStateWithLive(map[string]liveAgent{
		routerName: {Pane: "%1", Kind: "claude", Status: "idle"},
	})
	if v.Router.Kind != "claude" || v.Router.QuotaKind != "claude" || v.Router.Pending {
		t.Fatalf("native claude mismatch: %+v", v.Router)
	}

	// 2. Asleep antigravity normalizes quota_kind to canonical "agy", and live agy stays "agy".
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "antigravity"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	asleep := srv.superStateWithLive(nil)
	if asleep.Router.Kind != "antigravity" || asleep.Router.QuotaKind != "agy" {
		t.Fatalf("asleep antigravity mismatch: %+v", asleep.Router)
	}
	liveAgy := srv.superStateWithLive(map[string]liveAgent{
		routerName: {Pane: "%2", Kind: "agy", Status: "idle"},
	})
	if liveAgy.Router.Kind != "agy" || liveAgy.Router.QuotaKind != "agy" || liveAgy.Router.Pending {
		t.Fatalf("live agy mismatch: %+v", liveAgy.Router)
	}

	// 3. Live native codex stays on quota_kind="codex".
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "codex"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	liveCodex := srv.superStateWithLive(map[string]liveAgent{
		routerName: {Pane: "%3", Kind: "codex", Status: "idle"},
	})
	if liveCodex.Router.Kind != "codex" || liveCodex.Router.QuotaKind != "codex" || liveCodex.Router.Pending {
		t.Fatalf("live codex mismatch: %+v", liveCodex.Router)
	}
}

func TestRouterQuotaKindMatchDetectAsPluginSelfAndSharedProvider(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapperBin := writeExecutable(t, binDir, "generic-proxy-cli", "#!/bin/sh\nexit 0\n")

	// Case A: detect_as=claude plugin reporting quota under its own plugin ID (omitted quota.kind).
	writeTestQuotaBridgePlugin(t, dir, "self-claude-proxy", wrapperBin, "claude", "", `{
		"state": "ready",
		"quota": {
			"status": "ok",
			"plan": "Proxy Plan",
			"windows": [{"id": "5h", "label": "5h", "remaining_pct": 78}]
		}
	}`)

	// Case B: two detect_as bridge plugins whose status_cmd reports quota under a shared gateway kind (no explicit quota_kind in manifest).
	sharedStatus := `{
		"state": "ready",
		"quota": {
			"kind": "shared-gw",
			"name": "Shared Gateway",
			"status": "ok",
			"plan": "Gateway Pool",
			"pools": [
				{
					"group": "Claude Sonnet",
					"models": ["claude-sonnet-4-6"],
					"windows": [{"id": "daily", "label": "Daily", "remaining_pct": 64}]
				}
			]
		}
	}`
	writeTestQuotaBridgePlugin(t, dir, "gw-claude-proxy", wrapperBin, "claude", "", sharedStatus)
	writeTestQuotaBridgePlugin(t, dir, "gw-codex-proxy", wrapperBin, "codex", "", sharedStatus)

	// Case C: bridge plugin without status_cmd explicitly pointing quota_kind to an independent service plugin.
	writeTestQuotaBridgePlugin(t, dir, "split-claude-proxy", wrapperBin, "claude", "ext-gateway", "")
	writeTestQuotaServicePlugin(t, dir, "ext-gateway", "External Gateway", `{
		"state": "ready",
		"quota": {
			"status": "ok",
			"plan": "Shared Org",
			"windows": [{"id": "5h", "label": "5h", "remaining_pct": 52}]
		}
	}`)

	// Case D: bridge plugin without quota_kind or status_cmd, claimed via reverse quota.agent_kinds from a service plugin.
	writeTestQuotaBridgePlugin(t, dir, "rev-claude-proxy", wrapperBin, "claude", "", "")
	writeTestQuotaServicePlugin(t, dir, "rev-gateway", "Reverse Gateway", `{
		"state": "ready",
		"quota": {
			"kind": "rev-gateway",
			"agent_kinds": ["rev-claude-proxy"],
			"status": "ok",
			"windows": [{"id": "daily", "label": "Daily", "remaining_pct": 41}]
		}
	}`)

	st := defaultState(dir)
	st.Settings.RouterKind = "split-claude-proxy"
	srv, sup, pm, qm := newQuotaMatchTestServer(t, dir, st)
	qm.detect = func() []string { return []string{"claude"} }
	qm.collectors["claude"] = func(ctx context.Context) AgentQuota {
		return AgentQuota{
			Kind: "claude", Name: "Claude Code", Plan: "API / 网关模式", Status: "degraded",
			Source: "auth-status", Note: "当前走 API 通道，无订阅周期窗口",
		}
	}

	// Before any status_cmd probe runs, explicit quota_kind already resolves immediately.
	sup.mu.Lock()
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	liveClaude := map[string]liveAgent{
		routerName: {Pane: "%10", Kind: "claude", Status: "idle"},
	}
	preProbe := srv.superStateWithLive(liveClaude)
	if preProbe.Router.Kind != "claude" || preProbe.Router.Pending || preProbe.Router.QuotaKind != "ext-gateway" {
		t.Fatalf("explicit quota_kind pre-probe mismatch: %+v", preProbe.Router)
	}

	// Collect all plugin quotas + degraded native claude.
	snap := qm.Get(context.Background(), true)
	byKind := map[string]AgentQuota{}
	for _, ag := range snap.Agents {
		byKind[ag.Kind] = ag
	}
	if ag, ok := byKind["self-claude-proxy"]; !ok || ag.Status != "ok" || len(ag.Pools) != 1 || ag.Pools[0].Windows[0].RemainingPct != 78 {
		t.Fatalf("expected self-claude-proxy quota 78%%, got %+v", byKind["self-claude-proxy"])
	}
	if ag, ok := byKind["shared-gw"]; !ok || ag.Status != "ok" ||
		!slices.Contains(ag.AgentKinds, "gw-claude-proxy") || !slices.Contains(ag.AgentKinds, "gw-codex-proxy") {
		t.Fatalf("expected shared-gw quota to aggregate agent_kinds from both bridge plugins, got %+v", byKind["shared-gw"])
	}
	if ag, ok := byKind["ext-gateway"]; !ok || ag.Status != "ok" || !slices.Contains(ag.AgentKinds, "split-claude-proxy") {
		t.Fatalf("expected ext-gateway quota to record declared agent_kind split-claude-proxy, got %+v", byKind["ext-gateway"])
	}
	if ag, ok := byKind["rev-gateway"]; !ok || ag.Status != "ok" || !slices.Contains(ag.AgentKinds, "rev-claude-proxy") {
		t.Fatalf("expected rev-gateway quota to preserve reverse agent_kinds, got %+v", byKind["rev-gateway"])
	}
	if cl, ok := byKind["claude"]; !ok || cl.Status != "degraded" || len(cl.AgentKinds) != 0 {
		t.Fatalf("native degraded claude must remain untouched without proxy agent_kinds, got %+v", byKind["claude"])
	}

	// Verify OnWorkerSettled redirection via CollectPluginQuotaByKind for split-claude-proxy -> ext-gateway.
	pr, ok := pm.CollectPluginQuotaByKind(context.Background(), "split-claude-proxy", false, time.Now())
	if !ok || !pr.HasQuota || pr.Quota.Kind != "ext-gateway" || !slices.Contains(pr.Quota.AgentKinds, "split-claude-proxy") {
		t.Fatalf("CollectPluginQuotaByKind redirect mismatch: ok=%v pr=%+v", ok, pr)
	}

	// Verify GET /api/super resolves each detect_as plugin accurately while keeping router.kind="claude" & pending=false.
	checkKind := func(routerKind, wantQuotaKind string) {
		t.Helper()
		sup.mu.Lock()
		sup.st.Settings.RouterKind = routerKind
		sup.st.Settings.RouterModel = "claude-sonnet-4-6"
		sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
		sup.mu.Unlock()

		v := srv.superStateWithLive(liveClaude)
		if v.Router.Kind != "claude" {
			t.Fatalf("%s: detect_as live kind should remain claude, got %q", routerKind, v.Router.Kind)
		}
		if v.Router.Pending {
			t.Fatalf("%s: matching detect_as live pane should keep Pending=false", routerKind)
		}
		if v.Router.QuotaKind != wantQuotaKind {
			t.Fatalf("%s: QuotaKind = %q, want %q", routerKind, v.Router.QuotaKind, wantQuotaKind)
		}
	}
	checkKind("self-claude-proxy", "self-claude-proxy")
	checkKind("gw-claude-proxy", "shared-gw")
	checkKind("split-claude-proxy", "ext-gateway")
	checkKind("rev-claude-proxy", "rev-gateway")

	// Verify HTTP JSON payload on GET /api/super carries quota_kind cleanly (asleep path with gw-claude-proxy).
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "gw-claude-proxy"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super -> %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Router struct {
			Kind      string `json:"kind"`
			QuotaKind string `json:"quota_kind"`
		} `json:"router"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Router.Kind != "gw-claude-proxy" || payload.Router.QuotaKind != "shared-gw" {
		t.Fatalf("GET /api/super router JSON mismatch: %+v", payload.Router)
	}

	// Cold-start restart check: brand-new Server with nil quota & nil pluginMgr still recovers
	// gw-claude-proxy -> shared-gw immediately from persisted cache/quota.json.
	coldDB, err := openDB(filepath.Join(dir, "cold.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer coldDB.Close()
	coldState := defaultState(dir)
	coldState.Settings.RouterKind = "gw-claude-proxy"
	coldSup := &Super{db: coldDB, st: coldState, dir: dir, subs: map[chan struct{}]bool{}}
	coldSup.setRouterLaunch(routerLaunchOf(coldState.Settings))
	coldSrv := &Server{
		token:    "tok",
		home:     dir,
		dataDir:  dir,
		quotaDir: dir,
		sup:      coldSup,
		herdr:    newHerdr(filepath.Join(dir, "missing.sock"), "hub", dir),
	}
	coldSup.s = coldSrv
	coldView := coldSrv.superStateWithLive(liveClaude)
	if coldView.Router.Kind != "claude" || coldView.Router.QuotaKind != "shared-gw" || coldView.Router.Pending {
		t.Fatalf("cold-start server should recover quota_kind=shared-gw from disk cache, got %+v", coldView.Router)
	}
	if coldSrv.quota != nil {
		t.Fatalf("cold-start lookup must not lazily mutate Server.quota")
	}

	// Pending-config boundary: running gw-claude-proxy (live=claude) while user edited Settings.RouterKind=codex
	// without restarting yet must keep QuotaKind anchored to the actually running router ("shared-gw").
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "gw-claude-proxy"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.st.Settings.RouterKind = "codex"
	sup.mu.Unlock()
	pendingView := srv.superStateWithLive(liveClaude)
	if !pendingView.Router.Pending || pendingView.Router.QuotaKind != "shared-gw" {
		t.Fatalf("pending switch while gw-claude-proxy is still running must keep quota_kind=shared-gw and pending=true, got %+v", pendingView.Router)
	}

	// Mismatched live kind boundary: configured gw-claude-proxy (detect_as=claude) but pane is running codex
	// must NOT misattribute codex to shared-gw.
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "gw-claude-proxy"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	mismatchView := srv.superStateWithLive(map[string]liveAgent{
		routerName: {Pane: "%11", Kind: "codex", Status: "idle"},
	})
	if !mismatchView.Router.Pending || mismatchView.Router.QuotaKind != "codex" {
		t.Fatalf("mismatched live pane kind must fall back to live kind codex with pending=true, got %+v", mismatchView.Router)
	}

	// Built-in engine override with explicit quota_kind resolves to override quota_kind.
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "claude"
	sup.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"claude": {Command: wrapperBin, DetectAs: "claude", QuotaKind: "ext-gateway"},
	}
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	ovView := srv.superStateWithLive(liveClaude)
	if ovView.Router.Kind != "claude" || ovView.Router.QuotaKind != "ext-gateway" || ovView.Router.Pending {
		t.Fatalf("builtin EngineOverride quota_kind mismatch: %+v", ovView.Router)
	}
}

func TestRouterQuotaKindMatchUnavailableAndValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapperBin := writeExecutable(t, binDir, "untracked-proxy-cli", "#!/bin/sh\nexit 0\n")

	// Untracked detect_as=claude proxy with no quota_kind and no status_cmd.
	writeTestQuotaBridgePlugin(t, dir, "untracked-proxy", wrapperBin, "claude", "", "")

	// Degraded upstream proxy reporting status=degraded with no rolling windows.
	writeTestQuotaBridgePlugin(t, dir, "degraded-proxy", wrapperBin, "claude", "", `{
		"state": "ready",
		"quota": {
			"kind": "degraded-gw",
			"name": "Degraded Gateway",
			"status": "degraded",
			"plan": "Pay-as-you-go",
			"note": "No rolling quota window"
		}
	}`)

	st := defaultState(dir)
	st.Settings.RouterKind = "untracked-proxy"
	srv, sup, _, qm := newQuotaMatchTestServer(t, dir, st)
	qm.detect = func() []string { return []string{"claude"} }
	qm.collectors["claude"] = func(ctx context.Context) AgentQuota {
		return AgentQuota{
			Kind: "claude", Name: "Claude Code", Plan: "Pro", Status: "ok", Source: "statusline",
			Pools: []QuotaPool{{Windows: []QuotaWindow{{ID: "5h", Label: "5h", RemainingPct: 50}}}},
		}
	}
	_ = qm.Get(context.Background(), true)

	liveClaude := map[string]liveAgent{
		routerName: {Pane: "%20", Kind: "claude", Status: "idle"},
	}

	// Even when native claude has live 50% quota, untracked detect_as=claude proxy MUST resolve
	// to its own untracked kind so the UI renders an honest dashed unknown ring instead of 50%.
	sup.mu.Lock()
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	vUntracked := srv.superStateWithLive(liveClaude)
	if vUntracked.Router.Kind != "claude" || vUntracked.Router.QuotaKind != "untracked-proxy" || vUntracked.Router.Pending {
		t.Fatalf("untracked proxy should stay isolated from native claude quota, got %+v", vUntracked.Router)
	}

	// Degraded upstream gateway resolves to degraded-gw (which has no ok pools -> dashed ring).
	sup.mu.Lock()
	sup.st.Settings.RouterKind = "degraded-proxy"
	sup.setRouterLaunch(routerLaunchOf(sup.st.Settings))
	sup.mu.Unlock()
	vDegraded := srv.superStateWithLive(liveClaude)
	if vDegraded.Router.Kind != "claude" || vDegraded.Router.QuotaKind != "degraded-gw" || vDegraded.Router.Pending {
		t.Fatalf("degraded proxy mismatch: %+v", vDegraded.Router)
	}

	// Validation guardrails reject reserved/invalid quota_kind values.
	if err := validateOptionalQuotaKind("all"); err == nil {
		t.Fatal("expected reserved quota_kind \"all\" to be rejected")
	}
	if err := validateOptionalQuotaKind("bad kind!"); err == nil {
		t.Fatal("expected invalid quota_kind with spaces/punctuation to be rejected")
	}
	if err := validateOptionalQuotaKind("antigravity"); err != nil || normalizeOptionalQuotaKind("antigravity") != "agy" {
		t.Fatalf("expected antigravity alias to normalize to agy, err=%v got=%q", err, normalizeOptionalQuotaKind("antigravity"))
	}
	if _, err := normalizeAndValidateEngineOverrides(map[string]EngineLaunchOverride{
		"claude": {Command: wrapperBin, QuotaKind: "shell"},
	}); err == nil {
		t.Fatal("expected EngineLaunchOverride with reserved quota_kind to fail validation")
	}
}

func TestRouterQuotaKindMatchWebContracts(t *testing.T) {
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const files = ["web/quota.js", "web/cache.js", "web/js/06-calico-asks-compose.js", "web/js/03-calico-header.js"];

function makeClassList() {
  const s = new Set();
  return {
    add: (...xs) => xs.forEach((x) => s.add(x)),
    remove: (...xs) => xs.forEach((x) => s.delete(x)),
    toggle: (x, force) => {
      if (force === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; }
      if (force) s.add(x); else s.delete(x);
      return !!force;
    },
    contains: (x) => s.has(x),
  };
}

function makeEl(id = "") {
  const styles = new Map(), attrs = new Map(), ls = new Map();
  let popOpen = false;
  return {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
    classList: makeClassList(),
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
    },
    addEventListener(t, fn) { if (!ls.has(t)) ls.set(t, []); ls.get(t).push(fn); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; },
    hidePopover() { popOpen = false; },
    getBoundingClientRect() { return { left: 12, right: 44, top: 700, bottom: 732, width: 32, height: 32 }; },
    focus() {},
    contains() { return false; },
  };
}

function runSuite(label, quotaPath, cachePath, appPath, headerPath) {
  const quotaSrc = fs.readFileSync(quotaPath, "utf8");
  const cacheSrc = fs.readFileSync(cachePath, "utf8");
  const appSrc = fs.readFileSync(appPath, "utf8");
  const headerSrc = fs.readFileSync(headerPath, "utf8");

  assert.ok(appSrc.includes("r.quota_kind || liveKind"), label + ": routerQuotaContext must prefer r.quota_kind");
  assert.ok(headerSrc.includes('sup.router.quota_kind = ""'), label + ": engine switches must clear stale optimistic quota_kind");

  // 1. Test web/cache.js retains router.quota_kind across instant-cache serialization.
  const cacheCtx = { console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, window: {} };
  vm.createContext(cacheCtx);
  vm.runInContext(cacheSrc, cacheCtx);
  const compact = cacheCtx.window.__calicoCache.compactPayload({
    router: { alive: true, status: "idle", kind: "claude", quota_kind: "shared-gw", model: "claude-sonnet-4-6" },
    entries: [],
    workers: [],
    pending: [],
    pinned: [],
  }, { ok: true, agents: [], shells: [], machines: [] });
  assert.strictEqual(compact.sup.router.kind, "claude", label + ": cache must preserve router.kind");
  assert.strictEqual(compact.sup.router.quota_kind, "shared-gw", label + ": cache must preserve router.quota_kind");

  // 1b. Directly execute resolveActiveQuotaContext from source to verify router quota_kind preference
  // and that proxy quota_kind != liveKind avoids polluting model selection with native claude defaults.
  const fnStart = appSrc.indexOf("function resolveActiveQuotaContext()");
  const fnEnd = appSrc.indexOf("function syncQuotaContext()", fnStart);
  assert.ok(fnStart >= 0 && fnEnd > fnStart, label + ": resolveActiveQuotaContext must exist");
  const fnSrc = appSrc.slice(fnStart, fnEnd);
  let warmedKinds = [];
  const resolveHarness = {
    view: "calico",
    current: "",
    extCur: "",
    ROUTER: "calico",
    sup: { router: { alive: true, kind: "claude", quota_kind: "shared-gw", model: "" } },
    modelInfoResolved: { "claude@": { default: "claude-native-default" }, "agy@": { default: "gemini-4-default" } },
    modelInfo: {},
    cachePreAuth: false,
    targetExpanded: false,
    activeWorkerKey: "",
    chpSettingsBase: null,
    chpUseSettingsBase: () => false,
    targetOverrideFlags: () => ({ kindChanged: false, modelChanged: false, effortChanged: false, t: {} }),
    find: () => null,
    isWorker: () => false,
    hubOf: () => false,
    modelsFor: (k) => { warmedKinds.push(k); return Promise.resolve(); },
    syncQuotaContext: () => {},
  };
  vm.createContext(resolveHarness);
  vm.runInContext(fnSrc + "\nthis.__resolve = resolveActiveQuotaContext;", resolveHarness);

  // Proxy router (kind=claude via detect_as, quota_kind=shared-gw, empty model) uses shared-gw and does NOT substitute native claude default model.
  const proxyCtx = resolveHarness.__resolve();
  assert.strictEqual(proxyCtx.kind, "shared-gw", label + ": resolveActiveQuotaContext must prefer router.quota_kind");
  assert.strictEqual(proxyCtx.model, "", label + ": proxy router must not substitute native detect_as default model");
  assert.deepStrictEqual(warmedKinds, [], label + ": proxy router must not warm native detect_as models");

  // Native router (kind=agy, quota_kind=agy, empty model) continues to resolve native default model.
  resolveHarness.sup = { router: { alive: true, kind: "agy", quota_kind: "agy", model: "" } };
  const nativeCtx = resolveHarness.__resolve();
  assert.strictEqual(nativeCtx.kind, "agy");
  assert.strictEqual(nativeCtx.model, "gemini-4-default", label + ": native router must keep default model lookup");

  // Router pane view also prefers sup.router.quota_kind over v.kind.
  resolveHarness.view = "pane";
  resolveHarness.current = "%1";
  resolveHarness.sup = { router: { alive: true, kind: "claude", quota_kind: "shared-gw", model: "model-alpha" } };
  resolveHarness.find = () => ({ is_agent: true, name: "calico", kind: "claude", machine: "" });
  const paneCtx = resolveHarness.__resolve();
  assert.strictEqual(paneCtx.kind, "shared-gw", label + ": router pane view must prefer router.quota_kind");
  assert.strictEqual(paneCtx.model, "model-alpha");

  // 2. Test quota.js matching and ring rendering across all 3 scenarios.
  const els = new Map();
  const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
  const doc = {
    querySelector: (sel) => getEl(sel),
    querySelectorAll: () => [],
    createElement: (t) => makeEl(t),
    body: { append() {} },
    addEventListener() {},
  };
  const qCtx = {
    console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: (q) => q === "position-area: block-start" },
    matchMedia: () => ({ matches: false }),
    document: doc,
    window: { innerWidth: 1280, innerHeight: 800, addEventListener() {} },
  };
  vm.createContext(qCtx);
  vm.runInContext(quotaSrc, qCtx);
  const Q = qCtx.window.__calicoQuota;

  const nowMs = Date.now();
  const iso = (deltaMs) => new Date(nowMs + deltaMs).toISOString();
  const snap = {
    updated_at: iso(-60 * 1000),
    agents: [
      {
        kind: "agy", name: "Antigravity", plan: "Pro", status: "ok", updated_at: iso(-60 * 1000),
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80, resets_at: iso(3 * 3600 * 1000) }] }],
      },
      {
        kind: "claude", name: "Claude Code", plan: "API / 网关模式", status: "degraded", updated_at: iso(-60 * 1000),
        note: "当前走 API 通道，无订阅周期窗口",
      },
      {
        kind: "self-claude-proxy", name: "Self Proxy", plan: "Proxy Plan", status: "ok", source: "plugin", updated_at: iso(-60 * 1000),
        pools: [{ group: "", windows: [{ id: "5h", label: "5h", remaining_pct: 78, resets_at: iso(4 * 3600 * 1000) }] }],
      },
      {
        kind: "shared-gw", name: "Shared Gateway", plan: "Gateway Pool", status: "ok", source: "plugin",
        agent_kinds: ["gw-claude-proxy", "gw-codex-proxy"],
        display: { model_scoped: true, default: [{ pool: 1, window: 0 }], models: {
          "model-alpha": { scoped: true, windows: [{ pool: 0, window: 0 }] },
          "model-beta": { scoped: true, windows: [{ pool: 1, window: 0 }] },
        } },
        updated_at: iso(-60 * 1000),
        pools: [
          { group: "Model Alpha", models: ["model-alpha"], windows: [{ id: "daily-a", label: "日限额", remaining_pct: 85, resets_at: iso(15 * 3600 * 1000) }] },
          { group: "Model Beta", models: ["model-beta"], windows: [{ id: "daily-b", label: "日限额", remaining_pct: 18, resets_at: iso(15 * 3600 * 1000) }] },
        ],
      },
      {
        kind: "degraded-gw", name: "Degraded Gateway", plan: "Pay-as-you-go", status: "degraded", source: "plugin",
        agent_kinds: ["degraded-proxy"],
        updated_at: iso(-60 * 1000),
        note: "上游无周期额度",
      },
      {
        kind: "err-gw", name: "Error Gateway", status: "error", source: "plugin",
        agent_kinds: ["err-proxy"],
        updated_at: iso(-60 * 1000),
        note: "HTTP 503 Service Unavailable",
        link_text: "控制台 ↗",
        link_url: "https://console.example.com/quota",
      },
    ],
  };

  let curRouter = { alive: true, kind: "agy", quota_kind: "agy", model: "gemini-4" };
  const resolveRouterCtx = () => ({
    kind: curRouter.quota_kind || curRouter.kind,
    model: curRouter.model || "",
    machine: "",
    source: "router",
  });
  Q.init({ api: async () => snap, toast() {}, getContext: resolveRouterCtx });
  Q.onEvent(snap);

  // Scenario 1: Normal native engine (agy 80% ok; native degraded claude falls back to healthiest valid engine agy 80% with calm styling and explicit disclosure).
  assert.strictEqual(getEl("#nav-quota").hidden, false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), false, label + ": native agy must show solid ring");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), false, label + ": direct match must NOT carry is-fallback");
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80", label + ": native agy ring must show 80%");

  curRouter = { alive: true, kind: "claude", quota_kind: "claude", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, false, label + ": fallback engine available must keep ring visible");
  assert.strictEqual(getEl("#nav-quota").classList.contains("is-quota-fallback"), true, label + ": native degraded claude must mark fallback");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), true, label + ": fallback ring must carry calm is-fallback");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), false, label + ": fallback ring must NEVER activate is-low");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-exhausted"), false, label + ": fallback ring must NEVER activate is-exhausted");
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "兜底 agy 80%");
  assert.ok(getEl("#nav-quota").title.includes("Claude Code") && getEl("#nav-quota").title.includes("agy") && getEl("#nav-quota").title.includes("80%"));

  // Scenario 2a: Custom detect_as=claude plugin self-reporting quota (78%).
  curRouter = { alive: true, kind: "claude", quota_kind: "self-claude-proxy", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), false, label + ": self-reporting proxy must show solid ring");
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "78", label + ": self-reporting proxy must show 78%");

  // Scenario 2b: Custom detect_as=claude plugin reporting to shared-gw with model-aware pool matching.
  curRouter = { alive: true, kind: "claude", quota_kind: "shared-gw", model: "model-alpha" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), false, label + ": shared-gw must show solid ring");
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "85", label + ": shared-gw model-alpha must show 85%");

  curRouter = { alive: true, kind: "claude", quota_kind: "shared-gw", model: "model-beta" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "18", label + ": shared-gw model-beta must show 18%");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), true, label + ": 18% must activate low styling");

  // Scenario 2c: Cold-start / dispatch / worker fallback via agent_kinds (ctx.kind is plugin ID, quota entry is shared-gw).
  const sumAssoc = Q.summarizeQuota(snap, nowMs, { kind: "gw-claude-proxy", model: "model-alpha", source: "router" });
  assert.strictEqual(sumAssoc.known, true, label + ": agent_kinds fallback must match shared-gw");
  assert.strictEqual(sumAssoc.min, 85);
  assert.strictEqual(sumAssoc.bottleneck.kind, "shared-gw");

  // Scenario 3: Active proxy has no valid numeric quota:
  // 3a. With other valid engines present, falls back to the healthiest engine (agy 80%, not shared-gw 18%) with calm neutral styling and clear attribution.
  curRouter = { alive: true, kind: "claude", quota_kind: "untracked-proxy", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, false);
  assert.strictEqual(getEl("#nav-quota").classList.contains("is-quota-fallback"), true);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), true);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-exhausted"), false);
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "兜底 agy 80%");
  assert.ok(getEl("#nav-quota").title.includes("untracked-proxy 未接入额度") && getEl("#nav-quota").title.includes("agy"));

  curRouter = { alive: true, kind: "claude", quota_kind: "degraded-gw", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), true);
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80");
  assert.ok(getEl("#nav-quota").title.includes("Degraded Gateway") && getEl("#nav-quota").title.includes("agy") && !getEl("#nav-quota").title.includes("无额度"));

  curRouter = { alive: true, kind: "claude", quota_kind: "err-gw", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), true);
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80");
  assert.ok(getEl("#nav-quota").title.includes("Error Gateway 暂未获取到额度") && getEl("#nav-quota").title.includes("agy") && !getEl("#nav-quota").title.includes("无额度"));

  // 3b. When NO engine in the snapshot has valid numeric quota, hide footer/rail ring triggers and keep calm status labels.
  const noValidSnap = {
    updated_at: iso(-60 * 1000),
    agents: [snap.agents[1], snap.agents[4], snap.agents[5]],
  };
  Q.onEvent(noValidSnap);

  curRouter = { alive: true, kind: "claude", quota_kind: "untracked-proxy", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, true, label + ": untracked proxy with zero valid siblings must hide #nav-quota");
  assert.strictEqual(getEl("#rail-quota").hidden, true, label + ": untracked proxy with zero valid siblings must hide #rail-quota");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), true);
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "0");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "未接入");

  curRouter = { alive: true, kind: "claude", quota_kind: "degraded-gw", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, true, label + ": degraded upstream with zero valid siblings must hide #nav-quota");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), true);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unavailable"), false);
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "无周期额度");

  const sumDegAssoc = Q.summarizeQuota(noValidSnap, nowMs, { kind: "degraded-proxy", model: "sonnet", source: "router" });
  assert.strictEqual(sumDegAssoc.known, false, label + ": degraded agent_kinds association with zero valid siblings must stay unknown");
  assert.strictEqual(sumDegAssoc.fallback, false);
  assert.strictEqual(sumDegAssoc.level, "unknown");
  assert.strictEqual(sumDegAssoc.muted, false);
  assert.strictEqual(sumDegAssoc.shortLabel, "无周期额度");
  assert.ok(sumDegAssoc.tooltip.includes("Degraded Gateway") && !sumDegAssoc.tooltip.includes("无额度"), label + ": tooltip should name matched degraded provider without saying 无额度");

  curRouter = { alive: true, kind: "claude", quota_kind: "err-gw", model: "sonnet" };
  Q.onContextChange();
  assert.strictEqual(getEl("#nav-quota").hidden, true, label + ": error upstream with zero valid siblings must hide #nav-quota");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), true);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unavailable"), true);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-exhausted"), false, label + ": error upstream must never look exhausted");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "暂未获取");
  assert.strictEqual(getEl("#chp-quota-sub").classList.contains("is-muted"), true);
  assert.ok(getEl("#nav-quota").title.includes("Error Gateway 暂未获取到额度") && !getEl("#nav-quota").title.includes("无额度") && !getEl("#nav-quota").title.includes("0%"));

  const sumErrAssoc = Q.summarizeQuota(noValidSnap, nowMs, { kind: "err-proxy", model: "sonnet", source: "router" });
  assert.strictEqual(sumErrAssoc.known, false, label + ": error agent_kinds association with zero valid siblings must stay unknown");
  assert.strictEqual(sumErrAssoc.fallback, false);
  assert.strictEqual(sumErrAssoc.level, "unknown");
  assert.strictEqual(sumErrAssoc.muted, true);
  assert.strictEqual(sumErrAssoc.unavailableKind, "error");
  assert.strictEqual(sumErrAssoc.shortLabel, "暂未获取");
}

runSuite("web", ...files);
console.log("router quota kind match web contracts ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("router quota kind match web contracts failed: %v\n%s", err, string(out))
	}
}
