package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTopbarEffortPickerContracts covers the thinking-effort switcher added to
// the Calico header popover: it reuses the shared effortsFor catalog helper,
// renders nothing for engines/models without effort levels, marks the saved
// router_effort as pressed, and saves picks through POST /api/super/settings.
func TestTopbarEffortPickerContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const appSrc = bundle.readWebAppJS();
const cssSrc = bundle.readWebAppCSS(".");

// ─── 1. Source contracts ─────────────────────────────────────────────
assert.ok(appSrc.includes("pop-sec-effort"), "popover must contain the effort section");
assert.ok(appSrc.includes("data-pick-effort"), "effort options must carry data-pick-effort");
assert.ok(appSrc.includes("effortsFor(info, kindKey, checkedId)"), "effort choices must reuse effortsFor(info, kindKey, checkedId)");
assert.ok(/chpPickEffort\(pickEff\.dataset\.pickEffort \|\| ""\)/.test(appSrc), "click delegation must route data-pick-effort to chpPickEffort");
assert.ok(appSrc.includes("router_effort: next"), "effort save must POST router_effort through /api/super/settings");
assert.ok(cssSrc.includes(".chp-pop .pop-sec-effort"), "effort section must have popover-scoped CSS");
assert.ok(cssSrc.includes(':is(.chp-pop, .nc-runs) .eff-opt[aria-pressed="true"]'), "selected effort pill must have a pressed style");

