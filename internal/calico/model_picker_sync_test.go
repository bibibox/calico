package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebModelPickerExternalSyncRegression guards against the top-bar model
// picker showing a stale checkmark after router_model changes outside the
// popover (e.g. CLI, another tab, Settings page, or backend restart), while
// preserving both the explicit "default model" ("") choice and freshly saved
// pending-restart selections.
func TestWebModelPickerExternalSyncRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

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

function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function okJSON(data) {
  return { ok: true, status: 200, json: async () => data };
}

function checkedModelId(html) {
  const re = /<button[^>]*aria-checked="true"[^>]*data-pick-model="([^"]*)"/g;
  const hits = [];
  let m;
  while ((m = re.exec(html)) !== null) hits.push(m[1]);
  assert.equal(hits.length, 1, "expected exactly 1 checked model row, got " + JSON.stringify(hits) + " in:\n" + html);
  return hits[0];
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
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 320, offsetHeight: 360,
    isConnected: true,
    _qs: {},
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll() { return []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(n) { return n === el; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") el.children.push(n); },
    appendChild(c) { el.children.push(c); return c; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
    remove() {}, focus() {}, blur() {}, click() {},
    showPopover() { el.open = true; },
    hidePopover() { el.open = false; },
    matches(sel) { return sel === ":popover-open" ? !!el.open : false; },
    getBoundingClientRect() { return { top: 0, bottom: 48, left: 0, right: 200, width: 200, height: 48 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const CATALOG = {
  kind: "agy",
  default: "gemini-4-carbon-high",
  models: [
    { id: "gemini-4-carbon-high", label: "Gemini 4 Carbon (High)" },
    { id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" },
    { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" },
  ],
  efforts: [],
};

async function flushMicrotasks(n = 8) {
  for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r));
}

async function runSuite(bundlePath) {
  const appSrc = require("./scripts/web-bundle.cjs").readWebAsset(bundlePath);
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  const pop = getEl("#calico-head-pop");
  pop.showPopover = () => { pop.open = true; };
  pop.hidePopover = () => { pop.open = false; };

  let serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-medium", rotate_pct: 60 };
  let serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-medium", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  let settingsGetCount = 0;
  let settingsGetOverride = null;
  const savedPayloads = [];

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  doc.activeElement = doc.body;
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1280, innerHeight: 800,
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "sync-test-uuid" },
    performance: { now: () => 1000 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      if (u.startsWith("/api/models?")) return okJSON(CATALOG);
      if (u === "/api/super/engines") return okJSON({ engines: [{ kind: "antigravity", label: "Antigravity", installed: true }] });
      if (u === "/api/super/settings") {
        if (body && body.settings) {
          savedPayloads.push(body.settings);
          serverSettings = { ...body.settings };
          return okJSON({ settings: { ...serverSettings } });
        }
        settingsGetCount++;
        if (settingsGetOverride) return settingsGetOverride();
        return okJSON({ settings: { ...serverSettings } });
      }
      if (u === "/api/super") return okJSON(serverSuper);
      return okJSON({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setView: (v) => { view = v; }, applyLiveSuper, renderCalicoHead, renderCalicoHeadPop, chpPickModel, ensureChpPopData, closeCalicoHeadPop, getState: () => ({ chpOpen, chpSettingsLoaded, chpSettingsStale, chpSettingsDirty, chpSettingsBase }) };\n})();",
  );
  vm.runInNewContext(instrumented, ctx, { filename: bundlePath });
  const T = ctx.__test;
  T.setView("calico");

  const openPopover = () => { pop.open = true; pop.dispatch("beforetoggle", { newState: "open" }); };
  const closePopover = () => { pop.open = false; pop.dispatch("beforetoggle", { newState: "closed" }); pop.dispatch("toggle", { newState: "closed" }); };

  // ── 1) First open loads A -> external change to B + SSE r.model=B -> reopen checks B without reverting ──
  T.applyLiveSuper(serverSuper);
  await flushMicrotasks();
  const getsBeforeFirstOpen = settingsGetCount;
  openPopover();
  await flushMicrotasks();
  assert.equal(settingsGetCount - getsBeforeFirstOpen, 1, bundlePath + ": first open must fetch /api/super/settings");
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium", bundlePath + ": first open checks A");
  closePopover();

  // Backend switches externally to B and restarts; SSE pushes r.model = B.
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-high", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  assert.equal(T.getState().chpSettingsStale, true, bundlePath + ": SSE r.model change must mark cached settings stale");

  // Hold the reopen GET so we can verify frame-0 paint before settings respond.
  const getsBeforeReopen = settingsGetCount;
  const reopenGet = makeDeferred();
  settingsGetOverride = () => reopenGet.promise;
  openPopover();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": reopen frame 0 must immediately trust live r.model=B");
  reopenGet.resolve(okJSON({ settings: { ...serverSettings } }));
  settingsGetOverride = null;
  await flushMicrotasks();
  assert.equal(settingsGetCount - getsBeforeReopen, 1, bundlePath + ": reopen must refresh /api/super/settings");
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": settled reopen keeps B checked");
  assert.equal(T.getState().chpSettingsStale, false, bundlePath + ": settled refresh clears stale flag");
  closePopover();

  // Transient settings GET failure on reopen after another external switch must NOT fall back to old cache.
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-carbon-high", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-carbon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  settingsGetOverride = () => Promise.reject(new Error("transient settings error"));
  openPopover();
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-carbon-high", bundlePath + ": failed settings refresh must keep live r.model instead of reverting to stale cache");
  settingsGetOverride = null;

  // ── 2) Live SSE external switch while popover is ALREADY open ──
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-high", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  const openGet = makeDeferred();
  settingsGetOverride = () => openGet.promise;
  T.applyLiveSuper(serverSuper);
  T.renderCalicoHead();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": open popover reflects SSE r.model immediately");
  openGet.resolve(okJSON({ settings: { ...serverSettings } }));
  settingsGetOverride = null;
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": open popover reconciles silently with /api/super/settings");
  closePopover();

  // ── 3) External change WITHOUT router restart (r.model stays high, pending flips true) ──
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-medium", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: true },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  openPopover();
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium", bundlePath + ": reopen reconciles pending external router_model change");
  closePopover();

  // ── 4a) Explicit "default model" ("") with concrete r.model (pending=false) stays checked on default ──
  serverSettings = { router_kind: "antigravity", router_model: "", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-carbon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  openPopover();
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": default setting \"\" must check default row even when r.model has a concrete name");
  // Unrelated SSE tick (context update) with same r.model must not break default check.
  T.applyLiveSuper({ ...serverSuper, router: { ...serverSuper.router, context: 35 } });
  T.renderCalicoHead();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": SSE context tick preserves default check");
  closePopover();
  const defReopenGet = makeDeferred();
  settingsGetOverride = () => defReopenGet.promise;
  openPopover();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": reopening with unchanged r.model keeps default checked on frame 0");
  defReopenGet.resolve(okJSON({ settings: { ...serverSettings } }));
  settingsGetOverride = null;
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": settled reopen keeps default checked");

  // ── 4b) Picking default ("") on an alive router running a concrete model keeps default checked while pending ──
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-high", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  await flushMicrotasks();
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: true },
    entries: [], pending: [], pinned: [], workers: [],
  };
  await T.chpPickModel("");
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": picking default on live router checks default row while pending");
  closePopover();
  openPopover();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": reopening while default switch is pending keeps default checked on frame 0");
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "", bundlePath + ": settled reopen while default switch is pending keeps default checked");

  // ── 5) Picking concrete model pending restart -> convergence -> later external revert back to old model ──
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-medium", rotate_pct: 70 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-medium", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium");

  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-medium", alive: true, status: "idle", pending: true },
    entries: [], pending: [], pinned: [], workers: [],
  };
  await T.chpPickModel("gemini-4-neon-high");
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": freshly saved pending model must stay checked over old running model");

  // Router finishes restart -> converges onto gemini-4-neon-high.
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  T.renderCalicoHead();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high", bundlePath + ": convergence keeps high checked");
  closePopover();

  // Later externally switched BACK to gemini-4-neon-medium (A -> B -> A loop).
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-medium", rotate_pct: 85 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-medium", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);
  openPopover();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium", bundlePath + ": post-convergence external switch back to A is detected");
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium");

  // ── 6) Stale GET race cannot overwrite newer chpPickModel POST, and clicking old A after drift to B works + preserves other fields ──
  closePopover();
  serverSettings = { router_kind: "antigravity", router_model: "gemini-4-neon-high", rotate_pct: 90 };
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: false },
    entries: [], pending: [], pinned: [], workers: [],
  };
  T.applyLiveSuper(serverSuper);

  const staleGet = makeDeferred();
  let getCall = 0;
  settingsGetOverride = () => {
    getCall++;
    if (getCall === 1) return staleGet.promise;
    return okJSON({ settings: { ...serverSettings } });
  };
  openPopover();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-high");

  savedPayloads.length = 0;
  // User clicks gemini-4-neon-medium (the previously cached model!) while reopen GET is still pending.
  serverSuper = {
    router: { kind: "agy", model: "gemini-4-neon-high", alive: true, status: "idle", pending: true },
    entries: [], pending: [], pinned: [], workers: [],
  };
  await T.chpPickModel("gemini-4-neon-medium");
  assert.equal(savedPayloads.length, 1, bundlePath + ": clicking old cached model after external drift must NOT no-op");
  assert.equal(savedPayloads[0].router_model, "gemini-4-neon-medium");
  assert.equal(savedPayloads[0].rotate_pct, 90, bundlePath + ": drifted chpPickModel must refresh settings before saving to avoid clobbering unrelated fields");

  // Now the superseded older GET resolves with stale data — must be ignored.
  staleGet.resolve(okJSON({ settings: { router_kind: "antigravity", router_model: "gemini-4-neon-high", rotate_pct: 60 } }));
  settingsGetOverride = null;
  await flushMicrotasks();
  assert.equal(checkedModelId(pop.innerHTML), "gemini-4-neon-medium", bundlePath + ": superseded GET must not overwrite newer POST selection");
}

(async () => {
  await runSuite("web/app.js");
  console.log("web model picker external sync regression ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("model picker sync regression test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
