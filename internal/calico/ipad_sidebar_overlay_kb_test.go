package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebIPadSidebarOverlayAndKeyboardIsolation(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebInlinedAppJS(rootDir);

// ─── 1. Static HTML / CSS Contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  assert.ok(src.includes('id="side-scrim"') && src.includes('class="side-scrim"'), name + " must declare #side-scrim");
  assert.ok(src.includes('class="side-full" id="side-full"'), name + " must declare #side-full");
  assert.ok(src.includes('id="side-expand-btn"') && src.includes('aria-controls="side-full"'), name + " #side-expand-btn must reference #side-full");
}

{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    /@property\s+--kb-inset\s*\{[\s\S]*?inherits:\s*false;[\s\S]*?initial-value:\s*0px;/.test(src)
      && /@property\s+--kb-top\s*\{[\s\S]*?inherits:\s*false;[\s\S]*?initial-value:\s*0px;/.test(src)
      && /@property\s+--side-full-h\s*\{[\s\S]*?inherits:\s*false;[\s\S]*?initial-value:\s*100%;/.test(src),
    name + " must register non-inheriting @property --kb-inset, --kb-top, and --side-full-h",
  );
  assert.ok(
    src.includes("@media (max-width: 760px) and (pointer: coarse)")
      && src.includes("transform: translate3d(0, var(--vtop, 0px), 0);"),
    name + " must scope .app translate3d(--vtop) strictly to phones <=760px",
  );
  assert.ok(
    !src.includes("@media (min-width: 761px) and (pointer: coarse) { .app { position: fixed; inset: 0; } }"),
    name + " must NOT pin .app with position: fixed; inset: 0 on >760px (prevents WebKit tile discard flash)",
  );
  assert.ok(
    src.includes("html { overflow: hidden; overflow: clip; overscroll-behavior: none; }"),
    name + " must lock html against document scrolling via overflow: clip",
  );
  assert.ok(
    !src.includes(".app { position: relative; height: var(--side-full-h"),
    name + " must NEVER size #app to --side-full-h (causes iPadOS focus-scroll & blank screen)",
  );
  assert.ok(
    src.includes("@media (min-width: 761px) {\n  .app { position: relative; height: 100%; grid-template-rows: minmax(0, 100%); overflow: hidden; overflow: clip; }\n  .app > .side { height: var(--side-full-h, 100%); align-self: start; }")
      && src.includes("padding-bottom: var(--kb-inset, 0px);")
      && src.includes("bottom: var(--kb-inset, 0px);"),
    name + " must keep #app at height: 100% with minmax(0, 100%) row & overflow: clip, bind ONLY .side to --side-full-h, and apply --kb-inset to .main/#v-calico/.side-drawer/.notepane",
  );
  const drawerMediaIdx = src.indexOf("@media (max-width: 1280px), (hover: none), (pointer: coarse) {");
  assert.ok(
    drawerMediaIdx > 0 && !src.slice(drawerMediaIdx, drawerMediaIdx + 640).includes("height: var(--side-full-h"),
    name + " overlay fixed .side-drawer must track layout viewport (bottom: 0) rather than --side-full-h so composers never hide behind keyboard",
  );
  assert.ok(
    src.includes("width: min(620px, 72vw);"),
    name + " landscape iPad overlay drawer must grant comfortable reading width min(620px, 72vw)",
  );
  assert.ok(
    src.includes(".app.side-collapsed.is-side-closing,\n  .app.is-side-closing { --side-w: var(--side-anim-w, 300px); }")
      && src.includes(".app.is-side-closing > .main { overflow: visible; }")
      && src.includes("@media (min-width: 1001px) {\n  .app:is(.is-side-opening, .is-side-closing) #v-calico .viewer.chatbg,"),
    name + " sidebar collapse must stage --side-w on .app.is-side-closing and pre-promote #v-calico GPU layers from 1001px+",
  );
  const notesMediaIdx = src.lastIndexOf("@media (max-width: 1279px), (hover: none), (pointer: coarse) {");
  assert.ok(
    notesMediaIdx > 0 && !src.slice(notesMediaIdx, notesMediaIdx + 900).includes("height: var(--side-full-h"),
    name + " <1280px/touch fixed .notepane must track layout viewport (bottom: 0) rather than --side-full-h",
  );
  assert.ok(
    notesMediaIdx > 0
      && src.slice(notesMediaIdx, notesMediaIdx + 1000).includes("width: min(460px, 92vw);")
      && src.slice(notesMediaIdx, notesMediaIdx + 1000).includes("#v-calico.has-notes:not(.is-parked)"),
    name + " tablet/iPad overlay .notepane must use unified min(460px, 92vw) width and lift #v-calico so .notes-scrim covers full viewport including sidebar (#t21025)",
  );
  assert.ok(
    !src.includes(".app.is-side-closing #v-calico #crew { display: none; }"),
    name + " must never hide #crew during .app.is-side-closing glide (#t21041)",
  );
  // Active #v-calico uses contain: layout style (no strict paint tile discard on iPadOS keyboard resize), while parked keeps contain: strict
  const vColIdx = src.indexOf("#v-calico {");
  assert.ok(vColIdx > 0 && src.slice(vColIdx, vColIdx + 240).includes("contain: layout style;"), name + " active #v-calico must use contain: layout style to prevent WebKit keyboard white flash");
  const vParkedIdx = src.indexOf("#v-calico.is-parked {");
  assert.ok(vParkedIdx > 0 && src.slice(vParkedIdx, vParkedIdx + 120).includes("contain: strict;"), name + " parked #v-calico.is-parked must keep contain: strict");
  // Overlay sidebar media query strictly scoped to tablet portrait (761-1000px); iPad landscape (>1000px touch) stays docked!
  assert.ok(
    src.includes("@media (min-width: 761px) and (max-width: 1000px) {"),
    name + " must scope overlay sidebar media query to tablet portrait (761-1000px)",
  );
  assert.ok(
    !src.includes("(min-width: 761px) and (pointer: coarse),\n       (min-width: 761px) and (hover: none)"),
    name + " must NOT force overlay sidebar on >1000px touch wide screens (iPad landscape stays docked)",
  );
  // Touch 44px hit-target extensions remain intact
  assert.ok(
    src.includes("@media (pointer: coarse) {\n  .brand-toggle::after { content: \"\"; position: absolute; inset: -5px; }\n  .sr-btn::after { content: \"\"; position: absolute; inset: -5px; }\n  .sr-agent::after { content: \"\"; position: absolute; inset: -5px; }\n}"),
    name + " must preserve pointer: coarse 44px hit-target extensions",
  );
  assert.ok(
    src.includes(".app.side-overlay-open > .side .side-full")
      && src.includes("transform: translate3d(0, 0, 0);")
      && src.includes("transform: translate3d(-100%, 0, 0);")
      && src.includes(".app.side-overlay-open > .side-scrim"),
    name + " must animate overlay .side-full via pure GPU translate3d and .side-scrim opacity",
  );
  // No backdrop-filter on .side-scrim or .side-full (performance red line)
  const scrimIdx = src.indexOf(".side-scrim {");
  assert.ok(scrimIdx > 0 && !src.slice(scrimIdx, scrimIdx + 360).includes("backdrop-filter"), name + " .side-scrim must never use backdrop-filter");
  const overlayIdx = src.indexOf(".app > .side .side-full {");
  assert.ok(overlayIdx > 0 && !src.slice(overlayIdx, overlayIdx + 700).includes("backdrop-filter"), name + " overlay .side-full must never use backdrop-filter");
  assert.ok(src.slice(overlayIdx, overlayIdx + 320).includes("height: var(--side-full-h, 100%);"), name + " portrait overlay .side-full must pin height to --side-full-h");
  // <=760px only hides .side-rail (not <=1000px, so iPad portrait 761-1000px keeps 54px rail)
  assert.ok(!/@media\s*\(max-width:\s*1000px\)\s*\{\s*\.side-rail\s*\{\s*display:\s*none/.test(src), name + " must NOT hide .side-rail on 761-1000px tablet portrait");
  // Prevent iPadOS WebKit compositing/hit-test/scroll-tree freeze on .side-full / .side-scroll
  assert.ok(
    src.includes(".side-full { display: flex; flex-direction: column; flex: 1; min-height: 0; min-width: 0; contain: layout style; }")
      && !src.slice(overlayIdx, overlayIdx + 700).includes("contain: layout style paint;"),
    name + " .side-full must use contain: layout style (NO paint containment around .side-scroll on iPadOS WebKit)",
  );
  assert.ok(
    src.includes(".side-scroll { flex: 1; min-height: 0; overflow-x: hidden; overflow-y: auto; overscroll-behavior-y: contain; touch-action: pan-y;"),
    name + " .side-scroll must explicitly isolate vertical touch scroll via overflow-y: auto + overscroll-behavior-y: contain + touch-action: pan-y",
  );
  assert.ok(
    src.includes("@media (min-width: 1001px), (max-width: 760px) {\n  .side-scrim { display: none !important; pointer-events: none !important; }\n}"),
    name + " .side-scrim must be hard-disabled outside 761-1000px",
  );
  assert.ok(
    src.includes("@media (min-width: 1281px) and (hover: hover) and (pointer: fine) {\n  .app { grid-template-columns: var(--side-w) minmax(0, 1fr) 0px; }\n  .drawer-scrim, .file-scrim, .thread-scrim, .worker-scrim { display: none !important; pointer-events: none !important; }"),
    name + " wide fine-pointer desktop >=1281px must hard-disable drawer scrims",
  );
}

const quotaCssSrc = fs.readFileSync(path.join(rootDir, "web", "quota.css"), "utf8");
{
  const name = "web/quota.css", src = quotaCssSrc;
  assert.ok(
    /@media\s*\(min-width:\s*761px\)\s*\{\s*\.quota-scrim\s*\{\s*display:\s*none\s*!important;\s*pointer-events:\s*none\s*!important;\s*\}\s*\}/.test(src),
    name + " must hard-disable .quota-scrim on tablet/desktop >=761px",
  );
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes('matchMedia("(max-width: 1000px)").matches && !matchMedia("(max-width: 760px)").matches')
      && src.includes('typeof innerWidth === "number" && innerWidth > 760 && innerWidth <= 1000'),
    name + " must strictly scope isOverlaySidebarViewport to 761-1000px via CSS matchMedia with innerWidth fallback",
  );
  assert.ok(src.includes("const sideOverlayMQLs = [];"), name + " must retain MediaQueryList references against WebKit GC");
  assert.ok(src.includes("function ensureDockedSidebarInteractive("), name + " must define ensureDockedSidebarInteractive self-healing guard");
  assert.ok(src.includes("function syncDrawerScrimsForViewport("), name + " must define syncDrawerScrimsForViewport");
  assert.ok(src.includes("function setSideOverlayOpen("), name + " must define setSideOverlayOpen");
  assert.ok(src.includes("function applyWideKeyboardInsets("), name + " must define applyWideKeyboardInsets");
  assert.ok(src.includes("function applyWideBaseHeight("), name + " must define applyWideBaseHeight");
  assert.ok(
    src.includes('for (const sel of [".side", "#side-full"])'),
    name + " applyWideBaseHeight must ONLY lock .side and #side-full (NEVER #app or drawers)",
  );
  assert.ok(src.includes("function hasWideRootVHOverlayOpen("), name + " must define hasWideRootVHOverlayOpen");
  assert.ok(src.includes('addEventListener("orientationchange", scheduleOrientationReconcile)'), name + " must wire multi-tick orientationchange reconcile handler");
  assert.ok(src.includes('addEventListener("pageshow"'), name + " must reconcile sidebar state on pageshow resume");
  assert.ok(!src.includes('if (innerWidth <= 1000) {\n      e.preventDefault();'), name + " [data-toggle-side] must NOT block 761-1000px tablet portrait toggle");
}

// ─── 2. Runtime VM Verification: Landscape Docked, Portrait Overlay, Real iPadOS Keyboard, Rotation Anchor, Desktop ───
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
let reflowReads = [];
let trackReflow = false;
let postWriteScrollYReads = 0;
let inWritePhaseSpy = false;
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _height = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 4000, clientHeight: 700, scrollWidth: 800, clientWidth: 1140,
    offsetParent: {}, isConnected: true, children: [], dataset: {},
    _styleWrites: 0, _heightWrites: 0, _focusCount: 0,
    classList: makeClassList(),
    get offsetWidth() { if (trackReflow) reflowReads.push("offsetWidth#" + id); return id === ".side" ? 300 : 1140; },
    get offsetHeight() { if (trackReflow) reflowReads.push("offsetHeight#" + id); return 60; },
    style: {
      transform: "", opacity: "", transition: "", width: "",
      get height() { return _height; },
      set height(v) { el._heightWrites++; _height = String(v); },
      setProperty(k, v) { el._styleWrites++; if (k === "--kb-inset" || k === "--kb-top") inWritePhaseSpy = true; styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { el._styleWrites++; styles.delete(k); },
    },
    _qs: {},
    _qsa: {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { return el._qs[sel] || getEl(sel); },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() { el._focusCount++; doc.activeElement = el; },
    blur() { if (doc.activeElement === el) doc.activeElement = null; },
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; },
    getBoundingClientRect() { return { top: 0, left: 0, right: 300, bottom: 700, width: 300, height: 700 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

for (const sel of [
  "#app", ".side", "#side-full", "#side-rail", "#side-scrim", "#side-toggle-btn", "#side-expand-btn",
  ".main", "#v-calico", "#super-thread", "#super-composer", "#super-input", "#crew",
  "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim",
  "#notes-pane", "#super-search", "#quota-popover", "#wd-more-menu",
]) {
  getEl(sel);
}
getEl(".side")._qs[".side-full"] = getEl("#side-full");
getEl(".side")._qs[".side-rail"] = getEl("#side-rail");
getEl("#file-view").hidden = true;
getEl("#file-scrim").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#super-search").hidden = true;
getEl("#super-input").tagName = "TEXTAREA";
getEl("#super-input").matches = (s) => /textarea|input/.test(s);

// Wire scroller for #v-calico (used by ResizeObserver & rotation anchor verification)
const colScroller = getEl("#super-thread").parentElement;
colScroller.id = "calico-scroller";
colScroller.clientWidth = 894;
colScroller.clientHeight = 720;
colScroller.scrollHeight = 4000;
colScroller.scrollTop = 3280; // at bottom (4000 - 3280 - 720 = 0)
colScroller.getBoundingClientRect = () => ({ top: 60, left: 300, right: 300 + colScroller.clientWidth, bottom: 60 + colScroller.clientHeight, width: colScroller.clientWidth, height: colScroller.clientHeight });
getEl("#v-calico")._qs[".viewer"] = colScroller;

const msg12 = makeEl("msg-12");
msg12.dataset = { id: "e12" };
let msg12DocTop = 1800; // position inside scroll content
msg12.getBoundingClientRect = () => ({ top: 60 + (msg12DocTop - colScroller.scrollTop), bottom: 60 + (msg12DocTop - colScroller.scrollTop) + 80, left: 300, right: 800, width: 500, height: 80 });
getEl("#super-thread")._qsa[".msg[data-id], .event[data-id]"] = [msg12];
getEl("#super-thread")._qs['.msg[data-id="e12"], .event[data-id="e12"]'] = msg12;

let mockTouch = true;
let mockPlatform = "iPad";
let mockMaxTouchPoints = 5;
let mockReduced = false;
let _scrollY = 0;
const fakeVV = {
  width: 1194, height: 834, offsetTop: 0, scale: 1,
  _l: new Map(),
  addEventListener(t, fn) { if (!this._l.has(t)) this._l.set(t, []); this._l.get(t).push(fn); },
  dispatch(t) { for (const fn of [...(this._l.get(t) || [])]) fn({ type: t }); },
};

let rafQueue = [];
let nowMs = 1000;
const timers = new Map();
let timerSeq = 1;
const docListeners = new Map();
const winListeners = new Map();
const roCallbacks = [];
const scrollToCalls = [];
const storage = new Map();

const rootEl = makeEl("html", "HTML");
const bodyEl = makeEl("body", "BODY");
const doc = {
  documentElement: rootEl,
  body: bodyEl,
  hidden: false,
  activeElement: null,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: (sel) => (sel === ".viewer, #log, #td-body, #wd-thread, #wd-log" ? [colScroller] : []),
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener() {},
  dispatch(t, ev = {}) {
    const e = { type: t, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
    for (const fn of [...(docListeners.get(t) || [])]) fn(e);
    return e;
  },
};

let mockMediaWidthOverride = null;
const effectiveMediaW = () => (mockMediaWidthOverride !== null ? mockMediaWidthOverride : ctx.innerWidth);
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafQueue.length + 1; rafQueue.push({ id, fn, cancelled: false }); return id; },
  cancelAnimationFrame: (id) => { const r = rafQueue.find((x) => x.id === id); if (r) r.cancelled = true; },
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: {
    get platform() { return mockPlatform; },
    get userAgent() { return mockPlatform; },
    get maxTouchPoints() { return mockMaxTouchPoints; },
    clipboard: { writeText: async () => {} },
  },
  isSecureContext: true, innerWidth: 1194, innerHeight: 834,
  get scrollY() { if (inWritePhaseSpy) postWriteScrollYReads++; return _scrollY; },
  set scrollY(v) { _scrollY = v; },
  scrollTo: (x, y) => { scrollToCalls.push([x, y]); _scrollY = y; },
  visualViewport: fakeVV,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "ipad-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class {
    constructor(cb) { this.cb = cb; this.targets = []; roCallbacks.push(this); }
    observe(t) { this.targets.push(t); }
    disconnect() {}
  },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => ({
    matches:
      (q === "(max-width: 760px)" && effectiveMediaW() <= 760)
      || (q === "(max-width: 1000px)" && effectiveMediaW() <= 1000)
      || (q === "(min-width: 1281px) and (hover: hover) and (pointer: fine)" && effectiveMediaW() >= 1281 && !mockTouch)
      || (q === "(min-width: 1px)")
      || (q === "(hover: none)" && mockTouch)
      || (q === "(pointer: coarse)" && mockTouch)
      || (q === "(any-pointer: coarse)" && mockTouch)
      || (q === "(prefers-reduced-motion: reduce)" && mockReduced),
    addEventListener() {},
  }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev?.type) || [])]) fn(ev); },
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

function flushRAF(dt = 16) {
  nowMs += dt;
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const r of batch) if (!r.cancelled) r.fn(nowMs);
}
function advanceTimers(dt) {
  nowMs += dt;
  for (const [id, t] of [...timers.entries()]) {
    if (t.at <= nowMs) { timers.delete(id); t.fn(); }
  }
}
function fireResizeObserver(target, width, height) {
  for (const ro of roCallbacks) {
    if (ro.targets.includes(target)) ro.cb([{ target, contentRect: { width, height } }]);
  }
}

