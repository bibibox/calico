package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebDrawerNotesPureCSSAnd1280Breakpoint guards:
//  1. Zero 9-slice WAAPI shadow morph (16b-notebook-morph.js remains deleted) while
//     synchronized desktop drawer glide (runDesktopDrawerGlide) and lean Notebook
//     height/FLIP transitions (runNotebookTransition) stay intact without mid-glide double jitter.
//  2. Restored 1280px floating Notebook card breakpoint (min-width: 1280px fine pointer;
//     overlay sheet at <=1279px / touch) while right drawers keep >=1281px dock threshold.
//  3. Silent background notebook refresh (zero flash/swap churn) and resize handoff.
func TestWebDrawerNotesPureCSSAnd1280Breakpoint(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const bundleGo = fs.readFileSync(path.join(rootDir, "web", "bundle.go"), "utf8");
const cssSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebInlinedAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static Manifest, Pure CSS & 1280px Breakpoint Parity Contracts ───
assert.equal(fs.existsSync(path.join(rootDir, "web", "js", "16b-notebook-morph.js")), false, "16b-notebook-morph.js must be deleted");
assert.ok(!bundleGo.includes("16b-notebook-morph.js"), "web/bundle.go must not list deleted 16b-notebook-morph.js");
assert.ok(!htmlSrc.includes("np-morph-shadow") && !htmlSrc.includes("np-morph-cap"), "web/index.html must not render dead 9-slice morph DOM");

{
  const name = "web/app.css", src = cssSrc;
  for (const dead of [
    ".np-morph-shadow", ".np-morph-cap", ".is-np-morph", ".is-np-swap",
  ]) {
    assert.ok(!src.includes(dead), name + " must not contain dead 9-slice morph CSS token: " + dead);
  }
  assert.ok(
    src.includes("@keyframes sd-enter")
      && src.includes("@keyframes sd-swap")
      && src.includes("@keyframes sd-close")
      && src.includes(".is-drawer-opening")
      && src.includes(".is-drawer-widening")
      && src.includes(".is-drawer-narrowing"),
    name + " must define desktop drawer glide staging classes alongside GPU CSS keyframes",
  );
  assert.ok(
    src.includes("@media (min-width: 1280px) and (hover: hover) and (pointer: fine)")
      && src.includes("@media (max-width: 1279px), (hover: none), (pointer: coarse)"),
    name + " must restore 1280px floating Notebook vs <=1279px overlay breakpoint",
  );
  assert.ok(
    /\.notepane\s*\{[^}]*transition:\s*opacity\s+220ms\s+var\(--np-ease-close\),\s*transform\s+260ms\s+var\(--np-ease-close\)/.test(src)
      && src.includes("transform 360ms var(--np-ease)")
      && src.includes("transform 340ms var(--np-ease)"),
    name + " .notepane and #v-calico must use smooth GPU opacity + transform transitions",
  );
  assert.ok(
    !/\.notepane[^{]*\{[^}]*transition:[^;]*(?:box-shadow|max-height|grid-template-rows|width|height)/i.test(src),
    name + " .notepane must not transition layout or box-shadow properties",
  );
}

{
  const name = "web/app.js", src = appSrc;
  for (const dead of [
    "runNotebookMorph", "stopNotebookMorph",
  ]) {
    assert.ok(!src.includes(dead), name + " must not retain deleted 9-slice morph symbol: " + dead);
  }
  assert.ok(
    src.includes("const NOTES_WIDE_MIN = 1280;")
      && src.includes('const NOTES_WIDE_MQ = "(min-width: 1280px) and (hover: hover) and (pointer: fine)";')
      && src.includes('const DESKTOP_DRAWER_MQ = "(min-width: 1281px) and (hover: hover) and (pointer: fine)";')
      && src.includes("function runDesktopDrawerGlide(")
      && src.includes("function runNotebookTransition(")
      && src.includes("const playDrawerTransition =")
      && src.includes("function playDesktopDrawerClose("),
    name + " must restore 1280px Notes MQ, synchronized drawer glide, and lean notebook transition",
  );
}

// ─── 2. Runtime VM Harness for 1280x800 vs 1281x800 vs 1440x900 Behavior ───
function createEnv({ width, height, finePointer = true, reducedMotion = false }) {
  let nowMs = 1000;
  let seq = 0;
  let rafQueue = [];
  let timerQueue = [];
  let animateCalls = 0;
  const winListeners = new Map();
  const docListeners = new Map();
  const storage = new Map();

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
      scrollTop: 0, scrollLeft: 0, clientWidth: 420, clientHeight: height - 80,
      scrollWidth: 420, scrollHeight: height, offsetWidth: 300, offsetHeight: 48,
      offsetLeft: 0, offsetParent: {}, isConnected: true,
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
      animate: () => { animateCalls++; return { cancel() {}, finish() {} }; },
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
      getBoundingClientRect: () => ({ top: 0, bottom: 48, left: 0, right: 300, width: 300, height: 48 }),
    };
    for (const _k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    }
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
  for (const id of ["#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim", "#wd-live", "#wd-gone"]) {
    getEl(id).hidden = true;
  }
  getEl("#notes-pane").classList.add("is-hidden");
  getEl(".side").offsetWidth = 300;

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn, ms) => { const id = ++seq; timerQueue.push({ id, fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timerQueue = timerQueue.filter((t) => t.id !== id); },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = ++seq; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState(s) { this.state = s; }, replaceState(s) { this.state = s; }, back() {} },
    navigator: { platform: finePointer ? "MacIntel" : "iPad", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    visualViewport: { height, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "kiss-1280-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, tasks: [], artifacts: [], timers: [] }) }),
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => {
      let matches = false;
      if (q.includes("prefers-reduced-motion: reduce")) matches = !!reducedMotion;
      else if (q.includes("min-width: 1px")) matches = true;
      else if (q.includes("min-width: 1280px") && q.includes("hover: hover") && q.includes("pointer: fine")) matches = finePointer && ctx.innerWidth >= 1280;
      else if (q.includes("min-width: 1281px") && q.includes("hover: hover") && q.includes("pointer: fine")) matches = finePointer && ctx.innerWidth >= 1281;
      else if (q.includes("max-width: 1279px")) matches = ctx.innerWidth <= 1279;
      else if (q.includes("max-width: 1280px")) matches = ctx.innerWidth <= 1280;
      else if (q.includes("max-width: 1000px")) matches = ctx.innerWidth <= 1000;
      else if (q.includes("max-width: 760px")) matches = ctx.innerWidth <= 760;
      else if (q.includes("hover: hover")) matches = !!finePointer;
      else if (q.includes("pointer: fine")) matches = !!finePointer;
      else if (q.includes("hover: none") || q.includes("pointer: coarse")) matches = !finePointer;
      return { matches, addEventListener() {}, removeEventListener() {}, dispatchEvent() {} };
    },
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const a = winListeners.get(t); if (a) winListeners.set(t, a.filter((f) => f !== fn)); },
    dispatchEvent: (e) => { for (const fn of [...(winListeners.get(e.type) || [])]) fn(e); },
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    getComputedStyle: () => ({ getPropertyValue: () => "", paddingLeft: "0", paddingRight: "0" }),
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body: makeEl("body", "BODY"),
      hidden: false, visibilityState: "visible", activeElement: null,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag.toUpperCase()),
      createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
      addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener: (t, fn) => { const a = docListeners.get(t); if (a) docListeners.set(t, a.filter((f) => f !== fn)); },
    },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  ctx.globalThis = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const patched = appSrc.replace(
    /boot\(\);\s*\n\}\)\(\);\s*$/,
    "  globalThis.__T = {\n" +
      "    setView: (v) => { view = v; },\n" +
      "    setState: (s) => { state = s; },\n" +
      "    setSup: (s) => { sup = normSup(s); },\n" +
      "    setNotebookData: (d) => { notebookData = d; },\n" +
      "    getNotesOpen: () => notesOpen,\n" +
      "    isWideNotesViewport,\n" +
      "    isNotesDrawerMode,\n" +
      "    isDesktopDrawerViewport,\n" +
      "    isLayoutGliding,\n" +
      "    syncNotebookVisibility,\n" +
      "    renderNotebook,\n" +
      "    setNotesExpanded,\n" +
      "    switchNotebookTab,\n" +
      "    showFilePane,\n" +
      "    closeFilePane,\n" +
      "    openWorkerDrawer,\n" +
      "    closeWorkerDrawer,\n" +
      "    setNotesExpanded,\n" +
      "  };\n})();\n",
  );
  vm.runInContext(patched, ctx, { filename: "web/app.js" });

  function advanceTimers(ms) {
    nowMs += ms;
    let progressed = true;
    while (progressed) {
      progressed = false;
      const due = timerQueue.filter((t) => t.at <= nowMs).sort((a, b) => a.at - b.at);
      if (due.length) {
        const next = due[0];
        timerQueue = timerQueue.filter((t) => t.id !== next.id);
        next.fn();
        progressed = true;
      }
    }
  }
  function stepRAF(dt = 20) {
    nowMs += dt;
    const batch = rafQueue.splice(0, rafQueue.length);
    for (const r of batch) r.fn(nowMs);
  }
  function pressKey(key) {
    const ev = { key, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, target: ctx.document.body };
    for (const fn of [...(docListeners.get("keydown") || [])]) fn(ev);
  }
  return { ctx, T: ctx.__T, getEl, advanceTimers, stepRAF, pressKey, getAnimateCalls: () => animateCalls };
}

