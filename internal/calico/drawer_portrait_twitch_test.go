package calico

import (
	"path/filepath"
	"testing"
)

func TestWebDrawerPortraitZeroTwitchContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS & JS Sync Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    src.includes(".app.has-drawer.is-drawer-opening")
      && src.includes(".app.has-worker.is-drawer-opening")
      && src.includes(".app.has-file.is-drawer-opening")
      && src.includes(".app.has-thread.is-drawer-opening"),
    name + " must stage grid-template-columns for every drawer class before .has-drawer toggles",
  );
  assert.ok(
    src.includes(".app.drawer-wide .head-text-btn:not(.notes-head-btn)")
      && src.includes(".app.has-thread.thread-wide .head-text-btn:not(.notes-head-btn)")
      && src.includes(".app.has-thread .head-text-btn:not(.notes-head-btn)"),
    name + " must exclude .notes-head-btn from wide/thread padding shrink to prevent Frame-0 headActs reversal",
  );
  assert.ok(
    src.includes("@container calico-top (inline-size < 340px)")
      && src.includes(".app:not(.has-drawer) .head-text-btn.notes-head-btn"),
    name + " must scope <340px notes-head-btn compaction to :not(.has-drawer) so 1320px wide drawer never shrinks header width",
  );
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes("const WD_MOBILE_TAIL_GROUPS = 8;")
      && src.includes("function wdMobileTailGroups(")
      && src.includes("const fillViewportTail =")
      && src.includes("el._fillViewportTail = fillViewportTail"),
    name + " must include height-scaled tail window and viewport-fill backfill guard",
  );
  assert.ok(
    src.includes("function preStageDesktopDrawer(")
      && src.includes("_toastTopOffsetDeferred"),
    name + " must pre-stage desktop drawer grid before .has-worker and defer toast reflow during glides",
  );
  assert.ok(
    !src.includes("0.9 + 0.1 * e"),
    name + " must not dip desktop drawer opacity from 1.0 to 0.9 on Frame 1 during open",
  );
}

// ─── 2. Runtime VM Harness ───
function makeClassList(onAdd) {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => {
      if (!c) return;
      if (onAdd) onAdd(c, set);
      set.add(c);
    }),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) {
        if (onAdd) onAdd(c, set);
        set.add(c);
      } else {
        set.delete(c);
      }
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

let mockNow = 1000;
let rafSeq = 0;
let rafQueue = [];
let timerSeq = 0;
let timerQueue = [];

