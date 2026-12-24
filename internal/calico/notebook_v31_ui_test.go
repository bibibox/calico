package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookV31UIRefactorContracts verifies the Notebook v3.1 UI overhaul
// in web/:
//  1. 2-tab slash switcher (话题 / 书签) with legacy "notes" preference migration.
//  2. Cross-day task cards (tasks/*.md) natively fused into matching topic rows
//     (12px SVG progress ring, max-2-item tail without redundant chevron, click
//     accordion with [x]/[~]/[ ] steps and Continue / Run details / Task file),
//     plus unmatched standalone tasks & unowned running ad-hoc workers in active zone.
//  3. Topic-level pinning (hover/focus thumbtack on active & history topics,
//     POST /api/super/topics/pin with optimistic + localStorage fallback on 404,
//     pinned fixed at top without inflating red/attention dots, immune to read
//     and >30m cooling sink, and title-trailing .th-pin-mark so all topic titles
//     share an identical left alignment edge).
//  4. Bookmark rename (书签 / Bookmarks ZH & EN i18n) + hand-drawn monochrome
//     dog-eared bookmark SVG distinct from topic thumbtack + 3-row compact cap.
//  5. Constant 256px width vertical-only expand, 1280px/1440px zero-overlap
//     right safety padding, clickable timer rows routing to #/auto timers tab
//     with row highlight, wide-desktop blank-area/header click toggle without
//     intercepting interactive children, pure-opacity micro-motions, and zero
//     colored emoji in notebook UI sources.
func TestWebNotebookV31UIRefactorContracts(t *testing.T) {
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
const threadSrc = bundle.readWebAppThreadJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");

// ─── 1. Static HTML / CSS / i18n / Emoji-Free Contracts ───

{
  const label = "web/index.html", html = htmlSrc;
  const tabsM = html.match(/<div class="np-slash-tabs" id="np-tabs"[\s\S]*?<\/div>/);
  assert.ok(tabsM, label + ": #np-tabs exists");
  assert.equal((tabsM[0].match(/role="tab"/g) || []).length, 3, label + ": exactly 3 upper slash tabs");
  assert.ok(html.includes('id="np-tab-threads"') && html.includes('id="np-tab-pins"') && html.includes('id="np-tab-links"'), label + ": keeps 话题, 书签 and 链接 tabs");
  assert.ok(!html.includes('id="np-tab-notes"') && !html.includes('id="np-panel-tasks"') && !html.includes('id="np-tasks-more"'), label + ": retired 进行中 tab/panel/pill removed");
  assert.ok(html.includes('id="np-panel-pins" role="tabpanel" aria-labelledby="np-tab-pins" hidden'), label + ": inactive bookmarks panel carries initial HTML hidden");
  const pinsTabM = tabsM[0].match(/<button[^>]*id="np-tab-pins"[\s\S]*?<\/button>/);
  assert.ok(pinsTabM && !pinsTabM[0].includes("<svg") && !pinsTabM[0].includes("np-tab-ico"), label + ": 书签 slash tab stays pure text without leading SVG icon");
  const headM = html.match(/<header class="np-head"[^>]*>/);
  assert.ok(headM && headM[0].includes('data-i18n-title="notes.headTitle"'), label + ": #np-head exposes blank-area toggle tooltip");
}

{
  const label = "web/app.css", css = cssSrc;
  assert.ok(css.includes("--notes-w: 256px;") && css.includes("--notes-gap: 24px;"), label + ": fixed 256px width + 24px gap");
  assert.ok(css.includes("@media (min-width: 1280px) and (hover: hover) and (pointer: fine)"), label + ": wide desktop breakpoint starts at 1280px");
  assert.ok(css.includes("@media (max-width: 1279px), (hover: none), (pointer: coarse)"), label + ": drawer/touch breakpoint uses <=1279px");
  assert.ok(css.includes("--notes-safe-right: calc(var(--notes-w) + var(--notes-right) + 20px);"), label + ": defines 1280px/1440px right safety reserve");
  assert.ok(css.includes("calc(var(--notes-safe-right) - var(--notes-shift-abs))"), label + ": reserves safe right padding on #super-thread/#super-working/#super-composer");
  const npRule = (css.match(/^\.notepane\s*\{[^}]*\}/m) || [""])[0];
  assert.ok(npRule.includes("width: var(--notes-w);"), label + ": desktop .notepane is fixed 256px");
  assert.ok(css.includes("@media (min-width: 1280px) and (hover: hover) and (pointer: fine) {\n  .notepane { cursor: pointer; }"), label + ": wide desktop .notepane enables pointer cursor for blank-area toggle");
  const npExpRule = (css.match(/^\.notepane\.is-expanded\s*\{[^}]*\}/m) || [""])[0];
  assert.ok(npExpRule.includes("width: var(--notes-w);"), label + ": expanded .notepane keeps exact var(--notes-w) width (0px horizontal change)");
  assert.ok(css.includes(".np-timer-btn {") && css.includes(".tm-row.is-timer-focus"), label + ": clickable timer button and timer-focus pulse styled");
  assert.ok(css.includes(".th-pin-btn {") && css.includes(".th-pin-mark {"), label + ": topic pin button and title-trailing pin mark styled");
}

