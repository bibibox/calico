package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFeedUXUnreadDockAndInlineThreadlet(t *testing.T) {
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

// ─── 1. CSS static contracts for Unread Dock & 1px Threadlet ───
{
  assert.ok(cssSrc.includes(".unread-sep-dot {"), "CSS must define gentle dot for .unread-sep");
  assert.ok(cssSrc.includes(".unread-sep.is-read {"), "CSS must soften .unread-sep once caught up");
  assert.ok(cssSrc.includes(".inplace-receipts::before {"), "CSS must render 1px vertical hairline for .inplace-receipts");
  assert.ok(cssSrc.includes(".inplace-threadlet {"), "CSS must style .inplace-threadlet pair container");
  assert.ok(cssSrc.includes(".inplace-reply {"), "CSS must style compact Calico reply link row");
  assert.ok(cssSrc.includes(".inplace-reply .ir-reply-sum {"), "CSS must truncate Calico reply summary to one line");
  assert.ok(cssSrc.includes(".reply-receipt-reply {"), "CSS must style .reply-receipt-reply wrapper below decision receipt");
  assert.ok(cssSrc.includes(".reply-receipt-reply::before {"), "CSS must render 1px vertical hairline for .reply-receipt-reply");
  assert.ok(cssSrc.includes(".reply-receipt-wrap.has-reaction.has-reply:not(.has-msg-state):not(:has(> .reply-receipt[open])) > .reply-receipt {"), "CSS must keep reaction stamp inline beside receipt when .has-reply wraps summary to next row");
  assert.ok(cssSrc.includes(".inplace-receipts::before,\n  .reply-receipt-reply::before { background: CanvasText; forced-color-adjust: none; }"), "forced-colors mode must keep decision receipt 1px hairline crisp");
}

// /api/identity payload for the next loadIdentity(); null keeps the hub defaults.
let mockIdentity = null;

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-15T10:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const viewportHeight = opts.viewportHeight || 520;
  const baseRowH = opts.baseRowH || 110;
  const replyExtraH = opts.replyExtraH || 28;
  let focused = opts.focused !== undefined ? !!opts.focused : true;
  let superThread = null;
  let scroller = null;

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
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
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
        if (k === "disabled") node.disabled = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(":hover")) continue;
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
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function rowHeightOf(row) {
    if (!row) return baseRowH;
    if (row.id === "unread-sep") return 28;
    if (row.classList?.contains("time-sep") || row.classList?.contains("day-sep")) return 24;
    const replyLinks = collect(row, (n) => n.tagName === "A" && n.classList?.contains("inplace-reply"));
    const receipts = collect(row, (n) => n.tagName === "BUTTON" && n.classList?.contains("inplace-receipt"));
    return baseRowH + receipts.length * 26 + replyLinks.length * replyExtraH;
  }
  function rowTopAndHeight(target) {
    if (!superThread) return { top: 0, height: baseRowH };
    const rows = superThread.children || [];
    let row = target;
    if (!rows.includes(row)) {
      row = target.closest(".say, .mine, .unread-sep, .time-sep, .day-sep");
    }
    let y = 0;
    for (const r of rows) {
      const h = rowHeightOf(r);
      if (r === row) return { top: y, height: h };
      y += h + 20;
    }
    return { top: 0, height: baseRowH };
  }
  function totalThreadHeight() {
    if (!superThread) return viewportHeight;
    let y = 0;
    for (const r of superThread.children || []) y += rowHeightOf(r) + 20;
    return Math.max(viewportHeight, y);
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      _scrollTop: 0, clientHeight: viewportHeight, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return rowHeightOf(el); },
      get scrollHeight() {
        if (el.id === "super-scroller" || el.id === "super-thread") return totalThreadHeight();
        return Math.max(el.clientHeight, (el.children.length || 1) * baseRowH);
      },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.appendChild(sub); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.insertBefore(sub, ref); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el; next.parentNode = el;
        el.children[idx] = next;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") { el.title = sv; }
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "title") return el.title || (attrs.has(k) ? attrs.get(k) : null);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) { let cur = el; while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; } return null; },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      dispatchEvent(ev) { for (const fn of [...(listeners.get(ev.type) || [])]) fn(ev); },
      getAnimations() { return []; },
      scrollTo(arg) { el.scrollTop = typeof arg === "object" ? Number(arg.top) : Number(arg); },
      getBoundingClientRect() {
        if (el.id === "super-scroller") {
          return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        }
        const geom = rowTopAndHeight(el);
        const top = geom.top - scroller.scrollTop;
        return { top, bottom: top + geom.height, left: 40, right: 560, width: 520, height: geom.height };
      },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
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
      els.set(sel, makeEl(id, sel.includes("input") ? "TEXTAREA" : "DIV"));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  scroller = makeEl("super-scroller", "DIV");
  superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const superJump = getEl("#super-jump");
  const superJumpBadge = makeEl("super-jump-badge", "SPAN");
  superJump.appendChild(superJumpBadge);
  body.appendChild(vCalico);
  body.appendChild(superJump);
  for (const s of [
    "#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view",
    "#thread-drawer", "#td-body", "#td-list", "#td-title", "#td-meta", "#td-locate-root",
    "#td-input", "#td-send", "#td-workers", "#td-target", "#td-target-text", "#td-target-reset",
    "#td-close", "#td-scrim", "#td-handle", "#td-widen", "#np-threads-cnt", "#calico-threads-list",
    "#worker-drawer",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#thread-drawer").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible",
    hasFocus() { return focused; },
    documentElement: htmlEl, body, title: "Calico", activeElement: null,
    getElementById(id) { return walk(htmlEl, (n) => n.id === id); },
    querySelector(sel) {
      if (sel === "#unread-sep") return walk(htmlEl, (n) => n.id === "unread-sep");
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createTextNode(txt) { const n = makeEl("", "#TEXT"); n._textOnly = String(txt ?? ""); return n; },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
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
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7799", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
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
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + ms, interval: ms }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url) => {
      const body = String(url) === "/api/identity" && mockIdentity ? JSON.stringify(mockIdentity) : '{"ok":true}';
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => JSON.parse(body), text: async () => body };
    },
    confirm: () => true, console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.addEventListener = (type, fn) => { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); };
  ctx.removeEventListener = () => {};
  ctx.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setReadCursorId: (id) => { readCursorId = id; },",
    "    setUnreadAnchorApplied: (v) => { unreadAnchorApplied = !!v; },",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (rootId, focusId) => openThreadDrawer(rootId, focusId),",
    "    commitChatRead: (id, o) => commitChatRead(id, o),",
    "    loadIdentity: (f) => loadIdentity(f),",
    "    getState: () => ({",
    "      readCursorId,",
    "      sessionUnreadMarkerId,",
    "      initialAnchorMode: calicoInitialAnchor?.mode || '',",
    "      jumpReturnOrigin,",
    "      activeJump: activeJump ? { targetId: activeJump.targetId } : null,",
    "    }),",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });

  function flushRAF() {
    for (let g = 0; g < 12 && rafQueue.length; g++) {
      const q = rafQueue; rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  function advanceTime(ms) {
    const target = fakeNow + ms;
    for (let g = 0; g < 100; g++) {
      let nextId = null, nextT = null;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && (!nextT || t.at < nextT.at)) { nextId = id; nextT = t; }
      }
      if (!nextT) break;
      fakeNow = nextT.at;
      if (nextT.interval) nextT.at = fakeNow + nextT.interval;
      else timers.delete(nextId);
      nextT.fn();
      flushRAF();
    }
    fakeNow = target;
    flushRAF();
  }
  async function flushMicrotasks(n = 8) { for (let i = 0; i < n; i++) await Promise.resolve(); }
  function clickOn(target) {
    const ev = {
      type: "click", target, button: 0, detail: 1,
      defaultPrevented: false, propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
    };
    let cur = target;
    while (cur && !ev.propagationStopped) { cur.dispatchEvent(ev); cur = cur.parentElement; }
    if (!ev.propagationStopped) {
      for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
    }
    return ev;
  }

  ctx.__T.setView("calico");
  return { ctx, T: ctx.__T, document, scroller, superThread, superJump, flushRAF, advanceTime, flushMicrotasks, clickOn };
}

