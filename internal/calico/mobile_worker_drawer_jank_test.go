package calico

import (
	"path/filepath"
	"testing"
)

func TestWebMobileWorkerDrawerJankAndOpenAnim(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebInlinedAppJS();
const threadSrc = bundle.readWebAppThreadJS();
const allAppSrc = bundle.readWebAllAppJS();

// ─── 1. Static CSS Anti-Regression Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  // 1a) Never apply content-visibility: auto to #wd-thread rows (causes 300-460px scroll jumps
  //     on bottom-pinned open & upward scroll, especially on Safari without overflow-anchor).
  assert.ok(!/#wd-thread[^{]*\{[^}]*content-visibility:\s*auto/.test(src), name + " must never apply content-visibility: auto to #wd-thread");
  assert.ok(src.includes("#wd-thread > .msg,\n#wd-thread > .tools,\n#wd-thread > .mine-group,\n#wd-thread > .ask-card {\n  contain: layout style;\n}"), name + " must isolate #wd-thread rows with contain: layout style");

  // 1b) Mobile & tablet sheet opening uses two-phase GPU prep + pure transform/opacity transitions + @starting-style fallback
  const prepDrawerMatches = src.match(/\.side-drawer\.is-sheet-prep\s*\{[^}]*transition:\s*none\s*!important;/g) || [];
  assert.ok(prepDrawerMatches.length >= 2, name + " must disable CSS transition on .side-drawer.is-sheet-prep for both <=1180px and <=760px");
  const prepScrimMatches = src.match(/\.drawer-scrim\.is-scrim-prep\s*\{[^}]*transition:\s*none\s*!important;/g) || [];
  assert.ok(prepScrimMatches.length >= 2, name + " must disable CSS transition on .drawer-scrim.is-scrim-prep for both <=1180px and <=760px");
  assert.ok(/\.side-drawer\.is-sheet-opening:not\(\.is-sheet-prep\)\s*\{[^}]*backface-visibility:\s*hidden;[^}]*transition:\s*transform 340ms cubic-bezier\(\.32, \.72, 0, 1\);/.test(src), name + " mobile .side-drawer.is-sheet-opening must use 340ms iOS sheet curve with backface-visibility: hidden");
  assert.ok(src.includes("@starting-style") && src.includes(".app.has-worker .workerpane.is-sheet-opening:not(.is-sheet-prep)"), name + " must declare @starting-style fallback for sheet opening transitions");
  assert.ok(src.includes("@keyframes wd-content-reveal") && src.includes("#wd-thread.is-content-reveal"), name + " cold-loaded worker transcript must reveal via pure-GPU opacity fade");
  assert.ok(/\.wd-thread \.thread-skel\s*\{[^}]*margin-top:\s*0;/.test(src), name + " .wd-thread .thread-skel must top-align cleanly without leaving an empty upper void");

  // 1c) Mobile sheet open pauses background #v-calico and in-sheet skeleton/dot animations
  assert.ok(src.includes(".side-drawer.is-sheet-opening .thread-skel .sk") && src.includes(":is(.app.has-worker, .app.has-thread, .app.has-file) #v-calico .working-row"), name + " mobile sheet open must pause background and skeleton ambient animations");

  // 1d) Fixed single-line height on .wd-live.is-working prevents #wd-thread clientHeight pumping
  assert.ok(/\.wd-live\s*\{[^}]*contain:\s*layout style;/.test(src), name + " .wd-live must isolate layout & style");
  const liveWorkingMatch = src.match(/\.wd-live\.is-working\s*\{([^}]*)\}/);
  assert.ok(liveWorkingMatch && liveWorkingMatch[1].includes("height: 35px"), name + " .wd-live.is-working must pin fixed 35px height");
  assert.ok(/\.wd-live\.is-working \.live-working pre\s*\{[^}]*white-space:\s*nowrap;[^}]*text-overflow:\s*ellipsis;/.test(src), name + " .wd-live.is-working pre must stay single-line with ellipsis");
  assert.ok(/\.wd-peek-note\s*\{[^}]*line-height:\s*26px;/.test(src), name + " .wd-peek-note must match desktop .wd-interject-btn height (26px)");
  assert.ok(/\.wd-peek-note\s*\{\s*line-height:\s*32px;\s*\}/.test(src) && /\.wd-peek-note\s*\{\s*line-height:\s*36px;\s*\}/.test(src), name + " .wd-peek-note must match mobile/coarse .wd-interject-btn heights (32px/36px)");
}

