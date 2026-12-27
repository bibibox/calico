package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRowAttachedInMessageSchemeA(t *testing.T) {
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
	threadJSPath := filepath.Join(tmpDir, "app-thread.js")
	if err := os.WriteFile(threadJSPath, AppThreadJS(), 0o600); err != nil {
		t.Fatalf("write app-thread.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const appCss = fs.readFileSync(process.argv[2], "utf8");
const threadSrc = fs.readFileSync(process.argv[3], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// Static CSS contract checks for Scheme A (frameless inline footnote rows, Safari/WebKit paint containment, pure-opacity reveal).
assert.ok(appCss.includes(".msg-workers") && appCss.includes(".msg-worker-row"), "CSS defines .msg-workers and .msg-worker-row");
assert.ok(/\.msg-worker-row\s*\{[^}]*border:\s*0;[^}]*background:\s*transparent;[^}]*box-shadow:\s*none;/m.test(appCss), "Scheme A row is frameless with zero background and zero shadow");
assert.ok(/\.msg-worker-row\s+\.wk-ind\s*\{[^}]*contain:\s*layout style paint;/m.test(appCss), ".msg-worker-row .wk-ind isolates spinner paint");
assert.ok(appCss.includes(".msg-workers + :is(.decision-wrap, .reply-opts)"), "spacing between .msg-workers and decision options present");
assert.ok(appCss.includes(".msg-workers + :is(.reply-receipt, .reply-receipt-wrap, .inplace-receipts)"), "spacing between .msg-workers and receipt blocks present");

function createEnv() {
  let fakeNow = Date.parse("2026-12-07T08:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docListeners = new Map();
  const openedWorkers = [];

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
  function matchesSimple(node, sel, scopeRoot = null) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(":hover")) continue;
      if (part.startsWith(":scope >")) {
        const sub = part.slice(8).trim();
        if (node.parentElement === scopeRoot && matchesSimple(node, sub, scopeRoot)) return true;
        continue;
      }
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1], scopeRoot) && node.parentElement && matchesSimple(node.parentElement, parts[0], scopeRoot)) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1], scopeRoot)) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti], scopeRoot)) ti--; cur = cur.parentElement; }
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
  function setParent(child, parent) {
    Object.defineProperty(child, "parentElement", { value: parent, writable: true, configurable: true, enumerable: false });
    Object.defineProperty(child, "parentNode", { value: parent, writable: true, configurable: true, enumerable: false });
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [],
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 160); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get nextElementSibling() { return el.nextSibling; },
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
        setParent(child, el);
        el.children.push(child);
        return child;
      },
      append(...nodes) {
        for (const n of nodes) if (n && typeof n === "object") el.appendChild(n);
      },
      prepend(...nodes) {
        for (let i = nodes.length - 1; i >= 0; i--) {
          const n = nodes[i];
          if (n && typeof n === "object") el.insertBefore(n, el.firstChild);
        }
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        setParent(child, el);
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); setParent(child, null); }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        setParent(next, el);
        setParent(old, null);
        el.children[idx] = next;
        return old;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      setAttribute(k, v) {
        const val = String(v ?? "");
        attrs.set(k, val);
        if (k === "id") el.id = val;
        if (k === "class") el.className = val;
        if (k === "title") el.title = val;
        if (k === "href") el.href = val;
        if (k === "hidden") el.hidden = true;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = val;
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id || null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) {
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return true;
        }
        return attrs.has(k);
      },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        if (k === "title") el.title = "";
        if (k === "href") el.href = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      dispatch(type, ev = {}) {
        const e = {
          type,
          target: ev.target || el,
          currentTarget: el,
          button: 0,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector(s) { return walk(el, (n) => matchesSimple(n, s, el)); },
      querySelectorAll(s) { return collect(el, (n) => matchesSimple(n, s, el)); },
      closest(s) { let cur = el; while (cur) { if (matchesSimple(cur, s)) return cur; cur = cur.parentElement; } return null; },
      matches(s) { return matchesSimple(el, s); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() { doc.activeElement = el; },
      blur() { if (doc.activeElement === el) doc.activeElement = null; },
      scrollTo(o) { if (typeof o === "object" && o && typeof o.top === "number") el.scrollTop = o.top; },
      scrollIntoView() {},
      getBoundingClientRect() { return { top: 100, bottom: 200, left: 0, right: 600, width: 600, height: 100 }; },
      getAnimations() { return []; },
    };
    setParent(el, null);
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), {
      value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + (el._className ? "." + el._className : "") + ">",
      enumerable: false,
      configurable: true,
    });
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const root = makeEl("root", "HTML");
  const body = makeEl("body", "BODY");
  root.appendChild(body);
  const getEl = (sel) => {
    const key = String(sel || "").trim();
    const m = /^#([a-zA-Z0-9_-]+)$/.exec(key);
    if (m) {
      const id = m[1];
      if (!els.has(id)) {
        const tag = id.includes("input") ? "TEXTAREA" : id.includes("btn") ? "BUTTON" : "DIV";
        const e = makeEl(id, tag);
        els.set(id, e);
        body.appendChild(e);
      }
      return els.get(id);
    }
    const found = body.querySelector(key);
    if (found) return found;
    if (!els.has(key)) {
      const tag = /\bbutton\b/i.test(key) ? "BUTTON" : /\binput\b/i.test(key) ? "INPUT" : "DIV";
      const e = makeEl("", tag);
      els.set(key, e);
    }
    return els.get(key);
  };

  const appEl = getEl("#app");
  const vCalico = getEl("#v-calico");
  appEl.appendChild(vCalico);
  const scroller = makeEl("super-scroller", "DIV");
  scroller.className = "viewer chatbg";
  vCalico.appendChild(scroller);
  const superThread = makeEl("super-thread", "DIV");
  superThread.className = "thread";
  els.set("super-thread", superThread);
  scroller.appendChild(superThread);
  const superWorking = makeEl("super-working", "DIV");
  superWorking.hidden = true;
  els.set("super-working", superWorking);
  scroller.appendChild(superWorking);

  const tdDrawer = getEl("#thread-drawer");
  tdDrawer.hidden = true;
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  const tdWorkers = getEl("#td-workers");
  const tdTitle = getEl("#td-title");
  const tdMeta = getEl("#td-meta");
  const tdComposer = getEl("#td-composer");
  const tdInput = getEl("#td-input");
  const tdSend = getEl("#td-send");
  const tdTargetText = getEl("#td-target-text");
  const tdTargetReset = getEl("#td-target-reset");
  const tdHint = getEl("#td-hint");
  tdDrawer.appendChild(tdTitle);
  tdDrawer.appendChild(tdMeta);
  tdDrawer.appendChild(tdWorkers);
  tdDrawer.appendChild(tdBody);
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdComposer);
  tdComposer.appendChild(tdInput);
  tdComposer.appendChild(tdSend);

  const doc = {
    documentElement: root,
    body,
    head: makeEl("head", "HEAD"),
    hidden: false,
    activeElement: null,
    title: "Calico",
    querySelector: (s) => getEl(s),
    querySelectorAll: (s) => body.querySelectorAll(s),
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createDocumentFragment: () => makeEl("", "FRAGMENT"),
    createTextNode: (t) => { const n = makeEl("", "#TEXT"); n.nodeType = 3; n._textOnly = String(t ?? ""); return n; },
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = docListeners.get(t); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
  };

  const ls = new Map();
  const ctx = {
    console, Math, Date, JSON, RegExp, Error, TypeError, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, Promise, Symbol,
    URL, URLSearchParams, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite, AbortController,
    navigator: { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
    history: { replaceState() {}, pushState() {}, state: null },
    document: doc,
    CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => true },
    innerWidth: 1440,
    innerHeight: 900,
    devicePixelRatio: 2,
    localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    performance: { now: () => fakeNow },
    setTimeout: (fn) => { const id = timerSeq++; timers.set(id, fn); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval: () => {},
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((x) => x.id !== id); },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { close() {} addEventListener() {} },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: function() {},
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    getComputedStyle: () => ({ getPropertyValue: () => "", overflowY: "auto", fontSize: "15px", lineHeight: "26px" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, entries: [], workers: [], sessions: [] }) }),
    __openedWorkers: openedWorkers,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  const __origOpenWorkerDrawer = openWorkerDrawer;",
    "  openWorkerDrawer = function(opts) { globalThis.__openedWorkers.push({ worker: opts?.worker || '', paneId: opts?.paneId || '', histId: opts?.histId || '', fromThreadRoot: opts?.fromThreadRoot || '', hasReturnTo: !!opts?.returnTo }); return __origOpenWorkerDrawer(opts); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setState: (s) => { state = { agents: [], shells: [], machines: [], ...s }; },",
    "    setHist: (h) => { hist = h || []; },",
    "    renderSuper: (o) => renderSuper(o),",
    "    blockedAskPendingItems, flushLiveUpdates,",
    "    expandPending: () => { pendingOpen = true; renderPendingBar(); },",
    "    t: CalicoI18n.t,",
    "    openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "    syncThreadDrawer: (o) => syncThreadDrawer(o),",
    "    extractWorkerTargetFromEl: (el) => extractWorkerTargetFromEl(el),",
    "    computeSuperAttachedSpawns: (entries, info, wmap) => computeSuperAttachedSpawns(entries, info, wmap),",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
  vm.runInContext(threadSrc, ctx, { filename: "web/app-thread.js" });

  return { T: ctx.__T, getEl, superThread, tdList, openedWorkers };
}

