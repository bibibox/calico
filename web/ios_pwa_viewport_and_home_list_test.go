package web

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestIOSPWAViewportAndMobileHomeListRegression guards against real iPhone
// standalone PWA / mobile Safari viewport & header regressions:
//  1. When WebKit leaves BOTH window.innerHeight and visualViewport.height stuck
//     at the keyboard-shrunk height (~571px / ~556px on a 420x912 screen),
//     calico must NEVER fabricate #app height from screen.height or a stale
//     baseline (which pushed the bottom composer past the real viewport clip
//     edge and sliced chat text in half). Instead #app strictly tracks the real
//     drawable viewport, clears .is-kb-open, triggers lightweight native
//     window.scrollTo(0, 0) reset, and expands back to 912px as soon as the real
//     viewport recovers (while still healing asymmetric innerHeight vs vv gaps).
//  2. Mobile (<=760px) lifts html/body overflow: clip lock back to overflow:
//     hidden while preserving iPadOS (>760px) #app height: 100% overflow: clip
//     and html overflow: clip guardrails, and .calico-top::after adds a ~10px
//     pointer-events: none bottom fade without backdrop-filter or heavy shadow.
//  3. Leaving #/calico to mobile Home while #super-input remained focused runs
//     resetWideKeyboardInsetsOnRoute() after #v-calico is parked, blurring it
//     and reconciling the real viewport.
//  4. Mobile home running count (#live-count "3 个在跑") and #live-list
//     rendered rows stay 100% consistent across initial and incremental
//     renders; #nav-calico-sub carries only the main chat status.
func TestIOSPWAViewportAndMobileHomeListRegression(t *testing.T) {
	t.Parallel()

	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webJS = bundle.readWebAppJS(rootDir);
const webCSS = bundle.readWebAppCSS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// Static WebKit, mobile/iPad overflow breakpoint, header fade, and no-screen.height invariants.
{
  const label = "web/app.css", css = webCSS;
  assert.ok(
    css.includes("html { overflow: hidden; overflow: clip; overscroll-behavior: none; }"),
    label + ": preserve base html overflow:clip for wide/iPadOS screens",
  );
  assert.ok(
    /@media\s*\(max-width:\s*760px\)\s*\{\s*html,\s*body\s*\{\s*overflow:\s*hidden;\s*\}\s*\}/.test(css),
    label + ": mobile <=760px must lift html/body overflow:clip lock",
  );
  assert.ok(
    css.includes("@media (min-width: 761px) {\n  .app { position: relative; height: 100%; grid-template-rows: minmax(0, 100%); overflow: hidden; overflow: clip; }"),
    label + ": preserve iPadOS #app height:100% overflow:clip invariant",
  );
  assert.ok(
    css.includes("@media (max-width: 760px) and (pointer: coarse) {\n  .app { position: fixed; top: 0; left: 0; right: 0; transform: translate3d(0, var(--vtop, 0px), 0); }"),
    label + ": preserve narrow touch fixed #app shell",
  );
  assert.equal(css.includes("#v-calico { contain: strict"), false, label + ": #v-calico must not use contain: strict");

  const fadeMatch = /\.calico-top::after\s*\{([^}]+)\}/.exec(css);
  assert.ok(fadeMatch, label + ": missing .calico-top::after bottom fade rule");
  const fadeBody = fadeMatch[1];
  for (const want of ["content: \"\";", "position: absolute;", "top: 100%;", "height: 10px;", "pointer-events: none;", "linear-gradient(to bottom,", "var(--bg)", "transparent"]) {
    assert.ok(fadeBody.includes(want), label + ": .calico-top::after missing " + want);
  }
  for (const forbidden of ["backdrop-filter", "box-shadow"]) {
    assert.equal(fadeBody.includes(forbidden), false, label + ": .calico-top::after must not use " + forbidden);
  }
}

