package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSidebarTaskSearchContract locks the lightweight A+B task search contracts:
//   - Plan A: #super-search renders a restrained Tasks group (top 3 + expand toggle)
//     above Conversations with 0ms local matches, async merge selection preservation,
//     cross-group keyboard navigation, zero English slug leakage, and task drawer open.
//   - Plan B: #recent-group stays pixel-identical at rest (only one understated
//     magnifying glass on the heading row), transforms in-place into a hairline
//     input, filters recent items + ended Calico workers (and optional status
//     prefixes like 等我 / blocked), handles IME/Safari 229 safely, and restores
//     the 3-row default view on Esc or clear.
func TestSidebarTaskSearchContract(t *testing.T) {
	requireNode(t)
	root := filepath.Join("..", "..")
	readRepo := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	indexHTML := readRepo(filepath.Join("web", "index.html"))
	appCSS := readRepo(filepath.Join("web", "app.css"))
	appJS := readRepo(filepath.Join("web", "app.js"))
	i18nJS := readRepo(filepath.Join("web", "i18n.js"))

	mustContain := func(haystack, needle, what string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("task search static contract: %s missing %q", what, needle)
		}
	}
	mustNotContain := func(haystack, needle, what string) {
		t.Helper()
		if strings.Contains(haystack, needle) {
			t.Errorf("task search static contract: %s must not contain %q", what, needle)
		}
	}

	// ── Static markup / CSS / i18n checks ──
	mustNotContain(indexHTML, `id="completed-group"`, "sidebar must NOT add a permanent Completed section")
	mustNotContain(indexHTML, `id="completed-list"`, "sidebar must NOT add a permanent Completed list")
	mustContain(indexHTML, `class="recent-head"`, "recent heading wrapper")
	mustContain(indexHTML, `id="recent-title"`, "recent heading title id")
	mustContain(indexHTML, `id="recent-find-btn"`, "recent inline search trigger")
	mustContain(indexHTML, `id="recent-inline" hidden`, "recent inline input container hidden by default")
	mustContain(indexHTML, `class="recent-inline-field"`, "recent inline field wrapper for zero-shift mobile scaling")
	mustContain(indexHTML, `id="recent-find-input"`, "recent inline search input")
	mustContain(indexHTML, `placeholder="搜索会话"`, "clean jargon-free ZH placeholder")
	mustNotContain(indexHTML, `或输入「等我」`, "placeholder must not expose status-prefix jargon")
	mustContain(indexHTML, `id="recent-inline-cnt"`, "recent inline count badge")
	mustContain(indexHTML, `id="recent-find-clear"`, "recent inline clear button")

	mustContain(appCSS, `.ss-group-head`, "Plan A search group heading CSS")
	mustContain(appCSS, `.ss-group-head.has-sep`, "Plan A group separator CSS")
	mustContain(appCSS, `.ss-group-more`, "Plan A expand-all toggle CSS")
	mustContain(appCSS, `.ss-dot`, "Plan A static status dot CSS")
	mustContain(appCSS, `.ss-dot.archived`, "Plan A archived worker dot CSS")
	mustContain(appCSS, `.ss-state-txt`, "Plan A inline status text CSS")
	mustContain(appCSS, `.ss-state-txt.is-archived`, "Plan A archived worker pill CSS")
	mustContain(appCSS, `color-mix(in srgb, var(--accent) 10%, transparent)`, "light-mode faint accent highlight wash")
	mustContain(appCSS, `color-mix(in srgb, var(--accent) 16%, transparent)`, "dark-mode faint accent highlight wash")
	mustContain(appCSS, `@keyframes recent-inline-fade { from { opacity: 0; } to { opacity: 1; } }`, "opacity-only fade animation")
	mustContain(appCSS, `.side.is-plan-a .recent-head`, "Plan B recent heading CSS")
	mustContain(appCSS, `height: 24px; margin: 0 0 5px;`, "locked 24px row height for 0px expand/collapse shift")
	mustContain(appCSS, `.side.is-plan-a .recent-find-btn,`, "Plan B trigger and clear icon share identical spec")
	mustContain(appCSS, `.side.is-plan-a .recent-find-clear:hover {`, "transparent hover without gray box")
	mustContain(appCSS, `.side.is-plan-a .recent-inline::after`, "zero-height var(--line) hairline divider")
	mustContain(appCSS, `height: 1px; background: var(--line);`, "faint existing divider color hairline")
	mustContain(appCSS, `.side.is-plan-a .recent-inline-input`, "Plan B inline input CSS")
	mustContain(appCSS, `font-size: 11px; font-weight: 500; line-height: 24px;`, "desktop input matches heading font-size and baseline")
	mustContain(appCSS, `font-size: 16px; height: 24px; line-height: 24px;`, "mobile iOS Safari 16px anti-zoom with locked 24px height")
	mustContain(appCSS, `transform: scale(0.6875); transform-origin: left center;`, "mobile visual scale matches 11px heading without zoom")
	mustNotContain(appCSS, `.recent-inline:focus-within`, "no heavy darkened bottom focus border")
	mustContain(appJS, `if (document.activeElement?.id === "recent-find-input") return null;`, "keyboard FLIP guard for sidebar inline filter")

	mustContain(i18nJS, `"side.recentFindPh": "搜索会话"`, "clean ZH placeholder in i18n")
	mustContain(i18nJS, `"side.recentFindPh": "Search sessions"`, "clean EN placeholder in i18n")
	mustNotContain(i18nJS, `或输入「等我」`, "i18n ZH placeholder must not expose prefix jargon")
	mustNotContain(i18nJS, `or type “blocked”`, "i18n EN placeholder must not expose prefix jargon")

	keys := []string{
		"side.recentFindAria", "side.recentFindPh", "side.recentFindClose",
		"side.recentFindEmpty", "side.recentFindClear",
		"st.archived",
		"search.groupTasks", "search.groupArchived", "search.groupChats",
		"search.tasksExpandAll", "search.tasksCollapse",
		"search.taskStatusActive", "search.taskStatusBlocked", "search.taskStatusEnded", "search.taskStatusArchived",
		"search.hintArchived",
	}
	for _, k := range keys {
		if n := strings.Count(i18nJS, `"`+k+`":`); n < 2 {
			t.Errorf("i18n key %s must be defined in both D.zh and D.en (found %d)", k, n)
		}
	}

	// ── Runtime VM behavioral contract ──
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const appSrc = bundle.readWebInlinedAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps the boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function parseButtonItems(html) {
  const items = [];
  const re = /<button\b([^>]*)>/g;
  let m;
  while ((m = re.exec(String(html || "")))) {
    const attrStr = m[1];
    const clsM = attrStr.match(/class="([^"]*)"/);
    if (!clsM || !clsM[1].split(/\s+/).includes("ss-item")) continue;
    const idM = attrStr.match(/id="([^"]*)"/);
    const taskM = attrStr.match(/data-task-idx="([^"]*)"/);
    const hitM = attrStr.match(/data-hit-id="([^"]*)"/);
    const el = makeEl(idM ? idM[1] : "");
    el.dataset = {};
    if (taskM) el.dataset.taskIdx = taskM[1];
    if (hitM) el.dataset.hitId = hitM[1];
    items.push(el);
  }
  return items;
}