// ─── Test 1: Spawn-then-Reply & Reply-then-Spawn single worker mount inline and deduplicate standalone rows ───
{
  const E = createEnv();
  E.T.setView("calico");
  E.T.setState({
    agents: [
      { pane_id: "w1:p1", name: "wk-before", kind: "codex", status: "working", is_agent: true },
      { pane_id: "w1:p2", name: "wk-after", kind: "codex", status: "working", is_agent: true },
    ],
  });
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-before", label: "先派后回任务", kind: "codex", status: "working", pane_id: "w1:p1", topic: "主题A", origin_entry: "u1" },
      { name: "wk-after", label: "先回后派任务", kind: "codex", status: "working", pane_id: "w1:p2", topic: "主题B", origin_entry: "u2" },
    ],
    topics: [
      { root_id: "u1", latest_id: "c1", topic: "主题A", total_count: 2, entry_ids: ["u1", "c1"], parent_ids: { c1: "u1" } },
      { root_id: "u2", latest_id: "c2", topic: "主题B", total_count: 2, entry_ids: ["u2", "c2"], parent_ids: { c2: "u2" } },
    ],
    entries: [
      { id: "u1", role: "user", text: "帮我查一下 A", topic: "主题A", at: "2026-12-07T07:50:00Z" },
      { id: "sp1", role: "event", tone: "spawn", ref: "wk-before", topic: "主题A", text: "派出 wk-before", at: "2026-12-07T07:50:02Z" },
      { id: "c1", role: "calico", text: "收到，已安排排查 A。", topic: "主题A", re: { entry: "u1", who: "你", text: "帮我查一下 A" }, at: "2026-12-07T07:50:03Z" },
      { id: "u2", role: "user", text: "顺便也看一下 B", topic: "主题B", at: "2026-12-07T07:51:00Z" },
      { id: "c2", role: "calico", text: "好，马上起一路看 B。", topic: "主题B", re: { entry: "u2", who: "你", text: "顺便也看一下 B" }, at: "2026-12-07T07:51:02Z" },
      { id: "sp2", role: "event", tone: "spawn", ref: "wk-after", topic: "主题B", text: "派出 wk-after", at: "2026-12-07T07:51:04Z" },
    ],
  });
  E.T.renderSuper({ force: true });

  const standaloneRows = E.superThread.querySelectorAll(".event.is-dispatch");
  assert.equal(standaloneRows.length, 0, "paired spawn-then-reply and reply-then-spawn must hide duplicate standalone dispatch rows");

  const msgC1 = E.superThread.querySelector('.msg.assistant[data-id="c1"]');
  const msgC2 = E.superThread.querySelector('.msg.assistant[data-id="c2"]');
  assert.equal(!!msgC1, true, "c1 rendered");
  assert.equal(!!msgC2, true, "c2 rendered");

  const c1Rows = msgC1.querySelectorAll(".msg-workers > .msg-worker-row");
  const c2Rows = msgC2.querySelectorAll(".msg-workers > .msg-worker-row");
  assert.equal(c1Rows.length, 1, "c1 has 1 attached worker row");
  assert.equal(c1Rows[0].dataset.ref, "wk-before", "c1 attached wk-before");
  assert.equal(c1Rows[0].dataset.id, "sp1", "c1 preserves spawn entry id");
  assert.equal(c1Rows[0].dataset.openWorker, "wk-before", "c1 row has data-open-worker");
  assert.equal(c1Rows[0].getAttribute("href"), "#/p/w1%3Ap1", "c1 row links to live pane");
  assert.equal(c1Rows[0].querySelector(".dl-label").textContent, "先派后回任务");
  assert.equal(c1Rows[0].querySelector(".dl-state").textContent, "进行中");

  assert.equal(c2Rows.length, 1, "c2 has 1 attached worker row");
  assert.equal(c2Rows[0].dataset.ref, "wk-after", "c2 attached wk-after");
  assert.equal(c2Rows[0].dataset.id, "sp2", "c2 preserves spawn entry id");
  assert.equal(c2Rows[0].getAttribute("href"), "#/p/w1%3Ap2", "c2 row links to live pane");

  // Incremental reply-then-spawn arrival: reply arrives first, then spawn lands 1s later -> patches .msg-workers into existing message without rebuilding <p>.
  const msgC2PBefore = msgC2.querySelector("p");
  assert.equal(!!msgC2PBefore, true, "c2 has prose paragraph");
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-before", label: "先派后回任务", kind: "codex", status: "working", pane_id: "w1:p1", topic: "主题A", origin_entry: "u1" },
      { name: "wk-after", label: "先回后派任务", kind: "codex", status: "working", pane_id: "w1:p2", topic: "主题B", origin_entry: "u2" },
      { name: "wk-after-2", label: "追加第二路", kind: "codex", status: "working", pane_id: "w1:p3", topic: "主题B", origin_entry: "u2" },
    ],
    topics: [
      { root_id: "u1", latest_id: "c1", topic: "主题A", total_count: 2, entry_ids: ["u1", "c1"], parent_ids: { c1: "u1" } },
      { root_id: "u2", latest_id: "c2", topic: "主题B", total_count: 2, entry_ids: ["u2", "c2"], parent_ids: { c2: "u2" } },
    ],
    entries: [
      { id: "u1", role: "user", text: "帮我查一下 A", topic: "主题A", at: "2026-12-07T07:50:00Z" },
      { id: "sp1", role: "event", tone: "spawn", ref: "wk-before", topic: "主题A", text: "派出 wk-before", at: "2026-12-07T07:50:02Z" },
      { id: "c1", role: "calico", text: "收到，已安排排查 A。", topic: "主题A", re: { entry: "u1", who: "你", text: "帮我查一下 A" }, at: "2026-12-07T07:50:03Z" },
      { id: "u2", role: "user", text: "顺便也看一下 B", topic: "主题B", at: "2026-12-07T07:51:00Z" },
      { id: "c2", role: "calico", text: "好，马上起一路看 B。", topic: "主题B", re: { entry: "u2", who: "你", text: "顺便也看一下 B" }, at: "2026-12-07T07:51:02Z" },
      { id: "sp2", role: "event", tone: "spawn", ref: "wk-after", topic: "主题B", text: "派出 wk-after", at: "2026-12-07T07:51:04Z" },
      { id: "sp3", role: "event", tone: "spawn", ref: "wk-after-2", topic: "主题B", text: "派出 wk-after-2", at: "2026-12-07T07:51:07Z" },
    ],
  });
  E.T.renderSuper();
  const msgC2After = E.superThread.querySelector('.msg.assistant[data-id="c2"]');
  assert.equal(msgC2After === msgC2, true, "c2 .msg.assistant element preserved in place");
  assert.equal(msgC2After.querySelector("p") === msgC2PBefore, true, "c2 prose <p> never rebuilt when second worker attaches");
  const c2RowsNow = msgC2After.querySelectorAll(".msg-workers > .msg-worker-row");
  assert.equal(c2RowsNow.length, 2, "c2 now stacks 2 workers in spawn order");
  assert.equal(c2RowsNow[0].dataset.ref, "wk-after");
  assert.equal(c2RowsNow[1].dataset.ref, "wk-after-2");
}

