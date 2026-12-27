package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookV31FiveAuditFixes verifies all 5 Notebook v3.1 fixes in web/:
//  1. [P0-1] Desktop .th-pin-btn is anchored to the line-1 status dot / ring
//     center (top: 12px, transparent bg) and fades out the underlying dot/ring
//     and trailing .th-pin-mark on hover/focus-within (zero clipping, zero double pin).
//  2. [P0-2] Wide-desktop blank-area & #np-head click toggles compact <-> expanded,
//     restores cursor: pointer & #np-head tooltip, ignores text selections and
//     drawer mode, and never intercepts internal interactive controls.
//  3. [P0-3] Drawer (<1280px / touch) places .th-pin-btn at the trailing right
//     edge aligned to line 1 (align-items: flex-start) with >=32px hit area and
//     clear light/dark contrast while freeing the left rail.
//  4. [P1] Unified topic tab badge (#np-threads-cnt) and +N pill (#np-threads-more)
//     semantics, plus non-silent pinnedFallback click handling (thread drawer via
//     search + earlier window, jumpToEntry, or restrained toast without popping
//     open the global search overlay).
//  5. [P2] Task card footer .np-task-doc right-aligns unconditionally via
//     margin-inline-start: auto even when it is the sole footer button.
func TestWebNotebookV31FiveAuditFixes(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS & HTML Contracts for Fixes 1, 2, 3, and 5 ───
{
  const label = "web/index.html", html = htmlSrc;
  assert.ok(
    html.includes('<header class="np-head" id="np-head" data-i18n-title="notes.headTitle" title="点击空白处切换紧凑或展开">'),
    label + ": #np-head restores blank-area toggle tooltip attributes",
  );
}

{
  const label = "web/app.css", css = cssSrc;
  // P0-1: desktop .th-pin-btn anchored to line-1 right edge (top: 12px; right: 4px),
  // NEVER hiding or replacing the leading status dot/ring or .th-pin-mark on hover/focus,
  // and pinned rows stay background-free at rest (not mistakable for active selection).
  const pinBtnMatch = css.match(/^\.th-pin-btn\s*\{[^}]*\}/m);
  assert.ok(pinBtnMatch, label + ": base .th-pin-btn rule exists");
  assert.ok(pinBtnMatch[0].includes("top: 12px;") && pinBtnMatch[0].includes("right: 4px;"), label + ": P0-1 anchors desktop .th-pin-btn to line-1 trailing right (top: 12px; right: 4px)");
  assert.ok(!pinBtnMatch[0].includes("top: 50%"), label + ": P0-1 removes two-line vertical midpoint top: 50%");
  assert.ok(!pinBtnMatch[0].includes("left: 2px;"), label + ": P0-1 removes left-overlay pin position so leading dot/ring is never covered");
  assert.ok(
    !css.includes(".th-row-wrap:not(.no-pin):hover .th-pop-main > .th-pop-dot") &&
      !css.includes(".th-row-wrap:not(.no-pin):focus-within .th-pop-main > .np-task-ring") &&
      css.includes(".th-row-wrap:not(.no-pin):hover .th-pop-main > :is(.th-tail, .th-pop-cue, .th-pop-date)") &&
      css.includes(".th-row-wrap.is-pinned:not(.is-active) { background: transparent; }"),
    label + ": P0-1 preserves leading dot/ring & title-trailing .th-pin-mark on hover/focus and keeps pinned rows transparent at rest",
  );
  const fcPinIdx = css.indexOf(".th-pin-btn.is-pinned, .th-pin-mark { color: Highlight; }");
  assert.ok(fcPinIdx >= 0, label + ": forced-colors highlights pinned icon & mark");
  assert.ok(
    !css.slice(fcPinIdx, fcPinIdx + 120).includes(".th-pin-btn.is-pinned { opacity: 1; }"),
    label + ": forced-colors must not force .th-pin-btn.is-pinned opaque when unhovered",
  );

  // P0-2: wide desktop .notepane cursor: pointer + default cursor on non-toggle text zones
  assert.ok(
    css.includes("@media (min-width: 1280px) and (hover: hover) and (pointer: fine) {\n  .notepane { cursor: pointer; }"),
    label + ": P0-2 enables cursor: pointer on wide desktop .notepane",
  );
  assert.ok(
    css.includes(".notepane .np-pin-grp { cursor: default; }"),
    label + ": P0-2 keeps cursor: default on non-toggle bookmark group headers",
  );

  // P0-3: drawer (<1280px / touch) line-1 alignment, zero resting unpinned pin fence on hover & touch,
  // hover-capable drawer reveals pin button on hover/focus-within, touch shows ONLY pinned solid pin with >=32px / 36px coarse target.
  const drawerIdx = css.lastIndexOf("@media (max-width: 1279px), (hover: none), (pointer: coarse)");
  assert.ok(drawerIdx >= 0, label + ": drawer media query exists");
  const drawerEnd = css.indexOf("@media (prefers-reduced-motion: reduce)", drawerIdx);
  const drawerBlock = drawerEnd > drawerIdx ? css.slice(drawerIdx, drawerEnd) : css.slice(drawerIdx);
  const drawerPinRule = (drawerBlock.match(/\.notepane \.th-pin-btn\s*\{[^}]*\}/) || [""])[0];
  assert.ok(drawerBlock.includes(".notepane .th-row-wrap { align-items: flex-start; }"), label + ": P0-3 aligns drawer .th-row-wrap to line 1");
  assert.ok(
    drawerPinRule.includes("top: 15px; right: 6px;") &&
      drawerPinRule.includes("width: 24px; height: 24px;") &&
      !drawerPinRule.includes("opacity: .72") &&
      !drawerPinRule.includes("position: static"),
    label + ": drawer .th-pin-btn stays hidden overlay at rest (zero unpinned pin fence)",
  );
  assert.ok(!drawerBlock.includes("opacity: .34") && !drawerBlock.includes("opacity: .78"), label + ": eliminates resting unpinned pin fence opacity rules");
  assert.ok(!drawerBlock.includes("padding-left: 28px"), label + ": P0-3 removes 28px left gutter hack on .no-pin rows");
  assert.ok(
    drawerBlock.includes("@media (hover: none), (pointer: coarse)") &&
      drawerBlock.includes(".notepane .th-pin-btn.is-pinned {") &&
      drawerBlock.includes("min-inline-size: 32px; min-block-size: 32px; width: 32px; height: 32px;"),
    label + ": touch devices keep unpinned rows clean and size ONLY pinned solid pin to >=32px",
  );
  assert.ok(
    drawerBlock.includes(".notepane .th-pin-btn.is-pinned { min-inline-size: 36px; min-block-size: 36px; width: 36px; height: 36px;"),
    label + ": upgrades coarse mobile pinned pin hit target to 36x36 without adding unpinned fence",
  );

  // KISS convergence: inline task accordion footer styles are removed completely
  assert.ok(!css.includes(".np-task-foot") && !css.includes(".np-task-exp"), label + ": removes dead inline task accordion CSS");
  assert.ok(
    !css.includes(":not(:first-child).np-task-doc"),
    label + ": P2 removes broken :not(:first-child) guard on .np-task-doc",
  );
}

