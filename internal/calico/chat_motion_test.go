package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestChatMotionContractsAndRuntimeJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const root = process.argv[1];
const htmlSrc = fs.readFileSync(path.join(root, "web", "index.html"), "utf8");
const cssSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppCSS(root);
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppJS(root);

// ─── 1. Static CSS & JS Motion Contracts ───
// 1a) Feel A Ink Feather: pure GPU compositor (opacity + mask-position, 0 displacement, 0 filter:blur),
//     calm 680-750ms short beat, 560-600ms multi-block/list ink sweep capped <=1560ms,
//     inner-box list markers (list-style: none + ::before inside <li>), --opt/--check <=240ms delay cap,
//     literal @supports sibling-index().
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(!src.includes("cm-mist-in"), name + ": legacy blur-based cm-mist-in must be absent");
  assert.ok(!src.includes("@keyframes cm-fluid-in") && !src.includes("@keyframes cm-crisp-in"), name + ": legacy 180-220ms translate snap keyframes must be replaced by Ink Feather");
  assert.ok(!/@keyframes\s+cm-[a-z-]+\s*\{[^}]*filter\s*:\s*blur/i.test(src), name + ": cm-* keyframes must never use filter: blur() off-screen overhead");
  assert.ok(src.includes("--ease-ink: cubic-bezier(.24, .86, .34, 1);"), name + ": --ease-ink token must be defined");
  const inkBlockKf = src.match(/@keyframes cm-ink-block\s*\{[\s\S]*?\n\}/)?.[0] || "";
  const inkLineKf = src.match(/@keyframes cm-ink-line\s*\{[\s\S]*?\n\}/)?.[0] || "";
  assert.ok(inkBlockKf.includes("mask-position: 100% 100%") && inkBlockKf.includes("mask-position: 0% 0%") && !inkBlockKf.includes("transform"), name + ": cm-ink-block must use 0-displacement feathered mask sweep");
  assert.ok(inkLineKf.includes("mask-position: 100% 100%") && inkLineKf.includes("mask-position: 0% 0%") && !inkLineKf.includes("transform"), name + ": cm-ink-line must use 0-displacement feathered mask sweep");
  assert.ok(src.includes("animation: cm-ink-block var(--cm-dur, 720ms) var(--ease-ink) both;"), name + ": short replies must use calm 680-750ms Ink Feather sweep");
  assert.ok(src.includes("animation: cm-ink-block var(--cm-dur, 600ms) var(--ease-ink) both;"), name + ": multi-block paragraphs must use calm 600ms Ink Feather sweep");
  assert.ok(src.includes("animation: cm-ink-line var(--cm-dur, 560ms) var(--ease-ink) both;"), name + ": list items must use 560ms horizontal-slant Ink Feather sweep");
  assert.ok(src.includes('#v-calico .say[data-enter="calico"] .msg.assistant > [data-cm-list="1"] > li'), name + ": Ink Feather must stagger ul/ol > li items");
  assert.ok(src.includes('> [data-cm-list="1"] > li:nth-child(n + 9)'), name + ": Ink Feather must cap list stagger after first 8 li items");
  assert.ok(src.includes("@supports (animation-delay: calc(sibling-index() * 0.1s))"), name + ": sibling-index() must be gated with a literal time unit in @supports");
  assert.ok(!/@supports\s*\([^)]*sibling-index\(\)[^)]*var\(/.test(src), name + ": @supports must never use var() with sibling-index()");
  assert.ok(src.includes(".md-table") && src.includes(".md-metrics") && src.includes(".md-steps") && src.includes(".md-callout") && src.includes(".decision-wrap") && src.includes("animation-name: cm-fade-in;"), name + ": rich media and interactive blocks must use 0-displacement pure fade-in without mask-image");
  assert.ok(src.includes("animation-delay: min(var(--cm-delay, 180ms), 240ms);"), name + ": --opt / --check interactive area delay must be hard-capped <=240ms");
  assert.ok(src.includes('#v-calico .say[data-enter="calico-short"]'), name + ": short replies must use calico-short single-beat Ink Feather");
  // Inner-box list markers (bullet + ordered counter inside <li> content box so mask-image sweeps marker alongside first char)
  assert.ok(src.includes(".msg.assistant ul:not([class]),\n.msg.assistant ol:not([class]) {\n  list-style: none;\n  padding-left: 0;\n}"), name + ": plain assistant lists must move markers inside <li> via list-style: none");
  assert.ok(src.includes(".msg.assistant ul:not([class]) > li::before") && src.includes(".msg.assistant ul:not([class]) ul:not([class]) > li::before"), name + ": unordered and nested lists must render inner ::before bullets inside <li>");
  assert.ok(src.includes("counter-reset: cm-ol var(--ol-start, 0);") && src.includes(".msg.assistant ol:not([class]) > li::before") && src.includes('content: counter(cm-ol) ".";'), name + ": ordered lists must render inner ::before counters compatible with start attribute and nesting");
  // Waiting row (.working-row.say): 0-displacement Ink Feather entrance on .wk-wrap, pure-opacity phrase swap decoupled from .wk-t shimmer
  const wkInKf = src.match(/@keyframes cm-wk-in\s*\{[\s\S]*?\n\}/)?.[0] || "";
  const wkSwapKf = src.match(/@keyframes cm-wk-swap\s*\{[\s\S]*?\n\}/)?.[0] || "";
  assert.ok(wkInKf.includes("mask-position") && !wkInKf.includes("transform"), name + ": cm-wk-in must use 0-displacement feathered reveal");
  assert.ok(wkSwapKf.includes("opacity: 0") && wkSwapKf.includes("opacity: 1") && !wkSwapKf.includes("transform") && !wkSwapKf.includes("mask-position"), name + ": cm-wk-swap must use pure 0-displacement opacity fade");
  assert.ok(src.includes(".working-row.say[data-entering=\"1\"] > .wk-wrap {\n    animation: cm-wk-in 500ms var(--ease-ink) both;\n  }"), name + ": waiting row entrance must use 500ms Ink Feather on .wk-wrap");
  assert.ok(src.includes('.working-row.say[data-entering="1"][data-enter-delay="pick"] > .avatar') && src.includes('animation-delay: 140ms;') && src.includes('animation-fill-mode: both;'), name + ": pick delayed working row must stagger visually via 140ms CSS animation-delay + fill-mode both");
  const wkPickKf = src.match(/@keyframes cm-wk-in-pick\s*\{[\s\S]*?\n\}/)?.[0] || "";
  assert.ok(wkPickKf.includes("opacity: 0") && wkPickKf.includes("mask-position") && !wkPickKf.includes("transform"), name + ": cm-wk-in-pick must start at opacity: 0 with 0-displacement mask sweep");
  assert.ok(src.includes(".working-row.say.working .wk-wrap.is-swap {\n    animation: cm-wk-swap 240ms ease-out both;\n  }") && src.includes(".working-row.say.working .wk-wrap.is-swap-out { opacity: 0; }"), name + ": waiting row phrase swap must use pure-opacity crossfade on .wk-wrap");
}
assert.ok(appSrc.includes("function captureOptCollapseFlip(") && appSrc.includes("function playOptCollapseFlips("), "web/app.js must implement mid-stream option-collapse GPU FLIP helpers");
assert.ok(appSrc.includes("function captureWorkingEnterFlip(") && appSrc.includes("function playWorkingEnterFlip("), "web/app.js must implement general #super-working enter GPU FLIP helpers");
assert.ok(appSrc.includes("function captureWorkingExitFlip(") && appSrc.includes("function playWorkingExitFlip(") && appSrc.includes("function isSuperRowFlipActive("), "web/app.js must implement symmetric #super-working exit GPU FLIP helpers and ResizeObserver flip guard");

