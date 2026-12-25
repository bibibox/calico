package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchJumpPositioningRegressionJS(t *testing.T) {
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

// 1) CSS & source contracts for search jump convergence & highlight.
assert.ok(cssSrc.includes("#v-calico .inplace-receipt.flash::after"), "in_place receipt highlight style must exist");
assert.ok(appSrc.includes("function beginJumpSettle(") && appSrc.includes("function measureJumpTargetTop("), "multi-frame jump settle & centering helpers must exist");
assert.ok(appSrc.includes("function abortJumpOnUserScroll("), "user manual scroll yield helper must exist");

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

class TextNode {
  constructor(text) {
    this.nodeType = 3;
    this.textContent = String(text ?? "");
    this.parentNode = null;
  }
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
    this.value = "";
    this._scrollTop = 0;
    this._scrollHeight = 12000;
    this.scrollLeft = 0;
    this.clientWidth = 768;
    this.clientHeight = 800;
    this.offsetWidth = 768;
    this.offsetHeight = 800;
    this.offsetParent = {};
    this.isConnected = true;
    this._rect = null;
    this._styleProps = new Map();
    this.naturalWidth = 0;
    this.naturalHeight = 0;
    const self = this;
    this.style = {
      setProperty(k, v) { self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) { self._styleProps.delete(k); },
    };
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); },
      remove: (...cs) => { for (const c of cs) self._classes.delete(c); },
      toggle: (c, f) => { const on = f === undefined ? !self._classes.has(c) : !!f; if (on) self._classes.add(c); else self._classes.delete(c); return on; },
      contains: (c) => self._classes.has(c),
    };
    this.dataset = new Proxy({}, {
      get(_, prop) {
        if (typeof prop !== "string") return undefined;
        return self._attrs.get(camelToDataAttr(prop));
      },
      set(_, prop, val) {
        self._attrs.set(camelToDataAttr(prop), String(val));
        return true;
      },
      deleteProperty(_, prop) {
        self._attrs.delete(camelToDataAttr(prop));
        return true;
      },
    });
    if (id) this.setAttribute("id", id);
  }
  get scrollTop() { return this._scrollTop; }
  set scrollTop(v) {
    const maxTop = Math.max(0, this.scrollHeight - this.clientHeight);
    this._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
  }
  get scrollHeight() { return typeof this._scrollHeightFn === "function" ? this._scrollHeightFn() : this._scrollHeight; }
  set scrollHeight(v) { this._scrollHeight = Number(v) || 0; }
  scrollTo(opts) {
    if (opts && typeof opts === "object") this.scrollTop = opts.top;
    else if (typeof opts === "number") this.scrollTop = opts;
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return [...this._classes].join(" "); }
  set className(v) {
    this._classes.clear();
    for (const c of String(v || "").trim().split(/\s+/)) if (c) this._classes.add(c);
  }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const ch = this.children; return ch[ch.length - 1] || null; }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const ch = this.parentNode.children;
    const idx = ch.indexOf(this);
    return idx >= 0 && idx + 1 < ch.length ? ch[idx + 1] : null;
  }
  get previousElementSibling() {
    if (!this.parentNode) return null;
    const ch = this.parentNode.children;
    const idx = ch.indexOf(this);
    return idx > 0 ? ch[idx - 1] : null;
  }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  setAttribute(k, v) {
    const kl = String(k).toLowerCase();
    if (kl === "class") { this.className = v; return; }
    if (kl === "hidden") { this.hidden = true; return; }
    this._attrs.set(kl, String(v));
  }
  getAttribute(k) {
    const kl = String(k).toLowerCase();
    if (kl === "class") return this.className || null;
    if (kl === "hidden") return this.hidden ? "" : null;
    return this._attrs.has(kl) ? this._attrs.get(kl) : null;
  }
  hasAttribute(k) { return this.getAttribute(k) !== null; }
  removeAttribute(k) {
    const kl = String(k).toLowerCase();
    if (kl === "hidden") { this.hidden = false; return; }
    this._attrs.delete(kl);
  }
  appendChild(node) {
    if (!node) return node;
    if (node.nodeType === 11) {
      for (const c of [...node.childNodes]) this.appendChild(c);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  append(...nodes) {
    for (const n of nodes) {
      if (n == null) continue;
      this.appendChild(typeof n === "string" ? new TextNode(n) : n);
    }
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  replaceChildren(...nodes) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    this.append(...nodes);
  }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) {
      for (const c of [...node.childNodes]) this.insertBefore(c, ref);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    node.parentNode = this;
    if (idx < 0) this.childNodes.push(node);
    else this.childNodes.splice(idx, 0, node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; }
    return node;
  }
  replaceChild(next, old) {
    const idx = this.childNodes.indexOf(old);
    if (idx < 0) return old;
    if (next.parentNode) next.parentNode.removeChild(next);
    next.parentNode = this;
    old.parentNode = null;
    this.childNodes[idx] = next;
    return old;
  }
  contains(other) {
    let cur = other;
    while (cur) { if (cur === this) return true; cur = cur.parentNode; }
    return false;
  }
  get textContent() {
    return this.childNodes.map((n) => n.textContent).join("");
  }
  set textContent(v) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    const s = String(v ?? "");
    if (s) this.appendChild(new TextNode(s));
  }
  get innerHTML() {
    return this.childNodes.map((n) => n.outerHTML).join("");
  }
  set innerHTML(html) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    if (html) parseHTMLInto(this, String(html));
  }
  get outerHTML() {
    const t = this.tagName.toLowerCase();
    let attrs = "";
    if (this._classes.size) attrs += ' class="' + escAttr(this.className) + '"';
    for (const [k, v] of this._attrs) attrs += " " + k + '="' + escAttr(v) + '"';
    if (this.hidden) attrs += " hidden";
    if (VOID_TAGS.has(this.tagName)) return "<" + t + attrs + ">";
    return "<" + t + attrs + ">" + this.innerHTML + "</" + t + ">";
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  }
  removeEventListener(type, fn) { this._listeners.get(type)?.delete(fn); }
  dispatchEvent(ev) {
    if (!ev.target) ev.target = this;
    if (typeof ev.preventDefault !== "function") ev.preventDefault = () => {};
    let stopped = false;
    if (typeof ev.stopPropagation !== "function") ev.stopPropagation = () => { stopped = true; };
    let cur = this;
    while (cur && !stopped) {
      ev.currentTarget = cur;
      for (const fn of [...(cur._listeners?.get(ev.type) || [])]) fn.call(cur, ev);
      if (!ev.bubbles) break;
      cur = cur.parentNode;
    }
    return true;
  }
  focus() { doc.activeElement = this; this.dispatchEvent({ type: "focus", target: this }); }
  blur() { if (doc.activeElement === this) doc.activeElement = doc.body; this.dispatchEvent({ type: "blur", target: this }); }
  select() {}
  scrollIntoView() {}
  getBoundingClientRect() {
    if (typeof this._rect === "function") return this._rect();
    if (this._rect) return this._rect;
    return { top: 0, bottom: this.clientHeight || 40, left: 0, right: this.clientWidth || 300, width: this.clientWidth || 300, height: this.clientHeight || 40 };
  }
  matches(sel) { return matchesSelector(this, sel); }
  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) { if (cur.matches(sel)) return cur; cur = cur.parentNode; }
    return null;
  }
  querySelectorAll(sel) {
    const out = [];
    const walk = (n) => {
      for (const c of n.childNodes) {
        if (c.nodeType === 1) {
          if (matchesSelector(c, sel)) out.push(c);
          walk(c);
        }
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
}

// Every node is asked about the same few selectors: each is read once.
const once = (read) => { const seen = new Map(); return (s) => { if (!seen.has(s)) seen.set(s, read(s)); return seen.get(s); }; };
const parseSimpleToken = once((tok) => {
  const res = { tag: "", id: "", classes: [], attrs: [], nots: [] };
  let s = tok.trim();
  s = s.replace(/:not\(([^)]+)\)/g, (_, inner) => { res.nots.push(inner.trim()); return ""; });
  s = s.replace(/\[([^\]]+)\]/g, (_, inner) => {
    const m = inner.match(/^([^=\s]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?$/);
    if (m) res.attrs.push({ name: m[1].toLowerCase(), val: m[2] ?? m[3] ?? m[4] ?? null });
    return "";
  });
  const tagM = s.match(/^[a-zA-Z0-9_-]+/);
  if (tagM) { res.tag = tagM[0].toUpperCase(); s = s.slice(tagM[0].length); }
  for (const m of s.matchAll(/#([a-zA-Z0-9_-]+)/g)) res.id = m[1];
  for (const m of s.matchAll(/\.([a-zA-Z0-9_-]+)/g)) res.classes.push(m[1]);
  return res;
});
const selectorParts = once((sel) => sel.split(",").map((part) => part.trim().replace(/\s*>\s*/g, " > ").split(/\s+/).filter(Boolean)).filter((parts) => parts.length));
function matchesSimple(el, tok) {
  if (!el || el.nodeType !== 1) return false;
  const p = parseSimpleToken(tok);
  if (p.tag && el.tagName !== p.tag) return false;
  if (p.id && el.id !== p.id) return false;
  for (const c of p.classes) if (!el._classes.has(c)) return false;
  for (const a of p.attrs) {
    if (a.name === "hidden") { if (!el.hidden) return false; continue; }
    const got = el.getAttribute(a.name);
    if (got === null) return false;
    if (a.val !== null && got !== a.val) return false;
  }
  for (const n of p.nots) if (matchesSimple(el, n)) return false;
  return true;
}
function matchesComplex(el, parts) {
  if (!matchesSimple(el, parts[parts.length - 1])) return false;
  let cur = el;
  let i = parts.length - 2;
  while (i >= 0) {
    if (parts[i] === ">") {
      i--;
      cur = cur.parentNode;
      if (!cur || !matchesSimple(cur, parts[i])) return false;
      i--;
      continue;
    }
    let p = cur.parentNode, ok = false;
    while (p && p.nodeType === 1) {
      if (matchesSimple(p, parts[i])) { cur = p; ok = true; break; }
      p = p.parentNode;
    }
    if (!ok) return false;
    i--;
  }
  return true;
}
function matchesSelector(el, sel) {
  return selectorParts(String(sel || "")).some((parts) => matchesComplex(el, parts));
}
function parseHTMLInto(parent, html) {
  const stack = [parent];
  const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9_-]+)\s*>|<([a-zA-Z0-9_-]+)((?:\s+[^\s=/>]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>]+))?)*)\s*(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html))) {
    const top = stack[stack.length - 1];
    if (m[5] !== undefined) {
      top.appendChild(new TextNode(unescAttr(m[5])));
    } else if (m[1]) {
      const closeTag = m[1].toUpperCase();
      for (let i = stack.length - 1; i >= 1; i--) {
        if (stack[i].tagName === closeTag) { stack.length = i; break; }
      }
    } else if (m[2]) {
      const tag = m[2].toUpperCase();
      const node = new DomNode(tag);
      const attrStr = m[3] || "";
      const are = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
      let am;
      while ((am = are.exec(attrStr))) {
        const k = am[1];
        const v = am[2] ?? am[3] ?? am[4] ?? "";
        node.setAttribute(k, unescAttr(v));
      }
      top.appendChild(node);
      if (!m[4] && !VOID_TAGS.has(tag)) stack.push(node);
    }
  }
}

