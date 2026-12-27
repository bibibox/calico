package calico

import (
	"path/filepath"
	"testing"
)

func TestWebIOSWorkerDrawerFluidLoadAndFollowupContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS Contracts (#t23612, #t23643, #t23656) ───
{
  const name = "web/app.css", src = cssSrc;
  // #t23612: pure-GPU unit reveal + streaming block reveal, zero filter: blur, aligned 26px desktop todo pill
  assert.ok(src.includes("#wd-thread [data-wd-stream-in=\"1\"]") && src.includes("#wd-thread [data-wd-stream-in=\"crisp\"]"), name + " must style pure-GPU streaming float-in blocks");
  assert.ok(!/\[data-wd-(?:reveal|stream-in)[^\]]*\][^{]*\{[^}]*filter:\s*blur/i.test(src), name + " fluid/stream reveal must NEVER use filter: blur");
  assert.ok(/\.wd-todo-trigger\s*\{[^}]*height:\s*26px;/s.test(src), name + " desktop .wd-todo-trigger height must match 26px peek/interject row (0px footer jump)");

  // #t23643: full-row pure-GPU translate3d sheen on live capsule & running step row (not verb-only)
  assert.ok(/\.tl-capsule\.is-live \.tl-cap-main::after,\s*\.tl-step\.is-running \.tl-line::after\s*\{[^}]*transform:\s*translate3d\(-115%, 0, 0\);/s.test(src),
    name + " must place pure-GPU translate3d sheen across full .tl-cap-main and running .tl-line rows");
  assert.ok(!/\.shimmer-phrase::after\s*\{[^}]*transform:/s.test(src),
    name + " must not restrict shimmer sheen to verb-only .shimmer-phrase::after");
  assert.ok(src.includes(".side-drawer.is-sheet-opening .tl-capsule.is-live .tl-cap-main::after"),
    name + " mobile/tablet sheet opening must pause full-row sheen");
  assert.ok(src.includes(".tl-capsule.is-live .tl-cap-main::after,\n  .tl-step.is-running .tl-line::after { animation: none !important; opacity: 0; }"),
    name + " reduced-motion must disable full-row sheen");

  // #t23656: frameless paper-light .tl-cap-head & .wd-task-fold-head (zero gray rounded pill box, touch-safe)
  const capHeadMatch = src.match(/\.tl-cap-head\s*\{[^}]*\}/);
  assert.ok(capHeadMatch, name + " must declare .tl-cap-head");
  assert.ok(capHeadMatch[0].includes("background: transparent;") && capHeadMatch[0].includes("border-radius: 0;") && capHeadMatch[0].includes("-webkit-appearance: none;") && capHeadMatch[0].includes("-webkit-tap-highlight-color: transparent;"),
    name + " .tl-cap-head must be frameless paper-light with transparent bg, 0 radius, and touch reset");
  assert.ok(!/\.tl-cap-head:hover\s*\{\s*background:\s*var\(--bg-2\)/.test(src),
    name + " .tl-cap-head:hover must NEVER draw a gray background box");
  assert.ok(src.includes(".tl-cap-head:hover,\n.tl-cap-head:active {\n  background: transparent;\n}"),
    name + " .tl-cap-head hover/active must stay transparent (light & dark, desktop & iOS)");
  const taskHeadMatch = src.match(/\.wd-task-fold-head\s*\{[^}]*\}/);
  assert.ok(taskHeadMatch && taskHeadMatch[0].includes("background: transparent;") && taskHeadMatch[0].includes("border-radius: 0;") && taskHeadMatch[0].includes("-webkit-tap-highlight-color: transparent;"),
    name + " .wd-task-fold-head must match the same frameless paper-light row grammar");
}

{
  const name = "web/app.js", src = appSrc;
  for (const fn of [
    "function applyWdRevealStagger(",
    "function markStreamBlockEntering(",
    "function scrollExpandedFoldIntoView(",
    "function cancelFoldRevealScroll(",
    "function captureWdSkelOpacity(",
  ]) {
    assert.ok(src.includes(fn), name + " must declare hoisted " + fn);
  }
}