// 1b) Strict GPU compositor guardrails (no box-shadow flash animation, no height/max-height motion, no content-visibility: auto on #super-thread rows)
assert.ok(!cssSrc.includes("@keyframes flash-calico"), "legacy box-shadow flash-calico keyframe must be replaced");
assert.ok(cssSrc.includes("@keyframes cm-flash-breath") && cssSrc.includes("@keyframes cm-flash-reduced"), "quote jump highlight must use pure ::before opacity keyframes");
assert.ok(!/@keyframes\s+cm-[a-z-]+\s*\{[^}]*(?:height|max-height|margin|padding|box-shadow)\s*:/.test(cssSrc), "new cm-* keyframes must not animate layout or box-shadow properties");
assert.ok(!/#super-thread\s*>\s*\.(?:say|mine|event)[^{]*\{[^}]*content-visibility:\s*auto/.test(cssSrc), "must never apply content-visibility: auto to #super-thread direct rows");

// 1c) Thinking shimmer + background/idle pause + reduced-motion fallback
assert.ok(/@media \(prefers-reduced-motion: no-preference\) \{[^@]*\.working-row\.say\.working \.wk-t::after \{[^}]*animation: cm-wk-shimmer 2400ms linear infinite;/.test(cssSrc), "thinking shimmer must be a composited sheen, off with reduced motion");
for (const [, name, body] of cssSrc.matchAll(/@keyframes ([\w-]+)\s*\{((?:[^{}]*\{[^{}]*\})*)/g)) {
  if (new RegExp("animation:[^;]*\\b" + name + "\\b[^;]*infinite").test(cssSrc)) assert.ok(!/background-position/.test(body), name + ": an endless animation of background-position repaints the page at 60 Hz");
}
assert.ok(cssSrc.includes("html.is-bg .working-row .wk-t::after") && cssSrc.includes("html.is-idle .working-row .wk-t::after"), "shimmer must remain paused in background/idle tabs");

// 1d) #super-jump bidirectional entry/exit with separate transition-behavior: allow-discrete + @starting-style + [data-closing]
const jumpCssBlock = cssSrc.match(/\.super-jump\s*\{[\s\S]*?\}/)?.[0] || "";
assert.ok(jumpCssBlock.includes("transition-behavior: allow-discrete;"), "#super-jump must declare separate transition-behavior: allow-discrete");
assert.ok(!/transition:\s*[^;]*allow-discrete/.test(jumpCssBlock), "#super-jump must not put allow-discrete inside transition shorthand");
assert.ok(cssSrc.includes("@starting-style") && cssSrc.includes(".super-jump:where([hidden], [data-closing])"), "#super-jump must provide @starting-style and [data-closing] fallback");
assert.ok(cssSrc.includes("cm-badge-pop-a") && cssSrc.includes("cm-arrow-nod-a"), "#super-jump must include unread nudge bounce and arrow nod");

// 1e) Decision convergence, deprecated #crew removal, clap odometer roll, and reduced-motion hygiene
assert.ok(cssSrc.includes(".reply-opts.is-settling .reply-opt.is-chosen") && cssSrc.includes(".reply-receipt[data-just-settled=\"1\"]:not(.is-processing):not(.is-sending) .rr-ico") && cssSrc.includes("cm-paw-settle"), "decision convergence and receipt paw settle styles must exist");
assert.ok(!cssSrc.includes(".crew[data-live=\"1\"] .chip") && !cssSrc.includes(".crew .chip[data-closing]") && !cssSrc.includes("cm-chip-ping"), "deprecated #crew keyed enter/exit and ping styles must be removed");
assert.ok(cssSrc.includes("cm-num-in-a") && cssSrc.includes("cm-num-out-a") && cssSrc.includes("content: attr(data-prev);"), "clap and unread odometer roll styles must exist");
assert.ok(!/\*\s*\{[^}]*animation-duration:\s*0\.01ms\s*!important/.test(cssSrc), "must never use blunt global * { animation-duration: 0.01ms !important }");

// ─── 2. Runtime Node VM Tests ───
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

let mockAnimFactory = () => [];
let mockReducedMotion = false;
let mockDocHidden = false;
let mockSupportsDisplay = false;
let mockSupportsSibling = false;
let mockScrollToCalls = [];
let mockRectOverride = null;
let mockLang = "zh";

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
    this.scrollTop = 0;
    this.scrollHeight = 4000;
    this.scrollLeft = 0;
    this.clientWidth = 900;
    this.clientHeight = 700;
    this.offsetWidth = 900;
    this.offsetHeight = 700;
    this.offsetParent = {};
    this.isConnected = true;
    this._styleProps = new Map();
    const self = this;
    this.style = {
      cssText: "",
      display: "",
      transform: "",
      transition: "",
      willChange: "",
      overflow: "",
      overflowY: "",
      opacity: "",
      setProperty(k, v) { self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) {
        self._styleProps.delete(k);
        if (k === "transform") this.transform = "";
        if (k === "transition") this.transition = "";
        if (k === "will-change") this.willChange = "";
        if (k === "overflow") this.overflow = "";
        if (k === "overflow-y") this.overflowY = "";
      },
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
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.appendChild(ch);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  append(...nodes) {
    for (const n of nodes) if (n != null) this.appendChild(typeof n === "string" ? new TextNode(n) : n);
  }
  replaceChildren(...nodes) {
    for (const c of this.childNodes) c.parentNode = null;
    this.childNodes = [];
    this.append(...nodes);
  }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.insertBefore(ch, ref);
      return node;
    }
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
  addEventListener(type, fn, capture) {
    const key = capture ? type + ":cap" : type;
    if (!this._listeners.has(key)) this._listeners.set(key, []);
    this._listeners.get(key).push(fn);
  }
  removeEventListener(type, fn, capture) {
    const key = capture ? type + ":cap" : type;
    const ls = this._listeners.get(key);
    if (!ls) return;
    const i = ls.indexOf(fn);
    if (i >= 0) ls.splice(i, 1);
  }
  dispatch(type, ev = {}) {
    ev.type = type;
    ev.target = ev.target || this;
    ev.currentTarget = this;
    ev.preventDefault = ev.preventDefault || (() => { ev.defaultPrevented = true; });
    ev.stopPropagation = ev.stopPropagation || (() => {});
    for (const fn of [...(this._listeners.get(type + ":cap") || [])]) fn(ev);
    for (const fn of [...(this._listeners.get(type) || [])]) fn(ev);
    return ev;
  }
  getAnimations(opts) { return mockAnimFactory(this, opts); }
  focus() { doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = null; }
  scrollTo(opts) {
    mockScrollToCalls.push(opts);
    if (opts && typeof opts.top === "number") this.scrollTop = opts.top;
    return Promise.resolve();
  }
  getBoundingClientRect() {
    if (typeof mockRectOverride === "function") {
      const custom = mockRectOverride(this);
      if (custom) return custom;
    }
    if (this.dataset?.id === "e306" || this.id === "unread-sep" || (this.classList?.contains?.("say") && this.querySelector?.('.msg[data-id="e306"]'))) {
      return { top: 2000 - scroller.scrollTop, bottom: 2040 - scroller.scrollTop, left: 0, right: 800, width: 800, height: 40 };
    }
    return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 };
  }
  matches(sel) { return String(sel).split(",").some((p) => matchSimple(this, p.trim())); }
  closest(sel) {
    let cur = this;
    while (cur && cur.nodeType === 1) {
      if (cur.matches(sel)) return cur;
      cur = cur.parentElement;
    }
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
      for (let i = stack.length - 1; i > 0; i--) {
        if (stack[i].tagName === closeTag) { stack.length = i; break; }
      }
    } else if (m[2]) {
      const el = new DomNode(m[2]);
      const attrStr = m[3] || "";
      const are = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
      let am;
      while ((am = are.exec(attrStr))) {
        const val = am[2] ?? am[3] ?? am[4] ?? "";
        el.setAttribute(am[1], unescAttr(val));
      }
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
  if (tagM) {
    if (el.tagName !== tagM[1].toUpperCase()) return false;
    rest = rest.slice(tagM[0].length);
  }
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
    let matched = false;
    while (cur) {
      if (matchSimple(cur, toks[i])) { matched = true; cur = cur.parentElement; break; }
      cur = cur.parentElement;
    }
    if (!matched) return false;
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
      const n = new DomNode("DIV", id);
      byId.set(id, n);
      bodyEl.appendChild(n);
    }
    return byId.get(id);
  }
  if (!bySel.has(sel)) bySel.set(sel, new DomNode("DIV"));
  return bySel.get(sel);
};

const vCalico = getEl("#v-calico");
const scroller = new DomNode("DIV");
scroller.className = "viewer chatbg";
const superThread = new DomNode("DIV", "super-thread");
superThread.className = "thread";
byId.set("super-thread", superThread);
scroller.appendChild(superThread);
vCalico.appendChild(scroller);

for (const id of [
  "app", "login", "login-error", "login-tip", "conn", "herdr-status",
  "nav-calico", "nav-auto", "nav-devices", "nav-prefs", "nav-queue", "nav-unread",
  "super-working", "crew", "router-kind", "router-status", "router-queue", "router-ctx", "router-model",
  "super-jump", "super-jump-badge", "pending-wrap", "pending-bar", "pending-list",
  "super-composer", "super-input", "re-draft", "t-machine", "t-kind", "t-model", "t-effort",
  "calico-threads-btn", "calico-threads-pop", "calico-threads-list", "calico-threads-count",
  "td-drawer", "td-body", "td-list", "td-input", "td-workers", "td-title", "td-sub",
  "v-auto", "v-devices", "v-prefs", "v-ext", "v-file", "detail", "viewer", "screen", "log", "thread",
  "jump", "gone", "live", "super-search", "super-search-btn", "super-search-input",
  "super-search-clear", "super-search-close", "super-search-meta", "super-search-panel",
  "super-search-head", "super-search-list", "new-btn", "launch-form", "launch-go", "launch-error",
  "l-prompt", "l-model", "l-effort", "l-cwd", "l-name", "l-machine", "sheet", "toasts",
  "lightbox", "lb-stage", "lb-img", "lb-name", "lb-count", "lb-meta", "lb-status",
  "lb-zoom", "lb-zoom-pct", "lb-open", "lb-dl", "lb-prev", "lb-next", "lb-close",
  "calico-pending-bar", "settings-pending-bar", "auto-body", "devices-body", "prefs-body",
  "rv-scroller", "rv-dl", "rv-home", "x-thread",
]) {
  getEl("#" + id);
}
for (const formSel of ["#super-composer", "#composer", "#x-composer", "#td-composer"]) {
  const f = getEl(formSel);
  for (const [tag, cls] of [["TEXTAREA", ""], ["BUTTON", "send"], ["DIV", "files"], ["BUTTON", "attach"], ["INPUT", ""]]) {
    const ch = new DomNode(tag);
    if (cls) ch.className = cls;
    if (tag === "INPUT") ch.setAttribute("type", "file");
    f.appendChild(ch);
  }
}
getEl("#re-draft").appendChild(new DomNode("BUTTON"));
const jumpBtn = getEl("#super-jump");
const jumpBadge = getEl("#super-jump-badge");
jumpBtn.appendChild(new DomNode("SVG"));
jumpBtn.appendChild(jumpBadge);
jumpBtn.hidden = true;
jumpBadge.hidden = true;
getEl("#super-working").hidden = true;

const docListeners = new Map();
const doc = {
  body: bodyEl,
  documentElement: rootEl,
  get hidden() { return mockDocHidden; },
  activeElement: null,
  hasFocus: () => !mockDocHidden,
  createElement: (tag) => new DomNode(tag),
  createTextNode: (t) => new TextNode(t),
  createDocumentFragment: () => new DomNode("#fragment"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes(".")) return getEl(sel);
    const hit = bodyEl.querySelector(sel);
    if (hit) return hit;
    if (sel.includes("dialog[open]") || sel.includes(".msg[data-id") || sel.includes(".event[data-id")) return null;
    return getEl(sel);
  },
  querySelectorAll: (sel) => bodyEl.querySelectorAll(sel),
  addEventListener: (t, fn) => {
    if (!docListeners.has(t)) docListeners.set(t, []);
    docListeners.get(t).push(fn);
  },
  removeEventListener: () => {},
  dispatch: (t, ev = {}) => { for (const fn of (docListeners.get(t) || [])) fn(ev); },
};

let saySeq = 200;
let sayCalls = [];
const i18nSrc = fs.readFileSync(path.join(root, "web", "i18n.js"), "utf8");
const i18nWin = {
  navigator: { language: "zh-CN", languages: ["zh-CN"] },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  document: { documentElement: { lang: "zh-CN", dataset: {}, setAttribute() {}, getAttribute() { return null; } }, title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null },
  addEventListener() {}, dispatchEvent() {}, console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
};
i18nWin.window = i18nWin;
i18nWin.globalThis = i18nWin;
vm.runInNewContext(i18nSrc, i18nWin);