const marker = "  boot();\n})();";
const hook = "  globalThis.__ipadTest = { isOverlaySidebarViewport, isDesktopDrawerViewport, currentSideW, setSideOverlayOpen, syncSideOverlayMode, ensureDockedSidebarInteractive, syncDrawerScrimsForViewport, setSideCollapsed, setVH, syncCalicoResizeBaseline, reanchorCalicoOnViewportChange, showFilePane, closeFilePane, openWorkerDrawer, closeWorkerDrawer, getSideOverlayOpen: () => sideOverlayOpen, getSideCollapsed: () => sideCollapsed, setView: (v) => { view = v; }, setNotesOpen: (v) => { notesOpen = v; }, getCalicoStickBottom: () => calicoStickBottom, setCalicoStickBottom: (v) => { calicoStickBottom = !!v; } };\n})();";
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__ipadTest;
const appEl = getEl("#app");
const sideEl = getEl(".side");
const sideFull = getEl("#side-full");
const sideScrim = getEl("#side-scrim");
const sideExpandBtn = getEl("#side-expand-btn");
const sideToggleBtn = getEl("#side-toggle-btn");
const mainEl = getEl(".main");
const colEl = getEl("#v-calico");
const compEl = getEl("#super-composer");
const tdEl = getEl("#thread-drawer");
const wdEl = getEl("#worker-drawer");
const notesEl = getEl("#notes-pane");
const superInp = getEl("#super-input");