// ─── 2. Rich Runtime VM Harness ───
function createEnv(opts = {}) {
  let reducedMotion = !!opts.reducedMotion;
  let nowMs = 1000;
  let timerSeq = 1;
  const timers = new Map();
  const microtasks = [];

  function makeClassList(elRef) {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _html = "", _text = "", _scrollTop = 0, _rect = null;
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, value: "", open: false,
      title: "", href: "", className: "",
      clientWidth: 390, clientHeight: 700, scrollWidth: 390,
      scrollHeight: 1600, offsetHeight: 0,
      dataset: {}, children: [], parentElement: null, isConnected: true,
      style: {
        setProperty: (k, v) => styles.set(k, String(v)),
        removeProperty: (k) => styles.delete(k),
        getPropertyValue: (k) => styles.get(k) || "",
        transform: "", opacity: "", overflowAnchor: "", marginTop: "0px", marginBottom: "0px",
      },
      get scrollTop() { return _scrollTop; },
      set scrollTop(v) { _scrollTop = Math.max(0, Number(v) || 0); },
      get innerHTML() { return el.children.length ? el.children.map((c) => c.outerHTML).join("") : _html; },
      set innerHTML(v) { _html = String(v); },
      get outerHTML() { return "<" + el.localName + ">" + el.innerHTML + "</" + el.localName + ">"; },
      get textContent() { return _text; },
      set textContent(v) { _text = String(v); },
      get childElementCount() { return el.children.length; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "class") { el.className = String(v); } },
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
        if (sel.includes(".in-active-thread")) return null;
        if (sel === ".tl-rail-shell" || sel.includes(".tl-rail-shell")) {
          return el.children.find((c) => c.classList.contains("tl-rail-shell")) || null;
        }
        if (sel.includes(".tl-rail-inner")) {
          for (const c of el.children) {
            if (c.classList.contains("tl-rail-inner")) return c;
            const nested = c.querySelector?.(sel);
            if (nested) return nested;
          }
          return null;
        }
        if (sel === ".msg.assistant") return el.children.find((c) => c.classList.contains("assistant")) || null;
        if (sel === ".thread-skel") return null;
        return getEl(id + ":" + sel);
      },
      querySelectorAll: (sel) => {
        if (sel === ".msg.assistant") return el.children.filter((c) => c.classList.contains("assistant"));
        return [];
      },
      closest: () => null,
      contains: (n) => n === el || el.children.includes(n),
      append: (...ns) => { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      appendChild: (n) => {
        if (n.parentElement && n.parentElement !== el) n.parentElement.removeChild(n);
        n.parentElement = el;
        el.children.push(n);
        return n;
      },
      removeChild: (n) => { el.children = el.children.filter((x) => x !== n); n.parentElement = null; return n; },
      replaceWith: (n) => {
        if (!el.parentElement) return;
        const p = el.parentElement;
        const idx = p.children.indexOf(el);
        if (idx >= 0) {
          n.parentElement = p;
          p.children[idx] = n;
          el.parentElement = null;
        }
      },
      remove: () => { if (el.parentElement) el.parentElement.removeChild(el); },
      setRect: (r) => { _rect = r; },
      getBoundingClientRect: () => _rect || { top: 0, left: 0, right: 390, bottom: 700, width: 390, height: 700 },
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
    "app", "v-calico", "worker-drawer", "worker-scrim", "wd-viewer", "wd-chat", "wd-thread",
    "wd-live", "wd-screen", "wd-jump", "wd-title", "wd-status", "wd-kind", "wd-role", "wd-meta-kind",
    "wd-cwd", "wd-summary", "wd-summary-text", "wd-gone", "wd-more-btn", "wd-more-menu",
    "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-todo-trigger", "wd-todo-count",
    "wd-todo-wrap", "wd-composer", "wd-input", "wd-send", "wd-composer-collapse",
  ]) {
    getEl("#" + id);
  }
  getEl("#wd-thread").parentElement = getEl("#wd-chat");
  getEl("#wd-chat").children.push(getEl("#wd-thread"));

  const winListeners = new Map();
  const noop = () => {};
  const ctx = {
    console,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, ms, due: nowMs + ms, kind: "timer" }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = timerSeq++; timers.set(id, { fn: () => fn(nowMs), ms: 16, due: nowMs + 16, kind: "raf" }); return id; },
    cancelAnimationFrame: (id) => { timers.delete(id); },
    queueMicrotask: (fn) => microtasks.push(fn),
    performance: { now: () => nowMs },
    innerWidth: 390, innerHeight: 844, devicePixelRatio: 2,
    visualViewport: { height: 844, width: 390, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mobile", platform: "iPhone", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: (q) => ({
      matches: q.includes("prefers-reduced-motion: reduce") ? reducedMotion : q.includes("max-width: 760px"),
      addEventListener: noop,
    }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    getComputedStyle: (n) => ({ marginTop: n?.style?.marginTop || "0px", marginBottom: n?.style?.marginBottom || "0px", opacity: "0.62", getPropertyValue: () => "" }),
    fetch: async () => ({ ok: true, json: async () => ({}), text: async () => "{}" }),
    addEventListener: (t, fn) => { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = winListeners.get(t); if (arr) winListeners.set(t, arr.filter((f) => f !== fn)); },
    dispatchEvent: noop,
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body: makeEl("body", "BODY"),
      activeElement: null, hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
      querySelectorAll: () => [],
      createElement: (tag) => makeEl("", tag),
      addEventListener: noop, removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__iosFluid = {",
    "    applyWdRevealStagger, triggerWdContentReveal, clearWdContentReveal,",
    "    patchAssistantContentInPlace, scrollExpandedFoldIntoView, cancelFoldRevealScroll,",
    "    drawThread, syncWorkerDrawerMeta,",
    "    setWorkerStatus: (status) => {",
    "      activeWorkerKey = 'wk-bg'; wdWorkerName = 'wk-bg'; wdPaneId = 'w8:p1'; wdWasLive = true;",
    "      state = { ok: true, machines: [], agents: [{ pane_id: 'w8:p1', name: 'wk-bg', label: 'BG Test', kind: 'agy', status, is_agent: true, cwd: '/tmp/repo' }], shells: [] };",
    "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-bg', label: 'BG Test', pane_id: 'w8:p1', kind: 'agy', status, cwd: '/tmp/repo', ended: false }] };",
    "      wdLastLive = status === 'working' ? { status: 'working', tail: 'running' } : (status === 'waiting' ? { status: 'waiting', tail: '' } : null);",
    "    },",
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
  const drainMicrotasks = () => { while (microtasks.length) microtasks.shift()(); };

  return {
    ctx, T: ctx.__iosFluid, getEl, makeEl, advance, drainMicrotasks,
    setReducedMotion: (v) => { reducedMotion = !!v; },
  };
}