{
  const label = "web/app.js", js = webJS;
  const noCommentsJS = js.replace(/\/\*[\s\S]*?\*\//g, "").replace(/(^|[^:\\])\/\/[^\n]*/g, "$1");
  assert.equal(noCommentsJS.includes("iosStandaloneScreenHeight"), false, label + ": must not inflate #app height with iosStandaloneScreenHeight");
  assert.equal(/\bscreen\.height\b/.test(noCommentsJS), false, label + ": must not fabricate viewport height from screen.height");
  assert.equal(noCommentsJS.includes("sc.height"), false, label + ": must not fabricate viewport height from sc.height");
}

function makeClassList(initial = []) {
  const set = new Set(initial);
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function bootEnv(appSrc, label, initOpts = {}) {
  let nowMs = 10000;
  let timerSeq = 1;
  const timers = new Map();
  const rafs = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const scrollToCalls = [];

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _height = "", _html = "", _text = "";
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      type: tagName === "INPUT" ? "text" : "",
      hidden: false, inert: false, disabled: false, readOnly: false, value: "", open: true, tabIndex: 0,
      className: "", title: "", href: "",
      scrollTop: 0, scrollHeight: 1600, clientHeight: 620, scrollWidth: 420, clientWidth: 420,
      offsetParent: {}, isConnected: true, children: [], dataset: {},
      classList: makeClassList(),
      _qs: {}, _qsa: {},
      get innerHTML() { return _html; },
      set innerHTML(v) { _html = String(v ?? ""); },
      get textContent() { return _text; },
      set textContent(v) { _text = String(v ?? ""); },
      style: {
        transform: "", opacity: "", transition: "", width: "", marginBottom: "", willChange: "",
        get height() { return _height; },
        set height(v) { _height = String(v); },
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
      querySelector(s) { return el._qs[s] || getEl(s); },
      querySelectorAll(s) { return el._qsa[s] || []; },
      closest(s) {
        let cur = el;
        while (cur) {
          if (s === ".view" && cur._isView) return cur;
          if (s === ".side" && cur._isSide) return cur;
          cur = cur.parentElement || null;
        }
        return null;
      },
      contains(n) { return n === el; },
      matches(s) {
        if (tagName === "TEXTAREA") return /textarea/i.test(s);
        if (tagName === "INPUT") return /input/i.test(s);
        return false;
      },
      focus() { doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = bodyEl; },
      append() {}, appendChild(c) { el.children.push(c); c.parentElement = el; return c; },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      replaceChildren() { el.children = []; },
      getAnimations() { return []; },
      getBoundingClientRect() { return { top: 0, left: 0, right: el.clientWidth, bottom: el.clientHeight, width: el.clientWidth, height: el.clientHeight }; },
    };
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = id.endsWith("-input") || id === "input" ? "TEXTAREA" : "DIV";
      const el = makeEl(id, tag);
      el.parentElement = makeEl(id + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const sel of [
    "#app", ".side", "#side-full", "#side-rail", "#side-scrim", ".side-scroll", ".main", "#v-calico",
    "#v-auto", "#v-devices", "#v-prefs", "#v-ext", "#v-file", "#detail", "#gone",
    "#super-thread", "#super-composer", "#super-input", "#super-jump", "#super-jump-badge",
    "#pending-wrap", "#pending-bar", "#pending-list", "#file-view", "#thread-drawer",
    "#worker-drawer", "#notes-pane", "#super-search", "#quota-popover", "#login", "#toasts",
    "#live-group", "#live-list", "#live-count", "#recent-group", "#recent-list", "#shell-group", "#shells", "#shell-count",
    "#nav-calico-sub", "#nav-calico-dot", "#nav-pending", "#rail-live", "#rail-live-sep",
  ]) getEl(sel);

  const appEl = getEl("#app");
  const mainEl = getEl(".main");
  const sideEl = getEl(".side");
  const colEl = getEl("#v-calico");
  const superInput = getEl("#super-input");
  const recentFindInput = getEl("#recent-find-input");
  sideEl._isSide = true;
  colEl._isView = true;
  superInput.parentElement = colEl;
  recentFindInput.parentElement = sideEl;
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#super-search").hidden = true;

  const initW = initOpts.width ?? 420;
  const initInnerH = initOpts.innerHeight ?? 912;
  const initVVH = initOpts.vvHeight ?? initInnerH;
  const standalone = initOpts.standalone ?? true;
  const platform = initOpts.platform ?? "iPhone";
  const ua = initOpts.userAgent ?? "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148";
  const scr = initOpts.screen === undefined ? { width: 420, height: 912 } : initOpts.screen;

  const fakeVV = {
    width: initW, height: initVVH, offsetTop: initOpts.vvTop ?? 0, scale: 1,
    _l: new Map(),
    addEventListener(t, fn) { if (!this._l.has(t)) this._l.set(t, []); this._l.get(t).push(fn); },
    dispatch(t) { for (const fn of [...(this._l.get(t) || [])]) fn({ type: t }); },
  };
  const rootEl = makeEl("html", "HTML");
  const bodyEl = makeEl("body", "BODY");
  const doc = {
    documentElement: rootEl, body: bodyEl, hidden: false, activeElement: bodyEl, visibilityState: "visible",
    hasFocus: () => true,
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (t) => makeEl("", t.toUpperCase()),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
    addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener: () => {},
    dispatchEvent: () => {},
    dispatch: (t, ev = {}) => { for (const fn of [...(docListeners.get(t) || [])]) fn({ type: t, target: doc.activeElement || bodyEl, ...ev }); },
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams, Intl,
    document: doc,
    innerWidth: initW, innerHeight: initInnerH, scrollY: 0, scrollX: 0, pageYOffset: 0, devicePixelRatio: 3,
    screen: scr,
    visualViewport: fakeVV,
    navigator: { userAgent: ua, platform, standalone, maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: initOpts.hash ?? "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/" + (initOpts.hash ?? "#/calico") },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({
      matches: q.includes("display-mode: standalone") ? standalone
        : (q.includes("pointer: coarse") || q.includes("hover: none")) ? true
        : q.includes("max-width: 760px") ? ctx.innerWidth <= 760
        : q.includes("max-width: 1000px") ? ctx.innerWidth <= 1000
        : false,
      addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "0px", paddingLeft: "0", paddingRight: "0" }),
    performance: { now: () => nowMs },
    requestAnimationFrame: (fn) => { const id = timerSeq++; rafs.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, ms) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => timerSeq++, clearInterval: () => {},
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: () => {},
    dispatchEvent: (ev) => { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
    scrollTo: (x, y) => { scrollToCalls.push([x, y]); ctx.scrollX = x; ctx.scrollY = y; },
    fetch: () => new Promise(() => {}),
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    CSS: { escape: (s) => String(s), supports: () => false },
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const probe =
    "\nwindow.__BUG_TEST = {\n" +
    "  setVH, forceResetStuckViewport, resetWideKeyboardInsetsOnRoute, route, renderSide, renderSessions,\n" +
    "  getState: () => ({ lastVHNum, lastFH, narrowBaseH, lastIsKbOpen, staleVV: staleVVUntilNextFocus, view }),\n" +
    "  setView: (v) => { view = v; },\n" +
    "  setLiveData: (st, sp) => {\n" +
    "    state = st;\n" +
    "    sup = normSup(sp);\n" +
    "    if (typeof invalidateWorkerLookup === 'function') invalidateWorkerLookup();\n" +
    "    if (typeof invalidateAgentLookup === 'function') invalidateAgentLookup();\n" +
    "  },\n" +
    "};\n";
  const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
  vm.runInNewContext(patched, ctx, { filename: label });

  const flushRAF = (dt = 16) => { nowMs += dt; const batch = rafs.splice(0); for (const r of batch) r.fn(nowMs); };
  const advanceTimers = (ms) => {
    const end = nowMs + ms;
    while (true) {
      let next = null;
      for (const [id, t] of timers) if (t.due <= end && (!next || t.due < next.due)) next = { id, ...t };
      if (!next) break;
      nowMs = next.due;
      timers.delete(next.id);
      next.fn();
    }
    nowMs = end;
  };
  return { ctx, doc, bodyEl, rootEl, appEl, mainEl, colEl, superInput, recentFindInput, fakeVV, getEl, T: ctx.__BUG_TEST, flushRAF, advanceTimers, scrollToCalls };
}

{
  const label = "web/app.js", appSrc = webJS;
  // ─── 1. iPhone Standalone PWA (420x912): BOTH innerHeight & visualViewport.height stay at 571 after dismiss ───
  // Must strictly track real drawable viewport (571px, NEVER inflate to screen.height=912px),
  // clear .is-kb-open, run native window.scrollTo(0, 0) reset, and recover to 912px once real viewport recovers.
  {
    const E = bootEnv(appSrc, label, { width: 420, innerHeight: 912, vvHeight: 912, standalone: true, screen: { width: 420, height: 912 } });
    E.T.setView("calico");
    assert.equal(E.appEl.style.height, "912px", label + ": initial standalone PWA height is 912px");

    E.superInput.focus();
    E.doc.dispatch("focusin", { target: E.superInput });
    E.ctx.innerHeight = 571;
    E.fakeVV.height = 571;
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "571px", label + ": keyboard open tracks real 571px");
    assert.equal(E.appEl.classList.contains("is-kb-open"), true, label + ": keyboard open sets .is-kb-open");

    // Keyboard dismisses, WebKit leaves BOTH innerHeight=571 and visualViewport.height=571 stuck.
    E.scrollToCalls.length = 0;
    E.superInput.blur();
    E.doc.dispatch("focusout", { target: E.superInput });
    E.advanceTimers(400); // 120ms native reset + 380ms blur watchdog
    E.flushRAF();
    assert.equal(E.appEl.style.height, "571px", label + ": must NOT fabricate screen.height=912px when real viewport is 571px");
    assert.equal(E.rootEl.style.getPropertyValue("--vh"), "571px", label + ": :root --vh matches real 571px drawable viewport");
    assert.equal(E.appEl.classList.contains("is-kb-open"), false, label + ": .is-kb-open cleared after dismiss");
    assert.equal(E.T.getState().narrowBaseH, 571, label + ": narrowBaseH aligns to real 571px until viewport recovers");
    assert.equal(E.T.getState().staleVV, false, label + ": matched real viewport does not set staleVVUntilNextFocus");
    assert.ok(E.scrollToCalls.some(([x, y]) => x === 0 && y === 0), label + ": keyboard dismiss performs lightweight native scrollTo(0, 0) reset");

    // Follow-up ticks while still 571/571 stay safely inside real 571px viewport (composer stays visible & tappable).
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "571px", label + ": follow-up tick stays at real 571px");

    // Once WebKit natively restores the real viewport to 912px, #app immediately recovers to 912px.
    E.ctx.innerHeight = 912;
    E.fakeVV.height = 912;
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    E.advanceTimers(160);
    assert.equal(E.appEl.style.height, "912px", label + ": real viewport recovery restores #app to 912px");
    assert.equal(E.rootEl.style.getPropertyValue("--vh"), "912px", label + ": real viewport recovery restores :root --vh to 912px");
    assert.equal(E.T.getState().narrowBaseH, 912, label + ": narrowBaseH rises back to 912");

    // Asymmetric case: innerHeight=912 while vv.height stays stuck at 556 -> heals to real innerHeight=912px and re-focus shrinks back to 556px.
    E.superInput.focus();
    E.doc.dispatch("focusin", { target: E.superInput });
    E.fakeVV.height = 556;
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "556px", label + ": asymmetric keyboard open tracks 556px");
    E.superInput.blur();
    E.doc.dispatch("focusout", { target: E.superInput });
    E.advanceTimers(400);
    E.flushRAF();
    assert.equal(E.appEl.style.height, "912px", label + ": real innerHeight=912 heals stale vv=556 to 912px");
    assert.equal(E.T.getState().staleVV, true, label + ": stale vv=556 vs real innerHeight=912 sets staleVVUntilNextFocus");
    E.superInput.focus();
    E.doc.dispatch("focusin", { target: E.superInput });
    E.flushRAF();
    assert.equal(E.appEl.style.height, "556px", label + ": re-focus after staleVV re-shrinks #app to 556px");
    assert.equal(E.appEl.classList.contains("is-kb-open"), true, label + ": re-focus re-enables .is-kb-open");

    // Leaving #/calico to mobile Home (#/) while #super-input is still focused parks #v-calico, blurs it, and restores real 912px.
    E.ctx.location.hash = "";
    E.T.route();
    E.flushRAF();
    assert.notEqual(E.doc.activeElement, E.superInput, label + ": route leave to mobile Home blurs focused input in parked #v-calico");
    assert.equal(E.appEl.style.height, "912px", label + ": mobile Home opens at real full 912px");
    assert.equal(E.appEl.classList.contains("is-kb-open"), false, label + ": mobile Home clears .is-kb-open");
  }

  // ─── 2. iPhone Standalone PWA (420x912): innerHeight lags at 556 while vv.height recovered to 912 ───
  {
    const E = bootEnv(appSrc, label, { width: 420, innerHeight: 912, vvHeight: 912, standalone: true, screen: { width: 420, height: 912 } });
    E.T.setView("calico");
    E.superInput.focus();
    E.doc.dispatch("focusin", { target: E.superInput });
    E.ctx.innerHeight = 556;
    E.fakeVV.height = 556;
    E.fakeVV.dispatch("resize");
    E.flushRAF();

    E.superInput.blur();
    E.doc.dispatch("focusout", { target: E.superInput });
    E.fakeVV.height = 912; // vv recovered, innerHeight still lagging at 556
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "912px", label + ": recovered vv=912 overrides lagging innerHeight=556");

    // 380ms & 750ms watchdogs must NOT shrink #app back down to lagging innerHeight=556!
    E.advanceTimers(800);
    E.flushRAF();
    assert.equal(E.appEl.style.height, "912px", label + ": watchdogs keep 912px when innerHeight lags behind vv=912");
    assert.equal(E.T.getState().narrowBaseH, 912, label + ": narrowBaseH stays 912 when innerHeight lags");
  }

  // ─── 3. iPhone Standalone PWA (420x912): cold boot never inflates #app via screen.height ───
  {
    const E = bootEnv(appSrc, label, { width: 420, innerHeight: 571, vvHeight: 571, standalone: true, screen: { width: 420, height: 912 } });
    assert.equal(E.appEl.style.height, "571px", label + ": cold boot with real 571/571 stays at 571px (no screen.height inflation)");
    assert.equal(E.rootEl.style.getPropertyValue("--vh"), "571px", label + ": cold boot sets :root --vh to real 571px");
    assert.equal(E.appEl.classList.contains("is-kb-open"), false, label + ": cold boot does not get stuck in .is-kb-open");

    // Cold boot with real innerHeight=912 and stale vv=556 still heals to real 912px.
    const E2 = bootEnv(appSrc, label, { width: 420, innerHeight: 912, vvHeight: 556, standalone: true, screen: { width: 420, height: 912 } });
    assert.equal(E2.appEl.style.height, "912px", label + ": cold boot with real innerHeight=912 and stale vv=556 heals to 912px");
    assert.equal(E2.appEl.classList.contains("is-kb-open"), false, label + ": cold boot asymmetric heal clears .is-kb-open");
  }

  // ─── 4. Non-standalone iPhone Safari (420x810): asymmetric vv heal, 64px URL bar shift, and touchend recovery ───
  {
    const E = bootEnv(appSrc, label, { width: 420, innerHeight: 810, vvHeight: 810, standalone: false, screen: { width: 420, height: 912 } });
    E.T.setView("calico");
    E.superInput.focus();
    E.doc.dispatch("focusin", { target: E.superInput });
    E.fakeVV.height = 470; // Safari vv-only shrink while layout innerHeight stays 810
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "470px");

    E.superInput.blur();
    E.doc.dispatch("focusout", { target: E.superInput });
    E.advanceTimers(400);
    E.flushRAF();
    assert.equal(E.appEl.style.height, "810px", label + ": non-standalone iPhone Safari heals stuck vv=470 back to real innerHeight=810px");
    assert.equal(E.T.getState().narrowBaseH, 810, label + ": non-standalone iPhone preserves narrowBaseH=810");

    // Genuine 64px Safari address bar expansion (810 -> 746, <= 100px) updates smoothly.
    E.ctx.innerHeight = 746;
    E.fakeVV.height = 746;
    E.fakeVV.dispatch("resize");
    E.flushRAF();
    assert.equal(E.appEl.style.height, "746px", label + ": 64px Safari toolbar shrink tracks 746px");

    // Silent viewport recovery (innerHeight restored to 810 without resize event) heals on touchend.
    E.ctx.innerHeight = 810; E.fakeVV.height = 810; E.fakeVV.dispatch("resize"); E.flushRAF();
    E.superInput.focus(); E.doc.dispatch("focusin", { target: E.superInput });
    E.fakeVV.height = 470; E.fakeVV.dispatch("resize"); E.flushRAF();
    E.doc.activeElement = E.bodyEl; // silent focus loss without focusout
    E.doc.dispatch("touchend", {});
    E.flushRAF();
    assert.equal(E.appEl.style.height, "810px", label + ": touchend heals silent unfocused stuck vv=470 back to real innerHeight=810px");
  }

  // ─── 5. Mobile Home 3 running tasks: #nav-calico-sub, #live-count, and #live-list stay 100% consistent ───
  {
    const E = bootEnv(appSrc, label, { width: 420, innerHeight: 912, vvHeight: 912, standalone: true, hash: "", screen: { width: 420, height: 912 } });
    const tBase = Date.parse("2026-12-13T04:00:00Z");
    const iso = (minAgo) => new Date(tBase - minAgo * 60e3).toISOString();
    const workers = [
      { name: "alpha-job", label: "Alpha Benchmark", kind: "claude", status: "working", pane_id: "w1:p1", cwd: "/tmp/proj", created_at: iso(18), ended: false },
      { name: "beta-job", label: "Beta Pipeline", kind: "codex", status: "working", pane_id: "w2:p1", cwd: "/tmp/proj", created_at: iso(42), ended: false },
      { name: "gamma-job", label: "Gamma Verify", kind: "claude", status: "retrying", pane_id: "w3:p1", cwd: "/tmp/proj", created_at: iso(5), ended: false },
    ];
    const agents = [
      { pane_id: "r0:p0", name: "calico", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/proj" },
      { pane_id: "w1:p1", name: "alpha-job", label: "Alpha Benchmark", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/proj", created_at: iso(18) },
      { pane_id: "w2:p1", name: "beta-job", label: "Beta Pipeline", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/proj", created_at: iso(42) },
      { pane_id: "w3:p1", name: "gamma-job", label: "Gamma Verify", kind: "claude", status: "retrying", is_agent: true, cwd: "/tmp/proj", created_at: iso(5) },
    ];
    E.T.setLiveData(
      { ok: true, agents, shells: [], machines: [{ id: "", name: "hub", local: true, online: true }, { id: "node2", name: "laptop", local: false, online: true }] },
      { router: { alive: true, status: "idle" }, workers, entries: [], pending: [], pinned: [] },
    );
    E.T.renderSide();

    const navSub = E.getEl("#nav-calico-sub").textContent;
    const liveCnt = E.getEl("#live-count").textContent;
    const liveHtml = E.getEl("#live-list").innerHTML;
    const liMatches = liveHtml.match(/<li><a class="item/g) || [];
    assert.equal(navSub, "空闲", label + ": #nav-calico-sub keeps only the main chat status (task count lives in the groups), got " + navSub);
    assert.equal(liveCnt, "3 个在跑", label + ": #live-count must report 3 running tasks");
    assert.equal(liMatches.length, 3, label + ": #live-list must render all 3 running tasks, got " + liMatches.length);
    for (const want of ["Alpha Benchmark", "Beta Pipeline", "Gamma Verify"]) {
      assert.ok(liveHtml.includes(want), label + ": #live-list must include " + want);
    }
    assert.equal(E.getEl("#shell-group").hidden, false, label + ": #shell-group stays visible below #live-group");

    // Incremental update tick must preserve all 3 rows without dropping any item.
    workers[2].status = "working";
    agents[3].status = "working";
    E.T.setLiveData(
      { ok: true, agents, shells: [], machines: [{ id: "", name: "hub", local: true, online: true }, { id: "node2", name: "laptop", local: false, online: true }] },
      { router: { alive: true, status: "idle" }, workers, entries: [], pending: [], pinned: [] },
    );
    E.T.renderSide();
    const liMatchesAfter = E.getEl("#live-list").innerHTML.match(/<li><a class="item/g) || [];
    assert.equal(E.getEl("#live-count").textContent, "3 个在跑", label + ": #live-count stays 3 after update");
    assert.equal(liMatchesAfter.length, 3, label + ": #live-list keeps all 3 rows after update");
  }
}

console.log("OK: iOS PWA viewport heal & mobile home 3-task list consistency verified");
`

	out, err := runNodeScript(t, filepath.Join(".."), jsTest, ".")
	if err != nil {
		t.Fatalf("iOS PWA viewport & mobile home list test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: iOS PWA viewport heal & mobile home 3-task list consistency verified") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
