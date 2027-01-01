package calico

import (
	"path/filepath"
	"testing"
)

// TestMainChatJitterRegressionContracts measures the visible anchor across sidebar,
// top chrome and rich-content changes, including the next ResizeObserver delivery.
func TestMainChatJitterRegressionContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();

// ─── 1. Static CSS, iPadOS WebKit red-line contracts ───
{
  const name = "web/app.css", src = cssSrc;
  const rules = (selector) => [...src.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter(([, sel]) => sel.trim().endsWith(selector)).map(([, , body]) => body).join("\n");
  for (const child of [".avatar", ".wk-wrap"]) {
    const body = rules('.working-row.say[data-entering="1"] > ' + child);
    const animation = /animation\s*:\s*([\w-]+)/.exec(body)?.[1];
    const frames = animation && src.slice(src.indexOf("@keyframes " + animation)).split(/\n\}/, 1)[0];
    assert.ok(frames && !/\b(?:transform|translate)\s*:/.test(frames),
      name + ": working-row entrance keeps " + child + " in place");
  }
  assert.doesNotMatch(rules('.working-row.say[data-entering="1"]'), /\b(?:animation|transform|translate)\s*:/,
    name + ": working-row entrance leaves the scroller's content box in place");
  assert.match(rules(".working-row.say.working .wk-t::after"), /animation\s*:\s*cm-wk-shimmer\b/,
    name + ": the working label shimmers on its own element");
  const pendingText = rules("#v-calico .router-pending-bar .rp-text");
  assert.match(pendingText, /white-space\s*:\s*nowrap\b/, name + ": pending strip stays on one line");
  assert.match(pendingText, /text-overflow\s*:\s*ellipsis\b/, name + ": pending strip truncates long copy");
  // Preserve iPadOS WebKit red lines.
  assert.ok(
    /#app,\s*\.app\s*\{[^}]*height:\s*100%[^}]*overflow:\s*clip/s.test(src) || /height:\s*100%;[^}]*overflow:\s*clip/.test(src),
    name + ": must preserve #app height:100% + overflow:clip invariant"
  );
  assert.ok(
    !/#v-calico:not\(\.is-parked\)[^{]*\{[^}]*contain:\s*strict/.test(src) && !/#v-calico\s*\{[^}]*contain:\s*strict/.test(src),
    name + ": active #v-calico must never enable contain: strict"
  );
  const geometryRules = [...src.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter(([, , body]) => /(?:padding(?:-bottom|-block(?:-end)?)?|--super-tail-clearance)\s*:/.test(body));
  assert.ok(geometryRules.some(([, sel, body]) => sel.includes("#v-calico > .viewer.chatbg")
    && /--super-tail-clearance\s*:\s*10px\b/.test(body)
    && /padding-block-end\s*:\s*var\(--super-tail-clearance\)/.test(body)),
  name + ": main conversation has a compact 10px tail clearance");
  assert.ok(geometryRules.some(([, sel, body]) => sel.includes("#v-calico > .viewer.chatbg > #super-thread:not(:has(+ .working-row:not([hidden])))")
    && /padding-bottom\s*:\s*26px\b/.test(body)),
  name + ": idle main conversation reserves 26px #super-thread padding-bottom (14-17px clearance below floating .msg-acts)");
  assert.ok(!geometryRules.some(([, sel]) => sel.includes("#super-thread") && sel.includes(".super-jump")),
    name + ": mounting or hiding the jump button cannot change transcript padding");
}

// ─── 2. Runtime Node VM behavioral regression suite ───
function runSuite(appSrc, label) {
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
      transform: "", opacity: "", transition: "", width: "", height: "", minHeight: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 4000, clientHeight: 600, scrollWidth: 400, clientWidth: 1140,
    offsetWidth: 1140, offsetHeight: 40, isConnected: true,
    _qs: {}, _qsa: {}, _rect: null,
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (el._customQS) {
        const hit = el._customQS(sel);
        if (hit !== undefined) return hit;
      }
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) {
      if (el._customQSA) {
        const hit = el._customQSA(sel);
        if (hit !== undefined) return hit;
      }
      return el._qsa[sel] || [];
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest(sel) {
      if (el._closest && el._closest[sel] !== undefined) return el._closest[sel];
      return null;
    },
    contains(other) {
      if (el._contains) return el._contains(other);
      return other === el || el.children.includes(other);
    },
    append(...nodes) { for (const n of nodes) el.appendChild(n); },
    appendChild(c) { c.parentElement = el; el.children.push(c); return c; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); },
    remove() { if (el.parentElement) el.parentElement.removeChild(el); },
    after() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
    getBoundingClientRect() {
      if (typeof el._rect === "function") return el._rect();
      if (el._rect) return el._rect;
      return { top: 0, bottom: el.clientHeight, left: 0, right: el.offsetWidth, width: el.offsetWidth, height: el.clientHeight };
    },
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

const appEl = getEl("#app");
const sideEl = getEl(".side");
sideEl.offsetWidth = 300;
sideEl._qs[".side-full"] = getEl(".side-full");
sideEl._qs[".side-rail"] = getEl("#side-rail");
const vCalico = getEl("#v-calico");
const scroller = getEl("#v-calico .viewer.chatbg");
const superThread = getEl("#super-thread");
superThread.parentElement = scroller;
const dTitle = getEl("#v-calico .d-head .d-title");
vCalico._qs[".d-head .d-title"] = dTitle;
const crewEl = getEl("#crew");
const pendingBar = getEl("#calico-pending-bar");
const setPendingBar = getEl("#set-pending-bar");
const compEl = getEl("#super-composer");
getEl("#worker-drawer").hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;

// Virtual viewport + message layout model for WebKit (overflow-anchor: none):
// msg.getBoundingClientRect().top = scTop + (msg.docY - scroller.scrollTop)
let scTop = 101;
let scW = 1140;
let scH = 711;
scroller.clientWidth = scW;
scroller.clientHeight = scH;
scroller.scrollHeight = 4000;
let scrollTop = 1800;
Object.defineProperty(scroller, "scrollTop", {
  get() { return scrollTop; },
  set(top) { scrollTop = Math.max(0, Math.min(scroller.scrollHeight - scroller.clientHeight, top)); },
});
scroller._rect = () => ({ top: scTop, bottom: scTop + scroller.clientHeight, left: 300, right: 300 + scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });

const msgA = makeEl("msg-e150");
msgA.dataset.id = "e150";
msgA.docY = 1860;
msgA.docH = 64;
msgA._rect = () => {
  const top = scTop + (msgA.docY - scroller.scrollTop);
  return { top, bottom: top + msgA.docH, left: 360, right: 1040, width: 680, height: msgA.docH };
};
const msgB = makeEl("msg-e151");
msgB.dataset.id = "e151";
msgB.docY = 1940;
msgB.docH = 64;
msgB._rect = () => {
  const top = scTop + (msgB.docY - scroller.scrollTop);
  return { top, bottom: top + msgB.docH, left: 360, right: 1040, width: 680, height: msgB.docH };
};
superThread._customQSA = (sel) => {
  if (sel.includes(".msg[data-id]")) return [msgA, msgB];
  return undefined;
};
superThread._customQS = (sel) => {
  if (sel.includes("e150")) return msgA;
  if (sel.includes("e151")) return msgB;
  return undefined;
};

let rafQueue = [];
let timerQueue = [];
let resizeCallbacks = [];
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
  setTimeout: (fn, ms = 0) => { const id = timerQueue.length + 1; timerQueue.push({ id, fn, at: nowMs + ms, cancelled: false }); return id; },
  clearTimeout: (id) => { const t = timerQueue.find((x) => x.id === id); if (t) t.cancelled = true; },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafQueue.length + 1; rafQueue.push({ id, fn, cancelled: false }); return id; },
  cancelAnimationFrame: (id) => { const r = rafQueue.find((x) => x.id === id); if (r) r.cancelled = true; },
  document: doc,
  location: { hash: "#/calico", origin: "https://example.test", href: "https://example.test/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", userAgent: "Chrome" },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "jitter-test-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class {
    constructor(cb) { this.cb = cb; }
    observe(target) { resizeCallbacks.push({ target, cb: this.cb }); }
    disconnect() {}
  },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => {
    const w = ctx.innerWidth;
    if (q.includes("prefers-reduced-motion: reduce")) return { matches: false, addEventListener() {} };
    if (q.includes("hover: none") || q.includes("pointer: coarse")) return { matches: false, addEventListener() {} };
    if (q.includes("max-width: 1000px")) return { matches: w <= 1000, addEventListener() {} };
    if (q.includes("max-width: 760px")) return { matches: w <= 760, addEventListener() {} };
    return { matches: true, addEventListener() {} };
  },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

