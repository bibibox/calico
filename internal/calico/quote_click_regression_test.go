package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestQuoteClickSelectionAndInPlacePatchRegression guards P0 + P2 for desktop
// quote button reliability:
//   - P0: active DOM text selection must never swallow clicks on .re-btn[data-re].
//   - P2a: streaming / content updates to a Calico message reuse .say, .msg.assistant,
//     .msg-acts, and .re-btn in place instead of replacing the entire row.
//   - P2b: foot/meta transitions in promoteCalicoNodeInPlace (pin, claps,
//     msg-more-btn, copy-open, decision receipt, cont) reuse .msg-acts and
//     .re-btn in place with zero forced reflow.
//   - P2c: snapshot window shifts before the next renderSuper fall back to the latest
//     rendered entries cache via findChatEntryById instead of silently failing.
func TestQuoteClickSelectionAndInPlacePatchRegression(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const rootDir = process.argv[1];
const appSrc = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);

// ─── 1. Static contracts (web/app.js) ───
{
  const name = "web/app.js", src = appSrc;
  const reClickIdx = src.indexOf('closest?.(".re-btn[data-re]")');
  assert.ok(reClickIdx > 0, name + ": .re-btn[data-re] click delegate missing");
  const reClickBlock = src.slice(reClickIdx, reClickIdx + 600);
  assert.ok(!reClickBlock.includes("getSelection"), name + ": P0 .re-btn click delegate must not guard on window.getSelection()");
  assert.ok(reClickBlock.includes("findChatEntryById("), name + ": P2 .re-btn click delegate must resolve entries via findChatEntryById");

  // All helpers must be hoisted function declarations (zero TDZ risk)
  for (const fn of [
    "findChatEntryById",
    "findCalicoFootEl",
    "patchCalicoActsInPlace",
    "patchCalicoFootInPlace",
    "patchCalicoContentInPlace",
  ]) {
    const fnRe = new RegExp("function\\s+" + fn + "\\s*\\(");
    assert.match(src, fnRe, name + ": " + fn + " must be a hoisted function declaration");
    const constRe = new RegExp("const\\s+" + fn + "\\s*=");
    assert.ok(!constRe.test(src), name + ": " + fn + " must not be a const arrow");
  }

  // Zero forced reflow reads inside in-place patch helpers
  const patchStart = src.indexOf("function patchCalicoActsInPlace(");
  const patchEnd = src.indexOf("function promoteCalicoNodeInPlace(");
  assert.ok(patchStart > 0 && patchEnd > patchStart, name + ": in-place patch helper slice not found");
  const helperBlock = src.slice(patchStart, patchEnd);
  for (const layoutProp of ["offsetWidth", "offsetHeight", "clientWidth", "clientHeight", "scrollHeight", "getBoundingClientRect", "getComputedStyle"]) {
    assert.ok(!helperBlock.includes(layoutProp), name + ": in-place patch helpers must not trigger forced reflow via " + layoutProp);
  }
}

// ─── 2. Minimal DOM + VM Harness ───
const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
function unescAttr(s) {
  return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}
function escAttr(s) {
  return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, ">");
}
function camelToDataAttr(prop) {
  return "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
}

