package calico

import (
	"path/filepath"
	"testing"
)

func TestWebMobileWorkerReturnFreezePrevention(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const quotaJsSrc = fs.readFileSync("web/quota.js", "utf8");

// ─── 1. Static HTML / CSS / JS Anti-Regression Contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  assert.ok(src.includes('id="file-view" data-drawer-kind="file" hidden inert'), name + " must mark initially hidden #file-view inert");
  assert.ok(src.includes('id="worker-drawer" data-drawer-kind="worker" hidden inert'), name + " must mark initially hidden #worker-drawer inert");
}

{
  const name = "web/app.css", src = cssSrc;
  // 1a) Closed/closing overlay drawers must immediately drop pointer-events at <=1180px and <=760px
  const peNoneMatches = src.match(/overscroll-behavior:\s*contain;\s*\n\s*pointer-events:\s*none;/g) || [];
  assert.ok(peNoneMatches.length >= 3, name + " must set pointer-events: none on closed/closing overlay drawers at <=1180px and <=760px");
  const hasWorkerOpenMatches = src.match(/\.app\.has-worker\s+\.workerpane\s*\{\s*transform:\s*translate3d\(0,\s*0,\s*0\);\s*pointer-events:\s*auto;\s*\}/g) || [];
  assert.ok(hasWorkerOpenMatches.length >= 2, name + " must enable pointer-events: auto ONLY on open .app.has-worker .workerpane at <=1180px and <=760px");

  // 1b) iOS Safari / WebKit PWA safety overrides against content-visibility: hidden hit-test ghost layers
  assert.ok(
    src.includes("@supports (-webkit-touch-callout: none)") &&
      /\.side-drawer\[hidden\]\s*\{\s*display:\s*none;\s*content-visibility:\s*visible;\s*\}/.test(src),
    name + " must tear down hidden fixed .side-drawer via display: none on iOS WebKit",
  );
  assert.ok(
    /#v-calico\.is-parked\s*\{\s*content-visibility:\s*visible;\s*visibility:\s*hidden;\s*opacity:\s*0;\s*pointer-events:\s*none;\s*\}/.test(src),
    name + " must avoid content-visibility: hidden hit-test lock on parked #v-calico under iOS WebKit",
  );
  assert.ok(
    /body\.show-main\s+\.main\s*\{\s*content-visibility:\s*visible;\s*visibility:\s*visible;\s*pointer-events:\s*auto;\s*\}/.test(src),
    name + " must keep mobile .main/.side toggle free of content-visibility: hidden lock under iOS WebKit",
  );
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes('zone.addEventListener("lostpointercapture"'), name + " bindDrawerSheetDrag must recover on lostpointercapture");
  assert.ok(src.includes('window.addEventListener?.("pointerup", onWinUp)') && src.includes('window.addEventListener?.("blur", onAbort)'), name + " bindDrawerSheetDrag must track window pointerup/cancel/blur during active drag");
  assert.ok(src.includes("closeWdMoreMenu({ immediate: true })"), name + " closing worker drawer must dismiss #wd-more-menu immediately without dangling top-layer close pin");
  assert.ok(src.includes("function reconcileMobileViewportAfterReturn()"), name + " must define reconcileMobileViewportAfterReturn for iOS scroll/viewport recovery");
  assert.ok(src.includes('"#super-input", "#input", "#x-input", "#wd-input"'), name + " syncVHConsumers must include #wd-input");
  assert.ok(src.includes("syncDrawerScrimsForViewport({ force: true })"), name + " visibilitychange/pageshow must force-heal orphaned drawer scrims");
}

{
  const name = "web/quota.js", src = quotaJsSrc;
  assert.ok(src.includes('zone.addEventListener("lostpointercapture"'), name + " quota mobile sheet drag must recover on lostpointercapture");
  assert.ok(src.includes('window.addEventListener?.("pointerup", onWinUp)') && src.includes('window.addEventListener?.("blur", onAbort)'), name + " quota mobile sheet drag must bind window pointerup/cancel/blur");
}

// ─── 2. Runtime Node VM Regression Tests (iPhone 390x844 iOS Safari WebKit) ───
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

let nowMs = 2000;
let rafSeq = 1, timerSeq = 1;
const rafQueue = [];
const timers = new Map();
const winListeners = new Map();
const docListeners = new Map();
let scrollToCalls = [];
let colOffsetReads = 0;

function flushRAF() {
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const item of batch) {
    if (!item.canceled) item.fn(nowMs);
  }
}
function advanceTimers(ms) {
  nowMs += ms;
  for (const [id, t] of [...timers.entries()]) {
    if (t.at <= nowMs) {
      timers.delete(id);
      t.fn();
    }
  }
}