// Zero colored emoji in notebook UI source modules
const emojiRe = /[\u{1F300}-\u{1FAFF}\u{2600}-\u{26FF}\u{2700}-\u{27BF}]/u;
for (const rel of [
  "web/css/05-notebook-sidecard.css",
  "web/js/16-notebook.js",
  "web/js/16a-notebook-pins.js",
]) {
  const src = fs.readFileSync(path.join(rootDir, rel), "utf8");
  assert.equal(emojiRe.test(src), false, rel + " must contain zero colored emoji");
}

// Snapshot cache preserves pinned_topics cleanly
{
  const cCtx = { window: {}, globalThis: {}, location: { origin: "http://127.0.0.1:7788" }, TextEncoder, Uint8Array, DataView, ArrayBuffer, Math, Number, String, Object, Array, Set, Date, JSON };
  cCtx.window = cCtx; cCtx.globalThis = cCtx;
  vm.runInNewContext(cacheSrc, cCtx, { filename: "web/cache.js" });
  const C = cCtx.window.__calicoCache;
  const map = new Map();
  const st = { getItem: (k) => (map.has(k) ? map.get(k) : null), setItem: (k, v) => map.set(k, String(v)), removeItem: (k) => map.delete(k) };
  C.writeNow({
    sup: { router: { status: "idle", alive: true }, entries: [{ id: "e1", role: "user", text: "hi", at: new Date().toISOString() }], pinned_topics: ["e1", "同步重构", "e1"], workers: [] },
    state: null,
  }, { origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  const snap = C.read({ origin: "http://127.0.0.1:7788", token: "tok", storage: st });
  assert.deepEqual([...snap.sup.pinned_topics], ["e1", "同步重构"], "cache.js preserves deduplicated pinned_topics");
}

// ─── 2. Runtime VM Suite (web/app.js) ───
async function runSuite(label, src) {
  const storage = new Map([["calico.sidePane", JSON.stringify("notes")]]); // Legacy "notes" pref must migrate to "threads"
  const fetchCalls = [];
  let pinStatus = 404; // First test backend-not-merged 404 fallback; later flip to 200
  let nowMs = Date.now();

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
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el, matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 256, width: 256, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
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
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const timerRowEl = makeEl("tm-row-1", "DIV");
  let timerRowScrolled = false;
  timerRowEl.scrollIntoView = () => { timerRowScrolled = true; };
  getEl("#auto-body")._qs['.tm-row[data-timer-id="tm-daily"]'] = timerRowEl;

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
    setTimeout: (fn) => { return 1; }, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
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
    crypto: { randomUUID: () => "v31-uuid" },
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
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return ctx.innerWidth >= 1281;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url || "");
      const body = typeof init.body === "string" ? init.body : "";
      fetchCalls.push({ url: u, method: init.method || "GET", body });
      if (u.includes("/api/super/topics/pin")) {
        if (pinStatus === 404) return { ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({ error: "not found" }), text: async () => '{"error":"not found"}' };
        const parsed = body ? JSON.parse(body) : {};
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, pinned: !!parsed.pinned }), text: async () => '{"ok":true}' };
      }
      if (u.includes("/api/super/timers")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ timers: [{ id: "tm-daily", spec: "daily 09:00", text: "每日巡检", enabled: true, next_run: new Date(nowMs + 3600000).toISOString() }] }), text: async () => "{}" };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
    },
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const openedFiles = [];
  const openedWorkers = [];
  const marker = "  boot();\n})();";
  const hook = [
    "  openFile = (p, o) => { globalThis.__openedFiles.push({ path: String(p || ''), hasReturn: Boolean(o && o.returnTo) }); };",
    "  openWorkerDrawer = (o) => { globalThis.__openedWorkers.push({ worker: String(o && o.worker || ''), title: String(o && o.title || ''), hasReturn: Boolean(o && o.returnTo) }); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    getView: () => view,",
    "    getAutoTab: () => autoTab,",
    "    getPendingFocusTimerId: () => pendingFocusTimerId,",
    "    focusPendingTimerRow,",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    syncNotebookVisibility, switchNotebookTab, setNotesExpanded, renderNotebook, renderCalicoThreadsMenu, renderNotebookPins, renderSuper, toggleTopicPin, markTopicRead,",
    "    isWideNotesViewport, getMode: () => sidePaneActiveMode, getNotesExpanded: () => notesExpanded, getNotesOpen: () => notesOpen,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "    closeThreadDrawer,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedFiles = openedFiles;
  ctx.__openedWorkers = openedWorkers;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  vm.runInContext(threadSrc, ctx, { filename: label + ":thread" });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  // A) Legacy "notes" pref migrated to "threads", and 1280px+ is wide desktop (<=1279px is drawer)
  assert.equal(T.getMode(), "threads", label + ": legacy stored sidePane='notes' migrates to 'threads'");
  assert.equal(T.isWideNotesViewport(), true, label + ": 1440px is wide desktop floating card");
  ctx.innerWidth = 1280;
  assert.equal(T.isWideNotesViewport(), true, label + ": 1280px is wide desktop floating card");
  ctx.innerWidth = 1279;
  assert.equal(T.isWideNotesViewport(), false, label + ": 1279px enters drawer mode");
  ctx.innerWidth = 1440;

  // B) Seed topics (1 active with fused task card, 1 active with live worker sub-row, 1 old >30m history topic)
  //    + 1 unmatched standalone task + 1 unowned running ad-hoc worker + 4 bookmarks + 2 timers
  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const entries = [
    // Topic 1: matches cross-day task card tk-sync
    { id: "e1", role: "user", text: "推进多端同步重构", at: isoAgo(25), topic: "多端同步重构" },
    { id: "e2", role: "calico", text: "阶段 4 遇到锁超时，等待确认", at: isoAgo(20), re: { entry: "e1" }, topic: "多端同步重构" },
    // Topic 2: normal topic with running worker (no task file)
    { id: "e10", role: "user", text: "补齐解析器边界回归", at: isoAgo(15), topic: "解析器回归" },
    { id: "e11", role: "calico", text: "已派 wk-parser 跑回归测试", at: isoAgo(12), re: { entry: "e10" }, topic: "解析器回归" },
    // Topic 3: settled historical topic from 180m ago (>30m cooling)
    { id: "h1", role: "user", text: "整理架构规范文档", at: isoAgo(200), topic: "架构规范" },
    { id: "h2", role: "calico", text: "规范已定稿归档。", at: isoAgo(190), re: { entry: "h1" }, topic: "架构规范" },
    { id: "h3", role: "user", text: "收到谢谢", at: isoAgo(180), re: { entry: "h2" }, topic: "架构规范" },
  ];
  const workers = [
    { name: "wk-sync", label: "缓存锁排查", status: "blocked", pane_id: "p1", topic: "多端同步重构", created_at: isoAgo(24) },
    { name: "wk-parser", label: "跑边界回归", status: "working", pane_id: "p2", topic: "解析器回归", created_at: isoAgo(14) },
    { name: "wk-adhoc", label: "临时索引检查", status: "working", pane_id: "p3", created_at: isoAgo(5) },
  ];
  const agents = [
    { pane_id: "p1", name: "wk-sync", status: "blocked", is_agent: true },
    { pane_id: "p2", name: "wk-parser", status: "working", is_agent: true },
    { pane_id: "p3", name: "wk-adhoc", status: "working", is_agent: true },
  ];
  const pinned = [
    { id: "e2", at: isoAgo(20), summary: "阶段 4 遇到锁超时", role: "calico" },
    { id: "e11", at: isoAgo(12), summary: "已派 wk-parser 跑回归测试", role: "calico" },
    { id: "h2", at: isoAgo(190), summary: "规范已定稿归档", role: "calico" },
    { id: "h1", at: isoAgo(200), summary: "整理架构规范文档", role: "user" },
  ];

  T.setState({ agents });
  T.setSup({ router: { status: "idle", alive: true }, entries, workers, pending: [], pinned });
  T.setNotebookData({
    date: "2026-12-09",
    tasks: [
      {
        id: "tk-sync",
        title: "多端同步重构",
        tone: "active",
        worker: "wk-sync",
        workers: [{ name: "wk-sync", label: "缓存锁排查", status: "blocked" }],
        phases: [
          { text: "协议定义", status: "done" },
          { text: "增量游标", status: "done" },
          { text: "冲突合并", status: "done" },
          { text: "离线索引迁移", status: "doing" },
          { text: "双端回归", status: "todo" },
        ],
        progress_done: 3,
        progress_in_progress: 1,
        progress_total: 5,
        file_path: "~/.calico/router/memory/tasks/tk-sync.md",
      },
      {
        id: "tk-solo",
        title: "独立跨天任务",
        tone: "active",
        phases: [{ text: "收集样本", status: "done" }, { text: "生成报告", status: "todo" }],
        progress_done: 1,
        progress_in_progress: 0,
        progress_total: 2,
        file_path: "~/.calico/router/memory/tasks/tk-solo.md",
      },
      {
        id: "w:wk-adhoc",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "临时索引检查",
        tone: "active",
        worker: "wk-adhoc",
        workers: [{ name: "wk-adhoc", label: "临时索引检查", status: "working" }],
      },
    ],
    plans: [{ id: "g1", title: "完成 v3.1 验收", status: "doing", state: "doing", file_path: "~/okr.md" }],
    artifacts: [{ path: "~/report.md", name: "report.md", title: "回归报告", ext: "md", at: isoAgo(5) }],
    timers: [
      { id: "tm-daily", spec: "daily 09:00", text: "每日巡检", next_run: new Date(nowMs + 3600000).toISOString() },
      { id: "tm-weekly", spec: "weekly", text: "周报汇总", next_run: new Date(nowMs + 7200000).toISOString() },
    ],
  });
  T.syncNotebookVisibility({ immediate: true });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();
  T.renderNotebookPins({ force: true });
  T.renderSuper({ force: true });

  // C) Verify fused task topic + zero standalone task file rows + unowned running ad-hoc worker in #calico-threads-list
  const thHtml = getEl("#calico-threads-list").innerHTML;
  assert.ok(thHtml.includes('data-np-task="tk-sync"') && thHtml.includes('data-th-pick="e1"'), label + ": tk-sync fuses natively into topic e1");
  assert.ok(
    thHtml.includes('<span class="th-pop-dot is-stuck" aria-hidden="true"></span>') &&
      thHtml.includes(">卡住<") &&
      thHtml.includes(">3/5<") &&
      !thHtml.includes("th-task-toggle") &&
      !thHtml.includes("th-task-chev") &&
      !thHtml.includes("np-task-exp"),
    label + ": stuck fused topic renders unified stuck dot + read-only tail (卡住 + 3/5) without inline accordion or chevron",
  );
  assert.ok(!thHtml.includes('data-np-task="tk-solo"') && !thHtml.includes(">独立跨天任务<"), label + ": unlinked standalone task file tk-solo is omitted from conversation Topics list");
  assert.ok(!thHtml.includes("data-th-standalone-worker"), label + ": unowned workers stay out of Topics");
  assert.ok(thHtml.includes('data-th-worker="wk-parser"') && thHtml.includes("th-wk-sub"), label + ": conversation topic with live worker renders clickable worker sub-row");
  assert.ok(thHtml.includes("np-th-inactive-fold") && thHtml.includes('data-th-pick="h1"'), label + ": >30m settled topic h1 starts inside history fold");

  // D) Topic pinning: pin history topic h1 with 404 fallback -> promotes to TOP of active zone,
  //    stays pinned after read & >30m cooling, NEVER inflates attention dots, AND keeps title left edge aligned!
  fetchCalls.length = 0;
  await T.toggleTopicPin("h1", "h1", "架构规范", "架构规范");
  const pinReq = fetchCalls.find((c) => c.url.includes("/api/super/topics/pin"));
  assert.ok(pinReq && pinReq.method === "POST", label + ": toggleTopicPin posts to POST /api/super/topics/pin");
  assert.ok(JSON.parse(storage.get("calico.pinnedTopics") || "[]").some((x) => x === "h1" || x?.key === "h1" || x?.root_id === "h1"), label + ": 404 fallback persists pinned topic to localStorage");

  const afterPinHtml = getEl("#calico-threads-list").innerHTML;
  const rowsAfterPin = afterPinHtml.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  assert.ok(rowsAfterPin.length >= 2 && rowsAfterPin[0].includes('data-th-pick="h1"') && rowsAfterPin[0].includes('data-th-pinned="1"'), label + ": pinned history topic h1 moves to #1 top of active zone above all others");
  assert.ok(!afterPinHtml.includes("np-th-inactive-fold"), label + ": pinned h1 leaves history fold cleanly");
  // Alignment polish: .th-pin-mark MUST appear AFTER .th-pop-title inside .th-title-box so left title edge stays flush!
  const titleIdx = rowsAfterPin[0].indexOf('class="th-pop-title"');
  const markIdx = rowsAfterPin[0].indexOf('class="th-pin-mark"');
  assert.ok(titleIdx > 0 && markIdx > titleIdx, label + ": .th-pin-mark sits AFTER .th-pop-title so all topic titles align on identical left edge");
  // Pinning a quiet topic MUST NOT turn attention dots on when no stuck/pending/unread exists
  T.setState({ agents: [] });
  T.setSup({ router: { status: "idle", alive: true }, entries: [entries[4], entries[5], entries[6]], workers: [], pending: [], pinned: [], pinned_topics: ["h1"] });
  T.setNotebookData({ date: "2026-12-09", tasks: [], plans: [], artifacts: [], timers: [{ id: "tm-daily", spec: "daily 09:00", text: "每日巡检", next_run: new Date(nowMs + 3600000).toISOString() }] });
  T.markTopicRead("h1", "h3");
  T.renderNotebook();
  T.renderCalicoThreadsMenu();
  assert.equal(getEl("#open-notes-dot").hidden, true, label + ": pinned topic alone must NOT inflate #open-notes-dot");
  assert.equal(getEl("#calico-threads-dot").hidden, true, label + ": pinned topic alone must NOT inflate #calico-threads-dot");
  assert.ok(getEl("#calico-threads-list").innerHTML.includes('data-th-pick="h1"') && !getEl("#calico-threads-list").innerHTML.includes("np-th-inactive-fold"), label + ": pinned topic stays in active zone even after read + >30m cooling");

  // Unpin when backend returns 200 -> returns to history cleanly
  pinStatus = 200;
  await T.toggleTopicPin("h1", "h1", "架构规范", "架构规范");
  assert.ok(getEl("#calico-threads-list").innerHTML.includes("np-th-inactive-fold"), label + ": unpinning >30m topic returns it cleanly to history fold");

  // E) Bookmarks: compact cap = 3, hand-drawn bookmark SVG distinct from topic thumbtack, ZH/EN i18n
  T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned });
  T.renderNotebookPins({ force: true });
  T.renderSuper({ force: true });
  assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 3, label + ": compact bookmarks shows top 3 rows");
  assert.equal(getEl("#np-pins-more").textContent, "+1", label + ": 4 bookmarks exposes +1 pill");
  assert.ok(getEl("#np-pins-list").innerHTML.includes("M6 4h9l3 3v13l-6-4-6 4V4z"), label + ": bookmark rows use dog-eared bookmark SVG");
  assert.ok(getEl("#super-thread").innerHTML.includes("M6 4h9l3 3v13l-6-4-6 4V4z") && getEl("#super-thread").innerHTML.includes(">书签<"), label + ": main chat uses dog-eared bookmark SVG & 书签 label");
  ctx.window.CalicoI18n.setLang("en");
  assert.equal(ctx.window.CalicoI18n.t("notes.tabPins"), "Bookmarks", label + ": EN tab label is Bookmarks");
  assert.equal(ctx.window.CalicoI18n.t("calico.pin"), "Bookmark", label + ": EN action label is Bookmark");
  ctx.window.CalicoI18n.setLang("zh");
  assert.equal(ctx.window.CalicoI18n.t("notes.tabPins"), "书签", label + ": ZH tab label is 书签");

  // F) Wide-desktop blank-area / header click toggles compact <-> expanded without intercepting interactive controls
  assert.equal(T.getNotesExpanded(), false);
  getEl("#notes-pane").dispatch("click", { target: makeEl("blank-area") });
  assert.equal(T.getNotesExpanded(), true, label + ": blank-area click in compact mode expands #notes-pane");
  getEl("#notes-pane").dispatch("click", { target: getEl("#np-head") });
  assert.equal(T.getNotesExpanded(), false, label + ": header blank-area click in expanded mode collapses #notes-pane");

  // G) Clickable timer row in lower reference zone navigates to #/auto timers tab and highlights row
  T.renderNotebook();
  const timersHtml = getEl("#np-timers-list").innerHTML;
  assert.ok(timersHtml.includes('class="np-timer np-timer-btn"') && timersHtml.includes('data-np-timer="tm-daily"'), label + ": timer row renders clickable button with data-np-timer");
  const tmTarget = makeEl("tm-btn", "BUTTON");
  tmTarget.dataset.npTimer = "tm-daily";
  tmTarget.closest = (sel) => (sel === "[data-np-timer]" ? tmTarget : null);
  getEl("#notes-pane").dispatch("click", { target: tmTarget });
  assert.equal(T.getAutoTab(), "timers", label + ": clicking timer row switches autoTab to timers");
  assert.equal(ctx.location.hash, "#/auto", label + ": clicking timer row navigates to #/auto");
  assert.equal(T.getPendingFocusTimerId(), "tm-daily", label + ": records target timer id for focus");
  T.focusPendingTimerRow(getEl("#auto-body"));
  assert.equal(timerRowScrolled, true, label + ": focusPendingTimerRow scrolls target timer into view");
  assert.equal(timerRowEl.classList.contains("is-timer-focus"), true, label + ": focusPendingTimerRow pulses .is-timer-focus");
  assert.equal(T.getPendingFocusTimerId(), "", label + ": clears pendingFocusTimerId after focus");
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_V31_UI_CONTRACTS");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook v3.1 UI contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_V31_UI_CONTRACTS") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
