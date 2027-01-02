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
	if err := os.WriteFile(appJSPath, inlinedAppJS(t), 0o600); err != nil {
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
  const media = new Set(); // the media queries that match
  const observers = []; // of an element's size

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
      emit(type, e) { for (const f of listeners.get(type) || []) f(e); },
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
  const docEvents = makeEl();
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
    matchMedia: (q) => ({ matches: media.has(q), addEventListener: noop }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { constructor(f) { this.f = f; } observe(el) { observers.push([el, this.f]); } unobserve() {} disconnect() {} },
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
      addEventListener: (type, fn) => docEvents.addEventListener(type, fn), removeEventListener: noop,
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
    "    echoPaneSend, chatPlaces, chatPlaceKey, jumpToSessTurn, jumpToSessCall, drawThread, redrawWhenForkable, pickTlRow, renderHead, find, openChat, closeStream, resetChat, getThreadTurnNodes, prefs, store, threadCache, loadEarlier, endedLiveCtx,",
    "    getChatPatchRAF: () => chatDrawRAF, sessCardOf, keepThreadEarlier, earlierCursor, saveChatPlace, restoreChatPlace,",
    "    ncTurns, ncPending, ncUnknown, ncNotice, launchStubs, launchingPanes, projLaunchReset,",
    "    openWorkerDrawerStream, closeWorkerDrawerStream, openExt, closeExt, chatFeedSnapshot,",
    "    getLastLive: () => lastLive, getWdLastLive: () => wdLastLive, setExtCur: (id) => { extCur = id; },",
    "    listExternal: (sessions) => { localSessions.ext.fact = { sessions }; showSessionList('ext'); },",
    "    listProjectRows: (sessions, archived = []) => { Object.assign(projUI, { sessions, archived }); syncReplyReference(); },",
    "    setHist: (rows) => { hist = rows; },",
    "    applyPatch, threadMsgs, registerEarlierScroller, scheduleAutoLoadEarlier, startStreamBottomFollow, stopStreamBottomFollow, workerMsgsRawSig, wrapKey, split, resetEarlier, primeThread, getTodos: () => wdTodosState,",
    "    getRenderCalls: () => __rtbCalls.slice(),",
    "    resetRenderCalls: () => { __rtbCalls.length = 0; },",
    "    getDrawCalls: () => __drawCalls.slice(),",
    "    resetDrawCalls: () => { __drawCalls.length = 0; },",
    "    setView: (v, cur = null) => { view = v; current = cur; }, landNext: (id) => { paneLands = id; },",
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

  // What falls due within ms, in order.
  const advance = (ms) => {
    const end = nowMs + ms;
    for (;;) {
      const next = [...timers].filter(([, t]) => t.due <= end).sort((a, b) => a[1].due - b[1].due)[0];
      if (!next) break;
      nowMs = Math.max(nowMs, next[1].due);
      timers.delete(next[0]);
      next[1].fn();
      flushMicrotasks();
    }
    nowMs = end;
  };

  return {
    T: ctx.__perf,
    ctx,
    docEvents,
    advance,
    getEl,
    openedES,
    media,
    resized: (el) => { for (const [of, f] of observers) if (of === el) f([]); },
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

// A chat opened at an unread finish waits for its live view at its end, also when that brings only the messages kept
// from before (drawThread's unchanged path): no place is restored meanwhile. Then it has landed.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setState({ agents: [{ pane_id: "p1", sid: "s1", status: "idle", kind: "claude", is_agent: true, binding: "a", actions: { read: true } }] });
  H.T.setView("pane", "p1");
  const msgs = [{ kind: "user", turn_id: "turn-0", text: "ask" }, { kind: "assistant", turn_id: "turn-0", text: "reply", phase: "final" }];
  const open = () => { H.T.openChat("p1"); const es = H.openedES.at(-1); es.emit("patch", { base: 0, from: 0, msgs, sync: H.openedES.length, seq: 1 }); H.flushRAF(2); return es; };
  open();
  H.T.landNext("p1");
  const sc = H.getEl("#viewer"), end = () => sc.scrollHeight - sc.clientHeight;
  H.ctx.document.body.appendChild(sc); // only what is on the page scrolls
  sc.clientHeight = 200;
  sc.scrollTop = end();
  const es = open();
  assert.ok(el._restore?.land && sc.scrollTop >= end(), "same messages: still at its end, its landing to come");
  es.emit("live", { status: "done", display_status: "done" });
  assert.equal(el._restore, null, "landed once the live view says the turn is over");
  // Landed near the end, the agent goes on by itself: the run line comes up below, the reply stays where it is. Read at
  // its end, the chat goes along.
  const goesOn = (landed) => {
    es.emit("live", { status: "done", display_status: "done" });
    assert.ok(H.getEl("#d-run").hidden);
    H.drainTimers();
    sc.scrollTop = end() - 30;
    el._landedAt = landed ? sc.scrollTop : -1;
    es.emit("live", { status: "working", display_status: "working" });
    assert.ok(!H.getEl("#d-run").hidden);
    return end() - sc.scrollTop;
  };
  assert.equal(goesOn(true), 30, "landed: not pulled to the end");
  assert.ok(goesOn(false) <= 0, "following its end: still at the end");
}

// A launch belongs in the same thread as its eventual transcript. A log, an
// empty snapshot and a reconnect may all arrive before the first user line.
{
  const H = createHarness(), el = H.getEl("#thread"), alert = H.getEl("#launch-notice");
  const pane = { pane_id: "p1", sid: "s1", status: "working", kind: "claude", is_agent: true, binding: "a", actions: { read: true, terminal: true } };
  H.T.setState({ agents: [pane] });
  H.T.setView("pane", "p1");
  const msg = { kind: "user", turn_id: "opening", text: "check **launch**\n\n附件：\n/tmp/one.png", started_at: 1000 };
  const opening = { msg, sid: "s1", binding: "a" };
  H.T.ncTurns.set("p1", opening);
  const check = () => {
    assert.equal(H.getTurnNodes(el).length, 1, "one turn, including before the agent starts");
    assert.match(el.innerHTML, /<strong>launch<\/strong>/);
    assert.match(el.innerHTML, /data-img="\/tmp\/one.png"/);
    assert.doesNotMatch(el.innerHTML, /wd-startup|thread-skel|termcard/);
    assert.ok(H.getEl("#pane-echo").hidden, "no second copy below the thread");
  };
  H.T.resetChat();
  check();
  H.T.openChat("p1");
  let es = H.openedES.at(-1);
  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  es.emit("log", { text: "booting", boot_only: true });
  es.emit("patch", { base: 0, from: 0, msgs: [] });
  H.flushRAF(2);
  check();
  assert.equal(H.T.threadMsgs(el).length, 0, "no local message in patch offsets");
  H.T.closeStream();
  H.T.openChat("p1");
  es = H.openedES.at(-1);
  es.emit("reset", {});
  es.emit("patch", { base: 0, from: 0, msgs: [] });
  H.flushRAF(2);
  check();
  es.emit("log", { alert: "auth" });
  es.emit("patch", { base: 0, from: 0, msgs: [] });
  H.flushRAF(2);
  H.T.ncNotice({ ...el._opening, late: true });
  assert.match(alert.innerHTML, /startup-term/, "a real login prompt can still be acted on");
  check();
  es.emit("reset", {});
  check();
  pane.status = "idle";
  pane.actions.interrupt = true;
  H.T.renderHead();
  assert.equal(H.getEl("#d-stop").hidden, false);
  opening.unknown = true;
  H.T.ncPending.set("probe", {op:"probe",pane:"p1",scope:"s1",o:opening});
  es.emit("patch", { base: 0, from: 0, msgs: [{ ...msg, first: true, turn_id: "real" }] });
  H.flushRAF(2);
  check();
  assert.equal(H.T.ncTurns.size, 0);
  assert.equal(H.T.ncPending.size, 0, "first user line settled the launch");
  const recovered = {op:"moved", pane:"", scope:"s1", d:{}, o:{...opening, binding:"old", unknown:false}};
  H.T.ncPending.set(recovered.op, recovered);
  H.T.ncUnknown(recovered);
  assert.equal(H.T.ncPending.size, 0, "current run had the same first line before a SID-only receipt");
  assert.equal(H.getEl("#d-stop").hidden, true, "the live agent's idle status takes over");
  assert.equal(alert.hidden, true);
  assert.equal(H.getTurnNodes(el)[0].dataset.turnId, "real");
  es.emit("patch", { base: 0, from: 1, msgs: [{ kind: "assistant", turn_id: "real", text: "response" }] });
  H.flushRAF(60);
  check();
  assert.match(el.textContent, /response/);
}

// Any other way into a chat of my own (a reload, a restart on another model, a branch): loading till its messages are
// read, and its terminal is named only when something is wrong. A worker's pane still tells of its start.
{
  const H = createHarness(), el = H.getEl("#thread");
  const pane = { pane_id: "p1", sid: "s1", status: "idle", kind: "claude", is_agent: true, binding: "a", actions: { read: true, terminal: true } };
  const open = (more) => {
    H.T.setState({ agents: [{ ...pane, ...more }] });
    H.T.setView("pane", "p1");
    H.T.resetChat();
    H.T.openChat("p1");
    return H.openedES.at(-1);
  };
  const shows = () => ["thread-skel", "thread-empty", "wd-startup-note", "startup-term"].filter((c) => el.innerHTML.includes(c));
  let es = open();
  const writes = el._innerHTMLWrites;
  el._redraw(); // its card's list came first
  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  es.emit("log", { text: "", alert: "", boot_only: true });
  assert.deepEqual([shows(), el._innerHTMLWrites], [["thread-skel"], writes], "still loading, its rows left alone");
  es.emit("log", { text: "", alert: "auth" });
  assert.deepEqual(shows(), ["wd-startup-note", "startup-term"], "a sign-in is asked for");
  es.emit("log", { text: "", alert: "" });
  assert.deepEqual(shows(), ["thread-skel"], "signed in: loading again");
  H.drainTimers();
  assert.deepEqual(shows(), ["wd-startup-note", "startup-term"], "no log found in time: a way to its terminal");
  es.emit("log", { text: "", ready: true });
  assert.deepEqual(shows(), ["thread-empty", "startup-term"], "at its prompt with no log found: what it may hold is in its terminal");
  es.emit("log", { text: "", alert: "" });
  assert.deepEqual(shows(), ["thread-empty", "startup-term"], "at work on the first one, its log not found yet: no loading rows");
  es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "t", text: "hi" }] });
  H.flushRAF(2);
  assert.deepEqual([shows(), H.getTurnNodes(el).length], [[], 1]);

  es = open();
  es.emit("meta", { kind: "claude", status: "idle", structured: false });
  es.emit("log", { text: "", alert: "error", detail: "no such file" });
  es.emit("live", { status: "idle" });
  assert.deepEqual(shows(), ["wd-startup-note", "startup-term"], "a failed start at rest keeps the way to its terminal");
  es.emit("meta", { kind: "claude", status: "idle", structured: true });
  assert.deepEqual(shows(), ["thread-skel"], "its log found after all");
  es.emit("meta", { kind: "claude", status: "blocked", structured: false });
  es.emit("log", { text: "", alert: "prompt" });
  es.emit("meta", { kind: "claude", status: "idle", structured: false });
  es.emit("log", { text: "", alert: "" });
  es.emit("live", { status: "idle" });
  assert.deepEqual(shows(), ["thread-skel"], "its folder trusted: loading, not failed");

  es = open();
  es.emit("meta", { kind: "claude", status: "idle", structured: true });
  es.emit("patch", { base: 0, from: 0, msgs: [] });
  H.flushRAF(2);
  assert.deepEqual(shows(), ["thread-empty"], "a log with no messages yet");

  es = open({ actions: { read: true } });
  es.emit("meta", { kind: "codex", status: "idle", structured: false });
  es.emit("log", { ready: true });
  assert.deepEqual(shows(), ["thread-empty"], "no terminal to open");

  es = open({ worker_group: "g" });
  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  assert.deepEqual(shows(), ["wd-startup-note", "startup-term"], "Calico's own pane");
}

// Sent while its image was still going up: the bubble takes it once it is there, its text the same.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setState({ agents: [{ pane_id: "p1", sid: "s1", status: "working", kind: "claude", is_agent: true, binding: "a", actions: { read: true } }] });
  H.T.setView("pane", "p1");
  const opening = { msg: { kind: "user", turn_id: "opening", text: "check this", started_at: 1000 }, sid: "s1", binding: "a" };
  H.T.ncTurns.set("p1", opening);
  H.T.resetChat();
  assert.match(el.innerHTML, /check this/);
  assert.doesNotMatch(el.innerHTML, /data-img/);
  opening.msg = { ...opening.msg, text: "check this\n\n附件：\n/tmp/one.png" };
  H.T.drawThread([]);
  assert.match(el.innerHTML, /data-img="\/tmp\/one.png"/);
  assert.equal(el.innerHTML.split("check this").length, 2, "one bubble");
}

// A process may fail after naming its pane. A follow-up draft must never be typed into
// the shell left behind, including when an agent appeared briefly between the two lines.
{
  const {T} = createHarness(), id = "w1:p1";
  const stub = { pane_id: id, is_agent: true, launch: {}, status: "starting", actions: { read: true } };
  T.launchStubs.set(id, stub);
  T.launchingPanes.add(id);
  T.setState({ agents: [{ pane_id: id, is_agent: true, kind: "claude" }] });
  assert.equal(T.find(id).kind, "claude");
  T.setState({ shells: [{ pane_id: id, actions: { terminal: true } }] });
  stub.status = "failed";
  assert.equal(T.find(id), stub);
  T.projLaunchReset();
  assert.equal(T.launchingPanes.has(id), false, "sign-out releases a late launch even after the user line arrived");
  assert.equal(T.launchStubs.has(id), false);
}

// Relative links use this thread's directory, including when a streamed reply grows.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setView("pane", "p1");
  const setPane = (cwd, status = "working") => H.T.setState({ agents: [
    { pane_id: "p1", name: "dev", session: "s1", is_agent: true, kind: "codex", cwd, status }
  ] });
  setPane("");
  H.T.openChat("p1");
  const es = H.openedES.at(-1);
  const reply = "[打开](./preview.html)";
  es.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "t1", text: "preview" }, { kind: "assistant", turn_id: "t1", text: reply }] });
  H.flushRAF(60);
  assert.ok(el.textContent.includes("打开") && !el.innerHTML.includes("html-link"), "no guessed base when the directory is unknown");
  setPane("/tmp/project");
  H.T.renderHead();
  H.flushRAF(2);
  assert.ok(el.innerHTML.includes('data-path="/tmp/project/preview.html"'), "resolve from the directory itself");
  assert.ok(!el.innerHTML.includes("data-output-path"), "a streamed link can still turn into an inline reference");
  H.T.resetRenderCalls();
  es.emit("patch", { base: 0, from: 0, pos: 1, append_text: "\n\n![预览](./preview.png)" });
  H.flushRAF(60);
  assert.deepEqual(H.getRenderCalls(), [], "the stream should append without a full render");
  assert.ok(el.innerHTML.includes('data-img="/tmp/project/preview.png"'), "streamed image uses the same base");
  setPane("/tmp/other");
  es.emit("patch", { base: 0, from: 0, pos: 1, append_text: "\n\nDone" });
  H.flushRAF(60);
  assert.ok(el.innerHTML.includes('data-img="/tmp/other/preview.png"'), "a growing reply must drop its old base");
  setPane("/tmp/final", "idle");
  H.T.renderHead();
  H.flushRAF(2);
  assert.ok(el.innerHTML.includes('data-output-path="/tmp/final/preview.html"'), "the settled HTML card must not reuse a stale directory");
  assert.ok(el.innerHTML.includes('data-output-path="/tmp/final/preview.png"'), "the streamed image settles into a reviewable card");
  const preview = el.querySelector(".reply-output");
  assert.ok(preview);
  // Even a same-parent insertBefore detaches an iframe's document and starts a new load.
  const turn = preview.closest(".turn"), removeChild = turn.removeChild;
  turn.removeChild = (child) => {
    assert.ok(!child.contains(preview), "do not reinsert the live preview while dropping obsolete actions");
    return removeChild(child);
  };
  setPane("/tmp/final", "working");
  H.T.renderHead();
  H.flushRAF(4);
  assert.equal(el.querySelector(".reply-output"), preview, "waking up must preserve the interactive preview before a new message arrives");
  const partial = { kind: "assistant", turn_id: "t2", text: "[new](new.html)", status: "running" };
  es.emit("patch", { base: 0, from: 2, msgs: [{ kind: "user", turn_id: "t2", text: "more" }, partial] });
  H.flushRAF(60);
  assert.ok(!el.innerHTML.includes('data-output-path="/tmp/final/new.html"'), "a line being written might still become an inline citation");
  es.emit("patch", { base: 0, from: 3, msgs: [{ ...partial, status: "", phase: "final" }] });
  H.flushRAF(60);
  assert.ok(el.innerHTML.includes('data-output-path="/tmp/final/new.html"'), "a final reply settles while the session continues working");
  const last = el.querySelectorAll(".reply-output").at(-1);
  H.T.setState({ agents: [] });
  H.T.renderHead();
  H.flushRAF(4);
  assert.equal(el.querySelectorAll(".reply-output").at(-1), last, "the ended pane preserves the same interactive card");
  assert.equal(el.querySelector(".reply-output"), preview, "the old preview survived a new turn and the end of the pane");
  turn.removeChild = removeChild;
  H.T.closeStream();
  H.T.setView("pane", "p2");
  H.T.drawThread([{ kind: "assistant", text: "[other](/tmp/final/new.html)" }], el);
  assert.ok(!el.innerHTML.includes("data-output-path"), "an unlisted pane cannot inherit another pane's source");
}

// A reply without Markdown links can still deliver files by path.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setView("pane", "p1");
  H.T.setState({ agents: [{ pane_id: "p1", kind: "claude", name: "dev", is_agent: true, status: "idle", cwd: "/work" }] });
  H.T.drawThread([{ kind: "assistant", started_at: 41, phase: "final",
    text: "已生成 /work/a.html 和 \x60/work/a.png\x60 以及 ./notes.md，参见 /work/b.md:42 和 /work/c.go" }], el);
  assert.equal((el.innerHTML.match(/data-output-at="41"/g) || []).length, 3, "no line or source code references");
  assert.ok(el.innerHTML.includes("as=image") && el.innerHTML.includes("as=html") && !el.innerHTML.includes("data-output-path"));
}

