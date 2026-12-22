package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIPhoneDuo3DResponsiveCSSContracts(t *testing.T) {
	t.Parallel()

	assembledCSS, err := AssembleAppCSS(rawFS)
	if err != nil {
		t.Fatalf("AssembleAppCSS: %v", err)
	}
	quotaCSS, err := os.ReadFile("quota.css")
	if err != nil {
		t.Fatalf("read quota.css: %v", err)
	}
	shareCardCSS, err := os.ReadFile("share-card.css")
	if err != nil {
		t.Fatalf("read share-card.css: %v", err)
	}

	css := stripCSSComments(string(assembledCSS))
	qcss := stripCSSComments(string(quotaCSS))
	scss := stripCSSComments(string(shareCardCSS))

	// 1. Ultra-short coarse landscape (594x368) vertical budget compression + P1-5 dialog cap
	if strings.Contains(css, "@media (max-height: 440px) and (pointer: coarse)") {
		t.Fatalf("web/app.css must scope ultra-short landscape media query with (orientation: landscape) so portrait keyboards are not caught")
	}
	for _, want := range []string{
		"@media (orientation: landscape) and (min-width: 480px) and (max-width: 760px) and (max-height: 440px) and (pointer: coarse)",
		"--head-h: 44px;",
		"max-height: min(76px, 22dvh);",
		".app.is-kb-open #pin-bar,",
		".app.is-kb-open #pending-wrap:not(.open)",
		"margin: 2px 0 0;",
		"min-width: 0;",
		"max-height: min(94dvh, calc(var(--vh, 100dvh) - 10px));",
		"box-sizing: border-box;",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing ultra-short landscape rule %q", want)
		}
	}

	// 2. Compact outer portrait / split view (382x580, 385x571)
	for _, want := range []string{
		"@media (max-width: 760px) and (max-height: 620px) and (pointer: coarse)",
		"--head-h: 48px;",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing compact portrait/split-view rule %q", want)
		}
	}

	// 3. Unfolded inner landscape (951x669): no horizontal padding clobber on .composer when kb open
	if strings.Contains(css, ".app.is-kb-open .composer { padding: 6px 14px 6px; }") {
		t.Fatalf("web/app.css still overrides horizontal .composer padding in 761px+ short coarse media query")
	}
	for _, want := range []string{
		"@media (min-width: 761px) and (max-height: 700px) and (pointer: coarse)",
		".app.is-kb-open .composer { padding-top: 6px; padding-bottom: 10px; }",
		"max-height: min(108px, 22dvh);",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing unfolded landscape kb rule %q", want)
		}
	}

	// 4. Medium-wide tall portrait (669x951) centered column & sheets
	for _, want := range []string{
		"@media (min-width: 560px) and (max-width: 760px) and (min-height: 700px)",
		"--duo-port-col: 580px;",
		"max-width: min(80%, 480px);",
		"width: min(580px, calc(100vw - 32px));",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing medium-wide portrait rule %q", want)
		}
	}

	// 5. Two-tier right drawer widths (900-1023px and 1024-1280px)
	for _, want := range []string{
		"@media (min-width: 900px) and (max-width: 1023px)",
		"width: min(560px, 62vw);",
		"@media (min-width: 1024px) and (max-width: 1280px)",
		"width: min(620px, 72vw);",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing two-tier drawer width rule %q", want)
		}
	}

	// 6. P0-3 / P2-2 header pop and quota rail pop max-height bounds
	if !strings.Contains(css, "max-height: min(540px, calc(var(--vh, 100dvh) - var(--head-h, 54px) - env(safe-area-inset-top, 0px) - 16px));") {
		t.Fatalf("web/app.css .chp-pop missing header-aware max-height bound")
	}
	for _, want := range []string{
		"margin: 12px 0 12px 12px;",
		"max-height: min(580px, calc(var(--vh, 100dvh) - 24px));",
		"@media (min-width: 560px) and (max-width: 760px) and (min-height: 700px)",
		"width: min(580px, calc(100vw - 32px));",
	} {
		if !strings.Contains(qcss, want) {
			t.Fatalf("web/quota.css missing rule %q", want)
		}
	}

	// 7. P0-6 landscape safe-area-inset-left / right
	for _, want := range []string{
		"--side-w: calc(54px + env(safe-area-inset-left, 0px));",
		"padding-left: env(safe-area-inset-left, 0px);",
		"env(safe-area-inset-right, 0px)",
		"env(safe-area-inset-left, 0px)",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing safe-area rule %q", want)
		}
	}

	// 8. P1-2 / P2-1 touch hit targets >=44px & 16px anti-zoom
	for _, want := range []string{
		".sr-btn::after { content: \"\"; position: absolute; inset: -5px; }",
		".sr-agent::after { content: \"\"; position: absolute; inset: -5px; }",
		".cbar .attach::after, .cbar .send::after { content: \"\"; position: absolute; inset: -6px; }",
		".d-head .back::after,",
		".id-name-input { font-size: 16px; }",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("web/app.css missing touch target / anti-zoom rule %q", want)
		}
	}
	if strings.Contains(css, "@media (max-width: 760px) and (pointer: coarse) {\n  #v-calico .d-head-acts") {
		t.Fatalf("header coarse hit-target rule must not be restricted to max-width: 760px")
	}
	if strings.Contains(css, "@media (max-width: 760px) and (pointer: coarse) {\n  .notepane .np-act-btn") {
		t.Fatalf("notepane coarse hit-target rule must not be restricted to max-width: 760px")
	}

	// 9. P1-5 share-card ultra-short landscape & safe-area
	for _, want := range []string{
		"@media (max-height: 440px)",
		"flex-wrap: nowrap;",
		"env(safe-area-inset-left, 0px)",
		"env(safe-area-inset-right, 0px)",
	} {
		if !strings.Contains(scss, want) {
			t.Fatalf("web/share-card.css missing rule %q", want)
		}
	}
}