class TextNode {
  constructor(text) {
    this.nodeType = 3;
    this.textContent = String(text ?? "");
    Object.defineProperty(this, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
  }
  get outerHTML() { return this.textContent; }
  [Symbol.for("nodejs.util.inspect.custom")]() { return "<TextNode " + JSON.stringify(this.textContent.slice(0, 40)) + ">"; }
}

let threadReplaceChildCalls = 0;

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = tag === "#fragment" ? 11 : 1;
    this.tagName = String(tag).toUpperCase();
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
      _tdNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.open = false;
    this._value = "";
    this.scrollTop = 0;
    this.scrollHeight = 1400;
    this.scrollLeft = 0;
    this.clientWidth = 1000;
    this.clientHeight = 680;
    this.offsetWidth = 1000;
    this.offsetHeight = 680;
    this.offsetParent = {};
    this._styleProps = new Map();
    const self = this;
    this.style = {
      opacity: "", transform: "", transition: "", top: "", overflow: "", cssText: "",
      setProperty(k, v) { self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) { self._styleProps.delete(k); },
    };
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); },
      remove: (...cs) => { for (const c of cs) self._classes.delete(c); self._syncClassAttr(); },
      toggle: (c, f) => {
        const on = f === undefined ? !self._classes.has(c) : !!f;
        if (on) self._classes.add(c); else self._classes.delete(c);
        self._syncClassAttr();
        return on;
      },
      contains: (c) => self._classes.has(c),
      toString: () => [...self._classes].join(" "),
    };
    this.dataset = new Proxy({}, {
      get(_, prop) { return typeof prop === "string" ? self._attrs.get(camelToDataAttr(prop)) : undefined; },
      set(_, prop, val) { self._attrs.set(camelToDataAttr(prop), String(val)); return true; },
      deleteProperty(_, prop) { self._attrs.delete(camelToDataAttr(prop)); return true; },
      has(_, prop) { return typeof prop === "string" && self._attrs.has(camelToDataAttr(prop)); },
    });
    if (id) this.setAttribute("id", id);
    if (this.tagName === "TEMPLATE") this.content = new DomNode("#fragment");
  }
  get isConnected() {
    let cur = this;
    while (cur) {
      if (cur === rootEl || cur === bodyEl) return true;
      cur = cur.parentNode;
    }
    return false;
  }
  get value() { return this._value; }
  set value(v) { this._value = String(v ?? ""); }
  _syncClassAttr() {
    const s = [...this._classes].join(" ");
    if (s) this._attrs.set("class", s);
    else this._attrs.delete("class");
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return this._attrs.get("class") || ""; }
  set className(v) {
    this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean));
    this._syncClassAttr();
  }
  get title() { return this._attrs.get("title") || ""; }
  set title(v) { this._attrs.set("title", String(v)); }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.childNodes;
    const i = cs.indexOf(this);
    for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
    return null;
  }
  contains(node) {
    let cur = node;
    while (cur) { if (cur === this) return true; cur = cur.parentNode; }
    return false;
  }
  setAttribute(k, v) {
    k = String(k); v = String(v);
    if (k === "class") { this.className = v; return; }
    if (k === "hidden") { this.hidden = true; this._attrs.set(k, v); return; }
    if (k === "disabled") { this.disabled = true; this._attrs.set(k, v); return; }
    this._attrs.set(k, v);
  }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(k) { return this._attrs.has(k); }
  removeAttribute(k) {
    if (k === "class") this._classes.clear();
    if (k === "hidden") this.hidden = false;
    if (k === "disabled") this.disabled = false;
    this._attrs.delete(k);
  }
  appendChild(node) {
    if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.appendChild(ch); return node; }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  append(...nodes) { for (const n of nodes) if (n != null) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.insertBefore(ch, ref); return node; }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) return this.appendChild(node);
    node.parentNode = this;
    this.childNodes.splice(idx, 0, node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; }
    return node;
  }
  replaceChild(fresh, old) {
    if (this.id === "super-thread") threadReplaceChildCalls++;
    const idx = this.childNodes.indexOf(old);
    if (idx < 0) return old;
    if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
    fresh.parentNode = this;
    old.parentNode = null;
    this.childNodes[idx] = fresh;
    return old;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  get textContent() { return this.childNodes.map((c) => c.textContent).join(""); }
  set textContent(v) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    if (v !== "" && v != null) this.appendChild(new TextNode(String(v)));
  }
  get innerHTML() { return this.childNodes.map((c) => c.outerHTML).join(""); }
  set innerHTML(html) {
    const target = this.tagName === "TEMPLATE" ? this.content : this;
    for (const c of target.childNodes) c.parentNode = null;
    target.childNodes = [];
    parseHtmlInto(target, String(html || ""));
  }
  get outerHTML() {
    const tag = this.tagName.toLowerCase();
    let attrs = "";
    for (const [k, v] of this._attrs) attrs += " " + k + '="' + escAttr(v) + '"';
    if (VOID_TAGS.has(this.tagName)) return "<" + tag + attrs + ">";
    return "<" + tag + attrs + ">" + this.innerHTML + "</" + tag + ">";
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    this._listeners.get(type).push(fn);
  }
  removeEventListener(type, fn) {
    const ls = this._listeners.get(type);
    if (!ls) return;
    const i = ls.indexOf(fn);
    if (i >= 0) ls.splice(i, 1);
  }
  dispatch(type, ev = {}) {
    const e = {
      type, target: ev.target || this, currentTarget: this, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {}, composedPath: () => [ev.target || this], ...ev,
    };
    for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
    return e;
  }
  focus() { doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = bodyEl; }
  getAnimations() { return []; }
  getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 }; }
  matches(sel) { return String(sel).split(",").some((p) => matchSimple(this, p.trim())); }
  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) { if (cur.matches(sel)) return cur; cur = cur.parentElement; }
    return null;
  }
  querySelectorAll(sel) {
    const parts = String(sel).split(",").map((s) => s.trim()).filter(Boolean);
    const out = [];
    const walk = (node) => {
      for (const ch of node.childNodes) {
        if (ch.nodeType !== 1) continue;
        if (parts.some((p) => matchComplex(ch, p, this))) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
}

function parseHtmlInto(parent, html) {
  const stack = [parent];
  const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9-]+)\s*>|<([a-zA-Z0-9-]+)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html))) {
    const cur = stack[stack.length - 1];
    if (m[5] !== undefined) cur.appendChild(new TextNode(m[5]));
    else if (m[1]) {
      const closeTag = m[1].toUpperCase();
      for (let i = stack.length - 1; i > 0; i--) { if (stack[i].tagName === closeTag) { stack.length = i; break; } }
    } else if (m[2]) {
      const el = new DomNode(m[2]);
      const attrStr = m[3] || "";
      const are = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
      let am;
      while ((am = are.exec(attrStr))) el.setAttribute(am[1], unescAttr(am[2] ?? am[3] ?? am[4] ?? ""));
      cur.appendChild(el);
      if (!m[4] && !VOID_TAGS.has(el.tagName)) stack.push(el);
    }
  }
}
function matchSimple(el, sel) {
  if (!sel) return false;
  sel = sel.replace(/^:scope\s*/, "");
  if (!sel || sel === "*") return true;
  if (sel.includes(":not(")) {
    const m = sel.match(/^(.*?):not\(([^)]+)\)(.*)$/);
    if (m) return matchSimple(el, (m[1] + m[3]).trim() || "*") && !matchSimple(el, m[2].trim());
  }
  let rest = sel;
  const tagM = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
  if (tagM) { if (el.tagName !== tagM[1].toUpperCase()) return false; rest = rest.slice(tagM[0].length); }
  const idRe = /#([a-zA-Z0-9_-]+)/g;
  let im;
  while ((im = idRe.exec(rest))) if (el.id !== im[1]) return false;
  rest = rest.replace(idRe, "");
  const attrRe = /\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g;
  let am;
  while ((am = attrRe.exec(rest))) {
    const k = am[1], want = am[2] ?? am[3] ?? am[4];
    if (!el._attrs.has(k)) return false;
    if (want !== undefined && el._attrs.get(k) !== want) return false;
  }
  rest = rest.replace(attrRe, "");
  const clsRe = /\.([a-zA-Z0-9_-]+)/g;
  let cm;
  while ((cm = clsRe.exec(rest))) if (!el._classes.has(cm[1])) return false;
  return true;
}
function matchComplex(el, sel, root) {
  const s = sel.trim();
  if (s.startsWith(":scope >")) return el.parentNode === root && matchSimple(el, s.slice(8).trim());
  const toks = s.split(/\s+/).filter(Boolean);
  if (toks.length === 1) return matchSimple(el, toks[0]);
  if (!matchSimple(el, toks[toks.length - 1])) return false;
  let cur = el.parentElement;
  for (let i = toks.length - 2; i >= 0; i--) {
    if (toks[i] === ">") continue;
    let ok = false;
    while (cur) { if (matchSimple(cur, toks[i])) { ok = true; cur = cur.parentElement; break; } cur = cur.parentElement; }
    if (!ok) return false;
  }
  return true;
}

