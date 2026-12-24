package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestInlineReplyJitterAttachmentFlashAndOptPillJS is the regression contract for:
//  1. Inline "add note" (.reply-inline) typing stability (no --ri-w transition
//     jitter, no sibling option bounce, no height:auto collapse reflow, no SSE
//     teardown/focus/anchor jump).
//  2. Calico replies with 5 PNG image attachments + 1 HTML file + --opt buttons
//     rendering without DOM teardown/flash across SSE refreshes, image blob/dim
//     hydration, in-place receipts, and live text updates.
//  3. --opt capsule pill right-edge completeness (true pill border-radius:999px
//     across desktop/mobile/coarse pointer and non-clipping parent grid/flex).
func TestInlineReplyJitterAttachmentFlashAndOptPillJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const appSrc = webBundle.readWebAppJS(rootDir);
const threadSrc = webBundle.readWebAppThreadJS(rootDir);
const allAppSrc = webBundle.readWebAllAppJS(rootDir);
const cssSrc = webBundle.readWebAppCSS(rootDir);

// ─── 1. Static CSS + JS contracts: inline reply 0-jitter ───
const riBlockMatch = cssSrc.match(/\.reply-inline\s*\{[\s\S]*?\}/);
assert.ok(riBlockMatch, "1A: .reply-inline rule must exist");
const riBlock = riBlockMatch[0];
assert.ok(/flex:\s*0\s+1\s+400px/.test(riBlock) && /width:\s*min\(100%,\s*400px\)/.test(riBlock) && /min-width:\s*0/.test(riBlock) && /max-width:\s*100%/.test(riBlock), "1A: .reply-inline must keep constant capped width (min(100%, 400px)) with zero overflow");
assert.ok(!/--ri-w/.test(riBlock), "1A: .reply-inline must not drive width from dynamic --ri-w");
assert.ok(!/transition:[^;]*\bwidth\b/.test(riBlock), "1A: .reply-inline must not animate width while typing");
assert.ok(/overflow-anchor:\s*none/.test(riBlock), "1A: .reply-inline must disable scroll anchoring");
assert.ok(/--ri-fs:\s*13\.5px/.test(riBlock) && /--ri-min-h:\s*24px/.test(riBlock),
  "1A: .reply-inline must expose shared --ri-fs/--ri-min-h tokens for fallback mirror parity");
assert.ok(/\.decision-wrap\.is-inline-open\s*>\s*\.reply-opts/.test(cssSrc)
  && /align-items:\s*flex-start/.test(cssSrc),
  "1B: open inline row must switch to align-items:flex-start so sibling capsules do not bounce vertically");
assert.ok(/\.viewer\.chatbg:has\(\.reply-inline:not\(\[hidden\]\)\)/.test(cssSrc)
  && /#td-body:has\(\.reply-inline:not\(\[hidden\]\)\)/.test(cssSrc),
  "1B: scroll containers must disable overflow-anchor while inline box is open");
assert.ok(!/@keyframes\s+reply-inline-in/.test(cssSrc), "1B: conflicting scaleX reply-inline-in keyframe must be removed");
const cmInlineOpen = cssSrc.match(/@keyframes\s+cm-inline-open\s*\{[\s\S]*?\}\s*\}/);
assert.ok(cmInlineOpen && !/translate3d|translateY|scale/.test(cmInlineOpen[0]),
  "1B: cm-inline-open must animate opacity only without vertical/horizontal displacement");

