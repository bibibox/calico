package calico

import (
	"path/filepath"
	"testing"
)

// TestPinEyebrowAlignmentAndAnimationContracts guards:
//  1. Independent top eyebrow layout on .say (row 1 col 2) separating 📌 已钉住
//     from the avatar + .msg.assistant main row (row 2 col 1/2), keeping avatar
//     aligned with line 1 / top chrome across plain, quoted/topic, source-badge,
//     and card messages on both desktop and mobile.
//  2. Pure GPU opacity fade-in / fade-out (zero vertical translateY or
//     grid-template-rows slide) for both pin ON and pin OFF, mid-flight
//     reversal, prefers-reduced-motion bypass, streaming content sync,
//     bilingual label sync, zero forced reflow, and parity across all unified
//     message/card micro-animations.
//  3. Strict Node v22 fake-DOM scalar assertions (never pass DomNode to assert).
func TestPinEyebrowAlignmentAndAnimationContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.cwd();
const webCss = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppCSS(rootDir);
const webApp = require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS & JS parity contracts ───
function cssRuleBody(src, selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.equal(Boolean(m), true, "missing CSS block for " + selector);
  return m[1];
}

{
  const label = "web/app.css", css = webCss;
  assert.equal(cssRuleBody(css, "#v-calico .say:not(.working-row)").includes("row-gap: 0"), true, label + ": .say row-gap must be 0");
  const avRow = cssRuleBody(css, "#v-calico .say:not(.working-row) > .avatar");
  assert.equal(avRow.includes("grid-column: 1") && avRow.includes("grid-row: 2"), true, label + ": .avatar must lock to col 1 row 2");
  const msgRow = cssRuleBody(css, "#v-calico .say:not(.working-row) > .msg.assistant");
  assert.equal(msgRow.includes("grid-column: 2") && msgRow.includes("grid-row: 2"), true, label + ": .msg.assistant must lock to col 2 row 2");
  const sayPin = cssRuleBody(css, "#v-calico .say > .pin-eyebrow");
  assert.equal(sayPin.includes("grid-column: 2") && sayPin.includes("grid-row: 1") && sayPin.includes("justify-self: start"), true, label + ": .say > .pin-eyebrow must align with col 2 row 1");
  const minePin = cssRuleBody(css, "#v-calico .mine > .pin-eyebrow");
  assert.equal(minePin.includes("align-self: flex-end"), true, label + ": .mine > .pin-eyebrow must align to flex-end");

  const eyebrow = cssRuleBody(css, ".pin-eyebrow");
  assert.equal(eyebrow.includes("display: grid") && eyebrow.includes("opacity: 0") && eyebrow.includes("transition: opacity 160ms ease"), true, label + ": .pin-eyebrow must use pure opacity fade-in without vertical slide");
  assert.equal(/grid-template-rows\s+[\d.]+m?s|translateY|translate3d/.test(eyebrow), false, label + ": .pin-eyebrow must not slide vertically via grid-template-rows or translateY");

  const eyebrowOpen = cssRuleBody(css, ".pin-eyebrow.is-open");
  assert.equal(eyebrowOpen.includes("opacity: 1") && eyebrowOpen.includes("pointer-events: auto"), true, label + ": .pin-eyebrow.is-open must settle to opacity:1");

  const eyebrowClosing = cssRuleBody(css, ".pin-eyebrow.is-closing");
  assert.equal(eyebrowClosing.includes("opacity: 0") && eyebrowClosing.includes("transition: opacity 120ms ease"), true, label + ": .pin-eyebrow.is-closing must use pure opacity fade-out");

  const inner = cssRuleBody(css, ".pin-eyebrow-inner");
  assert.equal(inner.includes("min-height: 0") && inner.includes("overflow: hidden") && !/translateY|translate3d/.test(inner), true, label + ": .pin-eyebrow-inner must stay clean with zero translateY");

  assert.equal(
    /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{[\s\S]*?\.pin-eyebrow,\s*\.pin-eyebrow\.is-closing\s*\{\s*transition:\s*none;\s*\}/.test(css),
    true,
    label + ": prefers-reduced-motion: reduce must disable .pin-eyebrow opacity transitions"
  );

  assert.ok(css.includes("@keyframes toast-in { from { opacity: 0; transform: translateY(-6px); } }"), "the toast alone slides in above the conversation");
  // Unified pure-opacity micro-animations (zero vertical translateY/translate3d slide across message & card local animations)
  for (const kf of [
    "wd-prompt-reveal",
    "uf-reveal",
    "reply-picked-in",
    "fold-reveal",
    "rr-open",
    "rv-media-reveal",
    "np-mode-enter",
    "np-reveal",
    "tl-reveal",
    "wd-enter-up",
    "wd-enter-down",
    "wd-content-reveal",
    "wd-turn-lift",
    "wd-stream-in",
    "wd-switch-lift",
    "pair-status-in",
    "dev-hub-add-in",
  ]) {
    const m = css.match(new RegExp("@keyframes\\s+" + kf + "\\s*\\{([\\s\\S]*?)\\n?\\}"));
    assert.equal(Boolean(m), true, label + ": missing @keyframes " + kf);
    assert.equal(/translateY|translate3d|scale\(/i.test(m[1]), false, label + ": @keyframes " + kf + " must be pure opacity fade (no vertical slide)");
  }
  for (const sel of [
    ".att-video-acts",
    ".md-float-acts",
    ".np-fold > .np-fold-inner",
    ".np-th-inactive-body-inner",
    ".thread > .earlier-row",
    ".tl-ticker-clip",
    ".tl-det-clip",
  ]) {
    const body = cssRuleBody(css, sel);
    assert.equal(/translateY|translate3d/i.test(body), false, label + ": " + sel + " must use pure opacity fade without vertical translate");
  }
}

{
  const label = "web/app.js", js = webApp;
  for (const fn of [
    "renderPinEyebrowHtml",
    "findDirectPinEyebrow",
    "cancelPinEyebrowTimers",
    "syncPinEyebrowLabel",
    "patchPinEyebrowInPlace",
  ]) {
    assert.equal(new RegExp("function\\s+" + fn + "\\s*\\(").test(js), true, label + ": " + fn + " must be hoisted");
  }
  const start = js.indexOf("function renderPinEyebrowHtml(");
  const end = js.indexOf("function findDirectQuoteEl(");
  assert.equal(start > 0 && end > start, true, label + ": pin eyebrow helper slice must exist");
  const slice = js.slice(start, end);
  for (const prop of ["offsetHeight", "offsetWidth", "clientHeight", "scrollHeight", "getBoundingClientRect", "getComputedStyle"]) {
    assert.equal(slice.includes(prop), false, label + ": pin eyebrow helpers must not trigger forced reflow via " + prop);
  }
}

// ─── 2. Behavioral DOM & Animation State-Machine Harness ───
const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
function unescAttr(s) {
  return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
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
  [Symbol.for("nodejs.util.inspect.custom")]() { return "<TextNode>"; }
}

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = tag === "#fragment" ? 11 : 1;
    this.tagName = String(tag).toUpperCase();
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      parentElement: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + this.tagName + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this.hidden = false;
    this.disabled = false;
    this.open = false;
    this.scrollTop = 0;
    this.scrollHeight = 900;
    this.clientWidth = 1024;
    this.clientHeight = 760;
    this.offsetWidth = 1024;
    this.offsetHeight = 760;
    this.offsetParent = {};
    this._styleProps = new Map();
    const self = this;
    this.style = {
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
  _syncClassAttr() {
    const s = [...this._classes].join(" ");
    if (s) this._attrs.set("class", s);
    else this._attrs.delete("class");
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { this.setAttribute("id", v); }
  get className() { return [...this._classes].join(" "); }
  set className(v) {
    this._classes = new Set(String(v || "").split(/\s+/).filter(Boolean));
    this._syncClassAttr();
  }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const ch = this.children; return ch[ch.length - 1] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return i >= 0 ? (this.parentNode.childNodes[i + 1] || null) : null;
  }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const ch = this.parentNode.children;
    const i = ch.indexOf(this);
    return i >= 0 ? (ch[i + 1] || null) : null;
  }
  get previousElementSibling() {
    if (!this.parentNode) return null;
    const ch = this.parentNode.children;
    const i = ch.indexOf(this);
    return i > 0 ? ch[i - 1] : null;
  }
  get textContent() {
    return this.childNodes.map((n) => n.textContent || "").join("");
  }
  set textContent(v) {
    for (const c of this.childNodes) { c.parentNode = null; if (c.nodeType === 1) c.parentElement = null; }
    this.childNodes = [];
    if (v !== "" && v != null) {
      const t = new TextNode(v);
      t.parentNode = this;
      this.childNodes.push(t);
    }
  }
  get innerHTML() { return this._rawInnerHTML || ""; }
  set innerHTML(html) {
    this._rawInnerHTML = String(html ?? "");
    const target = this.tagName === "TEMPLATE" ? this.content : this;
    for (const c of target.childNodes) { c.parentNode = null; if (c.nodeType === 1) c.parentElement = null; }
    target.childNodes = [];
    parseHTMLInto(target, this._rawInnerHTML);
  }
  setAttribute(k, v) {
    const key = String(k);
    const val = String(v);
    this._attrs.set(key, val);
    if (key === "class") this._classes = new Set(val.split(/\s+/).filter(Boolean));
    if (key === "hidden") this.hidden = true;
  }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(k) { return this._attrs.has(k); }
  removeAttribute(k) {
    this._attrs.delete(k);
    if (k === "class") this._classes.clear();
    if (k === "hidden") this.hidden = false;
  }
  appendChild(node) {
    if (!node) return node;
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.appendChild(ch);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    if (node.nodeType === 1) node.parentElement = this;
    this.childNodes.push(node);
    return node;
  }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.insertBefore(ch, ref);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    node.parentNode = this;
    if (node.nodeType === 1) node.parentElement = this;
    if (idx < 0) this.childNodes.push(node);
    else this.childNodes.splice(idx, 0, node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) {
      this.childNodes.splice(idx, 1);
      node.parentNode = null;
      if (node.nodeType === 1) node.parentElement = null;
    }
    return node;
  }
  replaceChild(next, prev) {
    const idx = this.childNodes.indexOf(prev);
    if (idx < 0) return this.appendChild(next);
    if (next.parentNode) next.parentNode.removeChild(next);
    next.parentNode = this;
    if (next.nodeType === 1) next.parentElement = this;
    prev.parentNode = null;
    if (prev.nodeType === 1) prev.parentElement = null;
    this.childNodes[idx] = next;
    return prev;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  append(...ns) { for (const n of ns) if (n && typeof n === "object") this.appendChild(n); }
  replaceChildren(...ns) {
    while (this.childNodes.length) this.removeChild(this.childNodes[0]);
    this.append(...ns);
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    this._listeners.get(type).push(fn);
  }
  removeEventListener(type, fn) {
    const arr = this._listeners.get(type);
    if (!arr) return;
    const i = arr.indexOf(fn);
    if (i >= 0) arr.splice(i, 1);
  }
  dispatch(type, ev = {}) {
    const e = { type, target: this, currentTarget: this, ...ev };
    for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
    return e;
  }
  matches(sel) { return matchesSelector(this, sel, null); }
  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) {
      if (matchesSelector(cur, sel, null)) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  contains(other) {
    let cur = other;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentNode;
    }
    return false;
  }
  querySelector(sel) {
    const parts = splitTopComma(sel);
    for (const p of parts) {
      const hit = findFirst(this, p.trim(), this);
      if (hit) return hit;
    }
    return null;
  }
  querySelectorAll(sel) {
    const out = [];
    const seen = new Set();
    for (const p of splitTopComma(sel)) {
      findAll(this, p.trim(), this, out, seen);
    }
    return out;
  }
  focus() {}
  blur() {}
  getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 320, width: 320, height: 40 }; }
}