const computedStyleReads = [];
const timerQueue = [];
const ctx = vm.createContext({
  console,
  setTimeout: (fn, ms = 0, ...args) => {
    const rec = { fn: () => fn(...args), ms, cancelled: false, raw: 0 };
    rec.raw = setTimeout(() => {
      if (rec.cancelled) return;
      rec.cancelled = true;
      rec.fn();
    }, ms);
    timerQueue.push(rec);
    return rec;
  },
  clearTimeout: (id) => {
    if (id && typeof id === "object") {
      id.cancelled = true;
      clearTimeout(id.raw);
    } else {
      clearTimeout(id);
    }
  },
  setInterval: () => 0, clearInterval: () => {},
  CalicoI18n: {
    getLang: () => mockLang,
    locale: () => (mockLang === "en" ? "en-US" : "zh-CN"),
    onChange: () => {},
    t: (k, vars) => {
      const tbl = i18nWin.CalicoI18n.D[mockLang] || i18nWin.CalicoI18n.D.zh;
      let s = Object.prototype.hasOwnProperty.call(tbl, k) ? tbl[k] : "";
      if (s && vars) s = s.replace(/\{(\w+)\}/g, (_, p) => (vars[p] ?? ""));
      return s;
    },
  },
  performance: { now: () => Date.now() },
  Date, Math, JSON, Map, Set, WeakMap, Promise, RegExp, Array, Object, Number, String, Boolean, Error,
  URLSearchParams, Uint8Array, TextEncoder, atob, AbortController, Event,
  Blob: class { constructor(parts, opts) { this.parts = parts; this.type = opts?.type; } },
  URL: { createObjectURL: () => "blob:mock", revokeObjectURL: () => {} },
  CSS: {
    escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"),
    supports: (a, b) => {
      if (String(a).includes("sibling-index")) return mockSupportsSibling;
      if (a === "transition-behavior" && b === "allow-discrete") return true;
      return false;
    },
  },
  Element: DomNode,
  HTMLDialogElement: { prototype: {} },
  EventSource: class { addEventListener() {} close() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  getComputedStyle: (el) => {
    if (el) computedStyleReads.push(el);
    return {
      display: mockSupportsDisplay && el?.style?.cssText?.includes("allow-discrete") ? "block" : (el?.style?.display || "block"),
      transform: el?.style?.transform || "none",
      getPropertyValue: () => "",
    };
  },
  crypto: { randomUUID: () => "motion-uuid-" + (++saySeq) },
  navigator: { platform: "MacIntel", userAgent: "Chrome", clipboard: null },
  localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
  location: { href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", hash: "#/calico", search: "", pathname: "/", hostname: "127.0.0.1" },
  history: { state: { calicoIdx: 0 }, replaceState: () => {}, pushState: () => {}, back: () => {} },
  innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener: () => {} },
  document: doc,
  matchMedia: (q) => ({
    matches: q.includes("prefers-reduced-motion: reduce") ? mockReducedMotion : false,
    addEventListener: () => {},
  }),
  addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => {},
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame: () => {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    const body = init.body ? JSON.parse(init.body) : null;
    if (u === "/api/super/say") {
      sayCalls.push(body);
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, entry: "e" + (++saySeq) }) };
    }
    if (u === "/api/chat/read") return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true }) };
    if (u === "/api/super/react" || u === "/api/chat/clap") return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, entry_id: body?.entry_id, reactions: [{ kind: "clap", by: "you", count: 3 }], claps: 3 }) };
    if (u.startsWith("/api/super/earlier")) {
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entries: [{ id: "e0", role: "calico", text: "更早的历史消息", at: "2026-11-28T07:00:00Z" }], more: false }) };
    }
    return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [], agents: [], shells: [], machines: [], hubs: [] }) };
  },
});
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = [
  "  window.__M = {",
  "    setView: (v) => { view = v; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    renderSuper: (o) => renderSuper(o),",
  "    sendSuper: (...a) => sendSuper(...a),",
  "    loadOlder: (...a) => loadOlder(...a),",
  "    setCalicoParked: (p) => setCalicoParked(p),",
  "    updateSuperJump: () => updateSuperJump(),",
  "    handleClapClick: (id, btn) => handleClapClick(id, btn),",
  "    handleQuickOptionClick: (ev, o) => handleQuickOptionClick(ev, o),",
  "    setDrawerOpen: (rootId) => { activeThreadRoot = rootId || ''; $('#app').classList.toggle('has-thread', !!rootId); },",
  "    setReadCursor: (id) => { readCursorId = id; serverReadCursorId = id; },",
  "    getAnimatedKeysSize: () => superAnimatedKeys.size,",
  "    getStickBottom: () => calicoStickBottom,",
  "    live: (s) => { sup = normSup(s); reconcileSuperLocalSend(sup); if (view === 'calico') renderSuper(); },",
  "    freshChat: () => { clearSuperLocalSend(); superBusyShown = null; superLastCalicoId = ''; liveSuperSynced = true; },",
  "    cancelLocalSend: () => cancelSuperLocalSend(),",
  "    openOldWindow: (entries) => { anchorWin = { entries }; }, inOldWindow: () => !!anchorWin,",
  "    localSend: () => superLocalSend, busyShown: () => superBusyShown, fastSig: () => lastSuperFastSig,",
  "    workingFlipTargets: (wk, dy) => { const out = []; appendWorkingFlipTargets(out, wk, dy); return out; },",
  "    isRevealScrollActive: () => calicoRevealScrollActive,",
  "  };",
].join("\n");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
vm.runInContext(appSrc.replace(marker, hook + "\n})();"), ctx);

const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const mkEntry = (n, role, text, extra = {}) => ({
  id: "e" + n,
  role,
  text,
  at: new Date(Date.UTC(2026, 10, 28, 9, Math.floor(n / 60), n % 60)).toISOString(),
  ...extra,
});

