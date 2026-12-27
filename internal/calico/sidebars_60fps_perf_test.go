package calico

import (
	"path/filepath"
	"testing"
)

func TestWebSidebars60FPSPerfContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS + JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  for (const prop of ["--side-w", "--side-anim-w", "--notes-canvas", "--notes-free", "--notes-shift-abs", "--notes-shift"]) {
    const re = new RegExp("@property\\s+" + prop.replace(/[-]/g, "\\-") + "\\s*\\{[^}]*inherits:\\s*false;", "m");
    assert.ok(re.test(src), name + " must register non-inheriting @property " + prop);
  }
  assert.ok(
    /\.app\s*\{\s*--side-w:\s*clamp\(/.test(src),
    name + " must define default --side-w directly on .app (since --side-w is non-inheriting)",
  );
  assert.ok(
    !/:root\s*\{[^}]*--side-w\s*:/.test(src),
    name + " must not rely on inherited --side-w from :root",
  );
  assert.ok(
    src.includes("#v-calico :is(#super-thread, #super-working, #super-composer, #today-body)")
      && src.includes(".app.side-collapsed:not(.is-side-closing) :is(#super-thread, #super-working, #super-composer, #today-body)"),
    name + " must scope non-inheriting --notes-shift variables directly to #super-thread/#super-working/#super-composer",
  );
  assert.ok(
    !src.includes("--col-left:") && !src.includes("--col-right:"),
    name + " must not retain unused inherited --col-left/--col-right variables on #v-calico",
  );
  assert.ok(
    !src.includes(".app.is-side-opening .side .dot::after")
      && !src.includes(".app.is-side-closing .side .dot::after"),
    name + " must not add broad .dot descendant invalidation selectors on .app.is-side-opening/.is-side-closing",
  );
  assert.ok(
    /\.app\.is-side-opening\s*>\s*\.side\s+\.side-full,\s*\.side\.is-side-closing\s+\.side-full\s*\{[^}]*width:\s*100%;/m.test(src),
    name + " must size .side-full to width: 100% inside fixed .side during glide (non-inheriting --side-anim-w)",
  );
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("const sideColChanges ="), name + " must gate sidebar offscreen row parking on effColW change");
  assert.ok(src.includes('if (ev?.type !== "wheel" && (isLayoutGliding() || performance.now() < programmaticScrollUntil)) return;'), name + " must ignore layout-clamp scroll events while gliding or programmatic");
  assert.ok(src.includes("computeCalicoShiftPx(reserve, opts.sideW)"), name + " must pass pre-measured sideW into syncCalicoLeftShift to avoid forced reflow");
  assert.ok(src.includes("function cubicBezierY("), name + " must share cubicBezierY helper");
}

