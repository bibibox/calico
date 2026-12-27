package calico

import (
	"path/filepath"
	"testing"
)

func TestWorkerStartupUxBriefAutoExpandAndRail(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();

// ─── 1. Static CSS / JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".wd-startup-note.is-startup-rail"), name + " must style CoT-aligned .wd-startup-note.is-startup-rail");
  assert.ok(src.includes(".wd-startup-note.is-startup-rail .tl-step.is-startup-node::before"), name + " must draw 1px vertical execution rail stem");
  assert.ok(src.includes("left: var(--rail-x, 8.5px)"), name + " must align startup rail to var(--rail-x)");
  assert.ok(/\.msg\.user\.is-task-fold\s*\{[^}]*border-radius:\s*0;[^}]*border:\s*0;[^}]*background:\s*transparent;[^}]*box-shadow:\s*none;/s.test(src), name + " must keep .msg.user.is-task-fold completely frameless (no card box)");
  assert.ok(/\.wd-task-fold-body\s*\{[^}]*margin:\s*4px 0 4px var\(--rail-x,\s*8\.5px\);[^}]*border-top:\s*0;[^}]*border-left:\s*1px solid var\(--line\);[^}]*background:\s*transparent;/s.test(src), name + " must keep .wd-task-fold-body transparent with 1px rail-aligned left hairline and zero inner horizontal divider");
  assert.ok(src.includes(".msg.user.is-task-fold.is-startup-open > .wd-task-fold-shell .wd-task-fold-body"), name + " must cap long auto-expanded startup task brief height");
  assert.ok(src.includes("max-height: min(calc(var(--vh, 100dvh) * 0.38), 320px)") && src.includes("max-height: min(calc(var(--vh, 100dvh) * 0.34), 240px)"), name + " must cap startup task brief dynamically with --vh on desktop and mobile");
  assert.ok(src.includes("#wd-thread.asking .turn > .wd-startup-note"), name + " must hide in-turn startup rail during .asking confirmation");
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function renderStartupRailHtml("), name + " must define renderStartupRailHtml");
  assert.ok(src.includes("function hasTurnRealProgress("), name + " must define hasTurnRealProgress");
  assert.ok(src.includes("function scheduleStartupBriefAutoCollapse("), name + " must define scheduleStartupBriefAutoCollapse");
  assert.ok(src.includes("function clearStartupCapAfterCollapse("), name + " must define clearStartupCapAfterCollapse");
  assert.ok(src.includes("preserveBriefPref"), name + " must preserve manual brief preference across SSE reset");
}

