package calico

import (
	"path/filepath"
	"testing"
)

// TestSidebarExpandPlanAGlide locks the #t22686 Plan A desktop (>1000px) sidebar
// expand contracts:
//   - Frame 0 settles final expanded --side-w (no .app.is-side-opening { --side-w: 54px }),
//     hides top #crew immediately (.app:not(.side-collapsed) #v-calico #crew { display: none; }),
//     and sets .app.is-side-opening > .main { overflow: visible; }.
//   - Expanding translates .viewer.chatbg, #super-composer, and .d-head .d-title smoothly
//     from collapsed coordinates straight to 0 (or var(--notes-shift, 0px) when has-notes),
//     anchors scroll at Frame 0, clamps right drawer width at Frame 0 when needed, and
//     never touches #notes-pane or regresses collapse glide.
func TestSidebarExpandPlanAGlide(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();

// ─── 1. Static CSS contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(!src.includes(".app.is-side-opening { --side-w: 54px; }"), name + ": expand must settle final --side-w on Frame 0 instead of pinning 54px");
  assert.ok(src.includes(".app.is-side-opening > .main { overflow: visible; }"), name + ": expand must keep .main overflow visible for negative translate3d glide");
  assert.ok(src.includes(".app.side-collapsed.is-side-closing,\n  .app.is-side-closing { --side-w: var(--side-anim-w, 300px); }"), name + ": collapse keeps staged --side-w");
}
assert.ok(!cssSrc.includes("#crew"), "web/app.css: duplicate top #crew strip CSS removed");
assert.ok(appSrc.includes("const planAExpand ="), "web/app.js must carry the Plan A expand logic");

// ─── 2. Runtime VM tests across viewports & layouts ───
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
    id, tagName, value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 1600, clientHeight: 600, scrollWidth: 400, clientWidth: 1140,
    offsetWidth: 1140, offsetHeight: 40, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, removeChild() {}, remove() {}, after() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
    getBoundingClientRect() { return { top: 0, bottom: el.clientHeight, left: 0, right: el.offsetWidth, width: el.offsetWidth, height: el.clientHeight }; },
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

const sideEl = getEl(".side");
sideEl.offsetWidth = 300;
sideEl._qs[".side-full"] = getEl(".side-full");
sideEl._qs[".side-rail"] = getEl("#side-rail");
const vCalico = getEl("#v-calico");
const scroller = getEl("#v-calico .viewer.chatbg");
getEl("#super-thread").parentElement = scroller;
const dTitle = getEl("#v-calico .d-head .d-title");
vCalico._qs[".d-head .d-title"] = dTitle;
const crewEl = getEl("#crew");
const compEl = getEl("#super-composer");
const notesEl = getEl("#notes-pane");
const appEl = getEl("#app");
const wdDrawer = getEl("#worker-drawer");
wdDrawer.hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;

let rafQueue = [];
let nowMs = 1000;
const storage = new Map();

const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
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
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafQueue.length + 1; rafQueue.push({ id, fn, cancelled: false }); return id; },
  cancelAnimationFrame: (id) => { const r = rafQueue.find((x) => x.id === id); if (r) r.cancelled = true; },
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", userAgent: "Chrome" },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "plan-a-expand-uuid" },
  performance: { now: () => nowMs },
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
    if (q.includes("min-width: 1px") || q.includes("hover: hover") || q.includes("pointer: fine")) {
      if (q.includes("min-width: 1360px")) return { matches: w >= 1360, addEventListener() {} };
      if (q.includes("min-width: 1281px")) return { matches: w >= 1281, addEventListener() {} };
      return { matches: true, addEventListener() {} };
    }
    if (q.includes("max-width: 1000px")) return { matches: w <= 1000, addEventListener() {} };
    if (q.includes("max-width: 760px")) return { matches: w <= 760, addEventListener() {} };
    return { matches: false, addEventListener() {} };
  },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

function parseTx(tr) {
  const m = String(tr || "").match(/translate3d\(\s*([+-]?\d+(?:\.\d+)?)px/);
  return m ? parseFloat(m[1]) : NaN;
}
function stepRaf(dtMs) {
  nowMs += dtMs;
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const r of batch) if (!r.cancelled) r.fn(nowMs);
}

const marker = "  boot();\n})();";
const hook = "  globalThis.__test = { setView: (v) => { view = v; }, setSideCollapsed, setDrawerWide: (v) => { drawerWide = !!v; }, setLastDrawerW: (w) => { _lastDrawerW = w; }, setActiveWorker: (k) => { activeWorkerKey = k; }, unifiedDrawerW, isLayoutGliding };\n})();";
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__test;
T.setView("calico");

// Case A: 1440x900 regular desktop (no notes, no drawer), atBottom scroll anchor at Frame 0
ctx.innerWidth = 1440;
appEl.offsetWidth = 1440;
vCalico.classList.remove("has-notes");
appEl.classList.remove("has-drawer", "has-worker");
T.setSideCollapsed(true, { immediate: true, force: true });
scroller.scrollHeight = 2000;
scroller.clientHeight = 600;
scroller.scrollTop = 1400; // atBottom
let scrollWrites = 0;
let _scrollTop = 1400;
Object.defineProperty(scroller, "scrollTop", {
  configurable: true,
  get() { return _scrollTop; },
  set(v) { scrollWrites++; _scrollTop = v; },
});
// Simulate text wrap height growth triggered when Frame 0 removes side-collapsed
const origToggle = appEl.classList.toggle;
appEl.classList.toggle = function(cls, f) {
  const res = origToggle.call(this, cls, f);
  if (cls === "side-collapsed" && f === false) {
    scroller.scrollHeight = 2240; // grew 240px due to narrowing
    scroller.clientHeight = 638;  // grew 38px because #crew hid on Frame 0
  }
  return res;
};

