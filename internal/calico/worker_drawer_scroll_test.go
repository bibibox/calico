package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerDrawerScrollReconcilerAndReconnectContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static Contracts ───
{
  const name = "web/app.js", src = appSrc;
  for (const sym of [
    "function armThreadScrollPin(",
    "function armThreadBottomPin(",
    "function armThreadAnchorPin(",
    "function cancelThreadScrollPin(",
    "function reconcileThreadScrollPin(",
    "function resolvePrependAnchor(",
    "function samePatchMsg(",
    "function scheduleAutoLoadEarlier(",
    "function armWdBottomPinWhenReady(",
  ]) {
    assert.ok(src.includes(sym), name + " missing expected helper: " + sym);
  }
}
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(!/#wd-thread[^{]*\{[^}]*content-visibility:\s*auto/.test(src), name + " must not enable content-visibility: auto on #wd-thread");
  assert.ok(src.includes("prefers-reduced-motion: no-preference") && src.includes("prefers-reduced-motion: reduce"), name + " must preserve reduced-motion rules");
}

// ─── 2. Nested-DOM Physics Harness (supports .turn + inner [data-anchor-key] + late height growth) ───
let mockNow = 2000;
let timerSeq = 1;
let rafSeq = 1;
const timers = new Map();
const rafQueue = [];
let nextApiResp = async () => ({ messages: [], earlier: 0 });
let viewportWidth = 1440;
let viewportHeight = 900;

function makeClassList(initial = "") {
  const set = new Set(String(initial).split(/\s+/).filter(Boolean));
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) set.add(c); else set.delete(c);
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
    [Symbol.iterator]: () => set.values(),
  };
}

function parseElements(html, depth = 0) {
  const s = String(html || "").trim();
  const out = [];
  let i = 0;
  while (i < s.length) {
    const start = s.indexOf("<", i);
    if (start < 0) break;
    const tagMatch = /^<([a-zA-Z0-9-]+)([^>]*)>/.exec(s.slice(start));
    if (!tagMatch) break;
    const tag = tagMatch[1];
    const attrStr = tagMatch[2] || "";
    const openEnd = start + tagMatch[0].length;
    const selfClose = /\/\s*$/.test(attrStr) || /^(?:img|br|hr|input|meta|link)$/i.test(tag);
    let end = openEnd;
    if (!selfClose) {
      let nest = 1;
      const re = new RegExp("<(\\/?)" + tag + "\\b[^>]*>", "gi");
      re.lastIndex = openEnd;
      let m;
      while ((m = re.exec(s))) {
        if (m[1] === "/") nest--;
        else if (!/\/\s*>$/.test(m[0])) nest++;
        if (nest === 0) {
          end = m.index + m[0].length;
          break;
        }
      }
    }
    const rawOuter = s.slice(start, end);
    const inner = selfClose ? "" : s.slice(openEnd, end - ("</" + tag + ">").length);
    const node = makeEl("", tag.toUpperCase());
    const clsM = /\bclass="([^"]*)"/.exec(attrStr);
    if (clsM) {
      for (const c of clsM[1].split(/\s+/).filter(Boolean)) node.classList.add(c);
    }
    for (const dm of attrStr.matchAll(/\bdata-([a-z0-9-]+)="([^"]*)"/gi)) {
      const camel = dm[1].replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
      node.dataset[camel] = dm[2];
    }
    for (const am of attrStr.matchAll(/\b(role|aria-[a-z-]+|id|title)="([^"]*)"/gi)) {
      node.setAttribute(am[1], am[2]);
    }
    node._rawInner = inner;
    node._rawOuter = rawOuter;
    if (node.classList.contains("earlier-row")) {
      node._boxHeight = 28;
      node._footprint = 34;
    } else if (node.classList.contains("turn")) {
      // Parse direct children of .turn so patchTurnInPlace and inner [data-anchor-key] run for real!
      const kids = depth < 2 ? parseElements(inner, depth + 1) : [];
      for (const k of kids) {
        k.parentElement = node;
        k.parentNode = node;
        k.isConnected = node.isConnected;
        node.children.push(k);
      }
      node._boxHeight = 90;
      node._footprint = 110;
    } else {
      node._boxHeight = 80 + (inner.length % 30);
      node._footprint = node._boxHeight + 12;
    }
    out.push(node);
    i = end;
  }
  return out;
}

function setConnectedTree(node, connected) {
  node.isConnected = connected;
  for (const ch of node.children || []) setConnectedTree(ch, connected);
}

function nodeHeight(n) {
  if (n.classList.contains("turn") && n.children.length) {
    let sum = 0;
    for (const ch of n.children) sum += (ch._footprint || ch._boxHeight || 60);
    return sum;
  }
  return n._boxHeight || 40;
}