function stepRaf(dtMs) {
  nowMs += dtMs;
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const r of batch) if (!r.cancelled) r.fn(nowMs);
}
function fireResizeOn(el) {
  for (const item of resizeCallbacks) {
    if (item.target === el) {
      item.cb([{ target: el, contentRect: { width: el.clientWidth, height: el.clientHeight } }]);
    }
  }
}

const marker = "  boot();\n})();";
const hook = [
  "  globalThis.__test = {",
  "    setView: (v) => { view = v; },",
  "    setSideCollapsed,",
  "    syncCalicoResizeBaseline: () => syncCalicoResizeBaseline(),",
  "    preserveCalicoChromeAnchor,",
  "    withCalicoStreamScrollAnchor,",
  "    renderRouterPendingBars,",
  "    setRouterPending: (r) => { sup.router = r; },",
  "    setStickBottom: (v) => { setCalicoBottomStick(!!v); },",
  "    getStickBottom: () => calicoStickBottom,",
  "    markProgBottom: () => { markProgrammaticScroll(90); noteCalicoProgScrollPos(viewScroller('calico'), true); },",
  "    consumeProg: () => consumeCalicoProgrammaticScroll(viewScroller('calico')),",
  "    setSuperScrollRAF: (id) => { superScrollRAF = id; },",
  "    getSuperScrollRAF: () => superScrollRAF,",
  "    rvHeightCache,",
  "  };",
  "  mountAppViewerIfRegistered();",
  "})();",
].join("\n");

