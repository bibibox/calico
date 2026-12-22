package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookV31PinAndTaskRegressions covers the 6 P1/P2 frontend
// contracts for Notebook v3.1 topic pinning and multi-task fusion:
//  1. Concurrent pin out-of-order response convergence & per-topic 400 rollback
//     (preserving other committed/pending pins in UI and localStorage).
//  2. Legacy backend missing pinned_topics hydration preservation (never
//     defaulting to [] in sup/cache) + one-time upgrade migration on first
//     explicit [] + subsequent explicit [] clearing local pins.
//  3. Multiple tasks matching the same topic row (via shared worker or root
//     message) all render deduplicated step lists and file/worker actions
//     within the borderless 256px layout.
//  4. Out-of-window pinned topics synthesize lightweight rows with unpin
//     controls, and 21+ pinned topics are never truncated by the 20-row cap.
//  5. Untitled rows render no pin button and toggleTopicPin rejects empty topic.
//  6. Case-insensitive topic pin matching (trim().toLowerCase(), aligned with
//     backend strings.EqualFold) across frontend and cache.
func TestWebNotebookV31PinAndTaskRegressions(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebAppJS(rootDir);
const threadSrc = bundle.readWebAppThreadJS(rootDir);
const cssSrc = bundle.readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");

function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function makeJSONResponse(data, status = 200) {
  const txt = JSON.stringify(data);
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: () => "application/json" },
    json: async () => data,
    text: async () => txt,
  };
}

