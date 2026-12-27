package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSubtleLayeredDatesUIAndBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	appCSSPath := filepath.Join(tmpDir, "app.css")
	if err := os.WriteFile(appJSPath, inlinedAppJS(t), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(appCSSPath, AppCSS(), 0o600); err != nil {
		t.Fatalf("write app.css: %v", err)
	}

	// Guard served first-screen gzip size budget and log asset breakdown.
	servedAppJS, err := FS.ReadFile("app.js")
	if err != nil {
		t.Fatalf("FS.ReadFile(app.js): %v", err)
	}
	servedAppCSS, err := FS.ReadFile("app.css")
	if err != nil {
		t.Fatalf("FS.ReadFile(app.css): %v", err)
	}
	servedPanelsJS, err := FS.ReadFile("app-panels.js")
	if err != nil {
		t.Fatalf("FS.ReadFile(app-panels.js): %v", err)
	}
	appJSGz := gzipLen(servedAppJS)
	appCSSGz := gzipLen(servedAppCSS)
	panelsJSGz := gzipLen(servedPanelsJS)
	if appJSGz > 960*1024 {
		t.Fatalf("served app.js gzip = %d B, exceeds 960 KB budget", appJSGz)
	}
	firstScreen5Gz := 0
	for _, name := range []string{"index.html", "i18n.js", "cache.js", "quota.js", "app.js"} {
		b, rerr := FS.ReadFile(name)
		if rerr != nil {
			t.Fatalf("FS.ReadFile(%s): %v", name, rerr)
		}
		firstScreen5Gz += gzipLen(b)
	}
	if firstScreen5Gz > firstScreenGzipBudgetKiB*1024 {
		t.Fatalf("served first-screen 5-file gzip = %d B (%.2f KiB), exceeds %d KiB budget", firstScreen5Gz, float64(firstScreen5Gz)/1024.0, firstScreenGzipBudgetKiB)
	}
	t.Logf("served gzip: app.js=%d B (%.2f KiB), app-panels.js=%d B (%.2f KiB), app.css=%d B (%.2f KiB), first5=%d B (%.2f KiB)",
		appJSGz, float64(appJSGz)/1024.0, panelsJSGz, float64(panelsJSGz)/1024.0, appCSSGz, float64(appCSSGz)/1024.0, firstScreen5Gz, float64(firstScreen5Gz)/1024.0)

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const cssSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

// ── 1) CSS contracts: tabular-nums, frameless subtle tokens, light/dark neutral var(--fg-3), breakpoints, forced-colors, zero native emoji ──
const ruleOf = (sel) => {
  const esc = sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = cssSrc.match(new RegExp("(?:^|\\n)" + esc + "\\s*\\{([^}]*)\\}"));
  assert.ok(m, "expected CSS rule for " + sel);
  return m[1];
};
for (const sel of [".th-pop-date", ".side.is-plan-a #recent-list .side-day-head", ".ss-day-head"]) {
  const body = ruleOf(sel);
  assert.ok(body.includes("font-variant-numeric: tabular-nums"), sel + " must use tabular-nums");
  assert.ok(body.includes("color: var(--fg-3)"), sel + " must use calm monochrome var(--fg-3) for light & dark themes");
  assert.ok(!body.includes("box-shadow:"), sel + " must stay zero-shadow");
}
assert.ok(cssSrc.includes(".item .name .item-time") && !cssSrc.includes("item-age"), "sidebar item-time rule present; no session age styles left");
assert.ok(cssSrc.includes(".notepane .th-pop-date"), "notebook mobile/drawer breakpoint adjusts .th-pop-date");
assert.ok(cssSrc.includes(".side.is-plan-a #recent-list .side-day-head { padding: 8px 10px 3px; font-size: 11px; }"), "mobile <=760px breakpoint adjusts .side-day-head");
assert.ok(/@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.th-pop-date/.test(cssSrc), "forced-colors covers .th-pop-date");
assert.ok(/@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.item \.name \.item-time/.test(cssSrc), "forced-colors covers .item-time");
assert.ok(/@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.side-day-head/.test(cssSrc), "forced-colors covers .side-day-head");
for (const key of ['"side.startedAtTip"', '"side.endedAtTip"']) {
  assert.equal(i18nSrc.split(key).length - 1, 2, "i18n.js must define both zh and en entries for " + key);
}

// ── 2) Runtime harness with mockable local clock ──
let nowMs = new Date(2026, 11, 10, 14, 30, 0).getTime(); // 2026-12-10 14:30 local
const localIso = (y, mo, d, h, mi, s = 0) => new Date(y, mo - 1, d, h, mi, s).toISOString();

class FakeDate extends Date {
  constructor(...args) {
    if (args.length === 0) super(nowMs);
    else super(...args);
  }
  static now() { return nowMs; }
}

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function parseSSItems(html) {
  const out = [];
  const re = /<button\b[^>]*class="([^"]*)"[^>]*id="([^"]*)"[^>]*>/g;
  let m;
  while ((m = re.exec(String(html || ""))) !== null) {
    if (!m[1].split(/\s+/).includes("ss-item")) continue;
    const item = makeEl(m[2], "BUTTON");
    item.classList._setFromString(m[1]);
    out.push(item);
  }
  return out;
}
function makeEl(id = "", tag = "DIV") {
  const listeners = new Map();
  const el = {
    nodeType: 1,
    id, tagName: String(tag).toUpperCase(), hidden: false, _className: "", _html: "", textContent: "",
    title: "", value: "", checked: false, disabled: false, open: true,
    clientHeight: 600, scrollHeight: 900, scrollTop: 0, clientWidth: 400,
    dataset: {}, style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
    attrs: {}, children: [], _qs: {},
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === "class") this.classList._setFromString(v);
      if (k === "title") this.title = String(v);
    },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : (k === "href" ? this.href || null : null); },
    removeAttribute(k) { delete this.attrs[k]; },
    hasAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, currentTarget: el, button: 0, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(t) || [])]) fn(e);
      return e;
    },
    append() {}, prepend() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, insertBefore(c) { return c; },
    remove() {}, replaceWith() {}, focus() {}, blur() {}, select() {}, scrollTo() {}, scrollIntoView() {},
    querySelector(sel) {
      if (sel in this._qs) return this._qs[sel];
      const child = makeEl("", "DIV");
      this._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) {
      if (sel === ".ss-item" && this.id === "super-search-list") return parseSSItems(this._html);
      return [];
    },
    closest() { return null; }, contains() { return false; }, matches() { return false; },
    getBoundingClientRect() { return { top: 0, bottom: 100, left: 0, right: 300, width: 300, height: 100 }; },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v || ""); },
  };
  el.classList = makeClassList(el);
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<El " + el.tagName + "#" + el.id + ">", enumerable: false });
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) {
    const el = makeEl(id, tag);
    el.parentElement = makeEl(id + ":parent", "DIV");
    byId.set(id, el);
  }
  return byId.get(id);
};
const storage = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl("", tag),
  createDocumentFragment: () => makeEl("", "FRAG"),
  getElementById: (id) => getEl(id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel.startsWith("#")) return getEl(sel.slice(1));
    return getEl("sel:" + sel);
  },
  querySelectorAll: (sel) => (sel === ".ss-item" ? parseSSItems(getEl("super-search-list").innerHTML) : []),
  addEventListener() {}, removeEventListener() {},
};
for (const hiddenId of ["super-search", "super-search-panel", "thread-drawer", "worker-drawer", "file-view", "recent-inline", "recent-inline-cnt", "notes-pane"]) {
  getEl(hiddenId).hidden = true;
}