(async () => {
  const M = ctx.__M;
  M.setView("calico");

  // 1) Initial hydration: ZERO enter animations on historical messages
  const baseEntries = [
    mkEntry(1, "user", "帮我看看今天构建情况"),
    mkEntry(2, "calico", "全部绿灯，耗时 12s。", { claps: 1 }),
  ];
  M.setReadCursor("e2");
  M.setSup({ router: { status: "idle", alive: true }, entries: baseEntries, workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [], pinned: [], earlier: true });
  M.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "initial hydration must perform 0 enter animations");
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "initial messages must not have data-enter");
  // Set scroller cleanly at bottom
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;

  // 2) Live bottom single short Calico reply (<=1 block & <=120 chars) -> data-enter="calico-short" with 680-750ms --cm-dur, cleaned immediately on animationend
  const e3 = mkEntry(3, "calico", "收到，已派人去查。");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...baseEntries, e3], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 1, "live single short Calico reply must animate once");
  const e3Row = superThread.querySelector('.msg[data-id="e3"]').closest(".say");
  assert.equal(e3Row.dataset.enter, "calico-short", "short single-block reply (<=120 chars) must use calico-short");
  const e3Block = e3Row.querySelector(".msg.assistant").firstElementChild;
  const e3Dur = parseInt(e3Block.style.getPropertyValue("--cm-dur") || "0", 10);
  assert.ok(e3Dur >= 680 && e3Dur <= 750, "short reply Ink Feather duration must be within 680-750ms, got " + e3Dur);
  e3Row.dispatch("animationend", { target: e3Block, animationName: "cm-ink-block" });
  assert.equal(e3Row.hasAttribute("data-enter"), false, "animationend must immediately strip data-enter to free compositor layer");
  assert.equal(e3Block.style.getPropertyValue("--cm-dur"), "", "animationend cleanup must remove inline --cm-dur");

  // 2b) Single-paragraph >120 chars reply must NOT downgrade to calico-short, uses calm 750ms Ink Feather, and tapping body fast-forwards immediately
  const e3Long = mkEntry(31, "calico", "这是一段明确超过一百二十个字符的较长单段总结文本，用来验证单段落但字数超过短回复阈值时走墨迹羽化流畅揭幕，同时验证用户在揭幕进行中轻触消息体即可一键快进收敛、立即剥离合成层遮罩标记而不会阻断任何交互点击行为，并且全程保持终态布局零回流零跳动与沉静耐看体验。");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...baseEntries, e3, e3Long], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  const e3LongRow = superThread.querySelector('.msg[data-id="e31"]').closest(".say");
  assert.equal(e3LongRow.dataset.enter, "calico", "single paragraph >120 chars must use Ink Feather data-enter=calico");
  const e3LongDur = parseInt(e3LongRow.querySelector(".msg.assistant").firstElementChild.style.getPropertyValue("--cm-dur") || "0", 10);
  assert.equal(e3LongDur, 750, "long single paragraph must use calm 750ms Ink Feather duration");
  e3LongRow.dispatch("click", { target: e3LongRow.querySelector(".msg.assistant") });
  assert.equal(e3LongRow.hasAttribute("data-enter"), false, "tapping revealing message body must immediately fast-forward and strip data-enter");
  assert.equal(e3LongRow.querySelector(".msg.assistant").firstElementChild.style.getPropertyValue("--cm-dur"), "", "tap fast-forward must strip inline --cm-dur");

  // 3) Live bottom multi-block + 10-item list + <ol start="3"> + rich media + --opt -> Ink Feather stagger, li cap at 8, --opt <=240ms, total <=1560ms
  const fence = String.fromCharCode(96).repeat(3);
  const tenItems = Array.from({ length: 10 }, (_, i) => "- 清单项 " + (i + 1)).join("\n");
  const olStartMd = "3. 第三步核验\n4. 第四步收口";
  const longMd = "第一段结论。\n\n第二段说明。\n\n" + tenItems + "\n\n" + olStartMd + "\n\n" + fence + "js\nconst ok = true;\n" + fence + "\n\n第五段补充。\n\n第六段验证封顶。";
  const e4 = mkEntry(4, "calico", longMd, { options: ["按方案 B 开干", "先观望"] });
  M.setSup({ router: { status: "idle", alive: true }, entries: [...baseEntries, e3, e3Long, e4], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  const e4Row = superThread.querySelector('.msg[data-id="e4"]').closest(".say");
  assert.equal(e4Row.dataset.enter, "calico", "multi-block/list reply must use Ink Feather data-enter=calico");
  const e4Msg = e4Row.querySelector(".msg.assistant");
  const e4Ul = e4Msg.querySelector("ul");
  const e4Ol = e4Msg.querySelector("ol");
  assert.ok(e4Ul && e4Ul.getAttribute("data-cm-list") === "1", "ul must be expanded for sequential li reveal via data-cm-list=1");
  assert.ok(e4Ol && e4Ol.getAttribute("start") === "3" && String(e4Ol.getAttribute("style") || "").includes("--ol-start:2"), "ordered list with start>1 must emit --ol-start CSS counter offset");
  const e4Lis = e4Ul.children.filter((c) => c.tagName === "LI");
  assert.equal(e4Lis.length, 10, "list should contain 10 li items");
  const parseMs = (el) => parseInt(el.style.getPropertyValue("--cm-delay") || "0", 10);
  const d0 = parseMs(e4Msg.children[0]);
  const d1 = parseMs(e4Msg.children[1]);
  assert.equal(d0, 0, "first block delay must start at 0ms");
  assert.ok(d1 >= 80 && d1 <= 150, "elastic step must be within 80-150ms, got " + d1);
  assert.ok(parseMs(e4Lis[1]) > parseMs(e4Lis[0]), "list items 1..8 must stagger sequentially");
  assert.ok(parseMs(e4Lis[7]) > parseMs(e4Lis[6]), "8th list item still staggers sequentially");
  assert.equal(parseMs(e4Lis[8]), parseMs(e4Lis[7]), "9th list item must share 8th item delay (capped at 8)");
  assert.equal(parseMs(e4Lis[9]), parseMs(e4Lis[7]), "10th list item must share 8th item delay (capped at 8)");
  const allTimed = [
    ...e4Msg.children.filter((c) => !c.classList.contains("msg-acts") && c !== e4Ul && c !== e4Ol),
    ...e4Lis,
    ...e4Ol.children.filter((c) => c.tagName === "LI"),
  ];
  const maxUnitDelay = Math.max(...allTimed.map(parseMs));
  assert.ok(maxUnitDelay <= 960, "max stagger delay must be hard-capped <=960ms (total <=1560ms), got " + maxUnitDelay);
  const e4Opt = e4Msg.querySelector(".decision-wrap");
  assert.ok(e4Opt, "decision-wrap present");
  assert.ok(parseMs(e4Opt) <= 240, "--opt interactive delay must be hard-capped <=240ms, got " + parseMs(e4Opt));
  const lastContentChild = e4Msg.children.filter((c) => !c.classList.contains("msg-acts") && !c.classList.contains("decision-wrap")).slice(-1)[0];
  e4Row.dispatch("animationend", { target: lastContentChild, animationName: "cm-ink-block" });
  assert.equal(e4Row.hasAttribute("data-enter"), false, "multi-block animationend must immediately strip data-enter");
  assert.equal(e4Ul.hasAttribute("data-cm-list"), false, "cleanup must remove data-cm-list");
  assert.equal(e4Lis[0].style.getPropertyValue("--cm-delay"), "", "cleanup must remove inline --cm-delay on li");
  assert.equal(e4Msg.children[0].style.getPropertyValue("--sibling-index"), "", "cleanup must remove inline --sibling-index");

  // 4) In-place promote (pin/clap update on e4) -> ZERO replay
  M.setSup({ router: { status: "idle", alive: true }, entries: [...baseEntries, e3, e3Long, { ...e4, claps: 2 }], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [{ id: "e4", role: "calico", summary: "s" }], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "promoteCalicoNodeInPlace must never replay entry animation");
  assert.equal(e4Row.hasAttribute("data-enter"), false, "e4 must stay clean after in-place promote");

  // 5) Outgoing user send -> data-enter="user", promoted to real ID without replaying
  const sendP = M.sendSuper("继续推进下一步", null, false);
  const optUserRow = superThread.lastElementChild;
  assert.equal(optUserRow.dataset.enter, "user", "optimistic user send must get data-enter=user");
  optUserRow.dispatch("animationend", { target: optUserRow.querySelector(".msg.user"), animationName: "cm-user-in" });
  assert.equal(optUserRow.hasAttribute("data-enter"), false, "user bubble data-enter stripped on animationend");
  await sendP;
  // Simulate intermediate renderSuper BEFORE SSE delivers the persisted entry (mine.id updated while still in pendingSays):
  // must promote the existing bubble in-place with ZERO animation replay!
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "pre-SSE render after POST /api/super/say must NOT replay user bubble");
  assert.strictEqual(superThread.lastElementChild, optUserRow, "pre-SSE promotion must reuse exact optimistic DOM node");
  const realUserId = "e" + saySeq;
  const afterSendEntries = [...baseEntries, e3, e3Long, e4, { id: realUserId, role: "user", text: "继续推进下一步", at: new Date().toISOString(), client_msg_id: sayCalls[0].client_msg_id }];
  M.setSup({ router: { status: "idle", alive: true }, entries: afterSendEntries, workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "promoting optimistic user bubble must NOT replay");

  // 6) Batch >= 3 replies arriving at bottom -> ZERO animation
  const batchEntries = [
    ...afterSendEntries,
    mkEntry(301, "calico", "批量汇报 1"),
    mkEntry(302, "calico", "批量汇报 2"),
    mkEntry(303, "calico", "批量汇报 3"),
  ];
  M.setSup({ router: { status: "idle", alive: true }, entries: batchEntries, workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "batch >= 3 tail replies must skip all enter animations");
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "zero data-enter nodes after batch >= 3");

  // 7) Background tab -> single reply gets 0 animation and never replays on visible return
  mockDocHidden = true;
  const e304 = mkEntry(304, "calico", "后台到达的消息");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...batchEntries, e304], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "hidden tab must skip enter animation");
  mockDocHidden = false;
  M.renderSuper();
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "returning from background must never replay");

  // 8) Desktop side-by-side thread drawer freezes main stream -> 0 animation
  M.setDrawerOpen("e4");
  const e305 = mkEntry(305, "calico", "抽屉打开时到达的消息");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...batchEntries, e304, e305], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "drawerFreezeMain must skip main-thread enter animation");
  M.setDrawerOpen("");

  // 9) Scrolled-up / Unread anchor state: 0 animation, 0px scroll drift, #super-jump nudges & rolls badge!
  M.setReadCursor("e305");
  scroller.scrollTop = 400; // clearly above bottom (4000 - 400 - 700 = 2900 > 42)
  M.updateSuperJump();
  assert.equal(jumpBtn.hidden, false, "#super-jump visible when scrolled up");
  const e306 = mkEntry(306, "calico", "上翻态到达的新未读 1");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...batchEntries, e304, e305, e306], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "scrolled-up unread arrival MUST have 0 enter animation");
  assert.equal(scroller.scrollTop, 400, "scrolled-up unread arrival MUST keep 0px scroll drift");
  assert.equal(jumpBadge.textContent, "1 未读", "jump badge updates to Stage 1 unread label");
  assert.ok(jumpBtn.classList.contains("nudge-a") || jumpBtn.classList.contains("nudge-b"), "jump button must nudge on unread increment");
  const e307 = mkEntry(307, "calico", "上翻态到达的新未读 2");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...batchEntries, e304, e305, e306, e307], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  const sjNum = jumpBadge.querySelector(".sj-n");
  assert.equal(jumpBadge.textContent, "2 未读", "Stage 1 jump badge updates to 2 未读");
  assert.ok(sjNum, "Stage 1 badge wraps numeric slot in .sj-n");
  assert.equal(sjNum.textContent, "2", "odometer roll keeps exact numeric textContent=2 even mid-animation");
  assert.equal(sjNum.getAttribute("data-prev"), "1", "odometer roll stores previous count in data-prev");
  assert.ok(sjNum.querySelector(".num-cur"), "odometer roll wraps current number in .num-cur");

  // 10) #super-jump Firefox fallback ([data-closing] + getAnimations)
  let resolveJumpAnim;
  mockAnimFactory = (el) => el === jumpBtn ? [{ finished: new Promise((r) => { resolveJumpAnim = r; }) }] : [];
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  M.setReadCursor("e307");
  M.updateSuperJump();
  assert.equal(jumpBtn.hasAttribute("data-closing"), true, "Firefox fallback marks #super-jump data-closing before hiding");
  assert.equal(jumpBtn.hidden, false, "#super-jump stays visible during exit transition");
  resolveJumpAnim();
  await wait(10);
  assert.equal(jumpBtn.hidden, true, "#super-jump hides after exit animation finishes");
  assert.equal(jumpBtn.hasAttribute("data-closing"), false, "data-closing removed after hide");
  mockAnimFactory = () => [];

  // 11) History loadOlder prepend -> 0 animation
  scroller.scrollTop = 100;
  await M.loadOlder(true);
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "loadOlder prepend must perform 0 enter animations");

  // 12) Route park clears in-flight data-enter -> 0 replay on unpark
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  const e308 = mkEntry(308, "calico", "测试切路由清理");
  M.setSup({ router: { status: "idle", alive: true }, entries: [...batchEntries, e304, e305, e306, e307, e308], workers: [{ name: "w-lint", kind: "claude", status: "working" }], pending: [{ id: "e4", options: e4.options }], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 1, "in-flight data-enter present before park");
  M.setCalicoParked(true);
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "parking #v-calico strips all in-flight data-enter");
  M.setCalicoParked(false);
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "unparking #v-calico replays 0 animations");

  // 13) Decision --opt press convergence -> receipt emerge + data-just-settled
  const optBtn = superThread.querySelector(".reply-opt");
  assert.ok(optBtn && optBtn.dataset.opt === "按方案 B 开干", "first option button present");
  const optGrp = optBtn.closest(".reply-opts");
  const optP = M.handleQuickOptionClick({ target: optBtn, preventDefault() {} });
  assert.equal(optBtn.classList.contains("is-chosen"), true, "clicked option gets is-chosen");
  assert.equal(optGrp.classList.contains("is-settling"), true, "option group enters is-settling convergence");
  await optP;
  const receiptEl = superThread.querySelector('.reply-receipt[data-entry="e4"]');
  assert.ok(receiptEl, "decision settled to .reply-receipt");
  assert.equal(receiptEl.getAttribute("data-just-settled"), "1", "newly settled receipt carries data-just-settled=1 for emerge + paw settle");

  // 14) Duplicate top #crew strip no longer exists in HTML/CSS/JS
  assert.ok(!htmlSrc.includes('id="crew"') && !cssSrc.includes("#crew") && !appSrc.includes("function patchCrewStrip") && !appSrc.includes("function syncCrewCompact"), "duplicate #crew strip and dead handlers are removed");
  assert.equal(getEl("#crew").innerHTML, "", "duplicate #crew strip remains untouched/empty");

  // 15) Clap odometer roll keeps exact textContent and supports reduced-motion skip
  const clapBtn = superThread.querySelector('.clap-btn[data-clap="e2"]');
  const clapNum = clapBtn.querySelector(".clap-n");
  assert.equal(clapNum.textContent, "1");
  M.handleClapClick("e2", clapBtn);
  assert.equal(clapNum.textContent, "2", "clap odometer roll preserves exact textContent=2");
  assert.equal(clapNum.getAttribute("data-prev"), "1", "clap odometer stores previous value in data-prev");
  assert.ok(clapNum.classList.contains("roll-a") || clapNum.classList.contains("roll-b"), "clap odometer applies roll class");
  mockReducedMotion = true;
  M.handleClapClick("e2", clapBtn);
  assert.equal(clapNum.textContent, "3", "reduced-motion clap updates count cleanly");
  assert.equal(clapNum.hasAttribute("data-prev"), false, "reduced-motion clap skips odometer roll");

  // 16) Reduced-motion live Calico reply -> 0 enter animation armed
  scroller.scrollTop = scroller.scrollHeight - scroller.clientHeight;
  const e309 = mkEntry(309, "calico", "减动效模式下的单条回复。");
  const entries16 = [...batchEntries, e304, e305, e306, e307, e308, e309];
  M.setSup({ router: { status: "idle", alive: true }, entries: entries16, workers: [{ name: "w-lint", kind: "claude", status: "blocked" }], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(superThread._calicoPatchStats.lastAnimated, 0, "prefers-reduced-motion must skip enter animations");
  assert.equal(superThread.querySelectorAll("[data-enter]").length, 0, "zero data-enter attributes under reduced motion");
  mockReducedMotion = false;

  // 17) Super-tall Calico reply while at bottom -> smoothly brings reply TOP into view (preserves opening conclusion),
  //     releases bottom-stick so later ticks do not yank to scrollHeight, and hands over immediately on user wheel/touch
  scroller.scrollHeight = 4000;
  scroller.clientHeight = 700;
  scroller.scrollTop = 3300; // at bottom (4000 - 3300 - 700 = 0)
  mockScrollToCalls = [];
  const tallMd = Array.from({ length: 12 }, (_, i) => "第 " + (i + 1) + " 段详细分析内容，用于验证超屏长回复智能滚到新消息顶部保住首段结论。").join("\n\n");
  const e310 = mkEntry(310, "calico", tallMd);
  const origAppend = superThread.appendChild.bind(superThread);
  superThread.appendChild = (node) => {
    const out = origAppend(node);
    if (superThread.querySelector('.msg[data-id="e310"]')) scroller.scrollHeight = 5200;
    return out;
  };
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    if (node.classList?.contains("say") && node.querySelector?.('.msg[data-id="e310"]')) {
      return { top: 56 + (3980 - scroller.scrollTop), bottom: 56 + (5180 - scroller.scrollTop), left: 0, right: 900, width: 900, height: 1200 };
    }
    return null;
  };
  const entries17 = [...entries16, e310];
  M.setSup({ router: { status: "idle", alive: true }, entries: entries17, workers: [{ name: "w-lint", kind: "claude", status: "blocked" }], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  superThread.appendChild = origAppend;
  assert.ok(mockScrollToCalls.length >= 1, "super-tall reply must invoke smooth scrollTo");
  const tallCall = mockScrollToCalls[mockScrollToCalls.length - 1];
  assert.equal(tallCall.behavior, "smooth", "super-tall reply scroll must use smooth behavior");
  assert.equal(tallCall.top, 3960, "super-tall reply must align msgTop - 20px (3960) instead of blasting to maxTop (4500)");
  assert.equal(M.getStickBottom(), false, "super-tall reply must release bottom-stick so opening conclusion stays anchored");
  // User wheel immediately cancels any active reveal scroll without fighting
  scroller.dispatch("wheel", { deltaY: -40 });
  assert.equal(M.isRevealScrollActive(), false, "wheel gesture must immediately take over control");
  // Follow-up SSE tick while parked at tall reply top must NOT yank scrollTop to bottom (5200)
  const parkedTop = scroller.scrollTop;
  M.setSup({ router: { status: "idle", alive: true }, entries: entries17, workers: [{ name: "w-lint", kind: "claude", status: "blocked" }], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(scroller.scrollTop, parkedTop, "subsequent SSE tick must not yank tall reply away from top");
  mockRectOverride = null;

  // 18) Playful shuffle-bag rotating thinking copy (#super-working): 40 unique bilingual zh/en phrases,
  //     full-cycle non-repeating Fisher-Yates rotation every ~3.5s with pure-opacity transition,
  //     retrying override preserved, background turns silent, instant hide on idle.
  const wkEl = getEl("#super-working");
  const zhWkKeys = Object.keys(i18nWin.CalicoI18n.D.zh).filter((k) => k.startsWith("calico.banner.wk."));
  const enWkKeys = Object.keys(i18nWin.CalicoI18n.D.en).filter((k) => k.startsWith("calico.banner.wk."));
  assert.equal(zhWkKeys.length, 40, "expected 40 Chinese thinking phrases");
  assert.equal(enWkKeys.length, 40, "expected 40 English thinking phrases");
  const zhQuips = new Set();
  const enQuips = new Set();
  for (let i = 0; i < 40; i++) {
    const k = "calico.banner.wk." + i;
    const zh = i18nWin.CalicoI18n.D.zh[k];
    const en = i18nWin.CalicoI18n.D.en[k];
    assert.ok(zh && zh.endsWith("…"), "zh thinking phrase must end with ellipsis: " + k);
    assert.ok(en && en.endsWith("…"), "en thinking phrase must end with ellipsis: " + k);
    const zhBodyLen = [...zh.slice(0, -1)].length;
    assert.ok(zhBodyLen >= 4 && zhBodyLen <= 7, "zh thinking phrase length must be 4-7 chars: " + zh);
    assert.ok(!zhQuips.has(zh), "duplicate zh thinking phrase: " + zh);
    assert.ok(!enQuips.has(en), "duplicate en thinking phrase: " + en);
    zhQuips.add(zh);
    enQuips.add(en);
  }
  assert.equal(zhQuips.has("整理回复…"), false, "boring '整理回复…' copy must be removed");
  assert.equal(enQuips.has("Drafting reply…"), false, "boring 'Drafting reply…' copy must be removed");
  mockLang = "zh";
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, false, "active chat turn shows #super-working");
  const firstZh = wkEl.textContent;
  assert.ok(zhQuips.has(firstZh), "Chinese working copy must come from playful quip set, got: " + firstZh);
  assert.equal(wkEl.getAttribute("role"), "status", "#super-working must expose ARIA status role");
  const avatarNodeBefore = wkEl.querySelector(".avatar");
  // Subsequent SSE tick on same turn must keep current phrase steady (no flicker on every SSE push)
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.textContent, firstZh, "SSE re-render mid-turn must not randomly jump thinking copy");
  // Trigger scheduled 3.5s rotation: verify non-repeating swap and pure-opacity .is-swap-out -> .wk-t update in place
  const stepRotation = () => {
    const rotTimers = timerQueue.filter((t) => !t.cancelled && t.ms === 3500);
    assert.ok(rotTimers.length >= 1, "active working chat turn must schedule 3.5s rotation timer");
    const rotT = rotTimers[rotTimers.length - 1];
    rotT.cancelled = true;
    clearTimeout(rotT.raw);
    rotT.fn();
    const fadeTimers = timerQueue.filter((t) => !t.cancelled && t.ms === 160);
    assert.ok(fadeTimers.length >= 1, "rotation fade-out must schedule 160ms text swap timer");
    const fadeT = fadeTimers[fadeTimers.length - 1];
    fadeT.cancelled = true;
    clearTimeout(fadeT.raw);
    fadeT.fn();
    return wkEl.textContent;
  };
  const rotTimers = timerQueue.filter((t) => !t.cancelled && t.ms === 3500);
  assert.ok(rotTimers.length >= 1, "active working chat turn must schedule 3.5s rotation timer");
  const rotT = rotTimers[rotTimers.length - 1];
  rotT.cancelled = true;
  clearTimeout(rotT.raw);
  rotT.fn();
  const wkWrapEl = wkEl.querySelector(".wk-wrap");
  assert.ok(wkWrapEl && wkWrapEl.classList.contains("is-swap-out"), "rotation must fade out outer .wk-wrap with pure opacity .is-swap-out");
  assert.equal(wkEl.querySelector(".wk-t").classList.contains("is-swap"), false, ".wk-t must stay free of swap classes");
  const fadeTimers = timerQueue.filter((t) => !t.cancelled && t.ms === 160);
  assert.ok(fadeTimers.length >= 1, "rotation fade-out must schedule 160ms text swap timer");
  const fadeT = fadeTimers[fadeTimers.length - 1];
  fadeT.cancelled = true;
  clearTimeout(fadeT.raw);
  fadeT.fn();
  const secondZh = wkEl.textContent;
  assert.ok(zhQuips.has(secondZh), "rotated Chinese copy must belong to quip set, got: " + secondZh);
  assert.notEqual(secondZh, firstZh, "rotation must never repeat the same phrase consecutively");
  assert.equal(wkWrapEl.classList.contains("is-swap-out"), false, "fade-in removes .is-swap-out after swapping text");
  assert.strictEqual(wkEl.querySelector(".avatar"), avatarNodeBefore, "rotation must update .wk-t in place without recreating avatar DOM");
  // Exhaust the rest of the 40-phrase shuffled deck: every phrase appears once with zero repeats,
  // and crossing the reshuffle boundary (40 -> 41) never repeats the previous phrase.
  const seenDeck = new Set([firstZh, secondZh]);
  let lastZh = secondZh;
  for (let step = 2; step < 40; step++) {
    const nextZh = stepRotation();
    assert.ok(zhQuips.has(nextZh), "step " + step + " must belong to quip set, got: " + nextZh);
    assert.equal(seenDeck.has(nextZh), false, "shuffle deck must not repeat phrase before completing all 40: " + nextZh);
    seenDeck.add(nextZh);
    lastZh = nextZh;
  }
  assert.equal(seenDeck.size, 40, "full shuffle deck must cover all 40 unique phrases");
  const postRefillZh = stepRotation();
  assert.ok(zhQuips.has(postRefillZh), "post-refill phrase must belong to quip set");
  assert.notEqual(postRefillZh, lastZh, "reshuffled deck must never immediately repeat the last phrase of the previous deck");
  // Bilingual switch reflects the current quip in English cleanly
  mockLang = "en";
  M.renderSuper({ immediate: true });
  assert.ok(enQuips.has(wkEl.textContent), "English working copy must match bilingual quip set, got: " + wkEl.textContent);
  // Genuine retrying activity overrides playful copy in both languages, keeps is-health-slow,
  // and exposes the interrupt & resume action without degrading back to active.
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat", activity: "retrying", pane_id: "w1:p1" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.querySelector(".wk-t").textContent, "Calico is retrying…", "English retrying status must remain explicit");
  assert.ok(wkEl.classList.contains("is-health-slow"), "retrying row must use is-health-slow instead of degrading to active");
  assert.ok(wkEl.querySelector("[data-router-nudge]"), "retrying row must expose interrupt & resume button");
  assert.ok(wkEl.querySelector("[data-router-term]"), "retrying row must expose view terminal link when pane_id present");
  mockLang = "zh";
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.querySelector(".wk-t").textContent, "Calico 正在重试…", "Chinese retrying status must remain explicit");
  assert.ok(wkEl.classList.contains("is-health-slow"), "Chinese retrying row must keep is-health-slow");
  assert.ok(wkWrapEl && wkWrapEl.classList.contains("is-swap"), "immediate swap must animate outer .wk-wrap with pure opacity .is-swap");
  // Main timeline slow state omits actions <2m silent and exposes view terminal + interrupt & resume >=2m silent
  const isoAgo = (ms) => new Date(Date.now() - ms).toISOString();
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat", health: "slow", pane_id: "w1:p1", turn_started_at: isoAgo(90000), last_progress_at: isoAgo(90000) }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.ok(wkEl.classList.contains("is-health-slow"), "slow <2m row keeps is-health-slow");
  assert.equal(wkEl.querySelector("[data-router-nudge]"), null, "slow <2m row must not expose actions yet");
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat", health: "slow", pane_id: "w1:p1", turn_started_at: isoAgo(150000), last_progress_at: isoAgo(150000) }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.ok(wkEl.classList.contains("is-health-slow"), "slow >=2m row keeps is-health-slow");
  assert.ok(wkEl.querySelector("[data-router-nudge]"), "slow >=2m row must expose interrupt & resume button");
  assert.ok(wkEl.querySelector("[data-router-term]"), "slow >=2m row must expose view terminal link");
  // Background turn stays completely silent
  M.setSup({ router: { status: "working", alive: true, turn_kind: "background" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, "background turn must never show #super-working");
  // Idle hides immediately and clears rotation timer; next turn starts on a fresh unseen phrase
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, false, "re-entering chat turn shows #super-working");
  const turnStartA = wkEl.textContent;
  assert.notEqual(turnStartA, postRefillZh, "new chat turn must advance to a fresh phrase");
  M.setSup({ router: { status: "idle", alive: true }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, "idle router immediately hides #super-working");
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, false, "subsequent chat turn shows #super-working");
  assert.notEqual(wkEl.textContent, turnStartA, "consecutive turns must not open with the same phrase");
  M.setSup({ router: { status: "idle", alive: true }, entries: entries17, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, "idle router hides #super-working after second turn");

  // 19) Mid-stream option collapse -> Pure GPU FLIP follow-up for visible siblings below
  const e400 = mkEntry(400, "calico", "这版对外说明你更倾向哪种语气？", { options: ["克制简洁版", "补背景铺垫版", "更口语化一版"] });
  const e401 = mkEntry(401, "user", "顺便帮我看下明天九点日程。");
  const e402 = mkEntry(402, "calico", "已确认，明天九点提醒已经挂好。");
  const e410 = mkEntry(410, "calico", "减动效对照用的中间选项。", { options: ["保留默认", "稍后再看"] });
  const e411 = mkEntry(411, "user", "好的收到。");
  const entries19 = [...entries17, e400, e401, e402, e410, e411];
  M.setSup({
    router: { status: "idle", alive: true },
    entries: entries19,
    workers: [],
    pending: [{ id: "e400", options: e400.options }, { id: "e410", options: e410.options }],
    pinned: [],
    earlier: true,
  });
  M.renderSuper({ noEnterAnim: true });
  scroller.scrollHeight = 5600;
  scroller.clientHeight = 700;
  scroller.scrollTop = 1200; // scrolled up (mid-stream, !nearBot)
  const row400 = superThread.querySelector('.msg[data-id="e400"]').closest(".say");
  const row401 = superThread.querySelector('.msg[data-id="e401"]').closest(".mine");
  const row402 = superThread.querySelector('.msg[data-id="e402"]').closest(".say");
  const row410 = superThread.querySelector('.msg[data-id="e410"]').closest(".say");
  const row411 = superThread.querySelector('.msg[data-id="e411"]').closest(".mine");
  const flipLog401 = [];
  const orig401Style = row401.style;
  let _t401 = "", _tr401 = "";
  Object.defineProperty(orig401Style, "transform", {
    configurable: true,
    get() { return _t401; },
    set(v) { _t401 = String(v); flipLog401.push({ prop: "transform", val: _t401, tr: _tr401 }); },
  });
  Object.defineProperty(orig401Style, "transition", {
    configurable: true,
    get() { return _tr401; },
    set(v) { _tr401 = String(v); },
  });
  const is400Collapsed = () => !!row400.querySelector(".reply-receipt");
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    const shift = is400Collapsed() ? 80 : 0;
    if (node.classList?.contains("decision-wrap") && row400.contains(node)) {
      return { top: 200, bottom: 312, left: 40, right: 700, width: 660, height: 112 };
    }
    if (node.classList?.contains("reply-receipt") && row400.contains(node)) {
      return { top: 200, bottom: 232, left: 40, right: 700, width: 660, height: 32 };
    }
    if (node === row400 || node.dataset?.id === "e400") return { top: 140, bottom: 312 - shift, left: 0, right: 900, width: 900, height: 172 - shift };
    if (node === row401) return { top: 340 - shift, bottom: 392 - shift, left: 0, right: 900, width: 900, height: 52 };
    if (node === row402) return { top: 420 - shift, bottom: 484 - shift, left: 0, right: 900, width: 900, height: 64 };
    if (node === row410 || node.dataset?.id === "e410") return { top: 520 - shift, bottom: 640 - shift, left: 0, right: 900, width: 900, height: 120 };
    if (node === row411) return { top: 660 - shift, bottom: 710 - shift, left: 0, right: 900, width: 900, height: 50 };
    return null;
  };
  const opt400Btn = row400.querySelector('.reply-opt[data-opt="克制简洁版"]');
  assert.ok(opt400Btn, "mid-stream option button present");
  await M.handleQuickOptionClick({ target: opt400Btn, preventDefault() {} });
  assert.ok(is400Collapsed(), "mid-stream option card collapsed into .reply-receipt");
  assert.equal(row401.dataset.cmFlip, "1", "following sibling e401 marked active for FLIP");
  assert.equal(row402.dataset.cmFlip, "1", "following sibling e402 marked active for FLIP");
  const invertHit = flipLog401.find((x) => x.val === "translate3d(0, 80.00px, 0)" && x.tr === "none");
  const playHit = flipLog401.find((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)");
  assert.ok(invertHit, "FLIP must invert following sibling with translate3d(0, 80.00px, 0) and transition: none");
  assert.ok(playHit, "FLIP must play following sibling to translate3d(0, 0, 0) over 240ms cubic-bezier(0.22, 1, 0.36, 1)");
  row401.dispatch("transitionend", { target: row401, propertyName: "transform" });
  assert.equal(row401.style.transform, "", "transitionend must strip inline transform");
  assert.equal(row401.style.transition, "", "transitionend must strip inline transition");
  assert.equal(row401.dataset.cmFlip, undefined, "transitionend must clear data-cm-flip");
  // Route park cleans any still-running FLIP marks
  M.setCalicoParked(true);
  assert.equal(row402.dataset.cmFlip, undefined, "parking #v-calico must clear in-flight FLIP marks");
  assert.equal(row402.style.transform, "", "parking #v-calico must strip in-flight inline transform");
  M.setCalicoParked(false);

  // 19b) Reduced motion skips mid-stream option FLIP completely
  mockReducedMotion = true;
  const opt410Btn = row410.querySelector('.reply-opt[data-opt="保留默认"]');
  assert.ok(opt410Btn, "e410 option button present");
  await M.handleQuickOptionClick({ target: opt410Btn, preventDefault() {} });
  assert.equal(row411.dataset.cmFlip, undefined, "prefers-reduced-motion must skip option-collapse FLIP");
  assert.equal(row411.style.transform, "", "prefers-reduced-motion must leave transform empty");
  mockReducedMotion = false;
  mockRectOverride = null;

  // 19c) Bottom multi-row option collapse (!rowEl.nextElementSibling, nearBot) ->
  //      GPU translate3d FLIP on clicked bottom row + visible preceding siblings after snapToBottom
  const e420 = mkEntry(420, "calico", "最底部多行决策测试，选哪条路径？", { options: ["路径一：立即发布", "路径二：灰度一天", "路径三：补充压力测试"] });
  const entries19c = [...entries19, e420];
  M.setSup({
    router: { status: "idle", alive: true },
    entries: entries19c,
    workers: [],
    pending: [{ id: "e420", options: e420.options }],
    pinned: [],
    earlier: true,
  });
  M.renderSuper({ noEnterAnim: true });
  scroller.scrollHeight = 6000;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5300; // at bottom (nearBot)
  const row420 = superThread.querySelector('.msg[data-id="e420"]').closest(".say");
  assert.equal(row420.nextElementSibling, null, "e420 must be the bottom-most row in #super-thread");
  const flipLog420 = [];
  const flipLog411b = [];
  const hookFlipLog = (node, log) => {
    const st = node.style;
    let _t = "", _tr = "";
    Object.defineProperty(st, "transform", {
      configurable: true,
      get() { return _t; },
      set(v) { _t = String(v); log.push({ prop: "transform", val: _t, tr: _tr }); },
    });
    Object.defineProperty(st, "transition", {
      configurable: true,
      get() { return _tr; },
      set(v) { _tr = String(v); },
    });
  };
  hookFlipLog(row420, flipLog420);
  hookFlipLog(row411, flipLog411b);
  const is420Collapsed = () => !!row420.querySelector(".reply-receipt");
  // Simulate scrollHeight shrink + browser scrollTop clamp when snapToBottom sets scrollTop = scrollHeight.
  const msg420El = row420.querySelector(".msg");
  const isReceiptNode = (n) => !!(n?.classList?.contains?.("reply-receipt") || n?.querySelector?.(".reply-receipt"));
  for (const mName of ["replaceChild", "appendChild", "insertBefore"]) {
    const orig = msg420El[mName].bind(msg420El);
    msg420El[mName] = (fresh, ...rest) => {
      const out = orig(fresh, ...rest);
      if (isReceiptNode(fresh)) scroller.scrollHeight = 5920;
      return out;
    };
  }
  const origSTDesc = Object.getOwnPropertyDescriptor(scroller, "scrollTop");
  let _stVal = scroller.scrollTop;
  Object.defineProperty(scroller, "scrollTop", {
    configurable: true,
    get() { return _stVal; },
    set(v) { _stVal = Math.max(0, Math.min(Number(v) || 0, Math.max(0, scroller.scrollHeight - scroller.clientHeight))); },
  });
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    const topOff = 5300 - scroller.scrollTop; // 0 before collapse, +80 after snapToBottom clamp to 5220
    if (node.classList?.contains("decision-wrap") && row420.contains(node)) {
      return { top: 600 + topOff, bottom: 712 + topOff, left: 40, right: 700, width: 660, height: 112 };
    }
    if (node.classList?.contains("reply-receipt") && row420.contains(node)) {
      return { top: 600 + topOff, bottom: 632 + topOff, left: 40, right: 700, width: 660, height: 32 };
    }
    if (node === row420 || node.dataset?.id === "e420") {
      const h = is420Collapsed() ? 92 : 172;
      return { top: 540 + topOff, bottom: 540 + topOff + h, left: 0, right: 900, width: 900, height: h };
    }
    if (node === row411) return { top: 460 + topOff, bottom: 510 + topOff, left: 0, right: 900, width: 900, height: 50 };
    if (node === row410) return { top: 320 + topOff, bottom: 440 + topOff, left: 0, right: 900, width: 900, height: 120 };
    return { top: -400, bottom: -360, left: 0, right: 900, width: 900, height: 40 };
  };
  computedStyleReads.length = 0;
  const opt420Btn = row420.querySelector('.reply-opt[data-opt="路径一：立即发布"]');
  assert.ok(opt420Btn, "bottom multi-row option button present");
  await M.handleQuickOptionClick({ target: opt420Btn, preventDefault() {} });
  assert.ok(is420Collapsed(), "bottom option card collapsed into .reply-receipt");
  assert.equal(row420.dataset.cmFlip, "1", "bottom clicked row marked active for FLIP");
  assert.equal(row411.dataset.cmFlip, "1", "visible preceding sibling e411 marked active for FLIP");
  assert.equal(row420.style.willChange, "transform", "FLIP must promote will-change: transform on active rows");
  assert.ok(computedStyleReads.includes(row420) && computedStyleReads.includes(row411), "WebKit flush must read getComputedStyle(el).transform on active rows");
  assert.ok(
    flipLog420.some((x) => x.val === "translate3d(0, -80.00px, 0)" && x.tr === "none"),
    "bottom FLIP must invert clicked row with translate3d(0, -80.00px, 0) and transition: none",
  );
  assert.ok(
    flipLog420.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "bottom FLIP must play clicked row to translate3d(0, 0, 0) over 240ms cubic-bezier(0.22, 1, 0.36, 1)",
  );
  assert.ok(
    flipLog411b.some((x) => x.val === "translate3d(0, -80.00px, 0)" && x.tr === "none")
      && flipLog411b.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "bottom FLIP must animate preceding visible sibling e411 in lockstep",
  );
  row420.dispatch("transitionend", { target: row420, propertyName: "transform" });
  row411.dispatch("transitionend", { target: row411, propertyName: "transform" });
  assert.equal(row420.dataset.cmFlip, undefined, "bottom FLIP transitionend clears data-cm-flip on clicked row");
  assert.equal(row420.style.willChange, "", "bottom FLIP transitionend clears will-change on clicked row");
  assert.equal(row411.dataset.cmFlip, undefined, "bottom FLIP transitionend clears data-cm-flip on preceding row");
  M.setCalicoParked(true);
  M.setCalicoParked(false);
  // Reset idle before 19d
  M.setSup({ router: { status: "idle", alive: true }, entries: [...entries19c, mkEntry(421, "calico", "收到，执行路径一。")], workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true, noEnterAnim: true });

  // 19d) Single-line bottom opt collapse (oldHeight-newHeight=3.2px < 8px, rowHeightDrop=12.2px):
  //      (i) with #pending-wrap hiding (+42px clientHeight) & #super-working mounting (+50px) -> net +4.2px down smoothly FLIPs
  //      (ii) with #pending-wrap staying open (+0px) & #super-working mounting (+50px) -> net -37.8px UP smoothly FLIPs (bidirectional!)
  const e430 = mkEntry(430, "calico", "单行选项一，选哪个？", { options: ["好", "先等等"] });
  const entries19d1 = [...entries19c, mkEntry(421, "calico", "收到，执行路径一。"), e430];
  M.setSup({ router: { status: "idle", alive: true }, entries: entries19d1, workers: [], pending: [{ id: "e430", options: e430.options }], pinned: [], earlier: true });
  M.renderSuper({ noEnterAnim: true });
  const row430 = superThread.querySelector('.msg[data-id="e430"]').closest(".say");
  const flipLog430 = [];
  hookFlipLog(row430, flipLog430);
  scroller.scrollHeight = 6200;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5500;
  const is430Collapsed = () => !!row430.querySelector(".reply-receipt");
  const msg430El = row430.querySelector(".msg");
  for (const mName of ["replaceChild", "appendChild", "insertBefore"]) {
    const orig = msg430El[mName].bind(msg430El);
    msg430El[mName] = (fresh, ...rest) => {
      const out = orig(fresh, ...rest);
      if (isReceiptNode(fresh)) {
        // Simulate single-line row shrink (-12.2px) + same-frame #super-working mount (+50px) + #pending-wrap hide (+42px clientHeight)
        scroller.scrollHeight = 6237.8;
        scroller.clientHeight = 742;
      }
      return out;
    };
  }
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 56 + scroller.clientHeight, left: 0, right: 900, width: 900, height: scroller.clientHeight };
    if (node === wkEl) return { top: 690, bottom: 740, left: 0, right: 900, width: 900, height: 50 };
    const topOff = 5500 - scroller.scrollTop; // 0 before; after clamp to 6237.8-742=5495.8 -> +4.2px down
    if (node.classList?.contains("decision-wrap") && row430.contains(node)) return { top: 600 + topOff, bottom: 632 + topOff, left: 40, right: 700, width: 660, height: 32 };
    if (node.classList?.contains("reply-receipt") && row430.contains(node)) return { top: 600 + topOff, bottom: 628.8 + topOff, left: 40, right: 700, width: 660, height: 28.8 };
    if (node === row430 || node.dataset?.id === "e430") {
      const h = is430Collapsed() ? 79.8 : 92;
      return { top: 550 + topOff, bottom: 550 + topOff + h, left: 0, right: 900, width: 900, height: h };
    }
    return { top: -400, bottom: -360, left: 0, right: 900, width: 900, height: 40 };
  };
  await M.handleQuickOptionClick({ target: row430.querySelector('.reply-opt[data-opt="好"]'), preventDefault() {} });
  assert.equal(wkEl.hidden, false, "19d-i: #super-working mounts on the same frame as single-line opt collapse");
  assert.equal(wkEl.dataset.enterDelay, "pick", "19d-i: #super-working carries data-enter-delay=pick");
  assert.equal(row430.dataset.cmFlip, "1", "19d-i: single-line opt (3.2px opt diff, 12.2px row diff + 42px clientH) must NOT skip FLIP");
  assert.ok(
    flipLog430.some((x) => x.val === "translate3d(0, -4.20px, 0)" && x.tr === "none")
      && flipLog430.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19d-i: net +4.2px downward shift must smoothly invert (-4.20px) and glide to 0",
  );
  M.setCalicoParked(true);
  M.setCalicoParked(false);

  // 19d-ii: Bidirectional UPWARD FLIP when #pending-wrap stays open (clientHGrow=0) and #super-working mounts (+50px > 12.2px drop -> net -37.8px up)
  const e432 = mkEntry(432, "calico", "单行选项二（仍有其它待确认），选哪个？", { options: ["继续", "取消"] });
  const entries19d2 = [...entries19d1, mkEntry(431, "calico", "好的。"), e432];
  M.setSup({ router: { status: "idle", alive: true }, entries: entries19d2, workers: [], pending: [{ id: "e432", options: e432.options }], pinned: [], earlier: true });
  M.renderSuper({ immediate: true, noEnterAnim: true });
  const row432 = superThread.querySelector('.msg[data-id="e432"]').closest(".say");
  const flipLog432 = [];
  hookFlipLog(row432, flipLog432);
  scroller.scrollHeight = 6400;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5700;
  const is432Collapsed = () => !!row432.querySelector(".reply-receipt");
  const msg432El = row432.querySelector(".msg");
  for (const mName of ["replaceChild", "appendChild", "insertBefore"]) {
    const orig = msg432El[mName].bind(msg432El);
    msg432El[mName] = (fresh, ...rest) => {
      const out = orig(fresh, ...rest);
      if (isReceiptNode(fresh)) {
        // clientHeight unchanged (0); scrollHeight grows net +37.8px (50 - 12.2)
        scroller.scrollHeight = 6437.8;
      }
      return out;
    };
  }
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    if (node === wkEl) return { top: 706, bottom: 756, left: 0, right: 900, width: 900, height: 50 };
    const topOff = 5700 - scroller.scrollTop; // 0 before; after clamp to 5737.8 -> -37.8px up
    if (node.classList?.contains("decision-wrap") && row432.contains(node)) return { top: 600 + topOff, bottom: 632 + topOff, left: 40, right: 700, width: 660, height: 32 };
    if (node.classList?.contains("reply-receipt") && row432.contains(node)) return { top: 600 + topOff, bottom: 628.8 + topOff, left: 40, right: 700, width: 660, height: 28.8 };
    if (node === row432 || node.dataset?.id === "e432") {
      const h = is432Collapsed() ? 79.8 : 92;
      return { top: 550 + topOff, bottom: 550 + topOff + h, left: 0, right: 900, width: 900, height: h };
    }
    return { top: -400, bottom: -360, left: 0, right: 900, width: 900, height: 40 };
  };
  await M.handleQuickOptionClick({ target: row432.querySelector('.reply-opt[data-opt="继续"]'), preventDefault() {} });
  assert.equal(row432.dataset.cmFlip, "1", "19d-ii: bidirectional bottom opt collapse with net upward shift must FLIP");
  assert.ok(
    flipLog432.some((x) => x.val === "translate3d(0, 37.80px, 0)" && x.tr === "none")
      && flipLog432.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19d-ii: net -37.8px upward shift must invert (+37.80px) and glide smoothly to 0",
  );
  assert.equal(wkEl.style.overflow, "clip", "19d-ii: positive-dy FLIP clips #super-working to prevent scrollHeight inflation");
  M.setCalicoParked(true);
  assert.equal(wkEl.style.overflow, "", "19d-ii: parking clears #super-working clip overflow");
  assert.equal(wkEl.dataset.cmFlip, undefined, "19d-ii: parking clears #super-working data-cm-flip");
  M.setCalicoParked(false);

  // 19e) General #super-working enter FLIP (non-opt wk.hidden true -> false while at bottom):
  //      captures visible rows before showing wk, snapToBottom, then GPU FLIPs visible rows + #super-working children
  const entries19e = [...entries19d2, mkEntry(433, "calico", "已完成。"), mkEntry(434, "user", "再帮我检查一下")];
  M.setSup({ router: { status: "idle", alive: true }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ immediate: true, noEnterAnim: true });
  assert.equal(wkEl.hidden, true, "19e: starts with #super-working hidden");
  const row434 = superThread.querySelector('.msg[data-id="e434"]').closest(".mine");
  const flipLog434 = [];
  hookFlipLog(row434, flipLog434);
  scroller.scrollHeight = 6600;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5900;
  const origWkHiddenDesc = Object.getOwnPropertyDescriptor(wkEl, "hidden");
  let _wkHid = wkEl.hidden;
  Object.defineProperty(wkEl, "hidden", {
    configurable: true,
    get() { return _wkHid; },
    set(v) {
      const next = !!v;
      if (next !== _wkHid) {
        _wkHid = next;
        scroller.scrollHeight += next ? -50 : 50;
      }
    },
  });
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    if (node === wkEl) return { top: 706, bottom: 756, left: 0, right: 900, width: 900, height: 50 };
    const topOff = 5900 - scroller.scrollTop; // 0 before wk mounts; -50 after snapToBottom
    if (node === row434) return { top: 640 + topOff, bottom: 690 + topOff, left: 0, right: 900, width: 900, height: 50 };
    return { top: -400, bottom: -360, left: 0, right: 900, width: 900, height: 40 };
  };
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ busyTimer: true });
  assert.equal(wkEl.hidden, false, "19e: #super-working shown on busyTimer");
  assert.equal(row434.dataset.cmFlip, "1", "19e: visible row marked active for general #super-working enter FLIP");
  assert.ok(
    flipLog434.some((x) => x.val === "translate3d(0, 50.00px, 0)" && x.tr === "none")
      && flipLog434.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19e: general #super-working enter FLIP must smoothly glide visible row up +50px -> 0",
  );
  assert.equal(wkEl.dataset.cmFlip, "1", "19e: #super-working marked active during enter FLIP");
  assert.equal(wkEl.style.overflow, "clip", "19e: #super-working clips inner children during upward FLIP");
  const wkAv = wkEl.querySelector(".avatar");
  const wkWrap = wkEl.querySelector(".wk-wrap");
  assert.equal(wkAv.dataset.cmFlip, "1", "19e: #super-working .avatar flips in lockstep");
  assert.equal(wkWrap.dataset.cmFlip, "1", "19e: #super-working .wk-wrap flips in lockstep");
  assert.equal(wkAv.style.transform, "translate3d(0, 0, 0)", "19e: #super-working .avatar plays to translate3d(0, 0, 0)");
  row434.dispatch("transitionend", { target: row434, propertyName: "transform" });
  wkAv.dispatch("transitionend", { target: wkAv, propertyName: "transform" });
  wkWrap.dispatch("transitionend", { target: wkWrap, propertyName: "transform" });
  assert.equal(row434.dataset.cmFlip, undefined, "19e: transitionend cleans row434 data-cm-flip");
  assert.equal(wkEl.dataset.cmFlip, undefined, "19e: transitionend cleans #super-working data-cm-flip once children finish");
  assert.equal(wkEl.style.overflow, "", "19e: transitionend cleans #super-working overflow clip");
  assert.equal(wkAv.style.willChange, "", "19e: transitionend cleans .avatar will-change");

  // 19f) Symmetric #super-working exit FLIP for all non-silent-ack exits (replied / background / idle):
  //      hides wk synchronously while GPU-FLIPping visible rows smoothly (-50px -> 0) with zero single-frame drop.
  flipLog434.length = 0;
  M.setSup({ router: { status: "working", alive: true, turn_kind: "background" }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(wkEl.hidden, true, "19f: background switch hides #super-working synchronously");
  assert.equal(row434.dataset.cmFlip, "1", "19f: visible row marked active for symmetric #super-working exit FLIP");
  assert.ok(
    flipLog434.some((x) => x.val === "translate3d(0, -50.00px, 0)" && x.tr === "none")
      && flipLog434.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19f: exit to background must invert (-50.00px) and glide smoothly to 0",
  );
  row434.dispatch("transitionend", { target: row434, propertyName: "transform" });
  assert.equal(row434.dataset.cmFlip, undefined, "19f: transitionend cleans row434 exit FLIP mark");
  assert.equal(row434.style.transform, "", "19f: transitionend clears row434 transform");

  // Re-mount working, then exit via standalone r.replied=true -> also smoothly exit-FLIPs!
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ busyTimer: true });
  row434.dispatch("transitionend", { target: row434, propertyName: "transform" });
  wkEl.querySelector(".avatar")?.dispatch("transitionend", { target: wkEl.querySelector(".avatar"), propertyName: "transform" });
  wkEl.querySelector(".wk-wrap")?.dispatch("transitionend", { target: wkEl.querySelector(".wk-wrap"), propertyName: "transform" });
  flipLog434.length = 0;
  M.setSup({ router: { status: "working", alive: true, replied: true }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  assert.equal(wkEl.hidden, true, "19f-ii: r.replied=true hides #super-working synchronously");
  assert.ok(
    flipLog434.some((x) => x.val === "translate3d(0, -50.00px, 0)" && x.tr === "none")
      && flipLog434.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19f-ii: standalone r.replied exit must FLIP smoothly (-50.00px -> 0)",
  );
  row434.dispatch("transitionend", { target: row434, propertyName: "transform" });

  // Reduced motion skips exit FLIP cleanly
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ busyTimer: true, noEnterAnim: true });
  mockReducedMotion = true;
  flipLog434.length = 0;
  M.setSup({ router: { status: "idle", alive: true }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ busyTimer: true });
  assert.equal(wkEl.hidden, true, "19f-iii: reduced motion still hides #super-working cleanly");
  assert.equal(row434.dataset.cmFlip, undefined, "19f-iii: prefers-reduced-motion skips exit FLIP");
  assert.equal(flipLog434.length, 0, "19f-iii: prefers-reduced-motion writes zero FLIP transforms");
  mockReducedMotion = false;

  // 19g) Reply arrival on the same frame as #super-working hides:
  //      clips #super-thread along Y (overflow-y: clip) and moves prior + new tail rows in lockstep with 0 scrollHeight inflation.
  M.setSup({ router: { status: "working", alive: true, turn_kind: "chat" }, entries: entries19e, workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper({ busyTimer: true, noEnterAnim: true });
  assert.equal(wkEl.hidden, false, "19g: #super-working visible before reply arrival");
  scroller.scrollHeight = 6650;
  scroller.clientHeight = 700;
  scroller.scrollTop = 5950;
  const e435 = mkEntry(435, "calico", "已检查完毕，各项指标正常。");
  const origAppend19g = superThread.appendChild.bind(superThread);
  let bumped19g = false;
  superThread.appendChild = (node) => {
    const out = origAppend19g(node);
    if (!bumped19g && superThread.querySelector('.msg[data-id="e435"]')) {
      bumped19g = true;
      scroller.scrollHeight += 80; // net +30px over -50px wk
    }
    return out;
  };
  mockRectOverride = (node) => {
    if (node === scroller) return { top: 56, bottom: 756, left: 0, right: 900, width: 900, height: 700 };
    if (node === wkEl) return { top: 706, bottom: 756, left: 0, right: 900, width: 900, height: 50 };
    const topOff = 5950 - scroller.scrollTop; // 0 before reply (scrollTop=5950); -30 after reply (scrollTop=5980)
    if (node === row434) return { top: 590 + topOff, bottom: 640 + topOff, left: 0, right: 900, width: 900, height: 50 };
    if (node.classList?.contains?.("say") && node.querySelector?.('.msg[data-id="e435"]')) {
      return { top: 668 + topOff, bottom: 728 + topOff, left: 0, right: 900, width: 900, height: 60 };
    }
    return { top: -400, bottom: -360, left: 0, right: 900, width: 900, height: 40 };
  };
  flipLog434.length = 0;
  M.setSup({ router: { status: "idle", alive: true, replied: true }, entries: [...entries19e, e435], workers: [], pending: [], pinned: [], earlier: true });
  M.renderSuper();
  superThread.appendChild = origAppend19g;
  const row435 = superThread.querySelector('.msg[data-id="e435"]').closest(".say");
  assert.equal(wkEl.hidden, true, "19g: #super-working hides immediately on reply arrival");
  assert.equal(row434.dataset.cmFlip, "1", "19g: prior visible row e434 participates in reply handoff FLIP");
  assert.equal(row435.dataset.cmFlip, "1", "19g: newly appended reply row e435 moves in lockstep");
  assert.equal(superThread.dataset.cmFlip, "1", "19g: #super-thread marked as Y-clip host during positive-dy reply handoff");
  assert.equal(superThread.style.overflowY, "clip", "19g: #super-thread applies overflow-y: clip to prevent scrollHeight inflation");
  assert.ok(
    flipLog434.some((x) => x.val === "translate3d(0, 30.00px, 0)" && x.tr === "none")
      && flipLog434.some((x) => x.val === "translate3d(0, 0, 0)" && x.tr === "transform 240ms cubic-bezier(0.22, 1, 0.36, 1)"),
    "19g: reply handoff FLIP glides old+new rows smoothly +30.00px -> 0",
  );
  M.setCalicoParked(true);
  assert.equal(superThread.style.overflowY, "", "19g: parking #v-calico cleans #super-thread overflow-y clip");
  assert.equal(superThread.dataset.cmFlip, undefined, "19g: parking #v-calico cleans #super-thread data-cm-flip");
  assert.equal(row435.dataset.cmFlip, undefined, "19g: parking #v-calico cleans e435 FLIP mark");
  M.setCalicoParked(false);

  if (origWkHiddenDesc) Object.defineProperty(wkEl, "hidden", origWkHiddenDesc);
  if (origSTDesc) Object.defineProperty(scroller, "scrollTop", origSTDesc);
  mockRectOverride = null;

  // The thinking row from a send to its turn: the Hub shows the message before its queue or turn, and the row holds over
  // that gap instead of dropping out and coming back.
  {
    const wk = getEl("#super-working");
    const fire = (ms) => { const t = timerQueue.findLast((x) => x.ms === ms && !x.cancelled); assert.ok(t, "a " + ms + "ms timer is due"); t.cancelled = true; clearTimeout(t.raw); t.fn(); };
    const base = { workers: [], pending: [], pinned: [] };
    const live = (router, entries) => M.live({ ...base, router: { alive: true, status: "idle", ...router }, entries });
    const hello = [mkEntry(9001, "user", "你好"), mkEntry(9002, "calico", "在。")];
    const sent = async (text) => { await M.sendSuper(text, null, false); return { id: "e" + saySeq, role: "user", text, at: new Date().toISOString(), client_msg_id: sayCalls.at(-1).client_msg_id }; };
    saySeq = 9100;
    M.setView("calico");
    M.freshChat();
    M.openOldWindow([mkEntry(8001, "calico", "很久以前")]); // sending from there goes back to the tail
    live({}, hello);
    assert.equal(wk.hidden, true);

    const mine = await sent("衔接");
    assert.equal(M.inOldWindow(), false);
    live({}, [...hello, mine]);
    assert.equal(wk.hidden, false, "held once the message shows, before the turn does");
    live({ status: "waiting" }, [...hello, mine]);
    assert.equal(wk.hidden, false);
    live({ status: "working", turn_kind: "chat" }, [...hello, mine]);
    assert.equal(wk.hidden, false, "and into the turn");
    const answered = [...hello, mine, mkEntry(9200, "calico", "好了。")];
    live({ replied: true }, answered);
    assert.equal(wk.hidden, true, "the answer takes it down at once");

    // Held 1.2 seconds, no longer, whichever of the state and the answer to the send came first.
    saySeq = 9300;
    const quiet = await sent("没人接");
    live({}, [...answered, quiet]);
    fire(1200);
    assert.deepEqual([wk.hidden, M.localSend()], [true, null], "no turn came");
    const sending = M.sendSuper("状态先到", null, false);
    const early = { id: "e" + (saySeq + 1), role: "user", text: "状态先到", at: new Date().toISOString() };
    live({}, [...answered, quiet, early]);
    await sending;
    assert.equal(M.localSend().handoff, true);

    // A send that failed: nothing lingers, though the assistant happens to be starting.
    assert.equal(wk.hidden, false);
    M.cancelLocalSend();
    live({ status: "starting" }, [...answered, quiet, early]);
    assert.equal(wk.hidden, true);

    // The first message of all, answered at once, by a state that still says working.
    M.freshChat();
    live({}, []);
    saySeq = 9400;
    const first = await sent("第一句");
    assert.equal(wk.hidden, false);
    live({ status: "working" }, [first, mkEntry(9500, "calico", "在。")]);
    assert.deepEqual([wk.hidden, M.localSend()], [true, null]);

    // A timer that runs out on another page: coming back draws the chat anew (its signature is dropped), the row gone.
    live({ queued_chat: true }, answered);
    live({ status: "waiting" }, answered);
    assert.equal(wk.hidden, false);
    assert.notEqual(M.fastSig(), "");
    M.setView("auto");
    fire(350);
    assert.deepEqual([M.fastSig(), M.busyShown()], ["", null]);
    M.setView("calico");
    M.renderSuper();
    assert.equal(wk.hidden, true);

    // Its parts move, never the row itself, whose transform is the notes' shift; only moving down clips them.
    live({ queued_chat: true }, answered);
    assert.equal(wk.hidden, false);
    for (const dy of [-24, 36]) {
      const moved = M.workingFlipTargets(wk, dy);
      assert.ok(moved.length === wk.children.length && moved.every((x) => x.el !== wk && x.dy === dy && x.clipHost === (dy > 0 ? wk : null)), "dy " + dy);
    }
  }

  console.log("OK: all chat motion contracts & runtime tests passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("chat motion test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all chat motion contracts & runtime tests passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
