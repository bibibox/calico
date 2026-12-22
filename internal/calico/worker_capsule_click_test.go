package calico

import (
	"path/filepath"
	"testing"
)

// TestWebWorkerCapsuleClickAndQuietScrollbars verifies regressions from #t24684/#t24732/#t24806:
//   - Worker drawer SSE `event: reset` preserves _tlState (open/pinned capsules & clickability).
//   - Clicking both running (`is-live`) and finished (`is-done`) tool capsules opens/closes cleanly,
//     even if _tlState was unexpectedly null (ensureTlState self-heal).
//   - High-frequency streaming DOM patches update duration/whisper text in place without replacing
//     `.tl-cap-right.innerHTML` or `summary.tl-step-sum.innerHTML` (preventing click target loss).
//   - Multi-segment active turns keep earlier finished segments independent of activeTurnIds auto-folding.
//   - Quiet scrollbars stay transparent at rest, drop `.side-scroll:focus-within`, and reveal `.is-scrolling`
//     only on genuine user scroll intent (never programmatic/streaming scroll).
func TestWebWorkerCapsuleClickAndQuietScrollbars(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    src.includes(".tl-cap-head > * { pointer-events: none; }")
      && src.includes(".tl-step-sum > * { pointer-events: none; }"),
    name + " must lock pointer-events: none on capsule/step header children so streaming duration ticks never swallow clicks",
  );
  assert.ok(
    src.includes("* { scrollbar-width: thin; scrollbar-color: transparent transparent; }")
      && src.includes(".is-scrolling { scrollbar-color: var(--scroll-thumb) transparent; }")
      && !src.includes(".side-scroll:focus-within"),
    name + " must keep scrollbars transparent at rest, reveal only via .is-scrolling / compact :hover, and drop sticky .side-scroll:focus-within",
  );
  assert.ok(
    src.includes("--scroll-thumb: rgba(17, 17, 17, .16);")
      && src.includes("--scroll-thumb: rgba(255, 255, 255, .18);")
      && src.includes("@supports not (scrollbar-color: auto)")
      && src.includes("scrollbar-width: auto;"),
    name + " must define light/dark --scroll-thumb tokens and proper @supports WebKit fallback",
  );
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("preserveTlState: true"), name + " must preserve _tlState across Worker/chat SSE reset events");
  assert.ok(src.includes("const st = ensureTlState(el);"), name + " must self-heal _tlState inside bindLazyToolRuns click handler");
}

// ─── 2. Runtime VM Verification ───
let mockNow = 10000;
const timers = new Map();
let timerSeq = 0;
const esInstances = [];
const docListeners = new Map();

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) set.add(c);
      else set.delete(c);
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, open: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 480, clientHeight: 640, scrollWidth: 480, scrollHeight: 1400,
    offsetWidth: 480, offsetHeight: 40, offsetParent: {}, isConnected: true,
    dataset: {}, children: [], parentElement: null,
    classList: makeClassList(),
    _qs: {}, _qsa: {},
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      if (el._strictQs) return null;
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(other) { return other === el; },
    append(...ns) { for (const n of ns) { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } } },
    appendChild(n) { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    replaceWith() {}, remove() {}, after() {}, focus() {}, blur() {}, click() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 480, bottom: 40, width: 480, height: 40 }; },
  };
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

