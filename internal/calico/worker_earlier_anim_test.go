package calico

import (
	"path/filepath"
	"testing"
)

func TestWorkerEarlierLoadAnimAndAnchorContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS / JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(
    src.includes(".thread > .earlier-row") &&
      src.includes(".earlier-dot") &&
      src.includes(".earlier-dot-core") &&
      src.includes("overflow-anchor: none;") &&
      src.includes("@keyframes earlier-core-breathe") &&
      src.includes("@keyframes earlier-ring-breathe") &&
      src.includes(".thread > .earlier-row.is-idle") &&
      src.includes(".thread > .earlier-row.is-leaving"),
    name + " must define breathing .earlier-row indicator, idle/leaving states, and overflow-anchor: none",
  );
  assert.ok(
    src.includes("@starting-style") &&
      src.includes("@keyframes wd-enter-down") &&
      src.includes(".turn.is-earlier-entering") &&
      src.includes(".turn > .is-earlier-entering") &&
      src.includes("animation: wd-enter-down 440ms cubic-bezier(.22, .61, .36, 1) var(--wd-earlier-delay, 0ms) both;") &&
      src.includes("animation: earlier-core-breathe 2.4s ease-in-out infinite;") &&
      src.includes("animation: earlier-ring-breathe 2.4s cubic-bezier(.22, .61, .36, 1) infinite;"),
    name + " must define @starting-style entry, calm 2.4s breathing dot, and 440ms staggered .is-earlier-entering animation",
  );
  assert.ok(
    src.includes("@media (prefers-reduced-motion: no-preference)") &&
      src.includes("@media (prefers-reduced-motion: reduce)") &&
      src.includes(".turn.is-entering, .turn.is-earlier-entering"),
    name + " must gate motion behind prefers-reduced-motion: no-preference and disable on reduce",
  );
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(
    src.includes("function earlierRowHTML(") &&
      src.includes("function syncEarlierRow(") &&
      src.includes("function capturePrependAnchors(") &&
      src.includes("function markNodeEarlierEntering(") &&
      src.includes("function tlTurnContentKey("),
    name + " must include incremental earlier-row & prepend animation helpers",
  );
}

// ─── 2. Realistic Mini-DOM Harness (Node Identity + Geometry Physics + <template>) ───
let reducedMotion = false;
let timerSeq = 0;
let timers = new Map();
let rafSeq = 0;
let rafs = new Map();
let mockNow = 1000;
let nextApiResp = async () => ({ messages: [], earlier: 0 });
let apiCalls = [];

