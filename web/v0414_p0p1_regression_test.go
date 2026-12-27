package web

import (
	"strings"
	"testing"
)

func TestV0414P0P1Regressions(t *testing.T) {
	t.Parallel()

	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webCSS = webBundle.readWebAppCSS(rootDir);
const webAppJS = webBundle.readWebInlinedAppJS(rootDir);
const webThreadJS = webBundle.readWebAppThreadJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

function extractRule(css, marker) {
  const idx = css.indexOf(marker);
  assert.ok(idx >= 0, "missing CSS marker: " + marker);
  const end = css.indexOf("}", idx);
  assert.ok(end > idx, "unterminated CSS block for: " + marker);
  return css.slice(idx, end + 1);
}

// ─── 1. CSS Contracts across web/app.css ───
for (const [label, css] of [["web/app.css", webCSS]]) {
  // P0-2: .ss-list must establish positioning context for offsetTop auto-paging
  const ssListRule = extractRule(css, ".ss-list {");
  assert.ok(ssListRule.includes("position: relative;"), label + ": .ss-list must declare position: relative");

  // P1-3: .pending-list and .cite-suggest must use var(--vh, 100dvh)
  const pendRule = extractRule(css, ".pending-list {");
  assert.ok(pendRule.includes("calc(var(--vh, 100dvh) * 0.46)"), label + ": .pending-list max-height must use var(--vh, 100dvh)");
  assert.ok(css.includes(".pending-list { max-height: min(380px, 48vh); max-height: min(380px, calc(var(--vh, 100dvh) * 0.48)); }"),
    label + ": coarse/mobile .pending-list max-height must use var(--vh, 100dvh)");
  const citeRule = extractRule(css, ".cite-suggest {");
  assert.ok(citeRule.includes("calc(var(--vh, 100dvh) * 0.42)"), label + ": .cite-suggest max-height must use var(--vh, 100dvh)");
  assert.ok(css.includes("max-height: min(332px, calc(var(--vh, 100dvh) * 0.46));"),
    label + ": coarse/mobile .cite-suggest max-height must use var(--vh, 100dvh)");

  // P1-5: 1-3 col Markdown tables reset td.is-num white-space: normal and ellipsis-clamp worker pills
  const numNormalCount = css.split('.md-table-card:is([data-cols="1"], [data-cols="2"], [data-cols="3"]) td.is-num').length - 1;
  assert.ok(numNormalCount >= 2, label + ": both <=760px and @container (max-width: 520px) must reset 1-3 col td.is-num");
  const wkCellIdx = css.indexOf(".md-table th a.worker-link > code.code-link,\n.md-table td a.worker-link > code.code-link {\n  display: inline-block;");
  assert.ok(wkCellIdx >= 0, label + ": .md-table worker pill must clamp with inline-block + max-inline-size + ellipsis");
  const wkCellBlock = css.slice(wkCellIdx, css.indexOf("}", wkCellIdx) + 1);
  assert.ok(wkCellBlock.includes("max-inline-size: 100%;") && wkCellBlock.includes("overflow: hidden;") && wkCellBlock.includes("text-overflow: ellipsis;"),
    label + ": .md-table worker pill block missing overflow/ellipsis rules");

  // P1-7: iOS standalone PWA safe-area top headers (Calico has no Peers modal)
  const sdHead = extractRule(css, ".sd-head, .fv-head, .td-head, .wd-head {");
  assert.ok(sdHead.includes("height: auto;") && sdHead.includes("min-height: calc(var(--head-h) + env(safe-area-inset-top));"),
    label + ": drawer headers must grow for safe-area-inset-top");
  const npHeadIdx = css.indexOf(".notepane .np-head {\n    height: auto;");
  assert.ok(npHeadIdx >= 0, label + ": overlay .notepane .np-head must use height: auto + safe-area-inset-top");
  const npHeadBlock = css.slice(npHeadIdx, css.indexOf("}", npHeadIdx) + 1);
  assert.ok(npHeadBlock.includes("min-height: calc(var(--head-h) + env(safe-area-inset-top));")
    && npHeadBlock.includes("env(safe-area-inset-top)"),
    label + ": overlay .notepane .np-head missing safe-area-inset-top");
}

// ─── 2. JS Source Contracts across web/app.js ───
for (const [label, src] of [["web/app.js", webAppJS + "\n" + webThreadJS]]) {
  // P1-2: retry unlock, root-migration awaitingRootLoad reset, smooth scroll renewal
  assert.ok(src.includes("if (!fetched || openSeq !== tdOpenSeq || loadSeq !== tdRootLoadSeq)"), label + ": P1-2 must unlock tdRootFetchTried on null/error");
  assert.ok(src.includes("tdOpenFocus.rootId = migrated;\n            tdOpenFocus.awaitingRootLoad = false;"), label + ": P1-2 must clear awaitingRootLoad on root migration");
  assert.ok(src.includes("if (tdSmoothScrolling || __S.tdOpenFocus?.scrolling)") || src.includes("if (tdSmoothScrolling || tdOpenFocus?.scrolling)"), label + ": P1-2 must renew tdProgScrollUntil during smooth scroll");

  // P1-4: thread drawer click forwarding & exclusion
  assert.ok(src.includes("[data-inline-attach], [data-inline-file-rm]"), label + ": P1-4 must forward inline attach/remove buttons");
  assert.ok(src.includes("video, .att-video-card, .rv-card, .md-table-card, .mine-ack-pop"), label + ": P1-4 must exclude rich cards/video from locate fallback");

  // P1-6: wide kt > 40, capture pointerdown on pickPop/dirPop, visualViewport popovers
  assert.ok(src.includes("ki > 40 || kt > 40 || (nextBaseH > 0 && appH < nextBaseH - 80)"), label + ": P1-6 wide nextIsKbOpen must include kt > 40");
  assert.ok(src.includes('document.addEventListener("pointerdown", (e) => {\n    if (pickOpen && !pickPop.contains(e.target)'), label + ": P1-6 pickPop must use capture pointerdown");
  assert.ok(src.includes('document.addEventListener("pointerdown", (e) => {\n    if (dirCtx && !dirPop.contains(e.target)'), label + ": P1-6 dirPop must use capture pointerdown");
  assert.ok(src.includes('window.visualViewport?.addEventListener("resize", repositionHubSwitch)'), label + ": P1-6 #hub-switch-pop must listen to visualViewport resize");
  assert.ok(src.includes('window.visualViewport?.addEventListener("resize", repositionSidePlugins)'), label + ": P1-6 #side-plugins-pop must listen to visualViewport resize");

  // P1-7: --vtop propagated to dialog elements
  assert.ok(src.includes('dst.setProperty("--vtop", vtop)'), label + ": P1-7 syncMobileOverlayInsets must sync --vtop on dialogs");

  // P1-8: #/prefs lazy panel error recovery
  assert.ok(src.includes('data-act="retry-prefs-panels"'), label + ": P1-8 must render retry button on prefs panels load error");

  // P1-9: anchorWin return origin backfill
  assert.ok(src.includes("? captureCalicoAnchor(originSc) : null;") && src.includes("if (originAnchor) originEntryId = originAnchor.anchorId;"), label + ": P1-9 must backfill originEntryId from captureCalicoAnchor");

  // P1-10: non-desktop file drawer dismiss + message-actions click-only (no 280ms hover auto-popup)
  assert.ok(src.includes("closeFilePane({ immediate: true });"), label + ": P1-10 must close file drawer on non-desktop jump");
  assert.equal(src.includes('b.addEventListener("pointerenter", enter)'), false,
    label + ": P1-10 message-actions must stay click-only without hover auto-popup");
}

// ─── 3. Behavioral Node VM Regression Tests (P0-1, P0-2, P0-3, P0-4, P1-1, P1-3) ───
function bootRuntime(appSrc) {
  let fakeNow = 1000;
  let timerSeq = 1;
  const timers = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, due: fakeNow + (Number(ms) || 0) });
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const advanceTimers = (ms) => {
    fakeNow += ms;
    while (true) {
      let next = null;
      for (const t of timers.values()) {
        if (t.due <= fakeNow && (!next || t.due < next.due || (t.due === next.due && t.id < next.id))) next = t;
      }
      if (!next) break;
      timers.delete(next.id);
      next.fn();
    }
  };

  function makeStyle() {
    const props = new Map();
    return {
      top: "", bottom: "", left: "", right: "", width: "", height: "", maxHeight: "", transform: "", opacity: "", colorScheme: "",
      setProperty(k, v) { props.set(k, String(v)); },
      removeProperty(k) { props.delete(k); },
      getPropertyValue(k) { return props.has(k) ? props.get(k) : ""; },
    };
  }
  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => c && set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
    };
  }
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id, tagName: tag.toUpperCase(), nodeType: 1,
      hidden: false, open: false, disabled: false,
      value: "", textContent: "", _innerHTML: "", _className: "", title: "", src: "", srcdoc: "",
      style: makeStyle(), dataset: {}, children: [],
      scrollTop: 0, scrollHeight: 1000, clientHeight: 400, offsetTop: 0, offsetParent: null, isConnected: true,
      naturalWidth: 800, naturalHeight: 600,
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); },
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(c) { if (c) { c.parentElement = el; el.children.push(c); } return c; },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      replaceChildren() { el.children = []; el._innerHTML = ""; },
      remove() {},
      showModal() { el.open = true; },
      close() { if (!el.open) return; el.open = false; el.dispatch("close"); },
      setPointerCapture() {},
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, stopImmediatePropagation() {}, ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      focus() {}, blur() {},
      closest() { return null; },
      matches() { return false; },
      contains(x) { return x === el || el.children.some((c) => c === x || c.contains?.(x)); },
      getBoundingClientRect() { return { top: 0, left: 0, right: 800, bottom: 600, width: 800, height: 600 }; },
      querySelector(sel) {
        if (el._q && el._q[sel]) return el._q[sel];
        if (sel && sel.startsWith("#") && !sel.includes(" ") && !sel.includes(".")) return getEl(sel);
        return null;
      },
      querySelectorAll(sel) {
        if (el._qa && el._qa[sel]) return el._qa[sel];
        return [];
      },
      scrollIntoView() { el._scrolledIntoView = (el._scrolledIntoView || 0) + 1; },
    };
    el.classList = makeClassList(el);
    return el;
  }

  const byId = new Map();
  const reg = (id, tag = "DIV") => { const el = makeEl(id, tag); byId.set(id, el); return el; };
  const getEl = (sel) => {
    const id = sel.replace(/^#/, "");
    if (!byId.has(id)) {
      const tag = /input$/i.test(id) ? "INPUT" : "DIV";
      byId.set(id, makeEl(id, tag));
    }
    return byId.get(id);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    f._q = {
      textarea: getEl(inputSel),
      ".send": getEl(formSel + " .send"),
      ".files": getEl(formSel + " .files"),
      ".attach": getEl(formSel + " .attach"),
      'input[type="file"]': getEl(formSel + " file"),
    };
  }

  const appEl = reg("app");
  const loginEl = reg("login"); loginEl.hidden = true;
  const superInput = reg("super-input", "TEXTAREA");
  const citePop = reg("cite-suggest"); citePop.hidden = true;
  const searchWrap = reg("super-search"); searchWrap.hidden = true;
  const searchCard = reg("super-search-card");
  const searchPanel = reg("super-search-panel"); searchPanel.hidden = true;
  const searchList = reg("super-search-list");
  const searchInput = reg("super-search-input", "INPUT");
  const fileView = reg("file-view"); fileView.hidden = true;
  const fvBody = reg("fv-body");
  const rvBody = reg("rv-body");
  const rvHtmlFrame = makeEl("", "IFRAME");
  rvHtmlFrame.classList.add("fv-html-sandbox");
  const rvVideoEl = makeEl("", "VIDEO");
  rvVideoEl.classList.add("att-video-el");
  const rvCsvStage = makeEl("", "DIV");
  rvCsvStage.classList.add("csv-stage");
  const tdDrawer = reg("thread-drawer"); tdDrawer.hidden = true;
  const tdList = reg("td-list");
  const tdBody = reg("td-body");
  const lb = reg("lightbox", "DIALOG");
  const lbStage = reg("lb-stage");
  const lbImg = reg("lb-img", "IMG");
  const lbSvg = reg("lb-svg"); lbSvg.hidden = true;
  const lbStatus = reg("lb-status"); lbStatus.hidden = true;
  const lbTitle = reg("lb-title");
  const lbMeta = reg("lb-meta");
  const lbZoomBtn = reg("lb-zoom", "BUTTON");
  const lbCloseBtn = reg("lb-close", "BUTTON");
  const lbPrevBtn = reg("lb-prev", "BUTTON");
  const lbNextBtn = reg("lb-next", "BUTTON");
  const lbOpenLink = reg("lb-open", "A");
  const lbDlLink = reg("lb-dl", "A");
  const prefsBody = reg("prefs-body");
  const notesPane = reg("notes-pane");
  const winListeners = new Map();
  const docListeners = new Map();
  const bodyEl = makeEl("", "BODY");
  const docEl = makeEl("", "HTML");
  const storeMap = new Map();
  const fetchCalls = [];

  const sandbox = {
    console, Math, Date, JSON, RegExp, Object, Array, Map, Set, Number, String, Boolean, Error, Promise, URL, URLSearchParams,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: fakeSetTimeout, clearTimeout: fakeClearTimeout, setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: (fn) => fakeSetTimeout(() => fn(fakeNow), 0), cancelAnimationFrame: fakeClearTimeout,
    performance: { now: () => fakeNow },
    innerWidth: 1440, innerHeight: 900,
    visualViewport: { width: 1440, height: 900, offsetTop: 0, offsetLeft: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", host: "127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", replace() {} },
    history: { state: null, pushState() {}, replaceState() {} },
    localStorage: { getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null), setItem: (k, v) => storeMap.set(k, String(v)), removeItem: (k) => storeMap.delete(k) },
    CSS: { escape: (s) => String(s) },
    HTMLDialogElement: function HTMLDialogElement() {},
    Event: function Event(t, o) { return { type: t, ...(o || {}) }; },
    CustomEvent: function CustomEvent(t, o) { return { type: t, detail: o?.detail }; },
    AbortController: typeof AbortController !== "undefined" ? AbortController : class { constructor() { this.signal = {}; } abort() {} },
    getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "", overflowY: "auto" }),
    scrollTo() {},
    dispatchEvent(e) { return sandbox.dispatchWindow(e?.type || "", e || {}); },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async (url) => {
      const u = String(url);
      fetchCalls.push(u);
      const item = { id: "e1", role: "user", text: "abc", at: "2026-12-16T00:00:00Z" };
      const payload = {
        date: "2026-12-16", tasks: [], plans: [], artifacts: [], timers: [],
        hits: [item], entries: [item], total: 50, has_more: true, next_cursor: "cur-1",
        results: [item], topics: [],
      };
      return {
        ok: true, status: 200,
        headers: { get: () => "application/json" },
        json: async () => payload,
        text: async () => JSON.stringify(payload),
      };
    },
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = winListeners.get(t); if (l) winListeners.set(t, l.filter((x) => x !== fn)); },
    dispatchWindow(t, ev = {}) {
      const e = { type: t, target: bodyEl, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...ev };
      for (const fn of [...(winListeners.get(t) || [])]) fn(e);
      return e;
    },
    document: {
      hidden: false, title: "Calico", readyState: "complete",
      documentElement: docEl, body: bodyEl, head: makeEl("", "HEAD"),
      activeElement: null,
      createElement: (tag) => makeEl("", tag),
      getElementById: (id) => getEl("#" + id),
      querySelector(sel) {
        if (sel === "#rv-body .fv-html-sandbox") return rvHtmlFrame;
        if (sel === ".rv-video .att-video-el") return rvVideoEl;
        if (sel === ".rv-container.is-csv .csv-stage") return rvCsvStage;
        if (sel === ".lb-img") return lbImg;
        if (sel === ".lb-svg") return lbSvg;
        if (sel === "dialog[open]" || sel.startsWith(".thumb[")) return null;
        return getEl(sel);
      },
      querySelectorAll(sel) {
        if (sel === "dialog") return [lb];
        return [];
      },
      addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = docListeners.get(t); if (l) docListeners.set(t, l.filter((x) => x !== fn)); },
    },
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  sandbox.self = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  const bootMarker = "\n  boot();\n})();";
  const bootIdx = appSrc.lastIndexOf(bootMarker);
  assert.ok(bootIdx > 0, "failed to locate trailing boot() in app.js");
  const patched = appSrc.slice(0, bootIdx) + "\n" + [
      "  window.__T = {",
      "    setSup: (s) => { sup = s; _topicInfoCache = null; },",
      "    getSup: () => sup,",
      "    setView: (v) => { view = v; },",
      "    computeReplyThreads,",
      "    closeThreadDrawer,",
      "    mountAppThreadIfRegistered,",
      "    setActiveThreadRoot: (r) => { activeThreadRoot = r; },",
      "    openLightbox,",
      "    getLbScale: () => lbScale,",
      "    getLbPtrsSize: () => ptrs.size,",
      "    getLbGesture: () => gesture,",
      "    syncVHConsumers,",
      "    renderDelimitedStage,",
      "    setLastVH: (v) => { lastVH = v; },",
      "    setNotesOpen: (v) => { notesOpen = v; },",
      "    setNotebookData: (d) => { notebookData = d; },",
      "    getNotebookData: () => notebookData,",
      "    setNotebookLastFetchedAt: (ts) => { _nbLastFetchedAt = ts; },",
      "    setNotebookLastRefreshSig: (s) => { notebookLastRefreshSig = s; },",
      "    getNotebookLastRefreshSig: () => notebookLastRefreshSig,",
      "    scheduleNotebookRefresh,",
      "    showLogin,",
      "    apiEtags,",
      "    setSuperSearchOpen: (v) => { superSearchOpen = v; },",
      "    setSearchScopeMode: (m) => { searchScopeMode = m; },",
      "    setCiteOpen: (items) => {",
      "      citeSuggestState.open = true;",
      "      citeSuggestState.items = items;",
      "      citeSuggestState.activeIdx = 0;",
      "    },",
      "    getCiteActiveIdx: () => citeSuggestState.activeIdx,",
      "  };",
    ].join("\n") + "\n})();\n";
  assert.ok(patched.includes("window.__T ="), "failed to instrument app.js");
  vm.runInContext(patched, ctx);
  const patchedThread = webThreadJS.replace(
    "  return __threadExport;\n};",
    "  Object.assign(window.__T, {\n" +
    "    setThreadDetail: (d) => { _threadTopicDetail = d; __S._topicInfoCache = null; },\n" +
    "    getThreadDetail: () => _threadTopicDetail,\n" +
    "  });\n  return __threadExport;\n};"
  );
  vm.runInContext(patchedThread, ctx, { filename: "web/app-thread.js" });
  sandbox.__T.mountAppThreadIfRegistered();
  Object.assign(sandbox.__T, { citePop, searchList, searchPanel, searchInput, searchBtn: getEl("#super-search-btn"), lb, lbStage, lbImg, rvHtmlFrame, rvVideoEl, rvCsvStage, fvBody, rvBody, bodyEl });
  return { T: sandbox.__T, sandbox, advanceTimers, fetchCalls, makeEl };
}

