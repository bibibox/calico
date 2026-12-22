package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAutoSettingsTabZeroFlashContracts locks the anti-white-flash SWR contracts
// for Automation -> Settings (and sibling tab same-tab revalidation under
// #auto-body.is-gm-panel-in):
//  1. Warm switch to Settings uses the unified computeSettingsSig() on both Frame 0
//     cache paint and Frame 1 SWR loadAuto(), resulting in 0 redundant DOM rebuilds
//     on 304 Not Modified or unchanged payload.
//  2. Same-tab SWR DOM updates clear .is-gm-panel-in BEFORE writing #auto-body.innerHTML,
//     preventing newly mounted children from snapping back to opacity: 0 inside the
//     240ms tab-enter animation window across all Automation tabs.
//  3. Cold switch to Settings keeps previous tab DOM intact (never clears to blank),
//     does not block on slow local/remote /api/agent-plugins, and patches newly
//     arrived plugins in-place without tearing down #settings-form.
//  4. POST /api/super/settings responses (which omit router_dir/hook_key/bin) merge
//     losslessly into autoCache.settings and preserve signature parity on revisit.
//  5. Boot on #/auto+settings eagerly warms /api/super/settings before route(),
//     renderTarget(true) seeds autoCache.settings, and mountSettingsView binds
//     #settings-form synchronously before first paint.
func TestAutoSettingsTabZeroFlashContracts(t *testing.T) {
	t.Parallel()

	// 1) Static contracts.
	mustRead := func(rel ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, rel...)...))
		if err != nil {
			t.Fatalf("read %v: %v", rel, err)
		}
		return string(b)
	}
	autoJS := mustRead("web", "js", "07a-automation.js")
	setJS := mustRead("web", "js", "10-inbox-timers-settings.js")
	bootJS := mustRead("web", "js", "20-input-menus-boot.js")

	for _, needle := range []string{
		"function cacheSettingsData(",
		"function fetchSettingsCached()",
		"function computeSettingsSig(",
		"function computeSettingsPlgSig(",
		"function mountSettingsView(",
		"function patchSettingsPluginsInPlace(",
		`else if (body._renderedTab === tab) gmIn(body, "");`,
	} {
		if !strings.Contains(autoJS, needle) {
			t.Fatalf("web/js/07a-automation.js missing %q", needle)
		}
	}
	if strings.Contains(autoJS, "body._settingsSig = JSON.stringify(r);") {
		t.Fatal("renderAutoTabFromCache regressed to mismatched raw JSON.stringify(r) _settingsSig")
	}
	if strings.Contains(autoJS, `loadAgentPlugins("", true)`) || strings.Contains(autoJS, `loadAgentPlugins(wm, true)`) {
		t.Fatal("loadAuto(settings) regressed to blocking forced loadAgentPlugins(..., true)")
	}
	if strings.Contains(setJS, `setTimeout(() => bindSettings($("#settings-form")));`) {
		t.Fatal("settingsHTML regressed to deferred setTimeout(bindSettings) post-paint bind")
	}
	if !strings.Contains(bootJS, `else if (autoTab === "settings") fetchSettingsCached()`) {
		t.Fatal("20-input-menus-boot.js missing early settings warmup in boot()")
	}

	// 2) Behavioral Node VM contracts against assembled web/app.js.
	requireNode(t)

	script := `
const assert = require("node:assert/strict");
const vm = require("node:vm");
const { readWebAppJS, readWebAppPanelsJS } = require("./scripts/web-bundle.cjs");
const appSrc = readWebAppJS(".");
const panelsSrc = readWebAppPanelsJS(".");

function makeClassList() {
  const s = new Set();
  return {
    add(...xs) { xs.forEach((x) => x && s.add(x)); },
    remove(...xs) { xs.forEach((x) => s.delete(x)); },
    toggle(x, f) {
      if (f === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; }
      if (f) { s.add(x); return true; }
      s.delete(x);
      return false;
    },
    contains(x) { return s.has(x); },
  };
}

function makeHarness({
  initialHash = "#/auto",
  initialAutoTab = "memory",
  holdSuper = false,
  holdLocalPlugins = false,
  holdRemotePlugins = false,
  holdSettings = false,
  withRealForm = false,
} = {}) {
  const storage = new Map([["calico.autoTab", JSON.stringify(initialAutoTab)]]);
  const elements = new Map();
  const fetchLog = [];
  const bodyWriteEvents = [];
  const timeoutQueue = [];
  let timerSeq = 0;

  let settingsResp = {
    settings: {
      router_kind: "claude",
      router_model: "claude-sonnet-4",
      router_effort: "medium",
      router_args: [],
      router_fallback_kind: "",
      router_fallback_model: "",
      worker_kind: "codex",
      worker_model: "gpt-5",
      worker_effort: "medium",
      worker_machine: "",
      worker_cwd: "~",
      reply_chars: 200,
      stall_minutes: 10,
      rotate_pct: 60,
      dream_at: "04:00",
      notify_level: "quiet",
      paused: false,
      ask_permissions: false,
    },
    policies: [],
    hook_key: "hk-1",
    router_dir: "/home/dev/.calico",
    bin: "calico",
  };
  let settingsEtag = '"set-v1"';
  let localPluginsResp = { dir: "~/.calico/agents", plugins: [], errors: [] };
  let remotePluginsResp = { dir: "~/.calico/agents", plugins: [], errors: [] };

  let pendingSuperResolve = null;
  let pendingSettingsResolve = null;
  let pendingLocalPluginsResolve = null;
  let pendingRemotePluginsResolve = null;

  function makeEl(id, tag = "DIV") {
    const attrs = new Map();
    const qs = Object.create(null);
    const el = {
      id, tagName: tag, hidden: false, open: false, disabled: false, checked: false,
      value: "", textContent: "", placeholder: "", _html: "", _qs: qs,
      style: { setProperty() {}, removeProperty() {} },
      dataset: {},
      classList: makeClassList(),
      children: [],
      options: [],
      selectedOptions: [],
      scrollTop: 0, scrollHeight: 0, clientHeight: 600, clientWidth: 1000, offsetWidth: 800,
      isConnected: true,
      parentNode: null,
      get innerHTML() { return this._html; },
      set innerHTML(v) {
        this._html = String(v);
        if (id === "#auto-body") {
          bodyWriteEvents.push({
            html: this._html,
            hadPanelIn: this.classList.contains("is-gm-panel-in"),
            tab: this._renderedTab || "",
          });
          if (withRealForm && this._html.includes('id="settings-form"')) {
            elements.set("#settings-form", makeSettingsForm(this._html));
          }
        }
      },
      addEventListener() {}, removeEventListener() {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      querySelector(sel) {
        if (Object.prototype.hasOwnProperty.call(qs, sel)) return qs[sel];
        const child = makeEl(id + ":" + sel);
        qs[sel] = child;
        return child;
      },
      querySelectorAll() { return []; },
      closest() { return null; },
      contains() { return false; },
      append() {}, appendChild() {}, insertBefore() {}, remove() {}, after() {}, insertAdjacentHTML() {},
      focus() {}, blur() {}, click() {}, scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 600, left: 0, right: 1000, height: 600, width: 1000 }),
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  function makeSelect(name, val) {
    const sel = makeEl(name, "SELECT");
    sel.name = name;
    sel.value = val;
    sel.dataset = { value: val };
    sel.options = [{ value: val, textContent: val || "默认", dataset: {} }];
    sel.selectedOptions = [sel.options[0]];
    sel.closest = () => makeEl(name + ":label", "LABEL");
    return sel;
  }

  function makeSettingsForm(html) {
    const form = makeEl("#settings-form", "FORM");
    const box = makeEl("#eng-plugins-box", "DIV");
    const mBox = html.match(/<div id="eng-plugins-box">([\s\S]*?)<\/div>/);
    box._html = mBox ? mBox[1] : "";
    const dirPill = makeEl(".eng-dir-pill", "CODE");
    dirPill.textContent = "~/.calico/agents";
    const s = settingsResp.settings;
    form.router_kind = makeSelect("router_kind", s.router_kind || "claude");
    form.router_model = makeSelect("router_model", s.router_model || "");
    form.router_effort = makeSelect("router_effort", s.router_effort || "");
    form.router_fallback = makeSelect("router_fallback", "");
    form.router_args = makeEl("router_args", "INPUT");
    form.worker_kind = makeSelect("worker_kind", s.worker_kind || "codex");
    form.worker_model = makeSelect("worker_model", s.worker_model || "");
    form.worker_effort = makeSelect("worker_effort", s.worker_effort || "");
    form.worker_cwd = makeEl("worker_cwd", "INPUT");
    form.worker_cwd.value = s.worker_cwd || "~";
    form.worker_cwd.parentNode = makeEl("cwd-parent", "LABEL");
    form.rotate_pct = makeSelect("rotate_pct", String(s.rotate_pct || 60));
    form.dream_at = makeSelect("dream_at", s.dream_at || "04:00");
    form.notify_level = makeSelect("notify_level", s.notify_level || "quiet");
    form.reply_chars = makeEl("reply_chars", "INPUT");
    form.reply_chars.value = String(s.reply_chars || 200);
    form.stall_minutes = makeEl("stall_minutes", "INPUT");
    form.stall_minutes.value = String(s.stall_minutes || 0);
    form.bypass = makeEl("bypass", "INPUT");
    form.bypass.checked = !s.ask_permissions;
    form.paused = makeEl("paused", "INPUT");
    form.paused.checked = !!s.paused;
    form._pluginsBox = box;
    form._dirPill = dirPill;
    form.querySelector = (sel) => {
      if (sel === "#eng-plugins-box") return box;
      if (sel === "[data-engine-plugins-sec] .eng-dir-pill") return dirPill;
      if (sel === "#settings-save-state") return makeEl("#settings-save-state", "SPAN");
      return null;
    };
    return form;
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
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timeoutQueue.push({ id, fn, ms, canceled: false }); return id; },
    clearTimeout: (id) => { const it = timeoutQueue.find((x) => x.id === id); if (it) it.canceled = true; },
    setInterval: () => 1, clearInterval() {},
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
    crypto: { randomUUID: () => "settings-flash-test-uuid" },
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
    fetch: async (url, opts = {}) => {
      const u = String(url);
      fetchLog.push({ url: u, inm: opts?.headers?.["If-None-Match"] || "" });
      const makeResp = (obj, etag = "") => ({
        ok: true, status: 200,
        headers: { get: (k) => (String(k).toLowerCase() === "etag" ? etag : "") },
        text: async () => JSON.stringify(obj),
      });
      const make304 = () => ({
        ok: false, status: 304,
        headers: { get: () => "" },
        text: async () => "",
      });
      if (u.startsWith("/api/session")) return makeResp({ ok: true });
      if (u === "/api/super/settings") {
        const answer = () => {
          if (opts?.headers?.["If-None-Match"] && opts.headers["If-None-Match"] === settingsEtag) {
            return make304();
          }
          return makeResp(settingsResp, settingsEtag);
        };
        if (holdSettings) {
          return await new Promise((res) => { pendingSettingsResolve = () => res(answer()); });
        }
        return answer();
      }
      if (u.startsWith("/api/agent-plugins")) {
        const isRemote = u.includes("machine=");
        if (isRemote && holdRemotePlugins) {
          return await new Promise((res) => { pendingRemotePluginsResolve = () => res(makeResp(remotePluginsResp)); });
        }
        if (!isRemote && holdLocalPlugins) {
          return await new Promise((res) => { pendingLocalPluginsResolve = () => res(makeResp(localPluginsResp)); });
        }
        return makeResp(isRemote ? remotePluginsResp : localPluginsResp);
      }
      if (u === "/api/super") {
        if (holdSuper) {
          return await new Promise((res) => {
            pendingSuperResolve = () => res(makeResp({ entries: [], workers: [], queued: 0 }));
          });
        }
        return makeResp({ entries: [], workers: [], queued: 0 });
      }
      if (u.startsWith("/api/state")) return makeResp({ panes: [], agents: [], shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
      if (u.startsWith("/api/hubs")) return makeResp({ hubs: [] });
      if (u.startsWith("/api/models")) return makeResp({ models: [{ id: "claude-sonnet-4", label: "Claude Sonnet 4" }, { id: "gpt-5", label: "GPT-5" }], efforts: ["low", "medium", "high"] });
      if (u.startsWith("/api/super/engines")) return makeResp({ engines: [{ kind: "claude", label: "Claude" }, { kind: "codex", label: "Codex" }] });
      return makeResp({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__T = { boot, openAuto, loadAuto, renderTarget, applyAutoBodyMode, cacheSettingsData, fetchSettingsCached, computeSettingsSig, autoCache, pluginCatalogByMachine, modelInfoResolved, mountAppPanelsIfRegistered, setChpEngines: (list) => { chpEngines = list; chpEnginesLoaded = true; }, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, setBooted: (b) => { booted = !!b; }, getBody: () => $(\"#auto-body\"), getForm: () => $(\"#settings-form\") };\n})();"
  );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
  vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
  ctx.__T.mountAppPanelsIfRegistered();

  const tick = async () => {
    for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r));
  };
  const flushRAF = () => {
    const fns = rafQueue.splice(0, rafQueue.length);
    for (const fn of fns) fn();
  };
  const flushTimeouts = () => {
    const list = timeoutQueue.splice(0, timeoutQueue.length);
    for (const it of list) if (!it.canceled) it.fn();
  };
  return {
    T: ctx.__T, fetchLog, bodyWriteEvents, timeoutQueue,
    setSettingsResp: (next, etag) => { settingsResp = next; if (etag) settingsEtag = etag; },
    setLocalPluginsResp: (next) => { localPluginsResp = next; },
    setHoldLocalPlugins: (v) => { holdLocalPlugins = !!v; },
    setHoldRemotePlugins: (v) => { holdRemotePlugins = !!v; },
    setHoldSettings: (v) => { holdSettings = !!v; },
    resolveSuper: () => { const fn = pendingSuperResolve; pendingSuperResolve = null; if (fn) fn(); },
    resolveSettings: () => { const fn = pendingSettingsResolve; pendingSettingsResolve = null; if (fn) fn(); },
    resolveLocalPlugins: () => { const fn = pendingLocalPluginsResolve; pendingLocalPluginsResolve = null; if (fn) fn(); },
    resolveRemotePlugins: () => { const fn = pendingRemotePluginsResolve; pendingRemotePluginsResolve = null; if (fn) fn(); },
    hasPendingLocalPlugins: () => !!pendingLocalPluginsResolve,
    hasPendingRemotePlugins: () => !!pendingRemotePluginsResolve,
    tick, flushRAF, flushTimeouts,
  };
}

(async () => {
  // ── 1. Warm switch to Settings: Frame 0 cache hit + Frame 1 304 => ZERO Frame 1 DOM rewrite (zero flash) ──
  {
    const h = makeHarness({ withRealForm: true });
    h.T.setBooted(true);
    h.T.setView("auto");
    // Pre-populate cached model/engine catalogs to verify synchronous pre-paint binding.
    h.T.modelInfoResolved["claude@"] = { models: [{ id: "claude-sonnet-4", label: "Claude Sonnet 4" }], efforts: ["low", "medium", "high"] };
    h.T.modelInfoResolved["codex@"] = { models: [{ id: "gpt-5", label: "GPT-5" }], efforts: ["low", "medium", "high"] };
    h.T.setChpEngines([{ kind: "claude", label: "Claude" }, { kind: "codex", label: "Codex" }]);

    // Seed cache via renderTarget(true) (the real boot path on #/calico) + initial plugin load.
    await h.T.renderTarget(true);
    await h.tick();
    assert.ok(h.T.autoCache.settings?.data?.settings, "renderTarget(true) must seed autoCache.settings");

    // Simulate user currently on Memory tab, then clicking Settings tab.
    const body = h.T.getBody();
    body._renderedTab = "memory";
    body._tabRendered = true;
    body.innerHTML = '<div id="mem-content">memory</div>';
    h.bodyWriteEvents.length = 0;
    h.fetchLog.length = 0;

    h.T.setAutoTab("settings");
    h.T.openAuto();

    // Frame 0: synchronous paint from cache + synchronous bindSettings BEFORE any setTimeout!
    assert.equal(h.bodyWriteEvents.length, 1, "Frame 0 warm switch must render #auto-body synchronously once");
    assert.equal(body.classList.contains("is-gm-panel-in"), true, "tab switch applies is-gm-panel-in once");
    assert.equal(body._settingsSig, h.T.computeSettingsSig(h.T.autoCache.settings.data), "Frame 0 must store unified computeSettingsSig");
    const form = h.T.getForm();
    assert.equal(form._bound, true, "bindSettings must run synchronously inside mountSettingsView (no post-paint setTimeout delay)");
    assert.ok(form.router_model.innerHTML.includes("Claude Sonnet 4"), "cached router model label must hydrate before first paint");
    assert.equal(form.router_fallback.dataset.loading, undefined, "cached router fallback must not bounce through loading state");

    // Frame 1 rAF (while is-gm-panel-in is STILL active inside its 240ms window!):
    // /api/super/settings returns 304 Not Modified -> MUST do 0 DOM rewrites!
    h.flushRAF();
    await h.tick();
    assert.equal(h.bodyWriteEvents.length, 1, "Frame 1 SWR 304 must NOT rebuild #auto-body (regression guard for _settingsSig mismatch white flash)");
    const settingsReq = h.fetchLog.find((x) => x.url === "/api/super/settings");
    assert.equal(settingsReq?.inm, '"set-v1"', "Frame 1 settings revalidation must reuse ETag");
    assert.equal(h.fetchLog.filter((x) => x.url.startsWith("/api/agent-plugins")).length, 0, "warm 30s plugin cache must not force refetch on every tab switch");
  }

  // ── 2. Same-tab SWR data delta within 240ms .is-gm-panel-in window must clear .is-gm-panel-in before innerHTML write ──
  {
    const h = makeHarness({ withRealForm: true });
    h.T.setBooted(true);
    h.T.setView("auto");
    await h.T.fetchSettingsCached();
    await h.tick();

    const body = h.T.getBody();
    body._renderedTab = "memory";
    body._tabRendered = true;
    h.bodyWriteEvents.length = 0;

    // Server settings changed remotely while user switches to Settings.
    h.setSettingsResp({
      settings: { ...h.T.autoCache.settings.data.settings, reply_chars: 360 },
      policies: [],
      hook_key: "hk-1",
      router_dir: "/home/dev/.calico",
      bin: "calico",
    }, '"set-v2"');

    h.T.setAutoTab("settings");
    h.T.openAuto();
    assert.equal(h.bodyWriteEvents.length, 1, "Frame 0 paints cached settings");
    assert.equal(body.classList.contains("is-gm-panel-in"), true, "tab transition adds is-gm-panel-in");

    // Frame 1 SWR arrives BEFORE 240ms timer expires -> clears is-gm-panel-in BEFORE innerHTML write!
    h.flushRAF();
    await h.tick();
    assert.equal(h.bodyWriteEvents.length, 2, "changed server settings updates #auto-body once");
    assert.equal(h.bodyWriteEvents[1].hadPanelIn, false, "same-tab SWR rewrite must clear .is-gm-panel-in before innerHTML to prevent opacity:0 white flash");
    assert.ok(h.bodyWriteEvents[1].html.includes('value="360"'), "updated settings value must be rendered");

    // Sibling tabs (timers/inbox/integrations/memory): calling applyAutoBodyMode on same tab clears is-gm-panel-in.
    for (const tab of ["timers", "inbox", "integrations", "memory"]) {
      body._renderedTab = "settings";
      h.T.applyAutoBodyMode(body, tab);
      assert.equal(body.classList.contains("is-gm-panel-in"), true, "switching to " + tab + " sets is-gm-panel-in");
      body._renderedTab = tab;
      h.T.applyAutoBodyMode(body, tab);
      assert.equal(body.classList.contains("is-gm-panel-in"), false, "same-tab revalidation on " + tab + " clears is-gm-panel-in before DOM update");
    }
  }

  // ── 3. Cold switch to Settings: never blanks previous tab, never blocks on slow local/remote /api/agent-plugins, patches plugins in-place ──
  {
    const h = makeHarness({
      withRealForm: true,
      holdSettings: true,
      holdLocalPlugins: true,
      holdRemotePlugins: true,
    });
    h.T.setBooted(true);
    h.T.setView("auto");
    h.setSettingsResp({
      settings: {
        router_kind: "claude",
        router_model: "",
        router_effort: "",
        router_args: [],
        worker_kind: "codex",
        worker_model: "",
        worker_effort: "",
        worker_machine: "node-1",
        worker_cwd: "~",
        reply_chars: 200,
        stall_minutes: 0,
        rotate_pct: 60,
        dream_at: "04:00",
        notify_level: "quiet",
        paused: false,
        ask_permissions: false,
      },
      policies: [],
      hook_key: "hk-1",
      router_dir: "/home/dev/.calico",
      bin: "calico",
    }, '"set-cold"');

    const body = h.T.getBody();
    body._renderedTab = "memory";
    body._tabRendered = true;
    body.innerHTML = '<div id="mem-content">keep-me-steady</div>';
    h.bodyWriteEvents.length = 0;

    h.T.setAutoTab("settings");
    h.T.openAuto();
    await h.tick();

    // While /api/super/settings is still in flight, previous tab DOM must NOT be wiped to blank!
    assert.equal(h.bodyWriteEvents.length, 0, "cold switch must not clear #auto-body before settings arrive");
    assert.ok(body.innerHTML.includes("keep-me-steady"), "previous tab remains visible until settings mount");
    assert.equal(h.hasPendingLocalPlugins(), true, "local /api/agent-plugins started in background");

    // Resolve /api/super/settings while BOTH local & remote /api/agent-plugins are still pending!
    h.resolveSettings();
    await h.tick();
    assert.equal(h.bodyWriteEvents.length, 1, "Settings must mount immediately once /api/super/settings resolves without waiting for /api/agent-plugins");
    assert.ok(body.innerHTML.includes('id="settings-form"'), "Settings form must already be mounted");
    assert.equal(h.hasPendingLocalPlugins(), true, "local plugins still pending when Settings mounted");
    assert.equal(h.hasPendingRemotePlugins(), true, "remote worker_machine plugins kicked off in background");

    // Now resolve slow local + remote plugins with a newly discovered plugin -> must patch IN-PLACE (0 extra #auto-body writes!).
    h.setLocalPluginsResp({
      dir: "~/.calico/agents",
      plugins: [{ id: "custom-acp", label: "Custom ACP", protocol: "acp", command: "custom-acp", installed: true }],
      errors: [],
    });
    h.resolveLocalPlugins();
    h.resolveRemotePlugins();
    await h.tick();

    assert.equal(h.bodyWriteEvents.length, 1, "late plugin catalog arrival must patch in-place without rebuilding #auto-body");
    const form = h.T.getForm();
    assert.ok(form._pluginsBox.innerHTML.includes("Custom ACP"), "#eng-plugins-box must be patched in-place with newly loaded plugin");
    assert.ok(form.router_kind.innerHTML.includes('value="custom-acp"'), "router_kind select must be patched in-place with new plugin");
  }

  // ── 4. Lossless POST merge preserves router_dir & prevents post-save revisit rebuild flash ──
  {
    const h = makeHarness({ withRealForm: true });
    h.T.setBooted(true);
    h.T.setView("auto");
    await h.T.fetchSettingsCached();
    await h.tick();
    assert.equal(h.T.autoCache.settings.data.router_dir, "/home/dev/.calico");

    // Simulate POST /api/super/settings response (Go handler returns only { settings, policies }, no router_dir).
    const updatedSettings = { ...h.T.autoCache.settings.data.settings, reply_chars: 280 };
    h.T.cacheSettingsData({ settings: updatedSettings, policies: [] }, true);
    assert.equal(h.T.autoCache.settings.data.router_dir, "/home/dev/.calico", "POST merge must preserve router_dir");
    assert.equal(h.T.autoCache.settings.data.settings.reply_chars, 280, "POST merge must update settings fields");

    // Server now returns full GET envelope with the saved reply_chars=280 + router_dir.
    h.setSettingsResp({
      settings: updatedSettings,
      policies: [],
      hook_key: "hk-1",
      router_dir: "/home/dev/.calico",
      bin: "calico",
    }, '"set-v3"');

    // Switch away to memory and back to settings -> Frame 0 renders saved 280, Frame 1 GET matches sig with 0 rebuilds!
    const body = h.T.getBody();
    body._renderedTab = "memory";
    body._tabRendered = true;
    h.bodyWriteEvents.length = 0;

    h.T.setAutoTab("settings");
    h.T.openAuto();
    assert.equal(h.bodyWriteEvents.length, 1);
    assert.ok(h.bodyWriteEvents[0].html.includes('value="280"'), "Frame 0 immediately reflects saved value");
    h.flushRAF();
    await h.tick();
    assert.equal(h.bodyWriteEvents.length, 1, "post-save revisit must produce 0 Frame 1 DOM rebuilds");
  }

  // ── 5. boot() on #/auto + tab=settings eagerly warms /api/super/settings BEFORE /api/super & route() ──
  {
    const hBoot = makeHarness({ initialHash: "#/auto", initialAutoTab: "settings", holdSuper: true });
    const bootP = hBoot.T.boot();
    await hBoot.tick();
    assert.ok(hBoot.fetchLog.some((x) => x.url === "/api/super/settings"), "boot on #/auto+settings must eagerly warm /api/super/settings before route()");
    hBoot.resolveSuper();
    await bootP;
  }

  console.log("ALL AUTO SETTINGS TAB ZERO-FLASH SWR CONTRACTS PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node auto settings zero-flash contract failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL AUTO SETTINGS TAB ZERO-FLASH SWR CONTRACTS PASSED") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