function nodeFootprint(n) {
  if (n.classList.contains("turn") && n.children.length) {
    return nodeHeight(n) + 20;
  }
  return n._footprint || n._boxHeight || 40;
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  let _text = "";
  let _html = "";
  let _scrollTop = 0;
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "",
    scrollLeft: 0, clientWidth: 420, clientHeight: 500, scrollWidth: 420,
    offsetWidth: 420,
    get offsetHeight() { return nodeHeight(el); },
    offsetLeft: 0, offsetParent: {}, isConnected: true,
    dataset: {}, children: [], parentElement: null, parentNode: null,
    classList: makeClassList(),
    _qs: {}, _qsa: {}, _oaHistory: [],
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "", willChange: "",
      _oa: "",
      get overflowAnchor() { return this._oa; },
      set overflowAnchor(v) { this._oa = String(v); el._oaHistory.push(this._oa); },
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
    },
    get className() { return el.classList.toString(); },
    set className(v) { el.classList = makeClassList(v); },
    get scrollTop() { return _scrollTop; },
    set scrollTop(v) {
      const n = Number(v) || 0;
      if (el.id === "wd-thread") {
        const maxST = Math.max(0, el.scrollHeight - el.clientHeight);
        _scrollTop = Math.max(0, Math.min(n, maxST));
      } else {
        _scrollTop = Math.max(0, n);
      }
    },
    get scrollHeight() {
      if (el.id === "wd-thread") {
        let sum = 36;
        for (const ch of el.children) sum += nodeFootprint(ch);
        return Math.max(el.clientHeight, sum);
      }
      return el._scrollHeight || el.clientHeight;
    },
    set scrollHeight(v) { el._scrollHeight = v; },
    get firstElementChild() { return el.children[0] || null; },
    get lastElementChild() { return el.children[el.children.length - 1] || null; },
    get nextElementSibling() {
      if (!el.parentElement) return null;
      const idx = el.parentElement.children.indexOf(el);
      return idx >= 0 ? (el.parentElement.children[idx + 1] || null) : null;
    },
    get childElementCount() { return el.children.length; },
    get innerHTML() {
      if (el.tagName === "TEMPLATE") return _html;
      if (el.children.length) return el.children.map((c) => c._rawOuter || c.outerHTML || "").join("");
      return el._rawInner || _html;
    },
    set innerHTML(v) {
      _html = String(v);
      el._rawInner = _html;
      if (el.tagName === "TEMPLATE") {
        const parsed = parseElements(_html, 0);
        el.content = { children: parsed, get firstElementChild() { return parsed[0] || null; } };
        return;
      }
      for (const old of el.children) { old.parentElement = null; old.parentNode = null; setConnectedTree(old, false); }
      el.children = [];
      for (const n of parseElements(_html, 0)) {
        n.parentElement = el;
        n.parentNode = el;
        setConnectedTree(n, el.isConnected);
        el.children.push(n);
      }
    },
    get outerHTML() { return el._rawOuter || ""; },
    insertAdjacentHTML(pos, html) {
      const parsed = parseElements(html, 0);
      if (pos === "afterbegin") {
        for (let idx = parsed.length - 1; idx >= 0; idx--) {
          const n = parsed[idx];
          n.parentElement = el; n.parentNode = el; setConnectedTree(n, el.isConnected);
          el.children.unshift(n);
        }
      } else {
        for (const n of parsed) {
          n.parentElement = el; n.parentNode = el; setConnectedTree(n, el.isConnected);
          el.children.push(n);
        }
      }
    },
    insertBefore(node, ref) {
      if (node.parentElement) {
        const oi = node.parentElement.children.indexOf(node);
        if (oi >= 0) node.parentElement.children.splice(oi, 1);
      }
      node.parentElement = el;
      node.parentNode = el;
      setConnectedTree(node, el.isConnected);
      if (!ref) {
        el.children.push(node);
      } else {
        const idx = el.children.indexOf(ref);
        if (idx >= 0) el.children.splice(idx, 0, node);
        else el.children.push(node);
      }
      return node;
    },
    appendChild(node) { return el.insertBefore(node, null); },
    append(...nodes) { for (const n of nodes) if (n && typeof n === "object") el.appendChild(n); },
    setPointerCapture() {},
    replaceWith(next) {
      const p = el.parentElement;
      if (!p) return;
      const idx = p.children.indexOf(el);
      if (idx < 0) return;
      el.parentElement = null; el.parentNode = null; setConnectedTree(el, false);
      next.parentElement = p; next.parentNode = p; setConnectedTree(next, p.isConnected);
      p.children[idx] = next;
    },
    remove() {
      const p = el.parentElement;
      if (!p) return;
      const idx = p.children.indexOf(el);
      if (idx >= 0) p.children.splice(idx, 1);
      el.parentElement = null; el.parentNode = null; setConnectedTree(el, false);
    },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel === ":scope > .earlier-row" || sel === ".earlier-row") {
        return el.children.find((c) => c.classList.contains("earlier-row")) || null;
      }
      if (sel === ".thread-skel" || sel === ".wd-startup-note" || sel === ".wd-startup-fallback") return null;
      if (sel.startsWith(":scope > .tl-")) {
        const sub = makeEl(id + ":" + sel);
        el._qs[sel] = sub;
        return sub;
      }
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) {
      if (sel === ".turn") return el.children.filter((c) => c.classList.contains("turn"));
      if (sel === ".earlier-row") return el.children.filter((c) => c.classList.contains("earlier-row"));
      return el._qsa[sel] || [];
    },
    closest: (sel) => (sel === ".thread" && (el.classList.contains("thread") || el.id === "wd-thread") ? el : null),
    contains: (n) => n === el || el.children.includes(n) || el.children.some((c) => c.contains?.(n)),
    focus: () => {}, blur: () => {},
    getBoundingClientRect() {
      if (el.id === "wd-thread") {
        return { top: 60, bottom: 60 + el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
      }
      // Direct child of #wd-thread
      if (el.parentElement && el.parentElement.id === "wd-thread") {
        const sc = el.parentElement;
        let y = 18;
        for (const ch of sc.children) {
          if (ch === el) break;
          y += nodeFootprint(ch);
        }
        const top = 60 + y - sc.scrollTop;
        const h = nodeHeight(el);
        return { top, bottom: top + h, left: 18, right: 402, width: 384, height: h };
      }
      // Inner segment child of .turn inside #wd-thread
      if (el.parentElement && el.parentElement.parentElement && el.parentElement.parentElement.id === "wd-thread") {
        const turn = el.parentElement;
        const sc = turn.parentElement;
        let y = 18;
        for (const ch of sc.children) {
          if (ch === turn) break;
          y += nodeFootprint(ch);
        }
        for (const seg of turn.children) {
          if (seg === el) break;
          y += (seg._footprint || seg._boxHeight || 60);
        }
        const top = 60 + y - sc.scrollTop;
        const h = el._boxHeight || 60;
        return { top, bottom: top + h, left: 18, right: 402, width: 384, height: h };
      }
      return { top: 0, bottom: 40, left: 0, right: 400, width: 400, height: 40 };
    },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel, "DIV");
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};
for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#wd-thread").classList.add("thread");