function parseHTMLInto(container, html) {
  const stack = [container];
  const s = String(html || "");
  let i = 0;
  while (i < s.length) {
    const lt = s.indexOf("<", i);
    if (lt < 0) {
      if (i < s.length) stack[stack.length - 1].appendChild(new TextNode(s.slice(i)));
      break;
    }
    if (lt > i) stack[stack.length - 1].appendChild(new TextNode(s.slice(i, lt)));
    if (s.startsWith("<!--", lt)) {
      const end = s.indexOf("-->", lt + 4);
      i = end < 0 ? s.length : end + 3;
      continue;
    }
    if (s.startsWith("</", lt)) {
      const gt = s.indexOf(">", lt + 2);
      if (gt < 0) break;
      const closeTag = s.slice(lt + 2, gt).trim().toUpperCase();
      for (let k = stack.length - 1; k >= 1; k--) {
        if (stack[k].tagName === closeTag) { stack.length = k; break; }
      }
      i = gt + 1;
      continue;
    }
    let gt = lt + 1;
    let inQ = "";
    while (gt < s.length) {
      const ch = s[gt];
      if (inQ) { if (ch === inQ) inQ = ""; }
      else if (ch === '"' || ch === "'") inQ = ch;
      else if (ch === ">") break;
      gt++;
    }
    if (gt >= s.length) break;
    const raw = s.slice(lt + 1, gt).trim();
    const selfClose = raw.endsWith("/");
    const body = selfClose ? raw.slice(0, -1).trim() : raw;
    const sp = body.search(/[\s/]/);
    const tag = (sp < 0 ? body : body.slice(0, sp)).toUpperCase();
    const attrStr = sp < 0 ? "" : body.slice(sp);
    const el = new DomNode(tag);
    const attrRe = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
    let m;
    while ((m = attrRe.exec(attrStr)) !== null) {
      const val = m[2] !== undefined ? unescAttr(m[2]) : m[3] !== undefined ? unescAttr(m[3]) : m[4] !== undefined ? unescAttr(m[4]) : "";
      el.setAttribute(m[1], val);
    }
    stack[stack.length - 1].appendChild(el);
    if (!selfClose && !VOID_TAGS.has(tag)) stack.push(el);
    i = gt + 1;
  }
}

