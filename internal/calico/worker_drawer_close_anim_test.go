package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerDrawerCloseAnimContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS & JS Contracts (#t24088) ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    /\.side-drawer\.is-closing\s*\{[^}]*backface-visibility:\s*hidden;[^}]*will-change:\s*transform,\s*opacity;/.test(src),
    name + " desktop .side-drawer.is-closing must declare backface-visibility: hidden and pure-GPU will-change",
  );
  assert.ok(
    (src.includes(".side-drawer.is-closing .thread-skel .sk")
      || /\.side-drawer\.is-closing\s*:is\([^)]*\.thread-skel \.sk[^)]*\.tl-step\.is-running \.tl-line::after[^)]*\)\s*\{\s*animation-play-state:\s*paused !important;/.test(src))
      && (src.includes(".side-drawer.is-closing .tl-step.is-running .tl-line::after")
        || /\.side-drawer\.is-closing\s*:is\([^)]*\.tl-step\.is-running \.tl-line::after[^)]*\)/.test(src))
      && src.includes("animation-play-state: paused !important;"),
    name + " desktop .side-drawer.is-closing must pause ambient animations during glide",
  );
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function easeOutSheetClose("), name + " must declare easeOutSheetClose");
  assert.ok(
    src.includes("isCloseGlide ? easeOutSheetClose(p) : easeOutSilk(p)"),
    name + " desktop close glide must use easeOutSheetClose curve",
  );
  assert.ok(
    src.includes("Math.max(0, 1 - Math.pow(p, 1.15))"),
    name + " desktop close glide must fade opacity smoothly 1->0",
  );
  const closeFnIdx = src.indexOf("function playOverlaySheetClose(");
  assert.ok(closeFnIdx >= 0, name + " must declare playOverlaySheetClose");
  const closeFnBody = src.slice(closeFnIdx, src.indexOf("function clearMobileSheetOpen(", closeFnIdx));
  assert.ok(
    !closeFnBody.includes('addEventListener?.("transitioncancel"')
      && !closeFnBody.includes('addEventListener("transitioncancel"'),
    name + " playOverlaySheetClose must not settle on transitioncancel",
  );
  assert.ok(
    src.includes("closeWorkerDrawer({ dismissAll: true })"),
    name + " handleWdLiveEnded must dismiss with full GPU close animation",
  );
  assert.ok(
    src.includes("entry?.kind === \"notes\" && isWideNotesViewport() && !opts.immediate"),
    name + " popDrawerReturnStack must animate wide-desktop return to floating notes",
  );
}