// ─── A. Snapshot cache explicit pinned_topics & case-insensitive dedup ───
{
  const label = "web/cache.js", src = cacheSrc;
  const cCtx = {
    window: {}, globalThis: {},
    location: { origin: "http://127.0.0.1:7788" },
    TextEncoder, Uint8Array, DataView, ArrayBuffer, Math, Number, String, Object, Array, Set, Date, JSON,
  };
  cCtx.window = cCtx; cCtx.globalThis = cCtx;
  vm.runInNewContext(src, cCtx, { filename: label });
  const C = cCtx.window.__calicoCache;
  const map = new Map();
  const st = {
    getItem: (k) => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => map.set(k, String(v)),
    removeItem: (k) => map.delete(k),
  };

  // Missing pinned_topics on legacy backend must NOT be filled as [] in snapshot cache
  C.writeNow({
    sup: { router: { status: "idle", alive: true }, entries: [{ id: "e1", role: "user", text: "hi", at: new Date().toISOString() }], workers: [] },
    state: null,
  }, { origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  const snapLegacy = C.read({ origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  assert.equal(Object.prototype.hasOwnProperty.call(snapLegacy.sup, "pinned_topics"), false, label + ": omits pinned_topics when absent in legacy payload");

  // Explicit pinned_topics deduplicates case-insensitively while preserving display casing
  C.writeNow({
    sup: { router: { status: "idle", alive: true }, entries: [{ id: "e1", role: "user", text: "hi", at: new Date().toISOString() }], pinned_topics: ["Example", "  example ", "Beta"], workers: [] },
    state: null,
  }, { origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  const snapCase = C.read({ origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  assert.equal(Object.prototype.hasOwnProperty.call(snapCase.sup, "pinned_topics"), true, label + ": keeps explicit pinned_topics");
  assert.equal(snapCase.sup.pinned_topics.join("|"), "Example|Beta", label + ": deduplicates pinned_topics case-insensitively");
}

// ─── B. Full Frontend Runtime VM Helper ───
function createAppHarness(label, src, opts = {}) {
  const storage = new Map(opts.storageEntries || []);
  const openedFiles = [];
  const fetchCalls = [];
  let nowMs = opts.nowMs || Date.now();
  let fetchHandler = opts.fetchHandler || (async () => makeJSONResponse({ ok: true }));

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
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, value: "", textContent: "", _innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 256, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", height: "", maxHeight: "", clipPath: "", width: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el, matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 256, width: 256, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1280, innerHeight: 720,
    visualViewport: { height: 720, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "reg-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({
      get matches() {
        if (q === "(min-width: 1px)") return true;
        if (q.includes("prefers-reduced-motion: reduce")) return true;
        if (q.includes("min-width: 1280px") && q.includes("hover: hover")) return true;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      const bodyStr = typeof init.body === "string" ? init.body : "";
      const rec = { url: u, method: init.method || "GET", body: bodyStr, parsed: bodyStr ? JSON.parse(bodyStr) : null };
      fetchCalls.push(rec);
      return fetchHandler(rec);
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  openFile = (p) => { globalThis.__openedFiles.push(String(p || '')); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s, o) => { sup = normSup(s, o || null); },",
    "    getSup: () => sup,",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    loadNotebook,",
    "    getServerHasPinnedTopics: () => serverHasPinnedTopics,",
    "    getMigrationPromise: () => _pinnedTopicsMigrationPromise,",
    "    syncNotebookVisibility, renderNotebook, renderCalicoThreadsMenu, toggleTopicPin, markTopicRead,",
    "    writeSnapNow: () => window.__calicoCache.writeNow({ sup, state: localState }, { origin: location.origin, token: '', storage: localStorage }),",
    "    readSnap: () => window.__calicoCache.read({ origin: location.origin, token: '', storage: localStorage }),",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedFiles = openedFiles;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  vm.runInContext(threadSrc, ctx, { filename: label + ":thread" });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  return {
    T, ctx, storage, fetchCalls, openedFiles, getEl, makeEl,
    setFetchHandler(fn) { fetchHandler = fn; },
    nowMs,
  };
}

function readStoredPinnedKeys(storage) {
  const raw = JSON.parse(storage.get("calico.pinnedTopics") || "[]");
  return raw.map((x) => (typeof x === "string" ? x : (x?.topic || x?.key || ""))).map((s) => String(s).trim().toLowerCase()).filter(Boolean);
}

async function flushMicrotasks(n = 8) {
  for (let i = 0; i < n; i++) await Promise.resolve();
}

function extractCardByPick(html, rootId) {
  const parts = html.split('<div class="th-card');
  for (let i = 1; i < parts.length; i++) {
    const chunk = '<div class="th-card' + parts[i];
    if (chunk.includes('data-th-pick="' + rootId + '"')) return chunk;
  }
  return "";
}

async function runFrontendRegressions(label, src) {
  const nowMs = Date.now();
  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();

  // ── 1. P1 Concurrent pin out-of-order convergence & partial 400 rollback ──
  {
    const H = createAppHarness(label + "#1-out-of-order", src, { nowMs });
    const entries = [
      { id: "r1", role: "user", text: "讨论 Alpha", at: isoAgo(180), topic: "Alpha" },
      { id: "r1b", role: "calico", text: "好的 Alpha", at: isoAgo(179), re: { entry: "r1" }, topic: "Alpha" },
      { id: "r1c", role: "user", text: "收到 Alpha", at: isoAgo(178), re: { entry: "r1b" }, topic: "Alpha" },
      { id: "r2", role: "user", text: "讨论 Beta", at: isoAgo(170), topic: "Beta" },
      { id: "r2b", role: "calico", text: "好的 Beta", at: isoAgo(169), re: { entry: "r2" }, topic: "Beta" },
      { id: "r2c", role: "user", text: "收到 Beta", at: isoAgo(168), re: { entry: "r2b" }, topic: "Beta" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    // 1a. [Alpha, Beta] arrives FIRST (for Beta), stale [Alpha] arrives SECOND (for Alpha) -> Beta must NOT disappear
    const defA = makeDeferred();
    const defB = makeDeferred();
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        if (req.parsed?.topic === "Alpha") return defA.promise;
        if (req.parsed?.topic === "Beta") return defB.promise;
      }
      return makeJSONResponse({ ok: true });
    });
    const pA = H.T.toggleTopicPin("alpha", "r1", "Alpha", "Alpha");
    const pB = H.T.toggleTopicPin("beta", "r2", "Beta", "Beta");
    await flushMicrotasks();
    assert.equal(H.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin")).length, 2, label + ": 1a dispatches both Alpha and Beta requests");

    defB.resolve(makeJSONResponse({ ok: true, pinned: true, pinned_topics: ["Alpha", "Beta"] }, 200));
    await pB;
    defA.resolve(makeJSONResponse({ ok: true, pinned: true, pinned_topics: ["Alpha"] }, 200));
    await pA;

    const htmlAfterOOO = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(extractCardByPick(htmlAfterOOO, "r1").includes('data-th-pinned="1"'), true, label + ": 1a Alpha stays pinned after out-of-order response");
    assert.equal(extractCardByPick(htmlAfterOOO, "r2").includes('data-th-pinned="1"'), true, label + ": 1a Beta does NOT disappear when stale [Alpha] lands second");
    const keysOOO = readStoredPinnedKeys(H.storage);
    assert.equal(keysOOO.includes("alpha") && keysOOO.includes("beta"), true, label + ": 1a localStorage keeps both Alpha and Beta");
  }

  {
    // 1b. Late 400 on Alpha after Beta succeeded -> ONLY Alpha rolls back; Beta stays pinned in UI & localStorage
    const H = createAppHarness(label + "#1-partial-400", src, { nowMs });
    const entries = [
      { id: "r1", role: "user", text: "讨论 Alpha", at: isoAgo(180), topic: "Alpha" },
      { id: "r1b", role: "calico", text: "好的 Alpha", at: isoAgo(179), re: { entry: "r1" }, topic: "Alpha" },
      { id: "r1c", role: "user", text: "收到 Alpha", at: isoAgo(178), re: { entry: "r1b" }, topic: "Alpha" },
      { id: "r2", role: "user", text: "讨论 Beta", at: isoAgo(170), topic: "Beta" },
      { id: "r2b", role: "calico", text: "好的 Beta", at: isoAgo(169), re: { entry: "r2" }, topic: "Beta" },
      { id: "r2c", role: "user", text: "收到 Beta", at: isoAgo(168), re: { entry: "r2b" }, topic: "Beta" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    const defA = makeDeferred();
    const defB = makeDeferred();
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        if (req.parsed?.topic === "Alpha") return defA.promise;
        if (req.parsed?.topic === "Beta") return defB.promise;
      }
      return makeJSONResponse({ ok: true });
    });
    const pA = H.T.toggleTopicPin("alpha", "r1", "Alpha", "Alpha");
    const pB = H.T.toggleTopicPin("beta", "r2", "Beta", "Beta");
    await flushMicrotasks();

    defB.resolve(makeJSONResponse({ ok: true, pinned: true, pinned_topics: ["Beta"] }, 200));
    await pB;
    defA.resolve(makeJSONResponse({ error: "rejected topic" }, 400));
    await pA;

    const htmlAfter400 = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(extractCardByPick(htmlAfter400, "r1").includes('data-th-pinned="1"'), false, label + ": 1b Alpha rolls back to unpinned on 400");
    assert.equal(extractCardByPick(htmlAfter400, "r2").includes('data-th-pinned="1"'), true, label + ": 1b Beta stays pinned in UI when Alpha returns late 400");
    const keys400 = readStoredPinnedKeys(H.storage);
    assert.equal(keys400.includes("beta") && !keys400.includes("alpha"), true, label + ": 1b localStorage keeps Beta and removes only failed Alpha");
  }

  {
    // 1c. Same-topic rapid toggle (Pin then Unpin) serializes per topic without race
    const H = createAppHarness(label + "#1-same-topic-serial", src, { nowMs });
    const entries = [
      { id: "r1", role: "user", text: "讨论 Alpha", at: isoAgo(180), topic: "Alpha" },
      { id: "r1b", role: "calico", text: "好的 Alpha", at: isoAgo(179), re: { entry: "r1" }, topic: "Alpha" },
      { id: "r1c", role: "user", text: "收到 Alpha", at: isoAgo(178), re: { entry: "r1b" }, topic: "Alpha" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    const def1 = makeDeferred();
    const def2 = makeDeferred();
    let callN = 0;
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        callN++;
        return callN === 1 ? def1.promise : def2.promise;
      }
      return makeJSONResponse({ ok: true });
    });
    const p1 = H.T.toggleTopicPin("alpha", "r1", "Alpha", "Alpha");
    await flushMicrotasks();
    assert.equal(callN, 1, label + ": 1c first pin request is in-flight");
    const p2 = H.T.toggleTopicPin("alpha", "r1", "Alpha", "Alpha");
    await flushMicrotasks();
    assert.equal(callN, 1, label + ": 1c second toggle on same topic queues until first settles");

    def1.resolve(makeJSONResponse({ ok: true, pinned: true, pinned_topics: ["Alpha"] }, 200));
    await p1;
    await flushMicrotasks();
    const pinCalls1c = H.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin"));
    assert.equal(callN, 2, label + ": 1c second toggle dispatches after first settles");
    assert.equal(pinCalls1c.length, 2, label + ": 1c exactly two pin requests dispatched");
    assert.equal(pinCalls1c[0].parsed?.pinned, true, label + ": 1c first request sends pinned=true");
    assert.equal(pinCalls1c[1].parsed?.pinned, false, label + ": 1c second request sends pinned=false");
    assert.equal(extractCardByPick(H.getEl("#calico-threads-list").innerHTML, "r1").includes('data-th-pinned="1"'), false, label + ": 1c UI keeps newer unpinned intent while unpin is in-flight");

    def2.resolve(makeJSONResponse({ ok: true, pinned: false, pinned_topics: [] }, 200));
    await p2;
    assert.equal(extractCardByPick(H.getEl("#calico-threads-list").innerHTML, "r1").includes('data-th-pinned="1"'), false, label + ": 1c final UI state converges to unpinned");
    assert.equal(readStoredPinnedKeys(H.storage).length, 0, label + ": 1c final localStorage converges to empty");
  }

  {
    // 1d. Legacy backend (serverHasPinnedTopics=false): Beta gets 404 fallback, Alpha gets late 400 -> Beta stays in localStorage & UI
    const H = createAppHarness(label + "#1-legacy-404-400", src, { nowMs });
    const entries = [
      { id: "r1", role: "user", text: "讨论 Alpha", at: isoAgo(180), topic: "Alpha" },
      { id: "r1b", role: "calico", text: "好的 Alpha", at: isoAgo(179), re: { entry: "r1" }, topic: "Alpha" },
      { id: "r1c", role: "user", text: "收到 Alpha", at: isoAgo(178), re: { entry: "r1b" }, topic: "Alpha" },
      { id: "r2", role: "user", text: "讨论 Beta", at: isoAgo(170), topic: "Beta" },
      { id: "r2b", role: "calico", text: "好的 Beta", at: isoAgo(169), re: { entry: "r2" }, topic: "Beta" },
      { id: "r2c", role: "user", text: "收到 Beta", at: isoAgo(168), re: { entry: "r2b" }, topic: "Beta" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    const defA = makeDeferred();
    const defB = makeDeferred();
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        if (req.parsed?.topic === "Alpha") return defA.promise;
        if (req.parsed?.topic === "Beta") return defB.promise;
      }
      return makeJSONResponse({ ok: true });
    });
    const pA = H.T.toggleTopicPin("alpha", "r1", "Alpha", "Alpha");
    const pB = H.T.toggleTopicPin("beta", "r2", "Beta", "Beta");
    await flushMicrotasks();

    defB.resolve(makeJSONResponse({ error: "not found" }, 404));
    await pB;
    defA.resolve(makeJSONResponse({ error: "bad request" }, 400));
    await pA;

    const htmlLegacy = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(extractCardByPick(htmlLegacy, "r1").includes('data-th-pinned="1"'), false, label + ": 1d Alpha rolls back on 400 in legacy fallback mode");
    assert.equal(extractCardByPick(htmlLegacy, "r2").includes('data-th-pinned="1"'), true, label + ": 1d Beta stays pinned on 404 fallback when Alpha returns 400");
    const keysLegacy = readStoredPinnedKeys(H.storage);
    assert.equal(keysLegacy.includes("beta") && !keysLegacy.includes("alpha"), true, label + ": 1d localStorage retains Beta and removes only Alpha");
  }

  // ── 2. P1 Legacy backend missing pinned_topics hydration + first-upgrade migration ──
  {
    const legacySeed = JSON.stringify([{ key: "旧本地置顶", root_id: "h1", topic: "旧本地置顶" }]);
    const entries = [
      { id: "h1", role: "user", text: "旧话题内容", at: isoAgo(240), topic: "旧本地置顶" },
      { id: "h2", role: "calico", text: "回复一", at: isoAgo(235), re: { entry: "h1" }, topic: "旧本地置顶" },
      { id: "h3", role: "user", text: "回复二", at: isoAgo(230), re: { entry: "h2" }, topic: "旧本地置顶" },
    ];
    const H1 = createAppHarness(label + "#2-legacy-cache", src, {
      nowMs,
      storageEntries: [["calico.pinnedTopics", legacySeed]],
    });
    H1.T.setState({ agents: [] });
    // Old backend response omits pinned_topics field completely
    H1.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
    assert.equal(Object.prototype.hasOwnProperty.call(H1.T.getSup(), "pinned_topics"), false, label + ": 2a normSup does NOT fabricate pinned_topics: [] on legacy payload");
    assert.equal(H1.T.getServerHasPinnedTopics(), false, label + ": 2a serverHasPinnedTopics stays false on legacy payload");
    H1.T.writeSnapNow();
    const snap = H1.T.readSnap();
    assert.equal(Object.prototype.hasOwnProperty.call(snap.sup, "pinned_topics"), false, label + ": 2a written snapshot cache omits pinned_topics");

    // Reload in a fresh VM and hydrate from that snapshot cache
    const H2 = createAppHarness(label + "#2-hydrate-upgrade", src, {
      nowMs,
      storageEntries: [...H1.storage.entries()],
    });
    const hydratedSnap = H2.T.readSnap();
    H2.T.setSup(hydratedSnap.sup, { skipSpill: true, hydrating: true });
    H2.T.syncNotebookVisibility({ immediate: true });
    H2.T.renderCalicoThreadsMenu();
    assert.equal(H2.T.getServerHasPinnedTopics(), false, label + ": 2b hydration from legacy cache keeps serverHasPinnedTopics=false");
    assert.equal(readStoredPinnedKeys(H2.storage).includes("旧本地置顶"), true, label + ": 2b hydration preserves localStorage legacy pins");
    assert.equal(extractCardByPick(H2.getEl("#calico-threads-list").innerHTML, "h1").includes('data-th-pinned="1"'), true, label + ": 2b legacy pinned topic stays pinned after cache hydration");

    // Upgrade to new backend: first live explicit pinned_topics: [] triggers one-time migration to server
    const serverPins = [];
    H2.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        const tp = String(req.parsed?.topic || "").trim();
        if (req.parsed?.pinned && tp && !serverPins.includes(tp)) serverPins.push(tp);
        return makeJSONResponse({ ok: true, topic: tp, pinned: !!req.parsed?.pinned, pinned_topics: [...serverPins] }, 200);
      }
      return makeJSONResponse({ ok: true });
    });
    H2.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    const migP = H2.T.getMigrationPromise();
    assert.equal(Boolean(migP), true, label + ": 2c first explicit [] with unmigrated legacy pins starts migration");
    await migP;

    const migCalls = H2.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin"));
    assert.equal(migCalls.length, 1, label + ": 2c migrates legacy local pin via POST /api/super/topics/pin once");
    assert.equal(migCalls[0].parsed?.topic, "旧本地置顶", label + ": 2c migration POST sends legacy topic");
    assert.equal(migCalls[0].parsed?.pinned, true, label + ": 2c migration POST sends pinned=true");
    assert.equal(H2.storage.get("calico_pinned_topics_migrated_v1"), "1", label + ": 2c sets calico_pinned_topics_migrated_v1 marker");
    assert.equal(readStoredPinnedKeys(H2.storage).includes("旧本地置顶"), true, label + ": 2c keeps migrated pin in localStorage");
    assert.equal(extractCardByPick(H2.getEl("#calico-threads-list").innerHTML, "h1").includes('data-th-pinned="1"'), true, label + ": 2c keeps migrated pin rendered");

    // Subsequent explicit [] from server (e.g. another client unpinned all) clears local cleanly without re-migrating
    H2.fetchCalls.length = 0;
    H2.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H2.T.renderCalicoThreadsMenu();
    assert.equal(H2.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin")).length, 0, label + ": 2c migrated client does NOT re-migrate on subsequent []");
    assert.equal(readStoredPinnedKeys(H2.storage).length, 0, label + ": 2c subsequent explicit [] clears localStorage");
    assert.equal(extractCardByPick(H2.getEl("#calico-threads-list").innerHTML, "h1").includes('data-th-pinned="1"'), false, label + ": 2c subsequent explicit [] clears UI pin");
  }

  {
    // 2d. Non-empty server pinned_topics on first sync also marks migrated so later [] clears local
    const legacySeed = JSON.stringify([{ key: "旧本地置顶", root_id: "h1", topic: "旧本地置顶" }]);
    const entries = [
      { id: "h1", role: "user", text: "旧话题", at: isoAgo(240), topic: "旧本地置顶" },
      { id: "h2", role: "calico", text: "回复一", at: isoAgo(235), re: { entry: "h1" }, topic: "旧本地置顶" },
      { id: "h3", role: "user", text: "回复二", at: isoAgo(230), re: { entry: "h2" }, topic: "旧本地置顶" },
    ];
    const H = createAppHarness(label + "#2-nonempty-marks-migrated", src, {
      nowMs,
      storageEntries: [["calico.pinnedTopics", legacySeed]],
    });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: ["远端置顶"] });
    assert.equal(H.storage.get("calico_pinned_topics_migrated_v1"), "1", label + ": 2d non-empty server pinned_topics sets migration marker");
    assert.equal(H.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin")).length, 0, label + ": 2d non-empty server pinned_topics does not POST legacy pins");
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    assert.equal(readStoredPinnedKeys(H.storage).length, 0, label + ": 2d subsequent explicit [] clears localStorage");
  }

  // ── 3. P1 Multiple tasks matching the same topic row all render (deduplicated) ──
  {
    const H = createAppHarness(label + "#3-multi-task", src, { nowMs });
    const entries = [
      { id: "m1", role: "user", text: "开始发布重构", at: isoAgo(15), topic: "发布重构" },
      { id: "m2", role: "calico", text: "已派 wk-shared 推进", at: isoAgo(12), re: { entry: "m1" }, topic: "发布重构" },
      { id: "m10", role: "user", text: "开始索引迁移", at: isoAgo(10), topic: "索引迁移" },
      { id: "m11", role: "calico", text: "收到，拆成两份任务文件追踪", at: isoAgo(8), re: { entry: "m10" }, topic: "索引迁移" },
    ];
    const workers = [
      { name: "wk-shared", label: "重构执行", status: "working", pane_id: "p1", topic: "发布重构", created_at: isoAgo(14) },
    ];
    H.T.setState({ agents: [{ pane_id: "p1", name: "wk-shared", status: "working", is_agent: true }] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers, pending: [], pinned: [], pinned_topics: [],
      topics: [
        { root_id: "m1", latest_id: "m2", latest_role: "calico", latest_at: entries[1].at, topic: "发布重构", total_count: 2, entry_ids: ["m1", "m2"], progress: { task_id: "tk-worker-a", done: 3, total: 5 } },
        { root_id: "m10", latest_id: "m11", latest_role: "calico", latest_at: entries[3].at, topic: "索引迁移", total_count: 2, entry_ids: ["m10", "m11"], progress: { task_id: "tk-root-a", done: 1, total: 2 } },
      ],
    });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderNotebook();
    H.T.renderCalicoThreadsMenu();

    const thHtml = H.getEl("#calico-threads-list").innerHTML;
    const cardM1 = extractCardByPick(thHtml, "m1");
    assert.equal(cardM1.includes(">3/5<"), true, label + ": 3a aggregates progress stat (3/5) across both deduplicated worker-matched tasks");
    assert.equal(cardM1.includes("np-task-exp") || cardM1.includes("np-task-sub") || cardM1.includes("th-task-toggle"), false, label + ": 3a renders pure read-only progress stat without inline accordion");

    const cardM10 = extractCardByPick(thHtml, "m10");
    assert.equal(cardM10.includes(">1/2<"), true, label + ": 3b aggregates progress stat (1/2) across both root-matched tasks on m10");
    assert.equal(cardM10.includes("np-task-exp") || cardM10.includes("th-task-chev"), false, label + ": 3b omits inline accordion and chevron on m10");
  }

  // ── 4. P1 Out-of-window pinned fallback row + 21 pinned topics never truncated ──
  {
    const H = createAppHarness(label + "#4-visibility-and-21-cap", src, { nowMs });
    // 4a. Single historical pinned topic absent from entries & sup.topics
    const curEntries = [
      { id: "c1", role: "user", text: "今天的新话题", at: isoAgo(5), topic: "今日巡检" },
      { id: "c2", role: "calico", text: "正在看", at: isoAgo(4), re: { entry: "c1" }, topic: "今日巡检" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries: curEntries, topics: [], workers: [], pending: [], pinned: [], pinned_topics: ["脱窗历史话题"] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    const htmlOut = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(htmlOut.includes('data-th-pinned-fallback="1"'), true, label + ": 4a synthesizes lightweight row for out-of-window pinned topic");
    assert.equal(htmlOut.includes(">脱窗历史话题<"), true, label + ": 4a displays out-of-window pinned topic title");
    assert.equal(htmlOut.includes('data-th-pin-topic="脱窗历史话题"'), true, label + ": 4a exposes unpin button for out-of-window pinned topic");
    H.T.markTopicRead("c1", "c2");
    H.T.renderCalicoThreadsMenu();
    assert.equal(H.getEl("#open-notes-dot").hidden, true, label + ": 4a synthetic pinned topic does not inflate #open-notes-dot");

    // Unpinning synthetic row removes it cleanly
    H.setFetchHandler(() => makeJSONResponse({ ok: true, pinned: false, pinned_topics: [] }, 200));
    await H.T.toggleTopicPin("脱窗历史话题", "", "脱窗历史话题", "脱窗历史话题");
    assert.equal(H.getEl("#calico-threads-list").innerHTML.includes("脱窗历史话题"), false, label + ": 4a unpinning out-of-window pinned topic removes synthetic row");

    // 4b. 21 pinned topics + 25 unpinned active topics -> ALL 21 pinned topics rendered + 20 unpinned cap preserved
    const manyEntries = [];
    const pinList = [];
    for (let i = 1; i <= 21; i++) {
      const tag = "Pinned-" + String(i).padStart(2, "0");
      pinList.push(tag);
      // Mix: first 15 present in messages, last 6 out-of-window synthetic
      if (i <= 15) {
        const id1 = "p" + i + "_1", id2 = "p" + i + "_2", id3 = "p" + i + "_3";
        manyEntries.push(
          { id: id1, role: "user", text: tag + " 启动", at: isoAgo(300 - i), topic: tag },
          { id: id2, role: "calico", text: tag + " 进展", at: isoAgo(299 - i), re: { entry: id1 }, topic: tag },
          { id: id3, role: "user", text: tag + " 确认", at: isoAgo(298 - i), re: { entry: id2 }, topic: tag },
        );
      }
    }
    for (let j = 1; j <= 25; j++) {
      const tag = "Active-" + String(j).padStart(2, "0");
      const id1 = "a" + j + "_1", id2 = "a" + j + "_2", id3 = "a" + j + "_3";
      manyEntries.push(
        { id: id1, role: "user", text: tag + " 开始", at: isoAgo(25 - j * 0.5), topic: tag },
        { id: id2, role: "calico", text: tag + " 处理", at: isoAgo(24.8 - j * 0.5), re: { entry: id1 }, topic: tag },
        { id: id3, role: "user", text: tag + " 跟进", at: isoAgo(24.6 - j * 0.5), re: { entry: id2 }, topic: tag },
      );
    }
    H.T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, topics: [], workers: [], pending: [], pinned: [], pinned_topics: pinList });
    H.T.renderCalicoThreadsMenu();
    const html21 = H.getEl("#calico-threads-list").innerHTML;
    const pinnedCountRendered = (html21.match(/data-th-pinned="1"/g) || []).length;
    assert.equal(pinnedCountRendered, 21, label + ": 4b renders ALL 21 pinned topics without 20-row truncation");
    assert.equal(html21.includes(">Pinned-01<") && html21.includes(">Pinned-21<"), true, label + ": 4b renders first through 21st pinned topic");
    const totalCardsRendered = (html21.match(/<div class="th-card/g) || []).length;
    assert.equal(totalCardsRendered, 41, label + ": 4b caps unpinned active topics at 20 while keeping all 21 pinned topics (21 + 20 = 41)");
  }

  // ── 5. P2 Untitled rows hide pin button & toggleTopicPin blocks empty topic ──
  {
    const H = createAppHarness(label + "#5-untitled-no-pin", src, { nowMs });
    const entries = [
      // Untitled 3-message reply chain (no topic)
      { id: "u1", role: "user", text: "这是一条没有设置主题的对话链", at: isoAgo(10) },
      { id: "u2", role: "calico", text: "好的，我来帮你看一下细节", at: isoAgo(9), re: { entry: "u1" } },
      { id: "u3", role: "user", text: "辛苦再核对下结果", at: isoAgo(8), re: { entry: "u2" } },
      // Titled topic
      { id: "t1", role: "user", text: "检查构建脚本", at: isoAgo(7), topic: "构建脚本检查" },
      { id: "t2", role: "calico", text: "正在检查构建流程", at: isoAgo(6), re: { entry: "t1" }, topic: "构建脚本检查" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    const html = H.getEl("#calico-threads-list").innerHTML;
    const untitledCard = extractCardByPick(html, "u1");
    const titledCard = extractCardByPick(html, "t1");
    assert.equal(untitledCard.length > 0, true, label + ": 5a untitled row u1 is rendered");
    assert.equal(untitledCard.includes("th-pin-btn"), false, label + ": 5a untitled row u1 does NOT render thumbtack pin button");
    assert.equal(untitledCard.includes("no-pin"), true, label + ": 5a untitled row u1 wrapper carries no-pin class");
    assert.equal(titledCard.includes("th-pin-btn") && titledCard.includes('data-th-pin-topic="构建脚本检查"'), true, label + ": 5a titled row t1 still renders thumbtack pin button");

    H.fetchCalls.length = 0;
    await H.T.toggleTopicPin("u1", "u1", "", "无标题对话");
    await H.T.toggleTopicPin("u1", "u1", "   ", "   ");
    assert.equal(H.fetchCalls.filter((c) => c.url.includes("/api/super/topics/pin")).length, 0, label + ": 5a toggleTopicPin guards empty/whitespace topic without calling API");
    assert.equal(readStoredPinnedKeys(H.storage).length, 0, label + ": 5a toggleTopicPin guard does not pollute localStorage");
  }

  // ── 6. P2 Case-insensitive topic pin & unpin (Example vs example) ──
  {
    const H = createAppHarness(label + "#6-case-insensitive", src, { nowMs });
    const serverStore = [];
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        const tp = String(req.parsed?.topic || "").trim();
        if (!tp) return makeJSONResponse({ error: "topic is required" }, 400);
        const norm = tp.toLowerCase();
        if (req.parsed?.pinned) {
          if (!serverStore.some((x) => x.trim().toLowerCase() === norm)) serverStore.push(tp);
        } else {
          for (let i = serverStore.length - 1; i >= 0; i--) {
            if (serverStore[i].trim().toLowerCase() === norm) serverStore.splice(i, 1);
          }
        }
        return makeJSONResponse({ ok: true, topic: tp, pinned: !!req.parsed?.pinned, pinned_topics: [...serverStore] }, 200);
      }
      return makeJSONResponse({ ok: true });
    });
    const upperEntries = [
      { id: "c1", role: "user", text: "Start Example", at: isoAgo(180), topic: "Example" },
      { id: "c2", role: "calico", text: "Reply Example", at: isoAgo(179), re: { entry: "c1" }, topic: "Example" },
      { id: "c3", role: "user", text: "Done Example", at: isoAgo(178), re: { entry: "c2" }, topic: "Example" },
    ];
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries: upperEntries, workers: [], pending: [], pinned: [], pinned_topics: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();

    // Pin "Example"
    await H.T.toggleTopicPin("example", "c1", "Example", "Example");
    assert.equal(serverStore.join("|"), "Example", label + ": 6b server stores Example");
    assert.equal(extractCardByPick(H.getEl("#calico-threads-list").innerHTML, "c1").includes('data-th-pinned="1"'), true, label + ": 6b Example row renders pinned");

    // Same topic later arrives/displays as lowercase "example"
    const lowerEntries = [
      { id: "c1", role: "user", text: "Start example", at: isoAgo(180), topic: "example" },
      { id: "c2", role: "calico", text: "Reply example", at: isoAgo(179), re: { entry: "c1" }, topic: "example" },
      { id: "c3", role: "user", text: "Done example", at: isoAgo(178), re: { entry: "c2" }, topic: "example" },
    ];
    H.T.setSup({ router: { status: "idle", alive: true }, entries: lowerEntries, workers: [], pending: [], pinned: [], pinned_topics: [...serverStore] });
    H.T.renderCalicoThreadsMenu();
    const htmlLower = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(extractCardByPick(htmlLower, "c1").includes('data-th-pinned="1"'), true, label + ": 6b lowercase example row matches pinned Example");
    assert.equal((htmlLower.match(/data-th-pinned="1"/g) || []).length, 1, label + ": 6b does NOT duplicate synthetic Example row alongside lowercase example row");

    // Unpin via lowercase "example" -> removes "Example" cleanly with zero residual
    await H.T.toggleTopicPin("example", "c1", "example", "example");
    assert.equal(serverStore.length, 0, label + ": 6b unpinning lowercase example removes Example on server");
    const htmlUnpinned = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(htmlUnpinned.includes('data-th-pinned="1"'), false, label + ": 6b zero pinned rows remain after case-insensitive unpin");
    assert.equal(readStoredPinnedKeys(H.storage).length, 0, label + ": 6b localStorage cleared with zero residual Example");
  }

  // ── 7. Legacy localStorage t:/r: prefixes strip cleanly on display & migration ──
  {
    const legacyRaw = JSON.stringify([
      "t:血缘v2技术方案",
      "T:Alpha",
      "t:alpha",
      "r:e123",
      "root:e456",
      { key: "t:Beta", root_id: "", topic: "t:Beta" },
      { key: "r:e789", root_id: "", topic: "r:e789" },
    ]);
    const H = createAppHarness(label + "#7-legacy-tr-prefix", src, {
      nowMs,
      storageEntries: [["calico.pinnedTopics", legacyRaw]],
    });
    const serverPins = [];
    H.setFetchHandler((req) => {
      if (req.url.includes("/api/super/topics/pin")) {
        const tp = String(req.parsed?.topic || "").trim();
        if (req.parsed?.pinned && tp && !serverPins.some((x) => x.toLowerCase() === tp.toLowerCase())) serverPins.push(tp);
        return makeJSONResponse({ ok: true, topic: tp, pinned: !!req.parsed?.pinned, pinned_topics: [...serverPins] }, 200);
      }
      return makeJSONResponse({ ok: true });
    });
    // Legacy server (no pinned_topics field yet): fallback rows strip t:/T: and ignore r:/root:
    H.T.setState({ agents: [] });
    H.T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [] });
    H.T.syncNotebookVisibility({ immediate: true });
    H.T.renderCalicoThreadsMenu();
    const fallbackHtml = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(fallbackHtml.includes('data-th-topic="血缘v2技术方案"'), true, label + ": 7a strips lowercase t: prefix in fallback display");
    assert.equal(fallbackHtml.includes('data-th-topic="Alpha"'), true, label + ": 7a strips uppercase T: prefix in fallback display");
    assert.equal(fallbackHtml.includes('data-th-topic="Beta"'), true, label + ": 7a strips t: prefix from polluted object record");
    assert.equal(fallbackHtml.includes("t:血缘") || fallbackHtml.includes("T:Alpha") || fallbackHtml.includes("t:Beta"), false, label + ": 7a never displays raw t:/T: prefix");
    assert.equal(fallbackHtml.includes("r:e123") || fallbackHtml.includes("root:e456") || fallbackHtml.includes("r:e789"), false, label + ": 7a never displays pure r:/root: root-ID keys as topics");

    // First live explicit pinned_topics: [] migrates ONLY clean deduplicated topics (never r:/root:)
    H.T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [], pinned_topics: [] });
    const migP = H.T.getMigrationPromise();
    assert.equal(Boolean(migP), true, label + ": 7b starts migration for legacy t:-prefixed pins");
    await migP;
    const migratedTopics = H.fetchCalls
      .filter((c) => c.url.includes("/api/super/topics/pin"))
      .map((c) => c.parsed?.topic);
    assert.deepEqual(migratedTopics, ["血缘v2技术方案", "Alpha", "Beta"], label + ": 7b migrates clean stripped deduplicated topics and ignores r:/root:");

    // Even if a server payload still contains dirty t:/r: entries, UI renders clean titles and ignores r:
    H.T.setSup({
      router: { status: "idle", alive: true },
      entries: [],
      workers: [],
      pending: [],
      pinned: [],
      pinned_topics: ["t:血缘v2技术方案", "T:Alpha", "r:e123"],
    });
    H.T.renderCalicoThreadsMenu();
    const srvHtml = H.getEl("#calico-threads-list").innerHTML;
    assert.equal(srvHtml.includes('data-th-topic="血缘v2技术方案"'), true, label + ": 7c cleans dirty t: server entry");
    assert.equal(srvHtml.includes('data-th-topic="Alpha"'), true, label + ": 7c cleans dirty T: server entry");
    assert.equal(srvHtml.includes("t:血缘") || srvHtml.includes("T:Alpha") || srvHtml.includes("r:e123"), false, label + ": 7c suppresses dirty prefixes and pure r: keys");
  }
}

// ─── C. CSS removes obsolete inline multi-task accordion sub-item styles ───
{
  const label = "web/app.css", css = cssSrc;
  assert.equal(css.includes(".np-task-sub {"), false, label + ": removes obsolete .np-task-sub container CSS");
  assert.equal(css.includes(".np-task-exp"), false, label + ": removes obsolete .np-task-exp accordion CSS");
}

(async () => {
  await runFrontendRegressions("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_V31_PIN_AND_TASK_REGRESSIONS");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook v3.1 pin & task regression test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_V31_PIN_AND_TASK_REGRESSIONS") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
