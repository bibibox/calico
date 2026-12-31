package web

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInlineCiteInputAndHashAutocomplete(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}
	panelsJSPath := filepath.Join(tmpDir, "app-panels.js")
	if err := os.WriteFile(panelsJSPath, AppPanelsJS(), 0o600); err != nil {
		t.Fatalf("write app-panels.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const panelsSrc = fs.readFileSync(process.argv[3], "utf8");
const htmlSrc = fs.readFileSync(path.join(process.cwd(), "index.html"), "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── 1. Static HTML, CSS & i18n contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  assert.equal(src.includes('id="cite-suggest"'), true, name + ": must include #cite-suggest listbox container");
  assert.equal(src.includes('role="listbox"'), true, name + ": #cite-suggest must use listbox semantics");
}
{
  const name = "web/app.css", src = cssSrc;
  assert.equal(src.includes("--z-cite-suggest:"), true, name + ": must declare --z-cite-suggest token");
  assert.equal(src.includes("z-index: var(--z-cite-suggest)"), true, name + ": .cite-suggest must use --z-cite-suggest token");
  assert.equal(src.includes(".cite-suggest-item"), true, name + ": must style .cite-suggest-item");
  assert.equal(src.includes("min-height: 44px"), true, name + ": mobile/coarse touch target must reach 44px");
  assert.equal(src.includes(':root[data-theme="dark"] .cite-suggest'), true, name + ": must style dark theme .cite-suggest");
  assert.equal(src.includes("#super-composer:has(.cite-suggest:not([hidden])) .super-jump"), true, name + ": must hide #super-jump while #cite-suggest is open");
}
assert.equal(appSrc.includes("initSuperCiteSuggest"), true, "web/app.js must include initSuperCiteSuggest");

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-14T03:50:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const apiCalls = [];
  const scrolls = [];
  let submitCount = 0;
  let focusCalls = 0;

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "RECT";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        node.setAttribute(k, v);
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    const isM = /:is\(([^)]*)\)/.exec(sel);
    if (isM) return isM[1].split(",").some((alt) => matchesSimple(node, sel.slice(0, isM.index) + alt.trim() + sel.slice(isM.index + isM[0].length)));
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part || part.includes(":hover")) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part;
      const notHidden = rest.includes(":not([hidden])");
      if (notHidden) {
        if (node.hidden) ok = false;
        rest = rest.replace(/:not\(\[hidden\]\)/g, "");
      }
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const classes = [];
      rest = rest.replace(/\.([a-zA-Z0-9_-]+)/g, (_, c) => { classes.push(c); return ""; });
      const tag = rest.trim().toUpperCase();
      if (tag && tag !== "*" && node.tagName !== tag) ok = false;
      for (const c of classes) if (!node.classList.contains(c)) ok = false;
      for (const a of attrs) {
        const eq = a.indexOf("=");
        if (eq < 0) { if (!node.hasAttribute(a)) ok = false; }
        else {
          const k = a.slice(0, eq).trim();
          const want = a.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== want) ok = false;
        }
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(node, fn) {
    if (!node) return null;
    for (const c of node.children) {
      if (fn(c)) return c;
      const hit = walk(c, fn);
      if (hit) return hit;
    }
    return null;
  }
  function collect(node, fn, out = []) {
    if (!node) return out;
    for (const c of node.children) {
      if (fn(c)) out.push(c);
      collect(c, fn, out);
    }
    return out;
  }
  function serializeNode(node) {
    if (!node) return "";
    const tag = (node.tagName || "div").toLowerCase();
    const attrs = [];
    if (node.id) attrs.push('id="' + escAttr(node.id) + '"');
    if (node._className) attrs.push('class="' + escAttr(node._className) + '"');
    for (const [k, v] of Object.entries(node._attrs)) {
      if (k === "id" || k === "class") continue;
      attrs.push(k + '="' + escAttr(v) + '"');
    }
    const inner = node.children.length ? node.children.map(serializeNode).join("") : (node._textOnly || "");
    return "<" + tag + (attrs.length ? " " + attrs.join(" ") : "") + ">" + inner + "</" + tag + ">";
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const el = {
      id, tagName, nodeType: 1,
      children: [],
      dataset: {},
      _attrs: {},
      _className: "",
      _textOnly: "",
      style: { height: "", setProperty() {}, removeProperty() {} },
      hidden: false,
      value: "",
      selectionStart: 0,
      selectionEnd: 0,
      scrollTop: 0,
      scrollLeft: 0,
      clientWidth: 960,
      clientHeight: 600,
      offsetHeight: 40,
      offsetWidth: 520,
      get scrollHeight() {
        if (el === superInput) {
          const lines = Math.max(1, String(el.value || "").split("\n").length + Math.floor(String(el.value || "").length / 36));
          return 24 + lines * 22;
        }
        return Math.max(600, el.children.length * 140);
      },
      get isConnected() {
        let p = el;
        while (p) { if (p === htmlEl) return true; p = p.parentElement; }
        return false;
      },
      get childNodes() { return el.children; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get title() { return el._attrs.title || ""; },
      set title(v) { el.setAttribute("title", String(v || "")); },
      get innerHTML() { return el.children.length ? el.children.map(serializeNode).join("") : (el._textOnly || ""); },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      setAttribute(k, v) {
        const key = String(k), val = String(v ?? "");
        el._attrs[key] = val;
        if (key === "id") el.id = val;
        else if (key === "class") el.classList._setFromString(val);
        else if (key === "hidden") el.hidden = true;
        else if (key.startsWith("data-")) {
          const camel = key.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[camel] = val;
        }
      },
      getAttribute(k) {
        const key = String(k);
        if (key === "id") return el.id || null;
        if (key === "class") return el._className || null;
        if (key === "hidden") return el.hidden ? "" : null;
        return Object.prototype.hasOwnProperty.call(el._attrs, key) ? el._attrs[key] : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        const key = String(k);
        delete el._attrs[key];
        if (key === "hidden") el.hidden = false;
        if (key.startsWith("data-")) {
          const camel = key.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[camel];
        }
      },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const g of child.children.slice()) el.appendChild(g);
          child.children = [];
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el;
        child.parentNode = el;
        el.children.push(child);
        return child;
      },
      append(...nodes) {
        for (const n of nodes) {
          if (typeof n === "string") el._textOnly += n;
          else if (n && n.nodeType === 3) el._textOnly += n.textContent || "";
          else if (n) el.appendChild(n);
        }
      },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      before(n) { el.parentElement.insertBefore(n, el); },
      insertBefore(child, ref) {
        if (!ref) return el.appendChild(child);
        if (child.parentElement) child.parentElement.removeChild(child);
        const i = el.children.indexOf(ref);
        if (i < 0) return el.appendChild(child);
        child.parentElement = el;
        child.parentNode = el;
        el.children.splice(i, 0, child);
        return child;
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) el.children.splice(i, 1);
        child.parentElement = null;
        child.parentNode = null;
        return child;
      },
      replaceChild(next, old) {
        const i = el.children.indexOf(old);
        if (i < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el;
        next.parentNode = el;
        old.parentElement = null;
        old.parentNode = null;
        el.children.splice(i, 1, next);
        return old;
      },
      replaceChildren(...nodes) {
        for (const c of el.children.slice()) el.removeChild(c);
        for (const n of nodes) {
          if (typeof n === "string") el._textOnly += n;
          else if (n && n.nodeType === 3) el._textOnly += n.textContent || "";
          else if (n) el.appendChild(n);
        }
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) { return walk(el, (n) => matchesSimple(n, sel)); },
      querySelectorAll(sel) { return collect(el, (n) => matchesSimple(n, sel)); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const arr = listeners.get(type);
        if (arr) listeners.set(type, arr.filter((x) => x !== fn));
      },
      dispatchEvent(ev) {
        if (!ev.target) ev.target = el;
        if (!ev.preventDefault) ev.preventDefault = () => { ev.defaultPrevented = true; };
        if (!ev.stopPropagation) ev.stopPropagation = () => { ev.propagationStopped = true; };
        if (!ev.stopImmediatePropagation) ev.stopImmediatePropagation = () => { ev.immediateStopped = true; ev.propagationStopped = true; };
        for (const fn of (listeners.get(ev.type) || []).slice()) {
          fn.call(el, ev);
          if (ev.immediateStopped) break;
        }
        return !ev.defaultPrevented;
      },
      setSelectionRange(s, e) {
        el.selectionStart = s;
        el.selectionEnd = e;
      },
      requestSubmit() {
        submitCount++;
        el.dispatchEvent({ type: "submit", target: el });
      },
      focus() {
        document.activeElement = el;
        if (el === superInput) focusCalls++;
      },
      blur() {
        if (document.activeElement === el) document.activeElement = null;
        el.dispatchEvent({ type: "blur", target: el });
      },
      getBoundingClientRect() { return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 }; },
      getAnimations() { return []; },
      scrollIntoView(o) { scrolls.push({ el, o }); }, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
    });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : sel === "#super-composer" ? "FORM" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);

  const superComposer = getEl("#super-composer");
  const superJump = getEl("#super-jump");
  superJump.hidden = true;
  const superJumpBadge = getEl("#super-jump-badge");
  superJumpBadge.hidden = true;
  superJump.appendChild(superJumpBadge);
  const pendingWrap = getEl("#pending-wrap");
  const pendingList = getEl("#pending-list");
  const pendingBar = getEl("#pending-bar");
  pendingWrap.appendChild(pendingList);
  pendingWrap.appendChild(pendingBar);
  const citeSuggestWrap = getEl("#cite-suggest-wrap");
  const citeSuggest = getEl("#cite-suggest");
  citeSuggest.hidden = true;
  citeSuggestWrap.appendChild(citeSuggest);
  const cbox = makeEl("", "DIV");
  cbox.className = "cbox";
  const reDraft = getEl("#re-draft");
  reDraft.hidden = true;
  const reWho = makeEl("", "SPAN"); reWho.className = "re-who";
  const reTopic = makeEl("", "SPAN"); reTopic.className = "re-topic";
  const reT = makeEl("", "SPAN"); reT.className = "re-t";
  const reBtnClose = makeEl("", "BUTTON");
  reDraft.appendChild(reWho); reDraft.appendChild(reTopic); reDraft.appendChild(reT); reDraft.appendChild(reBtnClose);
  const superInput = getEl("#super-input");
  const sendBtn = makeEl("", "BUTTON");
  sendBtn.className = "send";
  cbox.appendChild(reDraft);
  cbox.appendChild(superInput);
  cbox.appendChild(sendBtn);
  const citeMarks = ["#", "@"].map((mark) => {
    const b = makeEl("", "BUTTON");
    b.className = "cite-mark";
    b.dataset.mark = mark;
    return cbox.appendChild(b), b;
  });
  superComposer.appendChild(superJump);
  superComposer.appendChild(pendingWrap);
  superComposer.appendChild(citeSuggestWrap);
  superComposer.appendChild(cbox);
  vCalico.appendChild(superComposer);
  body.appendChild(vCalico);

  for (const s of [
    "#app", "#login", "#router-kind", "#router-status", "#router-queue", "#router-ctx",
    "#crew", "#file-view", "#thread-drawer", "#td-title", "#td-meta", "#td-locate-root",
    "#td-input", "#td-send", "#td-workers", "#td-target", "#td-target-text", "#td-target-reset",
    "#td-close", "#td-scrim", "#td-handle", "#td-widen", "#np-threads-cnt", "#calico-threads-list",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const lang = opts.lang || "zh";
  const ls = new Map([["calico.lang", JSON.stringify(lang)]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", documentElement: htmlEl, body,
    title: "Calico", activeElement: null,
    hasFocus: () => true,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) return getEl(sel);
      if (sel === "#re-draft button") return reBtnClose;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) {
      const node = makeEl("", tag.toUpperCase());
      if (node.tagName === "TEMPLATE") {
        node.content = makeEl("", "FRAGMENT");
        Object.defineProperty(node, "innerHTML", {
          get() { return node.content.innerHTML; },
          set(v) { parseHtmlInto(node.content, v); },
        });
      }
      return node;
    },
    createTextNode(txt) { return { nodeType: 3, textContent: String(txt ?? "") }; },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of (docListeners.get(ev.type) || []).slice()) fn(ev);
      return true;
    },
  };

  function FakeDate(...args) {
    if (!(this instanceof FakeDate)) return new Date(fakeNow).toString();
    if (args.length === 0) return new Date(fakeNow);
    return new Date(...args);
  }
  FakeDate.now = () => fakeNow;
  FakeDate.parse = Date.parse;
  FakeDate.UTC = Date.UTC;
  FakeDate.prototype = Date.prototype;

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: lang === "en" ? "en-US" : "zh-CN", languages: [lang === "en" ? "en-US" : "zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    // Force JS mirror fallback path for grow() so textarea height updates are directly observable in VM tests.
    CSS: { escape: (s) => String(s), supports: (prop) => prop === "field-sizing" ? false : true },
    URLSearchParams, URL, AbortController, TextDecoder,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({
      boxSizing: "border-box", fontFamily: "sans-serif", fontSize: "14px", fontWeight: "400", fontStyle: "normal",
      letterSpacing: "normal", paddingTop: "12px", paddingRight: "16px", paddingBottom: "4px", paddingLeft: "16px",
      borderTopWidth: "0px", borderRightWidth: "0px", borderBottomWidth: "0px", borderLeftWidth: "0px", borderStyle: "none",
      lineHeight: "21px", textIndent: "0px", wordBreak: "normal", overflowWrap: "break-word", whiteSpace: "pre-wrap",
      minHeight: "44px", getPropertyValue: () => "",
    }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      apiCalls.push({ url: String(url), method: init.method || (init.body ? "POST" : "GET"), body: init.body, keepalive: !!init.keepalive, headers: init.headers || {} });
      const custom = opts.respond && await opts.respond(String(url), init);
      if (custom) return custom;
      return {
        ok: true, status: 200,
        headers: { get: () => "application/json" },
        json: async () => ({ ok: true }), text: async () => '{"ok":true}',
      };
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = () => {};
  ctx.window.removeEventListener = () => {};
  ctx.window.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  askUser = async (q) => confirm(q.title);",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    md: (s, o) => md(s, o),",
    "    parseUserParts: (s) => parseUserParts(s),",
    "    setReply: (e, o) => setReply(e, o),",
    "    getReplyTo: () => replyTo,",
    "    setPendingOpen: (v) => { pendingOpen = !!v; renderPendingBar(); },",
    "    getPendingOpen: () => pendingOpen,",
    "    sanitizeCiteLabel: (s) => sanitizeCiteLabel(s),",
    "    clipCiteLabel: (s, u) => clipCiteLabel(s, u),",
    "    buildCiteShortLabel: (e, o) => buildCiteShortLabel(e, o),",
    "    insertCiteTokenIntoValue: (v, s, e, l, id, o) => insertCiteTokenIntoValue(v, s, e, l, id, o),",
    "    extractHashCiteTrigger: (v, s, e) => extractHashCiteTrigger(v, s, e),",
    "    rankCiteCandidates: (es, q, o) => rankCiteCandidates(es, q, o),",
    "    isSuperCiteSuggestOpen: () => isSuperCiteSuggestOpen(),",
    "    getCiteSuggestState: () => ({ open: citeSuggestState.open, activeIdx: citeSuggestState.activeIdx, count: citeSuggestState.items.length, ids: citeSuggestState.items.map((x) => x.id) }),",
    "    setLang: (l) => { if (typeof window.CalicoI18n?.setLang === 'function') window.CalicoI18n.setLang(l); else ls.set('calico.lang', JSON.stringify(l)); },",
    "    composerMenus: () => window.__calicoComposerMenus,",
    "    setSessions: (o) => { state.agents = o.agents || []; ext = o.ext || []; hist = o.hist || []; },",
    "    renderSide: () => renderSide(),",
    "    openInlineAt: (id, inp) => { openInlineDecisionId = id; if (inp) bindInlineCiteSuggest(inp); },",
    "    scroller: () => viewScroller('calico'),",
    "    applyOnbComposer: (p) => applyOnbComposer(p),",
    "    extractSessionCiteTrigger: (v, s, e) => extractSessionCiteTrigger(v, s, e),",
    "    extractCiteTrigger: (v, s, e, h) => extractCiteTrigger(v, s, e, h),",
    "    mainCite: () => superInputEl()._cite,",
    "    sessionCiteRoute: (h) => sessionCiteRoute(h),",
    "    route: () => route(),",
    "    renderExtHead: () => renderExtHead(),",
    "    fileContextMachine: () => fileContextMachine(),",
    "    getRoute: () => ({ view, extCur }),",
    "    getLists: () => ({ ext, hist }),",
    "    paneSuggester: (i, id, a) => paneSuggester(i, id, a),",
    "    launchEarly: (b, u, o) => launchEarly(b, u, o),",
    "    forkPaneMsg: (b, m, s) => forkPaneMsg(b, m, s),",
    "    isLaunching: (id) => launchingPanes.has(id),",
    "    paneComposer: () => paneComposer,",
    "    sidKey: (h, s) => sidKey(h, s),",
    "    followReleasedPanes: (p, n) => followReleasedPanes(p, n),",
    "    receiveState: (s, o) => receiveStateSnapshot(s, o),",
    "    syncPaneEcho: (id, m) => syncPaneEcho(id, m),",
    "    paneEchoCount: (id) => paneEchoes.get(id)?.items.length || 0,",
    "    spyOpenWorker: (fn) => { openWorkerFromAnywhere = fn; },",
    "    linkHub: (h, s) => { hubs = [h]; remote.set(h.key, { online: !!s, state: tagState(s || {}, h, !!s) }); state = mergedState(); },",
    "    closeLiveSession: (o) => closeLiveSession(o),",
    "    loadHistory: (o) => loadHistory(o),",
    "  };",
    "})();",
  ].join("\n");
  assert.equal(appSrc.includes(marker), true, "failed to locate boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
  // The lazy /app-panels.js chunk (timers, memory, settings) as a browser has it once loaded.
  vm.runInContext(panelsSrc, ctx, { filename: "app-panels.js" });

  function flushRAF() {
    for (let guard = 0; guard < 12 && rafQueue.length; guard++) {
      const q = rafQueue;
      rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  function clickOn(target) {
    const ev = {
      type: "click", target, button: 0, detail: 1,
      defaultPrevented: false, propagationStopped: false, immediateStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
      stopImmediatePropagation() { this.immediateStopped = true; this.propagationStopped = true; },
    };
    let cur = target;
    while (cur && !ev.propagationStopped) {
      cur.dispatchEvent(ev);
      cur = cur.parentElement;
    }
    if (!ev.propagationStopped) {
      for (const fn of (docListeners.get("click") || []).slice()) fn(ev);
    }
    return ev;
  }
  function fireDoc(type, target, extra = {}) {
    const ev = {
      type, target,
      defaultPrevented: false, propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
      ...extra,
    };
    for (const fn of (docListeners.get(type) || []).slice()) fn(ev);
    return ev;
  }
  function typeInput(val, caret = val.length, caretEnd = caret, extra = {}) {
    superInput.value = val;
    superInput.selectionStart = caret;
    superInput.selectionEnd = caretEnd;
    superInput.dispatchEvent({ type: "input", target: superInput, ...extra });
  }
  function keydownInput(key, extra = {}) {
    const ev = {
      type: "keydown", key, target: superInput, timeStamp: fakeNow,
      shiftKey: false, metaKey: false, ctrlKey: false, altKey: false, isComposing: false, keyCode: 0,
      defaultPrevented: false, propagationStopped: false, immediateStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
      stopImmediatePropagation() { this.immediateStopped = true; this.propagationStopped = true; },
      ...extra,
    };
    superInput.dispatchEvent(ev);
    return ev;
  }

  return {
    T: ctx.__T, ctx, document, body, superThread, superComposer, superInput, citeSuggest, reDraft,
    apiCalls, scrolls, flushRAF, clickOn, fireDoc, typeInput, keydownInput,
    // This Hub's own session commands, in order: [action, target, input] of each POST /api/session/{action}.
    cmds: () => apiCalls.filter((c) => c.url.startsWith("/api/session/")).map((c) => { const b = JSON.parse(c.body); return [c.url.slice(13), b.target, b.input]; }),
    getSubmitCount: () => submitCount,
    getFocusCalls: () => focusCalls,
    citeMarks,
    advanceNow: (ms) => { fakeNow += ms; },
    runDueTimers: () => {
      for (const [id, t] of [...timers]) {
        if (t.at > fakeNow) continue;
        if (t.interval) t.at += t.interval; else timers.delete(id);
        t.fn();
      }
    },
    getNow: () => fakeNow,
    makeEl,
  };
}

// ─── 2. Pure auto-label sanitization, clipping & syntax safety tests ───
{
  const E = createEnv();
  const { T } = E;

  // Strip syntax-breaking chars [, ], (, ), \, newlines, markdown
  const clean1 = T.sanitizeCiteLabel("### **PR [37] (iOS)**\n\x60修复\x60 [链接](https://example.com)");
  assert.equal(/[\[\]()\\\n\r]/.test(clean1), false, "sanitizeCiteLabel must remove all syntax-breaking chars");
  assert.equal(clean1.includes("PR 37 iOS"), true, "sanitizeCiteLabel keeps readable core text");
  assert.equal(clean1.includes("链接"), true, "sanitizeCiteLabel unwraps markdown links");

  // Topic priority & natural 6-12 char clipping
  assert.equal(
    T.buildCiteShortLabel({ id: "e1042", role: "calico", topic: "v0.4.13 发布", text: "很长的正文内容在这里" }, { resolveTopic: false }),
    "v0.4.13 发布",
    "prefers explicit clean topic"
  );
  assert.equal(
    T.buildCiteShortLabel({ id: "e1043", role: "calico", topic: "PR [37] (iOS)\n修复", text: "正文" }, { resolveTopic: false }),
    "PR 37 iOS 修复",
    "sanitizes syntax-breaking chars in topic"
  );
  const clippedClause = T.buildCiteShortLabel({
    id: "e1044", role: "calico",
    text: "收到！先把 \x60orders\x60 复合索引的上线窗口排到今晚 23:00，用 \x60CONCURRENTLY\x60 建索引避免锁表。",
  }, { resolveTopic: false });
  assert.equal(/[\[\]()\\\n\r]/.test(clippedClause), false, "clipped body label is syntax-safe");
  assert.equal(clippedClause.startsWith("收到"), false, "strips leading pure ack phrase");
  assert.equal(clippedClause.length >= 6 && clippedClause.length <= 24, true, "clipped label stays compact (got: " + clippedClause + ")");

  // Preserves --flag prefix (not stripped as list bullet)
  const flagLbl = T.buildCiteShortLabel({
    id: "e1045", role: "calico", options: ["保留", "删除"],
    text: "--legacy-socket 怎么处理？",
  }, { resolveTopic: false });
  assert.equal(flagLbl.startsWith("--legacy-socket"), true, "preserves CLI flag leading dashes: " + flagLbl);

  // Fallbacks for unusable / media / code / noise entries
  assert.equal(T.buildCiteShortLabel({ id: "e1046", role: "calico", text: "\x60\x60\x60go\nfunc main(){}\n\x60\x60\x60" }, { resolveTopic: false }), "代码片段");
  assert.equal(T.buildCiteShortLabel({ id: "e1047", role: "user", text: "[image:/tmp/a.png]" }, { resolveTopic: false }), "图片消息");
  assert.equal(T.buildCiteShortLabel({ id: "e1048", role: "calico", text: "  [ ] ( ) \n  " }, { resolveTopic: false }), "历史消息");
  assert.equal(T.buildCiteShortLabel({ id: "e1049", role: "calico", options: ["A"], text: " [ ] ( ) " }, { resolveTopic: false }), "待拍板消息");

  // Round-trip safety: generated [label](#eID) MUST parse as .cite-pill in both md() and parseUserParts()
  const builtToken = "[" + clean1.slice(0, 12) + "](#e1042)";
  assert.equal(T.md("看看 " + builtToken).includes('a class="cite-pill"'), true, "sanitized token renders as .cite-pill in md()");
  assert.equal(T.parseUserParts("看看 " + builtToken).textHtml.includes('a class="cite-pill"'), true, "sanitized token renders as .cite-pill in parseUserParts()");
}

// ─── 3. Pure insertion spacing & caret math ───
{
  const E = createEnv();
  const { T } = E;
  const r1 = T.insertCiteTokenIntoValue("", 0, 0, "周四冻结", "e1042");
  assert.equal(r1.value, "[周四冻结](#e1042) ");
  assert.equal(r1.caret, r1.value.length);

  const r2 = T.insertCiteTokenIntoValue(r1.value, r1.caret, r1.caret, "旧参数弃用", "e1044");
  assert.equal(r2.value, "[周四冻结](#e1042) [旧参数弃用](#e1044) ", "consecutive insert avoids double space");
  assert.equal(r2.caret, r2.value.length);

  const r3 = T.insertCiteTokenIntoValue("请看前文", 4, 4, "周四冻结", "e1042");
  assert.equal(r3.value, "请看前文 [周四冻结](#e1042) ", "adds gentle space after non-whitespace");

  const r4 = T.insertCiteTokenIntoValue("前文 后文", 2, 2, "周四冻结", "e1042");
  assert.equal(r4.value, "前文 [周四冻结](#e1042) 后文", "avoids duplicate space before existing trailing space");
  assert.equal(r4.value.slice(r4.caret), "后文", "caret lands right after the space before 后文");

  const r5 = T.insertCiteTokenIntoValue("（", 1, 1, "周四冻结", "e1042");
  assert.equal(r5.value, "（[周四冻结](#e1042) ", "no extra space after opening bracket");

  const r6 = T.insertCiteTokenIntoValue("合并处理这两项：", 8, 8, "周四冻结", "e1042");
  assert.equal(r6.value, "合并处理这两项：[周四冻结](#e1042) ", "no redundant space after CJK fullwidth colon");
}

// ─── 4. Pure # trigger detection (anti-false-trigger iron rules) ───
{
  const E = createEnv();
  const { T } = E;
  assert.deepEqual({ ...T.extractHashCiteTrigger("#", 1) }, { start: 0, end: 1, query: "" });
  assert.deepEqual({ ...T.extractHashCiteTrigger("看下 #中启", 6) }, { start: 3, end: 6, query: "中启" });
  assert.deepEqual({ ...T.extractHashCiteTrigger("第一行\n#PR37", 9) }, { start: 4, end: 9, query: "PR37" });
  assert.deepEqual({ ...T.extractHashCiteTrigger("看下 #中启 后文", 6) }, { start: 3, end: 6, query: "中启" });
  assert.equal(T.extractHashCiteTrigger("# ", 2), null, "space after # (Markdown heading) must dismiss");
  assert.equal(T.extractHashCiteTrigger("# 标题", 4), null, "Markdown H1 heading must not trigger");
  assert.equal(T.extractHashCiteTrigger("##", 2), null, "Markdown H2 ## must not trigger");
  assert.equal(T.extractHashCiteTrigger("###", 3), null, "Markdown H3 ### must not trigger");
  assert.equal(T.extractHashCiteTrigger("#\n", 2), null, "newline after # must dismiss");
  assert.equal(T.extractHashCiteTrigger("[短标签](#e1042", 12), null, "inside markdown link (#eID must not trigger");
  assert.equal(T.extractHashCiteTrigger("https://example.com/#sec", 24), null, "URL fragment must not trigger");
  assert.equal(T.extractHashCiteTrigger("foo#bar", 7), null, "mid-word # must not trigger");
  assert.equal(T.extractHashCiteTrigger("/#foo", 5), null, "immediately after / must not trigger");
  assert.equal(T.extractHashCiteTrigger("#中启", 1, 3), null, "non-collapsed selection must not trigger");
}

// ─── 5. End-to-end integration: message button click, multi-insert, # suggest, keyboard, IME, touch & / mutual exclusion ───
{
  const E = createEnv({ lang: "zh" });
  const { T } = E;
  const entries = [
    { id: "e201", role: "user", at: "2026-12-14T01:00:00.000Z", text: "帮我查 PR #37 的按钮回归问题" },
    { id: "e202", role: "calico", at: "2026-12-14T01:02:00.000Z", topic: "PR #37 插件按钮", text: "已定位 PR #37 的消息操作栏槽位，补了稳定性测试。" },
    { id: "e203", role: "user", at: "2026-12-14T01:10:00.000Z", text: "中启这周的发布节奏定了吗？" },
    { id: "e204", role: "calico", at: "2026-12-14T01:12:00.000Z", topic: "中启发布窗口", text: "周四 18:00 冻结分支，周五上午发灰度。" },
    { id: "e205", role: "calico", at: "2026-12-14T01:15:00.000Z", topic: "旧参数弃用拍板", text: "--legacy-socket 是否直接移除？", options: ["保留警告", "直接移除"] },
    { id: "e206", role: "user", at: "2026-12-14T01:20:00.000Z", text: "手机端 390px 样式有溢出吗？" },
    { id: "e207", role: "calico", at: "2026-12-14T01:21:00.000Z", topic: "移动端 390px 适配", text: "已验证 390px 零横向溢出。", check: true },
    { id: "e208", role: "user", at: "2026-12-14T01:25:00.000Z", text: "暗色主题边框对比度也看一眼" },
    { id: "e209", role: "calico", at: "2026-12-14T01:26:00.000Z", topic: "深无彩石墨主题", text: "纯用 --bg-2 与 --line-2，零重阴影。" },
    { id: "e210", role: "event", at: "2026-12-14T01:27:00.000Z", tone: "info", ref: "wk-1", kind: "worker_noise", hidden: true, text: "wk-1 完成了一轮" },
  ];

  T.setView("calico");
  T.applyLiveSuper({
    router: { kind: "claude", status: "idle", alive: true },
    entries,
    hasPending: true,
    pending: [
      { id: "e205", kind: "opt", options: ["保留警告", "直接移除"], at: "2026-12-14T01:15:00.000Z" },
      { id: "e207", kind: "check", check: true, at: "2026-12-14T01:21:00.000Z" },
    ],
  }, { force: true });
  E.flushRAF();

  const callsAtStart = E.apiCalls.length;

  // 5a. The cite button is in the menu behind a message's "···" (both Calico and user messages, monochrome SVG, bilingual)
  const moreMenu = E.document.getElementById("msg-more-menu"), moreList = E.document.createElement("div");
  moreMenu.appendChild(moreList);
  moreMenu.hidePopover = () => {};
  const citeItem = (id) => {
    E.clickOn(E.superThread.querySelector('.msg-more-btn[data-msg-more="' + id + '"]'));
    return moreList.querySelector('.cite-act-btn[data-cite="' + id + '"]');
  };
  const citeBtn204 = citeItem("e204"), citeBtn205 = citeItem("e205"), citeBtn203 = citeItem("e203");
  assert.equal(citeBtn204?.textContent.trim(), "插入 # 引用", "Calico message's menu cites it");
  assert.equal(citeBtn203?.textContent.trim(), "插入 # 引用", "user message's menu cites it");
  const citeSvg204 = citeBtn204.querySelector("svg.ic-cite");
  const citeSvg203 = citeBtn203.querySelector("svg.ic-cite");
  assert.equal(Boolean(citeSvg204), true, "cite button uses monochrome inline SVG");
  assert.equal(citeSvg204.querySelector("path")?.getAttribute("d"), "M5 9h14.5M4.5 15H19M10.5 4.5 8 19.5M16 4.5 13.5 19.5", "Calico cite button renders slanted # glyph");
  assert.equal(citeSvg204.querySelector("rect"), null, "Calico cite button no longer renders old pill rect");
  assert.equal(citeSvg203?.querySelector("path")?.getAttribute("d"), "M5 9h14.5M4.5 15H19M10.5 4.5 8 19.5M16 4.5 13.5 19.5", "user cite button renders slanted # glyph");

  // 5b. Click message cite buttons with existing draft & mid-text caret + consecutive multi-cite insertion
  E.superInput.value = "请结合这两条结论看看";
  E.superInput.setSelectionRange(3, 3); // "请结合|这两条结论看看"
  E.clickOn(citeBtn204);
  assert.equal(E.superInput.value, "请结合 [中启发布窗口](#e204) 这两条结论看看", "inserts at exact caret without losing draft");
  assert.equal(E.superInput.selectionStart, "请结合 [中启发布窗口](#e204) ".length, "caret positioned right after inserted cite + space");
  assert.equal(E.document.activeElement, E.superInput, "auto-focuses #super-input");
  assert.equal(E.getFocusCalls() >= 1, true, "focus() invoked");
  assert.equal(Boolean(E.superInput.style.height), true, "triggers textarea grow height adaptation");

  // Consecutive second cite click inserts immediately after first without double space
  E.clickOn(citeBtn205);
  assert.equal(E.superInput.value, "请结合 [中启发布窗口](#e204) [旧参数弃用拍板](#e205) 这两条结论看看", "consecutive cite click inserts second pill cleanly");
  assert.equal(E.superInput.selectionStart, "请结合 [中启发布窗口](#e204) [旧参数弃用拍板](#e205) ".length);

  // 5c. # autocomplete opens on bare # (capped at <=7, newest-first, zero events, zero network)
  E.typeInput("#", 1);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "bare # opens cite suggest");
  assert.equal(E.citeSuggest.hidden, false);
  const stBare = T.getCiteSuggestState();
  assert.equal(stBare.count, 7, "capped at 7 compact items (6-8 range)");
  assert.equal(stBare.ids[0], "e209", "newest message ranked first on bare #");
  assert.equal(stBare.ids.includes("e210"), false, "event chatter excluded from cite candidates");
  assert.equal(E.superInput.getAttribute("aria-expanded"), "true");
  assert.equal(E.superInput.getAttribute("aria-activedescendant"), "cite-suggest-opt-0");

  // Pending card indicator dot appears on e205 option
  const opt205 = E.citeSuggest.querySelector('.cite-suggest-item[data-cite-id="e205"]');
  assert.equal(Boolean(opt205 && opt205.querySelector(".cite-pending-dot")), true, "open pending card displays 5px .cite-pending-dot");

  // 5d. Matching priority: #PR37 matches PR #37, #e204 matches exact ID, #中启 matches topic
  E.typeInput("参考 #PR37", 8);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "#PR37 opens matches");
  assert.equal(T.getCiteSuggestState().ids[0], "e202", "#PR37 prioritizes topic match PR #37 over user body mention");

  E.typeInput("参考 #e204", 8);
  assert.equal(T.getCiteSuggestState().ids[0], "e204", "exact ID #e204 ranks #1");

  // Zero match silently hides
  E.typeInput("参考 #不存在的词xyz", 12);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "0 matches silently closes popup");
  assert.equal(E.citeSuggest.hidden, true);

  // Space after # (Markdown heading) or newline immediately closes
  E.typeInput("#", 1);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  E.typeInput("# 标题", 4);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "space after # closes immediately");
  E.typeInput("#", 1);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  E.typeInput("#\n", 2);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "newline after # closes immediately");

  // 5e. Keyboard navigation: ArrowDown / ArrowUp / Enter (no form submit!) / Tab
  E.typeInput("看下 #", 4);
  assert.equal(T.getCiteSuggestState().activeIdx, 0);
  const evDown = E.keydownInput("ArrowDown");
  assert.equal(evDown.defaultPrevented, true);
  assert.equal(T.getCiteSuggestState().activeIdx, 1);
  assert.equal(E.superInput.getAttribute("aria-activedescendant"), "cite-suggest-opt-1");
  const evUp = E.keydownInput("ArrowUp");
  assert.equal(evUp.defaultPrevented, true);
  assert.equal(T.getCiteSuggestState().activeIdx, 0);
  E.keydownInput("ArrowUp"); // wrap to last
  assert.equal(T.getCiteSuggestState().activeIdx, 6);
  E.keydownInput("ArrowDown"); // wrap back to 0
  assert.equal(T.getCiteSuggestState().activeIdx, 0);

  const submitsBeforeEnter = E.getSubmitCount();
  const evEnter = E.keydownInput("Enter");
  assert.equal(evEnter.defaultPrevented, true);
  assert.equal(E.getSubmitCount(), submitsBeforeEnter, "Enter picking cite must NOT submit composer form");
  assert.equal(T.isSuperCiteSuggestOpen(), false, "Enter closes cite suggest");
  assert.equal(E.superInput.value, "看下 [深无彩石墨主题](#e209) ", "Enter replaces # token with cite pill + trailing space");
  assert.equal(E.superInput.selectionStart, E.superInput.value.length);

  // Tab also picks highlighted candidate
  E.typeInput(E.superInput.value + "#中启", (E.superInput.value + "#中启").length);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  const evTab = E.keydownInput("Tab");
  assert.equal(evTab.defaultPrevented, true);
  assert.equal(T.isSuperCiteSuggestOpen(), false);
  assert.equal(E.superInput.value, "看下 [深无彩石墨主题](#e209) [中启发布窗口](#e204) ", "Tab inserts second cite cleanly");

  // 5f. Escape closes cite suggest WITHOUT clearing active replyTo quote, and suppresses same # position
  T.setReply(entries[3], { mode: "quote", focus: false });
  assert.equal(T.getReplyTo()?.entry, "e204");
  E.typeInput("#中", 2);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  const evEsc = E.keydownInput("Escape");
  assert.equal(evEsc.defaultPrevented, true);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "Escape closes cite suggest");
  assert.equal(T.getReplyTo()?.entry, "e204", "Escape closing cite suggest must NOT wipe replyTo");
  E.typeInput("#中启", 3);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "continuing same dismissed # token stays quiet");
  E.typeInput("#中启 #PR", 7);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "new # token at different position opens again");

  // Outside click closes
  E.fireDoc("pointerdown", E.body);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "outside pointerdown closes cite suggest");

  // 5g. Touch / iOS Safari pointerdown -> pointerup -> blur -> click sequence still picks candidate cleanly
  E.typeInput("#PR37", 5);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  const firstOpt = E.citeSuggest.querySelector('.cite-suggest-item[data-cite-idx="0"]');
  assert.equal(Boolean(firstOpt), true);
  E.citeSuggest.dispatchEvent({ type: "pointerdown", target: firstOpt });
  E.fireDoc("pointerup", firstOpt);
  E.superInput.blur(); // iOS Safari blurs textarea between touchend and click!
  assert.equal(T.isSuperCiteSuggestOpen(), true, "touch blur during tap window must NOT prematurely close popup before click");
  E.clickOn(firstOpt);
  assert.equal(T.isSuperCiteSuggestOpen(), false);
  assert.equal(E.superInput.value, "[PR #37 插件按钮](#e202) ", "touch tap inserts selected cite");

  // 5h. IME composition safety (Chrome/Firefox isComposing/229 + macOS Pinyin space + Safari Bug 165004)
  E.typeInput("#", 1);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  E.superInput.dispatchEvent({ type: "compositionstart", target: E.superInput, timeStamp: E.getNow() });
  // macOS Pinyin puts temporary space inside underlined pinyin ("#zhong qi") during composition
  E.typeInput("#zhong qi", 9, 9, { isComposing: true });
  assert.equal(T.isSuperCiteSuggestOpen(), true, "temporary IME pinyin space must NOT prematurely kill open suggest");
  const evImeEnter = E.keydownInput("Enter", { isComposing: true, keyCode: 229 });
  assert.equal(evImeEnter.defaultPrevented, false, "IME confirming Enter (isComposing/229) must NOT be hijacked");
  assert.equal(E.superInput.value, "#zhong qi", "IME Enter must NOT replace raw pinyin");
  // Simulate Safari WebKit bug 165004: compositionend arrives 5ms BEFORE confirming Enter keydown!
  E.superInput.value = "#中启";
  E.superInput.setSelectionRange(3, 3);
  E.superInput.dispatchEvent({ type: "compositionend", target: E.superInput, timeStamp: E.getNow() });
  assert.equal(T.isSuperCiteSuggestOpen(), true, "compositionend filters candidates for committed Chinese text");
  assert.equal(T.getCiteSuggestState().ids[0], "e204");
  E.advanceNow(5);
  const submitsBeforeSafariEnter = E.getSubmitCount();
  const evSafariEnter = E.keydownInput("Enter", { isComposing: false, keyCode: 13 });
  assert.equal(evSafariEnter.defaultPrevented, true, "Safari post-composition Enter (<50ms) is prevented from submitting/picking");
  assert.equal(E.getSubmitCount(), submitsBeforeSafariEnter, "Safari post-composition Enter must NOT submit form");
  assert.equal(E.superInput.value, "#中启", "Safari post-composition Enter must NOT prematurely insert candidate");
  assert.equal(T.isSuperCiteSuggestOpen(), true, "menu remains open for explicit second Enter");
  // Now 120ms later, explicit Enter confirms the cite pick!
  E.advanceNow(120);
  E.keydownInput("Enter", { isComposing: false, keyCode: 13 });
  assert.equal(E.superInput.value, "[中启发布窗口](#e204) ", "explicit Enter after composition inserts cite cleanly");
  assert.equal(T.isSuperCiteSuggestOpen(), false);

  // 5i. Mutual exclusion with / slash menu and #pending-list
  E.typeInput("#中启", 3);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  // Opening slash menu closes # cite suggest immediately
  E.fireDoc("calico:composer-menu-open", E.document, { detail: { kind: "slash" } });
  assert.equal(T.isSuperCiteSuggestOpen(), false, "opening / menu immediately closes # cite suggest");
  // While / menu is active, typing # stays suppressed and never steals keyboard
  E.typeInput("text #中启", 8);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "while / menu is active, # cite suggest stays suppressed");
  const evSlashDown = E.keydownInput("ArrowDown");
  assert.equal(evSlashDown.defaultPrevented, false, "suppressed # cite suggest does not steal ArrowDown from / menu");
  // Closing / menu restores # cite suggest
  E.fireDoc("calico:composer-menu-close", E.document, { detail: { kind: "slash" } });
  E.typeInput("text #中启", 8);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "closing / menu allows # cite suggest again");

  // Also verify DOM-visible #slash-menu mutual exclusion
  const slashMenu = E.makeEl("slash-menu", "DIV");
  slashMenu.className = "slash-menu";
  slashMenu.hidden = false;
  E.superComposer.appendChild(slashMenu);
  E.typeInput("text #PR", 8);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "visible #slash-menu DOM node suppresses # cite suggest");
  slashMenu.hidden = true;
  E.typeInput("text #PR", 8);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "hiding #slash-menu restores # cite suggest");

  // Mutual exclusion with #pending-list
  T.setPendingOpen(true);
  assert.equal(T.getPendingOpen(), true);
  E.typeInput("#PR", 3);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  assert.equal(T.getPendingOpen(), false, "opening # cite suggest closes expanded #pending-list");

  // Switching to English updates the "···" in place, its menu and the listbox aria-label
  T.setLang("en");
  E.flushRAF();
  for (const id of ["e204", "e203"]) {
    assert.equal(E.superThread.querySelector('.msg-more-btn[data-msg-more="' + id + '"]').getAttribute("aria-label"), "More", "English switch updates " + id + "'s ··· in place");
    assert.equal(citeItem(id).textContent.trim(), "Cite with #");
  }
  assert.equal(E.citeSuggest.getAttribute("aria-label"), "Cite a topic or message", "English switch updates listbox aria-label");

  // Zero network requests triggered by any cite/autocomplete operation!
  assert.equal(E.apiCalls.length, callsAtStart, "inline cite button and # autocomplete must fire zero network requests");
}