assert.ok(appSrc.includes(marker), label + ": boot marker");
const viewerSrc = bundle.readWebAppViewerJS(".", "  Object.assign(globalThis.__test, { applyMermaidSvg, applyHtmlCardHeight });\n");
vm.runInNewContext(viewerSrc, ctx, { filename: "web/app-viewer.js" });
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: label });
const T = ctx.__test;
T.setView("calico");

function assertAnchor(top, message) {
  const drift = Math.abs(msgA.getBoundingClientRect().top - top);
  assert.ok(drift <= 2, label + ": " + message + ", drift " + drift + " CSS px");
}
// ─── Case 1: Scrolled-up sidebar collapse (stageCalicoClose) zero Frame-0 & T=240ms jump ───
ctx.innerWidth = 1440;
appEl.offsetWidth = 1440;
scTop = 101;
scroller.clientWidth = 1140;
scroller.clientHeight = 711;
scroller.scrollHeight = 4000;
scroller.scrollTop = 1800; // scrolled up, dist = 1489
T.setStickBottom(false);
T.syncCalicoResizeBaseline();

const screenYBefore = msgA.getBoundingClientRect().top; // 101 + (1860 - 1800) = 161
assert.equal(screenYBefore, 161);

// Simulate Frame-0 #crew (+38px) appearing on side-collapsed=true, and T=240ms widening on remove(is-side-closing)
const origToggle = appEl.classList.toggle;
appEl.classList.toggle = function(cls, f) {
  const r = origToggle.call(this, cls, f);
  if (cls === "side-collapsed" && f === true) {
    scTop = 139;
    scroller.clientHeight = 673;
  } else if (cls === "side-collapsed" && f === false) {
    scTop = 101;
    scroller.clientHeight = 711;
    scroller.clientWidth = 1140;
  }
  return r;
};
const origRemove = appEl.classList.remove;
appEl.classList.remove = function(...cs) {
  const r = origRemove.call(this, ...cs);
  if (cs.includes("is-side-closing")) {
    scroller.clientWidth = 1386; // widens after collapse glide ends
  }
  return r;
};