// ─── 2. Minimal Tree-Aware DOM Harness (supports classList, closest, querySelector, patchTurnInPlace, double-rAF) ───
function createHarness({ reducedMotion = false } = {}) {
  let nowMs = 1000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) {
        set.clear();
        for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c);
        sync();
      },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const src = String(html || "");
    const tagRe = /<\/?([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>/g;
    const stack = [parent];
    let m;
    while ((m = tagRe.exec(src))) {
      const full = m[0];
      const tag = m[1].toUpperCase();
      const attrStr = m[2] || "";
      const isClose = full.startsWith("</");
      const isSelfClose = full.endsWith("/>") || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH";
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
      const top = stack[stack.length - 1];
      top.appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }

  function matchesSimple(el, sel) {
    if (!el || !sel) return false;
    const s = sel.trim();
    if (s.includes(",")) return s.split(",").some((part) => matchesSimple(el, part));
    if (s.startsWith("#")) return el.id === s.slice(1);
    const attrM = [...s.matchAll(/\[([a-zA-Z0-9-]+)(?:="([^"]*)")?\]/g)];
    for (const am of attrM) {
      const k = am[1];
      const v = am[2];
      if (!el.hasAttribute(k)) return false;
      if (v !== undefined && el.getAttribute(k) !== v) return false;
    }
    const noAttr = s.replace(/\[[^\]]*\]/g, "");
    const cls = [...noAttr.matchAll(/\.([a-zA-Z0-9_-]+)/g)].map((x) => x[1]);
    for (const c of cls) if (!el.classList.contains(c)) return false;
    const tagM = noAttr.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tagM && el.tagName !== tagM[1].toUpperCase()) return false;
    return !!(cls.length || attrM.length || tagM);
  }

  function walkDescendants(root, fn) {
    for (const ch of root.children) {
      if (fn(ch)) return ch;
      const found = walkDescendants(ch, fn);
      if (found) return found;
    }
    return null;
  }

  function collectDescendants(root, pred, out = []) {
    for (const ch of root.children) {
      if (pred(ch)) out.push(ch);
      collectDescendants(ch, pred, out);
    }
    return out;
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "", _innerHTMLWrites = 0;
    const el = {
      id, tagName, _className: "", value: "", textContent: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 1440, clientWidth: 1440,
      offsetWidth: 480, offsetHeight: 600, offsetLeft: 0, offsetParent: {},
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", top: "", right: "", left: "", overflowAnchor: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) {
        _innerHTML = String(v);
        _innerHTMLWrites++;
        if (tagName === "TEMPLATE" || id === "wd-thread" || id === "thread") {
          parseHtmlInto(tagName === "TEMPLATE" ? el.content : el, _innerHTML);
        }
      },
      get _innerHTMLWrites() { return _innerHTMLWrites; },
      set _innerHTMLWrites(n) { _innerHTMLWrites = n; },
      get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 && i + 1 < p.children.length ? p.children[i + 1] : null;
      },
      get outerHTML() { return "<" + tagName.toLowerCase() + ' class="' + el._className + '">' + _innerHTML + "</" + tagName.toLowerCase() + ">"; },
      setAttribute(k, v) {
        const val = String(v);
        attrs.set(k, val);
        if (k === "id") el.id = val;
        if (k === "class") el.classList._setFromString(val);
        if (k === "href") el.href = val;
        if (k === "title") el.title = val;
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[camel] = val;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((x) => x !== fn)); },
      dispatch(type, ev = {}) {
        const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      appendChild(c) {
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el;
        c.parentNode = el;
        el.children.push(c);
        return c;
      },
      insertBefore(c, ref) {
        if (c.parentElement) c.parentElement.removeChild(c);
        c.parentElement = el;
        c.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, c);
        else el.children.push(c);
        return c;
      },
      removeChild(c) {
        const idx = el.children.indexOf(c);
        if (idx >= 0) el.children.splice(idx, 1);
        c.parentElement = null;
        c.parentNode = null;
        return c;
      },
      replaceWith(next) {
        const p = el.parentElement;
        if (!p) return;
        const idx = p.children.indexOf(el);
        if (idx >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          next.parentElement = p;
          next.parentNode = p;
          p.children.splice(idx, 1, next);
          el.parentElement = null;
          el.parentNode = null;
        }
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const rest = sel.slice(9).trim();
          const parts = rest.split(/\s+/);
          const direct = el.children.find((c) => matchesSimple(c, parts[0]));
          if (!direct) return null;
          return parts.length > 1 ? direct.querySelector(parts.slice(1).join(" ")) : direct;
        }
        const treeHit = walkDescendants(el, (n) => matchesSimple(n, sel));
        if (treeHit) return treeHit;
        if (sel === ".thread-skel") return _innerHTML.includes("thread-skel") ? makeEl("skel") : null;
        if (sel === ".wd-startup-note" || sel === ".wd-startup-fallback" || sel.includes("is-task-fold") || sel.includes("wd-startup-term")) return null;
        if (el._qs[sel]) return el._qs[sel];
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) {
        const treeHits = collectDescendants(el, (n) => matchesSimple(n, sel));
        if (treeHits.length) return treeHits;
        return el._qsa[sel] || [];
      },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentElement || cur.parentNode;
        }
        return null;
      },
      contains(node) {
        if (node === el) return true;
        return !!walkDescendants(el, (n) => n === node);
      },
      after() {}, focus() {}, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      getBoundingClientRect() { return { top: 0, bottom: 56, left: 0, right: 480, width: 480, height: 56 }; },
    };
    el.classList = makeClassList(el);
    if (tagName === "TEMPLATE") el.content = makeEl("tpl-content", "FRAGMENT");
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const el = makeEl(id);
      if (id === "wd-thread" || id === "thread") el.classList.add("thread");
      el.parentElement = makeEl(id + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  for (const hiddenId of ["#worker-drawer", "#worker-scrim", "#thread-drawer", "#file-view", "#super-search", "#calico-menu", "#wd-live", "#live"]) {
    getEl(hiddenId).hidden = true;
  }

  const docListeners = new Map();
  const storage = new Map();
  const openedES = [];
  class FakeEventSource {
    constructor(url) { this.url = String(url); this.closed = false; this._ls = new Map(); openedES.push(this); }
    addEventListener(type, fn) { if (!this._ls.has(type)) this._ls.set(type, []); this._ls.get(type).push(fn); }
    emit(type, payload) {
      if (this.closed) return;
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of [...(this._ls.get(type) || [])]) fn({ type, data });
    }
    close() { this.closed = true; }
  }

  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener() {},
  };
  doc.activeElement = doc.body;

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    CSS: { escape: (s) => String(s), supports: () => false },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "startup-ux-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: FakeEventSource,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({
      matches: q.includes("prefers-reduced-motion: reduce")
        ? reducedMotion
        : (q.includes("no-preference") ? !reducedMotion : false),
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, models: [], default: "" }) }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  globalThis.__test = { setView: (v) => { view = v; }, setCurrent: (c) => { current = c; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, openWorkerDrawer, closeWorkerDrawer, openChat, closeStream, drawThread, STARTUP_FALLBACK_MS };\n})();",
  );
  vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });

  function flushRAF(rounds = 1) {
    for (let i = 0; i < rounds; i++) {
      nowMs += 16;
      const batch = rafQueue.splice(0, rafQueue.length);
      for (const item of batch) item.fn(nowMs);
    }
  }
  function advanceTimers(ms) {
    nowMs += ms;
    let guard = 0;
    while (guard++ < 64) {
      const due = [...timers.values()].filter((t) => t.at <= nowMs).sort((a, b) => a.at - b.at || a.id - b.id);
      if (!due.length) break;
      const item = due[0];
      timers.delete(item.id);
      item.fn();
    }
  }
  function clickDoc(target) {
    const ev = { type: "click", target, currentTarget: doc, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
    for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
  }

  return { ctx, T: ctx.__test, getEl, openedES, flushRAF, advanceTimers, clickDoc };
}

