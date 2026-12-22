package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutoScrollAndUnreadSeparatorFixes(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const webAppSrc = fs.readFileSync(process.argv[1], "utf8");
const webCssSrc = fs.readFileSync(process.argv[2], "utf8");
const webThreadSrc = fs.readFileSync(process.argv[3], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ── Static CSS contracts (Item 4): centered .super-jump + left-aligned .unread-sep ──
for (const [label, css] of [["web/app.css", webCssSrc]]) {
  const jumpIdx = css.indexOf(".super-jump {");
  assert.ok(jumpIdx >= 0, label + ": must define .super-jump");
  const jumpBlock = css.slice(jumpIdx, css.indexOf("}", jumpIdx) + 1);
  assert.ok(jumpBlock.includes("left: 50%;"), label + ": .super-jump must remain centered (left: 50%)");
  assert.ok(jumpBlock.includes("translate: -50% 0;"), label + ": .super-jump must keep translate: -50% 0");

  const sepIdx = css.indexOf(".unread-sep {");
  assert.ok(sepIdx >= 0, label + ": must define .unread-sep");
  const sepBlock = css.slice(sepIdx, css.indexOf("}", sepIdx) + 1);
  assert.ok(sepBlock.includes("justify-content: flex-start;"), label + ": .unread-sep must left-align text");
  assert.ok(sepBlock.includes("box-shadow: none;"), label + ": .unread-sep must stay zero-shadow");
  assert.ok(!css.includes(".unread-sep::before"), label + ": .unread-sep must not render a symmetric ::before divider line");
  assert.ok(css.includes(".unread-sep::after"), label + ": .unread-sep must extend a 1px ::after hairline");
  assert.ok(css.includes(":dir(rtl) .unread-sep::after") && css.includes('[dir="rtl"] .unread-sep::after'),
    label + ": .unread-sep::after must handle RTL direction");
  assert.ok(css.includes(".unread-sep span") && css.includes("text-align: start;"),
    label + ": .unread-sep span must stay inline-start aligned");
}

function createEnv(appSrc, opts = {}) {
  let fakeNow = Date.parse("2026-12-15T09:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const winListeners = new Map();
  const apiCalls = [];
  const eventSources = [];
  let focused = opts.focused !== undefined ? !!opts.focused : true;
  let docHidden = !!opts.hidden;
  const rowHeight = opts.rowHeight || 60;
  const rowStep = opts.rowStep || 80;
  let viewportHeight = opts.viewportHeight || 760;
  let viewportWidth = opts.viewportWidth || 1440;
  let saySeq = 500;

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
        if (k === "id") node.id = v;
        else if (k === "class") node.className = v;
        else if (k === "hidden") node.hidden = true;
        else if (k === "title") node.title = v;
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          node.dataset[dk] = v;
        }
        node._attrs.set(k, v);
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesAtom(el, rawAtom) {
    if (!el || !el.tagName) return false;
    let atom = rawAtom.trim();
    if (!atom) return false;
    if (atom.includes(":not(")) {
      const m = atom.match(/^(.*?):not\(([^)]+)\)(.*)$/);
      if (m) {
        const base = (m[1] + m[3]).trim();
        return (!base || matchesAtom(el, base)) && !matchesSimple(el, m[2]);
      }
    }
    const attrMatches = [];
    atom = atom.replace(/\[([^\]]+)\]/g, (_, inner) => {
      const eq = inner.indexOf("=");
      if (eq < 0) attrMatches.push([inner.trim(), null]);
      else {
        const k = inner.slice(0, eq).trim();
        const v = inner.slice(eq + 1).trim().replace(/^["']|["']$/g, "").replace(/\\(.)/g, "$1");
        attrMatches.push([k, v]);
      }
      return "";
    });
    const idM = atom.match(/#([a-zA-Z0-9_-]+)/);
    if (idM && el.id !== idM[1]) return false;
    atom = atom.replace(/#[a-zA-Z0-9_-]+/g, "");
    const clsList = [...atom.matchAll(/\.([a-zA-Z0-9_-]+)/g)].map((x) => x[1]);
    for (const c of clsList) if (!el.classList.contains(c)) return false;
    atom = atom.replace(/\.[a-zA-Z0-9_-]+/g, "");
    if (atom && el.tagName !== atom.toUpperCase()) return false;
    for (const [k, want] of attrMatches) {
      if (k === "hidden") { if (!el.hidden) return false; continue; }
      const got = el.getAttribute(k);
      if (want === null) { if (got === null) return false; }
      else if (got !== want) return false;
    }
    return true;
  }
  function matchesSimple(el, selector) {
    const parts = String(selector || "").split(",").map((s) => s.trim()).filter(Boolean);
    for (const part of parts) {
      const tokens = part.split(/\s+/).filter(Boolean);
      if (!tokens.length) continue;
      if (!matchesAtom(el, tokens[tokens.length - 1])) continue;
      if (tokens.length === 1) return true;
      let cur = el.parentElement;
      let idx = tokens.length - 2;
      while (cur && idx >= 0) {
        if (matchesAtom(cur, tokens[idx])) idx--;
        cur = cur.parentElement;
      }
      if (idx < 0) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const c of root.children || []) {
      if (pred(c)) return c;
      const found = walk(c, pred);
      if (found) return found;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const c of root.children || []) {
      if (pred(c)) out.push(c);
      collect(c, pred, out);
    }
    return out;
  }

  let superThread = null;
  let scroller = null;

  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map();
    const styles = new Map();
    const listeners = new Map();
    const el = {
      id, tagName,
      _attrs: attrs,
      _className: "",
      _innerHTML: "",
      _textOnly: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false,
      value: "", title: "", dataset: {}, children: [],
      scrollTop: 0,
      _clientHeight: null,
      offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get clientHeight() {
        if (el.id === "super-scroller") return el._clientHeight !== null ? el._clientHeight : viewportHeight;
        return 400;
      },
      set clientHeight(v) { el._clientHeight = Number(v); },
      get clientWidth() { return viewportWidth; },
      get scrollWidth() { return viewportWidth; },
      get scrollHeight() {
        if (el.id === "super-scroller") {
          const rows = superThread?.children?.length || 0;
          const wkExtra = getEl("#super-working").hidden ? 0 : 44;
          return Math.max(el.clientHeight, rows * rowStep + wkExtra + 32);
        }
        return el.children.length * rowStep + 20;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); parseHtmlInto(el, el._innerHTML); },
      get textContent() {
        if (el.children.length === 0) return el._textOnly || "";
        return el.children.map((c) => c.textContent).join("");
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); el._innerHTML = el._textOnly; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get firstChild() { return el.children[0] || null; },
      get nextElementSibling() {
        if (!el.parentElement) return null;
        const i = el.parentElement.children.indexOf(el);
        return i >= 0 ? (el.parentElement.children[i + 1] || null) : null;
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const c of [...child.children]) el.appendChild(c);
          child.children = [];
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el;
        child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const c of [...child.children]) el.insertBefore(c, ref);
          child.children = [];
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el;
        child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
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
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el;
        next.parentNode = el;
        el.children[idx] = next;
        old.parentElement = null;
        old.parentNode = null;
        return old;
      },
      replaceChildren(...nodes) {
        for (const c of [...el.children]) el.removeChild(c);
        for (const n of nodes) if (n && typeof n === "object") el.appendChild(n);
      },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      contains(target) {
        let cur = target;
        while (cur) { if (cur === el) return true; cur = cur.parentElement; }
        return false;
      },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "id") el.id = String(v);
        else if (k === "class") el.className = String(v);
        else if (k === "hidden") el.hidden = true;
        else if (k === "title") el.title = String(v);
        else if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "hidden") return el.hidden ? "" : null;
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
        const event = { target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
        const arr = listeners.get(event.type) || [];
        for (const fn of [...arr]) fn(event);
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
    "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump", "#super-jump-badge",
    "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#td-send", "#td-workers",
    "#td-target", "#td-target-text", "#td-target-reset", "#td-close", "#td-scrim", "#td-handle", "#td-widen",
    "#np-threads-cnt", "#calico-threads-list", "#v-auto", "#v-devices", "#v-prefs", "#v-ext", "#detail", "#v-file",
    "#conn", "#rail-conn", "#login-form", "#login-token", "#login-error", "#worker-drawer",
  ]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#super-composer").appendChild(getEl("#super-input"));
  vCalico.appendChild(getEl("#super-composer"));
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const ss = new Map();
  const makeStorage = (map) => ({
    get length() { return map.size; },
    key(i) { return [...map.keys()][i] ?? null; },
    getItem(k) { return map.has(k) ? map.get(k) : null; },
    setItem(k, v) { map.set(k, String(v)); },
    removeItem(k) { map.delete(k); },
  });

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
    getElementById(id) { return walk(htmlEl, (n) => n.id === id) || null; },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes("[") && !sel.includes(",")) {
        if (sel === "#update-bar" || sel === "#unread-sep") return walk(htmlEl, (n) => n.id === sel.slice(1));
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

  const supResp = opts.superResponse || { router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], topics: [], queued: 0 };
  const ctx = {
    console,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    Math, JSON, Map, Set, WeakMap, Promise, RegExp, Array, Object, Number, String, Boolean, Error,
    URLSearchParams, Uint8Array, TextEncoder, atob, AbortController,
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    Blob: class { constructor(parts, o) { this.parts = parts; this.type = o?.type; } },
    URL: { createObjectURL: () => "blob:mock", revokeObjectURL() {} },
    crypto: { randomUUID: () => "uuid-" + (++saySeq) },
    CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    EventSource: FakeEventSource,
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    navigator: { platform: "MacIntel", userAgent: "Chrome", clipboard: { writeText: async () => {} } },
    localStorage: makeStorage(ls),
    sessionStorage: makeStorage(ss),
    document,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", reload() {} },
    history: { state: { calicoIdx: 0 }, pushState() {}, replaceState() {}, back() {} },
    get innerWidth() { return viewportWidth; },
    get innerHeight() { return viewportHeight; },
    visualViewport: { get height() { return viewportHeight; }, offsetTop: 0, addEventListener() {} },
    isSecureContext: true,
    matchMedia: (q) => ({
      matches: q === "(prefers-reduced-motion: reduce)"
        || (viewportWidth >= 1281 && q.includes("min-width: 1281px"))
        || (viewportWidth >= 1024 && q.includes("min-width: 1024px")),
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "", display: "block", transform: "none" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const arr = winListeners.get(type);
      if (arr) winListeners.set(type, arr.filter((f) => f !== fn));
    },
    dispatchEvent(ev) {
      for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev);
    },
    setTimeout(fn, delay = 0) {
      const id = timerSeq++;
      timers.set(id, { id, fn, at: fakeNow + Math.max(0, Number(delay) || 0), interval: 0 });
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, delay = 1000) {
      const id = timerSeq++;
      timers.set(id, { id, fn, at: fakeNow + Math.max(1, Number(delay) || 1000), interval: Math.max(1, Number(delay) || 1000) });
      return id;
    },
    clearInterval(id) { timers.delete(id); },
    requestAnimationFrame(fn) {
      const id = rafSeq++;
      rafQueue.push({ id, fn });
      return id;
    },
    cancelAnimationFrame(id) {
      rafQueue = rafQueue.filter((item) => item.id !== id);
    },
    fetch: async (url, init = {}) => {
      const u = String(url);
      const bodyObj = init.body ? JSON.parse(init.body) : null;
      apiCalls.push({ url: u, method: init.method || "GET", body: bodyObj });
      if (u === "/api/super/say") {
        const eid = "e" + (++saySeq);
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, entry: eid }), text: async () => JSON.stringify({ ok: true, entry: eid }) };
      }
      if (u === "/api/super" || u.startsWith("/api/super?")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => supResp, text: async () => JSON.stringify(supResp) };
      }
      if (u === "/api/state") {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, stream: "st-a", revision: 1, agents: [], shells: [], machines: [] }), text: async () => '{"ok":true,"stream":"st-a","revision":1,"agents":[],"shells":[],"machines":[]}' };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    boot, renderSuper, applyLiveSuper, sendSuper, openThreadDrawer, closeThreadDrawer,",
    "    flushPendingUnreadAnchor, isUserRecentlyActive, noteUserActive, clearUserActive,",
    "    ScrollController,",
    "    setView: (v) => { view = v; },",
    "    setBooted: (b) => { booted = !!b; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setReadCursor: (id) => { readCursorId = id; serverReadCursorId = id; },",
    "    setActiveJump: (j) => { activeJump = j; },",
    "    getState: () => ({",
    "      readCursorId, serverReadCursorId, sessionUnreadMarkerId, unreadAnchorApplied,",
    "      pendingUnreadAnchorOnVisible,",
    "      stickBottom: ScrollController.stickBottom,",
    "      progSeq: ScrollController.progSeq,",
    "      canFollowBottom: ScrollController.canFollowContentBottom(),",
    "      isMainFocused: isDesktopMainFocused(),",
    "      isDrawerFreezingMain: isDesktopDrawerFreezingMain(),",
    "    }),",
    "  };",
    "})();",
  ].join("\n");
  assert.ok(appSrc.includes(marker), "app.js must contain boot() marker");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "app.js" });
  vm.runInContext(webThreadSrc, ctx, { filename: "app-thread.js" });

  const flushMicrotasks = async (n = 8) => { for (let i = 0; i < n; i++) await Promise.resolve(); };
  const flushRAF = (limit = 16) => {
    let ran = 0;
    while (rafQueue.length && ran < limit) {
      const batch = rafQueue;
      rafQueue = [];
      for (const item of batch) {
        ran++;
        item.fn(fakeNow);
      }
    }
    return ran;
  };
  const advanceTime = async (ms) => {
    const target = fakeNow + ms;
    while (true) {
      let next = null;
      for (const t of timers.values()) {
        if (t.at <= target && (!next || t.at < next.at)) next = t;
      }
      if (!next) break;
      fakeNow = next.at;
      if (next.interval > 0) next.at += next.interval;
      else timers.delete(next.id);
      next.fn();
      await flushMicrotasks(4);
    }
    fakeNow = target;
    await flushMicrotasks(4);
  };
  const setHidden = (v) => {
    docHidden = !!v;
    document.dispatchEvent({ type: "visibilitychange" });
  };
  const setFocused = (v) => {
    focused = !!v;
    ctx.dispatchEvent({ type: focused ? "focus" : "blur" });
  };

  return {
    T: ctx.__T,
    document,
    getEl,
    scroller,
    superThread,
    vCalico,
    tdDrawer,
    flushMicrotasks,
    flushRAF,
    advanceTime,
    setHidden,
    setFocused,
    now: () => fakeNow,
    pendingRAFs: () => rafQueue.length,
    mkEntry: (n, role, text, extra = {}) => ({
      id: "e" + n,
      role,
      text,
      at: new Date(fakeNow + n * 1000).toISOString(),
      ...extra,
    }),
  };
}

