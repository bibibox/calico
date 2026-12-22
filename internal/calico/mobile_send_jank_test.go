package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileSendJankAndKeyboardFocusJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs")).readWebAppJS(process.argv[1]);
const cssSrc = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs")).readWebAppCSS(process.argv[1]);

// ─── 1. Static CSS & JS Guardrail Contracts ───
assert.ok(
  /@property\s+--vtop\s*\{[\s\S]*?inherits:\s*false;[\s\S]*?initial-value:\s*0px;/.test(cssSrc),
  "--vtop must register as non-inheriting @property with computationally independent initial-value",
);
assert.ok(
  /@property\s+--vh\s*\{[\s\S]*?inherits:\s*false;[\s\S]*?initial-value:\s*100%;/.test(cssSrc),
  "--vh must register as non-inheriting @property with computationally independent initial-value",
);
assert.ok(
  cssSrc.includes(".app.kb-flip-open .main { overflow: visible; clip-path: inset(0 0 -100vh 0); }"),
  "kb-flip-open must clip top/sides via clip-path while leaving bottom open for GPU lift",
);
assert.ok(
  /@media\s*\(max-width:\s*760px\),\s*\(pointer:\s*coarse\)\s*\{[\s\S]*?\.cbox,\s*\.td-cbox,\s*\.composer textarea,\s*\.td-ta\s*\{\s*transition:\s*none;\s*\}/.test(cssSrc),
  "mobile/coarse composers must disable non-composited border-color/box-shadow focus transitions",
);
assert.ok(
  cssSrc.includes("transform: translate3d(0, var(--vtop, 0px), 0);"),
  "coarse pointer .app must translate via GPU translate3d(0, var(--vtop, 0px), 0)",
);
assert.ok(
  /\.composer\s*\{[^}]*contain:\s*layout style;/.test(cssSrc) && !/\.composer\s*\{[^}]*contain:\s*[^;]*paint/.test(cssSrc),
  ".composer must isolate layout/style containment without paint clipping (#super-jump / .pending-list stay visible)",
);
assert.ok(
  /\.send\s*\{[^}]*touch-action:\s*manipulation;/.test(cssSrc),
  ".send button must declare touch-action: manipulation to prevent mobile double-tap delay",
);
const cssNoComments = cssSrc.replace(/\/\*[\s\S]*?\*\//g, "");
assert.ok(
  !/#super-thread\s*>\s*\.(?:say|mine|event)[^{]*\{[^}]*content-visibility:\s*auto/.test(cssNoComments),
  "#super-thread direct rows must NEVER use content-visibility: auto",
);
assert.ok(
  !/\.app\s*\{[^}]*transition[^;]*height/.test(cssNoComments),
  ".app must NEVER animate height via CSS transition (would trigger per-frame reflow)",
);
assert.ok(
  cssNoComments.includes(".super-search[hidden]")
    && cssNoComments.includes("transition-behavior: allow-discrete")
    && cssNoComments.includes(".super-search:where([hidden], [data-closing])")
    && /@starting-style\s*\{[\s\S]*?\.ss-card\s*\{/.test(cssNoComments),
  ".super-search must use compositor @starting-style + allow-discrete + [data-closing] entry/exit motion",
);
assert.ok(
  appSrc.includes('window.visualViewport?.addEventListener("resize", scheduleSetVH);')
    && appSrc.includes('window.visualViewport?.addEventListener("scroll", scheduleSetVH);')
    && appSrc.includes('addEventListener("resize", scheduleSetVH);'),
  "visualViewport resize/scroll and window resize must coalesce through scheduleSetVH (rAF)",
);

// ─── 2. Minimal DOM + Forced-Reflow-Tracking VM Harness ───
const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
function unescAttr(s) {
  return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}
function escAttr(s) {
  return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}
function camelToDataAttr(prop) {
  return "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
}

let layoutDirty = false;
let trackReflow = false;
let forcedReflows = [];

class TextNode {
  constructor(text) { this.nodeType = 3; this.textContent = String(text ?? ""); this.parentNode = null; }
  get outerHTML() { return this.textContent; }
}

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = tag === "#fragment" ? 11 : 1;
    this.tagName = String(tag).toUpperCase();
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.open = false;
    this.value = "";
    this._scrollTop = 0;
    this._scrollHeight = 12000;
    this._scrollHeightReads = 0;
    this._scrollTopWrites = 0;
    this.scrollLeft = 0;
    this.clientWidth = 390;
    this.clientHeight = 700;
    this.offsetWidth = 390;
    this.offsetHeight = 700;
    this.offsetParent = {};
    this.isConnected = true;
    this._rect = { top: 780, bottom: 812, left: 340, right: 372, width: 32, height: 32 };
    this._styleProps = new Map();
    this._styleWrites = 0;
    this._heightWrites = 0;
    this._blurCount = 0;
    this._focusCount = 0;
    const self = this;
    let _height = "";
    let _marginBottom = "";
    this.style = {
      get height() { return _height; },
      set height(v) {
        _height = String(v);
        self._heightWrites++;
        if (trackReflow) layoutDirty = true;
      },
      get marginBottom() { return _marginBottom; },
      set marginBottom(v) {
        _marginBottom = String(v);
        if (trackReflow) layoutDirty = true;
      },
      opacity: "",
      transform: "",
      transition: "",
      willChange: "",
      top: "",
      overflow: "",
      setProperty(k, v) {
        self._styleWrites++;
        self._styleProps.set(k, String(v));
        if (trackReflow) layoutDirty = true;
      },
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
  get scrollTop() { return this._scrollTop; }
  set scrollTop(v) {
    this._scrollTopWrites++;
    if (trackReflow && layoutDirty) {
      forcedReflows.push("set:scrollTop@" + (this.id || this.className || this.tagName));
      layoutDirty = false;
    }
    this._scrollTop = v;
  }
  get scrollHeight() {
    this._scrollHeightReads++;
    if (trackReflow && layoutDirty) {
      forcedReflows.push("get:scrollHeight@" + (this.id || this.className || this.tagName));
      layoutDirty = false;
    }
    return this._scrollHeight;
  }
  set scrollHeight(v) { this._scrollHeight = v; }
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
    if (k === "hidden") { this.hidden = true; return; }
    this._attrs.set(k, v);
  }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(k) { return this._attrs.has(k); }
  removeAttribute(k) {
    if (k === "class") this._classes.clear();
    if (k === "hidden") this.hidden = false;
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
      type,
      target: this,
      currentTarget: this,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
      ...ev,
    };
    for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
    return e;
  }
  dispatchEvent(e) { return this.dispatch(e.type, e); }
  requestSubmit() { this.dispatch("submit"); }
  focus() { this._focusCount++; doc.activeElement = this; }
  blur() { this._blurCount++; if (doc.activeElement === this) doc.activeElement = doc.body; }
  getBoundingClientRect() { return this._rect; }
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

// Wire #app > #v-calico > .viewer.chatbg > #super-thread and composers.
const appEl = getEl("#app");
const vCalico = getEl("#v-calico");
const scroller = new DomNode("DIV");
scroller.className = "viewer chatbg";
const superThread = new DomNode("DIV", "super-thread");
superThread.className = "thread";
byId.set("super-thread", superThread);
scroller.appendChild(superThread);
vCalico.appendChild(scroller);
appEl.appendChild(vCalico);

for (const id of [
  "login", "login-error", "login-tip", "conn", "herdr-status",
  "nav-calico", "nav-auto", "nav-devices", "nav-prefs", "nav-queue", "nav-unread",
  "super-working", "crew", "router-kind", "router-status", "router-queue", "router-ctx", "router-model",
  "super-jump", "super-jump-badge", "pending-wrap", "pending-bar", "pending-list",
  "super-composer", "super-input", "re-draft", "t-machine", "t-kind", "t-model", "t-effort",
  "calico-threads-list", "notes-pane", "file-view", "thread-drawer", "worker-drawer",
  "td-composer", "td-input", "td-send", "td-body", "td-list",
  "wd-composer", "wd-input", "wd-send", "wd-thread", "wd-log",
  "composer", "input", "x-composer", "x-input",
  "v-auto", "v-devices", "v-prefs", "v-ext", "v-file", "detail", "viewer", "screen", "log", "thread",
  "jump", "gone", "live", "super-search", "super-search-btn", "super-search-card", "super-search-input",
  "super-search-clear", "super-search-close", "super-search-meta", "super-search-panel",
  "super-search-head", "super-search-list", "super-search-hint", "lightbox", "toasts", "sheet",
]) getEl("#" + id);

// Wire #super-search > #super-search-card > input / panel / list / close
{
  const ssWrap = getEl("#super-search");
  const ssCard = getEl("#super-search-card");
  ssWrap.appendChild(ssCard);
  ssCard.appendChild(getEl("#super-search-input"));
  ssCard.appendChild(getEl("#super-search-meta"));
  ssCard.appendChild(getEl("#super-search-clear"));
  ssCard.appendChild(getEl("#super-search-close"));
  const ssPanel = getEl("#super-search-panel");
  ssPanel.hidden = true;
  ssPanel.appendChild(getEl("#super-search-head"));
  ssPanel.appendChild(getEl("#super-search-list"));
  ssCard.appendChild(ssPanel);
  ssCard.appendChild(getEl("#super-search-hint"));
}

for (const [formSel, inputSel, sendSel] of [
  ["#super-composer", "#super-input", ""],
  ["#td-composer", "#td-input", "#td-send"],
  ["#wd-composer", "#wd-input", "#wd-send"],
  ["#composer", "#input", ""],
  ["#x-composer", "#x-input", ""],
]) {
  const f = getEl(formSel);
  const inp = getEl(inputSel);
  const cbox = new DomNode("DIV");
  cbox.className = "cbox";
  cbox.appendChild(inp);
  const sendBtn = sendSel ? getEl(sendSel) : new DomNode("BUTTON");
  sendBtn.className = "send";
  const files = new DomNode("DIV"); files.className = "files";
  const att = new DomNode("BUTTON"); att.className = "attach";
  const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file");
  cbox.appendChild(files);
  cbox.appendChild(att);
  cbox.appendChild(sendBtn);
  f.appendChild(cbox);
  f.appendChild(fileIn);
}
getEl("#re-draft").appendChild(new DomNode("BUTTON"));
getEl("#super-jump").appendChild(getEl("#super-jump-badge"));
getEl("#super-jump").hidden = true;
getEl("#super-jump-badge").hidden = true;
getEl("#super-working").hidden = true;
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#super-search").hidden = true;
getEl("#lightbox").open = false;

const docListeners = new Map();
const winListeners = new Map();
const doc = {
  body: bodyEl,
  documentElement: rootEl,
  hidden: false,
  activeElement: bodyEl,
  hasFocus: () => true,
  createElement: (tag) => new DomNode(tag),
  createDocumentFragment: () => new DomNode("#fragment"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes(".")) return getEl(sel);
    const hit = bodyEl.querySelector(sel);
    if (hit) return hit;
    if (sel.includes(".msg[data-id") || sel.includes(".event[data-id")) return null;
    return getEl(sel);
  },
  querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
  addEventListener: (t, fn) => { (docListeners.get(t) || docListeners.set(t, []).get(t)).push(fn); },
  removeEventListener: () => {},
  dispatch: (t, ev = {}) => { for (const fn of [...(docListeners.get(t) || [])]) fn({ type: t, ...ev }); },
};

let liveES = null;
class FakeEventSource {
  constructor() { this.readyState = 1; this.ls = {}; liveES = this; }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  emit(t, data) { for (const fn of (this.ls[t] || [])) fn({ data: JSON.stringify(data) }); }
  close() { this.readyState = 2; }
}

const vvListeners = new Map();
const fakeVV = {
  width: 390,
  height: 844,
  offsetTop: 0,
  addEventListener: (t, fn) => { (vvListeners.get(t) || vvListeners.set(t, []).get(t)).push(fn); },
  dispatch: (t) => { for (const fn of (vvListeners.get(t) || [])) fn({}); },
};

let rafQueue = [];
let rafSeq = 1;
const flushRAF = () => {
  const q = rafQueue.splice(0);
  layoutDirty = false;
  for (const item of q) if (!item.canceled) item.fn(Date.now());
};

const fetchCalls = [];
let modelsCalls = 0;
let saySeq = 1;
let mockReducedMotion = false;
let mockNarrow = true;
const ctx = vm.createContext({
  console, setTimeout, clearTimeout,
  setInterval: () => 0, clearInterval: () => {},
  performance: { now: () => Date.now() },
  Date, Math, JSON, Map, Set, WeakMap, Promise, RegExp, Array, Object, Number, String, Boolean, Error,
  URLSearchParams, Uint8Array, TextEncoder, atob, AbortController,
  Event: class Event { constructor(t, opts = {}) { this.type = t; this.cancelable = !!opts.cancelable; } },
  Blob: class { constructor(parts, opts) { this.parts = parts; this.type = opts?.type; } },
  URL: { createObjectURL: () => "blob:x", revokeObjectURL: () => {} },
  // Simulate iOS Safari < 26.2 (no field-sizing: content) to verify zero-reflow grow() empty reset too!
  CSS: { escape: (s) => String(s), supports: () => false },
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  EventSource: FakeEventSource,
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  crypto: { randomUUID: () => "uuid-mobile-jank-" + (saySeq++) },
  navigator: { platform: "iPhone", userAgent: "iPhone Safari", clipboard: null },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
  history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
  innerWidth: 390,
  innerHeight: 844,
  visualViewport: fakeVV,
  document: doc,
  matchMedia: (q) => ({
    matches: /prefers-reduced-motion:\s*reduce/.test(q)
      ? mockReducedMotion
      : /max-width:\s*760px|pointer:\s*coarse|hover:\s*none/.test(q)
        ? mockNarrow
        : false,
    addEventListener() {},
  }),
  addEventListener: (t, fn) => { (winListeners.get(t) || winListeners.set(t, []).get(t)).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: (ev) => { for (const fn of (winListeners.get(ev.type) || [])) fn(ev); },
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const item of rafQueue) if (item.id === id) item.canceled = true; },
  fetch: async (url, init) => {
    const u = String(url);
    fetchCalls.push(u);
    if (u.startsWith("/api/models")) { modelsCalls++; return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ models: [] }) }; }
    if (u.startsWith("/api/super/say")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entry: "e" + (500 + saySeq) }) };
    if (u.startsWith("/api/session")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true }) };
    if (u.startsWith("/api/super")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [] }) };
    if (u.startsWith("/api/state")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, agents: [], shells: [], machines: [] }) };
    if (u.startsWith("/api/hubs")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ hubs: [] }) };
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ sessions: [], files: [] }) };
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__T = {",
  "    setSup: (s) => { sup = normSup(s); },",
  "    renderSuper: (o) => renderSuper(o),",
  "    setView: (v) => { view = v; },",
  "    grow: (el) => grow(el),",
  "    isVVTransitioning: () => vvTransitioning,",
  "    isKbFlipActive: () => isKbFlipActive(),",
  "    setFakeActiveJump: () => { activeJump = { seq: ScrollController.beginProgrammatic(), id: 'e45', phase: 'settling', timer: 0, raf: 0, deadline: Date.now() + 2000 }; },",
  "    hasActiveJump: () => !!activeJump,",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const mkEntry = (n, role, text) => ({
  id: "e" + n,
  role,
  text,
  at: new Date(Date.UTC(2026, 10, 28, 10, Math.floor(n / 60), n % 60)).toISOString(),
});

(async () => {
  await wait(30);
  flushRAF();
  const T = ctx.__T;
  T.setView("calico");
  bodyEl.classList.add("show-main");

  const entries = [];
  for (let i = 1; i <= 200; i++) entries.push(mkEntry(i, i % 2 ? "user" : "calico", "消息 #" + i));
  T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
  T.renderSuper({ force: true });
  flushRAF();

  const superInput = getEl("#super-input");
  const superForm = getEl("#super-composer");
  const sendBtn = superForm.querySelector(".send");
  assert.ok(sendBtn, ".send button exists");

  // ─── Test A: Tapping ↑ (.send) while focused keeps focus & prevents iOS keyboard dismiss ───
  superInput.focus();
  superInput.value = "第一句：点上箭头不应关闭输入法";
  superInput.style.height = "96px";
  const blursBefore = superInput._blurCount;
  const shReadsBeforeGrow = superInput._scrollHeightReads;
  const modelsBefore = modelsCalls;
  fetchCalls.length = 0;

  sendBtn.dispatch("touchstart", { touches: [{ identifier: 1, clientX: 356, clientY: 796 }] });
  const te = sendBtn.dispatch("touchend", { changedTouches: [{ identifier: 1, clientX: 358, clientY: 798 }] });
  assert.equal(te.defaultPrevented, true, "touchend on .send while input focused MUST preventDefault to keep iOS keyboard open");
  assert.equal(doc.activeElement, superInput, "focus must remain on #super-input after tapping .send");
  assert.equal(superInput._blurCount, blursBefore, "tapping .send must trigger 0 blur events on #super-input");
  assert.equal(superInput.value, "", "textarea cleared synchronously on tap send");
  assert.equal(superInput.style.height, "", "empty textarea height reset directly via style.height=''");
  assert.equal(superInput._scrollHeightReads, shReadsBeforeGrow, "grow() empty reset must perform 0 scrollHeight reads");
  assert.equal(superThread.querySelectorAll(".mine").length, 101, "optimistic user bubble rendered immediately");

  await wait(30);
  assert.equal(modelsCalls, modelsBefore, "default dispatch sendSuper must NOT block on /api/models");
  assert.ok(fetchCalls.includes("/api/super/say"), "/api/super/say posted immediately");

  // Desktop mousedown also preserves focus.
  const md = sendBtn.dispatch("mousedown", { clientX: 356, clientY: 796 });
  assert.equal(md.defaultPrevented, true, "mousedown on .send while input focused preserves focus");

  // Dragging finger away (>14px) cancels tap send cleanly.
  superInput.value = "滑动取消不应发送";
  const sayCountBeforeDrag = fetchCalls.filter((u) => u === "/api/super/say").length;
  sendBtn.dispatch("touchstart", { touches: [{ identifier: 2, clientX: 356, clientY: 796 }] });
  sendBtn.dispatch("touchmove", { touches: [{ identifier: 2, clientX: 356, clientY: 760 }] });
  const teDrag = sendBtn.dispatch("touchend", { changedTouches: [{ identifier: 2, clientX: 356, clientY: 760 }] });
  assert.equal(teDrag.defaultPrevented, false, "dragged touch must NOT preventDefault or accidentally send");
  assert.equal(superInput.value, "滑动取消不应发送", "dragged touch keeps draft intact");
  assert.equal(fetchCalls.filter((u) => u === "/api/super/say").length, sayCountBeforeDrag, "dragged touch sends 0 requests");

  // Tapping .send when input is NOT focused does NOT intercept touchend.
  superInput.blur();
  sendBtn.dispatch("touchstart", { touches: [{ identifier: 3, clientX: 356, clientY: 796 }] });
  const teBlurred = sendBtn.dispatch("touchend", { changedTouches: [{ identifier: 3, clientX: 356, clientY: 796 }] });
  assert.equal(teBlurred.defaultPrevented, false, "touchend when input is unfocused lets native click handle submit");

  // ─── Test B: Keyboard open (shrink) -> 20-frame keyboard dismiss storm: 0 forced reflows & 0 :root thrash ───
  scroller.scrollHeight = 12000;
  scroller.clientHeight = 700;
  scroller.scrollTop = 11300; // at bottom (dist=0)
  const rootWritesAtStartB = rootEl._styleWrites;

  // Open keyboard: 844 -> 508 (shrink)
  trackReflow = true;
  forcedReflows = [];
  layoutDirty = false;
  fakeVV.height = 508;
  fakeVV.offsetTop = 0;
  fakeVV.dispatch("resize");
  flushRAF(); // Frame 1: setVH read -> write #app height + scroller negative margin hold (0 post-write reflows!)
  assert.equal(forcedReflows.length, 0, "keyboard shrink setVH must perform 0 forced reflows; got " + JSON.stringify(forcedReflows));
  assert.equal(appEl.style.height, "508px", "#app height tracks visualViewport shrink");
  assert.equal(scroller.style.marginBottom, "-336px", "open FLIP holds pre-shrink scroller height via negative marginBottom");
  assert.equal(superThread.style.transform, "", "#super-thread must NEVER be transformed during keyboard FLIP");
  assert.equal(rootEl._styleWrites, rootWritesAtStartB, "keyboard open must perform 0 :root inline style writes");

  // Finish open FLIP (Frame 2 starts glide -> wait > 240ms -> final rAF settles) -> atomically clears marginBottom/transform and commits scrollTop
  flushRAF(); // Frame 2: starts synchronized rAF glide
  await wait(260);
  flushRAF(); // Final frame: p >= 1 -> clearKbFlip({ flushVH: true })
  scroller.clientHeight = 364;
  assert.equal(scroller.style.marginBottom, "", "open FLIP clears scroller marginBottom on settle");
  assert.equal(scroller.style.transform, "", "open FLIP clears scroller transform on settle");
  assert.equal(scroller.scrollTop, 11636, "bottom-pinned scroller atomically commits exact post-shrink scrollTop on settle");
  assert.equal(superInput.style.getPropertyValue("--vh"), "508px", "consumer --vh syncs cleanly to 508px after open FLIP settles");
  assert.equal(rootEl._styleWrites, rootWritesAtStartB, "mobile --vh settle must perform 0 :root inline style writes");

  // Run 20-frame keyboard dismiss storm (508 -> 844, offsetTop 28 -> 0)
  const rootWritesBefore = rootEl._styleWrites;
  const scReadsBefore = scroller._scrollHeightReads;
  const scWritesBefore = scroller._scrollTopWrites;
  forcedReflows = [];
  layoutDirty = false;

  const rendersBeforeDismiss = superThread._calicoPatchStats.renders;
  for (let f = 1; f <= 20; f++) {
    const p = f / 20;
    const ease = 1 - Math.pow(1 - p, 3);
    fakeVV.height = Math.round(508 + (844 - 508) * ease);
    fakeVV.offsetTop = f < 20 ? Math.round(28 * (1 - ease)) : 0;
    fakeVV.dispatch("resize");
    fakeVV.dispatch("scroll");
    ctx.dispatchEvent({ type: "resize" });
    flushRAF();
    if (f === 10) {
      assert.equal(T.isVVTransitioning(), true, "multi-frame keyboard dismiss marks vvTransitioning");
      // Mid-dismiss background SSE arrives -> must defer until dismiss settles!
      liveES.emit("super", {
        router: { status: "working", alive: true },
        entries: [...entries, mkEntry(201, "calico", "键盘收起中途到达的 SSE")],
        workers: [],
        pending: [],
        pinned: [],
      });
      flushRAF();
      assert.equal(superThread._calicoPatchStats.renders, rendersBeforeDismiss, "background SSE defers during multi-frame keyboard dismiss");
    }
  }

  assert.equal(forcedReflows.length, 0, "20-frame keyboard dismiss must trigger 0 forced reflows; got " + JSON.stringify(forcedReflows));
  assert.equal(rootEl._styleWrites, rootWritesBefore, "20-frame keyboard dismiss must perform 0 :root --vh/--vtop writes during animation");
  assert.equal(scroller._scrollHeightReads, scReadsBefore, "20-frame dismiss setVH must perform 0 scrollHeight reads");
  assert.equal(scroller._scrollTopWrites, scWritesBefore, "20-frame dismiss setVH must perform 0 scrollTop writes (relies on native clamp)");
  assert.equal(appEl.style.height, "844px", "#app height lands at exact 844px");
  assert.equal(appEl.style.getPropertyValue("--vtop"), "0px", "#app --vtop lands at 0px");

  // After settle (~140ms), consumer --vh syncs ONCE (0 :root writes!) and deferred SSE flushes cleanly!
  await wait(170);
  flushRAF();
  assert.equal(T.isVVTransitioning(), false, "vvTransitioning clears after settle");
  assert.equal(superInput.style.getPropertyValue("--vh"), "844px", "consumer --vh syncs cleanly to 844px after settle");
  assert.equal(rootEl._styleWrites, rootWritesBefore, "mobile post-settle --vh sync performs 0 :root inline style writes");
  assert.equal(superThread._calicoPatchStats.renders, rendersBeforeDismiss + 1, "deferred SSE flushes once after keyboard settles");
  assert.ok(superThread.querySelector('.msg[data-id="e201"]'), "deferred SSE message e201 rendered after settle");
  assert.equal(superForm.style.transform, "", "20-frame progressive dismiss leaves 0 residual transform on #super-composer");
  assert.equal(superForm.style.transition, "", "20-frame progressive dismiss leaves 0 residual transition on #super-composer");

  // ─── Test C: Bidirectional Pure GPU FLIP Keyboard Open & Dismiss Animation (0 forced reflows, 0 InfiniteIntRect) ───
  const KB_CURVE = "transform 240ms cubic-bezier(0.32, 0.72, 0, 1)";
  const parseTY = (tr) => {
    const m = /translate3d\(0(?:px)?,\s*(-?[\d.]+)px,\s*0(?:px)?\)/.exec(String(tr || ""));
    return m ? Number(m[1]) : NaN;
  };

  // C1: Discrete keyboard OPEN (844 -> 508, delta=-336) while bottom-pinned
  scroller.scrollHeight = 12000;
  scroller.clientHeight = 700;
  scroller.scrollTop = 11300;
  forcedReflows = [];
  layoutDirty = false;
  const rootWritesC1 = rootEl._styleWrites;
  fakeVV.height = 508;
  fakeVV.offsetTop = 0;
  fakeVV.dispatch("resize");
  flushRAF(); // Frame 1: #app height=508, composer +336px, viewport-sized scroller holds -336px marginBottom
  assert.equal(forcedReflows.length, 0, "discrete keyboard open Frame 1 must perform 0 forced reflows; got " + JSON.stringify(forcedReflows));
  assert.equal(appEl.style.height, "508px");
  assert.equal(appEl.classList.contains("kb-flip-open"), true, "keyboard open relaxes clip via .kb-flip-open during lift");
  assert.equal(superForm.style.transition, "none");
  assert.equal(superForm.style.transform, "translate3d(0, 336px, 0)", "composer starts +336px down for GPU lift");
  assert.equal(scroller.style.marginBottom, "-336px", "scroller holds pre-shrink height via negative marginBottom");
  assert.equal(scroller.style.transform, "translate3d(0, 0px, 0)", "scroller starts at 0px for synchronized upward GPU lift");
  assert.equal(superThread.style.transform, "", "#super-thread must NEVER be transformed (avoids 20k+ px layer repaint)");

  flushRAF(); // Frame 2: synchronized rAF glide begins immediately on Frame 2 (no CSS transform transition on scroller!)
  assert.equal(forcedReflows.length, 0, "discrete keyboard open Frame 2 must perform 0 forced reflows; got " + JSON.stringify(forcedReflows));
  assert.equal(scroller.style.transition, "none", "scroller must NOT use CSS transform transition (prevents Blink InfiniteIntRect paint)");
  assert.equal(superThread.style.transform, "", "#super-thread stays untransformed during glide");
  const f2BarY = parseTY(superForm.style.transform);
  const f2ScY = parseTY(scroller.style.transform);
  assert.ok(f2BarY > 0 && f2BarY < 336, "composer advances smoothly on Frame 2, got " + superForm.style.transform);
  assert.ok(f2ScY < 0 && f2ScY > -336, "scroller advances smoothly upward on Frame 2, got " + scroller.style.transform);
  assert.ok(Math.abs((f2BarY - f2ScY) - 336) < 0.1, "composer and scroller stay in pixel lockstep (" + f2BarY + " - " + f2ScY + ")");

  // Mid-FLIP consumer --vh stays deferred until FLIP completes (0 mid-animation :root writes!)
  assert.equal(rootEl._styleWrites, rootWritesC1, "mid-FLIP performs 0 :root inline style writes");

  // User touchstart on scroller settles open FLIP immediately, atomically committing scrollTop & flushing consumer --vh
  scroller.dispatch("touchstart");
  assert.equal(T.isKbFlipActive(), false, "touchstart on scroller settles active kbFlip immediately");
  assert.equal(superForm.style.transform, "", "open FLIP clears composer transform on settle");
  assert.equal(superForm.style.transition, "", "open FLIP clears composer transition on settle");
  assert.equal(scroller.style.transform, "", "open FLIP clears scroller transform on settle");
  assert.equal(scroller.style.marginBottom, "", "open FLIP clears scroller marginBottom on settle");
  assert.equal(scroller.scrollTop, 11636, "open FLIP atomically commits exact pinScrollTop on settle");
  assert.equal(appEl.classList.contains("kb-flip-open"), false, "open FLIP removes .kb-flip-open on settle");
  assert.equal(superInput.style.getPropertyValue("--vh"), "508px", "deferred consumer --vh flushes on settle");
  assert.equal(rootEl._styleWrites, rootWritesC1, "settle performs 0 :root inline style writes");
  scroller.dispatch("touchend");

  // Wait past vvSettleTimer so next discrete jump is not treated as rapid multi-frame burst
  await wait(160);
  flushRAF();

  // C2: Discrete keyboard DISMISS (508 -> 844, delta=+336) while bottom-pinned
  scroller.scrollHeight = 12000;
  scroller.clientHeight = 364;
  scroller.scrollTop = 11636;
  forcedReflows = [];
  layoutDirty = false;
  fakeVV.height = 844;
  fakeVV.offsetTop = 28;
  fakeVV.dispatch("resize");
  flushRAF(); // Frame 1: #app height=844, composer & scroller jump to -336px
  assert.equal(forcedReflows.length, 0, "discrete keyboard dismiss Frame 1 must perform 0 forced reflows; got " + JSON.stringify(forcedReflows));
  assert.equal(appEl.style.height, "844px");
  assert.equal(superForm.style.transition, "none");
  assert.equal(superForm.style.transform, "translate3d(0, -336px, 0)", "composer starts -336px up for GPU slide-down");
  assert.equal(scroller.style.transition, "none");
  assert.equal(scroller.style.transform, "translate3d(0, -336px, 0)", "bottom-pinned scroller starts -336px up in lockstep");
  assert.equal(superThread.style.transform, "", "#super-thread stays untransformed on dismiss");

  flushRAF(); // Frame 2: synchronized rAF glide begins
  assert.equal(scroller.style.transition, "none", "dismiss scroller uses rAF glide (no CSS transform transition)");
  const d2BarY = parseTY(superForm.style.transform);
  const d2ScY = parseTY(scroller.style.transform);
  assert.ok(d2BarY < 0 && d2BarY > -336, "dismiss composer glides toward 0, got " + superForm.style.transform);
  assert.ok(Math.abs(d2BarY - d2ScY) < 0.1, "dismiss composer and scroller stay in lockstep");

  // Follow-up iOS visualViewport.scroll (offsetTop 28 -> 0, height unchanged) must NOT cancel the dismiss glide!
  fakeVV.offsetTop = 0;
  fakeVV.dispatch("scroll");
  flushRAF();
  assert.equal(T.isKbFlipActive(), true, "offsetTop-only scroll settle must not abort active dismiss FLIP");

  // Re-focusing an input mid-dismiss immediately cancels inline transform/transition with 0 residue!
  doc.dispatch("focusin", { target: superInput });
  assert.equal(T.isKbFlipActive(), false, "focusin mid-dismiss settles active FLIP immediately");
  assert.equal(superForm.style.transform, "", "focusin mid-dismiss clears composer transform immediately");
  assert.equal(superForm.style.transition, "", "focusin mid-dismiss clears composer transition immediately");
  assert.equal(scroller.style.transform, "", "focusin mid-dismiss clears scroller transform immediately");

  // C3: Dismiss when scrolled UP in history (scrollTop=5000) moves composer ONLY via pure CSS GPU transition + clamps >360px
  await wait(160);
  fakeVV.height = 400;
  fakeVV.dispatch("resize");
  flushRAF();
  flushRAF();
  scroller.dispatch("touchstart");
  scroller.dispatch("touchend");
  await wait(160);

  scroller.clientHeight = 256;
  scroller.scrollTop = 5000; // far from bottom -> native clamping won't shift scroller
  fakeVV.height = 844; // +444px -> clamped to 360px!
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "translate3d(0, -360px, 0)", "large jump clamped to max 360px");
  assert.equal(scroller.style.transform, "", "scrolled-up scroller must NOT translate during dismiss");
  assert.equal(superThread.style.transform, "", "scrolled-up thread must NOT translate during dismiss");
  flushRAF();
  assert.equal(superForm.style.transition, KB_CURVE, "bars-only FLIP uses pure CSS compositor transition");
  superForm.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(superForm.style.transform, "");

  // C3b: Short conversation (content fits inside pre-shrink viewport) moves composer ONLY (never flies short chat off screen)
  await wait(160);
  scroller.scrollHeight = 700;
  scroller.clientHeight = 700;
  scroller.scrollTop = 0;
  superThread.offsetTop = 0;
  superThread.offsetHeight = 160;
  fakeVV.height = 508;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "translate3d(0, 336px, 0)", "short conversation still lifts composer smoothly");
  assert.equal(scroller.style.transform, "", "short conversation scroller must NOT translate when messages stay above keyboard");
  assert.equal(scroller.style.marginBottom, "", "short conversation must NOT apply negative marginBottom");
  flushRAF();
  superForm.dispatch("transitionend", { propertyName: "transform" });
  await wait(160);
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  flushRAF();
  superForm.dispatch("transitionend", { propertyName: "transform" });
  scroller.scrollHeight = 12000;
  scroller.clientHeight = 700;
  scroller.scrollTop = 11300;
  superThread.offsetHeight = 12000;

  // C3c: Rapid dismiss mid-open-FLIP reverses smoothly from current visual offset (no bogus -336px snap!)
  await wait(160);
  fakeVV.height = 508;
  fakeVV.dispatch("resize");
  flushRAF(); // Frame 1
  flushRAF(); // Frame 2: scroller at ~-59px, bar at ~+277px
  const midScY = parseTY(scroller.style.transform);
  assert.ok(midScY < 0 && midScY > -150, "mid-open scroller partially lifted before rapid dismiss");
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  const revScY = parseTY(scroller.style.transform);
  // Note: the already-queued rAF step may advance 1–2ms before setVH runs in the same flushRAF(),
  // so revScY matches the exact live visual Y (slightly further along mid-glide, never -336px!).
  assert.ok(revScY <= midScY + 0.1 && revScY > -200, "mid-open dismiss reversal starts from live mid-glide visual scroller Y (" + revScY + " vs " + midScY + ", must not snap to -336)");
  doc.dispatch("focusin", { target: superInput });

  // C3d: Focusing #super-input cancels any lingering activeJump so keyboard open FLIP is never suppressed
  await wait(160);
  T.setFakeActiveJump();
  assert.equal(T.hasActiveJump(), true);
  doc.dispatch("focusin", { target: superInput });
  assert.equal(T.hasActiveJump(), false, "focusing #super-input cancels lingering activeJump settle loop");

  // C4: Orientation width change, prefers-reduced-motion, and desktop wide viewport must NOT trigger FLIP
  await wait(160);
  fakeVV.width = 844;
  ctx.innerWidth = 844;
  fakeVV.height = 390; // rotation: width changed 390 -> 844
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "", "orientation width change must NOT trigger keyboard FLIP");

  // Restore portrait 390x844
  await wait(160);
  fakeVV.width = 390;
  ctx.innerWidth = 390;
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "");

  // prefers-reduced-motion: reduce -> 0 FLIP
  await wait(160);
  mockReducedMotion = true;
  fakeVV.height = 508;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "", "prefers-reduced-motion: reduce must disable keyboard FLIP");
  flushRAF();
  mockReducedMotion = false;

  // Desktop (>760px) -> 0 FLIP
  await wait(160);
  mockNarrow = false;
  fakeVV.height = 844;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(superForm.style.transform, "", "desktop viewport (>760px) must disable mobile keyboard FLIP");
  mockNarrow = true;

  // ─── Test D: Search Bar (#super-search) Open/Close Micro-Motion + Keyboard Open Integration ───
  await wait(160);
  const ssBtn = getEl("#super-search-btn");
  const ssWrap = getEl("#super-search");
  const ssCard = getEl("#super-search-card");
  const ssInput = getEl("#super-search-input");
  const ssClose = getEl("#super-search-close");

  // Open search via top-bar button -> opens overlay, focuses input, and keyboard open FLIPs composer smoothly
  ssBtn.dispatch("click");
  assert.equal(ssWrap.hidden, false, "clicking #super-search-btn opens search overlay");
  assert.equal(ssBtn.getAttribute("aria-expanded"), "true");
  assert.equal(doc.activeElement, ssInput, "opening search focuses #super-search-input");

  forcedReflows = [];
  layoutDirty = false;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5000; // scrolled up -> composer lifts on Frame 2 directly
  fakeVV.height = 508;
  fakeVV.dispatch("resize");
  flushRAF();
  assert.equal(forcedReflows.length, 0, "search-triggered keyboard open must perform 0 forced reflows");
  assert.equal(superForm.style.transform, "translate3d(0, 336px, 0)", "search-triggered keyboard open FLIPs composer upward");
  flushRAF();
  assert.equal(superForm.style.transition, KB_CURVE);
  assert.equal(superForm.style.transform, "translate3d(0, 0, 0)");
  superForm.dispatch("transitionend", { propertyName: "transform" });
  assert.equal(superForm.style.transform, "");

  // Close search with Firefox-style [data-closing] exit fallback (when getAnimations exists & allow-discrete probe is false)
  let resolveExitAnim;
  const exitDonePromise = new Promise((r) => { resolveExitAnim = r; });
  ssWrap.getAnimations = () => [{ finished: exitDonePromise }];
  ssCard.getAnimations = () => [];
  ssClose.dispatch("click");
  assert.equal(ssWrap.getAttribute("data-closing"), "", "closing search sets data-closing while exit transition plays");
  assert.equal(ssWrap.hidden, false, "search remains mounted until exit animation completes in fallback mode");
  assert.equal(ssBtn.getAttribute("aria-expanded"), "false");

  // Re-opening mid-close cancels exit cleanly
  ssBtn.dispatch("click");
  assert.equal(ssWrap.getAttribute("data-closing"), null, "re-opening mid-exit cancels data-closing");
  assert.equal(ssWrap.hidden, false);

  // Close again and let exit animation finish -> hidden becomes true and data-closing clears
  let resolveExitAnim2;
  const exitDonePromise2 = new Promise((r) => { resolveExitAnim2 = r; });
  ssWrap.getAnimations = () => [{ finished: exitDonePromise2 }];
  ssClose.dispatch("click");
  assert.equal(ssWrap.getAttribute("data-closing"), "");
  resolveExitAnim2();
  await wait(20);
  assert.equal(ssWrap.getAttribute("data-closing"), null, "data-closing cleared after exit transition completes");
  assert.equal(ssWrap.hidden, true, "search hidden after exit transition completes");

  // Reduced motion closes immediately with zero data-closing delay
  mockReducedMotion = true;
  ssBtn.dispatch("click");
  assert.equal(ssWrap.hidden, false);
  ssClose.dispatch("click");
  assert.equal(ssWrap.hidden, true, "reduced motion closes search immediately");
  assert.equal(ssWrap.getAttribute("data-closing"), null);
  mockReducedMotion = false;

  console.log("OK: all mobile send jank & keyboard focus tests passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("mobile send jank JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all mobile send jank & keyboard focus tests passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