function seedData(T) {
  T.setView("calico");
  T.setState({
    agents: [{ pane_id: "p1", name: "wk-1", label: "Demo Worker", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/repo" }],
    shells: [],
    machines: [],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-1", label: "Demo Worker", pane_id: "p1", status: "working", task: "Check 1280px", ended: false }],
    entries: [],
  });
  T.setNotebookData({
    date: "2026-12-12",
    tasks: [{ id: "t1", title: "1280px check", worker: "wk-1", tone: "live" }],
    artifacts: [],
    timers: [],
  });
}

// ─── 2a. 1279x800 narrow viewport -> overlay drawer mode; 1280x800 laptop -> floating Notes card (A4) ───
{
  const { T, getEl } = createEnv({ width: 1279, height: 800, finePointer: true });
  seedData(T);
  assert.equal(T.isWideNotesViewport(), false, "1279x800 must NOT treat Notes as wide floating card");
  assert.equal(T.isNotesDrawerMode(), true, "1279x800 must treat Notes as overlay drawer");
  assert.equal(T.isDesktopDrawerViewport(), false, "1279x800 must treat File/Thread/Worker drawers as overlay");

  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.getNotesOpen(), false, "1279x800 keeps Notes closed by default until opened on demand");
  assert.equal(getEl("#v-calico").classList.contains("has-notes"), false, "1279x800 applies zero left shift on main chat");

  // Open Notes overlay on demand
  getEl("#open-notes-btn").dispatch("click");
  assert.equal(T.getNotesOpen(), true, "1279x800 opens Notes overlay on click");
  assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false, "1279x800 reveals #notes-pane overlay");
  assert.equal(getEl("#notes-pane").getAttribute("role"), "dialog", "1279x800 Notes overlay sets role=dialog");
  assert.equal(getEl("#notes-pane").getAttribute("aria-modal"), "true", "1279x800 Notes overlay sets aria-modal=true");
  assert.equal(getEl("#v-calico").classList.contains("has-notes"), true, "1279x800 activates #v-calico.has-notes for CSS overlay scrim");
  getEl("#np-close").dispatch("click");
  assert.equal(T.getNotesOpen(), false, "1279x800 closes Notes overlay cleanly");
  assert.equal(getEl("#v-calico").classList.contains("has-notes"), false, "1279x800 clears #v-calico.has-notes on close");
}

