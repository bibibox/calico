package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestOptClickJitterReceiptOnceAndCapsuleJS is the regression contract for
// #t16416 (desktop option click replays the receipt entrance/check animations
// twice -> visible jitter) and #t16418 (long option labels render over-wide
// solid accent capsules). It boots the real web/app.js in a hand-rolled DOM VM
// with a working FakeEventSource and drives the real handleQuickOptionClick
// flow plus the SSE reconciliation patch pipeline.
func TestOptClickJitterReceiptOnceAndCapsuleJS(t *testing.T) {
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

// ─── Static contracts for the four minimal fixes ───
// A1: per-decision once-only receipt animation gate.
assert.ok(/const receiptAnimSeen = new Set\(\)/.test(appSrc), "A1: receiptAnimSeen set must exist");
assert.ok(/function markReceiptAnimSeen\(k\)/.test(appSrc), "A1: markReceiptAnimSeen helper must exist");
assert.ok(/settleRequested && !receiptAnimSeen\.has\(e\.id\)/.test(appSrc), "A1: data-just-settled must be gated by receiptAnimSeen");
assert.ok(/if \(justSettled\) markReceiptAnimSeen\(e\.id\)/.test(appSrc), "A1: the first emitted receipt must mark the key seen");
assert.ok(/receiptAnimSeen\.delete\(id\)/.test(appSrc), "A1: rollback/catch paths must clear the seen mark so a retry can animate");
// A2: receipt -> receipt in-place node reuse.
assert.ok(/function patchReplyReceiptInPlace\(oldR, newR\)/.test(appSrc), "A2: patchReplyReceiptInPlace helper must exist");
assert.ok(/oldOpts\?\.classList\?\.contains\?\.\("reply-receipt"\) && newOpts\?\.classList\?\.contains\?\.\("reply-receipt"\)/.test(appSrc), "A2: patchDecisionWrapInPlace must dispatch receipt pairs before the data-decision guard");
// A3: the post-POST manual classList strip is gone from every decision path;
// is-sending is driven by renderSuper / the receipt patch.
const manualStripCount = appSrc.split('el.classList.remove("is-sending")').length - 1;
assert.equal(manualStripCount, 0, "A3: no manual receipt is-sending classList.remove may remain, got " + manualStripCount);
// Paw anti-blink + tightened tap/receipt fade + static 28px pill geometry preservation:
assert.ok(!cssSrc.includes(".reply-receipt.is-sending { opacity: .72; }"), "receipt capsule must not dim whole pill during .is-sending");
assert.ok(!cssSrc.includes(".inplace-receipt.is-sending { opacity: .72; }"), "in-place receipt capsule must not dim whole pill during .is-sending");
assert.ok(cssSrc.includes('.reply-receipt[data-just-settled="1"]:is(.is-queued, [data-paw-breathed="1"]):not(.is-processing):not(.is-sending) .rr-ico {\n    animation: none;\n  }'),
  "already-breathed or queued settled receipt must suppress cm-paw-settle blink-out");
const pawSettleKf = cssSrc.match(/@keyframes cm-paw-settle\s*\{[\s\S]*?\n\}/)?.[0] || "";
assert.ok(pawSettleKf.includes("opacity: .35") && !pawSettleKf.includes("opacity: 0"), "cm-paw-settle must start from .35 opacity to avoid cold-start black-out");
const optTapKf = cssSrc.match(/@keyframes cm-opt-tap\s*\{[\s\S]*?\n\}/)?.[0] || "";
assert.ok(optTapKf.includes("opacity: 1; transform: scale(.98);") && optTapKf.includes("opacity: 0; transform: scale(.98);") && !optTapKf.includes(".965"),
  "cm-opt-tap must fade smoothly without secondary scale(.965) rebound");
const receiptInKf = cssSrc.match(/@keyframes cm-receipt-in\s*\{[\s\S]*?\n\}/)?.[0] || "";
assert.ok(receiptInKf.includes("opacity: 0") && receiptInKf.includes("opacity: 1") && !receiptInKf.includes("transform"),
  "cm-receipt-in must use pure opacity fade without vertical lift/scale bounce");
const receiptSummaryBlock = cssSrc.match(/\n\.reply-receipt\s*>\s*summary\s*\{[\s\S]*?\}/)?.[0] || "";
assert.ok(receiptSummaryBlock.includes("min-block-size: 24px;") && receiptSummaryBlock.includes("background: transparent;") && !receiptSummaryBlock.includes("999px"),
  "static .reply-receipt > summary must stay unified 24px frameless transparent row");
// B2: the option row wraps whole capsules (flex-wrap) with center alignment;
// long option labels wrap naturally inside .reply-opt / .reply-opt-txt (never
// truncated with ellipsis on narrow phones) with 18px soft pill radius and
// readable 1.35 line-height while staying capped at 100% of the row.
assert.ok(appSrc.includes('class="reply-opt-txt"'), "B2: option template must wrap the label in .reply-opt-txt");
const optRowBlock = cssSrc.match(/\.reply-opts\s*\{[^}]*\}/)[0];
assert.ok(/display:\s*flex/.test(optRowBlock) && /flex-wrap:\s*wrap/.test(optRowBlock) && /align-items:\s*center/.test(optRowBlock),
  "B2: .reply-opts must be a flex-wrap row with align-items:center");