const longTask = [
  "### 目标：优化新派发 Worker 启动态抽屉留空体验",
  "1. 首条进展出来前，「任务背景」默认柔和展开，长文本克制限高避免满屏乱撑。",
  "2. 首条真实步骤或回复到达后自动平滑收起，尊重用户手动展开/收起操作。",
  "3. 正在启动直接长在 1px 纵向执行轨上，与下方 CoT 视觉同源无缝衔接。",
].join("\n");

// ─── Case 1: Startup empty state auto-expands brief + CoT rail -> direct first step auto-collapses smoothly via double-rAF ───
{
  const H = createHarness({ reducedMotion: false });
  H.T.setView("calico");
  H.T.setState({
    agents: [
      { pane_id: "w1:p1", name: "wk-a", label: "启动体验", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo" },
      { pane_id: "w2:p1", name: "wk-b", label: "第二任务", kind: "codex", status: "starting", is_agent: true, cwd: "/tmp/demo" },
    ],
    shells: [],
    machines: [],
  });
  H.T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-a", label: "启动体验", pane_id: "w1:p1", kind: "claude", status: "starting", task: longTask, cwd: "/tmp/demo", ended: false },
      { name: "wk-b", label: "第二任务", pane_id: "w2:p1", kind: "codex", status: "starting", task: "Check build pipeline", cwd: "/tmp/demo", ended: false },
    ],
    entries: [],
  });

  H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
  const es = H.openedES[H.openedES.length - 1];
  const wdThread = H.getEl("#wd-thread");

  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  const fold0 = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.ok(fold0, "startup renders initial task brief");
  assert.equal(fold0.classList.contains("is-expanded"), true, "startup empty state defaults task brief to expanded");
  assert.equal(fold0.classList.contains("is-startup-open"), true, "auto-expanded startup brief carries is-startup-open max-height cap");
  assert.equal(fold0.querySelector(".wd-task-fold-head")?.getAttribute("aria-expanded"), "true", "aria-expanded=true while auto-expanded");
  assert.ok(wdThread.querySelector(".wd-startup-note.is-startup-rail .tl-node-live"), "startup note renders as CoT-aligned breathing rail node");

  // Repeated log frames do not churn DOM
  const writes0 = wdThread._innerHTMLWrites;
  es.emit("log", { text: "Booting CLI..." });
  es.emit("log", { text: "Loading tools..." });
  assert.equal(wdThread._innerHTMLWrites, writes0, "raw log frames do not re-render startup placeholder");

  // Direct jump to first real step -> Frame 0 holds open to avoid jump, double-rAF smoothly collapses, 240ms clears startup cap
  es.emit("reset", {});
  es.emit("patch", {
    base: 0,
    from: 0,
    msgs: [
      { kind: "user", turn_id: "t1", text: longTask },
      { kind: "thought", turn_id: "t1", step_id: "s1", summary: "阅读 web/app.js", status: "running" },
    ],
  });
  H.flushRAF(1);
  const fold1 = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.ok(fold1, "first real step keeps task brief node");
  assert.equal(fold1.classList.contains("is-expanded"), true, "Frame 0 holds expanded before paint so CSS transition can animate smoothly");
  assert.equal(wdThread.querySelector(".wd-startup-note"), null, "first real step replaces startup rail cleanly");
  H.flushRAF(2);
  assert.equal(fold1.classList.contains("is-expanded"), false, "after 2 rAFs, task brief smoothly auto-collapses");
  assert.equal(fold1.querySelector(".wd-task-fold-head")?.getAttribute("aria-expanded"), "false", "aria-expanded syncs to false on auto-collapse");
  assert.equal(fold1.classList.contains("is-startup-open"), true, "is-startup-open stays during 200ms collapse transition to prevent long-brief height ballooning");
  H.advanceTimers(260);
  assert.equal(fold1.classList.contains("is-startup-open"), false, "is-startup-open clears cleanly once collapse transition finishes");

  // User manually expands after auto-collapse -> subsequent streaming steps MUST respect user and keep it expanded
  const head1 = fold1.querySelector(".wd-task-fold-head");
  H.clickDoc(head1);
  assert.equal(fold1.classList.contains("is-expanded"), true, "manual click expands task brief");
  assert.equal(fold1.classList.contains("is-startup-open"), false, "manual expand removes startup max-height cap");
  assert.equal(head1.getAttribute("aria-expanded"), "true", "manual expand updates aria-expanded");

  es.emit("patch", {
    base: 0,
    from: 2,
    msgs: [
      { kind: "tool", turn_id: "t1", step_id: "s2", name: "Read", category: "read", input: "web/app.js", output: "ok" },
      { kind: "assistant", turn_id: "t1", phase: "final", text: "Done." },
    ],
  });
  H.flushRAF(1);
  const foldAfterMore = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.equal(foldAfterMore.classList.contains("is-expanded"), true, "subsequent steps/replies MUST NOT collapse user-expanded task brief");
  assert.equal(foldAfterMore.querySelector(".wd-task-fold-head")?.getAttribute("aria-expanded"), "true", "aria-expanded stays true across patches");

  // Switching to Worker B resets manual state cleanly so Worker B defaults expanded while starting
  H.T.openWorkerDrawer({ worker: "wk-b", immediate: true });
  const esB = H.openedES[H.openedES.length - 1];
  esB.emit("meta", { kind: "codex", status: "starting", structured: false });
  const foldB = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.equal(foldB.classList.contains("is-expanded"), true, "switching to another starting worker resets manual brief preference");
  H.T.closeWorkerDrawer({ immediate: true });
}

