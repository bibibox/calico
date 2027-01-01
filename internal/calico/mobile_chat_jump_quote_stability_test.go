package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestMobileChatJumpAndQuoteStabilityWebJS verifies the root-cause fixes for
// mobile main-chat mid-unread scroll jumping and quote flicker in web/app.js:
//  1. Quote visibility decoupled from #unread-sep & history window trims;
//     already-rendered quotes stay stable across unread clear, loadOlder,
//     window trim, and pure tail appends (updating .re-tail in place with
//     zero message body teardown).
//  2. Block-level reading-point anchoring inside tall messages + neighbor
//     fallback IDs + single-content ResizeObserver & controlled wrappers keep
//     stationary reading drift <= 1 CSS px under WebKit (overflow-anchor: none)
//     for single-image load/decode, image/video error degradation, HTML-file
//     error auto height, code/details folds, and mobile .show-time taps,
//     without fighting active gestures, initial anchor, or active jumps.
//  3. Pure flash highlight does not block live anchor compensation.
//  4. 360->320 window trims (loadOlder/loadNewer), reattach guards, and
//     cache-to-live / SSE gap reconciliation preserve the visible reading
//     interval and anchor IDs.
func TestMobileChatJumpAndQuoteStabilityWebJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));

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

function runSuite(label, appSrc) {
  let nowMs = 200000;
  let timerSeq = 0;
  const timers = new Map();
  let rafSeq = 1;
  const rafQueue = [];
  const storage = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const resizeObservers = [];
  let fetchHandler = null;
  let efpImpl = () => [];
  let replaceChildOnThread = 0;
  let layoutDirty = false;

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
      this._attrs = new Map();
      this._listeners = new Map();
      this._classes = new Set();
      this._hidden = false;
      this.disabled = false;
      this.checked = false;
      this.open = false;
      this.value = "";
      this._scrollTop = 0;
      this._scrollHeight = 800;
      this.scrollLeft = 0;
      this.clientWidth = 390;
      this.clientHeight = 700;
      this.offsetWidth = 390;
      this.offsetHeight = 700;
      this.offsetParent = {};
      this.naturalWidth = 0;
      this.naturalHeight = 0;
      this.complete = false;
      this._rect = null;
      this._boxH = 0;
      this._styleProps = new Map();
      const self = this;
      this.style = {
        _height: "", minHeight: "", opacity: "", transform: "", transition: "", top: "", overflow: "", colorScheme: "",
        get height() { return this._height; },
        set height(v) { this._height = String(v ?? ""); layoutDirty = true; },
        setProperty(k, v) { self._styleProps.set(k, String(v)); layoutDirty = true; },
        getPropertyValue(k) { return self._styleProps.get(k) || ""; },
        removeProperty(k) { self._styleProps.delete(k); layoutDirty = true; },
      };
      this.classList = {
        add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); layoutDirty = true; },
        remove: (...cs) => { for (const c of cs) self._classes.delete(c); self._syncClassAttr(); layoutDirty = true; },
        toggle: (c, f) => {
          const on = f === undefined ? !self._classes.has(c) : !!f;
          if (on) self._classes.add(c); else self._classes.delete(c);
          self._syncClassAttr();
          layoutDirty = true;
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
    get hidden() { return this._hidden; }
    set hidden(v) { this._hidden = !!v; layoutDirty = true; }
    get scrollTop() { return this._scrollTop; }
    set scrollTop(v) {
      const maxTop = Math.max(0, (this.scrollHeight || 0) - (this.clientHeight || 0));
      this._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    }
    get scrollHeight() { if (layoutDirty && this === scroller) recomputeLayout(); return this._scrollHeight; }
    set scrollHeight(v) { this._scrollHeight = v; }
    get src() { return this._attrs.get("src") || ""; }
    set src(v) { this._attrs.set("src", String(v)); }
    get width() { return Number(this._attrs.get("width") || 0); }
    set width(v) { this._attrs.set("width", String(v)); }
    get height() { return Number(this._attrs.get("height") || 0); }
    set height(v) { this._attrs.set("height", String(v)); }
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
    get nextSibling() {
      if (!this.parentNode) return null;
      const i = this.parentNode.childNodes.indexOf(this);
      return i >= 0 ? this.parentNode.childNodes[i + 1] || null : null;
    }
    get nextElementSibling() {
      if (!this.parentNode) return null;
      const cs = this.parentNode.childNodes;
      const i = cs.indexOf(this);
      for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
      return null;
    }
    get previousElementSibling() {
      if (!this.parentNode) return null;
      const cs = this.parentNode.childNodes;
      const i = cs.indexOf(this);
      for (let j = i - 1; j >= 0; j--) if (cs[j].nodeType === 1) return cs[j];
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
      if (k === "open") { this.open = true; this._attrs.set(k, v); return; }
      this._attrs.set(k, v);
    }
    getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
    hasAttribute(k) { return this._attrs.has(k); }
    removeAttribute(k) {
      if (k === "class") this._classes.clear();
      if (k === "hidden") this.hidden = false;
      if (k === "open") this.open = false;
      this._attrs.delete(k);
    }
    appendChild(node) {
      if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.appendChild(ch); return node; }
      if (node.parentNode) node.parentNode.removeChild(node);
      node.parentNode = this;
      this.childNodes.push(node);
      layoutDirty = true;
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
      layoutDirty = true;
      return node;
    }
    removeChild(node) {
      const idx = this.childNodes.indexOf(node);
      if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; layoutDirty = true; }
      return node;
    }
    replaceChild(fresh, old) {
      if (this.id === "super-thread") replaceChildOnThread++;
      const idx = this.childNodes.indexOf(old);
      if (idx < 0) return old;
      if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
      fresh.parentNode = this;
      old.parentNode = null;
      this.childNodes[idx] = fresh;
      layoutDirty = true;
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
    focus() {}
    blur() {}
    scrollTo(o) { if (o && typeof o.top === "number") this.scrollTop = o.top; }
    getAnimations() { return []; }
    getBoundingClientRect() {
      if (layoutDirty) recomputeLayout();
      if (typeof this._rect === "function") return this._rect();
      if (this._rect) return this._rect;
      return { top: 0, bottom: this.clientHeight || 40, left: 0, right: this.clientWidth || 390, width: this.clientWidth || 390, height: this.clientHeight || 40 };
    }
    matches(sel) { return String(sel).split(",").some((p) => matchComplex(this, p.trim(), rootEl)); }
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
  scroller.clientWidth = 390;
  scroller.clientHeight = 700;
  const superThread = getEl("#super-thread");
  superThread.className = "thread";
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  const crewEl = getEl("#crew");
  appEl.appendChild(vCalico);
  vCalico.appendChild(crewEl);
  vCalico.appendChild(scroller);
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);

  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
  ]) {
    const f = getEl(formSel);
    const ta = getEl(inputSel);
    const sendBtn = new DomNode("BUTTON"); sendBtn.className = "send";
    const filesDiv = new DomNode("DIV"); filesDiv.className = "files";
    const attachBtn = new DomNode("BUTTON"); attachBtn.className = "attach";
    const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file");
    f.append(ta, sendBtn, filesDiv, attachBtn, fileIn);
  }
  getEl("#super-jump").appendChild(getEl("#super-jump-badge"));
  for (const id of ["#login", "#super-jump", "#super-jump-badge", "#file-view", "#thread-drawer", "#worker-drawer", "#super-search"]) {
    getEl(id).hidden = true;
  }
  getEl("#notes-pane").classList.add("is-hidden");

  // Dynamic WebKit-style vertical layout engine (overflow-anchor: none):
  // Every direct child of #super-thread and every child block of .msg has live computed docY.
  const SC_TOP = 60;
  scroller._rect = () => ({ top: SC_TOP, bottom: SC_TOP + scroller.clientHeight, left: 0, right: scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });
  superThread._rect = () => ({ top: SC_TOP - scroller.scrollTop, bottom: SC_TOP + superThread.offsetHeight - scroller.scrollTop, left: 16, right: 374, width: 358, height: superThread.offsetHeight });

  const blockHeightFn = (ch) => {
    if (!ch || ch.hidden) return 0;
    if (typeof ch._boxH === "number" && ch._boxH > 0) return ch._boxH;
    if (ch.classList.contains("msg-acts")) {
      const msg = ch.parentElement?.classList?.contains("msg") ? ch.parentElement : ch.previousElementSibling;
      return msg?.classList?.contains("show-time") ? 44 : 0;
    }
    if (ch.classList.contains("re")) return 32;
    if (ch.classList.contains("pin-ind")) return 22;
    if (ch.classList.contains("md-code")) return ch.classList.contains("is-collapsed") ? 140 : 320;
    if (ch.tagName === "DETAILS") return ch.open ? 194 : 44;
    if (ch.classList.contains("rv-html-card")) {
      const st = ch.querySelector?.("[data-rv-stage]");
      if (st?.style?.height === "auto") return 60;
      const px = parseInt(st?.style?.height || "", 10);
      return Number.isFinite(px) && px > 0 ? px : 240;
    }
    if (ch.hasAttribute("data-file-gallery-wrap")) {
      const gal = ch.querySelector?.(".file-gallery");
      const fb = ch.querySelector?.(".file-gallery-fallbacks");
      return (gal && !gal.hidden ? 260 : 0) + (fb ? 40 : 0);
    }
    if (ch.hasAttribute("data-video-wrap")) {
      const list = ch.querySelector?.(".att-video-list");
      const fb = ch.querySelector?.(".att-video-fallbacks");
      return (list && !list.hidden ? 260 : 0) + (fb ? 40 : 0);
    }
    if (ch.classList.contains("thumbs")) return 120;
    return 90;
  };

  function recomputeLayout() {
    layoutDirty = false;
    let y = 16;
    for (const row of superThread.children) {
      if (row.hidden) continue;
      if (row.id === "unread-sep") {
        const ry = y, rh = 36;
        row._rect = () => ({ top: SC_TOP + ry - scroller.scrollTop, bottom: SC_TOP + ry + rh - scroller.scrollTop, left: 16, right: 374, width: 358, height: rh });
        y += rh + 16;
        continue;
      }
      if (row.classList.contains("time-sep") || row.classList.contains("day-sep")) {
        const ry = y, rh = 24;
        row._rect = () => ({ top: SC_TOP + ry - scroller.scrollTop, bottom: SC_TOP + ry + rh - scroller.scrollTop, left: 16, right: 374, width: 358, height: rh });
        y += rh + 12;
        continue;
      }
      const msg = row.classList.contains("say")
        ? row.querySelector(".msg.assistant")
        : row.classList.contains("mine")
          ? row.querySelector(".msg.user")
          : row;
      const rowY = y;
      let innerY = y;
      if (row.classList.contains("mine")) {
        for (const ch of row.children) {
          if (ch === msg) {
            const mh = ch._boxH > 0 ? ch._boxH : 72;
            const my = innerY;
            ch._rect = () => ({ top: SC_TOP + my - scroller.scrollTop, bottom: SC_TOP + my + mh - scroller.scrollTop, left: 60, right: 374, width: 314, height: mh });
            innerY += mh + 4;
          } else {
            const bh = blockHeightFn(ch);
            const by = innerY;
            ch._rect = () => ({ top: SC_TOP + by - scroller.scrollTop, bottom: SC_TOP + by + bh - scroller.scrollTop, left: 60, right: 374, width: 314, height: bh });
            if (bh > 0) innerY += bh + 4;
          }
        }
      } else if (msg && msg !== row && msg.children.length > 0) {
        const msgStartY = innerY;
        for (const ch of msg.children) {
          const bh = blockHeightFn(ch);
          const by = innerY;
          ch._rect = () => ({ top: SC_TOP + by - scroller.scrollTop, bottom: SC_TOP + by + bh - scroller.scrollTop, left: 50, right: 374, width: 324, height: bh });
          if (bh > 0) innerY += bh + 8;
        }
        const msgH = Math.max(40, innerY - msgStartY);
        msg._rect = () => ({ top: SC_TOP + msgStartY - scroller.scrollTop, bottom: SC_TOP + msgStartY + msgH - scroller.scrollTop, left: 50, right: 374, width: 324, height: msgH });
      } else {
        const rh = (msg && msg._boxH > 0) ? msg._boxH : 72;
        if (msg) msg._rect = () => ({ top: SC_TOP + rowY - scroller.scrollTop, bottom: SC_TOP + rowY + rh - scroller.scrollTop, left: 16, right: 374, width: 358, height: rh });
        innerY = rowY + rh;
      }
      const rowH = Math.max(40, innerY - rowY);
      row._rect = () => ({ top: SC_TOP + rowY - scroller.scrollTop, bottom: SC_TOP + rowY + rowH - scroller.scrollTop, left: 16, right: 374, width: 358, height: rowH });
      y = rowY + rowH + (row.classList.contains("cont") ? 18 : 22);
    }
    superThread.offsetHeight = Math.max(700, y + 20);
    scroller._scrollHeight = Math.max(scroller.clientHeight, superThread.offsetHeight);
  }

  // Hook DOM mutations on superThread to auto-recompute layout (like a real WebKit engine with overflow-anchor: none).
  for (const fnName of ["appendChild", "insertBefore", "removeChild", "replaceChild"]) {
    const orig = DomNode.prototype[fnName];
    superThread[fnName] = function(...args) {
      const r = orig.apply(this, args);
      recomputeLayout();
      return r;
    };
  }

  function fireContentResize() {
    recomputeLayout();
    for (const ro of resizeObservers) {
      if (ro.targets.has(superThread)) {
        ro.cb([{ target: superThread, contentRect: { width: 358, height: superThread.offsetHeight } }]);
      }
    }
  }

  const doc = {
    documentElement: rootEl,
    body: bodyEl,
    hidden: false,
    activeElement: null,
    hasFocus: () => true,
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("#fragment"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes(".")) return getEl(sel);
      const hit = rootEl.querySelector(sel);
      if (hit) return hit;
      if (sel.includes(".msg[data-id") || sel.includes(".event[data-id")) return null;
      return getEl(sel);
    },
    querySelectorAll: (sel) => rootEl.querySelectorAll(sel),
    elementsFromPoint: (x, y) => efpImpl(x, y),
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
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

  class FakeES {
    constructor(url) { this.url = url; this.readyState = 1; this.ls = {}; }
    addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;
  FakeES.OPEN = 1;

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1", platform: "iPhone" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 390,
    innerHeight: 844,
    matchMedia: (q) => ({
      matches: /hover:\s*none|pointer:\s*coarse|max-width:\s*760px|max-width:\s*1000px/.test(q),
      addEventListener() {},
    }),
    requestAnimationFrame: (fn) => {
      const id = rafSeq++;
      rafQueue.push({ id, fn, canceled: false });
      return id;
    },
    cancelAnimationFrame: (id) => {
      for (const it of rafQueue) if (it.id === id) it.canceled = true;
    },
    setTimeout: (fn, ms = 0) => {
      const id = ++timerSeq;
      timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Blob: class { constructor(p, o) { this.parts = p; this.type = o?.type; } },
    URL: { createObjectURL: () => "blob:test-img", revokeObjectURL() {} },
    URLSearchParams, TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class {
      constructor(cb) { this.cb = cb; this.targets = new Set(); resizeObservers.push(this); }
      observe(t) { this.targets.add(t); }
      disconnect() { this.targets.clear(); }
    },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: FakeES,
    fetch: async (url, init = {}) => {
      if (fetchHandler) return fetchHandler(String(url), init);
      const def = { ok: true, agents: [], shells: [], workspaces: [], panes: [], machines: [], hubs: [], entries: [], more: false };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => def, text: async () => JSON.stringify(def) };
    },
    Date: class MockDate extends Date {
      constructor(...args) { super(...(args.length ? args : [1795800000000 + nowMs])); }
      static now() { return 1795800000000 + nowMs; }
    },
    Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error, TypeError, Uint8Array, Intl,
    performance: { now: () => nowMs },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => false },
    Element: DomNode,
    HTMLElement: { prototype: {} },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

  const hook = [
    "window.__MJ = {",
    "  setView: (v) => { view = v; },",
    "  setBooted: (b) => { booted = !!b; },",
    "  setSup: (s, o) => { sup = normSup(s, o); },",
    "  setOlder: (arr, more = false) => { older = arr || []; olderMore = more; invalidateEntryCaches(); },",
    "  setAnchorWin: (w) => { anchorWin = w; invalidateEntryCaches(); },",
    "  getAnchorWin: () => anchorWin,",
    "  getOlder: () => older,",
    "  chatEntries: () => chatEntries(),",
    "  setReadCursor: (id) => { readCursorId = id || ''; serverReadCursorId = id || ''; },",
    "  setUnreadMarker: (id) => { sessionUnreadMarkerId = id || ''; },",
    "  clearUnreadMarker: () => clearUnreadMarker(),",
    "  setHydrated: (v) => { hydratedFromCache = !!v; liveSuperSynced = !v; },",
    "  setUserScrolledSinceCache: (v) => { userScrolledSinceCacheHydrate = !!v; },",
    "  applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "  renderSuper: (o) => renderSuper(o),",
    "  setNickname: (n) => { identityProfile.assistant_name = n; identityProfile.rev++; },",
    "  loadOlder: (...a) => loadOlder(...a),",
    "  loadNewer: (...a) => loadNewer(...a),",
    "  captureCalicoAnchor: (sc) => captureCalicoAnchor(sc),",
    "  applyCalicoAnchor: (sc, snap) => applyCalicoAnchor(sc, snap),",
    "  syncCalicoResizeBaseline: () => syncCalicoResizeBaseline(),",
    "  setStickBottom: (v) => setCalicoBottomStick(!!v),",
    "  setCalicoScrolling: (v) => { calicoScrolling = !!v; },",
    "  setActiveJump: (j) => { activeJump = j; },",
    "  beginInitialAnchor: (m, o) => beginInitialAnchor(m, o),",
    "  cancelInitialAnchor: () => cancelInitialAnchor(),",
    "  triggerJumpFlash: (id) => triggerJumpFlash(id),",
    "  clearFlash: () => { flashEntry = { id: '', sourceId: '', until: 0 }; clearJumpFlashes(); },",
    "  mountAppViewerIfRegistered,",
    "  degradeFileGalleryTile: (b) => degradeFileGalleryTile(b),",
    "  degradeVideoCard: (c) => degradeVideoCard(c),",
    "  revealDecodedImg: (img, k) => revealDecodedImg(img, k),",
    "  setCodeBlockExpanded: (b, e, p) => setCodeBlockExpanded(b, e, p),",
    "  resetAll: () => {",
    "    older = []; olderMore = false; anchorWin = null; tdEntries = [];",
    "    sup = { router: { status: 'idle', alive: true }, entries: [], workers: [], pending: [], pinned: [], topics: [] };",
    "    readCursorId = ''; serverReadCursorId = ''; sessionUnreadMarkerId = ''; unreadAnchorApplied = true;",
    "    hydratedFromCache = false; liveSuperSynced = true; userScrolledSinceCacheHydrate = false; cachedUnreadFirstId = '';",
    "    activeThreadRoot = null; activeWorkerKey = null; activeCalicoRestore = null; activeJump = null;",
    "    flashEntry = { id: '', sourceId: '', until: 0 }; calicoScrolling = false; programmaticScrollUntil = 0;",
    "    cancelInitialAnchor(); stickyRenderedQuotes.clear(); invalidateEntryCaches(); superBodyKey = ''; superSig = '';",
    "    localStorage.removeItem('calico.chatReadEntryId');",
    "    const box = $('#super-thread'); box._calicoNodes = null; while (box.firstChild) box.removeChild(box.firstChild);",
    "  },",
    "};",
  ].join("\n");
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": expected boot() tail");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.replace(marker, hook + "\n})();")), ctx, { filename: label });

  const T = ctx.window.__MJ;
  T.setBooted(true);
  T.setView("calico");

  const mkAt = (i) => new Date(1795790000000 + i * 2000).toISOString();
  const mkEntry = (i, role, text, extra = {}) => ({ id: "e" + i, role, text, at: mkAt(i), ...extra });
  const flushRAF = () => {
    const q = rafQueue.splice(0);
    for (const it of q) if (!it.canceled) it.fn(nowMs);
  };

  return (async () => {
    // ═══════════════════════════════════════════════════════════════════════
    // 1. Unread divider clear: quotes never flash in then vanish; tail append
    //    updates quote badge in place with 0 body teardown / 0 replaceChild.
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      const entries = [
        mkEntry(1, "user", "最早的话题问题", { topic: "TopicA" }),
        mkEntry(2, "user", "紧邻的问题"),
        mkEntry(3, "calico", "第一条回复紧邻问题", { re: { entry: "e2", who: "你", text: "紧邻的问题" } }),
        mkEntry(4, "calico", "第二条连续回复紧邻问题", { re: { entry: "e2", who: "你", text: "紧邻的问题" } }),
        mkEntry(5, "calico", "跨话题补充 TopicA", { re: { entry: "e1", who: "你", text: "最早的话题问题" }, topic: "TopicA" }),
      ];
      T.setReadCursor("e3");
      T.setUnreadMarker("e4");
      T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], last_read_entry_id: "e3" });
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg4 = superThread.querySelector('.msg.assistant[data-id="e4"]');
      const row4 = msg4.closest(".say");
      const msg5 = superThread.querySelector('.msg.assistant[data-id="e5"]');
      const re5Before = msg5.querySelector(".re");
      assert.equal(msg4.querySelector(".re"), null, label + " [1a]: consecutive Calico reply e4 right under #unread-sep must NOT spuriously show a quote");
      assert.equal(row4.classList.contains("cont"), false, label + " [1a]: e4 right under #unread-sep keeps avatar (not .cont)");
      assert.ok(re5Before, label + " [1b]: non-adjacent reply e5 renders its quote");

      // Cross-device read clears #unread-sep -> e4 stays without quote (no flash), e5 keeps exact quote & body nodes!
      const msg5BodyBefore = msg5.querySelector("p");
      T.setReadCursor("e5");
      T.clearUnreadMarker();
      T.renderSuper();
      recomputeLayout();

      assert.equal(superThread.querySelector("#unread-sep"), null, label + " [1a]: #unread-sep removed");
      assert.equal(msg4.querySelector(".re"), null, label + " [1a]: e4 quote state stays invariant after clearing #unread-sep");
      assert.strictEqual(msg5.querySelector(".re"), re5Before, label + " [1b]: e5 quote element preserved across unread clear");
      assert.strictEqual(msg5.querySelector("p"), msg5BodyBefore, label + " [1b]: e5 body paragraph untouched across unread clear");

      // Pure tail append in TopicA increments totalCount (2 -> 3) -> .re-tail updated in place with 0 body rebuild & 0 replaceChild!
      replaceChildOnThread = 0;
      const withTail = [
        ...entries,
        mkEntry(6, "calico", "TopicA 新进展", { re: { entry: "e5", who: "Calico", text: "跨话题补充 TopicA" }, topic: "TopicA" }),
      ];
      T.setSup({ router: { status: "idle", alive: true }, entries: withTail, workers: [], pending: [], pinned: [], last_read_entry_id: "e5" });
      T.renderSuper();
      assert.equal(replaceChildOnThread, 0, label + " [1c]: tail append in same topic performs 0 row replaceChild");
      assert.strictEqual(msg5.querySelector(".re"), re5Before, label + " [1c]: e5 .re button reused in place when thread count grows");
      assert.strictEqual(msg5.querySelector("p"), msg5BodyBefore, label + " [1c]: e5 body paragraph NOT torn down on quote count bump");
      assert.ok(msg5.querySelector(".re-tail svg") && !/\d/.test(msg5.querySelector(".re-tail")?.textContent || ""), label + " [1c]: e5 .re-tail stays a clean count-free chevron");
    }

    // ═══════════════════════════════════════════════════════════════════════
    // 2. Missing history, loadOlder boundary, and synthetic topic quote stay
    //    visible & stable when trimmed or when predecessor arrives later.
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      // 2a: Target e10 is missing from current window -> e11 keeps clickable quote even after loadOlder prepends e10!
      const winInitial = [
        mkEntry(11, "calico", "基于 e10 的结论", { re: { entry: "e10", who: "你", text: "之前的问题" } }),
      ];
      T.setSup({ router: { status: "idle", alive: true }, entries: winInitial, workers: [], pending: [], pinned: [], earlier: true });
      T.renderSuper({ force: true });
      const msg11 = superThread.querySelector('.msg.assistant[data-id="e11"]');
      assert.ok(msg11.querySelector('.re[data-goto="e10"]'), label + " [2a]: missing target keeps clickable quote");

      // Prepend e10 right above e11 -> already-displayed quote on e11 MUST NOT be revoked!
      T.setOlder([mkEntry(10, "user", "之前的问题")], false);
      T.renderSuper();
      assert.ok(superThread.querySelector('.msg.assistant[data-id="e11"] .re[data-goto="e10"]'), label + " [2a]: already-rendered quote on e11 is NOT revoked after loadOlder prepends e10");

      // 2b: Synthetic topic quote (no e.re) stays stable even after earlier topic entry is trimmed out!
      T.resetAll();
      const synInit = [
        mkEntry(20, "user", "启动 Release 流程", { topic: "Release" }),
        mkEntry(21, "calico", "插播另一件事", { topic: "Other" }),
        mkEntry(22, "calico", "继续同步 Release 状态", { topic: "Release" }),
      ];
      T.setSup({ router: { status: "idle", alive: true }, entries: synInit, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      const re22Before = superThread.querySelector('.msg.assistant[data-id="e22"] .re');
      assert.ok(re22Before, label + " [2b]: synthetic topic quote renders initially on e22");

      // Trim e20 out of visible window -> e22 synthetic quote stays stable!
      T.setSup({ router: { status: "idle", alive: true }, entries: synInit.slice(1), workers: [], pending: [], pinned: [] }, { skipSpill: true });
      T.renderSuper();
      assert.ok(superThread.querySelector('.msg.assistant[data-id="e22"] .re'), label + " [2b]: synthetic topic quote on e22 stays stable after e20 is trimmed out");

      // 2c: A sticky user quote of Calico survives a nickname change: the
      //     sticky identity keys on the stored who, not the shown name.
      T.resetAll();
      T.setSup({ router: { status: "idle", alive: true }, entries: [mkEntry(31, "user", "收到", { re: { entry: "e30", who: "Calico", text: "部署完成" } })], workers: [], pending: [], pinned: [], earlier: true });
      T.renderSuper({ force: true });
      const quote31 = () => superThread.querySelector('.re[data-goto="e30"]');
      assert.ok(quote31(), label + " [2c]: missing Calico target keeps the quote on e31");
      T.setOlder([mkEntry(30, "calico", "部署完成")], false);
      T.renderSuper();
      assert.ok(quote31(), label + " [2c]: quote on e31 stays after loadOlder prepends e30");
      T.setNickname("Nexus");
      T.renderSuper({ force: true });
      assert.ok(quote31(), label + " [2c]: nickname change must not drop the sticky quote");
      T.setNickname("");

      // 2d: The patch path repaints a quote's shown author on a nickname change.
      T.resetAll();
      T.setSup({ router: { status: "idle", alive: true }, entries: [
        mkEntry(40, "calico", "部署完成，耗时 3 分钟"),
        mkEntry(41, "user", "收到", { re: { entry: "e40", who: "Calico", text: "耗时 3 分钟", excerpt: true } }),
      ], workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      const who41 = () => superThread.querySelector('.re[data-goto="e40"] .re-who')?.textContent;
      assert.equal(who41(), "Calico", label + " [2d]: excerpt quote shows Calico");
      T.setNickname("Nexus");
      T.renderSuper({ force: true });
      assert.equal(who41(), "Nexus", label + " [2d]: excerpt quote repaints with the nickname");
      T.setNickname("");
    }

    // ═══════════════════════════════════════════════════════════════════════
    // 3. Stationary reading in the middle of a tall message under WebKit
    //    (overflow-anchor: none): drift <= 1 CSS px across ALL async/fold/tap
    //    height changes, and zero fighting with active gestures/initial/jump.
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      const longEntries = [];
      for (let i = 1; i <= 15; i++) {
        longEntries.push(mkEntry(i, i % 2 === 1 ? "user" : "calico", "历史消息 #" + i));
      }
      // Build tall message e16 containing image, foldable code block, <details>, HTML card, and reading paragraphs.
      const codeLines = Array.from({ length: 24 }, (_, k) => "const line_" + k + " = " + k + ";").join("\n");
      const fence = String.fromCharCode(96, 96, 96);
      const tallText = [
        "[image:~/.calico/images/0123456789abcdef.png]",
        "",
        fence + "js\n" + codeLines + "\n" + fence,
        "",
        "<details><summary>更多细节</summary>\n\n展开后的补充内容\n\n</details>",
        "",
        "阅读锚点段落 A：这是长消息前半段。",
        "",
        "阅读锚点段落 B：这是长消息中部用户正在静止阅读的段落。",
        "",
        "阅读锚点段落 C：这是长消息后半段。",
      ].join("\n");
      longEntries.push(mkEntry(16, "calico", tallText, { files: ["/tmp/report.html", "/tmp/shot1.png", "/tmp/demo.mp4"] }));
      for (let i = 17; i <= 24; i++) {
        longEntries.push(mkEntry(i, i % 2 === 1 ? "user" : "calico", "后续未读消息 #" + i));
      }

      T.setSup({ router: { status: "idle", alive: true }, entries: longEntries, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg16 = superThread.querySelector('.msg.assistant[data-id="e16"]');
      assert.ok(msg16, label + " [3]: tall message e16 rendered");
      const thumbWrap = msg16.querySelector(".thumbs") || msg16.querySelector(".thumb[data-img]");
      const thumbImg = thumbWrap?.tagName === "IMG" ? thumbWrap : thumbWrap?.querySelector("img");
      const codeBlock = msg16.querySelector(".md-code[data-foldable]");
      const detailsEl = msg16.querySelector("details.md-fold");
      const htmlCard = msg16.querySelector('.rv-html-card[data-rv-kind="html-file"]');
      const galTile = msg16.querySelector(".file-gal-tile");
      const vidCard = msg16.querySelector(".att-video-card");
      const paras = [...msg16.children].filter((c) => c.tagName === "P");
      const readPara = paras.find((p) => p.textContent.includes("阅读锚点段落 B"));
      assert.ok(thumbWrap && thumbImg, label + " [3]: thumb present");
      assert.ok(codeBlock, label + " [3]: foldable code block present");
      assert.ok(detailsEl, label + " [3]: details.md-fold present");
      assert.ok(htmlCard, label + " [3]: html-file card present");
      assert.ok(galTile, label + " [3]: file-gal-tile present");
      assert.ok(vidCard, label + " [3]: att-video-card present");
      assert.ok(readPara, label + " [3]: readPara present");

      // Arrange blocks so media/folds sit ABOVE readPara inside e16!
      for (const node of [vidCard.closest("[data-video-wrap]"), galTile.closest("[data-file-gallery-wrap]"), htmlCard]) {
        if (node && node.parentNode === msg16) msg16.insertBefore(node, readPara);
      }
      recomputeLayout();

      // Scroll right into the middle of e16 so readPara sits at sr.top + 16 while e16.top is far above sr.top!
      const readParaDocY0 = readPara.getBoundingClientRect().top + scroller.scrollTop - SC_TOP;
      scroller.scrollTop = Math.max(0, readParaDocY0 - 16);
      T.setStickBottom(false);
      efpImpl = () => [readPara, msg16, superThread];
      T.syncCalicoResizeBaseline();
      const wantY = readPara.getBoundingClientRect().top;
      assert.ok(msg16.getBoundingClientRect().top < SC_TOP - 100, label + " [3]: scrolled deeply into middle of tall message e16");
      assert.ok(Math.abs(wantY - (SC_TOP + 16)) <= 1, label + " [3]: readPara aligned at sr.top + 16");

      // Verify captureCalicoAnchor picked block-level anchor inside e16 + neighbor fallbackIds!
      const anc = T.captureCalicoAnchor(scroller);
      assert.equal(anc.anchorId, "e16", label + " [3]: anchorId is e16");
      assert.equal(anc.blockEl, readPara, label + " [3]: block-level anchor locks onto readPara");
      assert.ok(anc.fallbackIds && anc.fallbackIds.includes("e17") && anc.fallbackIds.includes("e15"), label + " [3]: records neighbor fallbackIds");

      // 3a: Single image loads natively above readPara (+200px) -> drift <= 1px!
      thumbWrap._boxH = 320;
      thumbImg.naturalWidth = 640;
      thumbImg.naturalHeight = 320;
      recomputeLayout();
      superThread.dispatch("load", { target: thumbImg });
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3a]: single image load above readPara drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3b: Async decode + single-content ResizeObserver growth (+80px) -> drift <= 1px!
      thumbWrap._boxH = 400;
      fireContentResize();
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3b]: content ResizeObserver async growth drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3c: Code block fold expand (+180px) & collapse (-180px) above readPara -> synchronous drift <= 1px (no RO needed)!
      const foldBtn = codeBlock.querySelector("[data-code-fold]");
      doc.dispatch("click", { target: foldBtn });
      assert.equal(codeBlock.classList.contains("is-collapsed"), false, label + " [3c]: code block expanded");
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3c]: code block expand above readPara drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");
      doc.dispatch("click", { target: foldBtn });
      assert.equal(codeBlock.classList.contains("is-collapsed"), true, label + " [3c]: code block collapsed");
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3c]: code block collapse above readPara drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3d: <details class="md-fold"> native toggle expands above readPara (+150px) -> drift <= 1px!
      detailsEl.open = true;
      layoutDirty = true;
      doc.dispatch("toggle", { target: detailsEl });
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3d]: <details> toggle expand above readPara drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3e: HTML file load failure sets stage.style.height = "auto" (-180px) above readPara -> synchronous drift <= 1px!
      const viewerSrc = bundle.readWebAppViewerJS(rootDir, "  globalThis.__MJ.mountHtmlCard = mountHtmlCard;\n");
      vm.runInContext(viewerSrc, ctx, { filename: "web/app-viewer.js" });
      T.mountAppViewerIfRegistered();
      fetchHandler = async () => ({ ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({ error: "not found" }), text: async () => "not found" });
      await T.mountHtmlCard(htmlCard);
      assert.equal(htmlCard.classList.contains("is-error"), true, label + " [3e]: HTML file error state set");
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3e]: HTML file error auto-height shrink drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3f: Image gallery tile & video card error degradation above readPara -> synchronous drift <= 1px!
      T.degradeFileGalleryTile(galTile);
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3f]: image gallery tile degrade drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");
      T.degradeVideoCard(vidCard);
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3f]: video card degrade drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3g: Mobile tap .show-time collapsing earlier message e10's .msg-acts (-44px) -> synchronous drift <= 1px!
      const msg10 = superThread.querySelector('.msg[data-id="e10"]');
      msg10.classList.add("show-time");
      fireContentResize();
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3g]: baseline after e10 show-time");
      // Tap e16 -> removes show-time from e10 (above viewport!) & adds show-time to e16
      doc.dispatch("click", { target: readPara });
      assert.equal(msg10.classList.contains("show-time"), false, label + " [3g]: earlier e10 .show-time cleared");
      assert.equal(msg16.classList.contains("show-time"), true, label + " [3g]: tapped e16 .show-time toggled on");
      assert.ok(Math.abs(readPara.getBoundingClientRect().top - wantY) <= 1, label + " [3g]: mobile .show-time toggle drift <= 1px (got " + (readPara.getBoundingClientRect().top - wantY) + ")");

      // 3h: Active gesture scroll / initialAnchor / activeJump guards -> ResizeObserver MUST NOT fight scrollTop!
      const stGuardBase = scroller.scrollTop;
      T.setCalicoScrolling(true);
      thumbWrap._boxH = 520;
      fireContentResize();
      assert.equal(scroller.scrollTop, stGuardBase, label + " [3h]: content ResizeObserver does NOT write scrollTop during active user scroll");
      T.setCalicoScrolling(false);

      scroller.dispatch("touchstart", { touches: [{ clientY: 300 }] });
      thumbWrap._boxH = 600;
      fireContentResize();
      assert.equal(scroller.scrollTop, stGuardBase, label + " [3h]: content ResizeObserver does NOT write scrollTop while finger is touching");
      scroller.dispatch("touchend");

      T.setActiveJump({ seq: 99, phase: "settling" });
      const stBeforeJumpGuard = scroller.scrollTop;
      thumbWrap._boxH = 660;
      fireContentResize();
      assert.equal(scroller.scrollTop, stBeforeJumpGuard, label + " [3h]: content ResizeObserver does NOT fight activeJump");
      T.setActiveJump(null);

      T.beginInitialAnchor("unread", { atBottom: false });
      const stBeforeInitGuard = scroller.scrollTop;
      thumbWrap._boxH = 720;
      fireContentResize();
      assert.equal(scroller.scrollTop, stBeforeInitGuard, label + " [3h]: content ResizeObserver does NOT fight calicoInitialAnchor");
      T.cancelInitialAnchor();
    }

    // ═══════════════════════════════════════════════════════════════════════
    // 4. Pure flash highlight (activeJump === null, flashEntry active) MUST
    //    NOT block live anchor compensation on renderSuper().
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      const entries = [];
      for (let i = 1; i <= 30; i++) entries.push(mkEntry(i, i % 2 === 1 ? "user" : "calico", "消息 #" + i));
      T.setReadCursor("e10");
      T.setUnreadMarker("e11");
      T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg15 = superThread.querySelector('.msg[data-id="e15"]');
      const e15DocY0 = msg15.getBoundingClientRect().top + scroller.scrollTop - SC_TOP;
      scroller.scrollTop = Math.max(0, e15DocY0 - 40);
      T.setStickBottom(false);
      efpImpl = () => [msg15, superThread];
      const screenYBefore = msg15.getBoundingClientRect().top;

      // Arm pure flash highlight (activeJump is null!)
      T.triggerJumpFlash("e15");
      assert.equal(msg15.classList.contains("flash"), true, label + " [4]: e15 has .flash highlight");

      // Removing #unread-sep above e15 during pure flash highlight MUST still run live anchor compensation!
      T.setReadCursor("e30");
      T.clearUnreadMarker();
      T.renderSuper();
      assert.ok(Math.abs(msg15.getBoundingClientRect().top - screenYBefore) <= 1, label + " [4a]: pure flash highlight does NOT block live anchor compensation (drift=" + (msg15.getBoundingClientRect().top - screenYBefore) + ")");
      T.clearFlash();

      // 4b: Near-bottom pure flash highlight also keeps highlighted message pinned (does NOT slam to bottom on tail append)!
      const msg29 = superThread.querySelector('.msg[data-id="e29"]');
      const maxST4b = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
      scroller.scrollTop = Math.max(0, maxST4b - 20); // within AT_BOTTOM_PX
      T.setStickBottom(true);
      efpImpl = () => [msg29, superThread];
      const y29Before = msg29.getBoundingClientRect().top;
      T.triggerJumpFlash("e29");
      const withExtraTail = [...entries, mkEntry(31, "calico", "新增尾部消息 1"), mkEntry(32, "calico", "新增尾部消息 2")];
      T.setSup({ router: { status: "idle", alive: true }, entries: withExtraTail, workers: [], pending: [], pinned: [], last_read_entry_id: "e30" });
      T.renderSuper();
      assert.ok(Math.abs(msg29.getBoundingClientRect().top - y29Before) <= 1, label + " [4b]: near-bottom pure flash highlight stays pinned without slamming to bottom (drift=" + (msg29.getBoundingClientRect().top - y29Before) + ")");
      T.clearFlash();
    }

    // ═══════════════════════════════════════════════════════════════════════
    // 5. History window 360->320 trimming (loadOlder & loadNewer), neighbor
    //    fallback anchoring, and cache-to-live / SSE gap reconcile preserve
    //    the visible reading interval & anchor IDs.
    // ═══════════════════════════════════════════════════════════════════════
    {
      // 5a: loadOlder crossing 360->320 while user's anchor is e345 keeps e345 in the 320-entry window!
      T.resetAll();
      const older100 = Array.from({ length: 100 }, (_, i) => mkEntry(101 + i, i % 2 === 0 ? "user" : "calico", "旧历史 #" + (101 + i)));
      const sup200 = Array.from({ length: 200 }, (_, i) => mkEntry(201 + i, i % 2 === 0 ? "user" : "calico", "主窗口 #" + (201 + i)));
      T.setSup({ router: { status: "idle", alive: true }, entries: sup200, earlier: true, workers: [], pending: [], pinned: [] });
      T.setOlder(older100, true);
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg345 = superThread.querySelector('.msg[data-id="e345"]');
      const e345DocY = msg345.getBoundingClientRect().top + scroller.scrollTop - SC_TOP;
      scroller.scrollTop = Math.max(0, e345DocY - 30);
      T.setStickBottom(false);
      efpImpl = () => [msg345, superThread];
      const y345Before = msg345.getBoundingClientRect().top;

      fetchHandler = async (url) => {
        if (url.startsWith("/api/super/earlier?before=")) {
          const batch100 = Array.from({ length: 100 }, (_, i) => mkEntry(1 + i, i % 2 === 0 ? "user" : "calico", "更早 #" + (1 + i)));
          const payload = { entries: batch100, has_older: false, more: false };
          return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => payload, text: async () => JSON.stringify(payload) };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" };
      };
      const addedOlder = await T.loadOlder(true);
      assert.equal(addedOlder, true, label + " [5a]: loadOlder completed");
      const curIdsA = T.chatEntries().map((e) => e.id);
      assert.equal(curIdsA.length, 320, label + " [5a]: window trimmed to 320");
      assert.ok(curIdsA.includes("e345"), label + " [5a]: visible anchor e345 preserved inside 320-entry window");
      const msg345After = superThread.querySelector('.msg[data-id="e345"]');
      const y345After = msg345After ? msg345After.getBoundingClientRect().top : NaN;
      assert.ok(msg345After && Math.abs(y345After - y345Before) <= 1, label + " [5a]: e345 drift <= 1px after 360->320 loadOlder trim (before=" + y345Before + " after=" + y345After + " st=" + scroller.scrollTop + " sh=" + scroller.scrollHeight + ")");

      // 5b: loadNewer crossing 360->320 while user's anchor is e120 refuses to drop e120!
      T.resetAll();
      const win300 = Array.from({ length: 300 }, (_, i) => mkEntry(101 + i, i % 2 === 0 ? "user" : "calico", "锚窗 #" + (101 + i)));
      const tail200 = Array.from({ length: 200 }, (_, i) => mkEntry(301 + i, i % 2 === 0 ? "user" : "calico", "尾部 #" + (301 + i)));
      T.setSup({ router: { status: "idle", alive: true }, entries: tail200, earlier: true, workers: [], pending: [], pinned: [] });
      T.setAnchorWin({ entries: win300, hasOlder: true, hasNewer: true, anchorId: "e120" });
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg120 = superThread.querySelector('.msg[data-id="e120"]');
      const e120DocY = msg120.getBoundingClientRect().top + scroller.scrollTop - SC_TOP;
      scroller.scrollTop = Math.max(0, e120DocY - 24);
      T.setStickBottom(false);
      efpImpl = () => [msg120, superThread];
      const y120Before = msg120.getBoundingClientRect().top;

      fetchHandler = async (url) => {
        if (url.startsWith("/api/super/earlier?after=")) {
          const next80 = Array.from({ length: 80 }, (_, i) => mkEntry(401 + i, i % 2 === 0 ? "user" : "calico", "更新 #" + (401 + i)));
          const payload = { entries: next80, has_newer: false, more: false };
          return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => payload, text: async () => JSON.stringify(payload) };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" };
      };
      const addedNewer = await T.loadNewer(true);
      assert.equal(addedNewer, true, label + " [5b]: loadNewer completed");
      const curIdsB = T.chatEntries().map((e) => e.id);
      assert.equal(curIdsB.length, 320, label + " [5b]: loadNewer trimmed to 320");
      assert.ok(curIdsB.includes("e120"), label + " [5b]: visible anchor e120 preserved (reattach refused to drop e120)");
      const msg120After = superThread.querySelector('.msg[data-id="e120"]');
      assert.ok(msg120After && Math.abs(msg120After.getBoundingClientRect().top - y120Before) <= 1, label + " [5b]: e120 drift <= 1px after 360->320 loadNewer trim");

      // 5c: Neighbor fallback anchoring when primary anchorId is removed from DOM
      const anc120 = T.captureCalicoAnchor(scroller);
      assert.ok(anc120.fallbacks && anc120.fallbacks.length >= 1, label + " [5c]: neighbor fallback rects captured");
      const msg121 = superThread.querySelector('.msg[data-id="e121"]');
      const y121Before = msg121.getBoundingClientRect().top;
      // Remove e120 row AND grow an earlier message above e121 by +140px
      msg120.closest(".say, .mine").remove();
      const earlierMsg = superThread.querySelector(".msg[data-id]");
      earlierMsg._boxH = 220;
      layoutDirty = true;
      recomputeLayout();
      assert.equal(T.applyCalicoAnchor(scroller, anc120), true, label + " [5c]: applyCalicoAnchor succeeded via neighbor fallback");
      assert.ok(Math.abs(msg121.getBoundingClientRect().top - y121Before) <= 1, label + " [5c]: neighbor e121 anchored within <= 1px when primary e120 missing");

      // 5d: Cache-to-live reconcile (contiguous slide) & SSE reconnect (disjoint gap) preserve scrolled-up anchor!
      T.resetAll();
      const cached45 = Array.from({ length: 45 }, (_, i) => mkEntry(101 + i, i % 2 === 0 ? "user" : "calico", "缓存 #" + (101 + i)));
      T.setHydrated(true);
      T.setReadCursor("e105");
      T.setSup({ router: { status: "idle", alive: true }, entries: cached45, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e105" }, { skipSpill: true });
      T.renderSuper({ force: true });
      recomputeLayout();

      const msg115 = superThread.querySelector('.msg[data-id="e115"]');
      const y115Doc = msg115.getBoundingClientRect().top + scroller.scrollTop - SC_TOP;
      scroller.scrollTop = Math.max(0, y115Doc - 20);
      T.setStickBottom(false);
      T.setUserScrolledSinceCache(true);
      efpImpl = () => [msg115, superThread];
      const y115Before = msg115.getBoundingClientRect().top;

      // Live /api/super slides forward to e130..e230 (contiguous, drops e101..e129 from sup.entries)
      const liveContig = Array.from({ length: 101 }, (_, i) => mkEntry(130 + i, i % 2 === 0 ? "user" : "calico", "实时 #" + (130 + i)));
      T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: liveContig, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e105" }, { fromCacheReconcile: true });
      flushRAF();
      assert.ok(T.chatEntries().some((e) => e.id === "e115"), label + " [5d-contig]: cache reconcile spills older entries to keep e115");
      assert.ok(Math.abs(superThread.querySelector('.msg[data-id="e115"]').getBoundingClientRect().top - y115Before) <= 1, label + " [5d-contig]: e115 stays within <= 1px across cache reconcile");

      // Now simulate long offline SSE reconnect with a DISJOINT GAP (e400..e500, missing e231..e399) while reading e115!
      const liveGap = Array.from({ length: 101 }, (_, i) => mkEntry(400 + i, i % 2 === 0 ? "user" : "calico", "重连 #" + (400 + i)));
      T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: liveGap, earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e105" });
      flushRAF();
      assert.ok(T.getAnchorWin(), label + " [5d-gap]: disjoint SSE reconnect pins anchorWin instead of teleporting away");
      assert.equal(T.getAnchorWin().hasNewer, true, label + " [5d-gap]: pinned anchorWin marks hasNewer=true");
      assert.ok(T.chatEntries().some((e) => e.id === "e115"), label + " [5d-gap]: visible anchor e115 preserved across disjoint SSE gap");
      assert.ok(Math.abs(superThread.querySelector('.msg[data-id="e115"]').getBoundingClientRect().top - y115Before) <= 1, label + " [5d-gap]: e115 stays within <= 1px across disjoint SSE gap");
    }
  })();
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, bundle.readWebAsset(tgt.file));
  }
  console.log("OK: all mobile chat jump & quote stability checks passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("mobile chat jump & quote stability JS test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK: all mobile chat jump & quote stability checks passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