// ─── 2. Runtime VM Harness Factory ───
function createEnv(opts) {
  const { width, height, finePointer = true, reducedMotion = false } = opts;
  let mockNow = 1000;
  let rafSeq = 0;
  let rafQueue = [];
  let timerSeq = 0;
  let timerQueue = [];
  const esInstances = [];
  const docListeners = new Map();
  const winListeners = new Map();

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
      hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
      title: "", href: "", className: "",
      scrollTop: 0, scrollLeft: 0, clientWidth: Math.min(480, width), clientHeight: height - 80,
      scrollWidth: Math.min(480, width), scrollHeight: height,
      offsetWidth: Math.min(480, width), offsetHeight: 48, offsetLeft: 0, offsetParent: {}, isConnected: true,
      dataset: {}, children: [], parentElement: null,
      classList: makeClassList(),
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", width: "", height: "", willChange: "", overflowAnchor: "",
        setProperty: (k, v) => styles.set(k, String(v)),
        removeProperty: (k) => styles.delete(k),
        getPropertyValue: (k) => styles.get(k) || "",
      },
      get innerHTML() { return _html; },
      set innerHTML(v) { _html = String(v); },
      get textContent() { return _text; },
      set textContent(v) { _text = String(v); },
      get childElementCount() { return el.children.length || (_html ? 1 : 0); },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : ""),
      removeAttribute: (k) => attrs.delete(k),
      hasAttribute: (k) => attrs.has(k),
      addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener: (t, fn) => { const a = listeners.get(t); if (a) listeners.set(t, a.filter((f) => f !== fn)); },
      dispatch: (type, ev = {}) => {
        const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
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
      append: (...xs) => xs.forEach((x) => { if (x && typeof x === "object") { x.parentElement = el; el.children.push(x); } }),
      appendChild: (c) => { c.parentElement = el; el.children.push(c); return c; },
      remove: () => {},
      matches: () => false,
      getBoundingClientRect: () => ({ top: 0, bottom: 56, left: 0, right: el.clientWidth, width: el.clientWidth, height: 56 }),
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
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
  getEl("#file-scrim").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#worker-scrim").hidden = true;
  getEl("#wd-live").hidden = true;
  getEl("#wd-gone").hidden = true;
  getEl(".side").offsetWidth = finePointer && width > 1000 ? 300 : 0;

  const calicoViewer = getEl("#v-calico .viewer");
  calicoViewer.clientWidth = Math.max(320, width - (finePointer && width > 1000 ? 300 : 0));
  calicoViewer.offsetWidth = calicoViewer.clientWidth;
  calicoViewer.clientHeight = height - 100;
  calicoViewer.scrollHeight = 3000;
  calicoViewer.scrollTop = 2000;
  getEl("#v-calico")._qs[".viewer"] = calicoViewer;
  getEl("#v-calico")._qs[".calico-top"] = getEl("#v-calico .calico-top");
  getEl("#v-calico")._qs[".d-head-acts"] = getEl("#v-calico .d-head-acts");

  const storage = new Map();
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn, ms) => {
      const id = ++timerSeq;
      timerQueue.push({ id, fn, at: mockNow + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout: (id) => { timerQueue = timerQueue.filter((t) => t.id !== id); },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState(s) { this.state = s; }, replaceState(s) { this.state = s; }, back() {} },
    navigator: { platform: finePointer ? "MacIntel" : "iPhone", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    visualViewport: { height, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "wd-close-anim-uuid" },
    performance: { now: () => mockNow },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class {
      constructor(url) { this.url = String(url); this._ls = new Map(); esInstances.push(this); }
      addEventListener(t, fn) { if (!this._ls.has(t)) this._ls.set(t, []); this._ls.get(t).push(fn); }
      dispatch(t, data = "{}") { for (const fn of [...(this._ls.get(t) || [])]) fn({ type: t, data }); }
      close() { this.closed = true; }
    },
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, messages: [], tasks: [], artifacts: [], timers: [] }), text: async () => "" }),
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => {
      let matches = false;
      if (q.includes("prefers-reduced-motion: reduce")) matches = !!reducedMotion;
      else if (q.includes("min-width: 1px")) matches = true;
      else if (q.includes("min-width: 1281px") && q.includes("hover: hover") && q.includes("pointer: fine")) matches = finePointer && width >= 1281;
      else if (q.includes("hover: hover")) matches = !!finePointer;
      else if (q.includes("pointer: fine")) matches = !!finePointer;
      else if (q.includes("hover: none") || q.includes("pointer: coarse")) matches = !finePointer;
      else if (q.includes("max-width: 760px")) matches = width <= 760;
      else if (q.includes("max-width: 1000px")) matches = width <= 1000;
      else if (q.includes("max-width: 1280px")) matches = width <= 1280;
      return { matches, addEventListener() {}, removeEventListener() {}, dispatchEvent() {} };
    },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const a = winListeners.get(t); if (a) winListeners.set(t, a.filter((f) => f !== fn)); },
    dispatchEvent(e) { for (const fn of [...(winListeners.get(e.type) || [])]) fn(e); },
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    getComputedStyle: () => ({ getPropertyValue: () => "", paddingLeft: "0", paddingRight: "0" }),
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body: makeEl("body", "BODY"),
      title: "Calico", hidden: false, visibilityState: "visible", activeElement: null,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag.toUpperCase()),
      createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener(t, fn) { const a = docListeners.get(t); if (a) docListeners.set(t, a.filter((f) => f !== fn)); },
      dispatch(type, ev = {}) {
        const e = { type, target: null, preventDefault() {}, stopPropagation() {}, ...ev };
        for (const fn of [...(docListeners.get(type) || [])]) fn(e);
        return e;
      },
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
      "    setView: (v) => { view = v; },\n" +
      "    setState: (s) => { state = s; },\n" +
      "    setSup: (s) => { sup = normSup(s); },\n" +
      "    setNotebookData: (d) => { notebookData = d; },\n" +
      "    setSidePaneOverlay: (v) => { sidePaneOverlay = v; },\n" +
      "    getNotesOpen: () => notesOpen,\n" +
      "    getActiveWorkerKey: () => activeWorkerKey,\n" +
      "    getReturnStack: () => drawerReturnStack.map((x) => ({ ...x })),\n" +
      "    wdLiveCache,\n" +
      "    openWorkerDrawer,\n" +
      "    closeWorkerDrawer,\n" +
      "    syncWorkerDrawerMeta,\n" +
      "    drawWdLive,\n" +
      "    syncNotebookVisibility,\n" +
      "    syncDrawerScrimsForViewport,\n" +
      "    isLayoutGliding,\n" +
      "    easeOutSheetClose,\n" +
      "  };\n})();\n",
  );
  assert.notEqual(patchedApp, appSrc, "failed to hook test exports");
  vm.runInContext(patchedApp, ctx, { filename: "web/app.js" });

  function stepRAF(dtMs = 16.67) {
    mockNow += dtMs;
    const batch = rafQueue.splice(0, rafQueue.length);
    for (const item of batch) item.fn(mockNow);
  }
  function advanceTimers(ms) {
    mockNow += ms;
    let progressed = true;
    while (progressed) {
      progressed = false;
      const due = timerQueue.filter((t) => t.at <= mockNow).sort((a, b) => a.at - b.at);
      if (due.length) {
        const next = due[0];
        timerQueue = timerQueue.filter((t) => t.id !== next.id);
        next.fn();
        progressed = true;
      }
    }
  }
  return { ctx, T: ctx.__test, getEl, esInstances, stepRAF, advanceTimers };
}