const byId = new Map();
const bySel = new Map();
const rootEl = new DomNode("HTML");
const bodyEl = new DomNode("BODY");
rootEl.appendChild(bodyEl);
const getEl = (sel) => {
  const m = /^#([a-zA-Z0-9_-]+)$/.exec(sel);
  if (m) {
    const id = m[1];
    if (!byId.has(id)) {
      const tag = id.endsWith("-input") || id === "input" ? "TEXTAREA" : id.endsWith("-composer") || id === "composer" ? "FORM" : "DIV";
      const n = new DomNode(tag, id);
      byId.set(id, n);
      bodyEl.appendChild(n);
    }
    return byId.get(id);
  }
  if (!bySel.has(sel)) bySel.set(sel, new DomNode("DIV"));
  return bySel.get(sel);
};

const appEl = getEl("#app");
const vCalico = getEl("#v-calico");
const scroller = new DomNode("DIV");
scroller.className = "viewer chatbg";
const superThread = getEl("#super-thread");
const superWorking = getEl("#super-working");
const crewEl = getEl("#crew");
appEl.appendChild(vCalico);
vCalico.appendChild(crewEl);
vCalico.appendChild(scroller);
scroller.appendChild(superThread);
scroller.appendChild(superWorking);

const reDraft = getEl("#re-draft");
reDraft.hidden = true;
const reWho = new DomNode("SPAN"); reWho.className = "re-who";
const reText = new DomNode("SPAN"); reText.className = "re-t";
const reCancel = new DomNode("BUTTON");
reDraft.append(reWho, reText, reCancel);

