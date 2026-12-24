package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDrawThreadIncrementalSkipAndOpenChatRAFCoalescing(t *testing.T) {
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

function createHarness() {
  const width = 1440;
  const height = 900;
  let nowMs = 10_000;
  let timerSeq = 1;
  let intervalSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  const intervals = new Map();
  let rafQueue = [];
  const microtasks = [];
  const openedES = [];
  const storeMap = new Map();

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
        // outerHTML writes </path> too. A self-closing element never pushed a frame for it.
        if (!isSelfClose && stack.length > 1) stack.pop();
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

  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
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

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "", _innerHTMLWrites: 0,
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 760, scrollWidth: 480, clientWidth: 480, offsetWidth: 480,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return el.clientHeight || 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 260); },
      get isConnected() {
        let cur = el;
        while (cur) {
          if (cur.id === "wd-thread" || cur.id === "thread" || cur.id === "body" || cur.id === "html") return true;
          cur = cur.parentElement || cur.parentNode;
        }
        return false;
      },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement; if (!p) return null;
        const i = p.children.indexOf(el); return i >= 0 ? (p.children[i + 1] || null) : null;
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
      set innerHTML(v) {
        el._innerHTMLWrites++;
        parseHtmlInto(el, String(v ?? ""));
      },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        if (el.open && tag === "details") parts.push("open");
        const seenData = new Set();
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class" || k === "open") continue;
          if (k.startsWith("data-")) seenData.add(k);
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const attrName = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!seenData.has(attrName)) parts.push(attrName + '="' + escAttr(dv) + '"');
        }
        const attrOut = parts.length ? " " + parts.join(" ") : "";
        return "<" + tag + attrOut + ">" + el.innerHTML + "</" + tag + ">";
      },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "class") el.classList._setFromString(v);
        else if (k === "id") el.id = String(v);
        else if (k === "open") el.open = true;
        else if (k === "inert") el.inert = true;
        else if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[ck] = String(v);
        }
      },
      getAttribute(k) {
        if (k === "class") return el._className;
        if (k === "id") return el.id;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          if (ck in el.dataset && el.dataset[ck] !== undefined) return String(el.dataset[ck]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) {
        if (k === "open" && el.open) return true;
        if (attrs.has(k)) return true;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          return ck in el.dataset && el.dataset[ck] !== undefined;
        }
        return false;
      },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "open") el.open = false;
        if (k === "inert") el.inert = false;
        if (k.startsWith("data-")) {
          const ck = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          delete el.dataset[ck];
        }
      },
      appendChild(child) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child); else el.children.push(child);
        return child;
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "TEMPLATE");
        parseHtmlInto(tmp, html);
        const nodes = [...tmp.children];
        if (pos === "afterbegin") {
          const first = el.children[0] || null;
          for (const n of nodes) el.insertBefore(n, first);
        } else {
          for (const n of nodes) el.appendChild(n);
        }
      },
      removeChild(child) {
        const i = el.children.indexOf(child);
        if (i >= 0) { el.children.splice(i, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      replaceWith(next) {
        const p = el.parentElement; if (!p) return;
        const i = p.children.indexOf(el);
        if (i >= 0) {
          if (next.parentElement) next.parentElement.removeChild(next);
          p.children[i] = next; next.parentElement = p; next.parentNode = p;
          el.parentElement = null; el.parentNode = null;
        }
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, new Set()); listeners.get(type).add(fn); },
      removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          if (sub.includes(" ")) {
            const sp = sub.indexOf(" ");
            const direct = sub.slice(0, sp), rest = sub.slice(sp + 1).trim();
            for (const c of el.children) if (matchesSimple(c, direct)) { const h = c.querySelector(rest); if (h) return h; }
            return null;
          }
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      getBoundingClientRect() { return { top: 60, bottom: 700, height: 640, left: 0, right: width, width }; },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {}, click() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      matches(sel) { return matchesSimple(el, sel); },
      contains(other) { let cur = other; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      focus() {}, blur() {}, scrollTo() {},
    };
    el.classList = makeClassList(el);
    if (tagName === "TEMPLATE") {
      el.content = { get children() { return el.children; } };
    }
    return el;
  }

  const els = new Map();
  function getEl(sel) {
    if (!els.has(sel)) {
      const e = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      e.parentElement = makeEl(e.id + ":parent");
      els.set(sel, e);
    }
    return els.get(sel);
  }
  const body = getEl("#body"); body.id = "body";
  const htmlEl = getEl("#html"); htmlEl.id = "html";
  const wdEl = getEl("#worker-drawer"); wdEl.hidden = false;
  const wdChat = getEl("#wd-chat");
  const wdThread = getEl("#wd-thread");
  wdChat.appendChild(wdThread);
  wdEl.appendChild(wdChat);
  const viewerEl = getEl("#viewer");
  viewerEl.classList.add("viewer", "chatbg");
  const detailThread = getEl("#thread");
  viewerEl.appendChild(detailThread);
  const detailLive = getEl("#live"); detailLive.hidden = true;
  const wdLive = getEl("#wd-live"); wdLive.hidden = true;

  class FakeES {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.listeners = new Map();
      openedES.push(this);
    }
    addEventListener(type, fn) { if (!this.listeners.has(type)) this.listeners.set(type, new Set()); this.listeners.get(type).add(fn); }
    removeEventListener(type, fn) { this.listeners.get(type)?.delete(fn); }
    emit(type, payload) {
      const ev = { data: typeof payload === "string" ? payload : JSON.stringify(payload) };
      for (const fn of [...(this.listeners.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;

  const noop = () => {};
  const ctx = {
    console,
    Date: Object.assign(function (...a) { return new Date(...a); }, { now: () => nowMs }),
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: (fn, ms = 0) => { const id = intervalSeq++; intervals.set(id, { fn, ms }); return id; },
    clearInterval: (id) => { intervals.delete(id); },
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => microtasks.push(fn),
    performance: { now: () => nowMs },
    innerWidth: width, innerHeight: height, devicePixelRatio: 2,
    visualViewport: { height, width, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: {
      getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
      setItem: (k, v) => { storeMap.set(k, String(v)); },
      removeItem: (k) => { storeMap.delete(k); },
    },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: FakeES,
    getComputedStyle: () => ({ opacity: "1", marginTop: "0px", marginBottom: "0px", paddingLeft: "12px", paddingRight: "12px", getPropertyValue: () => "" }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" }),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: htmlEl,
      head: makeEl("head", "HEAD"),
      body,
      activeElement: null, hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
      querySelectorAll: () => [],
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      addEventListener: noop, removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  // Instrument renderTurnBlock and drawThread inside the app IIFE to assert exact call counts.
  const instrumentedSrc = appSrc
    .replace(
      "  function renderTurnBlock(turn, msgs, el, renderOpts) {",
      "  const __rtbCalls = [];\n  const __drawCalls = [];\n  function renderTurnBlock(turn, msgs, el, renderOpts) {\n    __rtbCalls.push(turn?.id || '');"
    )
    .replace(
      "  function drawThread(msgs, el = $(\"#thread\"), empty = tx(\"detail.emptyThread\", \"还没有对话。发一条消息开始吧。\"), drawOpts = null) {",
      "  function drawThread(msgs, el = $(\"#thread\"), empty = tx(\"detail.emptyThread\", \"还没有对话。发一条消息开始吧。\"), drawOpts = null) {\n    __drawCalls.push({ id: el?.id || '', len: msgs?.length || 0 });"
    );
  const marker = "  boot();\n})();";
  assert.ok(instrumentedSrc.includes("const __rtbCalls = [];"), "renderTurnBlock instrumentation hook must match");
  assert.ok(instrumentedSrc.includes("__drawCalls.push("), "drawThread instrumentation hook must match");
  assert.ok(instrumentedSrc.includes(marker), "boot marker must match");

  const expose = [
    "  globalThis.__perf = {",
    "    drawThread, redrawWhenForkable, pickTlRow, renderHead, find, openChat, closeStream, resetChat, getThreadTurnNodes, prefs, store, threadCache, loadEarlier, endedLiveCtx,",
    "    getChatPatchRAF: () => chatDrawRAF,",
    "    openWorkerDrawerStream, closeWorkerDrawerStream, openExt, closeExt, chatFeedSnapshot,",
    "    getWdLastLive: () => wdLastLive, setExtCur: (id) => { extCur = id; },",
    "    applyPatch, threadMsgs, workerMsgsRawSig, wrapKey, getTodos: () => wdTodosState,",
    "    getRenderCalls: () => __rtbCalls.slice(),",
    "    resetRenderCalls: () => { __rtbCalls.length = 0; },",
    "    getDrawCalls: () => __drawCalls.slice(),",
    "    resetDrawCalls: () => { __drawCalls.length = 0; },",
    "    setView: (v, cur = null) => { view = v; current = cur; },",
    "    setState: (s) => { state = { ok: true, machines: [], agents: [], shells: [], ...s }; },",
    "    setSup: (s) => { sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [], ...s }; },",
    "    setActiveWorker: (k, paneId = '') => { activeWorkerKey = k; wdPaneId = paneId; },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(instrumentedSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  const flushMicrotasks = () => { while (microtasks.length) microtasks.shift()(); };
  const flushRAF = (n = 1) => {
    for (let i = 0; i < n; i++) {
      nowMs += 16;
      const batch = rafQueue.splice(0);
      for (const r of batch) r.fn(nowMs);
      flushMicrotasks();
    }
  };
  const drainTimers = (maxSteps = 40) => {
    for (let step = 0; step < maxSteps && timers.size > 0; step++) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (!nextItem || item.due < nextItem.due) { nextId = id; nextItem = item; }
      }
      if (!nextItem) break;
      nowMs = Math.max(nowMs, nextItem.due);
      timers.delete(nextId);
      nextItem.fn();
      flushMicrotasks();
    }
  };

  return {
    T: ctx.__perf,
    ctx,
    getEl,
    openedES,
    intervals,
    getRAFCount: () => rafQueue.length,
    getRenderCalls: () => Array.from(ctx.__perf.getRenderCalls()),
    getDrawCalls: () => Array.from(ctx.__perf.getDrawCalls()),
    getTurnNodes: (el) => Array.from(ctx.__perf.getThreadTurnNodes(el)),
    flushRAF,
    drainTimers,
    nowMs: () => nowMs,
  };
}

// ─── 1. dataSigAll short-circuit & main-path incremental turn skip ───
{
  const H = createHarness();
  H.T.setView("calico");
  H.T.setActiveWorker("w:p1", "w1:p1");
  H.T.setState({ agents: [{ pane_id: "w1:p1", name: "wk-1", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/proj" }] });
  H.T.setSup({ workers: [{ name: "wk-1", pane_id: "w1:p1", kind: "codex", status: "working", task: "Task 1", cwd: "/tmp/proj", ended: false }] });

  const wd = H.getEl("#wd-thread");
  const makeTurns = (n, lastReply) => {
    const out = [];
    for (let i = 0; i < n; i++) {
      out.push({ kind: "user", turn_id: "t-" + i, text: "Prompt " + i });
      out.push({ kind: "assistant", turn_id: "t-" + i, text: i === n - 1 ? lastReply : ("Reply " + i) });
    }
    return out;
  };

  // Initial render: 6 turns -> 6 renderTurnBlock calls.
  const msgs1 = makeTurns(6, "alpha");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs1, wd, "empty", { noBirthPace: true });
  assert.equal(H.getRenderCalls().length, 6, "initial render must render all 6 turns");
  const initialNodes = H.getTurnNodes(wd);
  assert.equal(initialNodes.length, 6);

  // Identical redraw: hits dataSigAll short-circuit -> ZERO renderTurnBlock calls!
  H.T.resetRenderCalls();
  H.T.drawThread(msgs1, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "identical redraw must short-circuit with 0 renderTurnBlock calls");
  assert.deepEqual(H.getTurnNodes(wd), initialNodes, "short-circuit preserves exact DOM nodes");

  // Streaming tool step update touching ONLY the last turn (t-5): must ONLY render t-5!
  const msgs2 = makeTurns(6, "alpha");
  msgs2.splice(msgs2.length - 1, 1,
    { kind: "tool", turn_id: "t-5", step_id: "st-5", name: "Bash", status: "running", started_at: H.nowMs() - 1000, input: "go test ./web/..." },
  );
  H.T.resetRenderCalls();
  H.T.drawThread(msgs2, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["t-5"], "streaming tool update on last turn must skip unchanged historical turns t-0..t-4");
  const afterNodes2 = H.getTurnNodes(wd);
  for (let i = 0; i < 5; i++) {
    assert.equal(afterNodes2[i], initialNodes[i], "historical turn t-" + i + " keeps exact DOM node");
  }
  assert.ok(afterNodes2[5].textContent.includes("go test ./web/..."));

  // Tool finishes and assistant reply streams via pacer, then settles: historical turns t-0..t-4 STILL skipped!
  const msgs2b = makeTurns(6, "alpha");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs2b, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["t-5"], "switching t-5 from tool to reply only renders t-5");
  const msgs2Paced = makeTurns(6, "alpha stream chunk");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs2Paced, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "prefix streaming reply feeds stream pacer with 0 renderTurnBlock calls");
  // Settle while pacer had invalidated el._sig/el._dataSigAll -> must reconcile t-5 WITHOUT re-rendering t-0..t-4!
  H.T.setState({ agents: [{ pane_id: "w1:p1", name: "wk-1", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/proj" }] });
  H.T.setSup({ workers: [{ name: "wk-1", pane_id: "w1:p1", kind: "codex", status: "idle", task: "Task 1", cwd: "/tmp/proj", ended: false }] });
  H.T.resetRenderCalls();
  H.T.drawThread(msgs2Paced, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["t-5"], "post-pacer settle reconciles only t-5 while skipping t-0..t-4");
  assert.ok(H.getTurnNodes(wd)[5].textContent.includes("alpha stream chunk"));

  // Same-length content replacement on last turn must NOT falsely short-circuit!
  const msgsSameLen = makeTurns(6, "omega stream chunk");
  assert.equal("alpha stream chunk".length, "omega stream chunk".length);
  H.T.resetRenderCalls();
  H.T.drawThread(msgsSameLen, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["t-5"], "same-length content edit must not falsely short-circuit");
  assert.ok(H.getTurnNodes(wd)[5].textContent.includes("omega stream chunk"));

  // Appending a brand new turn t-6: only t-5 (isLastTurn flip) and t-6 (new) render!
  const msgs3 = msgsSameLen.concat([
    { kind: "user", turn_id: "t-6", text: "Prompt 6" },
    { kind: "assistant", turn_id: "t-6", text: "Reply 6" },
  ]);
  H.T.resetRenderCalls();
  H.T.drawThread(msgs3, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["t-5", "t-6"], "appending new turn must only render previous last turn and new turn");
}

// ─── 2. Chunked path (prevChunkState) incremental skip & backfill consistency ───
{
  const H = createHarness();
  H.T.setView("calico");
  H.T.setActiveWorker("w:chunk", "w2:p1");
  H.T.setState({ agents: [{ pane_id: "w2:p1", name: "wk-chunk", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/c" }] });
  H.T.setSup({ workers: [{ name: "wk-chunk", pane_id: "w2:p1", kind: "codex", status: "working", task: "Chunk Task", cwd: "/tmp/c", ended: false }] });

  const wd = H.getEl("#wd-thread");
  const runStartedAt = H.nowMs() - 2000;
  const makeChunkMsgs = (lastText, running = true) => {
    const out = [];
    for (let i = 0; i < 12; i++) {
      out.push({ kind: "user", turn_id: "c-" + i, text: "Step " + i });
      if (i === 11 && running) {
        out.push({ kind: "tool", turn_id: "c-11", step_id: "run-11", name: "Bash", status: "running", started_at: runStartedAt, input: lastText });
      } else {
        out.push({ kind: "assistant", turn_id: "c-" + i, text: i === 11 ? lastText : ("Ans " + i) });
      }
    }
    return out;
  };

  // Initial progressive tail window of 4 turns (c-8..c-11), backfill deferred.
  H.T.resetRenderCalls();
  H.T.drawThread(makeChunkMsgs("go test ./a", true), wd, "empty", { tailGroups: 4, deferBackfill: true, noBirthPace: true });
  assert.equal(wd._chunking, true, "must enter chunking mode");
  assert.deepEqual(H.getRenderCalls(), ["c-8", "c-9", "c-10", "c-11"], "tail window renders only tail 4 turns");
  assert.equal(wd._hasRunningStep, true, "running step flag set on chunked mount");
  const chunkTickerId = wd._tlTicker;
  assert.ok(chunkTickerId > 0 && H.intervals.has(chunkTickerId), "1s live ticker active on chunked running step");

  // Update ONLY c-11 while chunking: must skip c-8, c-9, c-10!
  H.T.resetRenderCalls();
  H.T.drawThread(makeChunkMsgs("go test ./a ./b", true), wd, "empty", { tailGroups: 4, deferBackfill: true, noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["c-11"], "chunked incremental patch must only re-render dirty tail turn c-11");
  assert.equal(wd._hasRunningStep, true, "running step flag preserved after chunked patch");
  assert.ok(wd._tlTicker > 0 && H.intervals.has(wd._tlTicker), "live ticker preserved after chunked patch");

  // Identical chunked redraw: 0 renderTurnBlock calls AND live ticker STILL alive!
  H.T.resetRenderCalls();
  H.T.drawThread(makeChunkMsgs("go test ./a ./b", true), wd, "empty", { tailGroups: 4, deferBackfill: true, noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "identical chunked redraw must skip all mounted tail turns");
  assert.equal(wd._hasRunningStep, true, "cached per-turn running flag keeps _hasRunningStep true");
  assert.ok(wd._tlTicker > 0 && H.intervals.has(wd._tlTicker), "cached per-turn timed flag keeps live ticker alive");

  // Finish backfill and verify full-thread short-circuit works seamlessly afterwards.
  wd._startBackfill();
  H.drainTimers(50);
  assert.equal(wd._chunking, false, "backfill completes cleanly");
  assert.equal(H.getTurnNodes(wd).length, 12, "all 12 turns mounted after backfill");
  H.T.resetRenderCalls();
  H.T.drawThread(makeChunkMsgs("go test ./a ./b", true), wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "post-backfill identical redraw hits dataSigAll short-circuit with 0 renders");
  assert.equal(wd._hasRunningStep, true, "post-backfill short-circuit preserves _hasRunningStep");
  const activeTickerId = wd._tlTicker;
  assert.ok(activeTickerId > 0 && H.intervals.has(activeTickerId), "post-backfill short-circuit preserves live ticker");

  // Running tool finishes -> ticker stops cleanly.
  H.T.resetRenderCalls();
  H.T.drawThread(makeChunkMsgs("Done running tests", false), wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["c-11"], "completing running step only re-renders c-11");
  assert.equal(wd._hasRunningStep, false, "running step clears once done");
  assert.equal(wd._tlTicker, 0, "live ticker stops once no running timed steps remain");
  assert.equal(H.intervals.has(activeTickerId), false, "live ticker interval cleared cleanly");
}

// ─── 3. Expand/collapse states & context changes NEVER falsely short-circuit ───
{
  const H = createHarness();
  H.T.setView("calico");
  H.T.setActiveWorker("w:exp", "w3:p1");
  H.T.setState({ agents: [{ pane_id: "w3:p1", name: "wk-exp", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/ws" }] });
  H.T.setSup({ workers: [{ name: "wk-exp", pane_id: "w3:p1", kind: "codex", status: "idle", task: "Initial brief body", cwd: "/tmp/ws", ended: false }] });

  const wd = H.getEl("#wd-thread");
  const msgs = [
    { kind: "user", turn_id: "e-0", text: "Initial brief body" },
    { kind: "assistant", turn_id: "e-0", text: "Ack" },
    { kind: "user", turn_id: "e-1", text: "Inspect files" },
    { kind: "tool", turn_id: "e-1", step_id: "r-1", name: "read_file", status: "done", input: "/tmp/ws/a.js", output: "ok-a" },
    { kind: "tool", turn_id: "e-1", step_id: "r-2", name: "read_file", status: "done", input: "/tmp/ws/b.js", output: "ok-b" },
    { kind: "tool", turn_id: "e-1", step_id: "s-1", name: "Bash", status: "done", input: "go test", output: "PASS" },
    { kind: "compaction", turn_id: "e-1", text: "Compacted summary" },
    { kind: "assistant", turn_id: "e-1", text: "Inspected." },
    { kind: "user", turn_id: "e-2", text: "Another turn" },
    { kind: "tool", turn_id: "e-2", step_id: "s-2", name: "Bash", status: "done", input: "echo hi", output: "hi" },
    { kind: "assistant", turn_id: "e-2", text: "Done." },
  ];

  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.equal(H.getRenderCalls().length, 3);
  const cap1Before = H.getTurnNodes(wd)[1].querySelector('.tl-capsule[data-capsule="e-1"]');
  assert.ok(cap1Before && !cap1Before.classList.contains("is-expanded"), "done capsule e-1 starts collapsed when fold is enabled");

  // 3a. Capsule expand (tlState.picks) must NOT short-circuit and must ONLY re-render e-1!
  H.T.pickTlRow(wd, "e-1", true);
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["e-1"], "expanding capsule e-1 must re-render ONLY e-1 (no false short-circuit)");
  const cap1After = H.getTurnNodes(wd)[1].querySelector('.tl-capsule[data-capsule="e-1"]');
  assert.ok(cap1After.classList.contains("is-expanded"), "capsule e-1 DOM updates to expanded");

  // Redraw again without changes -> 0 calls.
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "steady expanded state short-circuits");

  // 3b. Step <details> expand (tlState.openStepIds) must NOT short-circuit and must ONLY re-render e-1!
  wd._tlState.openStepIds.add("s-1");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["e-1"], "expanding step s-1 must re-render ONLY e-1");
  const detS1 = H.getTurnNodes(wd)[1].querySelector('details[data-det-step="s-1"]');
  assert.ok(detS1 && detS1.open, "step detail s-1 DOM opens in place");

  // 3c. Read-group expand (tlState.openGroupIds) must NOT short-circuit and must ONLY re-render e-1!
  wd._tlState.openGroupIds.add("grp:r-1:2");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["e-1"], "expanding read-group in e-1 must re-render ONLY e-1");
  const grpEl = H.getTurnNodes(wd)[1].querySelector('.tl-step[data-group-id="grp:r-1:2"]');
  assert.ok(grpEl && grpEl.classList.contains("is-group-open"), "read-group DOM updates to is-group-open");

  // 3d. Compaction separator expand (_openCompactKeys) must NOT short-circuit and must ONLY re-render e-1!
  if (!wd._openCompactKeys) wd._openCompactKeys = new Set();
  wd._openCompactKeys.add("e-1:cmp:0");
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["e-1"], "opening compaction separator in e-1 must re-render ONLY e-1");

  // 3e. Initial task brief manual state (_taskBriefManualState) must NOT short-circuit and must ONLY re-render e-0!
  wd._taskBriefManualState = "expanded";
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["e-0"], "expanding initial task brief must re-render ONLY e-0");
  const briefNode = H.getTurnNodes(wd)[0].querySelector('.msg.user.is-task-fold[data-initial-task="1"]');
  assert.ok(briefNode && briefNode.classList.contains("is-expanded"), "initial task brief DOM updates to expanded");

  // 3f. Global fold preference toggle (prefs.fold) must NOT short-circuit!
  H.T.store.set("fold", false);
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.equal(H.getRenderCalls().length, 3, "toggling prefs.fold() must invalidate all turns without false short-circuit");
  const cap2After = H.getTurnNodes(wd)[2].querySelector('.tl-capsule[data-capsule="e-2"]');
  assert.ok(cap2After && cap2After.classList.contains("is-expanded"), "capsule e-2 expands when fold preference is disabled");

  // 3g. Context cwd change must NOT short-circuit!
  H.T.setState({ agents: [{ pane_id: "w3:p1", name: "wk-exp", kind: "codex", status: "idle", is_agent: true, cwd: "/other/dir" }] });
  H.T.setSup({ workers: [{ name: "wk-exp", pane_id: "w3:p1", kind: "codex", status: "idle", task: "Initial brief body", cwd: "/other/dir", ended: false }] });
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, wd, "empty", { noBirthPace: true });
  assert.equal(H.getRenderCalls().length, 3, "changing worker cwd must not falsely short-circuit");

  // 3h. wrap_up ask closed by later user turn must re-render the ask turn!
  const wrapMsgs1 = [
    { kind: "user", turn_id: "w-0", text: "Wrap up?" },
    { kind: "ask", turn_id: "w-0", name: "wrap_up", text: "Proceed?", options: ["Yes", "No"] },
  ];
  H.T.drawThread(wrapMsgs1, wd, "empty", { noBirthPace: true });
  assert.ok(H.getTurnNodes(wd)[0].querySelector(".ask-card.open"), "wrap_up ask starts open");
  const wrapMsgs2 = wrapMsgs1.concat([
    { kind: "user", turn_id: "w-1", text: "Yes" },
    { kind: "assistant", turn_id: "w-1", text: "Continuing" },
  ]);
  H.T.resetRenderCalls();
  H.T.drawThread(wrapMsgs2, wd, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), ["w-0", "w-1"], "new user turn closes prior wrap_up ask and re-renders both");
  assert.equal(H.getTurnNodes(wd)[0].querySelector(".ask-card.open"), null, "wrap_up ask is no longer open after user reply");
}

// ─── 4. Fullscreen openChat SSE rAF coalescing & cancel on close / session switch ───
{
  const H = createHarness();
  H.T.setView("pane", "p1");
  H.T.setState({
    agents: [
      { pane_id: "p1", name: "wk-fs-1", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/p1" },
      { pane_id: "p2", name: "wk-fs-2", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/p2" },
    ],
  });

  const th = H.getEl("#thread");
  H.T.openChat("p1");
  const es1 = H.openedES[H.openedES.length - 1];
  H.T.resetDrawCalls();
  H.T.resetRenderCalls();

  // Burst of 4 rapid SSE patches in one frame must coalesce into ONE rAF + ONE drawThread!
  es1.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "fs-1", text: "Stream test" },
      { kind: "assistant", turn_id: "fs-1", text: "A" },
    ],
  });
  es1.emit("patch", { base: 0, pos: 1, append_text: "B" });
  es1.emit("patch", { base: 0, pos: 1, append_text: "C" });
  es1.emit("patch", { base: 0, pos: 1, append_text: "D" });

  assert.equal(H.getDrawCalls().length, 0, "openChat patch events must wait for rAF instead of drawing synchronously");
  assert.equal(H.getRAFCount(), 1, "multiple rapid patches must coalesce into a single rAF");

  H.flushRAF(1);
  assert.equal(H.getDrawCalls().length, 1, "flushing 1 rAF executes exactly one coalesced drawThread");
  assert.ok(th.textContent.includes("ABCD"), "coalesced draw renders all 4 accumulated patch deltas");

  // Legacy 'messages' SSE also coalesces into one rAF with latest payload.
  H.T.resetDrawCalls();
  const rafBeforeMsgs = H.getRAFCount();
  es1.emit("messages", [
    { kind: "user", turn_id: "fs-1", text: "Stream test" },
    { kind: "assistant", turn_id: "fs-1", text: "OLD_MSG" },
  ]);
  const msgRafId = H.T.getChatPatchRAF();
  es1.emit("messages", [
    { kind: "user", turn_id: "fs-1", text: "Stream test" },
    { kind: "assistant", turn_id: "fs-1", text: "LATEST_MSG" },
  ]);
  assert.equal(H.getDrawCalls().length, 0, "openChat messages events must coalesce via rAF");
  assert.equal(H.getRAFCount() - rafBeforeMsgs, 1, "rapid messages events share a single rAF");
  assert.equal(H.T.getChatPatchRAF(), msgRafId, "second messages event reuses pending chatPatchDrawRAF");
  H.flushRAF(1);
  assert.equal(H.getDrawCalls().length, 1, "flushing rAF draws once for coalesced messages");
  assert.equal(H.T.getChatPatchRAF(), 0, "chatPatchDrawRAF clears after flush");
  assert.ok(th.textContent.includes("LATEST_MSG") && !th.textContent.includes("OLD_MSG"), "latest coalesced messages payload wins");

  // Non-working live event flushes pending patch immediately so state stays ordered.
  H.T.resetDrawCalls();
  es1.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "fs-1", text: "Stream test" },
      { kind: "assistant", turn_id: "fs-1", text: "BEFORE_WAIT" },
    ],
  });
  assert.equal(H.getDrawCalls().length, 0);
  assert.ok(H.T.getChatPatchRAF() > 0, "patch queues chatPatchDrawRAF");
  es1.emit("live", { status: "waiting" });
  assert.equal(H.getDrawCalls().length, 1, "non-working live event must flush pending patch immediately");
  assert.equal(H.T.getChatPatchRAF(), 0, "flushing on non-working live cancels pending chatPatchDrawRAF");
  assert.ok(th.textContent.includes("BEFORE_WAIT"));

  // Cancel pending rAF on closeStream() -> must NOT draw after close!
  H.T.resetDrawCalls();
  const rafBeforeClose = H.getRAFCount();
  es1.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "fs-1", text: "Stream test" },
      { kind: "assistant", turn_id: "fs-1", text: "SHOULD_NOT_PAINT_AFTER_CLOSE" },
    ],
  });
  assert.equal(H.getRAFCount() - rafBeforeClose, 1, "patch queued before closeStream");
  assert.ok(H.T.getChatPatchRAF() > 0);
  H.T.closeStream();
  assert.equal(H.T.getChatPatchRAF(), 0, "closeStream must clear chatPatchDrawRAF");
  assert.equal(H.getRAFCount(), rafBeforeClose, "closeStream must cancel pending chat patch rAF");
  H.flushRAF(2);
  assert.equal(H.getDrawCalls().length, 0, "no draw occurs after closeStream");
  assert.ok(!th.textContent.includes("SHOULD_NOT_PAINT_AFTER_CLOSE"), "closed session patch never paints");

  // Cancel pending rAF on direct session switch p1 -> p2 -> zero cross-session contamination!
  H.T.openChat("p1");
  const es1b = H.openedES[H.openedES.length - 1];
  H.T.resetDrawCalls();
  const rafBeforeSwitch = H.getRAFCount();
  es1b.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "fs-1b", text: "Old session" },
      { kind: "assistant", turn_id: "fs-1b", text: "SESSION_P1_LEAK" },
    ],
  });
  assert.equal(H.getRAFCount() - rafBeforeSwitch, 1, "p1 patch queued before switch");
  assert.ok(H.T.getChatPatchRAF() > 0);
  H.T.setView("pane", "p2");
  H.T.resetChat();
  H.T.openChat("p2");
  const es2 = H.openedES[H.openedES.length - 1];
  assert.equal(H.T.getChatPatchRAF(), 0, "switching to p2 clears p1 chatPatchDrawRAF");
  assert.equal(H.getRAFCount(), rafBeforeSwitch, "switching to p2 cancels p1 pending rAF");
  H.flushRAF(2);
  assert.ok(!th.textContent.includes("SESSION_P1_LEAK"), "p1 pending patch must never bleed into p2");

  // Verify p2 streams cleanly and flushes final patch on gone.
  es2.emit("patch", {
    base: 0, from: 0,
    msgs: [
      { kind: "user", turn_id: "fs-2", text: "New session" },
      { kind: "assistant", turn_id: "fs-2", text: "SESSION_P2_FINAL" },
    ],
  });
  assert.ok(H.T.getChatPatchRAF() > 0, "p2 patch coalesced in rAF");
  es2.emit("gone", {});
  assert.ok(th.textContent.includes("SESSION_P2_FINAL"), "gone event flushes pending p2 patch before closing stream");
  assert.equal(H.T.getChatPatchRAF(), 0, "gone clears pending rAF cleanly");
}