{
  // 1280x800 mainstream laptop: floating right Notes card is open by default (not fullscreen scrim overlay!)
  const { T, getEl, pressKey } = createEnv({ width: 1280, height: 800, finePointer: true });
  seedData(T);
  assert.equal(T.isWideNotesViewport(), true, "1280x800 laptop restores floating right Notes card");
  assert.equal(T.isNotesDrawerMode(), false, "1280x800 laptop is NOT overlay Notes mode");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.getNotesOpen(), true, "1280x800 laptop opens floating Notes card by default");
  assert.equal(getEl("#notes-pane").hasAttribute("role"), false, "1280x800 floating Notes omits dialog role");
  assert.equal(getEl("#v-calico").classList.contains("has-notes"), true, "1280x800 shifts main chat left for floating Notes card");
  // Right drawers still use overlay at 1280x800 (docked >=1281px)
  T.openWorkerDrawer({ worker: "wk-1" });
  assert.equal(getEl("#worker-drawer").hidden, false);
  assert.equal(getEl("#worker-scrim").hidden, false, "1280x800 worker drawer shows overlay scrim");
  assert.equal(T.isLayoutGliding(), false);
  assert.deepEqual([getEl("#v-calico").classList.contains("notes-left"), getEl("#app").classList.contains("side-collapsed")], [false, false], "laid over the page, it leaves the notebook and the sidebar alone");
  T.closeWorkerDrawer({ immediate: true });
  T.setNotesExpanded(true);
  T.openWorkerDrawer({ worker: "wk-1" });
  pressKey("Escape");
  assert.deepEqual([getEl("#worker-drawer").hidden || !getEl("#app").classList.contains("has-worker"), getEl("#notes-pane").classList.contains("is-expanded")], [true, true], "Escape closes the drawer, not the notebook under it");
}