// ─── 2. Runtime VM Contracts ───
function createEnv(width = 1916, height = 984) {
  let mockNow = 5000;
  let rafSeq = 0;
  let rafQueue = [];
  let timerSeq = 0;
  let timerQueue = [];
  let idleSeq = 0;
  let idleQueue = [];

  function makeClassList(onMutate) {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => { if (c) { set.add(c); onMutate?.("add", c); } }),
      remove: (...cs) => cs.forEach((c) => { set.delete(c); onMutate?.("remove", c); }),
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c);
        else set.delete(c);
        onMutate?.("toggle", c, on);
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    const styleProps = new Map();
    const styleObj = {
      transform: "", transformOrigin: "", opacity: "", transition: "", width: "",
      willChange: "", clipPath: "", containIntrinsicBlockSize: "",
      setProperty(k, v) { styleProps.set(k, String(v)); },
      getPropertyValue(k) { return styleProps.get(k) || ""; },
      removeProperty(k) { styleProps.delete(k); },
    };
    const el = {
      id, tagName, value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", href: "", isConnected: true,
      style: styleObj,
      dataset: {},
      children: [],
      selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 4000, clientHeight: height - 120,
      scrollWidth: width, clientWidth: width - 300,
      offsetWidth: width - 300, offsetHeight: 48,
      _rect: { top: 0, bottom: height - 120, left: 0, right: width - 300, width: width - 300, height: height - 120 },
      _qs: {}, _qsa: {}, _onClassMutate: null,
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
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
      closest() { return null; }, contains(other) { return other === el; },
      matches() { return false; },
      append(...nodes) { for (const n of nodes) el.children.push(n); },
      appendChild(c) { el.children.push(c); return c; },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
      getBoundingClientRect() { return { ...el._rect }; },
    };
    el.classList = makeClassList((...a) => el._onClassMutate?.(...a));
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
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

  const appEl = getEl("#app");
  appEl.offsetWidth = width;
  appEl._rect = { top: 0, bottom: height, left: 0, right: width, width, height };
  const sideEl = getEl(".side");
  sideEl._offsetW = Math.min(300, Math.max(268, 108 + width * 0.16));
  sideEl._offsetWReads = 0;
  Object.defineProperty(sideEl, "offsetWidth", {
    configurable: true,
    get() { sideEl._offsetWReads++; return sideEl._offsetW; },
    set(v) { sideEl._offsetW = v; },
  });
  sideEl._rect = { top: 0, bottom: height, left: 0, right: sideEl._offsetW, width: sideEl._offsetW, height };
  sideEl._qs[".side-full"] = getEl(".side-full");
  sideEl._qs[".side-rail"] = getEl("#side-rail");

  const vCalico = getEl("#v-calico");
  const calicoViewer = getEl("#v-calico .viewer.chatbg");
  const superThread = getEl("#super-thread");
  superThread.parentElement = calicoViewer;
  calicoViewer.clientHeight = height - 140;
  calicoViewer.scrollHeight = 14000;
  calicoViewer.scrollTop = 14000 - calicoViewer.clientHeight;
  calicoViewer._rect = { top: 60, bottom: height - 80, left: sideEl._offsetW, right: width, width: width - sideEl._offsetW, height: height - 140 };
  vCalico._qs[".d-head .d-title"] = getEl("#v-calico .d-head .d-title");
  getEl("#notes-pane").classList.add("is-hidden");
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#worker-drawer").hidden = true;

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    activeElement: null,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (sel === ".view:not([hidden]):not(.is-parked)") return vCalico;
      return getEl(sel);
    },
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timerQueue.push({ id, fn, at: mockNow + ms, cancelled: false }); return id; },
    clearTimeout: (id) => { const t = timerQueue.find((x) => x.id === id); if (t) t.cancelled = true; },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQueue.push({ id, fn, cancelled: false }); return id; },
    cancelAnimationFrame: (id) => { const r = rafQueue.find((x) => x.id === id); if (r) r.cancelled = true; },
    requestIdleCallback: (fn) => { const id = ++idleSeq; idleQueue.push({ id, fn, cancelled: false }); return id; },
    cancelIdleCallback: (id) => { const r = idleQueue.find((x) => x.id === id); if (r) r.cancelled = true; },
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", userAgent: "Chrome" },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    visualViewport: { height, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "sidebars-60fps-uuid" },
    performance: { now: () => mockNow },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => {
      const w = ctx.innerWidth;
      if (q.includes("prefers-reduced-motion: reduce")) return { matches: false, addEventListener() {} };
      if (q.includes("hover: none") || q.includes("pointer: coarse")) return { matches: false, addEventListener() {} };
      if (q.includes("min-width: 1360px")) return { matches: w >= 1360, addEventListener() {} };
      if (q.includes("min-width: 1281px")) return { matches: w >= 1281, addEventListener() {} };
      if (q.includes("min-width: 1px") || q.includes("hover: hover") || q.includes("pointer: fine")) return { matches: true, addEventListener() {} };
      if (q.includes("max-width: 1000px")) return { matches: w <= 1000, addEventListener() {} };
      if (q.includes("max-width: 760px")) return { matches: w <= 760, addEventListener() {} };
      return { matches: false, addEventListener() {} };
    },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, date: "2026-12-03", tasks: [], plans: [], artifacts: [], timers: [] }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook =
    "  globalThis.__test = {" +
    "    setView: (v) => { view = v; }," +
    "    setSup: (s) => { sup = normSup(s); }," +
    "    setSideCollapsed," +
    "    syncNotebookVisibility," +
    "    syncNotebookExpanded," +
    "    renderCalicoThreadsMenu," +
    "    isLayoutGliding," +
    "    getParkedCount: () => _parkedSuperRows.length," +
    "    getNotesOpen: () => notesOpen," +
    "    setSidePanePref: (p) => { sidePanePref = p; sidePaneActiveMode = p === 'notes' ? 'notes' : 'threads'; }," +
    "  };\n})();";
  vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });

  function seedSuperRows(n = 60) {
    superThread.children = [];
    for (let i = 0; i < n; i++) {
      const row = makeEl("row-" + i);
      const kind = i % 5 === 0 ? "event" : (i % 3 === 0 ? "mine" : "say");
      row.classList.add(kind);
      row.offsetHeight = kind === "event" ? 32 : (kind === "mine" ? 64 : 140);
      const top = -9000 + i * 165;
      row._rect = { top, bottom: top + row.offsetHeight, left: 100, right: 860, width: 760, height: row.offsetHeight };
      superThread.children.push(row);
    }
  }

  function drainGlide() {
    for (let i = 0; i < 30; i++) {
      mockNow += 20;
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const r of batch) if (!r.cancelled) r.fn(mockNow);
    }
  }
  function drainPostIdle() {
    for (let pass = 0; pass < 20; pass++) {
      mockNow += 40;
      const rafs = rafQueue.splice(0, rafQueue.length);
      for (const r of rafs) if (!r.cancelled) r.fn(mockNow);
      const idles = idleQueue.splice(0, idleQueue.length);
      for (const id of idles) if (!id.cancelled) id.fn({ didTimeout: false, timeRemaining: () => 12 });
      const due = timerQueue.filter((t) => !t.cancelled && t.at <= mockNow);
      timerQueue = timerQueue.filter((t) => !t.cancelled && t.at > mockNow);
      for (const t of due) t.fn();
    }
  }

  return { ctx, T: ctx.__test, getEl, doc, sideEl, vCalico, calicoViewer, superThread, seedSuperRows, drainGlide, drainPostIdle, setNow: (v) => { mockNow = v; } };
}