// Realistic layout geometry bound to #app height (CSS height: 100% + grid-template-rows: minmax(0, 100%)),
// .side height (var(--side-full-h, 100%)), and #v-calico / drawers --kb-top & --kb-inset.
let mockAppHOverride = null;
Object.defineProperty(appEl, "clientHeight", {
  configurable: true,
  get() { return mockAppHOverride !== null ? mockAppHOverride : ctx.innerHeight; },
  set(v) { mockAppHOverride = v; },
});
const parsePx = (v, fb) => {
  const s = String(v || "").trim();
  if (s.endsWith("px")) {
    const n = parseFloat(s);
    if (!Number.isNaN(n)) return n;
  }
  return fb;
};
sideEl.getBoundingClientRect = () => {
  const h = parsePx(sideEl.style.getPropertyValue("--side-full-h"), appEl.clientHeight);
  return { top: 0, left: 0, right: T.currentSideW(), bottom: h, width: T.currentSideW(), height: h };
};
colEl.getBoundingClientRect = () => {
  const appH = appEl.clientHeight;
  const top = parsePx(colEl.style.getPropertyValue("--kb-top"), 0);
  const bottom = Math.max(top, appH - parsePx(colEl.style.getPropertyValue("--kb-inset"), 0));
  const left = T.currentSideW();
  const w = Math.max(0, ctx.innerWidth - left);
  return { top, left, right: left + w, bottom, width: w, height: bottom - top };
};
compEl.getBoundingClientRect = () => {
  const cr = colEl.getBoundingClientRect();
  const compH = 68;
  return { top: cr.bottom - compH, left: cr.left, right: cr.right, bottom: cr.bottom, width: cr.width, height: compH };
};
const drawerInnerRect = (el) => {
  const appH = appEl.clientHeight;
  const top = parsePx(el.style.getPropertyValue("--kb-top"), 0);
  const bottom = Math.max(top, appH - parsePx(el.style.getPropertyValue("--kb-inset"), 0));
  return { top, bottom, height: bottom - top };
};
function assertViewportSafety(label, expectedSideH) {
  const appH = appEl.clientHeight;
  const visH = Math.min(fakeVV.height, appH);
  const vvTop = Math.min(fakeVV.offsetTop, Math.max(0, appH - visH));
  const vvBot = vvTop + visH;
  const colR = colEl.getBoundingClientRect();
  const compR = compEl.getBoundingClientRect();
  const sideR = sideEl.getBoundingClientRect();
  assert.equal(appEl.style.getPropertyValue("--side-full-h"), "", label + ": #app must NEVER receive --side-full-h");
  assert.equal(appEl.style.height, "", label + ": wide #app must NEVER receive inline height");
  assert.equal(sideR.top, 0, label + ": .side top must stay strictly 0");
  if (expectedSideH) {
    assert.equal(sideR.height, expectedSideH, label + ": .side height stays pinned at full baseline " + expectedSideH);
  }
  assert.ok(colR.top >= vvTop, label + ": #v-calico top (" + colR.top + ") >= vvTop (" + vvTop + ")");
  assert.ok(colR.bottom <= vvBot, label + ": #v-calico bottom (" + colR.bottom + ") <= vvBot (" + vvBot + ")");
  assert.ok(colR.height >= 300, label + ": #v-calico visible height (" + colR.height + ") >= 300px (no blank screen)");
  assert.equal(colR.height, visH, label + ": #v-calico height matches visible height " + visH);
  assert.ok(compR.top >= vvTop, label + ": #super-composer top (" + compR.top + ") >= vvTop (" + vvTop + ")");
  assert.ok(compR.bottom <= vvBot, label + ": #super-composer bottom (" + compR.bottom + ") <= vvBot (" + vvBot + ")");
  for (const [dName, dEl] of [["#thread-drawer", tdEl], ["#worker-drawer", wdEl], ["#notes-pane", notesEl]]) {
    const dr = drawerInnerRect(dEl);
    assert.ok(dr.top >= vvTop && dr.bottom <= vvBot && dr.height === visH, label + ": " + dName + " content box matches visible viewport [" + vvTop + "," + vvBot + "], got [" + dr.top + "," + dr.bottom + "]");
  }
}

