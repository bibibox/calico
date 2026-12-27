package calico

import (
	"path/filepath"
	"testing"
)

func TestWebIPadWorkerDrawerSmoothAnimAndZeroJumpContracts(t *testing.T) {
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
  // 1a) Tablet/iPad overlay drawer media block uses lightweight edge shadow (no heavy var(--shadow-lg), no backdrop-filter)
  const overlayMarker = "@media (max-width: 1280px), (hover: none), (pointer: coarse) {";
  const overlayIdx = src.indexOf(overlayMarker);
  assert.ok(overlayIdx >= 0, name + " must declare unified tablet/iPad overlay drawer media query");
  const mobileIdx = src.indexOf("@media (max-width: 760px) {", overlayIdx);
  assert.ok(mobileIdx > overlayIdx, name + " must declare mobile <=760px block after tablet overlay block");
  const tabletBlock = src.slice(overlayIdx, mobileIdx);

  assert.ok(!tabletBlock.includes("var(--shadow-lg)"), name + " tablet/iPad overlay drawer must not use heavy 48-54px blur var(--shadow-lg)");
  assert.ok(!tabletBlock.includes("backdrop-filter"), name + " tablet/iPad overlay drawer must never use expensive backdrop-filter");
  assert.ok(tabletBlock.includes("box-shadow: -2px 0 12px rgba(0, 0, 0, .08);"), name + " tablet/iPad overlay drawer must use lightweight static edge shadow in light mode");
  assert.ok(tabletBlock.includes("box-shadow: -2px 0 14px rgba(0, 0, 0, .34);"), name + " tablet/iPad overlay drawer must use lightweight static edge shadow in dark mode");

  // 1b) Coupled pure-GPU open & close transitions for drawer + scrim
  assert.ok(/\.side-drawer\.is-sheet-opening:not\(\.is-sheet-prep\)\s*\{[^}]*backface-visibility:\s*hidden;[^}]*transition:\s*transform 270ms cubic-bezier\(\.22, 1, \.36, 1\);/.test(tabletBlock),
    name + " tablet/iPad open curve must be 270ms cubic-bezier(.22, 1, .36, 1) with backface-visibility: hidden");
  assert.ok(/\.drawer-scrim\.is-scrim-opening:not\(\.is-scrim-prep\)\s*\{\s*transition:\s*opacity 250ms cubic-bezier\(\.22, 1, \.36, 1\);\s*\}/.test(tabletBlock),
    name + " tablet/iPad scrim open fade must be coupled 250ms cubic-bezier(.22, 1, .36, 1)");
  assert.ok(/\.side-drawer\.is-sheet-closing\s*\{[^}]*backface-visibility:\s*hidden;[^}]*pointer-events:\s*none;[^}]*transition:\s*transform var\(--sheet-dismiss-dur, 195ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);/.test(tabletBlock),
    name + " tablet/iPad close curve must use crisp exit transition with dynamic dismiss var hooks");
  assert.ok(/\.drawer-scrim\.is-scrim-closing\s*\{\s*pointer-events:\s*none;\s*transition:\s*opacity var\(--sheet-dismiss-dur, 190ms\) var\(--sheet-dismiss-ease, cubic-bezier\(\.36, 0, \.66, 1\)\);\s*\}/.test(tabletBlock),
    name + " tablet/iPad scrim close fade must use crisp exit transition with dynamic dismiss var hooks");

  // 1c) Ambient animation pausing during both open & close on tablet/iPad + anchor-name suspension on close
  assert.ok(tabletBlock.includes(".side-drawer.is-sheet-opening .thread-skel .sk")
    && tabletBlock.includes(".side-drawer.is-sheet-closing .thread-skel .sk")
    && tabletBlock.includes("animation-play-state: paused !important;"),
    name + " tablet/iPad overlay drawer must pause background and inner-drawer ambient animations during open and close");
  assert.ok(src.includes(".workerpane.is-sheet-closing .wd-more-btn { anchor-name: none; }"),
    name + " must suspend anchor-name on .wd-more-btn during overlay close");

  // 1d) Portrait (761-1000px) double-scrim suppression
  assert.ok(src.includes(".app.has-drawer > .side-scrim { opacity: 0 !important; transition: none !important; pointer-events: none !important; }"),
    name + " portrait iPad must suppress .side-scrim whenever an overlay drawer is active");

  // 1e) A->B worker switch gentle pure-GPU unit fade+lift (never animates/translates #wd-thread container itself)
  assert.ok(src.includes("@keyframes wd-switch-fade") && src.includes("@keyframes wd-switch-lift"),
    name + " must define wd-switch-fade and wd-switch-lift keyframes");
  assert.ok(/#wd-thread\.is-worker-swap\s+\[data-wd-reveal="fluid"\],\s*#wd-thread\.is-worker-swap\s+\[data-wd-reveal="crisp"\]\s*\{\s*animation:\s*wd-switch-lift 180ms cubic-bezier\(\.22, 1, \.36, 1\) var\(--wd-delay, 0ms\) both;\s*\}/.test(src),
    name + " #wd-thread.is-worker-swap units must run 180ms pure-GPU lift+fade without animating #wd-thread itself");
  assert.ok(/#wd-thread\.is-worker-swap > :not\(\.turn\):not\(\.earlier-row\):not\(\[data-wd-reveal\]\)\s*\{\s*animation:\s*wd-switch-fade 150ms cubic-bezier\(\.22, 1, \.36, 1\) both;\s*\}/.test(src),
    name + " #wd-thread.is-worker-swap fallback direct children must apply opacity fade without animating #wd-thread");

  // 1f) prefers-reduced-motion covers all new open/close/swap classes
  const rmIdx = src.indexOf("@media (prefers-reduced-motion: reduce)", mobileIdx);
  assert.ok(rmIdx >= 0, name + " must declare prefers-reduced-motion: reduce after drawer rules");
  const rmBlock = src.slice(rmIdx, rmIdx + 1200);
  for (const tok of [".side-drawer.is-sheet-closing", ".drawer-scrim.is-scrim-closing", "#wd-thread.is-worker-swap [data-wd-reveal]", "#wd-thread.is-worker-swap > *"]) {
    assert.ok(rmBlock.includes(tok), name + " prefers-reduced-motion must neutralize " + tok);
  }

  // 1g) iPadOS soft-keyboard anti-white-screen invariant preserved
  assert.ok(/@media \(min-width: 761px\)\s*\{\s*\.app\s*\{\s*position:\s*relative;\s*height:\s*100%;\s*grid-template-rows:\s*minmax\(0, 100%\);\s*overflow:\s*hidden;\s*overflow:\s*clip;/.test(src),
    name + " must preserve iPadOS soft-keyboard height: 100% + overflow: clip invariant");
}

// ─── 2. Static JS Contracts ───
{
  const name = "web/app.js", src = appSrc;
  for (const fn of [
    "function clearOverlaySheetClose(",
    "function playOverlaySheetClose(",
    "function clearWdSwitchFade(",
    "function triggerWdSwitchFade(",
    "function pinWdThreadBottomOnce(",
  ]) {
    assert.ok(src.includes(fn), name + " must declare hoisted " + fn);
  }
  assert.ok(src.includes('el.classList?.contains("is-sheet-closing")'), name + " isAnyMobileSheetAnimating must include is-sheet-closing");
  assert.ok(src.includes("if (!wdThreadEl || wdDrawer.hidden || isWdSheetPrepping()) return;"), name + " wdThreadEl scroll handler must ignore reset scroll events during is-sheet-prep");
}

// ─── 3. Runtime VM Harness Factory (Configurable iPad Viewport / Motion) ───
function createIPadEnv(opts) {
  const { width, height, coarse = true, hoverNone = true, reducedMotion = false } = opts;
  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  let nowMs = 1000;
  const timers = new Map();
  let timerSeq = 1;
  const byId = new Map();
  let nextTranscriptResp = { messages: [], earlier: 0 };
  const reflowReads = [];
  let trackReflow = false;

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _html = "", _text = "";
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
      title: "", href: "", className: "",
      scrollTop: 0, scrollLeft: 0, clientWidth: Math.min(620, width), clientHeight: height - 100,
      scrollWidth: Math.min(620, width),
      _sh: 2200, _ch: height - 100,
      dataset: {}, children: [], parentElement: null, isConnected: true,
      classList: makeClassList(),
      style: {
        setProperty: (k, v) => styles.set(k, String(v)),
        removeProperty: (k) => styles.delete(k),
        getPropertyValue: (k) => styles.get(k) || "",
        transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
      },
      get offsetWidth() { if (trackReflow) reflowReads.push("offW#" + id); return this.clientWidth; },
      get offsetHeight() { if (trackReflow) reflowReads.push("offH#" + id); return 60; },
      get scrollHeight() { if (trackReflow) reflowReads.push("scrH#" + id); return el._sh; },
      set scrollHeight(v) { el._sh = v; },
      get clientHeight() { if (trackReflow) reflowReads.push("cliH#" + id); return el._ch; },
      set clientHeight(v) { el._ch = v; },
      get innerHTML() { return _html; },
      set innerHTML(v) { _html = String(v); },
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
        return getEl(id + ":" + sel);
      },
      querySelectorAll: () => [],
      closest: () => null,
      contains: (n) => n === el,
      focus: () => {},
      blur: () => {},
      insertAdjacentHTML: (_pos, chunk) => { _html = String(chunk) + _html; },
      append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
      appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
      removeChild: (n) => { el.children = el.children.filter((x) => x !== n); return n; },
      getBoundingClientRect: () => {
        if (trackReflow) reflowReads.push("gBCR#" + id);
        return { top: 0, left: 0, right: width, bottom: height, width, height };
      },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const getEl = (sel) => {
    const key = String(sel || "");
    const id = key.startsWith("#") ? key.slice(1) : key;
    if (!byId.has(key)) byId.set(key, makeEl(id));
    return byId.get(key);
  };

  for (const id of [
    "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
    "side-scrim", "file-view", "file-scrim", "fv-body", "fv-title", "fv-path", "fv-return",
    "thread-drawer", "thread-scrim", "td-list", "td-body", "td-title", "td-meta", "td-workers", "td-return", "td-input", "td-send",
    "worker-drawer", "worker-scrim", "wd-viewer", "wd-thread", "wd-live", "wd-screen", "wd-log", "wd-jump",
    "wd-title", "wd-status", "wd-bar", "wd-summary", "wd-summary-text", "wd-return", "wd-gone", "wd-more-btn", "wd-more-menu",
    "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-hint", "wd-mode-seg",
    "notes-pane", "notes-scrim", "open-notes-btn", "np-body", "np-date", "np-tasks-list", "np-files-list", "np-timers-list",
  ]) {
    const el = getEl("#" + id);
    if (id === "file-view" || id === "thread-drawer" || id === "worker-drawer" || id === "wd-live" || id === "wd-jump" || id === "worker-scrim" || id === "thread-scrim" || id === "file-scrim") {
      el.hidden = true;
    }
  }
  getEl("#notes-pane").classList.add("is-hidden");
  getEl("#super-thread").parentElement = getEl("#v-calico");

  const noop = () => {};
  const matchMediaFn = (q) => {
    let matches = false;
    if (q === "(min-width: 1px)") matches = width >= 1;
    else if (q.includes("prefers-reduced-motion: reduce")) matches = reducedMotion;
    else if (q.includes("prefers-reduced-motion: no-preference")) matches = !reducedMotion;
    else if (q.includes("min-width: 1281px")) matches = width >= 1281 && !hoverNone && !coarse;
    else if (q.includes("pointer: coarse")) matches = coarse;
    else if (q.includes("pointer: fine")) matches = !coarse;
    else if (q.includes("hover: none")) matches = hoverNone;
    else if (q.includes("hover: hover")) matches = !hoverNone;
    else if (q.includes("max-width: 760px")) matches = width <= 760;
    else if (q.includes("max-width: 1000px")) matches = width <= 1000;
    else if (q.includes("min-width: 761px") && q.includes("max-width: 1000px")) matches = width >= 761 && width <= 1000;
    return { matches, addEventListener: noop, removeEventListener: noop };
  };

  const ctx = {
    console, AbortController,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, at: nowMs + ms, ms, kind: "timer" }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = timerSeq++; timers.set(id, { fn, at: nowMs + 16, ms: 16, kind: "raf" }); return id; },
    cancelAnimationFrame: (id) => { timers.delete(id); },
    performance: { now: () => nowMs },
    innerWidth: width, innerHeight: height, devicePixelRatio: 2,
    visualViewport: { height, width, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15", platform: "MacIntel", maxTouchPoints: 5, clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: matchMediaFn,
    CSS: { escape: (s) => String(s) },
    URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: { onbeforematch: null } },
    HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { constructor() { this.ls = new Map(); } addEventListener(t, fn) { this.ls.set(t, fn); } close() {} },
    getComputedStyle: () => ({ paddingTop: "8px", paddingBottom: "24px", paddingLeft: "10px", paddingRight: "10px", getPropertyValue: () => "" }),
    fetch: async (url) => {
      if (String(url).includes("/api/transcript")) {
        return { ok: true, json: async () => nextTranscriptResp, text: async () => JSON.stringify(nextTranscriptResp) };
      }
      return { ok: true, json: async () => ({}), text: async () => "{}" };
    },
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: makeEl("html", "HTML"),
      head: makeEl("head", "HEAD"),
      body: makeEl("body", "BODY"),
      activeElement: null,
      hidden: false,
      visibilityState: "visible",
      querySelector: (sel) => {
        if (sel === ".side-drawer.is-sheet-opening") {
          for (const id of ["#worker-drawer", "#thread-drawer", "#file-view"]) {
            const el = getEl(id);
            if (el.classList.contains("is-sheet-opening")) return el;
          }
          return null;
        }
        if (sel.includes(".in-active-thread")) return null;
        return getEl(sel);
      },
      querySelectorAll: () => [],
      createElement: (tag) => makeEl("", tag),
      addEventListener: noop, removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__ipadTest = {",
    "    setState: (s) => { state = s; },",
    "    setSup: (s) => { sup = s; },",
    "    setHist: (h) => { hist = h; },",
    "    setView: (v) => { view = v; },",
    "    quietOnboarding: () => { onb.loadState = \"fail\"; onb.fetchSeq += 1; },",
    "    keepThread, openWorkerDrawer, closeWorkerDrawer, setSideOverlayOpen,",
    "    isDesktopDrawerViewport, isOverlaySidebarViewport, isWdSheetPrepping, isWdSlidePending, isAnyMobileSheetAnimating,",
    "    getSideOverlayOpen: () => sideOverlayOpen,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  const T = ctx.__ipadTest;
  T.setView("calico");
  T.setState({ ok: true, machines: [{ id: "", name: "devbox", home: "/tmp", local: true, online: true }], agents: [], shells: [] });
  T.setSup({
    router: { alive: true, status: "idle", pane_id: "w1:p1", kind: "claude" },
    entries: [],
    workers: [
      { name: "wk-a", label: "Worker A", kind: "codex", cwd: "/tmp/work", ended: true, status: "idle" },
      { name: "wk-b", label: "Worker B", kind: "codex", cwd: "/tmp/work", ended: true, status: "idle" },
    ],
  });
  T.setHist([
    { id: "h-a", name: "wk-a", kind: "codex", session: "sa", cwd: "/tmp/work" },
    { id: "h-b", name: "wk-b", kind: "codex", session: "sb", cwd: "/tmp/work" },
  ]);
  T.quietOnboarding();

  const flushRAFs = () => {
    const batch = [];
    for (const [id, item] of [...timers.entries()]) {
      if (item.kind !== "raf") continue;
      timers.delete(id);
      batch.push(item);
    }
    nowMs += 16;
    for (const item of batch) item.fn();
    return batch.length;
  };
  const advanceTimers = (deltaMs) => {
    const target = nowMs + deltaMs;
    while (true) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (item.kind !== "timer") continue;
        if (item.at <= target && (!nextItem || item.at < nextItem.at)) {
          nextId = id;
          nextItem = item;
        }
      }
      if (!nextItem) break;
      timers.delete(nextId);
      nowMs = Math.max(nowMs, nextItem.at);
      nextItem.fn();
    }
    nowMs = target;
  };

  return {
    T, getEl, flushRAFs, advanceTimers,
    setNextTranscript: (r) => { nextTranscriptResp = r; },
    setTrackReflow: (on) => { trackReflow = on; reflowReads.length = 0; },
    getReflowReads: () => [...reflowReads],
    pendingTimersCount: (kind) => [...timers.values()].filter((x) => x.kind === kind).length,
  };
}