function makeEl(rawId) {
  const id = String(rawId || "").replace(/^#/, "");
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, className: "", title: "",
    style: { setProperty() {}, removeProperty() {} },
    dataset: {}, classList: makeClassList(), children: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev) {
      ev = ev || {};
      const e = { type, target: el, currentTarget: el, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath() { return [el]; } };
      for (const k of Object.keys(ev)) e[k] = ev[k];
      for (const fn of (listeners.get(type) || []).slice()) fn(e);
      return e;
    },
    requestSubmit() { el.dispatch("submit", {}); },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll(sel) {
      if (sel === ".ss-item" && el.id === "super-search-list") return parseButtonItems(el.innerHTML);
      return el._qsa[sel] || [];
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {},
    focus() { if (el._doc) el._doc.activeElement = el; },
    blur() { if (el._doc && el._doc.activeElement === el) el._doc.activeElement = null; },
    select() {},
    click() { el.dispatch("click", { button: 0 }); },
    scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

let pendingFetchResolve = null;
const workerRequests = [];
const workerDetailRequests = [];
const transcriptRequests = [];
let workerResults = [];
let memoryResults = [];
const timers = new Map();
let nextTimerId = 1;

function buildEnv() {
  const storage = new Map();
  const bySel = new Map();
  const doc = {
    documentElement: makeEl("html"), body: makeEl("body"), activeElement: null,
    hidden: false, hasFocus() { return true; },
    createElement(tag) { return makeEl(tag); },
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel === "dialog[open]") return null;
      if (sel === "#recent-list a.item") {
        const list = getEl("#recent-list");
        const m = String(list.innerHTML || "").match(/<a\b[^>]*>/);
        if (!m) return null;
        const a = makeEl("first-recent-a");
        const wM = m[0].match(/data-side-worker="([^"]*)"/);
        const pM = m[0].match(/data-pane-id="([^"]*)"/);
        const hM = m[0].match(/data-hist-id="([^"]*)"/);
        a.dataset = {
          sideWorker: wM ? wM[1] : "",
          paneId: pM ? pM[1] : "",
          histId: hM ? hM[1] : "",
        };
        a.closest = (s) => (s === "a.item[data-side-worker]" && a.dataset.sideWorker ? a : null);
        a.click = () => list.dispatch("click", { target: a, button: 0 });
        return a;
      }
      return getEl(sel);
    },
    querySelectorAll(sel) {
      if (sel === ".ss-item") return parseButtonItems(getEl("#super-search-list").innerHTML);
      return [];
    },
    addEventListener() {}, removeEventListener() {},
  };
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el._doc = doc;
      el.parentElement = makeEl(sel + ":parent");
      if (sel === "#super-search" || sel === "#super-search-panel" || sel === "#recent-inline" || sel === "#recent-inline-cnt") {
        el.hidden = true;
      }
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() { console.error.apply(console, arguments); } },
    document: doc, window: null, globalThis: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
    localStorage: {
      getItem(k) { return storage.has(k) ? storage.get(k) : null; },
      setItem(k, v) { storage.set(k, String(v)); },
      removeItem(k) { storage.delete(k); },
    },
    matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    CSS: { escape(s) { return String(s); }, supports() { return true; } },
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID() { return "ts-uuid-" + storage.size; } },
    performance: { now() { return 1000; } },
    requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
    cancelAnimationFrame() {},
    setTimeout(fn, ms) {
      const id = nextTimerId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    setInterval() { return 0; }, clearInterval() {},
    queueMicrotask,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event, CustomEvent,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle() { return { getPropertyValue() { return ""; } }; },
    getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
    fetch: (url) => {
      if (String(url).startsWith("/api/super/worker/")) {
        const name = String(url).split("/").at(-1);
        workerDetailRequests.push(name);
        if (name === "wk-history-only") {
          const worker = { name, kind: "codex", ended: true, status: "done", session: "sess-indexed-run", last_report: "Indexed report" };
          return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ worker }) });
        }
      }
      if (String(url).startsWith("/api/transcript?")) {
        transcriptRequests.push(new URL(String(url), "https://example.test").searchParams.get("session"));
      }
      if (String(url).startsWith("/api/super/search")) {
        if (String(url).includes("scope=worker")) {
          const params = new URL(String(url), "https://example.test").searchParams;
          workerRequests.push(params.get("q"));
          return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ results: workerResults }) });
        }
        if (String(url).includes("scope=memory")) {
          return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ results: memoryResults, total: memoryResults.length, has_more: false }) });
        }
        if (String(url).includes("scope=topic")) {
          return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ results: [], total: 0, has_more: false }) });
        }
        return new Promise((resolve) => { pendingFetchResolve = resolve; });
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const expose = "  globalThis.__ts = { setState: (s) => { state = s; }, setSup: (s) => { sup = normSup(s); }, setExt: (e) => { ext = e; }, setHist: (h) => { hist = h || []; }, setView: (v) => { view = v; }, getView: () => view, renderSide, searchTasksLocal, collectArchivedWorkerTasks, archiveForWorker, getSearchIdx: () => searchIdx, getSearchFlat: () => searchFlat, getActiveWorker: () => ({ key: activeWorkerKey, name: wdWorkerName, paneId: wdPaneId, histId: wdHistId, archiveOnly: wdArchiveOnly }), closeWorkerDrawer, readKbFlipPlan, mountAppPanelsIfRegistered };\n})();";
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
  vm.runInNewContext(panelsSrc, ctx, { filename: "web/app-panels.js" });
  ctx.__ts.mountAppPanelsIfRegistered();
  return { ctx, doc, getEl, T: ctx.__ts, workerRequests, workerDetailRequests, transcriptRequests, setWorkerResults: (results) => { workerResults = results; }, setMemoryResults: (results) => { memoryResults = results; } };
}