// ─── Test 2: Single reply dispatching 3 workers + mixed layout order (prose -> .msg-workers -> decision options -> .msg-acts -> in-place comment rail) ───
{
  const E = createEnv();
  E.T.setView("calico");
  E.T.setState({
    agents: [
      { pane_id: "w2:p1", name: "wk-m1", kind: "codex", status: "working", is_agent: true },
      { pane_id: "w2:p3", name: "wk-m3", kind: "codex", status: "blocked", is_agent: true },
    ],
    todo: [{ id: "ask:w2:p3", kind: "ask", pane_id: "w2:p3", name: "wk-m3" }],
  });
  E.T.setHist([
    { id: "h-m2", name: "wk-m2", kind: "codex", label: "第二路已完成", ended_at: "2026-12-07T07:55:00Z" },
  ]);
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-m1", label: "第一路进行中", kind: "codex", status: "working", pane_id: "w2:p1", topic: "三路并推" },
      { name: "wk-m2", label: "第二路已完成", kind: "codex", status: "done", ended: true, topic: "三路并推" },
      { name: "wk-m3", label: "第三路待确认", kind: "codex", status: "blocked", pane_id: "w2:p3", topic: "三路并推" },
    ],
    topics: [{ root_id: "u10", latest_id: "u11", topic: "三路并推", total_count: 3,
      entry_ids: ["u10", "c10", "u11"], parent_ids: { c10: "u10", u11: "c10" }, has_in_place: true }],
    entries: [
      { id: "u10", role: "user", text: "三件事一块办了", topic: "三路并推", at: "2026-12-07T07:54:00Z" },
      { id: "sp10", role: "event", tone: "spawn", ref: "wk-m1", topic: "三路并推", text: "派出 wk-m1", at: "2026-12-07T07:54:02Z" },
      { id: "sp11", role: "event", tone: "spawn", ref: "wk-m2", topic: "三路并推", text: "派出 wk-m2", at: "2026-12-07T07:54:03Z" },
      { id: "sp12", role: "event", tone: "spawn", ref: "wk-m3", topic: "三路并推", text: "派出 wk-m3", at: "2026-12-07T07:54:04Z" },
      {
        id: "c10",
        role: "calico",
        text: "已拆成 3 路同时推进，顺便确认下要不要合并补丁？",
        topic: "三路并推",
        re: { entry: "u10", who: "你", text: "三件事一块办了" },
        options: ["顺手落地", "只看根因"],
        at: "2026-12-07T07:54:05Z",
      },
      {
        id: "u11",
        role: "user",
        text: "先只看根因",
        in_place: true,
        re: { entry: "c10", who: "Calico", text: "已拆成 3 路" },
        at: "2026-12-07T07:54:30Z",
      },
    ],
    pending: [{ id: "c10", options: ["顺手落地", "只看根因"] }],
    hasPending: true,
  });
  E.T.renderSuper({ force: true });

  assert.equal(E.superThread.querySelectorAll(".event.is-dispatch").length, 0, "all 3 spawns deduplicated from standalone stream");
  const msgC10 = E.superThread.querySelector('.msg.assistant[data-id="c10"]');
  assert.equal(!!msgC10, true, "c10 rendered");
  const rows = msgC10.querySelectorAll(".msg-workers > .msg-worker-row");
  assert.equal(rows.length, 3, "all 3 workers stacked in .msg-workers");
  assert.equal(rows[0].dataset.ref, "wk-m1");
  assert.equal(rows[0].classList.contains("state-running"), true);
  assert.equal(rows[1].dataset.ref, "wk-m2");
  assert.equal(rows[1].classList.contains("state-done"), true);
  assert.equal(rows[2].dataset.ref, "wk-m3");
  assert.equal(rows[2].classList.contains("state-blocked"), true);
  assert.equal(rows[2].querySelector(".dl-state").textContent, "等你确认");

  // Verify strict vertical order inside .msg.assistant: <p> -> .msg-workers -> decision/options -> .msg-acts -> .inplace-receipts (comment rail sits below the action bar)
  const kids = msgC10.children;
  const idxP = kids.findIndex((el) => el.tagName === "P");
  const idxWk = kids.findIndex((el) => el.classList.contains("msg-workers"));
  const idxDec = kids.findIndex((el) => el.classList.contains("decision-wrap") || el.classList.contains("reply-opts") || el.classList.contains("reply-receipt") || el.classList.contains("reply-receipt-wrap"));
  const idxInPlace = kids.findIndex((el) => el.classList.contains("inplace-receipts"));
  const idxActs = kids.findIndex((el) => el.classList.contains("msg-acts"));
  assert.equal(idxP >= 0 && idxWk > idxP, true, ".msg-workers comes below prose <p>");
  assert.equal(idxDec > idxWk, true, "decision options come below .msg-workers");
  assert.equal(idxInPlace > idxWk, true, "in-place receipts come below .msg-workers");
  assert.equal(idxActs > idxWk, true, ".msg-acts comes below .msg-workers");
  assert.equal(idxActs > idxDec, true, ".msg-acts comes below decision options");
  assert.equal(idxInPlace > idxActs, true, "in-place comment rail comes below .msg-acts");
}

