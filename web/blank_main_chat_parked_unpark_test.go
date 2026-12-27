package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBlankMainChatParkedUnparkContracts verifies the root-cause fix preventing
// main-chat blank screens caused by stranded .is-layout-parked rows across
// loadOlder, programmatic jumps/smooth scrolls, upward wheel recovery, layout
// glide timer collisions, view parking, and topic filter switches.
func TestBlankMainChatParkedUnparkContracts(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ── 1. Static parity contracts ──
for (const [label, js] of [["web/app.js", appSrc]]) {
  assert.ok(js.includes("let _inUnparkSuperRows = false;"), label + ": defines _inUnparkSuperRows re-entrancy guard");
  assert.ok(js.includes("unparkNearViewportRows(sc);"), label + ": programmatic scroll & scrollSmooth unpark viewport rows");
  assert.equal(js.includes("if (ev?.type === \"wheel\" ? (ev.deltaY > 0) : (calicoScrollDir >= 0))"), false, label + ": removes one-way scroll direction gate that trapped parked rows");
  assert.ok(js.includes("if (added && scroller && !calicoScrolling && !calicoTouchActive) scheduleScrollParkedUnpark(scroller);"), label + ": commitOlderBatch schedules idle unpark when scrolling already settled");
  assert.ok(js.includes("flushParkedSuperRows(true);"), label + ": view parking & topic transitions flush parked rows without scroll jump");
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
    clientWidth: 1140, clientHeight: 780, offsetWidth: 1140, offsetHeight: 220,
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
    prepend(...xs) { for (let i = xs.length - 1; i >= 0; i--) if (xs[i] && typeof xs[i] === "object") this.insertBefore(xs[i], this.children[0] || null); },
    remove() { if (this.parentNode && this.parentNode.removeChild) this.parentNode.removeChild(this); },
    removeChild(ch) {
      const idx = this.children.indexOf(ch);
      if (idx >= 0) { this.children.splice(idx, 1); ch.parentElement = null; ch.parentNode = null; ch.isConnected = false; }
      return ch;
    },
    insertBefore(ch, ref) {
      if (!ref) return this.appendChild(ch);
      const idx = this.children.indexOf(ref);
      if (idx < 0) return this.appendChild(ch);
      ch.parentElement = this; ch.parentNode = this; ch.isConnected = true;
      this.children.splice(idx, 0, ch);
      return ch;
    },
    replaceChild(nw, old) {
      const idx = this.children.indexOf(old);
      if (idx < 0) return old;
      nw.parentElement = this; nw.parentNode = this; nw.isConnected = true;
      old.parentElement = null; old.parentNode = null; old.isConnected = false;
      this.children[idx] = nw;
      return old;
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
    replaceWith() {}, replaceChildren(...ns) { this.children = []; for (const n of ns) if (n && typeof n === "object") this.appendChild(n); },
    animate() { return { onfinish: null, oncancel: null, cancel() {}, effect: { getComputedTiming: () => ({ progress: 0.5 }) } }; },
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
scroller.clientHeight = 780;
scroller.clientWidth = 1140;
const superThread = getEl("super-thread", "DIV");
superThread.classList.add("thread");
const superWorking = getEl("super-working", "DIV");
superWorking.hidden = true;
scroller.appendChild(superThread);
scroller.appendChild(superWorking);
colEl.appendChild(scroller);
appEl.appendChild(colEl);

const ROW_COUNT = 48;
const ROW_H = 320;
const ROW_GAP = 28;
const TOP_PAD = 32;
const SCROLLER_TOP = 60;
const rows = [];

function computeScrollHeight() {
  let h = TOP_PAD;
  for (let i = 0; i < superThread.children.length; i++) {
    const ch = superThread.children[i];
    h += ch.classList.contains("is-layout-parked") ? (parseFloat(ch.style.containIntrinsicBlockSize) || ROW_H) : ROW_H;
    if (i < superThread.children.length - 1) h += ROW_GAP;
  }
  return h + 30;
}
Object.defineProperty(scroller, "scrollHeight", { get: computeScrollHeight });
scroller.getBoundingClientRect = () => ({ top: SCROLLER_TOP, bottom: SCROLLER_TOP + scroller.clientHeight, left: 0, right: 1140, width: 1140, height: scroller.clientHeight });
scroller.scrollTo = ({ top, behavior }) => {
  scroller.scrollTop = Math.max(0, Math.min(Math.max(0, computeScrollHeight() - scroller.clientHeight), top));
  scroller.dispatchEvent({ type: "scroll" });
  if (behavior === "smooth") {
    ctx.setTimeout(() => scroller.dispatchEvent({ type: "scrollend" }), 32);
  }
};

for (let i = 1; i <= ROW_COUNT; i++) {
  const row = makeEl("row-" + i, "DIV");
  row.classList.add("say");
  row.offsetHeight = ROW_H;
  const msg = makeEl("msg-" + i, "DIV");
  msg.classList.add("msg", "assistant");
  msg.dataset.id = "e" + i;
  row.appendChild(msg);
  const rectFn = () => {
    const idx = superThread.children.indexOf(row);
    const top = SCROLLER_TOP + TOP_PAD + idx * (ROW_H + ROW_GAP) - scroller.scrollTop;
    return { top, bottom: top + ROW_H, left: 40, right: 820, width: 780, height: ROW_H };
  };
  row.getBoundingClientRect = rectFn;
  msg.getBoundingClientRect = rectFn;
  row.querySelector = (s) => (s.includes(".msg") ? msg : null);
  msg.closest = (s) => (s.includes(".say") ? row : null);
  superThread.appendChild(row);
  rows.push(row);
}

let mockNow = 1000;
let nextTimerId = 1;
const timers = new Map();
let nextIdleId = 1;
const idleQueue = new Map();
function stepTimers(ms = 600) {
  const end = mockNow + ms;
  while (mockNow < end) {
    mockNow += 16;
    for (const [id, t] of [...timers.entries()]) {
      if (t.at <= mockNow) { timers.delete(id); t.fn(); }
    }
    for (const [id, fn] of [...idleQueue.entries()]) {
      idleQueue.delete(id);
      fn({ didTimeout: true, timeRemaining: () => 50 });
    }
  }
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
  CSS: { escape: (s) => String(s), supports: (p, v) => p === "content-visibility" || p === "contain-intrinsic-block-size" },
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
  "    setCalicoScrolling: (v) => { calicoScrolling = !!v; },",
  "    setCalicoScrollDir: (d) => { calicoScrollDir = d; },",
  "    setGliding: (on) => { _drawerGlideState = on ? { targetW: 480 } : null; },",
  "    parkOffscreenSuperRows: (sc, o) => parkOffscreenSuperRows(sc, o),",
  "    unparkNearViewportRows: (sc) => unparkNearViewportRows(sc),",
  "    scheduleUnparkSuperRows: (sc) => scheduleUnparkSuperRows(sc),",
  "    scheduleScrollParkedUnpark: (sc) => scheduleScrollParkedUnpark(sc),",
  "    flushParkedSuperRows: (o) => flushParkedSuperRows(o),",
  "    setCalicoParked: (p) => setCalicoParked(p),",
  "    markProgrammaticScroll: (ms) => markProgrammaticScroll(ms),",
  "    getParkedCount: () => _parkedSuperRows.length,",
  "    hasUnparkTimer: () => !!_parkedSuperTimer,",
  "    ScrollController,",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

const T = ctx.__T;
T.setView("calico");

function inViewportRows() {
  const sr = scroller.getBoundingClientRect();
  return rows.filter((r) => {
    const b = r.getBoundingClientRect();
    return b.bottom > sr.top && b.top < sr.bottom;
  });
}
function parkedInViewport() {
  return inViewportRows().filter((r) => r.classList.contains("is-layout-parked"));
}
function totalParkedDom() {
  return rows.filter((r) => r.classList.contains("is-layout-parked")).length;
}

(async () => {
  // ── Case A: loadOlder-style parking at top -> programmatic smooth jump to bottom (#super-jump) ──
  scroller.scrollTop = 0;
  T.setCalicoScrolling(false);
  assert.equal(T.parkOffscreenSuperRows(scroller, { belowOnly: true, keepDuringScroll: true }), true, "parks below-viewport rows");
  assert.ok(totalParkedDom() >= 20, "bottom rows are parked");
  assert.equal(rows[rows.length - 1].classList.contains("is-layout-parked"), true, "newest bottom row starts parked");

  // Jump straight to bottom via ScrollController.scrollSmooth (simulates #super-jump with keepProgrammatic)
  const bottomTop = computeScrollHeight() - scroller.clientHeight;
  const seq = T.ScrollController.prepareForJump();
  const smoothP = T.ScrollController.scrollSmooth(scroller, bottomTop, {
    seq, markMs: 260, isCanceled: () => false, keepProgrammatic: true,
  });
  stepTimers(64);
  await smoothP;
  assert.equal(parkedInViewport().length, 0, "scrollSmooth to bottom immediately unparks every visible bottom row");
  assert.equal(rows[rows.length - 1].classList.contains("is-layout-parked"), false, "last bottom row is visible");
  assert.ok(T.hasUnparkTimer() || T.getParkedCount() === 0, "remaining offscreen rows have an active idle unpark timer");
  stepTimers(800);
  assert.equal(totalParkedDom(), 0, "idle unpark drains all remaining parked rows");

  // ── Case B: restoreGeometry({ atBottom: true }) when already at bottom (<= 0.5px drift) ──
  scroller.scrollTop = 0;
  T.parkOffscreenSuperRows(scroller, { belowOnly: true, keepDuringScroll: true });
  scroller.scrollTop = computeScrollHeight() - scroller.clientHeight;
  T.markProgrammaticScroll(200);
  T.ScrollController.restoreGeometry(scroller, { atBottom: true });
  assert.equal(parkedInViewport().length, 0, "restoreGeometry({ atBottom: true }) unparks viewport even when scrollTop delta <= 0.5px");
  T.flushParkedSuperRows({ skipScrollAdjust: true });

  // ── Case C: Bidirectional scroll/wheel recovery when _parkedScrollKeep is true (e.g., Peers modal parked above) ──
  scroller.scrollTop = computeScrollHeight() - scroller.clientHeight;
  assert.equal(T.parkOffscreenSuperRows(scroller, { keepDuringScroll: true }), true, "parks above-viewport rows with keepDuringScroll");
  assert.equal(rows[0].classList.contains("is-layout-parked"), true, "top row starts parked");
  scroller.scrollTop = 0;
  T.setCalicoScrollDir(-1);
  scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
  assert.equal(parkedInViewport().length, 0, "upward wheel immediately unparks rows above viewport under _parkedScrollKeep");
  T.flushParkedSuperRows({ skipScrollAdjust: true });

  // ── Case D: scheduleUnparkSuperRows survives isLayoutGliding() collision instead of dying forever ──
  scroller.scrollTop = 0;
  T.parkOffscreenSuperRows(scroller, { belowOnly: true, keepDuringScroll: true });
  T.setGliding(true);
  T.scheduleUnparkSuperRows(scroller);
  stepTimers(64);
  assert.ok(totalParkedDom() > 0, "rows stay parked while glide is active");
  assert.equal(T.hasUnparkTimer(), true, "backoff timer remains armed during glide");
  T.setGliding(false);
  stepTimers(1000);
  assert.equal(totalParkedDom(), 0, "unpark loop automatically resumes after glide ends and drains all rows");

  // ── Case E: setCalicoParked(true) flushes parked rows & parkOffscreenSuperRows refuses while #v-calico.is-parked ──
  scroller.scrollTop = 0;
  T.parkOffscreenSuperRows(scroller, { belowOnly: true, keepDuringScroll: true });
  assert.ok(totalParkedDom() > 0, "rows parked before leaving calico view");
  const stBeforePark = scroller.scrollTop;
  T.setCalicoParked(true);
  assert.equal(totalParkedDom(), 0, "setCalicoParked(true) clears all .is-layout-parked rows");
  assert.equal(scroller.scrollTop, stBeforePark, "skipScrollAdjust preserves scrollTop when parking #v-calico");
  assert.equal(T.parkOffscreenSuperRows(scroller, { belowOnly: true }), false, "refuses to park while #v-calico.is-parked");
  T.setCalicoParked(false);

  // ── Case F: Stray .is-layout-parked rows outside _parkedSuperRows are swept by flushParkedSuperRows ──
  rows[rows.length - 1].classList.add("is-layout-parked");
  rows[rows.length - 1].style.containIntrinsicBlockSize = "320px";
  assert.equal(T.getParkedCount(), 0, "stray row is untracked in _parkedSuperRows");
  T.flushParkedSuperRows({ skipScrollAdjust: true });
  assert.equal(rows[rows.length - 1].classList.contains("is-layout-parked"), false, "flushParkedSuperRows sweeps stray .is-layout-parked rows");
  assert.equal(rows[rows.length - 1].style.containIntrinsicBlockSize, "", "clears stray containIntrinsicBlockSize");

  console.log("ALL_PARKED_UNPARK_CONTRACTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("blank main chat parked/unpark contract failed: %v\n%s", err, string(out))
	}
}