async function runSuite(label, appSrc) {
  // ── 1a) Fix 51e19fa regression: normal pointerdown on scroller before RAF must NOT swallow pending unread catch-up scroll ──
  {
    const base = [];
    for (let i = 1; i <= 14; i++) {
      base.push({ id: "e" + i, role: i % 2 === 1 ? "user" : "calico", text: "msg " + i, at: "2026-12-15T08:00:00Z" });
    }
    const env = createEnv(appSrc, {
      viewportHeight: 300,
      rowHeight: 70,
      rowStep: 90,
      superResponse: { router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e14", workers: [], pending: [], topics: [] },
    });
    const { T, scroller, superThread } = env;
    T.setBooted(true);
    T.setView("calico");
    T.setReadCursor("e14");
    T.setSup({ router: { status: "idle", alive: true }, entries: base, last_read_entry_id: "e14", workers: [], pending: [], topics: [] });
    T.renderSuper({ force: true, unreadAnchor: true });
    env.flushRAF();
    const bottomBefore = scroller.scrollTop;
    assert.ok(bottomBefore > 0, label + " [1a]: initially scrolled to bottom");

    // Switch tab to hidden and deliver 6 unread replies (overflowing viewport).
    env.setHidden(true);
    const withUnread = [...base];
    for (let i = 15; i <= 20; i++) {
      withUnread.push(env.mkEntry(i, "calico", "unread reply " + i));
    }
    T.setSup({ router: { status: "idle", alive: true }, entries: withUnread, last_read_entry_id: "e14", workers: [], pending: [], topics: [] });
    T.renderSuper();
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true, label + " [1a]: hidden arrival arms pendingUnreadAnchorOnVisible");
    assert.equal(scroller.scrollTop, bottomBefore, label + " [1a]: hidden arrival does not scroll yet");

    // Return to tab -> flushPendingUnreadAnchor schedules layout batch RAF (NOT flushed yet).
    env.setHidden(false);
    assert.ok(env.pendingRAFs() > 0, label + " [1a]: visibility return queues layout batch RAF");
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true,
      label + " [1a]: pendingUnreadAnchorOnVisible must stay true until applySuperUnreadAnchorScrollNow actually scrolls");

    // User clicks inside chat scroller BEFORE the RAF fires (ordinary window-activation pointerdown).
    const seqBeforeClick = T.getState().progSeq;
    env.document.dispatchEvent({ type: "pointerdown", target: superThread });
    scroller.dispatchEvent({ type: "pointerdown", target: superThread });
    assert.equal(T.getState().progSeq, seqBeforeClick,
      label + " [1a]: ordinary pointerdown without active auto-scroll must NOT increment progSeq");
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true,
      label + " [1a]: ordinary pointerdown must NOT wipe pendingUnreadAnchorOnVisible before RAF executes");

    // Now RAF runs -> unread anchor scroll executes cleanly and THEN clears pendingUnreadAnchorOnVisible!
    env.flushRAF();
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, false,
      label + " [1a]: pendingUnreadAnchorOnVisible clears after scroll actually runs");
    const sep = env.document.querySelector("#unread-sep");
    assert.ok(sep && sep.dataset.firstUnread === "e15", label + " [1a]: #unread-sep anchored at e15");
    assert.ok(Math.abs(sep.getBoundingClientRect().top - 14) <= 2,
      label + " [1a]: catch-up scroll must land at #unread-sep (14px from top), got " + sep.getBoundingClientRect().top);

    // 1b) If clientHeight === 0 when RAF runs, pendingUnreadAnchorOnVisible MUST remain true so later layout recovery succeeds.
    T.setReadCursor("e20");
    T.renderSuper({ scrollBottom: true });
    env.flushRAF();
    env.setHidden(true);
    const withMore = [...withUnread, env.mkEntry(21, "calico", "another unread 21")];
    T.setSup({ router: { status: "idle", alive: true }, entries: withMore, last_read_entry_id: "e20", workers: [], pending: [], topics: [] });
    T.renderSuper();
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true, label + " [1b]: hidden arrival arms pending flag");
    scroller.clientHeight = 0;
    env.setHidden(false);
    env.flushRAF();
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true,
      label + " [1b]: clientHeight=0 early return must keep pendingUnreadAnchorOnVisible=true");
    scroller.clientHeight = 300;
    T.flushPendingUnreadAnchor();
    env.flushRAF();
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, false,
      label + " [1b]: once clientHeight > 0 and scroll executes, pendingUnreadAnchorOnVisible clears");

    // 1c) Contrast: when an active auto-scroll IS in flight (e.g. revealActive or activeJump), pointerdown DOES cancel it.
    const seqBeforeCancel = T.getState().progSeq;
    T.ScrollController.revealActive = true;
    scroller.dispatchEvent({ type: "pointerdown", target: superThread });
    assert.ok(T.getState().progSeq > seqBeforeCancel, label + " [1c]: pointerdown cancels active reveal scroll");
    assert.equal(T.ScrollController.revealActive, false, label + " [1c]: revealActive cleared on cancel");
  }

  // ── 2) Desktop side-by-side topic drawer open + main chat send -> SSE reply still auto-scrolls to bottom ──
  {
    const entries = [];
    for (let i = 1; i <= 14; i++) {
      entries.push({
        id: "e" + i,
        role: i % 2 === 1 ? "user" : "calico",
        text: "history message " + i,
        at: "2026-12-15T08:00:00Z",
        ...(i === 2 ? { re: { entry: "e1", who: "你", text: "history message 1" }, topic: "Demo Topic" } : {}),
        ...(i === 1 ? { topic: "Demo Topic" } : {}),
      });
    }
    const env = createEnv(appSrc, {
      viewportWidth: 1440,
      viewportHeight: 600,
      rowHeight: 70,
      rowStep: 90,
    });
    const { T, scroller, vCalico, tdDrawer } = env;
    T.setBooted(true);
    T.setView("calico");
    T.setReadCursor("e14");
    T.setSup({
      router: { status: "idle", alive: true },
      entries,
      threads: [{ root_id: "e1", latest_id: "e2", total_count: 2, entry_ids: ["e1", "e2"], parent_ids: { e2: "e1" } }],
      last_read_entry_id: "e14",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper({ force: true, unreadAnchor: true });
    env.flushRAF();

    // Open desktop side-by-side topic drawer -> initially drawer is focused, main chat is frozen.
    T.openThreadDrawer("e1", "e2", "e2", { immediate: true });
    assert.equal(env.getEl("#app").classList.contains("has-thread"), true, label + " [2]: thread drawer open");
    assert.equal(T.getState().isDrawerFreezingMain, true, label + " [2]: unfocused main chat stays frozen while drawer has focus");
    assert.equal(T.getState().canFollowBottom, false, label + " [2]: canFollowContentBottom is false while drawer has focus");

    // User clicks main chat and sends a query in main chat while drawer stays open.
    vCalico.dispatchEvent({ type: "pointerdown" });
    assert.equal(vCalico.classList.contains("is-main-focused"), true, label + " [2]: clicking main chat sets is-main-focused");
    await T.sendSuper("主对话里发的新问题", null, false);
    env.flushRAF();
    const sentId = "e501";
    const afterSendEntries = [
      ...entries,
      { id: sentId, role: "user", text: "主对话里发的新问题", at: new Date(env.now()).toISOString() },
    ];
    T.setSup({
      router: { status: "working", alive: true, turn_kind: "chat" },
      entries: afterSendEntries,
      threads: [{ root_id: "e1", latest_id: "e2", total_count: 2, entry_ids: ["e1", "e2"], parent_ids: { e2: "e1" } }],
      last_read_entry_id: sentId,
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.equal(T.getState().stickBottom, true, label + " [2]: stickBottom remains true after send while drawer is open");
    assert.equal(T.getState().canFollowBottom, true, label + " [2]: canFollowContentBottom is true when main chat is focused & sticky");

    // Advance past 4000ms forceBottomUntil so we verify sustained bottom stick, not just the 4s window!
    await env.advanceTime(8000);
    const withReply = [
      ...afterSendEntries,
      { id: "e502", role: "calico", text: "这是主对话收到 SSE 后的自动滚底回复。", at: new Date(env.now()).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true, replied: true },
      entries: withReply,
      threads: [{ root_id: "e1", latest_id: "e2", total_count: 2, entry_ids: ["e1", "e2"], parent_ids: { e2: "e1" } }],
      last_read_entry_id: sentId,
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    const distAfterReply = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    assert.ok(distAfterReply <= 2, label + " [2]: SSE reply must auto-scroll main chat to bottom with drawer open, dist=" + distAfterReply);
    assert.equal(env.document.querySelector("#unread-sep"), null,
      label + " [2]: SSE reply while focused at bottom with drawer open must NOT insert #unread-sep");

    // Contrast: if user scrolls UP in main chat (not sticky), main chat freezes and SSE reply does not yank scrollTop.
    scroller.scrollTop = 100;
    scroller.dispatchEvent({ type: "wheel", deltaY: -120 });
    scroller.dispatchEvent({ type: "scroll" });
    env.flushRAF();
    assert.equal(T.getState().stickBottom, false, label + " [2c]: scrolling up releases stickBottom");
    assert.equal(T.getState().isDrawerFreezingMain, true, label + " [2c]: non-sticky main chat freezes with drawer open");
    const scrolledUpTop = scroller.scrollTop;
    const withReply2 = [
      ...withReply,
      { id: "e503", role: "calico", text: "上翻态到达的另一条消息。", at: new Date(env.now()).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true },
      entries: withReply2,
      threads: [{ root_id: "e1", latest_id: "e2", total_count: 2, entry_ids: ["e1", "e2"], parent_ids: { e2: "e1" } }],
      last_read_entry_id: sentId,
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.ok(scroller.scrollTop <= scrolledUpTop + 5, label + " [2c]: scrolled-up main chat must NOT be yanked to bottom");

    // Clicking back into drawer clears is-main-focused.
    tdDrawer.dispatchEvent({ type: "pointerdown" });
    assert.equal(vCalico.classList.contains("is-main-focused"), false, label + " [2d]: drawer click clears is-main-focused");
  }

  // ── 3) 45s+ silent wait for active chat turn reply while visible at bottom must NOT falsely insert #unread-sep ──
  {
    const base = [
      { id: "e100", role: "user", text: "跑个长任务，出结果告诉我", at: "2026-12-15T08:59:00Z" },
    ];
    const env = createEnv(appSrc, {
      viewportWidth: 1440,
      viewportHeight: 700,
      rowHeight: 70,
      rowStep: 90,
    });
    const { T } = env;
    T.setBooted(true);
    T.setView("calico");
    T.setReadCursor("e100");
    T.noteUserActive();
    T.setSup({
      router: { status: "working", alive: true, turn_kind: "chat", replied: false },
      entries: base,
      last_read_entry_id: "e100",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper({ force: true, unreadAnchor: true });
    env.flushRAF();
    await env.advanceTime(600); // let #super-working mount after show delay
    assert.equal(env.getEl("#super-working").hidden, false, label + " [3]: #super-working mounted while waiting");

    // Sit silently for 60s (> 45s USER_ACTIVE_WINDOW_MS) with page visible, focused, and at bottom.
    await env.advanceTime(60000);
    assert.equal(T.isUserRecentlyActive(), false, label + " [3]: user activity window expired after 60s");

    // Reply arrives as turn completes (router transitions to idle/replied), even with >=2 messages (above unread dock threshold).
    const withReply = [
      ...base,
      { id: "e101", role: "calico", text: "任务跑完了，全部指标正常。", at: new Date(env.now()).toISOString() },
      { id: "e102", role: "calico", text: "详细报告已归档到结果目录。", at: new Date(env.now() + 100).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true, replied: true },
      entries: withReply,
      last_read_entry_id: "e100",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.equal(env.document.querySelector("#unread-sep"), null,
      label + " [3a]: 60s silent wait for active chat turn reply must NOT insert #unread-sep");
    assert.equal(T.getState().sessionUnreadMarkerId, "",
      label + " [3a]: sessionUnreadMarkerId must remain empty");
    assert.equal(T.getState().readCursorId, "e102",
      label + " [3a]: visible focused bottom watching advances local readCursorId immediately");

    // Follow-up metadata-only SSE 1s later (context % update, no new messages) must NOT retroactively insert #unread-sep.
    await env.advanceTime(1000);
    T.setSup({
      router: { status: "idle", alive: true, context: 38 },
      entries: withReply,
      last_read_entry_id: "e100",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.equal(env.document.querySelector("#unread-sep"), null,
      label + " [3b]: follow-up metadata SSE after turn end must NOT retroactively insert #unread-sep");

    // Unsolicited arrival while visibly watching at bottom (>45s idle, router idle) must advance readCursorId and NEVER insert #unread-sep.
    await env.advanceTime(10000);
    const withUnsolicited = [
      ...withReply,
      { id: "e103", role: "calico", text: "定时巡检提醒：磁盘水位 82%。", at: new Date(env.now()).toISOString() },
      { id: "e104", role: "calico", text: "后台汇总：其余节点均正常。", at: new Date(env.now() + 100).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true, context: 38 },
      entries: withUnsolicited,
      last_read_entry_id: "e102",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.equal(env.document.querySelector("#unread-sep"), null,
      label + " [3c]: unsolicited arrival while visibly watching at bottom must NEVER insert #unread-sep");
    assert.equal(T.getState().sessionUnreadMarkerId, "",
      label + " [3c]: sessionUnreadMarkerId stays empty while visibly watching at bottom");
    assert.equal(T.getState().readCursorId, "e104",
      label + " [3c]: visible focused bottom arrival advances local readCursorId to e104");

    // Split-screen unfocused visible window (hidden=false, focused=false) at bottom must NEVER pop #unread-sep and jump screen,
    // while still preserving readCursorId until focus + user interaction.
    await env.advanceTime(600);
    env.setFocused(false);
    const withUnfocusedReply = [
      ...withUnsolicited,
      { id: "e105", role: "calico", text: "分屏失焦但页面可见时到达的回复（一）。", at: new Date(env.now()).toISOString() },
      { id: "e106", role: "calico", text: "分屏失焦但页面可见时到达的回复（二）。", at: new Date(env.now() + 100).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true, replied: true },
      entries: withUnfocusedReply,
      last_read_entry_id: "e104",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.flushRAF();
    assert.equal(env.document.querySelector("#unread-sep"), null,
      label + " [3d]: visible unfocused window at bottom must NOT pop #unread-sep and cause jump");
    assert.equal(T.getState().readCursorId, "e104",
      label + " [3d]: unfocused window preserves readCursorId until focus + interaction");

    // Contrast: truly leaving tab (hidden=true) and returning with >=2 unreads MUST still render & anchor #unread-sep!
    env.setFocused(true);
    T.setReadCursor("e106");
    T.renderSuper({ scrollBottom: true });
    env.flushRAF();
    env.setHidden(true);
    const withAwayReply = [
      ...withUnfocusedReply,
      { id: "e107", role: "calico", text: "切走标签页期间到达（一）。", at: new Date(env.now()).toISOString() },
      { id: "e108", role: "calico", text: "切走标签页期间到达（二）。", at: new Date(env.now() + 100).toISOString() },
    ];
    T.setSup({
      router: { status: "idle", alive: true },
      entries: withAwayReply,
      last_read_entry_id: "e106",
      workers: [], pending: [], topics: [],
    });
    T.renderSuper();
    env.setHidden(false);
    env.flushRAF();
    const sepAway = env.document.querySelector("#unread-sep");
    assert.ok(sepAway && sepAway.dataset.firstUnread === "e107",
      label + " [3e]: truly leaving tab and returning with >=2 unreads must still render #unread-sep at e107");
    assert.equal(T.getState().readCursorId, "e106",
      label + " [3e]: away arrivals remain unread until user interacts/reads");
  }

  // ── 4) Live viewing edge cases: typing lock at bottom, overflow tall reply, in-viewport unread, and below-viewport history scroll ──
  {
    // 4a) Typing in #super-input at bottom (scrollLock) with >=2 arrivals must NOT pop #unread-sep into visible stream.
    const shortBase = [
      { id: "e1", role: "user", text: "在底端打字测试 1", at: "2026-12-15T08:00:00Z" },
      { id: "e2", role: "calico", text: "在底端打字测试 2", at: "2026-12-15T08:00:10Z" },
    ];
    const envA = createEnv(appSrc, { viewportWidth: 1440, viewportHeight: 700, rowHeight: 70, rowStep: 90 });
    envA.T.setBooted(true);
    envA.T.setView("calico");
    envA.T.setReadCursor("e2");
    envA.T.setSup({ router: { status: "idle", alive: true }, entries: shortBase, last_read_entry_id: "e2", workers: [], pending: [], topics: [] });
    envA.T.renderSuper({ force: true, unreadAnchor: true });
    envA.flushRAF();
    const inpA = envA.getEl("#super-input");
    inpA.value = "我正在输入回复";
    envA.document.activeElement = inpA;
    const withTwo = [
      ...shortBase,
      envA.mkEntry(3, "calico", "打字期间新消息 1"),
      envA.mkEntry(4, "calico", "打字期间新消息 2"),
    ];
    envA.T.setSup({ router: { status: "idle", alive: true }, entries: withTwo, last_read_entry_id: "e2", workers: [], pending: [], topics: [] });
    envA.T.renderSuper();
    envA.flushRAF();
    assert.equal(envA.document.querySelector("#unread-sep"), null,
      label + " [4a]: typing lock at bottom must NOT pop #unread-sep into visible stream");

    // 4b) Long overflow-protected reply followed by 2nd arrival while reading line 1 must NOT retroactively pop #unread-sep above e11.
    const tallBase = [];
    for (let i = 1; i <= 10; i++) {
      tallBase.push({ id: "e" + i, role: i % 2 === 1 ? "user" : "calico", text: "history " + i, at: "2026-12-15T08:00:00Z" });
    }
    const envB = createEnv(appSrc, { viewportWidth: 1440, viewportHeight: 320, rowHeight: 420, rowStep: 440 });
    envB.T.setBooted(true);
    envB.T.setView("calico");
    envB.T.setReadCursor("e10");
    envB.T.setSup({ router: { status: "idle", alive: true }, entries: tallBase, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envB.T.renderSuper({ force: true, unreadAnchor: true });
    envB.flushRAF();
    const withTall = [...tallBase, envB.mkEntry(11, "calico", "超长回复 e11，溢出保护停在开头")];
    envB.T.setSup({ router: { status: "idle", alive: true }, entries: withTall, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envB.T.renderSuper();
    await envB.flushMicrotasks(8);
    envB.flushRAF();
    const msg11 = envB.superThread.querySelector('.msg.assistant[data-id="e11"]');
    assert.ok(msg11, label + " [4b]: e11 rendered");
    const top11Before = msg11.getBoundingClientRect().top;
    const withFollowUp = [...withTall, envB.mkEntry(12, "calico", "紧接着到达的第二条消息 e12")];
    envB.T.setSup({ router: { status: "idle", alive: true }, entries: withFollowUp, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envB.T.renderSuper();
    await envB.flushMicrotasks(8);
    envB.flushRAF();
    assert.equal(envB.document.querySelector("#unread-sep"), null,
      label + " [4b]: follow-up arrival while reading overflow-protected e11 must NOT insert #unread-sep above e11");
    assert.equal(msg11.getBoundingClientRect().top, top11Before,
      label + " [4b]: e11 viewport top must stay 0px shifted");

    // 4c) Slightly scrolled up with first unread e11 already visible inside viewport -> 2nd arrival e12 must NOT retroactively insert #unread-sep above e11.
    const histBase = [];
    for (let i = 1; i <= 10; i++) {
      histBase.push({ id: "e" + i, role: i % 2 === 1 ? "user" : "calico", text: "msg " + i, at: "2026-12-15T08:00:00Z" });
    }
    const envC = createEnv(appSrc, { viewportWidth: 1440, viewportHeight: 360, rowHeight: 70, rowStep: 90 });
    envC.T.setBooted(true);
    envC.T.setView("calico");
    envC.T.setReadCursor("e10");
    envC.T.setSup({ router: { status: "idle", alive: true }, entries: histBase, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envC.T.renderSuper({ force: true, unreadAnchor: true });
    envC.flushRAF();
    await envC.advanceTime(2600);
    // Scroll up 60px (off-bottom), receive 1st unread e11, then scroll slightly down so e11 is visible inside viewport (still off-bottom by 50px).
    envC.scroller.scrollTop = Math.max(0, envC.scroller.scrollHeight - envC.scroller.clientHeight - 60);
    envC.scroller.dispatchEvent({ type: "wheel", deltaY: -80 });
    envC.scroller.dispatchEvent({ type: "scroll" });
    envC.flushRAF();
    const withOneOff = [...histBase, envC.mkEntry(11, "calico", "已在视口内可见的 e11")];
    envC.T.setSup({ router: { status: "idle", alive: true }, entries: withOneOff, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envC.T.renderSuper();
    envC.flushRAF();
    const msg11C = envC.superThread.querySelector('.msg.assistant[data-id="e11"]');
    // Position scroller so e11 is inside viewport (top < clientHeight) while dist > AT_BOTTOM_PX (e.g. e11 starts at y=300 in 360px viewport).
    const e11DocTop = msg11C.getBoundingClientRect().top + envC.scroller.scrollTop;
    envC.scroller.scrollTop = Math.max(0, e11DocTop - 300);
    const top11CBefore = msg11C.getBoundingClientRect().top;
    assert.ok(top11CBefore < envC.scroller.clientHeight - 2, label + " [4c]: precondition e11 is visible inside viewport");
    const withTwoOff = [...withOneOff, envC.mkEntry(12, "calico", "第二条未读 e12")];
    envC.T.setSup({ router: { status: "idle", alive: true }, entries: withTwoOff, last_read_entry_id: "e10", workers: [], pending: [], topics: [] });
    envC.T.renderSuper();
    envC.flushRAF();
    assert.equal(envC.document.querySelector("#unread-sep"), null,
      label + " [4c]: must NOT retroactively insert #unread-sep above e11 already visible inside viewport");
    assert.equal(msg11C.getBoundingClientRect().top, top11CBefore,
      label + " [4c]: visible e11 must stay 0px shifted");

    // 4d) Scrolled WAY up reading old history (e1..e4): new arrivals e13..e14 strictly below viewport insert #unread-sep below viewport with 0px shift!
    envC.T.setReadCursor("e12");
    envC.scroller.scrollTop = 0;
    envC.scroller.dispatchEvent({ type: "wheel", deltaY: -200 });
    envC.scroller.dispatchEvent({ type: "scroll" });
    envC.flushRAF();
    const msg2 = envC.superThread.querySelector('.msg.assistant[data-id="e2"]');
    const top2Before = msg2.getBoundingClientRect().top;
    const withHistoryBelow = [
      ...withTwoOff,
      envC.mkEntry(13, "calico", "视口下方远处新消息 1"),
      envC.mkEntry(14, "calico", "视口下方远处新消息 2"),
    ];
    envC.T.setSup({ router: { status: "idle", alive: true }, entries: withHistoryBelow, last_read_entry_id: "e12", workers: [], pending: [], topics: [] });
    envC.T.renderSuper();
    envC.flushRAF();
    const sepBelow = envC.document.querySelector("#unread-sep");
    assert.ok(sepBelow && sepBelow.dataset.firstUnread === "e13",
      label + " [4d]: strictly below-viewport arrivals while reading old history still place #unread-sep at e13");
    assert.ok(sepBelow.getBoundingClientRect().top >= envC.scroller.clientHeight,
      label + " [4d]: #unread-sep is strictly below current viewport");
    assert.equal(msg2.getBoundingClientRect().top, top2Before,
      label + " [4d]: reading message e2 stays 0px shifted");
  }
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, ".", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("autoscroll/unread-sep fix test failed: %v\noutput:\n%s", err, string(out))
	}
}