// ─── 2b. 1281x800 & 1440x900 desktop -> floating right card + synchronized drawer glide ───
for (const [vw, vh] of [[1281, 800], [1440, 900]]) {
  const { ctx, T, getEl, advanceTimers, stepRAF, getAnimateCalls } = createEnv({ width: vw, height: vh, finePointer: true });
  seedData(T);
  assert.equal(T.isWideNotesViewport(), true, vw + "px enables wide floating Notes card");
  assert.equal(T.isNotesDrawerMode(), false, vw + "px is not overlay Notes mode");
  assert.equal(T.isDesktopDrawerViewport(), true, vw + "px enables side-by-side docked drawers");

  T.syncNotebookVisibility({ immediate: true });
  const notesPane = getEl("#notes-pane");
  assert.equal(T.getNotesOpen(), true, vw + "px opens floating Notes card by default");
  assert.equal(notesPane.hasAttribute("role"), false, vw + "px floating Notes omits dialog role (uses native aside landmark)");
  assert.equal(notesPane.hasAttribute("aria-modal"), false, vw + "px floating Notes omits aria-modal");
  assert.equal(getEl("#v-calico").classList.contains("has-notes"), true, vw + "px shifts main chat left for floating Notes card");
  assert.equal(getEl("#super-thread").style.transform, "", vw + "px leaves zero inline JS transform on #super-thread");

  // Silent background refresh uses zero WAAPI animate() and zero .is-gm-swap flash
  const animBeforeBg = getAnimateCalls();
  T.setNotebookData({
    date: "2026-12-12",
    tasks: [
      { id: "t1", title: "1280px check", worker: "wk-1", tone: "live" },
      { id: "t2", title: "Silent refresh item", tone: "done" },
    ],
    artifacts: [],
    timers: [],
  });
  T.renderNotebook();
  assert.equal(getEl("#np-body").classList.contains("is-gm-swap"), false, "background notebook refresh must not flash .is-gm-swap");
  assert.equal(notesPane.classList.contains("is-np-morph"), false, "notebook never enters deleted .is-np-morph");
  assert.equal(getAnimateCalls(), animBeforeBg, "silent background notebook refresh must perform zero WAAPI calls");
  T.setNotesExpanded(true);
  T.switchNotebookTab("pins");
  T.switchNotebookTab("threads");
  T.setNotesExpanded(false);

  // Default wide desktop (no right drawer): Notebook stays on right slot without collapsing left sidebar
  assert.equal(getEl("#v-calico").classList.contains("notes-left"), false, vw + "px default Notebook stays on right slot");
  assert.equal(getEl("#app").classList.contains("side-collapsed"), false, vw + "px default Notebook never auto-collapses left sidebar");

  // Docked drawer open/close runs synchronized runDesktopDrawerGlide, shifting Notes to left slot & auto-collapsing sidebar, then restoring both on close
  T.openWorkerDrawer({ worker: "wk-1" });
  const wd = getEl("#worker-drawer");
  assert.equal(wd.hidden, false);
  assert.equal(T.isLayoutGliding(), true, vw + "px desktop drawer runs synchronized drawer glide");
  assert.equal(T.getNotesOpen(), true, vw + "px Notes stays open in 3-col coexistence while right drawer is open");
  assert.equal(getEl("#v-calico").classList.contains("notes-left"), true, vw + "px opening right drawer moves Notes to left slot");
  assert.equal(getEl("#app").classList.contains("side-collapsed"), true, vw + "px opening right drawer auto-collapses left sidebar to 54px rail");
  for (let i = 0; i < 20; i++) stepRAF(20);
  assert.equal(T.isLayoutGliding(), false, "drawer open glide settles cleanly");

  T.closeWorkerDrawer();
  assert.equal(wd.hidden, false, vw + "px desktop close stays mounted during synchronized close glide");
  assert.equal(wd.classList.contains("is-closing"), true, vw + "px desktop close sets .is-closing");
  assert.equal(T.isLayoutGliding(), true, vw + "px desktop close runs synchronized close glide");
  assert.equal(T.getNotesOpen(), true, vw + "px closing drawer keeps floating Notes open");
  assert.equal(getEl("#v-calico").classList.contains("notes-left"), false, vw + "px closing drawer moves Notes back to right slot");
  assert.equal(getEl("#app").classList.contains("side-collapsed"), false, vw + "px closing drawer auto-restores expanded left sidebar");
  for (let i = 0; i < 20; i++) stepRAF(20);
  assert.equal(wd.hidden, true, "drawer hides cleanly once close glide completes");
  assert.equal(wd.classList.contains("is-closing"), false);

  // File drawer open/close follows identical synchronized glide contract
  T.showFilePane();
  const fv = getEl("#file-view");
  assert.equal(fv.hidden, false);
  assert.equal(T.isLayoutGliding(), true);
  for (let i = 0; i < 20; i++) stepRAF(20);
  T.closeFilePane();
  assert.equal(fv.classList.contains("is-closing"), true);
  advanceTimers(400);
  assert.equal(fv.hidden, true);
  assert.equal(fv.classList.contains("is-closing"), false);

  // Crossing breakpoint via resize: 1440 -> 1279 yields floating card; 1279 -> 1280 restores it
  if (vw === 1440) {
    ctx.innerWidth = 1279;
    ctx.innerHeight = 800;
    ctx.dispatchEvent({ type: "resize" });
    assert.equal(T.isWideNotesViewport(), false);
    assert.equal(T.getNotesOpen(), false, "resizing 1440 -> 1279 yields floating Notes card cleanly");
    assert.equal(getEl("#v-calico").classList.contains("has-notes"), false);

    ctx.innerWidth = 1280;
    ctx.innerHeight = 800;
    ctx.dispatchEvent({ type: "resize" });
    assert.equal(T.isWideNotesViewport(), true);
    assert.equal(T.getNotesOpen(), true, "resizing 1279 -> 1280 restores floating Notes card cleanly");
    assert.equal(getEl("#v-calico").classList.contains("has-notes"), true);
  }
}

console.log("OK: synchronized drawer glide & 1280px floating Notes breakpoint contracts passed");
`
	out, err := runNodeScript(t, script, root)
	if err != nil {
		t.Fatalf("drawer/notes glide & 1280px breakpoint test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: synchronized drawer glide & 1280px floating Notes breakpoint contracts passed") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
