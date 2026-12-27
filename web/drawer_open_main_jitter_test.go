package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDrawerOpenMainJitterContracts verifies the root-cause fix eliminating
// post-drawer-open vertical jitter in the main conversation:
//   - fractional contain-intrinsic-block-size preservation in parkOffscreenSuperRows
//   - single atomic unpark of above-viewport parked rows after width-changing glides
//     while keeping below-viewport and theme-switch rows draining incrementally (<= 6)
//   - ScrollController.writeTop / snapToBottom compensation + readingPosition refresh
//     so programmatic scroll tracking and ResizeObserver never fight unpark batches
//   - anchorEntryId forwarding from openWorkerFromLink -> openWorkerDrawer -> captureDesktopDrawerMetrics
func TestDrawerOpenMainJitterContracts(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	workerJSPath := filepath.Join(tmpDir, "app-worker.js")
	if err := os.WriteFile(workerJSPath, AppWorkerJS(), 0o600); err != nil {
		t.Fatalf("write app-worker.js: %v", err)
	}

	script := `
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const workerSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ── 1. Static parity contracts ──
for (const [label, js] of [["web/app.js", appSrc]]) {
  assert.ok(js.includes("let _parkedAboveSettled = false;"), label + ": tracks atomic above-viewport unpark settlement");
  assert.ok(js.includes("if (r && r.top < sr.bottom) above.push(el);"), label + ": partitions above/intersecting rows atomically");
  assert.ok(js.includes("_parkedSuperRows.splice(0, 6)"), label + ": preserves bounded incremental drain for below-viewport & theme rows");
  assert.ok(js.includes("ScrollController.writeTop(sc, want, { markMs: 120 })"), label + ": compensates unpark scroll delta via ScrollController.writeTop");
  assert.ok(js.includes("ScrollController.rememberReadingPosition(sc);"), label + ": refreshes readingPosition after unpark scroll write");
  assert.ok(js.includes("withCalicoStreamScrollAnchor(superThread, applyAll)"), label + ": anchors justified gallery relayouts inside #super-thread");
  assert.ok(js.includes("anchorEntryId = inSuper ?"), label + ": forwards clicked #super-thread entry anchor to openWorkerDrawer");
}
for (const [label, js] of [["web/app-worker.js", workerSrc]]) {
  assert.ok(js.includes("anchorEntryId: opts.anchorEntryId || \"\""), label + ": passes anchorEntryId into captureDesktopDrawerMetrics");
}

// ── 2. Runtime Node VM regression tests ──
function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    add(...xs) { for (const x of xs) if (x) set.add(x); sync(); },
    remove(...xs) { for (const x of xs) set.delete(x); sync(); },
    toggle(x, force) {
      const on = force === undefined ? !set.has(x) : !!force;
      if (on) set.add(x); else set.delete(x);
      sync();
      return on;
    },
    contains(x) { return set.has(x); },
    _setFromString(s) {
      set.clear();
      for (const tok of String(s || "").trim().split(/\s+/)) if (tok) set.add(tok);
      sync();
    },
    toString() { return [...set].join(" "); },
  };
}

function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const styleProps = new Map();
  const qsCache = new Map();
  const el = {
    id, tagName: tag, nodeType: 1, hidden: false, isConnected: true,
    dataset: {}, children: [], parentElement: null, parentNode: null,
    clientWidth: 1140, clientHeight: 780, offsetWidth: 1140, offsetHeight: 105,
    _scrollTop: 0, _text: "", _className: "",
    get scrollTop() { return this._scrollTop; },
    set scrollTop(v) { this._scrollTop = Math.max(0, Number(v) || 0); },
    get textContent() { return this._text; },
    set textContent(v) { this._text = String(v ?? ""); },
    get innerHTML() { return this._html || ""; },
    set innerHTML(v) { this._html = String(v ?? ""); },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    style: {
      containIntrinsicBlockSize: "",
      setProperty(k, v) { styleProps.set(k, String(v)); },
      getPropertyValue(k) { return styleProps.get(k) || ""; },
      removeProperty(k) { styleProps.delete(k); },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    appendChild(ch) {
      if (!ch) return ch;
      if (ch.parentNode && ch.parentNode.removeChild) ch.parentNode.removeChild(ch);
      ch.parentElement = this; ch.parentNode = this; ch.isConnected = true;
      this.children.push(ch);
      return ch;
    },
    append(...xs) { for (const x of xs) if (x && typeof x === "object") this.appendChild(x); },
    remove() { if (this.parentNode && this.parentNode.removeChild) this.parentNode.removeChild(this); },
    removeChild(ch) {
      const idx = this.children.indexOf(ch);
      if (idx >= 0) { this.children.splice(idx, 1); ch.parentElement = null; ch.parentNode = null; ch.isConnected = false; }
      return ch;
    },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) {
      const arr = listeners.get(t);
      if (!arr) return;
      const idx = arr.indexOf(fn);
      if (idx >= 0) arr.splice(idx, 1);
    },
    dispatchEvent(ev) {
      const e = { target: this, currentTarget: this, defaultPrevented: false, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(e.type) || [])]) fn(e);
      return e;
    },
    querySelector(s) {
      if (s && s.startsWith("#") && !s.includes(" ")) return getEl(s.slice(1));
      if (!qsCache.has(s)) qsCache.set(s, makeEl("", "DIV"));
      return qsCache.get(s);
    },
    querySelectorAll() { return []; },
    closest() { return null; },
    matches() { return false; },
    scrollTo(arg) { if (arg && typeof arg.top === "number") this.scrollTop = arg.top; },
    scrollIntoView() {},
    contains(o) {
      if (!o) return false;
      for (let p = o; p; p = p.parentNode) if (p === this) return true;
      return false;
    },
    getBoundingClientRect() { return { top: 0, bottom: this.clientHeight, left: 0, right: this.clientWidth, width: this.clientWidth, height: this.clientHeight }; },
    focus() {}, blur() {},
  };
  el.classList = makeClassList(el);
  return el;
}

const byId = new Map();
function getEl(id, tag = "DIV") {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
}

const appEl = getEl("app");
const colEl = getEl("v-calico", "SECTION");
const scroller = makeEl("super-scroller", "DIV");
scroller.classList.add("viewer", "chatbg");
scroller.clientHeight = 720;
scroller.clientWidth = 1140;
const superThread = getEl("super-thread", "DIV");
superThread.classList.add("thread");
const superWorking = getEl("super-working", "DIV");
superWorking.hidden = true;
scroller.appendChild(superThread);
scroller.appendChild(superWorking);
colEl.appendChild(scroller);
appEl.appendChild(colEl);

const ROW_COUNT = 80;
const BASE_H = 105.25; // fractional 15px * 1.75 * 4 lines + 0.25px
const NARROW_EXTRA = 26.25; // +1 wrapped line when column narrows
const ROW_GAP = 28;
const TOP_PAD = 32;
const SCROLLER_TOP = 60;
let narrowed = false;

const rows = [];
const msgById = new Map();

function rowHeight(row) {
  if (row.classList.contains("is-layout-parked")) {
    return parseFloat(row.style.containIntrinsicBlockSize) || BASE_H;
  }
  return narrowed ? (BASE_H + NARROW_EXTRA) : BASE_H;
}
function computeScrollHeight() {
  let h = TOP_PAD;
  for (let i = 0; i < superThread.children.length; i++) {
    h += rowHeight(superThread.children[i]);
    if (i < superThread.children.length - 1) h += ROW_GAP;
  }
  return h + 30;
}
function docTopOf(targetRow) {
  let y = TOP_PAD;
  for (const ch of superThread.children) {
    if (ch === targetRow) return y;
    y += rowHeight(ch) + ROW_GAP;
  }
  return y;
}

let scrollWriteLog = [];
Object.defineProperty(scroller, "scrollTop", {
  get() { return this._scrollTop; },
  set(v) {
    const prev = this._scrollTop;
    const maxTop = Math.max(0, computeScrollHeight() - this.clientHeight);
    // Simulate fractional scrollTop quantization to 0.5px (Retina) or integer
    const clamped = Math.max(0, Math.min(maxTop, Number(v) || 0));
    this._scrollTop = clamped;
    scrollWriteLog.push({ prev, raw: v, next: clamped });
  },
});
Object.defineProperty(scroller, "scrollHeight", { get: computeScrollHeight });
scroller.getBoundingClientRect = () => ({ top: SCROLLER_TOP, bottom: SCROLLER_TOP + scroller.clientHeight, left: 0, right: 1140, width: 1140, height: scroller.clientHeight });

for (let i = 1; i <= ROW_COUNT; i++) {
  const id = "m" + i;
  const row = makeEl("row-" + id, "DIV");
  row.classList.add("say");
  Object.defineProperty(row, "offsetHeight", { get() { return Math.round(rowHeight(row)); } });
  const msg = makeEl("msg-" + id, "DIV");
  msg.classList.add("msg", "assistant");
  msg.dataset.id = id;
  const para = makeEl("p-" + id, "P");
  msg.appendChild(para);
  row.appendChild(msg);

  const rowRect = () => {
    const h = rowHeight(row);
    const top = SCROLLER_TOP + docTopOf(row) - scroller._scrollTop;
    return { top, bottom: top + h, left: 40, right: 820, width: 780, height: h };
  };
  const paraRect = () => {
    const rr = rowRect();
    return { top: rr.top + 12, bottom: rr.bottom - 12, left: rr.left, right: rr.right, width: rr.width, height: Math.max(10, rr.height - 24) };
  };
  row.getBoundingClientRect = rowRect;
  msg.getBoundingClientRect = rowRect;
  para.getBoundingClientRect = paraRect;
  row.querySelector = (s) => (s.includes(".msg") ? msg : null);
  msg.closest = (s) => (s.includes(".say") ? row : (s.includes(".msg[data-id]") ? msg : (s.includes("#super-thread") ? superThread : null)));
  superThread.appendChild(row);
  rows.push(row);
  msgById.set(id, msg);
}
superThread.querySelector = (sel) => {
  const m = /data-id="([^"]+)"/.exec(String(sel || ""));
  return m ? (msgById.get(m[1]) || null) : null;
};
superThread.querySelectorAll = (sel) => (String(sel || "").includes(".msg[data-id]") ? [...msgById.values()] : []);
superThread.getBoundingClientRect = () => ({ top: SCROLLER_TOP - scroller._scrollTop, bottom: SCROLLER_TOP + computeScrollHeight() - scroller._scrollTop, left: 0, right: 1140, width: 1140, height: computeScrollHeight() });

let mockNow = 1000;
let nextTimerId = 1;
const timers = new Map();
let nextIdleId = 1;
const idleQueue = new Map();

function runOneIdleTick() {
  mockNow += 16;
  for (const [id, t] of [...timers.entries()]) {
    if (t.at <= mockNow) { timers.delete(id); t.fn(); }
  }
  const entries = [...idleQueue.entries()];
  if (!entries.length) return false;
  const [id, fn] = entries[0];
  idleQueue.delete(id);
  fn({ didTimeout: true, timeRemaining: () => 50 });
  return true;
}

const doc = {
  documentElement: makeEl("html", "HTML"), body: makeEl("body", "BODY"), head: makeEl("head", "HEAD"),
  hidden: false, visibilityState: "visible", activeElement: null,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (sel === "#v-calico .viewer.chatbg" || sel === "#v-calico > .viewer") return scroller;
    if (sel && sel.startsWith("#") && !sel.includes(" ")) return getEl(sel.slice(1));
    return getEl(sel);
  },
  querySelectorAll: () => [],
  createElement: (tag) => makeEl("", String(tag).toUpperCase()),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
  createDocumentFragment: () => makeEl("", "FRAG"),
  addEventListener() {}, removeEventListener() {},
};

const store = new Map();
const ctx = {
  console,
  setTimeout: (fn, delay = 0) => { const id = nextTimerId++; timers.set(id, { at: mockNow + Math.max(0, Number(delay) || 0), fn }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => ctx.setTimeout(() => fn(mockNow), 16),
  cancelAnimationFrame: (id) => ctx.clearTimeout(id),
  requestIdleCallback: (fn) => { const id = nextIdleId++; idleQueue.set(id, fn); return id; },
  cancelIdleCallback: (id) => { idleQueue.delete(id); },
  queueMicrotask, Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, RegExp, Error, Number, String, Array, Object,
  CSS: { escape: (s) => String(s), supports: (p) => p === "content-visibility" || p === "contain-intrinsic-block-size" },
  performance: { now: () => mockNow },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2, visualViewport: null,
  location: { href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "", hash: "#/calico", protocol: "http:", host: "127.0.0.1" },
  navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0" },
  history: { replaceState() {}, pushState() {} },
  localStorage: { getItem: (k) => (store.has(k) ? store.get(k) : null), setItem: (k, v) => { store.set(k, String(v)); }, removeItem: (k) => { store.delete(k); } },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  EventSource: class { close() {} addEventListener() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: { prototype: {} }, HTMLElement: class {}, Element: class {}, Node: { ELEMENT_NODE: 1 },
  document: doc,
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker found");
const expose = [
  "  globalThis.__T = {",
  "    setView: (v) => { view = v; },",
  "    parkOffscreenSuperRows: (sc, o) => parkOffscreenSuperRows(sc, o),",
  "    scheduleUnparkSuperRows: (sc, o) => scheduleUnparkSuperRows(sc, o),",
  "    flushParkedSuperRows: (o) => flushParkedSuperRows(o),",
  "    captureDesktopDrawerMetrics: (sc, o) => captureDesktopDrawerMetrics(sc, o),",
  "    applyCalicoAnchor: (sc, snap) => applyCalicoAnchor(sc, snap),",
  "    themeSwitchPark: () => _themeSwitchParkFn && _themeSwitchParkFn(),",
  "    themeSwitchUnpark: (sc) => _themeSwitchUnparkFn && _themeSwitchUnparkFn(sc),",
  "    getParkedCount: () => _parkedSuperRows.length,",
  "    getProgExpect: () => calicoProgScrollExpect,",
  "    ScrollController,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

const T = ctx.__T;
T.setView("calico");

function countAboveParked() {
  const sr = scroller.getBoundingClientRect();
  return rows.filter((r) => r.classList.contains("is-layout-parked") && r.getBoundingClientRect().top < sr.bottom).length;
}
function countBelowParked() {
  const sr = scroller.getBoundingClientRect();
  return rows.filter((r) => r.classList.contains("is-layout-parked") && r.getBoundingClientRect().top >= sr.bottom).length;
}

// ── Case 1: Mid-thread drawer open with fractional 105.25px / +26.25px wrapping rows ──
narrowed = false;
scroller._scrollTop = docTopOf(rows[39]) - 24;
T.ScrollController.setBottomStick(false);
T.ScrollController.rememberReadingPosition(scroller);

assert.equal(T.parkOffscreenSuperRows(scroller), true, "parks offscreen rows");
assert.equal(rows[0].style.containIntrinsicBlockSize, "105.25px", "preserves fractional subpixel intrinsic height instead of integer rounding");
const aboveBefore = countAboveParked();
const belowBefore = countBelowParked();
assert.ok(aboveBefore >= 20, "has >= 20 parked rows above viewport");
assert.ok(belowBefore >= 20, "has >= 20 parked rows below viewport");

// Column narrows when worker drawer opens; visible anchor is m40 with blockOffset.
narrowed = true;
const anchorMsg = msgById.get("m40");
const anchorPara = anchorMsg.children[0];
T.ScrollController.readingPosition = {
  atBottom: false,
  anchorId: "m40",
  anchorOffset: anchorMsg.getBoundingClientRect().top - SCROLLER_TOP,
  blockOffset: anchorPara.getBoundingClientRect().top - SCROLLER_TOP,
  blockPath: [0],
  blockTag: "P",
  scrollTop: scroller.scrollTop,
};
const yBeforeUnpark = anchorMsg.getBoundingClientRect().top;
scrollWriteLog = [];

T.scheduleUnparkSuperRows(scroller);
// Tick 1: ALL above-viewport rows must unpark in a SINGLE atomic pass!
assert.equal(runOneIdleTick(), true, "first idle tick runs");
assert.equal(countAboveParked(), 0, "all above-viewport parked rows unpark atomically on tick 1");
assert.equal(countBelowParked(), belowBefore, "below-viewport rows remain parked for incremental drain");
assert.equal(Math.abs(anchorMsg.getBoundingClientRect().top - yBeforeUnpark), 0, "zero vertical drift after atomic above-viewport unpark");
assert.equal(scrollWriteLog.length, 1, "exactly 1 scrollTop compensation write for all above-viewport rows");
assert.ok(T.getProgExpect() !== null, "ScrollController.writeTop updated calicoProgScrollExpect");
assert.equal(T.ScrollController.consumeProgrammatic(scroller), true, "programmatic scroll check accepts unpark compensation without triggering false user scroll");

// Simulate ResizeObserver firing right after atomic unpark: readingPosition must match settled layout (0 extra writes!).
const writesBeforeRO = scrollWriteLog.length;
T.applyCalicoAnchor(scroller, T.ScrollController.readingPosition);
assert.equal(scrollWriteLog.length, writesBeforeRO, "subsequent ResizeObserver applyCalicoAnchor performs 0 extra scroll writes (no tug-of-war)");

// Subsequent ticks drain strictly below-viewport rows <= 6 at a time with ZERO scroll writes and ZERO drift.
let belowTicks = 0;
while (T.getParkedCount() > 0 && belowTicks < 40) {
  const prevBelow = countBelowParked();
  assert.equal(runOneIdleTick(), true);
  belowTicks++;
  const nextBelow = countBelowParked();
  assert.ok(prevBelow - nextBelow <= 6, "below-viewport idle drain remains capped at <= 6 rows per tick");
  assert.equal(Math.abs(anchorMsg.getBoundingClientRect().top - yBeforeUnpark), 0, "0.0px drift during below-viewport drain");
}
assert.equal(T.getParkedCount(), 0, "all below-viewport rows eventually unparked");
assert.ok(belowTicks >= 3, "below-viewport rows drained incrementally across multiple idle ticks");
assert.equal(scrollWriteLog.length, 1, "0 extra scrollTop writes across entire below-viewport drain");

// ── Case 2: At-bottom drawer open stays pinned to bottom in 1 atomic pass ──
narrowed = false;
scroller._scrollTop = computeScrollHeight() - scroller.clientHeight;
T.ScrollController.setBottomStick(true);
T.ScrollController.readingPosition = { atBottom: true, scrollTop: scroller.scrollTop };
assert.equal(T.parkOffscreenSuperRows(scroller), true, "parks above rows when at bottom");
assert.ok(countAboveParked() >= 50, "most rows above viewport are parked at bottom");
narrowed = true;
scrollWriteLog = [];
T.scheduleUnparkSuperRows(scroller);
assert.equal(runOneIdleTick(), true);
assert.equal(T.getParkedCount(), 0, "all above-viewport rows unpark atomically at bottom");
assert.equal(scrollWriteLog.length, 1, "single snapToBottom write at bottom");
assert.equal(Math.abs(scroller.scrollTop - (computeScrollHeight() - scroller.clientHeight)), 0, "remains pinned exactly at bottom");
assert.equal(T.ScrollController.readingPosition.atBottom, true, "keeps readingPosition.atBottom = true");

// ── Case 3: Theme-switch unpark still drains incrementally (<= 6 per tick) ──
narrowed = false;
scroller._scrollTop = docTopOf(rows[39]) - 24;
T.ScrollController.setBottomStick(false);
const themeSc = T.themeSwitchPark();
assert.equal(themeSc, scroller, "themeSwitchPark parks offscreen rows");
const parkedThemeStart = T.getParkedCount();
assert.ok(parkedThemeStart >= 20, "theme switch parked >= 20 rows");
T.themeSwitchUnpark(themeSc);
// Advance past 400ms delay
mockNow += 420;
assert.equal(runOneIdleTick(), true, "first theme unpark idle tick");
const afterFirstThemeTick = T.getParkedCount();
assert.ok(parkedThemeStart - afterFirstThemeTick <= 6, "theme-switch unpark stays bounded at <= 6 rows per idle tick");
T.flushParkedSuperRows({ skipScrollAdjust: true });

// ── Case 4: captureDesktopDrawerMetrics pins anchorEntryId when scrolled up, keeps atBottom when at bottom ──
scroller._scrollTop = docTopOf(rows[39]) - 24;
T.ScrollController.setBottomStick(false);
const midMetrics = T.captureDesktopDrawerMetrics(scroller, { anchorEntryId: "m42" });
assert.equal(midMetrics.lockSnap.anchorId, "m42", "scrolled-up drawer open anchors to clicked entry m42");
assert.equal(midMetrics.lockSnap.pinScreen, true, "clicked entry anchor preserves pinScreen");

scroller._scrollTop = computeScrollHeight() - scroller.clientHeight;
T.ScrollController.setBottomStick(true);
const botMetrics = T.captureDesktopDrawerMetrics(scroller, { anchorEntryId: "m79" });
assert.equal(botMetrics.lockSnap.atBottom, true, "at-bottom drawer open preserves atBottom stickiness");

console.log("ALL_DRAWER_OPEN_MAIN_JITTER_TESTS_OK");
`

	if out, err := runNodeScript(t, "", script, appJSPath, workerJSPath); err != nil {
		t.Fatalf("drawer open main jitter test failed: %v\n%s", err, string(out))
	}
}
