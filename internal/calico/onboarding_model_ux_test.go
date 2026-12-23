package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRouterDocDispatchReceiptAndPreferenceContract pins the built-in
// ROUTER.md / GEMINI.md dispatch-receipt and preference guidance while
// keeping the total rendered prompt within budget.
func TestRouterDocDispatchReceiptAndPreferenceContract(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	sp.st.Settings.RouterKind = "antigravity"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	for _, fname := range []string{"ROUTER.md", "GEMINI.md"} {
		b, err := os.ReadFile(filepath.Join(sp.routerDir(), fname))
		if err != nil {
			t.Fatalf("read %s: %v", fname, err)
		}
		checkRouterDocBudget(t, b)
		doc := string(b)
		for _, want := range []string{
			"Per human topic: dispatch+",
			"omit `--kind`/`--model`/`--effort`",
			"instructions.md",
		} {
			if !strings.Contains(doc, want) {
				t.Fatalf("%s missing %q", fname, want)
			}
		}
		for _, bad := range []string{
			"已派 xxx（Codex）",
			"Sent xxx (Codex)",
		} {
			if strings.Contains(doc, bad) {
				t.Fatalf("%s must not use stiff parentheses next to worker name (%q)", fname, bad)
			}
		}
	}
}

// TestOnboardingModelUXContracts covers the onboarding model quick-pick,
// header capsule discoverability, amber handover copy clarity, and #/auto?tab=settings
// deep link (with manual tab memory preservation) in web/.
func TestOnboardingModelUXContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const webJS = bundle.readWebAppJS(".");
const webCSS = bundle.readWebAppCSS(".");
const webHTML = fs.readFileSync("web/index.html", "utf8");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static contracts ───
{
  const name = "web/app.js", js = webJS;
  for (const needle of [
    "function onbFastRecModel(",
    "function onbReadyQuickModels(",
    "async function onbPickReadyModel(",
    "data-onb-ready-model",
    "ready-models-row",
    "function chpHeadModelText(",
    "function parseAutoHashTab(",
    'if (location.hash.startsWith("#/auto?")) replaceHash("#/auto")',
    'calico.head.modelSwitchedAuto',
    'calico.head.modelAuto',
  ]) {
    assert.ok(js.includes(needle), name + " missing " + needle);
  }
}
{
  const name = "web/app.css", css = webCSS;
  for (const needle of [
    "#calico-head-model",
    ".chp-top",
    ".chp-sub",
    ".chp-dot-slot",
    ".ready-models-row",
    ".ready-model-chip",
    '.ready-model-chip[aria-checked="true"]',
    ".ready-model-rec",
    ".ready-model-more",
  ]) {
    assert.ok(css.includes(needle), name + " missing " + needle);
  }
  assert.ok(!css.includes("#calico-head-model { display: none; }"), name + " must keep #calico-head-model visible on Row 2 across narrow viewports");
}
{
  const name = "web/index.html", html = webHTML;
  assert.ok(html.includes('id="calico-head-model"'), name + " missing #calico-head-model");
  assert.ok(html.includes('data-i18n-title="calico.head.popTitle"'), name + " missing calico.head.popTitle tooltip");
  assert.ok(html.includes('<div class="chips is-collapsed" id="t-bar" hidden>'), name + " must keep opt-in #t-bar dispatch capsule hidden by default");
}