function splitTopComma(sel) {
  const out = [];
  let cur = "", d = 0, b = 0;
  for (const ch of String(sel || "")) {
    if (ch === "(") d++; else if (ch === ")") d = Math.max(0, d - 1);
    else if (ch === "[") b++; else if (ch === "]") b = Math.max(0, b - 1);
    if (ch === "," && d === 0 && b === 0) { out.push(cur); cur = ""; }
    else cur += ch;
  }
  if (cur.trim()) out.push(cur);
  return out;
}

function matchesSimple(el, part, scope) {
  if (!el || el.nodeType !== 1) return false;
  if (part === ":scope") return el === scope;
  let rest = part;
  if (rest.startsWith(":scope")) {
    if (el !== scope) return false;
    rest = rest.slice(6);
  }
  const tagM = /^[a-zA-Z0-9-]+/.exec(rest);
  if (tagM) {
    if (el.tagName !== tagM[0].toUpperCase()) return false;
    rest = rest.slice(tagM[0].length);
  }
  const tokRe = /#([a-zA-Z0-9_-]+)|\.([a-zA-Z0-9_-]+)|\[([^\]=]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g;
  let m;
  while ((m = tokRe.exec(rest)) !== null) {
    if (m[1]) { if (el.id !== m[1]) return false; }
    else if (m[2]) { if (!el.classList.contains(m[2])) return false; }
    else if (m[3]) {
      const k = m[3].trim();
      const expected = m[4] ?? m[5] ?? m[6];
      if (expected === undefined) { if (!el.hasAttribute(k)) return false; }
      else if (el.getAttribute(k) !== expected) return false;
    }
  }
  return true;
}