function makeEl(id = "", tagName = "DIV", onClassAdd = null) {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 480, clientHeight: 720, scrollWidth: 480, scrollHeight: 720,
    offsetWidth: 480, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    dataset: {}, children: [], parentElement: null,
    classList: makeClassList(onClassAdd),
    _qs: {}, _qsa: {},
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "", willChange: "", overflowAnchor: "",
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
    },
    get innerHTML() { return _html; },
    set innerHTML(v) {
      _html = String(v);
      if (el._onHtmlChange) el._onHtmlChange(_html);
    },
    insertAdjacentHTML(pos, html) {
      _html = pos === "afterbegin" ? String(html) + _html : _html + String(html);
      if (el._onHtmlChange) el._onHtmlChange(_html);
    },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    get lastElementChild() { return el.children[el.children.length - 1] || null; },
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "title") el.title = String(v); if (k === "href") el.href = String(v); },
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : ""),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    querySelector: (sel) => {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll: (sel) => el._qsa[sel] || [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    setPointerCapture: () => {},
    append: () => {},
    appendChild: (c) => { c.parentElement = el; el.children.push(c); return c; },
    remove: () => {},
    getBoundingClientRect: () => ({ top: 0, bottom: 58, left: 0, right: el.clientWidth, width: el.clientWidth, height: 58 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
let hasWorkerAddOrder = null;
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const onAdd = sel === "#app"
      ? (cls, set) => {
          if (cls === "has-worker") {
            hasWorkerAddOrder = {
              hadOpeningStage: set.has("is-drawer-opening"),
              stageW: bySel.get("#app")?.style?.getPropertyValue("--drawer-stage-w") || "",
            };
          }
        }
      : null;
    const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel, "DIV", onAdd);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};

for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl(".side").offsetWidth = 300;

const calicoViewer = getEl("#v-calico .viewer");
calicoViewer.clientWidth = 1140;
calicoViewer.offsetWidth = 1140;
calicoViewer.clientHeight = 2400;
calicoViewer.scrollHeight = 5000;
calicoViewer.scrollTop = 2600;
getEl("#v-calico")._qs[".viewer"] = calicoViewer;
getEl("#v-calico")._qs[".calico-top"] = getEl("#v-calico .calico-top");
getEl("#v-calico")._qs[".d-head-acts"] = getEl("#v-calico .d-head-acts");

let toastTopRectReads = 0;
getEl("#v-calico .calico-top").getBoundingClientRect = () => {
  toastTopRectReads++;
  return { top: 0, bottom: 92, left: 300, right: 1440, width: 1140, height: 92 };
};

// Track turn count -> simulated scrollHeight on #wd-thread (each turn = 50px tall)
const wdThread = getEl("#wd-thread");
wdThread._onHtmlChange = (html) => {
  const turns = (html.match(/class="turn\b/g) || []).length;
  wdThread.scrollHeight = Math.max(wdThread.clientHeight, turns * 50);
  wdThread._turnCount = turns;
};

const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms) => { const id = ++timerSeq; timerQueue.push({ id, fn, ms: ms || 0 }); return id; },
  clearTimeout: (id) => { timerQueue = timerQueue.filter((t) => t.id !== id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQueue.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 2560,
  visualViewport: { height: 2560, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "portrait-uuid" },
  performance: { now: () => mockNow },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class {
    constructor(url) { this.url = String(url); this._ls = new Map(); }
    addEventListener(t, fn) { if (!this._ls.has(t)) this._ls.set(t, []); this._ls.get(t).push(fn); }
    close() {}
  },
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "" }),
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1px") || q.includes("hover: hover") || q.includes("pointer: fine"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  getSelection: () => ({ toString: () => "" }),
  getComputedStyle: () => ({ getPropertyValue: () => "", paddingLeft: "0", paddingRight: "0" }),
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    title: "Calico", hidden: false, visibilityState: "visible", activeElement: null,
    querySelector: (sel) => getEl(sel),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  },
};
ctx.window = ctx;
ctx.self = ctx;
ctx.globalThis = ctx;

vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const patchedApp = appSrc.replace(
  /boot\(\);\s*\n\}\)\(\);\s*$/,
  "  globalThis.__test = {\n" +
    "    wdMobileTailGroups,\n" +
    "    mountWdThread,\n" +
    "    openWorkerDrawer,\n" +
    "    closeWorkerDrawer,\n" +
    "    runDesktopDrawerGlide,\n" +
    "    finishDrawerGlide,\n" +
    "    syncNotebookVisibility,\n" +
    "    syncToastTopOffset,\n" +
    "    setUnifiedDrawerWide,\n" +
    "    isLayoutGliding,\n" +
    "    getCalicoLayoutLock: () => calicoLayoutLock,\n" +
    "    setView: (v) => { view = v; },\n" +
    "    setState: (s) => { state = s; },\n" +
    "    setSup: (s) => { sup = s; },\n" +
    "  };\n})();\n",
);
assert.notEqual(patchedApp, appSrc, "failed to hook test exports");
vm.runInContext(patchedApp, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function flushOneRAF(dtMs = 16.67) {
  mockNow += dtMs;
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const item of batch) item.fn(mockNow);
}

// ─── Test 1: Height-scaled wdMobileTailGroups across portrait & mobile viewports ───
const heightCases = [
  [390, 844, 8],
  [1194, 834, 8],
  [768, 1024, 12],
  [900, 1600, 19],
  [1080, 1920, 22],
  [1200, 1920, 22],
  [1440, 2560, 30],
];
for (const [w, h, want] of heightCases) {
  ctx.innerWidth = w;
  ctx.innerHeight = h;
  assert.equal(T.wdMobileTailGroups(), want, "wdMobileTailGroups(" + w + "x" + h + ")");
}