// ─── 2. i18n bilingual parity & copy clarity ───
const i18nStorage = new Map();
const i18nWin = {
  navigator: { language: "zh-CN", languages: ["zh-CN"] },
  localStorage: {
    getItem: (k) => (i18nStorage.has(k) ? i18nStorage.get(k) : null),
    setItem: (k, v) => i18nStorage.set(k, String(v)),
    removeItem: (k) => i18nStorage.delete(k),
  },
  document: {
    documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute: () => null },
    title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null,
  },
  addEventListener() {}, dispatchEvent() {},
  console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
  Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
};
i18nWin.window = i18nWin;
i18nWin.globalThis = i18nWin;
vm.runInNewContext(i18nSrc, i18nWin, { filename: "web/i18n.js" });
const I = i18nWin.CalicoI18n;
for (const k of [
  "calico.onb.readyModelsAria",
  "calico.onb.fastRecTag",
  "calico.onb.fastRecTitle",
  "calico.onb.moreModels",
  "calico.head.popTitle",
  "calico.pendingRouterModelIdle",
  "calico.pendingRouterModelBusy",
  "calico.pendingRouterIdle",
  "calico.pendingRouterBusy",
  "calico.pendingRouterHandover",
  "prefs.footerHtml",
  "set.workerDesc",
  "set.workerChatHint",
]) {
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh i18n key " + k);
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en i18n key " + k);
  const zp = [...String(I.D.zh[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  const ep = [...String(I.D.en[k]).matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  assert.deepEqual(zp, ep, "placeholder parity mismatch for " + k);
}
assert.ok(I.D.zh["calico.pendingRouterModelIdle"].includes("点「交接并重启生效」后新模型接管"));
assert.ok(I.D.en["calico.pendingRouterModelIdle"].includes('click "Hand over & restart" for the new model to take over'));
assert.ok(I.D.zh["prefs.footerHtml"].includes('href="#/auto?tab=settings"'));
assert.ok(I.D.en["prefs.footerHtml"].includes('href="#/auto?tab=settings"'));
assert.equal(I.D.zh["set.workerChatHint"], "不同任务想用不同模型？直接在对话里告诉 {assistant}，说一遍就能记住。");
assert.equal(I.D.en["set.workerChatHint"], "Need different models for different tasks? Just tell {assistant} in chat once — it remembers.");

// ─── 3. Behavioral Node VM suite (web/app.js) ───
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 48, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {}, _popoverOpen: false,
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((f) => f !== fn)); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains(n) { return n === el; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); } el.firstElementChild = el.children[0] || null; },
    appendChild(c) { c.parentNode = el; el.children.push(c); el.firstElementChild = el.children[0] || null; return c; },
    remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
    showPopover() { el._popoverOpen = true; }, hidePopover() { el._popoverOpen = false; },
    matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
    getBoundingClientRect() { return { top: 0, bottom: 48, left: 0, right: 320, width: 320, height: 48 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
function okJSON(data) {
  return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(data), json: async () => data };
}
async function flush(n = 10) {
  for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r));
}

const AGY_MODELS = {
  kind: "agy",
  default: "gemini-4-pro-high",
  models: [
    { id: "gemini-4-pro-xhigh", label: "Gemini 4 Pro (XHigh)", efforts: [] },
    { id: "gemini-4-pro-high", label: "Gemini 4 Pro (High)", efforts: [] },
    { id: "gemini-4-pro-medium", label: "Gemini 4 Pro (Medium)", efforts: [] },
    { id: "gemini-4-pro-low", label: "Gemini 4 Pro (Low)", efforts: [] },
    { id: "gemini-pro-orchestrator", label: "Orchestrator", efforts: [] },
  ],
  efforts: [],
};
const CLAUDE_MODELS = {
  kind: "claude",
  default: "sonnet",
  models: [
    { id: "opus", label: "Opus" },
    { id: "sonnet", label: "Sonnet" },
    { id: "haiku", label: "Haiku" },
  ],
  efforts: ["low", "medium", "high"],
};
const SINGLE_MODELS = {
  kind: "codex",
  default: "codex-one",
  models: [{ id: "codex-one", label: "Codex One" }],
  efforts: [],
};

