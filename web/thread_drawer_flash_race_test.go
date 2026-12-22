package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThreadDrawerNoStaleTopicFlashAndAsyncRace(t *testing.T) {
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
  let fakeNow = Date.parse("2026-12-14T11:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const fetchCalls = [];
  const pendingTopicFetches = new Map();
  const topicHandlers = opts.topicHandlers || new Map();
  const revealSnapshots = [];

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
          const had = set.has(c);
          set.add(c);
          sync();
          if (!had && el._onClassAdd) el._onClassAdd(c);
        }
      },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        const had = set.has(c);
        if (on) set.add(c);
        else set.delete(c);
        sync();
        if (on && !had && el._onClassAdd) el._onClassAdd(c);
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
      for (const a of attrs) {
        const eq = a.indexOf("=");
        if (eq >= 0) {
          const ak = a.slice(0, eq).trim();
          const av = a.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(ak) !== av) ok = false;
        } else if (!node.hasAttribute(a.trim())) {
          ok = false;
        }
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, fn) {
    for (const ch of root.children || []) {
      if (fn(ch)) return ch;
      const sub = walk(ch, fn);
      if (sub) return sub;
    }
    return null;
  }
  function collect(root, fn, out = []) {
    for (const ch of root.children || []) {
      if (fn(ch)) out.push(ch);
      collect(ch, fn, out);
    }
    return out;
  }
  function escapeAttr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
  }
  function serializeNode(n) {
    if (!n) return "";
    if (n.tagName === "FRAGMENT") return (n.children || []).map(serializeNode).join("");
    const tag = (n.tagName || "div").toLowerCase();
    const attrs = [];
    if (n.id) attrs.push('id="' + escapeAttr(n.id) + '"');
    if (n._className) attrs.push('class="' + escapeAttr(n._className) + '"');
    for (const [k, v] of n._attrs.entries()) {
      if (k === "id" || k === "class") continue;
      attrs.push(k + '="' + escapeAttr(v) + '"');
    }
    const inner = (n.children && n.children.length)
      ? n.children.map(serializeNode).join("")
      : (n._textOnly || "");
    return "<" + tag + (attrs.length ? " " + attrs.join(" ") : "") + ">" + inner + "</" + tag + ">";
  }
  function makeEl(id = "", tag = "DIV") {
    const styleMap = new Map();
    const styleObj = {
      setProperty(k, v) { styleMap.set(k, String(v)); },
      removeProperty(k) { styleMap.delete(k); },
      getPropertyValue(k) { return styleMap.get(k) || ""; },
    };
    let _hidden = false;
    const el = {
      nodeType: 1,
      id,
      tagName: tag,
      _attrs: new Map(),
      _className: "",
      _textOnly: "",
      children: [],
      style: styleObj,
      value: "",
      disabled: false,
      inert: false,
      scrollTop: 0,
      clientHeight: 420,
      clientWidth: 432,
      offsetWidth: 432,
      offsetHeight: 80,
      get hidden() { return _hidden; },
      set hidden(v) {
        const next = !!v;
        const prev = _hidden;
        _hidden = next;
        if (prev && !next && el._onUnhide) el._onUnhide();
      },
      get scrollHeight() {
        if (el.id === "td-body") {
          const list = el.children[0];
          return Math.max(420, ((list && list.children ? list.children.length : 0) * 160));
        }
        return Math.max(420, el.children.length * 120);
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get nextSibling() { return el.nextElementSibling; },
      get isConnected() {
        let cur = el;
        while (cur) { if (cur === body || cur === htmlEl) return true; cur = cur.parentElement; }
        return false;
      },
      get innerHTML() {
        if (el.tagName === "TEMPLATE") return el._tplHtml || "";
        return (el.children || []).map(serializeNode).join("") || el._textOnly || "";
      },
      set innerHTML(v) {
        if (el.tagName === "TEMPLATE") {
          el._tplHtml = String(v || "");
          el.content = makeEl("", "FRAGMENT");
          parseHtmlInto(el.content, el._tplHtml);
          return;
        }
        parseHtmlInto(el, v);
      },
      get outerHTML() { return serializeNode(el); },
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
          return { top: 0, left: 0, right: 432, bottom: el.clientHeight, width: 432, height: el.clientHeight };
        }
        if (el.classList?.contains("td-node") && el.parentElement?.id === "td-list") {
          const idx = el.parentElement.children.indexOf(el);
          const scrollTop = tdBody.scrollTop || 0;
          const top = idx * 160 - scrollTop;
          return { top, left: 0, right: 400, bottom: top + 120, width: 400, height: 120 };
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

  const snapDrawerState = (event) => {
    const nodeIds = tdList.children.map((n) => n.dataset?.tdId || "");
    revealSnapshots.push({
      event,
      title: getEl("#td-title").textContent,
      meta: getEl("#td-meta").textContent,
      tdRoot: tdList._tdRoot || "",
      nodeIds,
      scrollTop: tdBody.scrollTop,
    });
  };
  tdDrawer._onUnhide = () => snapDrawerState("unhide");
  appEl._onClassAdd = (cls) => {
    if (cls === "has-thread") snapDrawerState("has-thread");
  };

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
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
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
      fetchCalls.push(String(url));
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
        if (topicHandlers.has(entry)) {
          const val = topicHandlers.get(entry);
          if (typeof val === "function") return mkResp(await val(entry));
          return mkResp(val);
        }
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
    "    getActiveTopicDetailRoot: () => activeThreadTopic()?.root_id || '',",
    "    getTdLoadingRoot: () => tdLoadingRoot,",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "    closeThreadDrawer: (o) => closeThreadDrawer(o),",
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
    for (let guard = 0; guard < 120; guard++) {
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
  return {
    T: ctx.__T, getEl, tdDrawer, tdBody, tdList, appEl,
    fetchCalls, pendingTopicFetches, revealSnapshots,
    flushRAF, advanceTimers, flushMicrotasks, clickOnElement,
  };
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
  const t = (m) => "2026-12-14T10:" + String(m).padStart(2, "0") + ":00.000Z";
  const topicAEntries = [
    { id: "e1", role: "user", topic: "话题A-构建发布", text: "A0 启动构建发布", at: t(1) },
    { id: "e2", role: "calico", topic: "话题A-构建发布", text: "A1 已检查分支", re: { entry: "e1", who: "你", text: "A0 启动构建发布" }, at: t(2) },
    { id: "e3", role: "user", topic: "话题A-构建发布", text: "A2 继续跑单测", re: { entry: "e2", who: "Calico", text: "A1 已检查分支" }, at: t(3) },
    { id: "e4", role: "calico", topic: "话题A-构建发布", text: "A3 单测全部通过", re: { entry: "e3", who: "你", text: "A2 继续跑单测" }, at: t(4) },
    { id: "e5", role: "user", topic: "话题A-构建发布", text: "A4 准备打包", re: { entry: "e4", who: "Calico", text: "A3 单测全部通过" }, at: t(5) },
  ];
  const topicBEntries = [
    { id: "e10", role: "user", topic: "话题B-内存排查", text: "B0 排查内存抖动", at: t(10) },
    { id: "e11", role: "calico", topic: "话题B-内存排查", text: "B1 已抓取堆快照", re: { entry: "e10", who: "你", text: "B0 排查内存抖动" }, at: t(11) },
    { id: "e12", role: "user", topic: "话题B-内存排查", text: "B2 看第 2 帧分配", re: { entry: "e11", who: "Calico", text: "B1 已抓取堆快照" }, at: t(12) },
    { id: "e13", role: "calico", topic: "话题B-内存排查", text: "B3 定位到缓存泄漏", re: { entry: "e12", who: "你", text: "B2 看第 2 帧分配" }, at: t(13) },
    { id: "e14", role: "user", topic: "话题B-内存排查", text: "B4 确认修复方案", re: { entry: "e13", who: "Calico", text: "B3 定位到缓存泄漏" }, at: t(14) },
  ];

  // ── Case 1: Desktop & Mobile: Open Topic A -> Close -> Click message capsule for Topic B (zero stale Topic A on frame 0) ──
  for (const mode of [{ name: "desktop", desktop: true }, { name: "mobile", desktop: false }]) {
    const E = createEnv({ desktop: mode.desktop, reducedMotion: false });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [...topicAEntries, ...topicBEntries],
      topics: [mkTopic("话题A-构建发布", topicAEntries), mkTopic("话题B-内存排查", topicBEntries)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const capA = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e1"][data-focus-msg="e5"]');
    const capB = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e10"][data-focus-msg="e14"]');
    assert.equal(Boolean(capA), true, mode.name + ": message capsule for Topic A exists");
    assert.equal(Boolean(capB), true, mode.name + ": message capsule for Topic B exists");

    // Open Topic A and settle animation
    E.clickOnElement(capA);
    E.flushRAF(40);
    E.advanceTimers(400);
    assert.equal(E.T.getActiveThread(), "e1", mode.name + ": Topic A opened");
    assert.equal(E.getEl("#td-title").textContent, "话题A-构建发布", mode.name + ": title shows Topic A");
    E.tdBody.scrollTop = 320;

    // Close Topic A and wait for close animation to complete
    E.T.closeThreadDrawer({ dismissAll: true });
    E.flushRAF(40);
    E.advanceTimers(400);
    assert.equal(E.tdDrawer.hidden, true, mode.name + ": drawer hidden after close");
    assert.equal(E.getEl("#td-title").textContent, "", mode.name + ": closed drawer clears stale title");
    assert.equal(E.getEl("#td-meta").textContent, "", mode.name + ": closed drawer clears stale meta");
    assert.equal(E.tdList.children.length, 0, mode.name + ": closed drawer clears stale message DOM");
    assert.equal(E.tdList._tdRoot, "", mode.name + ": closed drawer resets _tdRoot");
    assert.equal(E.tdBody.scrollTop, 0, mode.name + ": closed drawer resets scrollTop");

    // Click message capsule for Topic B: record exact DOM state at unhide & has-thread moments
    E.revealSnapshots.length = 0;
    E.clickOnElement(capB);
    assert.equal(E.revealSnapshots.length >= 2, true, mode.name + ": recorded unhide and has-thread reveal moments");
    for (const snap of E.revealSnapshots) {
      assert.equal(snap.title, "话题B-内存排查", mode.name + " (" + snap.event + "): frame 0 title is already Topic B");
      assert.equal(snap.tdRoot, "e10", mode.name + " (" + snap.event + "): frame 0 _tdRoot is already Topic B");
      assert.equal(snap.nodeIds.includes("e1") || snap.nodeIds.includes("e5"), false, mode.name + " (" + snap.event + "): zero Topic A nodes visible");
      assert.equal(snap.nodeIds.includes("e14"), true, mode.name + " (" + snap.event + "): Topic B target node already mounted");
    }
    // Synchronously BEFORE any rAF, scrollTop must already be aligned to Topic B (e14 at bottom), never left at 0 or stale 320
    assert.equal(E.tdBody.scrollTop > 0, true, mode.name + ": frame 0 scrollTop aligned synchronously before first rAF");
    assert.equal(E.tdBody.scrollTop, 380, mode.name + ": frame 0 scrollTop matches centered/clamped e14 position");

    E.flushRAF(40);
    E.advanceTimers(400);
    assert.equal(E.T.getActiveThread(), "e10", mode.name + ": Topic B settled");
    const focusedB = E.tdList.querySelector('.td-node[data-td-id="e14"]');
    assert.equal(Boolean(focusedB) && focusedB.classList.contains("is-focused"), true, mode.name + ": Topic B target receives focus highlight");
  }

  // ── Case 2: Mid-close interrupt (Open A -> start closing -> immediately click Topic B before close finishes) ──
  for (const mode of [{ name: "desktop", desktop: true }, { name: "mobile", desktop: false }]) {
    const E = createEnv({ desktop: mode.desktop, reducedMotion: false });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [...topicAEntries, ...topicBEntries],
      topics: [mkTopic("话题A-构建发布", topicAEntries), mkTopic("话题B-内存排查", topicBEntries)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const capA = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e1"][data-focus-msg="e5"]');
    const capB = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e10"][data-focus-msg="e14"]');
    E.clickOnElement(capA);
    E.flushRAF(40);
    E.advanceTimers(400);

    // Start closing A (drawer is still visible mid-close!)
    E.T.closeThreadDrawer({ dismissAll: true });
    assert.equal(E.tdDrawer.hidden, false, mode.name + ": drawer still visible during close animation");

    // Immediately click Topic B mid-close
    E.revealSnapshots.length = 0;
    E.clickOnElement(capB);
    assert.equal(E.revealSnapshots.length >= 1, true, mode.name + ": captured mid-close reopen reveal");
    for (const snap of E.revealSnapshots) {
      assert.equal(snap.title, "话题B-内存排查", mode.name + " mid-close: title already swapped to Topic B before re-reveal");
      assert.equal(snap.nodeIds.includes("e1"), false, mode.name + " mid-close: zero Topic A nodes remain");
    }
    // Let old close fallback timers fire; drawer must remain open on Topic B
    E.flushRAF(40);
    E.advanceTimers(500);
    assert.equal(E.tdDrawer.hidden, false, mode.name + " mid-close: stale close timer did not hide reopened Topic B");
    assert.equal(E.T.getActiveThread(), "e10", mode.name + " mid-close: active thread remains Topic B");
    assert.equal(E.getEl("#td-title").textContent, "话题B-内存排查", mode.name + " mid-close: title remains Topic B");
  }

  // ── Case 3: Direct switch while open (Open A -> directly click B on message): instant frame-0 scroll, zero stale rAF clobber ──
  {
    const E = createEnv({ desktop: true, reducedMotion: false });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      entries: [...topicAEntries, ...topicBEntries],
      topics: [mkTopic("话题A-构建发布", topicAEntries), mkTopic("话题B-内存排查", topicBEntries)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    const capA = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e1"][data-focus-msg="e5"]');
    const capB1 = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e10"][data-focus-msg="e10"]')
      || E.getEl("#super-thread").querySelector('.focus-btn[data-open-thread="e10"][data-focus-msg="e10"]');
    const capB4 = E.getEl("#super-thread").querySelector('button.re[data-open-thread="e10"][data-focus-msg="e14"]');
    assert.equal(Boolean(capB1), true, "found Topic B first-message trigger");
    E.clickOnElement(capA);
    E.flushRAF(40);
    E.advanceTimers(400);
    E.tdBody.scrollTop = 360;

    // Switch directly to Topic B targeting its first message e10
    E.clickOnElement(capB1);
    // Synchronously BEFORE rAF, DOM is Topic B and scrollTop snapped to 0 (NOT left at Topic A's 360)
    assert.equal(E.getEl("#td-title").textContent, "话题B-内存排查", "direct switch updates title synchronously");
    assert.equal(E.tdList._tdRoot, "e10", "direct switch updates _tdRoot synchronously");
    assert.equal(E.tdBody.scrollTop, 0, "direct switch snaps scrollTop synchronously to target e10 without stale 360");
    E.flushRAF(40);
    assert.equal(E.tdBody.scrollTop, 0, "post-rAF scrollTop stays at 0");
    const focusedB1 = E.tdList.querySelector('.td-node[data-td-id="e10"]');
    assert.equal(Boolean(focusedB1) && focusedB1.classList.contains("is-focused"), true, "direct switch highlights e10");

    // Clicking another message in the SAME already-open Topic B reuses DOM without full rebuild
    const rebuildsBeforeSame = E.tdList._tdPatchStats.fullRebuilds;
    E.clickOnElement(capB4);
    assert.equal(E.tdList._tdPatchStats.fullRebuilds, rebuildsBeforeSame, "same-topic jump does not full-rebuild #td-list");
    E.flushRAF(40);
    assert.equal(E.tdBody.scrollTop, 380, "same-topic jump scrolls to e14");
  }

  // ── Case 4a: Slow-network cold topic out-of-order async switch ──
  {
    const E = createEnv({ desktop: true, reducedMotion: false });
    const coldA = [
      { id: "e100", role: "user", topic: "冷话题A", text: "冷话题A起点", at: t(1) },
      { id: "e101", role: "calico", topic: "冷话题A", text: "冷话题A回复", re: { entry: "e100", who: "你", text: "冷话题A起点" }, at: t(2) },
    ];
    const coldB = [
      { id: "e200", role: "user", topic: "冷话题B", text: "冷话题B起点", at: t(3) },
      { id: "e201", role: "calico", topic: "冷话题B", text: "冷话题B回复", re: { entry: "e200", who: "你", text: "冷话题B起点" }, at: t(4) },
    ];
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: topicAEntries,
      topics: [mkTopic("话题A-构建发布", topicAEntries)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Trigger cold Topic A (slow) then immediately trigger cold Topic B (fast)
    E.T.openThreadDrawer("e100", "e101", "e101");
    E.T.openThreadDrawer("e200", "e201", "e201");
    assert.equal(E.pendingTopicFetches.has("e101"), true, "cold Topic A fetch started");
    assert.equal(E.pendingTopicFetches.has("e201"), true, "cold Topic B fetch started");

    // Resolve B first -> opens Topic B
    E.pendingTopicFetches.get("e201").resolve({ topic: mkTopic("冷话题B", coldB), entries: coldB });
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(E.T.getActiveThread(), "e200", "Topic B opens when fast fetch finishes");
    assert.equal(E.getEl("#td-title").textContent, "冷话题B", "title shows cold Topic B");

    // Now resolve stale slower Topic A -> MUST NOT overwrite Topic B or _threadTopicDetail
    E.pendingTopicFetches.get("e101").resolve({ topic: mkTopic("冷话题A", coldA), entries: coldA });
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(E.T.getActiveThread(), "e200", "late Topic A response never overwrites active Topic B");
    assert.equal(E.getEl("#td-title").textContent, "冷话题B", "title remains cold Topic B");
    assert.equal(E.T.getActiveTopicDetailRoot(), "e200", "late Topic A never clobbers _threadTopicDetail");
    assert.equal(Boolean(E.tdList.querySelector('.td-node[data-td-id="e100"]')), false, "zero stale Topic A nodes rendered");
  }

  // ── Case 4b: ensureThreadRootLoaded race across two missing-root topics + retry after cancel ──
  {
    const E = createEnv({ desktop: true, reducedMotion: false });
    const fullA = [
      { id: "e300", role: "user", topic: "缺失起点A", text: "A缺失起点原文", at: t(1) },
      { id: "e301", role: "calico", topic: "缺失起点A", text: "A中间回复", re: { entry: "e300", who: "你", text: "A缺失起点原文" }, at: t(2) },
      { id: "e302", role: "user", topic: "缺失起点A", text: "A最新追问", re: { entry: "e301", who: "Calico", text: "A中间回复" }, at: t(3) },
    ];
    const fullB = [
      { id: "e400", role: "user", topic: "缺失起点B", text: "B缺失起点原文", at: t(4) },
      { id: "e401", role: "calico", topic: "缺失起点B", text: "B中间回复", re: { entry: "e400", who: "你", text: "B缺失起点原文" }, at: t(5) },
      { id: "e402", role: "user", topic: "缺失起点B", text: "B最新追问", re: { entry: "e401", who: "Calico", text: "B中间回复" }, at: t(6) },
    ];
    // Only e302 and e402 are in current window; roots e300 and e400 are missing
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: [fullA[2], fullB[2]],
      topics: [
        mkTopic("缺失起点A", fullA, { missing_root: { id: "e300", who: "你", text: "A缺失起点原文" } }),
        mkTopic("缺失起点B", fullB, { missing_root: { id: "e400", who: "你", text: "B缺失起点原文" } }),
      ],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    // Open A (starts missing-root fetch e302), then switch to B while A is still in flight
    E.T.openThreadDrawer("e300", "e302", "e302");
    assert.equal(E.pendingTopicFetches.has("e302"), true, "Topic A root load started");
    assert.equal(E.T.getTdLoadingRoot(), true, "tdLoadingRoot active for A");

    E.T.openThreadDrawer("e400", "e402", "e402");
    assert.equal(E.pendingTopicFetches.has("e402"), true, "Topic B root load MUST NOT be blocked by in-flight Topic A");
    assert.equal(E.T.getActiveThread(), "e400", "active thread switched to B");

    // Resolve B first -> B loads full history including e400
    E.pendingTopicFetches.get("e402").resolve({ topic: mkTopic("缺失起点B", fullB), entries: fullB });
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(Boolean(E.tdList.querySelector('.td-node[data-td-id="e400"]')), true, "Topic B root e400 loaded");
    assert.equal(E.T.getTdLoadingRoot(), false, "tdLoadingRoot cleared after B settles");

    // Late A resolves -> MUST NOT pollute B, AND cancels A's attempt so reopening A retries cleanly
    E.pendingTopicFetches.get("e302").resolve({ topic: mkTopic("缺失起点A", fullA), entries: fullA });
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(E.T.getActiveThread(), "e400", "late A root load never switches away from B");
    assert.equal(Boolean(E.tdList.querySelector('.td-node[data-td-id="e300"]')), false, "late A root never injected into B");

    // Reopen A -> retries root load cleanly and loads e300
    E.pendingTopicFetches.delete("e302");
    E.T.openThreadDrawer("e300", "e302", "e302");
    assert.equal(E.pendingTopicFetches.has("e302"), true, "reopening previously cancelled Topic A retries missing-root fetch");
    E.pendingTopicFetches.get("e302").resolve({ topic: mkTopic("缺失起点A", fullA), entries: fullA });
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(Boolean(E.tdList.querySelector('.td-node[data-td-id="e300"]')), true, "reopened Topic A loads root e300");
  }

  // ── Case 4c: Stale rootId hint + missing cross-topic focusMsgId must NOT fall back to wrong topic when fetch returns empty ──
  {
    const E = createEnv({
      desktop: true,
      reducedMotion: false,
      topicHandlers: new Map([["e999", {}]]),
    });
    E.T.applyLiveSuper({
      router: { alive: true, status: "idle" },
      earlier: true,
      entries: topicAEntries,
      topics: [mkTopic("话题A-构建发布", topicAEntries)],
      workers: [], pending: [], pinned: [],
    });
    E.flushRAF();

    E.T.openThreadDrawer("e1", "e999", "e999");
    await E.flushMicrotasks();
    E.flushRAF(40);
    assert.equal(E.T.getActiveThread(), null, "failed cross-topic focus fetch must NOT fall back to unrelated Topic A");
    assert.equal(E.tdDrawer.hidden, true, "drawer stays hidden instead of flashing wrong Topic A");
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeScript(t, script, appJSPath)
}
