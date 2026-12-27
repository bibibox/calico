package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnreadPreservedAcrossPagehideBlurUpdateReloadAndSSEReconnect(t *testing.T) {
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

function createEnv(opts = {}) {
  let fakeNow = Date.parse("2026-12-07T08:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const apiCalls = [];
  const eventSources = [];
  let reloadCount = 0;
  let focused = opts.focused !== undefined ? !!opts.focused : true;
  let docHidden = !!opts.hidden;
  const rowHeight = opts.rowHeight || 60;
  const rowStep = opts.rowStep || 80;
  const viewportHeight = opts.viewportHeight || 760;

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
        const prefixEq = am.indexOf("^=");
        if (prefixEq >= 0) {
          const k = am.slice(0, prefixEq).trim();
          const v = am.slice(prefixEq + 2).trim().replace(/^["']|["']$/g, "");
          if (!String(node.getAttribute(k) || "").startsWith(v)) ok = false;
          continue;
        }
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

  let superThread = null;
  let scroller = null;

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
      get offsetHeight() { return rowHeight; },
      get scrollHeight() {
        if (el.id === "super-scroller" && superThread) {
          return Math.max(el.clientHeight, (superThread.children.length || 1) * rowStep);
        }
        return Math.max(el.clientHeight, (el.children.length || 1) * rowStep);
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
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.appendChild(sub);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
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
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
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
      dispatchEvent(ev) {
        const arr = listeners.get(ev.type) || [];
        for (const fn of [...arr]) fn(ev);
      },
      getAnimations() { return []; },
      scrollTo(arg) {
        const top = typeof arg === "object" ? Number(arg.top) : Number(arg);
        el.scrollTop = top;
      },
      getBoundingClientRect() {
        if (el.id === "super-scroller") {
          return { top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight };
        }
        if (superThread && scroller) {
          const rows = superThread.children || [];
          let row = el;
          if (!rows.includes(row)) {
            row = el.closest(".say, .mine, .unread-sep");
          }
          const idx = rows.indexOf(row);
          if (idx >= 0) {
            const docTop = idx * rowStep;
            const top = docTop - scroller.scrollTop;
            const h = row.id === "unread-sep" ? 28 : rowHeight;
            return { top, bottom: top + h, left: 40, right: 560, width: 520, height: h };
          }
        }
        return { top: 0, bottom: rowHeight, left: 0, right: 600, width: 600, height: rowHeight };
      },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
      [Symbol.for("nodejs.util.inspect.custom")]: {
        value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + (el._className ? "." + el._className : "") + ">",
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
  const vCalico = getEl("#v-calico");
  scroller = makeEl("super-scroller", "DIV");
  superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const tdDrawer = getEl("#thread-drawer");
  tdDrawer.hidden = true;
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  body.appendChild(vCalico);
  body.appendChild(tdDrawer);
  for (const s of [
    "#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status",
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump",
    "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#td-send", "#td-workers",
    "#td-target", "#td-target-text", "#td-target-reset", "#td-close", "#td-scrim", "#td-handle", "#td-widen",
    "#np-threads-cnt", "#calico-threads-list", "#v-auto", "#v-devices", "#v-prefs", "#v-ext", "#detail", "#v-file",
    "#conn", "#rail-conn", "#login-form", "#login-token", "#login-error", "#worker-drawer",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  if (opts.localStorage) {
    for (const [k, v] of Object.entries(opts.localStorage)) ls.set(k, String(v));
  }
  const ss = new Map();
  if (opts.sessionStorage) {
    for (const [k, v] of Object.entries(opts.sessionStorage)) ss.set(k, String(v));
  }
  const makeStorage = (map) => ({
    get length() { return map.size; },
    key(i) { return [...map.keys()][i] ?? null; },
    getItem(k) { return map.has(k) ? map.get(k) : null; },
    setItem(k, v) { map.set(k, String(v)); },
    removeItem(k) { map.delete(k); },
    _map: map,
  });
  const localStorage = makeStorage(ls);
  const sessionStorage = makeStorage(ss);

  const document = {
    head: makeEl("head", "HEAD"),
    get hidden() { return docHidden; },
    set hidden(v) { docHidden = !!v; },
    get visibilityState() { return docHidden ? "hidden" : "visible"; },
    hasFocus() { return focused; },
    documentElement: htmlEl,
    body,
    title: "Calico",
    activeElement: null,
    getElementById(id) {
      const found = walk(htmlEl, (n) => n.id === id);
      return found || null;
    },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) {
        if (sel === "#update-bar" || sel === "#unread-sep") {
          return walk(htmlEl, (n) => n.id === sel.slice(1));
        }
        return getEl(sel);
      }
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
    removeEventListener(type, fn) {
      const arr = docListeners.get(type);
      if (arr) docListeners.set(type, arr.filter((f) => f !== fn));
    },
    dispatchEvent(ev) {
      const arr = docListeners.get(ev.type) || [];
      for (const fn of [...arr]) fn(ev);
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

  class FakeEventSource {
    constructor(url) {
      this.url = url;
      this.readyState = FakeEventSource.OPEN;
      this._listeners = new Map();
      this.onopen = null;
      this.onerror = null;
      eventSources.push(this);
    }
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    }
    emit(type, ev) {
      for (const fn of [...(this._listeners.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = FakeEventSource.CLOSED; }
  }
  FakeEventSource.CONNECTING = 0;
  FakeEventSource.OPEN = 1;
  FakeEventSource.CLOSED = 2;

  const supResp = opts.superResponse || { router: { status: "idle" }, entries: [], workers: [], pending: [], topics: [], queued: 0 };
  const stateResp = opts.stateResponse || { ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [] };
  const versionResponses = Array.isArray(opts.versionResponses) ? [...opts.versionResponses] : [];

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: {
      hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1",
      reload() { reloadCount++; },
    },
    history: { replaceState() {}, pushState() {} },
    localStorage, sessionStorage,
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
    EventSource: FakeEventSource,
    matchMedia: (q) => ({ matches: q === "(prefers-reduced-motion: reduce)" || q.includes("min-width: 1281px") || q.includes("min-width: 1024px"), addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch {}
      apiCalls.push({ url: String(url), method: init.method || (init.body ? "POST" : "GET"), body, keepalive: !!init.keepalive });
      const mkResp = (obj, extra = {}) => {
        const raw = JSON.stringify(obj);
        const hdrs = Object.assign({ "content-type": "application/json" }, extra.headers || {});
        return {
          ok: extra.ok !== undefined ? extra.ok : true,
          status: extra.status || 200,
          headers: { get: (k) => hdrs[String(k || "").toLowerCase()] || null },
          json: async () => obj,
          text: async () => raw,
        };
      };
      const u = String(url);
      if (u.startsWith("/api/super")) return mkResp(supResp);
      if (u.startsWith("/api/state")) return mkResp(stateResp);
      if (u.startsWith("/api/chat/read")) return mkResp({ ok: true, changed: !!body?.topic, last_read_entry_id: body?.topic ? "" : body?.entry_id || "" });
      if (u.startsWith("/api/version")) {
        const next = versionResponses.length ? versionResponses.shift() : { ok: true, status: 200, body: { version: "0.9.9" }, headers: { "x-calico-web": "new-build" } };
        return mkResp(next.body || {}, next);
      }
      if (u === "/api/session") {
        if (opts.holdSessionPromise) return await opts.holdSessionPromise();
        return mkResp({ ok: true });
      }
      return mkResp({ ok: true });
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.addEventListener = (type, fn) => {
    if (!winListeners.has(type)) winListeners.set(type, []);
    winListeners.get(type).push(fn);
  };
  ctx.removeEventListener = (type, fn) => {
    const arr = winListeners.get(type);
    if (arr) winListeners.set(type, arr.filter((f) => f !== fn));
  };
  ctx.dispatchEvent = (ev) => {
    const arr = winListeners.get(ev.type) || [];
    for (const fn of [...arr]) fn(ev);
  };

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__T = {",
    "    boot: () => boot(),",
    "    connect: () => connect(),",
    "    setView: (v) => { view = v; },",
    "    setBooted: (v) => { booted = !!v; },",
    "    setLiveSuperSynced: (v) => { liveSuperSynced = !!v; },",
    "    applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "    renderSuper: (o) => renderSuper(o),",
    "    maybeScheduleReadAtBottom: (o) => maybeScheduleReadAtBottom(o),",
    "    commitChatRead: (id, o) => commitChatRead(id, o),",
    "    syncTopicReadFromMainViewport: (o) => syncTopicReadFromMainViewport(o),",
    "    isMainChatObscuredForRead: (a) => isMainChatObscuredForRead(a),",
    "    noteBuild: (v) => noteBuild(v),",
    "    waitForHubRestartAndReload: (v) => waitForHubRestartAndReload(v, \"manual\"),",
    "    getState: () => ({",
    "      view,",
    "      booted,",
    "      readCursorId,",
    "      serverReadCursorId,",
    "      sessionUnreadMarkerId,",
    "      preservedUpdateUnreadMarkerId,",
    "      updateReloadPassiveReadPaused,",
    "      pendingReadSyncId,",
    "      pendingReadDeferCursor,",
    "      pendingResumeAnchor,",
    "      unreadAnchorApplied,",
    "      initialAnchorMode: calicoInitialAnchor?.mode || '',",
    "    }),",
    "    setSessionUnreadMarkerId: (id) => { sessionUnreadMarkerId = id; },",
    "    isTopicUnread: (rootId) => {",
    "      const info = computeReplyThreads(allKnownEntries());",
    "      const th = info.allThreads.get(rootId);",
    "      return th ? { cursor: isTopicUnread(th), visual: isTopicVisuallyUnread(th) } : null;",
    "    },",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "failed to locate final boot() marker");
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
  async function advanceTimers(ms) {
    const target = fakeNow + ms;
    for (let guard = 0; guard < 200; guard++) {
      let nextId = null, nextTimer = null;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && (!nextTimer || t.at < nextTimer.at)) {
          nextId = id; nextTimer = t;
        }
      }
      if (!nextTimer) break;
      fakeNow = nextTimer.at;
      if (nextTimer.interval) {
        nextTimer.at = fakeNow + nextTimer.interval;
      } else {
        timers.delete(nextId);
      }
      nextTimer.fn();
      flushRAF();
      await flushMicrotasks(4);
    }
    fakeNow = target;
    flushRAF();
    await flushMicrotasks(4);
  }
  function dispatchWin(type, extra = {}) {
    ctx.dispatchEvent(Object.assign({ type }, extra));
  }
  function dispatchDoc(type, extra = {}) {
    document.dispatchEvent(Object.assign({ type }, extra));
  }
  function chatReadCalls() {
    return apiCalls.filter((c) => c.url.startsWith("/api/chat/read"));
  }
  function clearApiCalls() { apiCalls.length = 0; }

  return {
    T: ctx.__T,
    ctx,
    document,
    scroller,
    superThread,
    localStorage,
    sessionStorage,
    eventSources,
    get reloadCount() { return reloadCount; },
    setFocused(v) { focused = !!v; },
    setHidden(v) { docHidden = !!v; },
    flushRAF,
    flushMicrotasks,
    advanceTimers,
    dispatchWin,
    dispatchDoc,
    chatReadCalls,
    clearApiCalls,
  };
}

function makeEntry(id, role, text, extra = {}) {
  const n = Number(String(id).replace(/\D+/g, "")) || 1;
  return Object.assign({
    id,
    role,
    text,
    at: new Date(Date.parse("2026-12-07T07:00:00.000Z") + n * 1000).toISOString(),
  }, extra);
}

(async () => {
  // ── 1) pagehide must cancel deferCursor instead of flushing it, while still flushing non-deferred reads
  {
    const entries = [
      makeEntry("e100", "user", "hello"),
      makeEntry("e101", "calico", "reply one"),
      makeEntry("e102", "calico", "reply two"),
    ];
    const env = createEnv({
      focused: true,
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e100", workers: [], pending: [], topics: [], queued: 0 },
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    // Unread fits in viewport -> unread-auto schedules deferCursor read for e102.
    let st = env.T.getState();
    assert.equal(st.readCursorId, "e100", "deferCursor must not immediately mutate readCursorId");
    assert.equal(st.pendingReadDeferCursor, true, "deferCursor should be pending before 450ms");
    assert.equal(st.pendingReadSyncId, "e102", "pending sync id should target latest entry");
    assert.equal(env.chatReadCalls().length, 0, "no /api/chat/read before 450ms");

    // Fire pagehide before 450ms -> must cancel deferCursor, NOT flush keepalive POST.
    env.dispatchWin("pagehide");
    st = env.T.getState();
    assert.equal(st.pendingReadDeferCursor, false, "pagehide must clear pendingReadDeferCursor");
    assert.equal(st.pendingReadSyncId, "", "pagehide must clear pendingReadSyncId");
    assert.equal(st.readCursorId, "e100", "pagehide must not advance readCursorId for deferCursor");
    assert.equal(env.chatReadCalls().length, 0, "pagehide must not send /api/chat/read for deferCursor");

    await env.advanceTimers(1000);
    assert.equal(env.T.getState().readCursorId, "e100", "readCursorId stays e100 after timer window");
    assert.equal(env.chatReadCalls().length, 0, "still zero /api/chat/read calls");

    // Contrast: non-deferred commitChatRead SHOULD flush with keepalive on pagehide.
    env.T.commitChatRead("e102", { immediate: false });
    assert.equal(env.T.getState().pendingReadDeferCursor, false);
    assert.equal(env.T.getState().readCursorId, "e102");
    env.dispatchWin("pagehide");
    const calls = env.chatReadCalls();
    assert.equal(calls.length, 1, "non-deferred pending read should flush on pagehide");
    assert.equal(calls[0].keepalive, true, "pagehide flush should use keepalive");
    assert.equal(calls[0].body.entry_id, "e102");
  }

  // ── 2) Unfocused window blocks passive 450ms main/topic read; window focus + interaction resumes both together
  {
    const entries = [
      makeEntry("e100", "user", "topic root question", { topic: "Topic A" }),
      makeEntry("e101", "calico", "topic reply unread 1", { reply_to: "e100", topic: "Topic A" }),
      makeEntry("e102", "calico", "topic reply unread 2", { reply_to: "e100", topic: "Topic A" }),
    ];
    const env = createEnv({
      focused: false,
      localStorage: {
        "calico.chatReadEntryId": JSON.stringify("e100"),
      },
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e100", workers: [], pending: [], topics: [{ root_id: "e100", latest_id: "e102", latest_role: "calico", latest_at: entries[2].at,
        topic: "Topic A", total_count: 3, entry_ids: ["e100", "e101", "e102"], unread: true }], queued: 0 },
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    // Advance well past 450ms main read while window stays unfocused.
    await env.advanceTimers(2500);
    let st = env.T.getState();
    assert.equal(env.T.isMainChatObscuredForRead(true), true, "unfocused window must obscure passive read");
    assert.equal(st.readCursorId, "e100", "unfocused window must not advance main readCursorId");
    assert.equal(env.chatReadCalls().length, 0, "unfocused window must not send /api/chat/read");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "topic must remain unread while unfocused");
    assert.equal(env.T.isTopicUnread("e100").visual, true, "topic must remain visually unread while unfocused");
    assert.ok(env.document.querySelector("#unread-sep"), "#unread-sep should be visible");

    // Focus while NOT on calico view must still NOT mark read.
    env.T.setView("prefs");
    env.setFocused(true);
    env.dispatchWin("focus");
    await env.advanceTimers(2000);
    assert.equal(env.T.getState().readCursorId, "e100", "focus outside calico view must not advance read");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "focus outside calico view must not clear topic unread");

    // Focus while mobile file overlay obscures main chat must not advance read.
    env.T.setView("calico");
    env.setFocused(false);
    env.document.querySelector("#file-view").hidden = false;
    env.ctx.innerWidth = 760;
    env.ctx.matchMedia = (q) => ({ matches: q === "(prefers-reduced-motion: reduce)", addEventListener() {} });
    env.setFocused(true);
    env.dispatchWin("focus");
    await env.advanceTimers(2000);
    assert.equal(env.T.getState().readCursorId, "e100", "focus while mobile file overlay obscures main chat must not advance read");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "focus while mobile file overlay obscures main chat must not clear topic unread");
    env.document.querySelector("#file-view").hidden = true;
    env.ctx.innerWidth = 1280;
    env.ctx.matchMedia = (q) => ({ matches: q === "(prefers-reduced-motion: reduce)" || q.includes("min-width: 1281px") || q.includes("min-width: 1024px"), addEventListener() {} });

    // Return to calico view, lose focus, then focus WITHOUT user interaction -> must NOT arm read yet!
    env.T.setView("calico");
    env.setFocused(false);
    env.dispatchWin("blur");
    env.setFocused(true);
    env.dispatchWin("focus");
    st = env.T.getState();
    assert.equal(st.pendingReadDeferCursor, false, "focus alone without interaction must not arm deferred main read");
    await env.advanceTimers(2000);
    assert.equal(env.T.getState().readCursorId, "e100", "focus alone without interaction must not advance main readCursorId");
    assert.equal(env.chatReadCalls().length, 0, "focus alone without interaction must not POST /api/chat/read");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "focus alone without interaction must keep topic unread");

    // First real interaction after focus arms deferred main read; blur before 450ms cancels it!
    env.dispatchDoc("pointerdown");
    st = env.T.getState();
    assert.equal(st.pendingReadDeferCursor, true, "first interaction after focus should arm deferred main read");
    await env.advanceTimers(150);
    env.setFocused(false);
    env.dispatchWin("blur");
    await env.advanceTimers(2000);
    assert.equal(env.T.getState().readCursorId, "e100", "blur before 450ms must cancel deferred main read");
    assert.equal(env.chatReadCalls().length, 0, "blur before 450ms must prevent /api/chat/read");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "blur before 450ms keeps topic unread");

    // Refocus + real interaction and stay focused -> 450ms advances main timeline divider; 1.4s viewport dwell clears topic unread.
    env.setFocused(true);
    env.dispatchWin("focus");
    assert.equal(env.T.getState().pendingReadDeferCursor, false, "refocus alone still waits for real interaction");
    env.dispatchDoc("pointerdown");
    await env.advanceTimers(500);
    assert.equal(env.T.getState().readCursorId, "e102", "main readCursorId should advance 450ms after interaction");
    assert.equal(env.chatReadCalls().length, 1, "POST /api/chat/read should fire 450ms after interaction");
    await env.advanceTimers(1500);
    assert.equal(env.T.isTopicUnread("e100").cursor, false, "topic unread clears after 1.4s viewport dwell");
  }

  // ── 3a) #update-bar click & waitForHubRestartAndReload write sessionStorage markers and cancel deferCursor
  {
    const entries = [
      makeEntry("e100", "user", "hi"),
      makeEntry("e101", "calico", "unread msg 1"),
      makeEntry("e102", "calico", "unread msg 2"),
    ];
    const env = createEnv({
      focused: true,
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e100", workers: [], pending: [], topics: [], queued: 0 },
      versionResponses: [
        { ok: false, status: 502, body: {} },
        { ok: true, status: 200, body: { version: "0.9.9" }, headers: { "x-calico-web": "v2-build" } },
      ],
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    assert.equal(env.T.getState().sessionUnreadMarkerId, "e101");
    assert.equal(env.T.getState().pendingReadDeferCursor, true);

    // Trigger #update-bar and click it.
    env.T.noteBuild("v1-build");
    env.T.noteBuild("v2-build");
    const bar = env.document.getElementById("update-bar");
    assert.ok(bar, "#update-bar should be created on build mismatch");
    bar.onclick();
    assert.equal(env.reloadCount, 1, "clicking #update-bar must call location.reload()");
    assert.equal(env.sessionStorage.getItem("calico.reloadedForUpdate"), "1");
    assert.equal(env.sessionStorage.getItem("calico.reloadedUnreadMarker"), "e101");
    assert.equal(env.T.getState().pendingReadDeferCursor, false, "reloadForUpdate should cancel deferCursor");
    assert.equal(env.chatReadCalls().length, 0, "clicking #update-bar must not flush deferred read");

    // Clear sessionStorage and verify waitForHubRestartAndReload also writes both markers.
    env.sessionStorage.removeItem("calico.reloadedForUpdate");
    env.sessionStorage.removeItem("calico.reloadedUnreadMarker");
    const waitP = env.T.waitForHubRestartAndReload("0.9.9");
    await env.advanceTimers(5000);
    const ok = await waitP;
    assert.equal(ok, true);
    assert.equal(env.reloadCount, 2, "waitForHubRestartAndReload must call location.reload()");
    assert.equal(env.sessionStorage.getItem("calico.reloadedForUpdate"), "1");
    assert.equal(env.sessionStorage.getItem("calico.reloadedUnreadMarker"), "e101");
  }

  // ── 3b) Post-update-reload consumes one-shot sessionStorage, preserves #unread-sep, pauses passive read until first interaction
  for (const interactEv of ["pointerdown", "keydown", "touchstart", "wheel"]) {
    const entries = [
      makeEntry("e100", "user", "topic root", { topic: "Topic B" }),
      makeEntry("e101", "calico", "first unread reply", { reply_to: "e100", topic: "Topic B" }),
      makeEntry("e102", "calico", "second unread reply", { reply_to: "e100", topic: "Topic B" }),
    ];
    const env = createEnv({
      focused: true,
      localStorage: {
        "calico.chatReadEntryId": JSON.stringify("e100"),
      },
      sessionStorage: {
        "calico.reloadedForUpdate": "1",
        "calico.reloadedUnreadMarker": "e101",
      },
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e100", workers: [], pending: [], topics: [{ root_id: "e100", latest_id: "e102", latest_role: "calico", latest_at: entries[2].at,
        topic: "Topic B", total_count: 3, entry_ids: ["e100", "e101", "e102"], unread: true }], queued: 0 },
    });

    // Markers must be consumed & cleared immediately on load (one-shot).
    assert.equal(env.sessionStorage.getItem("calico.reloadedForUpdate"), null, "reloadedForUpdate must be cleared on load");
    assert.equal(env.sessionStorage.getItem("calico.reloadedUnreadMarker"), null, "reloadedUnreadMarker must be cleared on load");
    assert.equal(env.T.getState().updateReloadPassiveReadPaused, true, "passive read pause must be active after update reload");

    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    // Advance past 450ms and INITIAL_ANCHOR_MS (1800ms+), plus synthetic focus event.
    await env.advanceTimers(3000);
    env.dispatchWin("focus");
    await env.advanceTimers(2000);

    let st = env.T.getState();
    assert.equal(st.updateReloadPassiveReadPaused, true, "focus alone must not clear update-reload pause");
    assert.equal(st.sessionUnreadMarkerId, "e101", "restored sessionUnreadMarkerId must survive boot");
    const sep = env.document.querySelector("#unread-sep");
    assert.ok(sep, "#unread-sep must remain rendered after update reload");
    assert.equal(sep.dataset.firstUnread, "e101");
    assert.equal(st.readCursorId, "e100", "main readCursorId must stay paused before user interaction (" + interactEv + ")");
    assert.equal(env.chatReadCalls().length, 0, "no /api/chat/read before user interaction (" + interactEv + ")");
    assert.equal(env.T.isTopicUnread("e100").cursor, true, "topic must remain unread before user interaction (" + interactEv + ")");

    // Dispatch first active user interaction.
    env.dispatchDoc(interactEv, interactEv === "wheel" ? { deltaY: 40 } : { key: "ArrowDown" });
    assert.equal(env.T.getState().updateReloadPassiveReadPaused, false, interactEv + " must clear update-reload pause");

    await env.advanceTimers(500);
    assert.equal(env.T.getState().readCursorId, "e102", interactEv + " should allow 450ms main read to proceed");
    assert.equal(env.chatReadCalls().length, 1, interactEv + " should send /api/chat/read after 450ms");
    assert.ok(env.document.querySelector("#unread-sep"), "#unread-sep stays visible in session after read");
    await env.advanceTimers(1500);
    assert.equal(env.T.isTopicUnread("e100").cursor, false, interactEv + " clears topic unread after 1.4s viewport dwell");
  }

  // ── 3c) Post-update-reload preserves #unread-sep even if readCursorId had already caught up before reload
  {
    const entries = [
      makeEntry("e100", "user", "old"),
      makeEntry("e101", "calico", "marker target"),
      makeEntry("e102", "calico", "latest"),
    ];
    const env = createEnv({
      focused: true,
      localStorage: { "calico.chatReadEntryId": JSON.stringify("e102") },
      sessionStorage: {
        "calico.reloadedForUpdate": "1",
        "calico.reloadedUnreadMarker": "e101",
      },
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e102", workers: [], pending: [], topics: [], queued: 0 },
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    assert.equal(env.T.getState().sessionUnreadMarkerId, "e101", "preserved marker must not be wiped when unread count is 0");
    const sep = env.document.querySelector("#unread-sep");
    assert.ok(sep, "#unread-sep must render at restored marker e101");
    assert.equal(sep.dataset.firstUnread, "e101");
  }

  // ── 3d) Post-update-reload with SWR snap cache hydration + live reconcile preserves #unread-sep and pause
  {
    const entries = [
      makeEntry("e100", "user", "old"),
      makeEntry("e101", "calico", "marker target"),
      makeEntry("e102", "calico", "latest"),
    ];
    const supData = { router: { status: "idle" }, entries, last_read_entry_id: "e102", workers: [], pending: [], topics: [], queued: 0 };
    const env = createEnv({
      focused: true,
      localStorage: { "calico.chatReadEntryId": JSON.stringify("e102") },
      sessionStorage: {
        "calico.reloadedForUpdate": "1",
        "calico.reloadedUnreadMarker": "e101",
      },
      superResponse: supData,
    });
    // Pre-populate snap cache so boot() exercises SWR cache paint -> live reconcile.
    env.ctx.__calicoCache.scheduleWrite(() => ({ sup: supData, state: { ok: true, agents: [], shells: [], machines: [] } }), { origin: env.ctx.location.origin, token: "" });
    env.ctx.__calicoCache.flush();

    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    assert.equal(env.T.getState().sessionUnreadMarkerId, "e101", "SWR cache reconcile must keep preserved #unread-sep marker");
    const sep = env.document.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e101", "#unread-sep must survive SWR cache reconcile");
  }

  // ── 3e) Post-update-reload wheel UP clears pause without immediately marking bottom unread as read
  {
    const entries = [
      makeEntry("e100", "user", "old"),
      makeEntry("e101", "calico", "unread"),
    ];
    const env = createEnv({
      focused: true,
      sessionStorage: {
        "calico.reloadedForUpdate": "1",
        "calico.reloadedUnreadMarker": "e101",
      },
      superResponse: { router: { status: "idle" }, entries, last_read_entry_id: "e100", workers: [], pending: [], topics: [], queued: 0 },
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    env.dispatchDoc("wheel", { deltaY: -120 });
    assert.equal(env.T.getState().updateReloadPassiveReadPaused, false, "wheel up must clear pause flag");
    await env.advanceTimers(1000);
    assert.equal(env.T.getState().readCursorId, "e100", "wheel up must not schedule bottom read");
    assert.equal(env.chatReadCalls().length, 0, "wheel up must not send /api/chat/read");
  }

  // ── 4) SSE ev.onerror (including CONNECTING state) arms armResumeAnchor() when !document.hidden
  {
    let releaseSession = null;
    const initialEntries = [
      makeEntry("e100", "user", "initial message"),
    ];
    let sessionCallCount = 0;
    const env = createEnv({
      focused: true,
      viewportHeight: 260,
      rowHeight: 110,
      rowStep: 130,
      holdSessionPromise: () => {
        sessionCallCount++;
        if (sessionCallCount === 1) return Promise.resolve({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' });
        return new Promise((resolve) => {
          releaseSession = () => resolve({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' });
        });
      },
      superResponse: { router: { status: "idle" }, entries: initialEntries, last_read_entry_id: "e100", workers: [], pending: [], topics: [], queued: 0 },
    });
    const bootP = env.T.boot();
    await env.flushMicrotasks(20);
    await env.advanceTimers(60);
    await bootP;
    env.flushRAF();

    assert.equal(env.eventSources.length, 1, "boot should open EventSource");
    const ev = env.eventSources[0];
    env.clearApiCalls();

    // First verify hidden tab does NOT arm resume anchor on CONNECTING error.
    env.setHidden(true);
    ev.readyState = 0; // EventSource.CONNECTING
    const hiddenErrP = ev.onerror();
    assert.equal(env.T.getState().pendingResumeAnchor, false, "hidden tab should not arm pendingResumeAnchor in ev.onerror");
    if (releaseSession) { const fn = releaseSession; releaseSession = null; fn(); }
    await hiddenErrP;

    // Now visible tab at bottom + CONNECTING error during 1-3s hub hot-swap.
    env.setHidden(false);
    ev.readyState = 0; // EventSource.CONNECTING
    const errP = ev.onerror();
    // Must be armed synchronously BEFORE /api/session resolves!
    assert.equal(env.T.getState().pendingResumeAnchor, true, "ev.onerror in CONNECTING state must synchronously arm pendingResumeAnchor");

    // Reconnected EventSource pushes new tall unread batch before /api/session even finishes.
    ev.readyState = 1; // EventSource.OPEN
    ev.onopen?.();
    const reconnectedEntries = [
      ...initialEntries,
      makeEntry("e101", "calico", "new unread 1"),
      makeEntry("e102", "calico", "new unread 2"),
      makeEntry("e103", "calico", "new unread 3"),
      makeEntry("e104", "calico", "new unread 4"),
    ];
    const reconnectedRaw = JSON.stringify({
      router: { status: "idle" },
      entries: reconnectedEntries,
      last_read_entry_id: "e100",
      workers: [], pending: [], topics: [], queued: 0,
    });
    ev.emit("super", { data: reconnectedRaw, lastEventId: "etag-2" });
    env.flushRAF();
    await env.advanceTimers(600);

    const st = env.T.getState();
    assert.equal(st.pendingResumeAnchor, false, "super event should consume pendingResumeAnchor");
    assert.equal(st.sessionUnreadMarkerId, "e101", "reconnected unread should reanchor at first new unread e101");
    assert.equal(st.initialAnchorMode, "unread", "overflowing reconnected unread must anchor in unread mode, not snap to bottom");
    assert.equal(st.readCursorId, "e100", "reconnected unread must not be swallowed");
    assert.equal(env.chatReadCalls().length, 0, "no /api/chat/read should be sent when overflowing unread reanchors");
    const sep = env.document.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e101", "#unread-sep should mark e101");

    if (releaseSession) { const fn = releaseSession; releaseSession = null; fn(); }
    await errP;

    // Also verify identical super payload after a CONNECTING error resets pendingResumeAnchor cleanly.
    env.scroller.scrollTop = env.scroller.scrollHeight;
    ev.readyState = 0;
    const errP2 = ev.onerror();
    assert.equal(env.T.getState().pendingResumeAnchor, true);
    ev.readyState = 1;
    ev.emit("super", { data: reconnectedRaw, lastEventId: "etag-2" });
    assert.equal(env.T.getState().pendingResumeAnchor, false, "identical super snapshot on reconnect should clear pendingResumeAnchor");
    if (releaseSession) { const fn = releaseSession; releaseSession = null; fn(); }
    await errP2;

    // Also verify CLOSED state ev.onerror immediately arms pendingResumeAnchor as well.
    ev.readyState = 2; // EventSource.CLOSED
    const errP3 = ev.onerror();
    assert.equal(env.T.getState().pendingResumeAnchor, true, "ev.onerror in CLOSED state must also arm pendingResumeAnchor");
    if (releaseSession) { const fn = releaseSession; releaseSession = null; fn(); }
    await errP3;
  }

  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("unread upgrade/reload test failed: %v\noutput:\n%s", err, string(out))
	}
}