// ─── Test 3: Silent dispatch fallbacks (timer, different topic, user boundary, >60s gap, worker-report reply, answered decision card, quota-switch) ───
{
  const E = createEnv();
  E.T.setView("calico");
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-timer", label: "定时例检", kind: "codex", status: "working", topic: "定时例检" },
      { name: "wk-diff-tp", label: "异话题静默单", kind: "codex", status: "working", topic: "话题Y" },
      { name: "wk-far", label: "超窗静默单", kind: "codex", status: "done", ended: true, topic: "话题X" },
      { name: "wk-selfrep", label: "完结汇报不反挂", kind: "codex", status: "done", ended: true, topic: "话题R" },
      { name: "wk-postpick", label: "拍板后静默派单", kind: "codex", status: "working", topic: "话题P", origin_entry: "c-card" },
      { name: "wk-quota", label: "切额不吸收", kind: "codex", status: "working" },
    ],
    entries: [
      // (a) Pure timer dispatch with no reply
      { id: "sp-timer", role: "event", tone: "spawn", ref: "wk-timer", topic: "定时例检", text: "派出 wk-timer", at: "2026-12-07T07:00:00Z" },
      // (b) Different topic adjacent (only 2s apart!)
      { id: "c-x", role: "calico", text: "这是话题 X 的回复", topic: "话题X", at: "2026-12-07T07:10:00Z" },
      { id: "sp-diff", role: "event", tone: "spawn", ref: "wk-diff-tp", topic: "话题Y", text: "派出 wk-diff-tp", at: "2026-12-07T07:10:02Z" },
      // (c) >60s gap on same topic
      { id: "sp-far", role: "event", tone: "spawn", ref: "wk-far", topic: "话题X", text: "派出 wk-far", at: "2026-12-07T07:12:00Z" },
      { id: "c-far", role: "calico", text: "两分钟后话题 X 新回复", topic: "话题X", at: "2026-12-07T07:14:30Z" },
      // (d) Fast worker completes and reports back within 15s: spawn must NOT attach to its own completion report!
      { id: "u-r", role: "user", text: "帮我跑下 R", topic: "话题R", at: "2026-12-07T07:20:00Z" },
      { id: "sp-r", role: "event", tone: "spawn", ref: "wk-selfrep", topic: "话题R", text: "派出 wk-selfrep", at: "2026-12-07T07:20:02Z" },
      { id: "ev-rep", role: "event", tone: "done", ref: "wk-selfrep", topic: "话题R", kind: "worker_report", hidden: true, text: "wk-selfrep 回报：已完成。", at: "2026-12-07T07:20:10Z" },
      { id: "c-rep", role: "calico", text: "R 已经跑完了。", topic: "话题R", re: { entry: "ev-rep", worker: "wk-selfrep", who: "wk-selfrep", text: "已完成。" }, at: "2026-12-07T07:20:12Z" },
      // (e) Answered decision card followed by silent spawn (pick.at <= sp.at): must NOT attach backward onto old card!
      { id: "c-card", role: "calico", text: "要不要直接执行？", topic: "话题P", options: ["执行", "取消"], pick: { state: "picked", text: "执行", at: "2026-12-07T07:30:10Z" }, at: "2026-12-07T07:30:00Z" },
      { id: "sp-postpick", role: "event", tone: "spawn", ref: "wk-postpick", topic: "话题P", text: "派出 wk-postpick", at: "2026-12-07T07:30:14Z" },
      // (f) quota-switch synthetic notice must not absorb local spawn
      { id: "c-qs", role: "calico", tone: "quota-switch", text: "已切换备用引擎", at: "2026-12-07T07:40:00Z" },
      { id: "sp-qs", role: "event", tone: "spawn", ref: "wk-quota", text: "派出 wk-quota", at: "2026-12-07T07:40:02Z" },
    ],
  });
  E.T.renderSuper({ force: true });

  const standaloneIds = E.superThread.querySelectorAll(".event.is-dispatch").map((el) => el.dataset.id);
  assert.deepEqual(
    standaloneIds,
    ["sp-timer", "sp-diff", "sp-far", "sp-r", "sp-postpick", "sp-qs"],
    "all 6 silent / cross-topic / post-pick / report-only spawns remain standalone .event.is-dispatch rows"
  );
  assert.equal(E.superThread.querySelectorAll(".msg-worker-row").length, 0, "zero false inline attachments");
}