// ─── Test A: 1080x800 narrow desktop (effColW changes) — offscreen parking, clamp-scroll guard, padding-accurate sizing ───
{
  const env = createEnv(1080, 800);
  const { T, calicoViewer, superThread, seedSuperRows, drainGlide, drainPostIdle, setNow } = env;
  T.setView("calico");
  seedSuperRows(60);

  T.setSideCollapsed(true);
  assert.equal(T.isLayoutGliding(), true, "1080px collapse starts GPU glide");
  assert.ok(T.getParkedCount() > 25, "1080px collapse parks far-offscreen rows before layout width commit");

  // Padding-accurate contain-intrinsic-block-size checks
  const evRow = superThread.children[0];
  const mineRow = superThread.children[3];
  const sayRow = superThread.children[1];
  assert.equal(evRow.style.containIntrinsicBlockSize, "24px", ".event subtracts 8px vertical padding+border");
  assert.equal(mineRow.style.containIntrinsicBlockSize, "44px", ".mine subtracts 20px vertical padding");
  assert.equal(sayRow.style.containIntrinsicBlockSize, "140px", ".say uses exact offsetHeight");

  // Layout-clamp scroll event during active glide MUST NOT unpark prematurely
  const parkedBeforeClamp = T.getParkedCount();
  calicoViewer.dispatch("scroll");
  assert.equal(T.getParkedCount(), parkedBeforeClamp, "layout-clamp scroll during active glide must NOT flush parked rows");

  drainGlide();
  assert.equal(T.isLayoutGliding(), false, "1080px collapse glide settles");
  assert.ok(T.getParkedCount() > 0, "parked rows stay parked through final rAF settle until idle unpark");

  // Idle unpark restores all rows cleanly (even if browser emits clamp scroll right after batch)
  drainPostIdle();
  assert.equal(T.getParkedCount(), 0, "post-glide idle pass restores all parked rows");

  // Expand back -> parks again; real user wheel flushes immediately
  T.setSideCollapsed(false);
  assert.ok(T.getParkedCount() > 25, "1080px expand parks far-offscreen rows");
  calicoViewer.dispatch("wheel");
  assert.equal(T.getParkedCount(), 0, "user wheel immediately flushes all parked rows");
  drainGlide();
  drainPostIdle();

  // After settle + non-programmatic user scroll also flushes immediately
  T.setSideCollapsed(true);
  drainGlide();
  assert.ok(T.getParkedCount() > 0, "rows remain parked immediately after settle");
  setNow(99999);
  calicoViewer.dispatch("scroll");
  assert.equal(T.getParkedCount(), 0, "user scroll after settle flushes all parked rows");
}

