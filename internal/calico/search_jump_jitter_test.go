package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchJumpJitterFixesJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require(path.resolve(process.argv[1], "scripts/web-bundle.cjs"));

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// Keep the containment contracts. The cases below check the jump and toggle behavior.
{
  const label = "web/app.css", css = bundle.readWebAppCSS(rootDir);
  assert.equal(/#super-thread[^{]*\{[^}]*content-visibility:\s*auto/s.test(css), false, label + ": #super-thread must not use content-visibility: auto");
  assert.doesNotMatch(css, /#super-thread[^{]*\{[^}]*contain-intrinsic-size\s*:/, label + ": main chat has no estimated intrinsic size");
  for (const row of [".say", ".mine", ".event"]) {
    const selector = "#super-thread > " + row;
    assert.ok(css.split("}").some((rule) =>
      rule.includes(selector) && /\bcontain\s*:[^;}]*\blayout\b[^;}]*\bstyle\b/.test(rule)),
    label + ": " + row + " keeps layout and style containment");
  }
  assert.match(css, /#super-thread\s*>\s*\.is-layout-parked\s*\{[^}]*content-visibility:\s*hidden/, label + ": drawer glides can park offscreen rows");
}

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

function createHarness(label, appSrc) {
  let fakeNow = 10000;
  // The page's clock is the fake one too: a slow machine must not expire its cues.
  const epoch = Date.now();
  class FakeDate extends Date {
    constructor(...args) { super(...(args.length ? args : [FakeDate.now()])); }
    static now() { return epoch + fakeNow; }
  }
  let timerSeq = 1;
  const timers = new Map();
  let rafSeq = 1;
  const rafQueue = [];

  class TextNode {
    constructor(text) {
      this.nodeType = 3;
      this.textContent = String(text ?? "");
      Object.defineProperty(this, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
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
      this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + this.tagName + "#" + (this.id || "") + ">";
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
      this.scrollLeft = 0;
      this.clientWidth = 900;
      this.clientHeight = 760;
      this.offsetWidth = 900;
      this.offsetHeight = 760;
      this.offsetParent = {};
      this.isConnected = true;
      this._rect = null;
      this._styleProps = new Map();
      this._scrollToCalls = [];
      this._scrollTopWrites = [];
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
        get(_, prop) { return typeof prop === "string" ? self._attrs.get(camelToDataAttr(prop)) : undefined; },
        set(_, prop, val) { self._attrs.set(camelToDataAttr(prop), String(val)); return true; },
        deleteProperty(_, prop) { self._attrs.delete(camelToDataAttr(prop)); return true; },
      });
      if (id) this.setAttribute("id", id);
    }
    get scrollTop() { return this._scrollTop; }
    set scrollTop(v) {
      const maxTop = Math.max(0, this.scrollHeight - this.clientHeight);
      const next = Math.max(0, Math.min(maxTop, Number(v) || 0));
      this._scrollTopWrites.push({ from: this._scrollTop, to: next });
      this._scrollTop = next;
    }
    get scrollHeight() { return typeof this._scrollHeightFn === "function" ? this._scrollHeightFn() : this._scrollHeight; }
    set scrollHeight(v) { this._scrollHeight = Number(v) || 0; }
    scrollTo(opts) {
      const rec = opts && typeof opts === "object"
        ? { top: Number(opts.top) || 0, behavior: opts.behavior || "auto" }
        : { top: Number(opts) || 0, behavior: "auto" };
      this._scrollToCalls.push(rec);
      this.scrollTop = rec.top;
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
      if (kl === "open") { this.open = true; return; }
      this._attrs.set(kl, String(v));
    }
    getAttribute(k) {
      const kl = String(k).toLowerCase();
      if (kl === "class") return this.className || null;
      if (kl === "hidden") return this.hidden ? "" : null;
      if (kl === "open") return this.open ? "" : null;
      return this._attrs.has(kl) ? this._attrs.get(kl) : null;
    }
    hasAttribute(k) { return this.getAttribute(k) !== null; }
    removeAttribute(k) {
      const kl = String(k).toLowerCase();
      if (kl === "hidden") { this.hidden = false; return; }
      if (kl === "open") { this.open = false; return; }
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
    contains(other) {
      let cur = other;
      while (cur) { if (cur === this) return true; cur = cur.parentNode; }
      return false;
    }
    get textContent() { return this.childNodes.map((n) => n.textContent).join(""); }
    set textContent(v) {
      for (const c of this.childNodes) c.parentNode = null;
      this.childNodes = [];
      const s = String(v ?? "");
      if (s) this.appendChild(new TextNode(s));
    }
    get innerHTML() { return this.childNodes.map((n) => n.outerHTML).join(""); }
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
      if (this.open) attrs += " open";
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
    focus() { doc.activeElement = this; }
    blur() { if (doc.activeElement === this) doc.activeElement = doc.body; }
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
          node.setAttribute(am[1], unescAttr(am[2] ?? am[3] ?? am[4] ?? ""));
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

  for (const id of [
    "login", "super-composer", "super-input", "super-jump", "super-jump-badge",
    "pending-wrap", "pending-bar", "pending-list", "router-kind", "router-status",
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

  const extraShiftAbove = { px: 0, beforeIdNum: 0 };
  const rowMessages = new WeakMap();
  function findRowMsg(row) {
    if (row._attrs?.has("data-id")) return row;
    const cached = rowMessages.get(row);
    if (cached && row.contains(cached)) return cached;
    const msg = row.querySelector(".msg[data-id], .event[data-id]");
    if (msg) rowMessages.set(row, msg);
    return msg;
  }
  function computeLayout() {
    const rows = superThread.children;
    let y = 32;
    const map = new Map();
    for (const row of rows) {
      const msg = findRowMsg(row);
      const id = msg ? (msg._attrs.get("data-id") || "") : "";
      const n = id.charCodeAt(0) === 101 ? Number(id.slice(1)) || 0 : 0;
      const h = 80 + Math.max(0, (msg?.textContent?.length || 0) - 120) / 4;
      const shift = (extraShiftAbove.beforeIdNum > 0 && n >= extraShiftAbove.beforeIdNum) ? extraShiftAbove.px : 0;
      if (msg) map.set(msg, { y: y + shift, h });
      y += h + 28;
    }
    return { totalH: Math.max(scroller.clientHeight, y + extraShiftAbove.px + 24), map };
  }
  scroller._scrollHeightFn = () => computeLayout().totalH;
  scroller._rect = () => ({ top: 60, bottom: 60 + scroller.clientHeight, left: 0, right: scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });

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
    height: 760, width: 900, offsetTop: 0, scale: 1,
    addEventListener(t, fn) { if (!vvListeners.has(t)) vvListeners.set(t, new Set()); vvListeners.get(t).add(fn); },
    removeEventListener(t, fn) { vvListeners.get(t)?.delete(fn); },
    dispatchEvent(ev) { for (const fn of [...(vvListeners.get(ev.type) || [])]) fn(ev); },
  };

  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, due: fakeNow + Math.max(0, Number(ms) || 0) });
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const flushTimers = (ms = 0) => {
    const target = fakeNow + ms;
    for (let guard = 0; guard < 100; guard++) {
      const next = [...timers.values()].filter((t) => t.due <= target).sort((a, b) => a.due - b.due || a.id - b.id)[0];
      if (!next) break;
      timers.delete(next.id);
      fakeNow = Math.max(fakeNow, next.due);
      next.fn();
    }
    fakeNow = target;
  };
  const flushOneRAF = (dt = 16) => {
    fakeNow += dt;
    const batch = rafQueue.splice(0, rafQueue.length);
    for (const item of batch) if (!item.canceled) item.fn(fakeNow);
    return batch.filter((x) => !x.canceled).length;
  };

  const dbEntries = [];
  for (let i = 1; i <= 400; i++) {
    dbEntries.push({
      id: "e" + i,
      role: i % 2 === 0 ? "calico" : "user",
      text: "msg #" + i,
      at: new Date(Date.UTC(2026, 10, 26, 10, Math.floor(i / 60), i % 60)).toISOString(),
    });
  }

  const ctx = vm.createContext({
    console,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 0,
    clearInterval: () => {},
    queueMicrotask,
    Date: FakeDate, Math, Number, String, Boolean, Array, Object, Map, Set, WeakMap, WeakSet, RegExp, Error, Promise, JSON, URLSearchParams,
    performance: { now: () => fakeNow },
    encodeURIComponent, decodeURIComponent, btoa, atob, AbortController, Event,
    CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => false },
    Element: DomNode,
    HTMLDialogElement: { prototype: {} },
    EventSource: class {
      listeners = new Map();
      addEventListener(type, fn) { this.listeners.set(type, fn); }
      emit(type, payload) { this.listeners.get(type)({ data: JSON.stringify(payload) }); }
      close() {}
    },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: FakeRO,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    crypto: { randomUUID: () => "uuid-jitter-test" },
    navigator: { platform: "MacIntel", userAgent: "Chrome", maxTouchPoints: 0, clipboard: null },
    localStorage: { _m: new Map(), getItem(k) { return this._m.get(k) ?? null; }, setItem(k, v) { this._m.set(k, String(v)); }, removeItem(k) { this._m.delete(k); } },
    location: { href: "https://example.test/#/calico", origin: "https://example.test", hash: "#/calico", search: "", pathname: "/", hostname: "example.test" },
    history: { state: { calicoIdx: 0 }, replaceState: () => {}, pushState: () => {}, back: () => {} },
    innerWidth: 1440,
    innerHeight: 900,
    visualViewport: fakeVV,
    onscrollend: null,
    document: doc,
    // IMPORTANT: reduced-motion is FALSE so full non-reduced jump + fold-reveal paths execute!
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => {},
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
    cancelAnimationFrame: (id) => { for (const item of rafQueue) if (item.id === id) item.canceled = true; },
    fetch: async (url) => {
      const u = String(url);
      if (u.startsWith("/api/super/earlier")) {
        const sp = new URLSearchParams(u.split("?")[1] || "");
        const anchor = Number((sp.get("anchor") || "").replace(/^e/, "")) || 0;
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
        const before = sp.get("before");
        if (before) {
          const end = dbEntries.findIndex((e) => e.id === before);
          const start = Math.max(0, end - 20);
          return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ entries: dbEntries.slice(start, end), has_older: start > 0 }) };
        }
      }
      return { ok: true, status: 200, headers: { get: () => null }, json: async () => ({ ok: true, router: { status: "idle" }, entries: [], workers: [], pending: [], pinned: [], agents: [], shells: [], machines: [], hubs: [] }) };
    },
  });
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInContext(i18nSrc, ctx);

  const hook = [
    "  window.__T = {",
    "    resetHistory: (entries, earlier) => { anchorWin = null; tdEntries = []; older = []; olderMore = null; olderBusy = false; newerBusy = false; invalidateEntryCaches(); cancelActiveJump(); sup = normSup({ router: { status: 'idle' }, entries, earlier, workers: [], pending: [], pinned: [] }, { skipSpill: true }); renderSuper({ force: true, scrollBottom: true }); },",
    "    setView: (v) => { view = v; },",
    "    jumpToEntry: (...a) => jumpToEntry(...a),",
    "    loadOlder: () => loadOlder(),",
    "    getOlderRecheckRAF: () => olderRecheckRAF,",
    "    measureJumpTargetTop: (el) => measureJumpTargetTop(viewScroller('calico'), el),",
    "    getActiveJump: () => activeJump,",
    "    setActiveJump: (v) => { activeJump = v; },",
    "    cancelActiveJump: () => cancelActiveJump(),",
    "    ScrollController,",
    "    syncCalicoResizeBaseline, setVH,",
    "    markUnreadAnchorApplied: () => { unreadAnchorApplied = true; },",
    "    startEvents: () => { connect(); return liveEv; },",
    "    hydrateDetails,",
    "    getRichBlockKey,",
    "    setRichUiState,",
    "    setDetailsOpenProgrammatic,",
    "    consumeProgrammaticToggle,",
    "    scrollExpandedFoldIntoView,",
    "    cancelFoldRevealScroll,",
    "    bindLazyToolRuns,",
    "  };",
  ].join("\n");
  const marker = "  boot();\n})();";
  assert.equal(appSrc.includes(marker), true, label + ": boot marker present");
  vm.runInContext(appSrc.replace(marker, hook + "\n" + marker), ctx);

  return {
    T: ctx.__T, ctx, doc, appEl, vCalico, scroller, superThread, DomNode, dbEntries,
    extraShiftAbove, roInstances, fakeVV, timers, rafQueue,
    flushTimers, flushOneRAF,
  };
}