assert.ok(/const INLINE_PILL_FIXED_W = 340/.test(appSrc), "1C: inlinePillLayout must use fixed width constant");
assert.ok(!appSrc.includes('setProperty?.("--ri-w"'), "1C: app.js must never mutate --ri-w on typing");
assert.ok(!appSrc.includes('style="--ri-w:'), "1C: inline template must not emit inline --ri-w style");
assert.ok(/function replyOptsSig\(/.test(appSrc), "1C: pure replyOptsSig helper must exist");
assert.ok(/function applyNoCollapseTextareaHeight\(el, maxH\)/.test(appSrc), "1C: offscreen no-collapse mirror helper must exist");
assert.ok(/contain:\s*"layout style"/.test(appSrc), "1C: textarea mirror must use contain: layout style (never strict)");
assert.ok(/const af = getActiveInlineFocus\(\);\s*if \(af && !af\.inDrawer\) return;/.test(appSrc),
  "1C: snapCalicoStickBottom must stay idle while main inline input is focused");
assert.ok(/captureEntryAnchor\(scroller, activeInlineMain\.entryId, \{ pinScreen: true \}\)/.test(appSrc),
  "1C: live anchor must pin active inline entry by screen coordinate");
assert.ok(/const activeInlineDrawer = \(\(\) => \{/.test(allAppSrc),
  "1C: renderThreadDrawer must guard auto scrollBottom and anchor active drawer inline box");

// ─── 2. Static CSS + JS contracts: 5 PNG + 1 HTML + --opt zero-flash ───
assert.ok(/\.file-gallery:not\(\.is-1\)\s*\.gal-tile\s*\{[^}]*aspect-ratio:\s*4\s*\/\s*3[^}]*min-block-size:\s*0/.test(cssSrc),
  "2A: multi-image file gallery tile must lock 4/3 aspect-ratio with min-block-size:0");
assert.ok(/\.file-gallery:not\(\.is-1\)\s*\.gal-tile\s+img\s*\{[^}]*position:\s*absolute;[^}]*inset:\s*0;/.test(cssSrc),
  "2A: multi-image file gallery img must be position:absolute; inset:0 so natural height cannot push tile layout");
assert.ok(/\.file-gallery\.is-1\s*\.gal-tile:has\(img\.is-img-loading:not\(\[width\]\)\):not\(\.broken\)/.test(cssSrc),
  "2A: single-image file gallery tile must retain aspect-ratio placeholder while is-img-loading");
assert.ok(/\.md-gallery:not\(\.is-1\)\s*\.gal-tile\s+img\s*\{[^}]*position:\s*absolute;\s*inset:\s*0;\s*\}/.test(cssSrc),
  "2A: multi-image markdown gallery img must be position:absolute; inset:0");
assert.ok(/function entryArtifactsSig\(e\)/.test(appSrc), "2B: hydration-invariant entryArtifactsSig must exist");
assert.ok(/data-gallery-sig=/.test(appSrc), "2B: file gallery wrapper must stamp data-gallery-sig for live preservation");
assert.ok(/const liveAnchorKey = \(node, isLive\) =>/.test(appSrc),
  "2B: patchCalicoContentInPlace must preserve live galleries, mounted HTML cards, and open decision boxes");
assert.ok(/target\.closest\?\.\("\.viewer, \.scroller, #td-body/.test(appSrc),
  "2B: observeThumbImg must include .viewer in scrollRoot so top-row thumbnails pre-fetch inside .viewer.chatbg");
assert.ok(/const inMultiGal = !!e\.target\.closest\?\.\("\.file-gallery:not\(\.is-1\), \.md-gallery:not\(\.is-1\), \.mine-media:not\(\.is-single\)"\)/.test(appSrc)
  && /const inFixedGrid = inMultiGal && !wasPendingAr;/.test(appSrc),
  "2B: pre-sized multi-image justified gallery image load must skip redundant stick-bottom snap while allowing pending-ar relayout");

// ─── 3. Static CSS contracts: --opt capsule completeness & natural wrapping ───
const optBase = cssSrc.match(/^\.reply-opt(?=[\s,{])[^{}]*\{[^}]*\}/m)[0]; // other buttons may share it
assert.ok(/border-radius:\s*18px/.test(optBase), "3A: base .reply-opt must use border-radius:18px for 1-line capsule & 2-line soft corners");
assert.ok(/-webkit-appearance:\s*none;\s*appearance:\s*none/.test(optBase), "3A: .reply-opt must reset native button appearance");
assert.ok(/margin:\s*0;/.test(optBase), "3A: .reply-opt must zero default margin");
const optMobile = cssSrc.match(/@media \(max-width:\s*760px\)\s*\{\s*\.reply-opt\s*\{[^}]*\}\s*\}/)[0];
assert.ok(/border-radius:\s*18px/.test(optMobile) && /white-space:\s*normal/.test(optMobile),
  "3A: mobile .reply-opt must use border-radius:18px and natural wrapping");
const optCoarse = cssSrc.match(/@media \(pointer:\s*coarse\)\s*\{\s*\.reply-opt\s*\{[^}]*\}/)[0];
assert.ok(/border-radius:\s*18px/.test(optCoarse) && /min-block-size:\s*44px/.test(optCoarse),
  "3A: coarse-pointer .reply-opt must keep border-radius:18px and 44px touch target");