// ─── 2a. Viewport-Scoped Staggered Pure-GPU Fluid Reveal & Fast-Forward Cleanup (#t23612) ───
{
  const E = createEnv();
  const wd = E.getEl("#wd-thread");
  wd.setRect({ top: 60, bottom: 760, height: 700, left: 0, right: 390, width: 390 });

  // Off-screen turn above viewport (must NOT be staggered)
  const offTurn = E.makeEl("", "DIV");
  offTurn.classList.add("turn");
  offTurn.setRect({ top: -400, bottom: -120, height: 280 });
  const offMsg = E.makeEl("", "DIV");
  offMsg.classList.add("msg", "assistant");
  offMsg.setRect({ top: -380, bottom: -140, height: 240 });
  offTurn.appendChild(offMsg);
  wd.appendChild(offTurn);

  // Visible turn with 3 prose paragraphs + 1 code block (fluid vs crisp)
  const visTurn = E.makeEl("", "DIV");
  visTurn.classList.add("turn");
  visTurn.setRect({ top: 180, bottom: 720, height: 540 });
  const visMsg = E.makeEl("", "DIV");
  visMsg.classList.add("msg", "assistant");
  visMsg.setRect({ top: 200, bottom: 700, height: 500 });
  const p1 = E.makeEl("", "P"); p1.setRect({ top: 200, bottom: 260, height: 60 });
  const p2 = E.makeEl("", "P"); p2.setRect({ top: 270, bottom: 340, height: 70 });
  const pre = E.makeEl("", "PRE"); pre.setRect({ top: 360, bottom: 520, height: 160 });
  const p3 = E.makeEl("", "P"); p3.setRect({ top: 540, bottom: 680, height: 140 });
  visMsg.appendChild(p1); visMsg.appendChild(p2); visMsg.appendChild(pre); visMsg.appendChild(p3);
  visTurn.appendChild(visMsg);
  wd.appendChild(visTurn);

  E.T.triggerWdContentReveal(wd, { fromSkel: false });
  assert.equal(wd.classList.contains("is-content-reveal"), true, "triggers .is-content-reveal");
  assert.equal(offMsg.getAttribute("data-wd-reveal"), null, "off-screen above-viewport turn is NOT animated");
  assert.equal(p1.getAttribute("data-wd-reveal"), "fluid", "visible prose paragraph gets fluid reveal");
  assert.equal(pre.getAttribute("data-wd-reveal"), "crisp", "visible code block gets crisp reveal");
  assert.equal(p1.style.getPropertyValue("--wd-delay"), "", "first visible unit omits --wd-delay (defaults to 0ms in CSS)");
  assert.equal(p2.style.getPropertyValue("--wd-delay"), "28ms", "second unit staggers by 28ms");
  assert.equal(pre.style.getPropertyValue("--wd-delay"), "56ms", "third unit staggers by 56ms");
  assert.equal(p3.style.getPropertyValue("--wd-delay"), "84ms", "fourth unit staggers by 84ms");

  // User touchstart immediately fast-forwards & cleans up all reveal attributes
  wd.dispatch("touchstart");
  assert.equal(wd.classList.contains("is-content-reveal"), false, "touchstart fast-forwards reveal immediately");
  assert.equal(p1.getAttribute("data-wd-reveal"), null, "data-wd-reveal cleaned up on fast-forward");
  assert.equal(p3.style.getPropertyValue("--wd-delay"), "", "--wd-delay cleaned up on fast-forward");
}