const storage = new Map();
const docObj = {
  documentElement: makeEl("html", "HTML"),
  head: makeEl("head", "HEAD"),
  body: makeEl("body", "BODY"),
  hidden: false,
  visibilityState: "visible",
  hasFocus: () => true,
  createElement: (tag) => makeEl("", tag),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener(t, fn) { const l = docListeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
  dispatch(t, ev = {}) {
    const e = { type: t, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...ev };
    for (const fn of [...(docListeners.get(t) || [])]) fn(e);
    return e;
  },
};

const ctx = {
  console, Math, Date, JSON, RegExp, Error, TypeError, Map, Set, WeakMap, WeakSet, Promise, Array, Object, Number, String, Boolean,
  parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
  URL, URLSearchParams,
  innerWidth: 1440, innerHeight: 900,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { replaceState() {}, pushState() {} },
  navigator: { clipboard: { writeText: async () => {} }, userAgent: "Mozilla/5.0" },
  performance: { now: () => mockNow },
  requestAnimationFrame: (fn) => { const id = ++timerSeq; timers.set(id, { fn, at: mockNow + 16 }); return id; },
  cancelAnimationFrame: (id) => timers.delete(id),
  setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: mockNow + ms }); return id; },
  clearTimeout: (id) => timers.delete(id),
  setInterval: () => 0,
  clearInterval: () => {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  Element: class {},
  HTMLElement: { prototype: { onbeforematch: null } },
  HTMLDialogElement: { prototype: {} },
  CSS: { escape: (s) => String(s) },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class {
    constructor(url) { this.url = String(url); this._ls = new Map(); esInstances.push(this); }
    addEventListener(t, fn) { if (!this._ls.has(t)) this._ls.set(t, []); this._ls.get(t).push(fn); }
    emit(t, payload) {
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of [...(this._ls.get(t) || [])]) fn({ type: t, data });
    }
    close() { this.closed = true; }
  },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  document: docObj,
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__t = {",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    openWorkerDrawer, drawThread, ensureTlState, syncTlTurnTransitions, patchCapsuleInPlace, patchTlRailInPlace,",
  "    markProgrammaticScroll,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__t;

function runTimers(advanceMs) {
  mockNow += advanceMs;
  for (const [id, item] of [...timers.entries()]) {
    if (item.at <= mockNow) {
      timers.delete(id);
      item.fn(mockNow);
    }
  }
}

// ─── 2a. Open worker drawer, click running capsule, survive SSE reset, and self-heal null _tlState ───
T.setState({
  agents: [{ pane_id: "w1:p1", name: "wk-cap", kind: "claude", status: "working", is_agent: true }],
  shells: [],
  machines: [],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{ name: "wk-cap", pane_id: "w1:p1", kind: "claude", status: "working", task: "Check capsule clicks" }],
  entries: [],
});
T.openWorkerDrawer({ worker: "wk-cap", immediate: true });
const wdThread = getEl("#wd-thread");
const es = esInstances[esInstances.length - 1];
assert.ok(es, "worker drawer opened EventSource");

// Emit initial running tool step
const runningMsgs = [
  { kind: "user", turn_id: "t1", text: "读取 doc.md" },
  { kind: "tool", turn_id: "t1", step_id: "s1", name: "read_file", category: "read", input: "doc.md", status: "running", started_at: Date.now() - 2300 },
];
es.emit("meta", { kind: "claude", status: "working", structured: true });
es.emit("patch", { base: 0, from: 0, msgs: runningMsgs });
runTimers(16);
assert.ok(wdThread.innerHTML.includes('class="tl-capsule is-live" data-capsule="t1"'), "running capsule rendered");
assert.ok(wdThread.innerHTML.includes('class="tl-cap-head"'), "capsule head button rendered");

// Simulate clicking the running capsule head
function makeCapsuleDom(key, isLive) {
  const headBtn = makeEl("head-" + key, "BUTTON");
  headBtn.dataset.toggleCapsule = key;
  headBtn.setAttribute("aria-expanded", "false");
  const railShell = makeEl("shell-" + key, "DIV");
  railShell.inert = true;
  const lazyBody = makeEl("lazy-" + key, "DIV");
  if (!isLive) lazyBody.dataset.lazyTurn = key;
  const cap = makeEl("cap-" + key, "DIV");
  cap.classList.add("tl-capsule", isLive ? "is-live" : "is-done");
  cap.dataset.capsule = key;
  cap.querySelector = (sel) => {
    if (sel.includes("tl-cap-head")) return headBtn;
    if (sel.includes("tl-rail-shell")) return railShell;
    if (sel.includes("data-lazy-turn")) return lazyBody.dataset.lazyTurn ? lazyBody : null;
    return null;
  };
  headBtn.closest = (sel) => (sel.includes("data-toggle-capsule") ? headBtn : sel.includes("tl-capsule") ? cap : null);
  return { cap, headBtn, railShell, lazyBody };
}

