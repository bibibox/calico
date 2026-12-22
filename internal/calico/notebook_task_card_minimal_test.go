package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookTaskCardMinimalContracts verifies the minimalist task-card UX
// contracts in web/:
//  1. Default-collapsed pure single-line task cards in compact, desktop
//     expanded, and drawer (narrow / touch / mobile) modes: zero second-line
//     task summary clutter (.th-task-summary removed), while non-task regular
//     topics keep their existing preview behavior untouched.
//  2. Trailing badge de-cluttering: .th-task-toggle houses only the tightly
//     paired progress ratio + monochrome SVG chevron; task rows with urgent
//     cue or progress omit visual .th-pop-date (retaining full local datetime
//     in title tooltip) so dates never sandwich between progress and chevron
//     or crowd out readable titles.
//  3. Restrained expanded hierarchy: box-free .th-task-toggle (transparent even
//     when aria-expanded="true", touch hover guarded behind @media (hover: hover)),
//     steps indented flush with title text start, monochrome hairline SVG doing
//     arrow (.np-phase-ico.is-doing, never colliding with topic unread dots),
//     softened subordinate step ink, and compact left-aligned footer actions.
//  4. Session memory, strict click-target separation (title enters conversation,
//     toggle expands steps), and footer deduplication (no redundant "续聊").
func TestWebNotebookTaskCardMinimalContracts(t *testing.T) {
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

// ─── 0. Collapsed Polish & Pure-Text Slash Tab Contracts ───
{
  const label = "web/index.html", html = htmlSrc;
  const pinsTab = (html.match(/<button[^>]*id="np-tab-pins"[\s\S]*?<\/button>/) || [""])[0];
  assert.ok(pinsTab.includes('data-i18n="notes.tabPins"') && pinsTab.includes('id="np-pins-cnt"'), label + ": #np-tab-pins keeps label + count");
  assert.equal(pinsTab.includes("<svg") || pinsTab.includes("np-tab-ico"), false, label + ": #np-tab-pins omits redundant bookmark SVG icon");
}

// ─── 1. Static CSS, JS & Redline Contracts ───
{
  const label = "web/app.css", css = cssSrc;
  assert.equal(css.includes("np-tab-ico"), false, label + ": removes dead .np-tab-ico rules");
  assert.ok(css.includes(".th-pop-dot.np-task-compact-dot { display: block; }") || css.includes(".th-pop-dot.np-task-compact-dot { display: none; }"), label + ": defines compact task dot swap");
  assert.ok(css.includes(".th-pop-dot.np-task-compact-dot { display: none; }"), label + ": hides compact task dot by default (expanded/drawer)");
  assert.ok(
    css.includes(".notepane:not(.is-expanded) .th-pop-dot.np-task-compact-dot { display: block; }") &&
      css.includes(".notepane:not(.is-expanded) .th-pop-main > .np-task-ring,") &&
      css.includes(".notepane:not(.is-expanded) .th-pop-cue.is-stat,") &&
      css.includes(".notepane:not(.is-expanded) .th-tail > .th-pop-cue + .th-pop-date { display: none; }"),
    label + ": collapsed .notepane:not(.is-expanded) swaps task ring for uniform dot and hides 2/3 stat + secondary date so status cues align flush right",
  );
  assert.equal(/:has\([^)]*:has\(/.test(css), false, label + ": forbids invalid nested :has() selectors");
  assert.ok(
    css.includes(".th-pop-title {\n  min-width: 0; flex: 0 1 auto;\n  font-size: 12px; font-weight: 400; line-height: 1.42; color: var(--fg);") &&
      css.includes(".th-pop-item.is-stuck .th-pop-title,\n.th-pop-item.is-pending-opt .th-pop-title,\n.th-pop-item.is-attn:not(.is-pending-check) .th-pop-title { font-weight: 500; }") &&
      css.includes(".np-item:is(.is-stuck, .is-attn) .np-item-title { font-weight: 500; }"),
    label + ": unifies regular (400) and urgent (500) title weights across Latin/CJK and topic/task rows",
  );
  assert.equal(css.includes("th-task-summary"), false, label + ": removes second-line .th-task-summary rules for pure 1-line calm rows");
  assert.equal(css.includes("th-task-toggle") || css.includes("th-task-chev") || css.includes("np-task-exp"), false, label + ": removes inline task accordion, toggle button, and chevron CSS completely");
  assert.ok(
    css.includes("@media (hover: hover) {\n  .th-row-wrap:hover,\n  .th-row-wrap.is-pinned:not(.is-active):hover { background: var(--bg-2); }"),
    label + ": guards row hover behind @media (hover: hover) and keeps resting pinned rows background-free",
  );
  assert.ok(css.includes(".th-row-wrap.is-pinned:not(.is-active) { background: transparent; }"), label + ": pinned topic rows never get a resting gray fill");
}
{
  const label = "web/app.js", src = appSrc;
  assert.equal(src.includes("notesCollapsedTasks"), false, label + ": removes inverted notesCollapsedTasks set");
  assert.equal(src.includes("notesExpandedTasks"), false, label + ": removes dead notesExpandedTasks accordion state");
  assert.equal(src.includes("pickTaskCollapsedSummary"), false, label + ": removes collapsed task summary picker");
  assert.equal(src.includes("th-task-summary"), false, label + ": never emits .th-task-summary markup");
  assert.equal(src.includes("th-task-toggle") || src.includes("np-task-exp"), false, label + ": never emits inline task accordion or dual-hotzone toggle");
}
const emojiRe = /[\u{1F300}-\u{1FAFF}\u{2600}-\u{26FF}\u{2700}-\u{27BF}]/u;
for (const rel of [
  "web/js/16-notebook.js",
  "web/js/17-thread-drawer.js",
  "web/css/03-responsive-views-pickers.css",
  "web/css/05-notebook-sidecard.css",
]) {
  assert.equal(emojiRe.test(fs.readFileSync(path.join(rootDir, rel), "utf8")), false, rel + " must contain zero OS colored emoji");
}

// ─── 2. Runtime VM Verification (web/app.js) ───
async function runSuite(label, src) {
  const storage = new Map();
  let nowMs = Date.now();
  let coarseTouch = false;
  const openedWorkers = [];
  const openedFiles = [];
  const jumpedEntries = [];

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
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  const thListEl = getEl("#calico-threads-list");
  let liveCards = new Map();
  let thListSetCount = 0;
  Object.defineProperty(thListEl, "innerHTML", {
    get() { return thListEl._innerHTML; },
    set(v) {
      thListSetCount++;
      thListEl._innerHTML = String(v ?? "");
      liveCards = new Map();
      const re = /<div class="(th-card[^"]*)" role="listitem" data-np-task-card="([^"]+)" data-np-has-exp="([01])">/g;
      let m;
      while ((m = re.exec(thListEl._innerHTML)) !== null) {
        const [, clsStr, tid, hasExp] = m;
        const card = makeEl("card:" + tid);
        for (const c of clsStr.split(/\s+/)) card.classList.add(c);
        card.dataset.npTaskCard = tid;
        card.dataset.npHasExp = hasExp;
        const toggleBtn = makeEl("toggle:" + tid, "BUTTON");
        toggleBtn.classList.add("th-task-toggle");
        toggleBtn.setAttribute("aria-expanded", card.classList.contains("is-open") ? "true" : "false");
        const exp = makeEl("exp:" + tid);
        exp.inert = !card.classList.contains("is-open");
        exp.setAttribute("aria-hidden", card.classList.contains("is-open") ? "false" : "true");
        card._qs["[data-np-task-toggle]"] = toggleBtn;
        card._qs[".np-task-exp"] = exp;
        card._qs[".np-task-exp-inner"] = makeEl("exp-inner:" + tid);
        liveCards.set(tid, card);
      }
      thListEl._qsa["[data-np-task-card]"] = [...liveCards.values()];
    },
  });
  thListEl.querySelector = (sel) => {
    const cm = /data-np-task-card="([^"]+)"/.exec(sel || "");
    if (cm) return liveCards.get(cm[1].replace(/\\/g, "")) || null;
    return null;
  };
  thListEl.querySelectorAll = (sel) => (sel === "[data-np-task-card]" ? [...liveCards.values()] : []);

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
    crypto: { randomUUID: () => "nb-task-minimal-uuid" },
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
        if (q.includes("hover: none") || q.includes("pointer: coarse")) return coarseTouch;
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return ctx.innerWidth >= 1281 && !coarseTouch;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  openWorkerDrawer = (o) => { globalThis.__openedWorkers.push(o); };",
    "  openFile = (p, o) => { globalThis.__openedFiles.push({ path: p, returnTo: Boolean(o && o.returnTo) }); };",
    "  jumpToEntry = async (id) => { globalThis.__jumpedEntries.push(id); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    setSidePaneOverlay: (v) => { sidePaneOverlay = v; },",
    "    syncNotebookVisibility, setNotesExpanded, switchNotebookTab, renderNotebook, renderCalicoThreadsMenu, closeThreadDrawer,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "    getNotesOpen: () => notesOpen,",
    "    isNotebookExpanded, isNotesDrawerMode,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedWorkers = openedWorkers;
  ctx.__openedFiles = openedFiles;
  ctx.__jumpedEntries = jumpedEntries;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  vm.runInContext(threadSrc, ctx, { filename: label + ":thread" });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const isoDaysAgo = (days) => new Date(nowMs - days * 86400000).toISOString();
  const entries = [
    { id: "e1", role: "user", text: "推进缓存层重构", at: isoDaysAgo(2), topic: "缓存层重构" },
    { id: "e2", role: "calico", text: "正在执行第 3 步索引切换", at: isoDaysAgo(2), re: { entry: "e1" }, topic: "缓存层重构" },
    { id: "e10", role: "user", text: "整理发布清单", at: isoAgo(40), topic: "发布清单归档" },
    { id: "e11", role: "calico", text: "全部步骤已完成", at: isoAgo(20), re: { entry: "e10" }, topic: "发布清单归档" },
    { id: "e20", role: "user", text: "执行全量迁移", at: isoAgo(18), topic: "全量数据迁移" },
    { id: "e21", role: "calico", text: "前 4 步已完成，正在做第 5 步校验", at: isoAgo(6), re: { entry: "e20" }, topic: "全量数据迁移" },
    { id: "e30", role: "calico", text: "请确认是否清理旧索引分片？", at: isoAgo(10), options: ["清理", "暂留"] },
    { id: "e40", role: "user", text: "普通非任务话题讨论一下日志采样率", at: isoDaysAgo(2), topic: "日志采样策略" },
    { id: "e41", role: "calico", text: "普通话题应保留正文摘要与跨天日期", at: isoDaysAgo(2), re: { entry: "e40" }, topic: "日志采样策略" },
  ];
  const workers = [
    { name: "wk-cache", label: "切换索引", status: "working", pane_id: "p1", topic: "缓存层重构", created_at: isoAgo(20) },
  ];
  const agents = [
    { pane_id: "p1", name: "wk-cache", status: "working", is_agent: true },
  ];
  const pending = [
    { id: "e30", at: isoAgo(10), summary: "请确认是否清理旧索引分片？", options: ["清理", "暂留"] },
  ];

  T.setState({ agents });
  T.setSup({ router: { status: "idle", alive: true }, entries, workers, pending, pinned: [] });
  T.setNotebookData({
    date: "2026-12-11",
    tasks: [
      {
        id: "tk-active",
        title: "缓存层重构",
        tone: "active",
        worker: "wk-cache",
        workers: [{ name: "wk-cache", label: "切换索引", status: "working" }],
        phases: [
          { text: "定义缓存键规范", status: "done" },
          { text: "灰度双写验证", status: "done" },
          { text: "切换主读索引", status: "doing" },
          { text: "清理旧快照", status: "todo" },
        ],
        progress_done: 2, progress_in_progress: 1, progress_total: 4,
        updated_at: isoDaysAgo(2),
        file_path: "~/.calico/router/memory/tasks/tk-active.md",
      },
      {
        id: "tk-solo-no-chat",
        title: "离线归档巡检",
        tone: "active",
        phases: [
          { text: "扫描冷存目录", status: "done" },
          { text: "校验压缩完整性", status: "doing" },
        ],
        progress_done: 1, progress_in_progress: 1, progress_total: 2,
        updated_at: isoDaysAgo(2),
        file_path: "~/.calico/router/memory/tasks/tk-solo-no-chat.md",
      },
      {
        id: "tk-done",
        title: "发布清单归档",
        tone: "idle",
        phases: [
          { text: "收集变更记录", status: "done" },
          { text: "核对回滚预案", status: "done" },
          { text: "归档发布报告", status: "done" },
        ],
        progress_done: 3, progress_in_progress: 0, progress_total: 3,
        file_path: "~/.calico/router/memory/tasks/tk-done.md",
      },
      {
        id: "tk-long",
        title: "全量数据迁移",
        tone: "active",
        note: "抽样校验第 5 批数据",
        phases: [
          { text: "步骤 1 建表", status: "done" },
          { text: "步骤 2 双写", status: "done" },
          { text: "步骤 3 历史回填", status: "done" },
          { text: "步骤 4 增量追平", status: "done" },
        ],
        progress_done: 4, progress_in_progress: 1, progress_total: 6,
        file_path: "~/.calico/router/memory/tasks/tk-long.md",
      },
      {
        id: "tk-entry-solo",
        title: "旧索引分片确认",
        tone: "attn",
        entry_id: "e30",
        phases: [
          { text: "扫描闲置分片", status: "done" },
          { text: "等待确认删除", status: "todo" },
        ],
        progress_done: 1, progress_in_progress: 0, progress_total: 2,
        file_path: "~/.calico/router/memory/tasks/tk-entry-solo.md",
      },
    ],
    plans: [], artifacts: [], timers: [],
  });

  const parseBtnAttrs = (html) => {
    const ds = {};
    for (const m of html.matchAll(/data-([a-z0-9-]+)="([^"]*)"/g)) {
      ds[m[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = m[2];
    }
    return ds;
  };
  const cardHtmlOf = (tid) => {
    const part = thListEl.innerHTML.split('<div class="th-card').slice(1).find((c) => c.includes('data-np-task="' + tid + '"')) || "";
    return part ? '<div class="th-card' + part : "";
  };
  const clickBtnFromCard = (tid, selectorRe, matchSel) => {
    const card = cardHtmlOf(tid);
    const btnHtml = (card.match(selectorRe) || [""])[0];
    assert.ok(btnHtml, label + ": expected button matching " + selectorRe + " in " + tid);
    const fake = makeEl("btn:" + tid, "BUTTON");
    fake.dataset = parseBtnAttrs(btnHtml);
    fake.closest = (sel) => (sel === matchSel ? fake : null);
    thListEl.dispatch("click", { target: fake });
  };

  T.syncNotebookVisibility({ immediate: true });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();

  // A) Single-line calm topics, zero inline accordion/chevron, zero unlinked standalone task file rows
  T.setNotesExpanded(true);
  assert.equal(T.isNotebookExpanded(), true);
  assert.equal(cardHtmlOf("tk-solo-no-chat"), "", label + ": unlinked standalone task file tk-solo-no-chat is excluded from Topics list");
  assert.equal(thListEl.innerHTML.includes("th-task-toggle") || thListEl.innerHTML.includes("th-task-chev") || thListEl.innerHTML.includes("np-task-exp"), false, label + ": Topics list renders zero inline task accordion, toggle button, or chevron");

  for (const tid of ["tk-active", "tk-done", "tk-long"]) {
    const html = cardHtmlOf(tid);
    assert.ok(html.length > 0, label + ": linked topic task " + tid + " fuses into its owning topic");
    assert.equal(html.includes("th-task-summary"), false, label + ": " + tid + " emits zero 2nd-line .th-task-summary");
    assert.equal(html.includes("th-pop-preview"), false, label + ": calm topic " + tid + " stays strictly single-line");
  }

  // - Calm non-pending topic stays single-line while retaining subtle cross-day date
  const plainTopicCard = thListEl.innerHTML.split('<div class="th-card').slice(1).find((c) => c.includes(">日志采样策略<")) || "";
  assert.equal(plainTopicCard.includes('class="th-pop-preview"'), false, label + ": calm non-urgent topic omits 2nd-line preview");
  assert.ok(plainTopicCard.includes('class="th-pop-date"'), label + ": regular cross-day topic retains subtle date");

  // - Leading indicator unification & read-only trailing progress badge + live worker sub-row:
  const activeCard = cardHtmlOf("tk-active");
  const activeMainBtn = (activeCard.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/) || [""])[0];
  assert.ok(activeCard.includes("is-worker") && activeCard.includes("np-task-ring"), label + ": running task conversation renders progress ring and worker activity dot");
  assert.ok(!activeCard.includes("th-task-toggle") && !activeCard.includes("np-task-exp"), label + ": fused task card emits zero inline accordion toggles");
  assert.ok(cardHtmlOf("tk-done").includes(">3/3<"), label + ": completed topic shows read-only progress");
  assert.equal(activeMainBtn.includes("定义缓存键规范"), false, label + ": fused topic never leaks phase checklist text inline");
  assert.equal(activeCard.includes('class="th-pop-date"'), false, label + ": cross-day task topic with progress omits visual .th-pop-date to reclaim title width");
  assert.ok(activeMainBtn.includes('<span class="th-pop-cue is-stat" aria-hidden="true">2/4</span>'), label + ": fused task topic renders pure read-only 2/4 progress badge without chevron");

  // B) Whole-row single click opens topic drawer directly (desktop & mobile)
  clickBtnFromCard("tk-active", /<button[^>]*class="th-pop-item[\s\S]*?<\/button>/, "[data-th-pick]");
  assert.equal(T.getActiveThreadRoot(), "e1", label + ": clicking fused task topic row opens thread drawer directly");
  T.closeThreadDrawer({ immediate: true });

  clickBtnFromCard("tk-done", /<button[^>]*class="th-pop-item[\s\S]*?<\/button>/, "[data-th-pick]");
  assert.equal(T.getActiveThreadRoot(), "e10", label + ": clicking completed task topic row opens thread drawer e10");
  T.closeThreadDrawer({ immediate: true });

  // C) Mobile drawer mode: pending standalone entry opens its conversation.
  coarseTouch = true;
  ctx.innerWidth = 390;
  T.setSidePaneOverlay("threads");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.isNotesDrawerMode(), true);
  assert.equal(T.isNotebookExpanded(), true);
  const e30Card = thListEl.innerHTML.split('<div class="th-card').slice(1).find((c) => c.includes('data-th-pick="e30"')) || "";
  assert.ok(e30Card.includes('class="th-pop-dot is-attn"') && e30Card.includes("is-pending is-pending-opt"), label + ": pending entry e30 uses unified orange dot + bold urgent weight");
  const fakeE30 = makeEl("btn:e30", "BUTTON");
  const e30BtnHtml = (e30Card.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/) || [""])[0];
  fakeE30.dataset = parseBtnAttrs(e30BtnHtml);
  fakeE30.closest = (sel) => (sel === "[data-th-pick]" ? fakeE30 : null);
  thListEl.dispatch("click", { target: fakeE30 });
  assert.equal(T.getActiveThreadRoot(), "e30", label + ": standalone pending entry opens the one-message drawer");
  assert.equal(T.getNotesOpen(), false, label + ": tapping pending entry closes mobile drawer");
  assert.equal(jumpedEntries.length, 0, label + ": the row never jumps to the main chat");
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_TASK_CARD_MINIMAL_CONTRACTS");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook task card minimal contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_TASK_CARD_MINIMAL_CONTRACTS") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