// ─── 2b. Streaming In-Place Patch: Float-In Only Newly Appended Blocks & List Items (#t23612) ───
{
  const E = createEnv();
  const curA = E.makeEl("", "DIV"); curA.classList.add("msg", "assistant");
  const curP1 = E.makeEl("", "P"); curP1.innerHTML = "第一段正在输出";
  curA.appendChild(curP1);

  // Tick 1: growing <p> (no replay!) + newly appended <ul> (floats in!)
  const tick1 = E.makeEl("", "DIV"); tick1.classList.add("msg", "assistant");
  const t1P1 = E.makeEl("", "P"); t1P1.innerHTML = "第一段已完成。";
  const t1Ul = E.makeEl("", "UL");
  const t1Li1 = E.makeEl("", "LI"); t1Li1.innerHTML = "已有要点 1";
  t1Ul.appendChild(t1Li1);
  tick1.appendChild(t1P1); tick1.appendChild(t1Ul);

  E.T.patchAssistantContentInPlace(curA, tick1, [], true);
  assert.equal(curA.children.length, 2, "tick 1 appends UL");
  assert.equal(curA.children[0].getAttribute("data-wd-stream-in"), null, "growing existing paragraph must NOT replay fade-in");
  assert.equal(curA.children[1].getAttribute("data-wd-stream-in"), "1", "newly appended UL gets pure-GPU stream float-in");
  E.advance(320);

  // Tick 2: settled <p> untouched, UL patched IN PLACE with new <li> + new trailing <p>
  const liveUl = curA.children[1];
  const tick2 = E.makeEl("", "DIV"); tick2.classList.add("msg", "assistant");
  const t2P1 = E.makeEl("", "P"); t2P1.innerHTML = "第一段已完成。";
  const t2Ul = E.makeEl("", "UL");
  const t2Li1 = E.makeEl("", "LI"); t2Li1.innerHTML = "已有要点 1";
  const t2Li2 = E.makeEl("", "LI"); t2Li2.innerHTML = "新增要点 2";
  t2Ul.appendChild(t2Li1); t2Ul.appendChild(t2Li2);
  const t2P2 = E.makeEl("", "P"); t2P2.innerHTML = "全新第二段";
  tick2.appendChild(t2P1); tick2.appendChild(t2Ul); tick2.appendChild(t2P2);

  E.T.patchAssistantContentInPlace(curA, tick2, [], true);
  assert.equal(curA.children.length, 3, "tick 2 appends new trailing paragraph");
  assert.equal(curA.children[1], liveUl, "UL DOM node stays alive in place (zero list replacement flash)");
  assert.equal(liveUl.children.length, 2, "UL patched in place with new LI");
  assert.equal(liveUl.children[0].getAttribute("data-wd-stream-in"), null, "existing LI must NOT replay fade-in");
  assert.equal(liveUl.children[1].getAttribute("data-wd-stream-in"), "1", "newly appended LI gets pure-GPU stream float-in");
  assert.equal(curA.children[2].getAttribute("data-wd-stream-in"), "1", "newly appended paragraph gets pure-GPU stream float-in");

  // Cleanup timer removes data-wd-stream-in cleanly
  E.advance(320);
  assert.equal(liveUl.children[1].getAttribute("data-wd-stream-in"), null, "new LI stream-in attribute cleans up");
  assert.equal(curA.children[2].getAttribute("data-wd-stream-in"), null, "new P stream-in attribute cleans up");
}