// ─── Test 4: Live status transitions without DOM rebuild/flicker, identical click targets, AND Thread Drawer parity ───
{
  const E = createEnv();
  E.T.setView("calico");
  E.T.setState({
    agents: [
      { pane_id: "w4:p1", name: "wk-live-sync", kind: "codex", status: "working", is_agent: true },
    ],
  });
  const baseEntries = [
    { id: "u40", role: "user", text: "排查同步状态", topic: "同步验证", at: "2026-12-07T07:56:00Z" },
    { id: "sp40", role: "event", tone: "spawn", ref: "wk-live-sync", topic: "同步验证", text: "派出 wk-live-sync", at: "2026-12-07T07:56:01Z" },
    { id: "c40", role: "calico", text: "已派出同步验证任务。", topic: "同步验证", re: { entry: "u40", who: "你", text: "排查同步状态" }, options: ["确认", "取消"], at: "2026-12-07T07:56:02Z" },
  ];
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-live-sync", label: "状态同步任务", kind: "codex", status: "working", pane_id: "w4:p1", topic: "同步验证", origin_entry: "u40" },
    ],
    entries: baseEntries,
    topics: [{ root_id: "u40", latest_id: "c40", topic: "同步验证", total_count: 2,
      latest_at: baseEntries[2].at, latest_role: "calico", entry_ids: ["u40", "c40"], parent_ids: { c40: "u40" } }],
  });
  E.T.renderSuper({ force: true });

  const mainMsg = E.superThread.querySelector('.msg.assistant[data-id="c40"]');
  const mainP = mainMsg.querySelector("p");
  const mainRow = mainMsg.querySelector('.msg-worker-row[data-ref="wk-live-sync"]');
  assert.equal(!!mainRow, true, "main chat inline worker row mounted");
  assert.equal(mainRow.classList.contains("state-running"), true);
  assert.equal(mainRow.querySelector(".dl-state").textContent, "进行中");

  // Open Thread Drawer on the same thread and verify inline worker row renders above decision options
  E.T.openThreadDrawer("u40", "c40", "c40", { immediate: true });
  const tdCalico = E.tdList.querySelector('.td-node[data-entry-id="c40"] .td-text');
  assert.equal(!!tdCalico, true, "thread drawer renders c40");
  const tdRow = tdCalico.querySelector('.msg-worker-row[data-ref="wk-live-sync"]');
  assert.equal(!!tdRow, true, "thread drawer renders attached .msg-worker-row inside c40");
  assert.equal(tdRow.classList.contains("state-running"), true);
  const tdIdxWk = tdCalico.children.findIndex((el) => el.classList.contains("msg-workers"));
  const tdIdxDec = tdCalico.children.findIndex((el) => el.classList.contains("decision-wrap") || el.classList.contains("reply-opts"));
  assert.equal(tdIdxWk >= 0 && tdIdxDec > tdIdxWk, true, "thread drawer places .msg-workers above decision options");

  // Live transition 1: running -> blocked (both main chat & thread drawer update in place with ZERO node rebuild!)
  E.T.setState({
    agents: [
      { pane_id: "w4:p1", name: "wk-live-sync", kind: "codex", status: "blocked", is_agent: true },
    ],
    todo: [{ id: "ask:w4:p1", kind: "ask", pane_id: "w4:p1", name: "wk-live-sync" }],
  });
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-live-sync", label: "状态同步任务", kind: "codex", status: "blocked", pane_id: "w4:p1", topic: "同步验证", origin_entry: "u40" },
    ],
    entries: baseEntries,
    topics: [{ root_id: "u40", latest_id: "c40", topic: "同步验证", total_count: 2,
      latest_at: baseEntries[2].at, latest_role: "calico", entry_ids: ["u40", "c40"], parent_ids: { c40: "u40" } }],
  });
  E.T.renderSuper();
  const mainRowBlocked = E.superThread.querySelector('.msg.assistant[data-id="c40"] .msg-worker-row[data-ref="wk-live-sync"]');
  const tdRowBlocked = E.tdList.querySelector('.td-node[data-entry-id="c40"] .msg-worker-row[data-ref="wk-live-sync"]');
  assert.equal(mainRowBlocked === mainRow, true, "main chat .msg-worker-row updated in place (no flicker)");
  assert.equal(E.superThread.querySelector('.msg.assistant[data-id="c40"] p') === mainP, true, "main chat prose <p> untouched");
  assert.equal(mainRowBlocked.classList.contains("state-blocked"), true);
  assert.equal(mainRowBlocked.querySelector(".dl-state").textContent, "等你确认");
  assert.equal(tdRowBlocked === tdRow, true, "thread drawer .msg-worker-row updated in place (no flicker)");
  assert.equal(tdRowBlocked.classList.contains("state-blocked"), true);
  assert.equal(tdRowBlocked.querySelector(".dl-state").textContent, "等你确认");

  // The menu can disappear and return while herdr still says blocked: the Hub's queue decides.
  const blockedAgent = { pane_id: "w4:p1", name: "wk-live-sync", kind: "codex", status: "blocked", is_agent: true };
  E.T.setState({ agents: [blockedAgent], todo: [] });
  E.T.renderSuper();
  assert.equal(E.T.blockedAskPendingItems().length, 0);
  for (const row of [mainRow, tdRow]) {
    assert.equal(row.querySelector(".dl-state").textContent, "待查看");
    assert.equal(row.getAttribute("href"), "#/p/w4%3Ap1");
  }

  const approval = { id: "dlg-format", question: "Choose a format", choices: [{ label: "Compact" }, { label: "Detailed" }] };
  E.T.setState({ agents: [blockedAgent], todo: [{ id: "ask:w4:p1", kind: "ask", pane_id: "w4:p1", name: "wk-live-sync", ask: approval }] });
  E.T.renderSuper();
  E.T.expandPending();
  assert.equal(E.T.blockedAskPendingItems().length, 1);
  assert.equal(E.getEl("#pending-list").querySelector('[data-choice="0"]').textContent, "Compact");
  for (const row of [mainRow, tdRow]) {
    assert.equal(row.querySelector(".dl-state").textContent, E.T.t("dispatch.blocked"));
  }
  // What it waits for changes, its status doesn't: the rows and the drawer's chip follow.
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-live-sync", label: "状态同步任务", kind: "codex", status: "blocked", pane_id: "w4:p1", topic: "同步验证", origin_entry: "u40" }],
    entries: baseEntries,
    topics: [{ root_id: "u40", latest_id: "c40", topic: "同步验证", total_count: 2, worker_links: { "wk-live-sync": { owns: true } },
      latest_at: baseEntries[2].at, latest_role: "calico", entry_ids: ["u40", "c40"], parent_ids: { c40: "u40" } }],
  });
  for (const [kind, said, dot] of [["router", "等 Calico 处理", "dot blocked is-router"], ["quota", "额度已满", "dot blocked is-quota"], ["", "等你确认", "dot blocked"]]) {
    E.T.setState({ agents: [{ ...blockedAgent, blocked_kind: kind }], todo: [{ id: "ask:w4:p1", kind: "ask", pane_id: "w4:p1", name: "wk-live-sync", ask: approval }] });
    E.T.renderSuper();
    assert.deepEqual([mainRow, tdRow].map((row) => row.querySelector(".dl-state").textContent), [said, said]);
    assert.equal(E.getEl("#td-workers").innerHTML.match(/class="(dot[^"]*)"/)?.[1], dot);
  }

  // Live transition 2: blocked -> ended error (even after pane disappears and hist lands)
  E.T.setState({ agents: [] });
  E.T.setHist([{ id: "h-sync-err", name: "wk-live-sync", kind: "codex", ended_at: "2026-12-07T07:57:00Z" }]);
  E.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-live-sync", label: "状态同步任务", kind: "codex", status: "failed", ended: true, topic: "同步验证", origin_entry: "u40" },
    ],
    entries: baseEntries,
    topics: [{ root_id: "u40", latest_id: "c40", topic: "同步验证", total_count: 2,
      latest_at: baseEntries[2].at, latest_role: "calico", entry_ids: ["u40", "c40"], parent_ids: { c40: "u40" } }],
  });
  E.T.renderSuper();
  const mainRowErr = E.superThread.querySelector('.msg.assistant[data-id="c40"] .msg-worker-row[data-ref="wk-live-sync"]');
  assert.equal(mainRowErr === mainRow, true, "main chat row still same DOM element on ended error");
  assert.equal(mainRowErr.classList.contains("state-error"), true);
  assert.equal(mainRowErr.querySelector(".dl-state").textContent, "出错");
  assert.equal(mainRowErr.getAttribute("href"), "#/h/h-sync-err", "href upgraded to archive link in place");

  // Click verification in main chat AND thread drawer (identical worker drawer open behavior, including pruned hist worker)
  E.T.setSup({ router: { status: "idle", alive: true }, workers: [], entries: baseEntries,
    topics: [{ root_id: "u40", latest_id: "c40", topic: "同步验证", total_count: 2,
      latest_at: baseEntries[2].at, latest_role: "calico", entry_ids: ["u40", "c40"], parent_ids: { c40: "u40" } }],
  });
  E.T.renderSuper();
  const mainRowHist = E.superThread.querySelector('.msg.assistant[data-id="c40"] .msg-worker-row[data-ref="wk-live-sync"]');
  const targetMain = E.T.extractWorkerTargetFromEl(mainRowHist);
  assert.deepEqual({ ...targetMain }, { worker: "wk-live-sync", paneId: "", histId: "h-sync-err" }, "pruned historical inline row resolves exact worker+hist target");

  E.superThread.dispatch("click", { target: mainRowHist.querySelector(".dl-label") });
  assert.equal(E.openedWorkers.length, 1, "clicking main chat inline row opens worker drawer");
  assert.equal(E.openedWorkers[0].worker, "wk-live-sync");
  assert.equal(E.openedWorkers[0].histId, "h-sync-err");

  // Re-open thread drawer (since opening worker drawer above closed it) and click inline row inside thread drawer
  E.T.openThreadDrawer("u40", "c40", "c40", { immediate: true });
  const tdRowHist = E.tdList.querySelector('.td-node[data-entry-id="c40"] .msg-worker-row[data-ref="wk-live-sync"]');
  E.tdList.dispatch("click", { target: tdRowHist.querySelector(".dl-label") });
  assert.equal(E.openedWorkers.length, 2, "clicking thread drawer inline row opens worker drawer");
  assert.equal(E.openedWorkers[1].worker, "wk-live-sync");
  assert.equal(E.openedWorkers[1].histId, "h-sync-err");
  assert.equal(E.openedWorkers[1].fromThreadRoot, "u40", "thread drawer click preserves fromThreadRoot");
  assert.equal(E.openedWorkers[1].hasReturnTo, true, "thread drawer click preserves returnTo stack");
}