// ─── 2. Static JS & Demo Sync Contracts ───
for (const [name, src] of [["web/app.js", allAppSrc]]) {
  assert.ok(src.includes("function isAnyMobileSheetAnimating()") && src.includes("function flushDeferredSheetUpdates()"), name + " must defer background scheduleLiveUpdates during mobile sheet slide");
  assert.ok(src.includes("if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;"), name + " tableRO/codeRO syncs must defer while mobile sheets animate");
  assert.ok(!src.includes("if (w <= 0) { el._roLastW = 0; continue; }"), name + " tableRO/codeRO must preserve _roLastW across content-visibility: hidden reopen");
  assert.ok(src.includes("function prewarmWdThreadMd(") && src.includes("function cancelWdPrewarm()"), name + " must prewarm uncached assistant markdown purely in JS micro-slices during slide");
  assert.ok(src.includes("function prefetchWdHistory(") && src.includes("function prefetchWdFromTarget(") && src.includes("function mountWdThread("), name + " must support pointerdown worker transcript prefetch and Frame-0 tail mount");
  assert.ok(src.includes("const isWdSheetPrepping =") && src.includes("WD_MOBILE_TAIL_GROUPS"), name + " worker drawer must mount mobile tail window during Frame-0 prep before slide starts");
  assert.ok(src.includes("const isWdSlidePending =") && src.includes("function computeWdTermFontSize(") && src.includes("function applyWdTermFontSize("), name + " worker terminal must align slide deferral, initial font size, and measured cellH");
  assert.ok(src.includes("function flushWdPendingLive()") && src.includes("function primeWdLiveForOpen(") && src.includes("function mountWdWorkingBar("), name + " worker drawer must reserve #wd-live on Frame 0 via primeWdLiveForOpen and defer mid-slide updates");
  assert.ok(src.includes("wdLogEl._lastText"), name + " #wd-log stream updates must short-circuit identical frames");
  assert.ok((src.match(/if \(!desktopMode && (?:__S\.)?rootVHSyncTimer\) syncRootVHNow\(\);/g) || []).length >= 3, name + " all three mobile drawers must flush pending --vh sync before unhiding");
  assert.ok(src.includes('wdDrawer?.classList?.contains("is-sheet-opening")') && src.includes('tdDrawer?.classList?.contains("is-sheet-opening")'), name + " readKbFlipPlan must skip keyboard FLIP while a mobile drawer sheet is opening");
}

// ─── 3. Runtime VM Verification (390x844 Mobile Viewport) ───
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