async function flushMicrotasks(n = 6) {
  for (let i = 0; i < n; i++) await Promise.resolve();
}

async function runSuite(label, appSrc) {
  const H = createHarness(label, appSrc);
  const { T, doc, scroller, superThread, DomNode, dbEntries, extraShiftAbove, roInstances, fakeVV, timers, flushTimers, flushOneRAF } = H;
  T.setView("calico");

  const centerDelta = (id) => {
    const el = doc.querySelector('#v-calico .msg[data-id="' + id + '"]');
    assert.equal(!!el, true, label + ": expected DOM node for " + id);
    const sr = scroller.getBoundingClientRect(), mr = el.getBoundingClientRect();
    return (mr.top + mr.height / 2) - (sr.top + sr.height / 2);
  };

  // ── Case 1: switchedWindow lands directly via behavior:"auto" with zero -120px reverse pre-offset and zero smooth scroll ──
  T.resetHistory(dbEntries.slice(200), true);
  flushOneRAF();
  scroller._scrollToCalls.length = 0;
  scroller._scrollTopWrites.length = 0;

  let jumpDone = false;
  const jumpP = T.jumpToEntry("e120").then(() => { jumpDone = true; });
  await flushMicrotasks(12);
  // After loadAnchorWindow renders e120 and calls sc.scrollTo({ top: want0, behavior: "auto" }),
  // jumpToEntry waits 1 rAF (non-reduced motion) before frame-1 micro-adjust + flash + beginJumpSettle.
  assert.equal(jumpDone, false, label + ": non-reduced switchedWindow awaits 1 rAF before settle");
  assert.equal(scroller._scrollToCalls.length, 1, label + ": switchedWindow issues exactly 1 direct scrollTo before frame-1 rAF");
  assert.equal(scroller._scrollToCalls[0].behavior, "auto", label + ": direct landing uses behavior=auto (no smooth glide)");
  assert.equal(Math.abs(centerDelta("e120")) <= 2, true, label + ": initial direct landing already centered within 2px (no -120px back-offset), delta=" + centerDelta("e120"));

  // Simulate a +28px post-render layout shift before frame 1 -> frame-1 rAF micro-adjusts once via behavior:"auto"
  extraShiftAbove.beforeIdNum = 120;
  extraShiftAbove.px = 28;
  flushOneRAF();
  await jumpP;
  assert.equal(jumpDone, true, label + ": switchedWindow jump finishes right after frame-1 rAF");
  assert.equal(scroller._scrollToCalls.every((c) => c.behavior === "auto"), true, label + ": switchedWindow NEVER calls smooth scrollTo");
  assert.equal(scroller._scrollToCalls.length, 2, label + ": frame-1 micro-adjust issues 1 additional auto scrollTo");
  assert.equal(Math.abs(centerDelta("e120")) <= 2, true, label + ": frame-1 micro-adjust lands within 2px, delta=" + centerDelta("e120"));
  const el120 = doc.querySelector('#v-calico .msg[data-id="e120"]');
  assert.equal(el120.classList.contains("flash"), true, label + ": .msg.flash provides arrival cue");
  assert.equal(T.getActiveJump()?.phase, "settling", label + ": hands off to beginJumpSettle");

  // Each gesture cancels the jump before the queued landing correction can write.
  for (const ev of [
    { type: "wheel", deltaY: 80 },
    { type: "touchstart", touches: [{ clientY: 200 }] },
    { type: "pointerdown" },
    { type: "scroll" },
  ]) {
    extraShiftAbove.px = 0;
    T.resetHistory(dbEntries.slice(200), true);
    flushOneRAF();
    scroller._scrollToCalls.length = 0;
    const cancelP = T.jumpToEntry("e120");
    await flushMicrotasks(12);
    assert.equal(scroller._scrollToCalls.length, 1, label + ": landed at want0");
    const seq = T.ScrollController.progSeq;
    scroller.dispatchEvent({ type: "scroll" });
    assert.equal(T.getActiveJump()?.seq, seq, label + ": the browser's landing event keeps the jump active");
    const userPos = scroller.scrollTop - 8;
    if (ev.type === "scroll") scroller.scrollTop = userPos;
    scroller.dispatchEvent(ev);
    assert.equal(T.getActiveJump(), null, label + ": " + ev.type + " cancels immediately");
    assert.ok(T.ScrollController.progSeq > seq, label + ": gesture invalidates the old programmatic sequence");
    if (ev.type !== "scroll") scroller.scrollTop = userPos;
    extraShiftAbove.px = 60;
    flushOneRAF();
    await cancelP;
    assert.equal(scroller.scrollTop, userPos, label + ": " + ev.type + " cancels frame-1 position correction");
    if (ev.type === "touchstart") scroller.dispatchEvent({ type: "touchend" });
  }
  extraShiftAbove.px = 0;

  // The history response is already in flight when the user takes control.
  T.resetHistory(dbEntries.slice(200), true);
  flushOneRAF();
  const loadingJump = T.jumpToEntry("e120");
  assert.equal(T.getActiveJump()?.phase, "loading");
  scroller.dispatchEvent({ type: "pointerdown" });
  const topDuringLoad = scroller.scrollTop;
  await loadingJump;
  assert.equal(scroller.scrollTop, topDuringLoad, label + ": canceled history response does not move the viewport");
  assert.equal(superThread.querySelector('.msg[data-id="e120"]'), null, label + ": canceled history response does not replace the visible window");

  // Native smooth scrolling keeps moving independently of the waiting promise.
  const hit225 = superThread.querySelector('.msg[data-id="e225"]');
  scroller.scrollTop = T.measureJumpTargetTop(hit225) - 300;
  const scrollTo = scroller.scrollTo.bind(scroller);
  let nativeTarget = null;
  scroller.scrollTo = (opts) => {
    if (opts.behavior === "smooth") nativeTarget = opts.top;
    else {
      nativeTarget = null;
      scrollTo(opts);
    }
  };
  const glide = T.jumpToEntry("e225");
  assert.ok(nativeTarget !== null && Math.abs(nativeTarget - scroller.scrollTop) > 30,
    label + ": started a same-window native smooth scroll");
  scroller.scrollTop += 30 * Math.sign(nativeTarget - scroller.scrollTop);
  scroller.dispatchEvent({ type: "scroll" });
  assert.equal(T.getActiveJump()?.phase, "scrolling", label + ": native intermediate scroll keeps the jump active");
  const glideTop = scroller.scrollTop;
  scroller.dispatchEvent({ type: "wheel", deltaY: 80 });
  assert.equal(nativeTarget, null, label + ": wheel stops the native animation before returning");
  assert.equal(T.getActiveJump(), null);
  await glide;
  assert.equal(scroller.scrollTop, glideTop, label + ": cancellation leaves the current position intact");
  scroller.scrollTo = scrollTo;

  // Prepend keeps the same visible row at the exact same viewport pixel.
  scroller.scrollTop = 10;
  const firstVisible = () => superThread.querySelector('.msg[data-id="e201"]');
  const anchorTop = firstVisible().getBoundingClientRect().top;
  assert.equal(await T.loadOlder(), true);
  assert.ok(superThread.querySelector('.msg[data-id="e200"]'));
  assert.ok(Math.abs(firstVisible().getBoundingClientRect().top - anchorTop) <= 2,
    label + ": prepend preserves the same message within 2 CSS px");
  const prependFrame = H.rafQueue.find(({ id }) => id === T.getOlderRecheckRAF());
  assert.ok(prependFrame, label + ": top-edge prepend schedules a compositor recheck");
  const prependedSeq = T.ScrollController.progSeq;
  const newerJump = T.jumpToEntry("e260", { expectKbDismiss: true });
  assert.ok(T.ScrollController.progSeq > prependedSeq);
  flushOneRAF();
  await newerJump;
  flushTimers(2700);
  assert.equal(T.getActiveJump(), null, label + ": the newer jump has settled");
  const writesBeforeStale = scroller._scrollTopWrites.length;
  prependFrame.fn();
  assert.equal(scroller._scrollTopWrites.length, writesBeforeStale, label + ": a stale prepend frame cannot overwrite the newer position");

  // A manual scroll inside the near-bottom margin also cancels the queued bottom follow.
  T.resetHistory(dbEntries.slice(200), true);
  const followSeq = T.ScrollController.progSeq;
  scroller.scrollTop -= 8;
  scroller.dispatchEvent({ type: "scroll" });
  assert.ok(T.ScrollController.progSeq > followSeq, label + ": manual scroll supersedes bottom follow within the grace window");
  const stoppedTop = scroller.scrollTop;
  flushOneRAF();
  assert.equal(scroller.scrollTop, stoppedTop, label + ": the queued follow does not snap the viewport back");

  // ── Case 2: _programmaticToggle macrotask race on hydrateDetails + detached fallback + 12c thread folds ──
  extraShiftAbove.beforeIdNum = 0;
  extraShiftAbove.px = 0;
  T.cancelActiveJump();

  const rowWithFold = new DomNode("DIV");
  rowWithFold.className = "say";
  const msgWithFold = new DomNode("DIV");
  msgWithFold.className = "msg assistant";
  msgWithFold.dataset.id = "e999";
  const det = new DomNode("DETAILS");
  det.className = "md-fold";
  det.open = false;
  const sum = new DomNode("SUMMARY");
  sum.textContent = "Fold heading";
  det.appendChild(sum);
  msgWithFold.appendChild(det);
  rowWithFold.appendChild(msgWithFold);
  superThread.appendChild(rowWithFold);
  // Place det below viewport bottom so scrollExpandedFoldIntoView WOULD trigger if not guarded!
  det._rect = () => ({ top: 420, bottom: 980, left: 20, right: 620, width: 600, height: 560 });
  sum._rect = () => ({ top: 420, bottom: 452, left: 20, right: 620, width: 600, height: 32 });

  const foldKey = T.getRichBlockKey(det, "details", "details.md-fold");
  assert.equal(!!foldKey, true, label + ": details fold key resolves");
  T.setRichUiState(foldKey, true);

  // 2a) When det.open already matches wantOpen, hydrateDetails does NOT set _programmaticToggle or arm timer
  det.open = true;
  det._richHydrated = false;
  const timersBeforeNoop = timers.size;
  T.hydrateDetails(msgWithFold);
  assert.equal(!!det._programmaticToggle, false, label + ": no-op hydrateDetails must not set _programmaticToggle when det.open === wantOpen");
  assert.equal(timers.size, timersBeforeNoop, label + ": no-op hydrateDetails must not schedule fallback timer");

  // 2b) When det.open !== wantOpen, _programmaticToggle MUST survive microtasks until macrotask toggle fires!
  det.open = false;
  det._richHydrated = false;
  scroller._foldRevealCancel = null;
  T.hydrateDetails(msgWithFold);
  assert.equal(det.open, true, label + ": hydrateDetails restores det.open=true");
  assert.equal(det._programmaticToggle, true, label + ": _programmaticToggle set synchronously");
  await flushMicrotasks(8);
  assert.equal(det._programmaticToggle, true, label + ": _programmaticToggle MUST survive microtasks (old queueMicrotask race fixed)");
  // Simulate browser macrotask toggle event firing after microtasks
  doc.dispatchEvent({ type: "toggle", target: det });
  assert.equal(det._programmaticToggle, false, label + ": toggle handler consumes and clears _programmaticToggle");
  assert.equal(det._progToggleTimer, 0, label + ": toggle handler cancels setTimeout(0) fallback timer");
  assert.equal(scroller._foldRevealCancel, null, label + ": programmatic toggle must NOT start scrollExpandedFoldIntoView");

  // 2c) Genuine user toggle afterwards (when activeJump === null) DOES start scrollExpandedFoldIntoView
  doc.dispatchEvent({ type: "toggle", target: det });
  assert.equal(typeof scroller._foldRevealCancel, "function", label + ": real user toggle triggers scrollExpandedFoldIntoView");

  // ── Case 3: ScrollController.prepareForJump cancels in-flight fold reveal + !activeJump guards toggle ──
  T.ScrollController.prepareForJump();
  assert.equal(scroller._foldRevealCancel, null, label + ": ScrollController.prepareForJump cancels in-flight fold reveal scroll");

  // While activeJump is active, even a non-programmatic toggle MUST NOT start scrollExpandedFoldIntoView
  T.setActiveJump({ seq: 999, phase: "settling" });
  det._programmaticToggle = false;
  doc.dispatchEvent({ type: "toggle", target: det });
  assert.equal(scroller._foldRevealCancel, null, label + ": global toggle listener guards against activeJump");
  T.setActiveJump(null);

  // 2d) Detached node fallback: setTimeout(..., 0) clears _programmaticToggle when toggle never reaches document
  const detachedDet = new DomNode("DETAILS");
  detachedDet.className = "md-fold";
  detachedDet.isConnected = false;
  detachedDet.open = false;
  assert.equal(T.setDetailsOpenProgrammatic(detachedDet, true), true, label + ": setDetailsOpenProgrammatic returns true on state change");
  assert.equal(detachedDet._programmaticToggle, true, label + ": flag armed on detached node");
  await flushMicrotasks(4);
  assert.equal(detachedDet._programmaticToggle, true, label + ": detached flag survives microtasks");
  flushTimers(0);
  assert.equal(detachedDet._programmaticToggle, false, label + ": setTimeout(0) fallback clears detached _programmaticToggle");

  // 2e) 12c-agent-thread-render bindLazyToolRuns toggle handler consumes _programmaticToggle on .tl-step-det & .compact-sep
  const agentSc = new DomNode("DIV");
  agentSc.className = "viewer";
  agentSc.clientHeight = 760;
  agentSc._rect = () => ({ top: 0, bottom: 760, left: 0, right: 800, width: 800, height: 760 });
  const agentThread = new DomNode("DIV", "wd-thread");
  agentThread.className = "thread";
  agentSc.appendChild(agentThread);
  T.bindLazyToolRuns(agentThread);

  for (const [cls, attrKey, attrVal] of [["tl-step-det", "detStep", "s1"], ["compact-sep", "compactKey", "c1"]]) {
    const d = new DomNode("DETAILS");
    d.className = cls;
    d.dataset[attrKey] = attrVal;
    d.open = false;
    const s = new DomNode("SUMMARY");
    if (cls === "tl-step-det") s.className = "tl-step-sum";
    d.appendChild(s);
    agentThread.appendChild(d);
    d._rect = () => ({ top: 420, bottom: 980, left: 0, right: 600, width: 600, height: 560 });
    s._rect = () => ({ top: 420, bottom: 452, left: 0, right: 600, width: 600, height: 32 });
    agentSc._foldRevealCancel = null;
    T.setDetailsOpenProgrammatic(d, true);
    await flushMicrotasks(4);
    assert.equal(d._programmaticToggle, true, label + ": " + cls + " _programmaticToggle survives microtasks");
    agentThread.dispatchEvent({ type: "toggle", target: d });
    assert.equal(d._programmaticToggle, false, label + ": " + cls + " toggle consumes _programmaticToggle");
    assert.equal(agentSc._foldRevealCancel, null, label + ": " + cls + " programmatic toggle does NOT scroll fold into view");
  }
  rowWithFold.remove();

  // ── Case 4: beginJumpSettle oscillation damping & cap (<= 6), while preserving legitimate viewport resize ──
  // 4a) Consecutive reverse-sign oscillation (+40 then -36) stops immediately without chasing micro-jitter
  T.resetHistory(dbEntries.slice(200), true);
  flushOneRAF();
  const jOsc = T.jumpToEntry("e120");
  await flushMicrotasks(12);
  flushOneRAF(); // finish frame-1 rAF of switchedWindow
  await jOsc;
  assert.equal(T.getActiveJump()?.phase, "settling", label + ": 4a entered settling");
  flushOneRAF(); // initial settle check (drift=0)
  flushOneRAF(); // second initial settle check (drift=0)
  const oscRo = roInstances[roInstances.length - 1];
  assert.equal(oscRo.disconnected, false, label + ": 4a settle RO active");

  scroller._scrollTopWrites.length = 0;
  extraShiftAbove.beforeIdNum = 120;
  extraShiftAbove.px = 40; // Frame 1: +40px
  oscRo.trigger(superThread);
  flushOneRAF();
  assert.equal(scroller._scrollTopWrites.length, 1, label + ": 4a applies correction #1 (+40px)");
  assert.equal(T.getActiveJump() !== null, true, label + ": 4a still settling after monotonic correction #1");

  extraShiftAbove.px = 4; // Frame 2: -36px opposite sign!
  flushOneRAF();
  assert.equal(scroller._scrollTopWrites.length, 1, label + ": 4a damps opposite-sign reversal without writing reverse bounce");
  assert.equal(T.getActiveJump(), null, label + ": 4a terminates activeJump immediately instead of spinning to hardCapAt");
  assert.equal(oscRo.disconnected, true, label + ": 4a disconnects ResizeObserver upon damping");

  // 4b) Monotonic micro-drift cap (at most 6 corrections, then stops cleanly)
  extraShiftAbove.beforeIdNum = 0;
  extraShiftAbove.px = 0;
  T.resetHistory(dbEntries.slice(200), true);
  flushOneRAF();
  const jCap = T.jumpToEntry("e120");
  await flushMicrotasks(12);
  flushOneRAF();
  await jCap;
  flushOneRAF();
  flushOneRAF();
  const capRo = roInstances[roInstances.length - 1];
  scroller._scrollTopWrites.length = 0;
  extraShiftAbove.beforeIdNum = 120;
  for (let step = 1; step <= 10; step++) {
    extraShiftAbove.px = step * 15;
    if (step === 1) capRo.trigger(superThread);
    flushOneRAF();
  }
  assert.equal(scroller._scrollTopWrites.length, 6, label + ": 4b caps monotonic settle corrections at 6");
  assert.equal(T.getActiveJump(), null, label + ": 4b terminates activeJump after exceeding correction cap");
  assert.equal(capRo.disconnected, true, label + ": 4b disconnects ResizeObserver after cap");

  // 4c) Legitimate viewport height growth (e.g. iPad keyboard dismiss) after earlier shift still re-centers accurately
  extraShiftAbove.beforeIdNum = 0;
  extraShiftAbove.px = 0;
  scroller.clientHeight = 460;
  fakeVV.height = 460;
  T.resetHistory(dbEntries.slice(200), true);
  flushOneRAF();
  const jKb = T.jumpToEntry("e120", { expectKbDismiss: true });
  await flushMicrotasks(12);
  flushOneRAF();
  await jKb;
  flushOneRAF();
  flushOneRAF();
  const kbRo = roInstances[roInstances.length - 1];
  extraShiftAbove.beforeIdNum = 120;
  extraShiftAbove.px = 60;
  kbRo.trigger(superThread);
  flushOneRAF();
  flushOneRAF();
  assert.equal(Math.abs(centerDelta("e120")) <= 2, true, label + ": 4c centered after initial +60px shift");
  // Now keyboard dismisses (clientHeight 460 -> 760), shifting desired scrollTop in opposite direction!
  scroller.clientHeight = 760;
  fakeVV.height = 760;
  fakeVV.dispatchEvent({ type: "resize" });
  kbRo.trigger(scroller);
  flushOneRAF();
  assert.equal(Math.abs(centerDelta("e120")) <= 2, true, label + ": 4c viewport resize resets damping and re-centers within 2px, delta=" + centerDelta("e120"));
}