(async () => {
  const { ctx, doc, getEl, T, workerRequests, workerDetailRequests, transcriptRequests, setWorkerResults, setMemoryResults } = buildEnv();
  const base = Date.parse("2026-12-01T12:00:00Z");
  const iso = (minAgo) => new Date(base - minAgo * 60000).toISOString();

  T.setView("calico");
  T.setState({
    herdr: true,
    machines: [{ id: "local", name: "local", online: true }],
    agents: [
      { pane_id: "w1:p1", name: "cache-hotfix", label: "修复缓存穿透与锁超时", is_agent: true, kind: "codex", status: "blocked", cwd: "/repo/api", created_at: iso(10) },
      { pane_id: "w2:p1", name: "cache-metrics", label: "补充缓存命中率指标面板", is_agent: true, kind: "claude", status: "working", cwd: "/repo/metrics", created_at: iso(20) },
      { pane_id: "w3:p1", name: "auth-audit", label: "审计令牌刷新逻辑", is_agent: true, kind: "codex", status: "working", cwd: "/repo/auth", created_at: iso(30) },
    ],
    shells: [],
  });
  T.setSup({
    entries: [],
    workers: [
      { name: "cache-hotfix", label: "修复缓存穿透与锁超时", pane_id: "w1:p1", task: "排查并修复热点 key 缓存穿透问题", status: "blocked", ended: false, created_at: iso(10) },
      { name: "cache-metrics", label: "补充缓存命中率指标面板", pane_id: "w2:p1", task: "增加二级缓存命中率统计与告警阈值", status: "working", ended: false, created_at: iso(20) },
      { name: "cache-eviction-old", label: "排查缓存淘汰策略回归", task: "验证 LRU 淘汰在高峰流量下的缓存命中表现", status: "done", ended: true, kind: "codex", created_at: iso(120), ended_at: iso(90) },
      { name: "cache-warmup-cli", label: "编写缓存预热命令行工具", task: "实现离线缓存预热脚本并补充单元测试", status: "done", ended: true, kind: "claude", created_at: iso(180), ended_at: iso(150) },
      { name: "cache-bench-suite", label: "压测缓存分片扩容吞吐", task: "基准测试缓存分片扩容时的尾延迟", status: "done", ended: true, kind: "codex", created_at: iso(240), ended_at: iso(210) },
    ],
    pending: [],
    pinned: [],
    router: { status: "idle" },
  });
  T.setExt([]);
  T.setHist([
    { id: "h-calico-1", name: "cache-eviction-old", kind: "codex", cwd: "/repo/cache", ended: iso(90) },
    { id: "h-user-1", name: "notes-1", title: "整理前端性能优化笔记", kind: "claude", cwd: "/repo/web", ended: iso(15) },
    { id: "h-user-2", name: "notes-2", title: "数据库索引迁移记录", kind: "codex", cwd: "/repo/db", ended: iso(25) },
    { id: "h-user-3", name: "notes-3", title: "移动端手势排查", kind: "claude", cwd: "/repo/app", ended: iso(35) },
    { id: "h-user-4", name: "notes-4", title: "缓存配置对照清单", kind: "codex", cwd: "/repo/cfg", ended: iso(45) },
  ]);
  T.renderSide();

  // ── 1. Plan B resting state preserves Plan A 3-row default ──
  assert.equal(getEl("#live-title").hidden, false, "上班喵 title visible at rest");
  assert.equal(getEl("#recent-find-btn").hidden, false, "recent find icon visible at rest");
  assert.equal(getEl("#recent-inline").hidden, true, "recent inline input hidden at rest");
  const restRecentHtml = getEl("#recent-list").innerHTML;
  assert.ok(restRecentHtml.includes('data-act="recent-expand"'), "resting recent list keeps expand button");
  assert.ok(!restRecentHtml.includes("cache-eviction-old"), "resting recent list excludes ended Calico workers");
  assert.ok(!restRecentHtml.includes("缓存配置对照清单"), "4th recent item collapsed at rest");

  // ── 2. Plan B in-place filtering: 0px row height / first-item shift + ended Calico discovery + zero slug leak ──
  // Verify CSS geometry locks .recent-head and .recent-inline to identical 24px height with 0px border/padding delta
  const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
  const headRule = cssSrc.match(/\.side\.is-plan-a \.recent-head\s*\{([^}]+)\}/)?.[1] || "";
  const inlineRule = cssSrc.match(/\.side\.is-plan-a \.recent-inline\s*\{([^}]+)\}/)?.[1] || "";
  const headH = Number(headRule.match(/(?:^|;)\s*height:\s*(\d+)px/)?.[1] || 0);
  const inlineH = Number(inlineRule.match(/(?:^|;)\s*height:\s*(\d+)px/)?.[1] || 0);
  assert.equal(headH, 24, ".recent-head must lock height to 24px");
  assert.equal(inlineH, headH, ".recent-inline height must match .recent-head exactly (0px height jump)");
  assert.ok(/\bborder:\s*0\b/.test(inlineRule) && /\bpadding:\s*0\b/.test(inlineRule), ".recent-inline adds 0px border/padding height");
  // Track scrollIntoView calls and first-item HTML/position invariance on expand
  let recentScrolled = 0;
  getEl("#recent-group").scrollIntoView = () => { recentScrolled++; };
  const sideScrollBefore = getEl(".side-scroll").scrollTop;
  const firstRowBefore = getEl("#recent-list").innerHTML.match(/<li[\s\S]*?<\/li>/)?.[0] || "";
  getEl("#recent-find-btn").dispatch("click", { button: 0 });
  assert.equal(getEl("#live-title").hidden, true, "上班喵 title gives the search its row when it opens");
  assert.equal(getEl("#recent-inline").hidden, false, "recent inline input shown when opened");
  assert.equal(recentScrolled, 0, "opening inline search must not scroll-jump #recent-group");
  assert.equal(getEl(".side-scroll").scrollTop, sideScrollBefore, "opening inline search must not shift .side-scroll");
  assert.equal(getEl("#recent-list").innerHTML.match(/<li[\s\S]*?<\/li>/)?.[0] || "", firstRowBefore, "opening empty inline search keeps first list item unchanged");
  assert.equal(T.readKbFlipPlan(-260, null), null, "keyboard FLIP suppressed while recent-find-input is focused");

  // IME composing must NOT trigger premature filtering
  const rInp = getEl("#recent-find-input");
  rInp.dispatch("compositionstart", {});
  rInp.value = "huan";
  rInp.dispatch("input", {});
  assert.equal(getEl("#recent-inline-cnt").hidden, true, "IME composing defers filtering");

  // Commit IME composition -> filters recent + ended Calico workers
  rInp.value = "缓存";
  rInp.dispatch("compositionend", {});
  const filteredHtml = getEl("#recent-list").innerHTML;
  assert.equal(getEl("#recent-inline-cnt").hidden, false, "count badge shown while filtering");
  assert.equal(getEl("#recent-inline-cnt").textContent, "6", "2 live sessions + 3 ended Calico workers + 1 matching user history = 6");
  assert.ok(filteredHtml.includes("修复<mark>缓存</mark>穿透与锁超时"), "live sessions are found too");
  assert.ok(filteredHtml.includes("<mark>缓存</mark>"), "matched term highlighted with <mark>");
  assert.ok(filteredHtml.includes("排查<mark>缓存</mark>淘汰策略回归"), "ended Calico worker surfaced in filtered recent list");
  assert.ok(filteredHtml.includes("<mark>缓存</mark>配置对照清单"), "4th recent history item surfaced past 3-row cap");
  assert.ok(!filteredHtml.includes('data-act="recent-expand"'), "expand button hidden while filtering");
  // Slug must NEVER be rendered in visible .name / .sub text
  const visibleTextOnly = filteredHtml.replace(/<[^>]+>/g, " ");
  assert.ok(!visibleTextOnly.includes("cache-eviction-old"), "English slug must not leak into visible recent rows");
  assert.ok(!visibleTextOnly.includes("cache-warmup-cli"), "English slug must not leak into visible recent rows");

  // Searching by internal slug still matches without rendering the slug
  rInp.value = "cache-eviction-old";
  rInp.dispatch("input", {});
  const slugFilteredHtml = getEl("#recent-list").innerHTML;
  assert.equal(getEl("#recent-inline-cnt").textContent, "1", "slug query finds ended Calico worker");
  assert.ok(slugFilteredHtml.includes("排查缓存淘汰策略回归"), "displays readable Chinese label");
  assert.ok(!slugFilteredHtml.replace(/<[^>]+>/g, " ").includes("cache-eviction-old"), "slug stays hidden in rendered text");

  // Clicking filtered ended Calico worker opens right Task Drawer with worker + histId
  const clickItem = {
    dataset: { sideWorker: "cache-eviction-old", paneId: "", histId: "h-calico-1" },
    closest: (sel) => (sel === "a.item[data-side-worker]" ? clickItem : null),
  };
  getEl("#recent-list").dispatch("click", { target: clickItem, button: 0 });
  const openedW = T.getActiveWorker();
  assert.equal(openedW.name, "cache-eviction-old", "clicking filtered ended worker opens Task Drawer for worker");
  assert.equal(openedW.histId, "h-calico-1", "ended worker passes linked histId to Task Drawer");

  // Optional zero-UI status prefix: 等我 -> surfaces blocked tasks without status buttons
  rInp.value = "等我";
  rInp.dispatch("input", {});
  const blockedHtml = getEl("#recent-list").innerHTML;
  assert.equal(getEl("#recent-inline-cnt").textContent, "1", "等我 prefix surfaces blocked task");
  assert.ok(blockedHtml.includes("修复缓存穿透与锁超时"), "blocked task visible via prefix");
  assert.ok(!blockedHtml.includes("<mark>等我</mark>"), "status prefix itself is not highlighted as keyword");

  // Empty state + Esc restores heading and exact 3-row default
  rInp.value = "不存在的关键词xyz";
  rInp.dispatch("input", {});
  const emptyHtml = getEl("#recent-list").innerHTML;
  assert.ok(emptyHtml.includes('data-act="recent-find-clear"'), "empty hint renders clear link");
  // Safari keyCode === 229 must be ignored
  rInp.dispatch("keydown", { key: "Escape", keyCode: 229 });
  assert.equal(getEl("#recent-inline").hidden, false, "Safari 229 Escape ignored during composition");
  rInp.dispatch("keydown", { key: "Escape", keyCode: 27 });
  assert.equal(getEl("#recent-inline").hidden, true, "Esc closes inline search");
  assert.equal(getEl("#recent-title").hidden, false, "Esc restores recent heading");
  assert.ok(getEl("#recent-list").innerHTML.includes('data-act="recent-expand"'), "Esc restores 3-row default view");

  // ── 3. Plan A (#super-search): 0ms local tasks + top-3 cap + expand + async merge + keyboard ──
  getEl("#super-search-btn").dispatch("click", { button: 0 });
  const sInp = getEl("#super-search-input");
  sInp.value = "缓存";
  sInp.dispatch("input", {});

  // 0ms local task hits render immediately before remote /api/super/search resolves
  const ssList = getEl("#super-search-list");
  const localHtml = ssList.innerHTML;
  assert.equal(getEl("#super-search-panel").hidden, false, "Plan A opens panel immediately on local task hit");
  assert.ok(localHtml.includes("ss-group-head"), "Plan A renders Tasks group heading");
  assert.ok(localHtml.includes('data-act="ss-tasks-toggle"'), "more than 3 task matches renders expand toggle");
  assert.equal((localHtml.match(/class="ss-item"/g) || []).length, 3, "Plan A caps visible tasks to 3 by default");
  assert.ok(localHtml.includes("ss-dot blocked"), "blocked task ranked first with subtle dot");
  assert.equal((localHtml.match(/class="ss-dot active"/g) || []).length, 1, "running cache task keeps its search dot");
  assert.ok(!localHtml.replace(/<[^>]+>/g, " ").includes("cache-hotfix"), "Plan A never leaks English slug");

  // User navigates down to 2nd task while remote search is still in-flight
  sInp.dispatch("keydown", { key: "ArrowDown" });
  assert.equal(T.getSearchIdx(), 1, "ArrowDown moves selection to 2nd task");

  // Fire debounced /api/super/search timer and resolve remote conversation hits
  for (const [id, t] of Array.from(timers.entries())) {
    if (t.ms === 180) { timers.delete(id); t.fn(); }
  }
  assert.ok(pendingFetchResolve, "debounced /api/super/search was fired");
  pendingFetchResolve({
    ok: true, status: 200,
    headers: { get() { return ""; } },
    json: async () => ({
      results: [
        { id: "e101", role: "user", at: iso(5), snippet: "刚才提到的缓存穿透先按方案 B 压测" },
      ],
      total: 1,
      has_more: false,
    }),
  });
  await new Promise((r) => setImmediate(r));

  const mergedHtml = ssList.innerHTML;
  const convIdx = mergedHtml.indexOf("ss-group-head");
  const taskSepIdx = mergedHtml.indexOf("ss-group-head has-sep");
  assert.ok(convIdx >= 0 && taskSepIdx > convIdx, "Conversations group renders above Tasks with separator before Tasks (#t20989)");
  assert.equal(T.getSearchIdx(), 2, "async merge preserves user's ArrowDown task selection after 1 conversation prepends above Tasks");
  assert.equal(T.getSearchFlat().length, 4, "1 conversation hit + 3 collapsed tasks = 4 flat items");
  assert.equal(T.getSearchFlat()[2].task.matchSlug, "cache-metrics", "shifted selection still points to cache-metrics");

  // Click expand-all toggle -> shows all 6 matching tasks + 1 conversation hit = 7 items
  const toggleBtn = { closest: (sel) => (sel === "[data-act=ss-tasks-toggle]" ? toggleBtn : null) };
  ssList.dispatch("click", { target: toggleBtn, button: 0 });
  assert.equal(T.getSearchFlat().length, 7, "expand toggle reveals all 6 tasks + 1 conversation hit");
  assert.ok(ssList.innerHTML.includes("收起"), "expanded toggle switches label to collapse");

  // Live EN language switch updates Plan A group headings & status words
  ctx.CalicoI18n.setLang("en", { notify: false, persist: false });
  ctx.window.__calicoRefreshSearchLang();
  const enHtml = ssList.innerHTML;
  assert.ok(enHtml.includes(">Tasks<"), "EN Tasks group heading");
  assert.ok(enHtml.includes(">Conversations<"), "EN Conversations group heading");
  assert.ok(enHtml.includes("Needs you"), "EN blocked status text");

  // Press Enter on selected task (index 1 -> cache-metrics) closes search and opens Task Drawer
  sInp.dispatch("keydown", { key: "Enter" });
  assert.equal(getEl("#super-search").hidden, true, "Enter on task closes super-search");
  assert.equal(T.getActiveWorker().name, "cache-metrics", "Enter opens selected task in Task Drawer");

  // ── 4. Archived Calico workers via Cmd+K (session-key match, >12h archive, reused name isolation) ──
  ctx.CalicoI18n.setLang("zh-CN", { notify: false, persist: false });
  T.closeWorkerDrawer({ immediate: true });
  T.setSup({
    entries: [],
    workers: [
      { name: "cache-hotfix", label: "修复缓存穿透与锁超时", pane_id: "w1:p1", session: "sess-live-hotfix", task: "排查并修复热点 key 缓存穿透问题", status: "blocked", ended: false, created_at: iso(10) },
      { name: "cache-metrics", label: "补充缓存命中率指标面板", pane_id: "w2:p1", session: "sess-live-metrics", task: "增加二级缓存命中率统计与告警阈值", status: "working", ended: false, created_at: iso(20) },
      { name: "cache-eviction-old", label: "排查缓存淘汰策略回归", task: "验证 LRU 淘汰在高峰流量下的缓存命中表现", status: "done", ended: true, kind: "codex", session: "sess-1", created_at: iso(120), ended_at: iso(90) },
      { name: "cache-warmup-cli", label: "编写缓存预热命令行工具", task: "实现离线缓存预热脚本并补充单元测试", status: "done", ended: true, kind: "claude", created_at: iso(180), ended_at: iso(150) },
    ],
    pending: [],
    pinned: [],
    router: { status: "idle" },
  });
  T.setHist([
    { id: "h-router-1", name: "calico", title: "Calico · 交接前的会话", kind: "claude", session: "sess-router", cwd: "/repo", ended: iso(5) },
    { id: "h-calico-1", name: "cache-eviction-old", created_by: "calico", kind: "codex", session: "sess-1", cwd: "/repo/cache", ended: iso(90) },
    { id: "h-older-same-name", name: "cache-eviction-old", title: "旧版缓存淘汰复盘", created_by: "calico", kind: "codex", session: "sess-old-run", cwd: "/repo/cache", ended: iso(110) },
    { id: "h-reused-live", name: "cache-hotfix", label: "上周热点锁排查", created_by: "calico", kind: "codex", session: "sess-old-hotfix", cwd: "/repo/api", ended: iso(60 * 20) },
    { id: "h-ancient-worker", name: "db-migrate", label: "数据库分库迁移", created_by: "calico", kind: "claude", model: "opus", effort: "high", session: "sess-ancient", cwd: "/repo/db", ended: iso(60 * 48) },
    { id: "h-user-1", name: "notes-1", title: "整理前端性能优化笔记", kind: "claude", cwd: "/repo/web", ended: iso(15) },
  ]);
  T.renderSide();

  // Resting sidebar Strays must remain completely unchanged and exclude all archived Calico workers
  const restAfterArch = getEl("#recent-list").innerHTML;
  assert.ok(!restAfterArch.includes("数据库分库迁移"), "resting sidebar must not show >12h archived Calico workers");
  assert.ok(!restAfterArch.includes("旧版缓存淘汰复盘"), "resting sidebar must not show earlier reused-name Calico runs");
  assert.ok(!restAfterArch.includes("上周热点锁排查"), "resting sidebar must not show archived runs of live workers");
  assert.ok(restAfterArch.includes("整理前端性能优化笔记"), "resting sidebar keeps user Stray history intact");

  // archiveForWorker matches exact session key rather than earlier same-name run
  assert.equal(
    T.archiveForWorker({ name: "cache-eviction-old", kind: "codex", session: "sess-1", created_at: iso(120) })?.id,
    "h-calico-1",
    "archiveForWorker matches exact session key even when earlier same-name archive exists",
  );
  assert.equal(
    T.archiveForWorker({ name: "cache-eviction-old", kind: "codex", session: "sess-unarchived", created_at: iso(120) }),
    null,
    "archiveForWorker must not bind mismatched session to an older same-name archive",
  );

  // Empty-query Cmd+K surfaces archived/completed Calico workers (top 3 + expand toggle), excluding router & Strays
  sInp.value = "";
  getEl("#super-search-btn").dispatch("click", { button: 0 });
  assert.equal(getEl("#super-search-panel").hidden, false, "empty Cmd+K opens panel when archived workers exist");
  const emptyArchHtml = ssList.innerHTML;
  assert.ok(emptyArchHtml.includes("已归档任务"), "empty Cmd+K renders Archived tasks group heading");
  assert.ok(emptyArchHtml.includes('data-act="ss-tasks-toggle"'), "empty Cmd+K caps archived workers to 3 with expand toggle");
  assert.equal((emptyArchHtml.match(/class="ss-item"/g) || []).length, 3, "empty Cmd+K shows 3 archived tasks by default");
  assert.ok(emptyArchHtml.includes("旧版缓存淘汰复盘"), "empty Cmd+K includes earlier same-name archived run");
  assert.ok(emptyArchHtml.includes("ss-state-txt is-archived"), "archive-only run displays distinct Archived pill");
  assert.ok(!emptyArchHtml.includes("交接前的会话"), "empty Cmd+K never includes router handover archive");
  assert.ok(!emptyArchHtml.includes("整理前端性能优化笔记"), "empty Cmd+K excludes non-Calico Stray history");

  // Expand empty-query Cmd+K to reveal all 5 ended/archived Calico workers (2 ended-worker + 3 archived-worker)
  ssList.dispatch("click", { target: toggleBtn, button: 0 });
  assert.equal(T.getSearchFlat().length, 5, "expanded empty Cmd+K shows all 5 ended/archived Calico workers");
  assert.ok(ssList.innerHTML.includes("数据库分库迁移"), "expanded empty Cmd+K reveals >12h archive-only worker");
  assert.ok(ssList.innerHTML.includes("上周热点锁排查"), "expanded empty Cmd+K reveals earlier archived run of currently live worker");

  // Selecting an earlier archived run of a LIVE worker opens read-only drawer isolated from live pane & without leaving #/calico
  const reusedLiveIdx = T.getSearchFlat().findIndex((x) => x.task?.action?.histId === "h-reused-live");
  assert.ok(reusedLiveIdx >= 0, "earlier archived run of live worker present in Cmd+K list");
  const reusedTaskEl = {
    dataset: { taskIdx: String(reusedLiveIdx) },
    closest: (sel) => (sel === ".ss-item[data-task-idx]" ? reusedTaskEl : null),
  };
  ssList.dispatch("click", { target: reusedTaskEl, button: 0 });
  assert.equal(T.getView(), "calico", "opening archived worker stays in main Calico chat view");
  assert.equal(ctx.location.hash, "#/calico", "opening archived worker never navigates to #/h/...");
  assert.equal(T.getActiveWorker().key, "h:h-reused-live", "archive-only run gets distinct h:<id> drawer key");
  assert.equal(T.getActiveWorker().histId, "h-reused-live", "drawer pins to exact archived histId");
  assert.equal(T.getActiveWorker().paneId, "", "archived run of reused name must NOT hijack live pane");
  assert.equal(T.getActiveWorker().archiveOnly, true, "drawer opens in archiveOnly read-only mode");
  assert.equal(getEl("#wd-mp-popout").hidden, true, "archive-only drawer hides #/h/... popout that would expose resume controls");
  assert.equal(getEl("#wd-interject-btn").hidden, true, "archive-only drawer stays strictly read-only");
  assert.equal(getEl("#wd-composer").hidden, true, "archive-only drawer keeps composer hidden");

  // Searching with status prefix 已归档 / keyword 分库 finds >12h archive-only worker and opens via Enter
  T.closeWorkerDrawer({ immediate: true });
  getEl("#super-search-btn").dispatch("click", { button: 0 });
  sInp.value = "已归档 分库";
  sInp.dispatch("input", {});
  assert.equal(T.getSearchFlat().length, 1, "已归档 prefix + keyword finds >12h archived worker");
  assert.ok(ssList.innerHTML.includes("数据库<mark>分库</mark>迁移"), "highlights keyword without highlighting status prefix");
  assert.ok(!ssList.innerHTML.includes("<mark>已归档</mark>"), "status prefix not highlighted");
  sInp.dispatch("keydown", { key: "Enter" });
  assert.equal(T.getView(), "calico", "Enter on >12h archive-only worker keeps main chat view");
  assert.equal(ctx.location.hash, "#/calico", "Enter on >12h archive-only worker never navigates to #/h/...");
  assert.equal(T.getActiveWorker().key, "h:h-ancient-worker", "Enter opens >12h archived worker in read-only drawer");
  assert.equal(T.getActiveWorker().archiveOnly, true);

  // Recent inline search also surfaces >12h archived Calico worker and opens read-only drawer without #/h/...
  T.closeWorkerDrawer({ immediate: true });
  getEl("#recent-find-btn").dispatch("click", { button: 0 });
  rInp.value = "分库";
  rInp.dispatch("input", {});
  const rfArchHtml = getEl("#recent-list").innerHTML;
  assert.ok(rfArchHtml.includes("数据库<mark>分库</mark>迁移"), "inline filter finds >12h archived Calico worker");
  assert.ok(rfArchHtml.includes('data-archive-only="1"'), "inline filter marks archive-only Calico row");
  assert.ok(rfArchHtml.includes('href="#/calico"'), "inline filter does not link archive-only Calico row to #/h/...");
  const archClickItem = {
    dataset: { sideWorker: "db-migrate", paneId: "", histId: "h-ancient-worker", archiveOnly: "1" },
    closest: (sel) => (sel === "a.item[data-side-worker]" ? archClickItem : null),
  };
  getEl("#recent-list").dispatch("click", { target: archClickItem, button: 0 });
  assert.equal(T.getActiveWorker().key, "h:h-ancient-worker", "clicking inline filtered archived worker opens read-only drawer");
  assert.equal(T.getActiveWorker().archiveOnly, true);
  assert.equal(ctx.location.hash, "#/calico", "clicking inline filtered archived worker never navigates to #/h/...");

  for (const status of ["waiting", "retrying"]) {
    const [task] = T.searchTasksLocal("索引任务", [{ kind: "worker", title: "索引任务", id: "worker-test", route: { status } }]);
    assert.equal(task.stateLabel, "进行中", "global search groups " + status + " under the original active label");
    assert.equal(task.dotCls, "active");
  }

  // An FTS match in full worker text is absent from local summaries and history.
  T.closeWorkerDrawer({ immediate: true });
  getEl("#super-search-btn").dispatch("click", { button: 0 });
  setWorkerResults([
    { id: "wk-history-only", kind: "worker", title: "历史巡检", at: iso(60 * 48), snippet: "稀有索引标记出现在完整报告", route: { worker: "wk-history-only", status: "done", ended: true } },
    { id: "cache-hotfix", kind: "worker", title: "仍在执行", at: iso(1), snippet: "稀有索引标记", route: { worker: "cache-hotfix", status: "blocked", ended: false } },
  ]);
  sInp.value = "已归档 稀有索引标记";
  sInp.dispatch("input", {});
  assert.equal(T.getSearchFlat().length, 0, "new query clears previous choices while remote search is pending");
  for (const [id, timer] of Array.from(timers.entries())) {
    if (timer.ms === 180) { timers.delete(id); timer.fn(); }
  }
  assert.equal(workerRequests.at(-1), "稀有索引标记", "worker FTS receives the keyword without the status prefix");
  pendingFetchResolve({ ok: false, status: 503, headers: { get() { return ""; } } });
  await new Promise((r) => setImmediate(r));
  assert.equal(T.getSearchFlat().length, 1, "worker results survive chat search failure and respect the archived filter");
  assert.ok(ssList.innerHTML.includes("<mark>稀有索引标记</mark>出现在完整报告"), "indexed match uses its FTS snippet");
  T.setHist([{ id: "h-earlier-indexed-name", name: "wk-history-only", kind: "codex", session: "sess-earlier-indexed-name", created_by: "calico", ended: iso(60 * 72) }]);
  sInp.dispatch("keydown", { key: "Enter" });
  assert.equal(T.getActiveWorker().name, "wk-history-only", "worker absent from the boot snapshot opens by name");
  await new Promise((r) => setImmediate(r));
  assert.ok(workerDetailRequests.includes("wk-history-only"), "drawer fetches full details when the worker is absent from the snapshot");
  assert.ok(transcriptRequests.includes("sess-indexed-run"), "drawer opens the indexed run's transcript");
  assert.ok(!transcriptRequests.includes("sess-earlier-indexed-name"), "drawer skips the earlier same-name archive");

  // When the archive and worker FTS name the same session, retain one read-only row.
  T.closeWorkerDrawer({ immediate: true });
  getEl("#super-search-btn").dispatch("click", { button: 0 });
  T.setHist([{ id: "h-ancient-worker", name: "db-migrate", label: "数据库分库迁移", kind: "claude", session: "sess-ancient", created_by: "calico", ended: iso(60 * 48) }]);
  setWorkerResults([
    { id: "db-migrate", kind: "worker", title: "数据库分库迁移", snippet: "分库切换", route: { worker: "db-migrate", status: "done", ended: true, session: "sess-ancient", agent_kind: "claude", machine: "" } },
  ]);
  sInp.value = "分库";
  sInp.dispatch("input", {});
  for (const [id, timer] of Array.from(timers.entries())) {
    if (timer.ms === 180) { timers.delete(id); timer.fn(); }
  }
  pendingFetchResolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ results: [] }) });
  await new Promise((r) => setImmediate(r));
  assert.equal(T.getSearchFlat().length, 1, "matching indexed worker and archive are deduplicated by session");
  assert.equal(T.getSearchFlat()[0].task.action.histId, "h-ancient-worker");
  assert.equal(T.getSearchFlat()[0].task.action.archiveOnly, true);
  // Another agent's same session id is another conversation: its worker never merges into this archive.
  const crossAgent = T.searchTasksLocal("分库", [
    { id: "db-split", kind: "worker", title: "数据库分库切换", snippet: "分库切换", route: { worker: "db-split", status: "done", ended: true, session: "sess-ancient", agent_kind: "codex", machine: "" } },
  ]);
  assert.deepEqual(Array.from(crossAgent, (t) => t.action.histId || t.key).sort(), ["h-ancient-worker", "indexed-worker:db-split"],
    "the same session id under another agent stays its own row");

  // ── 5. Cmd+K memory scope results render in their own group and navigate to #/auto?tab=memory ──
  setWorkerResults([]);
  setMemoryResults([
    { id: "notes/cache-notes.md", kind: "memory", title: "缓存淘汰笔记", at: iso(15), snippet: "二级缓存回源策略记录", route: { scope: "memory", kind: "memory", rel: "memory/notes/cache-notes.md", path: "notes/cache-notes.md" } },
  ]);
  sInp.value = "回源";
  sInp.dispatch("input", {});
  for (const [id, timer] of Array.from(timers.entries())) {
    if (timer.ms === 180) { timers.delete(id); timer.fn(); }
  }
  pendingFetchResolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ results: [], total: 0, has_more: false }) });
  await new Promise((r) => setImmediate(r));
  assert.equal(T.getSearchFlat().length, 1, "Cmd+K surfaces memory scope hit");
  assert.equal(T.getSearchFlat()[0].kind, "memory", "flat entry carries kind=memory");
  assert.ok(ssList.innerHTML.includes(">记忆<") && ssList.innerHTML.includes("notes/cache-notes.md"), "renders Memory group heading and file path badge");
  sInp.dispatch("keydown", { key: "Enter" });
  assert.equal(getEl("#super-search").hidden, true, "Enter on memory hit closes super-search");
  assert.equal(ctx.location.hash, "#/auto?tab=memory", "Enter on memory hit navigates to memory tab");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	if out, err := runNodeTest(t, root, script); err != nil {
		t.Fatalf("sidebar task search contract VM test failed: %v\n%s", err, string(out))
	}
}