T.setSideCollapsed(true);
assert.equal(appEl.classList.contains("is-side-closing"), true, "Case 1: enters stageCalicoClose");
assertAnchor(screenYBefore, "sidebar collapse pins the visible message on the first frame");

// Advance past 240ms glide cleanup
stepRaf(16);
stepRaf(260);
assert.equal(appEl.classList.contains("is-side-closing"), false, "Case 1: T=240ms cleanup completed");
assert.equal(scroller.clientWidth, 1386, "Case 1: scroller widened at T=240ms");
assertAnchor(screenYBefore, "sidebar collapse preserves the anchor after the transition");

// CRITICAL REGRESSION: ResizeObserver fires on the very next frame BEFORE runDeferredTail!
fireResizeOn(scroller);
assertAnchor(screenYBefore, "next-frame ResizeObserver preserves the anchor");

appEl.classList.toggle = origToggle;
appEl.classList.remove = origRemove;

// ─── Case 2: Top chrome mutations (preserveCalicoChromeAnchor + renderRouterPendingBars) ───
scTop = 139;
scroller.clientHeight = 673;
scroller.scrollTop = 1838;
T.setStickBottom(false);
T.syncCalicoResizeBaseline();
const screenY2 = msgA.getBoundingClientRect().top; // 161

// Simulate async #crew finishExit() collapsing top chrome by -36px
T.preserveCalicoChromeAnchor(() => {
  scTop = 103;
  scroller.clientHeight = 709;
});
assertAnchor(screenY2, "top chrome collapse preserves the anchor");
// Subsequent ResizeObserver firing must not disturb scrollTop
fireResizeOn(scroller);
assertAnchor(screenY2, "ResizeObserver preserves the anchor after the chrome collapse");

// Seamless handover preserves the reading position.
pendingBar.hidden = true;
T.syncCalicoResizeBaseline();
const screenY2b = msgA.getBoundingClientRect().top;
T.setRouterPending({ alive: true, pending: true, status: "working" });
T.renderRouterPendingBars();
assert.equal(pendingBar.hidden, true, "Case 2b: #calico-pending-bar stays hidden during seamless handover");
assertAnchor(screenY2b, "router handover preserves the anchor");

// ─── Case 3: Async rich content anchoring (applyMermaidSvg & applyHtmlCardHeight) ───
// 3a. At bottom: tall Mermaid render pins bottom synchronously (0 stranded frames) and caches height
scroller.scrollHeight = 4000;
scroller.clientHeight = 709;
scroller.scrollTop = 3291; // exact bottom
T.setStickBottom(true);

const mCard = makeEl("m-card");
mCard.dataset.rvKind = "mermaid";
mCard.dataset.rvHash = "hash-m1";
mCard._closest = { "#super-thread": superThread };
const mStage = makeEl("m-stage");
mStage.offsetHeight = 520;
mCard._qs[".rv-mermaid-stage"] = mStage;
Object.defineProperty(mStage, "innerHTML", {
  configurable: true,
  get() { return this._html || ""; },
  set(v) {
    this._html = v;
    scroller.scrollHeight += 520; // tall SVG rendered inside stage
  },
});

T.applyMermaidSvg(mCard, "<svg></svg>", "light", "classic", "hash-m1");
assert.ok(scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop <= 2,
  label + ": Mermaid growth pins the tail in the same frame");
