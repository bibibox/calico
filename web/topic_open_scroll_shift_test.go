package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTopicOpenScrollShiftZeroRegression verifies that clicking a topic label
// in the main conversation on desktop (1440px narrow-main side-by-side layout)
// keeps the clicked message at 0px vertical shift across:
//   - Frame 0 of desktop drawer open (when has-drawer-col-cap shrinks column width)
//   - Settled open + offscreen row unparking (no double-subtract on shrink)
//   - Frame 0 & settled close (reusing clicked message pin and restoring sticky-bottom)
//   - User scrolling main chat while drawer is open (clears stale pin)
//   - In-place DOM patching preserving .is-layout-parked on parked rows
//   - CSS keeping real quote bar margin independent of .active state
func TestTopicOpenScrollShiftZeroRegression(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const threadSrc = fs.readFileSync(process.argv[3], "utf8");

// 1. CSS regression check: quote-bar margin must not depend on :not(.active)
for (const [label, src] of [["web/app.css", cssSrc]]) {
  assert.ok(
    src.includes("#v-calico .re:where(:not(.is-topic-bar):not(.is-excerpt):not(.is-ext-quote)) {\n  margin: 0 0 4px;\n}"),
    label + ": real quote bar margin stays 4px regardless of .active state"
  );
  assert.ok(
    src.includes("#v-calico .re:where(:not(.is-topic-bar):not(.is-excerpt):not(.is-ext-quote):not(.active)) {\n  border-left-color:"),
    label + ": :not(.active) only guards border-left-color, not margin"
  );
}

// 2. Runtime geometry VM simulation (1440x900 desktop side-by-side drawer)
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _set: set,
    add(...xs) { for (const x of xs) if (x) set.add(x); sync(); },
    remove(...xs) { for (const x of xs) set.delete(x); sync(); },
    toggle(x, force) {
      const on = force === undefined ? !set.has(x) : !!force;
      if (on) set.add(x); else set.delete(x);
      sync();
      return on;
    },
    contains(x) { return set.has(x); },
    _replaceFromString(s) {
      set.clear();
      for (const tok of String(s || "").trim().split(/\s+/)) if (tok) set.add(tok);
      el._className = [...set].join(" ");
    },
  };
}

function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const styleProps = new Map();
  const qsCache = new Map();
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, inert: false, isConnected: true,
    _className: "", textContent: "", value: "", innerHTML: "",
    dataset: {}, children: [], parentElement: null, parentNode: null,
    _scrollTop: 0, clientHeight: 734, clientWidth: 1140, offsetWidth: 1140, offsetHeight: 0,
    style: {
      transform: "", opacity: "", width: "", height: "", willChange: "", transformOrigin: "",
      containIntrinsicBlockSize: "",
      setProperty(k, v) { styleProps.set(k, String(v)); },
      removeProperty(k) { styleProps.delete(k); },
      getPropertyValue(k) { return styleProps.get(k) || ""; },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) {
      if (!listeners.has(t)) listeners.set(t, []);
      listeners.get(t).push(fn);
    },
    removeEventListener(t, fn) {
      const arr = listeners.get(t);
      if (!arr) return;
      const idx = arr.indexOf(fn);
      if (idx >= 0) arr.splice(idx, 1);
    },
    dispatchEvent(ev) {
      const arr = [...(listeners.get(ev.type) || [])];
      for (const fn of arr) fn(ev);
    },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
    prepend(...ns) { for (const n of ns.reverse()) if (n && typeof n === "object") el.children.unshift(n); },
    insertBefore(c, ref) {
      c.parentElement = el;
      c.parentNode = el;
      const idx = ref ? el.children.indexOf(ref) : -1;
      if (idx >= 0) el.children.splice(idx, 0, c);
      else el.children.push(c);
      return c;
    },
    remove() { if (el.parentElement) el.parentElement.removeChild(el); },
    replaceWith() {},
    appendChild(c) {
      c.parentElement = el;
      c.parentNode = el;
      el.children.push(c);
      return c;
    },
    removeChild(c) {
      const i = el.children.indexOf(c);
      if (i >= 0) el.children.splice(i, 1);
      c.parentElement = null;
      c.parentNode = null;
      return c;
    },
    contains(other) {
      let cur = other;
      while (cur) {
        if (cur === el) return true;
        cur = cur.parentElement;
      }
      return false;
    },
    closest() { return null; },
    matches() { return false; },
    querySelector(s) { if (!qsCache.has(s)) qsCache.set(s, makeEl("", "DIV")); return qsCache.get(s); },
    querySelectorAll() { return []; },
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; },
    focus() {}, blur() {}, scrollTo(arg) { if (arg && typeof arg.top === "number") el.scrollTop = arg.top; },
    scrollIntoView() {},
  };
  el.classList = makeClassList(el);
  Object.defineProperty(el, "className", {
    get() { return el._className; },
    set(v) { el.classList._replaceFromString(v); },
  });
  Object.defineProperty(el, "scrollTop", {
    get() { return el._scrollTop; },
    set(v) {
      const maxTop = Math.max(0, (el.scrollHeight || 0) - (el.clientHeight || 0));
      el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    },
  });
  return el;
}