// Re-sync initial baseline now that appEl.clientHeight tracks ctx.innerHeight (834)
T.setVH();

// ─── 2a) iPad Landscape (1194x834, touch): DEFAULT DOCKED EXPANDED + manual collapse/expand (#t15294) ───
assert.equal(T.isOverlaySidebarViewport(), false, "iPad landscape 1194x834 touch uses docked sidebar (NOT overlay)");
assert.equal(T.currentSideW(), 300, "iPad landscape starts expanded at docked width (300px)");
assert.equal(appEl.classList.contains("side-collapsed"), false, "iPad landscape starts expanded by default");
assert.equal(appEl.classList.contains("side-overlay-open"), false, "iPad landscape never sets side-overlay-open");
assert.equal(sideFull.inert, false, "iPad landscape docked .side-full is never inert");
assert.equal(appEl.style.getPropertyValue("--side-full-h"), "", "iPad landscape MUST NOT set --side-full-h on #app");
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "834px", ".side receives --side-full-h 834px");
assertViewportSafety("iPad landscape closed", 834);

// Manual collapse & expand on iPad landscape via [data-toggle-side]
sideToggleBtn.closest = (s) => (s === "[data-toggle-side]" ? sideToggleBtn : null);
sideExpandBtn.closest = (s) => (s === "[data-toggle-side]" ? sideExpandBtn : null);
doc.dispatch("click", { target: sideToggleBtn, button: 0 });
flushRAF(300);
assert.equal(appEl.classList.contains("side-collapsed"), true, "iPad landscape manual collapse sets .side-collapsed");
assert.equal(T.currentSideW(), 54, "collapsed iPad landscape sidebar shrinks to 54px rail");
doc.dispatch("click", { target: sideExpandBtn, button: 0 });
flushRAF(300);
assert.equal(appEl.classList.contains("side-collapsed"), false, "iPad landscape manual expand restores docked sidebar");
assert.equal(T.currentSideW(), 300, "re-expanded iPad landscape sidebar returns to 300px");

// ─── 2b) iPad Portrait (820x1180, both touch & fine pointer): 54px rail + pure-GPU overlay with 0 reflow ───
ctx.innerWidth = 820;
ctx.innerHeight = 1180;
fakeVV.width = 820;
fakeVV.height = 1180;
T.syncSideOverlayMode();
T.setVH();
assert.equal(T.isOverlaySidebarViewport(), true, "761-1000px iPad portrait enters pure-GPU overlay sidebar mode");
assert.equal(T.currentSideW(), 54, "761-1000px iPad portrait reserves permanent 54px rail");
assert.equal(appEl.classList.contains("side-overlay-open"), false, "portrait overlay starts closed");
assert.equal(sideFull.inert, true, "closed portrait overlay .side-full is inert");
assert.equal(sideFull.style.getPropertyValue("--side-full-h"), "1180px", "portrait overlay .side-full pins height to 1180px baseline");