// ─── 5b. Markdown newline: every newline combo continues lists; send keys stay untouched ───
{
  const E = createEnv({ lang: "zh" });
  const setSendKey = (k) => E.ctx.localStorage.setItem("calico.sendKey", JSON.stringify(k));
  // Caret at "|"; returns the result with the caret marked, or null when Enter stays native.
  const enter = (src, extra) => {
    E.typeInput(src.replace("|", ""), src.indexOf("|"));
    if (!E.keydownInput("Enter", extra).defaultPrevented) return null;
    const v = E.superInput.value, c = E.superInput.selectionStart;
    return v.slice(0, c) + "|" + v.slice(c);
  };
  const shift = { shiftKey: true }, ctrl = { ctrlKey: true }, meta = { metaKey: true };
  assert.equal(enter("- a|", shift), "- a\n- |");
  assert.equal(enter("x\n  9) a|", ctrl), "x\n  9) a\n  10) |", "Ctrl+Enter continues numbered items");
  assert.equal(enter("- a|b", meta), "- a\n- |b", "⌘Enter splits an item");
  assert.equal(enter("- a\n- |", shift), "- a\n|", "empty item ends the list");
  assert.equal(enter("plain|", ctrl), "plain\n|", "mod+Enter on plain text still inserts a newline");
  assert.equal(enter("plain|", shift), null, "Shift+Enter on plain text stays native");
  assert.equal(enter("~~~\n1. a|", shift), null, "no list continuation inside a fence");
  assert.equal(enter("~~~\nx\n~~~\n1. a|", shift), "~~~\nx\n~~~\n1. a\n2. |", "closed fence resumes lists");
  setSendKey("mod");
  assert.equal(enter("1. a|"), "1. a\n2. |");
  assert.equal(enter("  x|"), "  x\n  |", "plain indented line keeps indentation");
  assert.equal(enter("plain|"), null);
  assert.equal(enter("- a|", { metaKey: true, shiftKey: true }), "- a\n- |", "Shift+⌘Enter is a newline, not send");
  assert.equal(E.getSubmitCount(), 0);
  E.typeInput("");
  E.keydownInput("Enter", meta);
  assert.equal(E.getSubmitCount(), 1, "⌘Enter sends in mod mode");
  setSendKey("enter");
  E.typeInput("- a");
  E.keydownInput("Enter");
  assert.equal(E.getSubmitCount(), 2, "Enter on a list item still sends");
  assert.equal(E.superInput.value, "");
}