const byId = new Map();
const getEl = (id) => {
  if (!byId.has(id)) byId.set(id, makeEl(id));
  return byId.get(id);
};

// Wire key DOM containers: #app, #v-calico, scroller (.viewer.chatbg), #super-thread, #thread-drawer
const appEl = getEl("app");
const colEl = getEl("v-calico");
const sideEl = makeEl("side", "ASIDE");
sideEl.offsetWidth = 300;
const scroller = makeEl("super-scroller", "DIV");
scroller.clientHeight = 734;
const superThread = getEl("super-thread");
scroller.appendChild(superThread);
colEl.appendChild(scroller);
appEl.appendChild(colEl);

const tdDrawer = getEl("thread-drawer");
tdDrawer.hidden = true;
const tdBody = getEl("td-body");
tdBody.clientHeight = 700;
const tdList = getEl("td-list");
tdBody.appendChild(tdList);
tdDrawer.appendChild(tdBody);

// Dynamic geometry: rows grow from 210px to 260px when main column is narrowed
// (either via #v-calico.has-drawer-col-cap during open glide, or #app.has-thread without opening).
const ROW_COUNT = 34;
const ROW_GAP = 28;
const TOP_PAD = 32;
const SCROLLER_TOP = 56;
const isNarrowedMain = () => (
  colEl.classList.contains("has-drawer-col-cap")
  || (appEl.classList.contains("has-thread") && !appEl.classList.contains("is-drawer-opening"))
);
function rowHeight(row) {
  if (row.classList.contains("is-layout-parked")) {
    const parked = parseFloat(row.style.containIntrinsicBlockSize) || 210;
    // Simulate CSS padding-top on parked .say rows (intrinsic size adds padding on top)
    return parked + 20;
  }
  return isNarrowedMain() ? 260 : 210;
}
function computeScrollHeight() {
  let h = TOP_PAD;
  for (let i = 0; i < superThread.children.length; i++) {
    h += rowHeight(superThread.children[i]);
    if (i < superThread.children.length - 1) h += ROW_GAP;
  }
  return h + 30;
}
function clampScrollTop() {
  const maxTop = Math.max(0, computeScrollHeight() - scroller.clientHeight);
  if (scroller._scrollTop > maxTop) scroller._scrollTop = maxTop;
}
Object.defineProperty(scroller, "scrollHeight", {
  get() {
    clampScrollTop();
    return computeScrollHeight();
  },
});
Object.defineProperty(scroller, "clientWidth", {
  get() { return (appEl.classList.contains("has-thread") && !appEl.classList.contains("is-drawer-opening")) ? 650 : 1140; },
});
Object.defineProperty(scroller, "offsetWidth", { get() { return scroller.clientWidth; } });
scroller.getBoundingClientRect = () => ({ top: SCROLLER_TOP, bottom: SCROLLER_TOP + scroller.clientHeight, left: 300, right: 300 + scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });

