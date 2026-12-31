package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInlineCitePillAndSingleSlotJumpReturn(t *testing.T) {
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

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ─── Static CSS contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.equal(src.includes("a.cite-pill"), true, name + ": must style a.cite-pill");
  assert.equal(src.includes("a.cite-pill .cite-ico"), true, name + ": must style 11px monochrome .cite-ico");
  assert.equal(src.includes("a.cite-pill .cite-pending-dot"), true, name + ": must style .cite-pending-dot");
  assert.equal(src.includes(".msg.user a.cite-pill"), true, name + ": must style inverted user bubble cite-pill");
  assert.equal(src.includes(".super-jump.stage-return"), true, name + ": must style .super-jump.stage-return");
  assert.equal(src.includes(".super-jump.stage-return-up svg"), true, name + ": must support upward return arrow");
  assert.equal(src.includes(".super-jump.stage-return .sj-badge"), true, name + ": must style inline text inside stage-return");
  assert.equal(src.includes(".msg.flash.is-flash-soft::before"), true, name + ": must style soft neutral return breath");
  assert.equal(src.includes("a.cite-pill::after"), true, name + ": must expand touch target on coarse pointers");
}
assert.equal(appSrc.includes("renderInlineCitePill"), true, "web/app.js must include the cite-pill renderer");

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-14T03:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const apiCalls = [];
  const earlierResponses = new Map(Object.entries(opts.earlierResponses || {}));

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
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE";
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
      style: { setProperty() {}, removeProperty() {} },
      hidden: false,
      value: "",
      scrollTop: 0,
      scrollLeft: 0,
      clientWidth: 960,
      clientHeight: 600,
      offsetHeight: 40,
      offsetWidth: 520,
      get isConnected() {
        let p = el;
        while (p) { if (p === htmlEl) return true; p = p.parentElement; }
        return false;
      },
      get scrollHeight() {
        if (el === scroller) return Math.max(600, superThread.children.length * 160 + 80);
        return el.children.length * 160;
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
      insertBefore(child, ref) {
        if (!ref) return el.appendChild(child);
        if (child.tagName === "FRAGMENT") {
          for (const g of child.children.slice()) el.insertBefore(g, ref);
          child.children = [];
          return child;
        }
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
        for (const fn of (listeners.get(ev.type) || []).slice()) fn.call(el, ev);
        return true;
      },
      scrollTo(arg) {
        const top = typeof arg === "object" && arg ? Number(arg.top) : Number(arg);
        if (Number.isFinite(top)) {
          const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
          el.scrollTop = Math.max(0, Math.min(maxTop, top));
        }
      },
      getBoundingClientRect() {
        if (el === scroller) return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        let row = el;
        while (row && row.parentElement && row.parentElement !== superThread) row = row.parentElement;
        if (row && row.parentElement === superThread) {
          const idx = superThread.children.indexOf(row);
          const docTop = (idx >= 0 ? idx : 0) * 160;
          const top = docTop - scroller.scrollTop;
          return { top, bottom: top + 120, left: 40, right: 560, width: 520, height: 120 };
        }
        return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 };
      },
      getAnimations() { return []; },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
      [Symbol.for("nodejs.util.inspect.custom")]: {
        value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">",
        enumerable: false,
        configurable: true,
      },
    });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : sel === "#super-jump" ? "BUTTON" : "DIV";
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
  superJump.appendChild(makeEl("", "SVG"));
  superJump.appendChild(superJumpBadge);
  superComposer.appendChild(superJump);
  vCalico.appendChild(superComposer);
  body.appendChild(vCalico);

  for (const s of [
    "#app", "#login", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view",
    "#thread-drawer", "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#td-send", "#td-workers",
    "#td-target", "#td-target-text", "#td-target-reset", "#td-close", "#td-scrim", "#td-handle", "#td-widen",
    "#np-threads-cnt", "#calico-threads-list", "#pending-wrap", "#pending-bar", "#pending-list",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const lang = opts.lang || "zh";
  const ls = new Map([["calico.lang", lang]]);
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
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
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
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: (q) => ({ matches: q === "(prefers-reduced-motion: reduce)" ? true : false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      apiCalls.push({ url: String(url), method: init.method || (init.body ? "POST" : "GET") });
      const mkResp = (obj) => {
        const raw = JSON.stringify(obj);
        return {
          ok: true, status: 200,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj, text: async () => raw,
        };
      };
      if (String(url).startsWith("/api/super/earlier")) {
        const parsed = new URL(url, "http://127.0.0.1:7788");
        const anchor = parsed.searchParams.get("anchor") || "";
        return mkResp(earlierResponses.get(anchor) || { entries: [] });
      }
      return mkResp({ ok: true });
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
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    md: (s, o) => md(s, o),",
    "    parseUserParts: (s) => parseUserParts(s),",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    updateSuperJump: (o) => updateSuperJump(o),",
    "    jumpToEntry: (id, o) => jumpToEntry(id, o),",
    "    getJumpReturnOrigin: () => jumpReturnOrigin ? { ...jumpReturnOrigin } : null,",
    "    setJumpReturnOrigin: (v) => { jumpReturnOrigin = v; },",
    "    setSkippedUnreadReturn: (v) => { skippedUnreadReturn = v; },",
    "    setAnchorWin: (v) => { anchorWin = v; },",
    "    setReadCursor: (id) => { readCursorId = id; serverReadCursorId = id; },",
    "    setPickedOpt: (id, text) => { pickedReplyOpts.set(id, { state: 'picked', text, at: new Date().toISOString(), sending: false }); },",
    "    clearPickedOpt: (id) => { pickedReplyOpts.delete(id); },",
    "    getAnchorWin: () => anchorWin ? { anchorId: anchorWin.anchorId, len: anchorWin.entries.length } : null,",
    "    setLang: (l) => { if (typeof setLang === 'function') setLang(l); else ls.set('calico.lang', JSON.stringify(l)); },",
    "  };",
    "})();",
  ].join("\n");
  assert.equal(appSrc.includes(marker), true, "failed to locate final boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });

  function flushRAF() {
    for (let guard = 0; guard < 12 && rafQueue.length; guard++) {
      const q = rafQueue;
      rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  async function flushMicrotasks(rounds = 10) {
    for (let i = 0; i < rounds; i++) await Promise.resolve();
  }
  function advance(ms) {
    fakeNow += ms;
    for (const [id, t] of [...timers.entries()]) {
      if (t.at <= fakeNow) {
        if (t.interval) t.at = fakeNow + t.interval;
        else timers.delete(id);
        t.fn();
      }
    }
    flushRAF();
  }
  function clickOn(target) {
    const ev = {
      type: "click", target, button: 0, detail: 1,
      defaultPrevented: false, propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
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
  function userScrollTo(top) {
    advance(600);
    scroller.scrollTop = top;
    scroller.dispatchEvent({ type: "scroll", target: scroller });
    flushRAF();
  }

  return {
    T: ctx.__T, scroller, superThread, superJump, superJumpBadge, apiCalls,
    flushRAF, flushMicrotasks, advance, clickOn, userScrollTo,
  };
}

(async () => {
  // Build 14 messages spanning two days so scrolling covers >1500px.
  const entries = [
    { id: "e1040", role: "calico", at: "2026-12-13T05:00:00.000Z", text: "早期背景：v0.4.12 遗留记录" },
    { id: "e1041", role: "user", at: "2026-12-13T06:18:00.000Z", text: "定一下 v0.4.13 发布窗口" },
    { id: "e1042", role: "calico", at: "2026-12-13T06:19:00.000Z", topic: "v0.4.13 发布", text: "周四 18:00 冻结 release/0.4.13，参考 [早期背景](#e1040)。" },
    { id: "e1043", role: "user", at: "2026-12-13T08:35:00.000Z", text: "旧参数要不要一起清？" },
    { id: "e1044", role: "calico", at: "2026-12-13T08:36:00.000Z", topic: "v0.4.13 发布", text: "--legacy-socket 怎么处理？", options: ["保留并打印弃用警告", "直接移除"] },
    { id: "e1045", role: "user", at: "2026-12-13T10:05:00.000Z", text: "窄屏代码块检查完了吗？" },
    { id: "e1046", role: "calico", at: "2026-12-13T10:06:00.000Z", text: "检查完毕，390px 下不溢出。" },
    { id: "e1047", role: "user", at: "2026-12-13T11:20:00.000Z", text: "多话题与内联胶囊如何分层？" },
    { id: "e1048", role: "calico", at: "2026-12-13T11:21:00.000Z", topic: "引用交互设计", text: "顶部条管话题，正文胶囊管消息锚点。" },
    { id: "e1049", role: "user", at: "2026-12-14T01:42:00.000Z", text: "看下 [周四冻结分支口径](#e1042) 进度" },
    { id: "e1050", role: "calico", at: "2026-12-14T01:43:00.000Z", text: "单测全绿。" },
    { id: "e1051", role: "user", at: "2026-12-14T02:25:00.000Z", text: "好的。" },
    { id: "e1052", role: "calico", at: "2026-12-14T02:26:00.000Z", text: "代码里示例 ` + "`[代码内不替换](#e1042)`" + ` 与 \\[转义不替换](#e1042) 以及 ![图片不替换](#e1042) 都不应变成胶囊。" },
    { id: "e1053", role: "calico", at: "2026-12-14T02:55:00.000Z", text: "提醒：距 [周四冻结分支口径](#e1042) 还剩 7 小时，还差 [旧参数弃用拍板卡](#e1044) 未拍板，另附 [远古未加载条目](#e99)。" },
  ];

  const E = createEnv({
    earlierResponses: {
      e99: {
        entries: [
          { id: "e98", role: "user", at: "2026-12-01T01:00:00.000Z", text: "更早消息" },
          { id: "e99", role: "calico", at: "2026-12-01T01:05:00.000Z", text: "远古历史结论" },
        ],
        has_older: false,
        has_newer: true,
      },
    },
  });

  E.T.setView("calico");
  E.T.setReadCursor("e1053");
  E.T.applyLiveSuper({
    router: { kind: "claude", status: "idle", alive: true },
    entries,
    earlier: true,
    hasPending: true,
    pending: [{ id: "e1044", kind: "opt", options: ["保留并打印弃用警告", "直接移除"], at: "2026-12-13T08:36:00.000Z" }],
  }, { force: true });
  E.flushRAF();

  // ─── 1. Markdown parsing, code safety, local cache enrichment, fallback & zero network calls ───
  const citeFetches = E.apiCalls.filter((c) => c.url.includes("earlier") || c.url.includes("e99") || c.url.includes("e1042") || c.url.includes("e1044"));
  assert.equal(citeFetches.length, 0, "rendering cite pills must trigger zero entry-lookup network calls");
  const callsBeforeMd = E.apiCalls.length;

  const msg1052 = E.superThread.querySelector('.msg[data-id="e1052"]');
  assert.equal(Boolean(msg1052), true, "e1052 rendered");
  assert.equal(msg1052.querySelectorAll("a.cite-pill").length, 0, "inline code / escaped / image syntax must not render as .cite-pill");

  const fencedHtml = E.T.md("\x60\x60\x60md\n[代码块内不替换](#e1042)\n\x60\x60\x60\n\n[](#e1042) [12345678901234567890123456789012345678901](#e1042)");
  assert.equal(fencedHtml.includes("cite-pill"), false, "fenced code, empty label, and >40 char label must not become .cite-pill");

  const msg1049 = E.superThread.querySelector('.msg.user[data-id="e1049"]');
  assert.equal(Boolean(msg1049), true, "user bubble e1049 rendered");
  const userCite = msg1049.querySelector('a.cite-pill[data-goto="e1042"]');
  assert.equal(Boolean(userCite), true, "user bubble also parses [label](#eID) as .cite-pill");

  const msg1053 = E.superThread.querySelector('.msg[data-id="e1053"]');
  const pills1053 = msg1053.querySelectorAll("a.cite-pill[data-goto]");
  assert.equal(pills1053.length, 3, "e1053 renders all 3 cite pills");

  const pill1042 = msg1053.querySelector('a.cite-pill[data-goto="e1042"]');
  const pill1044 = msg1053.querySelector('a.cite-pill[data-goto="e1044"]');
  const pill99 = msg1053.querySelector('a.cite-pill[data-goto="e99"]');

  assert.equal(pill1042.getAttribute("href"), "#e1042", "cite-pill keeps native #eID href");
  assert.equal(pill1042.querySelector(".cite-lbl").textContent, "周四冻结分支口径", "cite-pill displays readable short label without cold ID");
  assert.equal(pill1042.textContent.includes("e1042"), false, "cold e1042 ID stays hidden from visible text");
  assert.equal(Boolean(pill1042.querySelector("svg.cite-ico")), true, "cite-pill includes monochrome SVG jump arrow");
  assert.equal(pill1042.title.includes("周四 18:00"), true, "known target enriches title from local cache");
  assert.equal(pill1042.getAttribute("aria-label").includes("周四冻结分支口径"), true, "aria-label includes visible label verbatim (WCAG 2.5.3)");
  assert.equal(Boolean(pill1042.querySelector(".cite-pending-dot")), false, "non-pending target omits pending dot");

  assert.equal(Boolean(pill1044.querySelector(".cite-pending-dot")), true, "open pending card target renders 5px .cite-pending-dot");
  assert.equal(pill1044.getAttribute("aria-label").includes("待拍板"), true, "open pending card aria-label notes pending decision");

  assert.equal(pill99.title, "跳转到历史消息", "unknown/unloaded target gracefully falls back without network fetch");
  assert.equal(E.apiCalls.length, callsBeforeMd, "unknown target fallback fires zero extra network requests");

  // Pending dot disappears immediately when e1044 is picked (in-place sync on patched DOM, zero network fetch)
  E.T.setPickedOpt("e1044", "保留并打印弃用警告");
  E.T.renderSuper();
  const msg1053AfterPick = E.superThread.querySelector('.msg[data-id="e1053"]');
  assert.equal(msg1053AfterPick === msg1053, true, "in-place patch keeps existing msg1053 DOM node intact");
  assert.equal(Boolean(msg1053AfterPick.querySelector('a.cite-pill[data-goto="e1044"] .cite-pending-dot')), false, "picking pending card immediately removes .cite-pending-dot");
  E.T.clearPickedOpt("e1044");
  E.T.renderSuper();
  assert.equal(Boolean(E.superThread.querySelector('.msg[data-id="e1053"] a.cite-pill[data-goto="e1044"] .cite-pending-dot')), true, "clearing pick restores .cite-pending-dot");

  // ─── 2. Single-slot jump-return + chained multi-jump preservation + smooth return & soft flash ───
  const bottomTop = Math.max(0, E.scroller.scrollHeight - E.scroller.clientHeight);
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump({ dist: 0 });
  assert.equal(E.superJump.hidden, true, "#super-jump starts hidden at bottom");

  // Click #1: e1053 -> e1042
  E.clickOn(pill1042);
  await E.flushMicrotasks();
  E.flushRAF();

  const orig1 = E.T.getJumpReturnOrigin();
  assert.equal(Boolean(orig1), true, "clicking .cite-pill records jumpReturnOrigin");
  assert.equal(orig1.entryId, "e1053", "origin entryId is e1053");
  assert.equal(orig1.fromBottom, true, "origin records fromBottom=true");
  assert.equal(orig1.dir, "down", "jumping up sets return direction down");
  assert.equal(E.superJump.hidden, false, "#super-jump reveals after cite jump");
  assert.equal(E.superJump.dataset.stage, "jump-return", "#super-jump enters stage=jump-return");
  assert.equal(E.superJump.classList.contains("stage-return"), true, "#super-jump applies .stage-return");
  assert.equal(E.superJump.classList.contains("stage-unread"), false, "stage-return does not stack .stage-unread");
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "downward return omits .stage-return-up");
  assert.equal(E.superJumpBadge.hidden, false, "return label slot is visible");
  assert.equal(E.superJumpBadge.textContent, "回到刚才位置", "return capsule text matches zh spec");
  assert.equal(E.superJump.getAttribute("aria-label"), "回到刚才位置", "return button aria-label matches visible text");
  assert.equal(E.superThread.querySelector('.msg[data-id="e1042"]').classList.contains("flash"), true, "target e1042 flashes on arrival");

  // Click #2 (chained jump): inside e1042, click pill -> e1040; must preserve initial origin e1053!
  const pill1040 = E.superThread.querySelector('.msg[data-id="e1042"] a.cite-pill[data-goto="e1040"]');
  assert.equal(Boolean(pill1040), true, "e1042 contains chained cite-pill to e1040");
  E.clickOn(pill1040);
  await E.flushMicrotasks();
  E.flushRAF();
  const orig2 = E.T.getJumpReturnOrigin();
  assert.equal(orig2.entryId, "e1053", "chained multi-jump preserves initial origin e1053");
  assert.equal(orig2.scrollTop, orig1.scrollTop, "chained multi-jump preserves initial scrollTop");
  assert.equal(E.superJump.dataset.stage, "jump-return", "#super-jump remains single-slot stage=jump-return");

  // Click #super-jump to return smoothly to e1053 (bottom) with soft neutral flash
  E.clickOn(E.superJump);
  await E.flushMicrotasks();
  E.flushRAF();
  assert.equal(E.T.getJumpReturnOrigin(), null, "clicking return button clears jumpReturnOrigin");
  assert.equal(E.superJump.hidden, true, "#super-jump hides after returning to bottom");
  assert.equal(E.scroller.scrollTop >= bottomTop - 4, true, "scroller returned to bottom");
  const landed1053 = E.superThread.querySelector('.msg[data-id="e1053"]');
  assert.equal(landed1053.classList.contains("flash"), true, "origin e1053 gets arrival highlight");
  assert.equal(landed1053.classList.contains("is-flash-soft"), true, "origin e1053 uses soft neutral focus-breath variant");

  // ─── 3. Manual scroll back to bottom or near origin silently dismisses jump-return ───
  E.clickOn(pill1042);
  await E.flushMicrotasks();
  E.flushRAF();
  assert.equal(E.superJump.dataset.stage, "jump-return", "second jump re-arms stage=jump-return");

  // User manually scrolls back within <=42px of bottom
  E.userScrollTo(bottomTop - 20);
  assert.equal(E.T.getJumpReturnOrigin(), null, "manual scroll back near bottom silently clears jumpReturnOrigin");
  assert.equal(E.superJump.hidden, true, "#super-jump auto-hides after manual scroll to bottom");

  // Mid-chat origin: start at scrollTop=900 (e1047 area), jump up to e1040, then manually scroll back within <=84px
  E.scroller.scrollTop = 900;
  await E.T.jumpToEntry("e1040", { recordReturn: "e1047" });
  E.flushRAF();
  assert.equal(E.T.getJumpReturnOrigin().entryId, "e1047", "mid-chat jump records e1047");
  assert.equal(E.superJump.dataset.stage, "jump-return", "mid-chat jump shows stage=jump-return");
  E.userScrollTo(950); // within 50px <= 84px of 900
  assert.equal(E.T.getJumpReturnOrigin(), null, "manual scroll within <=84px of origin silently clears jumpReturnOrigin");
  assert.equal(E.superJump.dataset.stage, "latest", "after clearing mid-chat return, #super-jump falls back cleanly to latest");

  // ─── 4. Upward return direction when jumping DOWN to a newer entry ───
  E.scroller.scrollTop = 60;
  await E.T.jumpToEntry("e1053", { recordReturn: "e1040" });
  E.flushRAF();
  assert.equal(E.T.getJumpReturnOrigin().dir, "up", "jumping down sets return direction up");
  assert.equal(E.superJump.classList.contains("stage-return-up"), true, "upward return adds .stage-return-up");
  E.clickOn(E.superJump);
  await E.flushMicrotasks();
  E.flushRAF();
  assert.equal(E.T.getJumpReturnOrigin(), null, "upward return clears origin");
  assert.equal(E.scroller.scrollTop < 260, true, "upward return scrolled back up near e1040");

  // ─── 5. Same-screen jump (<=84px) does not pop a redundant return pill ───
  E.scroller.scrollTop = bottomTop;
  await E.T.jumpToEntry("e1053", { recordReturn: "e1052" });
  E.flushRAF();
  assert.equal(E.T.getJumpReturnOrigin(), null, "same-screen jump within <=84px stays quiet without jumpReturnOrigin");

  // ─── 6. Cross-page anchorWin round-trip (tail -> older anchorWin -> back to live tail) ───
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump({ dist: 0 });
  const pill99Live = E.superThread.querySelector('.msg[data-id="e1053"] a.cite-pill[data-goto="e99"]');
  E.clickOn(pill99Live);
  await E.flushMicrotasks(30); // asks for its topic first
  E.flushRAF();
  assert.equal(E.T.getAnchorWin()?.anchorId, "e99", "clicking unloaded cite pill loads anchorWin for e99");
  assert.equal(E.T.getJumpReturnOrigin()?.entryId, "e1053", "cross-page jump preserves tail origin e1053");
  assert.equal(E.superJump.dataset.stage, "jump-return", "cross-page jump still presents stage=jump-return");

  E.clickOn(E.superJump);
  await E.flushMicrotasks();
  E.flushRAF();
  assert.equal(E.T.getAnchorWin(), null, "clicking return pill exits anchorWin back to live tail");
  assert.equal(E.T.getJumpReturnOrigin(), null, "cross-page return clears jumpReturnOrigin");
  assert.equal(E.superJump.hidden, true, "#super-jump hides after cross-page return to tail");

  // ─── 7. Existing unread-return compatibility + live direction flip ───
  E.T.setReadCursor("e1050");
  E.T.setSkippedUnreadReturn({ anchorId: "e1051", anchorOffset: 14, unreadFirstId: "e1051", fromAnchorWin: false, returning: false });
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump({ dist: 0 });
  assert.equal(E.superJump.dataset.stage, "unread-return", "existing unread-return priority remains intact");
  assert.equal(E.superJump.classList.contains("stage-unread-up"), true, "unread-return below anchor points up");
  E.scroller.scrollTop = 0;
  E.T.updateSuperJump();
  assert.equal(E.superJump.dataset.stage, "unread-return", "scrolled above unread anchor stays in unread-return");
  assert.equal(E.superJump.classList.contains("stage-unread-up"), false, "unread-return above anchor flips arrow down");
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump({ dist: 0 });
  assert.equal(E.superJump.classList.contains("stage-unread-up"), true, "scrolling back below unread anchor flips arrow up");
  E.T.setSkippedUnreadReturn(null);
  E.T.setReadCursor("e1053");

  // ─── 7b. Live return direction flip (DOM origin, same-window fallback, cross-window) ───
  E.scroller.scrollTop = 900;
  await E.T.jumpToEntry("e1040", { recordReturn: "e1047" });
  E.flushRAF();
  assert.equal(E.superJump.dataset.stage, "jump-return", "mid-chat jump arms jump-return");
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "above e1047 points down");
  // Scroll manually below e1047 (and >84px from 900 so origin stays armed)
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump();
  assert.equal(E.superJump.dataset.stage, "jump-return", "below e1047 keeps jump-return armed");
  assert.equal(E.superJump.classList.contains("stage-return-up"), true, "below e1047 flips return arrow up");
  // Scroll back above e1047
  E.scroller.scrollTop = 100;
  E.T.updateSuperJump();
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "back above e1047 flips return arrow down");
  // Same-window fallback when origin.entryId is missing from DOM (uses origin.scrollTop vs sc.scrollTop)
  E.T.setJumpReturnOrigin({ entryId: "", scrollTop: 900, fromBottom: false, fromAnchorWin: false, dir: "down", returning: false });
  E.scroller.scrollTop = 200;
  E.T.updateSuperJump();
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "same-window fallback above origin.scrollTop points down");
  E.scroller.scrollTop = 1300;
  E.T.updateSuperJump();
  assert.equal(E.superJump.classList.contains("stage-return-up"), true, "same-window fallback below origin.scrollTop flips up");
  // Cross-window: live-tail origin viewed from older anchorWin -> down
  E.T.setAnchorWin({ entries: [{ id: "e99", role: "calico", text: "old" }], hasOlder: false, hasNewer: true, anchorId: "e99" });
  E.T.setJumpReturnOrigin({ entryId: "e1053", scrollTop: 900, fromBottom: true, fromAnchorWin: false, dir: "up", returning: false });
  E.scroller.scrollTop = 100;
  E.T.updateSuperJump();
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "cross-window tail fromBottom origin in anchorWin points down");
  E.T.setJumpReturnOrigin({ entryId: "e1053", scrollTop: 900, fromBottom: false, fromAnchorWin: false, dir: "up", returning: false });
  E.T.updateSuperJump();
  assert.equal(E.superJump.classList.contains("stage-return-up"), false, "cross-window newer origin entryIdNum > anchorWin points down");
  // Cross-window: older anchorWin origin viewed from live tail -> up
  E.T.setAnchorWin(null);
  E.T.setJumpReturnOrigin({ entryId: "e99", scrollTop: 100, fromBottom: false, fromAnchorWin: true, dir: "down", returning: false });
  E.scroller.scrollTop = bottomTop;
  E.T.updateSuperJump({ dist: 0 });
  assert.equal(E.superJump.classList.contains("stage-return-up"), true, "cross-window older anchorWin origin viewed from live tail points up");
  E.T.setJumpReturnOrigin(null);

  // ─── 8. English locale check ───
  const EEn = createEnv({ lang: "en" });
  EEn.T.setView("calico");
  EEn.T.setReadCursor("e1053");
  EEn.T.applyLiveSuper({
    router: { kind: "claude", status: "idle", alive: true },
    entries: entries.map((x) => ({ ...x })),
    hasPending: true,
    pending: [{ id: "e1044", kind: "opt", options: ["Keep with warning", "Remove"] }],
  }, { force: true });
  EEn.flushRAF();
  const enPill99 = EEn.superThread.querySelector('.msg[data-id="e1053"] a.cite-pill[data-goto="e99"]');
  assert.equal(Boolean(enPill99), true, "EN env rendered cite-pill for e99");
  assert.equal(enPill99.title, "Jump to earlier message", "EN fallback title localized");
  EEn.scroller.scrollTop = Math.max(0, EEn.scroller.scrollHeight - EEn.scroller.clientHeight);
  await EEn.T.jumpToEntry("e1042", { recordReturn: "e1053" });
  EEn.flushRAF();
  assert.equal(EEn.superJumpBadge.textContent, "Back to previous spot", "EN jump-return capsule text localized");

  // ─── 9. Implicit origin (recordReturn: true) keeps entry + viewport offset across history loads ───
  {
    const win = (from, to) => ({
      entries: Array.from({ length: to - from + 1 }, (_, i) => ({
        id: "e" + (from + i), role: i % 2 ? "user" : "calico",
        at: new Date(Date.parse("2026-12-12T00:00:00.000Z") + (from + i) * 60000).toISOString(), text: "历史 " + (from + i),
      })),
      has_older: true,
      has_newer: true,
    });
    const earlierResponses = {
      e99: { entries: [{ id: "e99", role: "calico", at: "2026-12-01T01:05:00.000Z", text: "远古历史结论" }], has_older: false, has_newer: true },
      e1035: win(1035, 1039),
    };
    for (let n = 1020; n < 1035; n++) earlierResponses["e" + n] = win(1020, 1039);
    const R = createEnv({ earlierResponses });
    R.T.setView("calico");
    R.T.setReadCursor("e1053");
    R.T.applyLiveSuper({ router: { kind: "claude", status: "idle", alive: true }, entries: entries.map((x) => ({ ...x })), earlier: true }, { force: true });
    R.flushRAF();
    const rowTop = (id) => R.superThread.querySelector('.msg[data-id="' + id + '"]')?.getBoundingClientRect().top ?? null;
    const firstVisible = () => {
      for (const el of R.superThread.querySelectorAll(".msg[data-id]")) {
        const top = el.getBoundingClientRect().top;
        if (top >= 0) return { id: el.dataset.id, top };
      }
      return null;
    };
    const clickReturn = async () => { R.clickOn(R.superJump); await R.flushMicrotasks(); R.flushRAF(); };

    // 9a. History prepended above the origin; manually scrolling back near it still clears the return.
    R.scroller.scrollTop = 900;
    await R.T.jumpToEntry("e1035", { recordReturn: true });
    R.flushRAF();
    const o1 = R.T.getJumpReturnOrigin();
    assert.equal(rowTop("e1035") !== null && R.T.getAnchorWin() === null, true, "e1035 history reattached above the live tail");
    assert.equal(Boolean(o1?.anchor?.anchorId) && o1.entryId === o1.anchor.anchorId, true, "implicit origin records its reading anchor");
    assert.equal(o1.fromBottom, false, "mid-chat implicit origin is not fromBottom");
    assert.equal(o1.dir, "down", "jumping into older history returns downward");
    R.userScrollTo(R.scroller.scrollTop + rowTop(o1.anchor.anchorId) - o1.anchor.anchorOffset + 40);
    assert.equal(R.T.getJumpReturnOrigin(), null, "manual scroll back near the shifted origin clears jumpReturnOrigin");

    // 9b. Return after a history prepend lands on the same entry at the same viewport offset.
    R.scroller.scrollTop = 1537;
    const before2 = firstVisible();
    await R.T.jumpToEntry("e1022", { recordReturn: true });
    R.flushRAF();
    assert.equal(R.T.getJumpReturnOrigin()?.dir, "down", "second history jump arms a downward return");
    await clickReturn();
    assert.equal(R.T.getJumpReturnOrigin(), null, "return clears jumpReturnOrigin");
    assert.deepEqual(firstVisible(), before2, "return restores the same entry at the same offset after history insert");

    // 9c. Origin inside a loaded older page; a far jump drops that page, return reloads it and restores the offset.
    R.scroller.scrollTop = 850;
    const before3 = firstVisible();
    assert.equal(Number(before3.id.slice(1)) < 1040, true, "origin sits inside the loaded older page");
    await R.T.jumpToEntry("e99", { recordReturn: true });
    R.flushRAF();
    assert.equal(R.T.getAnchorWin()?.anchorId, "e99", "far jump switches to an anchor window");
    assert.equal(rowTop(before3.id), null, "far jump dropped the origin's older page");
    await clickReturn();
    assert.equal(R.T.getAnchorWin(), null, "return reattaches the origin page to the live tail");
    assert.equal(R.T.getJumpReturnOrigin(), null, "far return clears jumpReturnOrigin");
    assert.deepEqual(firstVisible(), before3, "far return restores the same entry at the same offset");
  }

  // An excerpt points to a paragraph only if the visible text identifies it uniquely.
  {
    const Q = createEnv({});
    Q.T.setView("calico");
    Q.T.applyLiveSuper({ router: { kind: "claude", status: "idle", alive: true }, entries: [
      { id: "e1", role: "calico", text: "重复内容。\n\n第二段，包含 唯一 的引用和重复内容。" },
      { id: "e2", role: "user", text: "再解释一下", re: { entry: "e1", who: "calico", text: "包含 唯一 的引用", excerpt: true } },
    ] }, { force: true });
    Q.flushRAF();
    const quote = Q.superThread.querySelector('a.is-excerpt[data-goto="e1"]');
    assert.ok(quote);
    Q.clickOn(quote);
    await Q.flushMicrotasks();
    Q.flushRAF();
    assert.match(Q.superThread.querySelector(".flash-quote").textContent, /^第二段/);
    await Q.T.jumpToEntry("e1", { excerpt: "重复内容" });
    Q.flushRAF();
    assert.equal(Q.superThread.querySelector(".flash-quote"), null, "ambiguous excerpt falls back to the message");
    assert.ok(Q.superThread.querySelector('.msg[data-id="e1"]').classList.contains("flash"));
  }

  console.log("PASS: inline cite pill & single-slot jump-return contracts");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("inline cite jump-return test failed: %v\n%s", err, string(out))
	}
}