reflowReads = [];
trackReflow = true;
doc.dispatch("click", { target: sideExpandBtn, button: 0 });
assert.equal(reflowReads.length, 0, "opening portrait overlay triggers 0 reflows: " + reflowReads.join(","));
assert.equal(appEl.classList.contains("side-overlay-open"), true, "tapping expand opens portrait overlay");
assert.equal(appEl.classList.contains("is-side-opening"), false, "overlay mode never triggers desktop glide");
assert.equal(T.currentSideW(), 54, "currentSideW stays 54px while overlay is open");
assert.equal(sideFull.inert, false);
assert.equal(sideFull.getAttribute("role"), "dialog");
assert.equal(sideFull.getAttribute("aria-modal"), "true");
assert.equal(sideExpandBtn.getAttribute("aria-expanded"), "true");

// Scrim tap dismisses cleanly with 0 reflow
sideScrim.dispatch("click");
assert.equal(reflowReads.length, 0, "closing portrait overlay via scrim triggers 0 reflows");
assert.equal(appEl.classList.contains("side-overlay-open"), false);
assert.equal(sideFull.inert, true);
assert.equal(sideFull.getAttribute("role"), null);
assert.equal(sideFull.getAttribute("aria-label"), null);

// Escape dismisses and restores focus to #side-expand-btn
doc.dispatch("click", { target: sideExpandBtn, button: 0 });
sideFull.contains = (n) => n === sideToggleBtn;
doc.activeElement = sideToggleBtn;
const escEv = doc.dispatch("keydown", { key: "Escape" });
assert.equal(escEv.defaultPrevented, true, "Escape dismisses portrait overlay");
assert.equal(T.getSideOverlayOpen(), false);
assert.equal(doc.activeElement, sideExpandBtn, "Escape restores focus to #side-expand-btn");
trackReflow = false;

// Even with Magic Keyboard fine pointer, 761-1000px stays overlay
mockTouch = false;
T.syncSideOverlayMode();
assert.equal(T.isOverlaySidebarViewport(), true, "761-1000px portrait stays overlay even with fine pointer");
doc.dispatch("click", { target: sideExpandBtn, button: 0 });
assert.equal(appEl.classList.contains("side-overlay-open"), true);
doc.dispatch("click", { target: sideToggleBtn, button: 0 });
assert.equal(appEl.classList.contains("side-overlay-open"), false);

// ─── 2c) Real iPadOS Safari/PWA Keyboard Open & Dismiss: BOTH innerHeight + vv.height shrink + staggered desync (#t15302, #t15306) ───
mockTouch = true;
mockPlatform = "iPad";
mockMaxTouchPoints = 5;
T.setNotesOpen(true);
// Portrait 820x1180 baseline
ctx.innerWidth = 820; ctx.innerHeight = 1180; fakeVV.width = 820; fakeVV.height = 1180; fakeVV.offsetTop = 0;
T.setVH();
let appHeightWritesBefore = appEl._heightWrites;
let rootWritesBefore = rootEl._styleWrites;
let sideBaseBefore = sideEl._styleWrites;
doc.activeElement = superInp;

// Staggered Frame 1: vv.height drops 1180 -> 860 BEFORE innerHeight / #app shrinks (appH still 1180)
fakeVV.height = 860;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "1180px", "portrait .side height stays locked at 1180px (.sr-foot/.side-foot pinned)");
assert.equal(appEl.style.getPropertyValue("--side-full-h"), "", "Frame 1: #app never gets --side-full-h");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "320px", "Frame 1: --kb-inset = 1180 - 860 = 320px");
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "320px");
assert.equal(wdEl.style.getPropertyValue("--kb-inset"), "320px");
assert.equal(notesEl.style.getPropertyValue("--kb-inset"), "320px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Frame 1: 0 :root --vh writes");
assertViewportSafety("Portrait staggered open F1 (appH=1180, vv=860)", 1180);

// Staggered Frame 2: iPadOS Safari ALSO shrinks window.innerHeight & #app.clientHeight 1180 -> 860!
// Because #app itself is now 860px, --kb-inset drops cleanly to 0px (0 double-shrink!) while #v-calico stays identically 860px!
ctx.innerHeight = 860;
ctx.dispatchEvent({ type: "resize" });
flushRAF();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "1180px", "Frame 2 (innerHeight=860): .side stays locked at 1180px, ZERO lift!");
assert.equal(sideFull.style.getPropertyValue("--side-full-h"), "1180px", "Frame 2: overlay .side-full stays locked at 1180px");
assert.equal(appEl.style.getPropertyValue("--side-full-h"), "", "Frame 2: #app stays unlocked at height: 100% (860px, 0 doc overflow)");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "Frame 2: --kb-inset = 860 - 860 = 0px (ZERO double-shrink)");
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(sideEl._styleWrites, sideBaseBefore, "0 redundant .side --side-full-h writes during keyboard open");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Frame 2: 0 :root --vh writes even when innerHeight shrunk!");
assert.equal(appEl._heightWrites, appHeightWritesBefore, "0 #app inline height writes");
assertViewportSafety("Portrait staggered open F2 (appH=860, vv=860)", 1180);

// Portrait Extreme: appH === 1180, vv.height === 700, offsetTop === 480 (pan without innerHeight shrink)
ctx.innerHeight = 1180; fakeVV.height = 700; fakeVV.offsetTop = 480;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "480px", "Portrait panned: --kb-top = 480px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "Portrait panned: --kb-inset = 1180 - 700 - 480 = 0px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Portrait panned: 0 :root --vh writes");
assertViewportSafety("Portrait panned extreme (appH=1180, vv=700, offsetTop=480)", 1180);

// Return to staggered open state (appH=860, vv=860, offsetTop=0) before dismiss
ctx.innerHeight = 860; fakeVV.height = 860; fakeVV.offsetTop = 0;
fakeVV.dispatch("resize");
flushRAF();

// Staggered Dismiss Frame 1: innerHeight restores 860 -> 1180 BEFORE vv.height restores
ctx.innerHeight = 1180;
ctx.dispatchEvent({ type: "resize" });
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "320px", "Dismiss Frame 1: --kb-inset absorbs 1180 - 860 = 320px until vv.height restores (no bounce)");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Dismiss Frame 1: 0 :root --vh writes");
assertViewportSafety("Portrait staggered dismiss F1 (appH=1180, vv=860)", 1180);