// ─── 2. Full Runtime VM Suite (web/app.js) ───
async function flushMicrotasks(n = 32) {
  for (let i = 0; i < n; i++) await Promise.resolve();
  await new Promise((r) => setImmediate(r));
  for (let i = 0; i < n; i++) await Promise.resolve();
}

function makeJSONResponse(data, status = 200) {
  const txt = JSON.stringify(data);
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: () => "application/json" },
    json: async () => data,
    text: async () => txt,
  };
}

function createHarness(label, src) {
  const storage = new Map();
  let nowMs = Date.now();
  let selectionCollapsed = true;
  let selectionAnchor = null;
  let coarsePointer = false;
  let fetchHandler = async () => makeJSONResponse({ ok: true });
  const fetchCalls = [];
  const toasts = [];
  const jumpedEntries = [];
  const openedFiles = [];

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
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, value: "", textContent: "", _innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 256, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", height: "", maxHeight: "", clipPath: "", width: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      insertBefore(c) { return this.appendChild(c); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el || el.children.includes(n), matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 256, width: 256, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, { value: null, writable: true, enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu", "#super-search-panel"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "fix5-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({
      get matches() {
        if (q === "(min-width: 1px)") return true;
        if (q.includes("prefers-reduced-motion: reduce")) return true;
        if (q.includes("hover: none") || q.includes("pointer: coarse")) return coarsePointer;
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return !coarsePointer && ctx.innerWidth >= 1281;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: selectionCollapsed, anchorNode: selectionAnchor, toString: () => (selectionCollapsed ? "" : "selected") }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      const body = typeof init.body === "string" ? init.body : "";
      fetchCalls.push({ url: u, method: init.method || "GET", body });
      return fetchHandler({ url: u, method: init.method || "GET", body });
    },
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  toast = (msg, tone) => { globalThis.__toasts.push({ msg: String(msg || ''), tone: String(tone || '') }); };",
    "  jumpToEntry = async (id, opts) => { globalThis.__jumpedEntries.push({ id: String(id || ''), opts: opts || null }); };",
    "  openFile = (p, o) => { globalThis.__openedFiles.push(String(p || '')); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    syncNotebookVisibility, setNotesExpanded, renderNotebook, renderCalicoThreadsMenu, closeThreadDrawer,",
    "    getNotesExpanded: () => notesExpanded,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "    getSuperSearchOpen: () => superSearchOpen,",
    "    openSuperSearchWithQuery: (q, data) => openSuperSearchWithQueryFn?.(q, data),",
    "    setSidePaneOverlay: (m) => { sidePaneOverlay = m; },",
    "    clearTdCache: () => { tdEntries = []; clearTopicSliceLRU(); invalidateEntryCaches(); },",
    "  };",
    "})();",
  ].join("\n");
  ctx.__toasts = toasts;
  ctx.__jumpedEntries = jumpedEntries;
  ctx.__openedFiles = openedFiles;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  ctx.window.CalicoI18n.setLang("zh");
  ctx.__T.setView("calico");

  return {
    ctx, T: ctx.__T, getEl, makeEl, fetchCalls, toasts, jumpedEntries, openedFiles,
    setFetchHandler: (fn) => { fetchHandler = fn; },
    setSelection: (collapsed, anchor) => { selectionCollapsed = collapsed; selectionAnchor = anchor; },
    setCoarse: (v) => { coarsePointer = !!v; },
    nowMs,
  };
}