// A1, A2, B -> B, C: B keeps its preview as C takes A2's former number.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setView("pane", "p1");
  H.T.setState({ agents: [{ pane_id: "p1", kind: "claude", name: "dev", is_agent: true, status: "idle" }] });
  const say = { kind: "assistant", turn_id: "t", text: "[report](/work/report.html)", started_at: 10, phase: "final" };
  const notes = [1, 2].map(n => ({ ...say, started_at: n, phase: "interim", text: "checking " + n }));
  H.T.drawThread(H.T.applyPatch(el, { base: 0, from: 0, msgs: [...notes, say] }), el);
  const preview = el.querySelector(".reply-output"), turn = preview.closest(".turn"), remove = turn.removeChild;
  turn.removeChild = (child) => { assert.ok(!child.contains(preview), "renumbering never detaches the iframe"); return remove(child); };
  H.T.drawThread(H.T.applyPatch(el, { base: 2, from: 3, msgs: [{ ...say, started_at: 20, text: "later" }] }), el);
  assert.equal(el.querySelector(".reply-output"), preview);
  assert.equal(preview.closest(".assistant"), turn.firstElementChild);
  assert.deepEqual(turn.children.map(c => c.dataset.segKey), ["rep:0", "acts:rep:0", "rep:1", "acts:rep:1"]);
  assert.equal(turn.children[2].textContent, "later");
}

// Answers to a question the agent went on without settle its card, however many turns back, and are all their own
// bubble says; with the card on a page not loaded, it says what was asked too.
{
  const H = createHarness(), el = H.getEl("#thread");
  H.T.setView("pane", "p1");
  H.T.setState({ agents: [{ pane_id: "p1", kind: "codex", name: "dev", is_agent: true, status: "working" }] });
  const ask = { kind: "ask", name: "request_user_input_async", turn_id: "t1", step_id: "ask:c1", text: "发布吗？\n通知谁？", qa: [{ question: "发布吗？" }, { question: "通知谁？" }] };
  const user = (n, text, replies) => ({ kind: "user", turn_id: "t" + n, text, started_at: n, replies });
  const say = (n) => ({ kind: "assistant", turn_id: "t" + n, text: "reply " + n, phase: "final", started_at: n });
  const before = [user(1, "go"), ask, user(2, "顺便看下测试"), say(2), user(3, "谢谢"), say(3)];
  const answers = (...is) => user(3 + is.length, "发布吗？ → 发布\n通知谁？ → 值班", is.map((index) => ({ ask: "ask:c1", index, answer: ["发布", "值班"][index] })));
  const card = () => el.querySelector(".ask-card"), bubble = () => Array.from(el.querySelectorAll(".user")).at(-1).textContent;
  const draw = (from, msgs) => { H.T.resetRenderCalls(); H.T.drawThread(H.T.applyPatch(el, { base: 0, from, msgs }), el); };
  draw(0, before);
  assert.ok(!card().classList.contains("is-answered"), "not answered yet");
  draw(6, [answers(0), say(4)]);
  assert.deepEqual(H.getRenderCalls(), ["t1", "t3", "t4"], "the turn that asked, and those a new turn draws anyway");
  assert.ok(card().classList.contains("is-answered"));
  assert.equal(card().textContent, "已回答 1/2 个问题发布吗？发布通知谁？未回答");
  assert.equal(bubble(), "发布");
  draw(6, [answers(0, 1), say(5)]);
  assert.equal(card().textContent, "已回答 2 个问题发布吗？发布通知谁？值班");
  assert.equal(bubble(), "已回答 2 个问题");
  draw(6, [answers(0, 1), { ...say(5), text: "more" }]);
  assert.deepEqual(H.getRenderCalls(), ["t5"], "settled once: the turn that asked stays as it is");
  H.T.drawThread([answers(0, 1), say(5)], H.getEl("#wd-thread"));
  assert.ok(H.getEl("#wd-thread").textContent.includes("发布吗？ → 发布"), "its card is not loaded: whole");

  // Never answered: the next message of mine ends it, once, unless it answers another; so does a stop of its turn.
  const other = { ...ask, step_id: "ask:c2", started_at: 9 }, last = () => el.querySelectorAll(".ask-card").at(-1);
  draw(0, [user(1, "go"), ask, other, answers(0, 1), say(5)]);
  assert.ok(card().classList.contains("is-answered"));
  assert.ok(last().classList.contains("open"), "another one's answer leaves it be");
  draw(5, [user(6, "继续"), say(6)]);
  assert.ok(last().classList.contains("is-over"));
  assert.equal(last().textContent, "未回答，已被新消息取代发布吗？通知谁？");
  assert.ok(card().classList.contains("is-answered"));
  draw(7, [{ ...other, turn_id: "t6", step_id: "ask:c3" }]);
  assert.ok(last().classList.contains("open"));
  draw(7, [{ ...other, turn_id: "t6", step_id: "ask:c3", status: "interrupted" }, user(7, "再来"), say(7)]);
  assert.deepEqual(H.getRenderCalls(), ["t6", "t7"], "the turns before stay as they are");
  assert.equal(last().textContent, "未回答，已中止发布吗？通知谁？", "stopped before my next message");
  const late = { ...other, turn_id: "t6", step_id: "ask:c4", started_at: 20 }, first = { ...user(8, "慢着"), sent_at: 14 };
  draw(7, [late, first, user(9, "等等")]);
  assert.ok(last().classList.contains("is-over"), "read before it tells when I sent it");
  draw(9, [{ ...user(9, "等等"), sent_at: 15 }]);
  assert.ok(last().classList.contains("open"), "told: not ended after all");
  draw(8, [{ ...user(8, "慢着"), sent_at: 15 }, say(8)]);
  assert.ok(last().matches(".open[data-aside]"), "asked after I sent it: not seen by then");
  draw(10, [user(9, "再来"), say(9)]);
  assert.ok(last().textContent.startsWith("未回答，已被新消息取代"), "the next one ends it, further back as it is");
  const sync = { ...ask, name: "AskUserQuestion", step_id: "", status: "" };
  H.T.drawThread([user(1, "go"), sync, user(2, "等等")], H.getEl("#wd-thread"));
  assert.ok(!H.getEl("#wd-thread").textContent.includes("取代"), "one its turn waits on is up still");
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
  wd._redraw = () => H.T.drawThread(msgs2Paced, wd, "empty", { noBirthPace: true });
  wd._redraw();
  assert.deepEqual(H.getRenderCalls(), [], "the turn's end waits till its reply is typed out");
  for (let i = 0; i < 60 && H.getRAFCount(); i++) H.flushRAF();
  assert.deepEqual(H.getRenderCalls(), ["t-5"], "post-pacer settle reconciles only t-5 while skipping t-0..t-4");
  wd._redraw = null;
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
    { kind: "tool", turn_id: "e-2", step_id: "s-2b", name: "Bash", status: "done", input: "echo ho", output: "ho" },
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
  th._pages.log = "old";
  H.T.sessCardOf(th).ov = { log: "old" };
  const seek = th._seek = th._earlierAhead = new AbortController();
  es.emit("reset", {});
  assert.ok(th._earlierGen > gen && !th._loadingEarlier && th._older === null && th._olderEarlier === 0, "the old transcript's paging is dropped");
  assert.ok(seek.signal.aborted && !th._seek && !th._pages.log && !H.T.sessCardOf(th).ov, "a new log on the same pane starts without the previous seek or token");
  assert.equal(th._earlierURL, url, "and the pane still pages back");
  assert.equal(th._earlierIdentity, "p:p1", "later reads and invalidation still own the same pane cache");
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
  esX.emit("patch", { base: 0, from: 1, sync: 21, seq: 3, msgs: [{ kind: "assistant", turn_id: "x", text: "[report](./report.html)" }] });
  H.flushRAF(1);
  assert.ok(x.textContent.includes("report") && !x.innerHTML.includes("html-link"), "no directory listed yet");
  H.T.listExternal([{ id: "x1", kind: "codex", cwd: "/tmp/external" }]);
  assert.ok(x.innerHTML.includes('data-output-path="/tmp/external/report.html"'), "late listing resolves the existing reply");
  H.T.listExternal([{ id: "x1", kind: "codex", cwd: "/tmp/external", machine: "remote" }]);
  assert.ok(x.innerHTML.includes('data-output-machine="remote"'), "a machine change must redraw the same path");
  const card = x.querySelector(".reply-output");
  H.T.listExternal([]);
  x._redraw();
  assert.equal(x.querySelector(".reply-output"), card, "the transcript outlives its external listing");
  H.T.closeExt();
  assert.equal(esX.readyState, 2);
}

// Older project sessions are opened by reference. Only the matching Hub row can authorize a preview.
{
  const H = createHarness(), x = H.getEl("#x-thread");
  H.T.setView("ext");
  H.T.setExtCur("s:claude/older@desk?cwd=/untrusted");
  x._live = H.T.endedLiveCtx;
  x._msgs = [{ kind: "assistant", text: "[page](./page.html)\n[shot](/work/shot.png)" }];
  x._redraw = () => H.T.drawThread(x._msgs, x);
  x._redraw();
  assert.ok(!x.innerHTML.includes("data-output-path"), "a link alone cannot trigger file reads");
  const row = { session: "older", kind: "claude", project: "p", sid: "s", cwd: "/verified", machine: "other" };
  H.T.listProjectRows([row]);
  assert.ok(!x.innerHTML.includes("data-output-path"), "same native id on another device");
  H.T.listProjectRows([{ ...row, machine: "desk" }]);
  assert.ok(x.innerHTML.includes('data-output-path="/verified/page.html"'));
  assert.equal(x.querySelectorAll(".reply-output").length, 2);
  assert.ok(x.innerHTML.includes('data-output-machine="desk"') && !x.innerHTML.includes("/untrusted"));
  const page = x.querySelector(".reply-output");
  H.T.listProjectRows([]);
  assert.equal(x.querySelector(".reply-output"), page, "keep the preview between an archive and the next listing");
  H.T.listProjectRows([], [{ ...row, machine: "desk", archived: true }]);
  assert.equal(x.querySelector(".reply-output"), page);
  H.T.setExtCur("s:claude/older@other?cwd=/untrusted");
  x._redraw();
  assert.ok(!x.innerHTML.includes("data-output-path"), "an archived reference is machine-specific");
  H.T.listProjectRows([], [{ ...row, archived: true }]);
  assert.ok(x.innerHTML.includes('data-output-path="/verified/page.html" data-output-machine="other"'));
  H.T.setExtCur("h:ended");
  H.T.setHist([{ ...row, id: "ended", cwd: "/history" }]);
  x._redraw();
  const ended = x.querySelector(".reply-output");
  assert.equal(ended.dataset.outputPath, "/history/page.html");
  H.T.setHist([]);
  x._redraw();
  assert.equal(x.querySelector(".reply-output"), ended, "same history record after removal");
  H.T.setExtCur("ended");
  x._redraw();
  assert.ok(!x.innerHTML.includes("data-output-path"), "an external id cannot inherit a history record");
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
  // As the hub tags a Claude Code turn: prose that work follows is an interim note, the last the final reply. A note
  // copies but does not fork; the reply only a compaction notice follows does, once the work is over.
  forkState("working", "claude");
  const compacted = [
    { kind: "user", turn_id: "k-1", text: "look", started_at: 1000, first: true },
    { kind: "assistant", turn_id: "k-1", phase: "interim", text: "LOOKING", started_at: 2000 },
    { kind: "tool", turn_id: "k-1", block: "k-t", step_id: "k-t", name: "Bash", category: "command", status: "done", input: "ls", output: "ok" },
    { kind: "assistant", turn_id: "k-1", text: "FOUND", started_at: 3000 },
    { kind: "compaction", turn_id: "k-1", text: "Compacted summary" },
  ];
  draw(compacted);
  assert.deepEqual(H.getTurnNodes(th)[0].children.map((c) => c.dataset.segKey).slice(0, 7), ["u", "acts:u", "rep:0", "acts:rep:0", "cap:k-1", "rep:1", "acts:rep:1"]);
  assert.ok(H.getTurnNodes(th)[0].children[2].textContent.includes("LOOKING"), "the note stays prose, out of its run");
  const lookBar = bars()[0][1];
  assert.deepEqual(acts(lookBar), ["copy-btn", "t"], "the note: copy, time");
  await click(lookBar.children[0]);
  assert.equal(copied[copied.length - 1], "LOOKING");
  forkState("idle", "claude");
  draw(compacted);
  assert.deepEqual(H.getTurnNodes(th)[0].children.map((c) => c.dataset.segKey), ["u", "acts:u", "rep:0", "acts:rep:0", "cap:k-1", "rep:1", "acts:rep:1", "cmp:k-1:cmp:0"], "work over: all where it was, the compaction still after the reply");
  assert.deepEqual(bars()[0].map(forkOf), [["u:0"], [], ["a:3"]], "the final reply before a compaction forks");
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

  // A real prepend moves all array indices. The old bars stay put, including as
  // the live window slides and the dropped turn joins the page just read.
  H.T.setSup({});
  forkState("idle");
  const turn = (i) => ["user", "assistant"].map(kind => ({ kind, turn_id: "p-" + i, text: kind + i }));
  let fork, quoted;
  Object.assign(H.T.split, { frame: {}, peer: { quote: text => (quoted = text) } });
  H.ctx.fetch = async (url, opts) => {
    const isFork = url === "/api/session/fork";
    if (isFork) fork = JSON.parse(opts.body);
    const data = isFork ? { starting: true, pane_id: "fork" } : { messages: turn(1), earlier: 10 };
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => data, text: async () => JSON.stringify(data) };
  };
  const pageURL = c => "/api/pane/p1/earlier?before=" + c;
  H.T.resetEarlier(th, pageURL, "p1");
  th._redraw = () => draw(H.T.threadMsgs(th));
  const live = { base: 0, from: 0, msgs: [2, 3, 4].flatMap(turn), earlier: 20 };
  H.T.applyPatch(th, live);
  th._redraw();
  const kept = bars()[1][1];
  H.T.resetRenderCalls();
  await H.T.loadEarlier(th);
  assert.ok(H.getRenderCalls().every(id => id === "p-1" || id === "p-2"), "only the new page and its boundary may render");
  assert.equal(bars()[2][1], kept, "the old reply keeps its buttons");
  assert.ok(!th.querySelector(".is-earlier-entering"), "a personal page is visible on arrival");
  await click(bars()[0][1].querySelector("[data-copy-msg]"));
  await click(bars()[1][0].querySelector("[data-copy-msg]"));
  assert.deepEqual(copied.slice(-2), ["assistant1", "user2"]);
  H.T.resetRenderCalls();
  H.T.applyPatch(th, { base: 2, from: 6, msgs: turn(5), earlier: 30 });
  th._redraw();
  assert.equal(bars().length, 5);
  assert.ok(H.getRenderCalls().every(id => id === "p-4" || id === "p-5"), "the sliding window leaves old turns intact");
  await click(bars()[2][1].querySelector("[data-split-quote]"));
  assert.ok(quoted.endsWith("assistant3"));
  await click(bars()[0][0].querySelector("[data-fork-msg]"));
  const input = fork.input || fork;
  assert.deepEqual([input.session, input.turn_id, input.msg, input.text], ["s-1", "p-1", "user", "user1"]);

  H.T.resetEarlier(th, null);
  th._msgs = null;
  H.T.resetEarlier(th, pageURL, "p1");
  H.T.primeThread(th, "p1");
  assert.equal(bars().length, 4);
  H.T.resetRenderCalls();
  H.T.applyPatch(th, live);
  th._redraw();
  assert.deepEqual(H.getRenderCalls(), [], "a matching live read reuses the cached page, including its older turns");
  await click(bars()[1][1].querySelector("[data-copy-msg]"));
  assert.equal(copied.at(-1), "assistant2");
}