function makeMsgs(prefix, n) {
  const out = [];
  for (let i = 0; i < n; i++) {
    out.push({ role: "user", text: prefix + " prompt " + i });
    out.push({ role: "assistant", text: prefix + " response line " + i });
  }
  return out;
}

(async () => {
  // ─── Scenario 1: iPad 11" landscape (1194x834) open -> late-prep 1-frame yield -> smooth close (transitionend & failsafe) ───
  {
    const env = createIPadEnv({ width: 1194, height: 834, coarse: true, hoverNone: true });
    const { T, getEl, flushRAFs, advanceTimers } = env;
    const wd = getEl("#worker-drawer");
    const sc = getEl("#worker-scrim");
    const th = getEl("#wd-thread");
    assert.equal(T.isDesktopDrawerViewport(), false, "iPad 11\" landscape must use overlay drawer");

    // Pre-cache Worker A and Worker B
    const msgsA = makeMsgs("A", 14);
    const msgsB = makeMsgs("B", 14);
    T.keepThread("h:h-a", msgsA);
    T.keepThread("h:h-b", msgsB);
    env.setNextTranscript({ messages: msgsA, earlier: 0 });

    env.setTrackReflow(true);
    T.openWorkerDrawer({ worker: "wk-a" });
    assert.equal(env.getReflowReads().length, 0, "openWorkerDrawer on iPad 11\" must perform 0 forced reflows on open frame");
    env.setTrackReflow(false);

    assert.equal(wd.hidden, false, "drawer unhidden for Frame-0 offscreen prep");
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "Frame 0 holds .is-sheet-prep offscreen");
    assert.equal(wd.classList.contains("is-sheet-opening"), true, "Frame 0 adds .is-sheet-opening");
    assert.equal(sc.classList.contains("is-scrim-prep"), true, "scrim holds .is-scrim-prep");
    assert.equal(sc.classList.contains("is-scrim-opening"), true, "scrim adds .is-scrim-opening");
    assert.equal(T.isAnyMobileSheetAnimating(), true, "sheet reported as animating during prep");

    // Simulate Safari display:none->flex firing a scrollTop=0 scroll event while prepping
    th._trackedAtBottom = true;
    th.scrollTop = 0;
    th.dispatch("scroll");
    assert.equal(th._trackedAtBottom, true, "scroll event during is-sheet-prep must NOT flip _trackedAtBottom to false");

    // rAF #1 runs _onPrepFrame -> pins scrollTop once without arming mid-slide 120ms scroll-pin timers
    flushRAFs();
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "rAF #1 keeps .is-sheet-prep for paint");
    assert.equal(th.scrollTop, th._sh, "rAF #1 offscreen prep pins #wd-thread to bottom before slide");
    assert.equal(Boolean(th._scrollPin), false, "offscreen prep uses pinWdThreadBottomOnce (no mid-slide armThreadBottomPin timers)");

    // Simulate a late prep callback arriving between rAF #1 and rAF #2 (fast local transcript)
    let latePrepRan = 0;
    wd._onPrepFrame = () => { latePrepRan++; };
    flushRAFs(); // rAF #2 runs latePrep and yields 1 clean offscreen frame
    assert.equal(latePrepRan, 1, "rAF #2 executes late _onPrepFrame");
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "rAF #2 yields 1 clean frame after latePrep before releasing is-sheet-prep");

    flushRAFs(); // rAF #3 releases is-sheet-prep and starts GPU slide
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "rAF #3 releases .is-sheet-prep to start GPU slide");
    assert.equal(sc.classList.contains("is-scrim-prep"), false, "rAF #3 releases .is-scrim-prep in lockstep");
    assert.equal(wd.classList.contains("is-sheet-opening"), true, "drawer stays .is-sheet-opening during slide");

    // Settle open slide via transitionend
    wd.dispatch("transitionend", { propertyName: "transform" });
    sc.dispatch("transitionend", { propertyName: "opacity" });
    assert.equal(wd.classList.contains("is-sheet-opening"), false, "transitionend clears .is-sheet-opening");

    // Close Worker A: must stay visible with .is-sheet-closing / .is-scrim-closing until transform transitionend
    T.closeWorkerDrawer();
    assert.equal(wd.hidden, false, "overlay close must NOT snap-hide immediately");
    assert.equal(wd.classList.contains("is-sheet-closing"), true, "overlay close adds .is-sheet-closing");
    assert.equal(sc.classList.contains("is-scrim-closing"), true, "overlay close adds .is-scrim-closing");
    assert.equal(T.isAnyMobileSheetAnimating(), true, "isAnyMobileSheetAnimating must be true while closing");

    // Spurious non-transform transitionend must NOT prematurely hide drawer
    wd.dispatch("transitionend", { propertyName: "opacity" });
    assert.equal(wd.hidden, false, "non-transform transitionend must not hide drawer");

    // Genuine transform transitionend settles close cleanly
    wd.dispatch("transitionend", { propertyName: "transform" });
    assert.equal(wd.hidden, true, "transform transitionend hides drawer");
    assert.equal(sc.hidden, true, "transform transitionend hides scrim");
    assert.equal(wd.classList.contains("is-sheet-closing"), false, "close cleanup removes .is-sheet-closing");
    assert.equal(sc.classList.contains("is-scrim-closing"), false, "close cleanup removes .is-scrim-closing");

    // Close failsafe test: open again, settle, close without firing transitionend
    T.openWorkerDrawer({ worker: "wk-a" });
    flushRAFs(); flushRAFs();
    wd.dispatch("transitionend", { propertyName: "transform" });
    T.closeWorkerDrawer();
    advanceTimers(240);
    assert.equal(wd.hidden, false, "drawer remains visible at 240ms while 250ms close curve finishes");
    advanceTimers(70);
    assert.equal(wd.hidden, true, "300ms failsafe hides drawer if transitionend never fires");
  }

  // ─── Scenario 2: Mid-close reopen ({ resume: true }) + A->B cached switch (.is-worker-swap) ───
  {
    const env = createIPadEnv({ width: 1194, height: 834, coarse: true, hoverNone: true });
    const { T, getEl, flushRAFs, advanceTimers } = env;
    const wd = getEl("#worker-drawer");
    const sc = getEl("#worker-scrim");
    const th = getEl("#wd-thread");
    const msgsA = makeMsgs("A", 12);
    const msgsB = makeMsgs("B", 12);
    T.keepThread("h:h-a", msgsA);
    T.keepThread("h:h-b", msgsB);
    env.setNextTranscript({ messages: msgsA, earlier: 0 });

    T.openWorkerDrawer({ worker: "wk-a" });
    flushRAFs(); flushRAFs();
    wd.dispatch("transitionend", { propertyName: "transform" });
    sc.dispatch("transitionend", { propertyName: "opacity" });

    // Start closing, then 80ms later tap Worker A again (mid-close reopen)
    T.closeWorkerDrawer();
    advanceTimers(80);
    assert.equal(wd.hidden, false, "still sliding out at 80ms");
    assert.equal(wd.classList.contains("is-sheet-closing"), true, "closing active at 80ms");

    T.openWorkerDrawer({ worker: "wk-a" });
    assert.equal(wd.hidden, false, "mid-close reopen keeps drawer visible");
    assert.equal(wd.classList.contains("is-sheet-closing"), false, "mid-close reopen clears .is-sheet-closing");
    assert.equal(wd.classList.contains("is-sheet-opening"), true, "mid-close reopen adds .is-sheet-opening");
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "mid-close reopen skips .is-sheet-prep so drawer reverses smoothly from live compositor offset");

    // Settle reversal
    wd.dispatch("transitionend", { propertyName: "transform" });
    sc.dispatch("transitionend", { propertyName: "opacity" });
    advanceTimers(400);

    // Switch A -> cached B while drawer is already open: outer drawer stationary, #wd-thread plays 140ms swap fade
    env.setNextTranscript({ messages: msgsB, earlier: 0 });
    T.openWorkerDrawer({ worker: "wk-b" });
    assert.equal(wd.hidden, false, "A->B switch keeps outer drawer open");
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "A->B switch must NOT re-trigger .is-sheet-prep on outer drawer");
    assert.equal(wd.classList.contains("is-sheet-opening"), false, "A->B switch must NOT re-slide outer drawer");
    assert.equal(wd.classList.contains("is-sheet-closing"), false, "A->B switch must NOT close outer drawer");
    assert.equal(th.classList.contains("is-worker-swap"), true, "A->B cached switch triggers pure-GPU .is-worker-swap fade on #wd-thread");
    th.dispatch("animationend");
    assert.equal(th.classList.contains("is-worker-swap"), false, "animationend clears .is-worker-swap cleanly");
  }

  // ─── Scenario 3: iPad 11" portrait (834x1194) overlay sidebar open -> tap Worker ───
  {
    const env = createIPadEnv({ width: 834, height: 1194, coarse: true, hoverNone: true });
    const { T, getEl, flushRAFs } = env;
    const app = getEl("#app");
    const wd = getEl("#worker-drawer");
    const sc = getEl("#worker-scrim");
    assert.equal(T.isOverlaySidebarViewport(), true, "iPad 834px portrait uses overlay sidebar");

    T.setSideOverlayOpen(true);
    assert.equal(T.getSideOverlayOpen(), true, "overlay sidebar opened");
    assert.equal(app.classList.contains("side-overlay-open"), true, ".side-overlay-open set");

    T.keepThread("h:h-a", makeMsgs("A", 10));
    T.openWorkerDrawer({ worker: "wk-a" });
    assert.equal(T.getSideOverlayOpen(), false, "opening worker closes portrait overlay sidebar cleanly");
    assert.equal(app.classList.contains("side-overlay-open"), false, ".side-overlay-open removed");
    assert.equal(sc.classList.contains("is-scrim-hold"), true, "scrim hands off seamlessly via .is-scrim-hold (zero double-scrim flash)");
    assert.equal(sc.classList.contains("is-scrim-prep"), false, "scrim handoff avoids brightness-dip .is-scrim-prep");
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "drawer still primes offscreen via .is-sheet-prep for smooth slide-in");
    flushRAFs(); flushRAFs();
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "drawer releases .is-sheet-prep cleanly on portrait iPad");
    assert.equal(sc.classList.contains("is-scrim-hold"), false, "scrim releases .is-scrim-hold after 2 rAFs");
  }

  // ─── Scenario 4: iPad 13" touch (1366x1024) stays overlay with smooth open/close ───
  {
    const env = createIPadEnv({ width: 1366, height: 1024, coarse: true, hoverNone: true });
    const { T, getEl, flushRAFs } = env;
    const wd = getEl("#worker-drawer");
    const sc = getEl("#worker-scrim");
    assert.equal(T.isDesktopDrawerViewport(), false, "iPad 13\" touch (1366x1024) must stay in overlay drawer mode");
    T.keepThread("h:h-a", makeMsgs("A", 8));
    T.openWorkerDrawer({ worker: "wk-a" });
    assert.equal(wd.classList.contains("is-sheet-prep"), true, "iPad 13\" open uses two-phase GPU prep");
    assert.equal(wd.classList.contains("is-sheet-opening"), true, "iPad 13\" open adds .is-sheet-opening");
    flushRAFs(); flushRAFs();
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "iPad 13\" releases prep cleanly");
    T.closeWorkerDrawer();
    assert.equal(wd.hidden, false, "iPad 13\" close animates before hiding");
    assert.equal(wd.classList.contains("is-sheet-closing"), true, "iPad 13\" close uses .is-sheet-closing");
    assert.equal(sc.classList.contains("is-scrim-closing"), true, "iPad 13\" scrim uses .is-scrim-closing");
  }

  // ─── Scenario 5: prefers-reduced-motion: reduce bypasses animations and hides immediately ───
  {
    const env = createIPadEnv({ width: 1194, height: 834, coarse: true, hoverNone: true, reducedMotion: true });
    const { T, getEl } = env;
    const wd = getEl("#worker-drawer");
    const th = getEl("#wd-thread");
    T.keepThread("h:h-a", makeMsgs("A", 6));
    T.keepThread("h:h-b", makeMsgs("B", 6));
    T.openWorkerDrawer({ worker: "wk-a" });
    assert.equal(wd.classList.contains("is-sheet-prep"), false, "reduced-motion skips .is-sheet-prep");
    assert.equal(wd.classList.contains("is-sheet-opening"), false, "reduced-motion skips .is-sheet-opening");
    T.openWorkerDrawer({ worker: "wk-b" });
    assert.equal(th.classList.contains("is-worker-swap"), false, "reduced-motion skips .is-worker-swap");
    T.closeWorkerDrawer();
    assert.equal(wd.hidden, true, "reduced-motion hides drawer immediately without close wait");
    assert.equal(wd.classList.contains("is-sheet-closing"), false, "reduced-motion skips .is-sheet-closing");
  }

  console.log("ALL_IPAD_WORKER_DRAWER_ANIM_CONTRACTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Clean("../.."), script)
	if err != nil {
		t.Fatalf("iPad worker drawer animation contracts failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