func TestIPhoneDuoStateMachinesRuntimeJS(t *testing.T) {
	t.Parallel()

	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);
const quotaSrc = fs.readFileSync(path.join(rootDir, "web", "quota.js"), "utf8");
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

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

// ─── Part A: Main app.js VM (setVH 5-viewport :root --vh, chp-pop reset/clamp, shouldAutoFocusInput, drawer 760px cancel & 761-1000px right-swipe) ───
{
  let nowMs = 10000;
  let timerSeq = 1;
  const timers = new Map();
  const rafs = [];
  const docListeners = new Map();
  const winListeners = new Map();
  let pointerCoarse = true;
  let hoverNone = true;
  let trackReflow = false;
  const reflowReads = [];

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _height = "", _transform = "", _opacity = "", _willChange = "", _popOpen = false;
    let _rect = { top: 44, left: 12, right: 348, bottom: 380, width: 336, height: 336 };
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      type: tagName === "INPUT" ? "text" : "",
      hidden: false, inert: false, disabled: false, readOnly: false, value: "", open: false, tabIndex: 0,
      textContent: "", innerHTML: "", className: "", title: "", href: "",
      scrollTop: 0, scrollLeft: 0, scrollHeight: 1600, clientHeight: 500, scrollWidth: 382, clientWidth: 382,
      offsetParent: {}, isConnected: true, children: [], dataset: {},
      _focusCount: 0, _qs: {}, _qsa: {},
      classList: makeClassList(),
      get offsetWidth() { if (trackReflow) reflowReads.push("offsetWidth@" + id); return 460; },
      get offsetHeight() { if (trackReflow) reflowReads.push("offsetHeight@" + id); return 600; },
      style: {
        position: "", top: "", left: "", right: "", bottom: "", width: "", minWidth: "", maxWidth: "", maxHeight: "", transformOrigin: "", transition: "", marginBottom: "",
        get height() { return _height; },
        set height(v) { _height = String(v); },
        get transform() { return _transform; },
        set transform(v) { _transform = String(v); },
        get opacity() { return _opacity; },
        set opacity(v) { _opacity = String(v); },
        get willChange() { return _willChange; },
        set willChange(v) { _willChange = String(v); },
        setProperty(k, v) { styles.set(k, String(v)); if (k === "max-height") this.maxHeight = String(v); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); if (k === "max-height") this.maxHeight = ""; },
      },
      _setRect(r) { _rect = r; },
      getBoundingClientRect() { if (trackReflow) reflowReads.push("rect@" + id); return _rect; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
      dispatch(t, ev = {}) {
        const e = { type: t, target: ev.target || el, currentTarget: el, cancelable: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(s) { return el._qs[s] || getEl(s); },
      querySelectorAll(s) { return el._qsa[s] || []; },
      closest() { return null; },
      contains(n) { return n === el; },
      matches(s) {
        if (s === ":popover-open") return _popOpen;
        if (tagName === "TEXTAREA") return /textarea/i.test(s);
        if (tagName === "INPUT") return /input/i.test(s);
        return false;
      },
      showPopover() { _popOpen = true; },
      hidePopover() { _popOpen = false; },
      focus() { el._focusCount++; doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = bodyEl; },
      append() {}, appendChild(c) { el.children.push(c); c.parentElement = el; return c; },
      removeChild(c) { return c; }, replaceChildren() {}, getAnimations() { return []; },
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
    "#app", ".side", "#side-full", "#side-rail", "#side-scrim", ".main", "#v-calico",
    "#super-thread", "#super-composer", "#super-input", "#input", "#td-input", "#wd-input",
    "#super-jump", "#super-jump-badge", "#pending-wrap", "#pending-bar", "#pending-list",
    "#file-view", "#file-scrim", "#thread-drawer", "#thread-scrim", "#worker-drawer", "#worker-scrim",
    "#notes-pane", "#notes-scrim", "#super-search", "#quota-popover", "#login", "#toasts",
    "#calico-head-btn", "#calico-head-pop", "#wd-topic-menu", "#wd-more-menu",
  ]) getEl(sel);

  const appEl = getEl("#app");
  const superInput = getEl("#super-input");
  const paneEl = getEl("#file-view");
  const fileScrimEl = getEl("#file-scrim");
  const tdDrawerEl = getEl("#thread-drawer");
  const wdDrawerEl = getEl("#worker-drawer");
  const notesPaneEl = getEl("#notes-pane");
  const chpBtn = getEl("#calico-head-btn");
  const chpPop = getEl("#calico-head-pop");
  paneEl.hidden = true;
  tdDrawerEl.hidden = true;
  wdDrawerEl.hidden = true;
  getEl("#super-search").hidden = true;
  notesPaneEl.classList.add("is-hidden");

  const fakeVV = {
    width: 382, height: 580, offsetTop: 0, scale: 1, _l: new Map(),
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

  function HTMLElementCtor() {}
  HTMLElementCtor.prototype = { popover: "" };

  const ctx = {
    console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
    document: doc,
    innerWidth: 382, innerHeight: 580, scrollY: 0, scrollX: 0, pageYOffset: 0, devicePixelRatio: 3,
    visualViewport: fakeVV,
    navigator: { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)", platform: "iPhone", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({
      matches:
        q === "(min-width: 1px)" ? true
        : q.includes("pointer: coarse") ? pointerCoarse
        : q.includes("pointer: fine") ? !pointerCoarse
        : q.includes("hover: none") ? hoverNone
        : q.includes("hover: hover") ? !hoverNone
        : q.includes("max-width: 760px") ? ctx.innerWidth <= 760
        : q.includes("max-width: 1000px") ? ctx.innerWidth <= 1000
        : q.includes("min-width: 1281px") ? ctx.innerWidth >= 1281 && !pointerCoarse && !hoverNone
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
    scrollTo: (x, y) => { ctx.scrollX = x; ctx.scrollY = y; },
    fetch: () => new Promise(() => {}),
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() { this.readyState = 2; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    CSS: { escape: (s) => String(s), supports: (q) => String(q).includes("position-area") },
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: HTMLElementCtor,
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;

  const probe =
    "\nwindow.__DUO_TEST = {\n" +
    "  setVH, syncRootVHNow, shouldAutoFocusInput,\n" +
    "  initCalicoHeadPop, closeCalicoHeadPop, queueChpReposition, resetChpPopPos,\n" +
    "  syncDrawerScrimsForViewport, bindDrawerSheetDrag,\n" +
    "  getNarrowBaseH: () => narrowBaseH,\n" +
    "  getLastIsKbOpen: () => lastIsKbOpen,\n" +
    "  setView: (v) => { view = v; },\n" +
    "};\n";
  const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
  vm.runInNewContext(patched, ctx, { filename: "web/app.js" });
  const T = ctx.__DUO_TEST;
  T.setView("calico");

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
  const setViewport = (w, h, vvH = h) => {
    ctx.innerWidth = w;
    ctx.innerHeight = h;
    fakeVV.width = w;
    fakeVV.height = vvH;
    appEl.clientHeight = h;
    T.setVH();
  };

  // 1) 5-viewport :root --vh synchronization + P2-3 consumers (#wd-topic-menu, #wd-more-menu, #td-input)
  assert.equal(rootEl.style.getPropertyValue("--vh"), "580px", "initial 382x580 sets :root --vh=580px");
  for (const sel of ["#wd-topic-menu", "#wd-more-menu", "#td-input"]) {
    assert.equal(getEl(sel).style.getPropertyValue("--vh"), "580px", sel + " receives initial --vh");
  }

  setViewport(951, 669);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "669px", "382x580 -> 951x669 updates :root --vh=669px");

  setViewport(382, 580);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "580px", "951x669 -> 382x580 immediately resets :root --vh=580px (no stale 669px)");

  setViewport(594, 368);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "368px", "382x580 -> 594x368 immediately updates :root --vh=368px");
  assert.equal(getEl("#wd-topic-menu").style.getPropertyValue("--vh"), "368px", "#wd-topic-menu tracks 368px");
  assert.equal(getEl("#wd-more-menu").style.getPropertyValue("--vh"), "368px", "#wd-more-menu tracks 368px");
  assert.equal(getEl("#td-input").style.getPropertyValue("--vh"), "368px", "#td-input tracks 368px");

  setViewport(669, 951);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "951px", "594x368 -> 669x951 immediately updates :root --vh=951px");

  // Split View shrink while keyboard is open: 951x669 (kb open) -> 385x571 (kb closed, input still focused)
  setViewport(951, 669);
  superInput.focus();
  doc.dispatch("focusin", { target: superInput });
  setViewport(951, 669, 369);
  assert.equal(appEl.classList.contains("is-kb-open"), true, "951x669 keyboard open sets is-kb-open");
  setViewport(385, 571, 571);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "571px", "Split View 385x571 updates :root --vh=571px");
  assert.equal(T.getNarrowBaseH(), 571, "Split View shrink updates narrowBaseH to 571");
  assert.equal(appEl.classList.contains("is-kb-open"), false, "Split View shrink does not lock compressed is-kb-open state");

  // Narrow keyboard open -> close restores :root --vh
  setViewport(385, 571, 300);
  assert.equal(appEl.classList.contains("is-kb-open"), true);
  superInput.blur();
  doc.dispatch("focusout", { target: superInput });
  setViewport(385, 571, 571);
  advanceTimers(200);
  assert.equal(appEl.classList.contains("is-kb-open"), false);
  assert.equal(rootEl.style.getPropertyValue("--vh"), "571px", "keyboard dismiss restores :root --vh=571px");

  // 2) shouldAutoFocusInput coarse vs fine pointer gating
  setViewport(951, 669);
  pointerCoarse = true; hoverNone = true;
  assert.equal(T.shouldAutoFocusInput(), false, "951x669 coarse pointer must suppress auto-focus");
  pointerCoarse = false; hoverNone = false;
  ctx.innerWidth = 1440; ctx.innerHeight = 900;
  assert.equal(T.shouldAutoFocusInput(), true, "1440x900 fine pointer keeps desktop auto-focus");
  ctx.innerWidth = 382; ctx.innerHeight = 580;
  assert.equal(T.shouldAutoFocusInput(), false, "narrow viewport suppresses auto-focus even on fine pointer");
  pointerCoarse = true; hoverNone = true;

  // 3) #calico-head-pop cross-breakpoint reset & dynamic bottom-edge clamp
  T.initCalicoHeadPop();
  ctx.innerWidth = 382; ctx.innerHeight = 580;
  chpBtn._setRect({ top: 4, left: 40, right: 200, bottom: 44, width: 160, height: 40 });
  chpPop._setRect({ top: 52, left: 12, right: 370, bottom: 480, width: 358, height: 428 });
  chpPop.showPopover();
  chpPop.dispatch("beforetoggle", { newState: "open" });
  chpPop.dispatch("toggle", { newState: "open" });
  flushRAF();
  assert.equal(chpPop.classList.contains("is-js-pos"), true, "382x580 <=430px activates JS positioning");
  assert.ok(chpPop.style.left !== "", "382x580 sets inline left");

  // Unfold while open: 382x580 -> 951x669 must clear .is-js-pos and stale left: 12px so rail is never overlapped
  ctx.innerWidth = 951; ctx.innerHeight = 669;
  chpBtn._setRect({ top: 4, left: 66, right: 240, bottom: 48, width: 174, height: 44 });
  chpPop._setRect({ top: 56, left: 66, right: 402, bottom: 460, width: 336, height: 404 });
  T.queueChpReposition();
  flushRAF();
  assert.equal(chpPop.classList.contains("is-js-pos"), false, "unfolding across 430/760px clears stale .is-js-pos");
  assert.equal(chpPop.style.left, "", "unfolding clears stale inline left");

  // Rotate to 594x368 where bottom overflows viewport: dynamically clamps maxHeight <= 368 - 52 - 12 = 304px
  ctx.innerWidth = 594; ctx.innerHeight = 368;
  chpBtn._setRect({ top: 4, left: 48, right: 240, bottom: 44, width: 192, height: 40 });
  chpPop._setRect({ top: 52, left: 48, right: 384, bottom: 420, width: 336, height: 368 });
  T.queueChpReposition();
  flushRAF();
  assert.equal(chpPop.style.maxHeight, "304px", "bottom overflow dynamically clamps maxHeight to innerHeight - top - 12");

  // Closing resets position styles cleanly
  T.closeCalicoHeadPop();
  assert.equal(chpPop.classList.contains("is-js-pos"), false, "close clears .is-js-pos");
  assert.equal(chpPop.style.maxHeight, "", "close clears inline maxHeight");

  // 4) P2-4 syncDrawerScrimsForViewport crossing 760px calls _cancelSheetDrag + P1-3 761-1000px right-swipe dismiss
  ctx.innerWidth = 951; ctx.innerHeight = 669;
  T.syncDrawerScrimsForViewport();
  let customCloseCount = 0;
  const mockDrawer = makeEl("mock-right-drawer");
  const mockScrim = makeEl("mock-right-scrim");
  let mockOpen = true;
  T.bindDrawerSheetDrag(mockDrawer, mockScrim, [], () => mockOpen, () => { customCloseCount++; mockOpen = false; }, {});

  // Horizontal right-swipe on 951x669 (761-1000px + pointer: coarse): pure translate3d(dx, 0, 0) with 0 reflows during touchmove
  mockDrawer.dispatch("touchstart", { touches: [{ clientX: 520, clientY: 220 }], target: mockDrawer });
  trackReflow = true;
  reflowReads.length = 0;
  mockDrawer.dispatch("touchmove", { touches: [{ clientX: 560, clientY: 222 }], target: mockDrawer });
  flushRAF();
  mockDrawer.dispatch("touchmove", { touches: [{ clientX: 660, clientY: 224 }], target: mockDrawer });
  flushRAF();
  trackReflow = false;
  assert.equal(reflowReads.length, 0, "horizontal right-swipe touchmove triggers 0 forced reflows: " + reflowReads.join(","));
  assert.equal(mockDrawer.classList.contains("is-dragging"), true, "right-swipe activates .is-dragging");
  assert.match(mockDrawer.style.transform, /^translate3d\(\d+px, 0, 0\)$/, "right-swipe uses pure translate3d(dx, 0, 0)");
  mockDrawer.dispatch("touchend", {});
  assert.equal(customCloseCount, 1, "releasing past threshold dismisses right drawer");
  assert.equal(mockDrawer.style.transform, "", "dismiss clears inline transform");

  // Horizontal scroll child with scrollLeft > 0 rejects right-swipe
  mockOpen = true;
  const hCode = makeEl("mock-hcode");
  hCode.parentElement = mockDrawer;
  hCode.scrollLeft = 40;
  mockDrawer.dispatch("touchstart", { touches: [{ clientX: 520, clientY: 220 }], target: hCode });
  mockDrawer.dispatch("touchmove", { touches: [{ clientX: 660, clientY: 222 }], target: hCode });
  flushRAF();
  assert.equal(mockDrawer.classList.contains("is-dragging"), false, "scrolled horizontal child rejects right-swipe");

  // Crossing 760px cancels residual drag on [pane, tdDrawer, wdDrawer, npEl]
  const cancelCounts = { pane: 0, td: 0, wd: 0, np: 0 };
  const wrapCancel = (el, key) => {
    const orig = el._cancelSheetDrag;
    el._cancelSheetDrag = () => { cancelCounts[key]++; orig?.(); };
  };
  wrapCancel(paneEl, "pane");
  wrapCancel(tdDrawerEl, "td");
  wrapCancel(wdDrawerEl, "wd");
  wrapCancel(notesPaneEl, "np");
  ctx.innerWidth = 669; ctx.innerHeight = 951;
  T.syncDrawerScrimsForViewport();
  assert.deepEqual(cancelCounts, { pane: 1, td: 1, wd: 1, np: 1 }, "crossing 760px cancels drag state on all 4 drawers");
}