// Staggered Dismiss Frame 2: vv.height restores 860 -> 1180 with residual scrollY = 18
_scrollY = 18;
inWritePhaseSpy = false;
postWriteScrollYReads = 0;
fakeVV.height = 1180;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(postWriteScrollYReads, 0, "dismiss performs 0 post-write window.scrollY layout reads (0 forced reflow)");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "Dismiss Frame 2: --kb-inset resets atomically to 0px");
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(wdEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(notesEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Dismiss Frame 2: 0 :root --vh writes (0 flash)");
assert.equal(appEl._heightWrites, appHeightWritesBefore, "0 #app inline height writes on dismiss");
assert.deepEqual(scrollToCalls, [[0, 0]], "residual Safari window.scrollY resets cleanly to (0, 0)");
advanceTimers(220);
assert.equal(rootEl._styleWrites, rootWritesBefore, "post-dismiss settle timer performs 0 delayed :root --vh writes");
assertViewportSafety("Portrait dismissed (appH=1180, vv=1180)", 1180);

// ─── 2c-bis) P0 Regression Guard (#t15419): iPad Landscape 1194x834 BOTH Extreme iPadOS Keyboard Behaviors ───
ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0;
T.syncSideOverlayMode();
T.setVH();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "834px", "rotating to landscape resets --side-full-h to 834px");
assert.equal(appEl.style.getPropertyValue("--side-full-h"), "", "landscape #app never receives --side-full-h");
rootWritesBefore = rootEl._styleWrites;

// Extreme A: iPadOS shrinks innerHeight & #app.clientHeight to 460 alongside vv.height = 460 (offsetTop = 0)
_scrollY = 24;
appEl.scrollTop = 16;
ctx.innerHeight = 460; fakeVV.height = 460; fakeVV.offsetTop = 0;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", "Extreme A (appH=innerHeight=vv=460): --kb-top = 0px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "Extreme A (appH=innerHeight=vv=460): --kb-inset = 0px (ZERO double-shrink, ZERO blank screen)");
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "834px", "Extreme A: .side stays locked at 834px (clipped by #app, 0 lift)");
assert.equal(appEl.scrollTop, 0, "Extreme A: #app.scrollTop clamped to 0");
assert.equal(_scrollY, 0, "Extreme A: residual window.scrollY cleared to 0");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Extreme A: 0 :root --vh writes (0 flash)");
assertViewportSafety("Landscape Extreme A (appH=innerHeight=vv=460, offsetTop=0)", 834);

// Extreme A-stale: transient stale offsetTop=374 while appH=vv=460 must clamp kbTop to 0px (never squash #v-calico to 86px!)
fakeVV.offsetTop = 374;
fakeVV.dispatch("scroll");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", "Extreme A-stale: stale offsetTop clamped to maxPan=0");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px");
assertViewportSafety("Landscape Extreme A-stale (appH=460, vv=460, stale offsetTop=374)", 834);

// Extreme B1: iPadOS does NOT shrink innerHeight/#app (appH=834), vv.height=460, AND pans visualViewport offsetTop=374!
ctx.innerHeight = 834; fakeVV.height = 460; fakeVV.offsetTop = 374;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "374px", "Extreme B1 (appH=834, vv=460, offsetTop=374): --kb-top = 374px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "Extreme B1: --kb-inset = 834 - 460 - 374 = 0px");
assert.equal(colEl.style.getPropertyValue("--kb-top"), "374px");
assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "834px", "Extreme B1: .side stays locked at 834px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Extreme B1: 0 :root --vh writes (0 flash)");
assertViewportSafety("Landscape Extreme B1 (appH=834, vv=460, offsetTop=374)", 834);

// Extreme B2: iPadOS keeps appH=834, vv.height=460, offsetTop=0
ctx.innerHeight = 834; fakeVV.height = 460; fakeVV.offsetTop = 0;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", "Extreme B2 (appH=834, vv=460, offsetTop=0): --kb-top = 0px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "374px", "Extreme B2: --kb-inset = 374px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Extreme B2: 0 :root --vh writes");
assertViewportSafety("Landscape Extreme B2 (appH=834, vv=460, offsetTop=0)", 834);

// Extreme B3: partial pan appH=834, vv.height=514, offsetTop=24
ctx.innerHeight = 834; fakeVV.height = 514; fakeVV.offsetTop = 24;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "834px", "Extreme B3: .side stays locked at 834px");
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "24px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "296px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "Extreme B3: 0 :root --vh writes");
assertViewportSafety("Landscape Extreme B3 (appH=834, vv=514, offsetTop=24)", 834);

// Landscape keyboard dismiss
ctx.innerHeight = 834; fakeVV.height = 834; fakeVV.offsetTop = 0;
fakeVV.dispatch("resize");
flushRAF();
assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px");
assert.equal(rootEl._styleWrites, rootWritesBefore, "landscape keyboard dismiss performs 0 :root --vh writes");
assertViewportSafety("Landscape dismissed (appH=834, vv=834)", 834);

// ─── 2d) iPad Landscape (1194x834) <-> Portrait (820x1180) Rotation Main Chat Zero-Drift Anchor (#t15309) ───
T.setView("calico");
T.setCalicoStickBottom(true);
colScroller.clientWidth = 894;
colScroller.clientHeight = 720;
colScroller.scrollHeight = 4000;
colScroller.scrollTop = 3280; // dist = 0
T.syncCalicoResizeBaseline();

// Rotate Landscape (1194x834) -> Portrait (820x1180): taller & narrower (scrollHeight grows due to wrapping)
ctx.innerWidth = 820; ctx.innerHeight = 1180; fakeVV.width = 820; fakeVV.height = 1180;
colScroller.clientWidth = 766;
colScroller.clientHeight = 1040;
colScroller.scrollHeight = 4600; // wrapped lines made content taller; old scrollTop=3280 now has dist=280px!
T.syncSideOverlayMode();
T.setVH();
fireResizeObserver(colScroller, 766, 1040);
flushRAF();
advanceTimers(200);
assert.ok(colScroller.scrollHeight - colScroller.scrollTop - colScroller.clientHeight <= 1, "Landscape->Portrait bottom-pinned chat stays glued to bottom (dist <= 1px)");
assert.equal(T.getCalicoStickBottom(), true, "Landscape->Portrait preserves calicoStickBottom=true");

// Rotate Portrait (820x1180) -> Landscape (1194x834): shorter & wider
ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834;
colScroller.clientWidth = 894;
colScroller.clientHeight = 720;
colScroller.scrollHeight = 4000;
// Before restore, scrollTop was 4600 (clamped/stale); simulate browser clamping to 3000 -> dist = 280px
colScroller.scrollTop = 3000;
T.syncSideOverlayMode();
T.setVH();
fireResizeObserver(colScroller, 894, 720);
flushRAF();
advanceTimers(200);
assert.ok(colScroller.scrollHeight - colScroller.scrollTop - colScroller.clientHeight <= 1, "Portrait->Landscape bottom-pinned chat stays glued to bottom (dist <= 1px)");

// Mid-history reading: user scrolls up to message e12 at offset +120px from top of scroller
T.setCalicoStickBottom(false);
msg12DocTop = 1800;
colScroller.scrollTop = 1680; // msg12 rect.top - sr.top = 1800 - 1680 = +120px
T.syncCalicoResizeBaseline();
// Rotate Landscape -> Portrait: wrapping shifts msg12 down to docTop = 2150px
ctx.innerWidth = 820; ctx.innerHeight = 1180; fakeVV.width = 820; fakeVV.height = 1180;
colScroller.clientWidth = 766;
colScroller.clientHeight = 1040;
colScroller.scrollHeight = 4600;
msg12DocTop = 2150;
T.syncSideOverlayMode();
T.setVH();
fireResizeObserver(colScroller, 766, 1040);
flushRAF();
advanceTimers(200);
assert.equal(T.getCalicoStickBottom(), false, "Mid-history rotation must NOT jump to bottom");
const offsetAfterRot = msg12.getBoundingClientRect().top - colScroller.getBoundingClientRect().top;
assert.ok(Math.abs(offsetAfterRot - 120) <= 1, "Mid-history rotation keeps message e12 anchored at +120px, got " + offsetAfterRot);