let throwOnCapture = false;
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "", _popOpen = false;
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 390, clientHeight: 620, scrollWidth: 390, scrollHeight: 1200,
    offsetWidth: 390, offsetParent: {}, isConnected: true,
    dataset: {}, children: [], parentElement: null,
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", width: "", height: "", willChange: "", transition: "",
      top: "", right: "", left: "", bottom: "", position: "", margin: "", marginBottom: "",
      setProperty: (k, v) => { styles.set(k, String(v)); el.style[k] = String(v); },
      removeProperty: (k) => { styles.delete(k); delete el.style[k]; },
      getPropertyValue: (k) => styles.get(k) || "",
    },
    get offsetHeight() {
      if (id === "v-calico") colOffsetReads++;
      return 776;
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "class") el.className = String(v); },
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch: (type, ev = {}) => {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    setPointerCapture: () => { if (throwOnCapture) throw new Error("capture failed"); },
    showPopover: () => { _popOpen = true; },
    hidePopover: () => { _popOpen = false; },
    matches: (sel) => (sel === ":popover-open" ? _popOpen : false),
    _qs: {},
    querySelector: (sel) => (sel in el._qs ? el._qs[sel] : getEl(id + ":" + sel)),
    querySelectorAll: () => [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    append: () => {}, appendChild: (n) => n, removeChild: (n) => n,
    getBoundingClientRect: () => ({ top: 60, left: 180, right: 378, bottom: 260, width: 198, height: 200 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  const id = key.startsWith("#") ? key.slice(1) : key;
  if (!byId.has(key)) {
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    byId.set(key, el);
  }
  return byId.get(key);
};
for (const id of [
  "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
  "file-view", "file-scrim", "fv-handle", "fv-return",
  "thread-drawer", "thread-scrim", "td-handle", "td-body", "td-list", "td-return", "td-input", "td-send",
  "worker-drawer", "worker-scrim", "wd-handle", "wd-viewer", "wd-thread", "wd-live", "wd-screen", "wd-log", "wd-jump",
  "wd-title", "wd-status", "wd-bar", "wd-summary", "wd-summary-text", "wd-return", "wd-gone", "wd-more-btn", "wd-more-menu",
  "wd-mp-popout", "wd-close", "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-hint", "wd-mode-seg",
  "notes-pane", "notes-scrim", "np-handle", "np-head", "np-body",
  "v-auto", "v-devices", "v-prefs", "v-ext", "detail", "v-file",
]) {
  const el = getEl("#" + id);
  if (["file-view", "file-scrim", "thread-drawer", "thread-scrim", "worker-drawer", "worker-scrim", "wd-live", "wd-jump"].includes(id)) {
    el.hidden = true;
    if (["file-view", "thread-drawer", "worker-drawer"].includes(id)) el.inert = true;
  }
}
getEl("#notes-pane").classList.add("is-hidden");
getEl("#super-thread").parentElement = getEl("#v-calico");
const wdHead = makeEl("wd-head");
getEl("#worker-drawer")._qs[".wd-head"] = wdHead;

const doc = {
  documentElement: makeEl("html", "HTML"),
  head: makeEl("head", "HEAD"),
  body: makeEl("body", "BODY"),
  activeElement: null,
  hidden: false,
  visibilityState: "visible",
  hasFocus: () => true,
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  createElement: (tag) => makeEl("", tag),
  addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener: (t, fn) => { const arr = docListeners.get(t); if (arr) docListeners.set(t, arr.filter((f) => f !== fn)); },
  dispatch: (t, ev = {}) => {
    const e = { type: t, ...ev };
    for (const fn of [...(docListeners.get(t) || [])]) fn(e);
  },
};
doc.activeElement = doc.body;

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval: () => {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const r of rafQueue) if (r.id === id) r.canceled = true; },
  performance: { now: () => nowMs },
  innerWidth: 390, innerHeight: 844, devicePixelRatio: 3,
  scrollY: 0, scrollX: 0,
  scrollTo: (x, y) => { scrollToCalls.push([x, y]); ctx.scrollX = x; ctx.scrollY = y; },
  visualViewport: { height: 844, width: 390, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
  navigator: { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1", platform: "iPhone", maxTouchPoints: 5, clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:8080", href: "http://127.0.0.1:8080/#/calico", pathname: "/", search: "" },
  history: { state: { calicoIdx: 1 }, replaceState() {}, pushState() {}, back() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") || q.includes("max-width: 1180px") || q.includes("coarse") || q.includes("hover: none") || q.includes("no-preference"), addEventListener() {} }),
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLElement: { prototype: { popover: "auto" } },
  HTMLDialogElement: { prototype: {} },
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  getComputedStyle: () => ({ transitionDuration: "120ms", getPropertyValue: () => "" }),
  fetch: async () => ({ ok: true, json: async () => ({}), text: async () => "{}" }),
  addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener: (t, fn) => { const arr = winListeners.get(t); if (arr) winListeners.set(t, arr.filter((f) => f !== fn)); },
  dispatchEvent: () => true,
  dispatch: (t, ev = {}) => {
    const e = { type: t, ...ev };
    for (const fn of [...(winListeners.get(t) || [])]) fn(e);
  },
  document: doc,
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__freezeTest = {",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = s; },",
  "    setView: (v) => { view = v; },",
  "    getActiveWorkerKey: () => activeWorkerKey,",
  "    setRootVHPending: (vh) => { lastVH = vh; rootVHSyncTimer = 0; rootVHSyncPending = true; },",
  "    openWorkerDrawer, closeWorkerDrawer, closeWdMoreMenu, setCalicoParked, syncDrawerScrimsForViewport,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__freezeTest;

T.setView("calico");
T.setState({
  ok: true,
  machines: [{ id: "", name: "hub", home: "/tmp", local: true, online: true }],
  agents: [{ pane_id: "w5:p1", workspace_id: "w5", name: "wk-1", label: "Worker 1", kind: "codex", status: "working", is_agent: true, cwd: "/tmp" }],
  shells: [],
});
T.setSup({
  router: { alive: true, status: "idle", pane_id: "w1:p1", kind: "claude" },
  entries: [],
  workers: [{ name: "wk-1", label: "Worker 1", kind: "codex", cwd: "/tmp", pane_id: "w5:p1", status: "working" }],
});

const appEl = getEl("#app");
const colEl = getEl("#v-calico");
const wdDrawer = getEl("#worker-drawer");
const wdScrim = getEl("#worker-scrim");
const wdHandle = getEl("#wd-handle");
const wdMoreMenu = getEl("#wd-more-menu");

// ─── 2a) Drag down past threshold + lostpointercapture (NO pointerup) must dismiss cleanly with 0 invisible scrim stuck ───
T.openWorkerDrawer({ worker: "wk-1" });
flushRAF();
flushRAF();
assert.equal(appEl.classList.contains("has-worker"), true);
assert.equal(wdDrawer.hidden, false);

wdHandle.dispatch("pointerdown", { pointerId: 11, pointerType: "touch", clientX: 180, clientY: 80 });
wdHandle.dispatch("pointermove", { pointerId: 11, pointerType: "touch", clientX: 180, clientY: 520 });
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), true, "dragging active during swipe down");
assert.equal(wdScrim.style.opacity, "0", "scrim reached opacity: 0 when dragged past fade distance");

// Simulate iOS Safari dropping capture at bottom edge without pointerup
wdHandle.dispatch("lostpointercapture", { pointerId: 11, pointerType: "touch", clientX: 180, clientY: 520 });
assert.equal(wdDrawer.classList.contains("is-dragging"), false, "lostpointercapture must clear .is-dragging");
assert.equal(wdDrawer.style.transform, "", "lostpointercapture must clear inline transform");
assert.equal(wdScrim.classList.contains("is-dragging"), false, "lostpointercapture must clear scrim .is-dragging");
assert.equal(wdScrim.style.opacity, "", "lostpointercapture must clear scrim inline opacity");
assert.equal(appEl.classList.contains("has-worker"), false, "drag past threshold + lostpointercapture must complete close");
assert.equal(T.getActiveWorkerKey(), null, "activeWorkerKey cleared");
advanceTimers(320);
assert.equal(wdDrawer.hidden, true, "worker drawer hidden after settle");
assert.equal(wdDrawer.inert, true, "worker drawer inert after settle");
assert.equal(wdScrim.hidden, true, "worker scrim hidden after settle");

// ─── 2b) Off-zone window pointerup when setPointerCapture throws still dismisses cleanly ───
T.openWorkerDrawer({ worker: "wk-1" });
flushRAF();
flushRAF();
throwOnCapture = true;
wdHandle.dispatch("pointerdown", { pointerId: 12, pointerType: "touch", clientX: 180, clientY: 80 });
ctx.dispatch("pointermove", { pointerId: 12, pointerType: "touch", clientX: 180, clientY: 420 });
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), true);
ctx.dispatch("pointerup", { pointerId: 12, pointerType: "touch", clientX: 180, clientY: 420 });
throwOnCapture = false;
assert.equal(appEl.classList.contains("has-worker"), false, "window pointerup fallback dismisses drawer even when setPointerCapture throws");
assert.equal(wdDrawer.classList.contains("is-dragging"), false);
advanceTimers(320);
assert.equal(wdDrawer.hidden, true);
assert.equal(wdScrim.hidden, true);

// ─── 2c) Drag interrupted by window.blur or visibilitychange(hidden) clears .is-dragging without wedging scrim ───
T.openWorkerDrawer({ worker: "wk-1" });
flushRAF();
flushRAF();
wdHandle.dispatch("pointerdown", { pointerId: 13, pointerType: "touch", clientX: 180, clientY: 80 });
wdHandle.dispatch("pointermove", { pointerId: 13, pointerType: "touch", clientX: 180, clientY: 160 });
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), true);
ctx.dispatch("blur");
assert.equal(wdDrawer.classList.contains("is-dragging"), false, "window blur aborts drag cleanly");
assert.equal(wdDrawer.style.transform, "", "window blur clears inline transform");
assert.equal(wdScrim.style.opacity, "", "window blur clears inline scrim opacity");