// ─── 1b. The same messages back with the cursor for older ones: a chat shorter than its view asks for them ───
{
  const H = createHarness();
  H.T.setView("ext");
  const x = H.getEl("#x-thread");
  const msgs = [
    { kind: "assistant", turn_id: "turn-0", text: "the tail of a long turn" },
    { kind: "user", turn_id: "turn-9", text: "last ask" },
    { kind: "assistant", turn_id: "turn-9", text: "done" },
  ];
  H.T.drawThread(msgs, x, "empty", { noBirthPace: true }); // drawn from the cache, the cursor not known yet
  x._earlierURL = (c) => "/api/transcript?before=" + c;
  x._liveEarlier = 4096;
  H.T.resetRenderCalls();
  H.T.drawThread(msgs, x, "empty", { noBirthPace: true });
  assert.deepEqual(H.getRenderCalls(), [], "nothing is drawn again");
  assert.ok(x._autoLoadEarlierTimer, "older messages are asked for");
  // The worker drawer's own same-messages returns skip drawThread: they ask too.
  assert.equal(appSrc.match(/scheduleAutoLoadEarlier\(wdThreadEl\);[^\n]*\n\s+return;/g)?.length, 2);
}

// ─── 1c. A pane's transcript starting over: paging starts over, a page on its way for the old one never lands ───
{
  const H = createHarness();
  H.T.setView("pane", "p1");
  H.T.setState({ agents: [{ pane_id: "p1", name: "codex-1", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/p1" }] });
  H.T.openChat("p1");
  const th = H.getEl("#thread"), es = H.openedES[H.openedES.length - 1];
  es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "turn-900", text: "hi" }], earlier: 900 });
  H.flushRAF(2);
  const gen = th._earlierGen, url = th._earlierURL;
  Object.assign(th, { _older: [{ kind: "user", turn_id: "turn-300", text: "old" }], _olderEarlier: 300, _loadingEarlier: true });
  es.emit("reset", {});
  assert.ok(th._earlierGen > gen && !th._loadingEarlier && th._older === null && th._olderEarlier === 0, "the old transcript's paging is dropped");
  assert.equal(th._earlierURL, url, "and the pane still pages back");
  // Not before the new transcript's first messages: older ones would have no live view to join.
  th._liveEarlier = 900;
  H.T.loadEarlier(th);
  assert.ok(th._msgs === null && !th._loadingEarlier, "no page before the first messages");
  es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "turn-900", text: "hi" }], earlier: 900 });
  H.flushRAF(2);
  H.T.loadEarlier(th);
  assert.ok(th._loadingEarlier, "then it pages back");
}

