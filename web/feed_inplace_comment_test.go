package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFeedInPlaceCommentPrimitive covers the in-place comment experience on
// ordinary Calico cards: the 1px bubble icon, the borderless input that unfolds
// below the action bar (paste-image send, anchor lock, Esc draft dot), the
// bottom-most composer fallback, multi-round folding inside one 1px rail, the
// adjacent-comment de-duplication, and zero regression for decision cards.
func TestFeedInPlaceCommentPrimitive(t *testing.T) {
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
  const fetchLog = [];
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
        if (cur && cur.children.length === 0) {
          cur._textOnly = (cur._textOnly || "") + m[2];
          if (cur.tagName === "TEXTAREA") cur.value = decodeAttr(cur._textOnly);
        }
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
        if (k === "hidden") node.hidden = true;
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
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      let body = null;
      try { body = init && init.body ? JSON.parse(init.body) : null; } catch { body = null; }
      fetchLog.push({ url: u, body });
      const data = u.includes("/api/super/say") ? { ok: true, entry: opts.sayEntryId || "e900" } : { ok: true };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => data, text: async () => JSON.stringify(data) };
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
    "    getInline: () => ({ openId: openInlineDecisionId || '', replyEntry: replyTo?.entry || '', replyMode: replyTo?.mode || '', draft: (id) => getInlineDraft(id), files: (id) => getInlineFiles(id).length }),",
    "    setInlineFiles: (id, files) => { inlineDecisionFiles.set(id, files); },",
    "    syncInlineFiles: (id) => syncInlineFilesDom(id),",
    "    isBottomMost: (id) => isBottomMostFeedEntry(id),",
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
  function fireDoc(type, props) {
    const ev = Object.assign({
      type, button: 0, defaultPrevented: false, propagationStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
    }, props || {});
    for (const fn of [...(docListeners.get(type) || [])]) fn(ev);
    return ev;
  }
  return { ctx, T: ctx.__T, document, scroller, superThread, superJump, flushRAF, advanceTime, flushMicrotasks, clickOn, fireDoc, fetchLog };
}

function mkEntry(id, role, text, extra = {}) {
  const n = Number(String(id).replace(/\D+/g, "")) || 1;
  return Object.assign({
    id, role, text,
    at: new Date(Date.parse("2026-12-15T09:00:00.000Z") + n * 60000).toISOString(),
  }, extra);
}

const COMMENT_PATH = "M20.5 14.5a2 2 0 0 1-2 2h-10L4 20.5v-15a2 2 0 0 1 2-2h12.5a2 2 0 0 1 2 2z";
function cssBlock(sel) {
  const s = cssSrc.indexOf("\n" + sel + " {");
  assert.ok(s >= 0, "CSS block exists: " + sel);
  return cssSrc.slice(s, cssSrc.indexOf("}", s));
}
function idxOf(kids, pred) { return kids.findIndex(pred); }
const isActs = (el) => el.classList.contains("msg-acts");
const isRail = (el) => el.classList.contains("inplace-receipts");
const isCmtForm = (el) => el.tagName === "FORM" && el.classList.contains("reply-inline") && el.classList.contains("is-comment");
function baseFeed(n = 12) {
  const out = [];
  for (let i = 1; i <= n; i++) out.push(mkEntry("e" + i, i % 2 ? "user" : "calico", (i % 2 ? "问题 " : "回答 ") + i));
  return out;
}
function liveSup(entries, extra = {}) {
  return Object.assign({ router: { alive: true, status: "idle" }, last_read_entry_id: entries[entries.length - 1].id, entries, workers: [], pending: [], pinned: [] }, extra);
}
function readAt(E, id, pad = 40) {
  const el = E.superThread.querySelector('.msg[data-id="' + id + '"]');
  const docTop = el.getBoundingClientRect().top + E.scroller.scrollTop;
  E.scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
  E.scroller.scrollTop = docTop - pad;
  E.scroller.dispatchEvent({ type: "scroll" });
  E.advanceTime(250);
  return el;
}