// ─── Case 2: User-only transcript [user] stays expanded + startup rail -> in-place patch smoothly collapses on first step ───
{
  const H = createHarness({ reducedMotion: false });
  H.T.setView("calico");
  H.T.setState({
    agents: [{ pane_id: "w1:p1", name: "wk-a", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo" }],
    shells: [],
    machines: [],
  });
  H.T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-a", pane_id: "w1:p1", kind: "claude", status: "starting", task: longTask, cwd: "/tmp/demo", ended: false }],
    entries: [],
  });

  H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
  const es = H.openedES[H.openedES.length - 1];
  const wdThread = H.getEl("#wd-thread");

  es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "t1", text: longTask }] });
  H.flushRAF(1);
  const foldU = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.ok(foldU && foldU.classList.contains("is-expanded") && foldU.classList.contains("is-startup-open"), "user-only active transcript keeps task brief auto-expanded");
  assert.ok(wdThread.querySelector('.wd-startup-note.is-startup-rail[data-seg-key="startup-rail"]'), "user-only active transcript renders 1px startup rail below brief");

  // First real tool step arrives -> patches turn in-place & collapses the exact same DOM node
  es.emit("patch", {
    base: 0,
    from: 1,
    msgs: [{ kind: "tool", turn_id: "t1", step_id: "s1", name: "Read", category: "read", input: "web/app.js", status: "running" }],
  });
  H.flushRAF(1);
  const foldAfter = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.equal(foldAfter, foldU, "patchTurnInPlace reuses the exact same task-fold DOM node so CSS transition runs natively");
  assert.equal(foldAfter.classList.contains("is-expanded"), false, "in-place patch collapses auto-expanded task brief on first step");
  assert.equal(foldAfter.querySelector(".wd-task-fold-head")?.getAttribute("aria-expanded"), "false", "aria-expanded becomes false in place");
  assert.equal(wdThread.querySelector(".wd-startup-note"), null, "startup rail segment is removed when real CoT capsule lands");
  H.advanceTimers(260);
  assert.equal(foldAfter.classList.contains("is-startup-open"), false, "startup cap class clears after transition");
}