// ─── 4b. One pane shown by the pane view and the Worker drawer: one feed, each view its own thread ───
{
  const H = createHarness();
  const agent = (binding) => ({ pane_id: "s1", name: "wk-s", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/s", binding });
  H.T.setView("pane", "s1");
  H.T.setState({ agents: [agent("b1")] });
  H.T.setSup({ workers: [{ name: "wk-s", pane_id: "s1", kind: "codex", status: "working", task: "Shared", cwd: "/tmp/s", ended: false }] });
  const th = H.getEl("#thread"), wd = H.getEl("#wd-thread");
  const texts = (el) => Array.from(el._msgs || [], (m) => m.text);
  const Q = { kind: "user", turn_id: "sh-1", text: "Q" };
  H.T.openChat("s1");
  const es = H.openedES[H.openedES.length - 1];
  es.emit("meta", { kind: "codex", status: "working", structured: true });
  es.emit("patch", { base: 0, from: 0, sync: 7, seq: 1, msgs: [Q, { kind: "assistant", turn_id: "sh-1", text: "A" }] });
  es.emit("live", { status: "working", tail: "thinking" });
  H.flushRAF(1);

  // The drawer joins late: no second SSE, and it starts from the feed's newest view and live card, not the next event.
  H.T.setActiveWorker("wk-s", "s1");
  const opened = H.openedES.length;
  H.T.openWorkerDrawerStream();
  assert.equal(H.openedES.length, opened, "one SSE for one pane in both views");
  assert.deepEqual(texts(wd), ["Q", "A"], "the late view starts from the feed's newest view");
  assert.equal(H.T.getWdLastLive()?.tail, "thinking", "and its live card");
  H.flushRAF(2);

  // Each patch lands in each view's own list at once; one frame draws each view once.
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "B", sync: 7, seq: 2 });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "C", sync: 7, seq: 3 });
  assert.deepEqual([texts(th), texts(wd)], [["Q", "ABC"], ["Q", "ABC"]]);
  assert.notEqual(th._msgs, wd._msgs, "each view keeps its own list");
  assert.ok(H.T.getChatPatchRAF() > 0, "both draws wait for the frame");
  H.T.resetDrawCalls();
  H.flushRAF(1);
  const drawn = H.getDrawCalls().map((c) => c.id);
  assert.deepEqual([drawn.filter((id) => id === "thread").length, drawn.filter((id) => id === "wd-thread").length], [1, 1], "one draw per view: " + drawn);
  assert.equal(H.T.getChatPatchRAF(), 0);

  // An increment not on top of what the feed holds is dropped, and the feed reads the chat again.
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "X", sync: 7, seq: 9 });
  const es2 = H.openedES[H.openedES.length - 1];
  assert.ok(es2 !== es && es.readyState === 2 && H.openedES.length === opened + 1, "read again on one new connection");
  assert.deepEqual([texts(th), texts(wd)], [["Q", "ABC"], ["Q", "ABC"]], "the mismatched increment never lands");
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "LATE", sync: 7, seq: 4 });
  assert.deepEqual(texts(th), ["Q", "ABC"], "nor the old connection's late ones");
  es2.emit("patch", { base: 0, from: 0, sync: 8, seq: 1, msgs: [Q, { kind: "assistant", turn_id: "sh-1", text: "ABCD" }] });
  assert.deepEqual([texts(th), texts(wd)], [["Q", "ABCD"], ["Q", "ABCD"]], "the new connection's whole view starts over");

  // A thread reset outside the feed takes the feed's whole view with the next increment, not a tail without its head.
  H.T.resetChat();
  es2.emit("patch", { base: 0, from: 1, pos: 1, append_text: "E", sync: 8, seq: 2 });
  assert.deepEqual([texts(th), texts(wd)], [["Q", "ABCDE"], ["Q", "ABCDE"]]);
  // An increment without a version never lands on a versioned feed: the feed reads the chat again.
  es2.emit("patch", { base: 0, from: 1, pos: 1, append_text: "F" });
  const es3 = H.openedES[H.openedES.length - 1];
  assert.ok(es3 !== es2 && es2.readyState === 2, "read again on a new connection");
  assert.deepEqual([texts(th), texts(wd)], [["Q", "ABCDE"], ["Q", "ABCDE"]], "the unversioned increment never lands");
  // An older Hub's patches carry no version: its whole view first, then its increments as they come.
  es3.emit("patch", { base: 0, from: 0, msgs: [Q, { kind: "assistant", turn_id: "sh-1", text: "ABCDE" }] });
  es3.emit("patch", { base: 0, from: 1, pos: 1, append_text: "F" });
  assert.deepEqual(texts(wd), ["Q", "ABCDEF"]);

  // The pane view leaves: the drawer keeps reading, the view that left takes nothing more; the last out closes the SSE.
  H.T.closeStream();
  es3.emit("patch", { base: 0, from: 1, pos: 1, append_text: "G" });
  assert.equal(es3.readyState, 1, "the drawer still reads");
  assert.deepEqual([texts(th)[1], texts(wd)[1]], ["ABCDEF", "ABCDEFG"]);
  H.flushRAF(2);
  H.T.closeWorkerDrawerStream();
  assert.equal(es3.readyState, 2, "the last view out closes the SSE");
  assert.equal(H.T.getChatPatchRAF(), 0);

  // A rebound pane (another run): the drawer's view gets its own feed, never the old run's view.
  H.T.openChat("s1");
  const esOld = H.openedES[H.openedES.length - 1];
  esOld.emit("patch", { base: 0, from: 0, sync: 9, seq: 1, msgs: [{ kind: "user", turn_id: "old", text: "OLD RUN" }] });
  H.T.setState({ agents: [agent("b2")] });
  H.T.openWorkerDrawerStream();
  const esNew = H.openedES[H.openedES.length - 1];
  assert.ok(esNew !== esOld && esOld.readyState === 1, "another run, another feed");
  assert.ok(!texts(wd).includes("OLD RUN"), "the old run's view never reaches the new run's");
  H.T.closeStream();
  assert.equal(esOld.readyState, 2);
  H.T.closeWorkerDrawerStream();
  assert.equal(esNew.readyState, 2);

  // An outside session: its snapshot fills in only before the stream sends anything; the stream's view wins after.
  H.T.setView("ext");
  H.T.setExtCur("x1");
  H.T.openExt("x1");
  const x = H.getEl("#x-thread"), esX = H.openedES[H.openedES.length - 1];
  assert.match(esX.url, /\/api\/external\/x1\/chat$/);
  H.T.chatFeedSnapshot(x, { base: 0, from: 0, sync: 20, seq: 1, msgs: [{ kind: "user", turn_id: "x", text: "SNAP" }] });
  assert.deepEqual(texts(x), ["SNAP"], "before the stream: the snapshot");
  esX.emit("patch", { base: 0, from: 0, sync: 21, seq: 1, msgs: [{ kind: "user", turn_id: "x", text: "LIVE" }] });
  esX.emit("patch", { base: 0, from: 0, pos: 0, append_text: "!", sync: 21, seq: 2 });
  H.T.chatFeedSnapshot(x, { base: 0, from: 0, sync: 22, seq: 1, msgs: [{ kind: "user", turn_id: "x", text: "STALE" }] });
  assert.deepEqual(texts(x), ["LIVE!"], "after it, a late snapshot never lands");
  H.flushRAF(1);
  assert.ok(x.textContent.includes("LIVE!"), "drawn on the frame");
  H.T.closeExt();
  assert.equal(esX.readyState, 2);
}