assert.equal(T.rvHeightCache.get("w:hash-m1"), 520, "Case 3a: Mermaid stage height cached in rvHeightCache");

// 3b. Scrolled up (WebKit overflow-anchor: none): above-viewport HTML card growing +300px shifts docY by +300px
scroller.scrollHeight = 4520;
scroller.scrollTop = 1800; // scrolled up
scTop = 103;
msgA.docY = 1860;
T.setStickBottom(false);
T.syncCalicoResizeBaseline();
const screenY3 = msgA.getBoundingClientRect().top; // 163

const hCard = makeEl("h-card");
hCard.dataset.rvKind = "html-code";
hCard.dataset.rvHash = "hash-h1";
hCard._closest = { "#super-thread": superThread };
const hStage = makeEl("h-stage");
const hIframe = makeEl("h-iframe");
hIframe.isConnected = true;
Object.defineProperty(hStage.style, "height", {
  configurable: true,
  get() { return this._h || ""; },
  set(v) {
    this._h = v;
    // Simulate card strictly above msgA growing by +300px under overflow-anchor: none
    scroller.scrollHeight += 300;
    msgA.docY += 300;
    msgB.docY += 300;
  },
});

T.applyHtmlCardHeight({ card: hCard, stage: hStage, iframe: hIframe, lastH: 140 }, 440);
assertAnchor(screenY3, "HTML code card growth above the viewport");
fireResizeOn(superThread);
assertAnchor(screenY3, "observer after synchronous HTML card compensation");

// The browser can apply the natural image size before firing either callback.
const img = makeEl("attachment", "IMG");
superThread.appendChild(img);
img.naturalWidth = 480;
img.naturalHeight = 220;
scroller.scrollHeight += 220;
msgA.docY += 220;
msgB.docY += 220;
superThread.dispatch("load", { target: img });
assertAnchor(screenY3, "image load uses the reading position from before intrinsic growth");
fireResizeOn(superThread);
assertAnchor(screenY3, "ResizeObserver after image load preserves the same anchor");

// ─── Case 4: consumeCalicoProgrammaticScroll upward escape & wheel canceling superScrollRAF ───
scroller.scrollHeight = 4820;
scroller.clientHeight = 709;
scroller.scrollTop = 4111; // at bottom
T.setStickBottom(true);
T.markProgBottom(); // sets programmaticScrollUntil = now + 90 and calicoProgScrollExpect = { atBottom: true, top: 4111 }
// User drags scrollbar / swipes upward 300px within the 90ms guard window
scroller.scrollTop = 3811;
assert.equal(T.consumeProg(), false, "Case 4a: large upward user scroll escapes programmatic scroll guard");

// Upward wheel cancels pending superScrollRAF
const fakeRafId = ctx.requestAnimationFrame(() => {});
T.setSuperScrollRAF(fakeRafId);
scroller.dispatch("wheel", { deltaY: -40 });
assert.equal(T.getSuperScrollRAF(), 0, "Case 4b: upward wheel cancels pending superScrollRAF");
assert.equal(T.getStickBottom(), false, "Case 4b: upward wheel releases calicoStickBottom");

// ─── Case 5: handleCalicoScrollResize simultaneous width + scTop change keeps pinScreen ───
scTop = 101;
scroller.clientWidth = 1140;
scroller.clientHeight = 711;
scroller.scrollHeight = 4820;
msgA.docY = 2160;
scroller.scrollTop = 2100;
T.setStickBottom(false);
T.syncCalicoResizeBaseline();
const screenY5 = msgA.getBoundingClientRect().top; // 161

// Both width AND scTop change at once (e.g. breakpoint crossing showing #crew)
scroller.clientWidth = 980;
scTop = 139;
scroller.clientHeight = 673;
fireResizeOn(scroller);
assertAnchor(screenY5, "simultaneous width and top shift");
}

runSuite(appSrc, "web/app.js");

console.log("OK: all main-chat jitter regression contracts passed");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("main-chat jitter regression contracts failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
