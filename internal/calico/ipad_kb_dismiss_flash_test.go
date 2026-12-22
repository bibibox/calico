package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestIPadKeyboardDismissFlashAndCoarseInputFont(t *testing.T) {
	t.Parallel()
	requireNode(t)

	root := filepath.Join("..", "..")

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webBundle = require("./scripts/web-bundle.cjs");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webCSS = webBundle.readWebAppCSS();
const webAppSrc = webBundle.readWebAppJS();

// ─── Part 1: CSS >=16px floor under @media (any-pointer: coarse) + specificity & desktop/large preservation ───
{
  const label = "web/app.css", css = webCSS;
  const tdBaseIdx = css.indexOf(".td-ta {");
  const nonChatInputIdx = css.indexOf(".detail:not(.chat-mode) .composer textarea {");
  const largeTextIdx = css.indexOf(':root[data-text="large"] .composer textarea { font-size: 16px; }');
  const anyCoarseIdx = css.indexOf("@media (any-pointer: coarse) {");

  assert.ok(tdBaseIdx >= 0, label + ": base .td-ta rule present");
  assert.ok(nonChatInputIdx >= 0, label + ": base non-chat-mode #input rule present");
  assert.ok(largeTextIdx >= 0, label + ": :root[data-text=large] .composer textarea preserved");
  assert.ok(anyCoarseIdx > tdBaseIdx, label + ": @media (any-pointer: coarse) comes after base .td-ta");
  assert.ok(anyCoarseIdx > nonChatInputIdx, label + ": @media (any-pointer: coarse) comes after .detail:not(.chat-mode) .composer textarea");

  // Desktop base sizes remain unchanged (13.5px for .td-ta, 13px mono for non-chat-mode #input).
  const tdBlock = css.slice(tdBaseIdx, css.indexOf("}", tdBaseIdx) + 1);
  assert.ok(tdBlock.includes("font-size: 13.5px"), label + ": desktop .td-ta keeps 13.5px baseline");
  const nonChatBlock = css.slice(nonChatInputIdx, css.indexOf("}", nonChatInputIdx) + 1);
  assert.ok(nonChatBlock.includes("font: 13px/1.5 var(--mono)"), label + ": desktop non-chat-mode #input keeps 13px mono baseline");

  // Extract the @media (any-pointer: coarse) block and verify >=16px selectors with safe specificity.
  const anyCoarseEnd = css.indexOf("\n}", anyCoarseIdx);
  assert.ok(anyCoarseEnd > anyCoarseIdx, label + ": @media (any-pointer: coarse) block closes cleanly");
  const block = css.slice(anyCoarseIdx, anyCoarseEnd + 2);
  assert.ok(block.includes(".composer textarea"), label + ": covers .composer textarea (#super-input/#input/#x-input)");
  assert.ok(block.includes(".detail:not(.chat-mode) .composer textarea"), label + ": beats (0,3,1) non-chat-mode #input rule");
  assert.ok(block.includes("textarea.td-ta"), label + ": beats (0,1,0) .td-ta rule (#td-input/#wd-input) without ID specificity");
  assert.ok(block.includes("font-size: 16px"), label + ": enforces >= 16px floor to prevent iOS Safari focus zoom");
  assert.equal(/#(?:super-input|td-input|wd-input|input)\b/.test(block), false, label + ": avoids ID selectors so :root[data-text=large] stays overridable");

  // Wide-short coarse-pointer media query must NOT change --head-h, .calico-top, or .d-head (keeps header aligned with .side-head across keyboard open/close).
  const shortTouchMarker = "@media (min-width: 761px) and (max-height: 700px) and (pointer: coarse) {";
  const shortTouchIdx = css.indexOf(shortTouchMarker);
  assert.ok(shortTouchIdx >= 0, label + ": wide-short coarse-pointer media query present");
  const shortTouchEnd = css.indexOf("\n}", shortTouchIdx);
  assert.ok(shortTouchEnd > shortTouchIdx, label + ": wide-short coarse-pointer block closes cleanly");
  const shortTouchBlock = css.slice(shortTouchIdx, shortTouchEnd + 2);
  assert.equal(shortTouchBlock.includes("--head-h"), false, label + ": wide-short touch query must not resize --head-h");
  assert.equal(shortTouchBlock.includes(".calico-top"), false, label + ": wide-short touch query must not shift .calico-top padding");
  assert.equal(shortTouchBlock.includes(".d-head"), false, label + ": wide-short touch query must not shrink .d-head");
  assert.ok(shortTouchBlock.includes(".app.is-kb-open .composer"), label + ": wide-short touch query keeps bottom composer compaction");

  // #calico-head-dot thinking state must not use a rotating ::after transform compositor layer.
  const headDotIdx = css.indexOf("#calico-head-btn .dot.sm.working,");
  assert.ok(headDotIdx >= 0, label + ": #calico-head-btn thinking dot rule present");
  const headDotSlice = css.slice(headDotIdx, headDotIdx + 900);
  assert.equal(headDotSlice.includes("chp-head-ring-spin"), false, label + ": #calico-head-dot must not use transform rotate spin");
  assert.equal(headDotSlice.includes("rotate(360deg)"), false, label + ": #calico-head-dot must not use rotate(360deg)");
  assert.ok(headDotSlice.includes("content: none;") && headDotSlice.includes("chp-head-dot-breathe"), label + ": #calico-head-dot uses pure-opacity pulse with ::after disabled");
}

// ─── Part 2: setVH() source guard (non-increasing --kb-inset clamp, visH still held) + iPad out-of-order recovery trajectory ───
{
  const label = "web/app.js", appSrc = webAppSrc;
  assert.ok(
    appSrc.includes("if (wideDismissGuard && lastKI >= 0 && ki > lastKI) ki = lastKI;"),
    label + ": wide dismiss must clamp --kb-inset so appH recovering ahead of visualViewport cannot rebound the inset",
  );

  let fakeNow = 10000;
  let timerSeq = 1;
  const timers = new Map();
  let rafSeq = 1;
  const rafs = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, due: fakeNow + (Number(ms) || 0), cancelled: false });
    return id;
  };
  const fakeClearTimeout = (id) => {
    const t = timers.get(id);
    if (t) { t.cancelled = true; timers.delete(id); }
  };
  const fakeRAF = (fn) => {
    const id = rafSeq++;
    rafs.set(id, fn);
    return id;
  };
  const fakeCancelRAF = (id) => rafs.delete(id);
  const flushRAF = (dt = 16) => {
    fakeNow += dt;
    const batch = [...rafs.entries()];
    rafs.clear();
    for (const [, fn] of batch) fn(fakeNow);
  };
  const advanceTimers = (delta) => {
    const target = fakeNow + delta;
    while (true) {
      const next = [...timers.values()].filter((t) => !t.cancelled && t.due <= target).sort((a, b) => a.due - b.due)[0];
      if (!next) break;
      next.cancelled = true;
      timers.delete(next.id);
      fakeNow = Math.max(fakeNow, next.due);
      next.fn();
    }
    fakeNow = target;
  };

  function makeStyle() {
    const props = new Map();
    const s = {
      height: "", width: "", transform: "", transition: "", opacity: "",
      setProperty(k, v) { props.set(k, String(v)); },
      removeProperty(k) { props.delete(k); },
      getPropertyValue(k) { return props.has(k) ? props.get(k) : ""; },
    };
    return s;
  }
  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  let activeEl = null;
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id,
      tagName: tag.toUpperCase(),
      hidden: false,
      disabled: false,
      readOnly: false,
      open: false,
      value: "",
      _className: "",
      style: makeStyle(),
      dataset: {},
      children: [],
      scrollTop: 0,
      scrollHeight: 1200,
      clientHeight: 834,
      clientWidth: 1194,
      offsetParent: null,
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(c) { if (c) el.children.push(c); return c; },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      remove() {},
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) { const e = { type: t, target: el, ...ev }; for (const fn of listeners.get(t) || []) fn(e); },
      focus() { activeEl = el; },
      blur() { if (activeEl === el) activeEl = null; },
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el; },
      querySelector(sel) { return sel && sel.startsWith("#") ? getEl(sel) : null; },
      querySelectorAll() { return []; },
      getBoundingClientRect: () => ({ top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, "parentElement", { value: null, writable: true, enumerable: false, configurable: true });
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const tag = /input$/i.test(sel) ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(sel.replace(/^[#.]/, ""), tag));
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }
  const appEl = getEl("#app");
  const mainEl = getEl(".main");
  const colEl = getEl("#v-calico");
  const wdEl = getEl("#worker-drawer");
  const superInput = getEl("#super-input");
  const wdInput = getEl("#wd-input");
  const bodyEl = makeEl("body", "BODY");
  const docEl = makeEl("html", "HTML");
  appEl.hidden = false;
  getEl("#login").hidden = true;
  appEl.clientHeight = 834;
  appEl.clientWidth = 1194;

  const docListeners = new Map();
  const winListeners = new Map();
  const vvListeners = new Map();
  const fakeVV = {
    width: 1194,
    height: 834,
    offsetTop: 0,
    scale: 1,
    addEventListener(t, fn) { if (!vvListeners.has(t)) vvListeners.set(t, []); vvListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t) { for (const fn of vvListeners.get(t) || []) fn({ type: t }); },
  };
  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };

  let mockTouch = true;
  const sandbox = {
    console,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: fakeRAF,
    cancelAnimationFrame: fakeCancelRAF,
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      platform: "iPad",
      userAgent: "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
      maxTouchPoints: 5,
      clipboard: { writeText: async () => {} },
    },
    localStorage,
    sessionStorage: localStorage,
    innerWidth: 1194,
    innerHeight: 834,
    scrollY: 0,
    scrollX: 0,
    scrollTo(x, y) { sandbox.scrollX = x || 0; sandbox.scrollY = y || 0; },
    visualViewport: fakeVV,
    matchMedia: (q) => ({
      matches:
        (q.includes("max-width: 760px") && sandbox.innerWidth <= 760)
        || (q.includes("pointer: coarse") && mockTouch)
        || (q.includes("any-pointer: coarse") && mockTouch)
        || (q.includes("hover: none") && mockTouch),
      addEventListener() {},
      removeEventListener() {},
    }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }),
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: docEl,
      body: bodyEl,
      hidden: false,
      title: "Calico",
      get activeElement() { return activeEl || bodyEl; },
      set activeElement(v) { activeEl = v; },
      head: makeEl("head", "HEAD"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) { for (const fn of docListeners.get(t) || []) fn({ type: t, ...ev }); },
    },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatchEvent(e) { for (const fn of winListeners.get(e.type) || []) fn(e); return true; },
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);

  const marker = "boot();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": boot() marker found");
  const patched = appSrc.slice(0, idx) +
    "window.__KB = {" +
    "  setVH," +
    "  getState: () => ({ lastVHNum, lastKI, lastKT, kbBlurResetTimer: !!kbBlurResetTimer, staleVV: staleVVUntilNextFocus })," +
    "};\n" +
    appSrc.slice(idx + marker.length);
  vm.runInContext(patched, ctx);
  const KB = sandbox.__KB;

  // Baseline 1194x834
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 834, label + ": baseline visH=834");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": baseline --kb-inset=0px");

  // Open keyboard on iPad with mixed layout-shrink (appH 834->560) + vv shrink (834->460) => visH=460, ki=100
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  sandbox.innerHeight = 560;
  appEl.clientHeight = 560;
  fakeVV.height = 460;
  fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 460, label + ": kb open visH=460");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": kb open --kb-inset=100px (560-460)");

  // Dismiss keyboard: blur + focusout arms existing 380ms kbBlurResetTimer
  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  assert.equal(KB.getState().kbBlurResetTimer, true, label + ": 380ms kbBlurResetTimer armed on blur");

  const trajectory = [KB.getState().lastVHNum];
  const insetTrajectory = [KB.getState().lastKI];

  // Frame 1 (out-of-order): #app.clientHeight recovers FIRST to 834 while visualViewport.height is STILL 460!
  // visH stays held at 460 (no premature 734 jump) and the raw 834-460=374px inset must NOT
  // leak back up: it is clamped to the pre-blur 100px so #v-calico cannot be squeezed mid-screen.
  sandbox.innerHeight = 834;
  appEl.clientHeight = 834;
  fakeVV.height = 460;
  fakeVV.offsetTop = 0;
  KB.setVH();
  trajectory.push(KB.getState().lastVHNum);
  insetTrajectory.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 460, label + ": frame 1 (appH=834, vv=460) stays at 460 without premature 734 jump");
  assert.equal(KB.getState().lastKI, 100, label + ": frame 1 --kb-inset holds at pre-blur 100px instead of spiking to 374px");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": frame 1 .main inset stays 100px");
  assert.equal(colEl.style.getPropertyValue("--kb-inset"), "100px", label + ": frame 1 #v-calico inset stays 100px");

  // Frame 2: vv.height rises to 734 -> visH=734, ki=100
  fakeVV.height = 734;
  KB.setVH();
  trajectory.push(KB.getState().lastVHNum);
  insetTrajectory.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 734, label + ": frame 2 rises cleanly to 734");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": frame 2 inset = 100px");

  // Frame 3 (out-of-order stale vv glitch drops back to 460 with offsetTop=60 within 380ms):
  // Must NOT regress visH below 734 AND must NOT bounce --kb-top back up from 0 -> 60!
  // Holds visH=734, clamps kt=0 (lastKT), and recomputes ki=100 (734+0+100=834).
  fakeVV.height = 460;
  fakeVV.offsetTop = 60;
  KB.setVH();
  trajectory.push(KB.getState().lastVHNum);
  insetTrajectory.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 734, label + ": frame 3 rejects single-frame drop 734 -> 460");
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": frame 3 blocks 0 -> 60px --kb-top bounce during dismiss");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": frame 3 recomputes ki=100px (834-734-0)");

  // Frame 4: vv.height reaches 834 -> visH=834, kt=0, ki=0
  fakeVV.height = 834;
  fakeVV.offsetTop = 0;
  KB.setVH();
  trajectory.push(KB.getState().lastVHNum);
  insetTrajectory.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 834, label + ": frame 4 settles at full 834");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": frame 4 inset = 0px");
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": frame 4 kb-top = 0px");

  // Frame 5 (late trailing bounce vv=460, offsetTop=30 still inside 380ms window):
  // Holds visH=min(834, 834)=834, maxPan=0 -> kt=0, ki=0 (ZERO bounce back to 460!)
  fakeVV.height = 460;
  fakeVV.offsetTop = 30;
  KB.setVH();
  trajectory.push(KB.getState().lastVHNum);
  insetTrajectory.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 834, label + ": frame 5 rejects late bounce 834 -> 460");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": frame 5 stays at 0px inset");
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": frame 5 stays at 0px kb-top");

  // Entire dismiss trajectory must be monotonically non-decreasing (never 460->734->834->460->834)
  // while --kb-inset must never rebound upward mid-dismiss (100 -> 100 -> 100 -> 0 -> 0).
  for (let i = 1; i < trajectory.length; i++) {
    assert.ok(trajectory[i] >= trajectory[i - 1], label + ": visH trajectory must be non-decreasing: " + JSON.stringify(trajectory));
    assert.ok(insetTrajectory[i] <= insetTrajectory[i - 1], label + ": --kb-inset must be non-increasing during dismiss: " + JSON.stringify(insetTrajectory));
  }

  // After 380ms timer expires, normal window resize shorter (834 -> 620) is NOT blocked.
  fakeVV.height = 834;
  fakeVV.offsetTop = 0;
  advanceTimers(420);
  flushRAF();
  assert.equal(KB.getState().kbBlurResetTimer, false, label + ": kbBlurResetTimer cleared after 380ms");
  sandbox.innerHeight = 620;
  appEl.clientHeight = 620;
  fakeVV.height = 620;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 620, label + ": post-timer window shrink works normally");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": post-timer window shrink has 0 inset");

  // Boundary: orientation/width change during 380ms blur window is NOT held to old landscape visH!
  sandbox.innerWidth = 1194; sandbox.innerHeight = 834; appEl.clientWidth = 1194; appEl.clientHeight = 834; fakeVV.width = 1194; fakeVV.height = 834;
  KB.setVH();
  wdInput.focus();
  sandbox.document.dispatch("focusin", { target: wdInput });
  fakeVV.height = 500;
  KB.setVH();
  wdInput.blur();
  sandbox.document.dispatch("focusout", { target: wdInput });
  fakeVV.height = 834;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 834);
  // Width changes (split-view / rotation to 820x700) during 380ms window
  sandbox.innerWidth = 820; sandbox.innerHeight = 700; appEl.clientWidth = 820; appEl.clientHeight = 700; fakeVV.width = 820; fakeVV.height = 700;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 700, label + ": width change during 380ms blur window adopts new viewport height");
  assert.equal(wdEl.style.getPropertyValue("--kb-inset"), "0px", label + ": worker drawer inset clears cleanly");

  // Boundary: pinch-zoom (scale > 1.02) bypasses post-blur visH hold!
  sandbox.innerWidth = 1194; sandbox.innerHeight = 834; appEl.clientWidth = 1194; appEl.clientHeight = 834; fakeVV.width = 1194; fakeVV.height = 834; fakeVV.scale = 1;
  KB.setVH();
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  fakeVV.scale = 1.4;
  fakeVV.height = 595;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 595, label + ": zoomed viewport bypasses post-blur hold");

  // ─── Part 3: Reproduces 80 -> 0 -> 80 -> 0px --kb-top bounce sequence on wide iPad dismiss ───
  fakeVV.scale = 1;
  sandbox.innerWidth = 1194; sandbox.innerHeight = 834; appEl.clientWidth = 1194; appEl.clientHeight = 834;
  fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0; sandbox.scrollY = 0;
  advanceTimers(500);
  KB.setVH();

  // Keyboard opens with panned visualViewport offsetTop=80, scrollY=80
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  sandbox.innerHeight = 560; appEl.clientHeight = 560;
  fakeVV.height = 460; fakeVV.offsetTop = 80; sandbox.scrollY = 80;
  KB.setVH();
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "80px", label + ": kb open establishes --kb-top=80px");
  assert.equal(colEl.style.getPropertyValue("--kb-top"), "80px", label + ": #v-calico mirrors --kb-top=80px");

  // User dismisses keyboard
  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  const ktSeq = [KB.getState().lastKT];

  // Staggered dismiss frame 1: appH briefly matches visH (460) or offsetTop drops to 0 -> kt drops 80 -> 0 and scrollY heals to 0
  sandbox.innerHeight = 460; appEl.clientHeight = 460;
  fakeVV.height = 460; fakeVV.offsetTop = 80;
  KB.setVH();
  ktSeq.push(KB.getState().lastKT);
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": dismiss frame 1 drops --kb-top to 0px");
  assert.equal(sandbox.scrollY, 0, label + ": dismiss frame 1 resets residual scrollY to 0");

  // Staggered dismiss frame 2: appH recovers to 834 while vv lags at 560 with stale offsetTop=80!
  // Without anti-bounce protection, kt jumped 0 -> 80px here. Must stay 0px!
  sandbox.innerHeight = 834; appEl.clientHeight = 834;
  fakeVV.height = 560; fakeVV.offsetTop = 80;
  KB.setVH();
  ktSeq.push(KB.getState().lastKT);
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": dismiss frame 2 rejects stale 0 -> 80px --kb-top bounce");
  assert.equal(colEl.style.getPropertyValue("--kb-top"), "0px", label + ": #v-calico stays at --kb-top=0px");

  // Staggered dismiss frame 3: vv settles to 834, offsetTop=0
  fakeVV.height = 834; fakeVV.offsetTop = 0;
  KB.setVH();
  ktSeq.push(KB.getState().lastKT);
  assert.equal(mainEl.style.getPropertyValue("--kb-top"), "0px", label + ": dismiss frame 3 settles cleanly at 0px");
  for (let i = 1; i < ktSeq.length; i++) {
    assert.ok(ktSeq[i] <= ktSeq[i - 1], label + ": --kb-top must converge monotonically without 80->0->80->0 bounce: " + JSON.stringify(ktSeq));
  }

  // Gradual decay with mid-flight bounce: 80 -> 40 -> (stale 80) -> 0 must stay monotonic 80 -> 40 -> 40 -> 0
  advanceTimers(500);
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  sandbox.innerHeight = 834; appEl.clientHeight = 834;
  fakeVV.height = 460; fakeVV.offsetTop = 80; sandbox.scrollY = 80;
  KB.setVH();
  assert.equal(KB.getState().lastKT, 80);
  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  const ktDecay = [KB.getState().lastKT];
  fakeVV.height = 600; fakeVV.offsetTop = 40;
  KB.setVH();
  ktDecay.push(KB.getState().lastKT);
  assert.equal(KB.getState().lastKT, 40);
  fakeVV.height = 600; fakeVV.offsetTop = 80;
  KB.setVH();
  ktDecay.push(KB.getState().lastKT);
  assert.equal(KB.getState().lastKT, 40, label + ": mid-flight stale 40 -> 80 bounce clamped to 40");
  fakeVV.height = 834; fakeVV.offsetTop = 0;
  KB.setVH();
  ktDecay.push(KB.getState().lastKT);
  assert.equal(KB.getState().lastKT, 0);
  for (let i = 1; i < ktDecay.length; i++) {
    assert.ok(ktDecay[i] <= ktDecay[i - 1], label + ": gradual --kb-top decay must be non-increasing: " + JSON.stringify(ktDecay));
  }

  // ─── Part 4: layout-shrink-only keyboard dismiss (appH 400 -> 840 while vv still 400) ───
  // This is the real iPadOS wide PWA report: the layout viewport recovers first, so the raw
  // appH - visH inset jumps by the whole desync distance (~440px) and squeezes #v-calico to
  // half screen while the sidebar is already full-height. --kb-inset must never increase.
  sandbox.innerWidth = 1194; sandbox.innerHeight = 840; appEl.clientWidth = 1194; appEl.clientHeight = 840;
  fakeVV.width = 1194; fakeVV.height = 840; fakeVV.offsetTop = 0; fakeVV.scale = 1; sandbox.scrollY = 0;
  advanceTimers(500);
  flushRAF();
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 840, label + ": layout-shrink baseline visH=840");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink baseline inset=0px");

  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  sandbox.innerHeight = 400; appEl.clientHeight = 400;
  fakeVV.height = 400; fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(KB.getState().lastVHNum, 400, label + ": layout-shrink kb open visH=400");
  assert.equal(KB.getState().lastKI, 0, label + ": layout-shrink kb open needs no bottom inset");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink kb open inset=0px");

  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  const layoutTrajectory = [KB.getState().lastVHNum];
  const layoutInset = [KB.getState().lastKI];

  // Frame 1: appH recovers 400 -> 840 first; vv still reports 400. The phantom 440px
  // inset must be suppressed (held at 0) and visH must stay at 400.
  sandbox.innerHeight = 840; appEl.clientHeight = 840;
  fakeVV.height = 400; fakeVV.offsetTop = 0;
  KB.setVH();
  layoutTrajectory.push(KB.getState().lastVHNum);
  layoutInset.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 400, label + ": layout-shrink frame 1 holds visH=400");
  assert.equal(KB.getState().lastKI, 0, label + ": layout-shrink frame 1 suppresses phantom 440px inset");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink frame 1 .main inset stays 0px");
  assert.equal(colEl.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink frame 1 #v-calico stays full screen");

  // Frame 2: visualViewport catches up -> full height, inset still 0.
  fakeVV.height = 840; fakeVV.offsetTop = 0;
  KB.setVH();
  layoutTrajectory.push(KB.getState().lastVHNum);
  layoutInset.push(KB.getState().lastKI);
  assert.equal(KB.getState().lastVHNum, 840, label + ": layout-shrink frame 2 settles at full height");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink frame 2 inset stays 0px");
  for (let i = 1; i < layoutTrajectory.length; i++) {
    assert.ok(layoutTrajectory[i] >= layoutTrajectory[i - 1], label + ": layout-shrink visH must not regress: " + JSON.stringify(layoutTrajectory));
    assert.ok(layoutInset[i] <= layoutInset[i - 1], label + ": layout-shrink --kb-inset must not rebound: " + JSON.stringify(layoutInset));
  }

  // Re-focusing DURING the dismissal window on pure layout-shrink (0px -> 440px):
  // focusin alone must schedule setVH() so flushing rAF recovers 440px even if the
  // browser emits no further resize/scroll event.
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput }); // cancels kbBlurResetTimer
  assert.equal(KB.getState().kbBlurResetTimer, false, label + ": re-focus releases the dismiss guard");
  flushRAF();
  sandbox.innerHeight = 400; appEl.clientHeight = 400;
  fakeVV.height = 400; fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(KB.getState().lastKI, 0, label + ": pure layout-shrink re-open starts at inset=0");

  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  sandbox.innerHeight = 840; appEl.clientHeight = 840;
  fakeVV.height = 400; fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(KB.getState().lastKI, 0, label + ": pure layout-shrink re-dismiss clamps inset to 0");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": pure layout-shrink re-dismiss .main keeps 0px");
  flushRAF();
  assert.equal(rafs.size, 0, label + ": no pending rAF before pure layout-shrink mid-dismiss focusin");

  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  assert.equal(KB.getState().kbBlurResetTimer, false, label + ": pure layout-shrink mid-dismiss focusin clears dismiss guard");
  flushRAF();
  assert.equal(KB.getState().lastKI, 440, label + ": pure layout-shrink mid-dismiss focusin restores 440px via rAF alone");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "440px", label + ": pure layout-shrink mid-dismiss .main updates to 440px");
  assert.equal(colEl.style.getPropertyValue("--kb-inset"), "440px", label + ": pure layout-shrink mid-dismiss #v-calico updates to 440px");

  // Mixed layout-shrink + vv shrink (100px -> 374px): re-focusing mid-dismiss must also
  // adopt live geometry via the rAF scheduled by focusin alone.
  sandbox.innerHeight = 560; appEl.clientHeight = 560;
  fakeVV.height = 460; fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": re-opened keyboard re-establishes its inset (560-460)");

  superInput.blur();
  sandbox.document.dispatch("focusout", { target: superInput });
  sandbox.innerHeight = 834; appEl.clientHeight = 834;
  fakeVV.height = 460; fakeVV.offsetTop = 0;
  KB.setVH();
  assert.equal(KB.getState().lastKI, 100, label + ": re-dismiss holds inset at pre-blur 100px");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": re-dismiss .main keeps 100px");
  flushRAF();
  assert.equal(rafs.size, 0, label + ": no pending rAF before mixed mid-dismiss focusin");

  // Tapping the input again while the keyboard is still sliding up: focusin schedules setVH()
  // so geometry follows vv again on the next rAF even though appH has not shrunk yet.
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  flushRAF();
  assert.equal(KB.getState().lastKI, 374, label + ": re-focus mid-dismiss adopts live geometry (834-460)");
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "374px", label + ": re-focus mid-dismiss writes 374px");
  sandbox.innerHeight = 560; appEl.clientHeight = 560;
  fakeVV.height = 460;
  KB.setVH();
  assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "100px", label + ": settled re-opened keyboard returns to 100px");

  // Desktop / synchronous window resize during the guard: appH and vv move together, inset stays 0.
  mockTouch = false;
  try {
    superInput.blur();
    sandbox.document.dispatch("focusout", { target: superInput });
    sandbox.innerWidth = 1194; sandbox.innerHeight = 834; appEl.clientWidth = 1194; appEl.clientHeight = 834;
    fakeVV.width = 1194; fakeVV.height = 834; fakeVV.offsetTop = 0;
    KB.setVH();
    assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": sync-resize reset inset=0px");
    sandbox.innerHeight = 620; appEl.clientHeight = 620; fakeVV.height = 620;
    KB.setVH();
    assert.equal(KB.getState().lastVHNum, 620, label + ": synchronous shrink during guard is not held");
    assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": synchronous shrink keeps inset 0px");
    sandbox.innerHeight = 834; appEl.clientHeight = 834; fakeVV.height = 834;
    KB.setVH();
    assert.equal(KB.getState().lastVHNum, 834, label + ": synchronous grow during guard is not held");
    assert.equal(mainEl.style.getPropertyValue("--kb-inset"), "0px", label + ": synchronous grow keeps inset 0px");
  } finally {
    mockTouch = true;
  }
}

console.log("ALL IPAD KB DISMISS FLASH & COARSE 16PX TESTS PASSED");
`

	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("iPad keyboard dismiss flash test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL IPAD KB DISMISS FLASH & COARSE 16PX TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