// ─── 2e) Pure Desktop (>1000px, fine pointer / hover): docked sidebar & vertical window resize does NOT clip .side-foot ───
mockTouch = false;
mockPlatform = "MacIntel";
mockMaxTouchPoints = 0;
doc.activeElement = null;
ctx.innerWidth = 1440; ctx.innerHeight = 900; fakeVV.width = 1440; fakeVV.height = 900;
T.syncSideOverlayMode();
T.setVH();
assert.equal(T.isOverlaySidebarViewport(), false, "desktop 1440x900 mouse/keyboard stays in docked mode");
assert.equal(sideFull.inert, false, "desktop .side-full is never inert");
assert.equal(T.currentSideW(), 300, "desktop expanded sidebar width stays 300px");
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "", "pure desktop leaves --side-full-h unset (100% tracks window resize)");
// Vertical window drag shorter on desktop (900 -> 650): must keep --side-full-h unset & --kb-inset 0px
ctx.innerHeight = 650; fakeVV.height = 650;
T.setVH();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "", "desktop vertical resize keeps .side at 100% so .side-foot is never clipped");
assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", "desktop vertical resize never injects fake keyboard inset");

// ─── 2f) P0 Regression Guard: Stale innerWidth on orientationchange & PWA visibilitychange/pageshow resume NEVER leaves #side-full inert ───
mockTouch = true;
mockPlatform = "iPad";
mockMaxTouchPoints = 5;
doc.activeElement = null;
for (const [landW, landH, portW, portH] of [
  [1194, 834, 834, 1194],
  [1180, 820, 820, 1180],
  [1024, 768, 768, 1024],
]) {
  // Start in portrait -> overlay mode marks #side-full inert
  mockMediaWidthOverride = null;
  ctx.innerWidth = portW; ctx.innerHeight = portH; fakeVV.width = portW; fakeVV.height = portH; fakeVV.offsetTop = 0;
  T.syncSideOverlayMode();
  T.setVH();
  assert.equal(T.isOverlaySidebarViewport(), true, "portrait " + portW + "x" + portH + " enters overlay mode");
  assert.equal(sideFull.inert, true, "portrait " + portW + "x" + portH + " marks closed #side-full inert");

  // Case A: orientationchange fires while innerWidth is STILL stale portrait width (no window.resize follows);
  // delayed rAF / 180ms settle after innerWidth updates must unlock #side-full cleanly.
  ctx.dispatchEvent({ type: "orientationchange" });
  assert.equal(sideFull.inert, true, "pre-update orientationchange tick sees portrait width");
  ctx.innerWidth = landW; ctx.innerHeight = landH; fakeVV.width = landW; fakeVV.height = landH;
  flushRAF(16);
  advanceTimers(200);
  assert.equal(sideFull.inert, false, "delayed orientationchange reconcile unlocks #side-full on " + landW + "x" + landH);
  assert.equal(sideFull.hasAttribute("inert"), false, "#side-full inert attribute removed on " + landW + "x" + landH);
  assert.equal(sideFull.getAttribute("aria-hidden"), null, "#side-full aria-hidden cleared on " + landW + "x" + landH);
  assert.equal(sideFull.getAttribute("role"), null, "#side-full dialog role cleared on " + landW + "x" + landH);
  assert.equal(appEl.classList.contains("side-overlay-open"), false);

  // Case B: CSS matchMedia already reports landscape while window.innerWidth is transiently stale portrait width
  mockMediaWidthOverride = landW;
  ctx.innerWidth = portW;
  assert.equal(T.isOverlaySidebarViewport(), false, "matchMedia landscape overrides transiently stale innerWidth " + portW + " -> " + landW);
  mockMediaWidthOverride = null;
  ctx.innerWidth = landW;

  // Case C: PWA background resume (visibilitychange -> visible / pageshow) self-heals stranded inert or is-side-closing
  sideFull.inert = true;
  sideFull.setAttribute("inert", "");
  sideFull.setAttribute("aria-hidden", "true");
  sideEl.classList.add("is-side-closing");
  appEl.classList.add("is-side-closing");
  doc.hidden = false;
  doc.dispatch("visibilitychange");
  assert.equal(sideFull.inert, false, "visibilitychange resume heals stranded #side-full.inert on " + landW + "x" + landH);
  assert.equal(sideFull.hasAttribute("inert"), false);
  assert.equal(sideFull.getAttribute("aria-hidden"), null);
  assert.equal(sideEl.classList.contains("is-side-closing"), false, "visibilitychange resume clears stranded .side.is-side-closing");
  assert.equal(appEl.classList.contains("is-side-closing"), false, "visibilitychange resume clears stranded #app.is-side-closing");

  sideFull.inert = true;
  ctx.dispatchEvent({ type: "pageshow" });
  assert.equal(sideFull.inert, false, "pageshow resume heals stranded #side-full.inert on " + landW + "x" + landH);
}

// ─── 2g) Staggered orientationchange frames (vv.width updates to 1180 before innerHeight drops 1180 -> 820) must NOT lock --side-full-h to 1180px ───
ctx.innerWidth = 820; ctx.innerHeight = 1180; fakeVV.width = 820; fakeVV.height = 1180; fakeVV.offsetTop = 0;
T.syncSideOverlayMode();
T.setVH();
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "1180px");
ctx.dispatchEvent({ type: "orientationchange" });
// Staggered Frame 1: width becomes 1180 while height is transiently still 1180
ctx.innerWidth = 1180; fakeVV.width = 1180;
flushRAF(16);
// Staggered Frame 2: 50ms later height settles to 820 (no editable focus)
ctx.innerHeight = 820; fakeVV.height = 820;
fakeVV.dispatch("resize");
flushRAF(50);
assert.equal(sideEl.style.getPropertyValue("--side-full-h"), "820px", "staggered portrait->landscape settle resets --side-full-h to 820px (never trapped at 1180px)");
advanceTimers(650);

// ─── 2h) Full iPad & Desktop worker -> file preview -> close drawer scrim & sidebar interactivity checks (#t20918) ───
// All touch iPads (13" 1366x1024, 11" 1194x834, 1180x820, 1024x768, 768x1024) AND narrow fine-pointer (1194x834, 1280x800)
// use right slide-over overlay drawers with scrim & 0 main-chat reflow; only wide fine-pointer desktop (>=1281px) docks.
const fileViewEl = getEl("#file-view");
const fileScrimEl = getEl("#file-scrim");
const wdScrimEl = getEl("#worker-scrim");
const tdScrimEl = getEl("#thread-scrim");
T.setView("calico");