for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  const ta = getEl(inputSel);
  const sendBtn = new DomNode("BUTTON"); sendBtn.className = "send";
  const filesDiv = new DomNode("DIV"); filesDiv.className = "files";
  const attachBtn = new DomNode("BUTTON"); attachBtn.className = "attach";
  const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file");
  f.append(ta, sendBtn, filesDiv, attachBtn, fileIn);
}
for (const id of ["#super-search", "#calico-menu", "#file-view", "#thread-drawer", "#worker-drawer"]) {
  getEl(id).hidden = true;
}

const docListeners = new Map();
const doc = {
  documentElement: rootEl,
  body: bodyEl,
  hidden: false,
  activeElement: bodyEl,
  hasFocus: () => true,
  createElement: (tag) => new DomNode(tag),
  createDocumentFragment: () => new DomNode("#fragment"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel.startsWith("#") && !sel.includes(" ")) return getEl(sel);
    const hit = rootEl.querySelector(sel);
    return hit || getEl(sel);
  },
  querySelectorAll: (sel) => rootEl.querySelectorAll(sel),
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = {
      type, target: ev.target || bodyEl, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {}, composedPath: () => [ev.target || bodyEl], ...ev,
    };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

let selectionText = "";
const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
  crypto: { randomUUID: () => "quote-click-test-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: !selectionText, toString: () => selectionText }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setSup: (s, opts) => { sup = normSup(s, opts); }, setOlder: (a) => { older = a; }, renderSuper, setReply, getReplyTo: () => replyTo, findChatEntryById, resetCachedHydration, setHydratedFlag: (v) => { hydratedFromCache = v; } };\n})();"
);
topicFixture.install(ctx);
vm.runInNewContext(topicFixture.instrument(instrumented), ctx, { filename: "web/app.js" });
const T = ctx.__test;
T.setView("calico");

const baseAt = "2026-12-01T08:00:00Z";
const at2 = "2026-12-01T08:01:00Z";
const at3 = "2026-12-01T08:02:00Z";