// ─── 2. Runtime harness over the real bundled app ────────────────────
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
    offsetWidth: 320, offsetHeight: 42, offsetParent: {}, isConnected: true,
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
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); } },
    appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {}, focus() { el._focused = true; }, blur() {}, click() {}, scrollIntoView() {},
    showPopover() { el._popoverOpen = true; }, hidePopover() { el._popoverOpen = false; },
    matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
    getBoundingClientRect() { return { top: 9, bottom: 51, left: 8, right: 192, width: 184, height: 42 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
function okJSON(data) {
  return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(data), json: async () => data };
}

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const src = bundle.readWebAsset("web/app.js");
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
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

const storage = new Map();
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
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {},
};
const winListeners = new Map();
const settingsPosts = [];
let currentSettings = {
  router_kind: "claude",
  router_model: "claude-sonnet-4-6",
  router_effort: "medium",
};
let catalogs = {};
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: { prototype: { showPopover() {} } },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "effort-uuid" }, performance: { now: () => 1000 },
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
  Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
  fetch: async (url, opts) => {
    const u = String(url);
    if (u === "/api/super/settings") {
      if (opts && String(opts.method || "GET").toUpperCase() === "POST") {
        const body = JSON.parse(opts.body || "{}");
        settingsPosts.push({ url: u, method: "POST", body });
        if (body && body.settings && typeof body.settings === "object") {
          currentSettings = { ...currentSettings, ...body.settings };
        }
        return okJSON({ settings: currentSettings, policies: [] });
      }
      return okJSON({ settings: currentSettings, policies: [] });
    }
    if (u.startsWith("/api/models?")) {
      const kind = new URL(u, "http://127.0.0.1").searchParams.get("kind") || "";
      if (catalogs[kind]) return okJSON(catalogs[kind]);
      return okJSON({ kind, default: "", models: [], efforts: [] });
    }
    if (u === "/api/super/engines") return okJSON({ engines: [{ kind: "claude", label: "Claude" }, { kind: "cursor", label: "Cursor" }] });
    return okJSON({ ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = src.replace(
  marker,
  "  globalThis.__test = {" +
  " renderCalicoHeadPop, chpPickEffort," +
  " setSup: (s) => { sup = normSup(s); chpPopSig = ''; }," +
  " getRouter: () => sup.router," +
  " setSettings: (s) => { chpSyncSettingsBase(s, sup.router); chpPopSig = ''; }," +
  " getSettings: () => chpSettingsBase," +
  " setCatalog: (kind, info) => { const k = chpKindKey(kind); chpModelsKind = k; chpModelsInfo = info; modelInfoResolved[k + '@'] = info; chpPopSig = ''; }," +
  " setLang: (l) => CalicoI18n.setLang(l)," +
  " };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

const T = ctx.__test;
const pop = getEl("#calico-head-pop");
T.setLang("zh");

const claudeRouter = { alive: true, kind: "claude", model: "claude-sonnet-4-6", effort: "medium", status: "idle", context: 20 };
const claudeCatalog = {
  kind: "claude",
  default: "claude-sonnet-4-6",
  models: [{ id: "claude-sonnet-4-6", label: "Claude Sonnet 4.6" }],
  efforts: ["low", "medium", "high", "xhigh", "max"],
};

T.setSup({ router: claudeRouter, workers: [] });
T.setCatalog("claude", claudeCatalog);
T.setSettings({ router_kind: "claude", router_model: "claude-sonnet-4-6", router_effort: "medium" });
T.renderCalicoHeadPop();
let html = pop.innerHTML;
assert.ok(html.includes("思考强度"), "popover renders the effort section label");
assert.ok(html.includes('class="eff-seg"'), "effort options live in a compact segmented row");
for (const val of ["", "low", "medium", "high", "xhigh", "max"]) {
  assert.ok(html.includes('data-pick-effort="' + val + '"'), "effort option missing: " + (val || "default"));
}
assert.ok(html.includes('aria-pressed="true" data-pick-effort="medium"'), "saved router_effort is highlighted");
assert.ok(html.includes('aria-pressed="false" data-pick-effort=""'), "default pill is not highlighted when an effort is saved");
assert.ok(html.includes(">高<") && html.includes(">默认<"), "effort labels use EFFORT_LABEL/i18n copy");

// Empty router_effort highlights 默认; an effort unsupported by the current model
// also falls back to 默认 instead of leaving nothing pressed.
T.setSettings({ router_kind: "claude", router_model: "claude-sonnet-4-6", router_effort: "" });
T.renderCalicoHeadPop();
html = pop.innerHTML;
assert.ok(html.includes('aria-pressed="true" data-pick-effort=""'), "empty router_effort highlights 默认");
T.setSettings({ router_kind: "claude", router_model: "claude-sonnet-4-6", router_effort: "ultra" });
T.renderCalicoHeadPop();
html = pop.innerHTML;
assert.ok(html.includes('aria-pressed="true" data-pick-effort=""'), "unsupported router_effort falls back to 默认");

// Unparameterized Cursor exposes catalog effort levels; baked-effort Cursor and effort-suffixed agy models hide the effort section.
T.setSup({ router: { alive: true, kind: "cursor", model: "cursor-x", effort: "", status: "idle", context: 20 }, workers: [] });
T.setCatalog("cursor", { kind: "cursor", default: "cursor-x", models: [{ id: "cursor-x", label: "Cursor X" }], efforts: ["low", "high"] });
T.setSettings({ router_kind: "cursor", router_model: "cursor-x", router_effort: "" });
T.renderCalicoHeadPop();
assert.ok(pop.innerHTML.includes('data-pick-effort="high"'), "unparameterized cursor renders effort options");

T.setSup({ router: { alive: true, kind: "cursor", model: "claude-opus-4-8[context=1m,effort=high,fast=false]", effort: "", status: "idle", context: 20 }, workers: [] });
T.setCatalog("cursor", { kind: "cursor", default: "cursor-x", models: [{ id: "claude-opus-4-8[context=1m,effort=high,fast=false]", label: "Claude Opus 4.8", efforts: [] }], efforts: ["low", "high"] });
T.setSettings({ router_kind: "cursor", router_model: "claude-opus-4-8[context=1m,effort=high,fast=false]", router_effort: "" });
T.renderCalicoHeadPop();
assert.ok(!pop.innerHTML.includes("data-pick-effort"), "baked-effort cursor model hides the effort section");

T.setSup({ router: { alive: true, kind: "agy", model: "gemini-4-pro-high", effort: "", status: "idle", context: 20 }, workers: [] });
T.setCatalog("agy", { kind: "agy", default: "gemini-4-pro-high", models: [{ id: "gemini-4-pro-high", label: "Gemini 4 Pro (High)" }], efforts: ["low", "high"] });
T.setSettings({ router_kind: "antigravity", router_model: "gemini-4-pro-high", router_effort: "" });
T.renderCalicoHeadPop();
assert.ok(!pop.innerHTML.includes("data-pick-effort"), "effort-suffixed agy model hides the effort section");

// Clicking an effort pill (chpPickEffort) saves router_effort via POST /api/super/settings.
(async () => {
  T.setSup({ router: claudeRouter, workers: [] });
  T.setCatalog("claude", claudeCatalog);
  T.setSettings({ router_kind: "claude", router_model: "claude-sonnet-4-6", router_effort: "medium" });
  T.renderCalicoHeadPop();

  const before = settingsPosts.length;
  await T.chpPickEffort("high");
  assert.equal(settingsPosts.length, before + 1, "effort pick must issue exactly one settings POST");
  const post = settingsPosts[settingsPosts.length - 1];
  assert.equal(post.url, "/api/super/settings");
  assert.equal(post.method, "POST");
  assert.equal(post.body.settings.router_effort, "high", "POST body must carry the picked router_effort");
  assert.equal(post.body.settings.router_model, "claude-sonnet-4-6", "effort save must preserve the model");
  assert.equal(T.getSettings().router_effort, "high", "local settings base must reflect the new effort");
  assert.equal(T.getRouter().pending, true, "a live router marks the effort change pending until idle");
  T.renderCalicoHeadPop();
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-pick-effort="high"'), "re-render highlights the saved effort");

  console.log("topbar effort picker contracts ok");
})().then(
  () => {},
  (err) => { console.error(err); process.exit(1); },
);
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("topbar effort picker contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}

// TestTopbarEngineSwitchPreviewEffortVM exercises cross-engine preview thinking
// effort selection in web/app.js inside a Node VM:
//   - previewing an effort-capable engine renders .pop-sec-effort immediately
//     with current effective effort inherited (or smoothly downgraded, e.g.
//     max -> xhigh on Codex)
//   - picking an effort in preview remembers it without posting /api/super/settings
//     and smoothly aligns when switching preview models (and hides on models
//     without effort support)
//   - confirming submits kind + model + effort atomically (including
//     effort_explicit: true when the user explicitly chooses 默认)
//   - force-switching after 409 router_busy preserves the chosen preview effort
//   - engines without effort support (Cursor, effort-suffixed agy default,
//     effort-less plugins) never render the segmented effort bar
//   - canceling preview resets the preview effort cleanly
func TestTopbarEngineSwitchPreviewEffortVM(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const webAppSrc = bundle.readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

async function runSuite(label, appSrc) {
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
      offsetWidth: 320, offsetHeight: 42, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {}, _popoverOpen: false,
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((f) => f !== fn)); },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains(n) { return n === el || Object.values(el._qs).includes(n); },
      append(...ns) {
        for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); }
        el.firstElementChild = el.children[0] || null;
      },
      appendChild(c) { c.parentNode = el; el.children.push(c); el.firstElementChild = el.children[0] || null; return c; },
      remove() {
        if (el.parentNode && Array.isArray(el.parentNode.children)) {
          const i = el.parentNode.children.indexOf(el);
          if (i >= 0) el.parentNode.children.splice(i, 1);
          el.parentNode.firstElementChild = el.parentNode.children[0] || null;
        }
      }, after() {}, focus() { el._focused = true; }, blur() {}, click() {}, scrollIntoView() {},
      showPopover() { el._popoverOpen = true; }, hidePopover() { el._popoverOpen = false; },
      matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
      getBoundingClientRect() { return { top: 9, bottom: 51, left: 8, right: 192, width: 184, height: 42 }; },
    };
    return el;
  }
  function okJSON(data, status = 200) {
    return { ok: status >= 200 && status < 300, status, headers: { get: () => null }, text: async () => JSON.stringify(data), json: async () => data };
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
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

  const docListeners = new Map();
  const storage = new Map();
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
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  const catalogs = {
    claude: {
      kind: "claude",
      default: "claude-opus-4-6",
      models: [{ id: "claude-opus-4-6", label: "Claude Opus 4.6", efforts: ["low", "medium", "high", "xhigh", "max"] }],
      efforts: ["low", "medium", "high", "xhigh", "max"],
    },
    codex: {
      kind: "codex",
      default: "gpt-5.4",
      models: [
        { id: "gpt-5.4", label: "GPT-5.4", efforts: ["low", "medium", "high", "xhigh"] },
        { id: "gpt-5.3", label: "GPT-5.3", efforts: ["low", "medium", "high"] },
        { id: "gpt-5-fixed", label: "GPT-5 Fixed", efforts: [] },
      ],
      efforts: ["low", "medium", "high", "xhigh"],
    },
    agy: {
      kind: "agy",
      default: "gemini-3.1-pro-high",
      models: [
        { id: "gemini-3.1-pro-high", label: "Gemini 3.1 Pro (High)", efforts: [] },
        { id: "claude-sonnet-4-6", label: "Claude Sonnet 4.6", efforts: ["low", "medium", "high", "xhigh", "max"] },
      ],
      efforts: ["low", "medium", "high", "xhigh"],
    },
    cursor: {
      kind: "cursor",
      default: "auto",
      models: [{ id: "auto", label: "Auto", efforts: [] }],
      efforts: [],
    },
    "plugin-effort": {
      kind: "plugin-effort",
      default: "pe-1",
      models: [{ id: "pe-1", label: "PE 1", efforts: ["low", "medium", "high"] }],
      efforts: ["low", "medium", "high"],
    },
    "plugin-plain": {
      kind: "plugin-plain",
      default: "pp-1",
      models: [{ id: "pp-1", label: "PP 1", efforts: [] }],
      efforts: [],
    },
  };

  const settingsPosts = [];
  const enginePosts = [];
  let nextEngineHandler = null;
  let currentSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "max" };
  let superResp = {
    router: { alive: true, status: "idle", kind: "claude", model: "claude-opus-4-6", effort: "max", context: 15 },
    entries: [], pending: [], pinned: [], workers: [],
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "preview-effort-uuid" }, performance: { now: () => 1000 },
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
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, opts = {}) => {
      const u = String(url);
      const body = opts.body ? JSON.parse(opts.body) : null;
      if (u === "/api/super/engines") {
        return okJSON({
          engines: [
            { kind: "claude", label: "Claude", installed: true },
            { kind: "codex", label: "Codex", installed: true },
            { kind: "antigravity", label: "Antigravity", installed: true },
            { kind: "cursor", label: "Cursor", installed: true },
            { kind: "plugin-effort", label: "Plugin Effort", installed: true, plugin: true },
            { kind: "plugin-plain", label: "Plugin Plain", installed: true, plugin: true },
          ],
          current: currentSettings.router_kind,
        });
      }
      if (u.startsWith("/api/models?")) {
        const kind = new URL(u, "http://127.0.0.1").searchParams.get("kind") || "";
        return okJSON(catalogs[kind] || { kind, default: "", models: [], efforts: [] });
      }
      if (u === "/api/super/settings") {
        if (String(opts.method || "GET").toUpperCase() === "POST") {
          settingsPosts.push(body);
          if (body && body.settings) currentSettings = { ...currentSettings, ...body.settings };
        }
        return okJSON({ settings: currentSettings, policies: [] });
      }
      if (u === "/api/super/router/engine") {
        enginePosts.push(body);
        if (nextEngineHandler) return nextEngineHandler(body);
        const nextSettings = { router_kind: body.kind, router_model: body.model || "" };
        if (body.effort) nextSettings.router_effort = body.effort;
        currentSettings = nextSettings;
        superResp = {
          ...superResp,
          router: { ...superResp.router, kind: body.kind === "antigravity" ? "agy" : body.kind, model: body.model || "", effort: body.effort || "" },
        };
        return okJSON({ ok: true, switched: true, mode: "restart", kind: body.kind, current: body.kind, settings: nextSettings }, 202);
      }
      if (u === "/api/super") return okJSON(superResp);
      return okJSON({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = {" +
    " setSup: (s) => { sup = normSup(s); chpPopSig = ''; }," +
    " setChpOpen: (v) => { chpOpen = !!v; }," +
    " setSettings: (s) => { chpSyncSettingsBase(s, sup.router); chpPopSig = ''; }," +
    " getSettings: () => chpSettingsBase," +
    " getRouter: () => sup.router," +
    " setLang: (l) => CalicoI18n.setLang(l)," +
    " ensureChpEngines, chpChooseEngine, chpPickPreviewModel, chpPickPreviewEffort, chpCancelEnginePreview, chpConfirmEngineSwitch, renderCalicoHeadPop, renderCalicoHead" +
    " };\n})();",
  );
  vm.runInNewContext(instrumented, ctx, { filename: label });
  const T = ctx.__test;
  const pop = getEl("#calico-head-pop");
  T.setLang("zh");
  T.setSup(superResp);
  T.setSettings(currentSettings);
  T.setChpOpen(true);
  await T.ensureChpEngines(true);

  // 1) Previewing Codex from Claude (effort=max) renders effort bar immediately and smoothly aligns max -> xhigh.
  await T.chpChooseEngine("codex");
  let html = pop.innerHTML;
  assert.ok(html.includes("pop-sec-effort"), label + ": Codex preview must render effort section");
  for (const val of ["", "low", "medium", "high", "xhigh"]) {
    assert.ok(html.includes('data-preview-effort="' + val + '"'), label + ": Codex preview missing effort option " + (val || "default"));
  }
  assert.ok(!html.includes('data-preview-effort="max"'), label + ": Codex preview must not render unsupported max option");
  assert.ok(html.includes('aria-pressed="true" data-preview-effort="xhigh"'), label + ": max from Claude smoothly aligns to xhigh on Codex");

  // 2) Clicking a preview effort via DOM delegation updates preview selection without posting /api/super/settings.
  const effBtn = makeEl("eff-high");
  effBtn.dataset = { previewEffort: "high" };
  effBtn.disabled = false;
  effBtn.closest = (sel) => (sel === "[data-preview-effort]" ? effBtn : null);
  pop._qs["__eff"] = effBtn;
  const beforeSettingsPosts = settingsPosts.length;
  doc.dispatch("click", { target: effBtn });
  assert.equal(settingsPosts.length, beforeSettingsPosts, label + ": preview effort pick must NOT POST /api/super/settings");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": clicked preview effort becomes active");

  // 3) Switching preview models aligns effort smoothly and hides on effort-less model, then restores when returning.
  T.chpPickPreviewEffort("xhigh");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="xhigh"'));
  T.chpPickPreviewModel("gpt-5.3"); // only low/medium/high
  assert.ok(!pop.innerHTML.includes('data-preview-effort="xhigh"'), label + ": gpt-5.3 drops xhigh button");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": xhigh smoothly aligns to high on gpt-5.3");
  T.chpPickPreviewModel("gpt-5-fixed"); // efforts: []
  assert.ok(!pop.innerHTML.includes("pop-sec-effort"), label + ": effort-less preview model hides effort section");
  T.chpPickPreviewModel("gpt-5.4"); // returns to effort-capable model
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": returning to effort-capable model keeps aligned selection");

  // 4) Cancel preview resets preview effort cleanly; re-entering preview re-seeds from current router.
  T.chpPickPreviewEffort("low");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="low"'));
  T.chpCancelEnginePreview();
  await T.chpChooseEngine("codex");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="xhigh"'), label + ": canceled preview effort does not leak into next preview");

  // 5) Confirming submits engine + model + chosen effort atomically and updates live UI state.
  enginePosts.length = 0;
  T.chpPickPreviewEffort("low");
  await T.chpConfirmEngineSwitch();
  assert.equal(enginePosts.length, 1, label + ": confirm submits one switch POST");
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "low", confirm: true }, label + ": atomic switch POST includes chosen effort");
  assert.equal(T.getRouter().kind, "codex");
  assert.equal(T.getRouter().model, "gpt-5.4");
  assert.equal(T.getRouter().effort, "low", label + ": local router state adopts switched effort");
  assert.equal(getEl("#calico-head-effort").textContent, "· 低", label + ": topbar head reflects new effort immediately");

  // 6) Explicitly picking 默认 ("") in preview sends effort_explicit: true and clears prior effort even when backend omits router_effort (omitempty).
  currentSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "high" };
  superResp = { router: { alive: true, status: "idle", kind: "claude", model: "claude-opus-4-6", effort: "high", context: 15 }, entries: [], pending: [], pinned: [], workers: [] };
  T.setSup(superResp);
  T.setSettings(currentSettings);
  await T.chpChooseEngine("codex");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": inherits current high effort on Codex");
  T.chpPickPreviewEffort("");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort=""'), label + ": picking 默认 highlights default pill");
  enginePosts.length = 0;
  await T.chpConfirmEngineSwitch();
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "", effort_explicit: true, confirm: true }, label + ": explicit default sends effort_explicit: true");
  assert.equal(T.getRouter().effort, "", label + ": router effort clears after explicit default");
  await new Promise((r) => setImmediate(r));
  T.renderCalicoHeadPop();
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-pick-effort=""'), label + ": live popover highlights 默认 after omitempty settings response");

  // 7) Force-switch after 409 router_busy preserves chosen preview effort.
  currentSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "high" };
  superResp = { router: { alive: true, status: "working", kind: "claude", model: "claude-opus-4-6", effort: "high", context: 15 }, entries: [], pending: [], pinned: [], workers: [] };
  T.setSup(superResp);
  T.setSettings(currentSettings);
  await T.chpChooseEngine("codex");
  T.chpPickPreviewEffort("medium");
  enginePosts.length = 0;
  nextEngineHandler = () => okJSON({ error: "busy", code: "router_busy" }, 409);
  await T.chpConfirmEngineSwitch();
  assert.deepEqual(enginePosts[0], { kind: "codex", model: "gpt-5.4", effort: "medium", confirm: true });
  nextEngineHandler = null;
  await T.chpConfirmEngineSwitch({ force: true });
  assert.deepEqual(enginePosts[1], { kind: "codex", model: "gpt-5.4", effort: "medium", confirm: true, force: true }, label + ": force retry preserves preview effort");

  // 8) Engines without effort support (Cursor, effort-suffixed agy default, effort-less plugin) hide effort bar;
  //    switching to an effort-capable agy model or effort-capable plugin shows it immediately.
  currentSettings = { router_kind: "claude", router_model: "claude-opus-4-6", router_effort: "high" };
  superResp = { router: { alive: true, status: "idle", kind: "claude", model: "claude-opus-4-6", effort: "high", context: 15 }, entries: [], pending: [], pinned: [], workers: [] };
  T.setSup(superResp);
  T.setSettings(currentSettings);

  await T.chpChooseEngine("cursor");
  assert.ok(!pop.innerHTML.includes("pop-sec-effort") && !pop.innerHTML.includes("data-preview-effort"), label + ": Cursor preview hides effort section");

  await T.chpChooseEngine("plugin-plain");
  assert.ok(!pop.innerHTML.includes("pop-sec-effort") && !pop.innerHTML.includes("data-preview-effort"), label + ": effort-less plugin preview hides effort section");

  await T.chpChooseEngine("antigravity");
  assert.ok(!pop.innerHTML.includes("pop-sec-effort"), label + ": effort-suffixed agy default hides effort section");
  T.chpPickPreviewModel("claude-sonnet-4-6");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": effort-capable agy model shows effort section inheriting current high");

  await T.chpChooseEngine("plugin-effort");
  assert.ok(pop.innerHTML.includes('aria-pressed="true" data-preview-effort="high"'), label + ": effort-capable plugin shows effort section inheriting high");
  T.chpPickPreviewEffort("medium");
  enginePosts.length = 0;
  await T.chpConfirmEngineSwitch();
  assert.deepEqual(enginePosts[0], { kind: "plugin-effort", model: "pe-1", effort: "medium", confirm: true }, label + ": plugin atomic switch submits chosen effort");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("topbar engine switch preview effort VM ok (web/app.js)");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("topbar engine switch preview effort VM test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
