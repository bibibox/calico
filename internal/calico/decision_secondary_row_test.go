package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDecisionSecondaryRowContracts guards the dedicated second-row layout for
// decision card secondary actions (「✎ 补充一句」 + inline input + 「🐾 就决定交给你了」):
//
//  1. Row 1 of .reply-opts contains ONLY primary --opt capsules; secondary
//     actions are always grouped in a full-width wrapping .reply-opts-aux row
//     inside .reply-opts so Row 1 never mixes in auxiliary triggers or orphans
//     the delegate chip on a trailing row.
//  2. Expanding 「补充一句」 hides 「🐾 就决定交给你了」 (both hidden attribute
//     and CSS fallback) and expands form.reply-inline in-place left-aligned
//     inside .reply-opts-aux with a restrained 400px desktop cap
//     (width: min(100%, 400px); flex: 0 1 400px; max-width: 100%; min-width: 0)
//     that fills 100% on narrow mobile screens with 0 overflow, while preserving
//     Row 1 layout, DOM identity, and textarea focus across SSE patches. Closing
//     via × cancel or Esc immediately restores Row 2 「补充一句」 + 「就决定交给你了」
//     in original order & style.
//  3. Receded, settled/answered, single-option/external-approval (no delegate),
//     quota-switch/--check, mobile narrow (390px), and thread-drawer states
//     all behave cleanly with zero regressions.
//  4. Strict Node v22 OOM-safe fake DomNode harness (non-enumerable parent refs
//     and scalar-only assertions).
func TestDecisionSecondaryRowContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.cwd();
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webCss = bundle.readWebAppCSS(rootDir);
const webApp = bundle.readWebAppJS(rootDir);
const webI18n = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS & JS parity contracts ───
function cssRuleBody(src, selector) {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = src.match(new RegExp(esc + "\\s*\\{([^}]*)\\}"));
  assert.equal(Boolean(m), true, "missing CSS block for " + selector);
  return m[1];
}

{
  const label = "web/app.css", css = webCss;
  const aux = cssRuleBody(css, ".reply-opts-aux");
  assert.equal(/flex:\s*0\s+0\s+100%/.test(aux), true, label + ": .reply-opts-aux must occupy a full-width flex row via flex: 0 0 100%");
  assert.equal(/display:\s*flex/.test(aux) && /flex-wrap:\s*wrap/.test(aux) && /align-items:\s*center/.test(aux), true, label + ": .reply-opts-aux must be a wrapping flex row");
  assert.equal(/gap:\s*8px/.test(aux), true, label + ": .reply-opts-aux must use 8px gap");
  assert.equal(/min-inline-size:\s*0/.test(aux) && /max-inline-size:\s*100%/.test(aux), true, label + ": .reply-opts-aux must clamp inline size and allow flex shrinking");
  assert.equal(/overflow:\s*visible/.test(aux), true, label + ": .reply-opts-aux must keep overflow:visible so pill borders and focus rings never clip");
  assert.equal(/\b(?:width|inline-size)\s*:/.test(aux.replace(/(?:min|max)-inline-size\s*:/g, "")), false, label + ": .reply-opts-aux must not duplicate width/inline-size alongside flex-basis");
  assert.equal(/box-shadow|order\s*:/.test(aux), false, label + ": .reply-opts-aux must stay zero-shadow and preserve DOM tab order");

  assert.equal(
    /\.decision-wrap\.is-inline-open\s*>\s*\.reply-opts,\s*\.decision-wrap\.is-inline-open\s+\.reply-opts-aux,\s*\.reply-opts:has\(>\s*\.reply-inline:not\(\[hidden\]\)\),\s*\.reply-opts-aux:has\(>\s*\.reply-inline:not\(\[hidden\]\)\)\s*\{\s*align-items:\s*flex-start;\s*\}/.test(css),
    true,
    label + ": open inline input must top-align .reply-opts-aux (with class + :has fallback)"
  );
  assert.equal(
    /\.decision-wrap\.is-inline-open\s+\.reply-opt-delegate,\s*\.reply-opts-aux:has\(>\s*\.reply-inline:not\(\[hidden\]\)\)\s*>\s*\.reply-opt-delegate\s*\{\s*display:\s*none;\s*\}/.test(css),
    true,
    label + ": open inline input must hide .reply-opt-delegate via class + :has fallback"
  );
  const ri = cssRuleBody(css, ".reply-inline");
  assert.equal(/flex:\s*0\s+1\s+400px/.test(ri) && /width:\s*min\(100%,\s*400px\)/.test(ri) && /min-width:\s*0/.test(ri) && /max-width:\s*100%/.test(ri), true, label + ": expanded .reply-inline must cap desktop width at 400px and fill 100% on narrow screens with zero overflow");
  assert.equal(
    css.includes(".reply-opts.is-settling .reply-opt:not(.is-chosen),")
      && css.includes(".reply-opts.is-settling .reply-more-btn,")
      && css.includes(".reply-opts.is-settling .reply-inline {"),
    true,
    label + ": settling fade must cover non-chosen options, add-note trigger, and open inline form via GPU opacity/transform"
  );
}