const byId = new Map();
function makeEl(tag, id) {
  const el = new DomNode(tag, id);
  if (id) byId.set(id, el);
  return el;
}

const rootBody = makeEl("BODY", "");
const appEl = makeEl("DIV", "app");
rootBody.appendChild(appEl);
const vCalico = makeEl("SECTION", "v-calico");
appEl.appendChild(vCalico);
const scroller = makeEl("DIV", "calico-scroller");
scroller.className = "viewer chatbg";
vCalico.appendChild(scroller);
const superThread = makeEl("DIV", "super-thread");
superThread.className = "thread";
scroller.appendChild(superThread);
const superWorking = makeEl("DIV", "super-working");
superWorking.hidden = true;
scroller.appendChild(superWorking);

// Search palette DOM outside #v-calico
const superSearchBtn = makeEl("BUTTON", "super-search-btn");
vCalico.appendChild(superSearchBtn);
const superSearch = makeEl("SEARCH", "super-search");
superSearch.hidden = true;
const superSearchCard = makeEl("DIV", "super-search-card");
const superSearchInput = makeEl("INPUT", "super-search-input");
const superSearchClear = makeEl("BUTTON", "super-search-clear");
const superSearchClose = makeEl("BUTTON", "super-search-close");
const superSearchMeta = makeEl("SPAN", "super-search-meta");
const superSearchPanel = makeEl("DIV", "super-search-panel");
superSearchPanel.hidden = true;
const superSearchHead = makeEl("DIV", "super-search-head");
const superSearchList = makeEl("DIV", "super-search-list");
const superSearchHint = makeEl("SPAN", "super-search-hint");
superSearch.appendChild(superSearchCard);
superSearchCard.appendChild(superSearchInput);
superSearchCard.appendChild(superSearchClear);
superSearchCard.appendChild(superSearchClose);
superSearchCard.appendChild(superSearchMeta);
superSearchCard.appendChild(superSearchPanel);
superSearchPanel.appendChild(superSearchHead);
superSearchPanel.appendChild(superSearchList);
superSearchPanel.appendChild(superSearchHint);
rootBody.appendChild(superSearch);