const liveDom = makeCapsuleDom("t1", true);
wdThread.dispatch("click", { target: liveDom.headBtn });
assert.equal(liveDom.cap.classList.contains("is-expanded"), true, "clicking running capsule opens it");
assert.equal(liveDom.headBtn.getAttribute("aria-expanded"), "true", "running capsule sets aria-expanded=true");
assert.equal(liveDom.railShell.inert, false, "running capsule clears inert on .tl-rail-shell");
assert.equal(wdThread._tlState.openTurnIds.has("t1"), true, "running capsule records t1 in openTurnIds");
assert.equal(wdThread._tlState.pinnedTurnIds.has("t1"), true, "running capsule pins t1 on manual toggle");

// SSE event: reset fires on stream attach/reconnect — MUST preserve _tlState!
es.emit("reset", {});
assert.ok(wdThread._tlState, "SSE reset MUST NOT wipe wdThread._tlState to null");
assert.equal(wdThread._tlState.openTurnIds.has("t1"), true, "SSE reset preserves user-opened capsule t1");
assert.equal(wdThread._tlState.pinnedTurnIds.has("t1"), true, "SSE reset preserves user-pinned capsule t1");

// Clicking again closes cleanly after SSE reset
wdThread.dispatch("click", { target: liveDom.headBtn });
assert.equal(liveDom.cap.classList.contains("is-expanded"), false, "clicking running capsule again collapses it after SSE reset");
assert.equal(liveDom.headBtn.getAttribute("aria-expanded"), "false");
assert.equal(liveDom.railShell.inert, true);

// Even if _tlState is forced null externally, clicking MUST self-heal via ensureTlState
wdThread._tlState = null;
wdThread.dispatch("click", { target: liveDom.headBtn });
assert.ok(wdThread._tlState, "clicking with null _tlState self-heals _tlState via ensureTlState");
assert.equal(liveDom.cap.classList.contains("is-expanded"), true, "clicking with null _tlState still opens capsule");

// Also verify finished (is-done) capsule opens & closes cleanly
const doneMsgs = [
  { kind: "user", turn_id: "t2", text: "检查 doc.md" },
  { kind: "tool", turn_id: "t2", step_id: "s2", name: "read_file", category: "read", input: "doc.md", output: "hello", status: "done", duration_ms: 800 },
  { kind: "assistant", turn_id: "t2", phase: "final", text: "已读取完成。" },
];
es.emit("meta", { kind: "claude", status: "idle", structured: true });
es.emit("patch", { base: 0, from: 0, msgs: doneMsgs });
runTimers(16);
assert.ok(wdThread.innerHTML.includes('class="tl-capsule is-done" data-capsule="t2"'), "finished capsule rendered");
const doneDom = makeCapsuleDom("t2", false);
wdThread.dispatch("click", { target: doneDom.headBtn });
assert.equal(doneDom.cap.classList.contains("is-expanded"), true, "clicking finished capsule opens it");
assert.equal(doneDom.railShell.inert, false, "finished capsule clears inert");
assert.ok(doneDom.lazyBody.innerHTML.includes("doc.md"), "finished capsule lazy-hydrates steps");
wdThread.dispatch("click", { target: doneDom.headBtn });
assert.equal(doneDom.cap.classList.contains("is-expanded"), false, "clicking finished capsule again collapses it");

