package web

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestIOSMobileInputRegressions guards against the 3 iPhone mobile composer regressions:
//  1. Portrait soft keyboard (e.g. 390x400 / 390x340 / 430x410 with resizes-content)
//     must not match the ultra-short touch landscape single-row capsule media query.
//  2. .cbox > .re-draft and .cbox > .files in ultra-short touch landscape must clear
//     horizontal margins and stay border-box min-width: 0 so the close button never
//     overflows the right edge; portrait .re-draft keeps clean inset alignment.
//  3. Narrow iOS form accessory bar / small bottom toolbar (24px < fh - visH <= 100px)
//     must keep #app at real visualViewport.height instead of pulling back to fh on
//     blur watchdogs or staleVVUntilNextFocus, while full dismiss and iPadOS contracts hold.
func TestIOSMobileInputRegressions(t *testing.T) {
	t.Parallel()

	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webCSS = bundle.readWebAppCSS(rootDir);
const webJS = bundle.readWebAppJS(rootDir);

function stripComments(src) {
  return src.replace(/\/\*[\s\S]*?\*\//g, "");
}

function extractMediaBlocks(css) {
  const clean = stripComments(css);
  const blocks = [];
  const re = /@media\s*([^{]+)\{/g;
  let m;
  while ((m = re.exec(clean)) !== null) {
    const query = m[1].trim().replace(/\s+/g, " ");
    let depth = 1;
    let i = m.index + m[0].length;
    const start = i;
    while (i < clean.length && depth > 0) {
      if (clean[i] === "{") depth++;
      else if (clean[i] === "}") depth--;
      i++;
    }
    blocks.push({ query, body: clean.slice(start, i - 1) });
  }
  return blocks;
}

function matchesMediaQuery(query, env) {
  return query.split(",").some((branch) => {
    const conds = [...branch.matchAll(/\(([^)]+)\)/g)].map((x) => x[1].trim());
    return conds.every((cond) => {
      const [rawKey, rawVal] = cond.split(":").map((s) => s.trim());
      if (rawKey === "min-width") return env.w >= parseFloat(rawVal);
      if (rawKey === "max-width") return env.w <= parseFloat(rawVal);
      if (rawKey === "min-height") return env.h >= parseFloat(rawVal);
      if (rawKey === "max-height") return env.h <= parseFloat(rawVal);
      if (rawKey === "orientation") return rawVal === (env.w > env.h ? "landscape" : "portrait");
      if (rawKey === "pointer") return rawVal === env.pointer;
      if (rawKey === "any-pointer") return rawVal === env.pointer;
      return true;
    });
  });
}

// ─── 1 & 2. CSS Media Query Isolation + iPad Formal Single-Row Capsule + .re-draft / .files & .cbar-quota-alert Contracts ───
{
  const label = "web/app.css", css = webCSS;
  const blocks = extractMediaBlocks(css);
  const capsuleBlocks = blocks.filter((b) =>
    b.body.includes(".app.is-kb-open #super-composer .cbox") && b.body.includes("flex-direction: row")
  );
  assert.equal(capsuleBlocks.length, 2, label + ": expected exactly 2 single-row .cbox capsule media blocks (<=760px foldable + >=761px iPad)");

  const foldableCapsule = capsuleBlocks.find((b) => b.query.includes("(max-width: 760px)"));
  const ipadCapsule = capsuleBlocks.find((b) => b.query.includes("(min-width: 761px)"));
  assert.ok(foldableCapsule, label + ": missing <=760px ultra-short landscape capsule media block");
  assert.ok(ipadCapsule, label + ": missing >=761px iPad keyboard-open capsule media block");

  assert.ok(foldableCapsule.query.includes("(orientation: landscape)"), label + ": foldable capsule must require (orientation: landscape)");
  assert.ok(foldableCapsule.query.includes("(min-width: 480px)"), label + ": foldable capsule must require (min-width: 480px)");
  assert.ok(foldableCapsule.query.includes("(max-width: 760px)"), label + ": foldable capsule must cap (max-width: 760px) so iPad header is untouched");
  assert.ok(foldableCapsule.query.includes("(max-height: 440px)"), label + ": foldable capsule must cap (max-height: 440px)");
  assert.ok(foldableCapsule.query.includes("(pointer: coarse)"), label + ": foldable capsule must require (pointer: coarse)");

  assert.ok(ipadCapsule.query.includes("(min-width: 761px)"), label + ": iPad capsule must require (min-width: 761px)");
  assert.ok(ipadCapsule.query.includes("(max-height: 700px)"), label + ": iPad capsule must cap (max-height: 700px)");
  assert.ok(ipadCapsule.query.includes("(pointer: coarse)"), label + ": iPad capsule must require (pointer: coarse)");

  // Portrait iPhone keyboard, normal iPad landscape, and desktop fine-pointer viewports must NEVER match either capsule.
  for (const vp of [
    { name: "iPhone 15 portrait + kb (390x400)", w: 390, h: 400, pointer: "coarse" },
    { name: "iPhone 15 portrait + Safari bar + kb (390x340)", w: 390, h: 340, pointer: "coarse" },
    { name: "iPhone Pro Max portrait + kb (430x410)", w: 430, h: 410, pointer: "coarse" },
    { name: "iPhone 16 Pro Max portrait + kb (440x420)", w: 440, h: 420, pointer: "coarse" },
    { name: "Foldable outer portrait + kb (382x280)", w: 382, h: 280, pointer: "coarse" },
    { name: "iPad Pro 11 landscape normal (1194x834)", w: 1194, h: 834, pointer: "coarse" },
    { name: "iPad Air landscape normal (1180x820)", w: 1180, h: 820, pointer: "coarse" },
    { name: "iPad Pro 13 landscape normal (1366x1024)", w: 1366, h: 1024, pointer: "coarse" },
    { name: "Desktop short fine-pointer window (667x375)", w: 667, h: 375, pointer: "fine" },
    { name: "Desktop wide short fine-pointer window (1194x410)", w: 1194, h: 410, pointer: "fine" },
  ]) {
    assert.equal(matchesMediaQuery(foldableCapsule.query, vp), false, label + ": foldable capsule must NOT match " + vp.name);
    assert.equal(matchesMediaQuery(ipadCapsule.query, vp), false, label + ": iPad capsule must NOT match " + vp.name);
  }

  // True narrow ultra-short touch landscape devices match ONLY the <=760px foldable capsule.
  for (const vp of [
    { name: "Folded ultra-short landscape (594x368)", w: 594, h: 368, pointer: "coarse" },
    { name: "iPhone SE landscape (667x375)", w: 667, h: 375, pointer: "coarse" },
  ]) {
    assert.equal(matchesMediaQuery(foldableCapsule.query, vp), true, label + ": foldable capsule must match " + vp.name);
    assert.equal(matchesMediaQuery(ipadCapsule.query, vp), false, label + ": iPad capsule must NOT match " + vp.name);
  }

  // iPad keyboard-open viewports (and >=761px touch short landscape) match ONLY the iPad capsule, never the <=760px header-squashing rule.
  for (const vp of [
    { name: "iPad Pro 11 landscape + kb (1194x410)", w: 1194, h: 410, pointer: "coarse" },
    { name: "iPad Air landscape + kb (1180x400)", w: 1180, h: 400, pointer: "coarse" },
    { name: "iPad Mini landscape + kb (1133x360)", w: 1133, h: 360, pointer: "coarse" },
    { name: "iPad Pro 13 landscape + kb (1366x560)", w: 1366, h: 560, pointer: "coarse" },
    { name: "Unfolded inner landscape + kb (951x420)", w: 951, h: 420, pointer: "coarse" },
    { name: "iPhone 15 landscape (844x390)", w: 844, h: 390, pointer: "coarse" },
  ]) {
    assert.equal(matchesMediaQuery(foldableCapsule.query, vp), false, label + ": foldable header-squash rule must NOT match " + vp.name);
    assert.equal(matchesMediaQuery(ipadCapsule.query, vp), true, label + ": iPad capsule must match " + vp.name);
  }

  // iPad capsule keeps comfortable bottom breathing padding (>=8px), preserves normal top header, and avoids double --kb-inset or font-size override.
  const ipadCompPadMatch = /\.app\.is-kb-open\s+\.composer\s*\{([^}]+)\}/.exec(ipadCapsule.body);
  assert.ok(ipadCompPadMatch, label + ": iPad capsule block must define .app.is-kb-open .composer padding");
  const pbMatch = /padding-bottom:\s*([0-9.]+)px/.exec(ipadCompPadMatch[1]);
  assert.ok(pbMatch && parseFloat(pbMatch[1]) >= 8, label + ": iPad keyboard-open composer padding-bottom must be >= 8px, got " + (pbMatch ? pbMatch[0] : "none"));
  for (const forbidden of ["--head-h", ".d-head", "--kb-inset", "font-size:"]) {
    assert.equal(ipadCapsule.body.includes(forbidden), false, label + ": iPad capsule block must not contain " + forbidden);
  }

  // Both capsule blocks must enforce 0px horizontal margin overflow on .re-draft/.files AND strict flex order 1..5 (+, textarea, .cbar-quota-alert, .chips, send).
  const reDraftRuleRe = /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.re-draft,\s*\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.files\s*\{([^}]+)\}/;
  for (const [capName, cap] of [["foldable", foldableCapsule], ["iPad", ipadCapsule]]) {
    const rm = reDraftRuleRe.exec(cap.body);
    assert.ok(rm, label + " (" + capName + "): capsule block must style .cbox > .re-draft and .cbox > .files");
    const decls = rm[1];
    for (const want of ["flex: 1 0 100%;", "order: 0;", "margin: 2px 0 0;", "min-width: 0;", "box-sizing: border-box;"]) {
      assert.ok(decls.includes(want), label + " (" + capName + "): .re-draft/.files rule missing " + want);
    }
    const marginMatch = /margin:\s*([^;]+);/.exec(decls);
    assert.ok(marginMatch, label + " (" + capName + "): explicit margin override present on .re-draft/.files");
    const mParts = marginMatch[1].trim().split(/\s+/);
    const ml = parseFloat(mParts[3] ?? mParts[1] ?? "0");
    const mr = parseFloat(mParts[1] ?? "0");
    assert.equal(ml, 0, label + " (" + capName + "): .re-draft margin-left must be 0px (no right overflow)");
    assert.equal(mr, 0, label + " (" + capName + "): .re-draft margin-right must be 0px (no right overflow)");

    const orderRules = [
      ["attach", /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.cbar\s*>\s*\.attach\s*\{([^}]+)\}/, "1"],
      ["textarea", /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*textarea\s*\{([^}]+)\}/, "2"],
      ["cbar-quota-alert", /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.cbar\s*>\s*\.cbar-quota-alert\s*\{([^}]+)\}/, "3"],
      ["chips", /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.cbar\s*>\s*\.chips\s*\{([^}]+)\}/, "4"],
      ["send", /\.app\.is-kb-open\s+#super-composer\s+\.cbox\s*>\s*\.cbar\s*>\s*\.send\s*\{([^}]+)\}/, "5"],
    ];
    for (const [elName, re, wantOrder] of orderRules) {
      const m = re.exec(cap.body);
      assert.ok(m, label + " (" + capName + "): missing capsule rule for " + elName);
      const om = /\border:\s*(\d+)\s*;/.exec(m[1]);
      assert.equal(om ? om[1] : null, wantOrder, label + " (" + capName + "): " + elName + " must have order: " + wantOrder);
      if (elName === "cbar-quota-alert") {
        assert.equal(m[1].includes("display: none"), false, label + " (" + capName + "): .cbar-quota-alert must not be hidden");
      }
      if (elName === "textarea") {
        assert.ok(m[1].includes("max-height:"), label + " (" + capName + "): capsule textarea must cap max-height");
      }
    }
  }

  // Portrait normal .re-draft retains clean 12px side margin and flex-1 truncated text before 24px close button.
  const clean = stripComments(css);
  assert.ok(
    clean.includes(".re-draft { display: flex; align-items: center; gap: 6px; margin: 10px 12px 0; padding-left: 8px; border-left: 2px solid var(--line-2); font-size: 12px; line-height: 18px; color: var(--fg-3); min-width: 0; }"),
    label + ": base .re-draft retains balanced 12px side margins and min-width: 0",
  );
  assert.ok(
    clean.includes(".re-draft .re-t { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }"),
    label + ": .re-draft .re-t retains flex: 1 ellipsis truncation",
  );
  assert.ok(
    clean.includes(".re-draft button { position: relative; flex: none; border: 0; background: none; color: var(--fg-3); font-size: 15px; line-height: 1; min-block-size: 24px; min-inline-size: 24px;"),
    label + ": .re-draft close button keeps flex: none 24px alignment",
  );
}