// ─── 6. @ session references: own sessions with native ids, email-safe, multi-pick, by link (the hub gives the ID on send) ───
const json = (v) => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => v, text: async () => JSON.stringify(v) });
const tick = async (E) => { for (let i = 0; i < 3; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
const section6 = (async () => {
  const E = createEnv({ lang: "zh" });
  const { T } = E;
  T.setView("calico");
  const LIVE = "019a0000-0000-7000-8000-0000000000a1";
  const DESK = "019b2a10-7c3e-7d21-9f40-12e1067bf381";
  T.setSessions({
    agents: [
      { pane_id: "w1:p1", workspace_id: "w1", name: "a1", kind: "codex", is_agent: true, status: "idle", session: LIVE, cwd: "/Users/dev/ai/calico", title: "项目记忆讨论", machine: "", updated: "2026-12-14T03:40:00.000Z" },
    ],
    ext: [
      { id: "claude-2@mac2", kind: "claude", session: DESK, machine: "mac2", title: "同 ID 的 Claude", live: false, updated: "2026-12-14T02:00:00.000Z" },
      { id: "codex-1@mac2", kind: "codex", session: DESK, machine: "mac2", cwd: "/Users/dev/website", title: "GPU 碎片整理", live: false, updated: "2026-12-14T03:00:00.000Z" },
      { id: "codex-3", kind: "codex", session: "e1067bf381", title: "短 ID Codex", live: false, updated: "2026-12-14T03:20:00.000Z" },
      { id: "claude-9!peer", kind: "claude", session: "peer-1", hub: "peer", title: "Peer hub 会话", live: false, updated: "2026-12-14T03:30:00.000Z" },
    ],
    hist: [
      { id: "h7", kind: "claude", session: "c0ffee-ended", cwd: "/Users/dev/ai/calico", title: "Agent 会话模型设计", ended: "2026-12-13T03:00:00.000Z" },
      { id: "h8", kind: "claude", session: "", title: "没有原生 ID", ended: "2026-12-13T04:00:00.000Z" },
    ],
  });
  const callsAtStart = E.apiCalls.length;

  assert.equal(T.extractSessionCiteTrigger("发给 a@b", 6), null, "email-like a@b must not trigger");
  assert.equal(T.extractSessionCiteTrigger("mail@", 5), null, "@ after an ASCII word char must not trigger");
  assert.deepEqual({ ...T.extractSessionCiteTrigger("看下@项目", 5) }, { start: 2, end: 5, query: "项目", mark: "@" });
  assert.equal(T.extractCiteTrigger("看 #", 3), null, "# cites Calico's messages only where a composer asks for it (the main one)");
  assert.equal(T.extractCiteTrigger("看 #", 3, 3, true)?.start, 2);

  E.typeInput("发邮件给 me@example.com", 18);
  assert.equal(T.isSuperCiteSuggestOpen(), false, "typing an email never opens the session menu");

  E.typeInput("看看 @", 4);
  assert.equal(T.isSuperCiteSuggestOpen(), true, "bare @ opens own sessions");
  assert.deepEqual([...T.getCiteSuggestState().ids], ["p:w1:p1", "x:codex-1@mac2", "x:claude-2@mac2", "h:h7"], "newest first; peer-hub, id-less and short-id Codex sessions excluded");
  assert.equal(E.citeSuggest.getAttribute("aria-label"), "引用会话");

  const submits = E.getSubmitCount();
  E.typeInput("看看 @GPU", 7);
  assert.deepEqual([...T.getCiteSuggestState().ids], ["x:codex-1@mac2"], "@ filters by title");
  assert.equal(E.citeSuggest.innerHTML.includes("mac2 · codex"), true, "summary leads with the machine: " + E.citeSuggest.innerHTML);
  E.keydownInput("Enter");
  assert.equal(E.getSubmitCount(), submits, "picking a session must not send");
  const tokA = "[GPU 碎片整理](#/s/codex/" + DESK + "@mac2?cwd=~/website)";
  assert.equal(E.superInput.value, "看看 " + tokA + " ", "the pick goes in at once by its link, by kind, full id and machine");

  E.typeInput(E.superInput.value + "和 @Agent", (E.superInput.value + "和 @Agent").length);
  E.keydownInput("Tab");
  const tokB = "[Agent 会话模型设计](#/s/claude/c0ffee-ended?cwd=~/ai/calico)";
  assert.equal(E.superInput.value, "看看 " + tokA + " 和 " + tokB + " ", "second @ pick appends another reference");
  assert.equal(E.apiCalls.length, callsAtStart, "picking asks the hub nothing: it gives the ID as the message is sent");

  // A list left over from a draft that changed or went picks nothing: the key does as usual.
  E.typeInput("再看 @GPU", 6);
  assert.equal(T.isSuperCiteSuggestOpen(), true);
  E.superInput.value = "别的草稿"; // switched under it, by code
  assert.equal(E.keydownInput("Tab").defaultPrevented, false);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen()], ["别的草稿", false], "a stale list inserts nothing");
  E.typeInput("再看 @GPU", 6);
  E.superInput.value = "再看 @CPU"; // another draft, the same place
  assert.equal(E.keydownInput("Tab").defaultPrevented, false);
  assert.equal(E.superInput.value, "再看 @CPU", "a list for another query inserts nothing");
  E.typeInput("hi @", 4);
  E.superInput.dispatchEvent({ type: "calico:sent" }); // bindComposer, once it took the draft
  assert.equal(T.isSuperCiteSuggestOpen(), false, "a sent draft takes its list along");
  E.typeInput("hi @", 4);
  E.superInput.dispatchEvent({ type: "calico:draft" }); // bindComposer, showing another draft (a scope switch)
  assert.equal(T.isSuperCiteSuggestOpen(), false, "so does a draft switched in");
  // Where Enter and Tab must not steal a typed @path (an agent's box), only an item picked out first is taken.
  T.mainCite().choose = true;
  E.typeInput("看看 @GPU", 7);
  assert.equal(E.keydownInput("Tab").defaultPrevented, false);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen()], ["看看 @GPU", false], "nothing picked out: Tab and Enter do as usual");
  E.typeInput("看看 @GPU", 7);
  E.keydownInput("ArrowDown");
  E.keydownInput("Tab");
  assert.equal(E.superInput.value, "看看 " + tokA + " ", "an item picked out by the arrows goes in");
  E.typeInput("@GPU @GPU", 4);
  E.keydownInput("ArrowDown");
  E.typeInput("@GPU @GPU", 9); // on to the other @ (End)
  assert.equal(E.keydownInput("Tab").defaultPrevented, false);
  assert.equal(E.superInput.value, "@GPU @GPU", "picked out at one @, not at another");
  T.mainCite().choose = false;

  const html = T.parseUserParts("看看 [GPU 碎片整理](#s7) ").textHtml; // as the hub keeps the sent message (sessionRefsIn)
  assert.equal(html.includes('class="cite-pill is-session" href="#s7" data-ref="s7"'), true, "sent reference renders as a link back: " + html);
  assert.equal(html.includes("@GPU 碎片整理"), true);
  const short = "[GPU 碎片整理](#s7)", read = "\u0060calico session show s7\u0060";
  for (const hint of ["（可用 " + read + " 读取）", " (read it with " + read + ")"]) {
    const body = "看看 " + short;
    assert.equal(T.parseUserParts(body + hint + " ").textHtml, html, "the agent's hint stays out of the bubble");
    assert.equal(T.parseUserParts(body + hint).bodyRaw, body, "copy and fork drafts keep only the link");
    const other = body + hint.replace("s7", "s8");
    assert.equal(T.parseUserParts(other).bodyRaw, other, "different session: ordinary text");
  }
  assert.equal(T.parseUserParts("[旧](#/s/codex/" + DESK + "@mac2)").textHtml.includes('href="#/s/codex/' + DESK + '@mac2"'), true, "older long links still render");


  assert.equal(T.sessionCiteRoute("#/s/codex/" + DESK + "@mac2?cwd=~/website"), "#/x/codex-1%40mac2", "engine must match: same id under Claude is another session");
  assert.equal(T.sessionCiteRoute("#/s/claude/" + DESK + "@mac2"), "#/x/claude-2%40mac2");
  assert.equal(T.sessionCiteRoute("#/s/claude/c0ffee-ended"), "#/h/h7");
  assert.equal(T.sessionCiteRoute("#/s/codex/" + LIVE), "#/p/w1%3Ap1");
  assert.equal(T.sessionCiteRoute("#/s/codex/" + DESK), "#/s/codex/" + DESK, "machine must match exactly; no guessing: unlisted here reads read-only here, never mac2's row");

  // One conversation once: a row of no sid naming the full native session of one shown (a pane's, under its sid) is
  // that one, as is a row with a sid naming one shown by a row of none; of ended records, the newest. Another
  // machine's or agent's same session is another.
  const RUN = "019c0000-0000-7000-8000-0000000000d1", OUT = "019c0000-0000-7000-8000-0000000000d2", END = "019c0000-0000-7000-8000-0000000000d3";
  const at = (h) => "2026-12-15T0" + h + ":00:00.000Z";
  T.setSessions({
    agents: [{ pane_id: "w2:p1", workspace_id: "w2", name: "a2", kind: "codex", is_agent: true, status: "idle", sid: "sid-run", session: RUN, cwd: "/tmp", title: "在跑", machine: "", updated: at(9) }],
    ext: [
      { id: "codex-run", kind: "codex", session: RUN, title: "旧样本", live: false, updated: at(8) },
      { id: "codex-run@mac2", kind: "codex", session: RUN, machine: "mac2", title: "另一台", live: false, updated: at(7) },
      { id: "codex-out", kind: "codex", session: OUT, title: "外部", live: false, updated: at(6) },
    ],
    hist: [
      { id: "h9", kind: "codex", sid: "sid-run", session: RUN, title: "同 sid", ended: at(5) },
      { id: "h10", kind: "codex", session: RUN, title: "同会话", ended: at(5) },
      { id: "h11", kind: "codex", sid: "sid-out", session: OUT, title: "外部结束", ended: at(5) },
      { id: "h12", kind: "codex", sid: "sid-end", session: END, title: "旧结束", ended: at(3) },
      { id: "h13", kind: "codex", session: END, title: "新结束", ended: at(4) },
      { id: "h14", kind: "claude", session: RUN, title: "Claude 同 ID", ended: at(2) },
    ],
  });
  E.typeInput("@", 1);
  assert.deepEqual([...T.getCiteSuggestState().ids], ["p:w2:p1", "x:codex-run@mac2", "x:codex-out", "h:h13", "h:h14"], "each conversation once");
  E.typeInput("");
})();

// ─── 6b. # lists topics over messages, in a comment's box too; the # and @ buttons ───
{
  const E = createEnv({ lang: "zh" });
  const { T } = E, at = (m) => "2026-12-14T03:" + m + ":00.000Z";
  T.setView("calico");
  const msg = (n, topic, text) => ({ id: "e" + n, role: "calico", topic, text, at: at(10 + n) });
  T.applyLiveSuper({
    router: { alive: true, status: "idle" }, workers: [], pending: [], pinned: [],
    entries: [msg(1, "灰度发布", "放量到 10%"), msg(2, "灰度发布", "放量到 20%"), msg(3, "搜索性能", "P99 降了"), msg(4, "旧事", "做完了"), msg(5, "", "随口一说")],
    topics: [{ root_id: "e3", latest_id: "e3", latest_at: at(13), topic: "搜索性能", preview: "P99 降了", total_count: 1 }],
    threads: [
      { root_id: "e3", latest_id: "e3", latest_at: at(13), topic: "搜索性能", total_count: 1 },
      { root_id: "e1", latest_id: "e2", latest_at: at(12), topic: "灰度发布", preview: "放量到 20%", total_count: 2, pinned: true },
      { root_id: "e4", latest_id: "e4", latest_at: at(14), topic: "旧事", total_count: 1, closed: true },
      { root_id: "e5", latest_id: "e5", latest_at: at(15), title: "随口一说", total_count: 1 },
    ],
  });
  const shown = () => ({ ids: [...T.getCiteSuggestState().ids], secs: [...E.citeSuggest.innerHTML.matchAll(/cite-suggest-sec"[^>]*>([^<]*)/g)].map((m) => m[1]) });
  E.typeInput("#");
  assert.deepEqual(shown(), { ids: ["topic:e3", "topic:e1", "e5", "e4", "e1"], secs: ["话题", "消息"] },
    "active topics first; none closed, none that is one unnamed message; a topic's latest message is not listed again");
  E.typeInput("#随口");
  assert.deepEqual(shown(), { ids: ["e5"], secs: [] }, "messages alone need no heading");
  E.typeInput("继续 #灰度");
  E.keydownInput("Enter");
  assert.equal(E.superInput.value, "继续 [灰度发布](#e2) ", "a topic is cited by its latest message");

  const [hash, session] = E.citeMarks, press = (b) => { E.superInput.selectionStart = E.superInput.selectionEnd = E.superInput.value.length; b.dispatchEvent({ type: "click", target: b }); };
  E.typeInput("看下");
  press(hash);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen(), hash.getAttribute("aria-expanded")], ["看下 #", true, "true"]);
  press(hash);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen(), hash.getAttribute("aria-expanded")], ["看下 #", false, "false"], "pressed again: shut, the draft as it is");
  press(hash);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen()], ["看下 #", true], "and open again, no second #");
  E.typeInput("看下");
  press(session);
  assert.deepEqual([E.superInput.value, T.isSuperCiteSuggestOpen()], ["看下", false], "@ with no session to cite types nothing");
  T.setSessions({ hist: [{ id: "h7", kind: "claude", session: "c0ffee-ended", title: "缓存策略", ended: at(1) }] });
  press(session);
  assert.deepEqual([E.superInput.value, shown().ids], ["看下 @", ["h:h7"]]);
  E.typeInput("");

  T.applyOnbComposer("none"); // no engine yet: the composer is locked, and they with it
  assert.deepEqual(E.citeMarks.map((b) => b.disabled), [true, true]);
  T.applyOnbComposer("inactive");
  assert.deepEqual(E.citeMarks.map((b) => b.disabled), [false, false]);

  // A comment's box: topics and messages by #, over the page; @ stays as typed.
  const box = E.makeEl("", "FORM"), inp = E.makeEl("", "TEXTAREA"), rect = (top, bottom) => () => ({ top, bottom, left: 200, right: 1000, width: 800, height: bottom - top });
  box.dataset.inlineBox = inp.dataset.inlineInput = "e3";
  box.appendChild(inp);
  E.superThread.appendChild(box);
  box.closest = (s) => (s === "#td-body" ? null : box);
  inp.closest = () => box;
  Object.defineProperty(inp, "isConnected", { value: true });
  box.getBoundingClientRect = rect(300, 340);
  T.scroller().getBoundingClientRect = rect(60, 700);
  T.openInlineAt("e3", inp);
  const type = (v) => { inp.value = v; inp.selectionStart = inp.selectionEnd = v.length; inp.dispatchEvent({ type: "input", target: inp }); };
  type("参考 @");
  assert.equal(T.isSuperCiteSuggestOpen(), false, "@ is not for comments");
  type("参考 #灰度");
  const wrap = E.citeSuggest.parentElement;
  assert.deepEqual([T.isSuperCiteSuggestOpen(), wrap.classList.contains("is-floating"), wrap.parentElement === E.body], [true, true, true]);
  E.citeSuggest.dispatchEvent({ type: "click", target: E.citeSuggest.querySelector(".cite-suggest-item"), preventDefault() {}, stopPropagation() {} });
  assert.equal(inp.value, "参考 [灰度发布](#e2) ");
  type("参考 #灰度");
  T.openInlineAt(null); // the card was settled elsewhere: its box goes with the next render
  box.getBoundingClientRect = rect(0, 0);
  T.renderSuper({});
  assert.equal(T.isSuperCiteSuggestOpen(), false, "the list goes with its box");
  E.typeInput("#");
  assert.deepEqual([wrap.classList.contains("is-floating"), wrap.parentElement === E.superComposer], [false, true], "back above the composer");

  // A pane's composer has the plan on top in its box, and maybe notes: the list opens under both, by the words.
  const form = E.makeEl("", "FORM"), cbox = E.makeEl("", "DIV"), parts = ["plan", "reply-notes", "files"].map((c) => { const e = E.makeEl("", "DIV"); e.className = c; cbox.appendChild(e); return e; });
  cbox.className = "cbox";
  form.appendChild(cbox);
  E.superInput._cite.form = form;
  E.typeInput("");
  E.typeInput("#");
  assert.deepEqual([wrap.parentElement === cbox, cbox.children.indexOf(wrap), cbox.children.indexOf(parts[2])], [true, 2, 3]);
}