for (const id of [
  "login", "super-composer", "super-input", "super-jump", "super-jump-badge",
  "pending-wrap", "pending-bar", "pending-list", "crew", "router-kind", "router-status",
  "router-queue", "router-ctx", "re-draft", "toast", "notes-pane", "file-view",
  "thread-drawer", "td-body", "td-list", "td-input", "worker-drawer", "wd-thread",
]) {
  if (!byId.has(id)) {
    const el = makeEl("DIV", id);
    if (["login", "pending-wrap", "pending-list", "super-jump", "super-jump-badge", "file-view", "thread-drawer", "worker-drawer"].includes(id)) el.hidden = true;
    rootBody.appendChild(el);
  }
}

for (const formSel of ["super-composer", "composer", "x-composer", "td-composer"]) {
  const f = byId.get(formSel) || makeEl("FORM", formSel);
  if (!f.parentNode) rootBody.appendChild(f);
  for (const [tag, cls] of [["TEXTAREA", ""], ["BUTTON", "send"], ["DIV", "files"], ["BUTTON", "attach"], ["INPUT", ""]]) {
    const ch = new DomNode(tag);
    if (cls) ch.className = cls;
    if (tag === "INPUT") ch.setAttribute("type", "file");
    f.appendChild(ch);
  }
}
byId.get("re-draft").appendChild(new DomNode("BUTTON"));
byId.get("super-jump").appendChild(byId.get("super-jump-badge"));

