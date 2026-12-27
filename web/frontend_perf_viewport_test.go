package web

import (
	"strings"
	"testing"
)

// TestFrontendPerfAndViewportRegressions covers five targeted runtime regressions
// across web/app.js:
//  1. 05d-message-actions.js: rAF coalescing on scroll/resize, strict read-before-write
//     ordering (zero forced synchronous reflow), and rAF cancellation / closed-state guard.
//  2. 14-files-lightbox.js: single DOM collection pass and strict read-then-write batching
//     in evictThumbsLRU().
//  3. 00-core-api-pickers.js: #wd-screen added to global MutationObserver skip list
//     (bypassing the multi-selector closest() path), legacy #attention cleaned up while
//     retaining #np-tasks-list.
//  4. 05a-calico-search.js: pointerover hover highlight via data-ss-idx instead of
//     mousemove + indexOf, with keyboard/mouse interoperability and ARIA parity.
//  5. 20-input-menus-boot.js: syncVHConsumers syncs --vh on #hub-switch-pop across narrow
//     soft-keyboard open/close transitions.
func TestFrontendPerfAndViewportRegressions(t *testing.T) {
	t.Parallel()

	script := `
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webAppSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web/i18n.js"), "utf8");

// ─── 1. 05d-message-actions.js: rAF coalescing, strict read/write split, close cancellation ───
async function testMessageActionsRAFAndReadWrite() {
  const ops = [];
  const trackRead = (name) => ops.push("R:" + name);
  const trackWrite = (name) => ops.push("W:" + name);

  class StyleProxy {
    constructor() { this._vals = Object.create(null); }
    get maxHeight() { return this._vals.maxHeight; }
    set maxHeight(v) { trackWrite("maxHeight"); this._vals.maxHeight = v; }
    get maxWidth() { return this._vals.maxWidth; }
    set maxWidth(v) { trackWrite("maxWidth"); this._vals.maxWidth = v; }
    get left() { return this._vals.left; }
    set left(v) { trackWrite("left"); this._vals.left = v; }
    get top() { return this._vals.top; }
    set top(v) { trackWrite("top"); this._vals.top = v; }
  }

  class Element extends EventTarget {
    children = [];
    style = new StyleProxy();
    dataset = {};
    isConnected = true;
    _scrollHeight = undefined;
    _clientHeight = undefined;
    get childElementCount() { return this.children.length; }
    get lastElementChild() { return this.children.at(-1); }
    get offsetWidth() {
      trackRead("offsetWidth");
      const mw = parseFloat(this.style._vals.maxWidth);
      return Number.isFinite(mw) ? Math.min(372, mw) : 372;
    }
    get offsetHeight() {
      trackRead("offsetHeight");
      const mh = parseFloat(this.style._vals.maxHeight);
      return Number.isFinite(mh) ? Math.min(200, mh) : 160;
    }
    get scrollHeight() {
      if (this._scrollHeight !== undefined) trackRead("scrollHeight");
      return this._scrollHeight;
    }
    get clientHeight() {
      if (this._clientHeight !== undefined) trackRead("clientHeight");
      return this._clientHeight;
    }
    contains(child) { return child === this || this.children.some((c) => c.contains(child)); }
    closest(selector) { return selector === "." + this.className ? this : this.parentElement?.closest(selector); }
    matches(selector) { return selector === ":hover" && this.hovered; }
    getAttribute(key) { return this[key] ?? null; }
    setAttribute(key, value) { this[key] = value; }
    removeAttribute(key) { delete this[key]; }
    appendChild(child) { this.insertBefore(child, null); }
    insertBefore(child, ref) {
      child.parentElement = this;
      this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, child);
    }
    replaceChildren(fragment) { this.children = fragment.children; }
    remove() {
      this.isConnected = false;
      const i = this.parentElement.children.indexOf(this);
      if (i >= 0) this.parentElement.children.splice(i, 1);
    }
    getBoundingClientRect() {
      trackRead("getBoundingClientRect");
      if (this.rect) return this.rect;
      return this.className === "ma-button"
        ? { left: 60, right: 84, top: 250, bottom: 275 }
        : { left: 0, right: 390, top: 0, bottom: 700 };
    }
    focus() { document.activeElement = this; }
  }

  const viewer = new Element(), box = new Element();
  viewer.appendChild(box);
  const row = new Element(), bar = new Element(), time = new Element(), copy = new Element();
  box.appendChild(row);
  row.appendChild(bar);
  row.dataset.threadRoot = "e1";
  row.matches = (sel) => sel.includes(".say");
  row.querySelector = () => bar;
  copy.dataset.copy = "e1";
  bar.appendChild(copy);
  bar.appendChild(time);
  bar.querySelector = (sel) => sel === ".t" ? time : sel === ".ma-slot"
    ? bar.children.find((c) => c.className === "ma-slot") : copy;
  bar.querySelectorAll = () => bar.querySelector(".ma-slot")?.children || [];
  box.querySelectorAll = (sel) => sel ? [bar.querySelector(".ma-slot")].filter(Boolean) : bar.querySelectorAll();

  const body = new Element();
  const window = new EventTarget();
  const document = new EventTarget();
  Object.assign(document, { body, createElement: () => new Element(), createDocumentFragment: () => new Element() });
  Object.assign(window, { innerWidth: 390, innerHeight: 700 });
  const vv = window.visualViewport = Object.assign(new EventTarget(), {
    offsetLeft: 0, offsetTop: 0, width: 390, height: 700,
  });

  let rafSeq = 0;
  const rafQueue = new Map();
  const staleRafCbs = [];
  const canceledIds = [];
  const context = {
    window, document, AbortController, URLSearchParams, TextDecoder,
    Date: { now: () => 1000 },
    setTimeout: () => 0,
    clearTimeout: () => {},
    requestAnimationFrame(cb) {
      const id = ++rafSeq;
      rafQueue.set(id, cb);
      staleRafCbs.push({ id, cb });
      return id;
    },
    cancelAnimationFrame(id) {
      canceledIds.push(id);
      rafQueue.delete(id);
    },
    view: "calico",
    viewScroller: () => viewer,
    $: (sel) => sel === "#super-thread" ? box : null,
    curLang: () => "en",
    fetchAutoPlugins: () => {},
    tx: (k) => k,
    guardPopoverClosePin() {},
    parseSuperNode: (svg) => Object.assign(new Element(), { svg }),
    fetch: async () => Response.json({ title: "Inspect", note: "OK" }),
  };

  const intIconsMatch = fs.readFileSync(path.join(rootDir, "web/js/07a-automation.js"), "utf8").match(/const INT_ICONS = \{[\s\S]*?\n  \};/);
  const src = [intIconsMatch ? intIconsMatch[0] : "const INT_ICONS = {};", 'const pluginGlyphKey = () => "plugin", GLYPHS = {};',
    ...["05d-message-actions.js", "07c-local-plugins.js"]
      .map((f) => fs.readFileSync(path.join(rootDir, "web/js", f), "utf8"))].join("\n");
  const actions = vm.runInNewContext(src + "\nmessageActions", context);
  actions.configure({
    plugins: [{
      id: "demo", web_proxy_url: "/plugins/demo/", enabled: true, state: "connected",
      message_actions: [{ id: "inspect", title: "Inspect", icon: "gauge", scope: "topic", path: "/checks" }],
    }],
  });

  const [btn] = bar.querySelectorAll();
  btn.onclick({ stopPropagation() {} });
  await new Promise((r) => setImmediate(r));
  const panelEl = body.lastElementChild;
  assert.ok(panelEl, "panel must open on click");

  // 1a) Coalesce burst scroll/resize events into a single rAF.
  ops.length = 0;
  const rafBefore = rafSeq;
  for (let i = 0; i < 6; i++) {
    btn.rect = { left: 60, right: 84, top: 200 + i * 2, bottom: 225 + i * 2 };
    window.dispatchEvent(Object.defineProperty(new Event("scroll"), "target", { value: viewer }));
    vv.dispatchEvent(new Event("scroll"));
    window.dispatchEvent(new Event("resize"));
  }
  assert.equal(rafSeq - rafBefore, 1, "multiple scroll/resize events in one frame must coalesce into 1 rAF");
  assert.equal(ops.length, 0, "no layout reads or style writes before the coalesced rAF runs");

  // 1b) Strict read-before-write during coalesced rAF execution (zero W->R forced reflow).
  const batch = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, cb] of batch) cb();
  assert.equal(panelEl.style._vals.top, "243px", "coalesced rAF positions panel using latest anchor rect (225+10+8)");
  let sawWrite = false;
  for (const op of ops) {
    if (op.startsWith("W:")) sawWrite = true;
    else if (sawWrite && op.startsWith("R:")) {
      assert.fail("forced synchronous reflow detected in position(): read " + op + " occurred after write in [" + ops.join(", ") + "]");
    }
  }
  assert.ok(ops.some((o) => o.startsWith("R:")) && ops.some((o) => o.startsWith("W:")), "position() must execute both reads and writes");

  // 1c) Growing maxHeight with clamped overflowing body still computes exact above-anchor position with zero W->R.
  const panelBody = panelEl.lastElementChild;
  panelBody._scrollHeight = 240;
  panelBody._clientHeight = 100;
  btn.rect = { left: 60, right: 84, top: 560, bottom: 585 };
  vv.height = 640;
  ops.length = 0;
  vv.dispatchEvent(new Event("resize"));
  const growBatch = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, cb] of growBatch) cb();
  sawWrite = false;
  for (const op of ops) {
    if (op.startsWith("W:")) sawWrite = true;
    else if (sawWrite && op.startsWith("R:")) {
      assert.fail("forced synchronous reflow during resize growth: " + ops.join(", "));
    }
  }
  // rawH=200 + overflowH=140 = 340, maxH=540 -> y = 560 - 340 - 8 = 212px.
  assert.equal(panelEl.style._vals.top, "212px", "overflow-aware natural height prevents overlap when maxHeight grows");

  // 1d) Close cancels pending rAF and rejects stale callbacks (no flashback after close/reopen).
  btn.rect = { left: 60, right: 84, top: 180, bottom: 205 };
  window.dispatchEvent(Object.defineProperty(new Event("scroll"), "target", { value: viewer }));
  assert.equal(rafQueue.size, 1, "pending rAF queued before close");
  const pendingEntry = staleRafCbs.at(-1);
  const topBeforeClose = panelEl.style._vals.top;
  window.dispatchEvent(Object.assign(new Event("keydown"), { key: "Escape" }));
  assert.equal(body.childElementCount, 0, "Escape closes panel");
  assert.ok(canceledIds.includes(pendingEntry.id), "close() must call cancelAnimationFrame for pending position rAF");

  ops.length = 0;
  pendingEntry.cb();
  assert.equal(ops.length, 0, "stale rAF callback after close must be a complete no-op");
  assert.equal(body.childElementCount, 0, "stale rAF must never re-open or flash closed panel");
  assert.equal(panelEl.style._vals.top, topBeforeClose, "closed panel styles must remain untouched");

  // Reopen a fresh panel and verify invoking the old closed panel's stale rAF callback does not touch the new panel.
  btn.onclick({ stopPropagation() {} });
  await new Promise((r) => setImmediate(r));
  const reopened = body.lastElementChild;
  assert.ok(reopened && reopened !== panelEl, "fresh panel opened");
  ops.length = 0;
  pendingEntry.cb();
  assert.equal(ops.length, 0, "stale rAF callback from previous panel must not reposition a newly opened panel");

  // Detached button on scroll closes immediately without leaving a dangling rAF.
  btn.isConnected = false;
  window.dispatchEvent(Object.defineProperty(new Event("scroll"), "target", { value: window }));
  assert.equal(body.childElementCount, 0, "detached button closes panel on scroll");
  assert.equal(rafQueue.size, 0, "detached button scroll leaves zero pending rAF");
}

// ─── Shared lightweight full-bundle VM harness for items 2, 3, 4, 5 ───
function createAppHarness(label, appSrc, { narrowMode = false } = {}) {
  let nowMs = 10000;
  let observerCb = null;
  const ioObserved = [];
  const revokedUrls = [];
  const qsaLog = [];
  const lruOps = [];
  const winListeners = new Map();
  const docListeners = new Map();
  let timerSeq = 1;
  const timers = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, due: nowMs + (Number(ms) || 0) });
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const advanceTimers = (dt) => {
    const end = nowMs + dt;
    for (;;) {
      let next = null;
      for (const t of timers.values()) {
        if (t.due <= end && (!next || t.due < next.due)) next = t;
      }
      if (!next) break;
      nowMs = next.due;
      timers.delete(next.id);
      next.fn();
    }
    nowMs = end;
  };

  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => {
        if (el._trackThumbWrite) lruOps.push("W:classRemove:" + el._thumbPath);
        cs.forEach((c) => set.delete(c));
        el._className = [...set].join(" ");
      },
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

  function makeEl(tag = "DIV", id = "") {
    const attrs = new Map();
    const styles = new Map();
    const listeners = new Map();
    const el = {
      tagName: String(tag || "DIV").toUpperCase(),
      id,
      nodeType: 1,
      hidden: false,
      disabled: false,
      readOnly: false,
      checked: false,
      open: false,
      isConnected: true,
      value: "",
      textContent: "",
      _innerHTML: "",
      _className: "",
      title: "",
      placeholder: "",
      dataset: {},
      children: [],
      options: [],
      selectedOptions: [],
      scrollTop: 0,
      scrollHeight: 400,
      clientHeight: 400,
      scrollWidth: 400,
      clientWidth: 400,
      offsetWidth: 300,
      offsetHeight: 40,
      offsetParent: {},
      qsaCount: 0,
      closestCalls: 0,
      _qs: {},
      _qsa: {},
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childElementCount() { return el.children.length; },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); },
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) {
        if (el._trackThumbWrite && k === "src") lruOps.push("W:removeSrc:" + el._thumbPath);
        attrs.delete(k);
      },
      appendChild(c) {
        if (c && typeof c === "object") {
          c.parentNode = el;
          c.parentElement = el;
          el.children.push(c);
        }
        return c;
      },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      prepend(...ns) { for (const n of ns.reverse()) { if (n) { n.parentNode = el; n.parentElement = el; el.children.unshift(n); } } },
      remove() { el.isConnected = false; },
      replaceChildren() { el.children = []; el._innerHTML = ""; },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        if (sel === "img") return el.children.find((c) => c.tagName === "IMG") || null;
        if (String(sel || "").startsWith("#")) return getEl(sel);
        return (el._qs[sel] = makeEl("DIV"));
      },
      querySelectorAll(sel) {
        el.qsaCount++;
        if (typeof el._qsaFn === "function") return el._qsaFn(sel);
        return el._qsa[sel] || [];
      },
      closest(sel) {
        el.closestCalls++;
        const parts = String(sel || "").split(",").map((s) => s.trim()).filter(Boolean);
        for (let cur = el; cur; cur = cur.parentNode || cur.parentElement) {
          for (const p of parts) {
            if (p.startsWith("#") && cur.id === p.slice(1)) return cur;
            if (p.startsWith(".") && cur.classList?.contains(p.slice(1))) return cur;
            if (p.toUpperCase() === cur.tagName) return cur;
          }
        }
        return null;
      },
      contains(node) {
        for (let cur = node; cur; cur = cur.parentNode || cur.parentElement) {
          if (cur === el) return true;
        }
        return false;
      },
      matches() { return false; },
      focus() {},
      blur() {},
      after() {},
      scrollIntoView() {},
      getBoundingClientRect() {
        if (el._trackThumbRead) lruOps.push("R:rect:" + el.dataset?.img);
        return el._rect || { top: 0, bottom: 100, left: 0, right: 100, width: 100, height: 100 };
      },
    };
    el.classList = makeClassList(el);
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    return el;
  }

  const byId = new Map();
  const getEl = (sel) => {
    const id = String(sel || "").replace(/^#/, "");
    if (!byId.has(id)) {
      const tag = /input$/i.test(id) && id !== "super-search-input" ? "TEXTAREA"
        : id === "super-search-input" ? "INPUT"
        : "DIV";
      byId.set(id, makeEl(tag, id));
    }
    return byId.get(id);
  };

  let thumbButtons = [];
  const docEl = makeEl("HTML", "html");
  const bodyEl = makeEl("BODY", "body");
  const vvListeners = new Map();
  const vv = {
    width: narrowMode ? 390 : 1280,
    height: narrowMode ? 844 : 800,
    offsetTop: 0,
    offsetLeft: 0,
    scale: 1,
    addEventListener(t, fn) { if (!vvListeners.has(t)) vvListeners.set(t, []); vvListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = vvListeners.get(t); if (l) vvListeners.set(t, l.filter((x) => x !== fn)); },
    emit(t) { for (const fn of [...(vvListeners.get(t) || [])]) fn({ type: t, target: vv }); },
  };

  const ctx = {
    console, URL: {
      createObjectURL: () => "blob:mock/new",
      revokeObjectURL: (u) => { lruOps.push("W:revoke:" + u); revokedUrls.push(u); },
    },
    URLSearchParams, Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController, Event,
    Promise, Map, Set, WeakMap, WeakSet, Date, Math, JSON, RegExp, Error, Object, Array, String, Number, Boolean,
    performance: { now: () => nowMs },
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 0,
    clearInterval: () => {},
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
    cancelAnimationFrame: () => {},
    matchMedia: (q) => ({
      matches: narrowMode ? /\(max-width:\s*760px\)/.test(q) : /\(pointer:\s*fine\)/.test(q),
      addEventListener() {},
      removeEventListener() {},
    }),
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    navigator: { language: "en-US", languages: ["en-US"], userAgent: narrowMode ? "iPhone" : "Linux Chrome", platform: narrowMode ? "iPhone" : "Linux", maxTouchPoints: narrowMode ? 5 : 0 },
    location: { hostname: "127.0.0.1", pathname: "/", search: "", hash: "#/calico", href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788" },
    innerWidth: narrowMode ? 390 : 1280,
    innerHeight: narrowMode ? 844 : 800,
    devicePixelRatio: 1,
    visualViewport: vv,
    MutationObserver: class { constructor(cb) { observerCb = cb; } observe() {} disconnect() {} },
    IntersectionObserver: class {
      constructor() {}
      observe(t) { ioObserved.push(t); }
      unobserve() {}
      disconnect() {}
    },
    ResizeObserver: class { observe() {} disconnect() {} },
    Element: Object,
    HTMLElement: Object,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    crypto: { randomUUID: () => "uuid-perf-vp" },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = winListeners.get(t); if (l) winListeners.set(t, l.filter((x) => x !== fn)); },
    dispatchEvent() {},
    fetch: () => Promise.reject(new Error("offline")),
    document: {
      documentElement: docEl,
      body: bodyEl,
      hidden: false,
      activeElement: null,
      hasFocus: () => true,
      createElement: (tag) => makeEl(tag),
      createDocumentFragment: () => makeEl("#fragment"),
      getElementById: (id) => getEl("#" + id),
      querySelector: (sel) => sel === "dialog[open]" ? null : getEl(sel),
      querySelectorAll: (sel) => {
        qsaLog.push(sel);
        if (sel === ".thumb[data-img]") return thumbButtons;
        if (sel === ".thumb[data-img] img") return thumbButtons.map((b) => b.querySelector("img")).filter(Boolean);
        return [];
      },
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener() {},
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": missing boot() marker");
  const expose = [
    "  globalThis.__perfVP = {",
    "    thumbs, evictThumbsLRU, isNoSelectSubtree, NO_SELECT_IDS, NO_SELECT_ANCESTOR_SEL,",
    "    syncVHConsumers, setVH: () => setVH(),",
    "    openSuperSearchWithQueryFn, sup,",
    "    getSearchIdx: () => searchIdx,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: label });

  return {
    T: ctx.__perfVP,
    ctx,
    vv,
    getEl,
    makeEl,
    getObserverCb: () => observerCb,
    setThumbButtons: (arr) => { thumbButtons = arr; },
    setNow: (ms) => { nowMs = ms; },
    advanceTimers,
    qsaLog,
    lruOps,
    revokedUrls,
    ioObserved,
  };
}

function runBundleChecks(label, appSrc) {
  // ─── 2. 14-files-lightbox.js: single DOM collection + strict read phase then write phase ───
  {
    const H = createAppHarness(label, appSrc, { narrowMode: false });
    const btns = [];
    for (let i = 0; i < 125; i++) {
      const p = "/tmp/img-" + i + ".png";
      H.T.thumbs.set(p, "blob:lru/" + i);
      const btn = H.makeEl("BUTTON");
      btn.classList.add("thumb");
      btn.dataset.img = p;
      btn._trackThumbRead = true;
      // Keep pic-0 inside viewport; place pic-1..pic-124 far offscreen.
      btn._rect = i === 0
        ? { top: 100, bottom: 200, left: 10, right: 130, width: 120, height: 100 }
        : { top: -3000 - i * 10, bottom: -2900 - i * 10, left: 10, right: 130, width: 120, height: 100 };
      const img = H.makeEl("IMG");
      img.setAttribute("src", "blob:lru/" + i);
      img.dataset.asked = "1";
      img.classList.add("is-img-loading");
      img._trackThumbWrite = true;
      img._thumbPath = p;
      btn.appendChild(img);
      btns.push(btn);
    }
    H.setThumbButtons(btns);
    H.qsaLog.length = 0;
    H.lruOps.length = 0;
    H.ioObserved.length = 0;

    H.T.evictThumbsLRU();

    assert.equal(H.T.thumbs.size, 120, label + ": LRU retains 120 thumbs on desktop");
    assert.equal(H.T.thumbs.has("/tmp/img-0.png"), true, label + ": near-viewport img-0 must NOT be evicted");
    for (let i = 1; i <= 5; i++) {
      assert.equal(H.T.thumbs.has("/tmp/img-" + i + ".png"), false, label + ": offscreen img-" + i + " must be evicted");
      const evictedImg = btns[i].querySelector("img");
      assert.equal(evictedImg.getAttribute("src"), null, label + ": evicted img-" + i + " src cleared");
      assert.equal(evictedImg.dataset.asked, undefined, label + ": evicted img-" + i + " asked cleared");
      assert.equal(evictedImg.classList.contains("is-img-loading"), false, label + ": evicted img-" + i + " loading class removed");
      assert.ok(H.ioObserved.includes(btns[i]), label + ": evicted img-" + i + " re-observed via IO");
    }
    assert.equal(btns[0].querySelector("img").getAttribute("src"), "blob:lru/0", label + ": kept img-0 keeps src");
    assert.equal(H.revokedUrls.length, 5, label + ": exactly 5 evicted object URLs revoked");

    const thumbQsa = H.qsaLog.filter((s) => s.includes(".thumb"));
    assert.deepEqual(thumbQsa, [".thumb[data-img]"], label + ": evictThumbsLRU must query .thumb[data-img] exactly once (no repeated scans)");

    const lastRead = H.lruOps.reduce((acc, op, idx) => (op.startsWith("R:") ? idx : acc), -1);
    const firstWrite = H.lruOps.findIndex((op) => op.startsWith("W:"));
    assert.ok(lastRead >= 0 && firstWrite > lastRead,
      label + ": all getBoundingClientRect reads must finish before first DOM write/revoke (lastRead=" + lastRead + ", firstWrite=" + firstWrite + ", ops=" + H.lruOps.join(",") + ")");
  }

  // ─── 3. 00-core-api-pickers.js: #wd-screen skip + #attention cleanup + #np-tasks-list kept ───
  {
    const H = createAppHarness(label, appSrc);
    assert.equal(H.T.NO_SELECT_IDS.has("wd-screen"), true, label + ": NO_SELECT_IDS must include wd-screen");
    assert.equal(H.T.NO_SELECT_IDS.has("np-tasks-list"), true, label + ": NO_SELECT_IDS must retain np-tasks-list");
    assert.equal(H.T.NO_SELECT_IDS.has("attention"), false, label + ": NO_SELECT_IDS must drop removed attention");
    assert.ok(H.T.NO_SELECT_ANCESTOR_SEL.includes("#wd-screen") && !H.T.NO_SELECT_ANCESTOR_SEL.includes("#attention"),
      label + ": NO_SELECT_ANCESTOR_SEL must stay synced with NO_SELECT_IDS");

    const observerCb = H.getObserverCb();
    assert.equal(typeof observerCb, "function", label + ": MutationObserver callback registered");

    // 3a) Direct mutation on #wd-screen skips immediately without calling closest().
    const wdScreen = H.getEl("#wd-screen");
    const addedDirect = H.makeEl("DIV");
    addedDirect.appendChild(H.makeEl("SPAN"));
    wdScreen.closestCalls = 0;
    observerCb([{ target: wdScreen, addedNodes: [addedDirect] }]);
    assert.equal(addedDirect.qsaCount, 0, label + ": direct #wd-screen mutation must not scan for select");
    assert.equal(wdScreen.closestCalls, 0, label + ": direct #wd-screen mutation hits O(1) Set without closest()");

    // 3b) Deep xterm row inside #wd-screen short-circuits via wdHost.contains() before 18-selector closest().
    const xtermRows = H.makeEl("DIV");
    const xtermRow = H.makeEl("DIV");
    wdScreen.appendChild(xtermRows);
    xtermRows.appendChild(xtermRow);
    const addedSpan = H.makeEl("SPAN");
    addedSpan.appendChild(H.makeEl("SPAN"));
    xtermRow.closestCalls = 0;
    observerCb([{ target: xtermRow, addedNodes: [addedSpan] }]);
    assert.equal(addedSpan.qsaCount, 0, label + ": xterm mutation inside #wd-screen must not scan for select");
    assert.equal(xtermRow.closestCalls, 0, label + ": xterm mutation inside #wd-screen must short-circuit before multi-selector closest()");

    // 3c) Fallback closest() path still skips a detached/mock #wd-screen subtree.
    const altWdScreen = H.makeEl("DIV", "wd-screen");
    const altChild = H.makeEl("DIV");
    altWdScreen.appendChild(altChild);
    const addedAlt = H.makeEl("DIV");
    addedAlt.appendChild(H.makeEl("SPAN"));
    observerCb([{ target: altChild, addedNodes: [addedAlt] }]);
    assert.equal(addedAlt.qsaCount, 0, label + ": #wd-screen ancestor fallback must skip querySelectorAll('select')");

    // 3d) Control: ordinary container outside skip list still scans added subtrees for <select>.
    const formContainer = H.makeEl("DIV", "settings-form");
    const addedFormWrap = H.makeEl("DIV");
    addedFormWrap.appendChild(H.makeEl("SPAN"));
    observerCb([{ target: formContainer, addedNodes: [addedFormWrap] }]);
    assert.equal(addedFormWrap.qsaCount, 1, label + ": non-whitelisted form mutation must still scan for select");
  }

  // ─── 4. 05a-calico-search.js: pointerover via data-ss-idx, keyboard/mouse mix & ARIA ───
  {
    const H = createAppHarness(label, appSrc);
    const searchSrc = fs.readFileSync(path.join(rootDir, "web/js/05a-calico-search.js"), "utf8");
    assert.ok(!searchSrc.includes('addEventListener("mousemove"'), label + ": 05a-calico-search.js must not use mousemove");
    assert.ok(searchSrc.includes('addEventListener("pointerover"'), label + ": 05a-calico-search.js must use pointerover");

    const listEl = H.getEl("#super-search-list");
    const inputEl = H.getEl("#super-search-input");
    let parsedItems = [];
    listEl._qsaFn = (sel) => (sel === ".ss-item" ? parsedItems : []);

    H.T.sup.topics = [
      { root_id: "e1", latest_id: "e2", topic: "Alpha Topic", title: "Alpha Topic", total_count: 3, latest_at: "2026-12-15T01:00:00Z" },
    ];
    H.T.openSuperSearchWithQueryFn("alpha", {
      total: 3,
      has_more: false,
      results: [
        { id: "e10", role: "assistant", snippet: "alpha hit one", at: "2026-12-15T02:00:00Z" },
        { id: "e11", role: "user", snippet: "alpha hit two", at: "2026-12-15T02:05:00Z" },
        { id: "e12", role: "assistant", snippet: "alpha hit three", at: "2026-12-15T02:10:00Z" },
      ],
    });

    // Parse rendered .ss-item buttons and verify sequential data-ss-idx attributes.
    const matches = [...listEl.innerHTML.matchAll(/<button\b([^>]*class="ss-item"[^>]*)>/g)];
    assert.equal(matches.length, 4, label + ": expected 1 topic + 3 hit .ss-item rows, got " + matches.length);
    parsedItems = matches.map((m, i) => {
      const attrs = m[1];
      const idM = attrs.match(/\bid="([^"]+)"/);
      const idxM = attrs.match(/\bdata-ss-idx="([^"]+)"/);
      assert.equal(idM?.[1], "ss-opt-" + i, label + ": item " + i + " id must match ss-opt-" + i);
      assert.equal(idxM?.[1], String(i), label + ": item " + i + " must carry data-ss-idx=" + i);
      const btn = H.makeEl("BUTTON", idM[1]);
      btn.classList.add("ss-item");
      btn.dataset.ssIdx = idxM[1];
      btn.setAttribute("data-ss-idx", idxM[1]);
      const childSpan = H.makeEl("SPAN");
      btn.appendChild(childSpan);
      return btn;
    });
    // Sync initial active state onto parsed nodes.
    listEl.qsaCount = 0;

    // 4a) pointerover on nested child inside item 2 updates searchIdx via data-ss-idx without index lookup scan.
    listEl.dispatch("pointerover", { pointerType: "mouse", clientX: 120, clientY: 180, target: parsedItems[2].children[0] });
    assert.equal(H.T.getSearchIdx(), 2, label + ": pointerover moves searchIdx to data-ss-idx=2");
    assert.equal(parsedItems[2].classList.contains("active"), true, label + ": item 2 gets .active");
    assert.equal(parsedItems[2].getAttribute("aria-selected"), "true", label + ": item 2 gets aria-selected=true");
    assert.equal(inputEl.getAttribute("aria-activedescendant"), "ss-opt-2", label + ": combobox aria-activedescendant tracks ss-opt-2");
    assert.equal(listEl.qsaCount, 1, label + ": pointerover avoids pre-sync $$('.ss-item') indexOf scan (only syncSearchActive queries)");

    // 4b) Re-entering another child of the same active item does zero DOM work.
    listEl.qsaCount = 0;
    listEl.dispatch("pointerover", { pointerType: "mouse", clientX: 125, clientY: 182, target: parsedItems[2] });
    assert.equal(listEl.qsaCount, 0, label + ": pointerover within already-active item triggers 0 queries");

    // 4c) Touch pointerover is ignored so scrolling/tapping does not flash hover state.
    listEl.dispatch("pointerover", { pointerType: "touch", clientX: 100, clientY: 100, target: parsedItems[0] });
    assert.equal(H.T.getSearchIdx(), 2, label + ": touch pointerover must not hijack searchIdx");

    // 4d) Keyboard ArrowDown + stationary mouse scrollIntoView synthetic pointerover does not hijack selection.
    H.setNow(20000);
    inputEl.dispatch("keydown", { key: "ArrowDown" });
    assert.equal(H.T.getSearchIdx(), 3, label + ": ArrowDown advances searchIdx to 3");
    assert.equal(inputEl.getAttribute("aria-activedescendant"), "ss-opt-3", label + ": aria-activedescendant advances to ss-opt-3");

    H.setNow(20040);
    listEl.dispatch("pointerover", { pointerType: "mouse", clientX: 125, clientY: 182, target: parsedItems[1] });
    assert.equal(H.T.getSearchIdx(), 3, label + ": stationary pointerover right after keyboard nav must not hijack active row");

    // 4e) Real pointer movement to new coordinates immediately re-engages hover highlight.
    H.setNow(20050);
    listEl.dispatch("pointerover", { pointerType: "mouse", clientX: 128, clientY: 140, target: parsedItems[1] });
    assert.equal(H.T.getSearchIdx(), 1, label + ": genuine mouse move updates searchIdx to 1");
    assert.equal(parsedItems[1].getAttribute("aria-selected"), "true", label + ": item 1 aria-selected=true");
    assert.equal(inputEl.getAttribute("aria-activedescendant"), "ss-opt-1", label + ": aria-activedescendant updates to ss-opt-1");
  }

  // ─── 5. 20-input-menus-boot.js: syncVHConsumers syncs --vh on #hub-switch-pop ───
  {
    const H = createAppHarness(label, appSrc, { narrowMode: true });
    const hubPop = H.getEl("#hub-switch-pop");
    const sidePluginsPop = H.getEl("#side-plugins-pop");

    H.T.setVH();
    assert.equal(hubPop.style.getPropertyValue("--vh"), "844px", label + ": initial narrow viewport sync sets #hub-switch-pop --vh=844px");
    assert.equal(hubPop.style.getPropertyValue("--vh"), sidePluginsPop.style.getPropertyValue("--vh"),
      label + ": #hub-switch-pop --vh matches sibling #side-plugins-pop");

    // Narrow soft keyboard opens -> visualViewport shrinks to 500px (flushes after 140ms settle).
    H.vv.height = 500;
    H.vv.emit("resize");
    H.advanceTimers(200);
    assert.equal(hubPop.style.getPropertyValue("--vh"), "500px", label + ": soft keyboard open syncs #hub-switch-pop --vh=500px");

    // Narrow soft keyboard closes -> visualViewport restores to 844px (after KB FLIP settle).
    H.vv.height = 844;
    H.vv.emit("resize");
    H.advanceTimers(400);
    assert.equal(hubPop.style.getPropertyValue("--vh"), "844px", label + ": soft keyboard close restores #hub-switch-pop --vh=844px");

    // Direct syncVHConsumers call also propagates arbitrary height.
    H.T.syncVHConsumers("612px");
    assert.equal(hubPop.style.getPropertyValue("--vh"), "612px", label + ": direct syncVHConsumers updates #hub-switch-pop --vh");
  }
}

(async () => {
  await testMessageActionsRAFAndReadWrite();
  runBundleChecks("web/app.js", webAppSrc);
  console.log("FRONTEND_PERF_VIEWPORT_REGRESSIONS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, "..")
	if err != nil {
		t.Fatalf("frontend perf & viewport regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "FRONTEND_PERF_VIEWPORT_REGRESSIONS_OK") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