for (const [w, h, touch, expectDesktopDrawer, expectOverlaySide] of [
  [1366, 1024, true, false, false],
  [1194, 834, true, false, false],
  [1194, 834, false, false, false],
  [1280, 800, false, false, false],
  [1180, 820, true, false, false],
  [1024, 768, true, false, false],
  [768, 1024, true, false, true],
  [1440, 900, false, true, false],
]) {
  mockTouch = touch;
  ctx.innerWidth = w; ctx.innerHeight = h; fakeVV.width = w; fakeVV.height = h; fakeVV.offsetTop = 0;
  T.syncSideOverlayMode();
  T.setVH();
  const tag = w + "x" + h + (touch ? " (touch)" : " (fine)");
  assert.equal(T.isDesktopDrawerViewport(), expectDesktopDrawer, tag + " desktop drawer mode");
  assert.equal(T.isOverlaySidebarViewport(), expectOverlaySide, tag + " overlay sidebar mode");

  // Open worker drawer -> switch directly into file preview (simulating tapping a file chip in worker drawer) -> close file preview
  T.openWorkerDrawer({ worker: "w-ipad-test", paneId: "p-ipad-1" });
  flushRAF(16); flushRAF(16); advanceTimers(320);
  assert.equal(wdScrimEl.hidden, expectDesktopDrawer, tag + " worker scrim hidden=" + expectDesktopDrawer);
  if (!expectDesktopDrawer) {
    assert.equal(appEl.classList.contains("is-drawer-opening"), false, tag + " overlay worker drawer must never start desktop 3-col glide");
    assert.equal(getEl("#super-thread").style.transform, "", tag + " overlay worker drawer must not shift #super-thread");
  }

  T.showFilePane({ preserveReturnStack: true });
  flushRAF(16); flushRAF(16); advanceTimers(320);
  assert.equal(wdScrimEl.hidden, true, tag + " worker scrim hidden after switching to file preview");
  assert.equal(fileScrimEl.hidden, expectDesktopDrawer, tag + " file scrim hidden=" + expectDesktopDrawer);

  // Inject stranded inert before closeFilePane on landscape to verify close self-healing
  if (!expectOverlaySide) {
    sideFull.inert = true;
    sideFull.setAttribute("inert", "");
  }
  T.closeFilePane();
  if (expectDesktopDrawer) {
    assert.equal(fileScrimEl.hidden, true, tag + " desktop closeFilePane hides #file-scrim immediately");
  }
  flushRAF(16); advanceTimers(350);
  assert.equal(fileViewEl.hidden, true, tag + " #file-view hidden after close");
  assert.equal(fileScrimEl.hidden, true, tag + " #file-scrim hidden after close");
  assert.equal(wdScrimEl.hidden, true, tag + " #worker-scrim hidden after close");
  assert.equal(tdScrimEl.hidden, true, tag + " #thread-scrim hidden after close");
  assert.equal(appEl.classList.contains("has-file"), false);
  assert.equal(appEl.classList.contains("has-worker"), false);
  assert.equal(appEl.classList.contains("has-drawer"), false);
  if (!expectOverlaySide) {
    assert.equal(sideFull.inert, false, tag + " landscape docked #side-full remains non-inert after drawer close");
    assert.equal(sideFull.hasAttribute("inert"), false);
  } else {
    // Portrait: opening overlay sidebar after drawer close makes #side-full interactive, dismissing re-locks cleanly
    T.setSideOverlayOpen(true);
    assert.equal(sideFull.inert, false, "768x1024 opened overlay #side-full is interactive");
    T.setSideOverlayOpen(false);
    assert.equal(sideFull.inert, true, "768x1024 dismissed overlay #side-full returns to inert");
  }
}

// Resizing 1280x820 -> 1366x900 on fine desktop hides drawer scrim cleanly, while touch iPad 1366x1024 keeps scrim visible
mockTouch = false;
ctx.innerWidth = 1280; ctx.innerHeight = 820; fakeVV.width = 1280; fakeVV.height = 820;
T.syncSideOverlayMode();
T.showFilePane();
assert.equal(fileScrimEl.hidden, false, "1280x820 open file pane shows #file-scrim");
ctx.innerWidth = 1366; ctx.innerHeight = 900; fakeVV.width = 1366; fakeVV.height = 900;
T.syncSideOverlayMode();
assert.equal(fileScrimEl.hidden, true, "widening fine desktop 1280->1366 hides #file-scrim");
T.closeFilePane({ immediate: true });

mockTouch = true;
ctx.innerWidth = 1366; ctx.innerHeight = 1024; fakeVV.width = 1366; fakeVV.height = 1024;
T.syncSideOverlayMode();
T.showFilePane();
assert.equal(fileScrimEl.hidden, false, "13-inch touch iPad 1366x1024 keeps right overlay #file-scrim visible");
T.closeFilePane({ immediate: true });

// ─── 2i) iPad 11" landscape (1194x834) sidebar collapse stages .app.is-side-closing with monotonic pure-GPU glide & 0 end-bounce (#t20924) ───
mockTouch = true;
ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834;
Object.defineProperty(colScroller, "offsetWidth", { value: 895, configurable: true });
colScroller.clientWidth = 895;
T.syncSideOverlayMode();
T.setSideCollapsed(false, { immediate: true, force: true });
const parseTx = (el) => {
  const m = String(el.style.transform || "").match(/translate3d\(([-\d.]+)px/);
  return m ? parseFloat(m[1]) : 0;
};
T.setSideCollapsed(true);
assert.equal(appEl.classList.contains("is-side-closing"), true, "1194x834 collapse stages #app.is-side-closing so --side-w stays pinned across the glide");
assert.equal(sideEl.classList.contains("is-side-closing"), true, "1194x834 collapse marks .side.is-side-closing");
assert.equal(parseTx(colScroller), 0, "Frame 0 starts at exact 0px delta with zero leftward jump");
const txSamples = [parseTx(colScroller)];
for (let i = 0; i < 16; i++) {
  flushRAF(16);
  if (appEl.classList.contains("is-side-closing")) txSamples.push(parseTx(colScroller));
}
assert.ok(txSamples.length >= 4, "captured multi-frame rAF glide samples");
for (let i = 1; i < txSamples.length; i++) {
  assert.ok(txSamples[i] <= txSamples[i - 1] + 0.01, "collapse translateX must decrease monotonically without bounce: " + JSON.stringify(txSamples));
}
assert.ok(txSamples[txSamples.length - 1] < -100 && txSamples[txSamples.length - 1] >= -124, "collapse lands smoothly near -122.5px without leftward overshoot: " + txSamples[txSamples.length - 1]);
flushRAF(60);
assert.equal(appEl.classList.contains("is-side-closing"), false, "collapse cleanup clears #app.is-side-closing");
assert.equal(sideEl.classList.contains("is-side-closing"), false, "collapse cleanup clears .side.is-side-closing");
assert.equal(colScroller.style.transform, "", "collapse cleanup clears .viewer.chatbg inline transform");
assert.equal(compEl.style.transform, "", "collapse cleanup clears #super-composer inline transform");

console.log("OK: all iPad sidebar overlay & keyboard isolation tests passed");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("iPad sidebar overlay & keyboard test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all iPad sidebar overlay & keyboard isolation tests passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