// ─── Test 2: Tall portrait 1080x1920 fillViewportTail eliminates blank-half backfill jump ───
ctx.innerWidth = 1080;
ctx.innerHeight = 1920;
wdThread.clientHeight = 1811;
wdThread.scrollHeight = 1811;
wdThread.scrollTop = 0;
const short40Msgs = [];
for (let i = 1; i <= 40; i++) {
  short40Msgs.push({ kind: "user", text: "Step " + i });
  short40Msgs.push({ kind: "assistant", text: "Done " + i });
}
// Case 2a: Cold mount (!skipSyncScroll) synchronously fills > clientHeight before stick
wdThread._sig = "";
wdThread._chunking = false;
wdThread._backfilling = false;
T.mountWdThread(short40Msgs, "empty", { cacheKey: "p:short40", rawSig: "s40", allowReveal: true });
assert.ok(
  wdThread.scrollHeight > wdThread.clientHeight + 24,
  "1080x1920 cold short40 mount must synchronously fill viewport tail (" + wdThread.scrollHeight + " <= " + wdThread.clientHeight + ")",
);
assert.ok(wdThread._turnCount >= 38, "expected >=38 short turns mounted to overflow 1811px viewport, got " + wdThread._turnCount);

// Case 2b: Warm prep mount (is-sheet-prep offscreen) fills viewport in _onPrepFrame BEFORE slide starts
const wdDrawer = getEl("#worker-drawer");
wdDrawer.classList.add("is-sheet-prep");
wdThread._sig = "";
wdThread._chunking = false;
wdThread._backfilling = false;
wdThread.scrollHeight = 1811;
wdThread.scrollTop = 0;
T.mountWdThread(short40Msgs, "empty", { cacheKey: "p:short40w", rawSig: "s40w", allowReveal: false });
assert.equal(wdThread._turnCount, 22, "Frame-0 prep paints height-scaled tail window without sync layout read");
assert.equal(typeof wdDrawer._onPrepFrame, "function", "prep frame callback registered");
wdDrawer._onPrepFrame();
assert.ok(
  wdThread.scrollHeight > wdThread.clientHeight + 24,
  "offscreen _onPrepFrame must fill tall portrait viewport before slide starts (" + wdThread.scrollHeight + " <= " + wdThread.clientHeight + ")",
);
assert.ok(wdThread.scrollTop > 0, "offscreen _onPrepFrame pins scrollTop to bottom before slide starts");
wdDrawer.classList.remove("is-sheet-prep");

// ─── Test 3: 1440x2560 pre-staging BEFORE .has-worker + zero synchronous Toast reflow ───
ctx.innerWidth = 1440;
ctx.innerHeight = 2560;
T.setView("calico");
T.setState({
  agents: [{ pane_id: "w2:p1", name: "worker-a", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }],
  shells: [],
  machines: [],
});
T.setSup({
  workers: [{ name: "worker-a", kind: "claude", status: "working", pane_id: "w2:p1", task: "Portrait check" }],
});
// Open wide notes first (default on >=1360px) and mount a visible toast child
T.syncNotebookVisibility({ immediate: true });
assert.equal(ctx.document.body.classList.contains("calico-has-notes"), true, "1440x2560 wide notes active before click");
const toastHost = getEl("#toasts");
toastHost.appendChild(makeEl("t1"));
toastTopRectReads = 0;
hasWorkerAddOrder = null;
rafQueue = [];

T.setUnifiedDrawerWide(true);
T.openWorkerDrawer({ worker: "worker-a", paneId: "w2:p1" });

assert.deepEqual(
  hasWorkerAddOrder,
  { hadOpeningStage: true, stageW: "0px" },
  "1440x2560 openWorkerDrawer must pre-stage is-drawer-opening + --drawer-stage-w:0px BEFORE adding has-worker",
);
assert.equal(
  toastTopRectReads,
  0,
  "syncToastTopOffset must NOT force synchronous layout reflow while drawer glide is staged/active",
);
assert.equal(T.isLayoutGliding(), true, "desktop portrait >=1281px starts GPU glide");
assert.ok(
  T.getCalicoLayoutLock() && T.getCalicoLayoutLock().snap,
  "glided openWorkerDrawer arms calicoLayoutLock for the full glide duration",
);

