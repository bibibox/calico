package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThreadDrawerFocusPositioningRaces(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function createEnv(opts = {}) {
  const desktop = opts.desktop !== false;
  let fakeNow = Date.parse("2026-12-16T01:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const pendingTopicFetches = new Map();
  const resizeObservers = [];
  const pulseCounts = new Map();
  let rowStep = 160;
  const ROW_H = 120;
  const OLDER_H = 80;

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => {
        for (const c of cs) {
          if (!c) continue;
          set.add(c);
          sync();
          if (c === "is-focused" && el.classList.contains("td-node")) {
            const k = el.dataset?.tdId || el.dataset?.entryId || "";
            if (k) pulseCounts.set(k, (pulseCounts.get(k) || 0) + 1);
          }
        }
      },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c);
        else set.delete(c);
        sync();
        return on;
      },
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
        if (cur) cur._textOnly = (cur._textOnly || "") + decodeAttr(m[2]);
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
        if (k === "disabled") node.disabled = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim().replace(/^:scope\s*>\s*/, "");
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

  function tdListItemMetrics(listEl) {
    let y = 0;
    const offsets = new Map();
    for (const ch of listEl.children) {
      const h = ch.classList?.contains("td-older") ? OLDER_H : rowStep;
      offsets.set(ch, { top: y, height: ch.classList?.contains("td-older") ? OLDER_H : ROW_H });
      y += h;
    }
    return { total: y, offsets };
  }

  function makeEl(id = "", tagName = "DIV") {
    const styles = new Map();
    let hiddenVal = false;
    let scrollTopVal = 0;
    let clientHeightVal = id === "td-body" ? (opts.initialTdClientHeight ?? 600) : 700;
    let clientWidthVal = id === "td-body" ? 432 : 900;
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "", _attrs: new Map(),
      value: "", disabled: false, checked: false, open: false, inert: false,
      children: [],
      style: {
        width: "", height: "", transform: "", opacity: "", transition: "", willChange: "",
        overflowAnchor: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get hidden() { return hiddenVal; },
      set hidden(v) { hiddenVal = !!v; },
      get scrollTop() { return scrollTopVal; },
      set scrollTop(v) {
        const n = Number(v) || 0;
        const maxTop = el.id === "td-body" ? Math.max(0, el.scrollHeight - el.clientHeight) : Math.max(0, el.scrollHeight - el.clientHeight);
        scrollTopVal = Math.max(0, Math.min(maxTop, n));
      },
      get clientHeight() { return clientHeightVal; },
      set clientHeight(v) { clientHeightVal = Math.max(0, Number(v) || 0); },
      get clientWidth() { return clientWidthVal; },
      set clientWidth(v) { clientWidthVal = Math.max(0, Number(v) || 0); },
      get offsetWidth() { return clientWidthVal; },
      get offsetHeight() { return clientHeightVal; },
      get scrollHeight() {
        if (el.id === "td-body") {
          const list = el.children[0];
          const m = list ? tdListItemMetrics(list) : { total: 0 };
          return Math.max(el.clientHeight, m.total + 20);
        }
        return Math.max(el.clientHeight, (el.children.length || 1) * 140);
      },
      get childNodes() { return el.children; },
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get isConnected() {
        let cur = el;
        while (cur) { if (cur.id === "body" || cur.id === "html") return true; cur = cur.parentElement; }
        return false;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get content() {
        if (el.tagName === "TEMPLATE") {
          if (!el._content) el._content = makeEl("", "FRAGMENT");
          return el._content;
        }
        return undefined;
      },
      get innerHTML() {
        if (el.tagName === "TEMPLATE") return el.content.innerHTML;
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) {
        if (el.tagName === "TEMPLATE") { parseHtmlInto(el.content, v); return; }
        parseHtmlInto(el, v);
      },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get title() { return el._attrs.get("title") || ""; },
      set title(v) { el.setAttribute("title", v); },
      dataset: new Proxy({}, {
        get(_, prop) {
          const attr = "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          return el._attrs.get(attr);
        },
        set(_, prop, val) {
          const attr = "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          el._attrs.set(attr, String(val));
          return true;
        },
        deleteProperty(_, prop) {
          const attr = "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          el._attrs.delete(attr);
          return true;
        },
      }),
      setAttribute(k, v) {
        const key = String(k);
        const val = String(v ?? "");
        el._attrs.set(key, val);
        if (key === "id") el.id = val;
        if (key === "class") el.classList._setFromString(val);
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        return el._attrs.has(k) ? el._attrs.get(k) : null;
      },
      hasAttribute(k) { return el._attrs.has(k) || (k === "id" && !!el.id) || (k === "class" && !!el._className); },
      removeAttribute(k) { el._attrs.delete(k); if (k === "class") el.classList._setFromString(""); },
      appendChild(ch) {
        if (!ch) return ch;
        if (ch.tagName === "FRAGMENT") {
          for (const sub of [...ch.children]) el.appendChild(sub);
          ch.children = [];
          return ch;
        }
        if (ch.parentElement && ch.parentElement !== el) ch.parentElement.removeChild(ch);
        if (!el.children.includes(ch)) el.children.push(ch);
        ch.parentElement = el; ch.parentNode = el;
        return ch;
      },
      insertBefore(ch, ref) {
        if (!ch) return ch;
        if (!ref) return el.appendChild(ch);
        if (ch.tagName === "FRAGMENT") {
          for (const sub of [...ch.children]) el.insertBefore(sub, ref);
          ch.children = [];
          return ch;
        }
        if (ch.parentElement) ch.parentElement.removeChild(ch);
        const idx = el.children.indexOf(ref);
        if (idx >= 0) el.children.splice(idx, 0, ch);
        else el.children.push(ch);
        ch.parentElement = el; ch.parentNode = el;
        return ch;
      },
      replaceChild(fresh, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (fresh.parentElement) fresh.parentElement.removeChild(fresh);
        el.children[idx] = fresh;
        fresh.parentElement = el; fresh.parentNode = el;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      removeChild(ch) {
        const idx = el.children.indexOf(ch);
        if (idx >= 0) el.children.splice(idx, 1);
        ch.parentElement = null; ch.parentNode = null;
        return ch;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      contains(other) {
        let cur = other;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      querySelector(sel) { return walk(el, (n) => matchesSimple(n, sel)); },
      querySelectorAll(sel) { return collect(el, (n) => matchesSimple(n, sel)); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      getBoundingClientRect() {
        if (el.id === "td-body") {
          return { top: 0, left: 0, right: el.clientWidth, bottom: el.clientHeight, width: el.clientWidth, height: el.clientHeight };
        }
        if (el.parentElement?.id === "td-list") {
          const m = tdListItemMetrics(el.parentElement);
          const info = m.offsets.get(el) || { top: 0, height: ROW_H };
          const top = info.top - (tdBody.scrollTop || 0);
          return { top, left: 0, right: 400, bottom: top + info.height, width: 400, height: info.height };
        }
        return { top: 0, left: 0, right: 400, bottom: 80, width: 400, height: 80 };
      },
      _listeners: new Map(),
      addEventListener(type, fn) {
        if (!el._listeners.has(type)) el._listeners.set(type, []);
        el._listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const arr = el._listeners.get(type);
        if (!arr) return;
        const i = arr.indexOf(fn);
        if (i >= 0) arr.splice(i, 1);
      },
      dispatch(type, extra = {}) {
        const ev = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...extra };
        for (const fn of [...(el._listeners.get(type) || [])]) fn(ev);
        return ev;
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
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const appEl = getEl("#app");
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const tdDrawer = getEl("#thread-drawer");
  tdDrawer.hidden = true;
  const tdHead = makeEl("", "DIV");
  tdHead.className = "td-head";
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdHead);
  tdDrawer.appendChild(tdBody);
  body.appendChild(appEl);
  appEl.appendChild(vCalico);
  appEl.appendChild(tdDrawer);
  for (const s of [
    "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump",
    "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#td-send", "#td-workers",
    "#td-target", "#td-target-text", "#td-target-reset", "#td-close", "#thread-scrim", "#td-handle", "#td-widen",
    "#np-threads-cnt", "#calico-threads-list",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;
  getEl("#thread-scrim").hidden = true;
  appEl.hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", documentElement: htmlEl, body,
    title: "Calico", activeElement: null,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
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

  class FakeResizeObserver {
    constructor(cb) { this.cb = cb; this.targets = new Set(); resizeObservers.push(this); }
    observe(target) { this.targets.add(target); }
    unobserve(target) { this.targets.delete(target); }
    disconnect() { this.targets.clear(); }
  }

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: desktop ? 1440 : 390,
    innerHeight: desktop ? 900 : 844,
    devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: desktop ? "Mozilla/5.0" : "Mozilla/5.0 (iPhone)", language: "zh-CN", languages: ["zh-CN"] },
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
    ResizeObserver: FakeResizeObserver,
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: (q) => {
      if (q === "(prefers-reduced-motion: reduce)") return { matches: !!opts.reducedMotion, addEventListener() {} };
      if (q === "(min-width: 1281px) and (hover: hover) and (pointer: fine)") return { matches: desktop, addEventListener() {} };
      if (q === "(hover: none)") return { matches: !desktop, addEventListener() {} };
      if (q === "(max-width: 760px)") return { matches: !desktop, addEventListener() {} };
      return { matches: false, addEventListener() {} };
    },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url) => {
      const mkResp = (obj, status = 200) => {
        const raw = JSON.stringify(obj);
        return {
          ok: status >= 200 && status < 300,
          status,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj,
          text: async () => raw,
        };
      };
      if (String(url).startsWith("/api/super/topics/view")) {
        const u = new URL(url, "http://localhost");
        const entry = u.searchParams.get("entry") || "";
        const d = deferred();
        pendingTopicFetches.set(entry, d);
        const payload = await d.promise;
        return mkResp(payload || {});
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
    "    getActiveThread: () => activeThreadRoot,",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "    closeThreadDrawer: (o) => closeThreadDrawer(o),",
    "    focusNodeInDrawer: (id, o) => focusNodeInDrawer(id, o),",
    "  };",
    "})();",
  ].join("\n");
  assert.equal(appSrc.includes(marker), true, "failed to locate final boot() marker");
  vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "app.js" });
  ctx.__T.setView("calico");

  function flushRAF(stepMs = 16) {
    for (let guard = 0; guard < 40 && rafQueue.length; guard++) {
      fakeNow += stepMs;
      const q = rafQueue;
      rafQueue = [];
      for (const item of q) item.fn(fakeNow);
    }
  }
  function advanceTimers(ms) {
    const target = fakeNow + ms;
    for (let guard = 0; guard < 160; guard++) {
      let nextId = null, nextAt = Infinity;
      for (const [id, rec] of timers.entries()) {
        if (rec.at <= target && rec.at < nextAt) { nextAt = rec.at; nextId = id; }
      }
      if (nextId === null) break;
      const rec = timers.get(nextId);
      fakeNow = rec.at;
      if (rec.interval) rec.at += rec.interval;
      else timers.delete(nextId);
      rec.fn();
    }
    fakeNow = target;
  }
  async function flushMicrotasks(rounds = 10) {
    for (let i = 0; i < rounds; i++) await Promise.resolve();
  }
  function clickOnElement(target) {
    const ev = {
      type: "click", target, button: 0, detail: 1,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {},
    };
    for (const fn of docListeners.get("click") || []) fn(ev);
    return ev;
  }
  function triggerResizeObserver(el) {
    for (const ro of resizeObservers) {
      if (ro.targets.has(el)) ro.cb([{ target: el }]);
    }
  }
  function expectedCenteredTop(msgId) {
    const node = tdList.querySelector('.td-node[data-td-id="' + msgId + '"]')
      || tdList.querySelector('.td-node[data-entry-id="' + msgId + '"]');
    assert.ok(node, "expected node in #td-list: " + msgId);
    const m = tdListItemMetrics(tdList);
    const info = m.offsets.get(node);
    const maxTop = Math.max(0, tdBody.scrollHeight - tdBody.clientHeight);
    return Math.max(0, Math.min(maxTop, info.top - Math.max(16, (tdBody.clientHeight - info.height) / 2)));
  }
  return {
    T: ctx.__T, getEl, tdDrawer, tdBody, tdList,
    pendingTopicFetches, pulseCounts,
    setRowStep: (px) => { rowStep = px; },
    flushRAF, advanceTimers, flushMicrotasks, clickOnElement, triggerResizeObserver, expectedCenteredTop,
  };
}

function mkChain(prefix, topic, count, startMin = 0) {
  const entries = [];
  for (let i = 1; i <= count; i++) {
    const id = prefix + i;
    const prev = i > 1 ? entries[i - 2] : null;
    const role = i % 2 === 1 ? "user" : "calico";
    entries.push({
      id,
      role,
      topic,
      text: topic + " #" + i + " 内容",
      ...(prev ? { re: { entry: prev.id, who: prev.role === "user" ? "你" : "Calico", text: prev.text } } : {}),
      at: new Date(Date.parse("2026-12-16T00:00:00.000Z") + (startMin + i) * 60000).toISOString(),
    });
  }
  return entries;
}

function mkTopic(topic, entries, extra = {}) {
  const ids = entries.map((e) => e.id);
  const parents = {};
  for (let i = 1; i < entries.length; i++) {
    if (entries[i].re?.entry) parents[entries[i].id] = entries[i].re.entry;
  }
  const latest = entries[entries.length - 1];
  return {
    root_id: ids[0],
    latest_id: latest.id,
    latest_role: latest.role,
    latest_at: latest.at,
    title: topic,
    full_title: topic,
    topic,
    total_count: ids.length,
    reply_count: Math.max(0, ids.length - 1),
    entry_ids: ids,
    parent_ids: parents,
    ...extra,
  };
}

(async () => {
  // ── Case 1: Async ensureThreadRootLoaded on short local fragment must keep target centered (NEVER slam to bottom) and pulse once ──
  for (const mode of [{ name: "desktop", desktop: true }, { name: "mobile", desktop: false }]) {
    const E = createEnv({ desktop: mode.desktop, reducedMotion: false });
    const full = mkChain("e", "跨窗口历史话题", 16);
    // Only last 3 messages (e14..e16) are in the main chat window; e1..e13 are earlier history.
    // Because 3 messages fit within clientHeight=600, nearBottom is true before async load!
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: full.slice(13),
      topics: [mkTopic("跨窗口历史话题", full, { missing_root: { id: "e1", who: "你", text: full[0].text } })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const focusBtn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="e1"][data-focus-msg="e14"]');
    assert.ok(focusBtn, mode.name + ": .focus-btn for e14 rendered");
    E.clickOnElement(focusBtn);
    assert.equal(E.pendingTopicFetches.has("e14"), true, mode.name + ": ensureThreadRootLoaded started for e14");

    // Settle initial open animation/rAF -> e14 gets its single initial highlight
    E.flushRAF(40);
    E.advanceTimers(320);
    E.flushRAF(40);
    assert.equal(E.pulseCounts.get("e14"), 1, mode.name + ": e14 pulsed once on initial open (not cancelled by loading sync)");

    // Now async /api/super/topics/view resolves with all 16 messages (e1..e13 prepended above e14)
    E.pendingTopicFetches.get("e14").resolve({ topic: mkTopic("跨窗口历史话题", full), entries: full });
    await E.flushMicrotasks();
    E.flushRAF(40);

    const maxTop = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    const wantTop = E.expectedCenteredTop("e14");
    assert.equal(E.tdList.querySelectorAll(".td-node").length, 16, mode.name + ": all 16 messages mounted");
    assert.ok(wantTop < maxTop - 100, mode.name + ": test setup guarantees e14 centered top is well above bottom");
    assert.equal(E.tdBody.scrollTop, wantTop, mode.name + ": after async root load, scrollTop lands centered on e14 instead of slamming to bottom");
    assert.equal(E.pulseCounts.get("e14"), 1, mode.name + ": async root load re-centers silently without double-pulsing");
  }

  // ── Case 2: workerLinksTrimmed + ResizeObserver height shrink must NOT slam to bottom via stale tdWasAtBottom ──
  {
    const E = createEnv({ desktop: true, reducedMotion: false });
    const prevChain = mkChain("p", "上个底部话题", 8, 0);
    const trimmedChain = mkChain("w", "已结束含worker话题", 12, 20);
    const workers = [{ name: "wk-1", label: "排查任务", status: "done", ended: true }];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [...prevChain, ...trimmedChain],
      topics: [
        mkTopic("上个底部话题", prevChain),
        mkTopic("已结束含worker话题", trimmedChain, { worker_links_trimmed: true, workers: ["wk-1"] }),
      ],
      workers, pending: [], pinned: [],
    });
    E.flushRAF();

    // Open previous topic at bottom (leaves tdWasAtBottom = true), then close
    E.T.openThreadDrawer("p1", "", "p1");
    E.flushRAF(40);
    E.advanceTimers(350);
    E.triggerResizeObserver(E.tdBody);
    E.T.closeThreadDrawer({ dismissAll: true });
    E.flushRAF(40);
    E.advanceTimers(350);

    // Click .focus-btn on w4 (near top/middle) in workerLinksTrimmed topic
    const w4Btn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="w1"][data-focus-msg="w4"]');
    assert.ok(w4Btn, "focus-btn for w4 exists");
    E.clickOnElement(w4Btn);
    E.flushRAF(40);
    E.advanceTimers(600);
    E.flushRAF(40);
    assert.equal(E.pendingTopicFetches.has("w4"), true, "silent workerLinksTrimmed fetch started");

    // Resolve worker_links -> #td-workers unhides, shrinking tdBody.clientHeight from 600 to 564
    E.pendingTopicFetches.get("w4").resolve({
      topic: mkTopic("已结束含worker话题", trimmedChain, {
        worker_links_trimmed: false,
        workers: ["wk-1"],
        worker_links: { "wk-1": { owns: true } },
      }),
      entries: trimmedChain,
    });
    await E.flushMicrotasks();
    E.flushRAF(40);
    E.tdBody.clientHeight = 564;
    E.triggerResizeObserver(E.tdBody);
    E.flushRAF(40);

    const maxTop = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    const wantW4 = E.expectedCenteredTop("w4");
    assert.ok(wantW4 < maxTop - 200, "w4 is well above bottom");
    assert.equal(E.tdBody.scrollTop, wantW4, "ResizeObserver after workerLinksTrimmed keeps scrollTop centered on w4 (never slams to bottom)");
    assert.equal(E.pulseCounts.get("w4"), 1, "w4 pulsed once without re-flashing on resize");
  }

  // ── Case 3a: coldSlice mountNextChunk prepending earlier messages keeps target centered on both desktop & mobile ──
  for (const mode of [{ name: "desktop", desktop: true }, { name: "mobile", desktop: false }]) {
    const E = createEnv({ desktop: mode.desktop, reducedMotion: false });
    const longChain = mkChain("c", "长话题分片挂载", 18);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: longChain,
      topics: [mkTopic("长话题分片挂载", longChain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const c5Btn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="c1"][data-focus-msg="c5"]');
    assert.ok(c5Btn, mode.name + ": focus-btn for c5 exists");
    E.clickOnElement(c5Btn);
    assert.ok(E.tdList.querySelectorAll(".td-node").length < 18, mode.name + ": coldSlice initially mounts subset");

    // Advance glide + all mountNextChunk timers until every chunk has mounted
    for (let i = 0; i < 12; i++) {
      E.flushRAF(40);
      E.advanceTimers(120);
    }
    E.flushRAF(40);

    assert.equal(E.tdList.querySelectorAll(".td-node").length, 18, mode.name + ": all 18 nodes mounted after mountNextChunk");
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("c5"), mode.name + ": after coldSlice prepend chunks, scrollTop stays centered on c5");
    assert.equal(E.pulseCounts.get("c5"), 1, mode.name + ": coldSlice chunk expansion does not double-pulse c5");
  }

  // ── Case 3b: Async root load finishing during coldSlice cancels stale mountNextChunk (never truncates list) ──
  {
    const E = createEnv({ desktop: true, reducedMotion: false });
    const full20 = mkChain("m", "分片叠加异步补拉", 20);
    // 10 local entries (m11..m20 -> triggers coldSlice) + 10 missing earlier entries (m1..m10)
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: full20.slice(10),
      topics: [mkTopic("分片叠加异步补拉", full20, { missing_root: { id: "m1", who: "你", text: full20[0].text } })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const m14Btn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="m1"][data-focus-msg="m14"]');
    assert.ok(m14Btn, "focus-btn for m14 exists");
    E.clickOnElement(m14Btn);
    assert.equal(E.pendingTopicFetches.has("m14"), true, "async root fetch started");

    // Resolve root fetch while coldSlice backfill is still pending
    E.pendingTopicFetches.get("m14").resolve({ topic: mkTopic("分片叠加异步补拉", full20), entries: full20 });
    await E.flushMicrotasks();
    for (let i = 0; i < 10; i++) {
      E.flushRAF(40);
      E.advanceTimers(120);
    }
    E.flushRAF(40);

    assert.equal(E.tdList.querySelectorAll(".td-node").length, 20, "all 20 nodes remain mounted (stale mountNextChunk must not truncate)");
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("m14"), "scrollTop centered on m14 across all 20 nodes");
  }

  // ── Case 4: Frame-0 clientHeight === 0 must NOT lock focusAlreadyAligned; rAF / ResizeObserver completes alignment ──
  {
    const E = createEnv({ desktop: false, reducedMotion: false, initialTdClientHeight: 0 });
    const chain = mkChain("f", "零高度首帧延迟布局", 12);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain,
      topics: [mkTopic("零高度首帧延迟布局", chain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const f8Btn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="f1"][data-focus-msg="f8"]');
    assert.ok(f8Btn, "focus-btn for f8 exists");
    // Frame 0: clientHeight === 0 -> cannot align yet
    E.clickOnElement(f8Btn);
    assert.equal(E.tdBody.scrollTop, 0, "frame 0 with clientHeight=0 stays at 0");
    assert.equal(E.pulseCounts.get("f8") || 0, 0, "frame 0 with clientHeight=0 does not prematurely pulse");

    // Layout completes before rAF runs
    E.tdBody.clientHeight = 600;
    E.flushRAF(40);
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("f8"), "rAF aligns f8 once clientHeight becomes > 0");
    assert.equal(E.pulseCounts.get("f8"), 1, "rAF pulses f8 once after real alignment");

    // Now finish coldSlice chunks -> remains centered on f8
    for (let i = 0; i < 8; i++) {
      E.flushRAF(40);
      E.advanceTimers(120);
    }
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("f8"), "remains centered on f8 after chunk backfill");
  }

  // Subcase 4b: Still clientHeight === 0 during rAF, becomes 600 only on ResizeObserver
  {
    const E = createEnv({ desktop: false, reducedMotion: true, initialTdClientHeight: 0 });
    const chain = mkChain("g", "ResizeObserver延迟补齐", 10);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain,
      topics: [mkTopic("ResizeObserver延迟补齐", chain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("g1", "g7", "g7");
    E.flushRAF(40);
    assert.equal(E.tdBody.scrollTop, 0, "still unaligned while clientHeight=0");
    assert.equal(E.pulseCounts.get("g7") || 0, 0, "not pulsed while clientHeight=0");

    E.tdBody.clientHeight = 600;
    E.triggerResizeObserver(E.tdBody);
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("g7"), "ResizeObserver completes initial alignment once height > 0");
    assert.equal(E.pulseCounts.get("g7"), 1, "ResizeObserver pulses g7 once");
  }

  // Subcase 4c: content-visibility:auto height expansion between frame 0 and frame 1 triggers post-open re-centering
  {
    const E = createEnv({ desktop: false, reducedMotion: true });
    E.setRowStep(96); // simulated contain-intrinsic-size placeholder height before paint
    const chain = mkChain("v", "内容可见性高度展开校准", 12);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain,
      topics: [mkTopic("内容可见性高度展开校准", chain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("v1", "v8", "v8");
    const frame0Top = E.tdBody.scrollTop;
    assert.ok(frame0Top > 0, "frame 0 aligned with initial placeholder heights");

    // Before rAF fires, browser un-skips nodes and resolves real heights (220px per node)
    E.setRowStep(220);
    E.flushRAF(40);
    assert.ok(E.tdBody.scrollTop > frame0Top + 200, "rAF re-centered after scrollHeight expanded");
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("v8"), "rAF lands dead center on v8 with expanded real heights");
    assert.equal(E.pulseCounts.get("v8"), 1, "v8 pulsed once");
  }

  // ── Case 5: User manual scroll/wheel/touch clears openFocus and is NEVER fought by async load or chunk backfill ──
  for (const interactKind of ["wheel", "touchstart", "scroll"]) {
    const E = createEnv({ desktop: true, reducedMotion: true });
    const full = mkChain("u", "用户手动滚动让权_" + interactKind, 16);
    // 6 local entries (u11..u16) + 10 earlier missing entries (u1..u10)
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: full.slice(10),
      topics: [mkTopic("用户手动滚动让权_" + interactKind, full, { missing_root: { id: "u1", who: "你", text: full[0].text } })],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("u1", "u14", "u14");
    E.flushRAF(40);
    assert.equal(E.pendingTopicFetches.has("u14"), true, interactKind + ": root fetch in flight");

    // User manually scrolls up to top (u11) and interacts
    E.tdBody.scrollTop = 0;
    if (interactKind === "scroll") {
      E.advanceTimers(200); // past programmatic scroll window
      E.tdBody.dispatch("scroll");
    } else {
      E.tdBody.dispatch(interactKind);
    }

    // Record u11's viewport top before async history prepends u1..u10
    const u11Before = E.tdList.querySelector('.td-node[data-td-id="u11"]');
    const u11TopBefore = u11Before.getBoundingClientRect().top;

    // Resolve async history (prepends u1..u10)
    E.pendingTopicFetches.get("u14").resolve({ topic: mkTopic("用户手动滚动让权_" + interactKind, full), entries: full });
    await E.flushMicrotasks();
    E.flushRAF(40);

    const u11After = E.tdList.querySelector('.td-node[data-td-id="u11"]');
    const u11TopAfter = u11After.getBoundingClientRect().top;
    const centeredU14 = E.expectedCenteredTop("u14");
    const maxTop = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    assert.ok(Math.abs(u11TopAfter - u11TopBefore) <= 1, interactKind + ": user manual scroll position preserved via prepAnchor");
    assert.notEqual(E.tdBody.scrollTop, centeredU14, interactKind + ": must NOT yank user back to u14 after manual scroll");
    assert.notEqual(E.tdBody.scrollTop, maxTop, interactKind + ": must NOT slam user to bottom");
  }

  // ── Case 6: Node lookup fallback data-entry-id, boolean return, and .mine/.say/pinned/external-quote .focus-btn entries ──
  {
    const E = createEnv({ desktop: true, reducedMotion: true });
    const chain = mkChain("q", "多入口焦点核查", 10);
    // Turn q5 into an external-quote user entry and pin q4
    chain[4] = {
      ...chain[4],
      text: "",
      re: { who: "同事", text: "这是一段外部引用正文", external: true },
    };
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain,
      topics: [mkTopic("多入口焦点核查", chain)],
      workers: [], pending: [], pinned: [{ id: "q4" }],
    });
    E.flushRAF();

    // Check .mine, .say (pinned), external-quote .mine all expose accurate .focus-btn
    for (const targetId of ["q3", "q4", "q5", "q8"]) {
      const btn = E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="q1"][data-focus-msg="' + targetId + '"]');
      assert.ok(btn, "focus-btn exists for " + targetId);
      E.clickOnElement(btn);
      E.flushRAF(40);
      assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop(targetId), "clicking .focus-btn on " + targetId + " centers exact node");
    }

    // Direct focusNodeInDrawer boolean contract & data-entry-id fallback
    assert.equal(E.T.focusNodeInDrawer("non-existent-id", { instant: true }), false, "missing node returns false");
    const nodeQ6 = E.tdList.querySelector('.td-node[data-td-id="q6"]');
    assert.ok(nodeQ6, "node q6 present");
    // Simulate a node whose data-td-id differs (e.g., local key) while data-entry-id holds real id "q6"
    nodeQ6.setAttribute("data-td-id", "local-q6");
    assert.equal(E.T.focusNodeInDrawer("q6", { instant: true }), true, "fallback data-entry-id match returns true");
    assert.equal(E.tdBody.scrollTop, E.expectedCenteredTop("q6"), "fallback data-entry-id centers node q6");

    E.tdBody.clientHeight = 0;
    assert.equal(E.T.focusNodeInDrawer("q6", { instant: true }), false, "zero clientHeight returns false");
  }

  // ── Case 7: No focusMsgId defaults to bottom + auto-follows new SSE messages (no regression) ──
  {
    const E = createEnv({ desktop: true, reducedMotion: true });
    const chain = mkChain("d", "默认滚底不回归", 10);
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain,
      topics: [mkTopic("默认滚底不回归", chain)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Open WITHOUT focusMsgId -> must land at bottom
    E.T.openThreadDrawer("d1", "", "d1");
    E.flushRAF(40);
    const bottom10 = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    assert.equal(E.tdBody.scrollTop, bottom10, "opening without focusMsgId lands at bottom");

    // Append new SSE message d11 -> must auto-follow bottom
    const chain11 = [...chain, {
      id: "d11", role: "user", topic: "默认滚底不回归", text: "新消息 d11",
      re: { entry: "d10", who: "Calico", text: chain[9].text },
      at: "2026-12-16T00:30:00.000Z",
    }];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain11,
      topics: [mkTopic("默认滚底不回归", chain11)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF(40);
    const bottom11 = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    assert.ok(bottom11 > bottom10, "scrollHeight grew after d11");
    assert.equal(E.tdBody.scrollTop, bottom11, "new SSE message auto-follows bottom when at bottom");

    // Open WITH focusMsgId=d2, then user scrolls to bottom -> new SSE message d12 auto-follows bottom
    E.T.closeThreadDrawer({ immediate: true });
    E.T.openThreadDrawer("d1", "d2", "d2");
    E.flushRAF(40);
    assert.ok(E.tdBody.scrollTop < bottom11 - 200, "opened focused on d2 near top");
    E.tdBody.dispatch("wheel");
    E.tdBody.scrollTop = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    E.tdBody.dispatch("scroll");

    const chain12 = [...chain11, {
      id: "d12", role: "calico", topic: "默认滚底不回归", text: "新消息 d12",
      re: { entry: "d11", who: "你", text: "新消息 d11" },
      at: "2026-12-16T00:31:00.000Z",
    }];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: chain12,
      topics: [mkTopic("默认滚底不回归", chain12)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF(40);
    const bottom12 = E.tdBody.scrollHeight - E.tdBody.clientHeight;
    assert.equal(E.tdBody.scrollTop, bottom12, "after user scrolls down to bottom, new SSE message auto-follows bottom");
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeScript(t, script, appJSPath)
}