function makeClassList(initial = "") {
  const set = new Set(String(initial).split(/\s+/).filter(Boolean));
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => {
      const on = f === undefined ? !set.has(c) : !!f;
      if (on) set.add(c);
      else set.delete(c);
      return on;
    },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function parseTopLevelNodes(html) {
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
      let depth = 1;
      let pos = openEnd;
      const re = new RegExp("<(\\/?)" + tag + "\\b[^>]*>", "gi");
      re.lastIndex = pos;
      let m;
      while ((m = re.exec(s))) {
        if (m[1] === "/") depth--;
        else if (!/\/\s*>$/.test(m[0])) depth++;
        if (depth === 0) {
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
      node._footprint = 34; // 28px + 6px effective gap
      const lblM = /<span class="earlier-label">([^<]*)<\/span>/.exec(inner);
      const lbl = makeEl("", "SPAN");
      lbl.classList.add("earlier-label");
      lbl.textContent = lblM ? lblM[1] : "";
      node._qs[".earlier-label"] = lbl;
      const dot = makeEl("", "SPAN");
      dot.classList.add("earlier-dot");
      node._qs[".earlier-dot"] = dot;
    } else if (node.classList.contains("turn")) {
      // Deterministic per-turn height based on turn id / text length
      node._boxHeight = 100 + (inner.length % 40);
      node._footprint = node._boxHeight + 20; // +20px flex gap
    } else {
      node._boxHeight = 40;
      node._footprint = 40;
    }
    out.push(node);
    i = end;
  }
  return out;
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  let _text = "";
  let _html = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 420, clientHeight: 600, scrollWidth: 420,
    offsetWidth: 420,
    get offsetHeight() { return el._boxHeight || 40; },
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
    get scrollHeight() {
      if (el.id === "wd-thread") {
        let sum = 36; // padding top+bottom
        for (const ch of el.children) sum += (ch._footprint || ch._boxHeight || 40);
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
      return _html;
    },
    set innerHTML(v) {
      _html = String(v);
      if (el.tagName === "TEMPLATE") {
        const parsed = parseTopLevelNodes(_html);
        el.content = {
          children: parsed,
          get firstElementChild() { return parsed[0] || null; },
        };
        return;
      }
      for (const old of el.children) { old.parentElement = null; old.parentNode = null; old.isConnected = false; }
      el.children = [];
      for (const n of parseTopLevelNodes(_html)) {
        n.parentElement = el;
        n.parentNode = el;
        n.isConnected = el.isConnected;
        el.children.push(n);
      }
    },
    get outerHTML() { return el._rawOuter || ""; },
    insertAdjacentHTML(pos, html) {
      const parsed = parseTopLevelNodes(html);
      if (pos === "afterbegin") {
        for (let idx = parsed.length - 1; idx >= 0; idx--) {
          const n = parsed[idx];
          n.parentElement = el; n.parentNode = el; n.isConnected = el.isConnected;
          el.children.unshift(n);
        }
      } else {
        for (const n of parsed) {
          n.parentElement = el; n.parentNode = el; n.isConnected = el.isConnected;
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
      node.isConnected = el.isConnected;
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
      el.parentElement = null; el.parentNode = null; el.isConnected = false;
      next.parentElement = p; next.parentNode = p; next.isConnected = p.isConnected;
      p.children[idx] = next;
    },
    remove() {
      const p = el.parentElement;
      if (!p) return;
      const idx = p.children.indexOf(el);
      if (idx >= 0) p.children.splice(idx, 1);
      el.parentElement = null; el.parentNode = null; el.isConnected = false;
    },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) {
      const arr = listeners.get(t);
      if (arr) listeners.set(t, arr.filter((f) => f !== fn));
    },
    dispatch(t, ev = {}) {
      const arr = [...(listeners.get(t) || [])];
      for (const fn of arr) fn({ target: el, ...ev });
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel === ":scope > .earlier-row" || sel === ".earlier-row") {
        return el.children.find((c) => c.classList.contains("earlier-row")) || null;
      }
      if (sel === ".thread-skel" || sel === ".wd-startup-note" || sel === ".wd-startup-fallback") {
        return null;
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
    closest: () => null,
    contains: (n) => n === el || el.children.includes(n),
    focus: () => {}, blur: () => {},
    getBoundingClientRect() {
      if (el.id === "wd-thread") {
        return { top: 60, bottom: 60 + el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
      }
      if (el.parentElement && el.parentElement.id === "wd-thread") {
        const sc = el.parentElement;
        let y = 18; // padding-top
        for (const ch of sc.children) {
          if (ch === el) break;
          y += (ch._footprint || ch._boxHeight || 40);
        }
        const top = 60 + y - sc.scrollTop;
        const h = el._boxHeight || 40;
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

const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms) => { const id = ++timerSeq; timers.set(id, { fn, ms: ms || 0 }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = ++rafSeq; rafs.set(id, fn); return id; },
  cancelAnimationFrame: (id) => { rafs.delete(id); },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1280, innerHeight: 800,
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "earlier-anim-uuid" },
  performance: { now: () => mockNow },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { constructor(u) { this.url = String(u); } addEventListener() {} close() {} },
  fetch: async (url) => {
    apiCalls.push(String(url));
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
    matches: q.includes("prefers-reduced-motion: reduce") ? reducedMotion : q.includes("prefers-reduced-motion: no-preference") ? !reducedMotion : false,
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
    querySelector: (sel) => getEl(sel),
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
    "    drawThread, resetEarlier, loadEarlier, threadMsgs, earlierCursor,\n" +
    "    earlierRowHTML, syncEarlierRow, findEarlierRow, getThreadTurnNodes,\n" +
    "    markNodeEarlierEntering, tlTurnContentKey,\n" +
    "  };\n})();\n",
);
assert.notEqual(patchedApp, appSrc, "failed to hook test exports");
vm.runInContext(patchedApp, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function makeTurnMsgs(startTurn, count) {
  const out = [];
  for (let i = 0; i < count; i++) {
    const n = startTurn + i;
    out.push({ kind: "user", turn_id: "t-" + n, text: "Prompt turn " + n });
    out.push({ kind: "assistant", turn_id: "t-" + n, text: "Assistant reply for turn " + n + " with content." });
  }
  return out;
}

function flushAllTimers() {
  let guard = 0;
  while (timers.size && guard++ < 50) {
    const batch = [...timers.entries()];
    timers.clear();
    for (const [, item] of batch) item.fn();
  }
}

(async () => {
  const wd = getEl("#wd-thread");
  wd.clientHeight = 320;

  // ─── Test A: Initial render with earlierCursor > 0 mounts reserved .earlier-row.is-idle ───
  T.resetEarlier(wd, (c) => "/api/panes/w1:p1/earlier?before=" + c);
  wd._msgs = makeTurnMsgs(10, 4); // turns 10, 11, 12, 13
  wd._liveEarlier = 500;
  wd._redraw = () => T.drawThread(T.threadMsgs(wd), wd, "empty");
  wd._redraw();

  const initialRow = T.findEarlierRow(wd);
  assert.ok(initialRow, "earlierCursor > 0 must mount reserved .earlier-row slot");
  assert.equal(initialRow.classList.contains("is-idle"), true, "initial reserved slot starts .is-idle");
  assert.equal(initialRow.classList.contains("is-loading"), false, "initial reserved slot is not .is-loading");
  assert.equal(initialRow.getAttribute("aria-hidden"), "true", "idle slot is aria-hidden=true");
  assert.ok(initialRow._rawInner.includes('class="earlier-dot"') && initialRow._rawInner.includes('class="earlier-dot-core"'), "earlier-row renders breathing dot markup");
  assert.equal(initialRow.querySelector(".earlier-label").textContent, "加载中…", "zh-CN loading label");

  const existingTurns = T.getThreadTurnNodes(wd);
  assert.equal(existingTurns.length, 4, "4 existing turns rendered");
  const [turn10, turn11, turn12, turn13] = existingTurns;
  assert.ok(!turn10._rawInner.includes("is-task-fold"), "mid-session first turn when earlierCursor > 0 must NOT falsely fold as initial task brief");

  // ─── Test B & C: loadEarlier -> in-place breathing loading state -> prepend ONLY new turns animate + 0px anchor drift ───
  wd.scrollTop = 12; // User scrolled near top (watching turn10 below reserved slot)
  const turn10TopBeforeLoad = turn10.getBoundingClientRect().top;

  let resolvePage1;
  nextApiResp = () => new Promise((res) => { resolvePage1 = res; });
  const p1 = T.loadEarlier(wd);

  // While API is in flight:
  assert.equal(T.findEarlierRow(wd), initialRow, "starting loadEarlier mutates .earlier-row in place (zero DOM rebuild)");
  assert.equal(initialRow.classList.contains("is-loading"), true, "in-flight .earlier-row gets .is-loading");
  assert.equal(initialRow.classList.contains("is-idle"), false, "in-flight .earlier-row clears .is-idle");
  assert.equal(initialRow.getAttribute("aria-busy"), "true", "in-flight .earlier-row sets aria-busy=true");
  assert.equal(initialRow.getAttribute("aria-hidden"), null, "in-flight .earlier-row clears aria-hidden");
  assert.equal(T.getThreadTurnNodes(wd)[0], turn10, "existing turn10 DOM node untouched during loading start");
  assert.equal(turn10.getBoundingClientRect().top, turn10TopBeforeLoad, "0px drift when loading state activates");

  // Resolve Page 1 with turns 7, 8, 9 (and still more earlier: cursor=200)
  wd._oaHistory = [];
  resolvePage1({ messages: makeTurnMsgs(7, 3), earlier: 200 });
  await p1;

  const afterTurns = T.getThreadTurnNodes(wd);
  assert.equal(afterTurns.length, 7, "7 total turns after prepending 3 older turns");
  // Existing nodes preserved by object identity!
  assert.equal(afterTurns[3], turn10, "turn10 preserved in place (same DOM node)");
  assert.equal(afterTurns[4], turn11, "turn11 preserved in place (same DOM node)");
  assert.equal(afterTurns[5], turn12, "turn12 preserved in place (same DOM node)");
  assert.equal(afterTurns[6], turn13, "turn13 preserved in place (same DOM node)");

  // ONLY the 3 newly prepended turns receive .is-earlier-entering with bottom-to-top stagger!
  for (let i = 0; i < 3; i++) {
    assert.equal(afterTurns[i].classList.contains("is-earlier-entering"), true, "new prepended turn[" + i + "] must have .is-earlier-entering");
  }
  assert.equal(afterTurns[2].style.getPropertyValue("--wd-earlier-delay"), "", "closest prepended turn starts immediately (0ms delay)");
  assert.equal(afterTurns[1].style.getPropertyValue("--wd-earlier-delay"), "40ms", "second-closest prepended turn staggers by 40ms");
  assert.equal(afterTurns[0].style.getPropertyValue("--wd-earlier-delay"), "80ms", "third-closest prepended turn staggers by 80ms");
  for (let i = 3; i < 7; i++) {
    assert.equal(afterTurns[i].classList.contains("is-earlier-entering"), false, "existing turn[" + i + "] must NOT get .is-earlier-entering");
    assert.equal(afterTurns[i].classList.contains("is-entering"), false, "existing turn[" + i + "] must NOT replay .is-entering");
  }

  // Exact 0.0px anchor drift!
  const turn10TopAfterPage1 = turn10.getBoundingClientRect().top;
  assert.equal(turn10TopAfterPage1, turn10TopBeforeLoad, "0.0px anchor drift after prepending 3 turns");
  assert.ok(wd._oaHistory.includes("none") && wd.style.overflowAnchor === "", "overflowAnchor temporarily disabled during prepend and restored");

  // Top row returned to idle (since earlier=200 > 0)
  assert.equal(T.findEarlierRow(wd).classList.contains("is-idle"), true, "earlier-row settles back to .is-idle when more pages remain");
  assert.equal(T.findEarlierRow(wd).classList.contains("is-loading"), false, "earlier-row clears .is-loading after page lands");

  // Bubbled animationend from child must NOT prematurely clear .is-earlier-entering; own animationend DOES!
  const newTurn7 = afterTurns[0];
  newTurn7.dispatch("animationend", { target: makeEl("child-dot", "SPAN") });
  assert.equal(newTurn7.classList.contains("is-earlier-entering"), true, "bubbled child animationend must not clear .is-earlier-entering");
  newTurn7.dispatch("animationend", { target: newTurn7 });
  assert.equal(newTurn7.classList.contains("is-earlier-entering"), false, "own animationend clears .is-earlier-entering");
  assert.equal(newTurn7.style.getPropertyValue("--wd-earlier-delay"), "", "own animationend clears --wd-earlier-delay");
  // Failsafe timer cleans remaining turns
  flushAllTimers();
  for (const n of afterTurns) {
    assert.equal(n.classList.contains("is-earlier-entering"), false, "failsafe timer clears .is-earlier-entering cleanly");
  }

  // ─── Test D: Final page (earlier=0) removes .earlier-row offscreen with 0.0px anchor drift ───
  wd.scrollTop = 0;
  const turn7TopBefore = newTurn7.getBoundingClientRect().top;
  nextApiResp = async () => ({ messages: makeTurnMsgs(4, 3), earlier: 0 });
  await T.loadEarlier(wd);
  assert.equal(T.findEarlierRow(wd), null, "final page with tall prepended content removes .earlier-row cleanly offscreen");
  assert.equal(newTurn7.getBoundingClientRect().top, turn7TopBefore, "0.0px anchor drift when final page removes .earlier-row offscreen");
  const finalTurns = T.getThreadTurnNodes(wd);
  assert.equal(finalTurns.length, 10, "10 total turns after page 2");
  assert.ok(finalTurns[0]._rawInner.includes("is-task-fold"), "true session-start turn on final page (earlier=0) folds cleanly as initial task brief");
  assert.equal(finalTurns[3], newTurn7, "turn7 preserved identically");
  assert.equal(finalTurns[0].classList.contains("is-earlier-entering"), true, "page 2 new turn gets .is-earlier-entering");
  assert.equal(newTurn7.classList.contains("is-earlier-entering"), false, "previously loaded turn7 does NOT re-animate");
  flushAllTimers();

  // ─── Test E: Empty page / API error fades .earlier-row out smoothly with ZERO top height collapse ───
  T.resetEarlier(wd, (c) => "/api/panes/w2:p1/earlier?before=" + c);
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._msgs = makeTurnMsgs(20, 4);
  wd._liveEarlier = 100;
  wd._redraw();
  wd.scrollTop = 0;
  const t20 = T.getThreadTurnNodes(wd)[0];
  const t20TopBeforeEmpty = t20.getBoundingClientRect().top;

  nextApiResp = async () => ({ messages: [], earlier: 0 });
  await T.loadEarlier(wd);
  const leavingRow = T.findEarlierRow(wd);
  assert.ok(leavingRow, "empty response must keep .earlier-row slot so top height does not collapse");
  assert.equal(leavingRow.classList.contains("is-leaving"), true, "empty response transitions .earlier-row to .is-leaving");
  assert.equal(leavingRow.classList.contains("is-loading"), false, "empty response clears .is-loading");
  assert.equal(t20.getBoundingClientRect().top, t20TopBeforeEmpty, "0.0px drift (zero upward height collapse) on empty final page");

  // Even after leave timer settles and a subsequent redraw happens while user is still at scrollTop=0, ZERO collapse!
  flushAllTimers();
  wd._redraw();
  assert.ok(T.findEarlierRow(wd), "slot stays preserved while user remains at top (scrollTop <= 80)");
  assert.equal(t20.getBoundingClientRect().top, t20TopBeforeEmpty, "0.0px drift after redraw at top");

  // Once user scrolls down past 80px, redraw cleans up the invisible empty slot offscreen.
  wd.scrollTop = 180;
  wd._redraw();
  assert.equal(T.findEarlierRow(wd), null, "invisible empty slot cleaned up once scrolled offscreen");

  // ─── Test F: Mid-turn slice boundary merges old partial turn while preserving surviving anchor with 0px drift ───
  T.resetEarlier(wd, (c) => "/api/panes/w3:p1/earlier?before=" + c);
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  // Oldest loaded view starts mid-turn (assistant without preceding user) followed by Turn 31 & 32
  wd._msgs = [
    { kind: "assistant", text: "Tail half of sliced turn 30" },
    ...makeTurnMsgs(31, 3),
  ];
  wd._liveEarlier = 300;
  wd._redraw();
  wd.scrollTop = 0;
  const slicedNodes = T.getThreadTurnNodes(wd);
  assert.equal(slicedNodes.length, 4, "partial turn + 3 full turns");
  const survivingTurn31 = slicedNodes[1];
  const turn31TopBefore = survivingTurn31.getBoundingClientRect().top;

  nextApiResp = async () => ({
    messages: [
      ...makeTurnMsgs(28, 2),
      { kind: "user", turn_id: "t-30", text: "Start of sliced turn 30" },
    ],
    earlier: 120,
  });
  await T.loadEarlier(wd);
  const mergedTurns = T.getThreadTurnNodes(wd);
  assert.equal(mergedTurns.length, 6, "turns 28, 29, merged-30, 31, 32, 33");
  assert.equal(mergedTurns[3], survivingTurn31, "surviving turn 31 preserved in DOM across mid-turn merge");
  assert.equal(survivingTurn31.getBoundingClientRect().top, turn31TopBefore, "0.0px anchor drift across mid-turn merge");
  assert.equal(survivingTurn31.classList.contains("is-earlier-entering"), false, "surviving turn 31 never replays entrance anim");
  assert.equal(mergedTurns[0].classList.contains("is-earlier-entering"), true, "prepended turn 28 animates in");
  flushAllTimers();

  // ─── Test G: prefers-reduced-motion: reduce skips .is-earlier-entering while keeping 0px anchor ───
  reducedMotion = true;
  wd.scrollTop = 10;
  const turn28 = mergedTurns[0];
  const turn28TopBefore = turn28.getBoundingClientRect().top;
  nextApiResp = async () => ({ messages: makeTurnMsgs(26, 2), earlier: 0 });
  await T.loadEarlier(wd);
  const rmTurns = T.getThreadTurnNodes(wd);
  assert.equal(rmTurns.length, 8, "2 more turns prepended under reduced-motion");
  assert.equal(turn28.getBoundingClientRect().top, turn28TopBefore, "0.0px anchor drift under reduced-motion");
  for (const n of rmTurns) {
    assert.equal(n.classList.contains("is-earlier-entering"), false, "reduced-motion must NOT add .is-earlier-entering");
  }
  reducedMotion = false;

  // ─── Test H: Bilingual en label updates cleanly on redraw ───
  ctx.CalicoI18n.setLang("en", { persist: false });
  T.resetEarlier(wd, (c) => "/api/panes/w4:p1/earlier?before=" + c);
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._msgs = makeTurnMsgs(40, 3);
  wd._liveEarlier = 200;
  wd._redraw();
  assert.equal(T.findEarlierRow(wd).querySelector(".earlier-label").textContent, "Loading…", "English loading label");
  ctx.CalicoI18n.setLang("zh-CN", { persist: false });

  // ─── Test I: Worker switch mid-flight (resetEarlier generation guard) drops stale response ───
  let resolveStale;
  nextApiResp = () => new Promise((res) => { resolveStale = res; });
  const stalePromise = T.loadEarlier(wd);
  assert.equal(wd._loadingEarlier, true, "loadEarlier armed");
  T.resetEarlier(wd, (c) => "/api/panes/w5:p1/earlier?before=" + c);
  assert.equal(wd._loadingEarlier, false, "resetEarlier clears _loadingEarlier immediately");
  wd._msgs = makeTurnMsgs(90, 2);
  wd._liveEarlier = 0;
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._redraw();
  resolveStale({ messages: makeTurnMsgs(1, 5), earlier: 50 });
  await stalePromise;
  assert.equal(T.getThreadTurnNodes(wd).length, 2, "stale response from previous worker must NOT pollute current worker");

  // ─── Test J: Progressive chunked backfill animates ONLY when user scrolled near top ───
  T.resetEarlier(wd, null);
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  const bigMsgs = makeTurnMsgs(1, 20);
  T.drawThread(bigMsgs, wd, "empty", { tailGroups: 6 });
  assert.equal(wd._chunking, true, "progressive chunking started");
  const beforeChunkTurn = T.getThreadTurnNodes(wd)[0];
  // User scrolls to top mid-backfill -> next chunk animates in with exact scrollTop compensation
  wd.scrollTop = 20;
  const beforeChunkTop = beforeChunkTurn.getBoundingClientRect().top;
  // Trigger the earliest-due backfill timer tick (32ms prependNext, not 900ms scrollPin timer)
  const firstTimerEntry = [...timers.entries()].sort((a, b) => a[1].ms - b[1].ms)[0];
  assert.ok(firstTimerEntry, "backfill timer scheduled");
  timers.delete(firstTimerEntry[0]);
  firstTimerEntry[1].fn();
  const afterBackfillTurns = T.getThreadTurnNodes(wd);
  assert.ok(afterBackfillTurns.length > 6, "backfill prepended chunk turns");
  assert.equal(afterBackfillTurns[0].classList.contains("is-earlier-entering"), true, "near-top backfill chunk gets .is-earlier-entering");
  assert.equal(beforeChunkTurn.classList.contains("is-earlier-entering"), false, "existing tail turn stays un-animated");
  assert.equal(beforeChunkTurn.getBoundingClientRect().top, beforeChunkTop, "0.0px drift during near-top chunk backfill");
  flushAllTimers();

  // ─── Test K: Minimum visible dwell prevents loading blink once indicator became visible, without slowing fast (<190ms) or slow (>=610ms) fetches ───
  function flushMicrotasks() {
    return Promise.resolve().then(() => Promise.resolve()).then(() => Promise.resolve());
  }
  function advanceMockTime(ms) {
    mockNow += ms;
    const due = [...timers.entries()].filter(([, item]) => (item.at || 0) <= mockNow).sort((a, b) => (a[1].at || 0) - (b[1].at || 0));
    for (const [id, item] of due) {
      if (!timers.has(id)) continue;
      timers.delete(id);
      item.fn();
    }
  }
  // Wrap setTimeout so new timers record their scheduled deadline against mockNow for Test K
  const origSetTimeout = ctx.setTimeout;
  ctx.setTimeout = (fn, ms) => {
    const id = ++timerSeq;
    timers.set(id, { fn, ms: ms || 0, at: mockNow + (ms || 0) });
    return id;
  };
  T.resetEarlier(wd, (c) => "/api/panes/w-dwell:p1/earlier?before=" + c);
  wd._sig = ""; wd._blocks = null; wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd._msgs = makeTurnMsgs(50, 4);
  wd._liveEarlier = 600;
  wd._redraw();
  wd.scrollTop = 10;
  const t50 = T.getThreadTurnNodes(wd)[0];
  const t50Top0 = t50.getBoundingClientRect().top;

  // K1: Fast manual fetch (80ms < 190ms) -> commits immediately (0ms artificial dwell)
  let resolveFast;
  nextApiResp = () => new Promise((res) => { resolveFast = res; });
  const pFast = T.loadEarlier(wd);
  mockNow += 80;
  resolveFast({ messages: makeTurnMsgs(48, 2), earlier: 400 });
  await pFast;
  assert.equal(T.getThreadTurnNodes(wd).length, 6, "fast <190ms fetch commits immediately with zero dwell");
  assert.equal(t50.getBoundingClientRect().top, t50Top0, "0.0px drift on fast fetch");
  flushAllTimers();

  // K2: Medium manual fetch (230ms: 40ms past 190ms anti-flash) -> holds calmly for remaining 380ms dwell, then commits with 0px drift
  const t48 = T.getThreadTurnNodes(wd)[0];
  wd.scrollTop = 10;
  const t48Top0 = t48.getBoundingClientRect().top;
  let resolveMed;
  nextApiResp = () => new Promise((res) => { resolveMed = res; });
  let medSettled = false;
  const pMed = T.loadEarlier(wd).then(() => { medSettled = true; });
  mockNow += 230;
  resolveMed({ messages: makeTurnMsgs(46, 2), earlier: 200 });
  await flushMicrotasks();
  assert.equal(medSettled, false, "medium 230ms fetch holds for calm min visible dwell instead of blinking for 40ms");
  assert.equal(T.findEarlierRow(wd).classList.contains("is-loading"), true, "indicator remains calmly in .is-loading during dwell");
  assert.equal(T.getThreadTurnNodes(wd).length, 6, "turns not prematurely prepended mid-dwell");
  advanceMockTime(300); // visible 340ms < 420ms -> still holding
  await flushMicrotasks();
  assert.equal(medSettled, false, "still holding at 340ms visible (<420ms)");
  advanceMockTime(100); // visible 440ms >= 420ms -> commits cleanly
  await pMed;
  assert.equal(medSettled, true, "medium fetch commits cleanly after 420ms min visible dwell");
  assert.equal(T.getThreadTurnNodes(wd).length, 8, "2 older turns prepended after dwell");
  assert.equal(t48.getBoundingClientRect().top, t48Top0, "0.0px drift after dwell commit");
  flushAllTimers();

  // K3: Slow manual fetch (680ms: already visible 490ms >= 420ms) -> commits immediately (0ms extra wait)
  let resolveSlow;
  nextApiResp = () => new Promise((res) => { resolveSlow = res; });
  const pSlow = T.loadEarlier(wd);
  mockNow += 680;
  resolveSlow({ messages: makeTurnMsgs(44, 2), earlier: 100 });
  await pSlow;
  assert.equal(T.getThreadTurnNodes(wd).length, 10, "slow >=610ms fetch commits immediately with 0ms extra wait");
  flushAllTimers();

  // K4: Worker switch mid-dwell cancels dwell immediately without polluting next worker
  let resolveSwitchDwell;
  nextApiResp = () => new Promise((res) => { resolveSwitchDwell = res; });
  const pSwitchDwell = T.loadEarlier(wd);
  mockNow += 240;
  resolveSwitchDwell({ messages: makeTurnMsgs(42, 2), earlier: 0 });
  await flushMicrotasks();
  assert.equal(wd._loadingEarlier, true, "waiting in dwell before worker switch");
  T.resetEarlier(wd, (c) => "/api/panes/w-next:p1/earlier?before=" + c);
  await pSwitchDwell;
  assert.equal(T.getThreadTurnNodes(wd).length, 10, "worker switch mid-dwell cleanly cancels without applying stale page");

  // K5: prefers-reduced-motion: reduce skips dwell even on medium 230ms fetch
  reducedMotion = true;
  wd._liveEarlier = 100;
  wd._redraw();
  let resolveReducedMed;
  nextApiResp = () => new Promise((res) => { resolveReducedMed = res; });
  const pReducedMed = T.loadEarlier(wd);
  mockNow += 230;
  resolveReducedMed({ messages: makeTurnMsgs(40, 2), earlier: 0 });
  await pReducedMed;
  assert.equal(T.getThreadTurnNodes(wd).length, 6, "reduced-motion commits immediately without artificial dwell");
  for (const n of T.getThreadTurnNodes(wd)) {
    assert.equal(n.classList.contains("is-earlier-entering"), false, "reduced-motion skips .is-earlier-entering on medium fetch");
  }
  reducedMotion = false;
  ctx.setTimeout = origSetTimeout;

  console.log("worker earlier load anim & anchor contracts ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker earlier load anim test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
