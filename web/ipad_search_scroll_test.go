package web

import (
	"strings"
	"testing"
)

func TestIPadSearchListScrollAndKeyboardViewport(t *testing.T) {
	t.Parallel()

	root := ".."
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webCSS = webBundle.readWebAppCSS(rootDir);
const webAppJS = webBundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

function extractRule(css, marker) {
  const idx = css.indexOf(marker);
  assert.ok(idx >= 0, "missing CSS marker: " + marker);
  const end = css.indexOf("}", idx);
  assert.ok(end > idx, "unterminated CSS block for: " + marker);
  return css.slice(idx, end + 1);
}

// ─── 1. CSS Scroll-Chain & Touch Isolation Contracts (web/app.css) ───
{
  const label = "web/app.css", css = webCSS;
  const superSearchRule = extractRule(css, ".super-search {");
  assert.ok(superSearchRule.includes("overscroll-behavior: contain;"), label + ": .super-search must contain overscroll");
  assert.ok(
    superSearchRule.includes("var(--kb-top, 0px)") && superSearchRule.includes("var(--kb-inset, 0px)"),
    label + ": .super-search padding must follow wide --kb-top / --kb-inset",
  );

  const ssCardRule = extractRule(css, ".ss-card {");
  assert.ok(ssCardRule.includes("max-height: min(540px, 100%);"), label + ": .ss-card must clamp max-height to min(540px, 100%)");
  assert.ok(ssCardRule.includes("display: flex; flex-direction: column; overflow: hidden;"), label + ": .ss-card must stay a clipped flex column");
  assert.ok(ssCardRule.includes("transform: none;") && !ssCardRule.includes("translate3d(0, 0, 0)"), label + ": .ss-card must avoid permanent resting 3D transform around .ss-list");

  const ssPanelRule = extractRule(css, ".ss-panel {\n  flex:");
  assert.ok(ssPanelRule.includes("flex: 1 1 auto; min-height: 0;"), label + ": .ss-panel must use flex: 1 1 auto; min-height: 0");
  assert.ok(ssPanelRule.includes("overflow: hidden;"), label + ": .ss-panel must clip overflow for flex shrinkage");
  assert.ok(ssPanelRule.includes("transform: none;") && !ssPanelRule.includes("translate3d(0, 0, 0)"), label + ": .ss-panel must avoid permanent resting 3D transform around .ss-list");

  const ssListRule = extractRule(css, ".ss-list {");
  assert.ok(ssListRule.includes("flex: 1 1 auto; min-height: 0;"), label + ": .ss-list must use flex: 1 1 auto; min-height: 0");
  assert.ok(ssListRule.includes("overflow-x: hidden; overflow-y: auto;"), label + ": .ss-list must isolate vertical overflow");
  assert.ok(ssListRule.includes("overscroll-behavior: contain;"), label + ": .ss-list must isolate overscroll");
  assert.ok(ssListRule.includes("touch-action: pan-y;"), label + ": .ss-list must declare touch-action: pan-y");
  assert.ok(ssListRule.includes("-webkit-overflow-scrolling: touch;"), label + ": .ss-list must declare -webkit-overflow-scrolling: touch");

  assert.ok(
    css.includes("#app.is-kb-open ~ .super-search {") && css.includes("@media (min-width: 761px) and (max-height: 620px) {"),
    label + ": wide iPad soft-keyboard & short-viewport search padding rules must exist",
  );
  assert.ok(
    css.includes("#app.is-kb-open ~ .super-search .ss-foot { display: none; }"),
    label + ": coarse iPad soft-keyboard mode hides search footer to expand list budget",
  );

  // Notebook overlay on iPad (<1280px / coarse) must drop paint containment and enable touch pan-y on .np-body
  const npBodyRule = extractRule(css, "\n.np-body {\n  flex:");
  assert.ok(
    npBodyRule.includes("min-height: 0;")
      && npBodyRule.includes("overflow-y: auto; overflow-x: hidden;")
      && npBodyRule.includes("overscroll-behavior: contain;")
      && npBodyRule.includes("touch-action: pan-y;")
      && npBodyRule.includes("-webkit-overflow-scrolling: touch;"),
    label + ": .np-body must allow smooth iPad touch vertical scrolling",
  );
  const notesTabletIdx = css.lastIndexOf("@media (max-width: 1279px), (hover: none), (pointer: coarse) {");
  assert.ok(notesTabletIdx > 0, label + ": tablet .notepane media block present");
  const notesTabletSlice = css.slice(notesTabletIdx, notesTabletIdx + 1200);
  assert.ok(notesTabletSlice.includes("contain: layout style;"), label + ": tablet/iPad overlay .notepane must downgrade contain to layout style (no paint containment around .np-body)");

  // Secondary searchable/filterable scrollers (.auto-body, .cite-suggest, .dp-body)
  const autoBodyRule = extractRule(css, ".auto-body {");
  assert.ok(
    autoBodyRule.includes("min-height: 0;") && autoBodyRule.includes("touch-action: pan-y;") && autoBodyRule.includes("-webkit-overflow-scrolling: touch;"),
    label + ": .auto-body (memory search) must enforce min-height: 0 + touch-action: pan-y + webkit touch scroll",
  );
  const citeRule = extractRule(css, ".cite-suggest {");
  assert.ok(citeRule.includes("touch-action: pan-y;") && citeRule.includes("-webkit-overflow-scrolling: touch;"), label + ": .cite-suggest must allow vertical touch scrolling");
  const dpBodyRule = extractRule(css, "\n.dp-body { flex:");
  assert.ok(dpBodyRule.includes("touch-action: pan-y;") && dpBodyRule.includes("-webkit-overflow-scrolling: touch;"), label + ": .dp-body must allow vertical touch scrolling");
}

// ─── 2. Runtime VM Verification (iPad Portrait/Landscape, Soft Keyboard, Background Refresh, CriOS touchmove) ───
function runRuntimeSuite(label, appSrc, uaStr) {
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
  const fakeRAF = (fn) => { const id = rafSeq++; rafs.set(id, fn); return id; };
  const fakeCancelRAF = (id) => rafs.delete(id);
  const flushRAF = (dt = 16) => {
    fakeNow += dt;
    const batch = [...rafs.entries()];
    rafs.clear();
    for (const [, fn] of batch) fn(fakeNow);
  };

  function makeStyle() {
    const props = new Map();
    return {
      height: "", width: "", transform: "", transition: "", opacity: "",
      setProperty(k, v) { props.set(k, String(v)); },
      removeProperty(k) { props.delete(k); },
      getPropertyValue(k) { return props.has(k) ? props.get(k) : ""; },
    };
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
      id, tagName: tag.toUpperCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, readOnly: false, open: false,
      value: "", textContent: "", _innerHTML: "", _className: "", title: "", placeholder: "",
      style: makeStyle(), dataset: {}, children: [],
      scrollTop: 0, scrollHeight: 1600, clientHeight: 400, scrollWidth: 500, clientWidth: 500,
      offsetParent: {}, isConnected: true,
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); el.scrollTop = 0; },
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
      appendChild(c) { if (c) { c.parentElement = el; el.children.push(c); } return c; },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      replaceChildren() { el.children = []; el._innerHTML = ""; el.scrollTop = 0; },
      remove() {},
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, defaultPrevented: false, cancelable: true, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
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
      const tag = sel === "#super-search-input" ? "INPUT" : /input$/i.test(sel) ? "TEXTAREA" : "DIV";
      const el = makeEl(sel.replace(/^[#.]/, ""), tag);
      if (tag === "INPUT") el.type = "search";
      els.set(sel, el);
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
  const searchWrap = getEl("#super-search");
  const searchCard = getEl("#super-search-card");
  const searchPanel = getEl("#super-search-panel");
  const searchList = getEl("#super-search-list");
  const searchInput = getEl("#super-search-input");
  const superInput = getEl("#super-input");
  const bodyEl = makeEl("body", "BODY");
  const docEl = makeEl("html", "HTML");
  searchWrap.hidden = true;
  searchPanel.hidden = true;
  searchCard.parentElement = searchWrap;
  searchPanel.parentElement = searchCard;
  searchList.parentElement = searchPanel;
  searchWrap.parentElement = bodyEl;
  appEl.hidden = false;
  getEl("#login").hidden = true;

  const docListeners = new Map();
  const winListeners = new Map();
  const vvListeners = new Map();
  const fakeVV = {
    width: 820, height: 1180, offsetTop: 0, scale: 1,
    addEventListener(t, fn) { if (!vvListeners.has(t)) vvListeners.set(t, []); vvListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t) { for (const fn of [...(vvListeners.get(t) || [])]) fn({ type: t }); },
  };
  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };

  const sandbox = {
    console, setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout,
    setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: fakeRAF, cancelAnimationFrame: fakeCancelRAF,
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: (el) => ({
      overflowY: el === searchList ? "auto" : "hidden",
      getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "",
    }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN", platform: "iPad", userAgent: uaStr, maxTouchPoints: 5,
      clipboard: { writeText: async () => {} },
    },
    localStorage, sessionStorage: localStorage,
    innerWidth: 820, innerHeight: 1180, scrollY: 0, scrollX: 0,
    scrollTo(x, y) { sandbox.scrollX = x || 0; sandbox.scrollY = y || 0; },
    visualViewport: fakeVV,
    matchMedia: (q) => ({
      matches:
        (q.includes("max-width: 760px") && sandbox.innerWidth <= 760)
        || (q.includes("max-width: 1000px") && sandbox.innerWidth <= 1000)
        || q.includes("pointer: coarse")
        || q.includes("any-pointer: coarse")
        || q.includes("hover: none"),
      addEventListener() {}, removeEventListener() {},
    }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ results: [], total: 0 }), text: async () => "{}" }),
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: docEl, body: bodyEl, hidden: false, title: "Calico",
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
      dispatch(t, ev = {}) {
        const e = { type: t, target: bodyEl, defaultPrevented: false, cancelable: true, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        for (const fn of [...(docListeners.get(t) || [])]) fn(e);
        return e;
      },
    },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); return true; },
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;
  appEl.clientWidth = 820;
  appEl.clientHeight = 1180;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  const marker = "boot();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": boot() marker present");
  const patched = appSrc.slice(0, idx) +
    "window.__SS = { setVH, openSuperSearchForTopics, openSuperSearchWithQueryFn, closeSuperSearchFn, getSearchOpen: () => superSearchOpen, setSup: (s) => { sup = s; } };\n" +
    appSrc.slice(idx + marker.length);
  vm.runInContext(patched, ctx);
  const SS = sandbox.__SS;

  const parsePx = (s, fb = 0) => {
    const n = parseFloat(String(s || ""));
    return Number.isFinite(n) ? n : fb;
  };
  const computeSearchCardGeometry = () => {
    const appH = appEl.clientHeight;
    const kbTop = parsePx(searchWrap.style.getPropertyValue("--kb-top"), 0);
    const kbInset = parsePx(searchWrap.style.getPropertyValue("--kb-inset"), 0);
    const kbOpen = appEl.classList.contains("is-kb-open") || appH <= 620;
    const padTop = kbTop + (kbOpen ? 12 : Math.min(appH * 0.12, 96));
    const padBot = kbInset + (kbOpen ? 12 : 24);
    const availH = Math.max(0, appH - padTop - padBot);
    const cardMaxH = Math.min(540, availH);
    const barH = 50;
    const footH = kbOpen ? 0 : 34;
    const listMaxH = Math.max(0, cardMaxH - barH - footH);
    return { top: padTop, bottom: padTop + cardMaxH, availH, cardMaxH, listMaxH };
  };

  // Seed 24 local topics so Notebook topic search immediately populates an overflowing list
  SS.setSup({
    entries: [],
    workers: [],
    topics: Array.from({ length: 24 }, (_, i) => ({
      root_id: "e" + (100 + i),
      latest_id: "e" + (200 + i),
      topic: "Topic " + i + " alpha beta",
      title: "Topic " + i + " alpha beta",
      preview: "Detailed preview text for topic " + i,
      latest_at: "2026-12-14T10:00:00Z",
      total_count: 4,
    })),
    threads: [],
  });

  // Scenario A: iPad portrait (820x1180) soft keyboard already open (vv=520) -> open search syncs --vh & --kb-inset immediately
  SS.setVH();
  superInput.focus();
  sandbox.document.dispatch("focusin", { target: superInput });
  fakeVV.height = 520;
  fakeVV.offsetTop = 0;
  SS.setVH();
  assert.equal(searchWrap.style.getPropertyValue("--kb-inset"), "660px", label + ": iPad portrait kb propagates --kb-inset=660px to #super-search");
  assert.equal(appEl.classList.contains("is-kb-open"), true, label + ": #app marks .is-kb-open");
  assert.equal(searchCard.style.getPropertyValue("--vh"), "1180px", label + ": closed search keeps baseline --vh=1180px");

  // Open Notebook topic search while keyboard is already open (no new vv resize event)
  SS.openSuperSearchForTopics();
  assert.equal(SS.getSearchOpen(), true);
  assert.equal(searchCard.style.getPropertyValue("--vh"), "520px", label + ": opening search immediately syncs --vh to live 520px");
  const gPortraitKb = computeSearchCardGeometry();
  assert.ok(gPortraitKb.top >= 0 && gPortraitKb.bottom <= 520, label + ": portrait kb card [" + gPortraitKb.top + "," + gPortraitKb.bottom + "] fits inside 520px visualViewport");
  assert.ok(gPortraitKb.listMaxH >= 400, label + ": portrait kb search list keeps generous scrollable height (" + gPortraitKb.listMaxH + "px)");

  // Scenario B: iPad landscape (1024x768) with soft keyboard + Safari visualViewport pan (vv=360, offsetTop=80)
  sandbox.innerWidth = 1024; sandbox.innerHeight = 768;
  appEl.clientWidth = 1024; appEl.clientHeight = 768;
  fakeVV.width = 1024; fakeVV.height = 768; fakeVV.offsetTop = 0;
  SS.setVH();
  searchInput.focus();
  sandbox.document.dispatch("focusin", { target: searchInput });
  fakeVV.height = 360; fakeVV.offsetTop = 80;
  SS.setVH();
  assert.equal(searchWrap.style.getPropertyValue("--kb-top"), "80px", label + ": landscape panned kb propagates --kb-top=80px to #super-search");
  assert.equal(searchWrap.style.getPropertyValue("--kb-inset"), "328px", label + ": landscape panned kb propagates --kb-inset=328px to #super-search");
  const gLandPan = computeSearchCardGeometry();
  assert.ok(gLandPan.top >= 80 && gLandPan.bottom <= 80 + 360, label + ": landscape panned card [" + gLandPan.top + "," + gLandPan.bottom + "] stays inside [80, 440]");
  assert.ok(gLandPan.listMaxH >= 250, label + ": landscape panned list keeps >=250px scrollable budget, got " + gLandPan.listMaxH);

  // Scenario C: iPad landscape layout-shrink (1180x820 -> appH=vv=400, ki=0)
  sandbox.innerWidth = 1180; sandbox.innerHeight = 820;
  appEl.clientWidth = 1180; appEl.clientHeight = 820;
  fakeVV.width = 1180; fakeVV.height = 820; fakeVV.offsetTop = 0;
  SS.setVH();
  sandbox.innerHeight = 400; appEl.clientHeight = 400; fakeVV.height = 400; fakeVV.offsetTop = 0;
  SS.setVH();
  assert.equal(searchWrap.style.getPropertyValue("--kb-inset"), "0px", label + ": layout-shrink avoids double inset");
  const gLandShrink = computeSearchCardGeometry();
  assert.ok(gLandShrink.bottom <= 400 && gLandShrink.listMaxH >= 300, label + ": layout-shrink card fits 400px with >=300px list (" + gLandShrink.listMaxH + "px)");

  // Scenario D: Background refresh preserves scrollTop; query/scope change resets scrollTop to 0
  SS.openSuperSearchWithQueryFn("alpha", {
    results: Array.from({ length: 20 }, (_, i) => ({
      id: "e" + (500 + i), role: "assistant", at: "2026-12-14T10:00:00Z", snippet: "Match alpha row " + i,
    })),
    total: 20,
    has_more: false,
  });
  searchList.scrollTop = 320;
  sandbox.window.__calicoRefreshSearchResults();
  assert.equal(searchList.scrollTop, 320, label + ": background search refresh must preserve user scrollTop");

  SS.openSuperSearchWithQueryFn("beta", {
    results: [{ id: "e900", role: "assistant", at: "2026-12-14T10:00:00Z", snippet: "Match beta row" }],
    total: 1,
    has_more: false,
  });
  assert.equal(searchList.scrollTop, 0, label + ": changing search query resets scrollTop to 0");

  // Scenario E: CriOS touchmove guard must NEVER block vertical touch scroll inside #super-search-list
  if (uaStr.includes("CriOS/")) {
    const item = makeEl("ss-opt-0", "BUTTON");
    item.parentElement = searchList;
    searchList.scrollHeight = 1800;
    searchList.clientHeight = 360;
    searchList.scrollTop = 0;

    // 1) Upward swipe from scrollTop=0 (scrolling down results) -> NOT prevented
    sandbox.document.dispatch("touchstart", { target: item, touches: [{ clientX: 400, clientY: 300 }] });
    const evUp = sandbox.document.dispatch("touchmove", { target: item, touches: [{ clientX: 400, clientY: 276 }] });
    assert.equal(evUp.defaultPrevented, false, label + ": CriOS upward swipe on #super-search-list must not be prevented");
    sandbox.document.dispatch("touchend", { target: item, touches: [] });

    // 2) Sub-pixel downward touch jitter (+2px) followed by upward swipe (-24px) -> NOT prevented
    sandbox.document.dispatch("touchstart", { target: item, touches: [{ clientX: 400, clientY: 300 }] });
    const evJitter = sandbox.document.dispatch("touchmove", { target: item, touches: [{ clientX: 400, clientY: 302 }] });
    assert.equal(evJitter.defaultPrevented, false, label + ": CriOS +2px landing jitter must not preventDefault and deadlock scroll");
    const evAfterJitter = sandbox.document.dispatch("touchmove", { target: item, touches: [{ clientX: 400, clientY: 276 }] });
    assert.equal(evAfterJitter.defaultPrevented, false, label + ": CriOS upward swipe after +2px jitter must stay free");
    sandbox.document.dispatch("touchend", { target: item, touches: [] });

    // 3) Deliberate downward overscroll at scrollTop=0 (+16px) -> still blocks pull-to-refresh
    sandbox.document.dispatch("touchstart", { target: item, touches: [{ clientX: 400, clientY: 300 }] });
    const evPull = sandbox.document.dispatch("touchmove", { target: item, touches: [{ clientX: 400, clientY: 316 }] });
    assert.equal(evPull.defaultPrevented, true, label + ": CriOS deliberate +16px pull at top=0 still blocks pull-to-refresh");
    sandbox.document.dispatch("touchend", { target: item, touches: [] });

    // 4) Downward swipe while scrolled down (scrollTop=200) -> NOT prevented
    searchList.scrollTop = 200;
    sandbox.document.dispatch("touchstart", { target: item, touches: [{ clientX: 400, clientY: 300 }] });
    const evScrollBack = sandbox.document.dispatch("touchmove", { target: item, touches: [{ clientX: 400, clientY: 324 }] });
    assert.equal(evScrollBack.defaultPrevented, false, label + ": CriOS downward swipe at scrollTop=200 must scroll up freely");
    sandbox.document.dispatch("touchend", { target: item, touches: [] });
  }

  // Closing search restores wide baseline --vh
  SS.closeSuperSearchFn(false);
  flushRAF();
  assert.equal(SS.getSearchOpen(), false);
  assert.equal(searchCard.style.getPropertyValue("--vh"), "820px", label + ": closing search restores wide baseline --vh=820px");
}

const ipadSafariUA = "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1";
const ipadCriOSUA = "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/135.0.0.0 Mobile/15E148 Safari/604.1";

{
  const label = "web/app.js", src = webAppJS;
  runRuntimeSuite(label + " [iPad Safari]", src, ipadSafariUA);
  runRuntimeSuite(label + " [iPad CriOS]", src, ipadCriOSUA);
}

console.log("ALL IPAD SEARCH LIST SCROLL TESTS PASSED");
`

	out, err := runNodeScript(t, root, script, ".")
	if err != nil {
		t.Fatalf("iPad search list scroll test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL IPAD SEARCH LIST SCROLL TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