// ─── Test 4: Monotonic 60fps geometry + zero opacity dip on open, clean toast flush on settle ───
const parseTx = (tr) => {
  const m = String(tr || "").match(/translate3d\(([-\d.]+)px/);
  return m ? parseFloat(m[1]) : 0;
};
const drawerXs = [parseTx(wdDrawer.style.transform)];
const headActsXs = [parseTx(getEl("#v-calico .d-head-acts").style.transform)];
const threadXs = [parseTx(getEl("#super-thread").style.transform)];
assert.equal(wdDrawer.style.opacity, "", "Frame 0 open drawer must not touch opacity (stays solid 1.0)");

let guard = 0;
while (T.isLayoutGliding() && guard++ < 40) {
  flushOneRAF(16.67);
  if (T.isLayoutGliding()) {
    assert.ok(T.getCalicoLayoutLock(), "calicoLayoutLock must remain armed throughout mid-glide frames instead of expiring at Frame 1");
    assert.equal(wdDrawer.style.opacity, "", "mid-glide open drawer must stay solid opacity 1.0 (zero 1->0.929 dip)");
    drawerXs.push(parseTx(wdDrawer.style.transform));
    headActsXs.push(parseTx(getEl("#v-calico .d-head-acts").style.transform));
    threadXs.push(parseTx(getEl("#super-thread").style.transform));
  }
}
assert.equal(T.isLayoutGliding(), false, "open glide settled cleanly");
assert.equal(T.getCalicoLayoutLock(), null, "glide cleanup atomically releases calicoLayoutLock once grid track settles");
assert.ok(drawerXs.length >= 10, "expected >=10 animation frames, got " + drawerXs.length);
for (let i = 1; i < drawerXs.length; i++) {
  assert.ok(drawerXs[i] <= drawerXs[i - 1] + 0.01, "drawer X must move monotonically left: " + drawerXs[i - 1] + " -> " + drawerXs[i]);
  assert.ok(headActsXs[i] <= headActsXs[i - 1] + 0.01, "headActs X must move monotonically left: " + headActsXs[i - 1] + " -> " + headActsXs[i]);
  assert.ok(threadXs[i] <= threadXs[i - 1] + 0.01, "thread X must move monotonically left: " + threadXs[i - 1] + " -> " + threadXs[i]);
}
assert.equal(getEl("#app").classList.contains("is-drawer-opening"), false, "glide cleanup removes is-drawer-opening");
assert.equal(toastTopRectReads, 1, "deferred syncToastTopOffset flushes exactly once after glide lands");

// Close glide still fades smoothly and keeps layout lock armed until settle
rafQueue = [];
T.closeWorkerDrawer();
assert.equal(T.isLayoutGliding(), true, "desktop close starts GPU glide");
assert.ok(T.getCalicoLayoutLock(), "glided close keeps layout lock armed through glide");
const closeOps = [];
let cGuard = 0;
while (T.isLayoutGliding() && cGuard++ < 40) {
  flushOneRAF(16.67);
  if (T.isLayoutGliding() && wdDrawer.style.opacity) closeOps.push(parseFloat(wdDrawer.style.opacity));
}
assert.equal(T.getCalicoLayoutLock(), null, "close glide cleanup releases layout lock atomically");
assert.ok(closeOps.length >= 5 && closeOps[closeOps.length - 1] < closeOps[0], "desktop close fades drawer smoothly");

// ─── Test 5: Overlay portrait viewports (900x1600, 1080x1920, 1200x1920) & mobile 390x844 stay pure overlay ───
for (const [w, h] of [[900, 1600], [1080, 1920], [1200, 1920], [390, 844]]) {
  ctx.innerWidth = w;
  ctx.innerHeight = h;
  wdDrawer.hidden = true;
  rafQueue = [];
  T.openWorkerDrawer({ worker: "worker-a", paneId: "w2:p1" });
  assert.equal(getEl("#app").classList.contains("is-drawer-opening"), false, w + "x" + h + " must never stage desktop 3-col glide");
  assert.equal(T.isLayoutGliding(), false, w + "x" + h + " must stay pure GPU overlay sheet");
  T.closeWorkerDrawer({ immediate: true });
}

console.log("drawer portrait zero-twitch contracts ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("drawer portrait zero-twitch test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