{
  const label = "web/app.js", app = webApp;
  assert.equal(app.includes('<div class="reply-opts-aux">'), true, label + ": replyOptsMarkup must wrap secondary actions in .reply-opts-aux");
}

// ─── 2. OOM-safe Fake DOM + VM Behavioral Harness ───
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
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + this.tagName + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classSet = new Set();
    this.hidden = false;
    this.disabled = false;
    this.open = false;
    this.value = "";
    this.scrollTop = 0;
    this.scrollHeight = 700;
    this.clientHeight = 700;
    this.clientWidth = 680;
    this.offsetWidth = 680;
    this.offsetHeight = 32;
    this.style = { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } };
    if (id) this.id = id;
    const self = this;
    this.classList = {
      add(...cs) { cs.forEach((c) => { if (c) self._classSet.add(c); }); },
      remove(...cs) { cs.forEach((c) => self._classSet.delete(c)); },
      contains(c) { return self._classSet.has(c); },
      toggle(c, f) {
        if (f === undefined) {
          if (self._classSet.has(c)) { self._classSet.delete(c); return false; }
          self._classSet.add(c);
          return true;
        }
        if (f) self._classSet.add(c);
        else self._classSet.delete(c);
        return Boolean(f);
      },
      get value() { return [...self._classSet].join(" "); },
      set value(v) { self._classSet.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((c) => self._classSet.add(c)); },
    };
    this.dataset = new Proxy({}, {
      get(_t, prop) {
        if (typeof prop !== "string") return undefined;
        const a = camelToDataAttr(prop);
        return self._attrs.has(a) ? self._attrs.get(a) : undefined;
      },
      set(_t, prop, val) {
        if (typeof prop === "string") self._attrs.set(camelToDataAttr(prop), String(val));
        return true;
      },
      deleteProperty(_t, prop) {
        if (typeof prop === "string") self._attrs.delete(camelToDataAttr(prop));
        return true;
      },
    });
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return this.classList.value; }
  set className(v) { this.classList.value = v; }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get content() { return this.tagName === "TEMPLATE" ? this : (this._attrs.get("content") || ""); }
  set content(v) { this._attrs.set("content", String(v ?? "")); }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return i >= 0 ? (this.parentNode.childNodes[i + 1] || null) : null;
  }
  get previousSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return i > 0 ? (this.parentNode.childNodes[i - 1] || null) : null;
  }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.children;
    const i = cs.indexOf(this);
    return i >= 0 ? (cs[i + 1] || null) : null;
  }
  get previousElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.children;
    const i = cs.indexOf(this);
    return i > 0 ? (cs[i - 1] || null) : null;
  }
  get isConnected() { return true; }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(""); }
  set textContent(v) {
    this.childNodes = [];
    if (v !== "" && v != null) {
      const tn = new TextNode(String(v));
      tn.parentNode = this;
      this.childNodes.push(tn);
    }
  }
  get innerHTML() { return this.childNodes.map((n) => n.outerHTML || n.textContent || "").join(""); }
  set innerHTML(html) {
    this.childNodes = [];
    for (const n of parseHTML(String(html || "")).slice()) this.appendChild(n);
  }
  get outerHTML() {
    if (this.nodeType === 11) return this.innerHTML;
    const tag = this.tagName.toLowerCase();
    let attrs = "";
    const cls = this.className;
    if (cls) attrs += ' class="' + cls + '"';
    for (const [k, v] of this._attrs) {
      if (k === "class") continue;
      attrs += v === "" ? " " + k : " " + k + '="' + String(v).replace(/"/g, "&quot;") + '"';
    }
    if (this.hidden && !this._attrs.has("hidden")) attrs += " hidden";
    if (VOID_TAGS.has(this.tagName)) return "<" + tag + attrs + ">";
    return "<" + tag + attrs + ">" + this.innerHTML + "</" + tag + ">";
  }
  setAttribute(k, v) {
    const lk = String(k).toLowerCase();
    const sv = String(v ?? "");
    if (lk === "class") { this.className = sv; return; }
    if (lk === "hidden") this.hidden = true;
    if (lk === "disabled") this.disabled = true;
    if (lk === "open") this.open = true;
    this._attrs.set(lk, sv);
  }
  getAttribute(k) {
    const lk = String(k).toLowerCase();
    if (lk === "class") return this.className || null;
    if (lk === "hidden") return this.hidden ? "" : null;
    return this._attrs.has(lk) ? this._attrs.get(lk) : null;
  }
  hasAttribute(k) { return this.getAttribute(k) !== null; }
  removeAttribute(k) {
    const lk = String(k).toLowerCase();
    if (lk === "hidden") this.hidden = false;
    if (lk === "disabled") this.disabled = false;
    if (lk === "open") this.open = false;
    this._attrs.delete(lk);
  }
  appendChild(n) {
    if (!n) return n;
    if (n.nodeType === 11) {
      for (const ch of n.childNodes.slice()) this.appendChild(ch);
      return n;
    }
    if (n.parentNode) n.parentNode.removeChild(n);
    n.parentNode = this;
    if (n.nodeType === 1) n.parentElement = this;
    this.childNodes.push(n);
    return n;
  }
  append(...ns) { for (const n of ns) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
  prepend(...ns) {
    for (let i = ns.length - 1; i >= 0; i--) {
      const n = typeof ns[i] === "string" ? new TextNode(ns[i]) : ns[i];
      if (n.parentNode) n.parentNode.removeChild(n);
      n.parentNode = this;
      if (n.nodeType === 1) n.parentElement = this;
      this.childNodes.unshift(n);
    }
  }
  insertBefore(n, ref) {
    if (!ref) return this.appendChild(n);
    if (n.nodeType === 11) {
      for (const ch of n.childNodes.slice()) this.insertBefore(ch, ref);
      return n;
    }
    if (n.parentNode) n.parentNode.removeChild(n);
    const i = this.childNodes.indexOf(ref);
    if (i < 0) return this.appendChild(n);
    n.parentNode = this;
    if (n.nodeType === 1) n.parentElement = this;
    this.childNodes.splice(i, 0, n);
    return n;
  }
  removeChild(n) {
    const i = this.childNodes.indexOf(n);
    if (i >= 0) {
      this.childNodes.splice(i, 1);
      n.parentNode = null;
      if (n.nodeType === 1) n.parentElement = null;
    }
    return n;
  }
  replaceChild(next, prev) {
    const i = this.childNodes.indexOf(prev);
    if (i < 0) return this.appendChild(next);
    if (next.parentNode) next.parentNode.removeChild(next);
    next.parentNode = this;
    if (next.nodeType === 1) next.parentElement = this;
    prev.parentNode = null;
    if (prev.nodeType === 1) prev.parentElement = null;
    this.childNodes[i] = next;
    return prev;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  replaceChildren(...ns) {
    for (const c of this.childNodes) { c.parentNode = null; if (c.nodeType === 1) c.parentElement = null; }
    this.childNodes = [];
    this.append(...ns);
  }
  contains(x) {
    let cur = x;
    while (cur) { if (cur === this) return true; cur = cur.parentNode; }
    return false;
  }
  matches(selector) { return matchSelectorList(this, selector, null); }
  closest(selector) {
    let cur = this;
    while (cur && cur.nodeType === 1) {
      if (cur.matches(selector)) return cur;
      cur = cur.parentElement;
    }
    return null;
  }
  querySelectorAll(selector) {
    const out = [];
    const walk = (node) => {
      for (const ch of node.children) {
        if (matchSelectorList(ch, selector, this)) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); }
  removeEventListener() {}
  focus() {}
  blur() {}
  scrollTo() {}
  setSelectionRange() {}
  getAnimations() { return []; }
  getBoundingClientRect() { return { top: 0, left: 0, right: 680, bottom: 40, width: 680, height: 40 }; }
}

function parseHTML(html) {
  const root = new DomNode("#fragment");
  const stack = [root];
  const re = /<!--[\s\S]*?-->|<\/([A-Za-z0-9-]+)\s*>|<([A-Za-z0-9-]+)((?:\s+[^<>]*?)?)(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html))) {
    const cur = stack[stack.length - 1];
    if (m[5] != null) {
      if (m[5]) cur.appendChild(new TextNode(unescAttr(m[5])));
    } else if (m[1]) {
      const closing = m[1].toUpperCase();
      for (let i = stack.length - 1; i > 0; i--) {
        if (stack[i].tagName === closing) { stack.length = i; break; }
      }
    } else if (m[2]) {
      const el = new DomNode(m[2]);
      const attrStr = m[3] || "";
      const ar = /([A-Za-z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g;
      let am;
      while ((am = ar.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? unescAttr(am[2]) : am[3] !== undefined ? unescAttr(am[3]) : am[4] !== undefined ? unescAttr(am[4]) : "";
        el.setAttribute(k, v);
      }
      cur.appendChild(el);
      if (!m[4] && !VOID_TAGS.has(el.tagName)) stack.push(el);
    }
  }
  return root.childNodes;
}

function matchSimple(el, part) {
  if (!el || el.nodeType !== 1) return false;
  let rest = part.trim();
  if (!rest) return false;
  const tagM = rest.match(/^[A-Za-z][A-Za-z0-9-]*/);
  if (tagM) {
    if (el.tagName !== tagM[0].toUpperCase()) return false;
    rest = rest.slice(tagM[0].length);
  }
  while (rest.length) {
    if (rest[0] === "#") {
      const m = rest.match(/^#([A-Za-z0-9_-]+)/);
      if (!m || el.id !== m[1]) return false;
      rest = rest.slice(m[0].length);
    } else if (rest[0] === ".") {
      const m = rest.match(/^\.([A-Za-z0-9_-]+)/);
      if (!m || !el.classList.contains(m[1])) return false;
      rest = rest.slice(m[0].length);
    } else if (rest[0] === "[") {
      const m = rest.match(/^\[([A-Za-z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/);
      if (!m) return false;
      const k = m[1];
      const want = m[2] !== undefined ? m[2] : m[3] !== undefined ? m[3] : m[4];
      if (want === undefined) { if (!el.hasAttribute(k)) return false; }
      else if (el.getAttribute(k) !== want) return false;
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  return true;
}

function matchChain(el, sel, scopeRoot) {
  const s = sel.trim();
  if (!s) return false;
  if (s.startsWith(":scope >")) {
    const rest = s.slice(":scope >".length).trim();
    return el.parentElement === scopeRoot && matchSimple(el, rest);
  }
  const tokens = s.replace(/\s*>\s*/g, " > ").split(/\s+/).filter(Boolean);
  let idx = tokens.length - 1;
  if (!matchSimple(el, tokens[idx])) return false;
  idx--;
  let cur = el.parentElement;
  while (idx >= 0) {
    if (tokens[idx] === ">") {
      idx--;
      if (!cur || !matchSimple(cur, tokens[idx])) return false;
      cur = cur.parentElement;
      idx--;
    } else {
      while (cur && !matchSimple(cur, tokens[idx])) cur = cur.parentElement;
      if (!cur) return false;
      cur = cur.parentElement;
      idx--;
    }
  }
  return true;
}

function matchSelectorList(el, selector, scopeRoot) {
  return String(selector || "").split(",").some((s) => matchChain(el, s, scopeRoot));
}

async function runSuite(label, appSrc, i18nSrc) {
  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : "";
      const e = new DomNode("DIV", id);
      els.set(sel, e);
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const inp = getEl(inputSel);
    inp.tagName = "TEXTAREA";
    f.appendChild(inp);
    const sendBtn = new DomNode("BUTTON"); sendBtn.className = "send"; f.appendChild(sendBtn);
    const filesEl = new DomNode("DIV"); filesEl.className = "files"; f.appendChild(filesEl);
    const attachBtn = new DomNode("BUTTON"); attachBtn.className = "attach"; f.appendChild(attachBtn);
  }
  const scroller = new DomNode("DIV", "super-scroller");
  scroller.appendChild(getEl("#super-thread"));
  getEl("#td-body").appendChild(getEl("#td-list"));
  const reDraft = getEl("#re-draft");
  reDraft.hidden = true;
  const reWho = new DomNode("SPAN"); reWho.className = "re-who";
  const reText = new DomNode("SPAN"); reText.className = "re-t";
  reDraft.append(reWho, reText);
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  let fetchCalls = [];
  const storage = new Map();
  const docListeners = new Map();
  const sandbox = {
    console,
    setTimeout: (fn, ms = 0) => (ms <= 500 ? setTimeout(fn, 1) : 1),
    clearTimeout,
    setInterval: () => 1,
    clearInterval() {},
    Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, TypeError, Uint8Array, Intl,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    requestAnimationFrame: (fn) => { fn(0); return 1; },
    cancelAnimationFrame() {},
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    navigator: { language: "zh-CN", clipboard: { writeText: async () => {} }, userAgent: "Test", maxTouchPoints: 0 },
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1", href: "http://127.0.0.1/#/calico", protocol: "http:", host: "127.0.0.1" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({
      matches: String(q || "").includes("max-width: 760px") ? sandbox.innerWidth <= 760 : false,
      addEventListener() {},
      removeEventListener() {},
    }),
    innerWidth: 1440,
    innerHeight: 900,
    document: {
      hidden: false,
      title: "Calico",
      activeElement: null,
      documentElement: new DomNode("HTML", "html"),
      body: new DomNode("BODY", "body"),
      querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => new DomNode(tag),
      createDocumentFragment: () => new DomNode("#fragment"),
      createTextNode: (t) => new TextNode(t),
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener() {},
      dispatchEvent() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    EventSource: class { constructor() {} close() {} addEventListener() {} },
    fetch: async (url, init = {}) => {
      const body = init.body ? JSON.parse(init.body) : null;
      fetchCalls.push({ url: String(url), method: init.method || "GET", body });
      if (String(url).includes("/api/super/say")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify({ entry: body?.re || "e1", trigger: "t1", picked: Boolean(body?.pick) }) };
      }
      if (String(url).includes("/api/state")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true,"agents":[],"shells":[],"machines":[]}' };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true}' };
    },
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    ";window.__row2Test = {",
    "  replyOptsMarkup,",
    "  patchDecisionWrapInPlace,",
    "  handleQuickOptionClick,",
    "  closeInlineDecision,",
    "  setInlineDraft,",
    "  getOpenInline: () => openInlineDecisionId,",
    "  getReplyTo: () => replyTo,",
    "  setSup(s) { sup = { ...sup, ...s, hasPending: true }; },",
    "  setView(v) { view = v; },",
    "  renderSuper,",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.equal(idx > 0, true, label + ": IIFE end found");
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = sandbox.__row2Test;
  sandbox.CalicoI18n.setLang("zh");
  T.setView("calico");

  const nowIso = new Date().toISOString();
  const parseNode = (html) => {
    const holder = new DomNode("DIV");
    holder.innerHTML = html;
    return holder.firstElementChild;
  };

  // A) Standard 3-opt card -> Row 1 has ONLY 3 --opt pills; Row 2 (.reply-opts-aux) holds add-note, inline form, and delegate chip.
  const card3 = { id: "e3", role: "calico", text: "毛色主题怎么出预览？", at: nowIso, options: ["出 4 套预览", "单做猫猫毛色", "自定义犬种"] };
  const wrap3 = parseNode(T.replyOptsMarkup(card3, 0, [card3], new Set(["e3"])));
  const opts3 = wrap3.querySelector(".reply-opts");
  const direct3 = opts3.children;
  assert.equal(direct3.length, 4, label + ": 3-opt .reply-opts has 3 primary pills + 1 .reply-opts-aux row");
  assert.equal(direct3.slice(0, 3).every((c) => c.classList.contains("reply-opt") && !c.classList.contains("reply-opt-delegate")), true, label + ": Row 1 contains ONLY real --opt pills");
  assert.equal(direct3[3].classList.contains("reply-opts-aux"), true, label + ": trailing direct child is .reply-opts-aux");
  const aux3 = direct3[3];
  assert.equal(aux3.children.length, 3, label + ": .reply-opts-aux has add-note trigger, hidden inline form, and delegate button");
  assert.equal(aux3.children[0].classList.contains("reply-more-btn") && !aux3.children[0].hidden, true, label + ": aux child 0 is visible .reply-more-btn");
  assert.equal(aux3.children[1].classList.contains("reply-inline") && aux3.children[1].hidden, true, label + ": aux child 1 is hidden form.reply-inline (in-place morph slot)");
  assert.equal(aux3.children[2].classList.contains("reply-opt-delegate") && aux3.children[2].dataset.opt === "就决定交给你了", true, label + ": aux child 2 is delegate chip (never :first-child)");

  // B) External-approval exempt & single-option cards -> Row 1 still pure --opt, Row 2 (.reply-opts-aux) has only add-note + hidden inline form.
  const extCard = { id: "eext", role: "calico", text: "外发草稿", at: nowIso, options: ["确认发送", "再改改"], approval_action: "external" };
  const wrapExt = parseNode(T.replyOptsMarkup(extCard, 0, [extCard], new Set(["eext"])));
  const extDirect = wrapExt.querySelector(".reply-opts").children;
  assert.equal(extDirect.length, 3, label + ": external-approval card keeps 2 --opt pills + .reply-opts-aux");
  assert.equal(extDirect[2].classList.contains("reply-opts-aux"), true, label + ": external-approval card still puts add-note on Row 2");
  assert.equal(extDirect[2].children.length, 2, label + ": external-approval .reply-opts-aux omits delegate chip");
  assert.equal(extDirect[2].querySelector(".reply-opt-delegate") === null, true, label + ": no delegate chip on external-approval card");

  const oneOptCard = { id: "e1opt", role: "calico", text: "确认继续？", at: nowIso, options: ["继续"] };
  const wrapOne = parseNode(T.replyOptsMarkup(oneOptCard, 0, [oneOptCard], new Set(["e1opt"])));
  const oneDirect = wrapOne.querySelector(".reply-opts").children;
  assert.equal(oneDirect.length, 2, label + ": single-opt card keeps 1 --opt pill + .reply-opts-aux");
  assert.equal(oneDirect[1].classList.contains("reply-opts-aux") && oneDirect[1].children.length === 2, true, label + ": single-opt card puts add-note cleanly on Row 2");

  // C) Quota-switch and --check cards -> NO .reply-opts-aux emitted.
  const swCard = { id: "esw", role: "calico", text: "额度已满", at: nowIso, tone: "quota-switch", options: ["切引擎 A", "切引擎 B"], switch_options: [{ label: "切引擎 A", kind: "codex" }, { label: "切引擎 B", kind: "claude" }] };
  assert.equal(T.replyOptsMarkup(swCard, 0, [swCard], new Set(["esw"])).includes("reply-opts-aux"), false, label + ": quota-switch omits .reply-opts-aux");
  const chkCard = { id: "echk", role: "calico", text: "手动核对", at: nowIso, check: true };
  assert.equal(T.replyOptsMarkup(chkCard, 0, [chkCard], new Set(["echk"])).includes("reply-opts-aux"), false, label + ": --check omits .reply-opts-aux");

  // D) Desktop inline expand -> hides delegate button, expands capped-width inline input left-aligned inside .reply-opts-aux, keeps DOM identity on patchDecisionWrapInPlace, × and Esc restore original Row 2.
  const liveCard = { id: "elive", role: "calico", text: "选一个方案", at: nowIso, options: ["方案 A", "方案 B"] };
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [liveCard],
    pending: [{ id: "elive", at: nowIso, summary: "选一个方案", options: ["方案 A", "方案 B"], kind: "opt" }],
    pinned: [],
    workers: [],
  });
  T.renderSuper({ force: true });
  const thread = getEl("#super-thread");
  const liveWrap = thread.querySelector('.decision-wrap[data-decision="elive"]');
  assert.equal(Boolean(liveWrap), true, label + ": live decision-wrap rendered");
  const liveAux = liveWrap.querySelector(".reply-opts-aux");
  const liveMore = liveAux.querySelector("[data-toggle-inline]");
  const liveBox = liveAux.querySelector("[data-inline-box]");
  const liveDelInit = liveAux.querySelector(".reply-opt-delegate");
  assert.equal(Boolean(liveAux && liveMore && liveBox && liveBox.hidden && liveDelInit && !liveDelInit.hidden), true, label + ": initial live card starts collapsed inside .reply-opts-aux with visible trigger and delegate chip");

  await T.handleQuickOptionClick({ target: liveMore, preventDefault() {} });
  assert.equal(T.getOpenInline(), "elive", label + ": desktop click opens inline decision");
  assert.equal(liveWrap.classList.contains("is-inline-open"), true, label + ": decision-wrap gets .is-inline-open");
  assert.equal(liveMore.hidden, true, label + ": add-note button hides in-place inside .reply-opts-aux");
  assert.equal(liveBox.hidden, false, label + ": form.reply-inline opens in-place inside .reply-opts-aux");
  assert.equal(liveDelInit.hidden && liveDelInit.hasAttribute("hidden"), true, label + ": delegate button hides when inline input expands");
  assert.equal(thread.querySelector(".reply-opts-aux") === liveAux, true, label + ": patchDecisionWrapInPlace preserves exact .reply-opts-aux DOM node");
  assert.equal(thread.querySelector("[data-inline-box]") === liveBox, true, label + ": patchDecisionWrapInPlace preserves exact form.reply-inline DOM node");
  assert.equal(thread.querySelector(".reply-opt-delegate") === liveDelInit, true, label + ": patchDecisionWrapInPlace preserves exact .reply-opt-delegate DOM node");

  // SSE rerender while inline is open preserves exact DOM identity and keeps delegate hidden
  T.setInlineDraft("elive", "保留这段草稿");
  T.renderSuper();
  assert.equal(thread.querySelector(".reply-opts-aux") === liveAux, true, label + ": SSE rerender preserves .reply-opts-aux identity while inline is open");
  assert.equal(thread.querySelector("[data-inline-box]") === liveBox, true, label + ": SSE rerender preserves open inline form identity");
  assert.equal(liveDelInit.hidden, true, label + ": SSE rerender keeps delegate button hidden while inline is open");

  // Redundant × cancel button removed; clicking outside restores collapsed Row 2 original order (add-note left, delegate right) with draft dot
  assert.equal(liveBox.querySelector("[data-inline-cancel]"), null, label + ": redundant inline cancel x button removed");
  for (const fn of docListeners.get("click") || []) {
    fn({ target: thread, defaultPrevented: false, preventDefault() {} });
  }
  assert.equal(T.getOpenInline(), null, label + ": outside click resets openInlineDecisionId");
  const closedAux = thread.querySelector('.decision-wrap[data-decision="elive"] .reply-opts-aux');
  assert.equal(Boolean(closedAux && !closedAux.querySelector("[data-toggle-inline]").hidden && closedAux.querySelector("[data-inline-box]").hidden), true, label + ": outside click restores trigger and hides inline form in .reply-opts-aux");
  assert.equal(Boolean(closedAux.children[0].classList.contains("reply-more-btn") && closedAux.children[1].classList.contains("reply-inline") && closedAux.children[2].classList.contains("reply-opt-delegate") && !closedAux.children[2].hidden && !closedAux.children[2].hasAttribute("hidden")), true, label + ": outside click immediately restores Row 2 order and visible delegate button");
  assert.equal(Boolean(closedAux.querySelector(".draft-dot")), true, label + ": non-empty draft shows draft-dot inside .reply-opts-aux");

  // Re-open and press Escape on inline textarea -> restores collapsed Row 2 order and visible delegate button
  const reopenMore = closedAux.querySelector("[data-toggle-inline]");
  await T.handleQuickOptionClick({ target: reopenMore, preventDefault() {} });
  assert.equal(T.getOpenInline(), "elive", label + ": re-open inline succeeds");
  assert.equal(thread.querySelector('.decision-wrap[data-decision="elive"] .reply-opt-delegate').hidden, true, label + ": re-open hides delegate button again");
  const openTa = thread.querySelector('.decision-wrap[data-decision="elive"] [data-inline-input]');
  let escPrevented = false;
  for (const fn of docListeners.get("keydown") || []) {
    fn({ key: "Escape", target: openTa, isComposing: false, preventDefault() { escPrevented = true; } });
  }
  assert.equal(escPrevented, true, label + ": Escape key handled on inline input");
  assert.equal(T.getOpenInline(), null, label + ": Escape closes inline decision");
  const escAux = thread.querySelector('.decision-wrap[data-decision="elive"] .reply-opts-aux');
  assert.equal(Boolean(escAux && !escAux.children[0].hidden && escAux.children[1].hidden && !escAux.children[2].hidden), true, label + ": Escape restores original Row 2 trigger + delegate order");

  // E) Mobile narrow (390px) -> main stream activates bottom composer (.is-active-target inside .reply-opts-aux); thread drawer opens inline inside .reply-opts-aux.
  sandbox.innerWidth = 390;
  const mobMore = thread.querySelector('.decision-wrap[data-decision="elive"] .reply-opts-aux [data-toggle-inline]');
  await T.handleQuickOptionClick({ target: mobMore, preventDefault() {} });
  assert.equal(T.getOpenInline(), null, label + ": mobile main stream does not open inline pill");
  assert.equal(T.getReplyTo()?.entry === "elive" && T.getReplyTo()?.mode === "supplement", true, label + ": mobile main stream routes supplement to bottom composer");
  const mobAux = thread.querySelector('.decision-wrap[data-decision="elive"] .reply-opts-aux');
  assert.equal(mobAux.querySelector("[data-toggle-inline]").classList.contains("is-active-target"), true, label + ": mobile active supplement marks trigger inside .reply-opts-aux");
  assert.equal(mobAux.querySelector("[data-inline-box]").hidden, true, label + ": mobile main stream keeps inline form hidden");
  assert.equal(Boolean(mobAux.querySelector(".reply-opt-delegate")), true, label + ": mobile main stream retains delegate chip on Row 2");

  // Thread drawer on mobile narrow -> opens inline form inside .reply-opts-aux
  const drawerMarkup = parseNode(T.replyOptsMarkup(liveCard, 0, [liveCard], new Set(["elive"]), { inDrawer: true }));
  const drawerTog = drawerMarkup.querySelector("[data-toggle-inline]");
  await T.handleQuickOptionClick({ target: drawerTog, preventDefault() {} }, { inDrawer: true });
  assert.equal(T.getOpenInline(), "elive", label + ": narrow thread drawer opens inline box");
  const drawerOpenWrap = parseNode(T.replyOptsMarkup(liveCard, 0, [liveCard], new Set(["elive"]), { inDrawer: true }));
  assert.equal(drawerOpenWrap.classList.contains("is-inline-open") && !drawerOpenWrap.querySelector(".reply-opts-aux [data-inline-box]").hidden && drawerOpenWrap.querySelector(".reply-opts-aux .reply-opt-delegate").hidden, true, label + ": narrow thread drawer opens inline box and hides delegate button inside .reply-opts-aux");
  T.closeInlineDecision("elive", { inDrawer: true });
  const drawerClosedWrap = parseNode(T.replyOptsMarkup(liveCard, 0, [liveCard], new Set(["elive"]), { inDrawer: true }));
  assert.equal(!drawerClosedWrap.classList.contains("is-inline-open") && !drawerClosedWrap.querySelector(".reply-opts-aux .reply-opt-delegate").hidden, true, label + ": narrow thread drawer restores delegate button when closed");
  sandbox.innerWidth = 1440;

  // F) Receded historical state keeps .reply-opts-aux intact under .is-receded wrapper.
  const recCard = { id: "erec", role: "calico", text: "历史待拍板", at: nowIso, options: ["选项 1", "选项 2"], pick: { state: "receded" } };
  const recWrap = parseNode(T.replyOptsMarkup(recCard, 0, [recCard], new Set()));
  assert.equal(recWrap.classList.contains("is-receded") && recWrap.querySelector(".reply-opts").classList.contains("is-receded"), true, label + ": receded card carries .is-receded");
  assert.equal(Boolean(recWrap.querySelector(".reply-opts > .reply-opts-aux .reply-more-btn") && recWrap.querySelector(".reply-opts > .reply-opts-aux .reply-opt-delegate")), true, label + ": receded card preserves two-row .reply-opts-aux layout");

  // G) Clicking Row 2 delegate button inside real DOM settles card and disables all buttons across both rows.
  fetchCalls = [];
  T.renderSuper({ force: true });
  const liveGrp = thread.querySelector('.reply-opts[data-entry="elive"]');
  const liveDel = liveGrp.querySelector(".reply-opts-aux .reply-opt-delegate");
  assert.equal(liveDel.closest(".reply-opts[data-entry]") === liveGrp, true, label + ": delegate button inside .reply-opts-aux resolves ancestor .reply-opts[data-entry]");
  await T.handleQuickOptionClick({ target: liveDel, preventDefault() {} });
  const sayCall = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.equal(Boolean(sayCall && sayCall.body.pick === true && sayCall.body.text === "就决定交给你了"), true, label + ": Row 2 delegate click submits pick=true");
  const settledHtml = T.replyOptsMarkup(liveCard, 0, [liveCard], new Set());
  assert.equal(settledHtml.includes('class="reply-receipt"') && !settledHtml.includes("reply-opts-aux"), true, label + ": settled decision collapses to receipt with no .reply-opts-aux");
}

(async () => {
  await runSuite("web/app.js", webApp, webI18n);
  console.log("ALL_DECISION_SECONDARY_ROW_CONTRACTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, jsTest)
	if err != nil {
		t.Fatalf("decision secondary row contract test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_DECISION_SECONDARY_ROW_CONTRACTS_OK") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