T.setSideCollapsed(false);
assert.equal(appEl.classList.contains("is-side-opening"), true, "Case A: enters is-side-opening");
assert.equal(appEl.classList.contains("side-collapsed"), false, "Case A: side-collapsed removed on Frame 0");
assert.equal(parseTx(scroller.style.transform), -123, "Case A: scroller starts at exact -123px (54->300 half delta)");
assert.equal(parseTx(compEl.style.transform), -123, "Case A: composer starts at exact -123px");
assert.equal(parseTx(dTitle.style.transform), -246, "Case A: .d-title starts at exact -246px");
assert.equal(crewEl.style.transform, "", "Case A: #crew is not translated on expand");
assert.equal(notesEl.style.transform, "", "Case A: #notes-pane untouched");
assert.equal(scrollWrites, 1, "Case A: scrollTop anchored synchronously at Frame 0");
assert.equal(_scrollTop, 2240, "Case A: atBottom locked to new scrollHeight at Frame 0");

// Glide monotonically toward 0
const samples = [parseTx(scroller.style.transform)];
for (let i = 0; i < 12; i++) {
  stepRaf(20);
  if (appEl.classList.contains("is-side-opening")) samples.push(parseTx(scroller.style.transform));
}
assert.ok(samples.length >= 4, "Case A: recorded multiple mid-glide frames");
for (let i = 1; i < samples.length; i++) {
  assert.ok(samples[i] >= samples[i - 1], "Case A: scroller translate3d increases monotonically toward 0");
}
assert.ok(Math.abs(samples[samples.length - 1]) < 1.5, "Case A: last animated frame approaches 0px");
stepRaf(60);
assert.equal(appEl.classList.contains("is-side-opening"), false, "Case A: cleanup clears is-side-opening");
assert.equal(scroller.style.transform, "", "Case A: cleanup clears scroller transform");
assert.equal(compEl.style.transform, "", "Case A: cleanup clears composer transform");
assert.equal(dTitle.style.transform, "", "Case A: cleanup clears .d-title transform");
assert.equal(scrollWrites, 1, "Case A: ZERO scrollTop writes during T=240ms cleanup");

// Restore toggle & scrollTop
appEl.classList.toggle = origToggle;
delete scroller.scrollTop;
scroller.scrollTop = 0;

// Case B: 1440x900 with floating #notes-pane (has-notes) uses calc(var(--notes-shift, 0px) ...)
vCalico.classList.add("has-notes");
T.setSideCollapsed(true, { immediate: true, force: true });
T.setSideCollapsed(false);
assert.equal(parseTx(scroller.style.transform), -123, "Case B: scroller shifts -123px (CSS keeps --notes-shift on #super-thread)");
assert.equal(compEl.style.transform, "translate3d(calc(var(--notes-shift, 0px) - 123.00px), 0, 0)", "Case B: composer composes cleanly atop CSS var(--notes-shift)");
assert.equal(notesEl.style.transform, "", "Case B: #notes-pane never touched");
stepRaf(16);
stepRaf(260);
assert.equal(compEl.style.transform, "", "Case B: composer transform cleared cleanly after glide");
vCalico.classList.remove("has-notes");

// Case C: 1120x800 narrow desktop
ctx.innerWidth = 1120;
appEl.offsetWidth = 1120;
T.setSideCollapsed(true, { immediate: true, force: true });
T.setSideCollapsed(false);
// expandedSideW(1120) = 108 + 1120*0.16 = 287.2 -> deltaW = 233.2 -> -116.6
assert.ok(Math.abs(parseTx(scroller.style.transform) - (-116.6)) < 0.05, "Case C: 1120px narrow expand starts at -116.6px");
assert.ok(Math.abs(parseTx(dTitle.style.transform) - (-233.2)) < 0.05, "Case C: 1120px .d-title starts at -233.2px");
stepRaf(16);
stepRaf(260);
assert.equal(appEl.classList.contains("is-side-opening"), false);

// Case D: 1320x900 with widened right Worker drawer that clamps when sidebar expands
ctx.innerWidth = 1320;
appEl.offsetWidth = 1320;
appEl.classList.add("has-drawer", "has-worker");
wdDrawer.hidden = false;
T.setActiveWorker("worker-1");
T.setDrawerWide(true);
// Collapsed (sideW=54): avail=1266, target=round(1266*0.50)=633
// Expanded (sideW=300): avail=1020, target=max(540, round(1020*0.50))=540 -> clamps 633 -> 540 on Frame 0!
T.setLastDrawerW(633);
T.setSideCollapsed(true, { immediate: true, force: true });
T.setSideCollapsed(false);
assert.equal(appEl.style.getPropertyValue("--drawer-w"), "540px", "Case D: right drawer width clamps to final expanded width on Frame 0 (zero T=240ms clamp jump)");
assert.equal(wdDrawer.style.getPropertyValue("--drawer-w"), "540px", "Case D: worker drawer var synced on Frame 0");
stepRaf(16);
stepRaf(260);
assert.equal(appEl.classList.contains("is-side-opening"), false);

console.log("OK: Plan A desktop sidebar expand glide contracts passed");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("Plan A sidebar expand glide test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