// A deep seek, two-way reading and a moving live tail, through the real request,
// grouping, DOM patch and copy handlers. Offsets are ten bytes apart in this log.
async function chatPagesTest() {
  const H = createHarness(), T = H.T, th = H.getEl("#thread");
  T.setView("pane", "p1");
  T.setState({ agents: [{ pane_id: "p1", name: "agent", kind: "codex", status: "working", is_agent: true, cwd: "/w" }] });
  const turn = n => ["user", "assistant"].map(kind => ({ kind, turn_id: "turn-" + 10*n, text: kind + n }));
  const src = { url: "/api/panes/p1/earlier?", work: "/api/panes/p1/work?", log: "log/one" };
  th.offsetParent = th;
  th._redraw = () => T.drawThread(T.threadMsgs(th), th, "empty", { noBirthPace: true });
  T.resetEarlier(th, c => src.url + "before=" + c, "p1", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: turn(500), earlier: 5000 });
  th._redraw();
  const card = T.sessCardOf(th);
  const jump = n => T.jumpToSessTurn(card, "turn-" + 10*n, 10*n);
  const calls = [];
  let hold, empty = false;
  H.ctx.fetch = async (url, { signal }) => {
    const q = new URL(url, "https://test").searchParams;
    const start = q.has("before") ? Math.max(0, +q.get("before") / 10 - 30) :
      q.has("at") ? Math.max(0, +q.get("at") / 10 - 6) : +q.get("after") / 10;
    const end = Math.min(start + 30, +(q.get("stop") || q.get("before")) / 10);
    const reply = { window: true, log: src.log, earlier: start * 10, later: end * 10,
      messages: Array.from({ length: end - start }, (_, i) => turn(start + i)).flat() };
    calls.push({ q, signal });
    if (hold) await hold;
    return { ok: true, status: 200, headers: { get: () => "application/json" },
      text: async () => JSON.stringify(empty ? { window: true, earlier: 0, messages: [] } : reply) };
  };
  const nodes = () => H.getTurnNodes(th);
  const check = (lo, hi) => {
    assert.deepEqual(nodes().map(t => t.dataset.turnId), Array.from({ length: hi-lo+1 }, (_, i) => "turn-" + (lo+i) * 10));
    for (const t of nodes()) {
      const btn = t.querySelector("[data-copy-msg]");
      const i = Number(btn.dataset.copyMsg.split(":")[1]) - th._copyBase;
      assert.equal(th._copyMsgs[i]?.turn_id, t.dataset.turnId, "copy still points to the visible message");
    }
  };
  await jump(36);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].q.get("at"), "360");
  assert.equal(calls[0].q.get("stop"), "5000");
  check(30, 59);
  const first = nodes()[0];
  T.keepThreadEarlier("p1", [...turn(499), ...turn(500), ...turn(501)], 4990);
  T.applyPatch(th, { base: 2, from: 2, msgs: turn(501), earlier: 5010 });
  th._redraw();
  assert.deepEqual(Array.from(T.threadMsgs(th), m => m.text), ["user501", "assistant501"]);
  assert.equal(nodes()[0], first, "the live view advances independently");
  await T.loadEarlier(th);
  check(0, 59);
  assert.equal(nodes()[30], first, "prepends retain the visible turn");
  await T.loadEarlier(th, { later: true });
  check(0, 89);
  const kept = nodes()[83];
  for (const t of nodes()) t.getBoundingClientRect = () => ({ top: -5000, bottom: -4800 });
  await T.loadEarlier(th, { later: true });
  check(60, 119);
  assert.equal(nodes()[23], kept, "dropping the far end reuses the visible DOM");
  assert.equal(calls.at(-1).q.get("after"), "900");
  for (const t of nodes()) t.getBoundingClientRect = () => ({ top: 5000, bottom: 5200 });
  await T.loadEarlier(th);
  const anchor = nodes()[10];
  await T.loadEarlier(th);
  check(0, 59);
  assert.equal(nodes()[40], anchor, "dropping the tail keeps the visible DOM too");
  await jump(456);
  check(450, 479);
  await T.loadEarlier(th, { later: true });
  check(450, 501);
  assert.ok(!th._reading, "a contiguous page rejoins the newest live tail");
  const sc = H.getEl("#viewer");
  H.getEl("#body").appendChild(sc);
  // A jump on the joined page has 50px of space below it. A late
  // shrink above it makes the browser clamp scrollTop to the new end.
  const oldHeight = Object.getOwnPropertyDescriptor(sc, "scrollHeight");
  let end = 438;
  Object.defineProperty(sc, "scrollHeight", { get: () => sc.clientHeight + end });
  nodes()[6].getBoundingClientRect = () => ({ top: 60 + end - 50 + 12 - sc.scrollTop });
  await jump(456);
  assert.equal(sc.scrollTop, 388);
  end -= 116;
  sc.scrollTop = end;
  sc.emit("scroll", {});
  H.flushRAF();
  assert.equal(sc.scrollTop, 272, "a browser clamp on the live tail is not a manual scroll");
  assert.equal(card.jumped.st, 272, "the selected message stays highlighted after the correction");
  // Inertia after touchend can move by just a few pixels per event.
  for (let i = 0; i < 2; i++) {
    sc.scrollTop -= 3;
    sc.emit("scroll", {});
  }
  H.flushRAF();
  assert.equal(sc.scrollTop, 266, "slow scrolling adds up instead of snapping back to the anchor");
  assert.ok(!th._scrollPin);
  // The next message cannot reach the header, even before the reflow.
  const oldTop = Object.getOwnPropertyDescriptor(sc, "scrollTop");
  let pos = sc.scrollTop;
  Object.defineProperty(sc, "scrollTop", { get: () => Math.min(pos, end), set: n => { pos = Math.min(n, end); } });
  nodes()[7].getBoundingClientRect = () => ({ top: 60 + end + 90 - sc.scrollTop });
  await jump(457);
  assert.equal(sc.scrollTop, end);
  end -= 116;
  sc.emit("scroll", {});
  H.flushRAF();
  assert.deepEqual({ ...card.jumped }, { id: "turn-4570", st: end }, "a jump already at the bottom stays selected");
  Object.defineProperty(sc, "scrollTop", oldTop);
  Object.defineProperty(sc, "scrollHeight", oldHeight);
  let release;
  hold = new Promise(done => { release = done; });
  const firstSeek = jump(90), stale = calls.at(-1), next = jump(0);
  release();
  await Promise.all([firstSeek, next]);
  assert.ok(stale.signal.aborted, "a superseded seek never lands, even if it answers");
  check(0, 29);
  assert.equal(calls.at(-1).q.get("at"), "0");
  await jump(501);
  check(501, 501);
  hold = new Promise(done => { release = done; });
  const pending = jump(240), request = calls.at(-1);
  await T.echoPaneSend("p1", "/compact", async () => {});
  release();
  await pending;
  assert.ok(request.signal.aborted && calls.at(-1) === request, "sending cancels a seek without letting it retry");
  check(501, 501);
  const live = turn(501);
  live[1].text += " typing a longer answer";
  T.applyPatch(th, { base: 2, from: 3, msgs: live.slice(1), earlier: 5010 });
  th._redraw();
  assert.ok(th._streamPacer?.active, "the reply is still being typed");
  await jump(490);
  check(484, 501);
  assert.ok(!th._streamPacer, "a seek into the adjoining page draws before the next animation frame");
  // A brand new connection numbers its patch from zero, including when no
  // more messages arrived between the page request and the disconnect.
  T.applyPatch(th, { base: 0, from: 0, msgs: live, earlier: 5010 });
  th._redraw();
  check(484, 501);
  assert.equal(T.earlierCursor(th), 4840);
  await T.loadEarlier(th);
  await T.loadEarlier(th);
  for (const t of nodes()) t.getBoundingClientRect = () => ({ top: -5000, bottom: -4800 });
  const added = Array.from({ length: 20 }, (_, i) => turn(502+i)).flat();
  T.applyPatch(th, { base: 40, from: 2, msgs: added, earlier: 5210 });
  th._redraw();
  check(461, 521);
  assert.equal(T.earlierCursor(th), 4610, "the live feed sliding alone also bounds the joined page");
  empty = true;
  await T.loadEarlier(th);
  assert.equal(T.earlierCursor(th), 0, "a metadata-only prefix finishes paging");
  assert.equal(th.querySelector(".earlier-row"), null);
  assert.ok(calls.every(({q}) => q.get("log") === "log/one" && !q.has("from") && q.get("window") === "1"));

  // Reopening with the very same live message must not bring back the
  // stale history or token that caused the server to reject a read.
  T.resetEarlier(th, null);
  T.resetEarlier(th, c => src.url + "before=" + c, "p1", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: turn(521), earlier: 5210 });
  assert.ok(th._older?.length);
  H.ctx.fetch = async () => ({ ok: false, status: 409, headers: { get: () => "application/json" },
    text: async () => JSON.stringify({ error: "log replaced", code: "log_changed" }) });
  await T.jumpToSessTurn(card, "turn-10", 10);
  assert.ok(th._earlierTerminal && !th._older && !th._pages.log);
  T.resetEarlier(th, null);
  T.resetEarlier(th, c => src.url + "before=" + c, "p1", { ...src, log: "log/two" });
  T.applyPatch(th, { base: 0, from: 0, msgs: turn(521), earlier: 5210 });
  assert.ok(!th._older && !th._earlierTerminal && th._pages.log === "log/two");

  // A single turn spans many pages. The live tail starts after the user
  // line, and a paragraph near a part's end needs the next part below it.
  const part = at => [{ kind: "assistant", turn_id: "turn-0", text: "reply at " + at }];
  th._placeKey = "long";
  T.resetEarlier(th, c => src.url + "before=" + c, "first", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: [...turn(0), ...part(1800)], earlier: 0 });
  th._redraw();
  for (const n of nodes()[0].children) {
    if (n.dataset.segKey === "rep:1") break;
    n.getBoundingClientRect = () => ({ top: -20, bottom: 60 });
  }
  const whole = T.saveChatPlace(th, sc, { atBottom: false, scrollTop: 40 });
  assert.equal(whole.at, 0);
  assert.equal(whole.segKey, "rep:1");
  // A reply still being written can start deep in a turn, after a repeat.
  // Its position survives a changing text, user id and page boundary.
  T.resetEarlier(th, c => src.url + "before=" + c, "growing", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: [...turn(1), { kind: "assistant", turn_id: "turn-10", text: "typing", line: 4810 }], earlier: 10 });
  th._redraw();
  for (const n of nodes()[0].children) {
    if (n.dataset.segKey === "rep:1") break;
    n.getBoundingClientRect = () => ({ top: -20, bottom: 60 });
  }
  const growing = T.saveChatPlace(th, sc, { atBottom: false, scrollTop: 20 });
  assert.equal(growing.at, 4810);
  T.resetEarlier(th, c => src.url + "before=" + c, "long", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: [...part(3600), ...part(4200)], earlier: 3600 });
  th._redraw();
  const kids = Array.from(nodes()[0].children);
  const lastReply = kids.find(n => n.dataset.segKey === "rep:1");
  assert.equal(lastReply.nextElementSibling.dataset.segKey, "acts:rep:1");
  for (const n of kids.slice(0, kids.indexOf(lastReply) + 1)) n.getBoundingClientRect = () => ({ top: -20, bottom: 60 });
  const saved = T.saveChatPlace(th, sc, { atBottom: false, scrollTop: 10 });
  assert.equal(saved.at, 3600, "the initial half-turn restores at the live cut, not at its author's line");
  assert.equal(saved.partOf, "turn-0");
  assert.equal(saved.anchorKey, lastReply.dataset.anchorKey, "a visible copy bar follows its own reply");
  sc.scrollTop = 0;
  lastReply.getBoundingClientRect = () => ({ top: 180, bottom: 280 });
  T.restoreChatPlace(card, { ...saved, turnId: "part-4200", at: 4200 });
  assert.equal(sc.scrollTop, 200, "a history part and a live tail share a paragraph, not a DOM id");
  T.resetEarlier(th, c => src.url + "before=" + c, "longer", src);
  T.applyPatch(th, { base: 0, from: 0, msgs: part(6000), earlier: 6000 });
  th._redraw();
  const loaded = [];
  H.ctx.fetch = async url => {
    const q = new URL(url, "https://test").searchParams;
    const start = +(q.get("at") || q.get("after"));
    loaded.push(start);
    const r = { window: true, continued: start > 0, earlier: start, later: start + 600, messages: start ? part(start) : turn(0) };
    if (start === 4810) Object.assign(r, { earlier: 4800, later: 5400,
      messages: [{ kind: "assistant", turn_id: "turn-0", line: 4810, text: "typing is over" }] });
    return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => JSON.stringify(r) };
  };
  assert.equal(nodes()[0].dataset.turnId, whole.turnId, "a tail can have the same id without the original user line");
  await T.jumpToSessTurn(card, whole.turnId, whole.at, "", whole);
  assert.deepEqual(loaded.splice(0), [0, 600, 1200, 1800], "a whole turn can grow to four parts while away");
  assert.equal(nodes().at(-1).firstElementChild.dataset.anchorKey, whole.anchorKey);
  await T.jumpToSessTurn(card, saved.turnId, saved.at, "", saved);
  assert.deepEqual(loaded.splice(0), [3600, 4200], "the old live tail now spans two parts, seek then advance");
  assert.equal(nodes()[1].firstElementChild.dataset.anchorKey, saved.anchorKey);
  await T.jumpToSessTurn(card, growing.turnId, growing.at, "", growing);
  assert.deepEqual(loaded.splice(0), [4810], "one read goes straight to the paragraph after more than four parts");
  assert.equal(nodes()[0].firstElementChild.dataset.anchorKey, growing.anchorKey);
  assert.ok(nodes()[0].textContent.includes("typing is over"));
  let top = 0;
  Object.defineProperty(sc, "scrollTop", { get: () => top,
    set: n => { top = Math.min(nodes().length === 1 ? 200 : 1000, n); } });
  const draw = th._redraw;
  th._redraw = () => {
    draw();
    nodes()[0].getBoundingClientRect = () => ({ top: 460 - top, bottom: 1000 - top });
  };
  await T.jumpToSessTurn(card, "part-1200", 1200, "", { turnId: "part-1200", at: 1200, relTop: 0 });
  assert.deepEqual(loaded, [1200, 1800]);
  assert.deepEqual(nodes().map(n => n.dataset.turnId), ["part-1200", "part-1800"]);
  assert.equal(top, 400, "the browser's initial scroll clamp is undone once the next part fits");
  assert.ok(th._copyMsgs.every(m => m.turn_id === "turn-0"), "actions keep the real turn id");
  await jump(0);
  assert.deepEqual(loaded.splice(2), [0, 600], "a short page needs more space below the selected user message");
  assert.equal(top, 388, "the message reaches 12px below the header after the browser can scroll");
  assert.deepEqual({ ...card.jumped }, { id: "turn-0", st: top }, "keep the highlight at the corrected position");
  nodes()[0].getBoundingClientRect = () => ({ top: 344 - top, bottom: 884 - top });
  H.flushRAF();
  assert.equal(top, 272, "late layout above the selected message keeps it in place");
  assert.equal(card.jumped.st, top);
  const sub = { call: "tool:worker", turn: "turn-0", at: 0, call_at: 2650 };
  await T.jumpToSessCall({ card, sub });
  assert.deepEqual(loaded, [1200, 1800, 2650], "request the call's page, not the first page of its turn");
  assert.equal(card.jumped.id, sub.turn, "a folded step can land on a part with no user line");
  const cap = H.ctx.document.createElement("div"), call = H.ctx.document.createElement("div");
  cap.className = "tl-capsule is-expanded";
  call.className = "tl-step";
  call.dataset.stepId = sub.call;
  call.getClientRects = () => cap.classList.contains("is-expanded") ? [1] : [];
  call.getBoundingClientRect = () => ({ top: call.getClientRects().length ? 440 - top : 0 });
  cap.appendChild(call);
  nodes()[0].appendChild(cap);
  await T.jumpToSessCall({ card, sub });
  assert.equal(loaded.length, 3, "jumping within the same part needs no read");
  assert.ok(call.classList.contains("is-located"));
  const landed = top;
  cap.classList.remove("is-expanded");
  H.flushRAF(2);
  assert.equal(top, landed, "a step folded by a stream update is no longer a scroll anchor");

  // A reconnect can begin on a different copy of the same status line.
  const repeat = line => ({ kind: "assistant", turn_id: "turn-0", text: "still working", line });
  T.resetEarlier(th, c => src.url + "before=" + c, "repeat", src);
  T.keepThreadEarlier("repeat", [repeat(100), repeat(200), repeat(300)], 100);
  T.applyPatch(th, { base: 0, from: 0, msgs: [repeat(300)], earlier: 300 });
  assert.deepEqual(Array.from(T.threadMsgs(th), m => m.line), [100, 200, 300], "keep both preceding copies");
}