// ─── Test B: 1916x984 wide desktop (effColW constant) — zero parking churn on left sidebar toggle ───
{
  const env = createEnv(1916, 984);
  const { T, seedSuperRows, drainGlide, drainPostIdle } = env;
  T.setView("calico");
  seedSuperRows(60);

  T.setSideCollapsed(true);
  assert.equal(T.isLayoutGliding(), true, "1916px collapse glides");
  assert.equal(T.getParkedCount(), 0, "1916px collapse skips offscreen parking when effColW is unchanged");
  drainGlide();
  drainPostIdle();

  T.setSideCollapsed(false);
  assert.equal(T.isLayoutGliding(), true, "1916px expand glides");
  assert.equal(T.getParkedCount(), 0, "1916px expand skips offscreen parking when effColW is unchanged");
  drainGlide();
  drainPostIdle();
}

// ─── Test C: 1916x984 #notes-pane open/close — zero forced reflow + slide settle guard + thread-menu cache ───
{
  const env = createEnv(1916, 984);
  const { T, getEl, doc, sideEl, vCalico, drainGlide } = env;
  T.setView("calico");
  T.setSup({
    entries: [
      { id: "e1", role: "user", text: "Topic root", at: "2026-12-03T10:00:00Z" },
      { id: "e2", role: "calico", text: "Reply 1", reply_to: "e1", thread: "e1", at: "2026-12-03T10:01:00Z" },
      { id: "e3", role: "user", text: "Reply 2", reply_to: "e1", thread: "e1", at: "2026-12-03T10:02:00Z" },
    ],
    workers: [],
  });
  // Seed closed notes state first
  T.setSidePanePref("none");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.getNotesOpen(), false);

  // Track order of DOM writes vs sideEl.offsetWidth reads during notes open
  let writes = 0;
  let readsAfterWrite = 0;
  const origReads = sideEl._offsetWReads;
  vCalico._onClassMutate = (op, cls) => { if (cls === "has-notes") writes++; };
  doc.body._onClassMutate = (op, cls) => { if (cls === "calico-has-notes") writes++; };
  const origDesc = Object.getOwnPropertyDescriptor(sideEl, "offsetWidth");
  Object.defineProperty(sideEl, "offsetWidth", {
    configurable: true,
    get() {
      if (writes > 0) readsAfterWrite++;
      return origDesc.get.call(this);
    },
    set(v) { origDesc.set.call(this, v); },
  });

  // Track #calico-threads-list innerHTML writes
  const thPopList = getEl("#calico-threads-list");
  let thHtmlWrites = 0;
  let thHtml = "";
  Object.defineProperty(thPopList, "innerHTML", {
    configurable: true,
    get() { return thHtml; },
    set(v) { thHtmlWrites++; thHtml = String(v); },
  });

  // 1) Open notes pane -> zero offsetWidth reads AFTER DOM mutation, sets desktop _slideSettleAt
  T.setSidePanePref("threads");
  T.syncNotebookVisibility();
  assert.equal(T.getNotesOpen(), true, "notes pane opens");
  assert.equal(readsAfterWrite, 0, "notes open must read sideW BEFORE mutating has-notes/calico-has-notes (0 forced reflows)");
  assert.ok(sideEl._offsetWReads > origReads, "sideW was pre-measured once before mutation");
  assert.ok(getEl("#notes-pane")._slideSettleAt > 5000, "desktop notes open arms _slideSettleAt to defer async notebook re-render mid-glide");
  assert.equal(thHtmlWrites, 1, "first threads render writes innerHTML once");
  drainGlide();

  // 2) Close and reopen notes pane -> thread menu cache hits (0 innerHTML rebuilds, 0 forced reflows)
  writes = 0;
  readsAfterWrite = 0;
  T.setSidePanePref("none");
  T.syncNotebookVisibility();
  assert.equal(T.getNotesOpen(), false);
  drainGlide();

  writes = 0;
  readsAfterWrite = 0;
  T.setSidePanePref("threads");
  T.syncNotebookVisibility();
  assert.equal(T.getNotesOpen(), true);
  assert.equal(readsAfterWrite, 0, "reopening notes pane has 0 forced reflows");
  assert.equal(thHtmlWrites, 1, "reopening notes pane hits thread-menu signature cache with 0 innerHTML rebuilds");
  drainGlide();
}

console.log("ALL_SIDEBARS_60FPS_PERF_CONTRACTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("sidebars 60fps perf test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