(async () => {
  // ─── 0. Static contracts: 1px bubble icon, borderless input, short placeholder, mobile/dark refinements ───
  {
    assert.ok(appSrc.includes("const ICON_COMMENT ="), "ICON_COMMENT single-bubble line icon defined");
    assert.ok(appSrc.includes(COMMENT_PATH), "comment icon uses the 1px single speech-bubble path");
    assert.equal(appSrc.includes("M16 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1"), false, "legacy double-quote glyph is gone");
    assert.equal(appSrc.includes("ri-hint"), false, "no long keyboard hint bar under the comment input");
    const baseInline = cssBlock(".reply-inline");
    assert.ok(baseInline.includes("border: 0; border-radius: 11px;") && baseInline.includes("background: color-mix(in srgb, var(--fg) 3.6%, var(--bg));") && baseInline.includes("box-shadow: none;") && baseInline.includes("padding: 4px 6px 4px 12px;"), "decision card inline input unifies on Plan A lineless soft tinted surface sized to match 32px button row");
    const baseFocus = cssBlock(".reply-inline:focus-within");
    assert.ok(baseFocus.includes("background: color-mix(in srgb, var(--fg) 6.4%, var(--bg));") && !baseFocus.includes("box-shadow") && !baseFocus.includes("border"), "inline focus deepens surface tint only with zero 1px ring");
    assert.equal(cssSrc.includes(".reply-inline-cancel"), false, "redundant .reply-inline-cancel chrome removed");
    const sendBtn = cssBlock(".reply-inline-send");
    assert.ok(sendBtn.includes("border: 0;") && sendBtn.includes("background: var(--accent);") && sendBtn.includes("color: var(--on-accent);"), "inline send button unifies on solid monochrome accent language");
    assert.ok(cssBlock(".reply-inline-send:disabled").includes("opacity: .26;"), "disabled inline send keeps quiet transparent gray arrow");
    assert.ok(cssBlock(".reply-inline-attach").includes("opacity: .42;"), "inline attach + stays quiet at rest");
    const form = cssBlock(".reply-inline.is-comment");
    assert.ok(form.includes("border: 0") && form.includes("border-radius: 12px") && form.includes("box-shadow: none") && form.includes("width: 100%") && form.includes("padding: 6px 8px 6px 12px"), "comment input uses full-width borderless soft tinted paper surface");
    assert.equal(cssSrc.includes(".reply-inline.is-comment::before"), false, "comment input omits left vertical rail (no L-frame)");
    const row = cssBlock(".reply-inline.is-comment .ri-row");
    assert.ok(row.includes("border-bottom: 0") && row.includes("margin-left: 0") && row.includes("padding: 0"), "comment input row omits bottom hairline");
    assert.ok(cssSrc.includes("#v-calico .thread > :is(.say, .mine):has(> .msg > form.reply-inline.is-comment:not([hidden]), > form.reply-inline.is-comment:not([hidden])) + .say:is(.cont, .is-topic-switch)::after"), "open inline comment hides colliding next-row divider hairline");
    const retPill = cssBlock(".super-jump.stage-return");
    assert.ok(retPill.includes("border: 0;") && retPill.includes("box-shadow: 0 4px 16px") && retPill.includes("bottom: calc(100% + 12px);") && retPill.includes("padding: 0 15px 0 16px;"), "floating return pill uses borderless solid surface + soft shadow + wider padding");
    assert.ok(cssBlock(".reply-inline.is-comment .ri-quote-x").includes("width: 24px; height: 24px;"), "quote clear button aligns on 24x24 axis with send button");
    const thumbRm = cssBlock(".reply-inline.is-comment .ri-file-chip:has(> .draft-img) > .ri-file-rm");
    assert.ok(thumbRm.includes("border: 0;") && thumbRm.includes("color: #fff;") && thumbRm.includes("background: rgba(17, 17, 19, .56);"), "thumbnail remove button uses borderless dark translucent pill + white x");
    assert.equal(cssSrc.includes("#v-calico .say:is(:not(.has-copy-open), .has-co-check) .msg.assistant:has(> .reply-inline.is-comment) > .msg-acts"), false, "open inline comment never forces .msg-acts into normal flow between body and input");
    assert.equal(cssSrc.includes(":has(> .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)) > .msg-acts {\n  position: relative;"), false, "closed receipt-only card never reserves an invisible in-flow .msg-acts ghost gap");
    const snugRail = cssBlock("#v-calico .say:is(:not(.has-copy-open), .has-co-check) .msg.assistant > .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)");
    assert.ok(snugRail.includes("margin-top: 7px"), "receipt rail and open inline comment tuck 7px directly below body text");
    assert.ok(
      cssSrc.includes("#v-calico .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check) > .msg.assistant:has(> .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)) > .msg-acts {\n    position: absolute;\n    left: -6px;\n    top: calc(100% + 1px);\n    height: 22px;\n    padding: 0;\n    margin: 0;\n    border: 0;\n    border-radius: 0;\n    background: transparent;\n    box-shadow: none;"),
      "desktop hover/focus keeps receipt/comment-card action bar frameless and transparent below rail with zero layout shift",
    );
    assert.equal(
      cssSrc.includes("#v-calico .viewer.chatbg:not(.is-scrolling) .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check):hover > .msg.assistant:has(> .msg-acts + .inplace-receipts)"),
      false,
      "receipt card hover must not paint a grey border box around .msg-acts",
    );
    assert.equal(
      cssSrc.includes("#v-calico .viewer.chatbg:not(.is-scrolling) .thread > .say:is(:not(.has-copy-open), .has-copy-open.has-co-check):has(+ .say.is-same-topic):hover > .msg.assistant:has(> .msg-acts + .inplace-receipts)"),
      false,
      "same-topic receipt card hover also stays frameless because 28px gap clears .msg-acts cleanly without overlap",
    );
    assert.ok(
      cssSrc.includes(":has(> .msg-acts + .inplace-receipts):not(:has(> .reply-inline.is-comment)):has(:focus-visible) > .msg-acts {")
        && cssSrc.includes("#v-calico .say .msg.assistant:has(> .msg-acts + :is(.inplace-receipts, .reply-inline.is-comment)) > .msg-acts button::after {\n    inset: -2px -2px -7px;"),
      "desktop keyboard focus reveals frameless .msg-acts and coarse pointer trims top hit-area to avoid receipt/comment tap collision",
    );
    assert.ok(
      appSrc.includes('const ICON_PLUS_MINI =') && appSrc.includes('<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>')
        && !appSrc.includes("ICON_CLIP_MINI") && !appSrc.includes("m21.44 11.05"),
      "inline comment attach button unifies on the main composer minimal + SVG (paperclip removed)",
    );
    const attachSvg = cssBlock(".reply-inline.is-comment .reply-inline-attach svg");
    assert.ok(attachSvg.includes("stroke-width: 1.6") && attachSvg.includes("width: 15px; height: 15px;"), "inline comment + SVG matches main composer 1.6 stroke-width and visual weight");
    assert.equal(cssSrc.includes(".msg.assistant:not(.show-time):not(:has(> .reply-inline.is-comment)) > .msg-acts:not(:has(:focus-visible)) {\n    opacity: .45; visibility: visible;"), false, "touch action bar no longer forces permanent 0.45 icons (defaults to 0 permanent icons, tap-to-reveal)");
    assert.ok(appSrc.includes('if (window.getSelection?.()?.toString?.().trim()) return;'), "touch .show-time click handler ignores active text selections");
    assert.ok(appSrc.includes(".md-code, .msg-workers, .decision-wrap, .inplace-receipts, .re"), "touch .show-time click handler exempts worker/decision/receipt/quote subtrees");
    assert.ok(appSrc.includes('el.classList.remove("is-scrolling");\n      }, 240));'), ".is-scrolling cooldown tightened to 240ms");
    assert.ok(cssSrc.includes(":root[data-theme=\"dark\"] .inplace-threadlet .ip-media .thumb,") && cssSrc.includes("border-color: rgba(255, 255, 255, .10)"), "dark mode adds a faint 1px border to comment thumbnails");
    assert.ok(cssBlock(".inplace-receipts.is-expanded > .ip-older").includes("grid-template-rows: 1fr"), "fold expands smoothly via grid rows");
    assert.ok(cssBlock(".ip-older").includes("grid-template-columns: minmax(0, 1fr)"), "folded rail grid constrains inline width so timestamps never clip");
    assert.ok(cssBlock(".ip-older-inner").includes("min-width: 0"), "folded rail inner container shrinks cleanly on narrow mobile viewports");
    assert.ok(cssBlock("#v-calico .re-tail").includes("flex: none") && cssBlock("#v-calico .re-tail").includes("white-space: nowrap"), "quote tail stays non-shrinking and single-line");
    assert.equal(cssSrc.includes(".reply-inline.is-comment .ri-file-chip { height: 36px; max-width: 180px; border-radius: 6px; }"), false, "unreachable <=760px .reply-inline.is-comment dead CSS removed");
    assert.ok(cssSrc.includes(".reply-inline.is-comment .ri-file-chip:has(> .draft-img) > .ri-file-rm::after {"), "coarse pointer extends remove hit area inside compact thumbnail");
    const region = cssSrc.slice(cssSrc.indexOf("/* ── In-place comments on ordinary cards"), cssSrc.indexOf(".reply-receipt {", cssSrc.indexOf("/* ── In-place comments on ordinary cards")));
    for (const m of region.matchAll(/box-shadow:\s*([^;]+);/g)) assert.equal(m[1].trim(), "none", "comment UI stays zero-shadow");
    assert.ok(i18nSrc.includes('"calico.commentPlaceholder": "评论一句，支持贴图…"') && i18nSrc.includes('"calico.commentPlaceholder": "Add a comment, paste images…"'), "short ZH/EN placeholders");
    assert.ok(i18nSrc.includes('"calico.commentsShowEarlier": "Show {n} earlier comments"'), "EN fold label");
  }

  // ─── 1. Ordinary card: in-place input under the action bar, paste-image send, anchor never drags to bottom ───
  {
    const entries = baseFeed(12);
    const E = createEnv({ viewportHeight: 360, baseRowH: 110, sayEntryId: "e900" });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    E.advanceTime(2500);
    const msg4 = readAt(E, "e4");
    const maxTop = E.scroller.scrollHeight - E.scroller.clientHeight;
    const st0 = E.scroller.scrollTop;
    const y0 = msg4.getBoundingClientRect().top;
    assert.ok(st0 < maxTop - 100, "reading position is well above the bottom");

    const reBtn = msg4.querySelector('.msg-acts > .re-btn[data-re="e4"]');
    assert.ok(reBtn, "ordinary Calico card renders the comment button");
    assert.equal(reBtn.querySelector("svg path")?.getAttribute("d"), COMMENT_PATH, "comment button draws the 1px bubble");
    assert.equal(reBtn.getAttribute("title"), "评论", "comment button title");
    assert.equal(E.T.isBottomMost("e4"), false, "e4 is not the bottom-most row");

    // The fake geometry has no real position for #super-jump: pin it just above the composer like the real pill.
    E.superJump.getBoundingClientRect = () => ({ top: 320, bottom: 348, left: 250, right: 350, width: 100, height: 28 });
    E.clickOn(reBtn);
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "e4", "clicking the bubble opens the in-place comment input");
    const form = msg4.querySelector('form.reply-inline.is-comment[data-inline-box="e4"]');
    assert.ok(form, "form.reply-inline.is-comment mounts inside the original card");
    const kids = msg4.children;
    assert.ok(idxOf(kids, isActs) >= 0 && idxOf(kids, isActs) < idxOf(kids, isCmtForm), "action bar stays above the input row (button never moves)");
    assert.equal(kids[kids.length - 1], form, "input row is the last block of the card");
    const ta = form.querySelector('textarea[data-inline-input="e4"]');
    assert.equal(ta.getAttribute("placeholder"), "评论一句，支持贴图…", "short placeholder, no hint bar");
    const attachBtn = form.querySelector("[data-inline-attach]");
    assert.ok((attachBtn?.getAttribute("title") || "").includes("粘贴"), "plus attach button carries a light tooltip");
    assert.equal(attachBtn?.querySelector("svg path")?.getAttribute("d"), "M12 5v14M5 12h14", "inline comment attach button renders the unified minimal + glyph");
    assert.equal(form.querySelector("[data-inline-cancel]"), null, "no extra cancel chrome (Esc collapses)");
    const reOpen = msg4.querySelector('.msg-acts > .re-btn[data-re="e4"]');
    assert.equal(reOpen.getAttribute("aria-expanded"), "true", "active comment button exposes aria-expanded");
    assert.equal(reOpen.classList.contains("is-active"), true, "active comment button is highlighted");
    assert.equal(E.scroller.scrollTop, st0, "opening the input keeps scrollTop locked");
    assert.equal(msg4.getBoundingClientRect().top, y0, "original card stays pixel-pinned");

    // Paste/attach an image, then type and press send
    E.T.setInlineFiles("e4", [{ id: "fi-t1", name: "shot.png", size: 12, isImage: true, path: "/tmp/calico-up/shot.png", thumb: "", uploading: false, err: "", done: Promise.resolve() }]);
    E.T.syncInlineFiles("e4");
    const chip = form.querySelector(".ri-files .ri-file-chip");
    assert.ok(chip && chip.querySelector("[data-inline-file-rm]"), "thumbnail strip above the input with a per-item remove");
    ta.value = "看这张截图";
    E.fireDoc("input", { target: ta });
    assert.equal(form.querySelector("[data-inline-send]").disabled, false, "send enabled with text + image");
    E.fireDoc("submit", { target: form });
    await E.flushMicrotasks(30);
    E.flushRAF();
    await E.flushMicrotasks(10);
    E.flushRAF();
    const say = E.fetchLog.find((c) => c.url.includes("/api/super/say"));
    assert.ok(say && say.body, "comment posted through the existing /api/super/say");
    assert.equal(say.body.in_place, true, "comment is sent as in_place");
    assert.equal(say.body.re, "e4", "comment quotes its card via re.entry");
    assert.ok(String(say.body.text).includes("看这张截图") && String(say.body.text).includes("附件：\n/tmp/calico-up/shot.png"), "text + attachment path travel in the unchanged payload");
    assert.equal(E.T.getInline().openId, "", "input collapses after sending");
    assert.equal(msg4.querySelector("form.reply-inline.is-comment"), null, "input row removed after sending");
    const tl = msg4.querySelector('.inplace-receipts .inplace-threadlet[data-focus-msg="e900"]');
    assert.ok(tl, "sent comment lands as a 1px threadlet on the same card");
    assert.ok(tl.querySelector('.ip-media .thumb[data-img="/tmp/calico-up/shot.png"]'), "threadlet shows a compact thumbnail");
    const kids2 = msg4.children;
    assert.ok(idxOf(kids2, isActs) < idxOf(kids2, isRail), "1px rail unfolds below the action bar");
    assert.equal(E.superThread.querySelector('.msg.user[data-id="e900"]'), null, "comment is not dragged to the bottom as a bubble");
    assert.equal(msg4.getBoundingClientRect().top, y0, "card stays pinned after sending");
    assert.ok(E.scroller.scrollTop < E.scroller.scrollHeight - E.scroller.clientHeight - 100, "viewport is never yanked to the bottom");

    // Server echo keeps the threadlet in place
    E.T.applyLiveSuper(liveSup([...entries, mkEntry("e900", "user", say.body.text, { in_place: true, re: { entry: "e4", who: "Calico", text: "回答 4" } })], { last_read_entry_id: "e12" }));
    E.flushRAF();
    assert.ok(msg4.querySelector('.inplace-threadlet[data-focus-msg="e900"] .ip-media .thumb'), "server echo keeps compact thumbnail threadlet");
    assert.equal(E.superThread.querySelector('.msg.user[data-id="e900"]'), null, "server echo stays out of the bottom stream");

    // Esc collapses and keeps a draft dot
    const msg6 = E.superThread.querySelector('.msg.assistant[data-id="e6"]');
    E.clickOn(msg6.querySelector('.re-btn[data-re="e6"]'));
    E.flushRAF();
    const ta6 = msg6.querySelector('form.reply-inline.is-comment textarea[data-inline-input="e6"]');
    ta6.value = "先记个草稿";
    E.fireDoc("input", { target: ta6 });
    E.fireDoc("keydown", { target: ta6, key: "Escape", isComposing: false, keyCode: 27 });
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "Esc collapses the input");
    assert.equal(msg6.querySelector("form.reply-inline.is-comment"), null, "input removed on Esc");
    assert.equal(msg6.querySelector('.re-btn[data-re="e6"]').classList.contains("has-draft"), true, "comment button keeps a draft dot");
    E.clickOn(msg6.querySelector('.re-btn[data-re="e6"]'));
    E.flushRAF();
    assert.equal(msg6.querySelector('textarea[data-inline-input="e6"]').value || msg6.querySelector('textarea[data-inline-input="e6"]').textContent, "先记个草稿", "reopening restores the draft");
  }

  // ─── 2. Bottom-most latest card: no stacked double input, focus goes to the main composer quote ───
  {
    const entries = baseFeed(12);
    const E = createEnv({ viewportHeight: 360 });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    assert.equal(E.T.isBottomMost("e12"), true, "e12 is the bottom-most visible row");
    const msg12 = E.superThread.querySelector('.msg.assistant[data-id="e12"]');
    E.clickOn(msg12.querySelector('.re-btn[data-re="e12"]'));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "bottom-most card never opens an in-place input");
    assert.equal(msg12.querySelector("form.reply-inline"), null, "no inline form under the bottom-most card");
    assert.equal(E.T.getInline().replyEntry, "e12", "main composer gets the quote target (setReply)");
    assert.equal(E.T.getInline().replyMode, "quote", "composer keeps the existing quote mode");
    assert.equal(E.document.querySelector("#re-draft").hidden, false, "composer quote chip is shown");
  }

  // ─── 3. Multi-round follow-ups fold inside the same 1px rail ───
  {
    const entries = [
      ...baseFeed(12),
      mkEntry("e101", "user", "第一轮追问", { in_place: true, re: { entry: "e4", who: "Calico", text: "回答 4" } }),
      mkEntry("e102", "calico", "第一轮答复", { re: { entry: "e101", who: "你", text: "第一轮追问" } }),
      mkEntry("e103", "user", "第二轮追问", { in_place: true, re: { entry: "e4", who: "Calico", text: "回答 4" } }),
      mkEntry("e104", "calico", "第二轮答复", { re: { entry: "e103", who: "你", text: "第二轮追问" } }),
      mkEntry("e105", "user", "第三轮追问", { in_place: true, re: { entry: "e4", who: "Calico", text: "回答 4" } }),
      mkEntry("e106", "calico", "第三轮答复已落地", { re: { entry: "e105", who: "你", text: "第三轮追问" } }),
    ];
    const E = createEnv({ viewportHeight: 360 });
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    const msg4 = E.superThread.querySelector('.msg.assistant[data-id="e4"]');
    const wrap = msg4.querySelector(".inplace-receipts.has-older");
    assert.ok(wrap, ">= 2 rounds collapse into a folded rail");
    assert.equal(wrap.querySelectorAll(".inplace-receipts").length, 0, "no nested rails / floors");
    const more = wrap.querySelector(":scope > button.ip-more");
    assert.ok(more, "quiet expand row sits on top of the rail");
    assert.equal(more.querySelector(".ip-more-txt").textContent, "展开前 2 条评论", "ZH expand label");
    assert.equal(more.getAttribute("aria-expanded"), "false", "folded by default");
    const older = wrap.querySelector(":scope > .ip-older");
    assert.equal(older.hasAttribute("inert"), true, "folded rounds are inert");
    assert.equal(older.querySelectorAll(".inplace-threadlet").length, 2, "two earlier rounds folded");
    const visible = wrap.children.filter((c) => c.classList.contains("inplace-threadlet"));
    assert.equal(visible.length, 1, "only the latest round stays visible");
    assert.equal(visible[0].dataset.focusMsg, "e105", "latest visible round is e105");
    assert.ok(visible[0].querySelector('a.inplace-reply[data-goto="e106"] .ir-reply-sum'), "latest round shows Calico's one-line summary");
    E.clickOn(more);
    E.flushRAF();
    assert.equal(msg4.querySelector(".inplace-receipts") === wrap, true, "expanding toggles in place without re-rendering");
    assert.equal(wrap.classList.contains("is-expanded"), true, "rail expands in place");
    assert.equal(more.getAttribute("aria-expanded"), "true", "aria-expanded follows");
    assert.equal(older.hasAttribute("inert"), false, "expanded rounds become interactive");
    assert.equal(more.querySelector(".ip-more-txt").textContent, "收起前 2 条评论", "ZH collapse label");
    E.T.renderSuper({ force: true });
    E.flushRAF();
    assert.equal(E.superThread.querySelector('.msg.assistant[data-id="e4"] .inplace-receipts').classList.contains("is-expanded"), true, "expanded state survives re-render");
    E.ctx.CalicoI18n.setLang("en");
    E.T.renderSuper({ force: true });
    E.flushRAF();
    const moreEn = E.superThread.querySelector('.msg.assistant[data-id="e4"] button.ip-more');
    assert.equal(moreEn.querySelector(".ip-more-txt").textContent, "Hide 2 earlier comments", "EN collapse label");
    E.clickOn(moreEn);
    assert.equal(moreEn.querySelector(".ip-more-txt").textContent, "Show 2 earlier comments", "EN expand label");
    E.ctx.CalicoI18n.setLang("zh");
  }

  // ─── 4. Adjacent comment stays in its card's rail (Calico): the reply right below drops its duplicate summary ───
  {
    const adj = [
      mkEntry("e1", "user", "开个头"),
      mkEntry("e2", "calico", "原卡片"),
      mkEntry("e3", "user", "紧邻的原地评论", { in_place: true, re: { entry: "e2", who: "Calico", text: "原卡片" } }),
      mkEntry("e4", "calico", "紧邻评论的回复", { re: { entry: "e3", who: "你", text: "紧邻的原地评论" } }),
    ];
    const E = createEnv({ viewportHeight: 360 });
    E.T.applyLiveSuper(liveSup(adj));
    E.flushRAF();
    const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    assert.equal(E.superThread.querySelector('.msg.user[data-id="e3"]'), null, "adjacent in-place comment stays out of the bottom stream");
    assert.ok(msg2.querySelector('.inplace-threadlet[data-focus-msg="e3"] button.inplace-receipt'), "adjacent comment keeps its 1px threadlet receipt");
    assert.equal(msg2.querySelector("a.inplace-reply"), null, "no duplicate Calico summary line on the card");

    const far = [
      mkEntry("e1", "user", "开个头"),
      mkEntry("e2", "calico", "原卡片"),
      mkEntry("e3", "calico", "中间夹了一条"),
      mkEntry("e4", "user", "隔开的原地评论", { in_place: true, re: { entry: "e2", who: "Calico", text: "原卡片" } }),
    ];
    const F = createEnv({ viewportHeight: 360 });
    F.T.applyLiveSuper(liveSup(far));
    F.flushRAF();
    assert.equal(F.superThread.querySelector('.msg.user[data-id="e4"]'), null, "non-adjacent comment stays out of the bottom stream");
    assert.ok(F.superThread.querySelector('.msg.assistant[data-id="e2"] .inplace-threadlet[data-focus-msg="e4"]'), "non-adjacent comment keeps its 1px threadlet");

    // 4b) Chronological order when Round 1 was adjacent and Round 2/3 arrived later:
    //     Round 1 MUST fold into e2's .inplace-receipts ahead of Round 2/3 (never inverted as a bubble below Round 2/3!).
    const multiAfterAdj = [
      mkEntry("e1", "user", "开个头"),
      mkEntry("e2", "calico", "原卡片"),
      mkEntry("e3", "user", "第一轮紧邻评论", { in_place: true, re: { entry: "e2", who: "Calico", text: "原卡片" } }),
      mkEntry("e4", "calico", "中间其他回复"),
      mkEntry("e5", "user", "第二轮后续评论", { in_place: true, re: { entry: "e2", who: "Calico", text: "原卡片" } }),
      mkEntry("e6", "user", "第三轮最新评论", { in_place: true, re: { entry: "e2", who: "Calico", text: "原卡片" } }),
    ];
    const M = createEnv({ viewportHeight: 360 });
    M.T.applyLiveSuper(liveSup(multiAfterAdj));
    M.flushRAF();
    assert.equal(M.superThread.querySelector('.msg.user[data-id="e3"]'), null, "round-1 adjacent bubble folds into .inplace-receipts once later rounds exist (no chronological inversion)");
    const m2 = M.superThread.querySelector('.msg.assistant[data-id="e2"]');
    const olderNodes = [...m2.querySelectorAll(".ip-older .inplace-threadlet")].map((n) => n.dataset.focusMsg);
    const latestNode = m2.querySelector(".inplace-receipts > .inplace-threadlet")?.dataset?.focusMsg || "";
    assert.deepEqual(olderNodes, ["e3", "e5"], "older folded rounds stay in strict top-to-bottom chronological order (e3 -> e5)");
    assert.equal(latestNode, "e6", "latest round e6 sits at bottom of .inplace-receipts below older folded rounds");
  }

  // ─── 4c. Outside-click on open .reply-inline.is-comment closes empty or drafted box, preserves draft, and restores auto-scroll ───
  {
    const E = createEnv({ viewportHeight: 420 });
    const entries = baseFeed(10);
    E.T.applyLiveSuper(liveSup(entries));
    E.flushRAF();
    const msg6 = E.superThread.querySelector('.msg.assistant[data-id="e6"]');
    // Open empty inline comment box
    E.clickOn(msg6.querySelector('.re-btn[data-re="e6"]'));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "e6", "inline comment box opened on e6");
    // Click outside on another message body -> empty box collapses immediately
    E.fireDoc("click", { target: E.superThread.querySelector('.msg.assistant[data-id="e4"]') });
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "clicking outside empty inline comment collapses it immediately");
    assert.equal(msg6.querySelector("form.reply-inline.is-comment"), null, "collapsed empty inline comment removed from DOM");

    // Reopen, type a draft, click outside -> collapses, preserves draft & shows .has-draft dot
    E.clickOn(msg6.querySelector('.re-btn[data-re="e6"]'));
    E.flushRAF();
    const ta6 = msg6.querySelector('textarea[data-inline-input="e6"]');
    ta6.value = "点外侧不能丢的草稿";
    E.fireDoc("input", { target: ta6 });
    E.fireDoc("click", { target: E.superThread.querySelector('.msg.assistant[data-id="e4"]') });
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "clicking outside drafted inline comment collapses it");
    assert.ok(msg6.querySelector('.re-btn[data-re="e6"]').classList.contains("has-draft"), "collapsed drafted inline comment keeps .has-draft indicator");
    // Reopen -> exact draft restored!
    E.clickOn(msg6.querySelector('.re-btn[data-re="e6"]'));
    E.flushRAF();
    assert.equal(msg6.querySelector('textarea[data-inline-input="e6"]').value, "点外侧不能丢的草稿", "reopening restores preserved draft verbatim");
  }

  // ─── 5. Decision cards: zero regression ───
  {
    const t = (m) => new Date(Date.parse("2026-12-15T09:00:00.000Z") + m * 60000).toISOString();
    const entries = [
      { id: "e1", role: "user", text: "开始", at: t(1) },
      { id: "e2", role: "calico", text: "要现在发版吗？", options: ["现在发", "再等等"], at: t(2) },
      { id: "e3", role: "calico", text: "窄屏缩进选哪个？", options: ["13px", "11px"], pick: { state: "custom", text: "收紧到 11px", in_place: true, at: t(4) }, at: t(3) },
      { id: "e4", role: "user", text: "收紧到 11px", in_place: true, re: { entry: "e3", who: "Calico", text: "窄屏缩进选哪个？" }, at: t(4) },
      { id: "e5", role: "calico", text: "好的", at: t(5) },
      { id: "e6", role: "calico", text: "收尾", at: t(6) },
    ];
    const E = createEnv({ viewportHeight: 360 });
    E.T.applyLiveSuper(liveSup(entries, { pending: [{ id: "e2", options: ["现在发", "再等等"] }], hasPending: true }));
    E.flushRAF();
    const msg2 = E.superThread.querySelector('.msg.assistant[data-id="e2"]');
    assert.ok(msg2.querySelector(".decision-wrap [data-toggle-inline]"), "pending decision keeps its own custom-reply toggle");
    assert.equal(msg2.querySelector(".decision-wrap [data-inline-cancel]"), null, "pending decision inline box omits redundant cancel x button");
    E.clickOn(msg2.querySelector(".decision-wrap [data-toggle-inline]"));
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "e2", "clicking decision toggle opens frameless inline input");
    const decTa = msg2.querySelector('.decision-wrap textarea[data-inline-input="e2"]');
    decTa.value = "决策草稿";
    E.fireDoc("input", { target: decTa });
    E.fireDoc("click", { target: E.superThread.querySelector('.msg.assistant[data-id="e5"]') });
    E.flushRAF();
    assert.equal(E.T.getInline().openId, "", "clicking outside decision inline box collapses it cleanly");
    assert.ok(msg2.querySelector(".decision-wrap [data-toggle-inline] .draft-dot"), "outside-click collapse preserves saved draft dot on toggle pill");
    E.clickOn(msg2.querySelector('.re-btn[data-re="e2"]'));
    E.flushRAF();
    assert.equal(msg2.querySelector("form.reply-inline.is-comment"), null, "pending decision card does not open the comment primitive");
    assert.equal(E.T.getInline().replyEntry, "e2", "pending decision card keeps the existing quote flow");
    const msg3 = E.superThread.querySelector('.msg.assistant[data-id="e3"]');
    assert.ok(msg3.querySelector("details.reply-receipt"), "settled custom decision keeps its receipt");
    assert.equal(E.superThread.querySelector('.msg.user[data-id="e4"]'), null, "adjacent custom decision reply stays folded into the receipt (no bubble)");
    assert.equal(msg3.querySelectorAll(".inplace-receipts .inplace-threadlet").length, 0, "no duplicate threadlet for the custom decision reply");
    E.clickOn(msg3.querySelector('.re-btn[data-re="e3"]'));
    E.flushRAF();
    const f3 = msg3.querySelector('form.reply-inline.is-comment[data-inline-box="e3"]');
    assert.ok(f3, "settled decision card accepts an in-place comment");
    const k3 = msg3.children;
    assert.ok(idxOf(k3, isActs) >= 0 && idxOf(k3, isActs) < idxOf(k3, isRail) && idxOf(k3, isRail) < idxOf(k3, isCmtForm), "action bar -> unified 1px receipt rail -> comment input order");
  }

  console.log("ALL_FEED_INPLACE_COMMENT_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("feed in-place comment test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