const optBaseBlock = cssSrc.match(/^\.reply-opt(?=[\s,{])[^{}]*\{[^}]*\}/m)[0]; // other buttons may share it
assert.ok(/white-space:\s*normal/.test(optBaseBlock) && /overflow-wrap:\s*anywhere/.test(optBaseBlock)
  && /text-align:\s*left/.test(optBaseBlock) && /line-height:\s*1\.35/.test(optBaseBlock) && /border-radius:\s*18px/.test(optBaseBlock),
  "B2: base .reply-opt must wrap naturally with 1.35 line-height, left alignment, and 18px radius");
assert.ok(!/text-overflow:\s*ellipsis/.test(optBaseBlock), "B2: base .reply-opt must not truncate option copy with ellipsis");
assert.ok(/max-inline-size:\s*100%/.test(optBaseBlock) && /min-width:\s*0/.test(optBaseBlock),
  "B2: base .reply-opt must cap at 100% of the row and allow flex shrink (min-width:0)");
assert.ok(!/max-inline-size:\s*min\(100%,\s*240px\)/.test(optBaseBlock), "B2: the old 240px internal-wrap cap must be gone");
const optTxtBlock = cssSrc.match(/\.reply-opt-txt\s*\{[^}]*\}/)[0];
assert.ok(/white-space:\s*normal/.test(optTxtBlock) && /overflow-wrap:\s*anywhere/.test(optTxtBlock) && !/text-overflow:\s*ellipsis/.test(optTxtBlock),
  "B2: .reply-opt-txt label span must wrap naturally without ellipsis truncation");
const optMobileBlock = cssSrc.match(/@media \(max-width:\s*760px\)\s*\{[\s\S]*?\.reply-opt\s*\{[\s\S]*?\}\s*\}/)[0];
assert.ok(/white-space:\s*normal/.test(optMobileBlock) && /overflow-wrap:\s*anywhere/.test(optMobileBlock)
  && /text-align:\s*left/.test(optMobileBlock) && /line-height:\s*1\.35/.test(optMobileBlock) && /border-radius:\s*18px/.test(optMobileBlock),
  "B2: mobile .reply-opt must wrap naturally with 18px radius and 1.35 line-height");

// ─── Minimal DOM + selector VM harness (same convention as the other UI tests) ───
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
    this.offsetWidth = 1000;
    this.offsetHeight = 680;
    this.offsetParent = {};
    this._rect = null;
    this._styleProps = new Map();
    this._focusCount = 0;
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
  get value() {
    if (this.tagName === "TEXTAREA" && this._value === "" && this.childNodes.length) return this.textContent;
    return this._value;
  }
  set value(v) { this._value = String(v ?? ""); }
  get scrollTop() { return this._scrollTop; }
  set scrollTop(v) { this._scrollTop = v; }
  get scrollHeight() { return this._scrollHeight; }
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
  focus() { this._focusCount++; doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = bodyEl; }
  setSelectionRange() {}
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
const bySel = new Map();

// Realistic #app > #v-calico > .viewer.chatbg > #super-thread structure.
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

const tdDrawer = getEl("#thread-drawer");
const tdBody = getEl("#td-body");
const tdList = getEl("#td-list");
tdBody.appendChild(tdList);
tdDrawer.appendChild(tdBody);
appEl.appendChild(tdDrawer);

