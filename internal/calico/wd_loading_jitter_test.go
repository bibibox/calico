package calico

import (
	"path/filepath"
	"testing"
)

func TestWorkerDrawerLoadingJitterZeroShift(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS / JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    src.includes(".thread:not(#super-thread) > .earlier-row.is-loading:not(.is-ready)") &&
      src.includes("transition: opacity 280ms ease 190ms;"),
    name + " must gate worker/detail .earlier-row loading indicator behind ~190ms anti-flash delay + calm pure-GPU opacity fade",
  );
  assert.ok(
    src.includes(".thread:not(#super-thread) > .earlier-row.is-loading.is-ready") &&
      src.includes("transition: opacity 240ms ease 0ms;"),
    name + " must avoid double-delaying JS-delayed .earlier-row.is-loading.is-ready",
  );
  assert.ok(
    src.includes("animation-delay: 190ms;"),
    name + " must delay earlier-dot breathing animation until anti-flash delay elapses",
  );
  assert.ok(
    src.includes(".wd-startup-note.is-startup-rail") &&
      src.includes("transition: opacity 200ms var(--ease-out-expo);"),
    name + " must softly fade .wd-startup-note.is-startup-rail via pure-GPU opacity",
  );
  assert.ok(
    src.includes("@media (prefers-reduced-motion: reduce)") &&
      src.includes(".thread:not(#super-thread) > .earlier-row.is-loading:not(.is-ready)"),
    name + " must disable delayed loading transitions under prefers-reduced-motion: reduce",
  );
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes("WD_EARLIER_AUTO_DELAY_MS") &&
      src.includes("function syncEarlierRowPreservingScroll(") &&
      src.includes("function keepWdEarlier(") &&
      src.includes("_hasInitialTaskAtTop") &&
      src.includes("WD_SWITCH_SKEL_DELAY_MS"),
    name + " must include anti-flash auto-load delay, scroll-preserving earlier-row sync, live earlier cache, and initial-brief guard",
  );
}