// ─── 2d) Closing worker drawer with #wd-more-menu open clears popover immediately without dangling close-pin ───
wdMoreMenu.showPopover();
assert.equal(wdMoreMenu.matches(":popover-open"), true);
T.closeWorkerDrawer({ immediate: true });
assert.equal(wdMoreMenu.matches(":popover-open"), false, "closeWorkerDrawer hides open #wd-more-menu");
assert.equal(Boolean(wdMoreMenu._closePin), false, "closeWorkerDrawer({immediate}) must not leave a dangling close pin on #wd-more-menu");
assert.equal(wdDrawer.hidden, true);
assert.equal(wdScrim.hidden, true);

// ─── 2e) Reopening during 280ms close timer is NOT clobbered by stale hideNow() ───
T.openWorkerDrawer({ worker: "wk-1" });
flushRAF();
flushRAF();
T.closeWorkerDrawer();
assert.equal(appEl.classList.contains("has-worker"), false);
advanceTimers(100);
T.openWorkerDrawer({ worker: "wk-1" });
assert.equal(appEl.classList.contains("has-worker"), true);
advanceTimers(300);
assert.equal(wdDrawer.hidden, false, "reopened worker drawer stays open past stale close timer window");
assert.equal(wdScrim.hidden, false, "reopened worker scrim stays open");