(async () => {
const { T, sandbox, advanceTimers, fetchCalls, makeEl } = bootRuntime(webAppJS);

// P0-1: computeReplyThreads merges detail as base + live worker_links/workers on top; closeThreadDrawer clears _threadTopicDetail
T.setSup({
  chat_revision: 7,
  topics: [{
    root_id: "e1", latest_id: "e2", total_count: 2, title: "Topic A",
    workers: ["w-live-new"],
    worker_links: { "w-live-new": { entry_id: "e2", structured: true } },
  }],
  threads: [],
});
T.setThreadDetail({
  revision: 7,
  topic: {
    root_id: "e1", latest_id: "e1", total_count: 2, title: "Topic A",
    workers: ["w-old-ended"],
    worker_links: { "w-old-ended": { entry_id: "e1", structured: true } },
  },
});
const info = T.computeReplyThreads([{ id: "e1", role: "user", text: "hi" }, { id: "e2", role: "calico", text: "ok" }]);
const th = info.allThreads.get("e1");
assert.ok(th.workers.includes("w-old-ended") && th.workers.includes("w-live-new"),
  "P0-1: computeReplyThreads must keep both historical and newly dispatched live workers: " + JSON.stringify(th.workers));
assert.ok(th.workerLinks["w-old-ended"] && th.workerLinks["w-live-new"],
  "P0-1: computeReplyThreads must merge historical + live workerLinks without dropping live worker");
T.setActiveThreadRoot("e1");
T.closeThreadDrawer({ immediate: true });
assert.equal(T.getThreadDetail(), null, "P0-1: closeThreadDrawer must clear _threadTopicDetail");

// P0-2: search list scroll triggers load-more using relative offsetTop even when offsetParent !== listEl
T.setView("calico");
T.searchBtn.dispatch("click");
T.setSearchScopeMode("mine");
T.searchInput.value = "abc";
T.searchInput.dispatch("input");
advanceTimers(300);
await new Promise((r) => setImmediate(r));
await new Promise((r) => setImmediate(r));
const moreEl = makeEl("", "BUTTON");
moreEl.offsetTop = 620;
moreEl.offsetParent = {}; // NOT searchList (simulates positioned ancestor before CSS layout)
T.searchList.offsetTop = 200; // so relative offset inside list is 420
T.searchList.scrollTop = 100;
T.searchList.clientHeight = 360; // 100 + 360 + 120 = 580 >= 420 -> should trigger!
T.searchList._q = { "[data-act=ss-load-more]": moreEl };
const beforeSearchFetch = fetchCalls.length;
T.searchList.dispatch("scroll");
assert.ok(fetchCalls.length > beforeSearchFetch, "P0-2: scrolling near bottom with offsetParent !== listEl must trigger loadMoreSearchResults");

// P0-3: Lightbox pointerup outside lbStage cleans ptrs via window listener; 2-finger pinch release resets gesture
T.openLightbox([{ url: "https://example.com/a.png" }], 0);
T.lbImg.hidden = false;
T.lbImg.src = "https://example.com/a.png";
T.lbStage.dispatch("pointerdown", { pointerId: 11, pointerType: "touch", button: 0, clientX: 100, clientY: 100, target: T.lbImg });
assert.equal(T.getLbPtrsSize(), 1, "P0-3: active pointer tracked");
// Release fires on window outside lbStage (no capture at 1x vertical drag)
sandbox.dispatchWindow("pointerup", { pointerId: 11, pointerType: "touch", clientX: 100, clientY: 180, target: T.bodyEl });
assert.equal(T.getLbPtrsSize(), 0, "P0-3: window pointerup must remove pointerId without leaking");
assert.equal(T.getLbGesture(), null, "P0-3: gesture cleared after window pointerup");
// 2-finger pinch -> lift 1 finger -> gesture resets to null
T.lbStage.dispatch("pointerdown", { pointerId: 21, pointerType: "touch", button: 0, clientX: 100, clientY: 100, target: T.lbImg });
T.lbStage.dispatch("pointerdown", { pointerId: 22, pointerType: "touch", button: 0, clientX: 200, clientY: 100, target: T.lbImg });
assert.equal(T.getLbGesture()?.kind, "pinch", "P0-3: two pointers enter pinch");
sandbox.dispatchWindow("pointerup", { pointerId: 21, pointerType: "touch", clientX: 100, clientY: 100, target: T.lbImg });
assert.equal(T.getLbGesture(), null, "P0-3: lifting 1 finger from 2-finger pinch must reset gesture");
sandbox.dispatchWindow("pointerup", { pointerId: 22, pointerType: "touch", clientX: 200, clientY: 100, target: T.lbImg });
assert.equal(T.getLbPtrsSize(), 0, "P0-3: lifting 2nd finger leaves ptrs empty");
// Opening again or closing clears any leaked pointers
T.lbStage.dispatch("pointerdown", { pointerId: 31, pointerType: "touch", button: 0, clientX: 50, clientY: 50, target: T.lbImg });
T.lb.close();
assert.equal(T.getLbPtrsSize(), 0, "P0-3: lightbox close must clear ptrs");
assert.equal(T.getLbGesture(), null, "P0-3: lightbox close must clear gesture");

// P0-4: syncVHConsumers sets --vh on Reading View .fv-html-sandbox, video, CSV, and #cite-suggest; renderDelimitedStage syncs on mount
T.setLastVH("742px");
T.bodyEl.classList.add("reading-file");
T.syncVHConsumers("742px");
assert.equal(T.rvHtmlFrame.style.getPropertyValue("--vh"), "742px", "P0-4: syncVHConsumers must set --vh on #rv-body .fv-html-sandbox");
assert.equal(T.rvVideoEl.style.getPropertyValue("--vh"), "742px", "P0-4: syncVHConsumers must set --vh on .rv-video .att-video-el");
assert.equal(T.rvCsvStage.style.getPropertyValue("--vh"), "742px", "P0-4: syncVHConsumers must set --vh on .rv-container.is-csv .csv-stage");
assert.equal(T.citePop.style.getPropertyValue("--vh"), "742px", "P1-3: syncVHConsumers must set --vh on #cite-suggest");
const mountedCsvStage = makeEl("", "DIV");
const csvBody = makeEl("", "DIV");
csvBody._q = { ".csv-stage": mountedCsvStage };
T.renderDelimitedStage("rv", { rawText: "a,b\n1,2\n", csvDelimiter: ",", viewMode: "table", csvPage: 0, path: "t.csv" }, csvBody, "");
assert.equal(mountedCsvStage.style.getPropertyValue("--vh"), "742px", "P0-4: renderDelimitedStage must immediately sync --vh on newly mounted .csv-stage");

// P1-1: notebook 2.5s dedupe window preserves real nbSig change & showLogin resets cache + etag
T.setView("calico");
T.setNotesOpen(true);
T.setNotebookData({ date: "2026-12-16", tasks: [] });
T.setNotebookLastRefreshSig("sig-1");
T.setNotebookLastFetchedAt(1000);
T.apiEtags.set("notebook", '"etag-1"');
const nbBefore = fetchCalls.filter((u) => u.includes("/api/super/notebook")).length;
// First call without sig change arms the 2.5s timer (inside 3s recent window)
T.scheduleNotebookRefresh("");
// Second call 200ms later carries a real sig change -> must NOT be dropped when timer fires!
advanceTimers(200);
T.scheduleNotebookRefresh("sig-2");
advanceTimers(2400);
const nbAfter = fetchCalls.filter((u) => u.includes("/api/super/notebook")).length;
assert.equal(nbAfter, nbBefore + 1, "P1-1: real nbSig change during 2.5s dedupe window must trigger loadNotebook");
T.showLogin();
assert.equal(T.getNotebookData(), null, "P1-1: showLogin must clear notebookData");
assert.equal(T.getNotebookLastRefreshSig(), "", "P1-1: showLogin must clear notebookLastRefreshSig");
assert.equal(T.apiEtags.has("notebook"), false, "P1-1: showLogin must clear notebook ETag");

// P1-3: #cite-suggest pointermove skips touch and does not call scrollIntoView on mouse hover
const opt0 = makeEl("cite-suggest-opt-0", "BUTTON"); opt0.dataset.citeIdx = "0"; opt0.closest = (s) => (s.includes("cite-suggest-item") ? opt0 : null);
const opt1 = makeEl("cite-suggest-opt-1", "BUTTON"); opt1.dataset.citeIdx = "1"; opt1.closest = (s) => (s.includes("cite-suggest-item") ? opt1 : null);
T.citePop._qa = { ".cite-suggest-item": [opt0, opt1] };
T.setCiteOpen([{ id: "e1", label: "A" }, { id: "e2", label: "B" }]);
T.citePop.dispatch("pointermove", { pointerType: "touch", target: opt1 });
assert.equal(T.getCiteActiveIdx(), 0, "P1-3: touch pointermove on #cite-suggest must not steal active item");
T.citePop.dispatch("pointermove", { pointerType: "mouse", target: opt1 });
assert.equal(T.getCiteActiveIdx(), 1, "P1-3: mouse pointermove updates active item");
assert.equal(opt1._scrolledIntoView || 0, 0, "P1-3: mouse pointermove must not call scrollIntoView");

console.log("ALL V0414 P0P1 REGRESSION TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runNodeScript(t, "..", script, ".")
	if err != nil {
		t.Fatalf("v0.4.14 P0/P1 regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL V0414 P0P1 REGRESSION TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