function tokenizeComplex(sel) {
  const tokens = [];
  const s = String(sel || "").trim();
  let i = 0;
  while (i < s.length) {
    while (i < s.length && /\s/.test(s[i])) i++;
    if (i >= s.length) break;
    if (s[i] === ">") { tokens.push(">"); i++; continue; }
    let start = i, b = 0;
    while (i < s.length) {
      const ch = s[i];
      if (ch === "[") b++; else if (ch === "]") b = Math.max(0, b - 1);
      if (b === 0 && (/\s/.test(ch) || ch === ">")) break;
      i++;
    }
    tokens.push(s.slice(start, i));
  }
  return tokens;
}

function matchesSelector(el, sel, scope) {
  const tokens = tokenizeComplex(sel);
  if (!tokens.length) return false;
  function matchAt(node, ti) {
    if (!node || !matchesSimple(node, tokens[ti], scope)) return false;
    if (ti === 0) return true;
    if (tokens[ti - 1] === ">") return matchAt(node.parentNode, ti - 2);
    let p = node.parentNode;
    while (p) {
      if (matchAt(p, ti - 1)) return true;
      p = p.parentNode;
    }
    return false;
  }
  return matchAt(el, tokens.length - 1);
}

function findFirst(root, sel, scope) {
  const stack = [...root.children];
  while (stack.length) {
    const cur = stack.shift();
    if (matchesSelector(cur, sel, scope)) return cur;
    if (cur.children.length) stack.unshift(...cur.children);
  }
  return null;
}

