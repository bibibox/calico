package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerColdLoadTransitionAndZeroJumpContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes("@keyframes wd-content-reveal") && src.includes("@keyframes wd-turn-lift") && src.includes("@keyframes wd-stream-in") && src.includes("@keyframes wd-skel-out") && src.includes("@keyframes wd-sk-breathe"), name + " must define pure-GPU staggered fluid/crisp reveal, stream-in, cross-dissolve veil, and calm skeleton keyframes");
  assert.ok(/#wd-thread\.is-content-reveal\s+\[data-wd-reveal="fluid"\]\s*\{[^}]*animation:\s*wd-content-reveal 240ms var\(--ease-out-expo\) var\(--wd-delay, 0ms\) both;/.test(src), name + " #wd-thread.is-content-reveal fluid units must use 240ms ease-out-expo pure-GPU translate3d + opacity");
  assert.ok(/#wd-thread\.is-content-reveal\s+\[data-wd-reveal="crisp"\]\s*\{[^}]*animation:\s*wd-turn-lift 210ms var\(--ease-out-expo\) var\(--wd-delay, 0ms\) both;/.test(src), name + " #wd-thread.is-content-reveal crisp units must use 210ms ease-out-expo pure-GPU translate3d + opacity");
  assert.ok(!/#wd-thread\.is-content-reveal\s*\{[^}]*animation:/.test(src), name + " #wd-thread scroll container itself must not run opacity/transform animations (prevents iOS WebKit ScrollingTree thrash)");
  assert.ok(!/#wd-thread\.is-content-reveal[^{]*\{[^}]*filter:\s*blur/i.test(src), name + " worker reveal must never use filter: blur");
  assert.ok(/\.wd-skel-veil\s*\{[^}]*pointer-events:\s*none;[^}]*contain:\s*layout style paint;/s.test(src), name + " .wd-skel-veil must be non-interactive and layout/style/paint contained");
  assert.ok(src.includes("var(--wd-skel-start-op"), name + " .wd-skel-veil must hand off from live captured skeleton opacity");
  assert.ok(!/\.wd-skel-veil[^{]*\{[^}]*backdrop-filter/i.test(src), name + " .wd-skel-veil must never use backdrop-filter");
  assert.ok(src.includes("#wd-thread.is-switching-load"), name + " must define calm dimming style while switching cold workers");
  assert.ok(src.includes(".wd-thread > .thread-skel") && src.includes(".side-drawer.is-sheet-opening .wd-thread > .thread-skel"), name + " skeleton entry must use @starting-style and disable transition during mobile sheet open");
  assert.ok(src.includes(".app.has-worker.drawer-wide .wd-skel-veil"), name + " wide desktop must keep .wd-skel-veil padding aligned with .wd-thread");
  assert.ok(/\.wd-skel-veil\s*\{\s*padding:\s*20px 16px 24px;\s*scrollbar-gutter:\s*auto;\s*\}/.test(src), name + " mobile must keep .wd-skel-veil padding and scrollbar-gutter aligned with .wd-thread");
  const reducedIdx = src.indexOf("@media (prefers-reduced-motion: reduce)");
  assert.ok(reducedIdx > 0, name + " must declare prefers-reduced-motion: reduce");
  assert.ok(src.includes("#wd-thread.is-content-reveal [data-wd-reveal]") && src.includes("#wd-thread.is-switching-load") && src.includes(".wd-skel-veil,"), name + " reduced-motion must disable unit reveal, switch-dim, and veil animations");
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function clearWdSkelVeil(") && src.includes("function spawnWdSkelVeil(") && src.includes("function prepareWdColdLoad(") && src.includes("function applyWdRevealStagger("), name + " must include cross-dissolve veil, staggered pure-GPU reveal, and cold-load transition helpers");
  assert.ok(src.includes("a.item[data-side-worker]") && src.includes("a.sr-agent[data-rail-worker]"), name + " prefetch selector must cover sidebar and collapsed rail worker entries");
}

// ─── 2. Runtime VM Harness (supports desktop 1440x900 & mobile 390x844 + reduced-motion toggle) ───
function createHarness(opts = {}) {
  const desktop = opts.desktop !== false;
  let reducedMotion = !!opts.reducedMotion;
  let nowMs = 1000;
  let timerSeq = 1;
  const timers = new Map();
  const orderLog = [];
  const fetchCalls = [];
  const esInstances = [];

  function makeClassList(elRef) {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => {
        if (!c) return;
        set.add(c);
        if (elRef.id === "wd-thread" && c === "is-content-reveal") {
          orderLog.push({ op: "reveal", scrollTop: elRef.scrollTop, scrollHeight: elRef.scrollHeight });
        }
      }),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _html = "", _text = "", _scrollTop = 0;
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
      title: "", href: "", className: "",
      scrollLeft: 0, clientWidth: desktop ? 480 : 390, clientHeight: desktop ? 760 : 620,
      scrollWidth: desktop ? 480 : 390,
      dataset: {}, children: [], parentElement: null, isConnected: true,
      style: {
        setProperty: (k, v) => styles.set(k, String(v)),
        removeProperty: (k) => styles.delete(k),
        getPropertyValue: (k) => styles.get(k) || "",
        transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
      },
      get scrollHeight() {
        if (el._sh !== undefined) return el._sh;
        if (!_html || _html.includes("thread-skel")) return 220;
        return 2400;
      },
      set scrollHeight(v) { el._sh = v; },
      get scrollTop() { return _scrollTop; },
      set scrollTop(v) {
        _scrollTop = v;
        if (id === "wd-thread") orderLog.push({ op: "scrollTop", v, sh: el.scrollHeight });
      },
      get innerHTML() { return _html; },
      set innerHTML(v) {
        _html = String(v);
        if (id === "wd-thread") {
          orderLog.push({ op: "innerHTML", hasSkel: _html.includes("thread-skel"), len: _html.length });
          if (_html.includes("thread-skel") || !_html) _scrollTop = 0;
        }
      },
      get textContent() { return _text; },
      set textContent(v) { _text = String(v); },
      get childElementCount() { return el.children.length || (_html ? 1 : 0); },
      setAttribute: (k, v) => attrs.set(k, String(v)),
      getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
      removeAttribute: (k) => attrs.delete(k),
      hasAttribute: (k) => attrs.has(k),
      addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
      dispatch: (type, ev = {}) => {
        const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector: (sel) => {
        if (sel === ".in-active-thread") return null;
        if (sel === ".thread-skel") return _html.includes("thread-skel") ? makeEl("skel") : null;
        if (sel === ".wd-startup-note") return _html.includes("wd-startup-note") ? makeEl("startup-note") : null;
        if (sel === ".wd-startup-fallback") return _html.includes("wd-startup-fallback") ? makeEl("startup-fb") : null;
        if (sel === ".wd-skel-veil") return el.children.find((c) => c.className === "wd-skel-veil") || null;
        return getEl(id + ":" + sel);
      },
      querySelectorAll: () => [],
      closest: (sel) => {
        if (sel === ".viewer.chatbg") return null;
        if (sel === "#worker-drawer") return null;
        if (sel === ".side") return el._inSide ? getEl(".side") : null;
        if (el._matchesClosest && el._matchesClosest(sel)) return el;
        return null;
      },
      contains: (n) => n === el || el.children.includes(n),
      focus: () => {},
      blur: () => {},
      insertAdjacentHTML: (_pos, chunk) => { _html = String(chunk) + _html; },
      append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
      appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
      removeChild: (n) => { el.children = el.children.filter((x) => x !== n); if (n) n.parentElement = null; return n; },
      remove: () => { if (el.parentElement) el.parentElement.removeChild(el); },
      getBoundingClientRect: () => ({ top: 0, left: 0, right: desktop ? 480 : 390, bottom: desktop ? 760 : 620, width: desktop ? 480 : 390, height: desktop ? 760 : 620 }),
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const byId = new Map();
  const getEl = (sel) => {
    const key = String(sel || "");
    const id = key.startsWith("#") ? key.slice(1) : key;
    if (!byId.has(key)) byId.set(key, makeEl(id));
    return byId.get(key);
  };
  for (const id of [
    "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
    "worker-drawer", "worker-scrim", "wd-viewer", "wd-chat", "wd-thread", "wd-live", "wd-screen", "wd-log", "wd-jump",
    "wd-title", "wd-status", "wd-bar", "wd-summary", "wd-summary-text", "wd-return", "wd-gone", "wd-more-btn", "wd-more-menu",
    "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-hint", "wd-mode-seg",
    "notes-pane", "notes-scrim",
  ]) {
    const el = getEl("#" + id);
    if (id === "worker-drawer" || id === "wd-live" || id === "wd-jump") el.hidden = true;
  }
  getEl("#wd-thread").parentElement = getEl("#wd-chat");
  getEl("#wd-chat").children.push(getEl("#wd-thread"));
  getEl("#super-thread").parentElement = getEl("#v-calico");

  let nextFetchHandler = null;
  const noop = () => {};
  const docListeners = new Map();
  const ctx = {
    console, AbortController,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, ms, due: nowMs + ms, kind: "timer" }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = timerSeq++; timers.set(id, { fn, ms: 16, due: nowMs + 16, kind: "raf" }); return id; },
    cancelAnimationFrame: (id) => { timers.delete(id); },
    performance: { now: () => nowMs },
    innerWidth: desktop ? 1440 : 390,
    innerHeight: desktop ? 900 : 844,
    devicePixelRatio: 2,
    visualViewport: { height: desktop ? 900 : 844, width: desktop ? 1440 : 390, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: desktop ? "Desktop" : "Mobile", platform: desktop ? "MacIntel" : "iPhone", clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: (q) => ({
      matches: q.includes("prefers-reduced-motion: reduce")
        ? reducedMotion
        : (q.includes("no-preference") ? !reducedMotion : (!desktop && q.includes("max-width: 760px"))),
      addEventListener: noop,
    }),
    CSS: { escape: (s) => String(s) },
    URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: { onbeforematch: null } },
    HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class {
      constructor(url) { this.url = url; this.ls = new Map(); esInstances.push(this); }
      addEventListener(t, fn) { if (!this.ls.has(t)) this.ls.set(t, []); this.ls.get(t).push(fn); }
      emit(t, data) { for (const fn of (this.ls.get(t) || [])) fn({ data: JSON.stringify(data) }); }
      close() { this.closed = true; }
    },
    getComputedStyle: () => ({ paddingTop: "8px", paddingBottom: "8px", paddingLeft: "8px", paddingRight: "8px", getPropertyValue: () => "" }),
    fetch: (url) => {
      fetchCalls.push(String(url));
      if (nextFetchHandler) {
        const res = nextFetchHandler(String(url));
        if (res) return res;
      }
      return Promise.resolve({ ok: true, json: async () => ({}), text: async () => "{}" });
    },
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body: makeEl("body", "BODY"),
      activeElement: null,
      hidden: false,
      visibilityState: "visible",
      querySelector: (sel) => (sel.includes(".in-active-thread") || sel === ".side-drawer.is-sheet-opening" ? null : getEl(sel)),
      querySelectorAll: () => [],
      createElement: (tag) => makeEl("", tag),
      addEventListener: (t, fn) => { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener: noop,
      dispatch: (t, ev) => { for (const fn of (docListeners.get(t) || [])) fn(ev); },
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__wdLoadTest = {",
    "    setState: (s) => { state = s; },",
    "    setSup: (s) => { sup = s; },",
    "    setHist: (h) => { hist = h; },",
    "    setView: (v) => { view = v; },",
    "    quietOnboarding: () => { onb.loadState = \"fail\"; onb.fetchSeq += 1; },",
    "    openWorkerDrawer, closeWorkerDrawer, extractWorkerTargetFromEl, prefetchWdFromTarget,",
    "    threadCache,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  const advance = (ms) => {
    const target = nowMs + ms;
    while (true) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (item.due <= target && (!nextItem || item.due < nextItem.due)) {
          nextId = id; nextItem = item;
        }
      }
      if (!nextItem) break;
      nowMs = nextItem.due;
      timers.delete(nextId);
      nextItem.fn();
    }
    nowMs = target;
  };

  return {
    ctx, T: ctx.__wdLoadTest, getEl, makeEl, timers, orderLog, fetchCalls, esInstances,
    advance,
    setFetch: (fn) => { nextFetchHandler = fn; },
    setReducedMotion: (v) => { reducedMotion = !!v; },
  };
}

const makeTurns = (prefix, count = 12) => Array.from({ length: count }, (_, i) => ({
  kind: i % 2 === 0 ? "user" : "assistant",
  turn_id: prefix + "-t" + Math.floor(i / 2),
  phase: i % 2 === 1 ? "final" : undefined,
  text: prefix + " message #" + (i + 1),
}));

(async () => {
  // ─── 2a) Desktop Cold Open (slow >=90ms): 90ms grace -> skeleton -> scroll-before-reveal + cross-dissolve veil -> clean teardown ───
  const D = createHarness({ desktop: true });
  D.T.setView("calico");
  D.T.setState({ ok: true, machines: [], agents: [], shells: [] });
  D.T.setSup({
    router: { alive: true, status: "idle" },
    entries: [],
    workers: [
      { name: "wk-slow", label: "Slow Hist", kind: "codex", cwd: "/tmp/a", ended: true, status: "done" },
      { name: "wk-fast", label: "Fast Hist", kind: "codex", cwd: "/tmp/b", ended: true, status: "done" },
      { name: "wk-fast2", label: "Fast Cold", kind: "codex", cwd: "/tmp/d", ended: true, status: "done" },
      { name: "wk-live", label: "Live Worker", kind: "claude", cwd: "/tmp/c", pane_id: "w9:p1", status: "working" },
    ],
  });
  D.T.setHist([
    { id: "h-slow", name: "wk-slow", kind: "codex", session: "s-slow", cwd: "/tmp/a" },
    { id: "h-fast", name: "wk-fast", kind: "codex", session: "s-fast", cwd: "/tmp/b" },
    { id: "h-fast2", name: "wk-fast2", kind: "codex", session: "s-fast2", cwd: "/tmp/d" },
  ]);
  D.T.quietOnboarding();

  const wdThread = D.getEl("#wd-thread");
  const wdChat = D.getEl("#wd-chat");
  let resolveSlow = null;
  D.setFetch((url) => {
    if (url.includes("s-slow")) return new Promise((res) => { resolveSlow = res; });
    if (url.includes("s-fast")) return Promise.resolve({
      ok: true,
      json: async () => ({ messages: makeTurns("Fast", 8), earlier: 0 }),
      text: async () => JSON.stringify({ messages: makeTurns("Fast", 8), earlier: 0 }),
    });
    return null;
  });

  // Seed stale prior content to verify desktop cold open clears it synchronously without flashing prior worker
  wdThread.innerHTML = "<div class='turn'>stale prior worker</div>";
  D.orderLog.length = 0;
  D.T.openWorkerDrawer({ worker: "wk-slow", histId: "h-slow" });
  assert.equal(wdThread.innerHTML, "", "desktop cold open clears stale prior HTML immediately and avoids instant skeleton strobe");
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, "no reveal before content lands");

  // At 95ms (past 90ms grace window), calm skeleton mounts cleanly
  D.advance(95);
  assert.ok(wdThread.innerHTML.includes("thread-skel"), "desktop cold open mounts skeleton after 90ms grace window");

  // Network returns at ~350ms -> must scroll to bottom BEFORE adding .is-content-reveal AND spawn .wd-skel-veil cross-dissolve
  D.orderLog.length = 0;
  const slowPayload = { messages: makeTurns("Slow", 12), earlier: 0 };
  resolveSlow({ ok: true, json: async () => slowPayload, text: async () => JSON.stringify(slowPayload) });
  await new Promise((r) => setImmediate(r));

  assert.ok(wdThread.innerHTML.includes("Slow message #12"), "cold transcript rendered");
  assert.equal(wdThread.classList.contains("is-content-reveal"), true, "cold load triggers .is-content-reveal");
  const veil = wdChat.querySelector(".wd-skel-veil");
  assert.ok(veil && veil.innerHTML.includes("thread-skel"), "replacing visible skeleton spawns .wd-skel-veil cross-dissolve inside #wd-chat");
  const scrollIdx = D.orderLog.findIndex((e) => e.op === "scrollTop" && e.v === 2400);
  const revealIdx = D.orderLog.findIndex((e) => e.op === "reveal");
  assert.ok(scrollIdx >= 0 && revealIdx > scrollIdx, "scroll-to-bottom MUST execute before .is-content-reveal starts: " + JSON.stringify(D.orderLog));

  // Veil and reveal clean up automatically after animation settles (zero lingering layers)
  D.advance(420);
  assert.equal(wdChat.querySelector(".wd-skel-veil"), null, ".wd-skel-veil unmounts cleanly after cross-dissolve");
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, ".is-content-reveal cleans up after animation");

  // ─── 2b) Warm Cache Reopen: 0ms instant, ZERO skeleton, ZERO veil, ZERO reveal fade ───
  D.setFetch((url) => {
    if (url.includes("s-slow")) return Promise.resolve({
      ok: true,
      json: async () => slowPayload,
      text: async () => JSON.stringify(slowPayload),
    });
    return null;
  });
  D.T.closeWorkerDrawer({ immediate: true });
  D.T.openWorkerDrawer({ worker: "wk-slow", histId: "h-slow" });
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, "warm cached reopen must be 0ms instant without .is-content-reveal");
  assert.equal(wdChat.querySelector(".wd-skel-veil"), null, "warm cached reopen must never spawn .wd-skel-veil");
  await new Promise((r) => setImmediate(r));

  // ─── 2c) Switch Worker A -> Cold Worker B (preserve: true): calm .is-switching-load dim + smooth reveal on fast arrival ───
  let resolveSwitch = null;
  D.setFetch((url) => {
    if (url.includes("s-fast")) return new Promise((res) => { resolveSwitch = res; });
    return null;
  });
  D.T.openWorkerDrawer({ worker: "wk-fast", histId: "h-fast" });
  assert.equal(wdThread.classList.contains("is-switching-load"), true, "switching to cold worker dims outgoing thread cleanly");
  assert.ok(wdThread.innerHTML.includes("Slow message #12"), "outgoing thread stays visible while dimmed under 140ms");
  // Arrives at 60ms (<140ms skeleton threshold) -> clears dim, scrolls first, triggers gentle reveal (no skeleton veil)
  D.advance(60);
  const fastPayload = { messages: makeTurns("Fast", 8), earlier: 0 };
  resolveSwitch({ ok: true, json: async () => fastPayload, text: async () => JSON.stringify(fastPayload) });
  await new Promise((r) => setImmediate(r));
  assert.equal(wdThread.classList.contains("is-switching-load"), false, "arrival clears .is-switching-load");
  assert.equal(wdThread.classList.contains("is-content-reveal"), true, "switching cold arrival reveals smoothly instead of hard-snapping");
  assert.equal(wdChat.querySelector(".wd-skel-veil"), null, "no skeleton veil when skeleton was never shown");
  D.advance(250);

  // ─── 2d) Desktop Cold Open (fast <90ms): zero skeleton strobe, smooth reveal ───
  D.T.closeWorkerDrawer({ immediate: true });
  D.T.threadCache.clear();
  D.setFetch((url) => {
    if (url.includes("s-fast2")) return Promise.resolve({
      ok: true,
      json: async () => ({ messages: makeTurns("Fast2", 6), earlier: 0 }),
      text: async () => JSON.stringify({ messages: makeTurns("Fast2", 6), earlier: 0 }),
    });
    return null;
  });
  D.T.openWorkerDrawer({ worker: "wk-fast2", histId: "h-fast2" });
  assert.equal(wdThread.innerHTML, "", "fast cold open clears stale HTML and has no synchronous skeleton strobe");
  await new Promise((r) => setImmediate(r));
  assert.ok(wdThread.innerHTML.includes("Fast2 message #6"), "fast transcript mounted cleanly");
  assert.equal(wdThread.classList.contains("is-content-reveal"), true, "fast cold load still reveals gently");
  assert.equal(wdChat.querySelector(".wd-skel-veil"), null, "fast cold load without skeleton mounts no veil");
  D.advance(250);

  // ─── 2e) Live Worker: startup placeholder -> first real messages transitions smoothly ───
  D.T.closeWorkerDrawer({ immediate: true });
  D.T.setState({
    ok: true, machines: [], shells: [],
    agents: [{ pane_id: "w9:p1", workspace_id: "w9", name: "wk-live", label: "Live Worker", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/c" }],
  });
  D.T.openWorkerDrawer({ worker: "wk-live" });
  const es = D.esInstances[D.esInstances.length - 1];
  es.emit("meta", { kind: "claude", status: "starting", structured: false });
  assert.ok(wdThread.innerHTML.includes("wd-startup-note"), "startup placeholder mounted");
  D.advance(420);
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, "startup reveal settled");
  es.emit("patch", { base: 0, from: 0, msgs: makeTurns("Live", 4) });
  D.advance(16);
  assert.ok(wdThread.innerHTML.includes("Live message #4"), "first real live messages mounted");
  assert.equal(wdThread.classList.contains("is-content-reveal"), true, "transitioning from startup placeholder to first real messages reveals smoothly");
  D.advance(420);
  // Subsequent live incremental patch must NOT re-trigger full-thread reveal fade!
  es.emit("patch", { base: 0, from: 4, msgs: [{ kind: "assistant", turn_id: "Live-t2", phase: "final", text: "Incremental reply" }] });
  D.advance(16);
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, "incremental live SSE patch must never re-trigger .is-content-reveal");

  // ─── 2f) Reduced motion: zero reveal class & zero veil ───
  D.T.closeWorkerDrawer({ immediate: true });
  D.T.threadCache.clear();
  D.setReducedMotion(true);
  D.T.openWorkerDrawer({ worker: "wk-fast", histId: "h-fast" });
  D.advance(100);
  await new Promise((r) => setImmediate(r));
  assert.equal(wdThread.classList.contains("is-content-reveal"), false, "prefers-reduced-motion never applies .is-content-reveal");
  assert.equal(wdChat.querySelector(".wd-skel-veil"), null, "prefers-reduced-motion never spawns .wd-skel-veil");

  // ─── 2g) Prefetch coverage for sidebar a.item[data-side-worker] & rail a.sr-agent[data-rail-worker] ───
  D.setReducedMotion(false);
  D.T.threadCache.clear();
  D.fetchCalls.length = 0;
  const sideItem = D.makeEl("side-wk", "A");
  sideItem.dataset.sideWorker = "wk-slow";
  sideItem.dataset.histId = "h-slow";
  sideItem._inSide = true;
  sideItem._matchesClosest = (sel) => sel.includes("data-side-worker");
  const extractedSide = D.T.extractWorkerTargetFromEl(sideItem);
  assert.equal(extractedSide?.worker, "wk-slow", "extractWorkerTargetFromEl recognizes data-side-worker");
  assert.equal(extractedSide?.histId, "h-slow", "extractWorkerTargetFromEl extracts data-hist-id");
  D.T.prefetchWdFromTarget(sideItem);
  assert.ok(D.fetchCalls.some((u) => u.includes("s-slow")), "prefetchWdFromTarget prefetches sidebar historical worker; calls=" + JSON.stringify(D.fetchCalls));

  const railItem = D.makeEl("rail-wk", "A");
  railItem.dataset.railWorker = "wk-live";
  railItem.dataset.railPane = "w9:p1";
  railItem._matchesClosest = (sel) => sel.includes("data-rail-worker");
  const extractedRail = D.T.extractWorkerTargetFromEl(railItem);
  assert.equal(extractedRail?.worker, "wk-live", "extractWorkerTargetFromEl recognizes data-rail-worker");
  assert.equal(extractedRail?.paneId, "w9:p1", "extractWorkerTargetFromEl extracts data-rail-pane");

  // ─── 2h) Mobile cold open: Frame-0 skeleton + cross-dissolve veil + post-reveal deferred backfill (200ms) ───
  const M = createHarness({ desktop: false });
  M.T.setView("calico");
  M.T.setState({ ok: true, machines: [], agents: [], shells: [] });
  M.T.setSup({
    router: { alive: true, status: "idle" },
    entries: [],
    workers: [{ name: "wk-m", label: "Mobile Cold", kind: "codex", cwd: "/tmp/m", ended: true, status: "done" }],
  });
  M.T.setHist([{ id: "h-m", name: "wk-m", kind: "codex", session: "s-m", cwd: "/tmp/m" }]);
  M.T.quietOnboarding();

  let resolveMob = null;
  M.setFetch((url) => url.includes("s-m") ? new Promise((res) => { resolveMob = res; }) : null);
  M.T.openWorkerDrawer({ worker: "wk-m", histId: "h-m" });
  const mThread = M.getEl("#wd-thread");
  const mChat = M.getEl("#wd-chat");
  assert.ok(mThread.innerHTML.includes("thread-skel"), "mobile cold open mounts Frame-0 skeleton immediately");
  M.advance(400); // finish mobile slide
  M.getEl("#worker-drawer").dispatch("transitionend", { propertyName: "transform" });
  M.orderLog.length = 0;
  const mobPayload = { messages: makeTurns("Mob", 24), earlier: 0 };
  resolveMob({ ok: true, json: async () => mobPayload, text: async () => JSON.stringify(mobPayload) });
  await new Promise((r) => setImmediate(r));
  assert.equal(mThread.classList.contains("is-content-reveal"), true, "mobile cold open triggers reveal");
  assert.ok(mChat.querySelector(".wd-skel-veil"), "mobile cold open spawns cross-dissolve skeleton veil");
  const mobScrollIdx = M.orderLog.findIndex((e) => e.op === "scrollTop" && e.v === 2400);
  const mobRevealIdx = M.orderLog.findIndex((e) => e.op === "reveal");
  assert.ok(mobScrollIdx >= 0 && mobRevealIdx > mobScrollIdx, "mobile tail-window scroll-to-bottom MUST execute before .is-content-reveal starts: " + JSON.stringify(M.orderLog));
  // Backfill timer must NOT fire at 80ms mid-reveal; fires after post-reveal delay
  M.advance(80);
  assert.ok(!mThread.innerHTML.includes("Mob message #1<"), "mobile cold backfill waits until after reveal settles");
  M.advance(420);
  assert.ok(mThread.innerHTML.includes("Mob message #1"), "mobile backfill completes full transcript cleanly after reveal");
  assert.equal(mChat.querySelector(".wd-skel-veil"), null, "mobile veil cleaned up");
  assert.equal(mThread.classList.contains("is-content-reveal"), false, "mobile reveal class cleaned up");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker cold load transition contract test failed: %v\n%s", err, out)
	}
}