// ─── 2b. Patching capsule & step summary in place MUST NOT destroy interactive header/chev nodes ───
{
  const curCap = makeEl("cur-cap", "DIV"); curCap._strictQs = true;
  const curHead = makeEl("cur-head", "BUTTON"); curHead._strictQs = true;
  const curRight = makeEl("cur-right", "SPAN"); curRight._strictQs = true;
  const curDur = makeEl("cur-dur", "SPAN");
  const curChev = makeEl("cur-chev", "SVG");
  let rightInnerHtmlWrites = 0;
  Object.defineProperty(curRight, "innerHTML", {
    get: () => "<span>1.2s</span><svg/>",
    set: () => { rightInnerHtmlWrites++; },
  });
  curDur.textContent = "1.2s";
  curRight._qs[".tl-cap-dur"] = curDur;
  curRight._qs[".tl-chev"] = curChev;
  curHead._qs[".tl-cap-right"] = curRight;
  curCap._qs[":scope > .tl-cap-head"] = curHead;
  curCap._qs[".tl-cap-head"] = curHead;

  const nextCap = makeEl("next-cap", "DIV"); nextCap._strictQs = true;
  const nextHead = makeEl("next-head", "BUTTON"); nextHead._strictQs = true;
  nextHead.setAttribute("title", "展开工具详情");
  const nextRight = makeEl("next-right", "SPAN"); nextRight._strictQs = true;
  Object.defineProperty(nextRight, "innerHTML", { get: () => "<span>2.3s</span><svg/>" });
  const nextDur = makeEl("next-dur", "SPAN");
  nextDur.textContent = "2.3s";
  nextRight._qs[".tl-cap-dur"] = nextDur;
  nextHead._qs[".tl-cap-right"] = nextRight;
  nextCap._qs[":scope > .tl-cap-head"] = nextHead;
  nextCap._qs[".tl-cap-head"] = nextHead;

  const ok = T.patchCapsuleInPlace(curCap, nextCap);
  assert.equal(ok, true, "patchCapsuleInPlace returns true for matching structure");
  assert.equal(rightInnerHtmlWrites, 0, "patchCapsuleInPlace MUST update .tl-cap-dur text in place without rewriting .tl-cap-right.innerHTML");
  assert.equal(curDur.textContent, "2.3s", "patchCapsuleInPlace updates live duration text");
  assert.equal(curHead.getAttribute("title"), "展开工具详情", "patchCapsuleInPlace syncs head title");
}

{
  // patchTlRailInPlace: updating running step duration/whisper MUST NOT clobber summary.innerHTML
  function makeStepRow(durText, whisperText) {
    const row = makeEl("row", "DIV"); row._strictQs = true;
    row.dataset.stepId = "s1";
    row.outerHTML = '<div data-step-id="s1">' + durText + "|" + whisperText + "</div>";
    row.nextElementSibling = null;
    const det = makeEl("det", "DETAILS"); det._strictQs = true;
    const sum = makeEl("sum", "SUMMARY"); sum._strictQs = true;
    const node = makeEl("node", "SPAN"); node.innerHTML = '<span class="tl-node-live"></span>';
    const line = makeEl("line", "DIV"); line._strictQs = true;
    const verb = makeEl("verb", "SPAN"); verb.textContent = "读取";
    const target = makeEl("target", "SPAN"); target.textContent = "doc.md";
    const dur = makeEl("dur", "SPAN"); dur.textContent = durText;
    const whisper = makeEl("whisper", "DIV"); whisper.textContent = whisperText;
    line._qs[".tl-verb"] = verb;
    line._qs[".tl-target"] = target;
    line._qs[".tl-dur"] = dur;
    sum._qs[".tl-node"] = node;
    sum._qs[".tl-line"] = line;
    sum._qs[".tl-whisper"] = whisper;
    det._qs["summary.tl-step-sum"] = sum;
    row._qs["details.tl-step-det"] = det;
    return { row, det, sum, dur, whisper };
  }
  const curRail = makeEl("cur-rail", "DIV"); curRail._strictQs = true;
  curRail.insertBefore = (n) => n;
  const cur = makeStepRow("1.2s", "reading line 10");
  let sumInnerHtmlWrites = 0;
  Object.defineProperty(cur.sum, "innerHTML", {
    get: () => '<span class="tl-dur">1.2s</span>',
    set: () => { sumInnerHtmlWrites++; },
  });
  curRail.children = [cur.row];
  curRail.firstElementChild = cur.row;

  const nextRail = makeEl("next-rail", "DIV"); nextRail._strictQs = true;
  const next = makeStepRow("2.4s", "reading line 42");
  Object.defineProperty(next.sum, "innerHTML", { get: () => '<span class="tl-dur">2.4s</span>' });
  nextRail.children = [next.row];

  const patched = T.patchTlRailInPlace(curRail, nextRail);
  assert.equal(patched, true, "patchTlRailInPlace succeeds for matching step");
  assert.equal(sumInnerHtmlWrites, 0, "patchTlRailInPlace MUST NOT destroy summary.tl-step-sum.innerHTML on live tick");
  assert.equal(cur.dur.textContent, "2.4s", "patchTlRailInPlace updates .tl-dur text in place");
  assert.equal(cur.whisper.textContent, "reading line 42", "patchTlRailInPlace updates .tl-whisper text in place");
}