const e1 = { id: "e1", role: "calico", text: "第一段输出内容，方便测试文本选区和引用。", at: baseAt, options: ["方案 A", "方案 B"] };
const e2 = { id: "e2", role: "calico", text: "紧接着的第二条回复。", at: at2 };
T.setSup({
  router: { status: "idle", alive: true },
  entries: [e1, e2],
  workers: [],
  pending: [{ id: "e1", summary: "选方案", options: ["方案 A", "方案 B"] }],
  pinned: [],
});
T.renderSuper({ force: true });

const row0 = superThread.querySelector('.msg.assistant[data-id="e1"]').closest(".say");
const msg0 = row0.querySelector(".msg.assistant");
const acts0 = msg0.querySelector(".msg-acts");
const reBtn0 = acts0.querySelector('.re-btn[data-re="e1"]');
const copyBtn0 = acts0.querySelector('[data-copy="e1"]');
const clapBtn0 = acts0.querySelector('.clap-btn[data-clap="e1"]');
const pinBtn0 = acts0.querySelector('.pin-btn[data-pin="e1"]');
const pinBtnE2 = superThread.querySelector('.msg.assistant[data-id="e2"] .pin-btn[data-pin="e2"]');
assert.ok(row0 && msg0 && acts0 && reBtn0 && copyBtn0 && clapBtn0 && pinBtn0 && pinBtnE2, "initial Calico row & action buttons must render");

// ─── P0: Active text selection must NOT swallow .re-btn click ───
selectionText = "测试文本选区";
const svgChild = reBtn0.querySelector("svg") || reBtn0;
const clickEv = doc.dispatch("click", { target: svgChild, button: 0 });
assert.equal(clickEv.defaultPrevented, true, "P0: click on .re-btn must be handled even when text is selected");
assert.equal(reDraft.hidden, false, "P0: #re-draft must open immediately with active text selection");
assert.equal(T.getReplyTo()?.entry, "e1", "P0: replyTo must target e1");
assert.equal(T.getReplyTo()?.mode, "quote");
assert.ok(reText.textContent.includes("第一段输出内容"), "P0: #re-draft preview text populated");
selectionText = "";
T.setReply(null);
assert.equal(reDraft.hidden, true);

// ─── P2a: Streaming body update reuses .say, .msg.assistant, .msg-acts, and .re-btn in place ───
msg0.classList.add("show-time");
threadReplaceChildCalls = 0;
const e1Streamed = { ...e1, text: "第一段输出内容，方便测试文本选区和引用。\n\n第二段流式追加内容。" };
T.setSup({
  router: { status: "working", alive: true },
  entries: [e1Streamed, e2],
  workers: [],
  pending: [{ id: "e1", summary: "选方案", options: ["方案 A", "方案 B"] }],
  pinned: [],
});
T.renderSuper();

assert.equal(threadReplaceChildCalls, 0, "P2a: streaming text update must NOT replaceChild the .say row");
const rowAfterStream = superThread.querySelector('.msg.assistant[data-id="e1"]').closest(".say");
const msgAfterStream = rowAfterStream.querySelector(".msg.assistant");
const actsAfterStream = msgAfterStream.querySelector(".msg-acts");
const reBtnAfterStream = actsAfterStream.querySelector('.re-btn[data-re="e1"]');
assert.equal(rowAfterStream === row0, true, "P2a: .say row reused in place on streaming update");
assert.equal(msgAfterStream === msg0, true, "P2a: .msg.assistant reused in place on streaming update");
assert.equal(actsAfterStream === acts0, true, "P2a: .msg-acts reused in place on streaming update");
assert.equal(reBtnAfterStream === reBtn0, true, "P2a: .re-btn DOM node stays identical across streaming update");
assert.equal(actsAfterStream.querySelector('[data-copy="e1"]') === copyBtn0, true, "P2a: copy button reused");
assert.equal(actsAfterStream.querySelector('.clap-btn[data-clap="e1"]') === clapBtn0, true, "P2a: clap button reused");
assert.equal(actsAfterStream.querySelector('.pin-btn[data-pin="e1"]') === pinBtn0, true, "P2a: pin button reused");
assert.equal(msgAfterStream.classList.contains("show-time"), true, "P2a: runtime .show-time class preserved");
assert.ok(msgAfterStream.textContent.includes("第二段流式追加内容"), "P2a: updated body content rendered");
// Clicking the original preserved reBtn0 reflects the latest streamed text
doc.dispatch("click", { target: reBtn0, button: 0 });
assert.equal(reDraft.hidden, false);
assert.ok(reText.textContent.includes("第二段流式追加内容"), "P2a: clicking reused reBtn0 quotes updated streamed text");
T.setReply(null);