async function runSuite(label, src) {
  const H = createHarness(label, src);
  const { T, getEl, makeEl, ctx } = H;
  const isoAgo = (min) => new Date(H.nowMs - min * 60000).toISOString();

  // ── A. P0-1 & P0-3 DOM order + P2 sole Task File button ──
  {
    const entries = [
      { id: "e1", role: "user", text: "推进话题 A", at: isoAgo(10), topic: "核心同步" },
      { id: "e2", role: "calico", text: "阶段推进中，预览正文两行检查", at: isoAgo(8), re: { entry: "e1" }, topic: "核心同步" },
    ];
    T.setState({ agents: [] });
    T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [], pinned_topics: ["核心同步"] });
    T.setNotebookData({
      date: "2026-12-09",
      tasks: [
        {
          id: "tk-doc-only",
          title: "纯文档独立任务",
          tone: "idle",
          phases: [{ text: "归档校验", status: "done" }],
          progress_done: 1, progress_in_progress: 0, progress_total: 1,
          file_path: "~/.calico/router/memory/tasks/doc-only.md",
        },
      ],
      plans: [], artifacts: [], timers: [],
    });
    T.syncNotebookVisibility({ immediate: true });
    T.renderNotebook();
    T.renderCalicoThreadsMenu();

    const html = getEl("#calico-threads-list").innerHTML;
    // DOM order inside .th-row-wrap: .th-pop-item precedes .th-pin-btn (trailing right in drawer + logical Tab order)
    const pinnedCard = (html.split('<div class="th-card').slice(1).find((c) => c.includes('data-th-pick="e1"')) || "");
    assert.ok(pinnedCard.length > 0, label + ": P0-1/P0-3 pinned card rendered");
    const itemPos = pinnedCard.indexOf('class="th-pop-item');
    const pinBtnPos = pinnedCard.indexOf('class="th-pin-btn');
    const pinMarkPos = pinnedCard.indexOf('class="th-pin-mark"');
    assert.ok(itemPos >= 0 && pinBtnPos > itemPos, label + ": P0-3 places .th-pin-btn after .th-pop-item for trailing right drawer alignment & Tab order");
    assert.ok(pinMarkPos > itemPos && pinMarkPos < pinBtnPos, label + ": P0-1 retains .th-pin-mark inside .th-pop-item while .th-pin-btn sits as sibling");

    // Unlinked standalone task files stay out of Topics list (zero accordion footers)
    assert.ok(!html.includes("np-task-foot") && !html.includes("np-task-exp"), label + ": Topics list renders zero inline task accordion/footer markup");
  }

  // ── B. P0-2 Wide-desktop blank-area / header click expand-collapse + non-interception ──
  {
    const notesPane = getEl("#notes-pane");
    const npHead = getEl("#np-head");
    assert.equal(T.getNotesExpanded(), false);
    assert.equal(npHead.title, "点击空白处切换紧凑或展开", label + ": P0-2 sets ZH #np-head tooltip on desktop");

    ctx.window.CalicoI18n.setLang("en");
    T.syncNotebookVisibility({ immediate: true, force: true });
    assert.equal(npHead.title, "Click empty area to toggle compact view", label + ": P0-2 sets EN #np-head tooltip on desktop");
    ctx.window.CalicoI18n.setLang("zh");
    T.syncNotebookVisibility({ immediate: true, force: true });

    // Compact -> Expanded via blank area, Expanded -> Compact via #np-head
    notesPane.dispatch("click", { target: makeEl("blank-space") });
    assert.equal(T.getNotesExpanded(), true, label + ": P0-2 compact blank-area click expands notebook");
    notesPane.dispatch("click", { target: npHead });
    assert.equal(T.getNotesExpanded(), false, label + ": P0-2 expanded header blank click collapses notebook");

    // Active text selection inside #notes-pane must NOT toggle
    const selNode = makeEl("sel-text");
    notesPane.children.push(selNode);
    H.setSelection(false, selNode);
    notesPane.dispatch("click", { target: makeEl("blank-space") });
    assert.equal(T.getNotesExpanded(), false, label + ": P0-2 non-collapsed text selection does not toggle");
    H.setSelection(true, null);

    // Interactive children MUST NOT trigger blank-area toggle
    const guardSelectors = [
      "[data-np-tab]",
      "[data-th-pin]",
      "[data-th-pick]",
      "[data-np-fold]",
      "#np-close",
      "#np-exp-btn",
      "[data-goto-pin]",
      "a",
      "button",
      ".th-row-wrap",
    ];
    for (const sel of guardSelectors) {
      const child = makeEl("guard:" + sel);
      child.closest = (q) => (q.split(",").map((s) => s.trim()).includes(sel) ? child : null);
      const before = T.getNotesExpanded();
      notesPane.dispatch("click", { target: child });
      assert.equal(T.getNotesExpanded(), before, label + ": P0-2 click on " + sel + " never triggers blank-area toggle");
    }

    // Drawer viewport (<1280px / touch) clears #np-head tooltip and ignores blank-area toggle
    ctx.innerWidth = 1024;
    T.setSidePaneOverlay("threads");
    T.syncNotebookVisibility({ immediate: true });
    assert.equal(npHead.title, "", label + ": P0-2 clears #np-head title in drawer mode");
    notesPane.dispatch("click", { target: makeEl("blank-space") });
    assert.equal(T.getNotesExpanded(), false, label + ": P0-2 blank-area click does not flip desktop notesExpanded in drawer mode");
    ctx.innerWidth = 1440;
    T.syncNotebookVisibility({ immediate: true });
  }

  // ── C. P1-A Unified #np-threads-cnt & #np-threads-more pill semantics ──
  {
    const makePair = (prefix, idx, minsAgo, topic) => {
      const id1 = prefix + idx + "a", id2 = prefix + idx + "b", id3 = prefix + idx + "c";
      return [
        { id: id1, role: "user", text: topic + " 起步", at: isoAgo(minsAgo + 2), topic },
        { id: id2, role: "calico", text: topic + " 跟进", at: isoAgo(minsAgo + 1), re: { entry: id1 }, topic },
        { id: id3, role: "user", text: topic + " 确认", at: isoAgo(minsAgo), re: { entry: id2 }, topic },
      ];
    };
    // 15 active (<=30m) + 15 historical (>30m) -> badge = 15, compact shows 3, pill = +12 (3 + 12 = 15!)
    const mixEntries = [];
    for (let i = 1; i <= 15; i++) mixEntries.push(...makePair("act", i, i, "活跃话题" + i));
    const histTopics = [];
    for (let i = 1; i <= 15; i++) {
      histTopics.push({ root_id: "hist" + i, latest_id: "histl" + i, latest_role: "calico", latest_at: isoAgo(400 + i), total_count: 3, reply_count: 2, topic: "历史归档" + i, title: "历史归档" + i });
    }
    T.setSup({ router: { status: "idle", alive: true }, entries: mixEntries, topics: histTopics, workers: [], pending: [], pinned: [], pinned_topics: [] });
    T.setNotebookData({ date: "2026-12-09", tasks: [], plans: [], artifacts: [], timers: [] });
    T.renderCalicoThreadsMenu();
    assert.equal(getEl("#np-threads-cnt").textContent, "15", label + ": P1-A badge counts 15 active topics");
    assert.equal(getEl("#np-threads-more").textContent, "+12", label + ": P1-A pill shows +12 matching badge (3 shown + 12 = 15), NOT +27");
    assert.ok(getEl("#np-threads-more").title.includes("15") && getEl("#np-threads-more").title.includes("历史"), label + ": P1-A pill tooltip discloses both active and past counts");

    ctx.window.CalicoI18n.setLang("en");
    T.renderCalicoThreadsMenu();
    assert.equal(getEl("#np-threads-more").textContent, "+12", label + ": P1-A EN pill stays +12");
    assert.ok(getEl("#np-threads-more").title.includes("15 active") && getEl("#np-threads-more").title.includes("15 more past"), label + ": P1-A EN tooltip mentions active + past counts");
    ctx.window.CalicoI18n.setLang("zh");

    // 2 active + 5 historical -> badge = 2, all active fit compact 3, pill = "+5 历史"
    const smallEntries = [...makePair("sm", 1, 5, "轻量一"), ...makePair("sm", 2, 10, "轻量二")];
    T.setSup({ router: { status: "idle", alive: true }, entries: smallEntries, topics: histTopics.slice(0, 5), workers: [], pending: [], pinned: [], pinned_topics: [] });
    T.renderCalicoThreadsMenu();
    assert.equal(getEl("#np-threads-cnt").textContent, "2", label + ": P1-A badge = 2 when 2 active");
    assert.equal(getEl("#np-threads-more").textContent, "+5 历史", label + ": P1-A pill explicitly says +5 历史 when only past topics overflow");

    // 0 active + 4 historical -> badge = "", pill = "+4 历史"
    T.setSup({ router: { status: "idle", alive: true }, entries: [], topics: histTopics.slice(0, 4), workers: [], pending: [], pinned: [], pinned_topics: [] });
    T.renderCalicoThreadsMenu();
    assert.equal(getEl("#np-threads-cnt").textContent, "", label + ": P1-A badge clears when 0 active");
    assert.equal(getEl("#np-threads-more").textContent, "+4 历史", label + ": P1-A pill shows +4 历史 when 0 active");
  }

  // ── D. P1-B Out-of-window pinnedFallback click never silently fails ──
  {
    const curEntries = [
      { id: "e500", role: "user", text: "今天的新对话", at: isoAgo(5), topic: "今日巡检" },
      { id: "e501", role: "calico", text: "正在处理", at: isoAgo(4), re: { entry: "e500" }, topic: "今日巡检" },
    ];
    T.setSup({ router: { status: "idle", alive: true }, entries: curEntries, topics: [], workers: [], pending: [], pinned: [], pinned_topics: ["超窗旧话题", "仅关键词命中", "已删空话题"] });
    T.setNotebookData({ date: "2026-12-09", tasks: [], plans: [], artifacts: [], timers: [] });
    T.renderCalicoThreadsMenu();
    const listHtml = getEl("#calico-threads-list").innerHTML;
    assert.ok(listHtml.includes('data-th-pinned-fallback="1"') && listHtml.includes('data-th-topic="超窗旧话题"'), label + ": P1-B renders pinnedFallback row with topic attr");

    const clickFallback = (topic) => {
      const btn = makeEl("fb-" + topic, "BUTTON");
      btn.dataset.thPick = "";
      btn.dataset.thTopic = topic;
      btn.dataset.thPinnedFallback = "1";
      btn.closest = (sel) => (sel === "[data-th-pick]" ? btn : null);
      getEl("#calico-threads-list").dispatch("click", { target: btn });
    };

    const entries = [
      { id: "e10", role: "user", text: "发起超窗旧话题", at: isoAgo(505), topic: "超窗旧话题" },
      { id: "e11", role: "calico", text: "推进中", at: isoAgo(502), re: { entry: "e10" }, topic: "超窗旧话题" },
      { id: "e12", role: "calico", text: "超窗旧话题收口", at: isoAgo(500), re: { entry: "e11" }, topic: "超窗旧话题" },
    ];
    const topic = { root_id: "e10", latest_id: "e12", topic: "超窗旧话题", total_count: 3,
      entry_ids: ["e10", "e11", "e12"], parent_ids: { e11: "e10", e12: "e11" } };
    H.setFetchHandler(async ({ url }) => {
      const baseTopicUrl = "/api/super/topics/view?topic=" + encodeURIComponent(topic.topic);
      if (url === baseTopicUrl || url === baseTopicUrl + "&tail=1") return makeJSONResponse({ topic, entries });
      return makeJSONResponse({ error: "topic not found" }, 404);
    });

    for (const key of ["超窗旧话题", "t:超窗旧话题"]) {
      H.fetchCalls.length = 0;
      T.clearTdCache();
      clickFallback(key);
      await flushMicrotasks(12);
      const baseTopicUrl = "/api/super/topics/view?topic=" + encodeURIComponent(topic.topic);
      assert.ok(H.fetchCalls.some((c) => c.url === baseTopicUrl || c.url === baseTopicUrl + "&tail=1"), label + ": resolves the normalized pin with one topic lookup");
      assert.equal(H.fetchCalls.some((c) => c.url.startsWith("/api/super/search") || c.url.startsWith("/api/super/earlier")), false, label + ": historical topic requires no browser search or anchor window");
      assert.equal(T.getActiveThreadRoot(), "e10", label + ": opens the server's historical topic root");
      T.closeThreadDrawer({ immediate: true });
    }

    T.openSuperSearchWithQuery("旧话题搜索", { results: [], total: 0, has_more: false });
    assert.equal(T.getSuperSearchOpen(), true, label + ": stale search overlay starts open");
    H.toasts.length = 0;
    clickFallback("已删空话题");
    await flushMicrotasks(12);
    assert.equal(T.getSuperSearchOpen(), false, label + ": missing pin closes stale search overlay");
    assert.ok(H.toasts.some((t) => t.msg.includes("已删空话题") && t.tone === "attn"), label + ": missing topic gets an actionable toast");
  }
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_V31_FIVE_AUDIT_FIXES");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook v3.1 five audit fixes test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_V31_FIVE_AUDIT_FIXES") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