// ─── 5. Pane chat time + copy bars: agent #thread only, copy reads the latest msgs ───
async function paneMsgActsTest() {
  const H = createHarness();
  const copied = [];
  H.ctx.isSecureContext = true;
  H.ctx.navigator.clipboard.writeText = async (t) => { copied.push(t); };
  H.T.setView("pane", "p1");
  H.T.setState({ agents: [{ pane_id: "p1", name: "codex-1", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/p1" }] });
  const th = H.getEl("#thread");
  const clickFns = [];
  const addListener = th.addEventListener;
  th.addEventListener = (type, fn, opt) => { if (type === "click") clickFns.push(fn); return addListener.call(th, type, fn, opt); };
  const click = async (btn) => {
    for (const fn of clickFns) fn({ target: btn, detail: 1, preventDefault() {}, stopPropagation() {} });
    await new Promise((r) => setImmediate(r));
  };
  const bars = (el = th) => H.getTurnNodes(el).map((t) => t.children.filter((c) => c.classList.contains("msg-acts")));
  const draw = (msgs, el = th) => H.T.drawThread(msgs, el, "empty", { noBirthPace: true });

  const fence = "\x60\x60\x60";
  const reply1 = "Reply:\n\n" + fence + "js\nx()\n" + fence;
  const base = [
    { kind: "user", turn_id: "c-1", text: "hello **world**\n\n附件：\n/tmp/a.txt", started_at: 5000 },
    { kind: "assistant", turn_id: "c-1", text: reply1, started_at: 6000 },
    { kind: "user", turn_id: "c-2", text: "[image:~/.calico/images/abc123.png]", started_at: 7000 },
    { kind: "assistant", turn_id: "c-2", text: "ok" },
  ];
  draw(base);
  assert.deepEqual(H.getTurnNodes(th)[0].children.map((c) => c.dataset.segKey), ["u", "acts:u", "rep:0", "acts:rep:0"], "bars are sibling segments, never inside the streamed .msg");
  const [[uBar, aBar], [mediaBar, okBar]] = bars();
  assert.ok(uBar.classList.contains("is-mine") && !aBar.classList.contains("is-mine"));
  assert.deepEqual(uBar.children.map((c) => c.className), ["t", "copy-btn"], "user: time, then copy");
  assert.deepEqual(aBar.children.map((c) => c.className), ["copy-btn", "t"], "assistant: copy, then time");
  assert.match(uBar.children[0].textContent, /^\d\d:\d\d$/);
  assert.ok(uBar.children[0].getAttribute("title"), "full date-time on hover");
  assert.equal(uBar.children[1].getAttribute("data-copy-msg"), "u:0");
  assert.equal(aBar.children[0].getAttribute("data-copy-msg"), "a:1");
  assert.ok(!uBar.children[1].hasAttribute("data-copy"), "must not hit the main conversation's [data-copy] route");
  assert.deepEqual(mediaBar.children.map((c) => c.className), ["t"], "attachment-only message: time only");
  assert.deepEqual(okBar.children.map((c) => c.className), ["copy-btn"], "no started_at: no time");

  await click(uBar.children[1]);
  await click(aBar.children[0]);
  assert.deepEqual(copied, ["hello **world**", reply1], "user copy drops the attachment block; assistant copy keeps raw Markdown");
  assert.ok(aBar.children[0].hasAttribute("data-copied"), "copy flashes its check");

  // Equal-length text replacement and a new started_at both reach the bar and the copy.
  const reply2 = reply1.replace("x()", "y()");
  const next = base.map((m) => ({ ...m }));
  next[1] = { ...next[1], text: reply2, started_at: 6000 + 61000 };
  const oldTitle = aBar.children[1].getAttribute("title");
  draw(next);
  const aBar2 = bars()[0][1];
  assert.notEqual(aBar2.children[1].getAttribute("title"), oldTitle, "changed started_at re-renders the time");
  await click(aBar2.children[0]);
  assert.equal(copied[copied.length - 1], reply2, "equal-length replacement copies the new text");

  // Prepended older messages shift indices; bars follow and copy the right message.
  const older = [
    { kind: "user", turn_id: "c-0", text: "older ask", started_at: 1000 },
    { kind: "assistant", turn_id: "c-0", text: "older reply", started_at: 2000 },
  ];
  draw(older.concat(next));
  const after = bars();
  assert.equal(after[1][1].children[0].getAttribute("data-copy-msg"), "a:3");
  await click(after[1][1].children[0]);
  assert.equal(copied[copied.length - 1], reply2);
  await click(after[0][0].children[1]);
  assert.equal(copied[copied.length - 1], "older ask");

  // A personal session this Hub started (duty), its session known (its actions say fork), also forks: each question, and a finished turn's final reply.
  const forkState = (status, kind = "codex", session = "s-1") => H.T.setState({ agents: [{ pane_id: "p1", name: kind + "-1", kind, status, is_agent: true, cwd: "/tmp/p1", duty: "on", session,
    actions: { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", echo: true, ...(session ? { fork: true } : {}) } }] });
  // A bar's own controls only: the parser lists the buttons' svg parts as children too.
  const acts = (bar) => bar.children.filter((c) => c.tagName === "BUTTON" || c.classList.contains("t")).map((c) => c.className);
  const forkOf = (bar) => bar.children.filter((c) => c.tagName === "BUTTON" && c.classList.contains("fork-btn")).map((c) => c.getAttribute("data-fork-msg"));
  forkState("idle");
  draw(base.map((m) => ({ ...m })));
  const [[fu, fa], [, fo]] = bars();
  assert.deepEqual(acts(fu), ["t", "copy-btn", "fork-btn"], "question: time, copy, fork");
  assert.deepEqual(forkOf(fu), ["u:0"]);
  assert.deepEqual(acts(fa), ["copy-btn", "fork-btn", "t"], "final reply: copy, fork, time");
  assert.deepEqual(forkOf(fa), ["a:1"]);
  assert.deepEqual(acts(fo), ["copy-btn", "fork-btn"]);
  assert.deepEqual(forkOf(fo), ["a:3"]);
  assert.equal(th._forkSession, "s-1", "the fork names the session its messages were drawn from");
  forkState("working");
  draw(base.map((m) => ({ ...m })));
  assert.deepEqual(acts(bars()[1][1]), ["copy-btn"], "a reply of a turn still working does not fork");
  assert.deepEqual(forkOf(bars()[0][1]), ["a:1"], "an earlier turn's reply still forks");
  forkState("idle", "codex", "");
  draw(base.map((m) => ({ ...m })));
  assert.deepEqual(bars().flat().map(forkOf).flat(), [], "no session known yet: nothing forks");
  assert.equal(th._forkSession, "");
  // Messages came first: once the session and duty are in, renderHead draws them again, once.
  let redraws = 0;
  const head = () => H.T.redrawWhenForkable(th, H.T.find("p1"));
  th._msgs = base.map((m) => ({ ...m }));
  th._redraw = () => { redraws++; draw(th._msgs); };
  forkState("idle");
  head();
  head();
  assert.equal(redraws, 1);
  assert.equal(th._forkSession, "s-1");
  assert.deepEqual(forkOf(bars()[0][0]), ["u:0"]);
  // Drawn under one session, its duty coming with another: never drawn under the new one.
  H.T.setState({ agents: [{ pane_id: "p1", name: "codex-1", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/p1", session: "s-1" }] });
  draw(th._msgs);
  forkState("idle", "codex", "s-2");
  head();
  assert.equal(redraws, 1, "another session: no redraw");
  assert.equal(th._forkSession, "");
  th._msgs = null; th._redraw = null;
  // As the hub tags a Claude Code turn: prose that work follows is an interim note in that run (block), the last the
  // final reply. While it works, a note work follows copies but does not fork; the reply only a compaction notice
  // follows does.
  forkState("working", "claude");
  const compacted = [
    { kind: "user", turn_id: "k-1", text: "look", started_at: 1000, first: true },
    { kind: "assistant", turn_id: "k-1", phase: "interim", block: "k-t", text: "LOOKING", started_at: 2000, work: { items: 2, command: 1, notes: 1, from: 0 } },
    { kind: "tool", turn_id: "k-1", block: "k-t", step_id: "k-t", name: "Bash", category: "command", status: "done", input: "ls", output: "ok" },
    { kind: "assistant", turn_id: "k-1", text: "FOUND", started_at: 3000 },
    { kind: "compaction", turn_id: "k-1", text: "Compacted summary" },
  ];
  draw(compacted);
  assert.deepEqual(H.getTurnNodes(th)[0].children.map((c) => c.dataset.segKey).slice(0, 7), ["u", "acts:u", "int:0", "acts:int:0", "cap:k-1", "rep:0", "acts:rep:0"]);
  assert.ok(H.getTurnNodes(th)[0].children[2].textContent.includes("LOOKING"), "the note stays prose, out of its run");
  const lookBar = bars()[0][1];
  assert.deepEqual(acts(lookBar), ["copy-btn", "t"], "the note: copy, time");
  await click(lookBar.children[0]);
  assert.equal(copied[copied.length - 1], "LOOKING");
  forkState("idle", "claude");
  draw(compacted);
  assert.deepEqual(H.getTurnNodes(th)[0].children.map((c) => c.dataset.segKey), ["u", "acts:u", "cap:k-1:worked", "rep:0", "acts:rep:0", "cmp:k-1:cmp:0"], "work over: folded, the compaction still after the reply");
  assert.deepEqual(bars()[0].map(forkOf), [["u:0"], ["a:3"]], "the final reply before a compaction forks");
  forkState("idle", "codex");
  draw([
    { kind: "user", turn_id: "k-2", text: "look", started_at: 1000, first: true },
    { kind: "assistant", turn_id: "k-2", phase: "final", text: "SAID_FINAL", started_at: 2000 },
    { kind: "tool", turn_id: "k-2", block: "k-u", step_id: "k-u", name: "Bash", category: "command", status: "done", input: "ls", output: "ok", work: { items: 1, command: 1, from: 0 } },
  ]);
  assert.deepEqual(bars()[0].map(forkOf), [["u:0"], []], "a reply work follows does not fork");

  // Calico's own panes and other threads stay untouched: a worker's pane (no duty mark), running its conversation.
  H.T.setState({ agents: [{ pane_id: "p1", name: "codex-1", kind: "codex", status: "idle", is_agent: true, cwd: "/tmp/p1", session: "s-1" }] });
  H.T.setSup({ workers: [{ name: "codex-1", pane_id: "p1", kind: "codex", session: "s-1", status: "idle", task: "", cwd: "/tmp/p1", ended: false }] });
  draw(base.map((m) => ({ ...m })));
  assert.equal(bars().flat().length, 0, "no bars in a Calico-owned pane");
  assert.equal(th._copyMsgs, null);
  const wd = H.getEl("#wd-thread");
  draw(base, wd);
  assert.equal(bars(wd).flat().length, 0, "no bars in #wd-thread");
}

// ─── 5b. A self-started Claude pane: the tail reply forks once its turn is over, whichever reports that last ───
async function paneForkOnStatusTest() {
  const H = createHarness();
  const th = H.getEl("#thread");
  const own = { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", echo: true, fork: true };
  const setSt = (status, session = "s-1") => H.T.setState({ agents: [
    { pane_id: "p1", name: "claude-1", kind: "claude", status, is_agent: true, cwd: "/tmp/p1", duty: "on", session, actions: own },
    { pane_id: "p2", name: "claude-2", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/p2", duty: "on", session: "s-9", actions: own },
  ] });
  const forks = () => H.getTurnNodes(th).flatMap((t) => t.children.filter((c) => c.classList.contains("msg-acts")))
    .flatMap((bar) => bar.children.filter((c) => c.tagName === "BUTTON" && c.classList.contains("fork-btn")).map((c) => c.getAttribute("data-fork-msg")));
  const turn = (id) => [
    { kind: "user", turn_id: id, text: "ask " + id, started_at: 1000 },
    { kind: "assistant", turn_id: id, text: "FINAL_" + id, started_at: 2000 },
  ];
  let es;
  // p1 working under s-1, its patch waiting for the frame.
  const open = (msgs = turn("f-1")) => {
    H.T.setView("pane", "p1");
    setSt("working");
    H.T.resetChat();
    H.T.openChat("p1");
    es = H.openedES[H.openedES.length - 1];
    es.emit("patch", { base: 0, from: 0, msgs });
  };
  const head = (status, session) => { if (status) setSt(status, session); H.T.renderHead(); };
  const live = (l) => es.emit("live", l);
  const settle = () => H.flushRAF(2);
  const draws = (fn) => { H.T.resetDrawCalls(); fn(); settle(); return H.getDrawCalls().length; };

  // As reported: the live stream ends the turn (drawing the pending patch) while the pane still says working, then
  // the pane says done. Refreshes that change nothing draw nothing; two for the same change draw once.
  for (const said of ["done", "idle"]) {
    open();
    live({ status: said });
    settle();
    assert.deepEqual(forks(), ["u:0"], said + ": the pane still works, its reply does not fork yet");
    assert.equal(draws(() => { head(); live({ status: said }); }), 0, said + ": nothing changed, nothing drawn");
    assert.equal(draws(() => { head("done"); head("done"); }), 1, said + ": the pane's done draws once");
    assert.deepEqual([forks(), th._forkSession], [["u:0", "a:1"], "s-1"], said + " then the pane done: the final reply forks");
    assert.equal(draws(() => { head(); live({ status: said }); }), 0, said + ": settled");
  }
  // The other way round.
  open();
  settle();
  head("done");
  live({ status: "done" });
  settle();
  assert.deepEqual(forks(), ["u:0", "a:1"], "the pane done, then the stream");
  // Still streaming: the pane's done alone does not end the turn.
  open();
  live({ status: "working", tail: "running go test" });
  settle();
  head("done");
  settle();
  assert.deepEqual(forks(), ["u:0"], "still streaming: no fork on the reply in progress");
  live({ status: "done" });
  settle();
  assert.deepEqual(forks(), ["u:0", "a:1"], "then the stream ends");

  // As reported: the pane done, then the same pane on another session before the queued draw runs. Neither that
  // draw nor the streaming branch draws the old messages under the new session; back on its own, it draws.
  open();
  live({ status: "idle" });
  settle();
  head("done");
  head("done", "s-2");
  settle();
  assert.deepEqual([forks(), th._forkSession], [["u:0"], "s-1"], "the queued draw finds another session: not drawn");
  head("done", "s-1");
  settle();
  assert.deepEqual(forks(), ["u:0", "a:1"], "its own session again: drawn");
  assert.equal(draws(() => { head("working", "s-2"); live({ status: "working", tail: "next" }); }), 0, "streaming under another session: not drawn");
  assert.equal(th._forkSession, "s-1");
  // A draw queued for p1 runs after the switch to p2: p1's messages never draw there.
  open();
  live({ status: "idle" });
  settle();
  head("done");
  H.T.setView("pane", "p2");
  H.T.resetChat();
  H.T.openChat("p2");
  settle();
  assert.ok(!th.textContent.includes("FINAL_f-1") && forks().length === 0, "p1's queued draw stays out of p2");

  // Held on an approval or retrying, by the pane and the live stream alike, the turn is not over: only the tail reply
  // loses its fork, an earlier turn's keeps it, and done brings it back.
  open([...turn("f-1"), ...turn("f-2")]);
  live({ status: "done" });
  head("done");
  settle();
  assert.deepEqual(forks(), ["u:0", "a:1", "u:2", "a:3"]);
  const approval = { id: "a1", question: "Allow go test?", choices: [{ text: "Yes" }] };
  for (const l of [{ status: "blocked", asking: true, approval }, { status: "retrying" }]) {
    head(l.status);
    live(l);
    settle();
    assert.deepEqual(forks(), ["u:0", "a:1", "u:2"], l.status + ": the tail reply holds its fork, the earlier turn's stays");
    head("done");
    live({ status: "done" });
    settle();
    assert.deepEqual(forks(), ["u:0", "a:1", "u:2", "a:3"], l.status + " then done: it forks again");
  }
}

// ─── 6. Pane chat process: prose inline while working, "Worked for" fold once a final reply lands ───
async function paneWorkedFoldTest() {
  const H = createHarness();
  H.T.setView("pane", "p1");
  const setStatus = (status, kind = "codex") => H.T.setState({ agents: [{ pane_id: "p1", name: kind + "-1", kind, status, is_agent: true, cwd: "/tmp/p1" }] });
  setStatus("working");
  const th = H.getEl("#thread");
  const clickFns = [], toggleFns = [];
  const addListener = th.addEventListener;
  th.addEventListener = (type, fn, opt) => { if (type === "click") clickFns.push(fn); if (type === "toggle") toggleFns.push(fn); return addListener.call(th, type, fn, opt); };
  const click = (btn) => { for (const fn of clickFns) fn({ target: btn, detail: 1, preventDefault() {}, stopPropagation() {} }); };
  const draw = (msgs, el = th) => { H.T.drawThread(msgs, el, "empty", { noBirthPace: true }); H.flushRAF(2); };
  const turn = (el = th) => { const ts = H.getTurnNodes(el); return ts[ts.length - 1]; };
  const keys = () => turn().children.map((c) => c.dataset.segKey);
  const inlineProse = (el = th) => turn(el).children.filter((c) => c.classList.contains("is-interim")).map((c) => c.textContent.trim());
  const worked = (el = th) => turn(el).querySelectorAll(".tl-capsule").filter((c) => c.dataset.capsule.endsWith(":worked"));
  const workedLabel = () => worked()[0].querySelector(".tl-cap-summary").textContent;

  const u = { kind: "user", turn_id: "w-1", text: "查一下缓存", started_at: 10000 };
  const n1 = { kind: "assistant", turn_id: "w-1", phase: "interim", text: "NOTE_ONE 先看缓存实现。", started_at: 12000 };
  const t1 = { kind: "tool", turn_id: "w-1", step_id: "tool:a", name: "shell", category: "command", input: "cat lru.go", output: "ok", status: "done", started_at: 13000, duration_ms: 1000 };
  const n2 = { kind: "assistant", turn_id: "w-1", phase: "interim", text: "NOTE_TWO 再跑测试。", started_at: 20000 };
  const t2run = { kind: "tool", turn_id: "w-1", step_id: "tool:b", name: "shell", category: "command", input: "go test", status: "running", started_at: 21000 };
  const t2 = { ...t2run, output: "PASS", status: "done", duration_ms: 5000 };
  const fin = { kind: "assistant", turn_id: "w-1", phase: "final", text: "FINAL_ANSWER 全部通过。", started_at: 33000 };
  // As the hub tags them (chat_turns.go): a run's steps and the notes between them carry its block (its first step's
  // id), its first item the whole run's work (summarizeWork: its steps' times).
  const run = (work, ...items) => items.map((m, i) => ({ ...m, block: items.find((x) => x.step_id).step_id, ...(i ? {} : { work: { ...work, from: 0 } }) }));
  const working = [u, ...run({ items: 4, command: 2, notes: 2, started_at: 13000, duration_ms: 8000 }, n1, t1, n2, t2run)];
  const done = [u, ...run({ items: 4, command: 2, notes: 2, started_at: 13000, duration_ms: 13000 }, n1, t1, n2, t2), fin];
  const runA = run({ items: 2, command: 1, notes: 1, started_at: 13000, duration_ms: 1000 }, n1, t1);
  const noFinal = [u, ...run({ items: 3, command: 1, notes: 2, started_at: 13000, duration_ms: 1000 }, n1, t1, n2)];

  // Working: every process sentence is inline prose, interleaved with the compact tool capsules.
  draw(working);
  assert.deepEqual(keys(), ["u", "acts:u", "int:0", "acts:int:0", "cap:w-1", "int:1", "acts:int:1", "cap:w-1:seg1"]);
  assert.equal(worked().length, 0);
  assert.equal(turn().querySelectorAll(".tl-capsule")[0].querySelector(".tl-cap-summary").textContent, "用时 1 秒 · 运行 1 条命令", "a run its notes cut says what its part did, not the whole run's work");

  // An explicit final folds right away, even while the pane still reports working.
  draw(done);
  assert.deepEqual(keys(), ["u", "acts:u", "cap:w-1:worked", "rep:0", "acts:rep:0"], "one Worked row, final reply stays outside with its bar");
  assert.equal(workedLabel(), "用时 23 秒 · 运行 2 条命令", "user message → final message, not summed step durations, then what it did");
  const cap = worked()[0];
  assert.ok(!cap.classList.contains("is-expanded"), "Worked row starts folded");
  assert.ok(!turn().textContent.includes("NOTE_ONE"));
  click(cap.querySelector(".tl-cap-head"));
  const rail = cap.querySelector(".tl-rail-inner").textContent;
  assert.ok(rail.indexOf("NOTE_ONE") >= 0 && rail.indexOf("NOTE_ONE") < rail.indexOf("NOTE_TWO"), "expanded row keeps the real prose in order");
  assert.ok(cap.querySelectorAll(".tl-step.is-note").length === 2 && cap.querySelectorAll(".tl-step.is-tool").length === 2);
  setStatus("idle");
  draw(done);
  assert.ok(worked()[0].classList.contains("is-expanded"), "manual expand survives the work-end redraw");

  // Untagged engines: the live tail's trailing sentence has no phase, not a final while working; fold only after work stops.
  const plain = [u, ...runA, { ...fin, phase: undefined, text: "LAST_SAY" }];
  setStatus("working");
  draw(plain);
  assert.equal(worked().length, 0, "untagged trailing prose never folds early");
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。"]);
  setStatus("idle");
  draw(plain);
  assert.equal(worked().length, 1);
  assert.equal(workedLabel(), "用时 23 秒 · 运行 1 条命令");

  // Cut on the way (an error it went on from, a compaction): what cut it stays in view, the work on each side one row.
  const runB = run({ items: 2, command: 1, notes: 1, started_at: 21000, duration_ms: 5000 }, { ...n2, started_at: 20000 }, t2);
  const cut = [u, ...runA, { kind: "assistant", turn_id: "w-1", text: "API Error: Server error mid-response", err_kind: "stream", started_at: 15000 }, ...runB, fin];
  draw(cut);
  const cutKeys = keys().filter((k) => !k.startsWith("acts:"));
  assert.ok(cutKeys.length === 5 && cutKeys[1] === "cap:w-1:worked" && cutKeys[3] === "cap:w-1:worked1" && cutKeys[4] === "rep:0", cutKeys.join());
  assert.deepEqual(turn().querySelectorAll(".tl-capsule").map((c) => c.querySelector(".tl-cap-summary").textContent), ["用时 5 秒 · 运行 1 条命令", "用时 13 秒 · 运行 1 条命令"], "each timed to what ended it");
  assert.deepEqual(inlineProse(), []);

  // Woken by a background task after its reply: the reply and the row before it stay as they were, opened or not, while
  // the new work shows live after them, then folds into a row of its own before the next reply.
  const woke = [u, ...runA, { ...fin, text: "FIRST_REPLY", started_at: 15000 }];
  const wokeRun = run({ items: 1, command: 1 }, t2run);
  const segKeys = () => keys().filter((k) => !k.startsWith("acts:"));
  const row1 = "cap:w-1:worked", row2 = "cap:w-1:worked1", run1 = "cap:w-1", run2 = "cap:w-1:seg1";
  const openCaps = () => turn().querySelectorAll(".tl-capsule").filter((c) => c.classList.contains("is-expanded")).map((c) => c.dataset.segKey);
  const toggle = (key) => click(turn().querySelectorAll(".tl-capsule").find((c) => c.dataset.segKey === key).querySelector(".tl-cap-head"));
  const fresh = (status) => { th._tlState = null; setStatus(status, "claude"); };
  fresh("working");
  draw([u, ...run({ items: 1, command: 1 }, { ...t1, status: "running", output: "" })]);
  toggle(run1);
  draw(woke);
  assert.deepEqual([segKeys(), openCaps()], [["u", row1, "rep:0"], [row1]], "a run opened while it works stays so as it folds");
  draw([...woke, { ...n2, started_at: 20000 }, ...wokeRun]);
  assert.deepEqual(segKeys(), ["u", row1, "rep:0", "int:0", run1], "at work again: only the new work is out");
  assert.deepEqual([inlineProse(), openCaps()], [["NOTE_TWO 再跑测试。"], [row1]], "the new run is not the one opened before");
  setStatus("idle", "claude");
  draw([...woke, ...runB, fin]);
  assert.deepEqual([segKeys(), openCaps()], [["u", row1, "rep:0", row2, "rep:1"], [row1]], "still the one I opened");
  assert.ok(turn().textContent.includes("FIRST_REPLY") && turn().textContent.includes("FINAL_ANSWER"));
  // What I opened by hand goes with its steps, whatever row they are drawn in. The turn's earlier part read later, or out
  // of view as the tail moves on, done or at work:
  toggle(row1);
  draw([...runB, fin]);
  toggle(row1);
  draw([...woke, ...runB, fin]);
  assert.deepEqual(openCaps(), [row2]);
  fresh("working");
  draw(wokeRun);
  toggle(run1);
  draw([...woke, ...wokeRun]);
  assert.deepEqual([segKeys(), openCaps()], [["u", row1, "rep:0", run1], [run1]], "earlier pages in: still the run at work");
  toggle(run1);
  toggle(row1);
  draw(wokeRun);
  assert.deepEqual([segKeys(), openCaps()], [[run1], []], "the opened row out of view");
  draw([...woke, ...wokeRun]);
  assert.deepEqual(openCaps(), [row1], "back in view as it was");
  // cut by a compaction, the next closed by hand meanwhile:
  fresh("working");
  const cmp = { kind: "compaction", turn_id: "w-1", text: "summary", started_at: 18000 };
  const twoRuns = [u, ...run({ items: 1, command: 1 }, t1), cmp, ...wokeRun];
  draw(twoRuns);
  toggle(run1);
  toggle(run2);
  toggle(run2);
  draw(twoRuns.slice(2));
  assert.deepEqual(openCaps(), []);
  draw(twoRuns);
  assert.deepEqual(openCaps(), [run1]);
  // folded into one row and parted again (its end told before it says it left something running, a card come and gone):
  fresh("working");
  const cutRun = run({ items: 4, command: 2, notes: 2 }, n1, t1, n2, t2);
  for (const [mine, folded] of [[[run1], [row1]], [[run2], [row1]], [[run1, run2, run2], []]]) {
    th._tlState = null;
    draw([u, ...cutRun]);
    mine.forEach(toggle);
    const was = openCaps();
    draw([u, ...cutRun, fin]);
    assert.deepEqual([segKeys(), openCaps()], [["u", row1, "rep:0"], folded], mine.join());
    draw([u, ...cutRun]);
    assert.deepEqual(openCaps(), was, mine.join());
  }
  // (opened as one row, every part of it is, whatever goes out of view)
  th._tlState = null;
  draw([u, ...cutRun, fin]);
  toggle(row1);
  draw([u, ...cutRun]);
  assert.deepEqual(openCaps(), [run1, run2]);
  // a collapsed run of words alone, its text read as it opens; the same words in another turn are not it.
  fresh("idle");
  const said = { kind: "work", turn_id: "w-1", step_id: "work:7", block: "work:7", work: { items: 1, notes: 1, from: 0, to: 0 } };
  const lazy = [u, said, fin];
  const hadSteps = th._workSteps;
  th._workSteps = new Map();
  draw(lazy);
  toggle(row1);
  th._workSteps.set("work:7", [{ ...n1, block: "work:7" }]);
  th._grp = null;
  draw(lazy.map((m) => ({ ...m })));
  assert.deepEqual(openCaps(), [row1]);
  assert.ok(turn().textContent.includes("NOTE_ONE"));
  draw([u, { ...n1, block: "work:9" }, fin]);
  assert.deepEqual(openCaps(), []);
  th._workSteps = hadSteps;
  th._grp = null;
  // while its run grows, the steps it was opened by gone from view:
  fresh("working");
  const grown = (...ids) => run({ items: ids.length, command: ids.length }, ...ids.map((id) => ({ ...t1, step_id: "tool:" + id })));
  draw([u, ...grown("g1", "g2")]);
  toggle(run1);
  draw([u, ...grown("g1", "g2", "g3", "g4")]);
  draw(grown("g3", "g4"));
  assert.deepEqual(openCaps(), [run1]);
  // before the chat groups its messages anew (a sub-agent's word came in):
  fresh("idle");
  draw(done);
  th._grp = null;
  toggle(row1);
  draw([...done.slice(0, -1), { ...fin, text: "FINAL_ANSWER 又补了一句。" }]);
  assert.deepEqual(openCaps(), [row1]);
  // and by a step of it opened by hand, not one put back open as the row is drawn again.
  fresh("working");
  draw([u, ...cutRun]);
  toggle(run1);
  toggle(run2);
  toggle(run2);
  const det = (restored) => {
    const cap = turn().querySelectorAll(".tl-capsule").at(-1);
    const classes = new Set(["tl-step-det", ...(restored ? ["is-restored-open"] : [])]);
    return { open: true, dataset: { detStep: "tool:b", stepTurn: "w-1" }, classList: { contains: (c) => classes.has(c), add() {}, remove() {} }, querySelector: () => null,
      closest: (sel) => (sel.includes("tl-capsule") ? cap : null), getBoundingClientRect: () => ({ top: 0, bottom: 0, height: 0 }) };
  };
  for (const fn of toggleFns) fn({ target: det(true) });
  draw([u, ...cutRun]);
  assert.deepEqual(openCaps(), [run1]);
  for (const fn of toggleFns) fn({ target: det(false) });
  draw([u, ...cutRun]);
  assert.deepEqual(openCaps(), [run1, run2]);
  // Left running: its run says so, unfolded, till that is done; the row before keeps folded.
  fresh("idle");
  H.T.resetChat();
  H.T.openChat("p1");
  const waitES = H.openedES[H.openedES.length - 1];
  waitES.emit("patch", { base: 0, from: 0, msgs: [...woke, ...runB, { ...fin, text: "SECOND_REPLY" }] });
  waitES.emit("live", { status: "waiting" });
  H.flushRAF(2);
  const liveCaps = () => turn().querySelectorAll(".tl-capsule").filter((c) => c.classList.contains("is-live")).map((c) => c.dataset.segKey);
  assert.deepEqual([segKeys(), liveCaps()], [["u", row1, "rep:0", "int:0", run1, "rep:1"], [run1]]);
  // (a word more after its reply: nothing before the reply waits for it)
  const answered = { kind: "ask", turn_id: "w-1", name: "AskUserQuestion", text: "哪个？", options: ["是"], output: "是", started_at: 14000 };
  waitES.emit("patch", { base: 0, from: 0, msgs: [u, ...runA, answered, ...runB, fin, { ...n1, text: "ONE_MORE", started_at: 34000 }] });
  H.flushRAF(2);
  assert.deepEqual([segKeys(), liveCaps()], [["u", "int:0", run1, "ask:0", row1, "rep:0", "int:1"], []]);
  waitES.emit("patch", { base: 0, from: 0, msgs: [...woke, ...runB, { ...fin, text: "SECOND_REPLY" }] });
  waitES.emit("live", { status: "idle" });
  H.flushRAF(2);
  assert.deepEqual([segKeys(), liveCaps()], [["u", row1, "rep:0", row2, "rep:1"], []]);
  // Woken, it asks: what led to the reply before stays folded, what led to the question alone inline.
  const wokeAsk = { kind: "ask", turn_id: "w-1", name: "AskUserQuestion", text: "继续吗？", options: ["是"], started_at: 27000 };
  setStatus("working", "claude");
  draw([...woke, ...runB, wokeAsk]);
  assert.deepEqual([segKeys().slice(0, 3), inlineProse()], [["u", row1, "rep:0"], ["NOTE_TWO 再跑测试。"]]);
  setStatus("idle", "claude");
  draw([...woke, ...runB, { ...wokeAsk, output: "是" }, fin]);
  assert.deepEqual([segKeys().slice(0, 3), inlineProse()], [["u", row1, "rep:0"], ["NOTE_TWO 再跑测试。"]]);

  // Claude Code folds as they do: its note inline while it works, one Worked row before the reply once idle.
  const claude = [u, ...runA, { ...fin, phase: undefined }];
  setStatus("working", "claude");
  draw(claude);
  assert.deepEqual(keys(), ["u", "acts:u", "int:0", "acts:int:0", "cap:w-1", "rep:0", "acts:rep:0"]);
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。"], "while work runs the note stays inline");
  setStatus("idle");
  draw(claude);
  assert.deepEqual(keys(), ["u", "acts:u", "cap:w-1:worked", "rep:0", "acts:rep:0"]);
  assert.equal(worked().length, 1);
  assert.equal(workedLabel(), "用时 23 秒 · 运行 1 条命令");
  setStatus("working");
  draw(claude);
  assert.deepEqual(keys(), ["u", "acts:u", "int:0", "acts:int:0", "cap:w-1", "rep:0", "acts:rep:0"], "a run that starts again keeps the note inline");
  // A later question makes the first turn history: folded, whatever the pane does now.
  draw([...claude, { ...u, turn_id: "w-2" }]);
  const firstWorked = H.getTurnNodes(th)[0].querySelectorAll(".tl-capsule").filter((c) => (c.dataset.capsule || "").endsWith(":worked"));
  assert.equal(firstWorked.length, 1);
  setStatus("idle");

  // A turn over a page long comes back in pieces, each its run's own block and work (chat_turns.go): pieces right next
  // to each other are one run however it draws, what it did reckoned from all its steps, in order; a note between, or
  // a collapsed run (read when it opens), keeps its own.
  const wd = H.getEl("#wd-thread");
  const rd = (id, file) => ({ kind: "tool", turn_id: "w-1", step_id: id, name: "Read", category: "read", summary: "/src/" + file, output: "ok", status: "done" });
  const pieceA = run({ items: 2, read: 2 }, rd("r:1", "a.go"), rd("r:2", "b.go")), pieceB = run({ items: 1, read: 1 }, rd("r:3", "c.go"));
  const sums = (el) => turn(el).querySelectorAll(".tl-capsule").map((c) => c.querySelector(".tl-cap-summary").textContent);
  setStatus("idle", "claude");
  draw([u, ...pieceA, ...pieceB, fin]);
  assert.deepEqual(sums(th), ["用时 23 秒 · 读 3 个文件"], "Claude: one Worked row with the turn's timing, not each piece's work");
  click(turn().querySelector(".tl-cap-head"));
  const pieceRail = turn().querySelector(".tl-rail-inner").textContent;
  assert.ok(pieceRail.indexOf("a.go") < pieceRail.indexOf("b.go") && pieceRail.indexOf("b.go") < pieceRail.indexOf("c.go"), "its steps in order: " + pieceRail);
  assert.equal(turn().querySelectorAll(".read-group-item").length, 3);
  setStatus("idle");
  draw([u, { kind: "work", turn_id: "w-1", step_id: "r:1", block: "r:1", work: { items: 2, read: 2, from: 0, to: 0 } }, ...pieceB, fin], wd);
  assert.deepEqual(sums(wd), ["读 2 个文件", "读 1 个文件"], "a collapsed run keeps its own");
  assert.equal(turn(wd).querySelectorAll(".tl-rail-inner")[0].getAttribute("data-lazy-work"), "r:1");
  draw([u, ...pieceA, ...pieceB, fin], wd);
  assert.deepEqual(sums(wd), ["读 3 个文件"], "a worker's: one run");
  draw([u, ...pieceA, n2, ...pieceB, fin], wd);
  assert.deepEqual(sums(wd), ["读 2 个文件", "读 1 个文件"], "a note between: two runs");

  // No final reply (interrupted / progress only): prose stays, nothing is folded as success.
  draw(noFinal);
  assert.equal(worked().length, 0);
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。", "NOTE_TWO 再跑测试。"]);
  // Tools only: plain capsule without a final; with a final it becomes the Worked row; no process, no row.
  const toolRun = run({ items: 1, command: 1, started_at: 13000, duration_ms: 1000 }, t1);
  draw([u, ...toolRun]);
  assert.equal(worked().length, 0);
  assert.equal(turn().querySelectorAll(".tl-capsule").length, 1);
  draw([u, ...toolRun, fin]);
  assert.equal(turn().querySelectorAll(".tl-capsule").length, 1);
  assert.equal(worked().length, 1);
  draw([u, fin]);
  assert.equal(turn().querySelectorAll(".tl-capsule").length, 0, "no process, no extra row");

  // Timing fallbacks.
  draw([{ ...u, started_at: 0 }, ...runA, fin]);
  assert.equal(workedLabel(), "用时 21 秒 · 运行 1 条命令", "no user time: from the first process item");
  draw([u, ...runA, { ...fin, started_at: 0 }]);
  assert.equal(workedLabel(), "用时 1 秒 · 运行 1 条命令", "no time for the reply: the steps' own, first start to last end");
  draw([u, ...runA, { ...fin, started_at: 93000 }]);
  assert.equal(workedLabel(), "用时 1 分 23 秒 · 运行 1 条命令");

  // Ask boundary: only the run after the answered question folds; earlier prose stays inline.
  const ask = { kind: "ask", turn_id: "w-1", name: "AskUserQuestion", text: "继续吗？", options: ["是"], output: "是", started_at: 15000 };
  draw([u, ...runA, ask, ...run({ items: 2, command: 1, notes: 1, started_at: 21000, duration_ms: 5000 }, n2, t2), fin]);
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。"]);
  assert.equal(worked().length, 1);
  assert.equal(workedLabel(), "用时 13 秒 · 运行 1 条命令", "after a boundary: from the run's own first item");

  // Blocked on a live approval card (no transcript ask) is not the end of an untagged turn,
  // whether blocked comes from state or the live stream; a status-only change redraws.
  setStatus("blocked");
  draw(plain);
  assert.equal(worked().length, 0, "state blocked holds the fold");
  setStatus("idle");
  H.T.resetChat();
  H.T.openChat("p1");
  const es = H.openedES[H.openedES.length - 1];
  es.emit("patch", { base: 0, from: 0, msgs: plain });
  es.emit("live", { status: "working" });
  H.flushRAF(2);
  es.emit("live", { status: "blocked", asking: true, approval: { id: "a1", question: "Allow go test?", choices: [{ text: "Yes" }] } });
  H.flushRAF(2);
  assert.equal(worked().length, 0, "live blocked keeps progress and tools unfolded");
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。"]);
  es.emit("live", { status: "idle" });
  H.flushRAF(2);
  assert.equal(worked().length, 1, "blocked → idle redraws and folds");
  es.emit("live", { status: "working", tail: "" });
  H.flushRAF(2);
  assert.equal(worked().length, 0, "working without a tail redraws and unfolds");

  // Other threads keep the hub's runs: no Worked row. A Calico-owned pane reads as a worker's: a final reply folds
  // its notes back into their run even while it still works; without one, working shows them, idle folds them back.
  draw(done, wd);
  assert.equal(worked(wd).length, 0, "#wd-thread unchanged");
  H.T.setSup({ workers: [{ name: "codex-1", pane_id: "p1", kind: "codex", status: "idle", task: "", cwd: "/tmp/p1", ended: false }] });
  draw(done.map((m) => ({ ...m })));
  assert.equal(worked().length, 0, "Calico-owned pane unchanged");
  assert.deepEqual([inlineProse(), turn().querySelectorAll(".tl-capsule").length], [[], 1], "a final while working: notes in their run");
  draw(noFinal);
  assert.deepEqual(inlineProse(), ["NOTE_ONE 先看缓存实现。", "NOTE_TWO 再跑测试。"], "working: its notes show");
  draw([...woke, { ...n2, started_at: 20000 }, ...wokeRun]);
  assert.deepEqual([inlineProse(), segKeys()], [["NOTE_TWO 再跑测试。"], ["u", "cap:w-1", "rep:0", "int:0", "cap:w-1:seg1"]], "woken after a reply: the notes before it stay in their run");
  // Each of its runs opens and closes alone, however the work goes on.
  th._tlState = null;
  draw([...woke, ...wokeRun]);
  toggle("cap:w-1:seg1");
  draw([...woke, ...run({ items: 1, command: 1 }, { ...t2run, output: "PA" })]);
  assert.deepEqual(openCaps(), ["cap:w-1:seg1"], "the run at work opened: not the one before it");
  toggle("cap:w-1:seg1");
  toggle("cap:w-1");
  draw([...woke, ...run({ items: 1, command: 1 }, { ...t2run, output: "PASS" })]);
  assert.deepEqual(openCaps(), ["cap:w-1"], "the one before it opened: the work leaves it open");
  // Left running, its last runs stay parted, the one that waits saying so whatever I did to the one before.
  th._tlState = null;
  draw([u, ...cutRun]);
  toggle("cap:w-1");
  toggle("cap:w-1");
  es.emit("live", { status: "waiting" });
  H.flushRAF(2);
  draw([u, ...cutRun, fin]);
  assert.deepEqual([segKeys(), openCaps()], [["u", "int:0", "cap:w-1", "int:1", "cap:w-1:seg1", "rep:0"], ["cap:w-1:seg1"]]);
  es.emit("live", { status: "working", tail: "x" });
  H.flushRAF(2);
  // Held on a card or retrying its runs fold into one, then part again: each as I left it.
  for (const status of ["blocked", "retrying"]) {
    th._tlState = null;
    draw([u, ...cutRun]);
    toggle("cap:w-1:seg1");
    es.emit("live", { status });
    H.flushRAF(2);
    draw([u, ...cutRun]);
    es.emit("live", { status: "working", tail: "x" });
    H.flushRAF(2);
    draw([u, ...cutRun]);
    assert.deepEqual([segKeys().filter((k) => k.startsWith("cap:")), openCaps()], [["cap:w-1", "cap:w-1:seg1"], ["cap:w-1:seg1"]], status);
  }
  // Its notes move out of a run as the work goes on: opened or closed, it stays so, as I left it last.
  th._tlState = null;
  const wrapped = run({ items: 3, command: 1, notes: 2 }, n1, t1, n2), asks = { ...ask, output: "" };
  es.emit("live", { status: "idle" });
  H.flushRAF(2);
  draw([u, ...wrapped, asks]);
  toggle("cap:w-1");
  es.emit("live", { status: "working", tail: "x" });
  H.flushRAF(2);
  draw([u, ...wrapped, { ...asks, output: "是" }, ...wokeRun]);
  assert.deepEqual([inlineProse().length, openCaps()], [2, ["cap:w-1"]]);
  toggle("cap:w-1");
  es.emit("live", { status: "idle" });
  H.flushRAF(2);
  draw([u, ...wrapped, { ...asks, output: "是" }, ...run({ items: 1, command: 1 }, t2), fin]);
  assert.deepEqual(openCaps(), []);
  es.emit("live", { status: "working" });
  H.flushRAF(2);
  es.emit("live", { status: "idle" });
  H.flushRAF(2);
  draw(noFinal);
  assert.deepEqual([inlineProse(), turn().querySelectorAll(".tl-capsule").length], [[], 1], "idle: the same run's notes fold back");
}

// ─── 6b. What a personal Claude Code turn shows beside its messages: its task list under its last words, its end-of-turn box, the tasks it proposed ───
async function paneTurnCardsTest() {
  const H = createHarness();
  const setStatus = (status, kind = "claude") => H.T.setState({ agents: ["p1", "p2"].map((id) => ({ pane_id: id, name: kind + "-" + id, kind, status, is_agent: true, cwd: "/tmp/" + id })) });
  H.T.setView("pane", "p1");
  setStatus("working");
  const th = H.getEl("#thread"), wd = H.getEl("#wd-thread");
  H.T.openChat("p1");
  let es = H.openedES[H.openedES.length - 1];
  const patch = (...msgs) => { es.emit("patch", { base: 0, from: 0, msgs }); H.flushRAF(2); };
  const status = (s) => { setStatus(s); es.emit("live", { status: s }); H.flushRAF(2); };
  const keys = (i = -1) => H.getTurnNodes(th).at(i).children.map((c) => c.dataset.segKey).filter((k) => !k.startsWith("acts:"));
  const lists = () => th.querySelectorAll(".turn-plan");
  const steps = () => lists().flatMap((c) => c.querySelectorAll("li").map((li) => li.className + " " + li.textContent));

  const u = { kind: "user", turn_id: "c-1", text: "改解析器", started_at: 10000 };
  const plan = (detail) => ({ kind: "tool", turn_id: "c-1", step_id: "plan:1", name: "mcp__ccd_turn__update_plan", category: "plan", summary: "PLAN_STEP", text: "先看一眼", detail, output: "ok", status: "done", started_at: 11000 });
  const run = (n, more) => ({ kind: "tool", turn_id: "c-1", step_id: "tool:" + n, name: "Bash", category: "command", input: "go test ./" + n, output: "ok", status: "done", started_at: 12000 + n, duration_ms: 1000, ...more });
  const going = { status: "running", output: "" };
  const say = (n, text, phase = "interim") => ({ kind: "assistant", turn_id: "c-1", phase, text, started_at: 13000 + n });
  const first = plan("[>] 读代码\n[ ] 修好它"), said = say(1, "第一处改好了");

  // At the end of the turn, under the work. The calls that keep it are no step of the work.
  patch(u, first, run(1, going));
  assert.deepEqual([keys(), steps()], [["u", "cap:c-1", "plan"], ["is-active 读代码", "is-pending 修好它"]]);
  assert.equal(lists()[0].textContent, "先看一眼读代码修好它", "its intro and steps alone: no count, no heading");
  assert.ok(lists()[0].classList.contains("is-going"));
  assert.deepEqual([th.querySelectorAll(".tl-step").length, th.textContent.includes("PLAN_STEP")], [1, false]);
  // More work and words go above it, the list itself untouched, no copy left behind.
  const list = lists()[0];
  const same = (why) => assert.ok(lists().length === 1 && lists()[0] === list, why + ": the one list");
  patch(u, first, run(1), run(2, going));
  assert.deepEqual(keys(), ["u", "cap:c-1", "plan"]);
  same("more work");
  patch(u, first, run(1), run(2), said);
  assert.deepEqual(keys(), ["u", "cap:c-1", "int:0", "plan"]);
  same("words");
  assert.ok(th.querySelector(".tl-capsule").classList.contains("is-done") && !th.querySelector(".tl-capsule").classList.contains("is-expanded"), "the work before them folds as ever");
  patch(u, first, run(1), run(2), said, run(3, going));
  assert.deepEqual(keys(), ["u", "cap:c-1", "int:0", "cap:c-1:seg1", "plan"], "after the work now going");
  same("work after words");
  const upTo = (text, detail = first.detail) => [u, plan(detail), run(1), run(2), said, run(3), say(2, text)];
  patch(...upTo("第二处也好了"));
  assert.deepEqual(keys(), ["u", "cap:c-1", "int:0", "cap:c-1:seg1", "int:1", "plan"]);
  same("words again, in the same step");
  // Words that stream on draw nothing anew, unless the list moved on meanwhile.
  H.T.resetRenderCalls();
  patch(...upTo("第二处也好了，再核对"));
  assert.deepEqual(H.getRenderCalls(), []);
  patch(...upTo("第二处也好了，再核对输出", "[x] 读代码\n[>] 修好它"));
  assert.deepEqual([keys().at(-1), steps()], ["plan", ["is-done 读代码", "is-active 修好它"]]);
  assert.ok(th.textContent.includes("再核对输出"));

  // Stopped half way it stands still; begun before these messages, it comes from the Hub.
  status("idle");
  assert.deepEqual([lists().length, lists()[0].classList.contains("is-going")], [1, false]);
  status("working");
  es.emit("patch", { base: 5, from: 5, msgs: [run(1), run(2, going)], plan: first });
  H.flushRAF(2);
  assert.deepEqual([keys(), steps().length], [["cap:c-1", "plan"], 2]);
  es.emit("patch", { base: 250, from: 250, msgs: [run(250, { ...going, turn_id: "c-2" })], plan: first });
  H.flushRAF(2);
  assert.deepEqual(keys(), ["cap:c-2"], "a long turn without its own plan never inherits a previous turn's");

  // The turn over with steps to go (it waits for a background command): the list goes, no wrap-up needed.
  patch(...upTo("第二处也好了", "[x] 读代码\n[>] 修好它"));
  assert.equal(lists().length, 1);
  status("idle");
  const waits = [u, plan("[x] 读代码\n[>] 修好它"), run(1), say(3, "还在等测试跑完", "final")];
  patch(...waits);
  assert.equal(lists().length, 0);
  // My next message on its way, the session at work on it before its line is in: the old list stays gone.
  status("working");
  assert.equal(lists().length, 0);
  // Woken by that command's notice, it works on in the same turn: the list is back.
  patch(...waits, run(4, going));
  assert.ok(lists()[0].classList.contains("is-going"));
  // Interrupted, which its log puts down as a message of mine: the list stands still under it.
  status("idle");
  patch(...waits, run(4), { ...u, turn_id: "c-2", text: "[Request interrupted by user for tool use]", started_at: 15000 });
  assert.deepEqual([keys(), lists().length, lists()[0].classList.contains("is-going")], [["u", "plan"], 1, false]);
  status("working");

  // Wrapped up: the list stands checked off till the closing message is in; the box comes once the turn is over, under it.
  const wrap = { kind: "ask", turn_id: "c-1", name: "wrap_up", text: "提交吗？", input: "两处都改好了。", options: ["先不用"], actions: [{ label: "先不用" }], started_at: 14000 };
  const work = [u, plan("[x] 读代码\n[x] 修好它"), run(1), run(2), said, run(3)], end = say(9, "都好了。", "final");
  patch(...work, wrap);
  assert.deepEqual(keys(), ["u", "cap:c-1", "int:0", "cap:c-1:seg1", "plan"]);
  patch(...work, wrap, end);
  assert.equal(lists().length, 0);
  status("idle");
  patch(...work, wrap, end);
  const over = ["u", "cap:c-1:worked", "rep:0"];
  assert.deepEqual(keys(), [...over, "ask:wrap"]);
  assert.equal(th.querySelector(".ask-card").textContent, "两处都改好了。×提交吗？先不用");
  // Answered, it folds to its question in place; one I opened stays open as the chat goes on.
  const reply = { ...u, turn_id: "c-2", text: "先不用", started_at: 20000 };
  patch(...work, wrap, end, reply);
  assert.deepEqual([keys(0), th.querySelectorAll(".ask-card").length], [[...over, "ask:wrap"], 0]);
  const done = th.querySelector(".wrap-done");
  assert.ok(done && done.querySelector("summary"));
  done.open = true;
  patch(...work, wrap, end, reply, { ...say(20, "好"), turn_id: "c-2" });
  assert.ok(th.querySelector(".wrap-done") === done && done.open);
  patch(...work, wrap, end);
  H.T.store.set("closedWraps", [H.T.wrapKey(wrap)]);
  th._redraw();
  assert.deepEqual(keys(), over, "closed: nothing in its place");
  H.T.store.set("closedWraps", []);
  const recap = [...work, { ...wrap, name: "recap", text: "" }, end];
  patch(...recap);
  assert.deepEqual([keys(), th.querySelectorAll(".recap-note").length], [over, 0], "a recap alone: nothing either");
  H.T.drawThread(recap, wd, "empty", { noBirthPace: true });
  assert.deepEqual([wd.querySelectorAll(".recap-note").length, wd.querySelectorAll(".turn-plan").length], [1, 0], "other chats as ever");

  // A proposal goes under the turn it came from and stays there as the chat goes on, its brief left open.
  const task = (id, at) => ({ id, title: "修文档 " + id, prompt: "改 README", context: "fresh", state: "open", at: new Date(at).toISOString() });
  const proposed = { ...run(4), step_id: "tool:t", name: "mcp__ccd_session__start_session", output: "Proposed as a card; task_id: task_a. Nothing runs until the user starts it." };
  const one = [...work, proposed, wrap, end], next = [{ ...u, turn_id: "c-2", text: "再看看", started_at: 20000 }, { ...run(7, going), turn_id: "c-2", started_at: 21000 }];
  const tasks = (...list) => { H.T.resetRenderCalls(); es.emit("tasks", list); H.flushRAF(2); return H.getRenderCalls(); };
  patch(...one);
  assert.deepEqual(tasks(task("task_a", 12900)), ["c-1"]);
  assert.deepEqual(keys(), [...over, "task:task_a"], "the box waits till that is answered");
  assert.deepEqual(tasks({ ...task("task_a", 12900), state: "dismissed" }), ["c-1"]);
  assert.deepEqual([keys(), th.querySelectorAll(".task-row").length], [[...over, "task:task_a", "ask:wrap"], 1]);
  assert.deepEqual(tasks(task("task_a", 12900)), ["c-1"]);
  const card = th.querySelector(".task-card");
  card.querySelector("details").open = true;
  assert.deepEqual(tasks(task("task_a", 12900)), [], "told again: nothing drawn");
  status("working");
  patch(...one, ...next);
  assert.deepEqual([keys(0).slice(-2), keys(1)], [["task:task_a", "ask:wrap"], ["u", "cap:c-2"]]);
  assert.ok(th.querySelectorAll(".task-card").length === 1 && th.querySelector(".task-card") === card && card.querySelector("details").open, "the same card, as I left it");
  // One whose call has no result yet, and one from before these messages: under the turn it was made in, and in sight.
  assert.deepEqual(tasks(task("task_a", 12900), task("task_b", 21500), task("task_c", 1)), ["c-2"], "only the turn that got some");
  assert.deepEqual([keys(0).slice(-2), keys(1)], [["task:task_a", "ask:wrap"], ["u", "cap:c-2", "task:task_b", "task:task_c"]]);
  assert.deepEqual(tasks(task("task_b", 21500)), ["c-1", "c-2"]);
  assert.deepEqual([keys(0).at(-1), keys(1)], ["ask:wrap", ["u", "cap:c-2", "task:task_b"]]);

  // Returning from another view, the same pane may have switched to an engine that never sends tasks.
  setStatus("working", "codex");
  H.T.openChat("p1");
  es = H.openedES.at(-1);
  patch(...next);
  assert.equal(th.querySelectorAll(".task-card").length, 0, "old proposals gone without a reset or another tasks event");
  setStatus("working");

  // Another pane has none of it; nor does an engine without these tools get any: its plan stays a step.
  patch(u, first, run(1, going));
  assert.equal(lists().length, 1);
  H.T.setView("pane", "p2");
  H.T.resetChat();
  H.T.openChat("p2");
  es = H.openedES[H.openedES.length - 1];
  patch({ ...u, turn_id: "d-1" }, { ...run(8, going), turn_id: "d-1" });
  assert.deepEqual(keys(), ["u", "cap:d-1"]);
  setStatus("working", "codex");
  patch(u, { ...first, name: "update_plan" }, run(1, going));
  assert.deepEqual([keys(), th.querySelectorAll(".tl-step").length], [["u", "cap:c-1"], 2]);
}

// ─── 7. A grouped read (chat_turns.go): the hub's turns as they are; a collapsed run says what it did, read when it opens ───
async function groupedReadTest() {
  const H = createHarness();
  H.T.setView("ext");
  const x = H.getEl("#x-thread");
  const clickFns = [];
  const addListener = x.addEventListener;
  x.addEventListener = (type, fn, opt) => { if (type === "click") clickFns.push(fn); return addListener.call(x, type, fn, opt); };
  const steps = [
    { kind: "assistant", turn_id: "turn-5", phase: "interim", block: "tool:a", text: "NOTE_IN_RUN" },
    { kind: "tool", turn_id: "turn-5", block: "tool:a", step_id: "tool:a", name: "exec", category: "command", input: "go test", output: "ok", status: "done" },
  ];
  const asked = [];
  H.ctx.fetch = async (url) => {
    asked.push(String(url));
    const body = JSON.stringify({ messages: steps });
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => JSON.parse(body), text: async () => body };
  };
  const msgs = [
    { kind: "user", turn_id: "turn-5", text: "go", first: true },
    { kind: "work", turn_id: "turn-5", step_id: "tool:a", block: "tool:a", work: { items: 2, command: 1, notes: 1, files: 1, added: 3, removed: 1, duration_ms: 61000, from: 5, to: 0 } },
    { kind: "assistant", turn_id: "turn-5", phase: "final", text: "FINAL_SAY" },
  ];
  Object.assign(x, { _live: H.T.endedLiveCtx, _workSteps: new Map(), _workURL: (w) => "/api/transcript/work?from=" + w.from + "&to=" + w.to + "&block=" + w.block });
  x._redraw = () => H.T.drawThread(msgs, x, "empty", { noBirthPace: true });
  x._redraw();
  const cap = () => x.querySelectorAll(".tl-capsule")[0];
  assert.equal(x.querySelectorAll(".tl-capsule").length, 1, "the run is one folded line");
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "用时 1 分 1 秒 · 运行 1 条命令、改 1 个文件", "its line is the hub's summary");
  assert.ok(cap().innerHTML.includes('<span class="diff-add">+3</span><span class="diff-del">−1</span>'));
  assert.ok(x.textContent.includes("FINAL_SAY") && !x.textContent.includes("NOTE_IN_RUN"), "the reply stays out, the run's note in it");
  const rail = cap().querySelector(".tl-rail-inner");
  assert.equal(rail.getAttribute("data-lazy-work"), "tool:a");
  assert.equal(asked.length, 0, "nothing read till it opens");
  // The hub's newer read over the cached one (openHist): fresh objects, only the folded run's work.errors moves, then back.
  const reread = (work) => H.T.drawThread(msgs.map((m) => m.kind === "work" ? { ...m, work } : { ...m }), x, "empty", { noBirthPace: true });
  reread({ ...msgs[1].work, errors: 1 });
  assert.equal(cap().querySelector(".tl-done-warn")?.textContent, "· 1 处异常", "a late error shows on the folded line");
  assert.ok(!cap().classList.contains("is-expanded"), "still folded");
  reread({ ...msgs[1].work });
  assert.equal(cap().querySelector(".tl-done-warn"), null, "gone once the hub has none");
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "用时 1 分 1 秒 · 运行 1 条命令、改 1 个文件");
  for (const fn of clickFns) fn({ target: cap().querySelector(".tl-cap-head"), detail: 1, preventDefault() {}, stopPropagation() {} });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(asked, ["/api/transcript/work?from=5&to=0&block=tool:a"]);
  H.flushRAF(2);
  assert.ok(cap().classList.contains("is-expanded") && cap().textContent.includes("NOTE_IN_RUN"), "opened, its steps drawn: " + cap().textContent);
  assert.equal(cap().querySelectorAll(".tl-step.is-tool").length, 1);
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "用时 1 分 1 秒 · 运行 1 条命令、改 1 个文件", "the hub's summary still says it");

  // A run that reads back nothing (its log changed since): folded back, read again when it opens next.
  msgs.push({ kind: "user", turn_id: "turn-9", text: "again" },
    { kind: "work", turn_id: "turn-9", step_id: "tool:b", block: "tool:b", work: { items: 1, command: 1, from: 9, to: 0 } },
    { kind: "assistant", turn_id: "turn-9", phase: "final", text: "SECOND" });
  steps.length = 0;
  x._redraw();
  const capB = () => x.querySelectorAll(".tl-capsule")[1];
  const openB = async () => {
    for (const fn of clickFns) fn({ target: capB().querySelector(".tl-cap-head"), detail: 1, preventDefault() {}, stopPropagation() {} });
    await new Promise((r) => setImmediate(r));
    await new Promise((r) => setImmediate(r));
    H.flushRAF(2);
  };
  await openB();
  assert.ok(!capB().classList.contains("is-expanded") && !x._workSteps.has("tool:b"), "folded back, nothing kept");
  assert.ok(!capB().textContent.includes("正在读取步骤"), "no reading line left behind");
  assert.ok(cap().classList.contains("is-expanded"), "the other run stays open");
  await openB();
  assert.equal(asked.filter((u) => u.includes("block=tool:b")).length, 2, "read again on the next open, not before");
}

// ─── 8. A long chat as it streams: only what changed is grouped, signed and drawn again, older pages included ───
async function longHistoryIncrementalTest() {
  const H = createHarness();
  H.T.setView("calico");
  H.T.setActiveWorker("w:long", "wl:p1");
  H.T.setState({ agents: [{ pane_id: "wl:p1", name: "wk-long", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/l" }] });
  H.T.setSup({ workers: [{ name: "wk-long", pane_id: "wl:p1", kind: "codex", status: "working", task: "Long task", cwd: "/tmp/l", ended: false }] });
  const wd = H.getEl("#wd-thread");
  // Messages whose every field read is counted: the history's own, read only when it is grouped anew.
  let reads = 0;
  const watched = (m) => {
    const out = {};
    for (const [k, v] of Object.entries(m)) Object.defineProperty(out, k, { enumerable: true, get() { reads++; return v; } });
    return out;
  };
  const plan = (id, detail) => ({ kind: "tool", turn_id: id, step_id: "plan-" + id, name: "update_plan", status: "done", detail, output: "ok" });
  const turn = (i, p = "L") => [
    { kind: "user", turn_id: p + "-" + i, text: "Prompt " + i },
    { kind: "tool", turn_id: p + "-" + i, step_id: p + "s-" + i, name: "Bash", category: "command", status: "done", input: "go test ./" + i, output: "ok" },
    { kind: "assistant", turn_id: p + "-" + i, text: "Reply " + i },
  ];
  const N = 300;
  const hist = [];
  for (let i = 0; i < N; i++) hist.push(...turn(i));
  hist.splice(4, 0, plan("L-1", "[x] Read code\n[>] Fix render\n[ ] Ship"));
  const replyAt = (i) => 3 * i + (i >= 1 ? 3 : 2); // turn 1 holds the plan
  hist[0] = watched(hist[0]);
  hist[1] = watched(hist[1]); // the first run's first step: its fingerprint stands while the tail changes
  hist[replyAt(150)] = watched(hist[replyAt(150)]);
  const draw = () => H.T.drawThread(H.T.threadMsgs(wd), wd, "empty", { noBirthPace: true });
  const live = () => wd._msgs.length;
  const tailOnly = (ids, what) => {
    const calls = H.getRenderCalls();
    assert.ok(calls.every((id) => ids.includes(id)), what + ": only " + ids.join(", ") + " drawn again, got " + calls.join(", "));
    H.T.resetRenderCalls();
  };
  const sameNodes = (nodes, what) => assert.ok(nodes.every((n, i) => H.getTurnNodes(wd)[i] === n), what);

  H.T.applyPatch(wd, { base: 0, from: 0, msgs: hist, earlier: 900 });
  const all = H.T.threadMsgs(wd);
  draw();
  assert.equal(H.getTurnNodes(wd).length, N);
  assert.equal(H.T.getTodos()?.activeTitle, "Fix render");
  H.T.workerMsgsRawSig(all, 0, null);
  const kept = H.getTurnNodes(wd).slice(0, N - 1);
  reads = 0;
  H.T.resetRenderCalls();

  // Text streams into the last reply: the same list, changed in place, and nothing before the last turn read again.
  for (const piece of [" alpha", " beta", " gamma"]) {
    assert.equal(H.T.applyPatch(wd, { base: 0, pos: all.length - 1, append_text: piece }), all, "no copy of the history per patch");
    draw();
    H.T.workerMsgsRawSig(all, 0, null);
  }
  H.flushRAF(40);
  tailOnly(["L-299"], "streamed text");
  assert.ok(H.getTurnNodes(wd)[N - 1].textContent.includes("Reply 299 alpha beta gamma"));
  // A step, a newer plan, then a new turn: the last turn and the new one only.
  const planAt = live();
  H.T.applyPatch(wd, { base: 0, from: planAt, msgs: [plan("L-299", "[x] Read code\n[x] Fix render\n[>] Ship")], earlier: 900 });
  draw();
  tailOnly(["L-299"], "a new step");
  assert.equal(H.T.getTodos()?.activeTitle, "Ship", "the newer plan, found among the new messages");
  H.T.applyPatch(wd, { base: 0, from: live(), msgs: turn(N), earlier: 900 });
  draw();
  tailOnly(["L-299", "L-300"], "a new turn");
  assert.equal(reads, 0, "the history's messages are never read again while it streams");
  sameNodes(kept, "the history's turns keep their nodes");

  // The tail rewritten from its newer plan on (fresh objects): that plan gone, the older one is looked for and stands.
  H.T.applyPatch(wd, { base: 0, from: planAt, msgs: all.slice(planAt + 1).map((m) => ({ ...m })), earlier: 900 });
  draw();
  assert.equal(H.T.getTodos()?.activeTitle, "Fix render");
  reads = 0;
  // A message mid-history rewritten to the same length: its turn on is grouped again, only it drawn again.
  const at = replyAt(200);
  H.T.applyPatch(wd, { base: 0, from: at, msgs: [{ ...all[at], text: "Reply 2Z0" }, ...all.slice(at + 1)], earlier: 900 });
  H.T.resetRenderCalls();
  draw();
  assert.equal(H.getRenderCalls()[0], "L-200");
  tailOnly(["L-200", "L-300"], "a rewrite mid-history");
  assert.ok(H.getTurnNodes(wd)[200].textContent.includes("Reply 2Z0"));
  sameNodes(kept.slice(0, 200), "turns before it keep their nodes");
  const sigNow = H.T.workerMsgsRawSig(all, 0, null);
  assert.equal(reads, 0, "turns before the rewrite stand as grouped and signed");

  // An older page lands: the places shift, all is grouped once; then streaming reads none of it again.
  const older = [];
  for (let i = 0; i < 60; i++) older.push(...turn(i, "O"));
  older[0] = watched(older[0]);
  older[1] = watched(older[1]);
  H.ctx.fetch = async () => {
    const body = JSON.stringify({ messages: older, earlier: 0 });
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ messages: older, earlier: 0 }), text: async () => body };
  };
  wd._earlierURL = (c) => "/api/transcript?before=" + c;
  wd._redraw = draw;
  await H.T.loadEarlier(wd);
  const merged = H.T.threadMsgs(wd);
  assert.notEqual(merged, all, "another page, another list");
  assert.equal(H.getTurnNodes(wd).length, 60 + N + 1);
  H.T.workerMsgsRawSig(merged, 0, null);
  const keptOlder = H.getTurnNodes(wd).slice(0, 60 + N);
  reads = 0;
  H.T.resetRenderCalls();
  // The live view slides past its head: the dropped messages join the older ones, the list stays one in place.
  H.T.applyPatch(wd, { base: 3, from: live(), msgs: turn(N + 1), earlier: 900 });
  assert.equal(H.T.threadMsgs(wd), merged);
  assert.equal(wd._older.length, older.length + 3);
  draw();
  H.T.applyPatch(wd, { base: 3, pos: 3 + live() - 1, append_text: " more" });
  draw();
  H.T.workerMsgsRawSig(merged, 0, null);
  tailOnly(["L-300", "L-301"], "streaming after an older page");
  assert.equal(reads, 0, "older pages are not read again either");
  sameNodes(keptOlder, "nor redrawn");

  // Another chat drawn meanwhile keeps its own: neither reads nor reuses the other's.
  const th = H.getEl("#thread");
  H.T.drawThread(turn(0, "P"), th, "empty", { noBirthPace: true });
  assert.equal(H.getTurnNodes(th).length, 1);
  H.T.applyPatch(wd, { base: 3, pos: 3 + live() - 1, append_text: " again" });
  draw();
  H.flushRAF(40);
  assert.equal(reads, 0);
  assert.equal(H.getTurnNodes(wd).length, 60 + N + 2);
  assert.ok(H.getTurnNodes(wd)[60 + N + 1].textContent.includes("Reply 301 more again"));
  assert.ok(!th.textContent.includes("Reply 301"));
  // A list taken whole (an older computer's messages: no base), then a patch: joined anew from it.
  th._msgs = turn(1, "P");
  H.T.threadMsgs(th);
  assert.equal(H.T.applyPatch(th, { base: 0, from: 2, msgs: turn(2, "P") }).map((m) => m.turn_id + ":" + m.kind).join(" "), "P-2:user P-2:tool P-2:assistant");

  // Signed in place or afresh, the same messages sign the same.
  assert.notEqual(H.T.workerMsgsRawSig(merged, 0, null), sigNow);
  assert.equal(H.T.workerMsgsRawSig(merged, 0, null), H.T.workerMsgsRawSig(JSON.parse(JSON.stringify(merged)), 0, null));
}

paneMsgActsTest().then(paneForkOnStatusTest).then(paneWorkedFoldTest).then(paneTurnCardsTest).then(groupedReadTest).then(longHistoryIncrementalTest).then(() => console.log("ALL_DRAW_THREAD_PERF_AND_RAF_TESTS_OK"), (err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("drawThread perf & openChat rAF regression test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