const rowById = new Map();
const msgById = new Map();
const btnById = new Map();
const entries = [];
const alphaIds = [];
const betaIds = [];
for (let i = 1; i <= ROW_COUNT; i++) {
  const id = "e" + i;
  const isAlpha = i % 2 === 0;
  const topic = isAlpha ? "Topic Alpha" : "Topic Beta";
  const rootId = isAlpha ? "e2" : "e1";
  if (isAlpha) alphaIds.push(id); else betaIds.push(id);
  entries.push({
    id,
    role: "calico",
    topic,
    text: "Message " + i + " body text for wrapping",
    at: "2026-12-18T10:00:00Z",
    ...(id !== rootId ? { re: { entry: rootId, who: "Calico", text: "Root" } } : null),
  });
  const row = makeEl("row-" + id, "DIV");
  row.classList.add("say");
  row.dataset.threadRoot = rootId;
  const msg = makeEl("msg-" + id, "DIV");
  msg.classList.add("msg", "assistant");
  msg.dataset.id = id;
  const btn = makeEl("btn-" + id, "BUTTON");
  btn.classList.add("re", "is-topic-bar");
  btn.dataset.openThread = rootId;
  btn.dataset.focusMsg = id;
  msg.appendChild(btn);
  row.appendChild(msg);
  Object.defineProperty(row, "offsetHeight", { get() { return rowHeight(row); } });
  const docTopOf = () => {
    let y = TOP_PAD;
    for (const ch of superThread.children) {
      if (ch === row) return y;
      y += rowHeight(ch) + ROW_GAP;
    }
    return y;
  };
  const rectFn = () => {
    clampScrollTop();
    const h = rowHeight(row);
    const top = SCROLLER_TOP + docTopOf() - scroller._scrollTop;
    return { top, bottom: top + h, left: 320, right: 920, width: 600, height: h };
  };
  row.getBoundingClientRect = rectFn;
  msg.getBoundingClientRect = rectFn;
  btn.getBoundingClientRect = rectFn;
  row.querySelector = (s) => (s.includes(".msg") ? msg : null);
  msg.closest = (s) => (s.includes(".say") ? row : null);
  btn.closest = (s) => {
    if (s.includes("[data-open-thread]")) return btn;
    if (s.includes("#super-thread")) return row;
    if (s.includes(".say")) return row;
    return null;
  };
  superThread.appendChild(row);
  rowById.set(id, row);
  msgById.set(id, msg);
  btnById.set(id, btn);
}

superThread.querySelector = (sel) => {
  const m = /data-id="([^"]+)"/.exec(String(sel || ""));
  if (m) return msgById.get(m[1]) || null;
  return null;
};
superThread.querySelectorAll = (sel) => {
  const s = String(sel || "");
  if (s.includes(".msg[data-id]")) return [...msgById.values()];
  if (s.includes(".is-layout-parked")) return superThread.children.filter((r) => r.classList.contains("is-layout-parked"));
  return [];
};
superThread.getBoundingClientRect = () => ({ top: SCROLLER_TOP - scroller._scrollTop, bottom: SCROLLER_TOP + computeScrollHeight() - scroller._scrollTop, left: 300, right: 300 + scroller.clientWidth, width: scroller.clientWidth, height: computeScrollHeight() });

let rafQueue = [];
let rafSeq = 1;
let idleQueue = [];
let nowMs = 1000;
const docListeners = new Map();
const ctx = {
  console,
  setTimeout: (fn) => { idleQueue.push(fn); return idleQueue.length; },
  clearTimeout() {},
  setInterval: () => 1,
  clearInterval() {},
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((x) => x.id !== id); },
  requestIdleCallback: (fn) => { idleQueue.push(fn); return idleQueue.length; },
  cancelIdleCallback() {},
  queueMicrotask, Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, RegExp, Error, Number, String, Array, Object,
  CSS: { escape: (s) => String(s), supports: () => true },
  performance: { now: () => nowMs },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 1, visualViewport: null,
  location: { href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "#/calico", protocol: "http:", host: "127.0.0.1" },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { _m: new Map(), getItem(k) { return this._m.has(k) ? this._m.get(k) : null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  sessionStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1281px") || q.includes("min-width: 1280px") || q.includes("min-width: 1px"),
    addEventListener() {},
    removeEventListener() {},
  }),
  getComputedStyle: () => ({ getPropertyValue() { return ""; } }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({}), text: async () => "{}" }),
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  EventSource: class { close() {} addEventListener() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} },
  HTMLElement: class {},
  Element: class {},
  Node: { ELEMENT_NODE: 1 },
  document: {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", activeElement: null,
    getElementById: (id) => getEl(id),
    querySelector: (sel) => {
      const s = String(sel || "");
      if (s === ".side") return sideEl;
      if (s === "#v-calico .viewer.chatbg") return scroller;
      if (s.startsWith("#") && !s.includes(" ")) return getEl(s.slice(1));
      return getEl(s);
    },
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", String(tag).toUpperCase()),
    createDocumentFragment: () => makeEl("", "FRAG"),
    addEventListener(t, fn) {
      if (!docListeners.has(t)) docListeners.set(t, []);
      docListeners.get(t).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of (docListeners.get(ev.type) || [])) fn(ev);
    },
  },
};
ctx.window = ctx;
ctx.self = ctx;
ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__T = {",
  "    setView: (v) => { view = v; },",
  "    setSup: (s) => { sup = s; },",
  "    setUnreadAnchorApplied: (v) => { unreadAnchorApplied = !!v; },",
  "    openThreadDrawer,",
  "    closeThreadDrawer,",
  "    unparkSuperRowBatch,",
  "    parkOffscreenSuperRows,",
  "    promoteCalicoNodeInPlace,",
  "    promoteUserNodeInPlace,",
  "    promoteEventInPlace,",
  "    ScrollController,",
  "    getThreadMainPin: () => _threadMainPin,",
  "  };",
  "})();",
].join("\n");
assert.ok(appSrc.includes(marker), "boot marker exists");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
vm.runInContext(threadSrc, ctx, { filename: "app-thread.js" });