function mkEntry(id, role, text, extra = {}) {
  const n = Number(String(id).replace(/\D+/g, "")) || 1;
  return Object.assign({
    id, role, text,
    at: new Date(Date.parse("2026-12-15T09:00:00.000Z") + n * 60000).toISOString(),
  }, extra);
}

(async () => {
  // ─── 2. Unread Dock threshold: 0–1 unread that fits sticks to bottom silently; >=2 unread docks with count & fades when read ───
  {
    const baseEntries = [
      mkEntry("e1", "user", "Morning status?"),
      mkEntry("e2", "calico", "All green so far."),
      mkEntry("e3", "user", "Check latency too."),
      mkEntry("e4", "calico", "Old reply."),
      mkEntry("e5", "calico", "Single new unread."),
    ];
    // 1 unread -> no #unread-sep, sticks to bottom
    const E1 = createEnv({ viewportHeight: 360 });
    E1.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e4",
      entries: baseEntries,
      workers: [], pending: [], pinned: [],
    });
    E1.flushRAF();
    assert.equal(E1.T.getState().sessionUnreadMarkerId, "", "1 unread must not arm sessionUnreadMarkerId");
    assert.equal(E1.document.querySelector("#unread-sep"), null, "1 unread must not render #unread-sep");
    assert.equal(E1.T.getState().initialAnchorMode, "unread-auto", "1 unread that fits sticks to bottom, till a late image makes it not fit");
    assert.equal(E1.scroller.scrollTop, Math.max(0, E1.scroller.scrollHeight - E1.scroller.clientHeight), "1 unread scrollTop is at bottom");

    // 4 unread -> docks at #unread-sep above e5 with count copy (ZH & EN)
    const manyEntries = [
      ...baseEntries,
      mkEntry("e6", "calico", "Second unread update."),
      mkEntry("e7", "calico", "Third unread update."),
      mkEntry("e8", "calico", "Fourth unread update."),
    ];
    const E2 = createEnv({ viewportHeight: 340 });
    E2.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e4",
      entries: manyEntries,
      workers: [], pending: [], pinned: [],
    });
    E2.flushRAF();
    const sep = E2.document.querySelector("#unread-sep");
    assert.ok(sep, ">= 2 unread must render #unread-sep");
    assert.equal(sep.dataset.firstUnread, "e5", "#unread-sep anchors above first unread e5");
    assert.equal(sep.dataset.unreadCount, "4", "#unread-sep records unread count 4");
    assert.ok(sep.querySelector(".unread-sep-dot"), "#unread-sep renders gentle dot");
    assert.equal(sep.querySelector(".unread-sep-txt")?.textContent, "以下 4 条新动态", "ZH copy shows 以下 4 条新动态");
    assert.equal(E2.T.getState().initialAnchorMode, "unread", "overflowing >= 2 unread docks in unread mode");
    assert.ok(E2.scroller.scrollTop < E2.scroller.scrollHeight - E2.scroller.clientHeight, "docked scrollTop is above bottom");

    // New 5th unread arrives -> patches #unread-sep in-place preserving exact DOM node
    E2.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e4",
      entries: [...manyEntries, mkEntry("e9", "calico", "Fifth unread update.")],
      workers: [], pending: [], pinned: [],
    });
    E2.flushRAF();
    const sepAfter = E2.document.querySelector("#unread-sep");
    assert.equal(sepAfter === sep, true, "updating unread count patches #unread-sep DOM node in-place");
    assert.equal(sepAfter.querySelector(".unread-sep-txt")?.textContent, "以下 5 条新动态", "count updates live to 5");

    // EN copy check
    E2.ctx.CalicoI18n.setLang("en");
    E2.T.renderSuper({ force: true });
    E2.flushRAF();
    assert.equal(E2.document.querySelector("#unread-sep .unread-sep-txt")?.textContent, "5 new below", "EN copy shows 5 new below");

    // Catching up read cursor adds .is-read without turning count into 0
    E2.ctx.CalicoI18n.setLang("zh");
    E2.T.commitChatRead("e9", { immediate: true });
    E2.T.renderSuper({ force: true });
    E2.flushRAF();
    const sepRead = E2.document.querySelector("#unread-sep");
    assert.ok(sepRead && sepRead.classList.contains("is-read"), "caught-up #unread-sep gets .is-read");
    assert.equal(sepRead.querySelector(".unread-sep-txt")?.textContent, "以下 5 条新动态", "caught-up #unread-sep retains batch count label");
  }

  // ─── 3. Inline Reply 1px Threadlet: async Calico receipt + anti-jump anchor + click-to-jump + stage-return ───
  {
    const E = createEnv({ viewportHeight: 360, baseRowH: 110, replyExtraH: 30 });
    const entries = [
      mkEntry("e1", "user", "Kick off benchmark"),
      mkEntry("e2", "calico", "Gateway pool warmup finished at 96.4% reuse."),
      mkEntry("e3", "user", "What about cache shards?"),
      mkEntry("e4", "calico", "Shard locks split across 16 buckets cleanly."),
      mkEntry("e5", "user", "Check memory watermark"),
      mkEntry("e6", "calico", "RSS dropped 14.2% to 1.27 GB."),
      mkEntry("e7", "user", "Run integration flake loop"),
      mkEntry("e8", "calico", "20 consecutive runs green."),
      mkEntry("e9", "user", "Any doc lint issues?"),
      mkEntry("e10", "calico", "64 docs scanned, 3 deprecated examples found."),
      mkEntry("e11", "user", "Raise upstream timeout to 1500ms and recheck hit rate", {
        in_place: true,
        re: { entry: "e2", who: "Calico", text: "Gateway pool warmup finished" },
      }),
    ];

    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e10",
      entries,
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const msgE2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    const btnBefore = msgE2?.querySelector('button.inplace-receipt[data-focus-msg="e11"]');
    assert.ok(btnBefore, "e2 renders Row 1 button.inplace-receipt for in-place comment e11");
    assert.equal(msgE2.querySelector("a.inplace-reply"), null, "before Calico replies, no Row 2 a.inplace-reply exists");
    const e2Kids = msgE2.children;
    const e2Acts = e2Kids.findIndex((c) => c.classList.contains("msg-acts"));
    const e2Rail = e2Kids.findIndex((c) => c.classList.contains("inplace-receipts"));
    assert.ok(e2Acts >= 0 && e2Rail > e2Acts, "1px threadlet rail unfolds below the action bar (bar stays right under the body)");

    // Advance past initial boot anchor window, then user scrolls up to middle reading e6 (so e2 is ABOVE viewport!)
    E.advanceTime(2500);
    const msgE6 = E.superThread.querySelector('.msg.assistant[data-id="e6"]');
    const e6DocTop = msgE6.getBoundingClientRect().top + E.scroller.scrollTop;
    E.scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
    E.scroller.scrollTop = e6DocTop - 48;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.advanceTime(250);
    const e6ScreenTopBefore = msgE6.getBoundingClientRect().top;
    const scrollTopBefore = E.scroller.scrollTop;
    assert.ok(msgE2.getBoundingClientRect().bottom < 0, "e2 is strictly above the reading viewport");

    // Async Calico reply e12 arrives quoting e11 with Markdown noise -> mounts Row 2 on e2!
    const calicoReply = mkEntry("e12", "calico", "### 复测完成\n\n已调至 **1500ms** 并完成复测，回源超时归零，\x60hit_rate\x60 稳定在 [94.8%](https://example.com)。", {
      re: { entry: "e11", who: "你", text: "Raise upstream timeout to 1500ms and recheck hit rate" },
    });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e10",
      entries: [...entries, calicoReply],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // 3a) Row 1 button DOM node preserved in-place; Row 2 mounted cleanly with stripped Markdown summary
    const btnAfter = msgE2.querySelector('button.inplace-receipt[data-focus-msg="e11"]');
    assert.equal(btnAfter === btnBefore, true, "mounting Calico reply preserves exact Row 1 button.inplace-receipt DOM node");
    const replyLink = msgE2.querySelector('a.inplace-reply[data-goto="e12"]');
    assert.ok(replyLink, "Row 2 a.inplace-reply automatically mounts pointing to e12");
    assert.ok(replyLink.querySelector(".ir-reply-ico"), "Row 2 includes monochrome bent-corner SVG arrow");
    assert.equal(replyLink.querySelector(".ir-reply-who")?.textContent, "Calico", "Row 2 shows Calico label");
    assert.ok(replyLink.getAttribute("title").startsWith("查看 Calico 的回复："), "Row 2 title names Calico: " + replyLink.getAttribute("title"));
    assert.equal(replyLink.getAttribute("aria-label"), replyLink.getAttribute("title"), "Row 2 aria-label matches its title");
    const sumText = replyLink.querySelector(".ir-reply-sum")?.textContent || "";
    assert.ok(sumText.includes("复测完成") && sumText.includes("1500ms") && sumText.includes("94.8%"), "Row 2 summary keeps clean text: " + sumText);
    assert.equal(/[#*\x60\[\]]/.test(sumText), false, "Row 2 summary strips Markdown noise: " + sumText);
    assert.ok(replyLink.querySelector(".ir-reply-time"), "Row 2 renders reply timestamp");
    assert.ok(replyLink.querySelector(".ir-reply-chev svg"), "Row 2 renders trailing chevron");

    // 3b) Anti-jump scroll compensation: e2 grew by +30px above viewport -> scrollTop compensated by +30px, e6 did not move!
    const e6ScreenTopAfter = msgE6.getBoundingClientRect().top;
    assert.equal(E.scroller.scrollTop - scrollTopBefore, 30, "scrollTop compensated by exact +30px height growth above viewport");
    assert.equal(e6ScreenTopAfter, e6ScreenTopBefore, "currently read message e6 stayed pixel-pinned without downward push");

    // 3c) Click a.inplace-reply on e2 -> jumps to e12, flashes e12, activates .super-jump.stage-return
    E.scroller.scrollTop = 0;
    const ev = E.clickOn(replyLink);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(ev.defaultPrevented, true, "clicking a.inplace-reply prevents default anchor jump");
    const msgE12 = E.superThread.querySelector('.msg.assistant[data-id="e12"]');
    assert.ok(msgE12, "target bottom reply e12 exists in stream");
    assert.equal(msgE12.classList.contains("flash"), true, "target bottom reply e12 receives flash highlight");
    assert.ok(E.T.getState().jumpReturnOrigin, "clicking a.inplace-reply records jumpReturnOrigin");
    assert.equal(E.superJump.classList.contains("stage-return"), true, ".super-jump enters stage-return for one-tap return");

    // 3d) A nickname that arrives after the first paint repaints Row 2's author, title and aria-label in place.
    mockIdentity = { default_name: "Calico", assistant_name: "小花狸" };
    await E.T.loadIdentity();
    E.flushRAF();
    const nickLink = msgE2.querySelector('a.inplace-reply[data-goto="e12"]');
    assert.equal(nickLink?.querySelector(".ir-reply-who")?.textContent, "小花狸", "Row 2 label follows the late nickname");
    assert.ok(nickLink.getAttribute("title").startsWith("查看 小花狸 的回复："), "Row 2 title follows the late nickname: " + nickLink.getAttribute("title"));
    assert.equal(nickLink.getAttribute("aria-label"), nickLink.getAttribute("title"), "Row 2 aria-label follows the late nickname");
    mockIdentity = { default_name: "Calico", assistant_name: "" };
    await E.T.loadIdentity();
    E.flushRAF();
    assert.equal(msgE2.querySelector('a.inplace-reply[data-goto="e12"] .ir-reply-who')?.textContent, "Calico", "clearing the nickname restores Calico");
    mockIdentity = null;
  }

  // ─── 4. Decision Card Receipts (Scenarios A / B / C, exclusions, live SSE in-place patch & anti-jump compensation) ───
  {
    const E = createEnv({ viewportHeight: 360, baseRowH: 110, replyExtraH: 30 });
    const tBase = Date.parse("2026-12-15T11:00:00.000Z");
    const iso = (sec) => new Date(tBase + sec * 1000).toISOString();

    const decA = {
      id: "e59643",
      role: "calico",
      text: "先补齐拍板卡就地回执摘要再发 v0.4.14 吗？",
      options: ["先补再发", "直接发版"],
      pick: { state: "picked", text: "先补再发", at: iso(60) },
      at: iso(0),
    };
    const prePickSelfQuote = {
      id: "e59644",
      role: "calico",
      text: "补充说明：这个改动仅限前端视图层。",
      re: { entry: "e59643", who: "Calico", text: decA.text },
      at: iso(20),
    };
    const decB = {
      id: "e59647",
      role: "calico",
      text: "移动端窄屏的 1px 竖线缩进选哪种？",
      options: ["保持 13px", "收紧到 11px"],
      pick: { state: "custom", text: "移动端收紧到 11px 并和普通轻回执齐平", in_place: true, at: iso(120) },
      at: iso(100),
    };
    const userBInPlace = {
      id: "e59652",
      role: "user",
      text: "移动端收紧到 11px 并和普通轻回执齐平",
      in_place: true,
      re: { entry: "e59647", who: "Calico", text: decB.text },
      at: iso(120),
    };
    const fillerEntries = [
      { id: "e59653", role: "calico", text: "同步一下进度 1", at: iso(130) },
      { id: "e59654", role: "calico", text: "同步一下进度 2", at: iso(140) },
      { id: "e59655", role: "calico", text: "同步一下进度 3", at: iso(150) },
      { id: "e59656", role: "calico", text: "同步一下进度 4", at: iso(160) },
      { id: "e59657", role: "calico", text: "同步一下进度 5", at: iso(170) },
    ];
    // Noise replies that must NEVER bind to decA: quota-switch, peer-note, worker event quote
    const noiseEntries = [
      { id: "e59658", role: "calico", tone: "quota-switch", text: "已切换备用引擎", re: { entry: "e59643", who: "Calico" }, at: iso(180) },
      { id: "e59659", role: "calico", tone: "peer-note", text: "狗友同步备注", re: { entry: "e59643", who: "Calico" }, at: iso(185) },
    ];

    const initialEntries = [decA, prePickSelfQuote, decB, userBInPlace, ...fillerEntries, ...noiseEntries];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e59659",
      entries: initialEntries,
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const msgA = E.superThread.querySelector('.msg.assistant[data-id="e59643"]');
    const msgB = E.superThread.querySelector('.msg.assistant[data-id="e59647"]');
    const rrA0 = msgA?.querySelector('details.reply-receipt[data-entry="e59643"]');
    const rrB0 = msgB?.querySelector('details.reply-receipt[data-entry="e59647"]');
    assert.ok(rrA0 && rrB0, "both settled decision cards render bare details.reply-receipt before Calico replies");
    assert.equal(msgA.querySelector("a.inplace-reply"), null, "pre-pick self-quote / quota-switch / peer-note must NOT bind onto e59643");
    assert.equal(msgB.querySelector("a.inplace-reply"), null, "before Calico replies to e59652, e59647 has no a.inplace-reply");
    assert.equal(msgB.querySelectorAll(".inplace-receipts .inplace-threadlet").length, 0, "custom in-place e59652 is folded into details.reply-receipt inside unified .inplace-receipts rail with zero duplicate threadlet");

    // Expand details on decA to verify live SSE wrapping preserves both exact <details> node AND open state!
    rrA0.open = true;

    // Scroll so e59643 and e59647 are strictly ABOVE the reading viewport (reading e59656)
    E.advanceTime(2500);
    const msgRead = E.superThread.querySelector('.msg.assistant[data-id="e59656"]');
    const readDocTop = msgRead.getBoundingClientRect().top + E.scroller.scrollTop;
    E.scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
    E.scroller.scrollTop = readDocTop - 48;
    E.scroller.dispatchEvent({ type: "scroll" });
    E.advanceTime(250);
    const readScreenTopBefore = msgRead.getBoundingClientRect().top;
    const scrollTopBefore = E.scroller.scrollTop;
    assert.ok(msgA.getBoundingClientRect().bottom < 0 && msgB.getBoundingClientRect().bottom < 0, "both decision cards are strictly above the reading viewport");

    // Scenario A + B: SSE appends Calico bottom reply e59660 (to pick e59643) AND e59661 (to custom in-place e59652)
    const calicoReplyA = {
      id: "e59660",
      role: "calico",
      text: "### 已拍板\n\n收到，先补齐 **拍板卡回执** 再统一发 \x60v0.4.14\x60。",
      re: { entry: "e59643", who: "你选择了", text: "「先补再发」" },
      at: iso(190),
    };
    const calicoReplyB = {
      id: "e59661",
      role: "calico",
      text: "好的，已把窄屏缩进对齐到 **11px**，与 [轻回执](https://example.com) 保持同一条 1px 竖线。",
      re: { entry: "e59652", who: "你", text: userBInPlace.text },
      at: iso(195),
    };
    const step2Entries = [...initialEntries, calicoReplyA, calicoReplyB];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e59659",
      entries: step2Entries,
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // 4a) Exact <details> nodes and open state preserved across bare -> .reply-receipt-wrap.has-reply upgrade!
    const wrapA = msgA.querySelector(".reply-receipt-wrap.has-reply");
    const rrA1 = wrapA?.querySelector('details.reply-receipt[data-entry="e59643"]');
    const linkA = wrapA?.querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e59660"]');
    assert.equal(rrA1 === rrA0, true, "Scenario A: live SSE reply preserves exact <details.reply-receipt> DOM node");
    assert.equal(rrA1.open, true, "Scenario A: live SSE reply preserves <details open> state");
    assert.ok(linkA, "Scenario A: mounts a.inplace-reply pointing to e59660 inside .reply-receipt-reply");
    assert.equal(linkA.dataset.replyFor, "e59643", "Scenario A: data-reply-for binds to card e59643");
    const sumA = linkA.querySelector(".ir-reply-sum")?.textContent || "";
    assert.ok(sumA.includes("已拍板") && sumA.includes("拍板卡回执") && sumA.includes("v0.4.14"), "Scenario A summary text: " + sumA);
    assert.equal(/[#*\x60\[\]]/.test(sumA), false, "Scenario A summary strips Markdown noise: " + sumA);

    const wrapB = msgB.querySelector(".reply-receipt-wrap.has-reply");
    const rrB1 = wrapB?.querySelector('details.reply-receipt[data-entry="e59647"]');
    const linkB = wrapB?.querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e59661"]');
    assert.equal(rrB1 === rrB0, true, "Scenario B: live SSE reply preserves exact <details.reply-receipt> DOM node");
    assert.ok(linkB, "Scenario B: mounts a.inplace-reply pointing to e59661 via deduplicated user entry e59652");
    assert.equal(linkB.dataset.replyFor, "e59652", "Scenario B: data-reply-for records deduplicated user entry e59652");
    const sumB = linkB.querySelector(".ir-reply-sum")?.textContent || "";
    assert.ok(sumB.includes("11px") && sumB.includes("轻回执"), "Scenario B summary text: " + sumB);
    assert.equal(/[#*\x60\[\]]/.test(sumB), false, "Scenario B summary strips Markdown noise: " + sumB);
    assert.equal(msgB.querySelectorAll(".inplace-receipts .inplace-threadlet").length, 0, "Scenario B keeps zero duplicate .inplace-threadlet inside unified .inplace-receipts rail");

    // 4b) Anti-jump scroll compensation: 2 decision cards above viewport each grew by +30px = +60px!
    assert.equal(E.scroller.scrollTop - scrollTopBefore, 60, "scrollTop compensated by exact +60px for two above-viewport decision receipt replies");
    assert.equal(msgRead.getBoundingClientRect().top, readScreenTopBefore, "currently read message e59656 stayed pixel-pinned");

    // 4c) Scenario C: user adds an independent in-place question e59662 on ALREADY-picked decA, and Calico replies e59663 + an unrelated generic self-quote e59664 arrives!
    const followUpUserA = {
      id: "e59662",
      role: "user",
      text: "顺手核对下手机端 390px 截断",
      in_place: true,
      re: { entry: "e59643", who: "Calico", text: decA.text },
      at: iso(200),
    };
    const followUpCalicoA = {
      id: "e59663",
      role: "calico",
      text: "390px 与暗色主题均已核对无截断溢出。",
      re: { entry: "e59662", who: "你", text: followUpUserA.text },
      at: iso(210),
    };
    const unrelatedLaterQuoteA = {
      id: "e59664",
      role: "calico",
      text: "顺带回顾一下之前的拍板卡上下文。",
      re: { entry: "e59643", who: "Calico", text: decA.text },
      at: iso(220),
    };
    // Also add an explicit reaction on decA + edit calicoReplyA text to verify in-place coexistence patching!
    const decAReacted = { ...decA, reactions: [{ kind: "approved", by: "calico", note: "已拍板执行" }] };
    const calicoReplyAUpdated = { ...calicoReplyA, text: "### 已拍板\n\n收到，先补齐 **拍板卡回执** 并热替验绿。" };
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e59659",
      entries: [decAReacted, prePickSelfQuote, decB, userBInPlace, ...fillerEntries, ...noiseEntries, calicoReplyAUpdated, calicoReplyB, followUpUserA, followUpCalicoA, unrelatedLaterQuoteA],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Decision receipt on e59643 still binds strictly to e59660 (NOT e59663, NOT e59664), preserves exact <details> and <a> DOM nodes, AND coexists with reaction slot!
    const wrapAC = msgA.querySelector(".reply-receipt-wrap.has-reaction.has-reply");
    assert.ok(wrapAC, "Scenario C: decision wrap supports .has-reaction + .has-reply together");
    assert.equal(wrapAC.querySelector('details.reply-receipt[data-entry="e59643"]') === rrA0, true, "Scenario C: exact <details> node preserved");
    const linkAC = wrapAC.querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e59660"]');
    assert.equal(linkAC === linkA, true, "Scenario C: summary edit updates exact a.inplace-reply DOM node in-place");
    assert.ok((linkAC.querySelector(".ir-reply-sum")?.textContent || "").includes("热替验绿"), "Scenario C: updated summary text patched in-place");
    // Reaction slot sits before .reply-receipt-reply so Row 1 stays [details, reaction] and Row 2 is [reply-receipt-reply]
    const wrapACClasses = wrapAC.children.map((c) => c.className);
    assert.ok(wrapACClasses[0].includes("reply-receipt") && wrapACClasses[1].includes("silent-ack-slot") && wrapACClasses[2].includes("reply-receipt-reply"),
      "Scenario C: wrap child order must be [details.reply-receipt, .silent-ack-slot, .reply-receipt-reply], got: " + JSON.stringify(wrapACClasses));

    // Independent threadlet below on e59643 binds strictly to e59662 -> e59663!
    const threadletC = msgA.querySelector('.inplace-receipts .inplace-threadlet.has-reply[data-focus-msg="e59662"]');
    assert.ok(threadletC, "Scenario C: independent in-place reply e59662 renders inside .inplace-receipts below decision receipt");
    const linkC = threadletC.querySelector(':scope > a.inplace-reply[data-goto="e59663"]');
    assert.ok(linkC, "Scenario C: independent threadlet mounts e59663 summary link");
    assert.ok((linkC.querySelector(".ir-reply-sum")?.textContent || "").includes("390px"), "Scenario C: threadlet summary matches e59663");
    assert.equal(msgA.querySelectorAll("a.inplace-reply").length, 2, "Scenario C: strictly 2 distinct a.inplace-reply links on e59643 (e59660 + e59663), zero duplication or cross-talk");

    // 4d) Clicking a.inplace-reply on decision card jumps to target, flashes it, and arms .super-jump.stage-return
    E.scroller.scrollTop = 0;
    const evA = E.clickOn(linkAC);
    await E.flushMicrotasks();
    E.flushRAF();
    await E.flushMicrotasks();
    E.flushRAF();
    assert.equal(evA.defaultPrevented, true, "clicking decision card a.inplace-reply prevents default navigation");
    assert.equal(E.superThread.querySelector('.msg.assistant[data-id="e59660"]')?.classList.contains("flash"), true, "target Calico reply e59660 receives flash highlight");
    assert.equal(E.superJump.classList.contains("stage-return"), true, ".super-jump enters stage-return after clicking decision card reply link");

    // 4d') A late nickname reaches the decision receipt's reply link (cached via replyOptsSig) and the threadlet below it.
    assert.equal(linkAC.querySelector(".ir-reply-who")?.textContent, "Calico", "decision receipt reply shows Calico by default");
    mockIdentity = { default_name: "Calico", assistant_name: '小花狸<b>' };
    await E.T.loadIdentity();
    E.flushRAF();
    const recLink = msgA.querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e59660"]');
    const tlLink = msgA.querySelector('.inplace-threadlet > a.inplace-reply[data-goto="e59663"]');
    for (const [name, link] of [["decision receipt", recLink], ["threadlet", tlLink]]) {
      assert.equal(link?.querySelector(".ir-reply-who")?.innerHTML, "小花狸&lt;b&gt;", name + " reply label follows the late nickname, escaped");
      assert.ok(link.getAttribute("title").startsWith("查看 小花狸<b> 的回复："), name + " reply title follows the late nickname: " + link.getAttribute("title"));
      assert.equal(link.getAttribute("aria-label"), link.getAttribute("title"), name + " reply aria-label follows the late nickname");
    }
    mockIdentity = null;

    // 4e) Generic Tier-2 fallback (who: "Calico" after pick) works when no later user reply intervenes, and is blocked when a later user reply precedes it; dismissed / superseded / non-in-place custom never bind; Thread Drawer omits .reply-receipt-reply
    const E2 = createEnv({ viewportHeight: 360, baseRowH: 110, replyExtraH: 30 });
    const decGenericOk = {
      id: "e60001", role: "calico", text: "直接引用卡 ID 回复测试",
      options: ["确定", "取消"], pick: { state: "picked", text: "确定", at: iso(300) }, at: iso(290),
    };
    // Spacers keep replies off the row right below their card, so the binding rules themselves are checked.
    const spacerOk = { id: "e60002", role: "calico", text: "先同步一下排期。", at: iso(305) };
    const colGenericOk = {
      id: "e60003", role: "calico", text: "收到，直接按确定推进。",
      re: { entry: "e60001", who: "Calico", text: decGenericOk.text }, at: iso(310),
    };
    const decGenericBlocked = {
      id: "e60010", role: "calico", text: "后续普通回复不串台测试",
      options: ["A", "B"], pick: { state: "picked", text: "A", at: iso(320) }, at: iso(315),
    };
    const laterUserOnBlocked = {
      id: "e60011", role: "user", text: "后来又单独问了一句",
      re: { entry: "e60010", who: "Calico", text: decGenericBlocked.text }, at: iso(330),
    };
    const colAfterLaterUser = {
      id: "e60012", role: "calico", text: "回答后面的普通追问",
      re: { entry: "e60010", who: "Calico", text: decGenericBlocked.text }, at: iso(340),
    };
    const decDismissed = {
      id: "e60020", role: "calico", text: "已划掉卡",
      options: ["A", "B"], pick: { state: "dismissed", at: iso(350) }, at: iso(345),
    };
    const spacerDismissed = { id: "e60021", role: "calico", text: "顺带说一句进度。", at: iso(355) };
    const colOnDismissed = {
      id: "e60022", role: "calico", text: "无关回复",
      re: { entry: "e60020", who: "你选择了", text: "「A」" }, at: iso(360),
    };
    const decNonInPlaceCustom = {
      id: "e60030", role: "calico", text: "底部非就地自定义回复卡",
      options: ["A", "B"], pick: { state: "custom", text: "底部直接回的", in_place: false, at: iso(370) }, at: iso(365),
    };
    const userBottomCustom = {
      id: "e60031", role: "user", text: "底部直接回的", in_place: false,
      re: { entry: "e60030", who: "Calico", text: decNonInPlaceCustom.text }, at: iso(370),
    };
    const colBottomCustom = {
      id: "e60032", role: "calico", text: "底部已收到",
      re: { entry: "e60031", who: "你", text: userBottomCustom.text }, at: iso(380),
    };

    E2.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      last_read_entry_id: "e60032",
      entries: [decGenericOk, spacerOk, colGenericOk, decGenericBlocked, laterUserOnBlocked, colAfterLaterUser, decDismissed, spacerDismissed, colOnDismissed, decNonInPlaceCustom, userBottomCustom, colBottomCustom],
      workers: [], pending: [], pinned: [],
    });
    E2.flushRAF();

    assert.ok(E2.superThread.querySelector('.msg.assistant[data-id="e60001"] .reply-receipt-reply > a.inplace-reply[data-goto="e60003"]'), "Tier-2 generic Calico reply after pick binds cleanly");
    assert.equal(E2.superThread.querySelector('.msg.assistant[data-id="e60010"] .reply-receipt-reply'), null, "generic Calico reply after subsequent user turn must NOT hijack earlier pick receipt");
    assert.equal(E2.superThread.querySelector('.msg.assistant[data-id="e60020"] .reply-receipt-reply'), null, "dismissed card must NOT mount .reply-receipt-reply");
    assert.equal(E2.superThread.querySelector('.msg.assistant[data-id="e60030"] .reply-receipt-reply'), null, "non-in-place custom reply (already visible bottom bubble) must NOT duplicate .reply-receipt-reply on card");

    // Thread Drawer omits .reply-receipt-reply because full thread replies are already rendered linearly
    E2.T.openThreadDrawer("e60001", "e60001");
    E2.flushRAF();
    assert.equal(E2.document.querySelector("#td-list .reply-receipt-reply"), null, "Thread Drawer must NOT render duplicate .reply-receipt-reply");
  }

  // ─── 5. A reply shown right below its host drops the summary; a visible message in between brings it back ───
  {
    const E = createEnv({ viewportHeight: 360, baseRowH: 110, replyExtraH: 30 });
    const tBase = Date.parse("2026-12-15T12:00:00.000Z");
    const iso = (sec) => new Date(tBase + sec * 1000).toISOString();
    // Card -> dispatch folded into the reply's worker row -> hidden row -> time separator -> reply to the card.
    const card = { id: "e658", role: "calico", text: "先跑一遍回归再合并？", options: ["先跑回归", "直接合并"], pick: { state: "picked", text: "先跑回归", at: iso(600) }, at: iso(0) };
    const spawn = { id: "e661", role: "event", tone: "spawn", ref: "w1", text: "派出 w1", at: iso(630) };
    const hiddenRow = { id: "e662", role: "event", ref: "calico", tone: "info", text: "Calico 醒了", hidden: true, at: iso(640) };
    const reply = { id: "e663", role: "calico", text: "收到，已派 w1 先跑回归。", re: { entry: "e658", who: "你选择了", text: "「先跑回归」" }, at: iso(660) };
    // Plain in-place reply: the folded user row sits under its host, so the Calico reply is the next visible message.
    const host = { id: "e670", role: "calico", text: "缓存命中率 94%。", at: iso(700) };
    const ipUser = { id: "e671", role: "user", text: "再看下冷启动", in_place: true, re: { entry: "e670", who: "Calico", text: host.text }, at: iso(710) };
    const ipReply = { id: "e672", role: "calico", text: "冷启动 1.2s。", re: { entry: "e671", who: "你", text: ipUser.text }, at: iso(720) };
    // In-place custom pick resolves through the folded user row.
    const customCard = { id: "e680", role: "calico", text: "发布窗口选哪个？", options: ["今晚", "明早"], pick: { state: "custom", text: "改到周五下午", in_place: true, at: iso(800) }, at: iso(790) };
    const customUser = { id: "e681", role: "user", text: "改到周五下午", in_place: true, re: { entry: "e680", who: "Calico", text: customCard.text }, at: iso(800) };
    const customReply = { id: "e682", role: "calico", text: "好，改到周五下午。", re: { entry: "e681", who: "你", text: customUser.text }, at: iso(810) };
    // The adjacent pick-tier reply wins; hiding it must not fall back to the later generic reply.
    const fbCard = { id: "e690", role: "calico", text: "要不要开灰度？", options: ["开", "不开"], pick: { state: "picked", text: "开", at: iso(900) }, at: iso(890) };
    const fbPickReply = { id: "e691", role: "calico", text: "已开灰度。", re: { entry: "e690", who: "你选择了", text: "「开」" }, at: iso(910) };
    const fbUser = { id: "e692", role: "user", text: "另外看下日志量", at: iso(920) };
    const fbGeneric = { id: "e693", role: "calico", text: "回顾一下灰度卡。", re: { entry: "e690", who: "Calico", text: fbCard.text }, at: iso(930) };
    const base = [card, spawn, hiddenRow, reply, host, ipUser, ipReply, customCard, customUser, customReply, fbCard, fbPickReply, fbUser, fbGeneric];
    const apply = (entries) => {
      E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, last_read_entry_id: "e693", entries, workers: [], pending: [], pinned: [] });
      E.flushRAF();
    };
    const msg = (id) => E.superThread.querySelector('.msg.assistant[data-id="' + id + '"]');
    apply(base);

    const rows = E.superThread.children;
    const cardRow = rows.findIndex((r) => r.querySelector('.msg.assistant[data-id="e658"]'));
    assert.ok(rows[cardRow + 1]?.classList.contains("time-sep") && rows[cardRow + 2]?.querySelector('.msg.assistant[data-id="e663"]'),
      "only a time separator sits between card e658 and reply e663: " + JSON.stringify(rows.map((r) => r.className)));
    assert.ok(msg("e663").querySelector('.msg-worker-row[data-id="e661"]'), "dispatch e661 is folded into the reply's worker row");
    const rr0 = msg("e658").querySelector('details.reply-receipt[data-entry="e658"]');
    assert.ok(rr0, "adjacent picked card keeps its receipt");
    assert.equal(msg("e658").querySelector(".reply-receipt-reply"), null, "adjacent picked card drops the reply summary");

    const tl = msg("e670").querySelector('.inplace-threadlet[data-focus-msg="e671"]');
    assert.ok(tl?.querySelector("button.inplace-receipt"), "adjacent in-place reply keeps its receipt");
    assert.equal(tl.querySelector("a.inplace-reply"), null, "adjacent in-place reply drops the reply summary");
    assert.equal(tl.classList.contains("has-reply"), false, "adjacent threadlet is not marked has-reply");
    assert.ok(msg("e672"), "the real in-place reply still renders");

    assert.ok(msg("e680").querySelector('details.reply-receipt[data-entry="e680"]'), "adjacent custom card keeps its receipt");
    assert.equal(msg("e680").querySelector(".reply-receipt-reply"), null, "adjacent custom in-place reply drops the summary");
    assert.equal(msg("e690").querySelector(".reply-receipt-reply"), null, "hiding the adjacent pick reply never falls back to the later generic reply e693");

    // A visible event between card and reply brings the summary back; dropping it hides the summary again. The receipt node survives both patches.
    const gap = { id: "e660", role: "event", ref: "w2", tone: "done", text: "w2 完成", at: iso(620) };
    apply([card, gap, ...base.slice(1)]);
    const link = msg("e658").querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e663"]');
    assert.ok(link && link.closest(".reply-receipt-wrap")?.classList.contains("has-reply"), "a visible event between card and reply mounts the summary");
    assert.equal(link.dataset.replyFor, "e658", "the restored summary keeps its binding to the card");
    assert.equal(msg("e658").querySelector('details.reply-receipt[data-entry="e658"]') === rr0, true, "inserting a gap patches the receipt in place");
    // Flipping only gap.hidden (same id and text, fresh array) re-lays out both ways.
    for (const hidden of [true, false, true, false]) {
      apply([card, { ...gap, hidden }, ...base.slice(1)]);
      assert.equal(!!E.superThread.querySelector('.event[data-id="e660"]'), !hidden, "gap row follows hidden=" + hidden);
      assert.equal(!!msg("e658").querySelector('.reply-receipt-reply > a.inplace-reply[data-goto="e663"]'), !hidden, "summary follows gap hidden=" + hidden);
    }
    apply(base);
    assert.equal(msg("e658").querySelector(".reply-receipt-reply"), null, "removing the gap hides the summary again");
    assert.equal(msg("e658").querySelector('details.reply-receipt[data-entry="e658"]') === rr0, true, "removing the gap patches the receipt in place");
  }

  console.log("ALL_FEED_UX_UNREAD_DOCK_AND_THREADLET_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("feed ux unread dock & threadlet test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