// ─── Part B: quota.js VM (isVisibleTrigger off-screen/inert/hidden filtering, 761-1000px rail preference, resize refresh) ───
{
  const resizeListeners = [];
  let winW = 951, winH = 669;
  const els = new Map();
  function makeQuotaEl(id = "") {
    const attrs = new Map(), styles = new Map();
    let popOpen = false;
    let rect = { left: 10, right: 44, top: 620, bottom: 654, width: 34, height: 34 };
    let compStyle = { display: "grid", visibility: "visible" };
    let closestInert = false;
    return {
      id, textContent: "", innerHTML: "", title: "", hidden: false, inert: false, disabled: false,
      classList: makeClassList(),
      style: {
        left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
      },
      _setRect(r) { rect = r; },
      _setStyle(s) { compStyle = s; },
      _setClosestInert(v) { closestInert = v; },
      _getCompStyle() { return compStyle; },
      getBoundingClientRect() { return rect; },
      closest(sel) { return closestInert && String(sel).includes("inert") ? {} : null; },
      addEventListener() {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      matches(sel) { return sel === ":popover-open" ? popOpen : false; },
      showPopover() { popOpen = true; },
      hidePopover() { popOpen = false; },
      focus() {},
      contains() { return false; },
    };
  }
  const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeQuotaEl(sel)); return els.get(sel); };
  const qCtx = {
    console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: (q) => q === "position-area: block-start" },
    getComputedStyle: (el) => (typeof el?._getCompStyle === "function" ? el._getCompStyle() : { display: "block", visibility: "visible" }),
    localStorage: { getItem: () => "zh", setItem() {} },
    navigator: { language: "zh-CN" },
    document: {
      documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {} },
      querySelector: getEl,
      querySelectorAll: () => [],
      createElement: makeQuotaEl,
      body: { append() {} },
      addEventListener() {},
    },
  };
  qCtx.window = {
    get innerWidth() { return winW; },
    get innerHeight() { return winH; },
    matchMedia: (q) => ({
      matches:
        q === "(min-width: 1px)" ? true
        : q.includes("max-width: 760px") ? winW <= 760
        : q.includes("max-width: 1000px") ? winW <= 1000
        : false,
    }),
    localStorage: qCtx.localStorage,
    navigator: qCtx.navigator,
    addEventListener(t, fn) { if (t === "resize") resizeListeners.push(fn); },
  };
  qCtx.matchMedia = qCtx.window.matchMedia;
  vm.createContext(qCtx);
  vm.runInContext(i18nSrc, qCtx);
  vm.runInContext(quotaSrc, qCtx);

  const Q = qCtx.window.__calicoQuota;
  const mockSnap = {
    updated_at: new Date().toISOString(),
    agents: [{ kind: "claude", name: "Claude Code", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 76 }] }] }],
  };
  Q.init({ api: async () => mockSnap, toast() {} });
  Q.onEvent(mockSnap);

  const app = getEl("#app");
  const navBtn = getEl("#nav-quota");
  const railBtn = getEl("#rail-quota");
  const pop = getEl("#quota-popover");

  // 951x669 overlay sidebar collapsed: #nav-quota is off-screen (-280..-248) + visibility:hidden + inside [inert]
  navBtn._setRect({ left: -280, right: -248, top: 620, bottom: 652, width: 32, height: 32 });
  navBtn._setStyle({ display: "grid", visibility: "hidden" });
  navBtn._setClosestInert(true);
  railBtn._setRect({ left: 10, right: 44, top: 620, bottom: 654, width: 34, height: 34 });
  railBtn._setStyle({ display: "grid", visibility: "visible" });
  railBtn._setClosestInert(false);

  assert.equal(Q.isVisibleTrigger(navBtn), false, "off-screen / hidden / inert #nav-quota must be rejected");
  assert.equal(Q.isVisibleTrigger(railBtn), true, "visible in-viewport #rail-quota is accepted");
  assert.equal(Q.resolveTrigger(null), railBtn, "761-1000px collapsed overlay sidebar selects #rail-quota");
  assert.equal(Q.resolveTrigger(navBtn), railBtn, "passing off-screen #nav-quota falls back to #rail-quota");

  // Even if CSS visibility was somehow visible, off-screen rect alone must still be rejected
  navBtn._setStyle({ display: "grid", visibility: "visible" });
  navBtn._setClosestInert(false);
  assert.equal(Q.isVisibleTrigger(navBtn), false, "off-screen rect (right <= 0) must be rejected by viewport intersection");

  // Open on narrow 382x580 (navBtn visible, railBtn hidden), then unfold to 951x669 -> resize updates lastTrigger to railBtn
  winW = 382; winH = 580;
  navBtn._setRect({ left: 12, right: 56, top: 520, bottom: 564, width: 44, height: 44 });
  railBtn._setRect({ left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0 });
  Q.open(navBtn);
  assert.equal(pop.classList.contains("is-sheet"), true, "382x580 opens quota as bottom sheet");

  winW = 951; winH = 669;
  navBtn._setRect({ left: -280, right: -248, top: 620, bottom: 652, width: 32, height: 32 });
  navBtn._setStyle({ display: "grid", visibility: "hidden" });
  navBtn._setClosestInert(true);
  railBtn._setRect({ left: 10, right: 44, top: 620, bottom: 654, width: 34, height: 34 });
  for (const fn of resizeListeners) fn();
  assert.equal(pop.classList.contains("pos-anchor-rail"), true, "unfolding 382x580 -> 951x669 re-anchors open quota popover to #rail-quota");
  assert.equal(pop.classList.contains("pos-anchor-full"), false, "never anchors to off-screen #nav-quota");
  assert.equal(railBtn.getAttribute("aria-expanded"), "true", "resize updates aria-expanded onto active #rail-quota");
}

console.log("OK: iPhone Duo 5-viewport VH, quota trigger, chp-pop reset, auto-focus & drawer swipe verified");
`

	out, err := runNodeScript(t, filepath.Join(".."), jsTest, ".")
	if err != nil {
		t.Fatalf("iPhone Duo runtime JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: iPhone Duo 5-viewport VH, quota trigger, chp-pop reset, auto-focus & drawer swipe verified") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