function seedLiveWorkers(T) {
  T.setView("calico");
  T.setState({
    agents: [
      { pane_id: "p-w1", name: "wk-alpha", label: "修动画", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/demo" },
      { pane_id: "p-w2", name: "wk-beta", label: "跑测试", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" },
    ],
    shells: [],
    machines: [],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-alpha", label: "修动画", pane_id: "p-w1", status: "working", task: "修关闭动画", ended: false },
      { name: "wk-beta", label: "跑测试", pane_id: "p-w2", status: "working", task: "跑回归测试", ended: false },
    ],
    entries: [],
  });
  T.setNotebookData({
    date: "2026-12-03",
    tasks: [{ id: "t1", title: "修关闭动画", worker: "wk-alpha", tone: "live" }],
    artifacts: [],
    timers: [],
  });
}

// ─── 3. Desktop 1440x900: Notes-origin close, Esc, Double-close, Scrim-sync, Worker End ───
{
  const { ctx, T, getEl, esInstances, stepRAF } = createEnv({ width: 1440, height: 900, finePointer: true });
  seedLiveWorkers(T);
  const wdDrawer = getEl("#worker-drawer");
  const notesPane = getEl("#notes-pane");
  const npBody = getEl("#np-body");
  T.syncNotebookVisibility({ immediate: true });
  npBody.scrollTop = 144;
  assert.equal(T.getNotesOpen(), true, "wide desktop notes open initially");

  // 3a) Open Worker from wide #notes-pane -> click #wd-close must play full 240ms GPU close glide (NOT 0ms snap)
  T.openWorkerDrawer({ worker: "wk-alpha", returnTo: { kind: "notes", tab: "notes", scrollTop: 144 } });
  for (let i = 0; i < 18; i++) stepRAF(16.67);
  assert.equal(wdDrawer.hidden, false);
  assert.equal(T.getReturnStack().length, 1);

  getEl("#wd-close").dispatch("click");
  assert.equal(wdDrawer.hidden, false, "wide desktop closing worker opened from notes must NOT snap hidden on Frame 0");
  assert.equal(wdDrawer.classList.contains("is-closing"), true, "wide desktop close must enter .is-closing glide");
  assert.equal(T.getNotesOpen(), true, "floating notes restores alongside close glide");
  assert.equal(notesPane.classList.contains("is-handoff-in"), true, "floating notes plays baton handoff");
  assert.equal(T.getReturnStack().length, 0, "return stack popped cleanly");

  // Sample RAF frames: Frame 1 must not teleport off-screen, X increases monotonically, opacity fades smoothly 1 -> 0
  const xs = [];
  const ops = [];
  for (let i = 0; i < 20; i++) {
    stepRAF(16.67);
    if (!wdDrawer.hidden) {
      const m = /translate3d\(([-\d.]+)px/.exec(wdDrawer.style.transform || "");
      if (m) xs.push(parseFloat(m[1]));
      if (wdDrawer.style.opacity !== "") ops.push(parseFloat(wdDrawer.style.opacity));
    }
    // 3b) Re-entrant double close & non-force syncDrawerScrimsForViewport mid-glide must NEVER snap hidden
    if (i === 2) {
      T.closeWorkerDrawer();
      ctx.document.dispatch("keydown", { key: "Escape" });
      T.syncDrawerScrimsForViewport();
      assert.equal(wdDrawer.hidden, false, "double-close and non-force scrim sync mid-glide must not snap hidden");
      assert.equal(wdDrawer.classList.contains("is-closing"), true, "glide remains active after re-entrant close");
    }
  }
  assert.ok(xs.length >= 10, "expected >=10 desktop close glide frames, got " + xs.length);
  assert.ok(xs[0] > 0 && xs[0] < 80, "Frame 1 must start smoothly (<80px, no 140px+ teleport), got " + xs[0]);
  for (let i = 1; i < xs.length; i++) {
    assert.ok(xs[i] >= xs[i - 1], "close translateX must advance monotonically");
  }
  assert.ok(ops[0] >= 0.90, "Frame 1 opacity must stay >=0.90, got " + ops[0]);
  assert.ok(ops[ops.length - 1] < 0.15, "final glide opacity must fade near 0 before hide, got " + ops[ops.length - 1]);
  assert.equal(wdDrawer.hidden, true, "drawer hides cleanly once glide completes");
  assert.equal(wdDrawer.classList.contains("is-closing"), false, ".is-closing removed on settle");
  assert.equal(npBody.scrollTop, 144, "notes scrollTop restored after wide return");

  // 3c) Esc close when opened from wide #notes-pane glides smoothly & clears return stack (honest close),
  //     while clicking #wd-return steps back and restores captured notes scrollTop.
  T.openWorkerDrawer({ worker: "wk-alpha", returnTo: { kind: "notes", tab: "notes", scrollTop: 96 } });
  for (let i = 0; i < 18; i++) stepRAF(16.67);
  ctx.document.dispatch("keydown", { key: "Escape" });
  assert.equal(wdDrawer.hidden, false, "Esc close on wide desktop must animate, not snap");
  assert.equal(wdDrawer.classList.contains("is-closing"), true);
  assert.equal(T.getReturnStack().length, 0, "Esc close clears return stack cleanly");
  for (let i = 0; i < 20; i++) stepRAF(16.67);
  assert.equal(wdDrawer.hidden, true);
  assert.equal(T.getNotesOpen(), true, "wide desktop floating notes stays restored after Esc close");

  T.openWorkerDrawer({ worker: "wk-alpha", returnTo: { kind: "notes", tab: "notes", scrollTop: 96 } });
  for (let i = 0; i < 18; i++) stepRAF(16.67);
  getEl("#wd-return").dispatch("click");
  assert.equal(wdDrawer.hidden, false, "wide desktop ← back to notes also glides smoothly");
  assert.equal(wdDrawer.classList.contains("is-closing"), true);
  for (let i = 0; i < 20; i++) stepRAF(16.67);
  assert.equal(wdDrawer.hidden, true);
  assert.equal(npBody.scrollTop, 96, "← back restores captured notes scrollTop");

  // 3d) Live Worker ends via SSE "gone" while opened from wide notes -> smooth glide + #wd-live cleared + #wd-peek-note frozen until settle
  T.openWorkerDrawer({ worker: "wk-beta", returnTo: { kind: "notes", tab: "notes", scrollTop: 50 } });
  for (let i = 0; i < 18; i++) stepRAF(16.67);
  T.drawWdLive({ status: "working", tail: "running suite...", meta: "3s" });
  const peekNoteBeforeEnd = getEl("#wd-peek-note").textContent;
  T.drawWdLive({ status: "blocked", approval: { question: "Allow?", choices: [{ label: "Yes" }] } });
  assert.equal(getEl("#wd-live").hidden, false);
  const betaEs = esInstances[esInstances.length - 1];
  assert.ok(betaEs, "live worker opened SSE stream");
  betaEs.dispatch("gone");
  assert.equal(getEl("#wd-live").hidden, true, "ended worker hides #wd-live approval card immediately");
  assert.equal(getEl("#wd-live").innerHTML, "", "ended worker clears #wd-live innerHTML immediately");
  assert.equal(T.wdLiveCache.has("p-w2"), false, "ended worker evicts wdLiveCache immediately");
  assert.equal(getEl("#wd-peek-note").textContent, peekNoteBeforeEnd, "#wd-peek-note stays visually frozen during slide-out");
  assert.equal(wdDrawer.hidden, false, "ended live worker must glide out smoothly instead of snapping hidden");
  assert.equal(wdDrawer.classList.contains("is-closing"), true);
  for (let i = 0; i < 20; i++) stepRAF(16.67);
  assert.equal(wdDrawer.hidden, true, "ended worker hides cleanly after glide completes");
}

// ─── 4. iPad (1194x834) & Mobile (390x844): Mid-open transitioncancel immunity, Resume reopen, Worker end ───
for (const cfg of [
  { label: "iPad 1194x834", width: 1194, height: 834, finePointer: false },
  { label: "Mobile 390x844", width: 390, height: 844, finePointer: false },
]) {
  const { T, getEl, stepRAF, advanceTimers } = createEnv(cfg);
  seedLiveWorkers(T);
  const wdDrawer = getEl("#worker-drawer");
  const wdScrim = getEl("#worker-scrim");

  // 4a) Closing mid-open: superseded opening transitioncancel MUST NOT snap-hide drawer
  T.openWorkerDrawer({ worker: "wk-alpha" });
  stepRAF(16.67);
  stepRAF(16.67);
  assert.equal(wdDrawer.hidden, false, cfg.label + " drawer visible during open");
  assert.equal(wdDrawer.classList.contains("is-sheet-opening"), true, cfg.label + " drawer opening");

  getEl("#wd-close").dispatch("click");
  assert.equal(wdDrawer.hidden, false, cfg.label + " mid-open close keeps drawer visible");
  assert.equal(wdDrawer.classList.contains("is-sheet-closing"), true, cfg.label + " mid-open close adds .is-sheet-closing");

  // Browser fires transitioncancel for the interrupted opening transform on Frame 0
  wdDrawer.dispatch("transitioncancel", { propertyName: "transform" });
  assert.equal(wdDrawer.hidden, false, cfg.label + " transitioncancel from interrupted open MUST NOT snap-hide drawer");
  assert.equal(wdDrawer.classList.contains("is-sheet-closing"), true, cfg.label + " .is-sheet-closing stays active after transitioncancel");
  assert.equal(wdScrim.hidden, false, cfg.label + " scrim stays visible until close finishes");

  // Re-entrant double click while closing also does not snap-hide
  getEl("#wd-close").dispatch("click");
  assert.equal(wdDrawer.hidden, false, cfg.label + " double-click mid-close must not snap-hide");

  // Real transitionend settles cleanly
  wdDrawer.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(wdDrawer.hidden, true, cfg.label + " transitionend hides drawer");
  assert.equal(wdScrim.hidden, true, cfg.label + " transitionend hides scrim");

  // 4b) Reopening mid-close (resume: true): superseded close transitioncancel before transitionrun MUST NOT clear is-sheet-opening
  T.openWorkerDrawer({ worker: "wk-alpha" });
  stepRAF(16.67);
  stepRAF(16.67);
  wdDrawer.dispatch("transitionend", { propertyName: "transform" });
  T.closeWorkerDrawer();
  assert.equal(wdDrawer.classList.contains("is-sheet-closing"), true);

  T.openWorkerDrawer({ worker: "wk-alpha" });
  assert.equal(wdDrawer.classList.contains("is-sheet-opening"), true, cfg.label + " mid-close reopen adds .is-sheet-opening");
  wdDrawer.dispatch("transitioncancel", { propertyName: "transform" });
  assert.equal(wdDrawer.classList.contains("is-sheet-opening"), true, cfg.label + " stale close transitioncancel must not cancel resume open");
  wdDrawer.dispatch("transitionrun", { propertyName: "transform" });
  wdDrawer.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(wdDrawer.classList.contains("is-sheet-opening"), false, cfg.label + " real transitionend settles resume open");

  // 4c) Live Worker ends on iPad/Mobile while opened from 小本本 -> dismisses with full slide-out animation (no 0ms snap)
  T.setSidePaneOverlay("notes");
  T.syncNotebookVisibility({ immediate: true });
  T.openWorkerDrawer({ worker: "wk-alpha", returnTo: { kind: "notes", tab: "notes", scrollTop: 64 } });
  stepRAF(16.67);
  stepRAF(16.67);
  assert.equal(T.getReturnStack().length, 1);

  T.setState({ agents: [], shells: [], machines: [] });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-alpha", label: "修动画", pane_id: "p-w1", status: "done", task: "修关闭动画", ended: true }],
    entries: [],
  });
  T.syncWorkerDrawerMeta();
  assert.equal(T.getActiveWorkerKey(), null, cfg.label + " ended worker clears activeWorkerKey");
  assert.equal(T.getReturnStack().length, 0, cfg.label + " ended worker clears return stack");
  assert.equal(T.getNotesOpen(), false, cfg.label + " ended worker dismisses to main chat without snapping notes");
  assert.equal(wdDrawer.hidden, false, cfg.label + " ended worker keeps drawer visible for GPU slide-out");
  assert.equal(wdDrawer.classList.contains("is-sheet-closing"), true, cfg.label + " ended worker runs .is-sheet-closing");
  advanceTimers(320);
  assert.equal(wdDrawer.hidden, true, cfg.label + " ended worker settles hidden cleanly within failsafe timer");
  assert.equal(wdScrim.hidden, true, cfg.label + " ended worker scrim hidden after settle");
}

// ─── 5. prefers-reduced-motion: reduce bypasses close animation cleanly ───
{
  const { T, getEl } = createEnv({ width: 1440, height: 900, finePointer: true, reducedMotion: true });
  seedLiveWorkers(T);
  const wdDrawer = getEl("#worker-drawer");
  T.openWorkerDrawer({ worker: "wk-alpha" });
  assert.equal(wdDrawer.hidden, false);
  T.closeWorkerDrawer();
  assert.equal(wdDrawer.hidden, true, "reduced motion hides drawer immediately");
  assert.equal(wdDrawer.classList.contains("is-closing"), false);
}

console.log("ALL_WORKER_DRAWER_CLOSE_ANIM_CONTRACTS_OK");
`
	root := filepath.Join("..", "..")
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("worker drawer close anim regression test failed: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