function runGeometrySuite(label, appSrc) {
  const H = createHarness(label, appSrc);
  const { T, ctx, doc, appEl, vCalico, scroller, superThread, dbEntries, extraShiftAbove, roInstances, fakeVV, flushOneRAF } = H;
  T.setView("calico");
  const entries = dbEntries.slice(200, 240);
  const msg = (id) => superThread.querySelector('.msg[data-id="' + id + '"]');
  const offset = (id) => msg(id).getBoundingClientRect().top - scroller.getBoundingClientRect().top;
  const tailGap = () => scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
  const checkOffset = (actual, expected, step) => {
    assert.ok(Math.abs(actual - expected) <= 2, label + ": " + step + " drifted " + (actual - expected) + " CSS px");
  };
  const resize = (el) => {
    for (const observer of roInstances) observer.trigger(el);
  };
  const writes = scroller._scrollTopWrites;
  const writeTop = T.ScrollController.writeTop.bind(T.ScrollController);
  let controllerWrites = 0;
  T.ScrollController.writeTop = (el, ...args) => {
    if (el === scroller) controllerWrites++;
    return writeTop(el, ...args);
  };

  T.resetHistory(entries, false);
  flushOneRAF();
  T.markUnreadAnchorApplied();
  const events = T.startEvents();
  const grow = (list, id, text) => list.map((entry) => entry.id === id ? { ...entry, text } : entry);
  const emit = (entries) => events.emit("super", { router: { status: "idle" }, entries, workers: [], pending: [], pinned: [] });

  // A live update grows above a reading anchor. An image has already increased
  // intrinsic height in that frame, with its observer notification still pending.
  scroller.scrollTop += offset("e218") + 4;
  scroller.dispatchEvent({ type: "wheel", deltaY: -40 });
  T.syncCalicoResizeBaseline();
  const before = offset("e218");
  const first = grow(entries, "e206", "A longer line in the same message. ".repeat(20));
  extraShiftAbove.beforeIdNum = 218;
  extraShiftAbove.px = 85;
  const heightBefore = scroller.scrollHeight;
  const writesBefore = writes.length;
  const controllerBefore = controllerWrites;
  emit(first);
  flushOneRAF();
  assert.ok(scroller.scrollHeight > heightBefore + 100, label + ": SSE changes the height of the existing row");
  checkOffset(offset("e218"), before, "SSE re-render combined with pending media growth");
  resize(superThread);
  checkOffset(offset("e218"), before, "late content observer");
  assert.equal(writes.length - writesBefore, 1, label + ": the observer does not apply a second correction");

  // Viewport and transcript notifications can arrive in either order.
  for (const order of [[superThread, scroller], [scroller, superThread]]) {
    scroller.clientWidth -= 44;
    scroller.clientHeight -= 32;
    extraShiftAbove.px += 138;
    for (const el of order) {
      resize(el);
      checkOffset(offset("e218"), before, "width reflow after resize notification");
    }
    flushOneRAF();
    checkOffset(offset("e218"), before, "width reflow after the next frame");
  }

  // Cancel the deferred width pass before it can take over from a gesture.
  scroller.clientWidth -= 40;
  resize(scroller);
  scroller.dispatchEvent({ type: "wheel", deltaY: -40 });
  scroller.scrollTop -= 40;
  const userOffset = offset("e218");
  flushOneRAF();
  checkOffset(offset("e218"), userOffset, "user scroll supersedes a queued resize correction");

  // Keep the actual tail visible as SSE expands the last row.
  T.resetHistory(first, false);
  flushOneRAF();
  const second = grow(first, "e240", "The same tail message continues. ".repeat(25));
  emit(second);
  flushOneRAF();
  checkOffset(tailGap(), 0, "SSE growth at the latest message");

  // Model the wide visual viewport by applying the real keyboard inset to the
  // scroller height. Preserve the window's document scroll at zero.
  ctx.navigator.platform = "iPad";
  ctx.navigator.userAgent = "iPad Safari";
  ctx.navigator.maxTouchPoints = 5;
  ctx.scrollY = 0;
  ctx.scrollTo = (_x, y) => { ctx.scrollY = y; };
  doc.activeElement = doc.getElementById("super-input");
  doc.activeElement.tagName = "TEXTAREA";
  appEl.clientHeight = ctx.innerHeight;
  const fullHeight = scroller.clientHeight;
  fakeVV.height = ctx.innerHeight;
  fakeVV.width = ctx.innerWidth;
  T.setVH();
  flushOneRAF();
  const insetHeight = () => fullHeight - parseFloat(vCalico.style.getPropertyValue("--kb-inset"));
  for (const vvHeight of [ctx.innerHeight - 280, ctx.innerHeight]) {
    fakeVV.height = vvHeight;
    fakeVV.dispatchEvent({ type: "resize" });
    flushOneRAF();
    scroller.clientHeight = insetHeight();
    assert.equal(fullHeight - scroller.clientHeight, ctx.innerHeight - vvHeight, label + ": keyboard height is applied once");
    resize(scroller);
    flushOneRAF();
    checkOffset(tailGap(), 0, "tail anchor across keyboard resize");
    assert.equal(ctx.scrollY, 0, label + ": keyboard resize preserves document scroll origin");
  }
  // Discount the single manual scroll used to interrupt the deferred width pass.
  assert.equal(writes.length - writesBefore - 1, controllerWrites - controllerBefore,
    label + ": render, observer and viewport corrections use the controller's write method");
}

(async () => {
  {
    const label = "web/app.js", src = bundle.readWebAppJS(rootDir);
    await runSuite(label, src);
    runGeometrySuite(label, src);
  }
  console.log("OK: all search jump jitter regression tests passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("search jump jitter JS regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all search jump jitter regression tests passed") {
		t.Fatalf("unexpected JS test output:\n%s", string(out))
	}
}