const createdStreams = [];
class FakeEventSource {
  constructor(url) {
    this.url = String(url);
    this.readyState = 1;
    this._listeners = new Map();
    createdStreams.push(this);
  }
  addEventListener(t, fn) {
    if (!this._listeners.has(t)) this._listeners.set(t, []);
    this._listeners.get(t).push(fn);
  }
  emit(t, data) {
    const arr = this._listeners.get(t) || [];
    for (const fn of arr) fn({ data: typeof data === "string" ? data : JSON.stringify(data) });
  }
  close() { this.readyState = 2; }
}

const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: mockNow + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const r of rafQueue) if (r.id === id) r.canceled = true; },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true,
  get innerWidth() { return viewportWidth; },
  get innerHeight() { return viewportHeight; },
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "wd-scroll-test-uuid" },
  performance: { now: () => mockNow },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: FakeEventSource,
  fetch: async (url) => {
    const data = await nextApiResp(String(url));
    return {
      ok: true, status: 200,
      headers: { get: () => "application/json" },
      json: async () => data,
      text: async () => JSON.stringify(data),
    };
  },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({
    matches: q.includes("max-width: 760px") ? viewportWidth <= 760
      : q.includes("max-width: 1180px") ? viewportWidth <= 1180
      : q.includes("min-width: 1281px") ? viewportWidth >= 1281
      : q.includes("min-width: 1px") ? true
      : q.includes("prefers-reduced-motion: no-preference"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  getSelection: () => ({ toString: () => "" }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    title: "Calico", hidden: false, visibilityState: "visible", activeElement: null,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  },
};
ctx.window = ctx;
ctx.self = ctx;
ctx.globalThis = ctx;

vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const patchedApp = appSrc.replace(
  /boot\(\);\s*\n\}\)\(\);\s*$/,
  "  globalThis.__test = {\n" +
    "    setState: (s) => { state = s; }, setSup: (s) => { sup = s; }, setView: (v) => { view = v; }, setWdPane: (id) => { wdPaneId = id; },\n" +
    "    drawThread, resetEarlier, loadEarlier, applyPatch, threadMsgs, earlierCursor,\n" +
    "    stick, hydrateRichContent, armThreadBottomPin, cancelThreadScrollPin, reconcileThreadScrollPin,\n" +
    "    openWorkerDrawer, closeWorkerDrawer, openWorkerDrawerStream,\n" +
    "    getThreadTurnNodes, findEarlierRow, activeThreadScrollPins,\n" +
    "  };\n})();\n",
);
assert.notEqual(patchedApp, appSrc, "failed to patch app.js test hook");
vm.runInContext(patchedApp, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function flushRAF() {
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const r of batch) if (!r.canceled) r.fn(mockNow);
}
function advanceTimers(ms) {
  const target = mockNow + ms;
  let guard = 0;
  while (guard++ < 200) {
    let earliest = null;
    for (const t of timers.values()) {
      if (t.at <= target && (!earliest || t.at < earliest.at || (t.at === earliest.at && t.id < earliest.id))) {
        earliest = t;
      }
    }
    if (!earliest) break;
    timers.delete(earliest.id);
    mockNow = Math.max(mockNow, earliest.at);
    earliest.fn();
  }
  mockNow = target;
}
function makeTurnMsgs(start, count) {
  const out = [];
  for (let i = 0; i < count; i++) {
    const n = start + i;
    out.push({ kind: "user", turn_id: "t-" + n, started_at: n * 1000, text: "Prompt turn " + n });
    out.push({ kind: "assistant", turn_id: "t-" + n, started_at: n * 1000 + 100, text: "Reply for turn " + n + " with body text." });
  }
  return out;
}

