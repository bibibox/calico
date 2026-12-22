package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTopicDrawerJumpJitterZeroRegression verifies the five root-cause fixes
// that eliminate visual jump/jitter when clicking a main-timeline topic label
// to jump into the right-side thread drawer:
//  1. CSS: .td-body disables native overflow-anchor interference; #td-list.is-focus-layout
//     exempts focused/bounded drawer renders from content-visibility:auto placeholder
//     collapse/explosion; .td-older keeps uniform block-size across action/loading states.
//  2. Cold-slice frame-0 viewport coverage: opening a long paged topic mounts a symmetric
//     window around focusIdx and synchronously pads short rows before paint so target
//     relTop stays rock-solid (<=1px drift) through every post-glide backfill chunk.
//  3. Stale onFilesChange rAF guard: switching topics while drawer is hidden/reopening
//     (with or without draft attachments) never schedules an unguarded scroll-to-bottom rAF.
//  4. Already-open same-topic same-page reuse: clicking another message already covered
//     by the active page jumps atomically without redundant /api/super/topics/view fetch
//     or scrollTop=0 bounce, while edge targets still re-center via fetch.
//  5. deferFocus height-change re-alignment + normal bottom-tail open & close cleanup.
func TestTopicDrawerJumpJitterZeroRegression(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ── 1. CSS contract checks ──
for (const [label, css] of [["web/app.css", cssSrc]]) {
  assert.ok(
    css.includes(".td-body {\n  flex: 1; min-height: 0; overflow-y: auto; overflow-x: hidden;\n  overscroll-behavior-y: contain; overflow-anchor: none;"),
    label + ": .td-body disables native overflow-anchor",
  );
  assert.ok(
    css.includes("#td-list.is-focus-layout > .td-node {\n    content-visibility: visible;\n    contain-intrinsic-size: none;\n  }"),
    label + ": desktop #td-list.is-focus-layout exempts nodes from content-visibility:auto",
  );
  assert.ok(
    css.includes("#td-list.is-focus-layout > .td-node {\n      content-visibility: visible;\n      contain-intrinsic-size: none;\n    }"),
    label + ": mobile #td-list.is-focus-layout exempts nodes from content-visibility:auto",
  );
  assert.ok(
    css.includes(".td-page-status.td-older > span:first-child {\n  display: inline-flex;\n  align-items: center;\n  min-block-size: 28px;"),
    label + ": .td-older loading text matches .td-page-retry height",
  );
}

// ── 2. Runtime VM simulation ──
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function createEnv(opts = {}) {
  const desktop = opts.desktop !== false;
  let fakeNow = Date.parse("2026-12-18T02:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const pendingTopicFetches = new Map();
  const topicFetchUrls = [];
  const scrollTopWrites = [];
  const pulseCounts = new Map();
  let rowStep = opts.rowStep || 120;
  let rowHeight = opts.rowHeight || 96;
  let olderActionHeight = opts.olderActionHeight || 44;
  let olderLoadingHeight = opts.olderLoadingHeight || 44;
  const clientH = opts.clientHeight || 860;

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => {
        for (const c of cs) {
          if (!c) continue;
          set.add(c);
          sync();
          if (c === "is-focused" && el.classList.contains("td-node")) {
            const k = el.dataset?.tdId || el.dataset?.entryId || "";
            if (k) pulseCounts.set(k, (pulseCounts.get(k) || 0) + 1);
          }
        }
      },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        sync();
        return on;
      },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur) cur._textOnly = (cur._textOnly || "") + decodeAttr(m[2]);
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "RECT";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        node.setAttribute(k, v);
        if (k === "disabled") node.disabled = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim().replace(/^:scope\s*>\s*/, "");
      if (!part || part.includes(":hover")) continue;
      const segs = part.split(/\s+/);
      const last = segs[segs.length - 1];
      if (!matchesAtom(node, last)) continue;
      if (segs.length === 1) return true;
      let cur = node.parentElement;
      let ok = true;
      for (let i = segs.length - 2; i >= 0; i--) {
        while (cur && !matchesAtom(cur, segs[i])) cur = cur.parentElement;
        if (!cur) { ok = false; break; }
        cur = cur.parentElement;
      }
      if (ok) return true;
    }
    return false;
  }
  function matchesAtom(node, atom) {
    let rest = atom;
    const tagMatch = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tagMatch) {
      if (node.tagName !== tagMatch[1].toUpperCase()) return false;
      rest = rest.slice(tagMatch[0].length);
    }
    const idMatch = rest.match(/#([a-zA-Z0-9_-]+)/);
    if (idMatch) {
      if (node.id !== idMatch[1]) return false;
      rest = rest.replace(idMatch[0], "");
    }
    const attrRe = /\[([a-zA-Z0-9_-]+)(?:="([^"]*)")?\]/g;
    let am;
    while ((am = attrRe.exec(rest))) {
      const val = node.getAttribute(am[1]);
      if (am[2] !== undefined) {
        if (val !== am[2]) return false;
      } else if (val === null) return false;
    }
    rest = rest.replace(attrRe, "");
    const clsRe = /\.([a-zA-Z0-9_-]+)/g;
    let cm;
    while ((cm = clsRe.exec(rest))) {
      if (!node.classList.contains(cm[1])) return false;
    }
    return true;
  }
  function queryAll(root, sel) {
    const out = [];
    const walk = (n) => {
      for (const ch of n.children || []) {
        if (matchesSimple(ch, sel)) out.push(ch);
        walk(ch);
      }
    };
    walk(root);
    return out;
  }
  function tdMetrics(listEl) {
    let y = 16;
    const offsets = new Map();
    for (const ch of listEl.children || []) {
      const isOlder = ch.classList.contains("td-older");
      const h = isOlder
        ? (ch.classList.contains("is-loading") ? olderLoadingHeight : olderActionHeight)
        : rowHeight;
      const step = isOlder ? h : rowStep;
      offsets.set(ch, { top: y, height: h });
      y += step;
    }
    return { offsets, totalHeight: Math.max(0, y + 24) };
  }

  let tdDrawer, tdBody, tdList;
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const styleProps = new Map();
    const el = {
      id, tagName: tag, nodeType: 1, hidden: false, inert: false, disabled: false,
      _className: "", _textOnly: "", value: "", dataset: {},
      children: [], parentElement: null, parentNode: null,
      _scrollTop: 0, clientHeight: 600, clientWidth: 460, offsetWidth: 460, offsetHeight: 40,
      scrollWidth: 460,
      style: {
        transform: "", opacity: "", width: "", height: "", willChange: "", transformOrigin: "",
        setProperty(k, v) { styleProps.set(k, String(v)); },
        removeProperty(k) { styleProps.delete(k); },
        getPropertyValue(k) { return styleProps.get(k) || ""; },
      },
      get isConnected() {
        let cur = el;
        while (cur) { if (cur === rootBody) return true; cur = cur.parentElement; }
        return false;
      },
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (!el.children.length) return el._textOnly || "";
        return el.children.map((c) => c.textContent).join("");
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el._rawHtml || ""; },
      set innerHTML(v) { el._rawHtml = String(v || ""); parseHtmlInto(el, el._rawHtml); },
      get scrollHeight() {
        if (el === tdBody && tdList) {
          if (tdDrawer?.hidden) return 0;
          return Math.max(el.clientHeight, tdMetrics(tdList).totalHeight);
        }
        return 1200;
      },
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const prev = el._scrollTop;
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
        if (el === tdBody) {
          scrollTopWrites.push({
            t: fakeNow, req: Number(v) || 0, prev, after: el._scrollTop,
            sh: el.scrollHeight, ch: el.clientHeight, nodes: tdList ? tdList.children.length : 0,
          });
        }
      },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") el.id = sv;
        else if (k === "class") el.classList._setFromString(sv);
        else if (k === "hidden") el.hidden = true;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); if (k === "hidden") el.hidden = false; },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) {
        if (!listeners.has(t)) listeners.set(t, []);
        listeners.get(t).push(fn);
      },
      removeEventListener(t, fn) {
        const arr = listeners.get(t);
        if (!arr) return;
        const i = arr.indexOf(fn);
        if (i >= 0) arr.splice(i, 1);
      },
      dispatch(type, extra = {}) {
        const ev = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra };
        for (const fn of [...(listeners.get(type) || [])]) fn(ev);
      },
      appendChild(c) {
        if (c.nodeType === 11) {
          for (const k of [...c.children]) el.appendChild(k);
          c.children = [];
          return c;
        }
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el; c.parentNode = el;
        el.children.push(c);
        return c;
      },
      removeChild(c) {
        const i = el.children.indexOf(c);
        if (i >= 0) el.children.splice(i, 1);
        c.parentElement = null; c.parentNode = null;
        return c;
      },
      insertBefore(c, ref) {
        if (c.nodeType === 11) {
          for (const k of [...c.children]) el.insertBefore(k, ref);
          c.children = [];
          return c;
        }
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el; c.parentNode = el;
        const i = ref ? el.children.indexOf(ref) : -1;
        if (i >= 0) el.children.splice(i, 0, c);
        else el.children.push(c);
        return c;
      },
      replaceChild(fresh, old) {
        const i = el.children.indexOf(old);
        if (i >= 0) {
          if (fresh.parentElement) fresh.parentElement.removeChild(fresh);
          old.parentElement = null; old.parentNode = null;
          fresh.parentElement = el; fresh.parentNode = el;
          el.children[i] = fresh;
        }
        return old;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      querySelector(sel) { return queryAll(el, sel)[0] || null; },
      querySelectorAll(sel) { return queryAll(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      matches(sel) { return matchesSimple(el, sel); },
      getBoundingClientRect() {
        if (el === tdBody) {
          const ch = tdDrawer?.hidden ? 0 : el.clientHeight;
          return { top: 80, left: 960, right: 1440, bottom: 80 + ch, width: 480, height: ch };
        }
        if (el.parentElement === tdList && tdBody) {
          const m = tdMetrics(tdList);
          const info = m.offsets.get(el) || { top: 0, height: rowHeight };
          const top = 80 + info.top - tdBody.scrollTop;
          return { top, left: 970, right: 1420, bottom: top + info.height, width: 450, height: info.height };
        }
        return { top: 100, left: 0, right: 400, bottom: 140, width: 400, height: 40 };
      },
      scrollTo(arg) {
        if (typeof arg === "object" && typeof arg.top === "number") el.scrollTop = arg.top;
      },
      focus() {}, blur() {}, click() {}, select() {}, setSelectionRange() {}, scrollIntoView() {},
    };
    el.classList = makeClassList(el);
    return el;
  }

  const rootBody = makeEl("body", "BODY");
  const byId = new Map();
  const reg = (id, tag = "DIV", parent = rootBody) => {
    const el = makeEl(id, tag);
    if (id) byId.set("#" + id, el);
    if (parent) parent.appendChild(el);
    return el;
  };
  const appEl = reg("app");
  const vCalico = reg("v-calico", "SECTION", appEl);
  const viewer = reg("super-viewer", "DIV", vCalico);
  viewer.classList.add("viewer");
  const superThread = reg("super-thread", "DIV", viewer);
  reg("super-working", "DIV", viewer);
  reg("super-composer", "FORM", vCalico);
  reg("super-input", "TEXTAREA", vCalico);
  tdDrawer = reg("thread-drawer", "ASIDE", appEl);
  tdDrawer.hidden = true;
  tdDrawer.inert = true;
  reg("td-title", "H2", tdDrawer);
  reg("td-meta", "DIV", tdDrawer);
  reg("td-workers", "NAV", tdDrawer);
  tdBody = reg("td-body", "DIV", tdDrawer);
  Object.defineProperty(tdBody, "clientHeight", {
    configurable: true,
    get() { return tdDrawer.hidden ? 0 : clientH; },
  });
  tdList = reg("td-list", "DIV", tdBody);
  reg("td-working", "DIV", tdBody);
  const tdComposer = reg("td-composer", "FORM", tdDrawer);
  const tdFiles = reg("", "DIV", tdComposer);
  tdFiles.classList.add("files", "td-files");
  tdFiles.hidden = true;
  reg("td-input", "TEXTAREA", tdComposer);
  reg("td-send", "BUTTON", tdComposer);
  reg("td-target-text", "SPAN", tdComposer);
  reg("td-target-reset", "BUTTON", tdComposer);
  reg("td-hint", "SPAN", tdComposer);
  reg("td-locate-root", "BUTTON", tdDrawer);
  reg("td-widen", "BUTTON", tdDrawer);
  reg("td-close", "BUTTON", tdDrawer);
  reg("thread-scrim", "DIV", appEl);

  const getEl = (sel) => {
    if (byId.has(sel)) return byId.get(sel);
    if (sel.startsWith("#")) {
      const m = sel.match(/^#([a-zA-Z0-9_-]+)$/);
      if (m) return reg(m[1]);
    }
    return rootBody.querySelector(sel);
  };
  const fakeDoc = {
    body: rootBody,
    documentElement: makeEl("html", "HTML"),
    hidden: false,
    activeElement: null,
    head: makeEl("head", "HEAD"),
    querySelector: (s) => getEl(s),
    querySelectorAll: (s) => rootBody.querySelectorAll(s),
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => {
      const el = makeEl("", String(tag || "DIV").toUpperCase());
      if (el.tagName === "TEMPLATE") {
        el.content = { get children() { return el.children; } };
      }
      return el;
    },
    createDocumentFragment: () => ({ nodeType: 11, children: [], appendChild(c) { this.children.push(c); return c; } }),
    addEventListener: (t, fn) => {
      if (!docListeners.has(t)) docListeners.set(t, []);
      docListeners.get(t).push(fn);
    },
    removeEventListener: () => {},
    hasFocus: () => true,
  };
  const ctx = vm.createContext({
    console, Math, Date, JSON, Object, Array, Map, Set, WeakMap, WeakSet, Promise, RegExp, Error, Number, String, Boolean, URL, URLSearchParams,
    encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    CSS: { escape: (s) => String(s), supports: () => false },
    performance: { now: () => fakeNow },
    document: fakeDoc,
    navigator: { platform: "MacIntel", userAgent: "Chrome/130", maxTouchPoints: desktop ? 0 : 5 },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", search: "", pathname: "/" },
    history: { replaceState() {}, pushState() {}, state: null },
    innerWidth: desktop ? 1440 : 390,
    innerHeight: desktop ? 900 : 844,
    matchMedia: (q) => ({
      matches: q.includes("min-width: 1281px") ? desktop
        : q.includes("hover: hover") ? desktop
        : q.includes("pointer: fine") ? desktop
        : q.includes("prefers-reduced-motion: reduce") ? !!opts.reducedMotion
        : false,
      addEventListener() {}, removeEventListener() {},
    }),
    localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
    sessionStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    getComputedStyle: () => ({ getPropertyValue: () => "", paddingLeft: "0px", paddingRight: "0px" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { close() {} addEventListener() {} },
    fetch: (url) => {
      const u = String(url);
      if (u.startsWith("/api/super/topics/view")) {
        topicFetchUrls.push(u);
        const entryM = u.match(/[?&]entry=([^&]+)/);
        const key = entryM ? decodeURIComponent(entryM[1]) : u;
        const d = deferred();
        pendingTopicFetches.set(key, d);
        return d.promise.then((body) => ({
          ok: true, status: 200,
          headers: { get: () => "application/json" },
          json: async () => body,
          text: async () => JSON.stringify(body),
        }));
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" });
    },
  });
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;

  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(cacheSrc, ctx);
  const exposeMarker = "syncThreadComposerHint();";
  assert.ok(appSrc.includes(exposeMarker), "app.js hook marker present");
  const patchedApp = appSrc.replace(
    exposeMarker,
    exposeMarker + "\nglobalThis.__T = { applyLiveSuper, openThreadDrawer, closeThreadDrawer, focusNodeInDrawer, tdComposer, getActiveThread: () => activeThreadRoot, getTdOpenFocus: () => activeTdOpenFocus(), getTdColdSlice: () => tdColdSlice };",
  );
  vm.runInContext(patchedApp, ctx);

  function flushRAF(max = 20, stepMs = 16) {
    for (let i = 0; i < max && rafQueue.length; i++) {
      fakeNow += stepMs;
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const r of batch) r.fn(fakeNow);
    }
  }
  function advanceTimers(ms) {
    const target = fakeNow + ms;
    let guard = 0;
    while (guard++ < 100) {
      let nextId = null, nextAt = Infinity;
      for (const [id, rec] of timers.entries()) {
        if (rec.at <= target && rec.at < nextAt) { nextAt = rec.at; nextId = id; }
      }
      if (nextId === null) break;
      const rec = timers.get(nextId);
      timers.delete(nextId);
      fakeNow = rec.at;
      rec.fn();
    }
    fakeNow = target;
  }
  async function flushMicrotasks(n = 10) {
    for (let i = 0; i < n; i++) await Promise.resolve();
  }
  function relTopOf(msgId) {
    const node = tdList.querySelector('.td-node[data-td-id="' + msgId + '"]');
    assert.ok(node, "expected node in #td-list: " + msgId);
    return node.getBoundingClientRect().top - tdBody.getBoundingClientRect().top;
  }
  function idealRelTop() {
    return Math.max(16, (tdBody.clientHeight - rowHeight) / 2);
  }
  return {
    T: ctx.__T, tdDrawer, tdBody, tdList, pendingTopicFetches, topicFetchUrls,
    scrollTopWrites, pulseCounts,
    setOlderLoadingHeight: (h) => { olderLoadingHeight = h; },
    flushRAF, advanceTimers, flushMicrotasks, relTopOf, idealRelTop,
  };
}

function mkChain(prefix, topic, count) {
  const entries = [];
  for (let i = 1; i <= count; i++) {
    const id = prefix + i;
    const prev = i > 1 ? entries[i - 2] : null;
    entries.push({
      id,
      role: i % 2 === 1 ? "user" : "calico",
      topic,
      text: topic + " #" + i,
      ...(prev ? { re: { entry: prev.id, who: prev.role === "user" ? "你" : "Calico", text: prev.text } } : {}),
      at: new Date(Date.parse("2026-12-18T00:00:00.000Z") + i * 60000).toISOString(),
    });
  }
  return entries;
}

function mkTopic(topic, entries, extra = {}) {
  const ids = entries.map((e) => e.id);
  const parents = {};
  for (let i = 1; i < entries.length; i++) {
    if (entries[i].re?.entry) parents[entries[i].id] = entries[i].re.entry;
  }
  const latest = entries[entries.length - 1];
  return {
    root_id: ids[0],
    latest_id: latest.id,
    latest_role: latest.role,
    latest_at: latest.at,
    title: topic,
    full_title: topic,
    topic,
    total_count: ids.length,
    reply_count: Math.max(0, ids.length - 1),
    entry_ids: ids,
    parent_ids: parents,
    ...extra,
  };
}

(async () => {
  // ── Case 1: Long 120-msg topic with short 64px rows on 860px viewport: Frame-0 padPass + 0px backfill drift ──
  for (const mode of [{ name: "desktop", desktop: true }, { name: "mobile", desktop: false }]) {
    const E = createEnv({ desktop: mode.desktop, rowStep: 68, rowHeight: 64, clientHeight: 860 });
    const full120 = mkChain("e", "long-audit-120", 120);
    const page60 = full120.slice(59, 119); // e60..e119, target e90 at index 30
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: full120.slice(60),
      topics: [mkTopic("long-audit-120", full120, { total_count: 120 })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("e1", "e90", "e90");
    assert.equal(E.pendingTopicFetches.has("e90"), true, mode.name + ": 120-msg topic triggers centered page fetch");
    E.pendingTopicFetches.get("e90").resolve({
      topic: mkTopic("long-audit-120", page60, { root_id: "e1", latest_id: "e120", total_count: 120 }),
      entries: page60,
      has_older: true,
      has_newer: true,
    });
    await E.flushMicrotasks();

    // Frame 0 (BEFORE any rAF or backfill timer!):
    // - #td-list.is-focus-layout must already be enabled
    // - padPass must have expanded short rows enough so e90 is already dead-centered on frame 0 (NOT clamped at scrollTop=0!)
    assert.equal(E.tdList.classList.contains("is-focus-layout"), true, mode.name + ": frame 0 sets #td-list.is-focus-layout");
    const ideal = E.idealRelTop();
    const frame0Top = E.relTopOf("e90");
    assert.ok(Math.abs(frame0Top - ideal) <= 1, mode.name + ": frame 0 already centered (" + frame0Top + " vs " + ideal + ")");
    assert.ok(E.tdBody.scrollTop > 0, mode.name + ": frame 0 not clamped to scrollTop=0");

    // Step through glide + EVERY backfill chunk and assert target relTop NEVER drifts > 1px!
    const samples = [frame0Top];
    for (let step = 0; step < 30; step++) {
      E.flushRAF(4, 16);
      E.advanceTimers(48);
      if (!E.tdDrawer.hidden && E.tdList.querySelector('.td-node[data-td-id="e90"]')) {
        samples.push(E.relTopOf("e90"));
      }
    }
    const minTop = Math.min(...samples);
    const maxTop = Math.max(...samples);
    assert.equal(E.tdList.children.length, 60, mode.name + ": all 60 page rows mounted after backfill");
    assert.ok(maxTop - minTop <= 1, mode.name + ": zero drift across entire glide & backfill (min=" + minTop + ", max=" + maxTop + ")");
    assert.equal(E.pulseCounts.get("e90"), 1, mode.name + ": e90 pulsed exactly once");

    // ── Case 2 (chained on desktop): Already-open same-topic same-page jump reuses loaded page without fetch or scrollTop=0 bounce ──
    if (mode.desktop) {
      const fetchesBefore = E.topicFetchUrls.length;
      const rebuildsBefore = E.tdList._tdPatchStats.fullRebuilds;
      E.scrollTopWrites.length = 0;

      // e104 is index 44 of e60..e119 (44 before >= 5, 15 after >= 5) -> reuseLoadedPage!
      E.T.openThreadDrawer("e1", "e104", "e104");
      assert.equal(E.topicFetchUrls.length, fetchesBefore, "same-page jump makes 0 redundant /api/super/topics/view fetches");
      assert.equal(E.tdList._tdPatchStats.fullRebuilds, rebuildsBefore, "same-page jump reuses #td-list DOM without rebuild");
      assert.equal(E.scrollTopWrites.some((w) => w.req === 0), false, "same-page jump never bounces through scrollTop=0");
      assert.ok(Math.abs(E.relTopOf("e104") - ideal) <= 1, "same-page jump lands centered synchronously on frame 0");
      E.flushRAF(10);
      assert.ok(Math.abs(E.relTopOf("e104") - ideal) <= 1, "same-page jump stays centered after rAF");
      assert.equal(E.pulseCounts.get("e104"), 1, "e104 pulsed once");

      // Edge entry e61 (index 1 < 5 while has_older=true) MUST re-fetch a centered page!
      E.T.openThreadDrawer("e1", "e61", "e61");
      assert.equal(E.topicFetchUrls.length, fetchesBefore + 1, "edge entry with has_older=true triggers fresh centered fetch");
    }
  }

  // ── Case 3: Stale onFilesChange rAF on topic switch (empty files AND attached files) never slams focused topic to bottom ──
  for (const withFile of [false, true]) {
    const E = createEnv({ desktop: true, rowStep: 120, rowHeight: 96, clientHeight: 680 });
    const chainA = mkChain("a", "topic-alpha", 10);
    const chainB = mkChain("b", "topic-beta", 16);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: false,
      entries: [...chainA, ...chainB],
      topics: [mkTopic("topic-alpha", chainA), mkTopic("topic-beta", chainB)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Open Topic A -> attach optional file -> close Topic A (leaves tdDraftRoot="a1" and tdDrawer.hidden=true)
    E.T.openThreadDrawer("a1", "a5", "a5");
    E.flushRAF(30);
    E.advanceTimers(400);
    if (withFile && E.T.tdComposer) {
      E.T.tdComposer._files = [{ name: "note.txt", path: "/tmp/note.txt", done: Promise.resolve() }];
    }
    E.T.closeThreadDrawer({ dismissAll: true });
    E.flushRAF(30);
    E.advanceTimers(400);
    assert.equal(E.tdDrawer.hidden, true, "drawer hidden after closing Topic A");
    assert.equal(E.tdList.classList.contains("is-focus-layout"), false, "close clears is-focus-layout");

    // Open Topic B targeting middle message b8 -> flush rAFs (would trigger old onFilesChange slam-to-bottom!)
    E.scrollTopWrites.length = 0;
    E.T.openThreadDrawer("b1", "b8", "b8");
    const idealB = E.idealRelTop();
    assert.ok(Math.abs(E.relTopOf("b8") - idealB) <= 1, "withFile=" + withFile + ": b8 centered on frame 0");
    for (let i = 0; i < 15; i++) {
      E.flushRAF(3, 16);
      E.advanceTimers(50);
      assert.ok(Math.abs(E.relTopOf("b8") - idealB) <= 1, "withFile=" + withFile + ": b8 never slammed to bottom on frame " + i);
    }
    const maxScrollB = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    assert.ok(E.tdBody.scrollTop < maxScrollB - 100, "withFile=" + withFile + ": scrollTop remained centered, never at bottom");
    assert.equal(E.pulseCounts.get("b8"), 1, "withFile=" + withFile + ": b8 pulsed once");
  }

  // ── Case 4: deferFocus height change (e.g. .td-older switching to loading state) synchronously preserves 0px drift ──
  {
    const E = createEnv({ desktop: true, rowStep: 120, rowHeight: 96, clientHeight: 680, olderActionHeight: 44, olderLoadingHeight: 36 });
    const full = mkChain("m", "missing-root-topic", 24);
    const localTail = full.slice(10); // m11..m24
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: localTail,
      topics: [mkTopic("missing-root-topic", full, { missing_root: { id: "m1", who: "你", text: full[0].text } })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Open another topic first so drawer is already open (no glide)
    const other = mkChain("o", "other-topic", 6);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: [...other, ...localTail],
      topics: [
        mkTopic("other-topic", other),
        mkTopic("missing-root-topic", full, { missing_root: { id: "m1", who: "你", text: full[0].text } }),
      ],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();
    E.T.openThreadDrawer("o1", "o3", "o3");
    E.flushRAF(20);
    E.advanceTimers(350);

    // Switch directly to missing-root-topic targeting m18: ensureThreadRootLoaded flips tdLoadingRoot=true (height 44 -> 36) with deferFocus=true!
    E.T.openThreadDrawer("m1", "m18", "m18");
    const idealM = E.idealRelTop();
    // Synchronously right after openThreadDrawer (BEFORE rAF!), m18 must already be re-aligned with 0px shift!
    assert.ok(Math.abs(E.relTopOf("m18") - idealM) <= 1, "deferFocus height shrink re-aligned synchronously (" + E.relTopOf("m18") + " vs " + idealM + ")");
    E.flushRAF(10);
    assert.ok(Math.abs(E.relTopOf("m18") - idealM) <= 1, "m18 stays dead-centered after rAF");
  }

  // ── Case 5: Normal bottom-tail open without focusMsgId lands cleanly at bottom & branch jump enables is-focus-layout ──
  {
    const E = createEnv({ desktop: false, rowStep: 120, rowHeight: 96, clientHeight: 570 });
    const chain = mkChain("z", "tail-open-topic", 16);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: false,
      entries: chain,
      topics: [mkTopic("tail-open-topic", chain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("z1", "", "z1");
    assert.equal(E.tdList.classList.contains("is-focus-layout"), true, "bounded initial page enables is-focus-layout on mobile too");
    for (let i = 0; i < 12; i++) {
      E.flushRAF(4, 16);
      E.advanceTimers(60);
    }
    const distBottom = E.tdBody.scrollHeight - E.tdBody.scrollTop - E.tdBody.clientHeight;
    assert.equal(distBottom, 0, "tail open without focusMsgId lands cleanly at bottom (distBottom=0)");

    // Manually remove is-focus-layout to simulate deep multi-page list, then jump to z3 via focusNodeInDrawer
    E.tdList.classList.remove("is-focus-layout");
    E.T.focusNodeInDrawer("z3", { instant: true });
    assert.equal(E.tdList.classList.contains("is-focus-layout"), true, "focusNodeInDrawer enables is-focus-layout for non-tail branch jump");
    assert.ok(Math.abs(E.relTopOf("z3") - E.idealRelTop()) <= 1, "branch jump centers z3");
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeScript(t, script, appJSPath, appCSSPath)
}