for (const id of [
  "login", "login-error", "login-tip", "conn", "herdr-status",
  "nav-calico", "nav-auto", "nav-devices", "nav-prefs", "nav-queue", "nav-unread",
  "super-working", "crew", "router-kind", "router-status", "router-queue", "router-ctx", "router-model",
  "super-jump", "super-jump-badge", "pending-wrap", "pending-bar", "pending-list",
  "super-composer", "super-input", "re-draft", "t-machine", "t-kind", "t-model", "t-effort",
  "calico-threads-list", "notes-pane", "file-view", "worker-drawer",
  "td-composer", "td-input", "td-send", "td-scrim", "td-title", "td-meta", "td-workers", "td-target", "td-locate-root", "td-close", "td-widen",
  "wd-composer", "wd-input", "wd-send", "wd-thread", "wd-log",
  "composer", "input", "x-composer", "x-input",
  "v-auto", "v-devices", "v-prefs", "v-ext", "v-file", "detail", "viewer", "screen", "log", "thread",
  "jump", "gone", "live", "super-search", "super-search-btn", "super-search-card", "super-search-input",
  "super-search-clear", "super-search-close", "super-search-meta", "super-search-panel",
  "super-search-head", "super-search-list", "super-search-hint", "lightbox", "toasts", "sheet",
]) getEl("#" + id);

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
const reDraft = getEl("#re-draft");
reDraft.hidden = true;
const reWho = new DomNode("SPAN"); reWho.className = "re-who";
const reT = new DomNode("SPAN"); reT.className = "re-t";
reDraft.append(reWho, reT, new DomNode("BUTTON"));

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

let liveES = null;
class FakeEventSource {
  constructor() { this.readyState = 1; this.ls = {}; liveES = this; }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  emit(t, data) { for (const fn of (this.ls[t] || [])) fn({ data: JSON.stringify(data) }); }
  close() { this.readyState = 2; }
}

class FakeResizeObserver { constructor(cb) { this.cb = cb; } observe() {} disconnect() {} }

let rafQueue = [];
let rafSeq = 1;
const flushRAF = () => {
  const q = rafQueue.splice(0);
  for (const item of q) if (!item.canceled) item.fn(Date.now());
};

let mockWidth = 1440;
let mockReducedMotion = false;
let failSay = false;
let sayBodies = [];
const ctx = vm.createContext({
  console, setTimeout, clearTimeout,
  setInterval: () => 0, clearInterval: () => {},
  performance: { now: () => Date.now() },
  Date, Math, JSON, Map, Set, WeakMap, Promise, RegExp, Array, Object, Number, String, Boolean, Error,
  URLSearchParams, Uint8Array, TextEncoder, atob, AbortController,
  Event: class Event { constructor(t, opts = {}) { this.type = t; this.cancelable = !!opts.cancelable; } },
  Blob: class { constructor(parts, opts) { this.parts = parts; this.type = opts?.type; } },
  URL: { createObjectURL: () => "blob:x", revokeObjectURL: () => {} },
  CSS: { escape: (s) => String(s), supports: () => false },
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  EventSource: FakeEventSource,
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: FakeResizeObserver,
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  crypto: { randomUUID: () => "uuid-jitter-" + (sayBodies.length + 1) },
  navigator: { platform: "MacIntel", userAgent: "Chrome", clipboard: null },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  location: { href: "http://127.0.0.1:18788/?t=tmp", origin: "http://127.0.0.1:18788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
  history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
  get innerWidth() { return mockWidth; },
  get innerHeight() { return 900; },
  visualViewport: { width: 1440, height: 900, offsetTop: 0, addEventListener: () => {} },
  document: doc,
  matchMedia: (q) => ({
    get matches() {
      if (/prefers-reduced-motion:\s*reduce/.test(q)) return mockReducedMotion;
      if (/max-width:\s*760px/.test(q)) return mockWidth <= 760;
      if (/min-width:\s*1181px/.test(q)) return mockWidth >= 1181;
      return false;
    },
    addEventListener() {},
  }),
  addEventListener: (t, fn) => { (winListeners.get(t) || winListeners.set(t, []).get(t)).push(fn); },
  removeEventListener: () => {},
  dispatchEvent: (ev) => { for (const fn of (winListeners.get(ev.type) || [])) fn(ev); },
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const item of rafQueue) if (item.id === id) item.canceled = true; },
  fetch: async (url, init = {}) => {
    const u = String(url);
    if (u.startsWith("/api/super/say")) {
      sayBodies.push(init.body ? JSON.parse(init.body) : null);
      if (failSay) throw new Error("simulated isolated-hub network failure");
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entry: "e9001" }) };
    }
    if (u.startsWith("/api/super")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [] }) };
    if (u.startsWith("/api/state")) return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, agents: [], shells: [], machines: [] }) };
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, hubs: [], sessions: [], files: [] }) };
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__J = {",
  "    setSup: (s) => { sup = normSup(s); },",
  "    renderSuper: (o) => renderSuper(o),",
  "    setView: (v) => { view = v; },",
  "    clickOption: (btn) => handleQuickOptionClick({ target: btn, preventDefault() {} }),",
  "    receiptSeenHas: (id) => receiptAnimSeen.has(id),",
  "    receiptSeenSize: () => receiptAnimSeen.size,",
  "    receiptMarkup: (e, i, all) => replyOptsMarkup(e, i, all),",
  "    patchReceipt: (a, b) => patchReplyReceiptInPlace(a, b),",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "boot marker present");
vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const mkEntry = (n, role, text, extra = {}) => ({
  id: "e" + n,
  role,
  thread: "chat:main",
  text,
  at: new Date(Date.UTC(2026, 10, 30, 8, n % 60, 0)).toISOString(),
  ...extra,
});

const LONG_OPT = "这是一个特别长的候选选项标签，用来验证胶囊宽度上限与均衡换行效果是否按预期生效";

(async () => {
  await wait(30);
  flushRAF();
  const J = ctx.__J;
  J.setView("calico");
  bodyEl.classList.add("show-main");
  // Desktop geometry with the thread scrolled to the bottom (the acceptance click path).
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;

  const decShort = mkEntry(201, "calico", "这一步用哪种方式推进？", { options: ["方案甲：直接合入", "方案乙：先补回归测试"] });
  const decLong = mkEntry(202, "calico", "长标签选项的宽度与换行检查。", { options: [LONG_OPT, "短选项"] });
  const entries0 = [mkEntry(200, "user", "请处理这两个决策"), decShort, decLong];
  J.setSup({
    router: { status: "idle", alive: true },
    entries: entries0,
    workers: [],
    pending: [
      { id: "e201", summary: "推进方式", options: decShort.options },
      { id: "e202", summary: "长标签", options: decLong.options },
    ],
    pinned: [],
  });
  J.renderSuper({ force: true });
  flushRAF();

  // ─── 1. Pending cards render with raw data-opt passthrough (B2 contract) ───
  const card201 = superThread.querySelector('.decision-wrap[data-decision="e201"]');
  assert.ok(card201, "e201 pending decision card rendered");
  const optBtn = superThread.querySelector('.reply-opts[data-entry="e201"] .reply-opt[data-opt="方案甲：直接合入"]');
  assert.ok(optBtn, "e201 first option button rendered with raw data-opt");
  assert.equal(optBtn.dataset.opt, "方案甲：直接合入", "data-opt raw value must pass through unchanged");
  const longBtn = superThread.querySelector('.reply-opts[data-entry="e202"] .reply-opt');
  assert.ok(longBtn, "e202 long-label option rendered");
  assert.equal(longBtn.dataset.opt, LONG_OPT, "long option data-opt must keep the full raw label");
  assert.ok(longBtn.textContent.indexOf(LONG_OPT) >= 0, "long option label text rendered");

  // ─── 2. Real click: tap choreography + first receipt carries the settle hook ───
  const optGrp = optBtn.closest(".reply-opts");
  const clickP = J.clickOption(optBtn);
  assert.equal(optBtn.classList.contains("is-chosen"), true, "cm-opt-tap: is-chosen added synchronously");
  assert.equal(optGrp.classList.contains("is-settling"), true, "cm-opt-tap: group is-settling added synchronously");
  await clickP; // drains the real 110ms tap delay + sendSuper render + POST mock
  const r1 = superThread.querySelector('.reply-receipt[data-entry="e201"]');
  assert.ok(r1, "optimistic receipt R1 rendered after click");
  assert.equal(r1.getAttribute("data-just-settled"), "1", "A1: the FIRST receipt must carry data-just-settled=1");
  assert.equal(J.receiptSeenHas("e201"), true, "A1: e201 must be recorded in receiptAnimSeen");
  assert.equal(r1.classList.contains("is-sending"), true, "A3: first receipt keeps state-driven is-sending (no manual DOM strip)");
  const r1Path = r1.querySelector(".rr-ico path");
  assert.ok(r1Path, "receipt paw SVG path exists on R1");
  assert.equal(sayBodies.length, 1, "exactly one pick POST sent");
  assert.equal(sayBodies[0].pick, true, "pick POST carries pick=true");
  assert.equal(sayBodies[0].text, "方案甲：直接合入", "pick POST text is the raw option value");

  // ─── 3. A1 markup contract: every later generation within the settle window omits the hook ───
  const remarkup = J.receiptMarkup(decShort, 1, [decShort]);
  assert.ok(remarkup.indexOf('data-just-settled="1"') < 0, "A1: reconciled markup must omit data-just-settled once seen");
  const remarkup2 = J.receiptMarkup(decShort, 1, [decShort]);
  assert.ok(remarkup2.indexOf('data-just-settled="1"') < 0, "A1: repeated reconciled markup still omits the hook");

  // ─── 4. Explicit reconciliation render (state flip sending=false): A2 reuses R1 in place ───
  J.renderSuper();
  flushRAF();
  const r1AfterLocal = superThread.querySelector('.reply-receipt[data-entry="e201"]');
  assert.equal(r1AfterLocal, r1, "A2: local state reconciliation must reuse the SAME receipt <details> node");
  assert.equal(r1AfterLocal.querySelector(".rr-ico path"), r1Path, "A2: the SVG paw path node is preserved (settle animation must not restart)");
  assert.equal(r1AfterLocal.getAttribute("data-just-settled"), "1", "A2: the existing settle hook is preserved on the reused node");
  assert.equal(r1AfterLocal.getAttribute("data-paw-breathed"), "1", "paw anti-blink: stripping is-sending during settle marks data-paw-breathed=1");
  assert.equal(r1AfterLocal.classList.contains("is-sending"), false, "A2+A3: is-sending synced off the reused node from state");
  assert.equal(r1AfterLocal.querySelector(".rr-val").textContent, "方案甲：直接合入", "receipt value stays the picked option");
  const pickedOrig = r1AfterLocal.querySelector(".rr-orig-opt.is-picked");
  assert.ok(pickedOrig, "original option list marks the hit option");
  assert.equal(pickedOrig.textContent.replace(/^✓\s*/, "").trim(), "方案甲：直接合入", "hit original option text matches");

  // ─── 5. Real SSE snapshot with the server pick: same node across the wire reconciliation ───
  const timeBeforeSSE = r1.querySelector(".rr-time") ? r1.querySelector(".rr-time").textContent : "";
  const entriesSSE = [
    mkEntry(200, "user", "请处理这两个决策"),
    Object.assign({}, decShort, { pick: { state: "picked", text: "方案甲：直接合入", at: "2020-01-02T03:04:05.000Z" } }),
    decLong,
  ];
  liveES.emit("super", {
    router: { status: "idle", alive: true },
    entries: entriesSSE,
    workers: [],
    pending: [{ id: "e202", summary: "长标签", options: decLong.options }],
    pinned: [],
  });
  flushRAF();
  const r1AfterSSE = superThread.querySelector('.reply-receipt[data-entry="e201"]');
  assert.equal(r1AfterSSE, r1, "A2: SSE reconciliation must keep the EXACT SAME .reply-receipt node (no replaceChild)");
  assert.equal(r1AfterSSE.querySelector(".rr-ico path"), r1Path, "A2: paw path survives the SSE reconciliation");
  assert.equal(r1AfterSSE.getAttribute("data-just-settled"), "1", "A1/A2: hook attribute is not re-emitted nor stripped mid-animation");
  assert.equal(r1AfterSSE.classList.contains("is-sending"), false, "server pick receipt is not sending");
  const timeAfterSSE = r1AfterSSE.querySelector(".rr-time") ? r1AfterSSE.querySelector(".rr-time").textContent : "";
  assert.notEqual(timeAfterSSE, timeBeforeSSE, "A2: .rr-time text span is synced in place from the server pick at");
  assert.ok(superThread.querySelector('.decision-wrap[data-decision="e202"]'), "e202 long-option card remains pending and rendered");

  // ─── 6. The 440ms settle timer removes the hook from the reused node (animations already finished) ───
  await wait(470);
  assert.equal(r1.getAttribute("data-just-settled"), null, "settle timer removes data-just-settled from the reused receipt");
  assert.equal(r1.getAttribute("data-paw-breathed"), null, "settle timer also cleans up data-paw-breathed from the reused receipt");
  assert.equal(superThread.querySelector('.reply-receipt[data-entry="e201"]'), r1, "receipt node stays connected after the timer");

  // ─── 7. A2 helper guard branches (direct unit contract) ───
  const mkReceipt = (entry, pickedText, extraCls) => {
    const d = new DomNode("DETAILS");
    d.className = "reply-receipt" + (extraCls ? " " + extraCls : "");
    d.setAttribute("data-entry", entry);
    d.innerHTML = '<summary><span class="rr-lbl">已选：</span><span class="rr-val">' + pickedText + '</span><span class="rr-time">· 10:20</span></summary><div class="rr-body"><div class="rr-orig-list"><span class="rr-orig-opt">其他候选</span><span class="rr-orig-opt is-picked">✓ ' + pickedText + '</span></div></div>';
    return d;
  };
  const ha = mkReceipt("e301", "选项A", "is-sending");
  const hb = mkReceipt("e301", "选项A");
  const patchRes = J.patchReceipt(ha, hb);
  assert.ok(patchRes && patchRes.layoutChanged === false, "A2: matching picked receipt patches in place with layoutChanged=false, got " + JSON.stringify(patchRes));
  assert.equal(ha.classList.contains("is-sending"), false, "A2 helper syncs is-sending class");
  assert.equal(ha.querySelector(".rr-time").textContent, "· 10:20", "A2 helper syncs time span");
  assert.equal(J.patchReceipt(ha, mkReceipt("e302", "选项A")), null, "A2: different data-entry falls back to replace");
  assert.equal(J.patchReceipt(ha, mkReceipt("e301", "选项B")), null, "A2: changed picked value falls back to replace");
  const customR = new DomNode("DETAILS");
  customR.className = "reply-receipt is-replied";
  customR.setAttribute("data-entry", "e303");
  customR.innerHTML = "<summary><span class=\"rr-val\"></span></summary>";
  assert.equal(J.patchReceipt(customR, customR), null, "A2: custom reply receipt without is-picked falls back to replace");
  const pendingWrap = new DomNode("DIV");
  pendingWrap.className = "decision-wrap";
  pendingWrap.setAttribute("data-decision", "e304");
  assert.equal(J.patchReceipt(pendingWrap, hb), null, "A2: non-receipt old node is not handled by the receipt helper");

  // ─── 8. Failed pick rolls back the seen mark so a retry can play the animation once ───
  failSay = true;
  const longBtnAgain = superThread.querySelector('.reply-opts[data-entry="e202"] .reply-opt');
  assert.ok(longBtnAgain, "e202 long option still clickable before failed pick");
  const failP = J.clickOption(longBtnAgain);
  await failP; // handler catches internally and restores the pending card
  assert.equal(J.receiptSeenHas("e202"), false, "A1 hygiene: failed pick clears receiptAnimSeen so retry re-arms the animation");
  assert.ok(superThread.querySelector('.decision-wrap[data-decision="e202"]'), "rollback restores the e202 pending option card");
  assert.equal(superThread.querySelector('.reply-receipt[data-entry="e202"]'), null, "rollback removes the optimistic e202 receipt");
  failSay = false;
  // Retry succeeds: the first receipt of the retried pick emits the hook again.
  const longBtnRetry = superThread.querySelector('.reply-opts[data-entry="e202"] .reply-opt');
  const retryP = J.clickOption(longBtnRetry);
  await retryP;
  const r2 = superThread.querySelector('.reply-receipt[data-entry="e202"]');
  assert.ok(r2, "retried e202 pick renders a receipt");
  assert.equal(r2.getAttribute("data-just-settled"), "1", "A1: after rollback the retried pick may emit the settle hook once again");
  assert.equal(J.receiptSeenHas("e202"), true, "A1: retried e202 is marked seen");

  console.log("OK: opt click jitter receipt-once, in-place reuse, A3 state drive, #t17116 nowrap capsule contract passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("opt click jitter JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: opt click jitter receipt-once") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