// ─── 3. Runtime VM: 24-100px iOS Form Accessory Bar Viewport Respect + Full Dismiss + iPadOS Contract ───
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

{
  const label = "web/app.js", appSrc = webJS;
  let nowMs = 8000;
  let timerSeq = 1;
  const timers = new Map();
  const rafs = [];
  const docListeners = new Map();
  const winListeners = new Map();

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _height = "";
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      type: tagName === "INPUT" ? "text" : "",
      hidden: false, inert: false, disabled: false, readOnly: false, value: "", open: false, tabIndex: 0,
      textContent: "", innerHTML: "", className: "", title: "", href: "",
      scrollTop: 0, scrollHeight: 1600, clientHeight: 620, scrollWidth: 390, clientWidth: 390,
      offsetParent: {}, isConnected: true, children: [], dataset: {},
      classList: makeClassList(),
      _qs: {}, _qsa: {},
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
      closest() { return null; },
      contains(n) { return n === el; },
      matches(s) {
        if (tagName === "TEXTAREA") return /textarea/i.test(s);
        if (tagName === "INPUT") return /input/i.test(s);
        return false;
      },
      focus() { doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = bodyEl; },
      append() {}, appendChild(c) { el.children.push(c); c.parentElement = el; return c; },
      removeChild(c) { return c; }, replaceChildren() {}, getAnimations() { return []; },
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
    "#app", ".side", "#side-full", "#side-rail", "#side-scrim", ".main", "#v-calico",
    "#super-thread", "#super-composer", "#super-input", "#super-jump", "#super-jump-badge",
    "#pending-wrap", "#pending-bar", "#pending-list", "#file-view", "#thread-drawer",
    "#worker-drawer", "#notes-pane", "#super-search", "#quota-popover", "#login", "#toasts",
  ]) getEl(sel);

  const appEl = getEl("#app");
  const mainEl = getEl(".main");
  const superInput = getEl("#super-input");
  const quotaPop = getEl("#quota-popover");
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#super-search").hidden = true;

  const fakeVV = {
    width: 390, height: 844, offsetTop: 0, scale: 1,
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
    console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
    document: doc,
    innerWidth: 390, innerHeight: 844, scrollY: 0, scrollX: 0, pageYOffset: 0, devicePixelRatio: 3,
    visualViewport: fakeVV,
    navigator: { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1", platform: "iPhone", maxTouchPoints: 5, language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({
      matches: (q.includes("pointer: coarse") || q.includes("hover: none")) ? true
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
    scrollTo: (x, y) => { ctx.scrollX = x; ctx.scrollY = y; },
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

  const probe =
    "\nwindow.__IOS_BAR = {\n" +
    "  setVH, forceResetStuckViewport,\n" +
    "  getState: () => ({ lastVHNum, lastFH, lastKbBottom, lastIsKbOpen, staleVV: staleVVUntilNextFocus }),\n" +
    "  setView: (v) => { view = v; },\n" +
    "};\n";
  const patched = appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n");
  vm.runInNewContext(patched, ctx, { filename: label });
  const T = ctx.__IOS_BAR;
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

  // 3a) Keyboard dismiss leaving 44px iOS ^ v ✓ form accessory bar (fh=844, vvH=800):
  //     380ms and 750ms blur watchdogs must NOT pull #app back to 844px.
  superInput.focus();
  doc.dispatch("focusin", { target: superInput });
  fakeVV.height = 500;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.style.height, "500px", label + ": keyboard open sets #app to 500px");
  assert.equal(appEl.classList.contains("is-kb-open"), true);

  superInput.blur();
  doc.dispatch("focusout", { target: superInput });
  fakeVV.height = 800; // 44px accessory bar remains at bottom
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.style.height, "800px", label + ": 44px accessory bar keeps #app at 800px");
  assert.equal(appEl.classList.contains("is-kb-open"), false, label + ": 44px accessory bar is not full is-kb-open");
  assert.equal(quotaPop.style.getPropertyValue("--kb-bottom"), "44px", label + ": overlay --kb-bottom tracks 44px accessory bar");

  // Cross 380ms & 750ms blur watchdogs: #app must stay at 800px and never set staleVVUntilNextFocus.
  advanceTimers(850);
  flushRAF();
  assert.equal(appEl.style.height, "800px", label + ": blur watchdogs must NOT pull 800px accessory-bar viewport back to fh=844px");
  assert.equal(T.getState().staleVV, false, label + ": 44px accessory bar must not mark staleVVUntilNextFocus");
  assert.equal(rootEl.style.getPropertyValue("--vh"), "800px", label + ": settled :root --vh tracks 800px");

  // Dismissing the accessory bar cleanly restores #app and :root --vh back to full 844px.
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  advanceTimers(200);
  assert.equal(appEl.style.height, "844px", label + ": dismissing accessory bar restores #app to 844px");
  assert.equal(quotaPop.style.getPropertyValue("--kb-bottom"), "0px", label + ": dismissing accessory bar clears --kb-bottom");
  assert.equal(rootEl.style.getPropertyValue("--vh"), "844px", label + ": dismissing accessory bar restores :root --vh to 844px");

  // 3b) Even after staleVVUntilNextFocus=true from a stuck full keyboard (vvH=500 -> watchdog heals to 844),
  //     subsequent 24-100px accessory-bar gaps (25px, 44px, 100px) are respected while >100px (101px, 344px) stays clamped.
  superInput.focus();
  doc.dispatch("focusin", { target: superInput });
  fakeVV.height = 500;
  fakeVV.dispatch("resize");
  flushRAF();
  superInput.blur();
  doc.dispatch("focusout", { target: superInput });
  advanceTimers(420); // 380ms watchdog heals stuck 500px -> 844px and sets staleVVUntilNextFocus=true
  flushRAF();
  assert.equal(appEl.style.height, "844px", label + ": stuck 500px full keyboard still heals to 844px");
  assert.equal(T.getState().staleVV, true, label + ": stuck 500px sets staleVVUntilNextFocus");

  // Stale full keyboard glitch (gap=344 > 100) and gap=101 (> 100) stay clamped at 844px.
  fakeVV.height = 500;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.style.height, "844px", label + ": stale 344px gap remains clamped to fh");
  fakeVV.height = 743; // gap = 101px > 100px
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.style.height, "844px", label + ": stale 101px gap remains clamped to fh");

  // Real accessory bar / toolbar gaps in (24, 100]: 44px, 25px, 100px are all respected!
  for (const [vv, gap] of [[800, 44], [819, 25], [744, 100]]) {
    fakeVV.height = vv;
    fakeVV.dispatch("resize");
    flushRAF();
    assert.equal(appEl.style.height, vv + "px", label + ": staleVV respects " + gap + "px accessory-bar gap (vv=" + vv + ")");
  }

  // Followup 750ms watchdog at vv=800 keeps 800px instead of forcing 844px.
  fakeVV.height = 800;
  fakeVV.dispatch("resize");
  flushRAF();
  advanceTimers(400);
  flushRAF();
  assert.equal(appEl.style.height, "800px", label + ": 750ms followup watchdog keeps 800px accessory-bar height");

  // Returning to full 844px clears staleVVUntilNextFocus and restores full height.
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  advanceTimers(200);
  assert.equal(appEl.style.height, "844px", label + ": full height restore lands cleanly at 844px");
  assert.equal(T.getState().staleVV, false, label + ": full height restore clears staleVVUntilNextFocus");
  assert.equal(rootEl.style.getPropertyValue("--vh"), "844px", label + ": full height restore updates :root --vh");

  // 3c) Silent accessory bar dismissal without vv.resize heals on touchend, while active 800px bar does not snap to 844px.
  fakeVV.height = 800;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.style.height, "800px");
  doc.dispatch("touchend", {});
  flushRAF();
  assert.equal(appEl.style.height, "800px", label + ": touchend while 44px bar is still present keeps 800px");
  fakeVV.height = 844; // silent restore (no vv.resize)
  doc.dispatch("touchend", {});
  flushRAF();
  assert.equal(appEl.style.height, "844px", label + ": touchend heals silent 44px bar dismissal back to 844px");

  // 3d) iPadOS wide contract (1194x834) remains intact (unlocked #app height, vv-only & layout-shrink insets).
  ctx.innerWidth = 1194; ctx.innerHeight = 834; fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0;
  appEl.clientHeight = 834;
  T.setVH();
  assert.equal(appEl.style.height, "", label + ": iPad wide keeps #app.style.height unlocked");
  superInput.focus();
  doc.dispatch("focusin", { target: superInput });
  fakeVV.height = 494;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "340px", label + ": iPad vv-only shrink sets 340px inset");
  assert.equal(appEl.classList.contains("is-kb-open"), true);
  ctx.innerHeight = 494; appEl.clientHeight = 494;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": iPad layout-shrink keeps 0px inset");
  assert.equal(appEl.classList.contains("is-kb-open"), true, label + ": iPad layout-shrink keeps is-kb-open");
  superInput.blur();
  doc.dispatch("focusout", { target: superInput });
  ctx.innerHeight = 834; appEl.clientHeight = 834; fakeVV.height = 834;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(appEl.classList.contains("is-kb-open"), false, label + ": iPad dismiss clears is-kb-open");
  assert.equal(appEl.style.height, "", label + ": iPad dismiss never locks #app.style.height");
}

console.log("OK: iOS mobile input 3 regressions verified");
`

	out, err := runNodeScript(t, filepath.Join(".."), jsTest, ".")
	if err != nil {
		t.Fatalf("iOS mobile input regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: iOS mobile input 3 regressions verified") {
		t.Fatalf("unexpected output:\n%s", string(out))
	}
}