// ─── 2c. Smooth Scroll Expanded Fold Into View Near Bottom + >=16px Header Guard + User Yield (#t23653) ───
{
  const E = createEnv();
  const wd = E.getEl("#wd-thread");
  wd.clientHeight = 700;
  wd.scrollHeight = 2000;
  wd.scrollTop = 900;
  wd.setRect({ top: 60, bottom: 760, height: 700, left: 0, right: 390, width: 390 });

  // Case 1: Expanded capsule overflows bottom by 200px -> smoothly scrolls down ~216px
  const cap = E.makeEl("", "DIV"); cap.classList.add("tl-capsule");
  cap.setRect({ top: 680, bottom: 716, height: 36 });
  const head = E.makeEl("", "BUTTON"); head.classList.add("tl-cap-head");
  head.setRect({ top: 680, bottom: 716, height: 36 });
  const shell = E.makeEl("", "DIV"); shell.classList.add("tl-rail-shell");
  shell.setRect({ top: 716, bottom: 716, height: 0 });
  const clip = E.makeEl("", "DIV"); clip.classList.add("tl-rail-clip"); clip.scrollHeight = 244;
  const inner = E.makeEl("", "DIV"); inner.classList.add("tl-rail-inner"); inner.scrollHeight = 244;
  clip.appendChild(inner); shell.appendChild(clip);
  cap.appendChild(head); cap.appendChild(shell);

  E.T.scrollExpandedFoldIntoView(wd, cap, head);
  E.advance(320);
  // targetBottom = 716 + 244 = 960; overflow = 960 - 760 = 200; + 16 pad = 216
  assert.equal(Math.round(wd.scrollTop), 900 + 216, "smooth scroll brings newly expanded rail + 16px margin into view");

  // Case 2: TALL expanded capsule (1200px) -> capped so head stays >= 16px below viewport top!
  wd.scrollTop = 900;
  wd.scrollHeight = 3200;
  cap.setRect({ top: 680, bottom: 716, height: 36 });
  head.setRect({ top: 680, bottom: 716, height: 36 }); // headRelTop = 680 - 60 = 620 -> maxDelta = 620 - 16 = 604
  inner.scrollHeight = 1200;
  clip.scrollHeight = 1200;
  E.T.scrollExpandedFoldIntoView(wd, cap, head);
  E.advance(320);
  assert.equal(Math.round(wd.scrollTop), 900 + 604, "tall fold scroll is capped so clicked header keeps 16px top clearance");

  // Case 3: Already fits completely in viewport -> 0px scroll
  wd.scrollTop = 900;
  cap.setRect({ top: 200, bottom: 236, height: 36 });
  head.setRect({ top: 200, bottom: 236, height: 36 });
  inner.scrollHeight = 180;
  clip.scrollHeight = 180;
  E.T.scrollExpandedFoldIntoView(wd, cap, head);
  E.advance(320);
  assert.equal(wd.scrollTop, 900, "already-visible expanded fold performs 0px scroll");

  // Case 4: User wheel/touchstart mid-scroll immediately cancels & yields
  wd.scrollTop = 900;
  cap.setRect({ top: 680, bottom: 716, height: 36 });
  head.setRect({ top: 680, bottom: 716, height: 36 });
  inner.scrollHeight = 300;
  clip.scrollHeight = 300;
  E.T.scrollExpandedFoldIntoView(wd, cap, head);
  E.advance(48); // mid-animation
  const midST = wd.scrollTop;
  assert.ok(midST > 900 && midST < 900 + 272, "scroll in progress mid-animation: " + midST);
  wd.dispatch("touchstart");
  E.advance(400);
  assert.equal(wd.scrollTop, midST, "touchstart immediately yields scroll control with zero further scrollTop writes");

  // Case 5: prefers-reduced-motion jumps cleanly in 1 frame
  E.setReducedMotion(true);
  wd.scrollTop = 900;
  E.T.scrollExpandedFoldIntoView(wd, cap, head);
  E.advance(20);
  assert.equal(Math.round(wd.scrollTop), 900 + 272, "reduced-motion jumps cleanly to target without rAF easing");
}