(async () => {
  const wd = getEl("#wd-thread");
  wd.clientHeight = 360;

  // ─── Test 1: Bounded anchor reconciler absorbs late height growth above anchor (<= 2px drift) and auto-expires ───
  T.resetEarlier(wd, (c) => "/api/panes/w1:p1/earlier?before=" + c, "p:w1:p1");
  wd._msgs = makeTurnMsgs(10, 5);
  wd._liveEarlier = 500;
  wd._redraw = () => T.drawThread(T.threadMsgs(wd), wd, "empty");
  wd._redraw();
  wd.scrollTop = 10;
  const anchorTurn10 = T.getThreadTurnNodes(wd)[0];
  const anchorSeg10 = anchorTurn10.children[0];
  assert.ok(anchorSeg10 && anchorSeg10.dataset.anchorKey, "rendered inner segment must expose stable data-anchor-key");
  const baseRelTop = anchorSeg10.getBoundingClientRect().top - wd.getBoundingClientRect().top;

  nextApiResp = async () => ({ messages: makeTurnMsgs(7, 3), earlier: 200 });
  await T.loadEarlier(wd);
  assert.equal(Math.abs((anchorSeg10.getBoundingClientRect().top - wd.getBoundingClientRect().top) - baseRelTop), 0, "0px sync drift after prepend");
  assert.ok(wd._scrollPin && wd._scrollPin.mode === "anchor", "anchor pin armed after prepend");

  // Simulate late rich-content height growth (+95px) in newly prepended turn above anchor at t=+100ms
  const prependedTurn7 = T.getThreadTurnNodes(wd)[0];
  prependedTurn7.children[0]._boxHeight += 95;
  prependedTurn7.children[0]._footprint += 95;
  advanceTimers(130);
  const driftAfter120 = Math.abs((anchorSeg10.getBoundingClientRect().top - wd.getBoundingClientRect().top) - baseRelTop);
  assert.ok(driftAfter120 <= 1, "120ms anchor reconcile must cancel +95px late growth, got drift=" + driftAfter120);

  // Second late height growth (+71px) + hydrateRichContent immediate trigger
  prependedTurn7.children[0]._boxHeight += 71;
  prependedTurn7.children[0]._footprint += 71;
  T.hydrateRichContent(wd);
  const driftAfterHydrate = Math.abs((anchorSeg10.getBoundingClientRect().top - wd.getBoundingClientRect().top) - baseRelTop);
  assert.ok(driftAfterHydrate <= 1, "hydrateRichContent must immediately reconcile active anchor pin, got drift=" + driftAfterHydrate);

  // Bounded window auto-expires cleanly after 1000ms
  advanceTimers(1100);
  assert.equal(wd._scrollPin, null, "anchor pin auto-expires after bounded 1000ms window");
  assert.equal(T.activeThreadScrollPins.size, 0, "no leaked pins in activeThreadScrollPins");

  // ─── Test 2: Real user gesture immediately aborts anchor pin (never fights user) ───
  wd.scrollTop = 10;
  nextApiResp = async () => ({ messages: makeTurnMsgs(4, 3), earlier: 100 });
  await T.loadEarlier(wd);
  assert.ok(wd._scrollPin && wd._scrollPin.mode === "anchor", "anchor pin armed for page 2");
  const stBeforeWheel = wd.scrollTop;
  wd.dispatch("wheel", { deltaY: -80 });
  assert.equal(wd._scrollPin, null, "wheel gesture immediately cancels active anchor pin");
  wd.scrollTop = Math.max(0, stBeforeWheel - 140);
  const userChosenST = wd.scrollTop;
  T.getThreadTurnNodes(wd)[0].children[0]._boxHeight += 120;
  T.getThreadTurnNodes(wd)[0].children[0]._footprint += 120;
  advanceTimers(1200);
  assert.equal(wd.scrollTop, userChosenST, "after user wheel abort, late height growth never yanks scrollTop");

  // ─── Test 3: Single coarse .turn prepend patches in place via data-anchor-key (0px drift on inner block) ───
  T.resetEarlier(wd, (c) => "/api/panes/w-coarse:p1/earlier?before=" + c, "p:w-coarse:p1");
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  // A finished turn as the hub pages it: its whole run up to the reply one block, the same on every page.
  wd._msgs = [
    { kind: "tool", block: "s-01", step_id: "s-10", name: "read", input: "a.go", output: "ok", started_at: 10000 },
    { kind: "assistant", block: "s-01", phase: "interim", started_at: 10100, text: "Inspecting layout engine A" },
    { kind: "tool", block: "s-01", step_id: "s-11", name: "edit", input: "b.go", output: "ok", started_at: 10200 },
    { kind: "assistant", phase: "final", started_at: 10300, text: "Final summary B for single coarse turn" },
  ];
  wd._liveEarlier = 400;
  wd._redraw();
  const singleTurnBefore = T.getThreadTurnNodes(wd);
  assert.equal(singleTurnBefore.length, 1, "single coarse turn rendered");
  const coarseNode = singleTurnBefore[0];
  const capNodeA = coarseNode.children.find((c) => c.classList.contains("tl-capsule"));
  const replyNodeB = coarseNode.children.find((c) => c.classList.contains("assistant") && !c.classList.contains("is-interim"));
  assert.ok(capNodeA && replyNodeB, "folded done capsule and final reply present inside completed coarse turn");
  // Give the completed reply realistic tall height so the single coarse turn overflows the 500px viewport.
  replyNodeB._boxHeight = 420;
  replyNodeB._footprint = 432;
  wd.scrollTop = 0;
  const capTopBefore = capNodeA.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  const replyTopBefore = replyNodeB.getBoundingClientRect().top - wd.getBoundingClientRect().top;

  nextApiResp = async () => ({
    messages: [
      { kind: "user", turn_id: "t-coarse-1", started_at: 9000, text: "Long single-turn worker prompt" },
      { kind: "tool", block: "s-01", step_id: "s-01", name: "read", input: "init.go", output: "ok", started_at: 9100 },
      { kind: "assistant", block: "s-01", phase: "interim", started_at: 9200, text: "Earlier progress step 1" },
      { kind: "assistant", block: "s-01", phase: "interim", started_at: 9300, text: "Earlier progress step 2" },
    ],
    earlier: 0,
  });
  await T.loadEarlier(wd);
  const singleTurnAfter = T.getThreadTurnNodes(wd);
  assert.equal(singleTurnAfter.length, 1, "still 1 merged coarse turn");
  assert.equal(singleTurnAfter[0], coarseNode, "single coarse .turn node reused in place (no innerHTML teardown)");
  assert.equal(capNodeA.isConnected, true, "existing inner done capsule preserved by DOM identity");
  assert.equal(replyNodeB.isConnected, true, "existing inner reply block B preserved by DOM identity");
  const capTopAfter = capNodeA.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  const replyTopAfter = replyNodeB.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  assert.ok(Math.abs(capTopAfter - capTopBefore) <= 1, "0px drift on capsule inside single coarse turn, got " + (capTopAfter - capTopBefore));
  assert.ok(Math.abs(replyTopAfter - replyTopBefore) <= 1, "0px drift on reply inside single coarse turn, got " + (replyTopAfter - replyTopBefore));
  assert.equal(coarseNode.children[0].classList.contains("is-earlier-entering"), true, "newly prepended segment inside single coarse turn receives .is-earlier-entering");
  assert.equal(capNodeA.classList.contains("is-earlier-entering"), false, "surviving capsule A does NOT replay .is-earlier-entering");
  assert.equal(replyNodeB.classList.contains("is-earlier-entering"), false, "surviving reply B does NOT replay .is-earlier-entering");
  advanceTimers(1200);

  // ─── Test 3b: Single coarse turn prepend with older preceding turns (old.length === 1 && blocks.length > 1) + startST === 0 without earlier-row ───
  T.resetEarlier(wd, (c) => "/api/panes/w-coarse2:p1/earlier?before=" + c, "p:w-coarse2:p1");
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._msgs = [
    { kind: "assistant", block: "work:20100", phase: "interim", started_at: 20100, text: "Coarse tail interim X" },
    { kind: "assistant", phase: "final", started_at: 20200, text: "Coarse tail reply Y" },
  ];
  wd._liveEarlier = 0; // render without .earlier-row first
  wd._redraw();
  wd._liveEarlier = 400; // now earlier becomes available while user sits at scrollTop = 0 without .earlier-row
  wd.scrollTop = 0;
  const coarse2Before = T.getThreadTurnNodes(wd)[0];
  const capX = coarse2Before.children.find((c) => c.classList.contains("tl-capsule"));
  const replyY = coarse2Before.children.find((c) => c.classList.contains("assistant") && !c.classList.contains("is-interim"));
  assert.ok(capX && replyY, "folded interim note capsule X and reply Y exist");
  let resolveCoarse2;
  nextApiResp = () => new Promise((res) => { resolveCoarse2 = res; });
  const pCoarse2 = T.loadEarlier(wd);
  // Even at startST === 0, inserting .earlier-row compensates scrollTop so content does not jump down
  assert.ok(T.findEarlierRow(wd), "earlier-row inserted when loading starts");
  resolveCoarse2({
    messages: [
      ...makeTurnMsgs(15, 2),
      { kind: "user", turn_id: "t-coarse-2", started_at: 20000, text: "User head of coarse turn" },
    ],
    earlier: 100,
  });
  await pCoarse2;
  const coarse2After = T.getThreadTurnNodes(wd);
  assert.equal(coarse2After.length, 3, "2 prepended turns + 1 reused merged coarse turn");
  assert.equal(coarse2After[2], coarse2Before, "single coarse turn reused in place when older turns also prepend");
  assert.equal(capX.isConnected, true, "folded interim capsule X survives across multi-turn single-coarse prepend");
  assert.equal(replyY.isConnected, true, "inner reply block Y survives across multi-turn single-coarse prepend");
  assert.equal(coarse2After[0].classList.contains("is-earlier-entering"), true, "newly prepended preceding turn gets .is-earlier-entering");
  advanceTimers(1200);

  // ─── Test 3c: Active/in-progress single coarse turn keeps top-level .is-interim anchored in place on prepend ───
  T.setState({
    ok: true,
    machines: [],
    agents: [{ pane_id: "w-coarse3:p1", workspace_id: "w-coarse3", name: "wk-c3", kind: "claude", status: "working", is_agent: true, cwd: "/tmp" }],
    shells: [],
  });
  T.setWdPane("w-coarse3:p1");
  T.resetEarlier(wd, (c) => "/api/panes/w-coarse3:p1/earlier?before=" + c, "p:w-coarse3:p1");
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._msgs = [
    { kind: "tool", step_id: "s-30", name: "read", input: "live.go", output: "ok", started_at: 30000 },
    { kind: "assistant", phase: "interim", started_at: 30100, text: "Live interim progress Z" },
  ];
  wd._liveEarlier = 400;
  wd._redraw();
  const coarse3Before = T.getThreadTurnNodes(wd)[0];
  const liveInterimZ = coarse3Before.children.find((c) => c.classList.contains("assistant") && c.classList.contains("is-interim"));
  assert.ok(liveInterimZ, "active turn preserves top-level .is-interim block");
  liveInterimZ._boxHeight = 420;
  liveInterimZ._footprint = 432;
  wd.scrollTop = 0;
  const liveInterimTopBefore = liveInterimZ.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  nextApiResp = async () => ({
    messages: [
      { kind: "user", turn_id: "t-coarse-3", started_at: 29000, text: "In-progress single-turn worker prompt" },
      { kind: "tool", step_id: "s-29", name: "read", input: "pre.go", output: "ok", started_at: 29100 },
    ],
    earlier: 0,
  });
  await T.loadEarlier(wd);
  const coarse3After = T.getThreadTurnNodes(wd);
  assert.equal(coarse3After.length, 1, "still 1 merged active coarse turn");
  assert.equal(coarse3After[0], coarse3Before, "active coarse .turn node reused in place");
  assert.equal(liveInterimZ.isConnected, true, "top-level .is-interim block Z preserved by DOM identity");
  const liveInterimTopAfter = liveInterimZ.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  assert.ok(Math.abs(liveInterimTopAfter - liveInterimTopBefore) <= 1, "0px drift on live .is-interim block, got " + (liveInterimTopAfter - liveInterimTopBefore));
  T.setWdPane("");
  advanceTimers(1200);

  // ─── Test 4: Open / A↔B switch / Warm reopen after display:none scrollTop=0 / Mobile settle + User scroll-up abort ───
  T.setView("calico");
  T.setState({
    ok: true,
    machines: [{ id: "", name: "hub", home: "/tmp", local: true, online: true }],
    agents: [
      { pane_id: "w1:p1", workspace_id: "w1", name: "wk-a", label: "Worker A", kind: "codex", status: "working", is_agent: true, cwd: "/tmp" },
      { pane_id: "w2:p1", workspace_id: "w2", name: "wk-b", label: "Worker B", kind: "claude", status: "working", is_agent: true, cwd: "/tmp" },
    ],
    shells: [],
  });
  T.setSup({
    router: { alive: true, status: "idle", pane_id: "w0:p1", kind: "claude" },
    entries: [],
    workers: [
      { name: "wk-a", label: "Worker A", kind: "codex", cwd: "/tmp", pane_id: "w1:p1", status: "working" },
      { name: "wk-b", label: "Worker B", kind: "claude", cwd: "/tmp", pane_id: "w2:p1", status: "working" },
    ],
  });

  // 4a) Cold open Worker A (docked desktop 1440x900) -> initial SSE patch -> late height growth -> stays pinned at bottom
  viewportWidth = 1440; viewportHeight = 900;
  T.openWorkerDrawer({ worker: "wk-a" });
  const streamA1 = createdStreams[createdStreams.length - 1];
  const msgsA = makeTurnMsgs(1, 10);
  streamA1.emit("patch", { base: 100, from: 100, msgs: msgsA, earlier: 500 });
  flushRAF();
  const distOpenA = wd.scrollHeight - wd.scrollTop - wd.clientHeight;
  assert.ok(distOpenA <= 2, "cold open Worker A lands at bottom, distBottom=" + distOpenA);

  // Late height growth (+180px at t=150ms, +90px at t=450ms) -> bounded bottom pin keeps distBottom <= 2
  T.getThreadTurnNodes(wd)[0].children[0]._boxHeight += 180;
  T.getThreadTurnNodes(wd)[0].children[0]._footprint += 180;
  advanceTimers(250);
  assert.ok((wd.scrollHeight - wd.scrollTop - wd.clientHeight) <= 2, "bottom pin absorbs +180px late height growth");
  T.getThreadTurnNodes(wd)[1].children[0]._boxHeight += 90;
  T.getThreadTurnNodes(wd)[1].children[0]._footprint += 90;
  advanceTimers(400);
  assert.ok((wd.scrollHeight - wd.scrollTop - wd.clientHeight) <= 2, "bottom pin absorbs +90px second late height growth");
  advanceTimers(700);

  // 4b) Close Worker A (simulate Desktop/WebKit display:none resetting scrollTop=0) -> Warm reopen same Worker A!
  T.closeWorkerDrawer({ immediate: true });
  wd.scrollTop = 0; // Browser resets scrollTop to 0 when .side-drawer[hidden] applies display:none
  T.openWorkerDrawer({ worker: "wk-a" });
  const streamA2 = createdStreams[createdStreams.length - 1];
  // Warm reopen fast-path: server sends identical transcript
  streamA2.emit("patch", { base: 100, from: 100, msgs: msgsA, earlier: 500 });
  flushRAF();
  flushRAF();
  const distReopenA = wd.scrollHeight - wd.scrollTop - wd.clientHeight;
  assert.ok(distReopenA <= 2, "warm reopen of same Worker A after display:none scrollTop=0 must pin to bottom, distBottom=" + distReopenA);

  // 4c) Switch A -> B -> A
  T.openWorkerDrawer({ worker: "wk-b" });
  const streamB = createdStreams[createdStreams.length - 1];
  streamB.emit("patch", { base: 200, from: 200, msgs: makeTurnMsgs(20, 9), earlier: 0 });
  flushRAF();
  assert.ok((wd.scrollHeight - wd.scrollTop - wd.clientHeight) <= 2, "switching A -> B pins to bottom");

  T.openWorkerDrawer({ worker: "wk-a" });
  const streamA3 = createdStreams[createdStreams.length - 1];
  streamA3.emit("patch", { base: 100, from: 100, msgs: msgsA, earlier: 500 });
  flushRAF();
  assert.ok((wd.scrollHeight - wd.scrollTop - wd.clientHeight) <= 2, "switching B -> A pins to bottom");

  // 4d) User actively scrolls UP during active bottom pin -> stops pinning immediately, never fights scrollbar!
  wd.scrollTop = Math.max(0, wd.scrollTop - 300);
  wd.dispatch("scroll");
  assert.equal(wd._scrollPin, null, "scrolling up cancels active bottom pin immediately");
  assert.equal(wd._trackedAtBottom, false, "scrolling up sets _trackedAtBottom = false");
  const pinnedUpST = wd.scrollTop;
  T.getThreadTurnNodes(wd)[0].children[0]._boxHeight += 150;
  T.getThreadTurnNodes(wd)[0].children[0]._footprint += 150;
  advanceTimers(1200);
  assert.equal(wd.scrollTop, pinnedUpST, "after user scroll-up, bottom pin never pulls user back down");

  // 4e) Explicit restoreScrollTop (file round-trip) respects saved top instead of bottom pin
  T.closeWorkerDrawer({ immediate: true });
  T.openWorkerDrawer({ worker: "wk-a", restoreScrollTop: 180 });
  flushRAF();
  flushRAF();
  assert.equal(wd.scrollTop, 180, "explicit restoreScrollTop preserves exact reading offset");
  advanceTimers(600);

  // 4f) Mobile 390x844 warm reopen + slide settle -> lands and stays at bottom
  T.closeWorkerDrawer({ immediate: true });
  viewportWidth = 390; viewportHeight = 844;
  wd.scrollTop = 0;
  T.openWorkerDrawer({ worker: "wk-a" });
  flushRAF(); // prep frame
  flushRAF(); // release prep
  advanceTimers(420); // slide settle
  flushRAF();
  const distMobileReopen = wd.scrollHeight - wd.scrollTop - wd.clientHeight;
  assert.ok(distMobileReopen <= 2, "mobile 390x844 warm reopen after slide settle pins to bottom, distBottom=" + distMobileReopen);
  T.getThreadTurnNodes(wd)[0].children[0]._boxHeight += 140;
  T.getThreadTurnNodes(wd)[0].children[0]._footprint += 140;
  advanceTimers(300);
  assert.ok((wd.scrollHeight - wd.scrollTop - wd.clientHeight) <= 2, "mobile post-settle late height growth stays pinned to bottom");
  advanceTimers(900);

  // ─── Test 5: Reconnect does NOT clear _older, and same-transcript full-view applyPatch preserves _older + re-anchors ───
  viewportWidth = 1440; viewportHeight = 900;
  T.closeWorkerDrawer({ immediate: true });
  T.openWorkerDrawer({ worker: "wk-a" });
  const liveS1 = createdStreams[createdStreams.length - 1];
  liveS1.emit("patch", { base: 100, from: 100, msgs: makeTurnMsgs(10, 6), earlier: 500 });
  flushRAF();
  advanceTimers(1200);

  // Scroll up near top and load 1 page of earlier history into _older
  wd.scrollTop = 10;
  wd.dispatch("scroll");
  assert.equal(wd._trackedAtBottom, false, "scrolled up near top");
  nextApiResp = async () => ({ messages: makeTurnMsgs(7, 3), earlier: 200 });
  await T.loadEarlier(wd);
  assert.equal(wd._older.length, 6, "loaded 3 older turns (6 msgs) into _older");
  advanceTimers(1200);

  const anchorBeforeReconnect = T.getThreadTurnNodes(wd)[3].children[0]; // turn 10
  const relTopBeforeReconnect = anchorBeforeReconnect.getBoundingClientRect().top - wd.getBoundingClientRect().top;

  // Simulate background SSE reconnect (same worker/pane): must NOT clear _older and must NOT yank to bottom!
  T.openWorkerDrawerStream({ preserve: true, _isRetry: true });
  assert.equal(wd._older.length, 6, "same-worker retry reconnect must preserve _older");
  assert.equal(wd._trackedAtBottom, false, "background reconnect keeps user scrolled-up state");

  // Server sends full-view reconnect patch whose live base advanced by 2 msgs (1 turn fell off ring buffer) + 1 new turn appended!
  const liveS2 = createdStreams[createdStreams.length - 1];
  const reconnectedLiveMsgs = makeTurnMsgs(11, 6); // turns 11..16 (turn 10 shifted from live to _older!)
  liveS2.emit("patch", { base: 102, from: 102, msgs: reconnectedLiveMsgs, earlier: 520 });
  flushRAF();
  assert.equal(wd._older.length, 8, "applyPatch bridges 2 shifted live msgs into _older without dropping history");
  assert.equal(T.getThreadTurnNodes(wd).length, 10, "all 3 earlier + 1 shifted + 6 live turns preserved (turns 7..16)");
  const relTopAfterReconnect = anchorBeforeReconnect.getBoundingClientRect().top - wd.getBoundingClientRect().top;
  assert.ok(Math.abs(relTopAfterReconnect - relTopBeforeReconnect) <= 1, "scrolled-up reader stays anchored after reconnect full-view patch, drift=" + (relTopAfterReconnect - relTopBeforeReconnect));
  advanceTimers(1200);

  // Genuine transcript replacement (different message at base) MUST reset _older safely
  T.applyPatch(wd, { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "brand-new", text: "Fresh restarted session" }], earlier: 0 });
  assert.equal(wd._older, null, "unrelated restarted transcript resets _older cleanly");

  console.log("ALL_WORKER_DRAWER_SCROLL_RECONCILER_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker drawer scroll reconciler regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_WORKER_DRAWER_SCROLL_RECONCILER_TESTS_OK") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
	t.Log(strings.TrimSpace(string(out)))
}