let nowMs = 1000;
let reflowReads = [];
let trackReflow = false;
let liveInnerHTMLWrites = 0;

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 400, scrollLeft: 0, clientWidth: 390, clientHeight: 620, scrollWidth: 390, scrollHeight: 1000,
    dataset: {}, children: [], parentElement: null, isConnected: true,
    classList: makeClassList(),
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
      transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
    },
    get offsetWidth() { if (trackReflow) reflowReads.push("offW#" + id); return 390; },
    get offsetHeight() { if (trackReflow) reflowReads.push("offH#" + id); return 60; },
    get scrollHeight() { if (trackReflow) reflowReads.push("scrH#" + id); return el._sh ?? 1000; },
    set scrollHeight(v) { el._sh = v; },
    get clientHeight() { if (trackReflow) reflowReads.push("cliH#" + id); return el._ch ?? 620; },
    set clientHeight(v) { el._ch = v; },
    get innerHTML() { return _html; },
    set innerHTML(v) {
      _html = String(v);
      if (id === "wd-live") liveInnerHTMLWrites++;
    },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => attrs.set(k, String(v)),
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch: (type, ev = {}) => {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    _qs: {},
    querySelector: (sel) => {
      if (sel in el._qs) return el._qs[sel];
      if (sel === ".in-active-thread") return null;
      if (sel === ".thread-skel") return _html.includes("thread-skel") ? makeEl("skel") : null;
      return getEl(id + ":" + sel);
    },
    querySelectorAll: () => [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    insertAdjacentHTML: (_pos, chunk) => { _html = String(chunk) + _html; },
    append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
    appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    removeChild: (n) => { el.children = el.children.filter((x) => x !== n); return n; },
    getBoundingClientRect: () => {
      if (trackReflow) reflowReads.push("gBCR#" + id);
      return { top: 0, left: 0, right: 390, bottom: 620, width: 390, height: 620 };
    },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  const id = key.startsWith("#") ? key.slice(1) : key;
  if (!byId.has(key)) byId.set(key, makeEl(id));
  return byId.get(key);
};
for (const id of [
  "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
  "file-view", "file-scrim", "fv-body", "fv-title", "fv-path", "fv-return",
  "thread-drawer", "thread-scrim", "td-list", "td-body", "td-title", "td-meta", "td-workers", "td-return", "td-input", "td-send",
  "worker-drawer", "worker-scrim", "wd-viewer", "wd-thread", "wd-live", "wd-screen", "wd-log", "wd-jump",
  "wd-title", "wd-status", "wd-bar", "wd-summary", "wd-summary-text", "wd-return", "wd-gone", "wd-more-btn", "wd-more-menu",
  "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-hint", "wd-mode-seg",
  "notes-pane", "notes-scrim", "open-notes-btn", "np-body", "np-date", "np-tasks-list", "np-files-list", "np-timers-list",
]) {
  const el = getEl("#" + id);
  if (id === "file-view" || id === "thread-drawer" || id === "worker-drawer" || id === "wd-live" || id === "wd-jump") {
    el.hidden = true;
  }
}
getEl("#notes-pane").classList.add("is-hidden");
getEl("#super-thread").parentElement = getEl("#v-calico");

// Wire #wd-live querySelector(".live-working") dynamically based on innerHTML
const wdLiveEl = getEl("#wd-live");
const liveRowEl = makeEl("wd-live-row");
const livePreEl = makeEl("wd-live-pre", "PRE");
const liveMetaEl = makeEl("wd-live-meta", "SPAN");
liveRowEl._qs = { pre: livePreEl, ".meta": liveMetaEl };
wdLiveEl.querySelector = (sel) => {
  if (sel === ".live-working") return wdLiveEl.innerHTML.includes("live-working") ? liveRowEl : null;
  return null;
};

// Mock Terminal (xterm.js) for screen-mode regression tests
const termOps = [];
class MockTerminal {
  constructor(opts) {
    this.cols = opts.cols;
    this.rows = opts.rows;
    this.options = { fontSize: opts.fontSize, lineHeight: opts.lineHeight || 1.15 };
    this._cellH = Math.ceil(this.options.fontSize * 1.5);
    this._core = {
      _renderService: { dimensions: { css: { cell: { height: this._cellH } } } },
      _charSizeService: {
        measure: () => {
          this._cellH = Math.ceil(this.options.fontSize * 1.5);
          this._core._renderService.dimensions.css.cell.height = this._cellH;
          termOps.push({ op: "measure", fs: this.options.fontSize, cellH: this._cellH });
        },
      },
    };
    this.buffer = { active: { baseY: 0, viewportY: 0 } };
    termOps.push({ op: "ctor", cols: this.cols, rows: this.rows, fs: this.options.fontSize });
  }
  attachCustomWheelEventHandler() {}
  open() { termOps.push({ op: "open", fs: this.options.fontSize, rows: this.rows }); }
  onData() {}
  onScroll() {}
  hasSelection() { return false; }
  blur() {}
  reset() { termOps.push({ op: "reset" }); }
  resize(c, r) { this.cols = c; this.rows = r; termOps.push({ op: "resize", cols: c, rows: r }); }
  write(out, cb) {
    const lineCount = String(out).split("\n").length;
    this.buffer.active.baseY = Math.max(0, lineCount - this.rows);
    termOps.push({ op: "write", len: out.length });
    if (cb) cb();
  }
  scrollToBottom() {
    this.buffer.active.viewportY = this.buffer.active.baseY;
    termOps.push({ op: "scrollToBottom", y: this.buffer.active.viewportY });
  }
  scrollToLine(line) {
    this.buffer.active.viewportY = line;
    termOps.push({ op: "scrollToLine", y: line });
  }
}

const timers = new Map();
let timerSeq = 1;
let roCallbacks = [];
const noop = () => {};
let fetchCalls = [];
let nextTranscriptResp = { messages: [], earlier: 0 };
const ctx = {
  console, AbortController,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, ms, kind: "timer" }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 0, clearInterval: noop,
  requestAnimationFrame: (fn) => { const id = timerSeq++; timers.set(id, { fn, ms: 16, kind: "raf" }); return id; },
  cancelAnimationFrame: (id) => { timers.delete(id); },
  performance: { now: () => nowMs },
  innerWidth: 390, innerHeight: 844, devicePixelRatio: 3,
  visualViewport: { height: 844, width: 390, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
  navigator: { userAgent: "Mobile", platform: "iPhone", clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") || q.includes("no-preference") || q.includes("coarse"), addEventListener: noop }),
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: { onbeforematch: null } },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class {
    constructor(cb) { this.cb = cb; roCallbacks.push(cb); }
    observe() {} unobserve() {} disconnect() {}
  },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { constructor() { this.ls = new Map(); } addEventListener(t, fn) { this.ls.set(t, fn); } close() {} },
  Terminal: MockTerminal,
  getComputedStyle: (el) => ({
    paddingTop: "8px", paddingBottom: "24px", paddingLeft: "10px", paddingRight: "10px",
    getPropertyValue: (k) => (k === "--mono" ? "monospace" : ""),
  }),
  fetch: async (url) => {
    fetchCalls.push(String(url));
    if (String(url).includes("/api/transcript")) {
      return { ok: true, json: async () => nextTranscriptResp, text: async () => JSON.stringify(nextTranscriptResp) };
    }
    return { ok: true, json: async () => ({}), text: async () => "{}" };
  },
  addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    visibilityState: "visible",
    querySelector: (sel) => {
      if (sel === ".side-drawer.is-sheet-opening") {
        for (const id of ["#worker-drawer", "#thread-drawer", "#file-view"]) {
          const el = getEl(id);
          if (el.classList.contains("is-sheet-opening")) return el;
        }
        return null;
      }
      if (sel.includes(".in-active-thread")) return null;
      return getEl(sel);
    },
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", tag),
    addEventListener: noop, removeEventListener: noop,
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

function flushKind(kind) {
  let ran = 0;
  for (const [id, item] of [...timers.entries()]) {
    if (item.kind !== kind) continue;
    timers.delete(id);
    item.fn();
    ran++;
  }
  return ran;
}

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__wdJankTest = {",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = s; },",
  "    setHist: (h) => { hist = h; },",
  "    setView: (v) => { view = v; },",
  // This harness is scoped to the worker-drawer jank/animation contract. The
  // Style-A onboarding state machine has its own VM contract and browser
  // matrix; park it in its settled fallback so its lazy aggregate loader and
  // catch-path re-render cannot leak unrelated /api/super/* fetches across the
  // fetch-count windows below (the generic mock answers {} which would make
  // the aggregate payload invalid and schedule a failure re-render).
  "    quietOnboarding: () => { onb.loadState = \"fail\"; onb.fetchSeq += 1; },",
  "    openWorkerDrawer, closeWorkerDrawer, drawWdLive, drawWdScreen, fitWdTerm, drawThread,",
  "    prefetchWdHistory, prefetchWdFromTarget, isWdSheetPrepping,",
  "    isWdSlidePending, isWdSheetAnimating, isAnyMobileSheetAnimating, scheduleLiveUpdates,",
  "    getDeferredSheetMask: () => deferredSheetMask,",
  "    getLiveUpdateMask: () => liveUpdateMask,",
  "    getWdPendingScreen: () => wdPendingScreen,",
  "    getWdPendingLive: () => wdPendingLive,",
  "    getWdTerm: () => wdTerm,",
  "    setWdMode: (m) => { wdMode = m; },",
  "    setDevMode: (on) => { store.set('devMode', !!on); },",
  "    readKbFlipPlan, setVH,",
  "    setPendingVH: (vh) => { lastVH = vh; rootVHSyncTimer = setTimeout(syncRootVHNow, 140); },",
  "    hasRootVHTimer: () => !!rootVHSyncTimer,",
  "    LIVE_SUPER, LIVE_SIDE,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__wdJankTest;

T.setView("calico");
T.setState({
  ok: true,
  machines: [{ id: "", name: "devbox", home: "/tmp", local: true, online: true }],
  agents: [{ pane_id: "w5:p1", workspace_id: "w5", name: "wk-live", label: "Live Worker", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/work" }],
  shells: [],
});
T.setSup({
  router: { alive: true, status: "idle", pane_id: "w1:p1", kind: "claude" },
  entries: [],
  workers: [
    { name: "wk-live", label: "Live Worker", kind: "codex", cwd: "/tmp/work", pane_id: "w5:p1", status: "working" },
    { name: "wk-hist", label: "Hist Worker", kind: "antigravity", cwd: "/tmp/work", ended: true, status: "idle" },
  ],
});
T.setHist([
  { id: "h-wk-hist", name: "wk-hist", kind: "agy", session: "sess-1", cwd: "/tmp/work" },
]);
T.quietOnboarding();

// ─── 3a) openWorkerDrawer flushes pending --vh timer, primes Frame-0 GPU layer with ZERO double chin (#wd-live stays hidden while working), skips kbFlip, defers live updates ───
T.setPendingVH("780px");
assert.equal(T.hasRootVHTimer(), true, "setup pending rootVHSyncTimer");
reflowReads = [];
liveInnerHTMLWrites = 0;
trackReflow = true;
T.openWorkerDrawer({ worker: "wk-live" });
assert.equal(reflowReads.length, 0, "openWorkerDrawer on mobile must trigger zero forced reflows: " + reflowReads.join(","));
assert.equal(wdLiveEl.hidden, true, "working worker keeps #wd-live hidden on Frame 0 (zero double chin; status lives in unified bottom dock)");
assert.equal(wdLiveEl.classList.contains("is-working"), false, "Frame-0 working worker never mounts legacy .is-working bar");
assert.equal(liveInnerHTMLWrites, 0, "Frame-0 working worker triggers 0 #wd-live innerHTML writes");
assert.equal(T.hasRootVHTimer(), false, "openWorkerDrawer must flush stale rootVHSyncTimer before unhiding");
assert.equal(getEl("#worker-drawer").style.getPropertyValue("--vh"), "780px", "drawer consumer --vh updated synchronously before sheet opens");
assert.equal(ctx.document.documentElement.style.getPropertyValue("--vh"), "844px", "mobile syncRootVHNow avoids mutating :root inline --vh (prevents full-tree style recalc)");
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-opening"), true, "worker drawer starts GPU sheet opening state");
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-prep"), true, "worker drawer holds Frame-0 offscreen GPU prep class");
assert.equal(getEl("#worker-scrim").classList.contains("is-scrim-prep"), true, "worker scrim holds Frame-0 prep class");
assert.equal(T.isAnyMobileSheetAnimating(), true, "isAnyMobileSheetAnimating reports active slide");
assert.equal(T.readKbFlipPlan(-144, null), null, "readKbFlipPlan must skip keyboard FLIP while #worker-drawer.is-sheet-opening is active");

// Stale transitioncancel while still in Frame-0 .is-sheet-prep must be ignored!
getEl("#worker-drawer").dispatch("transitioncancel", { propertyName: "transform" });
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-opening"), true, "stale transitioncancel during is-sheet-prep must not abort open");

// Flush rAF #1 and rAF #2 -> releases .is-sheet-prep cleanly so GPU transition runs from true 0%
flushKind("raf");
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-prep"), true, "rAF #1 keeps .is-sheet-prep for Frame-0 paint");
flushKind("raf");
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-prep"), false, "rAF #2 releases .is-sheet-prep to begin GPU transition");
assert.equal(getEl("#worker-scrim").classList.contains("is-scrim-prep"), false, "rAF #2 releases .is-scrim-prep in lockstep");
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-opening"), true, ".is-sheet-opening remains active during GPU transition");

// Background SSE live updates must defer during opening slide
T.scheduleLiveUpdates(T.LIVE_SUPER | T.LIVE_SIDE);
assert.equal(T.getDeferredSheetMask() & (T.LIVE_SUPER | T.LIVE_SIDE), T.LIVE_SUPER | T.LIVE_SIDE, "background super/side updates defer during mobile sheet slide");
assert.equal(T.getLiveUpdateMask(), 0, "no immediate liveUpdateMask flushed mid-slide");

// ─── 3b) drawWdLive defers during slide (0 reflows), then patches #wd-peek-note in place on settle with 0 #wd-live churn & 0 reflows ───
reflowReads = [];
liveInnerHTMLWrites = 0;
T.drawWdLive({ status: "working", tail: "line1\nline2", meta: "1s" });
assert.equal(reflowReads.length, 0, "drawWdLive during opening slide must trigger 0 forced reflows: " + reflowReads.join(","));
assert.equal(liveInnerHTMLWrites, 0, "drawWdLive during opening slide must not touch DOM");
assert.ok(T.getWdPendingLive(), "drawWdLive queues pending live payload for post-slide flush");

// Settle opening transition via transitionend(transform) -> updates #wd-peek-note in place without double chin or innerHTML rebuild
nowMs += 350;
reflowReads = [];
getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
assert.equal(reflowReads.length, 0, "post-slide flush triggers 0 layout reads: " + reflowReads.join(","));
trackReflow = false;
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-opening"), false, "transitionend clears .is-sheet-opening");
assert.equal(T.getDeferredSheetMask(), 0, "transitionend flushes deferred background live updates");
assert.equal(wdLiveEl.hidden, true, "post-slide flush keeps #wd-live hidden while working (zero double chin)");
assert.equal(liveInnerHTMLWrites, 0, "post-slide flush triggers 0 #wd-live innerHTML writes");
const peekNoteTxt = () => (getEl("#wd-peek-note").querySelector(".wd-peek-note-txt")?.textContent || getEl("#wd-peek-note").textContent || "");
assert.ok(peekNoteTxt().includes("line1 · line2"), "multiline tail flattened into unified #wd-peek-note");

// Subsequent working ticks (including transient empty tail) preserve last real tail with 0 #wd-live churn
T.drawWdLive({ status: "working", tail: "", meta: "2s" });
assert.equal(liveInnerHTMLWrites, 0, "transient empty tail triggers 0 #wd-live innerHTML writes");
assert.equal(wdLiveEl.hidden, true, "working keeps #wd-live hidden");
assert.ok(peekNoteTxt().includes("line1 · line2"), "transient empty tail preserves last tail text");
T.drawWdLive({ status: "working", tail: "step 2\nrunning", meta: "3s" });
assert.equal(liveInnerHTMLWrites, 0, "new tail updates #wd-peek-note in place with 0 #wd-live churn");
assert.ok(peekNoteTxt().includes("step 2 · running"), "patched tail flattens newlines in #wd-peek-note");

// Reopening the still-live working worker restores cached tail on Frame 0 (0 forced reflows, 0 double chin)
T.closeWorkerDrawer({ immediate: true });
assert.equal(wdLiveEl.hidden, true, "immediate close clears #wd-live DOM");
reflowReads = [];
trackReflow = true;
T.openWorkerDrawer({ worker: "wk-live" });
trackReflow = false;
assert.equal(reflowReads.length, 0, "warm reopen of working worker triggers 0 forced reflows: " + reflowReads.join(","));
assert.equal(wdLiveEl.hidden, true, "warm reopen keeps #wd-live hidden (zero double chin)");
assert.ok(peekNoteTxt().includes("step 2 · running"), "warm reopen restores last real tail without reverting to placeholder");
assert.ok(peekNoteTxt().includes("3s"), "warm reopen restores last meta");

// Idle live worker and ended historical worker must keep #wd-live hidden and never leak previous worker tail
T.closeWorkerDrawer({ immediate: true });
T.setState({
  ok: true,
  machines: [{ id: "", name: "devbox", home: "/tmp", local: true, online: true }],
  agents: [
    { pane_id: "w5:p1", workspace_id: "w5", name: "wk-live", label: "Live Worker", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/work" },
    { pane_id: "w6:p1", workspace_id: "w6", name: "wk-idle", label: "Idle Worker", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/work" },
    { pane_id: "w7:p1", workspace_id: "w7", name: "wk-live-2", label: "Live Worker 2", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/work" },
  ],
  shells: [],
});
T.setSup({
  router: { alive: true, status: "idle", pane_id: "w1:p1", kind: "claude" },
  entries: [],
  workers: [
    { name: "wk-live", label: "Live Worker", kind: "codex", cwd: "/tmp/work", pane_id: "w5:p1", status: "working" },
    { name: "wk-idle", label: "Idle Worker", kind: "codex", cwd: "/tmp/work", pane_id: "w6:p1", status: "idle" },
    { name: "wk-live-2", label: "Live Worker 2", kind: "claude", cwd: "/tmp/work", pane_id: "w7:p1", status: "working" },
    { name: "wk-ended", label: "Ended Worker", kind: "codex", cwd: "/tmp/work", ended: true, status: "done", last_report: "All done" },
    { name: "wk-hist", label: "Hist Worker", kind: "antigravity", cwd: "/tmp/work", ended: true, status: "idle" },
  ],
});
T.openWorkerDrawer({ worker: "wk-idle" });
assert.equal(wdLiveEl.hidden, true, "idle live worker keeps #wd-live hidden on Frame 0");
assert.equal(wdLiveEl.classList.contains("is-working"), false, "idle live worker never sets .is-working");
// Switching to a fresh working worker resets previous worker tail instead of leaking across panes
T.openWorkerDrawer({ worker: "wk-live-2" });
assert.equal(wdLiveEl.hidden, true, "fresh working worker keeps #wd-live hidden (zero double chin)");
assert.ok(!peekNoteTxt().includes("step 2 · running"), "switching to another working worker must not leak previous worker tail");
// Switching to ended historical worker hides #wd-live cleanly
T.openWorkerDrawer({ worker: "wk-ended" });
assert.equal(wdLiveEl.hidden, true, "ended historical worker keeps #wd-live hidden");
assert.equal(wdLiveEl.classList.contains("is-working"), false, "ended historical worker clears .is-working");

// ─── 3c) drawWdScreen: zero infinite recursion when .is-sheet-opening lingers past _slideSettleAt - 16 ───
T.closeWorkerDrawer({ immediate: true });
T.setDevMode(true);
T.setWdMode("screen");
nowMs = 3000;
termOps.length = 0;
T.openWorkerDrawer({ worker: "wk-live", mode: "screen" });
flushKind("raf");
flushKind("raf");
assert.equal(T.getWdTerm(), null, "terminal cold open defers xterm mount until after mobile slide settles");
assert.equal(T.isWdSlidePending(), true, "isWdSlidePending true right after open");

// Frame arrives mid-slide -> buffered in wdPendingScreen, NOT mounted mid-slide
const frame1 = { text: Array.from({ length: 80 }, (_, i) => "line " + i).join("\n"), cols: 120, rows: 32 };
T.drawWdScreen(frame1);
assert.equal(T.getWdTerm(), null, "frame arriving mid-slide does not mount xterm during slide");
assert.equal(T.getWdPendingScreen(), frame1, "frame buffered in wdPendingScreen");

// CRITICAL REGRESSION: advance clock past _slideSettleAt - 16 while .is-sheet-opening is STILL on drawer!
// Must NEVER throw RangeError: Maximum call stack size exceeded.
nowMs = 3450;
assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-opening"), true, ".is-sheet-opening still present before transitionend");
assert.equal(T.isWdSlidePending(), false, "isWdSlidePending aligned with scheduleAfterWdSlide threshold");
T.drawWdScreen(frame1);
const term = T.getWdTerm();
assert.ok(term, "drawWdScreen mounts xterm cleanly without recursion once slide settle window passes");
const ctorOp = termOps.find((o) => o.op === "ctor");
assert.ok(ctorOp && ctorOp.fs === 7.5, "ensureWdTerm precomputes mobile fontSize (7.5px) instead of flashing 12px -> 7.5px, got " + JSON.stringify(ctorOp));
assert.ok(termOps.some((o) => o.op === "measure"), "ensureWdTerm measures real cell height immediately after open");

// Scroll up in terminal -> incoming frame with same head must preserve viewportY (savedLine)
getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
term.buffer.active.baseY = 40;
term.buffer.active.viewportY = 10;
termOps.length = 0;
const frame2 = { text: Array.from({ length: 85 }, (_, i) => "line " + i).join("\n"), cols: 120, rows: 32 };
T.drawWdScreen(frame2);
assert.ok(!termOps.some((o) => o.op === "scrollToBottom"), "scrolled-up terminal must not snap to bottom on appended frame");
assert.equal(term.buffer.active.viewportY, 10, "scrolled-up terminal preserves saved viewportY line");

// ─── 3d) pointerdown prefetch + Frame-0 tail mount (0 skeleton, 0 sync reflow, deferred offscreen backfill) ───
(async () => {
  T.closeWorkerDrawer({ immediate: true });
  T.setWdMode("chat");
  nowMs = 5000;
  fetchCalls = [];
  // The prefetch contract counts transcript requests only; unrelated background
  // catalog/settings fetches from the persistent super render are not part of it.
  const transcriptCalls = () => fetchCalls.filter((u) => String(u).includes("/api/transcript"));
  nextTranscriptResp = {
    messages: Array.from({ length: 24 }, (_, i) => ({
      kind: i % 2 === 0 ? "user" : "assistant",
      text: "Worker message #" + (i + 1),
    })),
    earlier: 0,
  };
  T.prefetchWdHistory({ id: "h-wk-hist", name: "wk-hist", kind: "agy", session: "sess-1", cwd: "/tmp/work" });
  await new Promise((r) => setImmediate(r));
  assert.equal(transcriptCalls().length, 1, "prefetchWdHistory fires exactly one /api/transcript request; calls=" + JSON.stringify(fetchCalls));

  // 100ms later user finger lifts -> click opens worker drawer
  nowMs = 5100;
  reflowReads = [];
  trackReflow = true;
  T.openWorkerDrawer({ worker: "wk-hist", histId: "h-wk-hist" });
  trackReflow = false;
  const wdThread = getEl("#wd-thread");
  assert.equal(reflowReads.length, 0, "prefetched mobile openWorkerDrawer triggers 0 synchronous forced reflows: " + reflowReads.join(","));
  assert.equal(transcriptCalls().length, 1, "recent (<3s) prefetched transcript skips redundant /api/transcript request; calls=" + JSON.stringify(fetchCalls));
  assert.ok(!wdThread.innerHTML.includes("thread-skel"), "prefetched mobile open mounts real tail content on Frame 0 instead of skeleton");
  assert.ok(wdThread.innerHTML.includes("Worker message #24"), "Frame-0 tail includes latest message #24");
  assert.ok(!wdThread.innerHTML.includes("Worker message #1<"), "Frame-0 tail defers older messages above viewport until slide settles");

  // Release Frame-0 prep -> GPU slide runs with real content, older messages still deferred
  flushKind("raf");
  flushKind("raf");
  assert.equal(getEl("#worker-drawer").classList.contains("is-sheet-prep"), false, "rAF #2 launches GPU slide with real tail content");
  assert.ok(!wdThread.innerHTML.includes("Worker message #1<"), "older messages do not backfill mid-slide");

  // Settle transition -> older messages backfill smoothly offscreen
  nowMs += 360;
  getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
  for (let step = 0; step < 6; step++) flushKind("timer");
  assert.ok(wdThread.innerHTML.includes("Worker message #1"), "post-slide offscreen backfill mounts full history cleanly");

  // ─── 3e) Cold open without prefetch: mounts tail fast on settle + triggers GPU .is-content-reveal fade ───
  T.closeWorkerDrawer({ immediate: true });
  T.setSup({
    router: { alive: true, status: "idle", pane_id: "w1:p1", kind: "claude" },
    entries: [],
    workers: [
      { name: "wk-cold", label: "Cold Worker", kind: "antigravity", cwd: "/tmp/work", ended: true, status: "idle" },
    ],
  });
  T.setHist([
    { id: "h-wk-cold", name: "wk-cold", kind: "agy", session: "sess-cold", cwd: "/tmp/work" },
  ]);
  nowMs = 7000;
  fetchCalls = [];
  let resolveCold = null;
  const origFetch = ctx.fetch;
  ctx.fetch = (url) => {
    fetchCalls.push(String(url));
    // Only the cold transcript is held pending; unrelated background fetches
    // (model catalog / settings from the persistent super render) must pass
    // through to the generic mock so they cannot overwrite resolveCold.
    if (String(url).includes("/api/transcript")) {
      return new Promise((res) => { resolveCold = res; });
    }
    return origFetch(url);
  };
  T.openWorkerDrawer({ worker: "wk-cold", histId: "h-wk-cold" });
  flushKind("raf");
  flushKind("raf");
  assert.ok(wdThread.innerHTML.includes("thread-skel"), "cold open without prefetch shows skeleton while transcript is in flight");
  // Network returns mid-slide -> still defers DOM swap until slide settles
  nowMs += 80;
  const coldPayload = {
    messages: Array.from({ length: 20 }, (_, i) => ({ kind: i % 2 === 0 ? "user" : "assistant", text: "Cold msg #" + (i + 1) })),
    earlier: 0,
  };
  resolveCold({
    ok: true,
    json: async () => coldPayload,
    text: async () => JSON.stringify(coldPayload),
  });
  await new Promise((r) => setImmediate(r));
  assert.ok(wdThread.innerHTML.includes("thread-skel"), "mid-slide transcript arrival waits for transitionend before swapping DOM");
  nowMs += 300;
  getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
  assert.ok(!wdThread.innerHTML.includes("thread-skel"), "transitionend swaps skeleton to tail messages immediately");
  assert.ok(wdThread.innerHTML.includes("Cold msg #20"), "cold settle mounts tail message #20 first");
  assert.ok(!wdThread.innerHTML.includes("Cold msg #1<"), "cold settle mounts tail window first instead of blocking on full history");
  assert.equal(wdThread.classList.contains("is-content-reveal"), true, "replacing skeleton triggers pure-GPU .is-content-reveal opacity fade");
  for (let step = 0; step < 6; step++) flushKind("timer");
  assert.ok(wdThread.innerHTML.includes("Cold msg #1"), "cold open offscreen backfill completes full transcript");
  ctx.fetch = origFetch;
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("mobile worker drawer jank test failed: %v\n%s", err, out)
	}
}