// ─── Case 3: Manual collapse & manual re-expand during startup survive SSE reset, envelope wrapping & first step ───
{
  const H = createHarness({ reducedMotion: false });
  H.T.setView("calico");
  H.T.setState({
    agents: [{ pane_id: "w1:p1", name: "wk-a", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo" }],
    shells: [],
    machines: [],
  });
  H.T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-a", pane_id: "w1:p1", kind: "claude", status: "starting", task: longTask, cwd: "/tmp/demo", ended: false }],
    entries: [],
  });

  H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
  const es = H.openedES[H.openedES.length - 1];
  const wdThread = H.getEl("#wd-thread");

  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  let fold = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  let head = fold.querySelector(".wd-task-fold-head");

  // User manually collapses during startup
  H.clickDoc(head);
  assert.equal(fold.classList.contains("is-expanded"), false, "manual click collapses startup brief");
  const writesBeforeLog = wdThread._innerHTMLWrites;
  es.emit("log", { text: "Still starting..." });
  assert.equal(wdThread._innerHTMLWrites, writesBeforeLog, "log ticks must not overwrite manually collapsed startup DOM");

  // Language switch re-renders startup copy but preserves user's manual collapsed state
  H.ctx.window.CalicoI18n.setLang("en");
  fold = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.equal(fold.classList.contains("is-expanded"), false, "language switch preserves manual collapsed state");
  H.ctx.window.CalicoI18n.setLang("zh");

  // User clicks again to manually re-expand during startup -> must stay expanded even across SSE reset + enveloped prompt + real steps!
  fold = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  head = fold.querySelector(".wd-task-fold-head");
  H.clickDoc(head);
  assert.equal(fold.classList.contains("is-expanded"), true, "second manual click re-expands brief");

  const envelopedTask = longTask + "\n\nLocal collaboration notes for worker \"wk-a\" (thread chat:main):\n- Report done.";
  es.emit("reset", {});
  es.emit("patch", {
    base: 0,
    from: 0,
    msgs: [
      { kind: "user", turn_id: "t1", text: envelopedTask },
      { kind: "assistant", turn_id: "t1", phase: "final", text: "Completed the task." },
    ],
  });
  H.flushRAF(3);
  const foldFinal = wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.equal(foldFinal.classList.contains("is-expanded"), true, "manually expanded brief MUST stay open even after SSE reset & envelope promptKey change");
  assert.equal(foldFinal.classList.contains("is-startup-open"), false, "manually expanded brief has no startup height cap");
}

