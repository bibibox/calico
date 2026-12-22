package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRichHydrateSkipAndIncrementalPatch(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const threadSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function createHarness() {
  let fakeNow = Date.parse("2026-12-06T12:00:00.000Z");
  let rafSeq = 1;
  let timerSeq = 1;
  let rafQueue = [];
  const timers = new Map();
  const docListeners = new Map();
  const roInstances = [];
  const byId = new Map();

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function matchesSimple(node, sel) {
    if (!node || node.nodeType !== 1 || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(":hover")) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part;
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      let firstChildReq = false;
      if (rest.includes(":first-child")) { firstChildReq = true; rest = rest.replace(/:first-child/g, ""); }
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      if (ok && firstChildReq) {
        const sibs = node.parentElement?.children || [];
        if (sibs[0] !== node) ok = false;
      }
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(node, pred) {
    for (const ch of node.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(node, pred, out = []) {
    for (const ch of node.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function makeTextNode(val) {
    const tn = {
      nodeType: 3,
      _val: String(val ?? ""),
      get nodeValue() { return tn._val; },
      set nodeValue(v) { tn._val = String(v ?? ""); },
      get textContent() { return tn._val; },
      set textContent(v) { tn._val = String(v ?? ""); },
      get length() { return tn._val.length; },
    };
    Object.defineProperty(tn, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
    Object.defineProperty(tn, "parentElement", { value: null, writable: true, configurable: true, enumerable: false });
    return tn;
  }
  function parseHtmlInto(parent, html) {
    for (const ch of [...(parent.childNodes || [])]) {
      ch.parentNode = null;
      ch.parentElement = null;
    }
    parent.childNodes = [];
    parent.children = [];
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur) cur.appendChild(makeTextNode(m[2]));
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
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
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const styleProps = new Map();
    let rawScrollTop = 0;
    let rawClientWidth = 600;
    let rawScrollWidth = 600;
    let rawOffsetWidth = 120;
    const el = {
      id,
      tagName: tag,
      nodeType: tag === "FRAGMENT" ? 11 : 1,
      childNodes: [],
      children: [],
      dataset: {},
      hidden: false,
      disabled: false,
      open: false,
      value: "",
      title: "",
      scrollLeft: 0,
      scrollHeight: 800,
      clientHeight: 600,
      offsetHeight: 120,
      isConnected: true,
      _className: "",
      _layoutReads: 0,
      _qsaCalls: 0,
      get scrollTop() { return rawScrollTop; },
      set scrollTop(v) {
        const maxST = Math.max(0, (el.scrollHeight || 0) - (el.clientHeight || 0));
        rawScrollTop = Math.max(0, Math.min(Number(v) || 0, maxST));
      },
      style: {
        setProperty(k, v) { styleProps.set(k, String(v)); },
        getPropertyValue(k) { return styleProps.get(k) || ""; },
        removeProperty(k) { styleProps.delete(k); },
      },
      _setDims({ clientWidth, scrollWidth, offsetWidth } = {}) {
        if (clientWidth !== undefined) rawClientWidth = clientWidth;
        if (scrollWidth !== undefined) rawScrollWidth = scrollWidth;
        if (offsetWidth !== undefined) rawOffsetWidth = offsetWidth;
      },
      get clientWidth() { el._layoutReads++; return rawClientWidth; },
      set clientWidth(v) { rawClientWidth = v; },
      get scrollWidth() { el._layoutReads++; return rawScrollWidth; },
      set scrollWidth(v) { rawScrollWidth = v; },
      get offsetWidth() { el._layoutReads++; return rawOffsetWidth; },
      set offsetWidth(v) { rawOffsetWidth = v; },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get firstChild() { return el.childNodes[0] || null; },
      get lastChild() { return el.childNodes[el.childNodes.length - 1] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextSibling() {
        const p = el.parentNode;
        if (!p) return null;
        const idx = p.childNodes.indexOf(el);
        return idx >= 0 ? (p.childNodes[idx + 1] || null) : null;
      },
      get nextElementSibling() {
        const p = el.parentElement || el.parentNode;
        if (!p || !p.children) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get innerHTML() { return el._innerHTML || ""; },
      set innerHTML(v) {
        el._innerHTML = String(v ?? "");
        if (el.tagName === "TEMPLATE") {
          parseHtmlInto(el.content, el._innerHTML);
          return;
        }
        parseHtmlInto(el, el._innerHTML);
      },
      get textContent() {
        return el.childNodes.map((c) => c.textContent || "").join("");
      },
      set textContent(v) {
        for (const ch of el.childNodes) { ch.parentNode = null; ch.parentElement = null; }
        el.childNodes = [];
        el.children = [];
        const s = String(v ?? "");
        if (s) el.appendChild(makeTextNode(s));
      },
      appendChild(child) {
        if (!child) return child;
        if (child.nodeType === 11) {
          for (const g of [...child.childNodes]) el.appendChild(g);
          child.childNodes = [];
          child.children = [];
          return child;
        }
        if (child.parentNode) child.parentNode.removeChild(child);
        child.parentNode = el;
        child.parentElement = el.nodeType === 1 ? el : null;
        el.childNodes.push(child);
        if (child.nodeType === 1) el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!ref) return el.appendChild(child);
        if (child.nodeType === 11) {
          for (const g of [...child.childNodes]) el.insertBefore(g, ref);
          child.childNodes = [];
          child.children = [];
          return child;
        }
        if (child.parentNode) child.parentNode.removeChild(child);
        child.parentNode = el;
        child.parentElement = el.nodeType === 1 ? el : null;
        const ni = el.childNodes.indexOf(ref);
        if (ni >= 0) el.childNodes.splice(ni, 0, child);
        else el.childNodes.push(child);
        if (child.nodeType === 1) {
          const ei = el.children.indexOf(ref);
          if (ei >= 0) el.children.splice(ei, 0, child);
          else el.children.push(child);
        }
        return child;
      },
      removeChild(child) {
        const ni = el.childNodes.indexOf(child);
        if (ni >= 0) el.childNodes.splice(ni, 1);
        const ei = el.children.indexOf(child);
        if (ei >= 0) el.children.splice(ei, 1);
        child.parentNode = null;
        child.parentElement = null;
        return child;
      },
      replaceChild(next, old) {
        if (next.parentNode) next.parentNode.removeChild(next);
        next.parentNode = el;
        next.parentElement = el.nodeType === 1 ? el : null;
        const ni = el.childNodes.indexOf(old);
        if (ni >= 0) el.childNodes[ni] = next;
        const ei = el.children.indexOf(old);
        if (ei >= 0 && next.nodeType === 1) el.children[ei] = next;
        old.parentNode = null;
        old.parentElement = null;
        return old;
      },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      replaceChildren(...ns) {
        for (const ch of [...el.childNodes]) el.removeChild(ch);
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      after() {},
      scrollTo(arg) {
        if (typeof arg === "object" && arg && typeof arg.top === "number") el.scrollTop = arg.top;
        else if (typeof arg === "number") el.scrollTop = arg;
      },
      contains(target) {
        let cur = target;
        while (cur) { if (cur === el) return true; cur = cur.parentNode; }
        return false;
      },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; if (sv) byId.set(sv, el); return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") el.title = sv;
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "title") return el.title || (attrs.has(k) ? attrs.get(k) : null);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        el._qsaCalls++;
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      dispatchEvent(ev) { const arr = listeners.get(ev.type) || []; for (const fn of [...arr]) fn(ev); },
      getBoundingClientRect() { return { top: 0, bottom: 100, left: 0, right: 600, width: 600, height: 100 }; },
      focus() {},
      blur() {},
    };
    Object.defineProperty(el, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
    Object.defineProperty(el, "parentElement", { value: null, writable: true, configurable: true, enumerable: false });
    el.classList = makeClassList(el);
    if (tag === "TEMPLATE") el.content = makeEl("", "FRAGMENT");
    if (id) byId.set(id, el);
    return el;
  }

  const htmlEl = makeEl("", "HTML");
  const body = makeEl("", "BODY");
  htmlEl.appendChild(body);
  const appEl = makeEl("app", "DIV");
  body.appendChild(appEl);

  function getEl(sel) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    if (!byId.has(id)) {
      const el = makeEl(id, "DIV");
      appEl.appendChild(el);
    }
    return byId.get(id);
  }

  // Ensure key structural containers exist with parent relationships.
  const vCalico = getEl("#v-calico");
  const superScroller = getEl("#super-scroller");
  superScroller.className = "viewer chatbg scroller";
  const superThread = getEl("#super-thread");
  superThread.classList.add("thread");
  superScroller.appendChild(superThread);
  vCalico.appendChild(superScroller);

  const tdDrawer = getEl("#thread-drawer");
  const tdBody = getEl("#td-body");
  tdBody.className = "viewer chatbg scroller";
  const tdList = getEl("#td-list");
  tdList.classList.add("thread");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;

  const ls = new Map();
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false,
    visibilityState: "visible",
    documentElement: htmlEl,
    body,
    title: "Calico",
    activeElement: null,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[")) return getEl(sel);
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createTextNode(txt) { return makeTextNode(txt); },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchDocEvent(type, ev) {
      for (const fn of [...(docListeners.get(type) || [])]) fn(ev);
    },
  };

  class SpyResizeObserver {
    constructor(cb) {
      this.cb = cb;
      this.observed = [];
      roInstances.push(this);
    }
    observe(target) { this.observed.push(target); }
    unobserve(target) { this.observed = this.observed.filter((t) => t !== target); }
    disconnect() { this.observed = []; }
    trigger(entries) { this.cb(entries); }
  }

  function FakeDate(...args) {
    if (!(this instanceof FakeDate)) return new Date(fakeNow).toString();
    if (args.length === 0) return new Date(fakeNow);
    return new Date(...args);
  }
  FakeDate.now = () => fakeNow;
  FakeDate.parse = Date.parse;
  FakeDate.UTC = Date.UTC;
  FakeDate.prototype = Date.prototype;

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: SpyResizeObserver,
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return timerSeq++; },
    clearInterval() {},
    fetch: async () => ({
      ok: true,
      status: 200,
      headers: { get: () => "application/json" },
      json: async () => ({ ok: true, agents: [], shells: [], machines: [] }),
      text: async () => '{"ok":true,"agents":[],"shells":[],"machines":[]}',
    }),
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = () => {};
  ctx.window.removeEventListener = () => {};
  ctx.window.dispatchEvent = () => {};

  const exportTail = "\n  globalThis.__T = {" +
    " hydrateTables, hydrateCodeBlocks, hydrateRichContent, hydrateRichNodes," +
    " syncTablesBatch, syncCodeBlocksBatch, isWrappedCodeBlock, isMobileWrappedTable," +
    " renderSuper, applySuperThreadDomPatch, patchSuperThread," +
    " renderThreadDrawer, syncThreadDrawer, openThreadDrawer, mountAppThreadIfRegistered," +
    " armThreadBottomPin, cancelThreadScrollPin, activeThreadScrollPins," +
    " setSup: (s) => { sup = normSup(s); }," +
    " setView: (v) => { view = v; }," +
    " getTablePendingSize: () => _tablePending.size," +
    " getCodePendingSize: () => _codePending.size," +
    " getTableRO: () => tableRO," +
    " getCodeRO: () => codeRO," +
    " setActiveThreadRoot: (r) => { activeThreadRoot = r; activeThreadAnchor = r; }," +
    " resetTdSig: () => { tdLastSig = ''; tdLastCount = 0; }" +
    " };\n})();";
  const patchedApp = appSrc.replace(/\}\)\(\);\s*$/, exportTail);

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });
  vm.runInContext(patchedApp, ctx, { filename: "app.js" });
  const patchedThread = threadSrc.replace(
    "  return __threadExport;\n};",
    "  Object.assign(globalThis.__T, { patchThreadDrawerList });\n  return __threadExport;\n};"
  );
  vm.runInContext(patchedThread, ctx, { filename: "app-thread.js" });
  ctx.__T.mountAppThreadIfRegistered();

  function flushRAF() {
    let ran = 0;
    while (rafQueue.length) {
      const batch = rafQueue.splice(0);
      for (const item of batch) {
        ran++;
        item.fn(fakeNow);
      }
    }
    return ran;
  }

  function makeTableCard({ cols = 4, clientWidth = 400, scrollWidth = 900, rows = 2 } = {}) {
    const card = makeEl("", "DIV");
    card.className = "md-table-card";
    card.setAttribute("data-table-card", "");
    card.setAttribute("data-cols", String(cols));
    const vp = makeEl("", "DIV");
    vp.className = "md-table-vp";
    vp.setAttribute("data-table-vp", "");
    const sc = makeEl("", "DIV");
    sc.className = "md-table";
    sc.setAttribute("aria-label", "table " + rows + "x" + cols);
    sc._setDims({ clientWidth, scrollWidth });
    const table = makeEl("", "TABLE");
    const thead = makeEl("", "THEAD");
    const htr = makeEl("", "TR");
    const firstTh = makeEl("", "TH");
    firstTh._setDims({ offsetWidth: 112 });
    htr.appendChild(firstTh);
    for (let c = 1; c < cols; c++) htr.appendChild(makeEl("", "TH"));
    thead.appendChild(htr);
    const tbody = makeEl("", "TBODY");
    for (let r = 0; r < rows; r++) {
      const tr = makeEl("", "TR");
      for (let c = 0; c < cols; c++) tr.appendChild(makeEl("", "TD"));
      tbody.appendChild(tr);
    }
    table.appendChild(thead);
    table.appendChild(tbody);
    sc.appendChild(table);
    vp.appendChild(sc);
    card.appendChild(vp);
    return { card, vp, sc, table, thead, tbody, firstTh };
  }

  function makeCodeBlock({ nowrap = true, clientWidth = 400, scrollWidth = 960, codeText = "const x = 1;" } = {}) {
    const block = makeEl("", "DIV");
    block.className = nowrap ? "md-code is-nowrap" : "md-code";
    block.setAttribute("data-code-block", "");
    const bodyEl = makeEl("", "DIV");
    bodyEl.className = "md-code-body";
    const pre = makeEl("", "PRE");
    pre._setDims({ clientWidth, scrollWidth });
    const code = makeEl("", "CODE");
    code.appendChild(makeTextNode(codeText));
    pre.appendChild(code);
    bodyEl.appendChild(pre);
    block.appendChild(bodyEl);
    return { block, pre, code };
  }

  return {
    ctx, T: ctx.__T, document, makeEl, makeTextNode, makeTableCard, makeCodeBlock,
    flushRAF, getRafCount: () => rafQueue.length,
    superThread, superScroller, tdList, tdBody, tdDrawer,
  };
}

// ─── 1. hydrateTables skips already-bound unchanged tables, re-syncs only new/changed/resized/mobile->desktop ───
{
  const H = createHarness();
  H.ctx.innerWidth = 1280;
  const host = H.makeEl("", "DIV");
  const t1 = H.makeTableCard({ cols: 4, clientWidth: 400, scrollWidth: 900, rows: 2 });
  const t2 = H.makeTableCard({ cols: 5, clientWidth: 400, scrollWidth: 380, rows: 2 });
  host.appendChild(t1.card);
  host.appendChild(t2.card);

  // First hydrate: both new tables enter toSync and get measured once.
  H.T.hydrateTables(host);
  assert.equal(H.getRafCount(), 1, "first hydrateTables schedules 1 rAF batch");
  H.flushRAF();
  assert.equal(t1.vp.classList.contains("is-scrollable"), true, "overflowed table marked is-scrollable");
  assert.equal(t1.vp.classList.contains("can-scroll-r"), true, "overflowed table marked can-scroll-r");
  assert.equal(t2.vp.classList.contains("is-scrollable"), false, "non-overflowed table not scrollable");
  const t1Reads1 = t1.sc._layoutReads;
  const t2Reads1 = t2.sc._layoutReads;
  const t1ThReads1 = t1.firstTh._layoutReads;
  assert.ok(t1Reads1 > 0 && t2Reads1 > 0, "first hydrate measures both newly bound tables");
  assert.equal(H.T.getTableRO().observed.length, 2, "tableRO observes both newly bound tables once");

  // Second hydrate (unchanged): ZERO rAF queued, ZERO layout reads!
  H.T.hydrateTables(host);
  assert.equal(H.getRafCount(), 0, "second hydrateTables on unchanged bound tables must not schedule rAF");
  assert.equal(H.T.getTablePendingSize(), 0, "second hydrateTables must not enqueue bound tables into _tablePending");
  assert.equal(t1.sc._layoutReads, t1Reads1, "already-bound table t1 must suffer 0 new layout reads");
  assert.equal(t2.sc._layoutReads, t2Reads1, "already-bound table t2 must suffer 0 new layout reads");
  assert.equal(t1.firstTh._layoutReads, t1ThReads1, "already-bound table t1 sticky header must suffer 0 offsetWidth reads");

  // Appending a 3rd table: ONLY t3 enters toSync; t1 & t2 remain untouched!
  const t3 = H.makeTableCard({ cols: 4, clientWidth: 400, scrollWidth: 820, rows: 2 });
  host.appendChild(t3.card);
  H.T.hydrateTables(host);
  assert.equal(H.getRafCount(), 1, "adding new table t3 schedules 1 rAF");
  H.flushRAF();
  assert.equal(t1.sc._layoutReads, t1Reads1, "historical table t1 untouched when t3 added");
  assert.equal(t2.sc._layoutReads, t2Reads1, "historical table t2 untouched when t3 added");
  assert.ok(t3.sc._layoutReads > 0, "new table t3 gets measured once");
  assert.equal(t3.vp.classList.contains("is-scrollable"), true, "new table t3 marked scrollable");

  // Content mutation on t1 (append a new row): ONLY t1 re-syncs!
  const t3Reads1 = t3.sc._layoutReads;
  t1.tbody.appendChild(H.makeEl("", "TR"));
  H.T.hydrateTables(host);
  assert.equal(H.getRafCount(), 1, "row mutation on t1 schedules re-sync");
  H.flushRAF();
  assert.ok(t1.sc._layoutReads > t1Reads1, "mutated table t1 gets re-measured");
  assert.equal(t2.sc._layoutReads, t2Reads1, "unchanged table t2 still skipped");
  assert.equal(t3.sc._layoutReads, t3Reads1, "unchanged table t3 still skipped");

  // Streaming _rawOuterHtml mutation on t2: ONLY t2 re-syncs!
  const t1Reads2 = t1.sc._layoutReads;
  t2.card._rawOuterHtml = "<div>updated</div>";
  t2.sc._setDims({ scrollWidth: 960 });
  H.T.hydrateTables(host);
  H.flushRAF();
  assert.ok(t2.sc._layoutReads > t2Reads1, "_rawOuterHtml mutation re-syncs t2");
  assert.equal(t2.vp.classList.contains("is-scrollable"), true, "t2 picks up new overflow after content change");
  assert.equal(t1.sc._layoutReads, t1Reads2, "t1 stays skipped");
  assert.equal(t3.sc._layoutReads, t3Reads1, "t3 stays skipped");

  // ResizeObserver still updates already-bound table on width change.
  const t3ReadsBeforeRO = t3.sc._layoutReads;
  t3.sc._setDims({ clientWidth: 900, scrollWidth: 820 });
  H.T.getTableRO().trigger([{ target: t3.sc, contentRect: { width: 900 } }]);
  H.flushRAF();
  assert.ok(t3.sc._layoutReads > t3ReadsBeforeRO, "tableRO width change re-syncs t3");
  assert.equal(t3.vp.classList.contains("is-scrollable"), false, "t3 clears is-scrollable after widening");

  // Mobile wrapped (<=760px, cols <= 3) -> Desktop (>760px) transition observes & syncs once, then skips.
  H.ctx.innerWidth = 390;
  const mobHost = H.makeEl("", "DIV");
  const tm = H.makeTableCard({ cols: 2, clientWidth: 360, scrollWidth: 700, rows: 2 });
  mobHost.appendChild(tm.card);
  H.T.hydrateTables(mobHost);
  assert.equal(H.getRafCount(), 0, "mobile-wrapped 2-col table does not schedule sync");
  assert.equal(tm.sc._layoutReads, 0, "mobile-wrapped table has 0 layout reads");

  H.ctx.innerWidth = 1280;
  H.T.hydrateTables(mobHost);
  assert.equal(H.getRafCount(), 1, "desktop transition schedules initial sync for previously mobile-wrapped table");
  H.flushRAF();
  const tmReadsDesktop = tm.sc._layoutReads;
  assert.ok(tmReadsDesktop > 0, "desktop transition measures table once");
  assert.equal(tm.vp.classList.contains("is-scrollable"), true, "desktop transition updates scroll state");

  H.T.hydrateTables(mobHost);
  assert.equal(H.getRafCount(), 0, "subsequent desktop hydrateTables skips already-synced table");
  assert.equal(tm.sc._layoutReads, tmReadsDesktop, "no extra reads on subsequent desktop hydrateTables");
}

// ─── 2. hydrateCodeBlocks skips already-bound .is-nowrap blocks while preserving soft-wrap cleanup & content updates ───
{
  const H = createHarness();
  const host = H.makeEl("", "DIV");
  const wrap = H.makeCodeBlock({ nowrap: false, clientWidth: 400, scrollWidth: 1200 });
  wrap.block.classList.add("is-scrollable", "can-scroll-l", "can-scroll-r");
  const nw1 = H.makeCodeBlock({ nowrap: true, clientWidth: 400, scrollWidth: 960, codeText: "const a = 1;" });
  host.appendChild(wrap.block);
  host.appendChild(nw1.block);

  // First hydrate: soft-wrap cleared without layout reads; nw1 bound & synced once.
  H.T.hydrateCodeBlocks(host);
  assert.equal(wrap.block.classList.contains("is-scrollable"), false, "soft-wrap stale is-scrollable cleared");
  assert.equal(wrap.block.classList.contains("can-scroll-l"), false, "soft-wrap stale can-scroll-l cleared");
  assert.equal(wrap.block.classList.contains("can-scroll-r"), false, "soft-wrap stale can-scroll-r cleared");
  assert.equal(wrap.pre._layoutReads, 0, "soft-wrap code block never triggers layout reads");
  assert.equal(H.getRafCount(), 1, "first hydrateCodeBlocks queues nw1");
  H.flushRAF();
  const nw1Reads1 = nw1.pre._layoutReads;
  assert.ok(nw1Reads1 > 0, "nw1 measured once on first bind");
  assert.equal(nw1.block.classList.contains("is-scrollable"), true, "nw1 marked is-scrollable");
  assert.equal(nw1.block.classList.contains("can-scroll-r"), true, "nw1 marked can-scroll-r");
  assert.equal(H.T.getCodeRO().observed.length, 1, "codeRO observes nw1");

  // Second hydrate (unchanged): soft-wrap cleanup STILL runs, nw1 NOT re-queued!
  wrap.block.classList.add("is-scrollable");
  H.T.hydrateCodeBlocks(host);
  assert.equal(wrap.block.classList.contains("is-scrollable"), false, "soft-wrap cleanup preserved on repeated calls");
  assert.equal(H.getRafCount(), 0, "second hydrateCodeBlocks does not re-queue already-bound nw1");
  assert.equal(H.T.getCodePendingSize(), 0, "second hydrateCodeBlocks leaves _codePending empty");
  assert.equal(nw1.pre._layoutReads, nw1Reads1, "already-bound nw1 has 0 new layout reads");

  // Adding nw2: ONLY nw2 synced; nw1 untouched!
  const nw2 = H.makeCodeBlock({ nowrap: true, clientWidth: 400, scrollWidth: 320, codeText: "short" });
  host.appendChild(nw2.block);
  H.T.hydrateCodeBlocks(host);
  assert.equal(H.getRafCount(), 1, "adding nw2 schedules 1 rAF");
  H.flushRAF();
  assert.equal(nw1.pre._layoutReads, nw1Reads1, "historical nw1 untouched when nw2 added");
  const nw2Reads1 = nw2.pre._layoutReads;
  assert.ok(nw2Reads1 > 0, "new nw2 measured once");
  assert.equal(nw2.block.classList.contains("is-scrollable"), false, "short nw2 not scrollable");

  // Content growth on nw1 (appending text to lastChild text node): ONLY nw1 re-syncs!
  nw1.code.lastChild.nodeValue += " + very_long_tail_token";
  H.T.hydrateCodeBlocks(host);
  assert.equal(H.getRafCount(), 1, "text growth on nw1 schedules re-sync");
  H.flushRAF();
  assert.ok(nw1.pre._layoutReads > nw1Reads1, "nw1 re-measured after content change");
  assert.equal(nw2.pre._layoutReads, nw2Reads1, "unchanged nw2 still skipped");

  // Toggle nw2 is-nowrap -> wrapped -> is-nowrap: wrapped clears, re-adding is-nowrap re-syncs.
  nw2.block.classList.remove("is-nowrap");
  nw2.block.classList.add("is-scrollable");
  H.T.hydrateCodeBlocks(host);
  assert.equal(nw2.block.classList.contains("is-scrollable"), false, "removing is-nowrap clears scroll state");
  assert.equal(H.getRafCount(), 0, "wrapped nw2 does not schedule sync");

  nw2.block.classList.add("is-nowrap");
  nw2.pre._setDims({ scrollWidth: 880 });
  H.T.hydrateCodeBlocks(host);
  assert.equal(H.getRafCount(), 1, "re-enabling is-nowrap schedules fresh sync");
  H.flushRAF();
  assert.ok(nw2.pre._layoutReads > nw2Reads1, "re-enabled is-nowrap nw2 re-measured");
  assert.equal(nw2.block.classList.contains("is-scrollable"), true, "re-enabled is-nowrap nw2 detects overflow");

  // ResizeObserver still re-syncs already-bound nw2 on width change.
  const nw2ReadsBeforeRO = nw2.pre._layoutReads;
  nw2.pre._setDims({ clientWidth: 960, scrollWidth: 880 });
  H.T.getCodeRO().trigger([{ target: nw2.pre, contentRect: { width: 960 } }]);
  H.flushRAF();
  assert.ok(nw2.pre._layoutReads > nw2ReadsBeforeRO, "codeRO width change re-syncs nw2");
  assert.equal(nw2.block.classList.contains("is-scrollable"), false, "nw2 clears is-scrollable after widening");
}

// ─── 3. <details class="md-fold"> toggle forces sync for previously hidden children ───
{
  const H = createHarness();
  const det = H.makeEl("", "DETAILS");
  det.className = "md-fold";
  det.open = false;
  const tbl = H.makeTableCard({ cols: 4, clientWidth: 0, scrollWidth: 0, rows: 2 });
  const cb = H.makeCodeBlock({ nowrap: true, clientWidth: 0, scrollWidth: 0 });
  det.appendChild(tbl.card);
  det.appendChild(cb.block);

  // Initial hydrate while closed (0px width): bound once, not scrollable.
  H.T.hydrateRichContent(det);
  H.flushRAF();
  const tblReadsClosed = tbl.sc._layoutReads;
  const cbReadsClosed = cb.pre._layoutReads;
  assert.equal(tbl.vp.classList.contains("is-scrollable"), false);
  assert.equal(cb.block.classList.contains("is-scrollable"), false);

  // User opens <details>: toggle event calls hydrateRichContent(det, { forceSync: true }).
  det.open = true;
  tbl.sc._setDims({ clientWidth: 400, scrollWidth: 900 });
  cb.pre._setDims({ clientWidth: 400, scrollWidth: 900 });
  H.document.dispatchDocEvent("toggle", { target: det });
  H.flushRAF();
  assert.ok(tbl.sc._layoutReads > tblReadsClosed, "opening md-fold re-syncs inner table");
  assert.ok(cb.pre._layoutReads > cbReadsClosed, "opening md-fold re-syncs inner nowrap code block");
  assert.equal(tbl.vp.classList.contains("is-scrollable"), true, "opened md-fold table marked scrollable");
  assert.equal(cb.block.classList.contains("is-scrollable"), true, "opened md-fold nowrap code block marked scrollable");
}

// ─── 4. Main chat stream (applySuperThreadDomPatch) incremental hydrate + reconcileThreadScrollPin ───
{
  const H = createHarness();
  H.T.setView("calico");
  const now = Date.parse("2026-12-06T12:00:00.000Z");
  const e1 = {
    id: "e1",
    role: "calico",
    text: "| A | B | C | D |\n|---|---|---|---|\n| 1 | 2 | 3 | 4 |",
    at: new Date(now - 60000).toISOString(),
  };
  const e2 = { id: "e2", role: "user", text: "收到", at: new Date(now - 30000).toISOString() };
  H.T.setSup({ router: { status: "idle", alive: true }, entries: [e1, e2], workers: [] });
  H.T.renderSuper();
  H.flushRAF();

  const row1 = H.superThread.children.find((c) => c._calicoKey === "e1");
  assert.ok(row1, "initial render creates row1 for e1");
  const t1Sc = row1.querySelector(".md-table");
  assert.ok(t1Sc, "row1 contains rendered .md-table");
  t1Sc._setDims({ clientWidth: 360, scrollWidth: 860 });
  const row1QsaAfterInit = row1._qsaCalls;
  const t1ReadsAfterInit = t1Sc._layoutReads;

  // Arm bottom pin on #super-thread to verify reconcileThreadScrollPin still runs on incremental patches.
  H.superScroller.scrollHeight = 1400;
  H.superScroller.clientHeight = 600;
  H.superScroller.scrollTop = 200;
  H.T.armThreadBottomPin(H.superThread, { ms: 5000 });

  // Append e3 -> incremental patch must NOT re-scan row1 or touch row1's .md-table layout!
  const e3 = {
    id: "e3",
    role: "calico",
    text: "| X | Y | Z | W |\n|---|---|---|---|\n| 9 | 8 | 7 | 6 |",
    at: new Date(now).toISOString(),
  };
  H.T.setSup({ router: { status: "idle", alive: true }, entries: [e1, e2, e3], workers: [] });
  H.T.renderSuper();
  H.flushRAF();

  assert.strictEqual(H.superThread.children.find((c) => c._calicoKey === "e1"), row1, "row1 DOM node reused");
  assert.equal(row1._qsaCalls, row1QsaAfterInit, "incremental super render must not re-run querySelectorAll on historical row1");
  assert.equal(t1Sc._layoutReads, t1ReadsAfterInit, "incremental super render must trigger 0 layout reads on historical row1 table");
  assert.equal(H.superScroller.scrollTop, 800, "incremental super render preserves reconcileThreadScrollPin bottom alignment");

  const row3 = H.superThread.children.find((c) => c._calicoKey === "e3");
  assert.ok(row3, "new row3 appended");
  const t3Sc = row3.querySelector(".md-table");
  assert.ok(t3Sc && t3Sc._layoutReads > 0, "newly added row3 table gets hydrated and measured once");

  // Delete-only mutation (remove e3) after height growth: 0 historical rows re-scanned, scroll pin still reconciled!
  H.superScroller.scrollHeight = 1600;
  H.T.setSup({ router: { status: "idle", alive: true }, entries: [e1, e2], workers: [] });
  H.T.renderSuper();
  H.flushRAF();
  assert.equal(row1._qsaCalls, row1QsaAfterInit, "delete-only patch must not re-scan historical row1");
  assert.equal(t1Sc._layoutReads, t1ReadsAfterInit, "delete-only patch must not measure historical row1 table");
  assert.equal(H.superScroller.scrollTop, 1000, "delete-only patch still calls reconcileThreadScrollPinFor(box)");
  H.T.cancelThreadScrollPin(H.superThread);
}

// ─── 5. Thread drawer (patchThreadDrawerList / syncThreadDrawer) incremental hydrate + reconcileThreadScrollPin ───
{
  const H = createHarness();
  H.T.setView("calico");
  const now = Date.parse("2026-12-06T12:00:00.000Z");
  const m1 = {
    id: "m1",
    role: "calico",
    text: "| Col1 | Col2 | Col3 | Col4 |\n|---|---|---|---|\n| a | b | c | d |",
    at: new Date(now - 60000).toISOString(),
  };
  const m2 = {
    id: "m2",
    role: "user",
    text: "追问一下",
    re: { entry: "m1", who: "Calico", text: "table" },
    at: new Date(now - 30000).toISOString(),
  };
  H.T.setSup({ router: { status: "idle", alive: true }, entries: [m1, m2], workers: [],
    threads: [{ root_id: "m1", latest_id: "m2", latest_at: m2.at, latest_role: m2.role,
      total_count: 2, entry_ids: ["m1", "m2"], parent_ids: { m2: "m1" } }] });
  H.T.setActiveThreadRoot("m1");
  H.T.resetTdSig();
  H.T.syncThreadDrawer();
  H.flushRAF();

  const tdNode1 = H.tdList.children.find((c) => c._tdKey === "m1");
  assert.ok(tdNode1, "initial thread drawer render creates tdNode1");
  const tdT1Sc = tdNode1.querySelector(".md-table");
  assert.ok(tdT1Sc, "tdNode1 contains rendered .md-table");
  const tdNode1QsaInit = tdNode1._qsaCalls;
  const tdT1ReadsInit = tdT1Sc._layoutReads;

  // Arm bottom pin on tdList to verify reconcileThreadScrollPinFor(tdListEl) stays intact.
  H.tdBody.scrollHeight = 1200;
  H.tdBody.clientHeight = 500;
  H.tdBody.scrollTop = 100;
  H.T.armThreadBottomPin(H.tdList, { ms: 5000 });

  // Append reply m3 and syncThreadDrawer -> historical tdNode1 untouched, only m3 hydrated!
  const m3 = {
    id: "m3",
    role: "calico",
    text: "| P | Q | R | S |\n|---|---|---|---|\n| 1 | 2 | 3 | 4 |",
    re: { entry: "m2", who: "Me", text: "追问一下" },
    at: new Date(now).toISOString(),
  };
  H.T.setSup({ router: { status: "idle", alive: true }, entries: [m1, m2, m3], workers: [],
    threads: [{ root_id: "m1", latest_id: "m3", latest_at: m3.at, latest_role: m3.role,
      total_count: 3, entry_ids: ["m1", "m2", "m3"], parent_ids: { m2: "m1", m3: "m2" } }] });
  H.T.syncThreadDrawer();
  H.flushRAF();

  assert.strictEqual(H.tdList.children.find((c) => c._tdKey === "m1"), tdNode1, "tdNode1 DOM node reused");
  assert.equal(tdNode1._qsaCalls, tdNode1QsaInit, "syncThreadDrawer incremental append must not re-scan historical tdNode1");
  assert.equal(tdT1Sc._layoutReads, tdT1ReadsInit, "syncThreadDrawer incremental append must trigger 0 layout reads on historical tdNode1 table");
  assert.equal(H.tdBody.scrollTop, 700, "syncThreadDrawer incremental append preserves reconcileThreadScrollPin");

  const tdNode3 = H.tdList.children.find((c) => c._tdKey === "m3");
  assert.ok(tdNode3, "tdNode3 appended");
  const tdT3Sc = tdNode3.querySelector(".md-table");
  assert.ok(tdT3Sc && tdT3Sc._layoutReads > 0, "newly added tdNode3 table gets hydrated and measured once");
  H.T.cancelThreadScrollPin(H.tdList);

  // Direct patchThreadDrawerList contract: fullRebuild -> changedNodes:null; clap-only -> []; replacement -> [fresh].
  const box = H.makeEl("", "DIV");
  const rInit = H.T.patchThreadDrawerList(box, "rootA", [
    { key: "k1", sig: "s1", msgSig: "ms1", render: () => '<article class="td-node" data-td-id="k1"><button class="clap-btn" data-clap="1"></button></article>' },
  ]);
  assert.equal(rInit.fullRebuild, true);
  assert.equal(rInit.changedNodes, null);

  const rClap = H.T.patchThreadDrawerList(box, "rootA", [
    { key: "k1", sig: "s2", msgSig: "ms1", canPatchClapInPlace: true, claps: 2, render: () => '<article class="td-node" data-td-id="k1"><button class="clap-btn" data-clap="2"></button></article>' },
  ]);
  assert.equal(rClap.fullRebuild, false);
  assert.equal(rClap.changedNodes.length, 0, "clap-only in-place update does not queue rich re-hydration");

  const rReplace = H.T.patchThreadDrawerList(box, "rootA", [
    { key: "k1", sig: "s3", msgSig: "ms2", render: () => '<article class="td-node" data-td-id="k1"><div class="td-text">new</div></article>' },
  ]);
  assert.equal(rReplace.fullRebuild, false);
  assert.equal(rReplace.changedNodes.length, 1, "full node replacement queues replacement node in changedNodes");
  assert.strictEqual(rReplace.changedNodes[0], box.children[0]);
}

console.log("ALL_RICH_HYDRATE_SKIP_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, threadJSPath)
	if err != nil {
		t.Fatalf("rich hydrate skip JS test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
