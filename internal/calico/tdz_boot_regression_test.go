package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebSidebarCollapsedBootTDZRegression guards #t16694 (Mac PWA permanent
// white screen): when localStorage records the left sidebar as collapsed
// ("calico.sideCollapsed" = true), web/app.js synchronously calls
// setSideCollapsed(true, { immediate: true }) during the IIFE's initial
// evaluation at the sidebar boot line — BEFORE the later-declared const
// arrow helpers currentColW / isWideNotesViewport are initialized (TDZ).
// The resulting "Cannot access 'currentColW' before initialization"
// ReferenceError aborts the whole bundle before boot(), so #app/#login stay
// hidden. This test runs the real web/app.js in a Node vm with a fake DOM and
// a pre-seeded localStorage matrix across wide/tablet/mobile widths and
// notes-pane preferences, asserting that
// top-level evaluation finishes with zero ReferenceError and that #app
// receives the side-collapsed restore class.
func TestWebSidebarCollapsedBootTDZRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webApp = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);

// ─── 1. Static TDZ-ordering contracts ───
// The geometry helpers reached by the synchronous sidebar boot restore must
// be hoisted function declarations (or otherwise initialized before the
// boot call), never late const arrows in the same IIFE scope.
{
  const name = "web/app.js", src = webApp;
  assert.ok(!/const\s+currentColW\s*=/.test(src), name + ": currentColW must be a hoisted function, not a late const arrow");
  assert.ok(!/const\s+isWideNotesViewport\s*=/.test(src), name + ": isWideNotesViewport must be a hoisted function, not a late const arrow");
  assert.match(src, /function\s+currentColW\s*\(\s*\)\s*\{/, name + ": currentColW function declaration missing");
  assert.match(src, /function\s+isWideNotesViewport\s*\(\s*\)\s*\{/, name + ": isWideNotesViewport function declaration missing");
  const minIdx = src.indexOf("const NOTES_WIDE_MIN = 1280");
  const callIdx = src.indexOf("if (sideCollapsed) setSideCollapsed(true");
  assert.ok(minIdx > 0 && callIdx > 0, name + ": NOTES_WIDE_MIN declaration or sidebar boot call not found");
  assert.ok(minIdx < callIdx, name + ": NOTES_WIDE_MIN must initialize before the early setSideCollapsed boot call (TDZ)");
}

// ─── 2. VM boot matrix with pre-seeded localStorage ───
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
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 4000, clientHeight: 700, scrollWidth: 800, clientWidth: 1140,
    offsetWidth: 300, offsetHeight: 60, offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    _qs: {}, _qsa: {},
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
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const child = makeEl(sel); el._qs[sel] = child; return child; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() {}, blur() {},
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, remove() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 300, bottom: 700, width: 300, height: 700 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

function runBootCase(caseName, source, opts) {
  const width = opts.width;
  const height = opts.height || 900;
  const storage = new Map();
  for (const [k, v] of Object.entries(opts.storage || {})) {
    storage.set("calico." + k, JSON.stringify(v));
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
  // Mirror the initial hidden state declared in web/index.html.
  for (const sel of ["#app", "#login", "#v-calico", "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim", "#super-search"]) {
    getEl(sel).hidden = true;
  }
  getEl("#file-view").hidden = true;

  const docListeners = new Map();
  const winListeners = new Map();
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    hidden: false,
    activeElement: null,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) {
      const e = { type: t, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
      for (const fn of [...(docListeners.get(t) || [])]) fn(e);
      return e;
    },
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, TypeError, ReferenceError, Promise, URL, URLSearchParams,
    Object, Array, Number, String, Boolean, Symbol, BigInt,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: () => 1, cancelAnimationFrame() {},
    structuredClone: (v) => JSON.parse(JSON.stringify(v)),
    document: doc,
    location: { hash: "#/", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) CalicoTDZTest", maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    scrollY: 0, scrollX: 0, scrollTo() {},
    visualViewport: { width, height, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, Uint16Array, Uint32Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
    crypto: { randomUUID: () => "tdz-test-uuid" },
    performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    MouseEvent: class MouseEvent extends Event { constructor(t, d) { super(t); Object.assign(this, d || {}); } },
    ResizeObserver: class { observe() {} disconnect() {} unobserve() {} },
    MutationObserver: class { observe() {} disconnect() {} takeRecords() { return []; } },
    IntersectionObserver: class { observe() {} disconnect() {} unobserve() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => {
      let matches = false;
      const max = /max-width:\s*(\d+)px/.exec(q);
      const min = /min-width:\s*(\d+)px/.exec(q);
      if (max) matches = width <= Number(max[1]);
      else if (min) matches = width >= Number(min[1]);
      else if (q.indexOf("prefers-reduced-motion") >= 0) matches = false;
      else if (q.indexOf("pointer") >= 0 || q.indexOf("hover") >= 0) matches = false;
      else matches = true; // e.g. "(min-width: 1px)"
      return { matches, media: q, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} };
    },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "" }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;
  ctx.top = ctx;

  const marker = "  boot();\n})();";
  assert.ok(source.indexOf(marker) >= 0, caseName + ": boot marker not found");
  // Replace boot() with a hook: the entire IIFE top-level pass (including the
  // line-26893 synchronous sidebar restore) has already executed here.
  const hook = "  globalThis.__tdzCase = { getApp: () => $(\"#app\"), getSideCollapsed: () => sideCollapsed, currentColW, isWideNotesViewport, isOverlaySidebarViewport, computeCalicoShiftPx, setSideCollapsed, setSideOverlayOpen }; })();";
  const instrumented = source.replace(marker, hook);

  let error = null;
  try {
    vm.runInNewContext(instrumented, ctx, { filename: caseName + "/app.js" });
  } catch (e) {
    error = e;
  }
  return { caseName, error, ctx, getEl };
}

const cases = [
  // The exact #t16694 Mac state: sidebar collapsed in localStorage, wide desktop.
  { name: "web/wide-1440-sideCollapsed", source: webApp, width: 1440, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/wide-1440-collapsed-notes-pref", source: webApp, width: 1440, storage: { sideCollapsed: true, sidePane: "notes", notesClosed: false }, expectCollapsed: true },
  { name: "web/wide-1440-collapsed-threads-pref", source: webApp, width: 1440, storage: { sideCollapsed: true, sidePane: "threads" }, expectCollapsed: true },
  { name: "web/wide-1440-collapsed-notes-closed", source: webApp, width: 1440, storage: { sideCollapsed: true, sidePane: "none", notesClosed: true }, expectCollapsed: true },
  { name: "web/dock-1280-sideCollapsed", source: webApp, width: 1280, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/dock-1281-sideCollapsed", source: webApp, width: 1281, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/tablet-820-sideCollapsed-overlay-range", source: webApp, width: 820, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/tablet-1000-edge-sideCollapsed", source: webApp, width: 1000, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/mobile-760-edge-sideCollapsed", source: webApp, width: 760, storage: { sideCollapsed: true }, expectCollapsed: true },
  { name: "web/mobile-390-sideCollapsed", source: webApp, width: 390, storage: { sideCollapsed: true }, expectCollapsed: true },
  // Control: no persisted collapse -> startup restore must not force the class.
  { name: "web/wide-1440-default-expanded", source: webApp, width: 1440, storage: {}, expectCollapsed: false },
];

for (const c of cases) {
  const r = runBootCase(c.name, c.source, c);
  assert.equal(r.error, null, c.name + " must evaluate app.js with zero ReferenceError/TDZ failure: " + (r.error && r.error.stack ? r.error.stack : r.error));
  const T = r.ctx.__tdzCase;
  assert.ok(T, c.name + ": test hook missing — IIFE did not reach its tail");
  const appEl = r.getEl("#app");
  assert.equal(appEl.classList.contains("side-collapsed"), c.expectCollapsed, c.name + ": #app side-collapsed class mismatch");
  assert.equal(T.getSideCollapsed(), c.expectCollapsed, c.name + ": sideCollapsed state mismatch");
  const colW = T.currentColW();
  assert.ok(Number.isFinite(colW) && colW >= 780 && colW <= 880, c.name + ": currentColW() out of range: " + colW);
  assert.equal(T.isWideNotesViewport(), c.width >= 1280, c.name + ": isWideNotesViewport() mismatch at width " + c.width);
  const shift = T.computeCalicoShiftPx(280);
  assert.ok(Number.isFinite(shift) && shift <= 0, c.name + ": computeCalicoShiftPx(280) must be a non-positive shift, got " + shift);
  // The restored state must be re-assertable through the real setters without TDZ.
  // On the 761-1000px overlay range setSideCollapsed routes to the overlay
  // open/close path (same as the [data-toggle-side] click handler); elsewhere
  // it toggles the docked .side-collapsed class on #app.
  if (T.isOverlaySidebarViewport()) {
    T.setSideCollapsed(false, { immediate: true });
    assert.equal(r.getEl("#app").classList.contains("side-overlay-open"), true, c.name + ": overlay width: setSideCollapsed(false) must route to side-overlay-open");
    T.setSideCollapsed(true, { immediate: true, force: true });
    assert.equal(r.getEl("#app").classList.contains("side-overlay-open"), false, c.name + ": overlay width: setSideCollapsed(true) must close side-overlay-open");
  } else {
    T.setSideCollapsed(false, { immediate: true });
    assert.equal(r.getEl("#app").classList.contains("side-collapsed"), false, c.name + ": setSideCollapsed(false) must remove side-collapsed class");
    T.setSideCollapsed(true, { immediate: true, force: true });
    assert.equal(r.getEl("#app").classList.contains("side-collapsed"), true, c.name + ": setSideCollapsed(true) must re-add side-collapsed class");
  }
  console.log("PASS " + c.name);
}

console.log("OK: tdz boot regression matrix passed (" + cases.length + " cases)");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("TDZ boot regression node test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: tdz boot regression matrix passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