// ─── 2f) Orphaned unhidden drawer/scrim after suspended timer is self-healed on visibilitychange/pageshow ───
T.closeWorkerDrawer();
assert.equal(appEl.classList.contains("has-worker"), false);
assert.equal(wdDrawer.hidden, false, "before 280ms timer fires, drawer is mid-close");
assert.equal(wdScrim.hidden, false, "before 280ms timer fires, scrim is mid-close");
// Simulate iOS returning from background / bfcache resume while close timer was suspended
doc.hidden = false;
doc.dispatch("visibilitychange");
assert.equal(wdDrawer.hidden, true, "visibilitychange resume heals orphaned closing #worker-drawer");
assert.equal(wdDrawer.inert, true, "visibilitychange resume restores inert=true on #worker-drawer");
assert.equal(wdScrim.hidden, true, "visibilitychange resume hides orphaned #worker-scrim");

// ─── 2g) Unparking #v-calico on iOS WebKit flushes hit-test geometry & resets stale window.scrollY ───
T.setCalicoParked(false); // mark mounted in #/calico
scrollToCalls = [];
colOffsetReads = 0;
ctx.scrollY = 128;
T.setCalicoParked(true);
assert.equal(colEl.classList.contains("is-parked"), true);
T.setCalicoParked(false);
assert.equal(colEl.classList.contains("is-parked"), false);
assert.equal(colEl.inert, false);
assert.ok(colOffsetReads >= 1, "iOS WebKit unpark forces layout/hit-test refresh via offsetHeight");
assert.equal(ctx.scrollY, 0, "iOS WebKit return resets stale window.scrollY to 0");
assert.ok(scrollToCalls.some(([x, y]) => x === 0 && y === 0), "window.scrollTo(0, 0) called on return");

// ─── 2h) Deferred rootVHSyncPending (without timer) flushes onto #worker-drawer and #wd-input on open ───
T.setRootVHPending("612px");
T.openWorkerDrawer({ worker: "wk-1" });
assert.equal(wdDrawer.style.getPropertyValue("--vh"), "612px", "openWorkerDrawer flushes rootVHSyncPending onto #worker-drawer");
assert.equal(getEl("#wd-input").style.getPropertyValue("--vh"), "612px", "syncVHConsumers updates #wd-input --vh");
T.closeWorkerDrawer({ immediate: true });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("mobile worker return freeze regression test failed: %v\n%s", err, out)
	}
}