const T = ctx.__T;
T.setView("calico");
T.setSup({
  router: { alive: true, status: "idle" },
  entries,
  topics: [
    { root_id: "e1", latest_id: betaIds[betaIds.length - 1], entry_ids: betaIds, count: betaIds.length, topic: "Topic Beta" },
    { root_id: "e2", latest_id: alphaIds[alphaIds.length - 1], entry_ids: alphaIds, count: alphaIds.length, topic: "Topic Alpha" },
  ],
  workers: [], pending: [], pinned: [],
});

function drainAllMotion() {
  for (let step = 0; step < 30; step++) {
    nowMs += 40;
    const q = rafQueue.splice(0);
    for (const item of q) item.fn(nowMs);
    const iq = idleQueue.splice(0);
    for (const fn of iq) fn({ didTimeout: true, timeRemaining: () => 50 });
  }
}

// Scenario A: Mid-scroll, click actual .re[data-open-thread] on e18 (lower-middle of viewport, NOT top-of-viewport e16!)
T.setUnreadAnchorApplied(true);
scroller.scrollTop = 3600;
T.ScrollController.setBottomStick(false);
T.ScrollController.rememberReadingPosition(scroller);
const shBeforeA = scroller.scrollHeight;
const e18Before = msgById.get("e18").getBoundingClientRect().top;
const stBeforeA = scroller.scrollTop;
ctx.document.dispatchEvent({ type: "click", target: btnById.get("e18"), preventDefault() {} });
assert.equal(appEl.classList.contains("has-thread"), true, "Scenario A: click opens thread drawer");
assert.equal(colEl.classList.contains("has-drawer-col-cap"), true, "Scenario A: narrow desktop applies column cap on frame 0");
assert.ok(scroller.scrollHeight > shBeforeA + 500, "Scenario A: narrowed column actually increases scrollHeight");
// Frame 0 MUST already anchor e18 to 0px (no single-frame jump!)
const e18Frame0 = msgById.get("e18").getBoundingClientRect().top;
assert.equal(Math.abs(e18Frame0 - e18Before), 0, "Scenario A frame 0: clicked e18 stays at 0px shift (got " + (e18Frame0 - e18Before) + ")");
drainAllMotion();
assert.equal(colEl.classList.contains("has-drawer-col-cap"), false, "Scenario A settled open: column cap cleared");
const e18AfterOpen = msgById.get("e18").getBoundingClientRect().top;
assert.equal(Math.abs(e18AfterOpen - e18Before), 0, "Scenario A settled open: clicked e18 stays at 0px shift (got " + (e18AfterOpen - e18Before) + ")");
assert.equal(superThread.children.filter((r) => r.classList.contains("is-layout-parked")).length, 0, "Scenario A: all parked rows unparked");

// Close drawer: Frame 0 and settled MUST stay 0px and return to original scrollTop
T.closeThreadDrawer({ dismissAll: true });
assert.equal(appEl.classList.contains("has-thread"), false, "Scenario A: close removes has-thread");
const e18CloseFrame0 = msgById.get("e18").getBoundingClientRect().top;
assert.equal(Math.abs(e18CloseFrame0 - e18Before), 0, "Scenario A close frame 0: e18 stays at 0px shift (got " + (e18CloseFrame0 - e18Before) + ")");
drainAllMotion();
const e18AfterClose = msgById.get("e18").getBoundingClientRect().top;
assert.equal(Math.abs(e18AfterClose - e18Before), 0, "Scenario A settled close: e18 stays at 0px shift (got " + (e18AfterClose - e18Before) + ")");
assert.equal(scroller.scrollTop, stBeforeA, "Scenario A settled close: scrollTop returns exactly to pre-open value");