function findAll(root, sel, scope, out, seen) {
  for (const ch of root.children) {
    if (matchesSelector(ch, sel, scope) && !seen.has(ch)) { seen.add(ch); out.push(ch); }
    findAll(ch, sel, scope, out, seen);
  }
}

function runSuite(label, appSrc) {
  const byId = new Map();
  const rootEl = new DomNode("HTML");
  const bodyEl = new DomNode("BODY");
  rootEl.appendChild(bodyEl);
  function getEl(sel) {
    const id = String(sel || "").startsWith("#") ? String(sel).slice(1) : String(sel || "");
    if (!byId.has(id)) {
      const el = new DomNode(id.includes("input") ? "TEXTAREA" : "DIV", id);
      bodyEl.appendChild(el);
      byId.set(id, el);
    }
    return byId.get(id);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const ta = getEl(inputSel);
    const send = new DomNode("BUTTON"); send.className = "send";
    const files = new DomNode("DIV"); files.className = "files";
    const attach = new DomNode("BUTTON"); attach.className = "attach";
    const fin = new DomNode("INPUT"); fin.setAttribute("type", "file");
    f.append(ta, send, files, attach, fin);
  }
  const scroller = new DomNode("DIV", "super-scroll");
  bodyEl.appendChild(scroller);
  const superThread = new DomNode("DIV", "super-thread");
  scroller.appendChild(superThread);
  byId.set("super-thread", superThread);
  for (const id of ["#thread-drawer", "#thread-scrim", "#file-view", "#worker-drawer", "#super-search"]) {
    getEl(id).hidden = true;
  }

  let reducedMotion = false;
  let rafSeq = 1;
  const rafQueue = new Map();
  let timerSeq = 1;
  const timers = new Map();

  function flushOneRafFrame() {
    const batch = [...rafQueue.entries()];
    rafQueue.clear();
    for (const [, fn] of batch) fn(Date.now());
    return batch.length;
  }
  function flushAllTimers() {
    const batch = [...timers.entries()];
    timers.clear();
    for (const [, entry] of batch) entry.fn();
    return batch.length;
  }

  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };
  const doc = {
    documentElement: rootEl,
    body: bodyEl,
    hidden: false,
    title: "Calico",
    hasFocus: () => true,
    activeElement: null,
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("#fragment"),
    getElementById: (id) => byId.get(id) || getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (String(sel || "").startsWith("#")) return getEl(sel);
      return bodyEl.querySelector(sel);
    },
    querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console, document: doc, localStorage, sessionStorage: localStorage,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", clipboard: { writeText: async () => {} } },
    innerWidth: 1280, innerHeight: 900,
    matchMedia: (q) => ({
      matches: String(q || "").includes("prefers-reduced-motion: reduce") ? reducedMotion : false,
      addEventListener() {},
    }),
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.set(id, fn); return id; },
    cancelAnimationFrame: (id) => { rafQueue.delete(id); },
    setTimeout: (fn, ms) => { const id = timerSeq++; timers.set(id, { fn, ms: Number(ms) || 0 }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 1, clearInterval() {},
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error, TypeError, Uint8Array, Intl,
    performance: { now: () => Date.now() },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1") },
    HTMLDialogElement: { prototype: {} }, HTMLElement: DomNode, Element: DomNode, Node: DomNode,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const marker = "  boot();\n})();";
  assert.equal(appSrc.includes(marker), true, label + ": expected boot() tail");
  const hook = "  window.__pinEyebrowTest = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); pinnedLocal.clear(); }, renderSuper: (o) => renderSuper(o) };\n})();";
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: label });
  const T = ctx.window.__pinEyebrowTest;
  T.setView("calico");
  ctx.window.CalicoI18n.setLang("zh");

  const now = Date.now();
  const ts = (m) => new Date(now - m * 60000).toISOString();
  const u1 = { id: "u1", role: "user", text: "请确认一下新版布局方案", at: ts(20), topic: "对齐优化" };
  const cPlain = { id: "cPlain", role: "calico", text: "纯文本消息，验证头像与正文首行严丝合缝对齐。", at: ts(15) };
  const cQuoted = {
    id: "cQuoted", role: "calico", text: "带 topic 与引用胶囊的消息。", at: ts(12),
    re: { entry: "u1", who: "你", text: "请确认一下新版布局方案" }, topic: "对齐优化",
    source_label: "外部渠道", source_url: "https://example.com/msg/1",
  };
  const cCard = { id: "cCard", role: "calico", text: "请拍板是否启用眉标动画？", at: ts(8), options: ["启用", "暂缓"] };
  const allEntries = [u1, cPlain, cQuoted, cCard];

  // A) Initial render with pre-pinned messages: eyebrow sits on .say above .avatar & .msg.assistant,
  //    already .is-open with no aria-hidden and no .pin-ind inside .msg.assistant.
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "u1", at: ts(20), summary: "新版布局", role: "user" },
    ],
  });
  T.renderSuper({ force: true });

  const quotedMsg = superThread.querySelector('.msg.assistant[data-id="cQuoted"]');
  const quotedRow = quotedMsg ? quotedMsg.closest(".say") : null;
  assert.equal(quotedRow !== null && quotedMsg !== null, true, label + ": cQuoted rendered");
  assert.equal(quotedRow.children.length, 3, label + ": pinned .say has 3 direct children (eyebrow, avatar, msg)");
  assert.equal(quotedRow.children[0].classList.contains("pin-eyebrow"), true, label + ": .pin-eyebrow is child[0] of .say");
  assert.equal(quotedRow.children[0].classList.contains("is-open"), true, label + ": pre-pinned eyebrow starts already open (no replay)");
  assert.equal(quotedRow.children[0].hasAttribute("aria-hidden"), false, label + ": pre-pinned eyebrow is visible to AT");
  assert.equal(quotedRow.children[1].classList.contains("avatar"), true, label + ": .avatar is child[1] of .say");
  assert.equal(quotedRow.children[2] === quotedMsg, true, label + ": .msg.assistant is child[2] of .say");
  assert.equal(quotedMsg.querySelector(".pin-ind") === null, true, label + ": .msg.assistant must NOT contain .pin-ind");
  assert.equal(quotedMsg.children[0].classList.contains("src-badge"), true, label + ": .src-badge stays first child inside .msg.assistant");
  assert.equal(quotedMsg.children[1].classList.contains("re"), true, label + ": .re stays directly after .src-badge inside .msg.assistant");

  const u1Msg = superThread.querySelector('.msg.user[data-id="u1"]');
  const u1Row = u1Msg ? u1Msg.closest(".mine") : null;
  assert.equal(u1Row !== null, true, label + ": u1 rendered");
  assert.equal(u1Row.children[0].classList.contains("pin-eyebrow"), true, label + ": pre-pinned .mine has .pin-eyebrow as child[0]");
  assert.equal(u1Row.children[0].classList.contains("is-open"), true, label + ": pre-pinned .mine eyebrow starts open");

  // B) Unpinned plain & card Calico messages have 2 direct children (.avatar, .msg.assistant)
  const plainMsg = superThread.querySelector('.msg.assistant[data-id="cPlain"]');
  const plainRow = plainMsg ? plainMsg.closest(".say") : null;
  const plainAv = plainRow ? plainRow.children[0] : null;
  assert.equal(plainRow !== null && plainRow.children.length, 2, label + ": unpinned .say has 2 children");
  assert.equal(plainAv !== null && plainAv.classList.contains("avatar"), true, label + ": child[0] is .avatar when unpinned");

  // C) Toggle Pin ON on cPlain (normal motion): enters collapsed (0fr), survives mid-enter re-render, opens on 2nd rAF
  rafQueue.clear();
  timers.clear();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "u1", at: ts(20), summary: "新版布局", role: "user" },
      { id: "cPlain", at: ts(15), summary: "纯文本", role: "calico" },
    ],
  });
  T.renderSuper();

  assert.equal(plainRow.classList.contains("is-pinned"), true, label + ": cPlain row gets .is-pinned");
  assert.equal(plainRow.children.length, 3, label + ": cPlain gets .pin-eyebrow inserted above .avatar");
  const plainEyebrow = plainRow.children[0];
  assert.equal(plainEyebrow.classList.contains("pin-eyebrow"), true, label + ": inserted child[0] is .pin-eyebrow");
  assert.equal(plainEyebrow.classList.contains("is-open"), false, label + ": newly pinned eyebrow starts collapsed before rAF");
  assert.equal(plainEyebrow.getAttribute("aria-hidden"), "true", label + ": collapsed entering eyebrow starts aria-hidden=true");
  assert.equal(plainRow.children[1] === plainAv, true, label + ": .avatar node preserved in place");
  assert.equal(plainRow.children[2] === plainMsg, true, label + ": .msg.assistant node preserved in place");
  assert.equal(plainMsg.querySelector(".pin-ind") === null, true, label + ": .pin-ind never enters .msg.assistant on toggle");

  // Frame 1 rAF -> queues Frame 2; intermediate renderSuper does not snap .is-open early
  assert.equal(flushOneRafFrame() >= 1, true, label + ": 1st rAF scheduled");
  assert.equal(plainEyebrow.classList.contains("is-open"), false, label + ": still collapsed after 1st rAF");
  T.renderSuper();
  assert.equal(plainEyebrow.classList.contains("is-open"), false, label + ": mid-enter re-render does not snap .is-open");

  // Frame 2 rAF -> opens smoothly to 1fr
  assert.equal(flushOneRafFrame() >= 1, true, label + ": 2nd rAF scheduled");
  assert.equal(plainEyebrow.classList.contains("is-open"), true, label + ": eyebrow becomes .is-open on 2nd rAF");
  assert.equal(plainEyebrow.hasAttribute("aria-hidden"), false, label + ": aria-hidden cleared on open");

  // D) Toggle Pin OFF on cPlain (normal motion): smooth collapse (.is-closing), removed on transitionend
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "u1", at: ts(20), summary: "新版布局", role: "user" },
    ],
  });
  T.renderSuper();
  assert.equal(plainRow.classList.contains("is-pinned"), false, label + ": .is-pinned removed on unpin");
  assert.equal(plainRow.children[0] === plainEyebrow, true, label + ": eyebrow stays in DOM during collapse animation");
  assert.equal(plainEyebrow.classList.contains("is-open"), false, label + ": .is-open removed on collapse");
  assert.equal(plainEyebrow.classList.contains("is-closing"), true, label + ": .is-closing added on collapse");
  assert.equal(plainEyebrow.getAttribute("aria-hidden"), "true", label + ": collapsing eyebrow hidden from AT");

  // Unrelated property transitionend must NOT prematurely remove the eyebrow
  plainEyebrow.dispatch("transitionend", { target: plainEyebrow, propertyName: "transform" });
  assert.equal(plainRow.children[0] === plainEyebrow, true, label + ": non-opacity transitionend ignored");

  // Mid-collapse re-pin reverses smoothly on the exact same node!
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "u1", at: ts(20), summary: "新版布局", role: "user" },
      { id: "cPlain", at: ts(15), summary: "纯文本", role: "calico" },
    ],
  });
  T.renderSuper();
  assert.equal(plainRow.children[0] === plainEyebrow, true, label + ": mid-collapse re-pin reuses exact .pin-eyebrow node");
  assert.equal(plainEyebrow.classList.contains("is-closing"), false, label + ": .is-closing cleared on reversal");
  assert.equal(plainEyebrow.classList.contains("is-open"), true, label + ": .is-open restored immediately on reversal");
  assert.equal(plainEyebrow.hasAttribute("aria-hidden"), false, label + ": aria-hidden cleared on reversal");

  // Unpin again and finish via opacity transitionend
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "u1", at: ts(20), summary: "新版布局", role: "user" },
    ],
  });
  T.renderSuper();
  assert.equal(plainEyebrow.classList.contains("is-closing"), true, label + ": enters .is-closing again");
  plainEyebrow.dispatch("transitionend", { target: plainEyebrow, propertyName: "opacity" });
  assert.equal(plainRow.children.length, 2, label + ": .pin-eyebrow removed cleanly on opacity transitionend");
  assert.equal(plainRow.children[0] === plainAv, true, label + ": .avatar back at child[0] after collapse");

  // E) Failsafe timer removes collapsing eyebrow even when transitionend never fires (e.g. off-screen)
  timers.clear();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [{ id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" }],
  });
  T.renderSuper();
  assert.equal(u1Row.children[0].classList.contains("is-closing"), true, label + ": .mine eyebrow collapses smoothly too");
  assert.equal(flushAllTimers() >= 1, true, label + ": failsafe timer fires");
  assert.equal(u1Row.querySelector(".pin-eyebrow") === null, true, label + ": failsafe timer cleans up .mine .pin-eyebrow");

  // F) Rapid pin ON -> OFF before rAF fires cancels cleanly with immediate removal
  rafQueue.clear();
  const cardMsg = superThread.querySelector('.msg.assistant[data-id="cCard"]');
  const cardRow = cardMsg ? cardMsg.closest(".say") : null;
  assert.equal(cardRow !== null, true, label + ": cCard rendered");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "cCard", at: ts(8), summary: "拍板", role: "calico" },
    ],
  });
  T.renderSuper();
  assert.equal(cardRow.children[0].classList.contains("pin-eyebrow"), true, label + ": cCard eyebrow inserted");
  assert.equal(cardRow.children[0].classList.contains("is-open"), false, label + ": cCard eyebrow pending rAF");
  T.setSup({
    router: { status: "idle", alive: true },
    entries: allEntries,
    workers: [],
    pending: [],
    pinned: [{ id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" }],
  });
  T.renderSuper();
  assert.equal(cardRow.querySelector(".pin-eyebrow") === null, true, label + ": rapid unpin before rAF removes immediately");

  // G) Streaming content update + language switch keeps .pin-eyebrow outside .msg.assistant and syncs copy
  ctx.window.CalicoI18n.setLang("en");
  const cQuotedUpdated = { ...cQuoted, text: "带 topic 与引用胶囊的消息（已追加第二段）。" };
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [u1, cPlain, cQuotedUpdated, cCard],
    workers: [],
    pending: [],
    pinned: [{ id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" }],
  });
  T.renderSuper();
  assert.equal(quotedRow.children[0].classList.contains("pin-eyebrow"), true, label + ": streaming update preserves .pin-eyebrow");
  assert.equal(quotedRow.children[0].querySelector(".pin-ind span")?.textContent, "Bookmarked", label + ": English label synced in place");
  assert.equal(quotedMsg.querySelector(".pin-ind") === null, true, label + ": streaming update never puts .pin-ind back inside .msg.assistant");
  ctx.window.CalicoI18n.setLang("zh");

  // H) prefers-reduced-motion: reduce bypasses rAF enter and transitionend exit
  reducedMotion = true;
  rafQueue.clear();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [u1, cPlain, cQuotedUpdated, cCard],
    workers: [],
    pending: [],
    pinned: [
      { id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" },
      { id: "cCard", at: ts(8), summary: "拍板", role: "calico" },
    ],
  });
  T.renderSuper();
  assert.equal(cardRow.children[0].classList.contains("pin-eyebrow"), true, label + ": reduced-motion inserts .pin-eyebrow");
  assert.equal(cardRow.children[0].classList.contains("is-open"), true, label + ": reduced-motion opens immediately without rAF");
  assert.equal(cardRow.children[0].hasAttribute("aria-hidden"), false, label + ": reduced-motion omits aria-hidden");

  T.setSup({
    router: { status: "idle", alive: true },
    entries: [u1, cPlain, cQuotedUpdated, cCard],
    workers: [],
    pending: [],
    pinned: [{ id: "cQuoted", at: ts(12), summary: "带 topic", role: "calico" }],
  });
  T.renderSuper();
  assert.equal(cardRow.querySelector(".pin-eyebrow") === null, true, label + ": reduced-motion removes immediately on unpin");
}

runSuite("web/app.js", webApp);
console.log("ALL PIN EYEBROW ALIGNMENT & ANIMATION TESTS PASSED");
`
	out, err := runNodeTest(t, root, jsTest)
	if err != nil {
		t.Fatalf("pin eyebrow alignment & animation test failed: %v\n%s", err, out)
	}
}