console.log("OK: Scheme A inline worker rows (pairing, stacking, silent fallback, flicker-free live sync, thread drawer & click parity) passed");
`

	out, err := runNodeScript(t, ".", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("Scheme A inline worker row test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}

func TestWorkerStoppedVsDoneAndErrorStatus(t *testing.T) {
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

// 1. Static CSS & i18n contracts: monochrome 1px hollow ring, zero shadow, zero danger red.
for (const [label, css] of [["web/app.css", webCssSrc]]) {
  const mDot = css.match(/\.dl-dot\.is-stopped\s*\{([^}]*)\}/);
  assert.ok(mDot, label + ": defines .dl-dot.is-stopped");
  assert.ok(mDot[1].includes("background: transparent") && mDot[1].includes("border:") && mDot[1].includes("var(--fg-3)"), label + ": .dl-dot.is-stopped is a monochrome hollow ring");
  assert.ok(!mDot[1].includes("box-shadow") && !mDot[1].includes("--danger"), label + ": .dl-dot.is-stopped has zero shadow and never uses danger red");
  const mState = css.match(/\.dl-state\.is-stopped\s*\{([^}]*)\}/);
  assert.ok(mState && mState[1].includes("var(--fg-3)") && !mState[1].includes("--danger"), label + ": .dl-state.is-stopped uses muted grey, never danger red");
}

function runSuite(bundleLabel, appSrc, threadSrc) {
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
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel, scopeRoot = null) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part || part.includes(":hover")) continue;
      if (part.startsWith(":scope >")) {
        if (node.parentElement === scopeRoot && matchesSimple(node, part.slice(8).trim(), scopeRoot)) return true;
        continue;
      }
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1], scopeRoot) && node.parentElement && matchesSimple(node.parentElement, parts[0], scopeRoot)) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1], scopeRoot)) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti], scopeRoot)) ti--; cur = cur.parentElement; }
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
  function setParent(child, parent) {
    Object.defineProperty(child, "parentElement", { value: parent, writable: true, configurable: true, enumerable: false });
    Object.defineProperty(child, "parentNode", { value: parent, writable: true, configurable: true, enumerable: false });
  }
  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, title: "", href: "",
      dataset: {}, children: [],
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get childElementCount() { return el.children.length; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 160); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextSibling() { const p = el.parentElement; if (!p) return null; const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null; },
      get nextElementSibling() { return el.nextSibling; },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() { return el.children.length ? el.children.map((c) => c.textContent).join("") : (el._textOnly || ""); },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : (el._textOnly || ""); },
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
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() { return el.tagName === "TEMPLATE" ? { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } } : (el._metaContent || ""); },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.appendChild(sub); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        setParent(child, el);
        el.children.push(child);
        return child;
      },
      append(...nodes) {
        for (const n of nodes) if (n && typeof n === "object") el.appendChild(n);
      },
      prepend(...nodes) {
        for (let i = nodes.length - 1; i >= 0; i--) {
          const n = nodes[i];
          if (n && typeof n === "object") el.insertBefore(n, el.firstChild);
        }
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") { for (const sub of [...child.children]) el.insertBefore(sub, ref); return child; }
        if (child.parentElement) child.parentElement.removeChild(child);
        setParent(child, el);
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) { const idx = el.children.indexOf(child); if (idx >= 0) { el.children.splice(idx, 1); setParent(child, null); } return child; },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        setParent(next, el);
        setParent(old, null);
        el.children[idx] = next;
        return old;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      setAttribute(k, v) {
        const val = String(v ?? "");
        attrs.set(k, val);
        if (k === "id") el.id = val;
        if (k === "class") el.className = val;
        if (k === "title") el.title = val;
        if (k === "href") el.href = val;
        if (k === "hidden") el.hidden = true;
        if (k.startsWith("data-")) el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = val;
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id || null;
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) {
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return true;
        }
        return attrs.has(k);
      },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "hidden") el.hidden = false;
        if (k === "title") el.title = "";
        if (k === "href") el.href = "";
        if (k.startsWith("data-")) delete el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())];
      },
      addEventListener() {},
      removeEventListener() {},
      querySelector(s) { return walk(el, (n) => matchesSimple(n, s, el)); },
      querySelectorAll(s) { return collect(el, (n) => matchesSimple(n, s, el)); },
      closest(s) { let cur = el; while (cur) { if (matchesSimple(cur, s)) return cur; cur = cur.parentElement; } return null; },
      matches(s) { return matchesSimple(el, s); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() {}, blur() {}, scrollTo() {}, scrollIntoView() {},
      getBoundingClientRect() { return { top: 100, bottom: 200, left: 0, right: 600, width: 600, height: 100 }; },
      getAnimations() { return []; },
    };
    setParent(el, null);
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const root = makeEl("root", "HTML");
  const body = makeEl("body", "BODY");
  root.appendChild(body);
  const getEl = (sel) => {
    const key = String(sel || "").trim();
    const m = /^#([a-zA-Z0-9_-]+)$/.exec(key);
    if (m) {
      if (!els.has(m[1])) {
        const e = makeEl(m[1], m[1].includes("input") ? "TEXTAREA" : m[1].includes("btn") ? "BUTTON" : "DIV");
        els.set(m[1], e);
        body.appendChild(e);
      }
      return els.get(m[1]);
    }
    const found = body.querySelector(key);
    if (found) return found;
    if (!els.has(key)) els.set(key, makeEl("", "DIV"));
    return els.get(key);
  };

  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  scroller.className = "viewer chatbg";
  vCalico.appendChild(scroller);
  const superThread = makeEl("super-thread", "DIV");
  superThread.className = "thread";
  els.set("super-thread", superThread);
  scroller.appendChild(superThread);
  const superWorking = makeEl("super-working", "DIV");
  superWorking.hidden = true;
  els.set("super-working", superWorking);
  scroller.appendChild(superWorking);

  const tdDrawer = getEl("#thread-drawer");
  tdDrawer.hidden = true;
  const tdList = getEl("#td-list");
  tdDrawer.appendChild(getEl("#td-body"));
  getEl("#td-body").appendChild(tdList);

  const ls = new Map();
  const doc = {
    documentElement: root,
    body,
    head: makeEl("head", "HEAD"),
    hidden: false,
    activeElement: null,
    title: "Calico",
    querySelector: (s) => getEl(s),
    querySelectorAll: (s) => body.querySelectorAll(s),
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createDocumentFragment: () => makeEl("", "FRAGMENT"),
    createTextNode: (t) => { const n = makeEl("", "#TEXT"); n.nodeType = 3; n._textOnly = String(t ?? ""); return n; },
    addEventListener() {},
    removeEventListener() {},
  };
  const ctx = {
    console, Math, Date, JSON, RegExp, Error, TypeError, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, Promise, Symbol,
    URL, URLSearchParams, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
    history: { replaceState() {}, pushState() {}, state: null },
    document: doc,
    CSS: { escape: (s) => String(s).replace(/([^a-zA-Z0-9_-])/g, "\\$1"), supports: () => true },
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
    localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    performance: { now: () => 1000 },
    setTimeout: () => 1, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: () => 1, cancelAnimationFrame: () => {},
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { close() {} addEventListener() {} },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: function() {},
    Node: { ELEMENT_NODE: 1, TEXT_NODE: 3 },
    getComputedStyle: () => ({ getPropertyValue: () => "", overflowY: "auto", fontSize: "15px", lineHeight: "26px" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, entries: [], workers: [], sessions: [] }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    setLang: (l) => CalicoI18n.setLang(l),",
    "    setView: (v) => { view = v; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setState: (s) => { state = { agents: [], shells: [], machines: [], ...s }; },",
    "    setHist: (h) => { hist = h || []; },",
    "    renderSuper: (o) => renderSuper(o),",
    "    openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "    collectSearchableTasks: () => collectSearchableTasks(),",
    "    parseTaskStatusPrefix: (q) => parseTaskStatusPrefix(q),",
    "    formatWorkerRetryStatusLabel: (...a) => formatWorkerRetryStatusLabel(...a),",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: bundleLabel });
  vm.runInContext(threadSrc, ctx, { filename: bundleLabel + ":thread" });

  const T = ctx.__T;
  T.setView("calico");
  T.setState({ agents: [] });
  T.setHist([
    { id: "h-aborted-aged", name: "wk-hist-aborted", kind: "codex", label: "超窗已中止", reason: "aborted", created_by: "calico", ended: "2026-12-07T06:00:00Z" },
    { id: "h-done-aged", name: "wk-hist-done", kind: "codex", label: "超窗正常完结", reason: "stopped", created_by: "calico", ended: "2026-12-07T06:01:00Z" },
  ]);

  const entries = [
    { id: "u1", role: "user", text: "切引擎重派修复", topic: "引擎切换", at: "2026-12-07T07:50:00Z" },
    { id: "sp-abort", role: "event", tone: "spawn", ref: "wk-aborted", topic: "引擎切换", text: "派出 wk-aborted", at: "2026-12-07T07:50:01Z" },
    { id: "sp-done", role: "event", tone: "spawn", ref: "wk-done", topic: "引擎切换", text: "派出 wk-done", at: "2026-12-07T07:50:02Z" },
    { id: "sp-err", role: "event", tone: "spawn", ref: "wk-err", topic: "引擎切换", text: "派出 wk-err", at: "2026-12-07T07:50:03Z" },
    { id: "c1", role: "calico", text: "已安排引擎切换处理。", topic: "引擎切换", re: { entry: "u1", who: "你", text: "切引擎重派修复" }, at: "2026-12-07T07:50:04Z" },
    // Standalone dispatch events (different topics / old gaps) covering legacy stopped, index-only, and aged hist.
    { id: "sp-legacy", role: "event", tone: "spawn", ref: "wk-legacy-stop", topic: "旧停单", text: "派出 wk-legacy-stop", at: "2026-12-07T07:00:00Z" },
    { id: "sp-idx-ab", role: "event", tone: "spawn", ref: "wk-idx-aborted", topic: "索引中止", text: "派出 wk-idx-aborted", at: "2026-12-07T07:05:00Z" },
    { id: "sp-idx-ok", role: "event", tone: "spawn", ref: "wk-idx-done", topic: "索引完成", text: "派出 wk-idx-done", at: "2026-12-07T07:10:00Z" },
    { id: "sp-h-ab", role: "event", tone: "spawn", ref: "wk-hist-aborted", topic: "历史中止", text: "派出 wk-hist-aborted", at: "2026-12-07T05:55:00Z" },
    { id: "sp-h-ok", role: "event", tone: "spawn", ref: "wk-hist-done", topic: "历史完成", text: "派出 wk-hist-done", at: "2026-12-07T05:56:00Z" },
  ];
  const baseSup = {
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-aborted", label: "限流切引擎原单", kind: "claude", status: "gone", ended: true, stopped: true, aborted: true, topic: "引擎切换", origin_entry: "u1" },
      { name: "wk-done", label: "新引擎正常完结", kind: "codex", status: "gone", ended: true, stopped: true, report_at: "2026-12-07T07:52:00Z", last_report: "已完成验证", topic: "引擎切换", origin_entry: "u1" },
      { name: "wk-err", label: "启动失败任务", kind: "codex", status: "failed", ended: true, topic: "引擎切换", origin_entry: "u1" },
      { name: "wk-legacy-stop", label: "存量未回报停止", kind: "claude", status: "gone", ended: true, stopped: true, topic: "旧停单" },
    ],
    ended_worker_index: [
      { name: "wk-idx-aborted", label: "索引中止单", kind: "claude", status: "gone", ended: true, stopped: true, aborted: true },
      { name: "wk-idx-done", label: "索引完成单", kind: "codex", status: "gone", ended: true, stopped: true },
    ],
    topics: [{ root_id: "u1", latest_id: "c1", topic: "引擎切换", total_count: 2, entry_ids: ["u1", "c1"], parent_ids: { c1: "u1" } }],
    entries,
  };
  T.setSup(baseSup);
  T.renderSuper({ force: true });

  // 2. Attached .msg-worker-row distinguishes stopped vs done vs error in ZH.
  const msgC1 = superThread.querySelector('.msg.assistant[data-id="c1"]');
  const rows = msgC1.querySelectorAll(".msg-workers > .msg-worker-row");
  assert.equal(rows.length, 3, bundleLabel + ": 3 attached rows");
  assert.equal(rows[0].classList.contains("state-stopped"), true, bundleLabel + ": aborted row has state-stopped");
  assert.ok(rows[0].querySelector(".dl-dot.is-stopped"), bundleLabel + ": aborted row uses hollow .dl-dot.is-stopped");
  assert.equal(rows[0].querySelector(".dl-state").classList.contains("is-stopped"), true, bundleLabel + ": aborted state has .is-stopped");
  assert.equal(rows[0].querySelector(".dl-state").textContent, "已中止", bundleLabel + ": aborted row ZH copy");

  assert.equal(rows[1].classList.contains("state-done"), true, bundleLabel + ": completed row has state-done");
  assert.ok(rows[1].querySelector(".dl-dot.is-done"), bundleLabel + ": completed row uses solid .dl-dot.is-done");
  assert.equal(rows[1].querySelector(".dl-state").textContent, "已完成", bundleLabel + ": completed row ZH copy");

  assert.equal(rows[2].classList.contains("state-error"), true, bundleLabel + ": failed row has state-error");
  assert.ok(rows[2].querySelector(".dl-dot.is-danger"), bundleLabel + ": failed row uses danger dot");
  assert.equal(rows[2].querySelector(".dl-state").textContent, "出错", bundleLabel + ": failed row ZH copy");

  // 3. Standalone .event.is-dispatch covers legacy stopped, ended_worker_index (with _indexOnly guard!), and aged hist.
  const evById = new Map(superThread.querySelectorAll(".event.is-dispatch").map((el) => [el.dataset.id, el]));
  assert.equal(evById.get("sp-legacy").classList.contains("state-stopped"), true, bundleLabel + ": legacy stopped without report_at -> state-stopped");
  assert.equal(evById.get("sp-legacy").querySelector(".dl-state").textContent, "已中止");
  assert.equal(evById.get("sp-idx-ab").classList.contains("state-stopped"), true, bundleLabel + ": index-only aborted -> state-stopped");
  assert.equal(evById.get("sp-idx-ok").classList.contains("state-done"), true, bundleLabel + ": index-only completed with stopped:true -> state-done");
  assert.equal(evById.get("sp-h-ab").classList.contains("state-stopped"), true, bundleLabel + ": aged hist reason=aborted -> state-stopped");
  assert.equal(evById.get("sp-h-ok").classList.contains("state-done"), true, bundleLabel + ": aged hist reason=stopped -> state-done");

  // 4. Thread Drawer parity.
  T.openThreadDrawer("u1", "c1", "c1", { immediate: true });
  const tdRows = tdList.querySelectorAll('.td-node[data-entry-id="c1"] .msg-worker-row');
  assert.equal(tdRows.length, 3, bundleLabel + ": thread drawer renders 3 rows");
  assert.equal(tdRows[0].classList.contains("state-stopped"), true);
  assert.equal(tdRows[0].querySelector(".dl-state").textContent, "已中止");
  assert.equal(tdRows[1].classList.contains("state-done"), true);
  assert.equal(tdRows[2].classList.contains("state-error"), true);

  // 5. Task search records + Worker Drawer status label distinguish aborted vs done vs failed.
  const tasks = T.collectSearchableTasks();
  const bySlug = new Map(tasks.map((x) => [x.matchSlug, x]));
  assert.equal(bySlug.get("wk-aborted")?.stateLabel, "已中止", bundleLabel + ": ended worker search record shows 已中止");
  assert.equal(bySlug.get("wk-done")?.stateLabel, "已结束", bundleLabel + ": completed worker search record shows 已结束");
  assert.equal(bySlug.get("wk-err")?.stateLabel, "执行失败", bundleLabel + ": failed worker search record shows 执行失败");
  assert.equal(bySlug.get("wk-hist-aborted")?.stateLabel, "已中止", bundleLabel + ": archived reason=aborted shows 已中止");
  assert.equal(bySlug.get("wk-hist-done")?.stateLabel, "已归档", bundleLabel + ": archived reason=stopped shows 已归档");
  assert.equal(T.parseTaskStatusPrefix("已中止 限流").statusFilter, "ended", bundleLabel + ": 已中止 filter maps to ended");
  assert.equal(T.parseTaskStatusPrefix("stopped limit").statusFilter, "ended", bundleLabel + ": stopped filter maps to ended");
  assert.equal(T.formatWorkerRetryStatusLabel("gone", 0, false, false, true), "已中止", bundleLabel + ": drawer header label ZH");
  assert.equal(T.formatWorkerRetryStatusLabel("gone", 0, false, false, false), "已结束", bundleLabel + ": drawer header ended ZH");

  // 6. Live in-place transition: running -> stopped updates existing DOM row without rebuilding.
  T.setState({ agents: [{ pane_id: "w9:p1", name: "wk-aborted", kind: "claude", status: "working", is_agent: true }] });
  T.setSup({
    ...baseSup,
    workers: [
      { name: "wk-aborted", label: "限流切引擎原单", kind: "claude", status: "working", pane_id: "w9:p1", topic: "引擎切换", origin_entry: "u1" },
      baseSup.workers[1],
      baseSup.workers[2],
      baseSup.workers[3],
    ],
  });
  T.renderSuper();
  const liveRow = superThread.querySelector('.msg.assistant[data-id="c1"] .msg-worker-row[data-ref="wk-aborted"]');
  assert.equal(liveRow.classList.contains("state-running"), true, bundleLabel + ": running before stop");
  assert.ok(liveRow.querySelector(".dl-spin"), bundleLabel + ": running shows spinner");
  T.setState({ agents: [] });
  T.setSup(baseSup);
  T.renderSuper();
  const afterStopRow = superThread.querySelector('.msg.assistant[data-id="c1"] .msg-worker-row[data-ref="wk-aborted"]');
  assert.equal(afterStopRow === liveRow, true, bundleLabel + ": running -> stopped patches row in place");
  assert.equal(afterStopRow.classList.contains("state-stopped"), true, bundleLabel + ": patched class to state-stopped");
  assert.ok(afterStopRow.querySelector(".dl-dot.is-stopped"), bundleLabel + ": patched indicator to hollow ring");
  assert.equal(afterStopRow.querySelector(".dl-state").textContent, "已中止");

  // 7. English i18n parity ("Stopped" vs "Done" vs "Error").
  T.setLang("en");
  T.renderSuper({ force: true });
  const enRows = superThread.querySelectorAll('.msg.assistant[data-id="c1"] .msg-worker-row');
  assert.equal(enRows[0].querySelector(".dl-state").textContent, "Stopped", bundleLabel + ": EN stopped copy");
  assert.equal(enRows[1].querySelector(".dl-state").textContent, "Done", bundleLabel + ": EN done copy");
  assert.equal(enRows[2].querySelector(".dl-state").textContent, "Error", bundleLabel + ": EN error copy");
  assert.equal(T.formatWorkerRetryStatusLabel("gone", 0, false, false, true), "Stopped", bundleLabel + ": drawer header label EN");
}

runSuite("web/app.js", webAppSrc, webThreadSrc);
console.log("OK: stopped vs done vs error status distinction verified (ZH + EN)");
`

	out, err := runNodeScript(t, ".", script, appJSPath, appCSSPath, threadJSPath)
	if err != nil {
		t.Fatalf("stopped vs done worker status test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", string(out))
}