function makeHarness(bundlePath, opts = {}) {
  const src = bundle.readWebAsset(bundlePath);
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  const tabBtns = ["memory", "timers", "inbox", "integrations", "settings"].map((t) => {
    const b = makeEl("auto-tab-" + t, "BUTTON");
    b.dataset.tab = t;
    b.closest = (sel) => (sel === "button" ? b : null);
    return b;
  });
  for (const [f, inp] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const fm = getEl(f);
    fm._qs["textarea"] = getEl(inp);
    fm._qs[".send"] = makeEl(f + " .send");
    fm._qs[".files"] = makeEl(f + " .files");
    fm._qs[".attach"] = makeEl(f + " .attach");
    fm._qs['input[type="file"]'] = makeEl(f + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#calico-pending-bar").hidden = true;
  getEl("#v-calico").hidden = false;
  getEl("#v-auto").hidden = true;

  const storage = new Map();
  if (opts.initialAutoTab) storage.set("calico.autoTab", JSON.stringify(opts.initialAutoTab));
  const docListeners = new Map();
  const fetchLog = [];
  const replaceLog = [];
  let serverSettings = { router_kind: opts.routerKind || "antigravity", router_model: opts.routerModel ?? "gemini-4-pro-high", rotate_pct: 60 };
  let serverSuper = opts.super || { router: { kind: "agy", model: "gemini-4-pro-high", alive: false, status: "asleep", pending: false }, entries: [], pending: [], pinned: [], workers: [] };
  const onbPayload = opts.onb || {
    clis: [
      { id: "antigravity", name: "Antigravity", bin: "agy", kind: "antigravity", router: true, installed: true },
      { id: "claude", name: "Claude Code", bin: "claude", kind: "claude", router: true, installed: true },
      { id: "codex", name: "Codex", bin: "codex", kind: "codex", router: true, installed: true },
    ],
    engines: [
      { kind: "antigravity", label: "Antigravity", installed: true },
      { kind: "claude", label: "Claude Code", installed: true },
      { kind: "codex", label: "Codex", installed: true },
    ],
    current: opts.routerKind || "antigravity",
    model: opts.routerModel ?? "gemini-4-pro-high",
    scanned_at: "2026-12-04T12:00:00Z",
  };
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    ariaNotify() {},
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: (sel) => (sel === "#auto-tabs button" ? tabBtns : sel === ".menu" ? [getEl("#calico-menu")] : []),
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };
  const loc = { hash: opts.initialHash || "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/" + (opts.initialHash || "#/calico"), pathname: "/", search: "" };
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: loc,
    history: {
      state: null,
      pushState(s, _t, u) { this.state = s; if (typeof u === "string" && u.startsWith("#")) loc.hash = u; },
      replaceState(s, _t, u) { this.state = s; if (typeof u === "string") { replaceLog.push(u); if (u.startsWith("#")) loc.hash = u; } },
      back() {},
    },
    navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "onb-mux-uuid" }, performance: { now: () => 1000 },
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
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      fetchLog.push({ url: u, method: init.method || "GET", body });
      if (u === "/api/session") return okJSON({ ok: true });
      if (u === "/api/state") return okJSON({ agents: [], machines: [], shells: [] });
      if (u === "/api/agent-plugins") return okJSON({ plugins: [] });
      if (u === "/api/super/onboarding") return okJSON(onbPayload);
      if (u === "/api/super/engines") return okJSON({ engines: onbPayload.engines, current: serverSettings.router_kind });
      if (u.startsWith("/api/models?")) {
        const k = new URL(u, "http://x").searchParams.get("kind");
        if (k === "agy") return okJSON(AGY_MODELS);
        if (k === "claude") return okJSON(CLAUDE_MODELS);
        if (k === "codex") return okJSON(SINGLE_MODELS);
        return okJSON({ models: [], efforts: [] });
      }
      if (u === "/api/super/settings") {
        if (body && body.settings) {
          serverSettings = { ...body.settings };
          if (serverSuper.router && serverSuper.router.alive) serverSuper.router.pending = serverSettings.router_model !== serverSuper.router.model;
          else if (serverSuper.router) serverSuper.router.model = serverSettings.router_model;
          return okJSON({ settings: { ...serverSettings }, policies: [] });
        }
        return okJSON({ settings: { ...serverSettings }, policies: [], router_dir: "~/.calico", hook_key: "hk", bin: "calico" });
      }
      if (u === "/api/super/router/engine") {
        serverSettings.router_kind = body.kind;
        serverSettings.router_model = body.model;
        return okJSON({ ok: true, mode: "handover", kind: body.kind, settings: { ...serverSettings } });
      }
      if (u === "/api/super/memory") return okJSON({ files: [], dir: "~/.calico" });
      if (u === "/api/super/timers") return okJSON({ timers: [] });
      if (u === "/api/super") return okJSON(serverSuper);
      return okJSON({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const instrumented = src.replace(marker,
    "  globalThis.__test = { boot, route, renderSuper, renderCalicoHead, renderCalicoHeadPop, onb, onbPickReadyModel, onbReadyQuickModels, parseAutoHashTab, setView: (v) => { view = v; }, getView: () => view, getAutoTab: () => autoTab, setSup: (s) => { sup = normSup(s); }, setServerSuper: (s) => { sup = normSup(s); } };\n})();");
  vm.runInNewContext(instrumented, ctx, { filename: bundlePath });
  return { T: ctx.__test, ctx, doc, loc, getEl, tabBtns, fetchLog, replaceLog, storage, getServerSettings: () => serverSettings, setServerSuper: (s) => { serverSuper = s; } };
}

(async () => {
  {
    const bundlePath = "web/app.js";
    // ── A. Ready screen inline model quick-pick (Antigravity 5 models -> curated 4 + More + Medium fast rec) ──
    {
      const h = makeHarness(bundlePath, {
        routerKind: "antigravity",
        routerModel: "gemini-4-pro-high",
        super: { router: { kind: "agy", model: "gemini-4-pro-high", alive: false, status: "asleep", pending: false }, entries: [], pending: [], pinned: [], workers: [] },
      });
      h.T.setView("calico");
      h.T.setSup({ router: { kind: "agy", model: "gemini-4-pro-high", alive: false, status: "asleep", pending: false }, entries: [] });
      h.T.renderSuper({ force: true });
      await flush(15);

      const html = h.getEl("#super-thread").innerHTML;
      assert.ok(html.includes('data-onb-phase="ready"'), bundlePath + ": ready phase rendered");
      assert.ok(html.includes('class="ready-models" role="radiogroup"'), bundlePath + ": inline quick model radiogroup rendered");
      const chips = [...html.matchAll(/data-onb-ready-model="([^"]+)"/g)].map((m) => m[1]);
      assert.deepEqual(chips, ["gemini-4-pro-xhigh", "gemini-4-pro-high", "gemini-4-pro-medium", "gemini-4-pro-low"],
        bundlePath + ": 5-model agy catalog curates 4 main tiers cleanly (omits orchestrator)");
      assert.ok(html.includes('class="ready-model-more" data-onb-open-pop'), bundlePath + ": overflow catalog exposes subtle More trigger");
      assert.ok(html.includes('aria-checked="true" tabindex="0" data-onb-ready-model="gemini-4-pro-high"'), bundlePath + ": active model chip checked");
      assert.ok(html.includes('data-onb-ready-model="gemini-4-pro-medium"') && html.includes('class="ready-model-rec">快 · 推荐<'),
        bundlePath + ": -medium sibling marked as recommended fast tier");
      // Header capsule displays compact model short name on desktop
      assert.equal(h.getEl("#calico-head-model").hidden, false, bundlePath + ": #calico-head-model visible with active model");
      assert.equal(h.getEl("#calico-head-model").textContent, "Gemini 4 Pro (High)", bundlePath + ": #calico-head-model displays human label");

      // Clicking already-active model is a no-op
      h.fetchLog.length = 0;
      await h.T.onbPickReadyModel("gemini-4-pro-high");
      assert.equal(h.fetchLog.filter((x) => x.method === "POST").length, 0, bundlePath + ": clicking current chip must not POST");

      // One-click switch on asleep router saves via /api/super/settings and updates ready chips + subtitle + header
      await h.T.onbPickReadyModel("gemini-4-pro-medium");
      await flush();
      const saveReq = h.fetchLog.find((x) => x.url === "/api/super/settings" && x.method === "POST");
      assert.ok(saveReq, bundlePath + ": ready chip click saves via POST /api/super/settings");
      assert.equal(saveReq.body.settings.router_model, "gemini-4-pro-medium");
      assert.equal(saveReq.body.settings.rotate_pct, 60, bundlePath + ": preserves unrelated settings");
      const htmlAfter = h.getEl("#super-thread").innerHTML;
      assert.ok(htmlAfter.includes('aria-checked="true" tabindex="0" data-onb-ready-model="gemini-4-pro-medium"'), bundlePath + ": active chip moves to medium");
      assert.ok(htmlAfter.includes("Gemini 4 Pro (Medium)"), bundlePath + ": ready subtitle updates to new model");
      assert.equal(h.getEl("#calico-head-model").textContent, "Gemini 4 Pro (Medium)", bundlePath + ": header compact model updates");
      assert.equal(h.getEl("#calico-pending-bar").hidden, true, bundlePath + ": asleep router keeps amber restart bar hidden");
    }

    // ── B. Claude catalog (3 models: no More button, sonnet recommended) & single-model catalog (0 chips) ──
    {
      const h = makeHarness(bundlePath, {
        routerKind: "claude",
        routerModel: "opus",
        super: { router: { kind: "claude", model: "opus", alive: true, status: "idle", pending: false }, entries: [], pending: [], pinned: [], workers: [] },
      });
      h.T.setView("calico");
      h.T.setSup({ router: { kind: "claude", model: "opus", alive: true, status: "idle", pending: false }, entries: [] });
      h.T.renderSuper({ force: true });
      await flush(15);

      const html = h.getEl("#super-thread").innerHTML;
      const chips = [...html.matchAll(/data-onb-ready-model="([^"]+)"/g)].map((m) => m[1]);
      assert.deepEqual(chips, ["opus", "sonnet", "haiku"], bundlePath + ": Claude shows all 3 tiers");
      assert.ok(!html.includes("ready-model-more"), bundlePath + ": <=4 models omits More trigger");
      assert.ok(html.includes('data-onb-ready-model="sonnet"') && html.includes('class="ready-model-rec">快 · 推荐<'), bundlePath + ": sonnet marked fast rec");

      // Switching on an ALIVE router does NOT show an amber banner; it shows a light toast & subtle header subline
      await h.T.onbPickReadyModel("sonnet");
      await flush();
      const bar = h.getEl("#calico-pending-bar");
      assert.equal(bar.hidden, true, bundlePath + ": live router switch keeps amber pending bar hidden (seamless handover)");
      assert.ok(h.getEl("#calico-head-model").textContent.includes("Sonnet") && h.getEl("#calico-head-model").textContent.includes("空闲后生效"), bundlePath + ": header subline subtly indicates next model on idle");

      // Popover hint on live router says 空闲后自动生效
      h.T.renderCalicoHeadPop();
      assert.ok(h.getEl("#calico-head-pop").innerHTML.includes("空闲后自动生效"), bundlePath + ": live router popover hint says 空闲后自动生效");

      // Single-model catalog produces 0 quick chips
      const single = h.T.onbReadyQuickModels("codex", "codex-one");
      assert.equal(single.list.length, 0, bundlePath + ": single-model catalog renders no quick chips");
    }

    // ── C. Fallback-active router uses /api/super/router/engine save chain ──
    {
      const h = makeHarness(bundlePath, {
        routerKind: "claude",
        routerModel: "opus",
        super: { router: { kind: "claude", model: "haiku", alive: true, status: "idle", fallback_active: true, primary_kind: "claude", primary_model: "opus" }, entries: [] },
      });
      h.T.setView("calico");
      h.T.setSup({ router: { kind: "claude", model: "haiku", alive: true, status: "idle", fallback_active: true, primary_kind: "claude", primary_model: "opus" }, entries: [] });
      h.T.renderSuper({ force: true });
      await flush(15);
      await h.T.onbPickReadyModel("sonnet");
      await flush();
      const engReq = h.fetchLog.find((x) => x.url === "/api/super/router/engine" && x.method === "POST");
      assert.ok(engReq, bundlePath + ": fallback-active ready chip switch uses /api/super/router/engine");
      assert.deepEqual(engReq.body, { kind: "claude", model: "sonnet", effort: "", confirm: true });
    }

    // ── D. #/auto?tab=settings deep link + ⋯ menu reuse + manual tab switch memory + boot warmup ──
    {
      const h = makeHarness(bundlePath, { initialHash: "#/calico", initialAutoTab: "memory" });
      assert.equal(h.T.parseAutoHashTab("#/auto?tab=settings"), "settings");
      assert.equal(h.T.parseAutoHashTab("#/auto?tab=hooks"), "integrations");
      assert.equal(h.T.parseAutoHashTab("#/auto?tab=unknown"), "");
      assert.equal(h.T.parseAutoHashTab("#/auto"), "");

      // Route initially on #/calico
      h.T.route();
      assert.equal(h.T.getView(), "calico");
      assert.equal(h.T.getAutoTab(), "memory");

      // Legacy data-act="auto" jumps straight to unified Settings (#/prefs), while #/auto?tab=settings deep link still works
      const menuBtn = makeEl("menu-auto", "BUTTON");
      menuBtn.dataset.act = "auto";
      menuBtn.closest = (sel) => (sel === "[data-act]" ? menuBtn : null);
      h.doc.dispatch("click", { target: menuBtn });
      assert.equal(h.loc.hash, "#/prefs", bundlePath + ": auto settings action navigates to unified #/prefs");
      h.loc.hash = "#/auto?tab=settings";

      // Route resolves #/auto?tab=settings directly to Settings tab & stores plain #/auto in last
      h.T.route();
      assert.equal(h.T.getView(), "auto");
      assert.equal(h.T.getAutoTab(), "settings", bundlePath + ": #/auto?tab=settings selects settings tab");
      assert.equal(JSON.parse(h.storage.get("calico.last")), "#/auto", bundlePath + ": last route stores plain #/auto so manual tab memory wins on next launch");
      assert.equal(h.tabBtns.find((b) => b.dataset.tab === "settings").getAttribute("aria-selected"), "true");

      // Manual tab click switches to timers, updates autoTab memory, and cleans ?tab=settings via replaceState
      const timersBtn = h.tabBtns.find((b) => b.dataset.tab === "timers");
      h.getEl("#auto-tabs").dispatch("click", { target: timersBtn });
      assert.equal(h.T.getAutoTab(), "timers");
      assert.equal(JSON.parse(h.storage.get("calico.autoTab")), "timers");
      assert.equal(h.loc.hash, "#/auto", bundlePath + ": manual tab click strips ?tab= query via replaceHash");

      // Navigating away to #/calico then back to plain #/auto preserves manual "timers" tab memory
      h.loc.hash = "#/calico";
      h.T.route();
      assert.equal(h.T.getView(), "calico");
      h.loc.hash = "#/auto";
      h.T.route();
      assert.equal(h.T.getView(), "auto");
      assert.equal(h.T.getAutoTab(), "timers", bundlePath + ": plain #/auto preserves manual tab memory");

      // Same-view deep link from #/auto (timers) -> #/auto?tab=settings switches tab in place!
      h.loc.hash = "#/auto?tab=settings";
      h.T.route();
      assert.equal(h.T.getView(), "auto");
      assert.equal(h.T.getAutoTab(), "settings", bundlePath + ": same-view #/auto?tab=settings switches tab in place");

      // Invalid ?tab=bogus preserves current tab
      h.loc.hash = "#/auto?tab=bogus";
      h.T.route();
      assert.equal(h.T.getAutoTab(), "settings", bundlePath + ": invalid tab query preserves current tab");
    }

    // ── E. Cold boot directly on #/auto?tab=settings eagerly warms /api/super/settings ──
    {
      const h = makeHarness(bundlePath, { initialHash: "#/auto?tab=settings", initialAutoTab: "memory" });
      await h.T.boot();
      await flush(10);
      assert.equal(h.T.getAutoTab(), "settings", bundlePath + ": cold boot on #/auto?tab=settings resolves settings tab");
      assert.ok(h.fetchLog.some((x) => x.url === "/api/super/settings"), bundlePath + ": cold boot warms /api/super/settings");
    }
  }
  console.log("onboarding model UX & auto?tab=settings contracts ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("onboarding model UX contract test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