// ─── Case 4: Reduced-motion immediate collapse + Delayed terminal fallback still works seamlessly ───
{
  const H = createHarness({ reducedMotion: true });
  H.T.setView("calico");
  H.T.setState({
    agents: [{ pane_id: "w1:p1", name: "wk-a", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/demo" }],
    shells: [],
    machines: [],
  });
  H.T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-a", pane_id: "w1:p1", kind: "claude", status: "working", task: longTask, cwd: "/tmp/demo", ended: false }],
    entries: [],
  });

  H.T.openWorkerDrawer({ worker: "wk-a", immediate: true });
  const es = H.openedES[H.openedES.length - 1];
  const wdThread = H.getEl("#wd-thread");

  es.emit("meta", { kind: "claude", status: "working", structured: false });
  es.emit("log", { text: "go test ./internal/calico\nok" });
  H.advanceTimers(H.T.STARTUP_FALLBACK_MS + 500);
  assert.ok(wdThread.querySelector(".wd-startup-fallback"), "delayed fallback mounts after STARTUP_FALLBACK_MS");
  assert.ok(wdThread.querySelector(".wd-startup-note.is-delayed"), "delayed notice mounts cleanly");
  assert.equal(wdThread.querySelector(".wd-startup-term"), null, "delayed fallback must never auto-expand .wd-startup-term");
  assert.ok(!wdThread.innerHTML.includes("go test ./internal/calico"), "delayed fallback must never leak raw terminal output");
  assert.equal(wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]').classList.contains("is-expanded"), true, "brief remains open until first structured step/reply arrives");

  // First structured reply arrives under reduced motion -> immediate collapse (no deferred rAF hold)
  es.emit("patch", {
    base: 0,
    from: 0,
    msgs: [
      { kind: "user", turn_id: "t1", text: longTask },
      { kind: "assistant", turn_id: "t1", phase: "final", text: "All tests pass." },
    ],
  });
  H.flushRAF(1);
  assert.equal(wdThread.querySelector(".wd-startup-fallback"), null, "structured reply clears delayed fallback");
  assert.equal(wdThread.querySelector('.msg.user.is-task-fold[data-initial-task="1"]').classList.contains("is-expanded"), false, "prefers-reduced-motion collapses task brief immediately");
}

console.log("ALL_WORKER_STARTUP_UX_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker startup UX regression test failed: %v\n%s", err, out)
	}
	t.Log(string(out))
}