// ─── 7. Unlisted @ reference: read-only by exact kind, full id and machine; stale replies isolated ───
section6.then(async () => {
  const slow = [];
  const E = createEnv({ lang: "zh", respond: (url) => (url.startsWith("/api/transcript?") ? new Promise((r) => slow.push(r)) : null) });
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  const resp = (status, body) => ({ ok: status < 300, status, headers: { get: () => "application/json" }, text: async () => JSON.stringify(body) });
  const tick = async () => { await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return tick(); };
  const reads = () => E.apiCalls.filter((c) => c.url.startsWith("/api/transcript?")).map((c) => Object.fromEntries(new URLSearchParams(c.url.split("?")[1])));
  const readOnly = (why) => {
    for (const s of ["#x-takeover", "#x-composer", "#x-working"]) assert.equal($x(s).hidden, true, s + " hidden: " + why);
    assert.equal($x("#x-tag").textContent, "只读", why);
    assert.equal($x("#x-status").textContent, "", why);
  };
  const A = "019c0000-0000-7000-8000-0000000000c3";
  T.setSessions({ ext: [{ id: "live-1", kind: "claude", session: "live-s", live: true, status: "working", app: "Terminal" }] });
  await go("#/x/live-1");
  assert.equal($x("#x-working").hidden, false);

  // A (slow) → B → A again: only the latest open paints; the link's cwd never reaches the hub.
  await go("#/s/codex/" + A + "@mac3?cwd=~/elsewhere");
  readOnly("opened over a working external");
  await go("#/s/claude/b-ref");
  await go("#/s/codex/" + A + "@mac3");
  const tail = { grouped: "1", tail: "1", window: "tail" };
  assert.deepEqual(reads(), [{ kind: "codex", session: A, machine: "mac3", ...tail }, { kind: "claude", session: "b-ref", ...tail }, { kind: "codex", session: A, machine: "mac3", ...tail }]);
  slow[2](resp(200, { messages: [{ kind: "user", turn_id: "t1", text: "look" }, { kind: "assistant", turn_id: "t1", phase: "final", text: "A2_TRANSCRIPT_OK" }], earlier: 900 }));
  await tick();
  slow[0](resp(404, { error: "A1_STALE_ERROR" }));
  slow[1](resp(200, { messages: [{ kind: "user", turn_id: "t1", text: "B_STALE_REPLY" }] }));
  await tick();
  const html = $x("#x-thread").innerHTML;
  assert.equal(html.includes("A2_TRANSCRIPT_OK") && !html.includes("A1_STALE_ERROR") && !html.includes("B_STALE_REPLY"), true, html);
  assert.equal($x("#x-name").textContent, A);
  T.renderExtHead();
  readOnly("redrawn");
  assert.equal(T.fileContextMachine(), "mac3");
  $x("#x-thread")._loadMore();
  await tick();
  assert.deepEqual(reads().at(-1), { kind: "codex", session: A, machine: "mac3", grouped: "1", tail: "1", before: "900" }, "load earlier keeps the exact query");

  // Forced clicks never continue, take over, delete or send; no pseudo records.
  $x("#x-takeover").dispatchEvent({ type: "click" });
  await tick();
  assert.equal(T.getLists().ext.length + T.getLists().hist.length, 1, "no pseudo records");

  // Short Codex ids never read, not even through a hand-made #/x/ id.
  const n = reads().length;
  assert.equal(T.sessionCiteRoute("#/s/codex/" + A.slice(-12) + "@mac3"), "#/calico");
  await go("#/x/s%3Acodex%2Fe1067bf381");
  assert.equal(reads().length, n, "no short Codex id reaches /api/transcript");
  assert.deepEqual(E.apiCalls.filter((c) => c.method !== "GET").map((c) => c.url), [], "reference views only ever read");
}).then(async () => {
  // ─── 7a'. A Claude Code / Codex record whose log is gone leaves the list once opened; another kind's miss proves nothing ───
  const gone = { ok: false, status: 404, headers: { get: () => "application/json" }, text: async () => '{"error":"这台电脑上找不到这个会话的记录了"}' };
  const E = createEnv({ lang: "zh", respond: (url) => (url.startsWith("/api/transcript?") ? gone : null) });
  const go = async (hash) => { E.ctx.location.hash = hash; E.T.route(); for (let i = 0; i < 3; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  E.T.setSessions({ hist: [
    { id: "gone1", kind: "codex", session: "s-gone", cwd: "/w", ended: "2026-12-18T00:00:00Z" },
    { id: "cur1", kind: "cursor", session: "s-cur", cwd: "/w", ended: "2026-12-18T00:00:00Z" },
  ] });
  await go("#/h/gone1");
  assert.ok(E.document.querySelector("#x-thread").innerHTML.includes("这台电脑上找不到这个会话的记录了"), "the page still says why");
  await go("#/h/cur1");
  assert.deepEqual(E.T.getLists().hist.map((h) => h.id), ["cur1"]);
  assert.deepEqual(E.apiCalls.filter((c) => c.method === "POST").map((c) => c.url), ["/api/history/gone1/delete"]);
}).then(async () => {
  // ─── 7b. A clicked @ reference selects its sidebar row at once and scrolls to it only when it is not fully visible ───
  const E = createEnv({ lang: "zh" });
  const $id = (id) => E.document.getElementById(id);
  const go = async (hash) => { E.ctx.location.hash = hash; E.T.route(); await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const side = E.makeEl("", "ASIDE"), sc = E.makeEl("", "DIV");
  side.className = "side";
  sc.className = "side-scroll";
  // Rows sit at 0–60; the list's 600px viewport starts below its 1px top border, off-screen at first.
  let scTop = 100;
  sc.clientTop = 1;
  sc.getBoundingClientRect = () => ({ top: scTop, bottom: scTop + 601, left: 0, right: 600, width: 600, height: 601 });
  side.appendChild(sc);
  E.body.appendChild(side);
  $id("live-group").tagName = "DETAILS";
  for (const [g, list] of [["live-group", "live-list"], ["recent-group", "recent-list"]]) sc.appendChild($id(g)).appendChild($id(list));
  const row = (href) => sc.querySelector('a.item[href="' + href + '"]');
  const revealed = () => E.scrolls.filter((s) => s.el.matches("a.item")).map((s) => s.el.getAttribute("href") + " " + s.o?.block);
  const find = $id("recent-find-input");
  const search = (q) => { $id("recent-find-btn").dispatchEvent({ type: "click" }); find.value = q; find.dispatchEvent({ type: "input" }); };
  E.T.setSessions({
    ext: [
      { id: "live-1", kind: "claude", session: "live-s", live: true, status: "working", title: "跑着", updated: "2026-12-14T03:40:00.000Z" },
      ...["x1", "x2", "x3"].map((id, i) => ({ id, kind: "codex", title: "GPU " + id, live: false, updated: "2026-12-14T03:0" + i + ":00.000Z" })),
    ],
    hist: [{ id: "h7", kind: "claude", session: "c0ffee-ended", title: "Agent 会话模型设计", ended: "2026-12-13T03:00:00.000Z" }],
  });

  await go("#/s/claude/c0ffee-ended?cwd=~/ai/calico");
  assert.equal(row("#/h/h7")?.classList.contains("active"), true, "4th recent row pins and selects in the route's own sidebar sync");
  $id("live-group").open = false;
  await go("#/s/claude/live-s");
  assert.equal(row("#/x/live-1").classList.contains("active") && !row("#/h/h7").classList.contains("active"), true, "an already listed row selects at once");
  assert.equal($id("live-group").open, true, "its collapsed group opens");

  $id("recent-toggle").dispatchEvent({ type: "click" });
  search("Agent");
  await go("#/s/claude/c0ffee-ended");
  assert.equal(find.value, "Agent", "a search that shows the row stays");
  search("GPU");
  assert.equal(row("#/h/h7"), null);
  await go("#/s/claude/c0ffee-ended");
  assert.equal(find.value === "" && !$id("recent-list").hidden && row("#/h/h7")?.classList.contains("active"), true, "same target again: the hiding search clears and the collapsed group opens");

  await go("#/x/live-1");
  await go("#/s/codex/019c0000-0000-7000-8000-0000000000c3@mac3");
  assert.deepEqual(revealed(), ["#/h/h7 nearest", "#/x/live-1 nearest", "#/h/h7 nearest", "#/h/h7 nearest"], "only reference clicks scroll, natively by nearest edge; plain routes and read-only references never do");
  scTop = -4;
  await go("#/s/claude/live-s");
  assert.equal(row("#/x/live-1").classList.contains("active") && revealed().length === 4, true, "a fully visible row 3px inside the bordered edge selects without scrolling");
}).then(async () => {
  // ─── 7c. The Hub's own personal sessions: off duty lists in 下班喵 (search, reveal, rail agree); the open one reports views ───
  const E = createEnv({ lang: "zh" });
  const $id = (id) => E.document.getElementById(id);
  const go = async (hash) => { E.ctx.location.hash = hash; E.T.route(); await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const side = E.makeEl("", "ASIDE"), sc = E.makeEl("", "DIV");
  side.className = "side";
  sc.className = "side-scroll";
  side.appendChild(sc);
  E.body.appendChild(side);
  $id("live-group").tagName = "DETAILS";
  for (const [g, list] of [["live-group", "live-list"], ["recent-group", "recent-list"]]) sc.appendChild($id(g)).appendChild($id(list));
  const panes = (id) => [...$id(id).innerHTML.matchAll(/href="#\/p\/([^"]+)"/g)].map((m) => decodeURIComponent(m[1]));
  const at = (min) => new Date(Date.parse("2026-12-14T03:00:00.000Z") + min * 60e3).toISOString();
  const pane = (id, status, created, extra = {}) => ({ pane_id: id + ":p1", name: id, kind: "claude", status, is_agent: true, cwd: "/tmp", created_at: at(created), ...extra });
  E.T.setSessions({ agents: [
    pane("busy", "working", 0, { duty: "on" }),
    pane("ask", "blocked", -60, { duty: "on" }),
    pane("err", "error", -120, { duty: "on" }),
    pane("readerr", "error", 30, { duty: "on", seen: true }),
    pane("idle", "idle", 20, { duty: "on", topic: "GPU 显存", session: "s-idle" }),
    pane("mine", "error", 10, { seen: true }), // not started by this Hub: unchanged, a seen error still pins
    pane("linked", "idle", 5, { duty: "off", hub: "b" }), // a linked Hub's own grouping is not ours
    pane("off1", "idle", -200, { duty: "off", updated: at(-10), topic: "GPU 巡检" }),
    pane("off2", "error", -190, { duty: "off", seen: true, updated: at(-20) }),
    pane("off3", "idle", -180, { duty: "off", updated: at(-30) }),
    pane("off4", "idle", -170, { duty: "off", updated: at(-40), session: "s-off4" }),
  ] });
  E.T.renderSide();
  assert.deepEqual(panes("live-list"), ["ask:p1", "mine:p1", "err:p1", "readerr:p1", "idle:p1", "linked:p1", "busy:p1"],
    "only asks and unread errors pin; read errors and idle buffers keep their place; other sources unchanged");
  assert.equal($id("live-count").textContent, "1/7 在跑", "only working-type statuses count as running");
  assert.deepEqual(panes("recent-list"), ["off1:p1", "off2:p1", "off3:p1"], "off-duty sessions list in 下班喵 by when they last worked");
  assert.equal(["off1", "off2", "off3", "off4"].some((p) => $id("rail-live").innerHTML.includes(p + "%3Ap1")), false, "the collapsed rail leaves them out too");

  const find = $id("recent-find-input");
  const search = (q) => { $id("recent-find-btn").dispatchEvent({ type: "click" }); find.value = q; find.dispatchEvent({ type: "input" }); };
  $id("recent-find-btn").dispatchEvent({ type: "click" });
  find.value = "";
  const hashBefore = E.ctx.location.hash;
  find.dispatchEvent({ type: "keydown", key: "Enter" });
  assert.equal(E.ctx.location.hash, hashBefore, "Enter in an empty search opens nothing");
  $id("recent-inline").dispatchEvent({ type: "focusout", relatedTarget: null });
  assert.equal($id("recent-inline").hidden, true, "an empty search gives the header back once focus leaves it");
  search("GPU");
  assert.deepEqual(panes("recent-list"), ["idle:p1", "off1:p1"], "the search finds on- and off-duty sessions alike");
  assert.equal(sc.classList.contains("is-finding"), true, "its matches stand in for both lists");
  $id("recent-inline").dispatchEvent({ type: "focusout", relatedTarget: null });
  assert.equal($id("recent-inline").hidden, false, "one with a query stays for its matches");
  search("zzz");
  await go("#/s/claude/s-off4");
  assert.equal(find.value, "", "reaching one the search hides clears it");
  assert.equal(sc.classList.contains("is-finding"), false, "and both lists come back");
  assert.deepEqual(panes("recent-list"), ["off1:p1", "off2:p1", "off3:p1", "off4:p1"], "the open one past the cap shows");
  assert.equal(sc.querySelector('a.item[href="#/p/off4%3Ap1"]')?.classList.contains("active"), true, "and selects");
  assert.equal(panes("live-list").includes("off4:p1"), false, "looking at it does not put it back on duty");

  const views = () => E.apiCalls.filter((c) => c.url === "/api/viewing").map((c) => JSON.parse(c.body).pane + (c.keepalive ? " left" : ""));
  assert.deepEqual(views(), ["off4:p1"], "opening it reports a view");
  E.T.renderSide();
  E.advanceNow(30e3);
  E.runDueTimers();
  assert.deepEqual(views(), ["off4:p1"], "re-renders report nothing new");
  E.advanceNow(30e3);
  E.runDueTimers();
  assert.deepEqual(views(), ["off4:p1", "off4:p1"], "a beat every minute");
  E.document.hidden = true;
  E.fireDoc("visibilitychange", E.document);
  E.advanceNow(120e3);
  E.runDueTimers();
  E.document.hidden = false;
  E.fireDoc("visibilitychange", E.document);
  await go("#/p/idle%3Ap1");
  await go("#/p/mine%3Ap1");
  await go("#/p/linked%3Ap1");
  await go("#/calico");
  assert.deepEqual(views(), ["off4:p1", "off4:p1", "off4:p1 left", "off4:p1", "off4:p1 left", "idle:p1", "idle:p1 left"],
    "hiding leaves and stops beating, showing returns, switching leaves; panes without a duty report nothing");

  search("GPU");
  await go("#/s/claude/s-idle");
  assert.equal(find.value, "GPU", "reaching an on-duty match keeps the search");
  assert.equal(sc.querySelector('#recent-list a.item[href="#/p/idle%3Ap1"]')?.classList.contains("active"), true, "and selects it among the matches, not in the hidden 上班喵 list");
}).then(async () => {
  // ─── 7d. Clocking out early: only own read on-duty rows count down, on an icon button beside the link in the dot's
  // place, its tip telling when; it clocks out the countdown it holds, and each toast's undo names its own clock-out.
  // The open one holds its clock, and clocks out of the countdown its beat names ───
  const reply = (status, body) => ({ ok: status === 200, status, headers: { get: () => "application/json" }, text: async () => JSON.stringify(body) });
  let replies = [], viewing = null;
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/off-duty" ? replies.shift() : url === "/api/viewing" ? viewing : null) });
  const $id = (id) => E.document.getElementById(id);
  const tick = async () => { for (let i = 0; i < 4; i++) await new Promise((r) => setImmediate(r)); };
  E.body.appendChild($id("live-list"));
  const since = "2026-12-14T03:23:30.123456789Z", end = "2026-12-14T03:53:30.123456789Z"; // now is 03:50
  const pane = (id, status, extra = {}) => ({ pane_id: id + ":p1", name: "ps-" + id, topic: id, kind: "claude", status, is_agent: true, cwd: "/tmp", created_at: "2026-12-14T02:00:00Z", duty: "on", away: since, off_at: end, updated: "2026-12-14T03:00:00Z", ...extra });
  E.T.setSessions({ agents: [
    pane("idle", "idle", { sent_at: "2026-12-14T03:12:00Z" }),
    pane("fresh", "idle", { updated: since }),
    pane("readerr", "error", { seen: true }),
    pane("unread", "done"),
    pane("busy", "working"),
    pane("linked", "idle", { hub: "b" }),
    pane("off", "idle", { duty: "off" }),
    pane("other", "idle", { duty: undefined, sent_at: "2026-12-14T03:12:00Z" }),
  ] });
  E.T.renderSide();
  const btn = (id) => $id("live-list").querySelector('[data-duty-pane="' + id + ':p1"]');
  assert.deepEqual($id("live-list").querySelectorAll(".duty").map((b) => b.dataset.dutyPane).sort(), ["fresh:p1", "idle:p1", "readerr:p1"],
    "only this Hub's read on-duty sessions count down, seen errors included");
  const row = btn("idle").parentElement;
  assert.equal(row.tagName === "LI" && row.classList.contains("duty-row") && !btn("idle").closest("a") && !!row.querySelector("a.item"), true, "the button sits beside the link, not in it");
  assert.deepEqual([btn("idle").textContent, btn("idle").children.map((c) => c.getAttribute("class")), btn("idle").getAttribute("aria-label")], ["", ["clock", "moon"], "提前下班「idle」"],
    "no text inline: a clock and a moon, named by its label");
  assert.equal(!!btn("readerr").parentElement.querySelector(".item-st-badge"), true, "a seen error keeps its badge");
  // Time: a read idle one without a duty shows its last send, never its age; a countdown takes its place, and
  // working, a question or news show their state instead.
  const timeOf = (id) => $id("live-list").querySelector('a.item[href="#/p/' + id + '%3Ap1"] .item-time');
  assert.equal(timeOf("other")?.textContent, "38 分钟前", "a read idle row without a duty shows when you last sent it");
  assert.match(timeOf("other")?.title || "", /^上次发送 · \S/, "and says so on hover");
  assert.equal(["idle", "fresh", "busy", "unread"].some((id) => timeOf(id)), false, "a countdown, no send time, or not idle: no time at all");
  assert.equal($id("live-list").innerHTML.includes("item-age"), false, "nothing shows how long a session has run");

  // Its tip: 提前下班 over the minutes left, rounded up, and the local time, kept fresh while it shows.
  const dutyTip = () => E.body.querySelector(".duty-tip");
  const tipText = () => (dutyTip().hidden ? "" : dutyTip().querySelector("b").textContent + "|" + dutyTip().querySelector(".info").textContent);
  const hover = (b) => { const ev = { type: "pointerover", target: b }; for (let c = b; c; c = c.parentElement) c.dispatchEvent(ev); return tipText(); };
  const hhmm = (() => { const d = new Date(Date.parse(end)); return String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0"); })();
  assert.equal(hover(btn("idle")), "提前下班|4 分钟后自动下班（" + hhmm + "）", "minutes left round up");
  E.advanceNow(2 * 60e3);
  E.runDueTimers();
  assert.equal(tipText(), "提前下班|2 分钟后自动下班（" + hhmm + "）", "the countdown ticks on its own");
  E.T.renderSide();
  assert.equal(btn("idle").parentElement, row, "a re-render with only the time moved keeps the row");
  E.advanceNow(60e3);
  E.runDueTimers();
  assert.equal(tipText(), "提前下班|1 分钟后自动下班（" + hhmm + "）", "under a minute it still says one");
  E.fireDoc("keydown", E.body, { key: "Escape" });
  assert.equal(tipText(), "", "Escape hides the tip");
  E.advanceNow(-3 * 60e3);
  E.runDueTimers();
  assert.equal(tipText(), "", "and it stays hidden");

  const posts = () => E.apiCalls.filter((c) => c.url === "/api/off-duty").map((c) => JSON.parse(c.body));
  const toasts = () => $id("toasts").children;
  const hash = E.ctx.location.hash, calls = E.apiCalls.length;
  replies = [reply(200, { ok: true, early: "2026-12-14T03:50:01.000000001Z" }), reply(200, { ok: true, early: "2026-12-14T03:50:02.000000002Z" })];
  E.clickOn(btn("idle"));
  await tick();
  E.clickOn(btn("readerr"));
  await tick();
  assert.deepEqual(posts(), [{ pane: "idle:p1", since }, { pane: "readerr:p1", since }], "each click sends the countdown its row shows, to the nanosecond");
  assert.deepEqual(E.apiCalls.slice(calls).map((c) => c.url), ["/api/off-duty", "/api/off-duty"], "nothing else: no view, no read, no close");
  assert.equal(E.ctx.location.hash, hash, "and no navigation");
  assert.deepEqual(toasts().map((t) => t.querySelector(".toast-msg").textContent + "|" + t.querySelector(".toast-act")?.textContent),
    ["「idle」已提前下班|撤销", "「readerr」已提前下班|撤销"]);
  const lead = (t) => t.children[0].className + ":" + (t.querySelector(".toast-ic svg")?.getAttribute("class") || "");
  assert.deepEqual(toasts().map(lead), ["toast-ic:moon", "toast-ic:moon"], "a clock-out's toast leads with the moon");

  replies = [reply(200, { ok: true })];
  E.clickOn(toasts()[0].querySelector(".toast-act"));
  await tick();
  assert.deepEqual(posts().slice(2), [{ pane: "idle:p1", undo: "2026-12-14T03:50:01.000000001Z" }], "an undo names its own clock-out");
  assert.equal(btn("idle").disabled, false, "and frees the same button for another clock-out");
  assert.equal(toasts().length, 1, "and closes its toast");
  toasts()[0].dispatchEvent({ type: "mouseenter" });
  E.advanceNow(6000);
  E.runDueTimers();
  assert.equal(toasts().length, 0, "the undo offer lasts 6 seconds, hover or not");

  replies = [reply(409, { error: "countdown changed" })];
  E.clickOn(btn("fresh"));
  await tick();
  assert.equal(btn("fresh").disabled, false, "a refused clock-out leaves the button usable");
  assert.equal(toasts()[0]?.querySelector(".toast-msg").textContent, "没能提前下班，倒计时已变化");
  assert.equal(lead(toasts()[0]), "toast-ic:", "a refused one leads with the plain warning mark, no moon");

  const offers = () => toasts().filter((t) => t.querySelector(".toast-act")).length;
  replies = [reply(200, { ok: true, early: "2026-12-14T03:50:06.000000003Z" }), reply(200, { ok: true, early: "2026-12-14T03:50:08.000000004Z" })];
  btn("fresh").dataset.end = String(Date.parse("2026-12-14T03:50:08Z")); // now is 03:50:06
  E.clickOn(btn("fresh"));
  await tick();
  assert.equal(offers(), 1, "2 seconds before the deadline the undo is offered");
  E.advanceNow(2000);
  E.runDueTimers();
  assert.equal(offers(), 0, "only until the deadline");
  btn("fresh").disabled = false;
  E.clickOn(btn("fresh"));
  await tick();
  const last = toasts()[toasts().length - 1];
  assert.equal(last.querySelector(".toast-msg").textContent + "|" + !!last.querySelector(".toast-act") + "|" + lead(last), "「fresh」已提前下班|false|toast-ic:moon", "past it, a plain success, moon kept");

  // Open: its beats hold the clock, so its slot shows none and its tip says so, and a clock-out first takes from a
  // beat the countdown the Hub runs now, not the row's older one. It navigates nowhere; leaving counts down again.
  const beat = "2026-12-14T03:50:09.5Z";
  viewing = reply(200, { ok: true, away: beat, off_at: "2026-12-14T04:20:09.5Z" });
  E.ctx.location.hash = "#/p/idle%3Ap1";
  E.T.route();
  await tick();
  const held = () => ["idle", "fresh"].map((id) => btn(id).classList.contains("is-viewing"));
  assert.deepEqual(held(), [true, false], "the open session's row holds its clock");
  assert.equal(hover(btn("idle")), "提前下班|正在查看，离开 30 分钟后自动下班");
  const from = E.apiCalls.length;
  replies = [reply(200, { ok: true, early: "2026-12-14T03:50:10Z" })];
  E.clickOn(btn("idle"));
  await tick();
  assert.deepEqual(E.apiCalls.slice(from).map((c) => c.url + " " + c.body), ["/api/viewing " + JSON.stringify({ pane: "idle:p1" }), "/api/off-duty " + JSON.stringify({ pane: "idle:p1", since: beat })],
    "it clocks out of the countdown its beat names");
  assert.equal(E.ctx.location.hash, "#/p/idle%3Ap1", "and stays open");
  E.ctx.location.hash = "#/calico";
  E.T.route();
  await tick();
  assert.deepEqual(held(), [false, false], "leaving shows its clock again");
  assert.match(hover(btn("idle")), /^提前下班\|\d+ 分钟后自动下班（\d\d:\d\d）$/, "and its tip the minutes left");
}).then(async () => {
  // ─── 8. Assistant replies: echoed session links and named timer ids render as pills; code stays code ───
  const json = (v) => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => v, text: async () => JSON.stringify(v) });
  // Only the unpaged list holds this ended timer, as when it sits past the loaded pages.
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/super/timers" ? json({ timers: [{ id: "m596", enabled: false, spec: "0 9 * * *", text: "demo" }, { id: "m753", enabled: true, spec: "0 9 * * *", text: "明早提醒" }] }) : null) });
  const { T } = E;
  const S = "11111111-2222-4333-8444-555555555555";
  const html = T.md("已设好 **明天 09:00** 提醒你看 [示例会话](#/s/codex/" + S + "?cwd=~/work/demo)（定时器 \x60m596\x60）");
  const text = html.replace(/<[^>]+>/g, "");
  assert.equal(html.includes('<a class="cite-pill is-session" href="#/s/codex/' + S + '?cwd=~/work/demo"'), true, html);
  assert.equal(html.includes('data-timer-ref="m596"'), true, html);
  assert.equal(text, "已设好 明天 09:00 提醒你看 @示例会话（定时器）", "only titles show: " + text);
  const bare = T.md("已删除定时器：m7。");
  assert.equal(bare.includes('data-timer-ref="m7"') && bare.replace(/<[^>]+>/g, "") === "已删除定时器。", true, bare);
  for (const src of ["跑 \x60m123\x60 看看", "\x60\x60\x60\n定时器 \x60m596\x60\n\x60\x60\x60", "datetimer \x60m5\x60", "datetimer m5", "定时器 m5x", "定时器 \x60m5 x\x60"]) {
    assert.equal(T.md(src).includes("data-timer-ref"), false, "plain code is no timer: " + src);
  }
  assert.equal(T.md("[x](#/s/codex/" + S + "/../x)").includes("<a "), false, "off-grammar #/s/ targets stay text");

  const box = E.makeEl("", "DIV");
  box.innerHTML = html;
  E.superThread.appendChild(box);
  const ev = E.clickOn(box.querySelector("a.is-timer"));
  await new Promise((r) => setImmediate(r));
  assert.equal(ev.defaultPrevented, true);
  assert.equal(E.ctx.location.hash, "#/auto");
  assert.deepEqual(E.apiCalls.filter((c) => c.url.startsWith("/api/super/timers")).map((c) => c.url), ["/api/super/timers"], "one unpaged load finds ended timers");
  const row = E.document.getElementById("auto-body").querySelector('.tm-row[data-timer-id="m596"]');
  assert.equal(row?.closest("details[data-ended-timers]")?.open, true, "the ended fold opens on the focused row");
  // [title](#mID) is the same pill under its own title; plain code stays code.
  const named = T.md("明早按 [明早提醒](#m753) 叫你，\x60m753\x60 照旧");
  assert.equal(named.includes('<a class="cite-pill is-timer" href="#/auto?tab=timers" data-timer-ref="m753"') && named.includes("<code>m753</code>"), true, named);
  assert.equal(named.replace(/<[^>]+>/g, ""), "明早按 明早提醒 叫你，m753 照旧");
  box.innerHTML = named;
  E.clickOn(box.querySelector("a.is-timer"));
  await new Promise((r) => setImmediate(r));
  assert.equal(E.document.getElementById("auto-body").querySelector('.tm-row[data-timer-id="m753"]')?.classList.contains("is-timer-focus"), true, "a click focuses its row");
  assert.deepEqual(E.apiCalls.filter((c) => c.method !== "GET").map((c) => c.url), [], "a timer pill never sends or reschedules");
}).then(async () => {
  // ─── 8b. Hub IDs render as labelled pills; a click asks the hub where its target is now ───
  const refs = { "/api/super/ref/w59": { worker: "fix", hist: "h9" }, "/api/super/ref/w60": { worker: "fix" }, "/api/super/ref/s7": { id: "s7", kind: "claude", session: "c0ffee-ended" } };
  const E = createEnv({ lang: "zh", respond: (url) => (refs[url] ? json(refs[url]) : url.startsWith("/api/super/ref/") ? { ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" } : null) });
  const { T } = E;
  // "fix" runs as w60 now; w59 was its run before, under the same name.
  const src = "交给 [修分页](#w59)，接着 [新一轮](#w60)，参考 [方案](#s7)；[坏](#s7x)、修分页、\x60fix\x60 不跳";
  const live = (workers) => {
    T.applyLiveSuper({ router: { kind: "claude", status: "idle", alive: true }, workers, entries: [{ id: "e5", role: "calico", at: "2026-12-14T01:00:00.000Z", text: src }] }, { force: true });
    E.flushRAF();
  };
  T.setView("calico");
  live([{ id: "w_60", name: "fix", status: "working" }]);
  const html = T.md(src);
  assert.equal(html.includes('<a class="worker-link has-code-link" href="#w59" data-ref="w59" data-worker-status="ended" title="查看任务：修分页"><code class="code-link">修分页</code></a>'), true,
    "a run shows as its name chip, never with the status of a newer run under that name: " + html);
  assert.equal(html.includes('href="#w60" data-ref="w60" data-worker-status="working"'), true, html);
  assert.equal(html.includes("data-open-worker"), false, "nothing opens a worker by name: " + html);
  assert.equal(html.includes('<a class="cite-pill is-session" href="#s7" data-ref="s7"'), true, html);
  assert.equal(html.replace(/<[^>]+>/g, ""), "交给 修分页，接着 新一轮，参考 @方案；[坏](#s7x)、修分页、fix 不跳", "labels show, IDs do not; names never link");
  const link = (id) => E.superThread.querySelector('.msg[data-id="e5"] a[data-ref="' + id + '"]');
  const statuses = () => [link("w59").dataset.workerStatus, link("w60").dataset.workerStatus];
  assert.deepEqual(statuses(), ["ended", "working"]);
  live([{ id: "w_60", name: "fix", status: "done" }]);
  assert.deepEqual(statuses(), ["ended", "done"], "a link on screen follows its run as it changes");
  live([{ id: "w_61", name: "fix", status: "working" }]);
  assert.deepEqual(statuses(), ["ended", "ended"], "and never the newer run that took its name");
  assert.equal(T.md(src).includes('data-ref="w60" data-worker-status="ended"'), true, "nor does a cached render keep an old status");
  const opened = [];
  T.spyOpenWorker((o) => opened.push(o));
  for (const id of ["w59", "w60", "s7"]) {
    assert.equal(E.clickOn(link(id)).defaultPrevented, true);
    await tick(E);
  }
  assert.deepEqual(opened.map((o) => ({ ...o })), [
    { worker: "fix", histId: "h9", archiveOnly: true },
    { worker: "fix", histId: "", archiveOnly: false },
  ], "a replaced run opens only its own archive; the current run opens as itself");
  assert.equal(E.ctx.location.hash, "#/s/claude/c0ffee-ended", "a session goes through the #/s/ route that selects its sidebar row");

  const S8 = "019d0000-0000-7000-8000-0000000000d8";
  T.setView("calico");
  T.applyLiveSuper({ router: { kind: "claude", status: "idle", alive: true }, entries: [
    { id: "e1", role: "user", at: "2026-12-14T01:00:00.000Z", text: "看 [方案](#s8)", session_refs: [{ id: "s8", title: "方案", kind: "codex", session: S8, machine: "mac2" }] },
  ] }, { force: true });
  const loaded = E.makeEl("", "DIV");
  loaded.innerHTML = T.md("[方案](#s8)");
  E.superThread.appendChild(loaded);
  E.clickOn(loaded.querySelector('a[data-ref="s8"]'));
  assert.equal(E.ctx.location.hash, "#/s/codex/" + S8 + "@mac2", "a reference a loaded message carries routes at once, before any reply");
  await tick(E);
  assert.deepEqual(E.apiCalls.filter((c) => c.url.startsWith("/api/super/ref/")).map((c) => c.url), ["/api/super/ref/w59", "/api/super/ref/w60", "/api/super/ref/s7"],
    "only references no loaded message carries ask the hub");
}).then(async () => {
  // ─── 9. Next-line suggestion: about the finished turn a local chat rests on, once per turn, kept for a revisit; gray placeholder, bare → fills the draft;
  //        typing hides it until the box is empty again, a message sent from the box sets it aside ───
  const json = (v) => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => v, text: async () => JSON.stringify(v) });
  let gate = null; // while set, answers wait for it
  let empty = false; // the hub's 200 with no text (busy, timed out, a late native hint)
  const E = createEnv({ lang: "zh", respond: async (url) => {
    if (!url.endsWith("/suggestion")) return null;
    if (gate) await gate.promise;
    return json({ text: empty ? "" : "下一句 " + url.split("/")[3], req: 7 });
  } });
  const input = E.document.getElementById("input");
  const ph = "给 Codex 发消息…";
  input.placeholder = ph;
  const take = E.makeEl("", "BUTTON"); // a touchscreen's →
  take.hidden = true;
  input.form = { querySelector: (sel) => (sel === ".sugg-take" ? take : null) };
  const asks = () => E.apiCalls.filter((c) => c.url.endsWith("/suggestion")).map((c) => c.url.split("/")[3]);
  const outcomes = () => E.apiCalls.filter((c) => c.url.endsWith("/suggestion/outcome")).map((c) => JSON.parse(c.body));
  const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
  const hold = () => { let open; gate = { promise: new Promise((r) => { open = r; }) }; return () => { gate = null; open(); }; };
  const right = (extra = {}) => {
    const ev = { type: "keydown", key: "ArrowRight", shiftKey: false, altKey: false, ctrlKey: false, metaKey: false, isComposing: false, keyCode: 39, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...extra };
    input.dispatchEvent(ev);
    return ev;
  };
  const typeIn = (v) => { input.value = v; input.dispatchEvent({ type: "input" }); };
  const u = (n) => ({ kind: "user", text: "q" + n, turn_id: "turn-" + n, started_at: 1000 + n });
  const a = (n, phase = "") => ({ kind: "assistant", text: "a" + n, turn_id: "turn-" + n, phase });
  const turns = (...ns) => ns.flatMap((n) => [u(n), a(n)]);
  let open = "";
  // Each pane as the Hub lists it: its actions say whether it takes a suggestion (a local Codex / Claude Code does).
  const listed = new Map();
  const chat = (id, kind = "codex", status = "idle", suggest = true) => {
    open = id;
    listed.set(id, { pane_id: id, kind, is_agent: true, actions: { read: true, send: "prompt", ...(suggest ? { suggest } : {}) } });
    E.T.setSessions({ agents: [...listed.values()] });
    const s = E.T.paneSuggester(input, id, () => open === id);
    s({ kind, status });
    return s;
  };
  const st = (s, ...statuses) => { for (const status of statuses) s({ kind: "codex", status }); };

  let s = chat("p1", "codex", "starting");
  st(s, "working", "idle");
  s.turn([]);
  s.turn([u(1)]);
  s.turn([u(1), a(1, "interim")]);
  await settle();
  assert.deepEqual(asks(), [], "no finished turn, no ask: a session just started, or a turn not answered yet");
  s.turn([u(1), a(1, "interim"), a(1)]);
  await settle();
  assert.deepEqual(asks(), ["p1"], "its reply asks once");
  assert.equal(input.placeholder, "下一句 p1");
  assert.equal(right({ shiftKey: true }).defaultPrevented || right({ isComposing: true }).defaultPrevented, false, "modified → and IME keep the suggestion out");
  assert.equal(input.value, "");
  assert.equal(right().defaultPrevented, true);
  assert.equal(input.value, "下一句 p1", "bare → fills the draft");
  assert.equal(input.placeholder, ph, "the placeholder comes back");
  assert.equal(E.getSubmitCount() + E.apiCalls.filter((c) => c.method === "POST" && !/\/suggestion(\/outcome)?$/.test(c.url)).length, 0, "never sends");
  input.value = "";
  st(s, "working", "idle");
  s.turn([u(1), a(1, "interim"), a(1)]);
  await settle();
  assert.deepEqual(asks(), ["p1"], "the same turn is not asked again");
  assert.equal(input.placeholder, ph, "nor its answer laid over the draft taken from it");

  s.turn(turns(1, 2));
  await settle();
  assert.deepEqual(asks(), ["p1", "p1"], "a turn whose working status never came by asks all the same");
  assert.equal(input.placeholder, "下一句 p1");
  s.turn([...turns(1, 2), { kind: "tool", turn_id: "turn-2", step_id: "s" }]);
  await settle();
  assert.deepEqual([asks().length, input.placeholder], [2, ph], "a turn that went on past its reply and stopped there: nothing to follow");
  s.turn(turns(1, 2));
  s.turn([...turns(1, 2), { kind: "thought", turn_id: "turn-2", step_id: "h" }]);
  await settle();
  assert.deepEqual([asks().length, input.placeholder], [2, ph], "or only thought on");
  let other = chat("p2");
  assert.equal(input.placeholder, ph, "switching chats hides it");
  other.turn(turns(5));
  await settle();
  assert.deepEqual(asks().slice(2), ["p2"], "opening a chat resting on a finished turn asks for it");
  assert.equal(input.placeholder, "下一句 p2", "its own answer, not the other chat's");
  s = chat("p1");
  s.turn(turns(1, 2));
  await settle();
  assert.equal(asks().length, 3, "back on the same turn: no new ask");
  assert.equal(input.placeholder, "下一句 p1", "its kept answer shows");

  let release = hold();
  s.turn(turns(1, 2, 3));
  await settle();
  other = chat("p2");
  other.turn(turns(5));
  release();
  await settle();
  assert.equal(input.placeholder, "下一句 p2", "an answer for a chat left stays out of the one open");
  s = chat("p1");
  s.turn(turns(1, 2, 3));
  await settle();
  assert.deepEqual([asks().length, input.placeholder], [4, "下一句 p1"], "and shows on that chat's next visit");

  release = hold();
  s.turn(turns(1, 2, 3, 4));
  await settle();
  st(s, "working");
  s.turn([...turns(1, 2, 3, 4), u(5)]);
  release();
  await settle();
  assert.equal(input.placeholder, ph, "an answer after a new turn began is dropped");
  input.value = "draft";
  s.turn(turns(1, 2, 3, 4, 5));
  st(s, "idle");
  await settle();
  assert.equal(asks().length, 5, "a turn ending on a draft asks nothing");
  input.value = "";
  s.turn(turns(1, 2, 3, 4, 5, 6));
  await settle();
  assert.equal(input.placeholder, "下一句 p1");
  typeIn("x");
  assert.equal(input.placeholder, ph, "typing hides it");
  typeIn("");
  assert.equal(input.placeholder, "下一句 p1", "an emptied box shows it again");
  typeIn("y");
  typeIn("");
  input.dispatchEvent({ type: "compositionstart" });
  assert.equal(input.placeholder, ph, "IME hides it too");
  input.dispatchEvent({ type: "compositionend" });
  assert.equal(input.placeholder, "下一句 p1", "and a composition left empty shows it again");
  typeIn("发出去");
  input.value = ""; // bindComposer empties the box as it takes a message, then says so
  input.dispatchEvent({ type: "calico:sent" });
  typeIn("z");
  typeIn("");
  st(s, "working", "idle");
  await settle();
  assert.equal(input.placeholder, ph, "a message sent from the box sets it aside for that turn");
  assert.equal(right().defaultPrevented, false);

  for (const [id, kind] of [["p3@mac", "codex"], ["p4", "agy"]]) chat(id, kind, "idle", false).turn(turns(1));
  await settle();
  assert.equal(asks().length, 6, "panes whose actions take no suggestion (a remote one, another kind) never ask");
  const c = chat("p6", "claude", "done");
  c.turn(turns(1));
  await settle();
  assert.equal(input.placeholder, "下一句 p6", "a Claude turn that is done asks too");
  c({ kind: "claude", status: "blocked" });
  assert.equal(input.placeholder, ph, "a question clears it");
  c({ kind: "claude", status: "working" });
  c({ kind: "claude", status: "blocked" });
  c({ kind: "claude", status: "blocked" });
  chat("p7", "codex", "blocked");
  await settle();
  const o = (outcome, req = 7) => ({ outcome, req });
  assert.deepEqual(outcomes(), [o("shown"), o("shown"), o("shown"), o("left"), o("shown"), o("turn"), o("draft", 0), o("shown"), o("typed"),
    o("shown"), o("blocked"), o("blocked", 0)],
    "each answer's fate reaches the hub log by name and req, never text, each once (typing over it, however often); a kept answer shown later, a question ending a turn too; opening a blocked chat or a repeated status adds nothing");

  const n = asks().length;
  s = chat("p8");
  s.turn([a(9, "interim"), a(9)]);
  await settle();
  s.turn([u(9), a(9, "interim"), a(9)]);
  await settle();
  assert.deepEqual([asks().length - n, input.placeholder], [1, "下一句 p8"], "a long turn's tail without its user line asks once; loading that line asks nothing more");
  assert.equal(take.hidden, false, "its button shows with it");
  typeIn("x");
  assert.equal(take.hidden, true, "and goes with it");
  typeIn("");
  take.dispatchEvent({ type: "click", preventDefault() {} });
  assert.deepEqual([input.value, input.placeholder, take.hidden], ["下一句 p8", ph, true], "the button fills the draft as → does");
  input.value = "";
  empty = true;
  s = chat("p9");
  s.turn(turns(1));
  await settle();
  empty = false;
  st(s, "working", "idle");
  await settle();
  assert.deepEqual([asks().length - n, input.placeholder], [2, ph], "an empty answer is not asked again on the same visit");
  chat("p9").turn(turns(1));
  await settle();
  assert.deepEqual([asks().length - n, input.placeholder], [3, "下一句 p9"], "but is on the next");

  // The first turn can finish while only the launch stub is listed.
  s = chat("p10", "codex", "done", false);
  const row = listed.get("p10");
  row.binding = "first";
  s.turn(turns(1));
  assert.equal(asks().length - n, 3);
  row.actions.suggest = true;
  release = hold();
  s.recheck();
  s.recheck();
  await settle();
  assert.equal(asks().length - n, 4, "one ask once the Hub lists this run's actions");
  row.binding = "other";
  release();
  await settle();
  assert.equal(input.placeholder, ph, "the former run's answer stays out");
  s.turn(turns(1));
  await settle();
  assert.deepEqual([asks().length - n, input.placeholder], [5, "下一句 p10"], "a new run can reuse the pane and turn id");
}).then(async () => {
  // ─── 10. A new local session: its pane first, sends held until the launch settles, its first task echoed, and given back if it never went out ───
  const enc = new TextEncoder();
  const ndjson = () => {
    const chunks = [], waiters = [];
    const push = (v) => { const w = waiters.shift(); if (w) w(v); else chunks.push(v); };
    return {
      res: { ok: true, status: 200, headers: { get: (h) => (/content-type/i.test(h) ? "application/x-ndjson" : null) },
        body: { getReader: () => ({ read: () => (chunks.length ? Promise.resolve(chunks.shift()) : new Promise((r) => waiters.push(r))) }) } },
      line: (v) => push({ value: enc.encode(JSON.stringify(v) + "\n"), done: false }),
    };
  };
  let launch = null;
  const NEW = "/api/super/project-sessions/new"; // 07g's: the one launch that opens early with no session target
  const E = createEnv({ lang: "zh", respond: (url) => (url === NEW ? launch.res : null) });
  const T = E.T;
  const settle = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
  const body = { kind: "claude", name: "mine", cwd: "~", prompt: " 跑一遍测试 ", machine: "" };
  const echoed = (b) => T.launchEarly(b, NEW, { echo: true, local: true }); // its launch's actions say echo

  const input = E.document.querySelector("#input");
  const open = async (pane) => { E.ctx.location.hash = "#/p/" + encodeURIComponent(pane); T.route(); await settle(); };
  launch = ndjson();
  const opening = echoed(body);
  launch.line({ pane_id: "w1:p1", workspace_id: "w1", sid: "sid-1", starting: true });
  const first = await opening;
  assert.equal(JSON.parse(E.apiCalls.find((c) => c.url === NEW).body).early, true);
  assert.equal(first.pane_id, "w1:p1", "the pane comes before the agent is ready");
  assert.equal(T.isLaunching("w1:p1"), true, "its composer holds sends while it starts");
  assert.equal(T.paneEchoCount("w1:p1"), 1, "its first task shows as sending, before any transcript");
  launch.line({ pane_id: "w1:p1", workspace_id: "w1", warning: "已启动，但第一个任务发送失败：x" });
  await settle();
  assert.deepEqual([T.isLaunching("w1:p1"), T.paneEchoCount("w1:p1")], [false, 0]);
  assert.equal(T.paneComposer().hasParkedDraft(), true, "a first task that never went out comes back as the pane's draft");
  await open("w1:p1");
  assert.equal(input.value, "跑一遍测试", "its pane shows it at once, by the conversation the first line named, before the state lists it");

  launch = ndjson();
  const ok = echoed({ ...body, prompt: "第二个" });
  launch.line({ pane_id: "w2:p1", workspace_id: "w2", sid: "sid-2", starting: true });
  await ok;
  launch.line({ pane_id: "w2:p1", workspace_id: "w2" });
  await settle();
  assert.deepEqual([T.isLaunching("w2:p1"), T.paneEchoCount("w2:p1")], [false, 1], "launched: sends go, the echo waits for the transcript");
  const old = { kind: "user", text: "旧的", turn_id: "turn-0", started_at: Date.parse("2026-12-14T02:00:00Z") };
  T.syncPaneEcho("w2:p1", [old, { kind: "assistant", text: "a", turn_id: "turn-0" }]);
  assert.equal(T.paneEchoCount("w2:p1"), 1, "history a transcript brings along takes no echo");
  T.syncPaneEcho("w2:p1", [old, { kind: "user", text: "第二个", turn_id: "turn-90", started_at: Date.parse("2026-12-14T03:50:02Z") }]);
  assert.equal(T.paneEchoCount("w2:p1"), 0, "its own line does");

  // The launch ends up in another pane: the page follows it there with the conversation's draft, what was typed while
  // it started and the first task that never went out, none of it left behind on the pane it began in.
  launch = ndjson();
  const moving = echoed({ ...body, prompt: "第三个" });
  launch.line({ pane_id: "w3:p1", workspace_id: "w3", sid: "sid-3", starting: true });
  await moving;
  await open("w3:p1");
  input.value = "等它好了再说";
  launch.line({ pane_id: "w4:p1", workspace_id: "w4", warning: "已启动，但第一个任务发送失败：x" });
  await settle();
  assert.equal(E.ctx.location.hash, "#/p/w4%3Ap1", "the page follows the launch");
  T.route();
  await settle();
  assert.equal(input.value, "第三个\n等它好了再说", "the same conversation's draft, the unsent task first");
  await open("w3:p1");
  assert.equal(input.value, "", "nothing stays on the pane it left");

  launch = { res: { ok: false, status: 400, headers: { get: () => "application/json" }, json: async () => ({ error: "directory not found: /x" }) } };
  await assert.rejects(echoed(body), /directory not found/, "refused before the pane existed: it throws like api()");
  // A launch whose actions say no echo: its first task shows nothing ahead of its transcript, and still comes back unsent.
  launch = ndjson();
  const quiet = T.launchEarly({ ...body, prompt: "不回显" }, NEW, { local: true });
  launch.line({ pane_id: "w5:p1", workspace_id: "w5", sid: "sid-5", starting: true });
  await quiet;
  assert.equal(T.paneEchoCount("w5:p1"), 0);
  launch.line({ pane_id: "w5:p1", workspace_id: "w5", warning: "已启动，但第一个任务发送失败：x" });
  await settle();
  await open("w5:p1");
  assert.equal(input.value, "不回显", "a first task that never went out is its draft all the same");
  // One sent otherwise than written (session links by ID, 07g) comes back as written.
  launch = ndjson();
  const written = T.launchEarly({ ...body, prompt: "看 [甲](#s9)（可用 calico session show s9 读取）" }, NEW, { local: true, draft: "看 [甲](#/s/claude/abc) " });
  launch.line({ pane_id: "w6:p1", workspace_id: "w6", sid: "sid-6", starting: true });
  await written;
  launch.line({ pane_id: "w6:p1", workspace_id: "w6", warning: "已启动，但第一个任务发送失败：x" });
  await settle();
  await open("w6:p1");
  assert.equal(input.value, "看 [甲](#/s/claude/abc)", "as written, not as sent");
  // One no longer wanted (07g's current(): signed out since): a first task that fails goes back nowhere, and one asked
  // to sign in again is never sent again.
  launch = ndjson();
  const unwanted = T.launchEarly({ ...body, prompt: "不要了" }, NEW, { local: true, current: () => false });
  launch.line({ pane_id: "w7:p1", workspace_id: "w7", sid: "sid-7", starting: true });
  await unwanted;
  launch.line({ pane_id: "w7:p1", workspace_id: "w7", warning: "已启动，但第一个任务发送失败：x" });
  await settle();
  await open("w7:p1");
  assert.equal(input.value, "", "not put back");
  const asked = () => E.apiCalls.filter((c) => c.url === NEW).length, n0 = asked();
  launch = { res: { ok: false, status: 401, headers: { get: (h) => (/auth/i.test(h) ? "required" : "application/json") }, json: async () => ({}) } };
  assert.equal(await T.launchEarly(body, NEW, { local: true, current: () => false }), null);
  assert.equal(asked(), n0 + 1, "asked once, not again");

  const run = { backend: "codex", id: "local-s1", sid: "s1", binding: "b" };
  launch = ndjson();
  const native = echoed({ ...body, kind: "codex" });
  launch.line({ ...run, starting: true });
  assert.equal((await native).pane_id, run.id);
  assert.equal(T.paneEchoCount(run.id), 1, "a terminal-free launch keeps its first task");
  launch.line({ ...run, sent: true });
  await settle();
  assert.equal(T.isLaunching(run.id), false);
}).then(async () => {
  // ─── 10b. Off duty to history: only this Hub's own off-duty entry takes a message, which resumes the entry it was
  // sent from; a launch still starting keeps the entry; a released pane's draft and files follow it, its off row seen or not ───
  const enc = new TextEncoder();
  const json = (v) => ({ ok: true, status: 200, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  const ndjson = () => {
    const chunks = [], waiters = [];
    const push = (v) => { const w = waiters.shift(); if (w) w(v); else chunks.push(v); };
    return {
      res: { ok: true, status: 200, headers: { get: (h) => (/content-type/i.test(h) ? "application/x-ndjson" : null) },
        body: { getReader: () => ({ read: () => (chunks.length ? Promise.resolve(chunks.shift()) : new Promise((r) => waiters.push(r))) }) } },
      line: (v) => push({ value: enc.encode(JSON.stringify(v) + "\n"), done: false }),
    };
  };
  let launch = null, sessions = [], listed = null, rev = 0;
  // This Hub's ended list as the page gets it: versioned, a new revision when it changes.
  const histAnswer = () => { if (listed !== sessions) { listed = sessions; rev++; } return json({ stream: "hist-a", revision: rev, sessions }); };
  const catalog = { models: [{ id: "opus", efforts: ["low", "high"] }, { id: "sonnet", efforts: ["medium", "high"] }] };
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/session/resume-send" || url === "/api/session/resume" ? launch.res : url === "/api/history" ? histAnswer()
    : url === "/api/models?kind=claude" ? json(catalog) : null) });
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  // A resume names its history entry and optional picks; the Hub rebuilds its args and cwd.
  const resumed = (c) => { const { label, ...input } = c[2]; assert.equal(typeof label, "string"); return [c[0], c[1], input]; };
  const histTarget = (id) => ({ id, sid: "sid-" + id, machine: "", kind: "claude", session: "s-" + id });
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  E.ctx.history.replaceState = (s, t, url) => { if (url) E.ctx.location.hash = url; };
  // bindFiles' list API, which these chip-less stand-in forms lack.
  for (const f of [$x("#composer"), $x("#x-composer")]) Object.assign(f, { _files: [], _takeFiles: () => f._files.splice(0), _showFiles: (l) => { f._files = l; }, _restoreFiles: (l) => f._files.unshift(...l) });
  const shown = (s) => !$x(s).hidden;
  const H = (id, extra = {}) => ({ id, kind: "claude", sid: "sid-" + id, session: "s-" + id, cwd: "/tmp", ended: "2026-12-14T03:00:00.000Z", ...extra });
  // Their actions as the Hub judges them (endedActions): each reopens by its own args; off duty here, a message does it, early.
  const ended = (id, x = {}) => ({ read: true, resume: ["--resume", "s-" + id], ...x });
  const offHere = (id) => ({ reason: "off_duty", model: "opus", effort: "low", actions: ended(id, { early: true, send: "resume",
    resume_settings: { model: true, effort: true, permissions: ["plan", "bypassPermissions"] } }) });
  T.setSessions({ hist: [H("h1", { ...offHere("h1"), perm: "plan" }), H("h2", { actions: ended("h2", { early: true }) }), H("h3", { reason: "off_duty", machine: "mac2", actions: ended("h3") })],
    ext: [{ id: "x9", kind: "codex", sid: "sid-x9", session: "s-x9", live: true, can_send: true, app: "Codex 桌面版", cwd: "/tmp", actions: { read: true, send: "external" } }] });

  await go("#/h/h1");
  assert.deepEqual([shown("#x-composer"), shown("#x-takeover"), $x("#x-note").textContent, $x("#x-tag").textContent], [true, false, "", "已下班"],
    "an own off-duty entry takes a message instead of the continue button and its note");
  const picks = ["model", "effort", "perm"].map(k => $x("#x-run-" + k));
  const pick = (i, v) => { picks[i].value = v; picks[i].dispatchEvent({ type: "change" }); };
  assert.deepEqual([shown("#x-resume-hint"), shown("#x-hint"), ...picks.map(s => s.hidden)], [true, false, false, false, false]);
  assert.deepEqual(picks.map(s => s.value), ["opus", "low", "plan"], "the saved permission is selected before editing");
  pick(2, "");
  pick(0, "sonnet");
  assert.equal(picks[2].value, "", "an explicit reset survives model changes");
  assert.equal(picks[1].value, "", "the new model has no low effort");
  pick(1, "high");
  E.ctx.confirm = () => false;
  pick(2, "bypassPermissions");
  await settle();
  assert.equal(picks[2].value, "", "declining a risky mode restores the draft's permission");
  pick(2, "plan");
  for (const id of ["h2", "h3"]) {
    await go("#/h/" + id);
    assert.deepEqual([shown("#x-composer"), shown("#x-takeover"), $x("#x-tag").textContent], [false, true, "已结束"], id + ": other ended sessions keep the continue button");
    assert.notEqual($x("#x-note").textContent, "", id);
  }
  // Off duty with no message in its actions (a custom agent's): the continue button only; with no actions at all, neither.
  T.setSessions({ hist: [...T.getLists().hist, H("h5", { kind: "demo", reason: "off_duty", actions: ended("h5") }), H("h6", { reason: "off_duty" })], ext: T.getLists().ext });
  await go("#/h/h5");
  assert.deepEqual([shown("#x-composer"), shown("#x-takeover"), $x("#x-tag").textContent], [false, true, "已结束"]);
  await go("#/h/h6");
  assert.deepEqual([shown("#x-composer"), shown("#x-takeover"), $x("#x-note").textContent], [false, false, ""], "nothing guessed from its reason or kind");
  assert.deepEqual(E.cmds(), [], "reading them starts nothing");

  // Sent with a file still uploading, then the user moves on: it resumes h1 all the same and leaves them where they went.
  await go("#/h/h1");
  assert.deepEqual(picks.map(s => s.value), ["sonnet", "high", "plan"], "settings follow the draft without starting anything");
  assert.deepEqual(E.cmds(), []);
  let finish;
  const file = { name: "a.txt", uploading: true, done: new Promise((r) => { finish = r; }) };
  $x("#x-composer")._files.push(file);
  $x("#x-input").value = "接着跑";
  $x("#x-composer").dispatchEvent({ type: "submit" });
  await go("#/x/x9");
  assert.deepEqual([shown("#x-resume-hint"), shown("#x-hint"), ...picks.map(s => s.hidden)], [false, true, true, true, true]);
  launch = ndjson();
  Object.assign(file, { uploading: false, path: "/tmp/a.txt" });
  finish();
  await settle();
  launch.line({ pane_id: "w5:p1", sid: "sid-h1", starting: true });
  await settle();
  assert.deepEqual(E.cmds().map(resumed), [["resume-send", histTarget("h1"), { prompt: "接着跑\n\n附件：\n/tmp/a.txt", model: "sonnet", effort: "high", permission: "plan", early: true }]],
    "the message resumes the entry it was sent from, never the page open once its file is up");
  assert.match(E.apiCalls.find((c) => c.url === "/api/session/resume-send").headers["X-Calico-Operation"], /^\d{13}\.[0-9a-f]{32}$/,
    "its first message is one delivery: its operation on the early ask");
  assert.equal(T.getRoute().extCur, "x9", "and the launch does not take the user back");
  launch.line({ pane_id: "w5:p1", error: "boom" });
  await settle();
  assert.equal(E.apiCalls.some((c) => c.url.startsWith("/api/history/h1")), false, "a launch still starting, here failing, keeps the entry");
  assert.equal(T.getLists().hist.some((h) => h.id === "h1"), true);
  await go("#/h/h1");
  assert.deepEqual([$x("#x-input").value, [...$x("#x-composer")._files]], ["接着跑", [file]],
    "the message that never went in is its conversation's draft again, there on its page: as written, its very file along");
  assert.equal(E.apiCalls.filter((c) => c.url === "/api/session/resume-send").length, 1, "never sent again by itself");
  $x("#x-input").value = "";
  $x("#x-composer")._files.length = 0;

  // The continue button on an ordinary entry: the launch is done when it answers, so the entry goes, as before.
  launch = { res: json({ pane_id: "w6:p1", sid: "sid-h2" }) };
  await go("#/h/h2");
  $x("#x-takeover").dispatchEvent({ type: "click" });
  await settle();
  assert.deepEqual(resumed(E.cmds().at(-1)), ["resume", histTarget("h2"), { prompt: "" }], "a plain continue, never early");
  assert.equal(E.apiCalls.some((c) => c.url === "/api/history/h2/delete"), true);
  assert.equal(E.ctx.location.hash, "#/p/w6%3Ap1", "the page still on it follows to the pane");

  const native = H("hc", { kind: "codex", reason: "off_duty", model: "gpt", perm: "auto", permission_inferred: true,
    actions: { read: true, resume: ["resume", "s-hc"], send: "resume", early: true, resume_settings: { model: true, permissions: ["auto", "auto-review"] } } });
  T.setSessions({ hist: [native] });
  const before = E.cmds().length;
  await go("#/h/hc");
  assert.equal(E.cmds().length, before, "opening the transcript starts nothing");
  pick(0, "gpt-x");
  assert.equal(picks[2].value, "auto", "the inferred mode remains visible");
  launch = { res: json({ id: "local-sid-hc", backend: "codex", sid: native.sid, sent: true }) };
  $x("#x-input").value = "继续";
  $x("#x-composer").dispatchEvent({ type: "submit" });
  await settle();
  assert.equal(E.cmds().at(-1)[0], "resume-send");
  assert.equal(E.cmds().at(-1)[2].model, "gpt-x");
  assert.equal("permission" in E.cmds().at(-1)[2], false, "a model change does not opt into the inferred mode");
  assert.equal(E.ctx.location.hash, "#/p/local-sid-hc", "a plain reply from Codex opens by id");

  // Gone panes: w7 open, its off-duty row never seen (on → gone); w8 parked; w9 closed for good.
  sessions = [H("h7", offHere("h7")), H("h8", offHere("h8")), H("h9", { actions: ended("h9", { early: true }) })];
  const P = (n, duty) => ({ pane_id: "w" + n + ":p1", name: "p" + n, kind: "claude", status: "idle", is_agent: true, cwd: "/tmp", sid: "sid-h" + n, session: "s-h" + n, duty });
  const prev = [P(7, "on"), P(8, "off"), P(9, "on")];
  T.setSessions({ agents: prev, hist: T.getLists().hist, ext: T.getLists().ext });
  const fa = { name: "a.png", path: "/tmp/a.png" }, fb = { name: "b.png", path: "/tmp/b.png" };
  await go("#/p/w8%3Ap1"); $x("#input").value = "w8 的草稿"; $x("#composer")._files.push(fb);
  await go("#/p/w9%3Ap1"); $x("#input").value = "w9 的草稿";
  await go("#/p/w7%3Ap1"); $x("#input").value = "w7 的草稿"; $x("#composer")._files.push(fa);
  E.document.hidden = true; // a background tab still moves drafts on this off-duty notice
  T.setSessions({ agents: [], hist: T.getLists().hist, ext: T.getLists().ext }); // as 01 has it: the state first
  T.followReleasedPanes(prev, []);
  await settle();
  assert.deepEqual([T.getRoute().extCur, shown("#x-composer"), $x("#x-input").value, [...$x("#x-composer")._files]], ["h:h7", true, "w7 的草稿", [fa]],
    "the open pane becomes its history page, with its draft and files");
  await go("#/h/h8");
  assert.deepEqual([$x("#x-input").value, [...$x("#x-composer")._files]], ["w8 的草稿", [fb]], "a parked one's draft waits on its page");
  assert.equal(T.paneComposer().take(T.sidKey("", "sid-h9")).text, "w9 的草稿", "a pane closed for good keeps its own");
}).then(async () => {
  // ─── 10b'. A released pane's history answering late: never once the pane runs again, nor for a release a newer
  // one of the same pane overtook; the pane's last release, still empty, follows as before ───
  const json = (v) => ({ ok: true, status: 200, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  const held = [];
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/history" ? new Promise((r) => held.push(r)) : null) });
  const { T } = E;
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  E.ctx.history.replaceState = (s, t, url) => { if (url) E.ctx.location.hash = url; };
  const H = (id, sid) => ({ id, kind: "claude", sid, session: "s-" + id, cwd: "/tmp", ended: "2026-12-14T03:00:00.000Z", reason: "off_duty" });
  const sessions = [H("hA", "sid-a"), H("hB", "sid-b")];
  const P = (sid) => ({ pane_id: "w7:p1", name: "p7", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp", sid, duty: "on" });
  const live = (agents) => T.setSessions({ agents, hist: sessions });
  const leave = async (a) => { live([]); T.followReleasedPanes([a], []); await settle(); return held.at(-1); }; // as 01 has it: state first
  const answer = async (r) => { r(json({ stream: "hist-a", revision: 1, sessions })); await settle(); };
  const page = () => [E.ctx.location.hash, T.getRoute().view];
  const A = P("sid-a"), B = P("sid-b"), A2 = P("sid-a");
  live([A]);
  await go("#/p/w7%3Ap1");

  const r1 = await leave(A);
  live([B]); // the same pane runs B before A's history lands
  await answer(r1);
  assert.deepEqual(page(), ["#/p/w7%3Ap1", "pane"], "a pane running again keeps its page");

  const r2 = await leave(B);
  live([A2]);
  const r3 = await leave(A2);
  await answer(r2);
  assert.deepEqual(page(), ["#/p/w7%3Ap1", "pane"], "an overtaken release never follows");
  await answer(r3);
  assert.deepEqual([E.ctx.location.hash, T.getRoute().extCur], ["#/h/hA", "h:hA"], "the pane's last release goes to its history");
}).then(async () => {
  // ─── 10c. Forking at a question: the new pane first; the question becomes its draft, never sent, only once the hub has
  // seen the pane run the fork; a branch the hub put aside leads to its history entry; a user gone elsewhere stays there ───
  const enc = new TextEncoder();
  const json = (status, v) => ({ ok: status < 300, status, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  const ndjson = () => {
    const chunks = [], waiters = [];
    const push = (v) => { const w = waiters.shift(); if (w) w(v); else chunks.push(v); };
    return {
      res: { ok: true, status: 200, headers: { get: (h) => (/content-type/i.test(h) ? "application/x-ndjson" : null) },
        body: { getReader: () => ({ read: () => (chunks.length ? Promise.resolve(chunks.shift()) : new Promise((r) => waiters.push(r))) }) } },
      line: (v) => push({ value: enc.encode(JSON.stringify(v) + "\n"), done: false }),
    };
  };
  let fork = null;
  const E = createEnv({ lang: "zh", respond: (url) => (["/api/session/fork", "/api/session/fork-history"].includes(url) ? fork.res : url === "/api/history" ? json(200, { stream: "hist-a", revision: 1, sessions: [] }) : null) });
  const { T } = E;
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  const toasts = () => [...E.document.querySelector("#toasts").children];
  const sentTo = (pane) => E.cmds().some(([, t]) => t?.pane_id === pane);
  T.setSessions({ agents: [{ pane_id: "w0:p1", workspace_id: "w0", terminal_id: "t0", name: "p0", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp", sid: "sid-src", binding: "b-src", session: "s-src",
    actions: { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", fork: true, echo: true } }], hist: [], ext: [] });
  const q = { kind: "user", text: "换个思路试试", turn_id: "turn-42" };
  const start = () => { fork = ndjson(); return T.forkPaneMsg({ disabled: false }, q, "s-src"); };
  const branch = (n) => T.sidKey("", "sid-f" + n); // the branch's own conversation, never the source's

  await go("#/p/w0%3Ap1");
  let p = start();
  fork.line({ pane_id: "w1:p1", workspace_id: "w1", sid: "sid-f1", starting: true });
  await p;
  assert.deepEqual(E.cmds(), [["fork", { sid: "sid-src", binding: "b-src", machine: "", pane_id: "w0:p1", workspace_id: "w0", terminal_id: "t0" },
    { turn_id: "turn-42", msg: "user", text: "换个思路试试", session: "s-src", kind: "codex", cwd: "/tmp", name: "", early: true }]], "the source pane's run, its fork as before");
  assert.equal(E.ctx.location.hash, "#/p/w1%3Ap1", "a user still on the source follows to the new pane");
  assert.equal(T.isLaunching("w1:p1"), true, "which sends nothing while the hub checks it");
  fork.line({ pane_id: "w1:p1", workspace_id: "w1" });
  await settle();
  assert.equal(E.document.querySelector("#input").value, "", "the source keeps its own draft");
  assert.equal(T.paneComposer().take(branch(1)).text, "换个思路试试", "then the question is its draft");
  assert.equal(sentTo("w1:p1"), false, "and is not sent");

  await go("#/p/w0%3Ap1");
  p = start();
  fork.line({ pane_id: "w2:p1", workspace_id: "w2", sid: "sid-f2", starting: true });
  await p;
  await go("#/p/w2%3Ap1");
  const before = toasts().length;
  fork.line({ error: "分叉出的会话正被别的客户端打开着。这个分支已经放进历史记录", session: "s-f2", history_id: "hf2" });
  await settle();
  assert.equal(E.ctx.location.hash, "#/h/hf2", "a page on the pane the hub closed goes to the branch's history entry");
  assert.equal(T.paneComposer().take(branch(2)).text, "", "the closed pane gets no draft: the entry keeps it");
  const told = toasts().slice(before);
  assert.deepEqual(told.map((t) => [t.querySelector(".toast-msg").textContent.includes("历史记录"), t.querySelector(".toast-act")?.textContent]), [[true, "查看分支"]],
    "one toast, leading to the branch");
  assert.equal(E.apiCalls.some((c) => c.url === "/api/history"), true, "whose entry is fetched");

  await go("#/p/w0%3Ap1");
  fork = { res: json(409, { error: "Codex 分叉出的会话和原会话对不上。这个分支已经放进历史记录", session: "s-f3", history_id: "hf3" }) };
  await T.forkPaneMsg({ disabled: false }, q, "s-src");
  await settle();
  assert.equal(E.ctx.location.hash, "#/p/w0%3Ap1", "put aside before any pane came: the user stays on the source");
  E.clickOn(toasts().at(-1).querySelector(".toast-act"));
  assert.equal(E.ctx.location.hash, "#/h/hf3", "until they follow the toast");

  await go("#/p/w0%3Ap1");
  p = start();
  await go("#/calico");
  fork.line({ pane_id: "w4:p1", workspace_id: "w4", sid: "sid-f4", starting: true });
  await p;
  fork.line({ pane_id: "w4:p1", workspace_id: "w4" });
  await settle();
  assert.equal(E.ctx.location.hash, "#/calico", "left for elsewhere while it forked, the user stays there");
  assert.equal(T.paneComposer().take(branch(4)).text, "换个思路试试", "and the new pane still gets its draft");

  // A pane whose actions say no fork (another computer's, one this Hub did not start) forks nothing.
  T.setSessions({ agents: [{ pane_id: "w0:p1", name: "p0", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp", sid: "sid-src", session: "s-src", actions: { read: true, send: "prompt" } }], hist: [], ext: [] });
  await go("#/p/w0%3Ap1");
  const forks = () => E.cmds().filter(([a]) => a === "fork").length, n = forks();
  await T.forkPaneMsg({ disabled: false }, q, "s-src");
  assert.equal(forks(), n);

  const h = { id: "h-src", session: "s-src", sid: "sid-src", kind: "codex", name: "下班喵", cwd: "/tmp", actions: { read: true, fork: true } };
  T.setSessions({ agents: [], hist: [h], ext: [] });
  await go("#/h/h-src");
  const count = E.cmds().length;
  p = start();
  fork.line({ pane_id: "w5:p1", workspace_id: "w5", sid: "sid-f5", starting: true });
  await p;
  fork.line({ pane_id: "w5:p1", workspace_id: "w5" });
  await settle();
  assert.deepEqual(E.cmds().slice(count).map(([action, t]) => [action, t.id, t.sid, t.session]), [["fork-history", h.id, h.sid, h.session]],
    "only the new branch launches, no resume or send to the off-duty source");
  assert.equal(T.paneComposer().take(branch(5)).text, q.text);
}).then(async () => {
  // ─── 10d. A link to an outside session (here a Codex App thread) whose conversation (its sid) this Hub runs in a personal
  // pane: the live state, never the cached one, takes the page to that pane with its draft and files, sending and starting
  // nothing; never to a pane not personal (a worker's). Its row gone once taken over, the old link (desktop.go's
  // "cx-"+session) still opens this computer's own Codex pane running that full session ───
  const native = "019b2c4e-7a10-7d21-9c3f-5e8a1b2c3d4e", link = "#/x/cx-" + native;
  const json = (status, v) => ({ ok: status < 300, status, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  let sendRes = null, rows = [{ id: "cx-" + native, kind: "codex", sid: "sid-cx", binding: "xb-cx", session: native, live: true, can_send: true, cwd: "/tmp", actions: { read: true, send: "external" } }];
  let listed = null, rev = 0; // this Hub's outside list, versioned: a new revision when it changes
  const extAnswer = () => { if (listed !== rows) { listed = rows; rev++; } return json(200, { stream: "ext-a", revision: rev, sessions: rows }); };
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/external" ? extAnswer()
    : url === "/api/session/external-send" ? new Promise((r) => { sendRes = r; }) : null) });
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  E.ctx.history.replaceState = (s, t, url) => { if (url) E.ctx.location.hash = url; };
  for (const f of [$x("#composer"), $x("#x-composer")]) Object.assign(f, { _files: [], _takeFiles: () => f._files.splice(0), _showFiles: (l) => { f._files = l; }, _restoreFiles: (l) => f._files.unshift(...l) });
  const own = { pane_id: "w3:p1", name: "codex-3", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp", sid: "sid-cx", session: native, duty: "on", machine: "" };
  // A pane not personal (no duty, as a worker's) and one not running it, both on its very sid and session; other
  // conversations (another computer, agent or session: each its own sid); the same sid on a linked Hub.
  const others = [{ duty: "" }, { is_agent: false }, { sid: "sid-mac2", machine: "mac2" }, { hub: "h2" }, { sid: "sid-claude", kind: "claude" }, { sid: "sid-short", session: native.slice(1) }]
    .map((o, i) => ({ ...own, pane_id: "w" + (4 + i) + ":p1", ...o }));
  const forged = { ...own, pane_id: "w10:p1", sid: "sid-forged" }; // its full native session under a sid its row contradicts
  const st = (agents) => ({ ok: true, agents, shells: [] });
  const acts = () => E.cmds().length;

  T.receiveState(st([own]), { hydrating: true });
  await go(link);
  assert.equal(T.getRoute().extCur, "cx-" + native, "a cached pane takes no page");
  const f = { name: "a.png", path: "/tmp/a.png" };
  $x("#x-input").value = "接着说";
  $x("#x-composer")._files.push(f);
  T.receiveState(st([...others, forged]));
  await settle();
  assert.equal(T.getRoute().extCur, "cx-" + native,
    "nor a pane not personal or not running it, another conversation, the same sid on another hub, nor its native session under another sid");
  T.receiveState(st([...others, forged, own]));
  await settle();
  assert.deepEqual([E.ctx.location.hash, T.getRoute().view, $x("#input").value, [...$x("#composer")._files]], ["#/p/w3%3Ap1", "pane", "接着说", [f]],
    "once the live state lists it, the page goes to the pane with its draft and files");
  await go("#/calico");
  await go(link);
  assert.equal(E.ctx.location.hash, "#/p/w3%3Ap1", "the old link opens the pane");
  assert.equal(acts(), 0, "sending and starting nothing");

  // A send from the link, still on its way as the page goes to the pane, fails: its text and files show there, not resent.
  T.paneComposer().take(T.sidKey("", "sid-cx"));
  T.receiveState(st(others));
  await go(link);
  const g = { name: "b.png", path: "/tmp/b.png" };
  $x("#x-input").value = "再试一次";
  $x("#x-composer")._files.push(g);
  $x("#x-composer").dispatchEvent({ type: "submit" });
  await settle();
  T.receiveState(st([...others, own]));
  await settle();
  sendRes(json(409, { error: "发送失败" }));
  await settle();
  assert.deepEqual([E.ctx.location.hash, $x("#input").value, [...$x("#composer")._files]], ["#/p/w3%3Ap1", "再试一次", [g]], "the failed message waits in the pane's composer");
  assert.deepEqual(E.cmds(), [["external-send", { id: "cx-" + native, sid: "sid-cx", machine: "", kind: "codex", session: native, binding: "xb-cx" }, { text: "再试一次\n\n附件：\n/tmp/b.png" }]],
    "sent once, to the row as listed");

  // Taken over, its row gone from the outside list: the old link still opens this computer's own personal Codex pane
  // running that full native session, once the live state lists it, and no other; sending and starting nothing.
  rows = [];
  T.setSessions({ ext: [] });
  T.receiveState(st(others));
  await go(link);
  assert.equal(T.getRoute().extCur, "cx-" + native, "no row: never a pane not personal or not running it, nor another hub, computer, agent or session");
  T.receiveState(st([...others, own]));
  await settle();
  assert.deepEqual([E.ctx.location.hash, T.getRoute().view], ["#/p/w3%3Ap1", "pane"], "the page goes to its own pane");
  await go("#/calico");
  await go(link);
  assert.equal(E.ctx.location.hash, "#/p/w3%3Ap1", "the old link still opens it");
  assert.equal(acts(), 1, "nothing sent or started beyond the one send");
}).then(async () => {
  // ─── 10e. One draft per conversation (its Hub and sid), on whatever pane or page shows it: a pane turning to another
  // conversation (/new) shows that one's, and a send of the old one failing late goes back to the old one; resumed in
  // another pane it comes along; a linked Hub's same sid is another conversation; an outside row the Hub merged into a
  // launch's sid (sid_aliases) is that conversation, while what was sent to the row stays sent there; a resume the Hub
  // answers with the pane already running it leaves the message there. Opening a record starts nothing ───
  const json = (status, v) => ({ ok: status < 300, status, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  let promptRes = null, sendRes = null, agentsRes = null, extRows = [], listed = null, rev = 0;
  const extAnswer = () => { if (listed !== extRows) { listed = extRows; rev++; } return json(200, { stream: "ext-a", revision: rev, sessions: extRows }); };
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/session/prompt" ? new Promise((r) => { promptRes = r; })
    : url === "/api/session/external-send" ? new Promise((r) => { sendRes = r; }) : url === "/api/session/resume-send" ? agentsRes
    : url === "/api/external" ? extAnswer() : url === "/api/super/ref" ? json(200, { id: "s9" }) : null) });
  // A session link goes to this Hub's agents by its ID and how to read it, and comes back as written.
  const link = "[写周报](#/s/claude/abc)", byID = "[写周报](#s9)（可用 \u0060calico session show s9\u0060 读取）";
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  E.ctx.history.replaceState = (s, t, url) => { if (url) E.ctx.location.hash = url; };
  for (const f of [$x("#composer"), $x("#x-composer")]) Object.assign(f, { _files: [], _takeFiles: () => f._files.splice(0), _showFiles: (l) => { f._files = l; }, _restoreFiles: (l) => f._files.unshift(...l) });
  const input = $x("#input"), files = () => [...$x("#composer")._files];
  const A = (pane, sid, x = {}) => ({ pane_id: pane, workspace_id: pane.split(":")[0], terminal_id: "t-" + pane, name: "claude-1", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp",
    sid, binding: "run-" + sid, session: "n-" + sid, duty: "on", actions: { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", echo: true }, ...x });
  const st = async (agents) => { T.receiveState({ ok: true, agents, shells: [] }, { render: true }); await settle(); };
  const prompts = () => E.cmds().filter(([a]) => a === "prompt");
  const fa = { name: "a.png", path: "/tmp/a.png" };

  await st([A("w1:p1", "sid-a")]);
  await go("#/p/w1%3Ap1");
  input.value = "先发这个 " + link;
  $x("#composer").dispatchEvent({ type: "submit" });
  await settle();
  assert.deepEqual(E.cmds(), [["prompt", { sid: "sid-a", binding: "run-sid-a", machine: "", pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t-w1:p1" }, { text: "先发这个 " + byID }]],
    "into its prompt, named by the pane's run");
  input.value = "a 的草稿";
  $x("#composer")._files.push(fa);
  await st([A("w1:p1", "sid-b")]); // /new: the same pane, another conversation
  assert.deepEqual([input.value, files()], ["", []], "the pane's new conversation starts clean");
  promptRes(json(500, { error: "发送失败", delivery: "rejected" }));
  await settle();
  assert.deepEqual([input.value, files()], ["", []], "the old conversation's late failure never lands in the new one");
  input.value = "b 的草稿";
  await st([A("w1:p1", "sid-b"), A("w2:p1", "sid-a")]); // a resumed in another pane
  await go("#/p/w2%3Ap1");
  assert.deepEqual([input.value, files()], ["先发这个 " + link + "\na 的草稿", [fa]], "its draft comes along, the message that failed first (as written), its file too");
  await go("#/p/w1%3Ap1");
  assert.equal(input.value, "b 的草稿", "the pane's new conversation keeps its own");
  // Each send names the pane's run as listed when it goes: refused under a run since replaced (the same conversation run
  // again in it), the message is the draft again, and sent anew it names the new run, never the refused one.
  input.value = "";
  const retry = () => { input.value = "重发这条"; $x("#composer").dispatchEvent({ type: "submit" }); return settle(); };
  await retry();
  await st([A("w1:p1", "sid-b", { binding: "run-sid-b-2" }), A("w2:p1", "sid-a")]);
  promptRes(json(409, { error: "这个会话已经换了一次运行" }));
  await settle();
  assert.equal(input.value, "重发这条", "the refused message comes back");
  await retry();
  promptRes(json(200, { ok: true }));
  await settle();
  assert.deepEqual(prompts().filter(([, t]) => t.pane_id === "w1:p1" && t.sid === "sid-b").map(([, t, i]) => [t.binding, i.text]),
    [["run-sid-b", "重发这条"], ["run-sid-b-2", "重发这条"]]);
  const ops = E.apiCalls.filter((c) => c.url === "/api/session/prompt").map((c) => c.headers["X-Calico-Operation"]);
  assert.ok(ops.length === 3 && ops.every((o) => /^\d{13}\.[0-9a-f]{32}$/.test(o)) && new Set(ops).size === 3, "each send by the user its own operation: " + ops);
  assert.equal(input.value, "");
  input.value = "b 的草稿";
  await st([A("w1:p1", "sid-b"), A("w2:p1", "sid-a"), A("w9:p1!peer", "sid-a", { hub: "peer" })]);
  await go("#/p/" + encodeURIComponent("w9:p1!peer"));
  assert.equal(input.value, "", "the same sid on a linked Hub is another conversation");

  extRows = [{ id: "x5", kind: "codex", sid: "sid-x", binding: "xb-x5", session: "n-x5", live: true, can_send: true, app: "Codex 桌面版", cwd: "/tmp", actions: { read: true, send: "external", via: "app" } }];
  const p0 = prompts().length;
  await go("#/x/x5");
  $x("#x-input").value = "外面写的 " + link;
  $x("#x-composer").dispatchEvent({ type: "submit" });
  await settle();
  $x("#x-input").value = "还没发的";
  await st([A("w1:p1", "sid-b"), A("w3:p1", "sid-l", { kind: "codex", sid_aliases: ["sid-x"] })]);
  assert.deepEqual([E.ctx.location.hash, input.value], ["#/p/w3%3Ap1", "还没发的"], "merged into the launch's sid: the row's page is that pane, with what was typed there");
  sendRes(json(409, { error: "发送失败" }));
  await settle();
  assert.equal(input.value, "外面写的 " + link + "\n还没发的", "the row's failed message comes back to the same conversation");
  assert.deepEqual([E.cmds().filter(([a]) => a === "external-send"), prompts().length - p0],
    [[["external-send", { id: "x5", sid: "sid-x", machine: "", kind: "codex", session: "n-x5", binding: "xb-x5", via: "app" }, { text: "外面写的 " + byID }]], 0],
    "sent once, to the row it was sent to; never redirected to the pane");

  agentsRes = json(409, { error: "这个会话已经在运行", code: "session_live", pane_id: "w4:p1", sid: "sid-h" });
  T.setSessions({ agents: [], ext: [], hist: [{ id: "h4", kind: "claude", sid: "sid-h", session: "n-h", cwd: "/tmp", ended: "2026-12-14T03:00:00.000Z", reason: "off_duty",
    actions: { read: true, early: true, send: "resume", resume: ["--resume", "n-h"] } }] });
  const c0 = E.cmds().length;
  await go("#/h/h4");
  assert.equal(E.cmds().length, c0, "opening the record starts nothing");
  $x("#x-input").value = "接着跑 " + link;
  $x("#x-composer").dispatchEvent({ type: "submit" });
  await settle();
  const [act, target, { label, ...rest }] = E.cmds().at(-1);
  assert.deepEqual([act, target, rest], ["resume-send", { id: "h4", sid: "sid-h", machine: "", kind: "claude", session: "n-h" }, { prompt: "接着跑 " + byID, early: true }]);
  assert.deepEqual([E.ctx.location.hash, input.value], ["#/p/w4%3Ap1", "接着跑 " + link], "already running: the page goes to its pane, the message waits there unsent, as written");

  // A pane listed with no actions (its Hub judged nothing it may take) gets neither a prompt nor typed text: the draft stays.
  const sends = () => E.cmds().length, n = sends();
  await st([A("w8:p1", "sid-z", { actions: undefined })]);
  await go("#/p/w8%3Ap1");
  input.value = "别发";
  $x("#composer").dispatchEvent({ type: "submit" });
  await settle();
  assert.deepEqual([sends(), input.value], [n, "别发"]);
}).then(async () => {
  // ─── 10f. A linked Hub's ended sessions: ids tagged once, its own computer's too; read and reopened on that Hub alone.
  // One that judges nothing reopens by hand with this Hub's args for its kind (peer_resume); a list that fails keeps its
  // rows reading only; linked anew, it lists nothing until it answers ───
  const json = (v, status = 200) => ({ ok: status < 300, status, headers: { get: (h) => (/content-type/i.test(h) ? "application/json" : null) }, json: async () => v, text: async () => JSON.stringify(v) });
  const peer = "https://hub1.example";
  const row = (id, x = {}) => ({ id, kind: "codex", session: "s-" + id, cwd: "/r", ended: "2026-12-14T03:00:00.000Z", ...x });
  let peerHist = json({ sessions: [row("a"), row("b", { kind: "claude", machine: "other" }), row("c", { kind: "demo" }), row("d", { actions: { read: true } })] });
  const E = createEnv({ lang: "zh", respond: (url) => (url === "/api/history" ? json({ stream: "hist-a", revision: 1, sessions: [], peer_resume: { codex: ["resume", "{session}"], claude: ["--resume", "{session}"] } })
    : url === peer + "/api/history" ? peerHist : url === peer + "/api/agents" ? json({ pane_id: "w3:p1", sid: "sid-a" }) : null) });
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  E.ctx.history.replaceState = (s, t, url) => { if (url) E.ctx.location.hash = url; };
  const hub = { key: "hub1", name: "Hub1", url: peer, token: "t" };
  T.linkHub(hub, { ok: true, machines: [{ id: "", name: "box", local: true, online: true }, { id: "other", name: "o", online: true }] });
  await T.loadHistory({ force: true });
  const plain = (v) => JSON.parse(JSON.stringify(v));
  assert.deepEqual(plain(T.getLists().hist.map((h) => [h.id, h.machine, h.actions])), [
    ["a!hub1", "!hub1", { read: true, resume: ["resume", "s-a"] }], ["b!hub1", "other!hub1", { read: true, resume: ["--resume", "s-b"] }],
    ["c!hub1", "!hub1", { read: true }], ["d!hub1", "!hub1", { read: true }]], "tagged once; its own judgment, else this Hub's args for its kind");

  const page = (x) => "#/h/" + encodeURIComponent(x + "!hub1");
  await go(page("a"));
  assert.deepEqual([$x("#x-takeover").hidden, $x("#x-takeover").disabled], [false, false], "an older Hub's keeps its continue button");
  $x("#x-takeover").dispatchEvent({ type: "click" });
  await settle();
  assert.equal(E.ctx.location.hash, "#/p/" + encodeURIComponent("w3:p1!hub1"), "its pane, on that Hub");
  await go(page("b"));
  $x("#x-takeover").dispatchEvent({ type: "click" });
  await settle();
  const launches = E.apiCalls.filter((c) => c.url.endsWith("/api/agents")).map((c) => [c.url, JSON.parse(c.body).machine, JSON.parse(c.body).args]);
  assert.deepEqual(launches, [[peer + "/api/agents", "", ["resume", "s-a"]], [peer + "/api/agents", "other", ["--resume", "s-b"]]], "reopened on its Hub alone, its machine there");
  assert.deepEqual(E.cmds(), [], "through its public API, never this Hub's own commands");
  assert.ok(E.apiCalls.some((c) => c.url.startsWith(peer + "/api/transcript?")), "read on its Hub");
  assert.equal(E.apiCalls.some((c) => c.url.startsWith("/api/transcript")), false, "never on this one");
  for (const x of ["c", "d"]) {
    await go(page(x));
    assert.equal($x("#x-takeover").hidden, true, x + ": nothing to reopen it with");
  }

  peerHist = json({ error: "boom" }, 500);
  await T.loadHistory({ force: true });
  assert.deepEqual(plain(T.getLists().hist.map((h) => [h.id, h.actions])), [["a!hub1", { read: true }], ["b!hub1", { read: true }], ["c!hub1", { read: true }], ["d!hub1", { read: true }]],
    "a list that fails keeps its last rows, reading only");
  T.linkHub(hub, null);
  await T.loadHistory({ force: true });
  assert.equal(T.getLists().hist.length, 0, "linked anew, not answered yet: none");
}).then(async () => {
  // ─── 10g. A command goes where its target is, never where its text points: a message to this Hub's pane naming a
  // linked Hub's ("!hub1") is this Hub's own command, as typed; that Hub's pane takes one through its public API. Stopping
  // a live Worker names its run (worker_id, worker_run), with a pane or none yet; closing a session names its pane ───
  const peer = "https://hub1.example";
  const rejected = { error: "原生 Codex 不支持终端命令 /new，请在终端会话中使用", delivery: "rejected" };
  const E = createEnv({ lang: "zh", respond: (url, init) => url === "/api/session/prompt" && JSON.parse(init.body).input.text === "/new"
    ? { ok: false, status: 409, headers: { get: () => "application/json" }, json: async () => rejected, text: async () => JSON.stringify(rejected) } : null });
  const told = (msg) => E.document.getElementById("toasts").children.some((t) => t.querySelector(".toast-msg").textContent === msg);
  const { T } = E;
  const $x = (sel) => E.document.querySelector(sel);
  const settle = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); E.flushRAF(); };
  const go = (hash) => { E.ctx.location.hash = hash; T.route(); return settle(); };
  const send = async (text) => { $x("#input").value = text; $x("#composer").dispatchEvent({ type: "submit" }); await settle(); };
  const sent = () => E.apiCalls.filter((c) => c.method === "POST" && /\/api\/(session|agents|panes|external|workspaces)\/|\/api\/super\/stop$/.test(c.url))
    .map((c) => [c.url, JSON.parse(c.body)]);
  const own = { pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", name: "claude-1", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp", machine: "",
    sid: "sid-a", binding: "run-a", session: "n-a", duty: "on", actions: { read: true, terminal: true, interrupt: true, approve: true, send: "prompt" } };
  const target = { id: "local-sid-c", sid: "sid-c", binding: "run-c", machine: "" };
  const native = { ...target, backend: "codex", kind: "codex", is_agent: true, name: "codex-1", status: "idle", session: "thread", cwd: "/tmp",
    actions: { read: true, interrupt: true, send: "prompt" } };
  T.receiveState({ ok: true, agents: [own, native], shells: [] }, { render: true });
  T.linkHub({ key: "hub1", name: "Hub1", url: peer, token: "t" }, { ok: true, agents: [native, { ...own, pane_id: "w9:p1", workspace_id: "w9", terminal_id: "t9", sid: "sid-r", binding: "run-r", actions: undefined }], shells: [] });
  const pane = { sid: "sid-a", binding: "run-a", machine: "", pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1" };

  await go("#/p/w1%3Ap1");
  await send("也问问 w9:p1!hub1 那边");
  await go("#/p/" + encodeURIComponent("w9:p1!hub1"));
  await send("你好");
  assert.deepEqual(sent(), [["/api/session/prompt", { target: pane, input: { text: "也问问 w9:p1!hub1 那边" } }], [peer + "/api/agents/w9%3Ap1/prompt", { text: "你好" }]]);

  const controls = ["#keys", "#kbd-toggle", "#more-keys"].map($x);
  for (const el of controls) E.body.appendChild(el);
  await go("#/p/" + target.id);
  assert.ok(controls.every((el) => el.hidden), "no terminal keys on desktop or phone");
  assert.equal($x("#d-close").textContent, "关闭会话");
  await send("继续 !hub1");
  assert.deepEqual(sent().at(-1), ["/api/session/prompt", { target, input: { text: "继续 !hub1" } }]);
  await send("/new");
  assert.ok(told(rejected.error));
  assert.equal($x("#input").value, "/new", "a rejected terminal command stays in the draft");
  const beforeClose = sent().length;
  E.ctx.confirm = () => assert.fail("no promise to kill native background processes");
  assert.equal(await T.closeLiveSession({ pane: { ...native, pane_id: native.id, background: true }, archive: true }), false);
  assert.ok(told("请先在当前会话里让 Codex 停止后台任务，再关闭会话。"));
  assert.equal(sent().length, beforeClose);
  E.ctx.confirm = () => true;
  $x("#thread")._chatView.gone();
  assert.equal($x("#gone").hidden, false);
  T.receiveState({ ok: true, agents: [own, { ...native, binding: "new" }], shells: [] }, { render: true });
  await settle();
  assert.ok($x("#gone").hidden && $x("#thread")._chatView, "the same conversation reopened in another tab gets a new chat feed");
  await go("#/p/w1%3Ap1");
  assert.ok(controls.every((el) => !el.hidden), "a Herdr pane keeps its terminal keys");
  assert.equal($x("#d-close").textContent, "关闭会话（结束后台进程）");
  await T.closeLiveSession({ paneId: target.id });
  assert.deepEqual(sent().at(-1), ["/api/session/close", { target: { ...target, binding: "new" }, input: {} }], "close the run without a workspace");
  await go("#/p/" + target.id + "!hub1");
  await send("对端 !hub1");
  assert.deepEqual(sent().at(-1), [peer + "/api/agents/local-sid-c/prompt?binding=run-c", { text: "对端 !hub1" }]);
  await T.closeLiveSession({ paneId: target.id + "!hub1" });
  assert.deepEqual(sent().at(-1), [peer + "/api/panes/local-sid-c/close?binding=run-c", {}]);

  const W = { id: "wk-7", worker_run: "wk-7/run-3", name: "fix", kind: "claude", machine: "", pane_id: "", workspace_id: "", status: "working", ended: false };
  const n = sent().length;
  await T.closeLiveSession({ supW: W });
  await T.closeLiveSession({ supW: { ...W, id: "wk-8", worker_run: "wk-8/run-1", name: "lint", pane_id: "w5:p1", workspace_id: "w5" } });
  await T.closeLiveSession({ pane: own });
  await T.closeLiveSession({ paneId: "w9:p1!hub1" });
  assert.deepEqual(sent().slice(n), [
    ["/api/session/stop", { target: { worker_id: "wk-7", worker_run: "wk-7/run-3", machine: "", pane_id: "", workspace_id: "" }, input: {} }],
    ["/api/session/stop", { target: { worker_id: "wk-8", worker_run: "wk-8/run-1", machine: "", pane_id: "w5:p1", workspace_id: "w5" }, input: {} }],
    ["/api/session/close", { target: pane, input: {} }],
    [peer + "/api/workspaces/w9/close", {}]]);
}).then(() => {
  // ─── 10h. A personal session's「完成了」stays 8 seconds, hover or focus still holding it ───
  const E = createEnv({ lang: "zh" });
  const { T } = E;
  const toasts = () => E.document.getElementById("toasts").children;
  const tick = (ms) => { E.advanceNow(ms); E.runDueTimers(); return toasts().length; };
  const done = (transition_id) => T.receiveState({ ok: true, shells: [], agents: [{ pane_id: "w1:p1", workspace_id: "w1", name: "ps-1", kind: "claude", is_agent: true,
    status: "idle", duty: "on", topic: "修分页", cwd: "/tmp", machine: "", transition: "done", transition_id }] }, { notify: true });
  done("t1");
  done("t2");
  assert.match(toasts()[0]?.querySelector(".toast-msg").textContent || "", /完成了$/);
  assert.deepEqual([tick(7900), tick(100)], [1, 0], "past the usual 2.6 seconds, gone at 8");
  done("t3");
  toasts()[0].dispatchEvent({ type: "mouseenter" });
  assert.equal(tick(20000), 1, "held while hovered");
  toasts()[0].dispatchEvent({ type: "mouseleave" });
  assert.equal(tick(1600), 0, "and goes soon after");
}).then(() => console.log("INLINE_CITE_INPUT_TEST_OK"), (err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath, panelsJSPath)
	if err != nil || !bytes.Contains(out, []byte("INLINE_CITE_INPUT_TEST_OK")) {
		t.Fatalf("inline cite input test failed: %v\n%s", err, string(out))
	}
}