// ─── P2b: Foot & meta transitions in promoteCalicoNodeInPlace reuse .msg-acts and .re-btn ───
// 1) Pin + Claps + Copy-Open + Decision settled -> all mutate in place without recreating .re-btn
const e1Meta = {
  ...e1Streamed,
  claps: 4,
  source_url: "https://example.com/thread/42",
  source_label: "Example",
  copy_open: true,
  pick: { state: "picked", text: "方案 A", at: at2 },
};
T.setSup({
  router: { status: "idle", alive: true },
  entries: [e1Meta, e2],
  workers: [],
  pending: [],
  pinned: [{ id: "e1", at: baseAt, summary: "s", role: "calico" }],
});
T.renderSuper();
assert.equal(threadReplaceChildCalls, 0, "P2b-1: meta transitions perform 0 row replaceChild");
assert.equal(msg0.querySelector(".msg-acts") === acts0, true, "P2b-1: .msg-acts reused across pin/clap/copy-open/receipt update");
assert.equal(msg0.querySelector('.re-btn[data-re="e1"]') === reBtn0, true, "P2b-1: .re-btn reused across pin/clap/copy-open/receipt update");
assert.equal(acts0.querySelector('.pin-btn[data-pin="e1"]') === pinBtn0, true, "P2b-1: pin button reused and toggled on in place");
assert.ok(pinBtn0.classList.contains("on"), "P2b-1: pin button toggled on in place");
assert.equal(pinBtn0.getAttribute("aria-pressed"), "true");
assert.equal(clapBtn0.dataset.claps, "4", "P2b-1: clap count updated in place");
assert.ok(acts0.querySelector(".copy-open-btn"), "P2b-1: copy-open button inserted in place");
assert.equal(row0.querySelector(".pin-eyebrow .pin-ind") !== null, true, "P2b-1: pin eyebrow inserted on .say row above avatar/msg");
assert.equal(msg0.querySelector(".pin-ind") === null, true, "P2b-1: pin indicator lifted out of .msg.assistant");
assert.ok(msg0.querySelector(".reply-receipt"), "P2b-1: decision card settled into receipt");