// Scenario B: Sticky-bottom, click visible topic tag on e32 -> 0px shift on open & close, restores sticky-bottom on close
scroller.scrollTop = scroller.scrollHeight;
T.ScrollController.setBottomStick(true);
const stBeforeB = scroller.scrollTop;
const e32Before = msgById.get("e32").getBoundingClientRect().top;
ctx.document.dispatchEvent({ type: "click", target: btnById.get("e32"), preventDefault() {} });
assert.equal(appEl.classList.contains("has-thread"), true, "Scenario B: click opens thread drawer");
assert.equal(Math.abs(msgById.get("e32").getBoundingClientRect().top - e32Before), 0, "Scenario B frame 0: sticky-bottom clicked e32 stays at 0px");
assert.equal(T.ScrollController.stickBottom, false, "Scenario B: bottomStick released while pinned on narrowed main column");
drainAllMotion();
assert.equal(Math.abs(msgById.get("e32").getBoundingClientRect().top - e32Before), 0, "Scenario B settled open: clicked e32 stays at 0px");
T.closeThreadDrawer({ dismissAll: true });
assert.equal(Math.abs(msgById.get("e32").getBoundingClientRect().top - e32Before), 0, "Scenario B close frame 0: e32 stays at 0px");
drainAllMotion();
assert.equal(Math.abs(msgById.get("e32").getBoundingClientRect().top - e32Before), 0, "Scenario B settled close: e32 stays at 0px");
assert.equal(scroller.scrollTop, stBeforeB, "Scenario B settled close: scrollTop returns exactly to bottom");
assert.equal(T.ScrollController.stickBottom, true, "Scenario B settled close: stickBottom restored when back at bottom");

// Scenario C: User scroll while drawer open clears _threadMainPin
scroller.scrollTop = 3600;
T.openThreadDrawer("e2", "e18", "e18", { mainAnchorId: "e18" });
drainAllMotion();
assert.ok(T.getThreadMainPin() && T.getThreadMainPin().entryId === "e18", "Scenario C: pin active before user scroll");
nowMs += 500;
scroller.scrollTop = 2000;
scroller.dispatchEvent(new ctx.Event("scroll"));
assert.equal(T.getThreadMainPin(), null, "Scenario C: user scroll in main chat clears _threadMainPin");
T.closeThreadDrawer({ immediate: true });

// Scenario D: unparkSuperRowBatch at bottom when scrollHeight shrinks must NOT double-subtract scrollTop
scroller.scrollTop = scroller.scrollHeight;
T.parkOffscreenSuperRows(scroller);
const parkedRows = superThread.children.filter((r) => r.classList.contains("is-layout-parked"));
assert.ok(parkedRows.length > 0, "Scenario D: parked rows present");
const e33BeforeUnpark = msgById.get("e33").getBoundingClientRect().top;
T.unparkSuperRowBatch(scroller, parkedRows);
const e33AfterUnpark = msgById.get("e33").getBoundingClientRect().top;
assert.equal(Math.abs(e33AfterUnpark - e33BeforeUnpark), 0, "Scenario D: unparkSuperRowBatch at bottom keeps visible row at 0px (no double-subtract)");

// Scenario E: promoteCalicoNodeInPlace / promoteUserNodeInPlace / promoteEventInPlace preserve .is-layout-parked
const parkedSay = rowById.get("e1");
parkedSay.classList.add("is-layout-parked");
T.promoteCalicoNodeInPlace(parkedSay, { key: "e1", sig: "s2", entryId: "e1", cont: false, sameTopic: false, topicSwitch: false, hasQuote: false, pinned: false, claps: 0, downvoted: false });
assert.equal(parkedSay.classList.contains("is-layout-parked"), true, "Scenario E: promoteCalicoNodeInPlace preserves is-layout-parked");

const parkedMine = makeEl("mine-1", "DIV");
parkedMine.classList.add("mine", "is-layout-parked");
const mineMsg = makeEl("mine-msg-1", "DIV");
mineMsg.classList.add("msg", "user");
parkedMine.appendChild(mineMsg);
parkedMine.querySelector = (s) => (s.includes(".msg.user") ? mineMsg : null);
T.promoteUserNodeInPlace(parkedMine, { key: "m1", sig: "s2", entryId: "m1", pinned: false });
assert.equal(parkedMine.classList.contains("is-layout-parked"), true, "Scenario E: promoteUserNodeInPlace preserves is-layout-parked");

const parkedEv = makeEl("ev-1", "DIV");
parkedEv.classList.add("event", "is-layout-parked");
const evDot = makeEl("ev-dot", "SPAN");
evDot.classList.add("dot");
parkedEv.appendChild(evDot);
parkedEv.querySelector = (s) => (s.includes(".dot") ? evDot : null);
T.promoteEventInPlace(parkedEv, { key: "ev1", sig: "s2", tagName: "div", cls: "event", tone: "done" });
assert.equal(parkedEv.classList.contains("is-layout-parked"), true, "Scenario E: promoteEventInPlace preserves is-layout-parked");

console.log("ALL_TOPIC_OPEN_SCROLL_SHIFT_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("topic open scroll shift test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