// While a finger or its momentum scrolls the chat, iOS puts back the scrollTop from before a write.
// A page joined then leaves the reader at its start, near enough to read the next, up to the top.
async function touchPagesTest(paged) {
  const H = createHarness(), T = H.T, th = H.getEl("#thread"), sc = H.getEl("#viewer");
  H.getEl("#body").appendChild(sc);
  sc.appendChild(th);
  H.media.add("(pointer: coarse)");
  T.setView("pane", "p1");
  T.setState({ agents: [{ pane_id: "p1", name: "agent", kind: "codex", status: "working", is_agent: true, cwd: "/w" }] });
  const turn = n => ["user", "assistant"].map(kind => ({ kind, turn_id: "turn-" + 10*n, text: kind + n }));
  const ids = () => H.getTurnNodes(th).map(t => Number(t.dataset.turnId.slice(5)) / 10);
  const range = (lo, hi) => Array.from({ length: hi-lo+1 }, (_, i) => lo + i);
  let tall = 1000, pages = 10, down = false, overflow = "";
  let pos = 1500, native = false, opened = 0, stops = 0, play = null, late = 0;
  const end = () => sc.scrollHeight - sc.clientHeight;
  Object.defineProperty(sc, "scrollHeight", { get: () => ids().length * tall + late });
  Object.defineProperty(sc, "scrollTop", { get: () => pos, set: n => { if (!native) pos = Math.max(0, Math.min(n, end())); } });
  Object.defineProperty(sc.style, "overflowY", { get: () => overflow, set: v => { overflow = v; if (v === "hidden") { native = false; stops++; } } });
  // The glide: y is how far it has got.
  th.animate = (frames, { duration }) => (play = { y: 0, frames, duration, cancel() { play = null; } });
  H.ctx.getComputedStyle = () => ({ transform: String(play?.y || 0), lineHeight: "24px", getPropertyValue: () => "" });
  H.ctx.DOMMatrixReadOnly = class { constructor(y) { this.m42 = Number(y); } };
  const reading = () => { const at = pos - (play?.y || 0); return ids()[Math.floor(at / tall)] + (at % tall) / tall; };
  th.offsetParent = th;
  th._redraw = () => {
    T.drawThread(T.threadMsgs(th), th, "empty", { noBirthPace: true });
    pos = Math.max(0, Math.min(pos, end())); // as the browser does once the chat is shorter
    for (const n of H.getTurnNodes(th)) for (const x of [n, ...n.children]) {
      x.getBoundingClientRect = () => {
        const top = sc.getBoundingClientRect().top + H.getTurnNodes(th).indexOf(n) * tall - pos + (play?.y || 0);
        return { top, bottom: top + tall };
      };
    }
  };
  const calls = [];
  let hold;
  H.ctx.fetch = async url => {
    const q = new URL(url, "https://test").searchParams, dir = ["at", "after"].find(k => q.has(k)) || "before", at = q.get(dir) / 10;
    const hi = dir === "at" ? at + 4 : dir === "after" ? Math.min(at + pages, q.get("stop") / 10) : at, lo = dir === "after" ? at : hi - (dir === "at" ? 10 : pages);
    calls.push(dir + (dir === "after" ? lo : hi));
    if (hold) await hold;
    if (down) throw new Error("offline");
    return { ok: true, status: 200, headers: { get: () => "application/json" },
      text: async () => JSON.stringify({ window: !!paged, log: "one", earlier: lo * 10, later: hi * 10, messages: range(lo, hi - 1).flatMap(turn) }) };
  };
  const tick = async () => { for (let i = 0; i < 4; i++) await new Promise(r => setImmediate(r)); };
  const frames = async n => { for (let i = 0; i < n; i++) { H.flushRAF(); await tick(); } };
  const scroll = async by => { pos = Math.max(0, pos + by); H.docEvents.emit("scroll", { target: sc }); await frames(1); };
  const touch = () => {
    const node = H.ctx.document.createElement("div");
    H.docEvents.emit("touchstart", { target: node, touches: [1] });
    sc.emit("touchstart", { type: "touchstart" });
    native = true; // once the finger moves
    return () => node.emit("touchend", { target: node, touches: [] }); // the node alone hears it once a redraw removed it
  };
  const url = "/api/panes/p1/earlier?";
  const open = async () => {
    native = false;
    T.resetEarlier(th, null);
    T.resetEarlier(th, c => url + "before=" + c, "p1-" + opened++, paged && { url, work: "/api/panes/p1/work?", log: "one" });
    th._msgs = null;
    T.applyPatch(th, { base: 0, from: 0, msgs: range(500, 503).flatMap(turn), earlier: 5000 });
    th._redraw();
    await frames(20); // past the scroll guard of opening it
    pos = 1500;
    calls.length = stops = 0;
  };

  // A flick about to run out of chat: the page joins at once, and the scroll goes on as an animation.
  await open();
  let lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  assert.deepEqual(calls, ["before500"], "the page is asked for ahead of the top");
  await frames(20);
  assert.deepEqual(ids(), range(500, 503), "a finger still on the chat holds the page back");
  lift();
  let at = 0;
  for (let i = 0; i < 8 && !play; i++) { at = reading() - 0.06; await scroll(-60); }
  assert.deepEqual([ids()[0], stops, overflow], [490, 1, ""], "the page joins with the scroll stopped for it alone");
  assert.ok(Math.abs(reading() - at) < 1e-9, "on the same line");
  const far = Number(/, ([\d.]+)px/.exec(play.frames.at(-1).transform)[1]);
  assert.ok(far > 1700 && far < 1900 && play.duration > 2000, "3.75px/ms goes some 1870px further, as on iOS");
  play.y = 100;
  const top = pos;
  T.loadEarlier(th, { auto: true });
  await frames(20);
  assert.equal(pos, top, "keeping the line in place does not fight the glide");
  assert.deepEqual([calls.length, ids()[0]], [2, 490], "nothing else joins while it glides");
  play.y = 1200;
  at = reading();
  play.onfinish();
  assert.ok(!play && !th.classList.contains("is-chat-gliding"));
  assert.equal(reading(), at, "it ends where it is seen");
  // WebKit can put a chat resting at its top back there once the page has joined.
  pos = 0;
  sc.emit("scroll", {});
  assert.equal(reading(), at, "no gesture took the reader to the top");
  await frames(12);
  assert.deepEqual([ids()[0], reading()], [480, at], "the next one joins at rest");

  // A touch stops it right there, and presses nothing.
  await open();
  lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  lift();
  for (let i = 0; i < 8 && !play; i++) await scroll(-60);
  play.y = 300;
  at = reading();
  touch()();
  assert.equal(play, null);
  native = false;
  assert.equal(reading(), at);
  const click = () => { const said = []; H.docEvents.emit("click", { target: th, preventDefault() { said.push("default"); }, stopImmediatePropagation() { said.push("rest"); } }); return said; };
  assert.deepEqual(click(), ["default", "rest"], "not a link, nor what else listens for an image");
  H.advance(200);
  assert.deepEqual(click(), []);

  // With little above it ends at the top, for the next page to join.
  await open();
  pages = 1;
  lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  lift();
  for (let i = 0; i < 8 && !play; i++) await scroll(-60);
  assert.equal(Number(/, ([\d.]+)px/.exec(play.frames.at(-1).transform)[1]), pos);
  assert.ok(play.duration < 1000);
  // Following a reply takes over from it, even after the line in place is let go.
  H.advance(1200);
  T.startStreamBottomFollow(th);
  T.stopStreamBottomFollow(th);
  assert.equal(play, null);
  pages = 10;

  // One that will rest before the top is left alone till it does. A busy page can go long without
  // a frame, the answer landing meanwhile, and a touch on an HTML card is its frame's alone.
  for (const landing of [false, true]) {
    await open();
    let land;
    if (landing) hold = new Promise(done => { land = done; });
    native = true;
    for (let i = 0; i < 4; i++) await scroll(-200);
    H.advance(400);
    if (landing) { land(); hold = null; await tick(); }
    await frames(1); // it can come before word of the scroll does
    for (let i = 0; i < 20; i++) await scroll(-10);
    assert.deepEqual(ids(), range(500, 503), "a stall is no rest");
    at = reading();
    native = false;
    await frames(12);
    assert.deepEqual([calls.length, ids()[0], reading(), play], [1, 490, at, null]);
  }

  // The live view can let go of its first turn during the wait.
  await open();
  lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  T.applyPatch(th, { base: 2, from: 8, msgs: turn(504), earlier: 5010 });
  th._redraw();
  lift();
  native = false;
  await frames(24); // two reads, each waited on
  assert.deepEqual(calls, ["before500", "before501"], "the page is read again up to the new start");
  assert.deepEqual(ids(), range(491, 504), "no turn is missing or shown twice");

  // At rest, a phone reads on till some twenty screens are ready above. The chat stays at its end, or at
  // the reply it opened on. That reply comes first. A computer waits to be scrolled.
  for (const [how, got] of [["end", 2], ["landed", 2], ["landing", 0], ["computer", 0]]) {
    await open();
    pos = how === "landed" ? end() - 30 : end();
    th._landedAt = how === "landed" ? pos : -1;
    th._restore = how === "landing" ? { land: true, atBottom: true } : null;
    if (how === "computer") H.media.delete("(pointer: coarse)");
    T.scheduleAutoLoadEarlier(th);
    for (let i = 0; i < 4; i++) { H.advance(1); await frames(12); }
    assert.deepEqual([how, calls.length, ids()[0]], [how, got, 500 - 10 * got]);
    assert.equal(end() - pos, how === "landed" ? 30 : 0);
    assert.equal(th._landedAt, how === "landed" ? pos : -1, "a reply landed on is still that");
    if (how !== "end") continue;
    late = 200; // an image in the last reply
    H.advance(600);
    assert.equal(pos, end(), "still at its end");
    late = 0;
  }
  for (let i = 0; i < 4; i++) await scroll(-650);
  assert.deepEqual([calls.length, ids()[0], stops, play], [1, 490, 0, null], "there a page joins on arrival, mid-scroll, as ever");
  H.media.add("(pointer: coarse)");

  // A chat at its end that gets shorter moves up. That is no flick.
  await open();
  tall = 250;
  late = 200;
  pos = end();
  touch()();
  native = false;
  T.loadEarlier(th, { auto: true });
  await frames(3);
  late = 0;
  await scroll(end() - pos);
  await frames(14);
  assert.deepEqual([ids()[0], play, pos], [490, null, end()]);
  tall = 1000;

  // Reading ahead on its own fails quietly, once. The reader's next scroll asks again.
  await open();
  pos = end();
  down = true;
  for (let i = 0; i < 3; i++) { T.scheduleAutoLoadEarlier(th); H.advance(1); await frames(2); }
  assert.deepEqual([calls.length, th._earlierFailed], [1, "quiet"]);
  down = false;
  for (let i = 0; i < 2; i++) await scroll(-900);
  assert.equal(calls.length, 2);
  await frames(12);
  // A page on its way does not call off the landing on a reply either.
  T.loadEarlier(th, { auto: true });
  th._restore = { land: true, by: Infinity };
  await frames(20);
  assert.ok(th._restore && ids()[0] === 490);
  th._restore = null;
  await frames(12);
  assert.equal(ids()[0], 480);

  if (!paged) {
    // The worker drawer first keeps its loading row up a moment: time for another flick.
    const wd = H.getEl("#wd-thread");
    T.resetEarlier(wd, c => url + "before=" + c, "w1");
    T.applyPatch(wd, { base: 0, from: 0, msgs: turn(500), earlier: 5000 });
    let land;
    hold = new Promise(done => { land = done; });
    const load = T.loadEarlier(wd);
    H.advance(200);
    land();
    await tick();
    lift = touch();
    H.advance(500);
    await frames(20);
    assert.equal(T.threadMsgs(wd).length, 2, "nor does a page join under that one");
    lift();
    T.registerEarlierScroller(th);
    for (let i = 0; i < 12; i++) await scroll(1);
    assert.equal(T.threadMsgs(wd).length, 22, "the chat behind it may scroll on, as with a reply it follows");
    await load;
    return;
  }
  await open();
  lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  lift();
  native = false;
  const jump = T.jumpToSessTurn(T.sessCardOf(th), "turn-3000", 3000);
  await frames(2);
  assert.deepEqual(calls, ["before500", "at304"], "a jump waits for no page on its way");
  await jump;
  assert.ok(ids().includes(300) && !ids().includes(499));
  await open();
  lift = touch();
  for (let i = 0; i < 4; i++) await scroll(-200);
  lift();
  for (let i = 0; i < 8 && !play; i++) await scroll(-60);
  assert.ok(play);
  await T.jumpToSessTurn(T.sessCardOf(th), "turn-3000", 3000);
  assert.equal(play, null, "a jump ends the glide");
  // A later page moves nothing that is read, so it joins under the finger.
  await frames(20);
  pos = end() - 900;
  calls.length = 0;
  lift = touch();
  for (let i = 0; i < 3; i++) await scroll(150);
  at = reading();
  await frames(2);
  assert.equal(calls[0], "after304");
  assert.deepEqual([ids().at(-1), reading()], [313, at]);
  lift();

  // Short turns: twenty screens are many messages, yet they do not add up for good.
  const held = () => (th._reading?.messages || th._older).length;
  await open();
  tall = 200;
  for (let i = 0; i < 36; i++) { pos = 12000; T.loadEarlier(th, { auto: true }); await frames(12); }
  assert.ok(th._reading && held() < 260, held() + " messages kept reading up");
  // About to run out of chat below, with a page for above in hand: what is below comes first.
  pos = end() - 1500;
  calls.length = 0;
  const first = ids()[0], last = ids().at(-1);
  native = true;
  T.loadEarlier(th, { auto: true });
  for (let i = 0; i < 6; i++) await scroll(200);
  assert.deepEqual([calls[1], ids()[0], ids().at(-1)], ["after" + (last + 1), first, last + 10]);
  // What a page below follows can be cut while it is on its way.
  let land;
  hold = new Promise(done => { land = done; });
  const load = T.loadEarlier(th, { later: true }), { messages } = th._reading;
  th._reading.later = Number(messages.at(-4).turn_id.slice(5));
  messages.length -= 4;
  hold = null;
  land();
  await load;
  assert.deepEqual(ids(), range(first, ids().at(-1)), "no turn is missing");
  // Reading down, the top goes once the chat rests, never mid-scroll.
  for (let i = 0; i < 16; i++) { pos = end(); T.loadEarlier(th, { later: true }); await scroll(0); }
  assert.ok(held() > 400 && ids()[0] === first);
  at = reading();
  native = false;
  await frames(12);
  assert.ok(held() < 420 && ids()[0] > first && pos > 20 * sc.clientHeight, held() + " messages kept reading down");
  assert.ok(Math.abs(reading() - at) < 1e-9);

  // So with the live view sliding as the agent works.
  await open();
  for (let i = 0; i < 20; i++) { pos = end(); T.loadEarlier(th, { auto: true }); await frames(12); }
  pos = end() - 300; // nearer the end than what goes above is tall
  native = true;
  await scroll(-10);
  const before = ids()[0];
  T.applyPatch(th, { base: 2, from: 8, msgs: turn(504), earlier: 5010 });
  th._redraw();
  for (let i = 0; i < 12; i++) await scroll(-10);
  assert.equal(ids()[0], before, "nothing is cut above mid-scroll");
  at = reading();
  native = false;
  for (let i = 0; i < 20 && ids()[0] === before; i++) await frames(1);
  assert.ok(ids()[0] > before && pos > 20 * sc.clientHeight);
  assert.ok(Math.abs(reading() - at) < 1e-9, "the line read stays, without a frame elsewhere");
  // At its end, following a reply as it grows, it goes on doing so.
  for (let i = 0; i < 10; i++) { pos = end(); T.loadEarlier(th, { auto: true }); await frames(12); }
  late = 60;
  T.startStreamBottomFollow(th);
  await frames(40);
  assert.ok(th._streamHasWrittenST && end() - pos < 2);
  const full = ids().length;
  T.applyPatch(th, { base: 4, from: 10, msgs: turn(505), earlier: 5020 });
  th._redraw();
  pos = end();
  await frames(14);
  assert.ok(ids().length < full);
  late = 120;
  T.startStreamBottomFollow(th);
  await frames(40);
  assert.ok(end() - pos < 2, "still following");
}

// Going home closes the feed but keeps the pane. Returning directly to
// it does not run resetChat, even if the log was replaced while away.
async function reopenPagesTest() {
  const H = createHarness(), T = H.T, th = H.getEl("#thread");
  T.setView("pane", "p1");
  const pane = { pane_id: "p1", kind: "codex", status: "idle", binding: "a", is_agent: true, actions: { read: true } };
  T.setState({ agents: [pane] });
  th.offsetParent = th;
  let log = "one";
  const asked = [];
  H.ctx.fetch = async url => {
    const u = new URL(url, "https://test"), token = u.searchParams.get("log");
    if (u.pathname.endsWith("/overview") || u.pathname.endsWith("/earlier")) asked.push([u.pathname.split("/").at(-1), token]);
    const bad = token && token !== log;
    const page = u.pathname.endsWith("/overview") ? { v: log, log, turns: [] } :
      { window: true, log, earlier: 0, later: 20, messages: [{ kind: "user", turn_id: "turn-0", text: log }] };
    return { ok: !bad, status: bad ? 409 : 200, headers: { get: () => "application/json" },
      text: async () => JSON.stringify(bad ? { error: "log replaced", code: "log_changed" } : page) };
  };
  const connected = async () => {
    H.openedES.at(-1).emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "turn-20", text: "tail" }], earlier: 20 });
    H.flushRAF(3);
    await new Promise(r => setImmediate(r));
  };
  const open = () => { T.openChat("p1"); return connected(); };
  const said = () => H.getEl("#toasts").children.at(-1)?.dataset.msg;
  await open();
  await T.loadEarlier(th);
  assert.equal(th._pages.log, "one");
  T.closeStream();
  log = "two";
  const before = H.openedES.length;
  await open();
  const streams = H.openedES.length;
  assert.equal(streams, before + 2, "the previous token was rejected: read anew on a new connection, for a pane come back to as well");
  assert.ok(!th._pages.expired && !th._earlierTerminal);
  assert.equal(said(), "会话记录有变化，已重新读取");
  asked.length = 0;
  await connected();
  await T.loadEarlier(th);
  assert.ok(th._pages.log === log && T.threadMsgs(th).length === 2, "paging goes on by itself");
  assert.ok(asked.length && asked.every(([, token]) => token !== "one"));
  // Refused again right away: no loop, it waits to be opened again, and a click on a message says why.
  log = "other";
  T.applyPatch(th, { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "turn-20", text: "tail" }], earlier: 20 });
  th._older = null; th._olderEarlier = 20;
  await T.loadEarlier(th);
  assert.ok(th._pages.expired && th._earlierTerminal && H.openedES.length === streams);
  H.getEl("#toasts").children.length = 0;
  await T.jumpToSessTurn(T.sessCardOf(th), "turn-0", 0);
  assert.equal(said(), "log replaced");
  log = "two";
  T.closeStream();
  asked.length = 0;
  await open();
  assert.ok(!th._pages.expired && !th._earlierTerminal, "reopening the same pane recovers");
  await T.loadEarlier(th);
  assert.equal(th._pages.log, log);
  assert.ok(asked.every(([, token]) => token !== "one"), "no request uses the rejected overview token");
  T.closeStream();
  log = "three";
  pane.binding = "b";
  asked.length = 0;
  await open();
  assert.ok(!th._older && !th._earlierTerminal && asked.every(([, token]) => token !== "two"), "a new run starts without carrying over the old log");
  await T.loadEarlier(th);
  assert.equal(th._pages.log, log);
  H.advance(30000);
  H.openedES.at(-1).emit("gone", {});
  log = "four";
  await T.loadEarlier(th);
  assert.equal(said(), "log replaced", "its stream over, only opening it again reads it anew");
  T.closeStream();
}

// The same for a session outside herdr and a finished one: a replaced log is read anew by itself.
async function rereadOutsideTest() {
  const H = createHarness(), T = H.T, x = H.getEl("#x-thread");
  const settle = async () => { for (let i = 0; i < 6; i++) { H.flushRAF(1); await new Promise(r => setImmediate(r)); } };
  T.setView("ext");
  T.setHist([{ id: "done", session: "log", kind: "claude", cwd: "/tmp" }]);
  T.listExternal([{ id: "x1", sid: "s1", kind: "codex", cwd: "/tmp", live: true }]);
  x.offsetParent = x;
  const card = T.sessCardOf(x);
  let log, seeks = 0;
  H.ctx.fetch = async url => {
    const q = new URL(url, "https://test").searchParams, token = q.get("log"), bad = token && token !== log;
    if (q.has("at")) seeks++;
    const at = q.has("before") || q.has("at") ? 0 : 20;
    const body = JSON.stringify(bad ? { error: "log replaced", code: "log_changed" } : String(url).includes("/overview") ? { v: log, log, turns: [] } :
      { window: true, grouped: true, log, earlier: at, later: 20, messages: [{ kind: "user", turn_id: "turn-" + at, text: log + at }] });
    return { ok: !bad, status: bad ? 409 : 200, headers: { get: () => "application/json" }, json: async () => JSON.parse(body), text: async () => body };
  };
  for (const id of ["h:done", "x1"]) {
    const patch = () => id === "x1" && H.openedES.at(-1).emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", turn_id: "turn-20", text: log + 20 }], earlier: 20 });
    log = "one";
    T.setExtCur(id);
    T.chatPlaces.set("x:" + id, { turnId: "turn-0", at: 0, relTop: 0, scrollTop: 0, atBottom: false }); // left there before its sid was listed
    void T.openExt(id);
    patch();
    await settle();
    log = "two";
    seeks = 0;
    card.restoring = card.jumpSeq;
    await T.loadEarlier(x);
    patch();
    await settle();
    assert.deepEqual([seeks, card.restoring], [0, null], "a place in the rejected log is not gone back to");
    await T.loadEarlier(x);
    assert.deepEqual([x._pages.log, !!x._earlierTerminal, T.threadMsgs(x).map(m => m.text).join()], ["two", false, "two0,two20"], id);
  }
  T.closeExt();
}