// 2) Multi-message thread growth keeps bare .msg-acts (zero .msg-foot / .thread-entry) and reuses .msg-acts, .re-btn & .msg-more-btn in place
const e3Reply1 = { id: "e3", role: "user", text: "第一条跟进", at: at2, re: { entry: "e1", who: "Calico", text: e1Meta.text } };
const e4Reply2 = { id: "e4", role: "calico", text: "收到跟进", at: at3, re: { entry: "e3", who: "你", text: "第一条跟进" } };
T.setSup({
  router: { status: "idle", alive: true },
  entries: [e1Meta, e3Reply1, e4Reply2],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper();
assert.equal(msg0.querySelector(".msg-acts") === acts0, true, "P2b-2: .msg-acts reused when thread state & unpin change");
assert.equal(msg0.querySelector('.re-btn[data-re="e1"]') === reBtn0, true, "P2b-2: .re-btn reused when thread state & unpin change");
assert.equal(pinBtn0.classList.contains("on"), false, "P2b-2: pin button toggled off in place");

// Under Plan A, e4 renders bare .msg-acts with .msg-more-btn (no .msg-foot or .thread-entry)
const rowE4 = superThread.querySelector('.msg.assistant[data-id="e4"]').closest(".say");
const msgE4 = rowE4.querySelector(".msg.assistant");
const actsE4 = msgE4.querySelector(".msg-acts");
const reBtnE4 = actsE4.querySelector('.re-btn[data-re="e4"]');
assert.equal(msgE4.querySelector(".msg-foot") === null, true, "P2b-2: Plan A removes .msg-foot wrapper");
assert.equal(msgE4.querySelector(".thread-entry") === null, true, "P2b-2: Plan A removes bottom .thread-entry bar");
assert.ok(actsE4.querySelector('.msg-more-btn[data-root="e1"]'), "P2b-2: e4's ··· knows its topic");

// Add another reply e5 to e4 -> e4 preserves exact .msg-acts & .re-btn in place with zero wrap/unwrap churn
const e5Reply3 = { id: "e5", role: "user", text: "继续追问", at: "2026-12-01T08:03:00Z", re: { entry: "e4", who: "Calico", text: e4Reply2.text } };
T.setSup({
  router: { status: "idle", alive: true },
  entries: [e1Meta, e3Reply1, e4Reply2, e5Reply3],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper();
assert.equal(msgE4.querySelector(".msg-foot") === null, true, "P2b-3: e4 stays unwrapped without .msg-foot");
assert.equal(msgE4.querySelector(".msg-acts") === actsE4, true, "P2b-3: preserves exact .msg-acts node");
assert.equal(msgE4.querySelector('.re-btn[data-re="e4"]') === reBtnE4, true, "P2b-3: preserves exact .re-btn node");
assert.ok(actsE4.querySelector(".msg-more-btn"), "P2b-3: .msg-more-btn stays intact in place");

// Remove e5 -> e4 still preserves exact .msg-acts & .re-btn in place
T.setSup({
  router: { status: "idle", alive: true },
  entries: [e1Meta, e3Reply1, e4Reply2],
  workers: [],
  pending: [],
  pinned: [],
});
T.renderSuper();
assert.equal(msgE4.querySelector(".msg-foot") === null, true, "P2b-4: e4 stays unwrapped without .msg-foot");
assert.equal(msgE4.querySelector(".msg-acts") === actsE4, true, "P2b-4: preserves exact .msg-acts node");
assert.equal(msgE4.querySelector('.re-btn[data-re="e4"]') === reBtnE4, true, "P2b-4: preserves exact .re-btn node");
assert.ok(actsE4.querySelector(".msg-more-btn"), "P2b-4: .msg-more-btn stays intact in place");

// ─── P2c: Snapshot window switch before next renderSuper falls back to last rendered entries cache ───
// Simulate a new 200-entry snapshot arriving (with skipSpill=true) where e1 slid out before renderSuper runs.
T.setOlder([]);
T.setSup({
  router: { status: "idle", alive: true },
  entries: [{ id: "e300", role: "calico", text: "新窗口消息", at: "2026-12-01T09:00:00Z" }],
  workers: [],
  pending: [],
  pinned: [],
}, { skipSpill: true });
// Do NOT call renderSuper() yet: DOM still displays e1's reBtn0!
assert.equal(T.findChatEntryById("e1")?.id, "e1", "P2c: findChatEntryById must hit _lastRenderedSuperEntries fallback");
doc.dispatch("click", { target: reBtn0, button: 0 });
assert.equal(reDraft.hidden, false, "P2c: clicking .re-btn during snapshot window boundary opens #re-draft via cache fallback");
assert.equal(T.getReplyTo()?.entry, "e1");
T.setReply(null);

// resetCachedHydration clears the rendered cache so pre-auth cache entries never leak
T.setHydratedFlag(true);
T.resetCachedHydration();
assert.equal(T.findChatEntryById("e1"), null, "P2c: resetCachedHydration must clear rendered entries cache");

console.log("OK: quote click P0 + P2 regression checks passed");
`
	out, err := runTopicNodeScript(t, "", jsTest, root)
	if err != nil {
		t.Fatalf("quote click regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: quote click P0 + P2 regression checks passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