// ─── 2d. Waiting State CoT Stay-Active + waiting -> idle Auto-Fold via syncWorkerDrawerMeta (#t23640 & #t23656) ───
{
  const E = createEnv();
  const wd = E.getEl("#wd-thread");
  const msgs = [
    // Previous settled turn
    { kind: "user", turn_id: "t0", text: "第一轮任务" },
    { kind: "tool", turn_id: "t0", step_id: "p0", name: "read_file", category: "read", input: "main.go", output: "ok" },
    { kind: "tool", turn_id: "t0", step_id: "p1", name: "read_file", category: "read", input: "go.mod", output: "ok" },
    { kind: "assistant", turn_id: "t0", text: "第一轮已完成。" },
    // Latest active turn waiting on background go test
    { kind: "user", turn_id: "t1", text: "跑全套 go test" },
    { kind: "thought", turn_id: "t1", step_id: "th1", summary: "检查单测范围", duration_ms: (18 * 60 + 21) * 1000, text: "准备跑测试" },
    ...Array.from({ length: 35 }, (_, i) => ({ kind: "tool", turn_id: "t1", step_id: "r" + i, name: "read_file", category: "read", input: "f" + i + ".go", output: "ok" })),
    ...Array.from({ length: 4 }, (_, i) => ({ kind: "tool", turn_id: "t1", step_id: "e" + i, name: "edit_file", category: "edit", input: "e" + i + ".go", output: "ok", diff_stat: { added: 5, removed: 1 } })),
    ...Array.from({ length: 8 }, (_, i) => ({ kind: "tool", turn_id: "t1", step_id: "c" + i, name: "run_command", category: "command", input: "go test ./...", output: "Background command started" })),
    { kind: "assistant", turn_id: "t1", text: "已挂后台跑 go test -race，完成后自动汇总结果。" },
  ];

  E.T.setWorkerStatus("waiting");
  wd._msgs = msgs;
  let redraws = 0;
  wd._redraw = () => { redraws++; E.T.drawThread(wd._msgs, wd); };
  E.T.drawThread(msgs, wd);

  const htmlWaiting = wd.innerHTML;
  // Earlier turn t0 is folded is-done; latest turn t1 stays active/waiting/expanded with NO 已完成!
  const t0Chunk = htmlWaiting.slice(htmlWaiting.indexOf('data-turn-id="t0"'), htmlWaiting.indexOf('data-turn-id="t1"'));
  const t1Chunk = htmlWaiting.slice(htmlWaiting.indexOf('data-turn-id="t1"'));
  assert.ok(t0Chunk.includes('class="tl-capsule is-done" data-capsule="t0"'), "earlier settled turn stays folded is-done while latest turn is waiting");
  assert.ok(t1Chunk.includes('class="tl-capsule is-live is-waiting is-expanded" data-capsule="t1"'), "latest turn in waiting state stays live/waiting/expanded");
  assert.ok(t1Chunk.includes("等待后台任务") && !t1Chunk.includes("已完成"), "waiting turn shows calm waiting copy without false 已完成 stamp");
  assert.ok(t1Chunk.includes("已挂后台跑 go test -race"), "stage broadcast reply stays visible below expanded CoT");

  // Worker truly finishes: waiting -> idle (no new messages) -> syncWorkerDrawerMeta triggers _redraw and auto-folds t1!
  E.T.setWorkerStatus("idle");
  E.T.syncWorkerDrawerMeta();
  E.drainMicrotasks();
  assert.equal(redraws, 1, "syncWorkerDrawerMeta queues redraw when worker flips waiting -> idle");
  const htmlDone = wd.innerHTML;
  const t1Done = htmlDone.slice(htmlDone.indexOf('data-turn-id="t1"'));
  assert.ok(t1Done.includes('class="tl-capsule is-done" data-capsule="t1"') && !t1Done.includes("is-expanded"), "waiting -> idle auto-folds CoT cleanly");
  assert.ok(t1Done.includes(">读 35 个文件、运行 8 条命令、改 4 个文件<") && !t1Done.includes("已完成 ·"), "concise summary drops redundant 已完成 prefix and fits 390px cleanly: " + t1Done);
}

console.log("ALL_IOS_WD_FLUID_LOAD_AND_FOLLOWUP_CONTRACTS_OK");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("iOS worker drawer fluid load & followup contract test failed: %v\n%s", err, out)
	}
}