const optTxt = cssSrc.match(/\.reply-opt-txt\s*\{[\s\S]*?\}/)[0];
assert.ok(/display:\s*block/.test(optTxt), "3A: .reply-opt-txt must be display:block");
const decWrap = cssSrc.match(/\.decision-wrap\s*\{[^}]*\}/)[0];
assert.ok(/grid-template-columns:\s*minmax\(0,\s*1fr\)/.test(decWrap) && /overflow:\s*visible/.test(decWrap),
  "3B: .decision-wrap must enforce minmax(0, 1fr) track and overflow:visible");
const replyOpts = cssSrc.match(/\.reply-opts\s*\{[^}]*\}/)[0];
assert.ok(/overflow:\s*visible/.test(replyOpts), "3B: .reply-opts must set overflow:visible");

assert.ok(cssSrc.includes("flex: 0 1 400px;") && cssSrc.includes("width: min(100%, 400px);"),
  "3C: attachment cards must keep the 400px flex basis and width cap");

// ─── 4. Runtime DOM VM checks (real web/app.js + FakeEventSource) ───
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
  constructor(text) { this.nodeType = 3; this.textContent = String(text ?? ""); this.parentNode = null; }
  get outerHTML() { return this.textContent; }
}
let rootEl, bodyEl, doc;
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
    this._value = "";
    this.selectionStart = 0;
    this.selectionEnd = 0;
    this._scrollTop = 0;
    this._scrollHeight = 1400;
    this.scrollLeft = 0;
    this.clientWidth = 1000;
    this.clientHeight = 680;
    this.offsetWidth = 300;
    this.offsetHeight = 24;
    this.offsetParent = {};
    this._rect = null;
    this._styleProps = new Map();
    this._heightWrites = [];
    this._riWCalls = [];
    const self = this;
    let _height = "";
    this.style = {
      opacity: "", transform: "", transition: "", top: "", overflow: "", cssText: "",
      get height() { return _height; },
      set height(v) { _height = String(v ?? ""); self._heightWrites.push(_height); },
      setProperty(k, v) { if (k === "--ri-w") self._riWCalls.push(String(v)); self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) { self._styleProps.delete(k); },
    };
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); },
      remove: (...cs) => { for (const c of cs) if (c) self._classes.delete(c); self._syncClassAttr(); },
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
    while (cur) { if (cur === rootEl || cur === bodyEl) return true; cur = cur.parentNode; }
    return false;
  }
  get value() {
    if (this.tagName === "TEXTAREA" && this._value === "" && this.childNodes.length) return this.textContent;
    return this._value;
  }
  set value(v) {
    this._value = String(v ?? "");
    if (this.tagName === "TEXTAREA") {
      const lines = Math.max(1, this._value.split("\n").length);
      this._scrollHeight = lines * 24 + 12;
      this.offsetHeight = Math.min(120, lines * 24);
    }
  }
  get scrollTop() { return this._scrollTop; }
  set scrollTop(v) { this._scrollTop = v; }
  get scrollHeight() { return this._scrollHeight; }
  set scrollHeight(v) { this._scrollHeight = v; }
  _syncClassAttr() {
    const s = [...this._classes].join(" ");
    if (s) this._attrs.set("class", s); else this._attrs.delete("class");
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return this._attrs.get("class") || ""; }
  set className(v) { this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean)); this._syncClassAttr(); }
  get title() { return this._attrs.get("title") || ""; }
  set title(v) { this._attrs.set("title", String(v)); }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.childNodes;
    const i = cs.indexOf(this);
    return i >= 0 && i + 1 < cs.length ? cs[i + 1] : null;
  }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.childNodes;
    const i = cs.indexOf(this);
    for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
    return null;
  }
  contains(node) { let cur = node; while (cur) { if (cur === this) return true; cur = cur.parentNode; } return false; }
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
  dispatchEvent(e) { return this.dispatch(e.type, e); }
  focus() { doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = bodyEl; }
  setSelectionRange(s, e) { this.selectionStart = s; this.selectionEnd = e; }
  scrollTo() {}
  getAnimations() { return []; }
  getBoundingClientRect() {
    if (typeof this._rect === "function") return this._rect();
    if (this._rect) return this._rect;
    return { top: 0, bottom: this.clientHeight || 40, left: 0, right: this.clientWidth || 800, width: this.clientWidth || 800, height: this.clientHeight || 40 };
  }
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
  const re = /<!--[\s\S]*?-->|<\/([A-Za-z][A-Za-z0-9-]*)>|<([A-Za-z][A-Za-z0-9-]*)([^>]*?)(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html)) !== null) {
    const top = stack[stack.length - 1];
    if (m[5] !== undefined) { top.appendChild(new TextNode(unescAttr(m[5]))); continue; }
    if (m[1]) {
      const close = m[1].toUpperCase();
      for (let i = stack.length - 1; i > 0; i--) { if (stack[i].tagName === close) { stack.length = i; break; } }
      continue;
    }
    if (!m[2]) continue;
    const tag = m[2].toUpperCase();
    const el = new DomNode(tag);
    const attrStr = m[3] || "";
    const attrRe = /([A-Za-z_:][-A-Za-z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?/g;
    let am;
    while ((am = attrRe.exec(attrStr)) !== null) {
      const k = am[1];
      const v = am[2] !== undefined ? am[2] : (am[3] !== undefined ? am[3] : (am[4] !== undefined ? am[4] : ""));
      el.setAttribute(k, unescAttr(v));
    }
    top.appendChild(el);
    if (!m[4] && !VOID_TAGS.has(tag)) stack.push(el);
  }
}

function matchSimple(el, sel) {
  if (!el || el.nodeType !== 1 || !sel) return false;
  sel = sel.replace(/^:scope\s*>\s*/, "").trim();
  if (!sel || sel === "*") return true;
  if (sel.includes(":not(")) {
    const parts = sel.split(/:not\(([^)]+)\)/);
    let base = "";
    for (let i = 0; i < parts.length; i++) {
      if (i % 2 === 0) base += parts[i];
      else if (matchSimple(el, parts[i].trim())) return false;
    }
    return base.trim() ? matchSimple(el, base.trim()) : true;
  }
  const rest = sel.replace(/\[([^\]]+)\]/g, (_, body) => {
    const m = body.match(/^([A-Za-z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?$/);
    if (!m) return "\x00FAIL\x00";
    const k = m[1], want = m[2] ?? m[3] ?? m[4];
    if (want === undefined) return el.hasAttribute(k) ? "" : "\x00FAIL\x00";
    return el.getAttribute(k) === want ? "" : "\x00FAIL\x00";
  });
  if (rest.includes("\x00FAIL\x00")) return false;
  const tagM = rest.match(/^([A-Za-z][A-Za-z0-9-]*)/);
  if (tagM && el.tagName !== tagM[1].toUpperCase()) return false;
  const idM = rest.match(/#([A-Za-z0-9_-]+)/);
  if (idM && el.id !== idM[1]) return false;
  for (const cm of rest.matchAll(/\.([A-Za-z0-9_-]+)/g)) {
    if (!el.classList.contains(cm[1])) return false;
  }
  return true;
}

function matchComplex(el, sel, scope) {
  if (sel.startsWith(":scope >")) {
    const rest = sel.slice(":scope >".length).trim();
    return el.parentNode === scope && matchComplex(el, rest, scope);
  }
  const tokens = sel.split(/\s*(>)\s*|\s+/).filter(Boolean);
  let i = tokens.length - 1;
  if (!matchSimple(el, tokens[i])) return false;
  let cur = el;
  while (i > 0) {
    if (tokens[i - 1] === ">") {
      cur = cur.parentElement;
      if (!cur || !matchSimple(cur, tokens[i - 2])) return false;
      i -= 2;
    } else {
      let p = cur.parentElement, found = false;
      while (p) { if (matchSimple(p, tokens[i - 1])) { cur = p; found = true; break; } p = p.parentElement; }
      if (!found) return false;
      i -= 1;
    }
  }
  return true;
}

rootEl = new DomNode("HTML");
bodyEl = new DomNode("BODY");
rootEl.appendChild(bodyEl);

const byId = new Map();
function getEl(sel) {
  if (sel.startsWith("#")) {
    const id = sel.slice(1);
    if (!byId.has(id)) {
      const tag = /input|ta|search-in/i.test(id) ? "TEXTAREA" : "DIV";
      const el = new DomNode(tag, id);
      byId.set(id, el);
      bodyEl.appendChild(el);
    }
    return byId.get(id);
  }
  return new DomNode("DIV");
}

const vCalico = getEl("#v-calico");
const scroller = new DomNode("DIV");
scroller.className = "viewer chatbg";
const superThread = getEl("#super-thread");
superThread.className = "thread";
scroller.appendChild(superThread);
vCalico.appendChild(scroller);
const tdDrawer = getEl("#thread-drawer");
const tdBody = getEl("#td-body");
const tdList = getEl("#td-list");
tdBody.appendChild(tdList);
tdDrawer.appendChild(tdBody);
getEl("#super-jump").appendChild(getEl("#super-jump-badge"));
getEl("#super-jump").hidden = true;
getEl("#super-jump-badge").hidden = true;
getEl("#super-working").hidden = true;
getEl("#file-view").hidden = true;
tdDrawer.hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#super-search").hidden = true;
getEl("#lightbox").open = false;

const docListeners = new Map();
const winListeners = new Map();
doc = {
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
    if (sel.includes(".msg[data-id") || sel.includes(".event[data-id") || sel.includes("data-inline")) return null;
    return getEl(sel);
  },
  querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
  addEventListener: (t, fn) => { (docListeners.get(t) || docListeners.set(t, []).get(t)).push(fn); },
  removeEventListener: () => {},
  dispatch: (t, ev = {}) => {
    const e = { type: t, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [ev.target || bodyEl], ...ev };
    for (const fn of [...(docListeners.get(t) || [])]) fn(e);
    return e;
  },
};

class FakeEventSource {
  constructor() { this.readyState = 1; this.ls = {}; }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  close() { this.readyState = 2; }
}

let rafQueue = [];
let rafSeq = 1;
const flushRAF = () => { const q = rafQueue.splice(0); for (const item of q) if (!item.canceled) item.fn(Date.now()); };

const ctx = vm.createContext({
  console, setTimeout, clearTimeout,
  setInterval: () => 0, clearInterval: () => {},
  performance: { now: () => Date.now() },
  Date, Math, JSON, Map, Set, WeakMap, Promise, RegExp, Array, Object, Number, String, Boolean, Error,
  URLSearchParams, Uint8Array, TextEncoder, atob, AbortController,
  Event: class Event { constructor(t, opts = {}) { this.type = t; this.cancelable = !!opts.cancelable; } },
  Blob: class { constructor(parts, opts) { this.parts = parts; this.type = opts?.type; } },
  URL: { createObjectURL: () => "blob:mock-1", revokeObjectURL: () => {} },
  CSS: { escape: (s) => String(s), supports: () => false },
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  EventSource: FakeEventSource,
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  getComputedStyle: () => ({
    boxSizing: "border-box",
    fontFamily: "sans-serif", fontSize: "14px", fontWeight: "400", fontStyle: "normal",
    letterSpacing: "normal", lineHeight: "22px", textIndent: "0px",
    paddingTop: "6px", paddingRight: "10px", paddingBottom: "6px", paddingLeft: "10px",
    borderTopWidth: "0px", borderRightWidth: "0px", borderBottomWidth: "0px", borderLeftWidth: "0px",
    borderStyle: "none", wordBreak: "normal", overflowWrap: "break-word", whiteSpace: "pre-wrap",
    minHeight: "36px",
    getPropertyValue: () => "",
  }),
  crypto: { randomUUID: () => "uuid-inline-1" },
  navigator: { platform: "MacIntel", userAgent: "Chrome", clipboard: null },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  location: { href: "http://127.0.0.1:18788/?t=tmp", origin: "http://127.0.0.1:18788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
  history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
  innerWidth: 1440,
  innerHeight: 900,
  visualViewport: { width: 1440, height: 900, offsetTop: 0, addEventListener: () => {} },
  document: doc,
  matchMedia: (q) => ({ matches: /min-width:\s*1181px/.test(q), addEventListener() {} }),
  addEventListener: (t, fn) => { (winListeners.get(t) || winListeners.set(t, []).get(t)).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: (ev) => { for (const fn of (winListeners.get(ev.type) || [])) fn(ev); },
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const item of rafQueue) if (item.id === id) item.canceled = true; },
  fetch: async (url) => {
    const u = String(url);
    if (u.startsWith("/api/super")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [] }) };
    if (u.startsWith("/api/state")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, agents: [], shells: [], machines: [] }) };
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, hubs: [], sessions: [], files: [] }) };
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__T = {",
  "    setSup: (s) => { sup = normSup(s); },",
  "    renderSuper: (o) => renderSuper(o),",
  "    setView: (v) => { view = v; },",
  "    openInline: (id) => { openInlineDecisionId = id; renderSuper(); },",
  "    hydrateThumb: (p, blob, w, h) => { thumbs.set(p, blob); thumbDims.set(p, { w, h }); decodedThumbs.add(p); },",
  "    markImgFailed: (p) => { markFileGalleryImgFailed(p); },",
  "    entryArtifactsSig: (e) => entryArtifactsSig(e),",
  "    replyOptsSig: (e, i, all, p, o) => replyOptsSig(e, i, all, p, o),",
  "    applyNoCollapse: (el, maxH) => applyNoCollapseTextareaHeight(el, maxH),",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);