// ─── 2. Geometry-Accurate Mini-DOM Harness (Desktop & Mobile/Tablet) ───
function createHarness({ desktop = true, reducedMotion = false } = {}) {
  const width = desktop ? 1440 : 390;
  const height = desktop ? 900 : 844;
  let nowMs = 1000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const fetchCalls = [];
  const openedES = [];
  const mkResp = (obj) => {
    const raw = JSON.stringify(obj);
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => obj, text: async () => raw };
  };
  let fetchHandler = async (u) => {
    if (u.includes("/api/session")) return { ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
    return mkResp({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [], earlier: 0, models: [], hubs: [] });
  };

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

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const src = String(html || "");
    const tagRe = /<\/?([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>/g;
    const stack = [parent];
    let m;
    while ((m = tagRe.exec(src))) {
      const full = m[0], tag = m[1].toUpperCase(), attrStr = m[2] || "";
      const isClose = full.startsWith("</");
      const isSelfClose = full.endsWith("/>") || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH";
      if (isClose) { if (stack.length > 1) stack.pop(); continue; }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }

  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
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
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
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

  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }

  function blockHeight(n) {
    if (!n) return 0;
    if (n.classList.contains("earlier-row")) return 34;
    if (n.classList.contains("thread-skel")) return 220;
    if (n.classList.contains("wd-startup-note")) return 52;
    if (n.classList.contains("tl-capsule")) return 34;
    if (n.classList.contains("msg")) {
      if (n.classList.contains("is-task-fold")) return n.classList.contains("is-expanded") ? 180 : 34;
      if (n.classList.contains("user")) return 48;
      if (n.classList.contains("assistant")) return 80;
    }
    if (n.classList.contains("turn")) {
      return n.children.reduce((s, c) => s + blockHeight(c), 0);
    }
    return 24;
  }

  function rectInThread(node) {
    const th = getEl("#wd-thread");
    if (node === th) return { top: 0, bottom: th.clientHeight, height: th.clientHeight, left: 0, right: th.clientWidth, width: th.clientWidth };
    let y = 0;
    const findY = (parent, target, baseY) => {
      let curY = baseY;
      for (const ch of parent.children || []) {
        if (ch === target) return curY;
        if (ch.classList.contains("turn")) {
          const hit = findY(ch, target, curY);
          if (hit !== null) return hit;
        }
        curY += blockHeight(ch);
      }
      return null;
    };
    const found = findY(th, node, 0);
    if (found !== null) y = found;
    const h = blockHeight(node);
    const top = y - th.scrollTop;
    return { top, bottom: top + h, height: h, left: 0, right: th.clientWidth, width: th.clientWidth };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "";
    const el = {
      id, tagName, _className: "", value: "", textContent: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: desktop ? 760 : 620, scrollWidth: desktop ? 480 : 390, clientWidth: desktop ? 480 : 390, offsetWidth: desktop ? 480 : 390,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get offsetHeight() { return el.id === "wd-thread" ? el.clientHeight : blockHeight(el); },
      get scrollHeight() {
        if (el.id === "wd-thread") {
          const sum = el.children.reduce((s, c) => s + blockHeight(c), 0);
          return Math.max(el.clientHeight, sum);
        }
        return blockHeight(el);
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) { _innerHTML = String(v || ""); parseHtmlInto(el, _innerHTML); },
      get outerHTML() { return "<" + tagName.toLowerCase() + ' class="' + el._className + '">' + _innerHTML + "</" + tagName.toLowerCase() + ">"; },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "class") el.classList._setFromString(v);
        else if (k === "id") el.id = String(v);
        else if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[ck] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          if (ck in el.dataset) return String(el.dataset[ck]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return attrs.has(k) || (k.startsWith("data-") && k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase()) in el.dataset); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(child) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child); return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child); else el.children.push(child);
        return child;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "TEMPLATE");
        parseHtmlInto(tmp, html);
        const nodes = [...tmp.children];
        if (pos === "afterbegin") {
          const first = el.children[0] || null;
          for (const n of nodes) el.insertBefore(n, first);
        } else {
          for (const n of nodes) el.appendChild(n);
        }
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) { el.children.splice(i, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      replaceWith(next) {
        const p = el.parentElement; if (!p) return;
        const i = p.children.indexOf(el);
        if (i >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          p.children[i] = next; next.parentElement = p; next.parentNode = p;
          el.parentElement = null; el.parentNode = null;
        }
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn); },
      removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
      dispatch(type, extra = {}) {
        const ev = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra };
        for (const fn of [...(listeners.get(type) || [])]) fn(ev);
      },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          if (sub.includes(" ")) {
            const sp = sub.indexOf(" ");
            const direct = sub.slice(0, sp), rest = sub.slice(sp + 1).trim();
            for (const c of el.children) if (matchesSimple(c, direct)) { const h = c.querySelector(rest); if (h) return h; }
            return null;
          }
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      getBoundingClientRect() { return rectInThread(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() {}, blur() {}, scrollTo() {},
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  function getEl(sel) {
    if (!els.has(sel)) {
      const e = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      e.parentElement = makeEl(e.id + ":parent");
      els.set(sel, e);
    }
    return els.get(sel);
  }
  const body = getEl("#body"); body.id = "body";
  const htmlEl = getEl("#html"); htmlEl.id = "html";
  const wdEl = getEl("#worker-drawer"); wdEl.hidden = true;
  const wdTopEl = makeEl("wd-top"); wdTopEl.className = "wd-top"; wdEl.appendChild(wdTopEl);
  const wdSummaryEl = getEl("#wd-summary"); wdSummaryEl.hidden = true; wdTopEl.appendChild(wdSummaryEl);
  const wdSummaryTextEl = getEl("#wd-summary-text"); wdSummaryEl.appendChild(wdSummaryTextEl);
  const wdViewerEl = getEl("#wd-viewer"); wdViewerEl.dataset.mode = "chat"; wdEl.appendChild(wdViewerEl);
  const wdChatEl = getEl("#wd-chat"); wdViewerEl.appendChild(wdChatEl);
  const wdThreadEl = getEl("#wd-thread"); wdThreadEl.className = "thread wd-thread"; wdChatEl.appendChild(wdThreadEl);
  const wdLiveEl = getEl("#wd-live"); wdLiveEl.hidden = true; wdChatEl.appendChild(wdLiveEl);
  const wdGoneEl = getEl("#wd-gone"); wdGoneEl.hidden = true; wdViewerEl.appendChild(wdGoneEl);
  const wdModeSeg = getEl("#wd-mode-seg");
  const wdChatTab = makeEl("wd-tab-chat", "BUTTON"); wdChatTab.dataset.wdMode = "chat"; wdChatTab.className = "on";
  wdModeSeg.appendChild(wdChatTab);

  const doc = {
    body, documentElement: htmlEl, hidden: false, visibilityState: "visible", title: "Calico", activeElement: null,
    querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => {
      const n = makeEl("", String(tag || "DIV").toUpperCase());
      if (n.tagName === "TEMPLATE") n.content = { get children() { return n.children; } };
      return n;
    },
    addEventListener() {}, removeEventListener() {},
  };

  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = 1; this._h = new Map(); openedES.push(this); }
    addEventListener(type, fn) { if (!this._h.has(type)) this._h.set(type, new Set()); this._h.get(type).add(fn); }
    removeEventListener(type, fn) { this._h.get(type)?.delete(fn); }
    emit(type, payload) {
      if (this.readyState === 2) return;
      const ev = { type, data: typeof payload === "string" ? payload : JSON.stringify(payload) };
      for (const fn of [...(this._h.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = 2; }
  }

  const evalMQ = (q) => {
    if (q.includes("prefers-reduced-motion: reduce")) return reducedMotion;
    if (q.includes("prefers-reduced-motion: no-preference")) return !reducedMotion;
    if (q.includes("min-width: 1281px") && q.includes("pointer: fine")) return desktop;
    if (q.includes("max-width: 760px")) return !desktop;
    if (q.includes("min-width: 1px")) return true;
    return false;
  };

  const ctx = {
    window: null, self: null, globalThis: null, document: doc, Element: Object, Node: { ELEMENT_NODE: 1 },
    location: { href: "http://localhost/#/calico", hash: "#/calico", origin: "http://localhost", pathname: "/", search: "", protocol: "http:" },
    history: { replaceState() {}, pushState() {} },
    navigator: { platform: desktop ? "MacIntel" : "iPhone", language: "zh-CN", userAgent: desktop ? "Desktop" : "Mobile", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: width, innerHeight: height,
    visualViewport: { height, width, offsetTop: 0, addEventListener() {}, removeEventListener() {} },
    devicePixelRatio: 2,
    CSS: { escape: (s) => String(s), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "wd-jitter-uuid" },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({ matches: evalMQ(String(q || "")), addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ overflowY: "auto", display: "block", paddingTop: "0px", getPropertyValue: () => "" }),
    performance: { now: () => nowMs },
    Date, Math, JSON, Number, String, Boolean, Array, Object, Map, Set, RegExp, Error, Promise, URLSearchParams, URL,
    encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => Promise.resolve().then(fn),
    fetch: (url, opts) => { fetchCalls.push(String(url || "")); return fetchHandler(String(url || ""), opts || {}); },
    EventSource: FakeEventSource,
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Event: class { constructor(t) { this.type = t; } },
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const exportHook = [
    "window.__test = {",
    "  openWorkerDrawer, closeWorkerDrawer, syncWorkerDrawerMeta, loadEarlier, drawThread, resetEarlier,",
    "  findEarlierRow, getThreadTurnNodes, threadCache, wdHistoryEarlier,",
    "  setState: (s) => { state = s; },",
    "  setSup: (s) => { sup = normSup(s); },",
    "  setHist: (h) => { hist = h; },",
    "  setView: (v) => { view = v; },",
    "  quietOnboarding: () => { onb.loadState = 'fail'; onb.fetchSeq += 1; },",
    "};",
  ].join("\n");
  const marker = "  boot();\n})();";
  const cut = appSrc.indexOf(marker);
  assert.ok(cut > 0, "boot marker present");
  vm.runInContext(appSrc.slice(0, cut) + exportHook + "\n})();", ctx, { filename: "web/app.js" });
  ctx.CalicoI18n.setLang("zh-CN", { persist: false });

  const flushRAF = (rounds = 1) => {
    for (let i = 0; i < rounds; i++) {
      nowMs += 16;
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const item of batch) item.fn(nowMs);
    }
  };
  const advance = (ms) => {
    const target = nowMs + ms;
    let guard = 0;
    while (guard++ < 128) {
      const due = [...timers.values()].filter((t) => t.at <= target).sort((a, b) => a.at - b.at || a.id - b.id);
      if (!due.length) break;
      const item = due[0];
      timers.delete(item.id);
      nowMs = Math.max(nowMs, item.at);
      item.fn();
    }
    nowMs = target;
  };
  const flushMicrotasks = async (n = 16) => {
    for (let i = 0; i < n; i++) await new Promise((r) => setImmediate(r));
  };

  return {
    T: ctx.__test, getEl, openedES, fetchCalls, mkResp, flushRAF, advance, flushMicrotasks,
    setFetch: (fn) => { fetchHandler = fn; },
  };
}

const BRIEF_BODY = "### 任务目标\n修复 Worker 抽屉打开时已有任务背景仍插入占高度加载中占位导致的抖动。";
const BRIEF_WRAPPED = BRIEF_BODY + '\n\nLocal collaboration notes for worker "wk-demo" (thread chat:main):\n- Run calico report when done.';

(async () => {
  // ─── Case 1: Desktop & Mobile — Initial 任务背景 + leading metadata earlier > 0 mounts ZERO .earlier-row & 0px shift ───
  for (const desktop of [true, false]) {
    const label = desktop ? "desktop" : "mobile";
    const H = createHarness({ desktop });
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({
      agents: [
        { pane_id: "w1:p1", name: "wk-wrapped", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" },
        { pane_id: "w1:p2", name: "wk-raw-task", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/demo" },
      ],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [
        { name: "wk-wrapped", pane_id: "w1:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 120_000).toISOString(), cwd: "/tmp/demo", ended: false },
        { name: "wk-raw-task", pane_id: "w1:p2", kind: "codex", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 120_000).toISOString(), cwd: "/tmp/demo", ended: false },
      ],
      entries: [],
    });

    for (const [worker, text] of [["wk-wrapped", BRIEF_WRAPPED], ["wk-raw-task", BRIEF_BODY]]) {
      H.fetchCalls.length = 0;
      H.T.openWorkerDrawer({ worker, immediate: true });
      const th = H.getEl("#wd-thread");
      const es = H.openedES[H.openedES.length - 1];
      es.emit("meta", { kind: "claude", status: "working", structured: true });
      es.emit("patch", {
        base: 0, from: 0, earlier: 256,
        msgs: [
          { kind: "user", turn_id: "t-256", text },
          { kind: "assistant", turn_id: "t-256", phase: "final", text: "已定位并验证完毕。" },
        ],
      });
      H.flushRAF(1);
      const fold = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
      assert.ok(fold, label + "/" + worker + ": 任务背景 rendered");
      assert.equal(H.T.findEarlierRow(th), null, label + "/" + worker + ": MUST NOT render height-occupying .earlier-row above 任务背景");
      const top0 = fold.getBoundingClientRect().top;
      assert.equal(top0, 0, label + "/" + worker + ": 任务背景 sits flush at top=0 (0px wasted gap)");

      // Advance past auto-load tick & anti-flash window -> zero /earlier call, zero loading row, 0px shift
      H.advance(300);
      await H.flushMicrotasks();
      assert.equal(H.fetchCalls.filter((u) => u.includes("/earlier")).length, 0, label + "/" + worker + ": MUST NOT auto-fetch /earlier when 任务背景 is already at top");
      assert.equal(H.T.findEarlierRow(th), null, label + "/" + worker + ": still zero .earlier-row after timer advance");
      assert.equal(fold.getBoundingClientRect().top, top0, label + "/" + worker + ": 0px vertical displacement of 任务背景");
      H.T.closeWorkerDrawer({ immediate: true });
    }
  }

  // ─── Case 2: Cold Open (only 任务背景) — booting worker -> live pane -> reopen -> [user]-only patch: ZERO skeleton, 0px shift ───
  for (const desktop of [true, false]) {
    const label = desktop ? "desktop" : "mobile";
    const H = createHarness({ desktop });
    const freshTs = new Date(Date.now() - 2000).toISOString();
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-boot", kind: "claude", status: "starting", task: BRIEF_BODY, created_at: freshTs, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });

    H.T.openWorkerDrawer({ worker: "wk-boot", immediate: true });
    const th = H.getEl("#wd-thread");
    const fold0 = th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
    assert.ok(fold0, label + ": booting cold open renders 任务背景 immediately");
    assert.equal(H.T.findEarlierRow(th), null, label + ": booting cold open renders zero top .earlier-row");
    const topBeforeLive = fold0.getBoundingClientRect().top;

    // Pane becomes live in state.agents -> syncWorkerDrawerMeta opens live SSE stream with preserve: true
    H.T.setState({
      agents: [{ pane_id: "w2:p1", name: "wk-boot", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-boot", pane_id: "w2:p1", kind: "claude", status: "starting", task: BRIEF_BODY, created_at: freshTs, cwd: "/tmp/demo", ended: false }],
      entries: [],
    });
    H.T.syncWorkerDrawerMeta();
    assert.equal(th.classList.contains("is-switching-load"), false, label + ": upgrading same booting worker MUST NOT dim 任务背景");
    H.advance(260);
    assert.equal(th.querySelector(".thread-skel"), null, label + ": upgrading same booting worker MUST NOT overwrite 任务背景 with skeleton");
    assert.equal(th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]').getBoundingClientRect().top, topBeforeLive, label + ": 0px vertical displacement when booting worker becomes live");

    // Closing and immediately reopening the same booting worker keeps its 任务背景 with zero skeleton flash
    H.T.closeWorkerDrawer({ immediate: true });
    H.T.openWorkerDrawer({ worker: "wk-boot", immediate: true });
    H.advance(260);
    assert.equal(th.querySelector(".thread-skel"), null, label + ": reopening same booting worker keeps 任务背景 without skeleton");
    assert.ok(th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]'), label + ": 任务背景 still present on reopen");

    // First SSE [user]-only patch matches already-rendered 任务背景 -> zero redundant reveal blink & 0px shift
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "claude", status: "starting", structured: true });
    es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "b1", text: BRIEF_WRAPPED }] });
    H.flushRAF(1);
    assert.equal(th.classList.contains("is-content-reveal"), false, label + ": [user]-only patch over existing startup 任务背景 skips redundant reveal blink");
    assert.equal(th.querySelector('.msg.user.is-task-fold[data-initial-task="1"]').getBoundingClientRect().top, topBeforeLive, label + ": 0px shift on [user]-only patch");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 3: Warm Cache Open (live threadCache) -> cached earlier preserved, transient meta{structured:false} guarded, 0px shift on SSE patch ───
  {
    const H = createHarness({ desktop: true });
    H.T.setView("calico");
    H.T.quietOnboarding();
    const oldTs = new Date(Date.now() - 300_000).toISOString();
    H.T.setState({
      agents: [
        { pane_id: "w3:p1", name: "wk-a", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/a" },
        { pane_id: "w3:p2", name: "wk-b", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/b" },
      ],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [
        { name: "wk-a", pane_id: "w3:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: oldTs, cwd: "/tmp/a", ended: false },
        { name: "wk-b", pane_id: "w3:p2", kind: "codex", status: "working", task: "Other worker task", created_at: oldTs, cwd: "/tmp/b", ended: false },
      ],
      entries: [],
    });
    const th = H.getEl("#wd-thread");
    const longMidMsgs = Array.from({ length: 20 }, (_, i) => ({
      kind: i % 2 === 0 ? "user" : "assistant",
      turn_id: "m-" + Math.floor(i / 2),
      phase: i % 2 === 1 ? "final" : undefined,
      text: "Mid turn #" + (i + 1),
    }));

    // Open wk-a, receive tall mid-session transcript with earlier=1200
    H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
    const esA1 = H.openedES[H.openedES.length - 1];
    esA1.emit("meta", { kind: "claude", status: "working", structured: true });
    esA1.emit("patch", { base: 0, from: 0, earlier: 1200, msgs: longMidMsgs });
    H.flushRAF(1);
    assert.equal(H.T.wdHistoryEarlier.get("p:w3:p1"), 1200, "live pane earlier cursor cached on showPane");

    // Switch to wk-b, then warm-reopen wk-a from threadCache
    H.T.openWorkerDrawer({ worker: "wk-b", immediate: true });
    H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
    const esA2 = H.openedES[H.openedES.length - 1];
    assert.equal(th._liveEarlier, 1200, "warm live cache reopen seeds _liveEarlier before mount");
    const cachedFirstTurn = H.T.getThreadTurnNodes(th)[0];
    assert.ok(cachedFirstTurn, "cached turns mounted immediately");

    // Transient meta{structured:false} right after cached mount MUST NOT wipe cached conversation
    esA2.emit("meta", { kind: "claude", status: "working", structured: false });
    assert.equal(H.T.getThreadTurnNodes(th)[0], cachedFirstTurn, "transient meta{structured:false} preserves cached DOM during grace window");

    // Identical first SSE patch hits warm fast-path (same DOM node, 0px shift)
    const topBeforePatch = cachedFirstTurn.getBoundingClientRect().top;
    esA2.emit("meta", { kind: "claude", status: "working", structured: true });
    esA2.emit("patch", { base: 0, from: 0, earlier: 1200, msgs: longMidMsgs });
    H.flushRAF(1);
    assert.equal(H.T.getThreadTurnNodes(th)[0], cachedFirstTurn, "identical SSE patch preserves cached DOM node");
    assert.equal(cachedFirstTurn.getBoundingClientRect().top, topBeforePatch, "0.0px vertical shift on warm SSE patch");

    // Now simulate cached earlier=0 -> SSE patch arrives with NEW earlier=2400 while scrolled at scrollTop=180
    H.T.wdHistoryEarlier.delete("p:w3:p1");
    H.T.openWorkerDrawer({ worker: "wk-b", immediate: true });
    H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
    const esA3 = H.openedES[H.openedES.length - 1];
    assert.equal(H.T.findEarlierRow(th), null, "mounted without .earlier-row when earlier cache was 0");
    th.scrollTop = 180;
    const midNode = H.T.getThreadTurnNodes(th)[3];
    const midTopBefore = midNode.getBoundingClientRect().top;
    esA3.emit("patch", { base: 0, from: 0, earlier: 2400, msgs: longMidMsgs });
    H.flushRAF(1);
    assert.ok(H.T.findEarlierRow(th), "late earlier=2400 mounts .earlier-row");
    assert.equal(midNode.getBoundingClientRect().top, midTopBefore, "syncEarlierRowPreservingScroll keeps 0.0px vertical shift when .earlier-row inserts");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 4: Short mid-session thread auto-load — 200ms Anti-Flash Delay (fast <200ms never shows loading; slow >=200ms shows ready loading) ───
  {
    const H = createHarness({ desktop: true });
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({
      agents: [{ pane_id: "w4:p1", name: "wk-short", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/s" }],
      shells: [], machines: [],
    });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [{ name: "wk-short", pane_id: "w4:p1", kind: "claude", status: "working", task: BRIEF_BODY, created_at: new Date(Date.now() - 120_000).toISOString(), cwd: "/tmp/s", ended: false }],
      entries: [],
    });
    let resolveFastEarlier = null;
    H.setFetch((u) => {
      if (u.includes("/earlier?before=4000")) return new Promise((res) => { resolveFastEarlier = res; });
      return Promise.resolve(H.mkResp({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [], earlier: 0 }));
    });

    H.T.openWorkerDrawer({ worker: "wk-short", immediate: true });
    const th = H.getEl("#wd-thread");
    const es = H.openedES[H.openedES.length - 1];
    es.emit("meta", { kind: "claude", status: "working", structured: true });
    es.emit("patch", {
      base: 0, from: 0, earlier: 4000,
      msgs: [
        { kind: "tool", turn_id: "t-0", step_id: "s10", name: "Read", category: "read", input: "a.js", output: "ok" },
        { kind: "assistant", turn_id: "t-0", phase: "final", text: "短总结。" },
      ],
    });
    H.flushRAF(1);
    // Trigger scheduleAutoLoadEarlier setTimeout(0)
    H.advance(10);
    assert.ok(resolveFastEarlier, "auto-load fired for short mid-session tail");
    const rowFast = H.T.findEarlierRow(th);
    assert.ok(rowFast, "reserved idle slot exists");
    assert.equal(rowFast.classList.contains("is-loading"), false, "auto-load MUST NOT show .is-loading immediately at t=10ms");
    assert.equal(rowFast.getAttribute("aria-busy"), null, "auto-load MUST NOT set aria-busy before 200ms");

    // Fast response at t=60ms (<200ms) lands with 任务背景 -> NEVER showed .is-loading, removes row, 0px shift on reply!
    H.advance(50);
    assert.equal(rowFast.classList.contains("is-loading"), false, "still no .is-loading at t=60ms (<200ms)");
    const replyEl = th.querySelector(".msg.assistant");
    const replyTopBefore = replyEl.getBoundingClientRect().top;
    resolveFastEarlier(H.mkResp({
      messages: [
        { kind: "user", turn_id: "t-128", text: BRIEF_WRAPPED },
        { kind: "tool", turn_id: "t-128", step_id: "s1", name: "Read", category: "read", input: "b.js", output: "ok" },
      ],
      earlier: 0,
    }));
    await H.flushMicrotasks();
    assert.equal(H.T.findEarlierRow(th), null, "fast auto-load landing 任务背景 cleans up .earlier-row");
    assert.equal(replyEl.getBoundingClientRect().top, replyTopBefore, "0.0px vertical displacement when 任务背景 replaces reserved slot");
    H.T.closeWorkerDrawer({ immediate: true });

    // Subcase 4b: Slow >=200ms auto-load shows .is-loading.is-ready calmly past 200ms
    let resolveSlowEarlier = null;
    H.setFetch((u) => {
      if (u.includes("/earlier?before=8000")) return new Promise((res) => { resolveSlowEarlier = res; });
      return Promise.resolve(H.mkResp({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [], earlier: 0 }));
    });
    H.T.threadCache.clear();
    H.T.wdHistoryEarlier.clear();
    H.T.openWorkerDrawer({ worker: "wk-short", immediate: true });
    const esSlow = H.openedES[H.openedES.length - 1];
    esSlow.emit("meta", { kind: "claude", status: "working", structured: true });
    esSlow.emit("patch", {
      base: 0, from: 0, earlier: 8000,
      msgs: [{ kind: "assistant", turn_id: "t-0", phase: "final", text: "短总结2。" }],
    });
    H.flushRAF(1);
    H.advance(10);
    assert.ok(resolveSlowEarlier, "slow auto-load fired");
    H.advance(140); // t=150ms < 200ms
    assert.equal(H.T.findEarlierRow(th).classList.contains("is-loading"), false, "still no .is-loading at 150ms");
    H.advance(70); // t=220ms > 200ms
    const slowRow = H.T.findEarlierRow(th);
    assert.equal(slowRow.classList.contains("is-loading"), true, "slow >=200ms auto-load activates .is-loading");
    assert.equal(slowRow.classList.contains("is-ready"), true, "slow >=200ms auto-load marks .is-ready to fade in immediately without double delay");
    assert.equal(slowRow.getAttribute("aria-busy"), "true", "slow auto-load sets aria-busy=true");
    resolveSlowEarlier(H.mkResp({ messages: [{ kind: "user", turn_id: "t-128", text: BRIEF_WRAPPED }], earlier: 0 }));
    await H.flushMicrotasks();
    assert.equal(H.T.findEarlierRow(th)?.classList.contains("is-loading"), true, "once visible, slow auto-load holds calmly for min dwell instead of blinking out in 20ms");
    H.advance(420);
    await H.flushMicrotasks();
    assert.equal(H.T.findEarlierRow(th), null, "slow auto-load clears .earlier-row cleanly when 任务背景 arrives after calm dwell");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // ─── Case 5: Switch Worker A -> B (Desktop 200ms switch delay + Mobile mid-slide cached switch + quiet last_report upgrade) ───
  {
    const H = createHarness({ desktop: true });
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [
        { name: "wk-done-1", kind: "claude", status: "done", task: BRIEF_BODY, last_report: "已完成初版。", cwd: "/tmp/1", ended: true },
        { name: "wk-done-2", kind: "codex", status: "done", task: "Task 2", last_report: "", cwd: "/tmp/2", ended: true },
      ],
      entries: [],
    });
    let resolveTx2 = null;
    let resolveHistUpgrade = null;
    H.setFetch((u) => {
      if (u.includes("/api/history")) return new Promise((res) => { resolveHistUpgrade = res; });
      if (u.includes("s-2")) return new Promise((res) => { resolveTx2 = res; });
      if (u.includes("s-1")) return new Promise(() => {}); // hold transcript slow to verify quiet upgrade over last_report
      return Promise.resolve(H.mkResp({ ok: true, sessions: [], messages: [], earlier: 0 }));
    });
    H.T.setHist([{ id: "h-2", name: "wk-done-2", kind: "codex", session: "s-2", cwd: "/tmp/2" }]);

    // 5a: Ended worker with last_report renders immediately; when /api/history resolves past, upgrades quietly with ZERO dim or skeleton
    H.T.openWorkerDrawer({ worker: "wk-done-1", immediate: true });
    const th = H.getEl("#wd-thread");
    assert.ok(th.innerHTML.includes("已完成初版"), "last_report rendered immediately");
    resolveHistUpgrade(H.mkResp({ stream: "hist-a", revision: 1, sessions: [{ id: "h-1", name: "wk-done-1", kind: "claude", session: "s-1", cwd: "/tmp/1" }, { id: "h-2", name: "wk-done-2", kind: "codex", session: "s-2", cwd: "/tmp/2" }] }));
    await H.flushMicrotasks();
    H.advance(250);
    assert.equal(th.classList.contains("is-switching-load"), false, "upgrading last_report -> full transcript MUST NOT dim");
    assert.equal(th.querySelector(".thread-skel"), null, "upgrading last_report -> full transcript MUST NOT replace report with skeleton");

    // 5b: Switching to cold different worker B holds outgoing dimmed up to 200ms (no 140ms flash)
    H.T.openWorkerDrawer({ worker: "wk-done-2", histId: "h-2", immediate: true });
    assert.equal(th.classList.contains("is-switching-load"), true, "switching to cold worker B dims outgoing thread");
    H.advance(160);
    assert.equal(th.querySelector(".thread-skel"), null, "at 160ms (<200ms) cold switch MUST NOT flash skeleton yet");
    H.advance(50);
    assert.ok(th.querySelector(".thread-skel"), "past 200ms truly slow switch falls back to calm skeleton");
    if (resolveTx2) resolveTx2(H.mkResp({ messages: [{ kind: "user", text: "Task 2" }, { kind: "assistant", text: "Done 2" }], earlier: 0 }));
    await H.flushMicrotasks();
    H.T.closeWorkerDrawer({ immediate: true });
  }

  // 5c: Mobile switch to cached Worker B mid-slide does NOT flash SKELETON over outgoing content
  {
    const H = createHarness({ desktop: false });
    H.T.setView("calico");
    H.T.quietOnboarding();
    H.T.setState({ agents: [], shells: [], machines: [] });
    H.T.setSup({
      router: { status: "idle", alive: true },
      workers: [
        { name: "wk-m1", kind: "claude", status: "done", task: BRIEF_BODY, cwd: "/tmp/m1", ended: true },
        { name: "wk-m2", kind: "codex", status: "done", task: BRIEF_BODY, cwd: "/tmp/m2", ended: true },
      ],
      entries: [],
    });
    H.T.setHist([
      { id: "h-m1", name: "wk-m1", kind: "claude", session: "s-m1", cwd: "/tmp/m1" },
      { id: "h-m2", name: "wk-m2", kind: "codex", session: "s-m2", cwd: "/tmp/m2" },
    ]);
    H.T.threadCache.set("h:h-m1", [{ kind: "user", text: BRIEF_WRAPPED }, { kind: "assistant", text: "M1 ok" }]);
    H.T.threadCache.set("h:h-m2", [{ kind: "user", text: BRIEF_WRAPPED }, { kind: "assistant", text: "M2 ok" }]);
    H.setFetch((u) => {
      if (u.includes("s-m1")) return Promise.resolve(H.mkResp({ messages: [{ kind: "user", text: BRIEF_WRAPPED }, { kind: "assistant", text: "M1 ok" }], earlier: 0 }));
      if (u.includes("s-m2")) return Promise.resolve(H.mkResp({ messages: [{ kind: "user", text: BRIEF_WRAPPED }, { kind: "assistant", text: "M2 ok" }], earlier: 0 }));
      return Promise.resolve(H.mkResp({ ok: true, sessions: [], messages: [], earlier: 0 }));
    });
    const th = H.getEl("#wd-thread");
    const wd = H.getEl("#worker-drawer");
    H.T.openWorkerDrawer({ worker: "wk-m1", histId: "h-m1" });
    H.flushRAF(2); // now mid-slide (isWdSlidePending() === true, isWdSheetPrepping() === false)
    assert.ok(th.innerHTML.includes("M1 ok"), "M1 cached content mounted");
    H.T.openWorkerDrawer({ worker: "wk-m2", histId: "h-m2" });
    assert.equal(th.querySelector(".thread-skel"), null, "mobile mid-slide switch to cached B MUST NOT flash skeleton");
    assert.equal(th.classList.contains("is-switching-load"), true, "mobile mid-slide switch dims calmly until settle");
    wd.dispatch("transitionend", { propertyName: "transform" });
    assert.ok(th.innerHTML.includes("M2 ok"), "M2 mounts cleanly on slide settle");
    H.T.closeWorkerDrawer({ immediate: true });
  }

  console.log("ALL_WD_LOADING_JITTER_ZERO_SHIFT_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker drawer loading jitter regression test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