// A page that failed once is asked for again: by the next scroll, the next
// click on a message, or the notice's own button. Whatever the failure.
async function pageRetryTest(windowed) {
  const H = createHarness(), T = H.T, th = H.getEl("#thread"), toasts = H.getEl("#toasts");
  T.setView("pane", "p1");
  T.setState({ agents: [{ pane_id: "p1", kind: "claude", status: "idle", is_agent: true }] });
  th.offsetParent = th;
  const turn = n => [{ kind: "user", turn_id: "turn-" + 10*n, text: "user" + n }];
  const src = { url: "/api/panes/p1/earlier?", work: "/api/panes/p1/work?", log: windowed ? "log" : "" };
  const card = T.sessCardOf(th);
  let calls = 0, failures = 0, opened = 0;
  H.ctx.fetch = async () => {
    calls++;
    const bad = failures-- > 0;
    const page = { window: windowed, log: src.log, earlier: 0, later: 20, messages: [0, 1].flatMap(turn) };
    return { ok: !bad, status: bad ? 404 : 200, headers: { get: () => "application/json" },
      text: async () => JSON.stringify(bad ? { error: "no agent", code: "pane_agent_gone" } : page) };
  };
  const open = () => {
    T.resetEarlier(th, null);
    T.resetEarlier(th, c => src.url + "before=" + c, "open" + opened++, src); // nothing kept from the last one
    card.ov = { turns: [] };
    th._redraw = () => T.drawThread(T.threadMsgs(th), th, "empty", { noBirthPace: true });
    T.applyPatch(th, { base: 0, from: 0, msgs: turn(2), earlier: 20 });
    th._redraw();
    toasts.children.length = calls = 0;
    failures = 1;
  };
  const loaded = why => assert.deepEqual([calls, T.threadMsgs(th).map(m => m.turn_id).join(), th._earlierFailed], [2, "turn-0,turn-10,turn-20", false], why);
  const jump = () => T.jumpToSessTurn(card, "turn-0", 0);
  const retry = async () => {
    const act = toasts.children.at(-1).querySelector(".toast-act");
    assert.equal(act.textContent, "重试");
    act.emit("click", {});
    for (let i = 0; i < 4; i++) await new Promise(r => setImmediate(r));
  };

  open();
  await T.loadEarlier(th);
  assert.equal(toasts.children.at(-1).dataset.msg, "消息没加载出来：no agent");
  assert.ok(!th._earlierTerminal && T.earlierCursor(th) === 20);
  th._loadMore();
  await th._earlierLoad;
  loaded("the next scroll to the top");
  open();
  await jump();
  await jump();
  loaded("the next click on the message");
  assert.equal(card.jumped.id, "turn-0");
  open();
  card.jumped = null;
  await jump();
  await retry();
  loaded("the notice's button");
  assert.equal(card.jumped.id, "turn-0", "goes on to the message");
  open();
  await T.loadEarlier(th);
  await retry();
  loaded("the button after a scroll");
  // The button of a chat left since does nothing.
  open();
  await jump();
  const left = toasts.children.at(-1).querySelector(".toast-act");
  T.resetEarlier(th, null);
  left.emit("click", {});
  assert.equal(calls, 1);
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

// ─── 6. A turn's process: prose where it was said, one row for each run of steps between, in every chat alike ───
async function turnRunsTest() {
  const H = createHarness();
  H.T.setView("pane", "p1");
  const setStatus = (status, kind = "codex") => H.T.setState({ agents: [{ pane_id: "p1", name: kind + "-1", kind, status, is_agent: true, cwd: "/tmp/p1" }] });
  setStatus("working");
  const th = H.getEl("#thread"), wd = H.getEl("#wd-thread");
  const clickFns = [];
  const addListener = th.addEventListener;
  th.addEventListener = (type, fn, opt) => { if (type === "click") clickFns.push(fn); return addListener.call(th, type, fn, opt); };
  const draw = (msgs, el = th) => { H.T.drawThread(msgs, el, "empty", { noBirthPace: true }); H.flushRAF(2); };
  const turn = (el = th) => { const ts = H.getTurnNodes(el); return ts[ts.length - 1]; };
  const keys = (el = th) => turn(el).children.map((c) => c.dataset.segKey).filter((k) => !k.startsWith("acts:"));
  const caps = (el = th) => turn(el).querySelectorAll(".tl-capsule");
  const sums = (el = th) => caps(el).map((c) => (c.classList.contains("is-solo") ? "1:" + c.querySelector(".tl-target").textContent : c.querySelector(".tl-cap-summary").textContent));
  const openCaps = () => caps().filter((c) => c.classList.contains("is-expanded") && !c.classList.contains("is-solo")).map((c) => c.dataset.segKey);
  const toggle = (key) => { const btn = caps().find((c) => c.dataset.segKey === key).querySelector(".tl-cap-head"); for (const fn of clickFns) fn({ target: btn, detail: 1, preventDefault() {}, stopPropagation() {} }); };

  const u = { kind: "user", turn_id: "w-1", text: "查一下缓存", started_at: 10000 };
  const say = (text, phase = "interim") => ({ kind: "assistant", turn_id: "w-1", phase, text, started_at: 12000 });
  const cmd = (id, more) => ({ kind: "tool", turn_id: "w-1", step_id: "tool:" + id, name: "shell", category: "command", input: "run " + id, output: "ok", status: "done", started_at: 13000, duration_ms: 1000, ...more });
  const think = (id) => ({ kind: "thought", turn_id: "w-1", step_id: "th:" + id, summary: "THOUGHT_" + id, text: "THOUGHT_" + id, status: "done", started_at: 12500 });
  // As the hub tags them (chat_turns.go): a run's steps carry its block (its first step's id), the first what it did.
  const run = (...items) => items.map((m, i) => ({ ...m, block: items[0].step_id, ...(i ? {} : { work: { items: items.length, command: items.filter((x) => x.kind === "tool").length, thoughts: items.filter((x) => x.kind === "thought").length, from: 0 } }) }));
  const going = { status: "running", output: "" };
  const n1 = say("NOTE_ONE 先看缓存实现。"), n2 = say("NOTE_TWO 再跑测试。"), fin = say("FINAL_ANSWER 全部通过。", "final");
  const runA = run(think("a"), cmd("a1"), cmd("a2")), runB = run(cmd("b1", { label: "Run the tests" }));

  // At work, over, a worker's or a history's: the same rows in the same places, the thoughts out of view.
  const process = ["u", "rep:0", "cap:w-1", "rep:1", "cap:w-1:seg1"];
  draw([u, n1, ...runA, n2, ...run(cmd("b1", going))]);
  assert.deepEqual(keys(), process);
  assert.equal(caps()[1].querySelector(".shimmer-phrase").textContent, "运行");
  const done = [u, n1, ...runA, n2, ...runB, fin];
  for (const [status, el] of [["working", th], ["idle", th], ["idle", wd]]) {
    setStatus(status);
    draw(done.map((m) => ({ ...m })), el);
    assert.deepEqual([keys(el), sums(el)], [[...process, "rep:2"], ["运行 2 条命令", "1:Run the tests"]], status + " " + el.id);
    assert.ok(!turn(el).textContent.includes("THOUGHT_"));
  }
  assert.equal(caps()[1].querySelector(".tl-target").getAttribute("title"), "run b1", "the command itself in its tooltip");

  // Between its steps the live row claims no thinking, its thought in the log or not: the run line says when it does. A
  // run of nothing but thoughts has no row, but in a worker's, which has no such line, while it goes on.
  setStatus("working");
  for (const steps of [run(cmd("a1")), run(cmd("a1"), think("b"))]) {
    draw([u, n1, ...steps]);
    assert.equal(caps()[0].querySelector(".tl-cap-main").textContent, "正在推进· 运行 1 条命令");
  }
  draw([u, n1, ...run(think("a"))]);
  assert.deepEqual(keys(), ["u", "rep:0"]);
  wd._live = () => ({ isWorking: true, isLiveWorking: true });
  draw([u, n1, ...run(think("a"))], wd);
  assert.equal(caps(wd)[0].querySelector(".tl-cap-main").textContent, "正在思考");
  delete wd._live;
  draw([u, n1, ...run(think("a")), fin]);
  assert.deepEqual(keys(), ["u", "rep:0", "rep:1"]);
  // Asked for, they are steps like any other.
  H.T.store.set("thinking", true);
  draw([u, n1, ...run(think("a")), n2, ...run(think("b"), cmd("b1")), fin]);
  assert.ok(sums()[0] === "1:THOUGHT_a" && sums()[1] === "运行 1 条命令", sums().join());
  H.T.store.set("thinking", false);

  // What cuts a run stays in view between its parts: an error, a compaction, a question.
  setStatus("idle");
  const err = { kind: "assistant", turn_id: "w-1", text: "API Error: Server error mid-response", err_kind: "stream", started_at: 15000 };
  const cmp = { kind: "compaction", turn_id: "w-1", text: "summary", idle: true, pre_tokens: 265078, started_at: 18000 };
  const ask = { kind: "ask", turn_id: "w-1", name: "AskUserQuestion", text: "继续吗？", options: ["是"], output: "是", started_at: 15000 };
  draw([u, ...runA, err, ...runB, cmp, ...run(cmd("c1")), ask, ...run(cmd("d1")), fin]);
  assert.deepEqual(keys().map((k) => k.replace(/^cmp:.*/, "cmp")), ["u", "cap:w-1", "err:0", "cap:w-1:seg1", "cmp", "cap:w-1:seg2", "ask:0", "cap:w-1:seg3", "rep:0"]);
  assert.equal(turn().querySelector(".compact-sep-label").textContent, "离开期间压缩了上下文 · 原 265k tokens");
  // So does a reply a safety classifier stopped: tried again, then handed to another model, in the same row.
  const refused = (name) => ({ kind: "refusal", turn_id: "w-1", name, started_at: 16000 });
  for (const [name, label] of [["", "被安全分类器拦截，已重试"], ["claude/claude-opus-5-5", "被安全分类器拦截，改由 claude/claude-opus-5-5 继续"]]) {
    draw([u, ...runA, refused(name), ...runB, fin]);
    assert.deepEqual(keys(), ["u", "cap:w-1", "rfs:0", "cap:w-1:seg1", "rep:0"]);
    assert.equal(turn().querySelector(".tl-sys-text").textContent, label);
  }

  // A row I opened stays so as its run grows, ends, goes out of view and comes back; the next one is not it.
  setStatus("working");
  th._tlState = null;
  draw([u, n1, ...run(cmd("a1"), cmd("a2", going))]);
  toggle("cap:w-1");
  draw([u, n1, ...run(cmd("a1"), cmd("a2"), cmd("a3", going))]);
  assert.deepEqual(openCaps(), ["cap:w-1"]);
  const grown = [n1, ...run(cmd("a1"), cmd("a2"), cmd("a3")), n2, ...run(cmd("b1"), cmd("b2"))];
  draw([u, ...grown, fin]);
  assert.deepEqual([keys(), openCaps()], [[...process, "rep:2"], ["cap:w-1"]]);
  draw([...grown.slice(5), fin]);
  assert.deepEqual(openCaps(), []);
  draw([u, ...grown, fin]);
  assert.deepEqual(openCaps(), ["cap:w-1"]);

  // Woken after its reply, it works on under it; left running, its last run says so.
  draw([u, ...runA, fin, n2, ...run(cmd("b1", going))]);
  assert.deepEqual(keys(), ["u", "cap:w-1", "rep:0", "rep:1", "cap:w-1:seg1"]);
  setStatus("idle");
  H.T.resetChat();
  H.T.openChat("p1");
  const es = H.openedES[H.openedES.length - 1];
  es.emit("patch", { base: 0, from: 0, msgs: [u, ...runA, fin, n2, ...runB, { ...fin, text: "SECOND_REPLY" }] });
  es.emit("live", { status: "waiting" });
  H.flushRAF(2);
  const liveCaps = () => caps().filter((c) => c.classList.contains("is-live")).map((c) => c.dataset.segKey);
  assert.deepEqual([keys(), liveCaps()], [["u", "cap:w-1", "rep:0", "rep:1", "cap:w-1:seg1", "rep:2"], ["cap:w-1:seg1"]]);
  es.emit("live", { status: "idle" });
  H.flushRAF(2);
  assert.deepEqual(liveCaps(), []);

  // A paragraph typed out keeps its place, never sliding in again, as its log's own takes over (another time on it)
  // and the next step makes a note of it.
  setStatus("working");
  H.T.resetChat();
  H.T.openChat("p1");
  const live = H.openedES[H.openedES.length - 1], long = "先把失败的日志看完，再改工作流，" + "然后跑一遍完整测试。".repeat(6);
  live.emit("live", { status: "working" });
  live.emit("patch", { base: 0, from: 0, msgs: [u, { kind: "assistant", turn_id: "w-1", text: long.slice(0, 20), status: "running", started_at: 13000 }] });
  H.flushRAF(2);
  const node = turn().querySelector(".msg.assistant");
  const own = { kind: "assistant", turn_id: "w-1", phase: "interim", text: long, started_at: 13900 };
  live.emit("patch", { base: 0, from: 1, msgs: [{ ...own, phase: "" }] });
  H.flushRAF(2);
  live.emit("patch", { base: 0, from: 1, msgs: [own, ...run(cmd("b1", going))] });
  H.flushRAF(400);
  assert.deepEqual(keys(), ["u", "rep:0", "cap:w-1"]);
  assert.ok(node && turn().querySelector(".msg.assistant") === node && node.textContent === long, "the same paragraph, whole");
  // The front of a long turn goes out of view: a reply shown is not typed anew for its new number.
  const reply = { kind: "assistant", turn_id: "w-1", text: "REPLY_" + long, status: "running", started_at: 14000 };
  live.emit("patch", { base: 0, from: 2, msgs: [...run(cmd("b1")), reply] });
  H.flushRAF(400);
  assert.deepEqual(keys(), ["u", "rep:0", "cap:w-1", "rep:1"]);
  live.emit("patch", { base: 2, from: 3, msgs: [{ ...reply, status: "", started_at: 14500 }] });
  H.flushRAF(1);
  assert.deepEqual(keys(), ["cap:w-1", "rep:0"]);
  assert.equal(turn().querySelector(".msg.assistant").textContent, "REPLY_" + long);

  // A turn over a page long comes back in pieces, each its run's own block and work (chat_turns.go): pieces right next
  // to each other are one run; a collapsed one (read when it opens) keeps its own.
  const rd = (id) => ({ ...cmd(id), name: "Read", category: "read", summary: "/src/" + id });
  const pieces = [...run(rd("a.go"), rd("b.go")), ...run(rd("c.go"))].map((m) => (m.work ? { ...m, work: { items: m.work.items, read: m.work.items, from: 0 } } : m));
  draw([u, ...pieces, fin], wd);
  assert.deepEqual(sums(wd), ["读 3 个文件"]);
  draw([u, { kind: "work", turn_id: "w-1", step_id: "r:1", block: "r:1", work: { items: 2, read: 2, from: 0, to: 0 } }, ...pieces.slice(2), fin], wd);
  assert.deepEqual(sums(wd), ["读 2 个文件", "1:/src/c.go"]);
  assert.equal(caps(wd)[0].querySelector(".tl-rail-inner").getAttribute("data-lazy-work"), "r:1");
  draw([u, { kind: "work", turn_id: "w-1", step_id: "t:1", block: "t:1", work: { items: 2, thoughts: 2, from: 0, to: 0 } }, fin], wd);
  assert.deepEqual(keys(wd), ["u", "rep:0"], "thoughts alone, not read either: no row");
}

// ─── 6a. The live row says and times one thing: the step running now, or that the agent thinks, since my message ───
async function liveRowClockTest() {
  const H = createHarness();
  const th = H.getEl("#wd-thread");
  const setStatus = (status) => { th._live = () => ({ isWorking: status === "working", isLiveWorking: status === "working", isWaiting: status === "waiting" }); };
  setStatus("working");
  const cap = () => th.querySelectorAll(".tl-capsule.is-live").at(-1);
  const row = () => { const d = cap().querySelector(".tl-cap-dur"); return [cap().querySelector(".tl-cap-main").textContent, d ? d.dataset.startedAt : "", H.intervals.has(th._tlTicker)]; };
  const draw = (msgs) => { H.T.drawThread(msgs, th, "empty", { noBirthPace: true }); H.flushRAF(2); };
  const u = { kind: "user", turn_id: "c-1", text: "go", started_at: 1000 };
  const step = (id, at, more) => ({ kind: "tool", turn_id: "c-1", step_id: id, name: "shell", category: "command", input: "run " + id, output: "ok", status: "done", started_at: at, duration_ms: 100, ...more });
  const going = { status: "running", output: "" };
  const thought = { kind: "thought", turn_id: "c-1", step_id: "th", summary: "PLAN", text: "PLAN", status: "done", started_at: 1500 };

  for (const showThinking of [false, true]) {
    H.T.store.set("thinking", showThinking);
    draw([u, thought, step("a", 2000), step("b", 9000, going)]);
    assert.deepEqual(row(), ["运行run b", "9000", true], "the running command, from its own start");
    // Done, and nothing runs yet: the finished command is no headline, and the clock goes on between two draws.
    draw([u, thought, step("a", 2000), step("b", 9000)]);
    assert.deepEqual(row(), ["正在思考· 运行 2 条命令", "1000", true]);
    const before = cap().querySelector(".tl-cap-dur").textContent;
    H.flushRAF(125);
    H.intervals.get(th._tlTicker).fn();
    assert.notEqual(cap().querySelector(".tl-cap-dur").textContent, before);
  }
  H.T.store.set("thinking", false);
  const { started_at, ...undated } = u;
  draw([undated, step("a", 2000), step("b", 9000)]);
  assert.equal(row()[1], "2000", "a message without a time: from the first step");

  // Woken again after its reply: that run's own time, not the whole evening since my message.
  const woken = [u, step("a", 2000), { kind: "assistant", turn_id: "c-1", phase: "final", text: "先这样。", started_at: 3000 }, step("b", 9000)];
  draw(woken);
  assert.deepEqual(row(), ["正在思考· 运行 1 条命令", "9000", true]);
  setStatus("waiting");
  draw(woken.slice(0, 2));
  assert.deepEqual(row(), ["等待后台任务· 运行 1 条命令", "", false], "waiting for a task in the background counts nothing");
  setStatus("idle");
  draw(woken.slice(0, 3));
  assert.equal(cap(), undefined);
  assert.equal(th._tlTicker, 0);
}

// ─── 6a'. The run line under a pane's chat: up as I send, one clock through the turn, gone with it ───
async function runLineTest() {
  const H = createHarness();
  const pane = (id, status, kind) => ({ pane_id: id, name: kind + "-" + id, kind, status, is_agent: true, cwd: "/tmp/" + id, actions: { echo: kind !== "agy" } });
  let kind = "claude";
  const setStatus = (status) => H.T.setState({ agents: [pane("p1", status, kind), pane("p2", "idle", "claude")] });
  setStatus("idle");
  H.T.setView("pane", "p1");
  const box = H.getEl("#d-run"), th = H.getEl("#thread"), live = H.getEl("#live");
  box.hidden = true;
  const line = () => (box.hidden ? null : H.getEl("#d-run-text").textContent);
  H.T.openChat("p1");
  let es = H.openedES.at(-1);
  const patch = (...msgs) => { es.emit("patch", { base: 0, from: 0, msgs }); H.flushRAF(2); };
  const says = (status, tail, meta, thinking) => { setStatus(status); es.emit("live", { status, tail, meta, thinking }); H.flushRAF(1); };
  const at = H.nowMs(), old = [{ kind: "user", turn_id: "turn-0", text: "早", started_at: 1000 }, { kind: "assistant", turn_id: "turn-0", phase: "final", text: "早。", started_at: 2000 }];
  const msg = (turn, text, started_at) => ({ kind: "user", turn_id: "turn-" + turn, text, started_at });
  const step = (n, more) => ({ kind: "tool", turn_id: "turn-90", step_id: "s" + n, name: "Bash", category: "command", input: "go test", output: "ok", status: "done", started_at: at + 2000, duration_ms: 100, ...more });
  const said = (text, phase) => ({ kind: "assistant", turn_id: "turn-90", phase, text, started_at: at + 3000 });
  es.emit("live", { status: "idle" });
  patch(...old);
  assert.equal(line(), null, "at rest");

  // Sent: up at once, its dots alone till the agent takes it; the transcript having it, before the pane says so, leaves no gap.
  H.T.echoPaneSend("p1", "提个 MR 吧", async () => {});
  assert.equal(line(), "");
  H.advance(2500);
  assert.equal(line(), "", "no time before the agent has it");
  const mine = msg(90, "提个 MR 吧", at + 2400);
  patch(...old, mine);
  assert.ok(H.getEl("#pane-echo").hidden);
  assert.equal(line(), "");
  says("working", "Gesticulating…", "0s", true);
  assert.equal(line(), "", "young, whatever it is at");
  H.advance(2000);
  // Its random word is not shown; that it thinks, while it says so.
  says("working", "Gesticulating…", "2s · ↓ 93 tokens", true);
  assert.equal(line(), "2s · 93 tokens · 正在思考");
  says("working", "Gesticulating…", "2s · ↓ 93 tokens · thought for 2s", false);
  assert.equal(line(), "2s · 93 tokens", "waiting for the model is no thinking");
  assert.ok(live.hidden, "only here, not over the composer too");
  H.advance(1000);
  assert.match(line(), /^3s · /);

  // One clock: a step under way has no time of its own beside the turn's, and shows what it took once done.
  patch(...old, mine, step(1, { status: "running", output: "", duration_ms: 0 }));
  assert.equal(line(), "3s · 93 tokens");
  assert.ok(th.querySelector(".tl-step.is-running"));
  const durs = () => [".tl-cap-dur", ".tl-dur"].flatMap((sel) => th.querySelectorAll(sel).map((d) => d.textContent));
  assert.deepEqual(durs(), []);
  patch(...old, mine, step(1), step(2, { status: "running", output: "", duration_ms: 0 }));
  assert.deepEqual(durs(), ["0.1s"]);
  patch(...old, mine, step(1));
  assert.equal(line(), "3s · 93 tokens");
  // Nor has a sub-agent behind it, launched before what it said and does now.
  const sub = step(7, { name: "Agent", category: "subagent", input: "Look around", status: "running", output: "", duration_ms: 0 });
  for (const after of [[said("先看看")], [said("先看看", "interim"), step(2, { status: "running", output: "", duration_ms: 0 })]]) {
    patch(...old, mine, sub, ...after);
    assert.deepEqual(durs(), []);
  }
  patch(...old, mine, step(1), said("先看看", "interim"));
  assert.equal(line(), "3s · 93 tokens");
  patch(...old, mine, { kind: "thought", turn_id: "turn-90", step_id: "th", text: "PLAN", status: "running", started_at: at + 3000 });
  assert.equal(line(), "3s · 93 tokens · 正在思考", "a thought coming in is its word too");
  patch(...old, mine, step(1), said("改好了"));
  assert.equal(line(), "3s · 93 tokens");
  says("working", "Compacting conversation…", "2s");
  assert.equal(line(), "3s · 正在压缩上下文");
  // What it launched runs on after its reply: no run line, so that has its own time again.
  patch(...old, mine, sub, said("好了", "final"));
  says("waiting");
  H.flushRAF(2);
  assert.deepEqual([line(), durs().length > 0], [null, true]);
  says("working", "Gesticulating…", "3s");

  // The model has not begun to answer: said once that is long, by the status line as last read, and only then.
  const quiet = "模型还没有响应", wait = (meta, thinking, tail = "Gesticulating…") => { H.advance(16000); says("working", tail, meta, thinking); return line().includes(quiet); };
  const waits = (...metas) => metas.map((m) => wait(m));
  patch(...old, mine);
  assert.deepEqual(waits("20s", "28s"), [false, true], "no tokens at all yet");
  assert.equal(line(), "28s · " + quiet);
  assert.equal(wait("44s", true), false, "it thinks");
  assert.deepEqual(waits("52s", "1m 0s", "1m 8s"), [false, false, true], "counted anew");
  assert.deepEqual(waits("1m 16s · ↓ 1.1k tokens", "1m 24s · ↓ 1.4k tokens", "1m 32s · ↓ 1.9k tokens"), [false, false, false], "its tokens move: it writes");
  patch(...old, mine, step(1, { status: "running", output: "", duration_ms: 0 }), step(2));
  assert.deepEqual(waits("1m 40s · ↓ 1.9k tokens", "1m 48s · ↓ 1.9k tokens", "1m 56s · ↓ 1.9k tokens"), [false, false, false], "a command still runs");
  patch(...old, mine, { ...sub, subagent: { id: "a1", background: true } }, step(2));
  assert.deepEqual(waits("2m 4s · ↓ 1.9k tokens", "2m 12s · ↓ 1.9k tokens"), [false, true], "a sub-agent behind it is no step in hand");
  says("blocked");
  H.advance(60000);
  assert.equal(wait("2m 21s · ↓ 1.9k tokens"), false, "nor is a wait for me the model's");
  wait("2m 29s", false, "Compacting conversation…");
  assert.equal(wait("2m 37s · ↓ 1.9k tokens"), false);
  H.advance(60000);
  assert.ok(!line().includes(quiet), "our stream stalls, not the model");
  wait("", false, "Waiting for 2 background agents to finish");
  assert.equal(wait("", false, "Waiting for 2 background agents to finish"), false, "it waits for its agents");
  assert.deepEqual([wait(""), wait("")], [false, false], "counted anew, before its clock shows");
  assert.equal(wait("16s"), true);
  wait("running UserPromptSubmit hooks… 1/3 · 32s");
  assert.equal(wait("running UserPromptSubmit hooks… 1/3 · 48s"), false, "hooks run");
  patch(...old, mine, step(1), said("先看看", "interim"));
  assert.deepEqual(waits("3m 45s", "3m 53s", "4m 1s"), [false, false, false], "its answer has begun");
  patch(...old, mine, step(1), said("好了", "final"));
  assert.deepEqual(waits("2s", "18s"), [false, true], "woken after its reply, with no message of mine");
  const mineRuns = "! sleep 70\n⎿ Running…";
  assert.deepEqual([wait("", false, mineRuns), wait("", false, mineRuns), wait("", false, mineRuns)], [false, false, false], "a command I run in its terminal");

  // A plan under way hides nothing, and has no total of its own.
  const plan = { kind: "tool", turn_id: "turn-90", name: "TodoWrite", category: "plan", status: "done", started_at: at, plan_steps: [{ content: "Read", status: "in_progress", started_at: at }] };
  patch(...old, mine, plan);
  assert.ok(!H.getEl("#d-plan").hidden && line());
  assert.equal(H.getEl("#d-plan-bar").querySelector("time"), null);

  // Another turn right after this one, its own clock back at the start; hours read as hours.
  says("working", "Musing…", "1h 2m 3s");
  assert.match(line(), /^1h 2m 3s/);
  says("working", "Musing…", "12s");
  assert.match(line(), /^12s/);

  // An approval card takes its place, and an ending clears it for good.
  says("blocked");
  assert.equal(line(), null);
  says("working", "Musing…", "20s");
  assert.match(line(), /^20s/);
  patch(...old, mine, said("好了", "final"));
  says("idle");
  assert.equal(line(), null);
  H.advance(5000);
  assert.equal(line(), null);

  // A send that failed takes the line with it.
  await H.T.echoPaneSend("p1", "再来", async () => { throw new Error("refused"); }).catch(() => {});
  assert.equal(line(), null);
  patch(...old, mine, said("好了", "final"), msg(95, "在终端里敲的", H.nowMs()));
  assert.equal(line(), null, "nor does it wait on for a message that is not its own");

  // No clock from the agent: my message's time once its stream speaks, unmoved by one sent into the turn.
  kind = "agy";
  setStatus("working");
  H.T.closeStream(); H.T.resetChat(); H.T.openChat("p1");
  es = H.openedES.at(-1);
  const t0 = H.nowMs() - 65000, first = msg(200, "改一下", t0);
  patch(...old, first);
  assert.equal(line(), "", "no time to go by yet");
  says("working", "Reading files");
  assert.match(line(), /^1m 5s · Reading files$/);
  patch(...old, first, msg(300, "顺便改文档", H.nowMs()));
  assert.match(line(), /^1m 5s · /);
  // Opened on a turn that something else woke after its reply: from what it did then.
  H.T.closeStream(); H.T.resetChat(); H.T.openChat("p1");
  es = H.openedES.at(-1);
  says("working", "Reading files");
  patch(...old, first, { ...said("好了", "final"), turn_id: "turn-200" }, step(9, { turn_id: "turn-200", started_at: H.nowMs() - 4000 }));
  assert.match(line(), /^4s/);

  // An approval in between is the same turn's; its card alone shows at once, the pane's row still behind.
  es.emit("live", { status: "blocked", approval: { question: "Run?", choices: [] } });
  assert.deepEqual([line(), live.hidden], [null, false]);
  H.advance(300000);
  says("working", "Reading files");
  assert.match(line(), /^4s/, "five minutes of waiting for me are not its time");
  H.advance(3000);
  assert.match(line(), /^7s/);
  assert.ok(live.hidden);

  // Its messages show no echo: the line is up as one goes out, and off if it fails or nothing comes of it.
  says("idle");
  setStatus("idle");
  assert.equal(line(), null);
  await H.T.echoPaneSend("p1", "发一条", async () => { assert.equal(line(), ""); H.advance(2000); });
  assert.equal(line(), "");
  H.advance(3000);
  assert.equal(line(), null, "nothing came of it");
  await H.T.echoPaneSend("p1", "发一条", async () => { throw new Error("refused"); }).catch(() => {});
  assert.equal(line(), null);

  // Away and back before the agent stirs, it is still up, with no time yet; the pane's row behind the stream ends nothing.
  void H.T.echoPaneSend("p1", "再发", () => new Promise(() => {}));
  H.advance(2000);
  H.T.setView("calico"); H.advance(1000);
  assert.equal(line(), null);
  H.T.setView("pane", "p1");
  setStatus("working");
  H.T.renderHead();
  assert.equal(line(), "");
  setStatus("idle");
  H.T.renderHead();
  assert.equal(line(), "");
  says("working", "Reading files");
  assert.equal(line(), "Reading files", "nor the time of the turn before, whose reply never came");
  says("idle");
  assert.equal(line(), null, "that turn over, so is the send");
  // Sent as a turn ends, the stream's last word still that it works: up till its own turn.
  says("working", "Reading files");
  H.advance(500);
  void H.T.echoPaneSend("p1", "再发", () => new Promise(() => {}));
  says("idle");
  assert.equal(line(), "");
  H.advance(500);
  says("working", "Reading files");
  says("idle");
  assert.equal(line(), null);

  // The clock is as of its event: with none coming (a network gap, a Hub starting over) the time goes on evenly.
  kind = "codex";
  says("working", "Working", "1m 5s");
  assert.match(line(), /^1m 5s/);
  for (let i = 6; i < 30; i++) {
    H.advance(1000);
    assert.ok(line().startsWith("1m " + i + "s"), line());
  }
  says("working", "", "");
  assert.match(line(), /^1m 29s/, "back without a clock");
  says("working", "Working", "1m 29s");
  assert.match(line(), /^1m 29s/);
  // Asleep over the end of that turn and into the next: the next one's own time.
  H.advance(600000);
  says("working", "Working", "1m 40s");
  assert.match(line(), /^1m 40s/);
  // A wait for me is left out here as on the agent's clock, and makes no other turn; so it reads the same if opened after.
  says("blocked");
  H.advance(60000);
  says("working", "Working", "1m 41s");
  assert.equal(line(), "1m 41s");
  says("blocked");
  H.advance(60000);
  says("working", "Working", "");
  assert.equal(line(), "1m 41s");
  // Asleep as it began to wait: only its agent knows since when.
  H.advance(600000);
  says("blocked");
  H.advance(10000);
  says("working", "Working", "2m 1s");
  assert.equal(line(), "2m 1s");
  says("working", "Working", "1m 41s");
  // Its status line's own words, but not that it works.
  says("working", "Exploring options", "1m 41s");
  assert.equal(line(), "1m 41s · Exploring options");
  says("working", "Working", "29s");
  // One still on its way as that turn ends starts a turn of its own, timed from when its agent starts on it.
  let refuse;
  const sending = H.T.echoPaneSend("p1", "接着改", () => new Promise((_, no) => { refuse = no; })).catch(() => {});
  assert.match(line(), /^29s/, "sent into the turn");
  H.advance(2000);
  says("idle");
  assert.equal(line(), "");
  H.advance(9000);
  says("working", "Working", "31s"); // past the last turn's 29s by less than the time gone by: this turn's all the same
  assert.match(line(), /^31s/);
  H.advance(3000);
  says("working", "Working", "34s");
  assert.match(line(), /^34s/);

  // Refused after a turn I cut short: nothing holds the line for the message that ended that one.
  says("idle");
  patch(...old, first, msg(400, "[Request interrupted by user]", H.nowMs()));
  refuse(new Error("refused"));
  await sending;
  assert.equal(line(), null);
  await H.T.echoPaneSend("p1", "再试", async () => { throw new Error("refused"); }).catch(() => {});
  assert.equal(line(), null);

  // A new session's first turn: its pane works from the start as listed, but its time is its agent's, which takes a while
  // to start; the same after a look at another chat, whether the agent shows a clock or not.
  const at3 = H.nowMs(), started = { ...pane("p3", "starting", "claude"), sid: "s3", binding: "b3" };
  H.T.setState({ agents: [started] });
  H.T.ncTurns.set("p3", { msg: { kind: "user", text: "新会话", turn_id: "opening", started_at: at3 }, sid: "s3", binding: "b3" });
  H.T.closeStream(); H.T.setView("pane", "p3"); H.T.resetChat(); H.T.openChat("p3");
  assert.equal(line(), "正在启动");
  H.advance(3000);
  assert.equal(line(), "正在启动");
  H.advance(5000);
  const works = (meta) => {
    es = H.openedES.at(-1);
    es.emit("live", { status: "working", tail: "Musing…", meta });
    es.emit("patch", { base: 0, from: 0, msgs: [msg(0, "新会话", at3 + 3000)] });
    H.flushRAF(2);
  };
  const lookAway = (ms) => {
    H.T.closeStream(); H.T.resetChat(); H.T.setView("pane", "p2"); H.T.openChat("p2");
    assert.equal(line(), null);
    H.advance(ms);
    H.T.closeStream(); H.T.resetChat(); H.T.setView("pane", "p3"); H.T.openChat("p3");
  };
  works("5s");
  assert.equal(line(), "5s");
  lookAway(1000);
  works("6s");
  assert.equal(line(), "6s");
  lookAway(1000);
  works("");
  assert.equal(line(), "7s");
  works("6s");
  assert.equal(line(), "7s", "a clock told in whole seconds takes none back");
  setStatus("idle");

  // Another chat has its own, and leaving stops the clock.
  H.T.closeStream(); H.T.resetChat(); H.T.setView("pane", "p2"); H.T.openChat("p2");
  assert.equal(line(), null);
  H.T.setView("pane", "p1"); H.T.resetChat(); H.T.openChat("p1");
  H.openedES.at(-1).emit("live", { status: "working", tail: "x", meta: "9s" });
  H.openedES.at(-1).emit("patch", { base: 0, from: 0, msgs: [first] });
  H.flushRAF(2);
  assert.match(line(), /^9s/);
  H.T.setView("calico");
  H.advance(1000);
  assert.equal(line(), null);
}

// ─── 6b. A personal chat's progress on its composer, its end-of-turn box and proposed tasks in the conversation ───
async function paneTurnCardsTest() {
  const H = createHarness();
  const setStatus = (status, kind = "claude") => H.T.setState({ agents: ["p1", "p2"].map((id) => ({ pane_id: id, name: kind + "-" + id, kind, status, is_agent: true, cwd: "/tmp/" + id })) });
  H.T.setView("pane", "p1");
  setStatus("working");
  const th = H.getEl("#thread"), wd = H.getEl("#wd-thread");
  H.T.openChat("p1");
  let es = H.openedES[H.openedES.length - 1];
  const patch = (...msgs) => { es.emit("patch", { base: 0, from: 0, msgs }); H.flushRAF(2); };
  const status = (s, kind) => { setStatus(s, kind); es.emit("live", { status: s }); H.flushRAF(2); };
  const keys = (i = -1) => H.getTurnNodes(th).at(i).children.map((c) => c.dataset.segKey).filter((k) => !k.startsWith("acts:"));
  const strip = H.getEl("#d-plan"), bar = H.getEl("#d-plan-bar"), panel = H.getEl("#d-plan-steps");
  // The strip as it reads folded: its word, the step in hand and the number, with how the plan stands; "" while hidden.
  const chip = () => (strip.hidden ? "" : [strip.dataset.state, bar.querySelector(".plan-say")?.textContent, bar.querySelector(".plan-what").textContent].filter(Boolean).join(" ") + " " + bar.querySelector(".plan-n").textContent);
  const paws = () => bar.querySelectorAll(".plan-paw").map((p) => p.className.replace(/plan-paw is-| is-new| is-far/g, ""));
  const lists = () => panel.querySelectorAll(".turn-plan");
  const steps = () => lists().flatMap((c) => c.querySelectorAll("li").map((li) => li.className + " " + li.textContent));

  const u = { kind: "user", turn_id: "c-1", text: "改解析器", started_at: 10000 };
  const plan = (detail) => ({ kind: "tool", turn_id: "c-1", step_id: "plan:1", name: "mcp__ccd_turn__update_plan", category: "plan", summary: "PLAN_STEP", text: "先看一眼", detail, output: "ok", status: "done", started_at: 11000 });
  const run = (n, more) => ({ kind: "tool", turn_id: "c-1", step_id: "tool:" + n, name: "Bash", category: "command", input: "go test ./" + n, output: "ok", status: "done", started_at: 12000 + n, duration_ms: 1000, ...more });
  const going = { status: "running", output: "" };
  const say = (n, text, phase = "interim") => ({ kind: "assistant", turn_id: "c-1", phase, text, started_at: 13000 + n });
  const first = plan("[>] 读代码\n[ ] 修好它"), said = say(1, "第一处改好了");

  // A single strip. Neither a second copy under the work nor a step for the tool call.
  patch(u, first, run(1, going));
  assert.deepEqual([keys(), steps()], [["u", "cap:c-1"], ["is-active 读代码", "is-pending 修好它"]]);
  assert.deepEqual([chip(), paws(), panel.querySelector(".plan-intro").textContent], ["run 读代码 1/2", ["active", "pending"], "先看一眼"]);
  assert.deepEqual(panel.querySelectorAll("li").map((li) => li.querySelector("i").getAttribute("aria-label")), ["进行中", "待办"]);
  assert.equal(th.querySelectorAll(".turn-plan").length, 0);
  assert.deepEqual([th.querySelectorAll(".tl-step").length, th.textContent.includes("PLAN_STEP")], [1, false]);
  // More work and words leave the list itself untouched.
  const list = lists()[0];
  const same = (why) => assert.ok(lists().length === 1 && lists()[0] === list, why + ": the one list");
  patch(u, first, run(1), run(2, going));
  assert.deepEqual(keys(), ["u", "cap:c-1"]);
  same("more work");
  patch(u, first, run(1), run(2), said);
  assert.deepEqual(keys(), ["u", "cap:c-1", "rep:0"]);
  same("words");
  assert.ok(th.querySelector(".tl-capsule").classList.contains("is-done") && !th.querySelector(".tl-capsule").classList.contains("is-expanded"), "the work before them folds as ever");
  patch(u, first, run(1), run(2), said, run(3, going));
  assert.deepEqual(keys(), ["u", "cap:c-1", "rep:0", "cap:c-1:seg1"], "after the work now going");
  same("work after words");
  const upTo = (text, detail = first.detail) => [u, plan(detail), run(1), run(2), said, run(3), say(2, text)];
  patch(...upTo("第二处也好了"));
  assert.deepEqual(keys(), ["u", "cap:c-1", "rep:0", "cap:c-1:seg1", "rep:1"]);
  same("words again, in the same step");
  // Streamed words leave the list alone, and a changed plan refreshes independently.
  H.T.resetRenderCalls();
  patch(...upTo("第二处也好了，再核对"));
  assert.deepEqual(H.getRenderCalls(), []);
  patch(...upTo("第二处也好了，再核对输出", "[x] 读代码\n[>] 修好它"));
  H.flushRAF(60);
  assert.deepEqual([chip(), paws(), steps()], ["run 修好它 2/2", ["done", "active"], ["is-done 读代码", "is-active 修好它"]]);
  assert.deepEqual(bar.querySelectorAll(".plan-paw").map((p) => p.classList.contains("is-new")), [true, false], "the step just walked stamps its paw");
  assert.ok(bar.querySelector(".plan-n").classList.contains("is-new"), "the number changes with the stamp");
  assert.ok(th.textContent.includes("再核对输出"));

  // Claude's incremental call after a steer is a fresh snapshot under the new user line.
  const steer = { ...u, turn_id: "c-2", text: "再查一下测试", started_at: 14000 };
  patch(u, first, run(1), steer);
  assert.equal(bar.querySelector(".plan-old").textContent, "之前的计划");
  assert.equal(chip(), "stale 读代码 1/2", "an old plan says so, beside its step in hand");
  const advance = { ...first, turn_id: steer.turn_id, step_id: "plan:2", started_at: 15000, plan_steps: [
    { content: "读代码", status: "completed" }, { content: "修好它", status: "in_progress" }
  ] };
  es.emit("patch", { base: 0, from: 4, msgs: [advance], plan: advance });
  H.flushRAF(2);
  assert.deepEqual([chip(), panel.querySelector("small")], ["run 修好它 2/2", null]);

  // Stopped half way it leaves; begun before these messages, it comes from the Hub.
  status("idle");
  assert.equal(chip(), "");
  status("working");
  es.emit("patch", { base: 5, from: 5, msgs: [run(1), run(2, going)], plan: first });
  H.flushRAF(2);
  assert.deepEqual([keys(), steps().length], [["cap:c-1"], 2]);
  const tail = (plan) => { es.emit("patch", { base: 5, from: 7, msgs: [], plan }); H.flushRAF(2); };
  tail(undefined);
  assert.equal(chip(), "run 读代码 1/2", "an omitted plan changes nothing");
  th._older = [u, first]; // paging back adds an earlier snapshot of the same list
  tail(plan("[x] 读代码\n[x] 修好它"));
  assert.deepEqual([chip(), paws()], ["done 都走完了 2/2", ["done", "done"]], "wrap_up updated the plan outside the live window");
  tail(null);
  assert.ok(!chip() && !lists().length, "an explicit null clears the plan even with earlier pages loaded");
  es.emit("patch", { base: 250, from: 250, msgs: [run(250, { ...going, turn_id: "c-2" })], plan: first });
  H.flushRAF(2);
  assert.deepEqual([keys(), chip()], [["cap:c-2"], ""], "a long turn without its own plan never inherits a previous turn's");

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
  assert.equal(chip(), "run 修好它 2/2");
  // Interrupted, which its log puts down as a message of mine: it leaves.
  status("idle");
  patch(...waits, run(4), { ...u, turn_id: "c-2", text: "[Request interrupted by user for tool use]", started_at: 15000 });
  assert.deepEqual([keys(), chip()], [["u"], ""]);
  status("working");

  // Wrapped up: the list stands checked off till the closing message is in; the box comes once the turn is over, under it.
  const wrap = { kind: "ask", turn_id: "c-1", name: "wrap_up", text: "提交吗？", input: "两处都改好了。", options: ["先不用"], actions: [{ label: "先不用" }], started_at: 14000 };
  const work = [u, plan("[x] 读代码\n[x] 修好它"), run(1), run(2), said, run(3)], end = say(9, "都好了。", "final");
  patch(...work, wrap);
  assert.deepEqual(keys(), ["u", "cap:c-1", "rep:0", "cap:c-1:seg1"]);
  patch(...work, wrap, end);
  assert.equal(lists().length, 0);
  status("idle");
  patch(...work, wrap, end);
  const over = ["u", "cap:c-1", "rep:0", "cap:c-1:seg1", "rep:1"];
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
  assert.deepEqual(keys(), over, "a recap alone: nothing either");
  H.T.drawThread(recap, wd, "empty", { noBirthPace: true });
  assert.ok(!wd.textContent.includes("两处都改好了") && !wd.querySelectorAll(".turn-plan").length, "nor in other chats");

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

  // Another pane has none of it. Its own native plan uses the very same strip.
  patch(u, first, run(1, going));
  assert.equal(lists().length, 1);
  H.T.setView("pane", "p2");
  H.T.resetChat();
  H.T.openChat("p2");
  es = H.openedES[H.openedES.length - 1];
  patch({ ...u, turn_id: "d-1" }, { ...run(8, going), turn_id: "d-1" });
  assert.deepEqual([keys(), chip(), lists().length], [["u", "cap:d-1"], "", 0]);
  setStatus("working", "codex");
  patch(u, { ...first, name: "update_plan" }, run(1, going));
  assert.deepEqual([keys(), th.querySelectorAll(".tl-step").length, chip()], [["u", "cap:c-1"], 1, "run 读代码 1/2"]);

  patch(u, { ...plan("[x] Read\n[-] Skip\n[ ] Write"), name: "update_plan" });
  assert.deepEqual([chip(), paws()], ["run Write 3/3", ["done", "skipped", "active"]], "between two steps the next one is in hand: title, number and paws agree");
  patch(u, { ...plan("[x] Read\n[!] Write\n[ ] Test"), name: "update_plan" });
  assert.deepEqual([chip(), paws()], ["run Write 2/3", ["done", "failed", "pending"]], "a step that failed is where it stands");
  assert.ok(!bar.querySelector(".plan-n").classList.contains("is-new"), "no success feedback on a failed step");
  patch(u, { ...plan(Array.from({ length: 20 }, (_, i) => (i < 14 ? "[x] " : i > 14 ? "[ ] " : "[>] ") + "s" + i).join("\n")), name: "update_plan" });
  assert.deepEqual([chip(), paws().length, paws().indexOf("active")], ["run s14 15/20", 12, 6], "a long plan: the paws around the step in hand");
  assert.deepEqual(bar.querySelectorAll(".plan-paw").flatMap((p, i) => (p.classList.contains("is-far") ? [] : [i])), [4, 5, 6, 7, 8, 9], "the six by it, for a narrow row");

  const snap = (name) => ({ ...first, name, plan_steps: [
    { content: "Read", status: "completed", started_at: 10000, ended_at: 130000 },
    { content: "Write", status: "in_progress", started_at: 130000 },
    { content: "Skip", status: "skipped" }, { content: "Fail", status: "failed" }, { content: "Test", status: "pending" }
  ] });
  // Codex can update the plan within one exec, without a log entry. Its turn id is independent of the log's.
  patch({ ...u, turn_id: "old" }, { ...first, name: "update_plan", turn_id: "old" }, u, run(1, { ...going, name: "exec" }));
  const native = { ...snap("turn/plan/updated"), turn_id: "daemon-turn" };
  es.emit("patch", { base: 0, from: 4, msgs: [], plan: native });
  H.flushRAF(2);
  assert.deepEqual([chip(), paws()], ["run Write 2/5", ["done", "active", "skipped", "failed", "pending"]]);
  assert.deepEqual([lists().length, th.querySelectorAll(".tl-step").length], [1, 1]);
  es.emit("patch", { base: 2, from: 4, msgs: [] });
  H.flushRAF(2);
  assert.equal(chip(), "run Write 2/5", "dropping an earlier turn's update_plan preserves the current daemon snapshot");
  es.emit("patch", { base: 2, from: 4, msgs: [], plan: null });
  H.flushRAF(2);
  assert.ok(!chip() && !lists().length, "a plan-only patch clears the strip while exec is still running");
  es.emit("patch", { base: 2, from: 4, msgs: [{ ...say(2, "⚠ Request failed", ""), error: true, err_kind: "failed" }], plan: native });
  status("error", "codex");
  assert.equal(chip(), "fail 出错了 Write 2/5", "an error ending keeps the last step in hand");
  status("working", "codex");

  for (const name of ["update_steps", "TodoWrite", "future_tool"]) {
    patch(u, snap(name), run(1, going));
    assert.deepEqual([chip(), lists().length, th.querySelectorAll(".tl-step").length], ["run Write 2/5", 1, 1], "structured steps win over legacy detail and name");
    assert.deepEqual(paws(), ["done", "active", "skipped", "failed", "pending"]);
    assert.deepEqual(panel.querySelectorAll("time").map(t => [t.textContent, t.dataset.at]), [["2m", undefined], ["", "130000"]], "time only where reported");
  }
  for (const [kind, name] of [["agy", "update_steps"], ["cursor", "TodoWrite"]]) {
    status("working", kind);
    const reply = say(9, "处理完成", "");
    patch(u, snap(name), reply);
    for (const [state, reads] of [["blocked", "ask 等你确认 Write 2/5"], ["retrying", "run Write 2/5"], ["idle", ""], ["error", "fail 出错了 Write 2/5"], ["working", "run Write 2/5"]]) {
      status(state, kind);
      assert.equal(chip(), reads, kind + ": " + state);
    }
    // ACP's turn_end may arrive separately, changing only the phase of the already displayed reply.
    es.emit("patch", { base: 0, from: 2, msgs: [{ ...reply, phase: "final" }] });
    H.flushRAF(2);
    assert.ok(!chip() && !lists().length, kind + ": a clean ending clears even an unfinished native plan");
  }
  status("working", "codex");
  const timed = snap("future_tool");
  timed.plan_steps[1].started_at = H.nowMs() - 5000;
  patch(u, timed);
  assert.equal(panel.querySelector("time[data-at]").textContent, "5s");
  H.flushRAF(65);
  H.intervals.get(strip._clock).fn();
  assert.equal(panel.querySelector("time[data-at]").textContent, "6s");
  // On a computer it comes up folded, until I unfold it: then the next ones come up unfolded.
  const open = () => bar.getAttribute("aria-expanded") === "true";
  const newTurn = (id) => { patch(u, { ...u, turn_id: id }); assert.equal(chip(), ""); patch({ ...u, turn_id: id }, { ...timed, turn_id: id }); assert.ok(chip()); };
  assert.ok(!open());
  bar.emit("click");
  newTurn("c-3");
  assert.ok(open(), "unfolded stays unfolded");
  bar.emit("click");
  newTurn("c-4");
  assert.ok(!open());
  bar.emit("click");
  // On a phone, upright or on its side, it comes up folded, whatever I chose on a wide page. Unfolded, it is so for that
  // turn alone: through its next step and a reconnect.
  for (const [q, id] of [["(max-width: 760px)", "c-5"], ["(max-height: 500px)", "c-6"]]) {
    H.media.add(q);
    newTurn(id);
    assert.ok(!open(), q);
    bar.emit("click");
    patch({ ...u, turn_id: id }, { ...snap("future_tool"), turn_id: id });
    assert.ok(open(), "its next step");
    H.T.closeStream();
    assert.equal(chip(), "");
    H.T.openChat("p2");
    es = H.openedES.at(-1);
    patch({ ...u, turn_id: id }, { ...timed, turn_id: id });
    assert.ok(chip() && open(), "back from a reconnect");
    newTurn(id + "-next");
    assert.ok(!open(), "the next turn's");
    H.media.delete(q);
  }
  newTurn("c-7");
  assert.ok(open(), "a phone's choice is not the computer's");
  const changed = snap("future_tool");
  changed.plan_steps[1] = { content: "Check", status: "in_progress" };
  patch(u, changed, run(1, going));
  assert.deepEqual([chip(), bar.getAttribute("aria-expanded")], ["run Check 2/5", "true"], "only plan_steps changed");
  bar.emit("click");
  patch(u, changed, { ...u, turn_id: "c-2" });
  assert.ok(!chip() && !lists().length, "a new turn with no plan");
  patch(u, changed);
  assert.ok(chip());
  H.T.setState({ agents: [{ pane_id: "p2", binding: "new", status: "working", is_agent: true, kind: "codex" }] });
  H.T.renderHead();
  assert.ok(!chip() && !lists().length, "the same pane was rebound before the feed reset");
  th._redraw();
  assert.equal(chip(), "", "its old messages cannot bring the former plan back");
}

// ─── 6c. Back on a personal chat, till its stream speaks: its plan and the run line's place, by what was kept of it ───
async function paneBackTest() {
  const u = { kind: "user", turn_id: "c-1", text: "改解析器", started_at: 1000 };
  const plan = (detail) => ({ kind: "tool", turn_id: "c-1", step_id: "plan:1", name: "mcp__ccd_turn__update_plan", category: "plan", detail, output: "ok", status: "done", started_at: 1100 });
  const run = (n) => ({ kind: "tool", turn_id: "c-1", step_id: "tool:" + n, name: "Bash", category: "command", input: "go test ./" + n, output: "", status: "running", started_at: 1200 + n });
  const msgs = [u, plan("[x] A\n[>] B"), run(1)];
  const start = (row) => {
    const H = createHarness(), th = H.getEl("#thread"), strip = H.getEl("#d-plan"), line = H.getEl("#d-run");
    strip.hidden = line.hidden = true;
    const list = (o) => H.T.setState({ agents: ["p1", "p2"].map((id) => ({ pane_id: id, binding: "b1", status: "working", is_agent: true, kind: "claude", cwd: "/tmp", ...row, ...(id === "p1" && o) })) });
    const open = (id, anew) => { H.T.setView("pane", id); if (anew) H.T.resetChat(); H.T.openChat(id); H.T.renderHead(); };
    const c = { H, th, list,
      emit: (type, d) => { H.openedES.at(-1).emit(type, d); H.flushRAF(2); },
      patch: (list, more) => c.emit("patch", { base: 0, from: 0, msgs: list, ...more }),
      // Off to the front page, or to another chat, and back once p1 is listed as o.
      away: (other, o) => {
        H.T.closeStream();
        H.T.setView("calico");
        H.advance(2000);
        if (other) { open("p2", true); H.T.closeStream(); }
        list(o);
        open("p1", other);
      },
      card: () => (strip.hidden ? "" : strip.querySelector(".plan-what").textContent + " " + strip.querySelector(".plan-n").textContent),
      line: () => (line.hidden ? null : H.getEl("#d-run-text").textContent),
    };
    strip.querySelector = (q) => H.getEl("#d-plan-bar").querySelector(q);
    list();
    open("p1");
    return c;
  };
  for (const other of [false, true]) {
    const why = other ? " (by way of another chat)" : "";
    let c = start();
    c.patch(msgs);
    c.emit("live", { status: "working", tail: "Musing…", meta: "2m 3s" });
    assert.deepEqual([c.card(), c.line()], ["B 2/2", "2m 3s"]);
    c.away(other);
    assert.deepEqual([c.card(), c.line(), c.th.textContent.includes("改解析器")], ["B 2/2", "", true], "at once, no time told" + why);
    c.patch(msgs);
    c.emit("live", { status: "working", tail: "Musing…", meta: "5s" });
    assert.deepEqual([c.card(), c.line()], ["B 2/2", "5s"], "the turn's own time" + why);
    c.away(other, { status: "idle" });
    assert.deepEqual([c.card(), c.line()], ["", null], "over meanwhile" + why);
    c.patch(msgs);
    c.away(other, { binding: "b2" });
    assert.equal(c.card(), "", "on another run" + why);
    c.patch(msgs);
    c.away(other, { binding: "" });
    c.patch(msgs);
    c.away(other, { binding: "" });
    assert.equal(c.card(), "", "on runs without a name" + why);

    c = start({ worker_group: "g" });
    c.patch(msgs);
    assert.equal(c.card(), "");
    c.away(other);
    assert.equal(c.card(), "", "a pane Calico owns has none" + why);

    // Moved to another run between a patch and its paint: what is painted is the former's.
    c = start();
    c.H.openedES.at(-1).emit("patch", { base: 0, from: 0, msgs });
    c.list({ binding: "b2" });
    c.H.T.renderHead();
    c.H.flushRAF(2);
    c.away(other, { binding: "b2" });
    assert.equal(c.card(), "", "painted late" + why);
  }

  // It slides in the chat I am reading alone, its last step seen done for a moment before it goes.
  let c = start();
  const strip = c.H.getEl("#d-plan"), slides = [], moves = () => slides.splice(0).map((m) => [m.out ? "out" : "in", m.delay, !!m.over]);
  strip.animate = (frames, o) => { const m = { ...o, frames, cancel() { m.over = true; } }; slides.push(m); return m; };
  const over = { kind: "assistant", turn_id: "c-1", phase: "final", text: "好了", started_at: 1300 }, all = plan("[x] A\n[x] B");
  c.patch(msgs);
  assert.deepEqual([c.card(), moves()], ["B 2/2", []], "there as I open it");
  c.away(false);
  c.patch(msgs);
  c.away(true);
  c.patch(msgs);
  assert.deepEqual([c.card(), moves()], ["B 2/2", []], "and as I come back");
  c.patch([u, run(1)]);
  slides[0].onfinish();
  assert.deepEqual([c.card(), moves()], ["", [["out", 0, true]]], "a list let go");
  c.patch(msgs);
  assert.deepEqual([c.card(), slides[0].frames[0].height, !!slides[0].over], ["B 2/2", "0px", false]);
  slides[0].onfinish();
  assert.deepEqual(moves(), [["in", 0, true]], "its height its own again");
  c.patch([u, all, run(1)]);
  const trail = c.H.getEl("#d-plan-bar").querySelector(".plan-trail");
  assert.ok(trail.classList.contains("is-finished"), "the last step lights the trail");
  c.H.advance(200);
  const doneAt = 500 - 200 - 32; // two frames a patch
  c.patch([u, all, over]);
  c.patch([u, all, { ...over, text: "都好了" }]);
  assert.deepEqual([c.card(), slides.map((m) => [m.out, m.delay])], ["都走完了 2/2", [[true, doneAt]]], "once, after its moment");
  c.patch(msgs);
  assert.deepEqual([c.card(), moves()], ["B 2/2", [["out", doneAt, true]]], "work again before it is gone");
  c.patch([u, all, run(1)]);
  c.H.advance(510);
  assert.equal(slides.length, 1, "the list folds even when a final reply has not come yet");
  slides[0].onfinish();
  c.patch([u, all, run(2)]);
  assert.deepEqual([c.card(), moves()], ["", [["out", 0, true]]], "the same completed snapshot stays folded");
  c.list({ status: "blocked" });
  c.emit("live", { status: "blocked", approval: { question: "Run?", choices: [] } });
  assert.deepEqual([c.card(), moves()], ["", []], "a later approval cannot bring the list back");
  c.away(true);
  c.patch([u, all, run(2)]);
  assert.deepEqual([c.card(), moves()], ["", []], "nor can returning to the pane");
  c.patch(msgs);
  slides[0].onfinish();
  assert.deepEqual([c.card(), moves()], ["B 2/2", [["in", 0, true]]], "the next work shows at once");
  c.patch([u, all, over]);
  c.H.T.closeStream();
  assert.deepEqual([c.card(), moves()[0][2]], ["", true], "left meanwhile: gone at once");
  c.away(false);
  c.patch(msgs);
  c.H.media.add("(prefers-reduced-motion: reduce)");
  c.patch([u, run(1)]);
  assert.deepEqual([c.card(), moves()], ["", []], "no motion asked for");

  // A steer changes the log's turn id, not the daemon's, even if I left mid-fold.
  c = start({ kind: "codex" });
  const daemon = (status) => ({ plan: { kind: "tool", name: "turn/plan/updated", turn_id: "daemon",
    plan_steps: [{ content: "A", status: "completed" }, { content: "B", status }] } });
  c.H.getEl("#d-plan").animate = strip.animate;
  c.patch([u, run(1)], daemon("in_progress"));
  assert.equal(c.card(), "B 2/2");
  c.patch([u, run(1)], daemon("completed"));
  assert.equal(c.card(), "都走完了 2/2");
  c.H.advance(510);
  assert.equal(slides[0].out, true);
  c.away(true);
  assert.equal(c.card(), "", "the cached snapshot stays folded");
  c.patch([u, run(1), { ...u, turn_id: "c-2", text: "再看看" }], daemon("completed"));
  assert.equal(c.card(), "", "the daemon's completed plan stays folded across a steer");

  c = start();
  c.patch([u, all, run(1)]);
  const bar = c.H.getEl("#d-plan-bar");
  bar.emit("click");
  c.list({ status: "blocked" });
  c.emit("live", { status: "blocked", approval: { question: "Run?", choices: [] } });
  assert.equal(c.H.getEl("#d-plan").dataset.state, "ask", "an open completed list still follows approval requests");
  c.list({ status: "working" });
  c.emit("live", { status: "working" });
  assert.deepEqual([c.H.getEl("#d-plan").dataset.state, bar.querySelector(".plan-trail").classList.contains("is-finished")],
    ["done", false], "answering clears the wait without replaying completion");

  for (const [last, want] of [[all, "都走完了 2/2"], [msgs[1], ""], [plan("[x] A\n[!] B"), ""]]) {
    c = start();
    c.patch(msgs);
    c.H.getEl("#d-plan-bar").emit("click");
    c.patch([u, last, over]);
    assert.equal(c.card(), want, "a closing reply keeps an open list only if its snapshot shows completion");
  }

  // Reading the list before or just after completion keeps it open until I close it.
  for (const openedFirst of [true, false]) {
    c = start();
    const toggle = () => c.H.getEl("#d-plan-bar").emit("click");
    c.patch(msgs);
    if (openedFirst) toggle();
    c.patch([u, all, run(1)]);
    if (!openedFirst) toggle();
    c.H.advance(750);
    assert.equal(c.card(), "都走完了 2/2");
    c.patch([u, all, over]);
    assert.equal(c.card(), "都走完了 2/2");
    toggle();
    assert.equal(c.card(), "");
  }

  // No word from the stream: the list alone moves it, and a log not found takes it away.
  c = start();
  c.patch(msgs);
  c.away(true);
  c.list({ status: "idle" });
  c.H.T.renderHead();
  assert.deepEqual([c.card(), c.line()], ["", null]);
  c.patch(msgs);
  c.away(true);
  assert.equal(c.card(), "B 2/2");
  c.emit("meta", { kind: "claude", status: "working", structured: false });
  c.H.T.renderHead();
  assert.deepEqual([c.card(), c.line(), c.th.textContent.includes("改解析器")], ["", null, false]);

  // Its pane closed meanwhile, the list yet to say so.
  c = start();
  c.patch(msgs);
  c.away(true);
  c.emit("gone", {});
  c.H.T.renderHead();
  assert.equal(c.card(), "", "gone");

  // Left at an approval: it stays, with what its buttons answer by, while the pane is listed as waiting, and goes once not.
  c = start();
  c.patch(msgs);
  c.list({ status: "blocked" });
  c.emit("live", { status: "blocked", approval: { question: "Run?", choices: [] } });
  const dialog = () => [c.card(), !c.H.getEl("#live").hidden, c.H.T.getLastLive()?.status];
  c.away(false, { status: "blocked" });
  assert.deepEqual(dialog(), ["B 2/2", true, "blocked"]);
  c.away(false, { status: "working" });
  assert.deepEqual([...dialog(), c.line()], ["B 2/2", false, undefined, ""], "answered elsewhere, at work again");
  c.emit("live", { status: "blocked", approval: { question: "Run?", choices: [] } });
  c.away(false, { status: "idle" });
  assert.deepEqual(dialog(), ["", false, undefined], "and over");

  const q = c.H.getEl("#q-card");
  let pulses = 0;
  q.animate = () => pulses++;
  q.getAnimations = () => [];
  const ask = (id) => ({ actions: { answer: true }, questions: [{ call: "q", index: 0, title: "Run?", interaction: { id } }] });
  c.list(ask("1"));
  c.H.T.renderHead();
  c.away(true, ask("1"));
  assert.equal(pulses, 1, "the same question does not pulse again on return");
  c.list(ask("2"));
  c.H.T.renderHead();
  assert.equal(pulses, 2, "a new showing of the question gets its own pulse");
  c.H.ctx.document.hidden = true;
  c.list(ask("3"));
  c.H.T.renderHead();
  c.H.ctx.document.hidden = false;
  c.away(true, ask("3"));
  assert.equal(pulses, 2, "a question mounted in the background never flashes on return");

  // Earlier pages read: the plan is the live view's and the Hub's, never those pages'.
  const readBack = async (messages) => {
    c.H.ctx.fetch = async () => ({ ok: true, status: 200, headers: { get: () => null }, json: async () => ({ messages, earlier: 0 }), text: async () => JSON.stringify({ messages, earlier: 0 }) });
    await c.H.T.loadEarlier(c.th);
    for (let i = 0; i < 20; i++) { await new Promise((ok) => setTimeout(ok)); c.H.flushRAF(1); c.H.advance(50); }
    assert.equal(c.th._older?.length, messages.length);
  };
  for (const [held, card] of [[null, ""], [plan("[x] A\n[x] B"), "都走完了 2/2"]]) for (const more of [false, true]) {
    c = start();
    c.patch([run(1), run(2)], { plan: held, earlier: 100 });
    await readBack([u, plan("[>] A\n[ ] B")]);
    if (more) c.emit("patch", { base: 0, from: 2, msgs: [run(3)], plan: held });
    c.away(true);
    assert.deepEqual([c.card(), c.th.textContent.includes("改解析器")], [card, true], "held: " + !!held + ", more: " + more);
  }

  // Cleared twice, the stream telling the first and the list the second: pages read of the one between go with it.
  const chat = (n, text) => [{ ...u, turn_id: n, text }, { ...plan("[>] " + text + "\n[ ] Z"), turn_id: n }, { ...run(1), turn_id: n }];
  const two = chat("t2", "第二段"), three = chat("t3", "第三段"), tail = { base: 100, from: 100, earlier: 50, plan: two[1] };
  c = start();
  c.patch(msgs);
  c.emit("reset", {});
  c.patch(two.slice(2), tail);
  c.list({ binding: "b2" });
  c.H.T.renderHead();
  c.patch(two.slice(2), tail);
  await readBack(two.slice(0, 2));
  c.emit("patch", { base: 100, from: 101, msgs: [{ ...run(2), turn_id: "t2" }], earlier: 50 });
  c.list({ binding: "b3" });
  c.H.T.renderHead();
  c.patch(three);
  c.away(true, { binding: "b3" });
  assert.deepEqual([c.card(), c.th.textContent.includes("第二段"), c.th.textContent.includes("第三段")], ["第三段 1/2", false, true]);

  // Left while reading further up, it opens there, not at its end.
  c = start();
  const sc = c.H.getEl("#viewer"), old = Array.from({ length: 6 }, (_, i) => ({ ...u, turn_id: "o-" + i }));
  Object.defineProperties(sc, { isConnected: { value: true }, scrollHeight: { get: () => Math.max(760, c.th.children.length * 1000) } });
  c.patch([...old, ...msgs]);
  c.H.advance(1000);
  c.H.T.chatPlaces.set(c.H.T.chatPlaceKey("p:p1"), { scrollTop: 1500, atBottom: false });
  c.away(true);
  const at = sc.scrollTop;
  assert.equal(c.card(), "B 2/2");
  c.H.resized(c.H.getEl("#d-plan"));
  c.H.flushRAF(2);
  assert.deepEqual([at, sc.scrollTop], [1500, 1500]);
}

// A history snapshot can race a SID-only receipt. Use only the current
// successful read, even if another history entry used the same element.
async function launchHistoryTest() {
  const H = createHarness(), T = H.T, x = H.getEl("#x-thread");
  const msg = {kind:"user", first:true, turn_id:"t", text:"check"};
  T.setView("ext");
  T.setHist([{id:"done",sid:"s1",session:"log",kind:"claude",cwd:"/tmp"}]);
  T.setExtCur("h:done");
  const reads = [];
  let page = {messages:[msg]}, earlier;
  H.ctx.fetch = async url => {
    if (String(url).startsWith("/api/transcript?")) reads.push(String(url));
    const body = JSON.stringify(String(url).includes("&before=") ? earlier : page);
    return {ok:true,status:200,headers:{get:()=>"application/json"},text:async()=>body,json:async()=>JSON.parse(body)};
  };
  const p = {op:"check",pane:"",scope:"s1",d:{},o:{sid:"s1",msg,unknown:true}};
  T.ncPending.set(p.op,p);
  await T.openExt("h:done");
  assert.equal(T.ncPending.size,0,"history confirmed an earlier unknown receipt");
  const later = {...p,seen:false,o:{...p.o,unknown:false}};
  T.ncPending.set(later.op,later);
  T.setExtCur("h:other");
  x._histOpen.checkLaunch();
  assert.ok(!later.seen,"a previous view cannot settle it");
  T.setExtCur("h:done");
  T.ncUnknown(later);
  assert.equal(T.ncPending.size,0,"the receipt found the first user line already loaded");
  assert.equal(reads.length,1,"reconciliation did not fetch a transcript");

  // The short page has the same words, not the first send. A late SID-only
  // receipt can ask for the previous page once, even if it too has no proof.
  page = {grouped:true, earlier:100, messages:[{...msg,first:false,turn_id:"turn-100"}]};
  for (const found of [false,true]) {
    const op = {...p,seen:false,pane:"still-bound",o:{sid:"s1",msg}};
    T.ncPending.set(op.op,op);
    const before = reads.length;
    earlier = {earlier:found ? 0 : 10,messages:[{...msg,first:found,turn_id:"turn-10"}]};
    await T.openExt("h:done");
    assert.equal(reads.length,before+1,"the old binding cannot ask for more history");
    op.pane = "";
    T.ncUnknown(op);
    x._histOpen.checkLaunch();
    await x._earlierLoad;
    assert.equal(reads.length,before+2,"one extra page, even after a redraw");
    assert.match(reads.at(-1), /&before=100$/);
    assert.equal(T.ncPending.has(op.op),!found,"only the marked first line can dismiss the offer");
  }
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
    { kind: "tool", turn_id: "turn-5", block: "tool:a", step_id: "tool:a", name: "exec", category: "command", input: "go test", output: "ok", status: "done",
      work: { items: 2, command: 2, files: 1, added: 3, removed: 1, from: 0 } },
    { kind: "tool", turn_id: "turn-5", block: "tool:a", step_id: "tool:a2", name: "exec", category: "command", input: "go vet", output: "ok", status: "done" },
  ];
  const asked = [];
  H.ctx.fetch = async (url) => {
    asked.push(String(url));
    const body = JSON.stringify({ messages: steps });
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => JSON.parse(body), text: async () => body };
  };
  const msgs = [
    { kind: "user", turn_id: "turn-5", text: "go", first: true },
    { kind: "work", turn_id: "turn-5", step_id: "tool:a", block: "tool:a", work: { items: 2, command: 2, files: 1, added: 3, removed: 1, duration_ms: 61000, from: 5, to: 0 } },
    { kind: "assistant", turn_id: "turn-5", phase: "final", text: "FINAL_SAY" },
  ];
  Object.assign(x, { _live: H.T.endedLiveCtx, _workSteps: new Map(), _workURL: (w) => "/api/transcript/work?from=" + w.from + "&to=" + w.to + "&block=" + w.block });
  // History can paint its cache before the request installs the page URLs.
  const line = n => H.T.drawThread([{ ...msgs[2], line: n }], x, "empty", { noBirthPace: true });
  line(100);
  assert.equal(x.querySelector(".msg.assistant").dataset.anchorKey, "rep:@100");
  x._pages = {};
  line(200);
  assert.equal(x.querySelector(".msg.assistant").dataset.anchorKey, "rep:@200", "identical text at a different log position");
  x._redraw = () => H.T.drawThread(msgs, x, "empty", { noBirthPace: true });
  x._redraw();
  const cap = () => x.querySelectorAll(".tl-capsule")[0];
  const historyAnchor = cap().dataset.anchorKey;
  assert.equal(x.querySelectorAll(".tl-capsule").length, 1, "the run is one folded line");
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "运行 2 条命令、改 1 个文件", "its line is the hub's summary");
  assert.ok(cap().innerHTML.includes('<span class="diff-add">+3</span><span class="diff-del">−1</span>'));
  assert.ok(x.textContent.includes("FINAL_SAY") && !x.textContent.includes("go vet"), "the reply in view, the run's steps not read");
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
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "运行 2 条命令、改 1 个文件");
  for (const fn of clickFns) fn({ target: cap().querySelector(".tl-cap-head"), detail: 1, preventDefault() {}, stopPropagation() {} });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(asked, ["/api/transcript/work?from=5&to=0&block=tool:a"]);
  H.flushRAF(2);
  assert.ok(cap().classList.contains("is-expanded") && cap().textContent.includes("go vet"), "opened, its steps drawn: " + cap().textContent);
  assert.equal(cap().querySelectorAll(".tl-step.is-tool").length, 2);
  assert.equal(cap().querySelector(".tl-rail-inner").getAttribute("data-lazy-work"), null, "opening a run retires its pending marker");
  assert.equal(cap().querySelector(".tl-cap-summary").textContent, "运行 2 条命令、改 1 个文件", "the hub's summary still says it");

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
  assert.ok(!capB().classList.contains("is-expanded") && !capB().textContent.includes("正在读取步骤"), "another empty read also folds back");
  x._pages = { log: "old" };
  x._earlierTerminal = true; // the pane disappeared while paging
  await openB();
  assert.equal(asked.filter((u) => u.includes("block=tool:b")).length, 3, "tool reads still settle after pagination stopped");
  assert.ok(!capB().textContent.includes("正在读取步骤") && !capB().classList.contains("is-expanded"));
  x._earlierTerminal = false;
  let expired = 0;
  H.ctx.fetch = async () => {
    expired++;
    return { ok: false, status: 409, headers: { get: () => "application/json" },
      text: async () => JSON.stringify({ error: "log replaced", code: "log_changed" }) };
  };
  await openB();
  assert.equal(expired, 1, "ask the hub for missing work");
  assert.equal(x._earlierTerminal, true, "reject the stale transcript");
  assert.ok(!capB().classList.contains("is-expanded"), "the rejected run folds back");
  assert.ok(!capB().textContent.includes("正在读取步骤"), "no loading row after log replacement");
  await openB();
  assert.equal(expired, 1, "a replaced log is not read again");
  assert.ok(!capB().classList.contains("is-expanded") && !capB().textContent.includes("正在读取步骤"), "no loading row on retry");
  assert.ok(cap().classList.contains("is-expanded") && cap().textContent.includes("go vet"), "the visible steps stay readable");

  // A planner's next thought has its own block but the live view can
  // still render it inside the capsule of the tools immediately before it.
  H.T.drawThread([msgs[0], ...x._workSteps.get("tool:a"), { kind: "thought", block: "work:20", turn_id: "turn-5", text: "next" }, msgs[2]],
    x, "empty", { noBirthPace: true });
  assert.ok(historyAnchor && cap().dataset.anchorKey === historyAnchor, "a merged live capsule anchors to the first block");
  H.T.store.set("thinking", true);
  const first = { ...x._workSteps.get("tool:a")[0], line: 10 };
  const thought = { kind: "thought", turn_id: "turn-5", step_id: "t", block: "t", line: 20, text: "next" };
  const second = { ...first, step_id: "tool:c", block: "tool:c", line: 20 };
  const draw = m => H.T.drawThread([msgs[0], first, m, { ...msgs[2], line: 20 }, second], x, "empty", { noBirthPace: true });
  draw(thought);
  const liveCaps = x.querySelectorAll(".tl-capsule");
  assert.equal(liveCaps.length, 2);
  const toolAnchor = liveCaps[1].dataset.anchorKey;
  draw({ ...thought, kind: "work", work: { items: 1, thoughts: 1, from: 5 } });
  const storedCaps = x.querySelectorAll(".tl-capsule");
  assert.equal(storedCaps.length, 3);
  assert.equal(storedCaps[2].dataset.anchorKey, toolAnchor, "the tool after same-line prose keeps its live anchor");
  assert.notEqual(storedCaps[1].dataset.anchorKey, toolAnchor, "the preceding thought has a separate anchor");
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

paneMsgActsTest().then(chatPagesTest).then(() => touchPagesTest(true)).then(() => touchPagesTest(false)).then(reopenPagesTest).then(rereadOutsideTest).then(() => pageRetryTest(true)).then(() => pageRetryTest(false)).then(paneForkOnStatusTest).then(turnRunsTest).then(liveRowClockTest).then(runLineTest).then(paneTurnCardsTest).then(paneBackTest).then(launchHistoryTest).then(groupedReadTest).then(longHistoryIncrementalTest).then(() => console.log("ALL_DRAW_THREAD_PERF_AND_RAF_TESTS_OK"), (err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, ".", script, appJSPath)
	if err != nil {
		t.Fatalf("drawThread perf & openChat rAF regression test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