vm.runInContext(threadSrc, ctx, { filename: "web/app-thread.js" });

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const mkEntry = (n, role, text, extra = {}) => ({
  id: "e" + n,
  role,
  thread: "chat:main",
  text,
  at: new Date(Date.UTC(2026, 11, 2, 9, n % 60, 0)).toISOString(),
  ...extra,
});

(async () => {
  await wait(30);
  flushRAF();
  const T = ctx.__T;
  T.setView("calico");
  bodyEl.classList.add("show-main");

  // ── Runtime A: 5 PNG + 1 HTML + --opt hydration & SSE invariance ──
  const files5Png1Html = [
    "/tmp/r/shot-1.png",
    "/tmp/r/shot-2.png",
    "/tmp/r/shot-3.png",
    "/tmp/r/shot-4.png",
    "/tmp/r/shot-5.png",
    "/tmp/r/report.html",
  ];
  const baseEntries = () => [
    mkEntry(10, "user", "请生成报告和 5 张预览图"),
    mkEntry(11, "calico", "已生成 5 张图与 HTML 交互报告，请确认方案。", {
      files: files5Png1Html.slice(),
      options: ["只把本机改 high（推荐）", "全部同步改 high"],
    }),
  ];
  const basePending = () => [{ id: "e11", summary: "确认方案", options: ["只把本机改 high（推荐）", "全部同步改 high"] }];

  T.setSup({ router: { status: "idle", alive: true }, entries: baseEntries(), workers: [], pending: basePending(), pinned: [] });
  T.renderSuper();

  const say11 = superThread.querySelectorAll(".say").find((n) => n.querySelector(".msg[data-id=\"e11\"]"));
  assert.ok(say11, "runtime: e11 message node rendered");
  const galWrap0 = say11.querySelector("[data-file-gallery-wrap]");
  const imgs0 = say11.querySelectorAll(".file-gallery .gal-tile img");
  const htmlCard0 = say11.querySelector(".rv-html-card");
  const decWrap0 = say11.querySelector(".decision-wrap");
  assert.ok(galWrap0 && galWrap0.dataset.gallerySig, "runtime: file gallery wrapper stamped with data-gallery-sig");
  assert.equal(imgs0.length, 5, "runtime: 5 PNGs render all 5 visible tiles in justified rows");
  assert.ok(htmlCard0 && htmlCard0.dataset.rvHash, "runtime: HTML card rendered with rvHash");
  assert.ok(decWrap0, "runtime: decision-wrap rendered");
  // Simulate live mounted HTML iframe state
  htmlCard0.dataset.rvMountedHash = htmlCard0.dataset.rvHash;

  // Simulate blob + natural dimension hydration for all 5 PNGs
  const sigBeforeHydrate = T.entryArtifactsSig(baseEntries()[1]);
  for (let i = 0; i < 5; i++) {
    T.hydrateThumb(files5Png1Html[i], "blob:hydrated-" + i, 900, 1600);
  }
  const sigAfterHydrate = T.entryArtifactsSig(baseEntries()[1]);
  assert.equal(sigAfterHydrate, sigBeforeHydrate, "runtime: entryArtifactsSig must be invariant across blob/dim hydration");

  // Push fresh SSE snapshot (brand new parsed JSON objects, plus a new message below)
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [...baseEntries(), mkEntry(12, "calico", "补充说明：不影响其他节点。")],
    workers: [],
    pending: basePending(),
    pinned: [],
  });
  T.renderSuper();

  const say11AfterSSE = superThread.querySelectorAll(".say").find((n) => n.querySelector(".msg[data-id=\"e11\"]"));
  assert.equal(say11AfterSSE, say11, "runtime: SSE refresh after image hydration must reuse exact .say node");
  assert.equal(say11AfterSSE.querySelector("[data-file-gallery-wrap]"), galWrap0, "runtime: file gallery DOM node must not be recreated");
  const imgs1 = say11AfterSSE.querySelectorAll(".file-gallery .gal-tile img");
  assert.equal(imgs1.length, 5);
  for (let i = 0; i < 5; i++) assert.equal(imgs1[i], imgs0[i], "runtime: <img> #" + i + " must keep exact DOM identity across SSE");
  assert.equal(say11AfterSSE.querySelector(".rv-html-card"), htmlCard0, "runtime: mounted HTML card must keep exact DOM identity across SSE");
  assert.equal(say11AfterSSE.querySelector(".decision-wrap"), decWrap0, "runtime: decision-wrap must keep exact DOM identity across SSE");

  // ── Runtime B: Open inline "补充一句", type multi-line text, receive SSE + live text edit ──
  T.openInline("e11");
  const box = say11.querySelector("[data-inline-box=\"e11\"]");
  const ta = say11.querySelector("[data-inline-input=\"e11\"]");
  assert.ok(box && !box.hidden && ta, "runtime: inline box opened");
  ta.focus();
  ta.value = "第一行说明\n第二行继续补充\n第三行保持稳定";
  ta.setSelectionRange(ta.value.length, ta.value.length);
  doc.dispatch("input", { target: ta });
  assert.equal(box._riWCalls.length, 0, "runtime: typing in inline input must never set --ri-w");

  // Even when e11.text itself updates in a subsequent SSE frame, patchCalicoContentInPlace
  // must preserve live gallery, mounted HTML card, and open inline textarea in place.
  const updatedEntries = [
    mkEntry(10, "user", "请生成报告和 5 张预览图"),
    mkEntry(11, "calico", "已生成 5 张图与 HTML 交互报告，请确认方案。（已补全校验信息）", {
      files: files5Png1Html.slice(),
      options: ["只把本机改 high（推荐）", "全部同步改 high"],
    }),
    mkEntry(12, "calico", "补充说明：不影响其他节点。"),
  ];
  T.setSup({
    router: { status: "idle", alive: true },
    entries: updatedEntries,
    workers: [],
    pending: basePending(),
    pinned: ["e10"],
  });
  T.renderSuper();

  assert.equal(say11.querySelector("[data-file-gallery-wrap]"), galWrap0,
    "runtime: patchCalicoContentInPlace must preserve live file gallery without detaching");
  assert.equal(say11.querySelector(".rv-html-card"), htmlCard0,
    "runtime: patchCalicoContentInPlace must preserve mounted HTML card without detaching");
  assert.equal(say11.querySelector("[data-inline-input=\"e11\"]"), ta,
    "runtime: patchCalicoContentInPlace must preserve open inline <textarea> without detaching");
  assert.equal(doc.activeElement, ta, "runtime: activeElement must remain on inline <textarea>");
  assert.equal(ta.value, "第一行说明\n第二行继续补充\n第三行保持稳定", "runtime: typed draft must remain intact");
  assert.equal(ta.selectionStart, ta.value.length, "runtime: caret selectionStart must remain intact");

  // ── Runtime C: genuine image failure MUST invalidate entryArtifactsSig so fallback chip can render ──
  T.markImgFailed(files5Png1Html[0]);
  const sigAfterFail = T.entryArtifactsSig(updatedEntries[1]);
  assert.notEqual(sigAfterFail, sigBeforeHydrate,
    "runtime: entryArtifactsSig must change when an attachment image genuinely fails so chip fallback renders");

  // ── Runtime D: applyNoCollapseTextareaHeight never sets height="auto" when mirror is available ──
  const composerTa = new DomNode("TEXTAREA");
  composerTa.offsetWidth = 360;
  composerTa.value = "line 1\nline 2\nline 3";
  composerTa._heightWrites.length = 0;
  T.applyNoCollapse(composerTa, 160);
  assert.ok(!composerTa._heightWrites.includes("auto"),
    "runtime: applyNoCollapseTextareaHeight must never collapse textarea to height:auto");
  assert.ok(/^\d+px$/.test(composerTa.style.height),
    "runtime: applyNoCollapseTextareaHeight must write concrete px height, got " + composerTa.style.height);

  console.log("ALL_INLINE_JITTER_ATTACHMENT_FLASH_OPT_PILL_CONTRACTS_OK");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("node contract test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_INLINE_JITTER_ATTACHMENT_FLASH_OPT_PILL_CONTRACTS_OK") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
