package web

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileDrawerDismissFeelCSSContracts(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("assert/strict");
const css = require("./scripts/web-bundle.cjs").readWebAppCSS();

// 1) Crisp exit curves & dynamic var hooks on tablet/iPad (<=1280px / coarse) overlay drawers
const tabletStart = css.indexOf("@media (max-width: 1280px), (hover: none), (pointer: coarse) {");
assert.ok(tabletStart >= 0, "tablet overlay drawer media query must exist");
const mobileStart = css.indexOf("@media (max-width: 760px) {", tabletStart);
assert.ok(mobileStart > tabletStart, "mobile <=760px media query must follow tablet block");
const tabletBlock = css.slice(tabletStart, mobileStart);

assert.ok(
  /\.side-drawer\.is-sheet-closing\s*\{[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 195ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(tabletBlock),
  "tablet .side-drawer.is-sheet-closing must use crisp exit curve with dynamic dismiss var hooks"
);
assert.ok(
  /\.side-drawer\.is-drag-dismissing\s*\{[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 195ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(tabletBlock),
  "tablet .side-drawer.is-drag-dismissing must use dynamic dismiss var hooks"
);
assert.ok(
  /\.drawer-scrim\.is-scrim-closing\s*\{[^}]*transition:\s*opacity var\(--sheet-dismiss-dur, 190ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(tabletBlock),
  "tablet .drawer-scrim.is-scrim-closing must sync crisp exit curve with dynamic var hooks"
);
assert.ok(
  /\.drawer-scrim\.is-drag-dismissing\s*\{[^}]*transition:\s*opacity var\(--sheet-dismiss-dur, 190ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(tabletBlock),
  "tablet .drawer-scrim.is-drag-dismissing must sync scrim fade with dynamic var hooks"
);
// Open curve must remain smooth decelerating
assert.ok(
  /\.side-drawer\.is-sheet-opening:not\(\.is-sheet-prep\)\s*\{[^}]*transition:\s*transform 270ms cubic-bezier\(\.22, 1, \.36, 1\);/.test(tabletBlock),
  "tablet open curve must remain smooth decelerating 270ms cubic-bezier(.22, 1, .36, 1)"
);
assert.ok(!tabletBlock.includes("backdrop-filter"), "tablet overlay drawer block must not use backdrop-filter");

// 2) Mobile (<=760px) bottom sheets & dialogs
const mobileEnd = css.indexOf("@media (prefers-reduced-motion: reduce)", mobileStart);
assert.ok(mobileEnd > mobileStart, "prefers-reduced-motion block must follow mobile <=760px drawer rules");
const mobileBlock = css.slice(mobileStart, mobileEnd);

assert.ok(
  /\.side-drawer\.is-sheet-opening:not\(\.is-sheet-prep\)\s*\{[^}]*transition:\s*transform 340ms cubic-bezier\(\.32, \.72, 0, 1\);/.test(mobileBlock),
  "mobile open curve must remain 340ms cubic-bezier(.32, .72, 0, 1)"
);
assert.ok(
  /\.side-drawer\.is-sheet-closing\s*\{[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 200ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(mobileBlock),
  "mobile .side-drawer.is-sheet-closing must use crisp 200ms exit curve with dynamic var hooks"
);
assert.ok(
  /\.side-drawer\.is-drag-dismissing\s*\{[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 200ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(mobileBlock),
  "mobile .side-drawer.is-drag-dismissing must use dynamic dismiss var hooks"
);
assert.ok(
  /\.drawer-scrim\.is-scrim-closing,\s*\.drawer-scrim\.is-drag-dismissing\s*\{[^}]*transition:\s*opacity var\(--sheet-dismiss-dur, 190ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(mobileBlock),
  "mobile .drawer-scrim close & drag-dismiss must sync fade duration and easing"
);
assert.ok(
  /dialog\.sheet\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;[^}]*transition-timing-function:\s*var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\) !important;/.test(mobileBlock),
  "mobile dialog.sheet.is-drag-dismissing must use dynamic var hooks"
);
assert.ok(
  /dialog\.sheet\.is-drag-dismissing::backdrop\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;[^}]*transition-timing-function:\s*var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\) !important;/.test(mobileBlock),
  "mobile dialog.sheet.is-drag-dismissing::backdrop must sync backdrop fade via dynamic var hooks"
);
assert.ok(!mobileBlock.includes("backdrop-filter"), "mobile drawer block must not use backdrop-filter");

// 3) Popover sheets (.dir-pop, .pick-pop) & .wd-todo-sheet dynamic dismiss hooks
assert.ok(
  /\.dir-pop\.sheet\.is-drag-dismissing,\s*\.pick-pop\.sheet\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;[^}]*transition-timing-function:\s*var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\) !important;/.test(css),
  ".dir-pop/.pick-pop drag-dismiss must use dynamic var hooks"
);
assert.ok(
  /\.dir-back\.is-drag-dismissing,\s*\.pick-back\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;[^}]*transition-timing-function:\s*var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\) !important;/.test(css),
  ".dir-back/.pick-back drag-dismiss scrim must sync with dynamic var hooks"
);
assert.ok(
  /\.wd-todo-sheet\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 190ms\) !important;[^}]*transition-timing-function:\s*var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\) !important;/.test(css),
  ".wd-todo-sheet.is-drag-dismissing must use dynamic var hooks"
);

// 4) Modal sheet exit vs open curve separation across dialog.sheet, mem-io-sheet, tm-sheet, int-sheet
for (const sel of [
  "dialog\\.sheet:not\\(\\.int-sheet\\):not\\(\\.tm-sheet\\):not\\(\\.mem-io-sheet\\)",
  "dialog\\.mem-io-sheet",
  "dialog\\.tm-sheet",
  "dialog\\.int-sheet",
]) {
  assert.ok(
    new RegExp(sel + "\\s*\\{[^}]*transition-duration:\\s*195ms;[^}]*transition-timing-function:\\s*cubic-bezier\\(\\.36, 0, \\.66, 1\\);").test(css),
    sel + " must define crisp 195ms cubic-bezier(.36, 0, .66, 1) exit curve"
  );
  assert.ok(
    new RegExp(sel + "::backdrop\\s*\\{[^}]*transition-duration:\\s*185ms;[^}]*transition-timing-function:\\s*cubic-bezier\\(\\.36, 0, \\.66, 1\\);").test(css),
    sel + "::backdrop must define crisp 185ms exit fade"
  );
}

// 5) Tablet/foldable 761-1000px coarse right-swipe dismiss rules preserve .notepane visibility delay
const rightSwipeIdx = css.indexOf("@media (min-width: 761px) and (max-width: 1000px) and (pointer: coarse)");
assert.ok(rightSwipeIdx >= 0, "761-1000px coarse media query must exist");
const rightSwipeBlock = css.slice(rightSwipeIdx, rightSwipeIdx + 2600);
assert.ok(
  /\.side-drawer\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;/.test(rightSwipeBlock),
  "761-1000px .side-drawer.is-drag-dismissing must bind dynamic var hooks"
);
assert.ok(
  /\.notepane\.is-drag-dismissing\s*\{[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 195ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\), visibility 0ms linear var\(--sheet-dismiss-dur, 195ms\) !important;/.test(rightSwipeBlock),
  "761-1000px .notepane.is-drag-dismissing must preserve visibility 0ms delay so sheet never vanishes at t=0"
);
assert.ok(
  /\.drawer-scrim\.is-drag-dismissing,\s*\.notes-scrim\.is-drag-dismissing\s*\{[^}]*transition-duration:\s*var\(--sheet-dismiss-dur, 195ms\) !important;/.test(rightSwipeBlock),
  "761-1000px scrim drag-dismiss must bind dynamic var hooks"
);

// 6) prefers-reduced-motion: reduce neutralizes all .is-drag-dismissing classes
const rmDrawerBlock = css.slice(mobileEnd, mobileEnd + 1600);
for (const tok of [
  ".side-drawer.is-drag-dismissing",
  ".drawer-scrim.is-drag-dismissing",
  "dialog.sheet.is-drag-dismissing",
  "dialog.sheet.is-drag-dismissing::backdrop",
  ".wd-todo-sheet.is-drag-dismissing",
]) {
  assert.ok(rmDrawerBlock.includes(tok), "prefers-reduced-motion drawer block must neutralize " + tok);
}
assert.ok(
  /@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*\.dir-pop\.sheet\.is-drag-dismissing[^}]*\.pick-pop\.sheet\.is-drag-dismissing[^}]*\.dir-back\.is-drag-dismissing[^}]*\.pick-back\.is-drag-dismissing[^}]*transition:\s*none !important;/.test(css),
  "prefers-reduced-motion must neutralize dir-pop/pick-pop drag-dismiss"
);
assert.ok(
  /@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*\.notepane\.is-drag-dismissing[^}]*\.notes-scrim\.is-drag-dismissing[^}]*transition:\s*none !important;/.test(css),
  "prefers-reduced-motion must neutralize notebook drag-dismiss"
);
assert.ok(
  /@media \(prefers-reduced-motion: reduce\)\s*\{[^}]*\.side-drawer\.is-drag-dismissing,\s*\.notepane\.is-drag-dismissing,\s*\.drawer-scrim\.is-drag-dismissing,\s*\.notes-scrim\.is-drag-dismissing\s*\{\s*transition:\s*none !important;/.test(rightSwipeBlock),
  "761-1000px prefers-reduced-motion must neutralize right-swipe drag-dismiss"
);

console.log("ALL_MOBILE_DRAWER_DISMISS_FEEL_CSS_CONTRACTS_OK");
`

	out, err := runNodeScript(t, filepath.Join(".."), script, ".")
	if err != nil {
		t.Fatalf("mobile drawer dismiss feel CSS contracts failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_MOBILE_DRAWER_DISMISS_FEEL_CSS_CONTRACTS_OK") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}

func TestMobileDrawerDismissFeelRuntimeJS(t *testing.T) {
	t.Parallel()

	script := `
const vm = require("vm");
const assert = require("assert/strict");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

function createEnv(opts = {}) {
  let winW = opts.width || 390;
  let winH = opts.height || 844;
  let pointerCoarse = opts.coarse !== undefined ? !!opts.coarse : true;
  let hoverNone = opts.hoverNone !== undefined ? !!opts.hoverNone : true;
  let reducedMotion = !!opts.reducedMotion;
  let nowMs = 1000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  const rafs = [];
  const byId = new Map();
  const reflowReads = [];
  let trackReflow = false;

  function makeClassList(initial = []) {
    const set = new Set(initial);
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

  function makeStyle() {
    const map = new Map();
    const obj = {
      setProperty(k, v) { map.set(String(k), String(v)); },
      getPropertyValue(k) { return map.get(String(k)) || ""; },
      removeProperty(k) { map.delete(String(k)); },
      _map: map,
    };
    return new Proxy(obj, {
      get(target, prop) {
        if (prop in target) return target[prop];
        return map.get(String(prop)) || "";
      },
      set(target, prop, val) {
        if (prop in target) { target[prop] = val; return true; }
        const s = val == null ? "" : String(val);
        if (s === "") map.delete(String(prop));
        else map.set(String(prop), s);
        return true;
      },
    });
  }

  function makeEl(id = "", tagName = "DIV", initialClasses = []) {
    const listeners = new Map();
    const attrs = new Map();
    const style = makeStyle();
    let _offsetH = 776;
    let _offsetW = 460;
    const el = {
      id,
      tagName,
      localName: tagName.toLowerCase(),
      nodeType: 1,
      hidden: false,
      inert: false,
      disabled: false,
      open: false,
      value: "",
      tabIndex: 0,
      scrollTop: 0,
      scrollLeft: 0,
      scrollHeight: 1200,
      clientHeight: 776,
      clientWidth: 390,
      children: [],
      childNodes: [],
      dataset: {},
      classList: makeClassList(initialClasses),
      style,
      _setSize(w, h) { _offsetW = w; _offsetH = h; el.clientWidth = w; el.clientHeight = h; },
      get offsetHeight() {
        if (trackReflow) reflowReads.push((id || tagName) + ".offsetHeight");
        return _offsetH;
      },
      get offsetWidth() {
        if (trackReflow) reflowReads.push((id || tagName) + ".offsetWidth");
        return _offsetW;
      },
      getBoundingClientRect() {
        if (trackReflow) reflowReads.push((id || tagName) + ".getBoundingClientRect");
        return { top: 0, left: 0, right: _offsetW, bottom: _offsetH, width: _offsetW, height: _offsetH };
      },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, new Set());
        listeners.get(type).add(fn);
      },
      removeEventListener(type, fn) {
        listeners.get(type)?.delete(fn);
      },
      dispatch(type, ev = {}) {
        const event = {
          type,
          target: el,
          currentTarget: el,
          cancelable: true,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(event);
        return event;
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; },
      matches() { return false; },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        if (sel.startsWith("#")) return getEl(sel);
        if (sel === ".fv-head") return getEl("#fv-head-mock");
        if (sel === ".wd-head") return getEl("#wd-head-mock");
        if (sel === ".td-head") return getEl("#td-head-mock");
        if (sel === ".sheet-head") return getEl("#launch-head-mock");
        if (sel === ".sheet-body") return getEl("#launch-body-mock");
        if (sel === ".dp-head") return getEl("#dp-head-mock");
        return getEl((id ? "#" + id + " " : "") + sel);
      },
      querySelectorAll() { return []; },
      appendChild(c) { if (c && typeof c === "object") { c.parentElement = el; el.children.push(c); } return c; },
      append(...cs) { for (const c of cs) el.appendChild(c); },
      prepend(...cs) { for (const c of cs) el.appendChild(c); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      remove() { el.parentElement?.removeChild?.(el); },
      insertBefore(c) { return el.appendChild(c); },
      replaceChildren(...cs) { el.children = []; for (const c of cs) el.appendChild(c); },
      get className() { return el.classList.toString(); },
      set className(v) {
        const cur = el.classList.toString().split(/\s+/).filter(Boolean);
        for (const c of cur) el.classList.remove(c);
        for (const c of String(v || "").split(/\s+/).filter(Boolean)) el.classList.add(c);
      },
      focus() {},
      blur() {},
      setPointerCapture() {},
      releasePointerCapture() {},
      getAnimations() { return []; },
      showModal() { el.open = true; },
      close(rv = "") {
        el.returnValue = rv;
        if (!el.open) return;
        el.open = false;
        el.dispatch("close");
      },
    };
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    if (id) byId.set("#" + id, el);
    return el;
  }

  function getEl(sel) {
    if (!sel || typeof sel !== "string" || sel === "dialog[open]") return null;
    if (!byId.has(sel)) {
      const id = sel.startsWith("#") && !sel.includes(" ") ? sel.slice(1) : "";
      const el = makeEl(id);
      byId.set(sel, el);
    }
    return byId.get(sel);
  }

  // Pre-create key drawer/sheet elements with realistic classes & sizes
  const appEl = makeEl("app");
  const calicoView = makeEl("v-calico");
  const filePane = makeEl("file-view", "ASIDE", ["side-drawer", "filepane"]);
  filePane.hidden = true;
  filePane._setSize(460, 776);
  const fileScrim = makeEl("file-scrim", "DIV", ["drawer-scrim", "file-scrim"]);
  fileScrim.hidden = true;
  const fvHandle = makeEl("fv-handle", "BUTTON", ["sd-handle", "fv-handle"]);
  const fvHead = makeEl("fv-head-mock", "DIV", ["sd-head", "fv-head"]);
  const fvBody = makeEl("fv-body", "DIV", ["fv-body"]);
  filePane.appendChild(fvHandle);
  filePane.appendChild(fvHead);
  filePane.appendChild(fvBody);

  const notesPane = makeEl("notes-pane", "ASIDE", ["notepane", "is-hidden"]);
  notesPane._setSize(420, 720);
  const notesScrim = makeEl("notes-scrim", "DIV", ["notes-scrim"]);
  const npHandle = makeEl("np-handle", "BUTTON", ["np-handle"]);
  const npHead = makeEl("np-head", "DIV", ["np-head"]);
  const npBody = makeEl("np-body", "DIV", ["np-body"]);
  notesPane.appendChild(npHandle);
  notesPane.appendChild(npHead);
  notesPane.appendChild(npBody);

  const launchDialog = makeEl("launch", "DIALOG", ["sheet"]);
  launchDialog._setSize(390, 560);
  const launchHead = makeEl("launch-head-mock", "DIV", ["sheet-head"]);
  const launchBody = makeEl("launch-body-mock", "DIV", ["sheet-body"]);
  launchDialog.appendChild(launchHead);
  launchDialog.appendChild(launchBody);

  const pickPop = makeEl("pick-pop", "DIV", ["pick-pop", "sheet"]);
  pickPop.hidden = true;
  pickPop._setSize(390, 440);
  const pickBack = makeEl("pick-back", "DIV", ["pick-back"]);
  pickBack.hidden = true;

  const wdTodoSheet = makeEl("wd-todo-sheet", "DIV", ["wd-todo-sheet"]);
  wdTodoSheet._setSize(390, 360);
  const wdTodoList = makeEl("wd-todo-list", "DIV");
  wdTodoSheet.appendChild(wdTodoList);

  const docListeners = new Map();
  const winListeners = new Map();
  const rootEl = makeEl("__root__", "HTML");
  const bodyEl = makeEl("__body__", "BODY");
  const doc = {
    documentElement: rootEl,
    body: bodyEl,
    hidden: false,
    visibilityState: "visible",
    activeElement: null,
    head: makeEl("__head__", "HEAD"),
    querySelector: getEl,
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createDocumentFragment: () => ({ appendChild(c) { return c; }, children: [] }),
    createTextNode: (t) => ({ nodeType: 3, textContent: t }),
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) { docListeners.get(type)?.delete(fn); },
  };

  const ctx = {
    console, Math, Date, Number, String, Boolean, Array, Object, Set, Map, WeakMap, RegExp, Error, JSON, Promise, URL, URLSearchParams,
    parseInt, parseFloat, isFinite, isNaN, encodeURIComponent, decodeURIComponent,
    document: doc,
    get innerWidth() { return winW; },
    set innerWidth(v) { winW = v; },
    get innerHeight() { return winH; },
    set innerHeight(v) { winH = v; },
    devicePixelRatio: 3,
    navigator: { userAgent: "Mobile Safari", maxTouchPoints: 5, clipboard: { writeText: async () => {} } },
    location: { hash: "#/", pathname: "/", search: "", origin: "http://localhost", href: "http://localhost/#/" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    performance: { now: () => nowMs },
    getComputedStyle: () => ({ getPropertyValue: () => "", transform: "none", transitionDuration: "0s" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    matchMedia: (q) => ({
      matches:
        (q.includes("prefers-reduced-motion: reduce") && reducedMotion) ||
        (q.includes("pointer: coarse") && pointerCoarse) ||
        (q.includes("hover: none") && hoverNone) ||
        (q.includes("max-width: 760px") && winW <= 760) ||
        (q.includes("max-width: 1000px") && winW <= 1000) ||
        (q.includes("max-width: 1280px") && winW <= 1280),
      addEventListener() {},
      removeEventListener() {},
    }),
    setTimeout(fn, ms = 0) {
      const id = timerSeq++;
      timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; },
    clearInterval() {},
    requestAnimationFrame(fn) {
      const id = rafSeq++;
      rafs.push({ id, fn });
      return id;
    },
    cancelAnimationFrame(id) {
      const i = rafs.findIndex((r) => r.id === id);
      if (i >= 0) rafs.splice(i, 1);
    },
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, new Set());
      winListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) { winListeners.get(type)?.delete(fn); },
    dispatchEvent() { return true; },
    Event: function Event(type, init) { this.type = type; Object.assign(this, init || {}); },
    CustomEvent: function CustomEvent(type, init) { this.type = type; this.detail = init?.detail; },
    AbortController: function AbortController() { this.signal = { aborted: false, addEventListener() {}, removeEventListener() {} }; this.abort = () => { this.signal.aborted = true; }; },
    queueMicrotask,
    dispatchWindow(type, ev = {}) {
      for (const fn of [...(winListeners.get(type) || [])]) fn(ev);
    },
    fetch: () => new Promise(() => {}),
    EventSource: function () { this.close = () => {}; this.addEventListener = () => {}; },
    ResizeObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
    IntersectionObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
    MutationObserver: function () { this.observe = () => {}; this.disconnect = () => {}; },
    CSS: { supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: Object.assign(function HTMLElement() {}, { prototype: { popover: "" } }),
    WeakSet,
    visualViewport: { width: winW, height: winH, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
    CALICO_I18N: { t: (_k, d) => d || "", getLang: () => "zh" },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  ctx.globalThis = ctx;

  const probe = "\nwindow.__DISMISS_TEST = {\n" +
    "  computeSheetDismissPhysics,\n" +
    "  applySheetDismissMotion,\n" +
    "  clearSheetDismissMotion,\n" +
    "  bindDrawerSheetDrag,\n" +
    "  playOverlaySheetClose,\n" +
    "  clearOverlaySheetClose,\n" +
    "  showFilePane,\n" +
    "  closeFilePane,\n" +
    "  isAnyMobileSheetAnimating,\n" +
    "  syncNotebookVisibility,\n" +
    "  setNotesOverlay: (mode) => { sidePaneOverlay = mode; },\n" +
    "  setView: (v) => { view = v; },\n" +
    "};\n";
  const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
  vm.runInNewContext(patched, ctx, { filename: "web/app.js" });
  const T = ctx.__DISMISS_TEST;
  T.setView("calico");

  const flushRAF = (dt = 16) => {
    nowMs += dt;
    const batch = rafs.splice(0);
    for (const r of batch) r.fn(nowMs);
  };
  const advanceTime = (ms) => { nowMs += ms; };
  const advanceTimers = (ms) => {
    const end = nowMs + ms;
    while (true) {
      let next = null;
      for (const [id, t] of timers) {
        if (t.due <= end && (!next || t.due < next.due)) next = { id, ...t };
      }
      if (!next) break;
      nowMs = next.due;
      timers.delete(next.id);
      next.fn();
    }
    nowMs = end;
  };
  const setViewport = (w, h, coarse = true) => {
    winW = w; winH = h; pointerCoarse = coarse; hoverNone = coarse;
  };
  const setReduced = (v) => { reducedMotion = !!v; };
  const assertCleanDismissStyles = (el, label) => {
    assert.equal(el.classList.contains("is-dragging"), false, label + " must clear .is-dragging");
    assert.equal(el.classList.contains("is-drag-dismissing"), false, label + " must clear .is-drag-dismissing");
    assert.equal(el.classList.contains("is-sheet-closing"), false, label + " must clear .is-sheet-closing");
    assert.equal(el.classList.contains("is-scrim-closing"), false, label + " must clear .is-scrim-closing");
    assert.equal(el.style.transitionDuration, "", label + " must clear inline transitionDuration");
    assert.equal(el.style.transitionTimingFunction, "", label + " must clear inline transitionTimingFunction");
    assert.equal(el.style.getPropertyValue("--sheet-dismiss-dur"), "", label + " must clear --sheet-dismiss-dur");
    assert.equal(el.style.getPropertyValue("--sheet-dismiss-ease"), "", label + " must clear --sheet-dismiss-ease");
    assert.equal(el.style.transform, "", label + " must clear inline transform");
    assert.equal(el.style.opacity, "", label + " must clear inline opacity");
    assert.equal(el.style.willChange, "", label + " must clear inline will-change");
  };

  // A plain dialog.sheet, bound as the app binds its own.
  T.bindDrawerSheetDrag(launchDialog, null, [launchHead], () => launchDialog.open, () => launchDialog.close("cancel"), {
    isDialog: true, handleClickCloses: false, slideOutOnDismiss: true, fadeRatio: 0.65, fadeMin: 200,
  });
  return {
    T, getEl, makeEl, flushRAF, advanceTime, advanceTimers, setViewport, setReduced, assertCleanDismissStyles,
    setTrackReflow: (on) => { trackReflow = !!on; if (on) reflowReads.length = 0; },
    getReflowReads: () => [...reflowReads],
    els: { appEl, calicoView, filePane, fileScrim, fvHandle, fvBody, notesPane, notesScrim, npHandle, npBody, launchDialog, launchHead, pickPop, pickBack, wdTodoSheet },
  };
}

// ─── 1. Physics model: velocity & remaining-distance scaling, clamping, monotonic curves ───
{
  const { T } = createEnv({ width: 390, height: 844 });
  const fastFlick = T.computeSheetDismissPhysics(3.5, 110, 776);
  const mediumFlick = T.computeSheetDismissPhysics(1.4, 110, 776);
  const slowShallow = T.computeSheetDismissPhysics(0.1, 110, 776);
  const slowHalf = T.computeSheetDismissPhysics(0.1, 460, 776);
  const fromRest = T.computeSheetDismissPhysics(0, 0, 776);
  const ultraFast = T.computeSheetDismissPhysics(18, 100, 776);
  const atBottom = T.computeSheetDismissPhysics(0.4, 776, 776);

  assert.ok(fastFlick.durationMs >= 90 && fastFlick.durationMs <= 145, "fast flick must complete quickly within [90, 145]ms, got " + fastFlick.durationMs);
  assert.ok(fastFlick.durationMs < mediumFlick.durationMs, "fast flick (" + fastFlick.durationMs + ") must be shorter than medium flick (" + mediumFlick.durationMs + ")");
  assert.ok(mediumFlick.durationMs < slowShallow.durationMs, "medium flick (" + mediumFlick.durationMs + ") must be shorter than slow shallow drag (" + slowShallow.durationMs + ")");
  assert.ok(slowHalf.durationMs < slowShallow.durationMs - 25, "slow drag past halfway (" + slowHalf.durationMs + ") must be significantly shorter than shallow release (" + slowShallow.durationMs + ")");
  assert.equal(ultraFast.durationMs, 90, "ultra-fast flick must clamp at 90ms lower bound");
  assert.equal(atBottom.durationMs, 90, "zero remaining distance must clamp at 90ms lower bound");
  assert.equal(fromRest.durationMs, 200, "zero-velocity full distance must preserve ~200ms baseline");
  assert.ok(fastFlick.alpha > slowShallow.alpha, "fast flick curve must carry higher initial velocity slope alpha");

  // Grid check: strictly bounded [90, 210]ms and monotonic cubic-bezier(.33, y1, .67, y2) with 0 <= y1 <= y2 <= 1
  for (const v of [0, 0.05, 0.3, 0.8, 1.8, 4.0, 12.0]) {
    for (const off of [0, 80, 240, 480, 720, 776]) {
      const m = T.computeSheetDismissPhysics(v, off, 776);
      assert.ok(m.durationMs >= 90 && m.durationMs <= 210, "duration out of [90, 210]ms: " + m.durationMs);
      const match = /^cubic-bezier\(\.33, ([0-9.]+), \.67, ([0-9.]+)\)$/.exec(m.timingFn);
      assert.ok(match, "unexpected timingFn format: " + m.timingFn);
      const y1 = Number(match[1]);
      const y2 = Number(match[2]);
      assert.ok(y1 >= 0 && y1 <= 0.667, "y1 out of monotonic bounds: " + y1);
      assert.ok(y2 >= 0.333 && y2 <= 1, "y2 out of monotonic bounds: " + y2);
      assert.ok(y1 <= y2, "bezier must be monotonic without overshoot: y1=" + y1 + " y2=" + y2);
    }
  }
}

// ─── 2. Mobile (390x844) vertical .side-drawer (#file-view): fast flick vs slow drag vs tap close vs mid-dismiss reopen ───
{
  const env = createEnv({ width: 390, height: 844, coarse: true });
  const { T, flushRAF, advanceTime, advanceTimers, setTrackReflow, getReflowReads, assertCleanDismissStyles } = env;
  const { filePane, fileScrim, fvHandle, fvBody } = env.els;

  // 2a) Fast downward flick on #fv-handle
  T.showFilePane({ immediate: true });
  assert.equal(filePane.hidden, false);
  fvHandle.dispatch("pointerdown", { pointerId: 1, pointerType: "touch", clientX: 195, clientY: 120 });
  setTrackReflow(true);
  advanceTime(12);
  fvHandle.dispatch("pointermove", { pointerId: 1, pointerType: "touch", clientX: 195, clientY: 185 });
  flushRAF(12);
  fvHandle.dispatch("pointermove", { pointerId: 1, pointerType: "touch", clientX: 195, clientY: 290 });
  flushRAF(12);
  fvHandle.dispatch("pointerup", { pointerId: 1, pointerType: "touch", clientX: 195, clientY: 290 });
  setTrackReflow(false);
  assert.equal(getReflowReads().length, 0, "vertical handle drag + release must trigger 0 forced reflows: " + getReflowReads().join(","));

  assert.equal(filePane.hidden, false, "drawer stays visible while sliding out");
  assert.equal(filePane.classList.contains("is-sheet-closing"), true, "drag-dismiss adds .is-sheet-closing");
  assert.equal(filePane.classList.contains("is-drag-dismissing"), true, "drag-dismiss adds .is-drag-dismissing");
  assert.equal(fileScrim.classList.contains("is-drag-dismissing"), true, "scrim syncs .is-drag-dismissing");
  assert.equal(T.isAnyMobileSheetAnimating(), true, "isAnyMobileSheetAnimating true during drag-dismiss");
  const fastDurMs = parseInt(filePane.style.transitionDuration, 10);
  assert.ok(fastDurMs >= 90 && fastDurMs <= 145, "fast flick drawer transitionDuration must be <=145ms, got " + fastDurMs);
  assert.equal(fileScrim.style.transitionDuration, filePane.style.transitionDuration, "scrim fade duration must match drawer exactly");
  assert.equal(fileScrim.style.transitionTimingFunction, filePane.style.transitionTimingFunction, "scrim easing must match drawer exactly");
  assert.match(filePane.style.transitionTimingFunction, /^cubic-bezier\(\.33, [0-9.]+, \.67, [0-9.]+\)$/, "dynamic velocity-matched bezier applied");

  filePane.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(filePane.hidden, true, "drawer hides on transform transitionend");
  assert.equal(fileScrim.hidden, true, "scrim hides on transform transitionend");
  assertCleanDismissStyles(filePane, "filePane after fast flick");
  assertCleanDismissStyles(fileScrim, "fileScrim after fast flick");

  // 2b) Slow drag shallow release via #fv-body touch pull-from-top vs slow drag past halfway
  const runSlowPull = (targetDy) => {
    T.showFilePane({ immediate: true });
    fvBody.scrollTop = 0;
    fvBody.dispatch("touchstart", { touches: [{ clientX: 195, clientY: 160 }], target: fvBody });
    setTrackReflow(true);
    advanceTime(60);
    fvBody.dispatch("touchmove", { touches: [{ clientX: 195, clientY: 160 + Math.round(targetDy * 0.4) }], target: fvBody });
    flushRAF(80);
    fvBody.dispatch("touchmove", { touches: [{ clientX: 195, clientY: 160 + targetDy }], target: fvBody });
    flushRAF(80);
    // Pause >120ms before lifting finger so release velocity ~ 0
    advanceTime(130);
    fvBody.dispatch("touchend", {});
    setTrackReflow(false);
    assert.equal(getReflowReads().length, 0, "scroll-area pull-dismiss must trigger 0 forced reflows");
    const dur = parseInt(filePane.style.transitionDuration, 10);
    // Let failsafe timer settle without transitionend to test fallback cleanup
    advanceTimers(dur + 80);
    assert.equal(filePane.hidden, true, "failsafe timer hides drawer when transitionend absent");
    assertCleanDismissStyles(filePane, "filePane after failsafe");
    assertCleanDismissStyles(fileScrim, "fileScrim after failsafe");
    return dur;
  };
  const slowShallowDur = runSlowPull(110);
  const slowHalfDur = runSlowPull(480);
  assert.ok(fastDurMs < slowShallowDur - 40, "fast flick (" + fastDurMs + "ms) must be much shorter than slow shallow release (" + slowShallowDur + "ms)");
  assert.ok(slowHalfDur < slowShallowDur - 25, "slow drag past half (" + slowHalfDur + "ms) must be shorter than slow shallow release (" + slowShallowDur + "ms)");
  assert.ok(slowShallowDur <= 210 && slowHalfDur >= 90, "slow release durations must stay in [90, 210]ms");

  // 2c) Tap close does NOT attach .is-drag-dismissing or inline duration (uses crisp CSS exit curve)
  T.showFilePane({ immediate: true });
  T.closeFilePane({ dismissAll: true });
  assert.equal(filePane.classList.contains("is-sheet-closing"), true, "tap close adds .is-sheet-closing");
  assert.equal(filePane.classList.contains("is-drag-dismissing"), false, "tap close must not add .is-drag-dismissing");
  assert.equal(filePane.style.transitionDuration, "", "tap close uses CSS default exit duration");
  filePane.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(filePane.hidden, true);
  assertCleanDismissStyles(filePane, "filePane after tap close");

  // 2d) Mid-dismiss reopen clears dismiss classes/styles and cancels hide timer
  T.showFilePane({ immediate: true });
  fvHandle.dispatch("pointerdown", { pointerId: 2, pointerType: "touch", clientX: 195, clientY: 100 });
  advanceTime(20);
  fvHandle.dispatch("pointermove", { pointerId: 2, pointerType: "touch", clientX: 195, clientY: 260 });
  flushRAF(16);
  fvHandle.dispatch("pointerup", { pointerId: 2, pointerType: "touch", clientX: 195, clientY: 260 });
  assert.equal(filePane.classList.contains("is-drag-dismissing"), true);
  T.showFilePane();
  assert.equal(filePane.hidden, false, "reopen mid-dismiss keeps drawer open");
  assert.equal(filePane.classList.contains("is-drag-dismissing"), false, "reopen clears .is-drag-dismissing");
  assert.equal(filePane.style.transitionDuration, "", "reopen clears inline transitionDuration");
  assert.equal(filePane.style.getPropertyValue("--sheet-dismiss-dur"), "", "reopen clears --sheet-dismiss-dur");
  advanceTimers(500);
  assert.equal(filePane.hidden, false, "old dismiss timer must not hide reopened drawer");
}

// ─── 3. Mobile (390x844) dialog.sheet & popover (.pick-pop.sheet) slideOutOnDismiss:true ───
{
  const env = createEnv({ width: 390, height: 844, coarse: true });
  const { T, flushRAF, advanceTime, advanceTimers, assertCleanDismissStyles } = env;
  const { launchDialog, launchHead } = env.els;

  // 3a) dialog fast flick vs slow release
  const flickLaunch = (stepMs, pauseMs, endY) => {
    launchDialog.showModal();
    assert.equal(launchDialog.open, true);
    launchHead.dispatch("pointerdown", { pointerId: 10, pointerType: "touch", clientX: 195, clientY: 200 });
    advanceTime(stepMs);
    launchHead.dispatch("pointermove", { pointerId: 10, pointerType: "touch", clientX: 195, clientY: endY });
    flushRAF(stepMs);
    if (pauseMs > 0) advanceTime(pauseMs);
    launchHead.dispatch("pointerup", { pointerId: 10, pointerType: "touch", clientX: 195, clientY: endY });
    assert.equal(launchDialog.classList.contains("is-drag-dismissing"), true, "dialog.sheet adds .is-drag-dismissing");
    assert.equal(launchDialog.style.getPropertyValue("--sheet-backdrop-opacity"), "0", "dialog backdrop fades to 0");
    const dur = parseInt(launchDialog.style.transitionDuration, 10);
    assert.equal(launchDialog.style.getPropertyValue("--sheet-dismiss-dur"), dur + "ms", "dialog sets --sheet-dismiss-dur for ::backdrop");
    launchDialog.dispatch("transitionend", { propertyName: "transform" });
    assert.equal(launchDialog.open, false, "dialog closes on transitionend");
    flushRAF(16);
    advanceTimers(60);
    assert.equal(launchDialog.classList.contains("is-drag-closed"), false, "dialog clears .is-drag-closed after settle");
    assertCleanDismissStyles(launchDialog, "launchDialog after dismiss");
    return dur;
  };
  const dlgFast = flickLaunch(12, 0, 380);
  const dlgSlow = flickLaunch(90, 140, 310);
  assert.ok(dlgFast >= 90 && dlgFast <= 145, "dialog fast flick duration must be fast, got " + dlgFast);
  assert.ok(dlgFast < dlgSlow - 35, "dialog fast flick (" + dlgFast + ") must be shorter than slow release (" + dlgSlow + ")");

  // 3b) Custom slideOutOnDismiss:true sheet (.pick-pop.sheet + .pick-back)
  const mockPick = env.makeEl("test-pick", "DIV", ["pick-pop", "sheet"]);
  const mockPickBack = env.makeEl("test-pick-back", "DIV", ["pick-back"]);
  mockPick._setSize(390, 420);
  let pickOpen = true;
  T.bindDrawerSheetDrag(mockPick, mockPickBack, [mockPick], () => pickOpen, () => { pickOpen = false; mockPick.hidden = true; mockPickBack.hidden = true; }, {
    isSheetMode: () => true,
    slideOutOnDismiss: true,
    handleClickCloses: false,
  });
  mockPick.dispatch("pointerdown", { pointerId: 11, pointerType: "touch", clientX: 195, clientY: 420 });
  advanceTime(12);
  mockPick.dispatch("pointermove", { pointerId: 11, pointerType: "touch", clientX: 195, clientY: 570 });
  flushRAF(12);
  mockPick.dispatch("pointerup", { pointerId: 11, pointerType: "touch", clientX: 195, clientY: 570 });
  assert.equal(mockPick.classList.contains("is-drag-dismissing"), true);
  assert.equal(mockPickBack.classList.contains("is-drag-dismissing"), true);
  assert.equal(mockPickBack.style.transitionDuration, mockPick.style.transitionDuration, "popover scrim duration matches sheet");
  mockPick.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(pickOpen, false);
  // 3c) .wd-todo-sheet pull-dismiss (slideOutOnDismiss:true)
  const mockTodo = env.makeEl("test-wd-todo-sheet", "DIV", ["wd-todo-sheet"]);
  const mockTodoList = env.makeEl("test-wd-todo-list", "DIV");
  mockTodo.appendChild(mockTodoList);
  mockTodo._setSize(390, 340);
  let todoOpen = true;
  T.bindDrawerSheetDrag(mockTodo, null, [], () => todoOpen, () => { todoOpen = false; }, {
    scrollAreas: [mockTodoList],
    isSheetMode: () => true,
    handleClickCloses: false,
    slideOutOnDismiss: true,
    stopTouchPropagation: true,
    thresholdRatio: 0.24,
    thresholdMin: 56,
    thresholdMax: 84,
  });
  mockTodoList.scrollTop = 0;
  mockTodoList.dispatch("touchstart", { touches: [{ clientX: 195, clientY: 500 }], target: mockTodoList });
  advanceTime(12);
  mockTodoList.dispatch("touchmove", { touches: [{ clientX: 195, clientY: 540 }], target: mockTodoList });
  flushRAF(12);
  mockTodoList.dispatch("touchmove", { touches: [{ clientX: 195, clientY: 640 }], target: mockTodoList });
  flushRAF(12);
  mockTodoList.dispatch("touchend", {});
  assert.equal(mockTodo.classList.contains("is-drag-dismissing"), true, "wd-todo-sheet adds .is-drag-dismissing");
  const todoDur = parseInt(mockTodo.style.transitionDuration, 10);
  assert.ok(todoDur >= 90 && todoDur <= 145, "wd-todo-sheet fast flick duration must be fast, got " + todoDur);
  mockTodo.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(todoOpen, false, "wd-todo-sheet closes after transitionend");
  assertCleanDismissStyles(mockTodo, "wd-todo-sheet after dismiss");
}

// ─── 4. Mobile (390x844) & Tablet (820x1180) .notepane + tablet horizontal right-swipe .side-drawer ───
{
  const env = createEnv({ width: 390, height: 844, coarse: true });
  const { T, flushRAF, advanceTime, setViewport, setTrackReflow, getReflowReads, assertCleanDismissStyles } = env;
  const { calicoView, notesPane, notesScrim, npHandle, filePane, fileScrim } = env.els;

  // 4a) Mobile vertical drag on .notepane preserves ", 0ms" visibility duration
  T.setNotesOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(notesPane.classList.contains("is-hidden"), false);
  npHandle.dispatch("pointerdown", { pointerId: 20, pointerType: "touch", clientX: 195, clientY: 120 });
  setTrackReflow(true);
  advanceTime(14);
  npHandle.dispatch("pointermove", { pointerId: 20, pointerType: "touch", clientX: 195, clientY: 290 });
  flushRAF(14);
  npHandle.dispatch("pointerup", { pointerId: 20, pointerType: "touch", clientX: 195, clientY: 290 });
  setTrackReflow(false);
  assert.equal(getReflowReads().length, 0, "notebook mobile drag must trigger 0 forced reflows");
  assert.equal(notesPane.classList.contains("is-drag-dismissing"), true);
  assert.equal(notesScrim.classList.contains("is-drag-dismissing"), true);
  assert.match(notesPane.style.transitionDuration, /^\d+ms, 0ms$/, "notepane keeps visibility at 0ms duration: " + notesPane.style.transitionDuration);
  assert.match(notesPane.style.transitionTimingFunction, /^cubic-bezier\([^)]+\), linear$/, "notepane keeps visibility timing linear");
  const npMobDur = parseInt(notesPane.style.transitionDuration, 10);
  assert.equal(notesScrim.style.transitionDuration, npMobDur + "ms", "notesScrim syncs fade duration with notepane");
  notesPane.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(calicoView.classList.contains("is-notes-closing"), false);
  assertCleanDismissStyles(notesPane, "notesPane mobile after dismiss");
  assertCleanDismissStyles(notesScrim, "notesScrim mobile after dismiss");

  // 4b) Tablet 820x1180 horizontal right-swipe on .notepane
  setViewport(820, 1180, true);
  T.setNotesOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(notesPane.classList.contains("is-hidden"), false);
  notesPane.dispatch("touchstart", { touches: [{ clientX: 440, clientY: 300 }], target: notesPane });
  setTrackReflow(true);
  advanceTime(14);
  notesPane.dispatch("touchmove", { touches: [{ clientX: 520, clientY: 302 }], target: notesPane });
  flushRAF(14);
  notesPane.dispatch("touchmove", { touches: [{ clientX: 660, clientY: 304 }], target: notesPane });
  flushRAF(14);
  notesPane.dispatch("touchend", {});
  setTrackReflow(false);
  assert.equal(getReflowReads().length, 0, "tablet right-swipe on notepane must trigger 0 forced reflows");
  assert.equal(notesPane.classList.contains("is-drag-dismissing"), true, "tablet right-swipe sets .is-drag-dismissing on notepane");
  assert.equal(notesScrim.classList.contains("is-drag-dismissing"), true, "tablet right-swipe sets .is-drag-dismissing on notesScrim");
  const npTabDur = parseInt(notesPane.style.transitionDuration, 10);
  assert.ok(npTabDur >= 90 && npTabDur <= 140, "tablet fast right-flick on notepane must be fast, got " + npTabDur);
  notesPane.dispatch("transitionend", { propertyName: "transform" });
  assertCleanDismissStyles(notesPane, "notesPane tablet after right-swipe");
  assertCleanDismissStyles(notesScrim, "notesScrim tablet after right-swipe");

  // 4c) Tablet 820x1180 horizontal right-swipe on .side-drawer (#file-view): fast flick vs slow drag
  const runRightSwipeFile = (stepMs, pauseMs, dx) => {
    T.showFilePane({ immediate: true });
    assert.equal(filePane.hidden, false);
    filePane.dispatch("touchstart", { touches: [{ clientX: 400, clientY: 320 }], target: filePane });
    setTrackReflow(true);
    advanceTime(stepMs);
    filePane.dispatch("touchmove", { touches: [{ clientX: 400 + Math.round(dx * 0.4), clientY: 321 }], target: filePane });
    flushRAF(stepMs);
    filePane.dispatch("touchmove", { touches: [{ clientX: 400 + dx, clientY: 322 }], target: filePane });
    flushRAF(stepMs);
    assert.match(filePane.style.transform, /^translate3d\(\d+px, 0, 0\)$/, "tablet right-swipe uses pure translate3d(dx, 0, 0)");
    if (pauseMs > 0) advanceTime(pauseMs);
    filePane.dispatch("touchend", {});
    setTrackReflow(false);
    assert.equal(getReflowReads().length, 0, "tablet right-swipe on side-drawer triggers 0 forced reflows");
    assert.equal(filePane.classList.contains("is-drag-dismissing"), true);
    assert.equal(fileScrim.classList.contains("is-drag-dismissing"), true);
    const dur = parseInt(filePane.style.transitionDuration, 10);
    assert.equal(fileScrim.style.transitionDuration, dur + "ms", "tablet scrim fade duration matches drawer");
    filePane.dispatch("transitionend", { propertyName: "transform" });
    assert.equal(filePane.hidden, true);
    assertCleanDismissStyles(filePane, "filePane tablet after right-swipe");
    assertCleanDismissStyles(fileScrim, "fileScrim tablet after right-swipe");
    return dur;
  };
  const tabFast = runRightSwipeFile(12, 0, 180);
  const tabSlow = runRightSwipeFile(85, 140, 130);
  assert.ok(tabFast >= 90 && tabFast <= 140, "tablet fast right-flick must be <=140ms, got " + tabFast);
  assert.ok(tabFast < tabSlow - 35, "tablet fast flick (" + tabFast + "ms) must be shorter than slow release (" + tabSlow + "ms)");
}

// ─── 5. prefers-reduced-motion: reduce zero-delay bypass ───
{
  const env = createEnv({ width: 390, height: 844, coarse: true, reducedMotion: true });
  const { T, flushRAF, advanceTime, setViewport, assertCleanDismissStyles } = env;
  const { filePane, fileScrim, fvHandle, notesPane, notesScrim, npHandle, launchDialog, launchHead } = env.els;

  // 5a) Side drawer
  T.showFilePane({ immediate: true });
  fvHandle.dispatch("pointerdown", { pointerId: 30, pointerType: "touch", clientX: 195, clientY: 120 });
  advanceTime(16);
  fvHandle.dispatch("pointermove", { pointerId: 30, pointerType: "touch", clientX: 195, clientY: 280 });
  flushRAF(16);
  fvHandle.dispatch("pointerup", { pointerId: 30, pointerType: "touch", clientX: 195, clientY: 280 });
  assert.equal(filePane.hidden, true, "reduced-motion hides drawer synchronously on release (0ms)");
  assert.equal(fileScrim.hidden, true, "reduced-motion hides scrim synchronously");
  assertCleanDismissStyles(filePane, "filePane reduced-motion");
  assertCleanDismissStyles(fileScrim, "fileScrim reduced-motion");

  // 5b) Dialog sheet
  launchDialog.showModal();
  launchHead.dispatch("pointerdown", { pointerId: 31, pointerType: "touch", clientX: 195, clientY: 200 });
  advanceTime(16);
  launchHead.dispatch("pointermove", { pointerId: 31, pointerType: "touch", clientX: 195, clientY: 360 });
  flushRAF(16);
  launchHead.dispatch("pointerup", { pointerId: 31, pointerType: "touch", clientX: 195, clientY: 360 });
  assert.equal(launchDialog.open, false, "reduced-motion closes dialog synchronously (0ms)");
  assertCleanDismissStyles(launchDialog, "launchDialog reduced-motion");

  // 5c) Tablet right-swipe on notebook
  setViewport(820, 1180, true);
  T.setNotesOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  notesPane.dispatch("touchstart", { touches: [{ clientX: 440, clientY: 300 }], target: notesPane });
  advanceTime(16);
  notesPane.dispatch("touchmove", { touches: [{ clientX: 620, clientY: 302 }], target: notesPane });
  flushRAF(16);
  notesPane.dispatch("touchend", {});
  assert.equal(notesPane.classList.contains("is-hidden"), true, "reduced-motion hides notepane synchronously");
  assertCleanDismissStyles(notesPane, "notesPane reduced-motion");
  assertCleanDismissStyles(notesScrim, "notesScrim reduced-motion");
}

console.log("ALL_MOBILE_DRAWER_DISMISS_FEEL_RUNTIME_OK");
`

	out, err := runNodeScript(t, filepath.Join(".."), script, ".")
	if err != nil {
		t.Fatalf("mobile drawer dismiss feel runtime JS tests failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_MOBILE_DRAWER_DISMISS_FEEL_RUNTIME_OK") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