const ctx = {
  console: { log() {}, warn() {}, error() {}, info() {} },
  Math, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Proxy, Reflect, Intl, AbortController,
  Date: FakeDate,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
  performance: { now: () => nowMs },
  document: doc,
  location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
  history: { state: {}, replaceState() {}, pushState() {}, back() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", userAgent: "Safari" },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  CSS: { escape: (s) => String(s), supports: () => false },
  HTMLDialogElement: { prototype: {} },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  innerWidth: 1440, innerHeight: 900,
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, results: [], total: 0, has_more: false }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js must end with boot()");
const hook = [
  "  globalThis.__T = {",
  "    dayBounds, toValidTs, formatHHMM24, localCalendarDayKey, formatSubtleDayLabel, formatCompactElapsed, formatCalendarTimeCompact, fullTime,",
  "    notebookTasksFingerprint, itemSpec, patchSidebarItemInPlace, renderSessions, renderSide, renderCalicoThreadsMenu, setExtAll: (v) => { extAll = !!v; },",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setHist: (h) => { hist = h; },",
  "    setExt: (e) => { ext = e; },",
  "    setNotebookData: (d) => { notebookData = d; _nbLoadSettled = true; },",
  "    setRecentFind: (open, q) => { recentFindOpen = !!open; recentFindQuery = String(q || ''); },",
  "    getSearchFlat: () => searchFlat,",
  "    getSearchIdx: () => searchIdx,",
  "    getActiveWorker: () => ({ key: activeWorkerKey, name: wdWorkerName, paneId: wdPaneId, histId: wdHistId, archiveOnly: wdArchiveOnly }),",
  "    closeWorkerDrawer,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__T;
const I = ctx.CalicoI18n;

// ── 3) Date helper boundary matrix (today / yesterday / same-year / cross-year / Jan1->Dec31 / missing / Go zero-time / 00:05) ──
const tsTodayEarly = localIso(2026, 12, 10, 0, 5);
const tsTodayNow = localIso(2026, 12, 10, 14, 18);
const tsYesterdayLate = localIso(2026, 12, 9, 23, 59);
const tsSameYear = localIso(2026, 12, 8, 9, 42);
const tsCrossYear = localIso(2025, 12, 8, 19, 15);

assert.equal(T.formatSubtleDayLabel(tsTodayNow, { hideToday: true }), "", "ZH today with hideToday omits date");
assert.equal(T.formatSubtleDayLabel(tsTodayEarly, { hideToday: false }), "今天", "ZH today group label is 今天");
assert.equal(T.formatSubtleDayLabel(tsYesterdayLate, { hideToday: true }), "昨天", "ZH yesterday is 昨天");
assert.equal(T.formatSubtleDayLabel(tsSameYear, { hideToday: true }), "12-08", "ZH same-year cross-day is MM-DD");
assert.equal(T.formatSubtleDayLabel(tsCrossYear, { hideToday: true }), "2025-12-08", "ZH cross-year is YYYY-MM-DD");

I.setLang("en", { notify: false, persist: false });
assert.equal(T.formatSubtleDayLabel(tsTodayNow, { hideToday: true }), "", "EN today with hideToday omits date");
assert.equal(T.formatSubtleDayLabel(tsTodayEarly, { hideToday: false }), "Today", "EN today group label is Today");
assert.equal(T.formatSubtleDayLabel(tsYesterdayLate, { hideToday: true }), "Yesterday", "EN yesterday is Yesterday");
assert.equal(T.formatSubtleDayLabel(tsSameYear, { hideToday: true }), "12-08", "EN same-year cross-day is MM-DD");
assert.equal(T.formatSubtleDayLabel(tsCrossYear, { hideToday: true }), "2025-12-08", "EN cross-year is YYYY-MM-DD");
assert.equal(T.formatHHMM24(tsTodayEarly), "00:05", "EN formatHHMM24 at 00:05 outputs 00:05 (never 24:05)");
I.setLang("zh", { notify: false, persist: false });

for (const bad of ["", null, undefined, 0, NaN, "not-a-date", "0001-01-01T00:00:00Z"]) {
  assert.equal(T.toValidTs(bad), 0, "invalid/zero ts rejected: " + String(bad));
  assert.equal(T.formatSubtleDayLabel(bad, { hideToday: true }), "", "invalid/zero ts produces empty subtle label");
  assert.equal(T.formatHHMM24(bad), "", "invalid/zero ts produces empty HH:MM");
  assert.equal(T.formatCompactElapsed(bad), "", "invalid/zero ts produces empty elapsed");
}

assert.equal(T.formatCompactElapsed(nowMs - 25 * 1000), "<1m", "<60s renders <1m");
assert.equal(T.formatCompactElapsed(nowMs + 5 * 1000), "<1m", "slight future clock skew clamps to <1m");
assert.equal(T.formatCompactElapsed(nowMs - 12 * 60 * 1000), "12m", "12 minutes renders 12m");
assert.equal(T.formatCompactElapsed(nowMs - 3 * 3600 * 1000), "3h", "3 hours renders 3h");
assert.equal(T.formatCompactElapsed(nowMs - 50 * 3600 * 1000), "2d", "50 hours renders 2d");

// Cross-year yesterday boundary: Jan 1 -> Dec 31 of previous year is "昨天"/"Yesterday", Dec 30 is "2026-12-30"
const savedNow = nowMs;
nowMs = new Date(2027, 0, 1, 8, 0, 0).getTime();
assert.equal(T.formatSubtleDayLabel(localIso(2026, 12, 31, 22, 0), { hideToday: true }), "昨天", "Jan 1 treats Dec 31 as 昨天");
assert.equal(T.formatSubtleDayLabel(localIso(2026, 12, 30, 22, 0), { hideToday: true }), "2026-12-30", "Jan 1 formats Dec 30 with year 2026-12-30");
nowMs = savedNow;

// ── 4) Layer 1: Notebook Topics & Tasks (#calico-threads-list) ──
const fp1 = T.notebookTasksFingerprint({ tasks: [{ id: "tk1", title: "T", updated_at: tsTodayNow }] });
const fp2 = T.notebookTasksFingerprint({ tasks: [{ id: "tk1", title: "T", updated_at: tsYesterdayLate }] });
assert.notEqual(fp1, fp2, "notebookTasksFingerprint invalidates when updated_at changes");

const oneMachine = [{ id: "", name: "local", local: true, online: true }];
T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
T.setSup({
  router: { status: "idle", alive: true },
  entries: [
    { id: "e-today-1", role: "user", text: "今天的新需求", topic: "当天话题", at: tsTodayNow },
    { id: "e-today-2", role: "calico", text: "收到，马上推进", topic: "当天话题", at: tsTodayNow, re: { entry: "e-today-1" } },
    { id: "e-today-3", role: "user", text: "好的继续", topic: "当天话题", at: tsTodayNow, re: { entry: "e-today-2" } },
  ],
  topics: [
    { root_id: "e-today-1", latest_id: "e-today-3", latest_at: tsTodayNow, latest_role: "user", topic: "当天话题", total_count: 3, entry_ids: ["e-today-1", "e-today-2", "e-today-3"] },
    { root_id: "r-yest", latest_id: "l-yest", latest_at: tsYesterdayLate, latest_role: "calico", topic: "昨日联调", title: "昨日联调", total_count: 4 },
    { root_id: "r-md", latest_id: "l-md", latest_at: tsSameYear, latest_role: "calico", topic: "缓存压测", title: "缓存压测", total_count: 5 },
    { root_id: "r-yr", latest_id: "l-yr", latest_at: tsCrossYear, latest_role: "calico", topic: "年度归档", title: "年度归档", total_count: 6 },
    { root_id: "r-tk-today", latest_id: "l-tk-today", latest_at: tsTodayNow, latest_role: "user", topic: "当天任务", title: "当天任务", total_count: 2, progress: { task_id: "tk-today", done: 1, total: 3 } },
    { root_id: "r-tk-yest", latest_id: "l-tk-yest", latest_at: tsYesterdayLate, latest_role: "user", topic: "跨天任务", title: "跨天任务", total_count: 2, progress: { task_id: "tk-yest", done: 2, total: 4 } },
    { root_id: "r-tk-yr", latest_id: "l-tk-yr", latest_at: tsCrossYear, latest_role: "user", topic: "去年遗留任务", title: "去年遗留任务", total_count: 2 },
    { root_id: "r-tk-notime", latest_id: "l-tk-notime", latest_at: "", latest_role: "user", topic: "缺时间兜底任务", title: "缺时间兜底任务", total_count: 1 },
  ],
  pinned_topics: ["无时间戳置顶"],
  workers: [],
  pending: [],
  pinned: [],
});
T.setNotebookData({
  date: "2026-12-10",
  tasks: [
    { id: "tk-today", kind: "task", title: "当天任务", topic: "当天任务", tone: "active", progress_done: 1, progress_total: 3, updated_at: tsTodayNow },
    { id: "tk-yest", kind: "task", title: "跨天任务", topic: "跨天任务", tone: "idle", progress_done: 2, progress_total: 4, updated_at: tsYesterdayLate },
    { id: "tk-crossyr", kind: "task", title: "去年遗留任务", topic: "去年遗留任务", tone: "idle", updated_at: tsCrossYear },
    { id: "tk-notime", kind: "task", title: "缺时间兜底任务", topic: "缺时间兜底任务", tone: "idle" },
  ],
  plans: [],
  artifacts: [],
  timers: [],
});
T.renderCalicoThreadsMenu();
const thHtml = getEl("calico-threads-list").innerHTML;

const cardByTitle = (title) => {
  const cards = thHtml.split('<div class="th-card');
  const hit = cards.find((c) => c.includes('<div class="th-pop-title">' + title + "</div>"));
  assert.ok(hit, "expected notebook card with exact pure title: " + title);
  return hit;
};

// Pure titles preserved, today items have ZERO .th-pop-date
assert.equal(cardByTitle("当天话题").includes("th-pop-date"), false, "today topic has zero visual date noise");
assert.equal(cardByTitle("当天任务").includes("th-pop-date"), false, "today task has zero visual date noise");
assert.equal(cardByTitle("缺时间兜底任务").includes("th-pop-date"), false, "missing-timestamp task omits .th-pop-date cleanly");
assert.equal(cardByTitle("无时间戳置顶").includes("th-pop-date"), false, "pinned fallback without timestamp omits .th-pop-date cleanly");

// Cross-day items show subtle short date + full local datetime tooltip
const yestTopicCard = cardByTitle("昨日联调");
assert.ok(yestTopicCard.includes('class="th-pop-date"') && yestTopicCard.includes(">昨天</time>"), "yesterday topic renders 昨天");
assert.ok(yestTopicCard.includes('title="' + T.fullTime(tsYesterdayLate) + '"'), "yesterday topic date has full local datetime title");

const mdTopicCard = cardByTitle("缓存压测");
assert.ok(mdTopicCard.includes(">12-08</time>"), "same-year cross-day topic renders 12-08");

const yrTopicCard = cardByTitle("年度归档");
assert.ok(yrTopicCard.includes(">2025-12-08</time>"), "cross-year topic renders 2025-12-08");

const yestTaskCard = cardByTitle("跨天任务");
assert.ok(yestTaskCard.includes(">2/4<"), "cross-day checklist task keeps concise progress stat");
assert.equal(yestTaskCard.includes("th-pop-date"), false, "cross-day checklist task suppresses visual .th-pop-date so title stays readable and date never crowds progress");
assert.ok(yestTaskCard.includes(T.fullTime(tsYesterdayLate)), "cross-day checklist task still preserves full local datetime in title tooltip");

const crossYrTaskCard = cardByTitle("去年遗留任务");
assert.ok(crossYrTaskCard.includes(">2025-12-08</time>"), "cross-year task without progress or cue keeps subtle 2025-12-08");

// EN locale renders Yesterday
I.setLang("en", { notify: false, persist: false });
T.renderCalicoThreadsMenu();
assert.ok(getEl("calico-threads-list").innerHTML.includes(">Yesterday</time>"), "EN notebook renders Yesterday");
I.setLang("zh", { notify: false, persist: false });

// Midnight rollover flips today's topic to 昨天 automatically, while progress task updates tooltip without cluttering row tail
nowMs = new Date(2026, 11, 11, 0, 1, 0).getTime();
T.renderCalicoThreadsMenu();
const afterMidnightHtml = getEl("calico-threads-list").innerHTML;
const todayTopicFlipped = afterMidnightHtml.split('<div class="th-card').find((c) => c.includes('<div class="th-pop-title">当天话题</div>'));
assert.ok(todayTopicFlipped && todayTopicFlipped.includes(">昨天</time>"), "midnight rollover updates previous-day topic to 昨天");
const todayTaskFlipped = afterMidnightHtml.split('<div class="th-card').find((c) => c.includes('<div class="th-pop-title">当天任务</div>'));
assert.ok(todayTaskFlipped && !todayTaskFlipped.includes("th-pop-date") && todayTaskFlipped.includes(T.fullTime(tsTodayNow)), "midnight rollover keeps visual date quiet on progress task while adding full datetime tooltip");
nowMs = savedNow;

// ── 5) Layer 2a: Sidebar live rows (#live-list): an idle one's last send, nothing on the rest; in-place patch ──
const start12m = new Date(nowMs - 12 * 60 * 1000).toISOString();
const start2h = new Date(nowMs - 2 * 3600 * 1000).toISOString();
const idleAgent = { pane_id: "w5:p1", name: "claude-5", topic: "整理日志", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/api", created_at: start2h, sent_at: start12m };
const liveAgents = [
  { pane_id: "w1:p1", name: "wk-run", label: "跑压测脚本", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/api", created_at: start12m, sent_at: start12m },
  { pane_id: "w2:p1", name: "wk-blk", label: "等确认部署", kind: "claude", status: "blocked", is_agent: true, cwd: "/tmp/web", created_at: start2h },
  { pane_id: "w3:p1", name: "wk-wait", label: "等待子任务", kind: "agy", status: "waiting", is_agent: true, cwd: "/tmp/api", created_at: start12m },
  { pane_id: "w4:p1", name: "wk-done", label: "刚完工任务", kind: "codex", status: "done", is_agent: true, cwd: "/tmp/api", created_at: start12m, sent_at: start12m },
  idleAgent,
  { pane_id: "w6:p1", name: "claude-6", topic: "没发过消息", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/b", created_at: start12m },
];
const liveWorkers = [
  { name: "wk-run", label: "跑压测脚本", pane_id: "w1:p1", kind: "codex", status: "working", ended: false, created_at: start12m },
  { name: "wk-blk", label: "等确认部署", pane_id: "w2:p1", kind: "claude", status: "blocked", ended: false, created_at: start2h },
  { name: "wk-wait", label: "等待子任务", pane_id: "w3:p1", kind: "agy", status: "waiting", ended: false, created_at: start12m },
  { name: "wk-done", label: "刚完工任务", pane_id: "w4:p1", kind: "codex", status: "done", ended: false, created_at: start12m },
  { name: "wk-arch-today", label: "今日已归档", kind: "codex", status: "done", ended: true, session: "s-t1", created_at: localIso(2026, 12, 10, 8, 0), ended_at: localIso(2026, 12, 10, 9, 30) },
  { name: "wk-arch-yest", label: "昨日已停止", kind: "claude", status: "done", ended: true, stopped: true, session: "s-y1", created_at: localIso(2026, 12, 9, 17, 0), ended_at: localIso(2026, 12, 9, 18, 45) },
  { name: "wk-arch-old", label: "跨年已休眠", kind: "codex", status: "done", ended: true, session: "s-o1", created_at: localIso(2025, 12, 8, 18, 0), ended_at: tsCrossYear },
];
T.setState({ ok: true, agents: liveAgents, shells: [], machines: oneMachine });
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: liveWorkers, pending: [], pinned: [] });
T.setExt([]);
T.setHist([
  { id: "h-today", name: "usr-today", title: "今日历史会话", kind: "claude", cwd: "/tmp/a", ended: localIso(2026, 12, 10, 11, 20) },
  { id: "h-yest", name: "usr-yest", title: "昨日历史会话", kind: "codex", cwd: "/tmp/b", ended: localIso(2026, 12, 9, 21, 5) },
  { id: "h-md", name: "usr-md", title: "前日历史会话", kind: "codex", cwd: "/tmp/c", ended: tsSameYear },
  { id: "h-yr", name: "usr-yr", title: "去年历史会话", kind: "claude", cwd: "/tmp/d", ended: tsCrossYear },
  { id: "h-notime", name: "usr-none", title: "无时间历史会话", kind: "claude", cwd: "/tmp/e", ended: "" },
  { id: "h-calico-md", name: "wk-arch-md", label: "同月跨天归档", created_by: "calico", kind: "claude", session: "s-md", cwd: "/tmp/f", ended: tsSameYear },
  { id: "h-calico-notime", name: "wk-arch-none", label: "无时间归档", created_by: "calico", kind: "claude", session: "s-none", cwd: "/tmp/g", ended: "" },
]);
T.setExtAll(true);
T.renderSide();

const liveHtml = getEl("live-list").innerHTML;
const liveRowOf = (pane) => liveHtml.match(new RegExp("<li[^>]*>(?:(?!</li>)[\\s\\S])*" + pane.replace(":", "%3A") + "(?:(?!</li>)[\\s\\S])*</li>"))?.[0] || "";
const runRow = liveRowOf("w1:p1");
const blkRow = liveRowOf("w2:p1");
const waitRow = liveRowOf("w3:p1");
const doneRow = liveRowOf("w4:p1");

assert.equal([runRow, blkRow, waitRow, doneRow].some((r) => /item-age|item-time/.test(r)), false, "working, asking, waiting and unread rows show their state, never their age, round time or send time");
assert.ok(liveRowOf("w5:p1").includes('<time class="item-time" data-sent datetime="' + start12m + '" title="上次发送 · ' + T.fullTime(start12m) + '">12 分钟前</time>'), "an idle row shows its last send, the full time on hover");
assert.equal(liveRowOf("w6:p1").includes("item-time"), false, "never sent: no time, never its creation time");

// The send time's words age off the row's signature (no rebuild); a patch for another reason updates them in place,
// and an idle row that starts working drops its time with a clean replacement.
const li = makeEl("", "LI");
const aEl = makeEl("", "A"); aEl.className = "item has-time is-read-done";
const nmEl = makeEl("", "SPAN");
const timeEl = makeEl("", "TIME"); timeEl.textContent = "12 分钟前";
const nameEl = makeEl("", "DIV");
nameEl._qs[".nm"] = nmEl;
nameEl._qs[".item-st-badge"] = null;
nameEl._qs[".item-time"] = timeEl;
aEl._qs[".glyph"] = makeEl("", "SPAN");
aEl._qs[".name"] = nameEl;
aEl._qs[".sub"] = makeEl("", "DIV");
aEl._qs[".dot"] = makeEl("", "SPAN");
li._qs["a.item"] = aEl;
li._qs[".item-th-btn"] = null;
li._qs[".item-close-btn"] = null;
const spec12m = T.itemSpec(idleAgent);
nowMs = savedNow + 60 * 1000;
const spec13m = T.itemSpec(idleAgent);
assert.equal(spec13m.sig, spec12m.sig, "a minute passing leaves the signature alone");
assert.equal(T.patchSidebarItemInPlace(li, spec13m), true, "patchSidebarItemInPlace patches an idle row in place");
assert.equal(timeEl.textContent, "13 分钟前", "and its send time's words with it");
const specWork = T.itemSpec({ ...idleAgent, status: "working" });
assert.equal(T.patchSidebarItemInPlace(li, specWork), false, "idle -> working drops the time with a clean replacement");
nowMs = savedNow;

// ── 6) Layer 2b: Sidebar history (#recent-list) grouped by local calendar day with HH:MM per row ──
const recentHtml = getEl("recent-list").innerHTML;
const recentHeaders = [...recentHtml.matchAll(/<li class="side-day-head"[^>]*>([^<]+)<\/li>/g)].map((m) => m[1]);
assert.deepEqual(recentHeaders, ["今天", "昨天", "12-08", "2025-12-08", "更早"], "ZH #recent-list groups by local calendar day in order");
assert.ok(recentHtml.includes('>11:20</time>') && recentHtml.includes('>21:05</time>') && recentHtml.includes('>09:42</time>') && recentHtml.includes('>19:15</time>'), "#recent-list rows display HH:MM only");
assert.ok(recentHtml.includes('title="' + T.fullTime(tsCrossYear) + '"'), "#recent-list HH:MM carries full local datetime hover title");
assert.equal(/天前/.test(recentHtml), false, "#recent-list never renders vague N 天前");
const noTimeRecentRow = recentHtml.match(/<li><a[^>]*h-notime[\s\S]*?<\/li>/)?.[0] || "";
assert.equal(noTimeRecentRow.includes("item-time"), false, "missing-timestamp history row omits .item-time");

// Collapsed mode keeps 3 rows + expand button, still grouped cleanly
T.setExtAll(false);
T.renderSide();
const collapsedRecentHtml = getEl("recent-list").innerHTML;
assert.equal((collapsedRecentHtml.match(/href="#\/h\//g) || []).length, 3, "collapsed #recent-list keeps 3-row cap");
assert.ok(collapsedRecentHtml.includes('data-act="recent-expand"'), "collapsed #recent-list keeps expand button");

// Inline status filter "已归档" day-groups archived workers in #recent-list
T.setRecentFind(true, "已归档");
T.renderSide();
const findArchHtml = getEl("recent-list").innerHTML;
const findArchHeaders = [...findArchHtml.matchAll(/<li class="side-day-head"[^>]*>([^<]+)<\/li>/g)].map((m) => m[1]);
assert.deepEqual(findArchHeaders, ["今天", "昨天", "12-08", "2025-12-08", "更早"], "inline filter 已归档 groups archived workers by day");
assert.ok(findArchHtml.includes('>09:30</time>') && findArchHtml.includes('>18:45</time>'), "inline filter 已归档 shows HH:MM per row");
assert.equal(/天前/.test(findArchHtml), false, "inline filter never shows vague N 天前");
T.setRecentFind(false, "");

// ── 7) Layer 2c: Cmd+K Archived Workers (#super-search-list) grouped by day + HH:MM + keyboard/drawer intact ──
getEl("super-search-btn").dispatch("click");
const ssList = getEl("super-search-list");
// Expand all archived tasks so all 5 days appear
const expandBtn = { closest: (sel) => (sel === "[data-act=ss-tasks-toggle]" ? expandBtn : null) };
ssList.dispatch("click", { target: expandBtn });
const ssArchHtml = ssList.innerHTML;
const ssHeaders = [...ssArchHtml.matchAll(/<div class="ss-day-head"[^>]*>([^<]+)<\/div>/g)].map((m) => m[1]);
assert.deepEqual(ssHeaders, ["今天", "昨天", "12-08", "2025-12-08", "更早"], "Cmd+K archived workers group by local calendar day");
assert.ok(ssArchHtml.includes('>09:30</span>') && ssArchHtml.includes('>18:45</span>') && ssArchHtml.includes('>09:42</span>') && ssArchHtml.includes('>19:15</span>'), "Cmd+K archived rows display HH:MM");
assert.ok(ssArchHtml.includes('title="' + T.fullTime(tsCrossYear) + '"'), "Cmd+K archived .ss-when carries full local datetime hover title");
assert.equal(/天前/.test(ssArchHtml), false, "Cmd+K archived list never renders vague N 天前");
assert.equal(T.getSearchFlat().length, 5, "all 5 archived workers remain selectable in searchFlat (day headers skipped)");

// Keyboard navigation + Enter opens archived worker drawer cleanly (skipping .ss-day-head)
const sInp = getEl("super-search-input");
sInp.dispatch("keydown", { key: "ArrowDown" });
assert.equal(T.getSearchIdx(), 1, "ArrowDown moves cleanly to second archived worker across day header");
sInp.dispatch("keydown", { key: "Enter" });
assert.equal(T.getActiveWorker().name, "wk-arch-yest", "Enter opens selected archived worker in drawer");
T.closeWorkerDrawer({ immediate: true });

// EN locale parity for Cmd+K archived day headers and running task elapsed duration
I.setLang("en", { notify: false, persist: false });
T.setExtAll(true);
T.renderSide();
const recentEnHeaders = [...getEl("recent-list").innerHTML.matchAll(/<li class="side-day-head"[^>]*>([^<]+)<\/li>/g)].map((m) => m[1]);
assert.deepEqual(recentEnHeaders, ["Today", "Yesterday", "12-08", "2025-12-08", "Earlier"], "EN #recent-list day headers match locale");
assert.ok(getEl("live-list").innerHTML.includes('title="Last sent · ' + T.fullTime(start12m) + '">12m ago</time>'), "EN idle row send time and its tooltip");

getEl("super-search-btn").dispatch("click");
sInp.value = "进行中";
sInp.dispatch("input");
const liveSearchHtml = ssList.innerHTML;
assert.ok(liveSearchHtml.includes(">12m</span>") && liveSearchHtml.includes('title="Started '), "Cmd+K live worker search shows elapsed duration + Started hover");

console.log("SUBTLE_LAYERED_DATES_ALL_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath, appCSSPath)
	if err != nil {
		t.Fatalf("subtle layered dates test failed: %v\n%s", err, string(out))
	}
}