// ─── 2c. Multi-segment active turn MUST NOT clobber manual toggle on earlier done segment ───
{
  const segHost = makeEl("seg-host", "DIV");
  const st = T.ensureTlState(segHost);
  const turns = [
    {
      id: "turn-multi",
      status: "active",
      segments: [
        { kind: "steps", segKey: "turn-multi:seg0", status: "done", steps: [{ step_id: "a1", status: "done" }] },
        { kind: "steps", segKey: "turn-multi:seg1", status: "active", steps: [{ step_id: "a2", status: "running" }] },
      ],
    },
  ];
  // First sync: seg0 is already done, seg1 is active
  T.syncTlTurnTransitions(turns, st);
  assert.equal(st.activeTurnIds.has("turn-multi:seg0"), false, "earlier done segment is not marked active");
  assert.equal(st.activeTurnIds.has("turn-multi:seg1"), true, "live segment is marked active");
  // User manually opens earlier done segment seg0 (without pinning seg1)
  st.openTurnIds.add("turn-multi:seg0");
  // Next SSE tick while turn-multi is still active
  T.syncTlTurnTransitions(turns, st);
  assert.equal(st.openTurnIds.has("turn-multi:seg0"), true, "subsequent ticks MUST NOT auto-collapse user-opened earlier done segment");
}

// ─── 2d. Quiet scrollbars: user-intent gating for .is-scrolling ───
{
  runTimers(2000);
  const viewer = makeEl("viewer", "DIV");
  viewer.scrollHeight = 2000;
  viewer.clientHeight = 700;

  // 1) Programmatic / streaming scroll without prior user input MUST NOT reveal scrollbar
  docObj.dispatch("scroll", { target: viewer });
  assert.equal(viewer.classList.contains("is-scrolling"), false, "unprompted/streaming scroll MUST NOT add .is-scrolling");

  // 2) Wheel + scroll within markProgrammaticScroll window MUST NOT reveal scrollbar
  docObj.dispatch("wheel", { target: viewer });
  T.markProgrammaticScroll(200);
  docObj.dispatch("scroll", { target: viewer });
  assert.equal(viewer.classList.contains("is-scrolling"), false, "programmatic scroll guard suppresses .is-scrolling");

  // 3) Real user wheel + scroll after guard expires reveals .is-scrolling, then clears after 240ms idle
  runTimers(300);
  docObj.dispatch("wheel", { target: viewer });
  docObj.dispatch("scroll", { target: viewer });
  assert.equal(viewer.classList.contains("is-scrolling"), true, "real user wheel scroll adds .is-scrolling");
  runTimers(260);
  assert.equal(viewer.classList.contains("is-scrolling"), false, ".is-scrolling clears back to silent transparent after 240ms idle");
}

console.log("OK: worker capsule clicks (running/done/SSE-reset/in-place-patch) and quiet user-intent scrollbars passed");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker capsule click & quiet scrollbar test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