const lazyMissing = new Set(["unread-sep", "file-view"]);
function getLazyEl(id) {
  if (byId.has(id)) return byId.get(id);
  if (lazyMissing.has(id)) return null;
  const el = makeEl("DIV", id);
  rootBody.appendChild(el);
  return el;
}

const doc = {
  body: rootBody,
  documentElement: makeEl("HTML", ""),
  head: makeEl("HEAD", ""),
  hidden: false,
  activeElement: rootBody,
  hasFocus: () => true,
  _listeners: new Map(),
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  },
  removeEventListener(type, fn) { this._listeners.get(type)?.delete(fn); },
  dispatchEvent(ev) {
    for (const fn of [...(this._listeners.get(ev.type) || [])]) fn(ev);
    return true;
  },
  querySelector(sel) {
    const m = String(sel).match(/^#([a-zA-Z0-9_-]+)$/);
    if (m) return getLazyEl(m[1]);
    return rootBody.querySelector(sel);
  },
  querySelectorAll(sel) {
    const m = String(sel).match(/^#([a-zA-Z0-9_-]+)$/);
    if (m) { const el = getLazyEl(m[1]); return el ? [el] : []; }
    return rootBody.querySelectorAll(sel);
  },
  getElementById(id) { return getLazyEl(id); },
  createDocumentFragment() { return new DomNode("#fragment"); },
  createElement(tag) {
    const n = new DomNode(tag);
    if (String(tag).toLowerCase() === "template") {
      n.content = new DomNode("#fragment");
      Object.defineProperty(n, "innerHTML", {
        get() { return n.content.innerHTML; },
        set(v) { n.content.innerHTML = v; },
      });
    }
    return n;
  },
  createTextNode(t) { return new TextNode(t); },
};

// Dynamic geometry model: each rendered entry has a configurable yOffset & height,
// plus an optional extraShiftAbove map to simulate async Mermaid/image height growth!
const entryHeightOverrides = new Map();
const extraShiftAbove = { px: 0, beforeIdNum: 0 };
function computeLayout() {
  const rows = superThread.children;
  let y = 32;
  const map = new Map();
  for (const row of rows) {
    const msg = row.querySelector?.(".msg[data-id], .event[data-id]") || (row.getAttribute?.("data-id") ? row : null);
    const id = msg?.dataset?.id || "";
    const n = Number(String(id).replace(/^e/, "")) || 0;
    const h = entryHeightOverrides.get(id) || 80;
    const shift = (extraShiftAbove.beforeIdNum > 0 && n >= extraShiftAbove.beforeIdNum) ? extraShiftAbove.px : 0;
    if (msg) map.set(msg, { y: y + shift, h });
    y += h + 28;
  }
  return { totalH: y + extraShiftAbove.px + 24, map };
}
scroller._scrollHeightFn = () => computeLayout().totalH;
scroller._rect = () => ({ top: 60, bottom: 60 + scroller.clientHeight, left: 0, right: scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });

// Hook DomNode.getBoundingClientRect for messages inside #super-thread
const origRect = DomNode.prototype.getBoundingClientRect;
DomNode.prototype.getBoundingClientRect = function() {
  if (this._rect) return typeof this._rect === "function" ? this._rect() : this._rect;
  if (this.dataset?.id && superThread.contains(this)) {
    const { map } = computeLayout();
    const g = map.get(this);
    if (g) {
      const top = 60 + g.y - scroller.scrollTop;
      return { top, bottom: top + g.h, left: 20, right: 620, width: 600, height: g.h };
    }
  }
  return origRect.call(this);
};

// Controllable ResizeObserver & visualViewport
const roInstances = [];
class FakeRO {
  constructor(cb) { this.cb = cb; this.targets = new Set(); this.disconnected = false; roInstances.push(this); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.disconnected = true; this.targets.clear(); }
  trigger(el) { if (!this.disconnected && (!el || this.targets.has(el))) this.cb([{ target: el || scroller, contentRect: { width: scroller.clientWidth, height: scroller.clientHeight } }]); }
}
const vvListeners = new Map();
const fakeVV = {
  height: 1024, width: 768, offsetTop: 0, scale: 1,
  addEventListener(t, fn) { if (!vvListeners.has(t)) vvListeners.set(t, new Set()); vvListeners.get(t).add(fn); },
  removeEventListener(t, fn) { vvListeners.get(t)?.delete(fn); },
  dispatchEvent(ev) { for (const fn of [...(vvListeners.get(ev.type) || [])]) fn(ev); },
};

let rafSeq = 1;
const rafQueue = [];
const flushRAF = (rounds = 6) => {
  for (let r = 0; r < rounds; r++) {
    const batch = rafQueue.splice(0, rafQueue.length);
    if (!batch.length) break;
    for (const item of batch) if (!item.canceled) item.fn(Date.now());
  }
};

let earlierFailOnce = false;
const earlierUrls = [];
const dbEntries = [];
const mkEntry = (n, role, text, extra = {}) => ({
  id: "e" + n, role, text,
  at: new Date(Date.UTC(2026, 10, 26, 10, Math.floor(n / 60), n % 60)).toISOString(),
  ...extra,
});
for (let i = 1; i <= 400; i++) {
  if (i === 120) dbEntries.push(mkEntry(120, "calico", "TARGET_PARENT_120"));
  else if (i === 125) dbEntries.push(mkEntry(125, "user", "INPLACE_OLD_125", { in_place: true, re: { entry: "e120", who: "Calico", text: "TARGET_PARENT_120" } }));
  else if (i === 160) dbEntries.push(mkEntry(160, "calico", "TALL_REPORT_160"));
  else if (i === 395) dbEntries.push(mkEntry(395, "user", "INPLACE_RECENT_395", { in_place: true, re: { entry: "e120", who: "Calico", text: "TARGET_PARENT_120" } }));
  else dbEntries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", "msg #" + i));
}

const winListeners = new Map();
const ctx = vm.createContext({
  console, setTimeout, clearTimeout, setInterval, clearInterval,
  Date, Math, Number, String, Boolean, Array, Object, Map, Set, WeakMap, WeakSet, RegExp, Error, Promise, JSON, URLSearchParams,
  performance: { now: () => Date.now() },
  encodeURIComponent, decodeURIComponent, btoa, atob, AbortController, Event,
  CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => false },
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  EventSource: class { constructor() {} addEventListener() {} close() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: FakeRO,
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  crypto: { randomUUID: () => "uuid-jump-test" },
  navigator: { platform: "iPad", userAgent: "iPad Safari", maxTouchPoints: 5, clipboard: null },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
  history: { state: { calicoIdx: 0 }, replaceState: () => {}, pushState: () => {}, back: () => {} },
  innerWidth: 768,
  innerHeight: 1024,
  visualViewport: fakeVV,
  onscrollend: null,
  document: doc,
  matchMedia: (q) => ({ matches: /pointer:\s*coarse|hover:\s*none|prefers-reduced-motion:\s*reduce/.test(q), addEventListener: () => {} }),
  addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, new Set()); winListeners.get(t).add(fn); },
  removeEventListener: (t, fn) => { winListeners.get(t)?.delete(fn); },
  dispatchEvent: () => {},
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const item of rafQueue) if (item.id === id) item.canceled = true; },
  fetch: async (url) => {
    const u = String(url);
    if (u.startsWith("/api/super/earlier")) {
      earlierUrls.push(u);
      if (earlierFailOnce) {
        earlierFailOnce = false;
        return { ok: false, status: 503, statusText: "Unavailable", headers: { get: () => null }, json: async () => ({ error: "temp fail" }), text: async () => "temp fail" };
      }
      const sp = new URLSearchParams(u.split("?")[1] || "");
      const anchor = Number((sp.get("anchor") || "").replace(/^e/, "")) || 0;
      const after = Number((sp.get("after") || "").replace(/^e/, "")) || 0;
      const before = Number((sp.get("before") || "").replace(/^e/, "")) || 0;
      const until = Number((sp.get("until") || "").replace(/^e/, "")) || 0;
      if (anchor > 0) {
        const win = Math.min(200, Math.max(1, Number(sp.get("win")) || 120));
        const olderAll = dbEntries.filter((e) => Number(e.id.slice(1)) < anchor);
        const newerAll = dbEntries.filter((e) => Number(e.id.slice(1)) >= anchor);
        const hasOlder = olderAll.length > win;
        const oSlice = hasOlder ? olderAll.slice(olderAll.length - win) : olderAll;
        const hasAnchor = newerAll.length > 0 && Number(newerAll[0].id.slice(1)) === anchor;
        const wantNewer = hasAnchor ? win + 1 : win;
        const hasNewer = newerAll.length > wantNewer;
        const nSlice = hasNewer ? newerAll.slice(0, wantNewer) : newerAll;
        const slice = [...oSlice, ...nSlice];
        return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entries: slice, more: hasOlder, has_older: hasOlder, has_newer: hasNewer }) };
      }
      if (after > 0) {
        const lim = Math.min(200, Math.max(1, Number(sp.get("limit")) || 80));
        const pool = dbEntries.filter((e) => Number(e.id.slice(1)) > after);
        const hasNewer = pool.length > lim;
        const slice = hasNewer ? pool.slice(0, lim) : pool;
        return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entries: slice, more: hasNewer, has_newer: hasNewer }) };
      }
      let slice;
      let more = false;
      if (until > 0 && until < before) {
        const start = Math.max(1, until - 36);
        slice = dbEntries.filter((e) => { const n = Number(e.id.slice(1)); return n >= start && n < before; });
        more = start > 1;
      } else {
        const start = Math.max(1, before - 120);
        slice = dbEntries.filter((e) => { const n = Number(e.id.slice(1)); return n >= start && n < before; });
        more = start > 1;
      }
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entries: slice, more, has_older: more }) };
    }
    if (u.startsWith("/api/super/search")) {
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ query: "q", results: [], total: 0, has_more: false }) };
    }
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [], agents: [], shells: [], machines: [], hubs: [] }) };
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__T = {",
  "    setSup: (s) => { sup = normSup(s); },",
  "    resetHistory: (entries, earlier) => { anchorWin = null; tdEntries = []; older = []; olderMore = null; olderBusy = false; newerBusy = false; invalidateEntryCaches(); cancelActiveJump(); sup = normSup({ router: { status: 'idle' }, entries, earlier, workers: [], pending: [], pinned: [] }, { skipSpill: true }); renderSuper({ force: true, scrollBottom: true }); },",
  "    renderSuper: (o) => renderSuper(o),",
  "    setView: (v) => { view = v; },",
  "    jumpToEntry: (...a) => jumpToEntry(...a),",
  "    measureJumpTargetTop: (el) => measureJumpTargetTop(scroller, el),",
  "    getActiveJump: () => activeJump,",
  "    getOlderMore: () => olderMore,",
  "    getOlderIds: () => older.map((e) => e.id),",
  "    setForceBottom: (ms) => { calicoForceBottomUntil = performance.now() + ms; setCalicoBottomStick(true); },",
  "    canLoadOlder: () => canLoadOlder(),",
  "    setVH: () => setVH(),",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const centerDelta = (id) => {
  const el = doc.querySelector('#v-calico .msg[data-id="' + id + '"]');
  assert.ok(el, "expected DOM node for " + id);
  const sr = scroller.getBoundingClientRect(), mr = el.getBoundingClientRect();
  return Math.round((mr.top + mr.height / 2) - (sr.top + sr.height / 2));
};

(async () => {
  await wait(20);
  flushRAF();
  const T = ctx.__T;
  T.setView("calico");

  // Case 1: Transient /api/super/earlier error MUST NOT poison olderMore=false; retry succeeds.
  T.resetHistory(dbEntries.slice(200), true);
  flushRAF();
  earlierFailOnce = true;
  await T.jumpToEntry("e120");
  assert.equal(T.canLoadOlder(), true, "transient fetch failure must keep canLoadOlder() true");

  // Case 2: Cross-page hidden in_place reply e125 WITHOUT backend target_id, while calicoForceBottomUntil is armed!
  earlierUrls.length = 0;
  T.resetHistory(dbEntries.slice(200), true);
  flushRAF();
  T.setForceBottom(4000);
  await T.jumpToEntry("e125");
  flushRAF();
  assert.ok(earlierUrls.length === 1, "e125 + e120 should resolve in 1 earlier fetch (within 36-entry cushion), got " + earlierUrls.length);
  assert.ok(Math.abs(centerDelta("e120")) <= 2, "cross-page in_place e125 must center parent e120, got delta=" + centerDelta("e120"));
  const el120 = doc.querySelector('#v-calico .msg[data-id="e120"]');
  assert.equal(el120.classList.contains("flash"), true, "parent e120 must flash");
  const sub125 = el120.querySelector('.inplace-receipt[data-focus-msg="e125"]');
  assert.ok(sub125 && sub125.classList.contains("flash"), "matching .inplace-receipt e125 must also flash");

  // Case 3: SSE sliding front of 200-entry window during activeJump preserves spilled entries AND never yanks back to bottom!
  const beforeSSETop = scroller.scrollTop;
  T.setSup({
    router: { status: "idle" },
    entries: [...dbEntries.slice(205), mkEntry(401, "calico", "new SSE reply")],
    earlier: true, workers: [], pending: [], pinned: [],
  });
  T.renderSuper();
  flushRAF();
  assert.ok(Math.abs(scroller.scrollTop - beforeSSETop) <= 2, "SSE during activeJump must NOT yank back to bottom");
  assert.ok(T.getOlderIds().includes("e201"), "normSup during activeJump must preserve spilled front entries");

  // Case 4: Async rich content height expansion (+320px above e120) -> ResizeObserver converges back to <= 2px drift!
  extraShiftAbove.beforeIdNum = 120;
  extraShiftAbove.px = 320;
  for (const ro of roInstances) ro.trigger(superThread);
  flushRAF();
  assert.ok(Math.abs(centerDelta("e120")) <= 2, "after +320px async expansion above e120, settle RO must recenter within 2px, got " + centerDelta("e120"));

  // Case 5: iPad soft keyboard dismissal (clientHeight grows 460 -> 800 AFTER jump landed) re-centers cleanly!
  extraShiftAbove.px = 0; extraShiftAbove.beforeIdNum = 0;
  scroller.clientHeight = 460;
  fakeVV.height = 600;
  T.resetHistory(dbEntries.slice(200), true);
  flushRAF();
  await T.jumpToEntry("e300", { expectKbDismiss: true });
  flushRAF();
  assert.ok(Math.abs(centerDelta("e300")) <= 2, "initial center in shrunk viewport");
  // Simulate keyboard dismissing asynchronously after jump already settled
  scroller.clientHeight = 800;
  fakeVV.height = 1024;
  fakeVV.dispatchEvent({ type: "resize" });
  for (const ro of roInstances) ro.trigger(scroller);
  flushRAF();
  assert.ok(Math.abs(centerDelta("e300")) <= 2, "after iPad keyboard dismiss (460->800), target must recenter within 2px, got " + centerDelta("e300"));

  // Case 6: iPad (!narrow) clicking search hit MUST blur #super-search-input immediately!
  superSearchBtn.dispatchEvent({ type: "click" });
  assert.equal(superSearch.hidden, false);
  assert.equal(doc.activeElement, superSearchInput, "opening search focuses input");
  superSearchList.innerHTML = '<button type="button" class="ss-item" data-hit-id="e395" data-target-id="e120">hit</button>';
  const hitBtn = superSearchList.querySelector(".ss-item");
  hitBtn.dispatchEvent({ type: "click", target: hitBtn, bubbles: true });
  assert.notEqual(doc.activeElement, superSearchInput, "selecting search hit on iPad (!narrow) must immediately blur search input");
  await wait(20);
  flushRAF();
  assert.ok(Math.abs(centerDelta("e120")) <= 2, "hit with data-target-id=e120 jumps straight to e120");

  // Case 7: User manual scroll IMMEDIATELY cancels activeJump settle lock and yields control!
  assert.ok(T.getActiveJump() !== null, "settle lock active right after jump");
  scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
  assert.equal(T.getActiveJump(), null, "manual wheel scroll must immediately cancel activeJump");
  const manualPos = Math.max(0, scroller.scrollTop - 500);
  scroller.scrollTop = manualPos;
  extraShiftAbove.beforeIdNum = 120;
  extraShiftAbove.px = 200;
  for (const ro of roInstances) ro.trigger(superThread);
  flushRAF();
  assert.equal(scroller.scrollTop, manualPos, "subsequent ResizeObserver ticks must NOT override user's manual scroll position");

  // Case 8: Tall target bubble (> clientHeight) aligns cleanly at topPad=24px instead of clipping above top bar!
  extraShiftAbove.px = 0; extraShiftAbove.beforeIdNum = 0;
  entryHeightOverrides.set("e160", 1100);
  scroller.clientHeight = 700;
  await T.jumpToEntry("e160");
  flushRAF();
  const el160 = doc.querySelector('#v-calico .msg[data-id="e160"]');
  const sr160 = scroller.getBoundingClientRect(), mr160 = el160.getBoundingClientRect();
  assert.ok(Math.abs((mr160.top - sr160.top) - 24) <= 2, "tall report must align cleanly 24px below top bar, got topRel=" + Math.round(mr160.top - sr160.top));

  console.log("OK: all search jump positioning regressions passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("search jump positioning JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all search jump positioning regressions passed") {
		t.Fatalf("unexpected JS test output:\n%s", string(out))
	}
}

func TestLocateHighlightWrapsCalicoAvatar(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const assert = require("assert/strict");
const bundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));

{
  const label = "web/app.css", css = bundle.readWebAppCSS(process.argv[1]);
  // 1) Calico row flash highlight spans across the left avatar column + gap + outer padding with rounded corners
  const sayFlashMatch = css.match(/#v-calico\s+\.say\s*>\s*\.msg\.flash::before\s*\{([^}]*)\}/);
  assert.ok(sayFlashMatch, label + ": must define #v-calico .say > .msg.flash::before to wrap left Calico avatar");
  const sayFlashBody = sayFlashMatch[1];
  assert.ok(
    sayFlashBody.includes("var(--say-av, 26px)") &&
      sayFlashBody.includes("var(--say-gap, 12px)") &&
      sayFlashBody.includes("var(--flash-pad-x, 10px)") &&
      sayFlashBody.includes("var(--flash-pad-y, 8px)"),
    label + ": .say > .msg.flash::before must compute inset from --say-av, --say-gap, --flash-pad-x, --flash-pad-y",
  );
  assert.ok(sayFlashBody.includes("border-radius: var(--flash-radius, 12px);"), label + ": .say > .msg.flash::before must use --flash-radius");
  assert.ok(
    !/\b(?:background|border-left|margin|padding|width|height)\s*:/.test(sayFlashBody),
    label + ": .say > .msg.flash::before must only set geometry (zero layout shift and must not override .is-flash-stuck colors): " + sayFlashBody,
  );

  // 2) Stacking context isolation & avatar elevation (WebKit/Safari GPU opacity animation safety)
  assert.ok(css.includes("#v-calico .say { isolation: isolate; }"), label + ": #v-calico .say must isolate stacking context");
  assert.ok(css.includes("#v-calico .say > .avatar { position: relative; z-index: 1; }"), label + ": Calico avatar must sit above z-index:-1 flash backdrop");

  // 3) Avoid double-bar collision with active-thread indicator during flash
  assert.ok(
    css.includes("#v-calico .say.in-active-thread:has(> .msg.flash)::before { opacity: 0; }"),
    label + ": active-thread indicator must yield while row flash is active",
  );

  // 4) Bounded #super-thread rows never apply content-visibility: auto (nor paint containment on .say/.mine) so flash halo/left bar never clips or collapses
  assert.ok(
    !/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(css)
      && css.includes("#super-thread > .say, #super-thread > .mine, #super-thread > .event { contain: layout style; }"),
    label + ": #super-thread rows must avoid content-visibility: auto so flash halo/left bar never clips or causes layout collapse",
  );

  // 5) Mobile breakpoint keeps flash padding within 16px .thread gutter and aligned with --say-av/--say-gap
  const mobileFlashIdx = css.indexOf("#v-calico .say > .msg.flash::before {\n    --flash-pad-x: 9px;\n    --flash-pad-y: 7px;\n    --flash-radius: 11px;\n  }");
  assert.ok(mobileFlashIdx > 0, label + ": must declare mobile --flash-pad-x/y/radius on #v-calico .say > .msg.flash::before");
  const beforeMobileFlash = css.slice(0, mobileFlashIdx);
  const lastMediaBefore = beforeMobileFlash.slice(beforeMobileFlash.lastIndexOf("@media"));
  assert.ok(lastMediaBefore.includes("@media (max-width: 760px)"), label + ": mobile flash tokens must be scoped inside @media (max-width: 760px)");
  assert.ok(lastMediaBefore.includes("--say-av: 22px;") && lastMediaBefore.includes("--say-gap: 8px;"), label + ": mobile flash tokens must pair with compact 22px + 8px avatar rail");

  // 6) User bubble flash & stuck red pulse & forced-colors accessibility remain intact
  assert.ok(css.includes("#v-calico .mine .msg.user.flash::before"), label + ": user bubble flash style preserved");
  assert.ok(css.includes("#v-calico :is(.msg, .event).flash.is-flash-stuck::before"), label + ": stuck red flash style preserved");
  assert.ok(
    /@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?#v-calico\s+\.msg\.flash::before[\s\S]*?border-left-color:\s*Highlight;/.test(css),
    label + ": forced-colors mode must style main-chat flash highlight",
  );
}

{
  const label = "web/app.js", js = bundle.readWebAppJS(process.argv[1]);
  // 7) Stage-1 unread jump resolves .say/.mine row targets to child .msg so flash highlight actually renders around avatar
  assert.ok(
    js.includes('const pulseEl = isSep ? landed : (landed.matches?.(".say, .mine") ? (landed.querySelector?.(":scope > .msg") || landed) : landed);'),
    label + ": unread stage-1 arrival must target child .msg on .say/.mine rows",
  );
}

console.log("OK: locate highlight avatar wrap contracts passed");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("locate highlight avatar wrap test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: locate highlight avatar wrap contracts passed") {
		t.Fatalf("unexpected test output:\n%s", string(out))
	}
}
