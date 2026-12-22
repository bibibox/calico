package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTopicSearchKissContract locks the Plan A topic-search & Cmd+K topic-jump contracts:
//   - Global Cmd+K: 0ms local topic hits + 180ms concurrent scope=topic merge with dedup,
//     top-3 collapse + expand toggle, Topics -> Conversations -> Tasks -> Memory order,
//     and strict DOM/count invariance when zero topics match.
//   - Topic filter mode (opened from Notebook [data-th-search]): #super-search-scope chip,
//     empty-input browse breaking the 30-item notebook cap, 180ms scope=topic&limit=30,
//     filtering out topic:thread:* and non-main thread noise, strict /^e\d+$/ entry guard
//     preventing worker slugs like "audit2" from hitting ?entry=, 404 fallback to ?topic=,
//     0-hit widen-to-all button, Backspace chip removal with IME protection, and close reset.
//   - Notebook DOM: [data-th-search] anti-bubble (no fold/expand side effects), bottom
//     "搜索更早话题…" / solo "搜索历史话题…" triggers, and zero-bloat compact state.
func TestTopicSearchKissContract(t *testing.T) {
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
	i18nJS := readRepo(filepath.Join("web", "i18n.js"))

	mustContain := func(haystack, needle, what string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("topic search static contract: %s missing %q", what, needle)
		}
	}

	if strings.Contains(indexHTML, `id="super-search-scope"`) {
		t.Errorf("topic search static contract: redundant #super-search-scope chip must be removed from web/index.html")
	}
	if strings.Contains(appCSS, `.ss-scope-chip`) {
		t.Errorf("topic search static contract: redundant .ss-scope-chip CSS must be removed from web/app.css")
	}
	mustContain(indexHTML, `id="super-search-scopes"`, "3-state scope tablist in .ss-bar")
	mustContain(indexHTML, `data-ss-scope="topic"`, "topic scope tab in #super-search-scopes")
	mustContain(appCSS, `.ss-empty-act`, "topic empty-state widen button CSS")
	mustContain(appCSS, `.np-th-search-btn`, "notebook history heading search button CSS")
	mustContain(appCSS, `.np-th-search-more`, "notebook history footer search trigger CSS")

	keys := []string{
		"search.groupTopics", "search.groupRecentTopics", "search.viewAll", "search.placeholderTopic", "search.scopeTopic",
		"search.emptyTopic", "search.widenAll", "search.hintTopicBrowse",
		"search.hintTopicInput", "search.hintTopicJump", "search.hintTopicEmpty",
		"search.topicsExpandShown", "search.topicMsgCount", "search.topicNotFound",
		"notes.searchHistoryTopics", "notes.searchHistoryTopicsEllipsis", "notes.searchMoreHistory",
	}
	for _, k := range keys {
		if n := strings.Count(i18nJS, `"`+k+`":`); n < 2 {
			t.Errorf("i18n key %s must exist in both D.zh and D.en (found %d)", k, n)
		}
	}

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const appSrc = bundle.readWebAppJS();
const threadSrc = bundle.readWebAppThreadJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "app.js keeps boot tail marker");

function makeClassList() {
  const set = new Set();
  return {
    add() { for (const c of arguments) if (c) set.add(c); },
    remove() { for (const c of arguments) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
  };
}

function makeEl(id = "") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id,
    tagName: "DIV",
    hidden: false,
    disabled: false,
    inert: false,
    value: "",
    textContent: "",
    innerHTML: "",
    placeholder: "",
    title: "",
    scrollTop: 0,
    scrollHeight: 0,
    clientHeight: 240,
    offsetHeight: 36,
    offsetWidth: 300,
    clientWidth: 300,
    offsetParent: {},
    isConnected: true,
    children: [],
    parentNode: null,
    parentElement: null,
    dataset: {},
    style: { setProperty() {}, removeProperty() {} },
    classList: makeClassList(),
    _qs: {},
    append() {}, appendChild() {}, removeChild() {}, replaceChild() {}, insertBefore() {}, remove() {}, after() {},
    matches() { return false; },
    click() { el.dispatch("click", { button: 0 }); },
    requestSubmit() { el.dispatch("submit", {}); },
    setAttribute(k, v) {
      attrs.set(k, String(v));
      if (k === "placeholder") el.placeholder = String(v);
      if (k === "title") el.title = String(v);
    },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    hasAttribute(k) { return attrs.has(k); },
    removeAttribute(k) { attrs.delete(k); },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    removeEventListener(ev, fn) {
      const arr = listeners.get(ev);
      if (!arr) return;
      const i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    dispatch(ev, extra = {}) {
      const event = {
        type: ev,
        target: el,
        defaultPrevented: false,
        propagationStopped: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this.propagationStopped = true; },
        ...extra,
      };
      for (const fn of (listeners.get(ev) || []).slice()) fn(event);
      return event;
    },
    focus() { el._focused = true; doc.activeElement = el; },
    blur() { el._focused = false; if (doc.activeElement === el) doc.activeElement = null; },
    select() {},
    scrollIntoView() {},
    contains(n) { return n === el; },
    closest(sel) {
      if (sel === "#" + el.id) return el;
      return null;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll() { return []; },
    getBoundingClientRect() { return { top: 0, bottom: 36, left: 0, right: 200, width: 200, height: 36 }; },
    getAnimations() { return []; },
  };
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
    if (sel === "#super-search" || sel === "#super-search-panel" ||
        sel === "#super-search-clear" || sel === "#super-search-meta" || sel === "#super-search-head" ||
        sel === "#thread-drawer" || sel === "#thread-scrim" || sel === "#worker-drawer" ||
        sel === "#file-view" || sel === "#calico-menu" || sel === "#quota-popover") {
      el.hidden = true;
    }
    if (sel === "#super-search-scopes") {
      const tabs = ["all", "mine", "topic"].map((sc) => {
        const b = makeEl("ss-tab-" + sc);
        b.dataset.ssScope = sc;
        b.closest = (s) => (s === "[data-ss-scope]" ? b : null);
        return b;
      });
      el._tabs = tabs;
      el.querySelectorAll = (s) => (s === "[data-ss-scope]" ? tabs : []);
    }
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}

const docListeners = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus() { return true; },
  querySelector(sel) {
    if (sel === "dialog[open]") return null;
    return getEl(sel);
  },
  querySelectorAll() { return []; },
  getElementById(id) { return getEl("#" + id); },
  createElement(tag) { const el = makeEl(tag); el.tagName = tag.toUpperCase(); return el; },
  addEventListener(ev, fn) {
    if (!docListeners.has(ev)) docListeners.set(ev, []);
    docListeners.get(ev).push(fn);
  },
  removeEventListener() {},
};

const storage = new Map();
const timers = new Map();
let nextTimerId = 1;
const searchRequests = [];
const topicViewRequests = [];
const toasts = [];
let mockChatRes = { results: [], total: 0, has_more: false };
let mockTopicRes = { results: [], total: 0, has_more: false };
let mockWorkerRes = { results: [], total: 0, has_more: false };
let mockMemoryRes = { results: [], total: 0, has_more: false };
let mockTopicViews = new Map();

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
  matchMedia(q) {
    const matches = q === "(prefers-reduced-motion: reduce)" || q === "(pointer: fine)";
    return { matches, addEventListener() {}, addListener() {}, removeEventListener() {} };
  },
  MutationObserver: class { observe() {} disconnect() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape(s) { return String(s); }, supports() { return true; } },
  URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID() { return "kiss-uuid-" + storage.size; } },
  performance: { now() { return 1000; } },
  requestAnimationFrame(fn) { try { fn(1000); } catch (e) {} return 0; },
  cancelAnimationFrame() {},
  setTimeout(fn, ms) { const id = nextTimerId++; timers.set(id, { fn, ms }); return id; },
  clearTimeout(id) { timers.delete(id); },
  setInterval() { return 0; }, clearInterval() {},
  queueMicrotask,
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event, CustomEvent,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle() { return { getPropertyValue() { return ""; } }; },
  getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
  fetch: (url) => {
    const u = String(url);
    if (u.startsWith("/api/super/search")) {
      const params = new URL(u, "https://example.test").searchParams;
      const scope = params.get("scope") || "chat";
      searchRequests.push({ scope, q: params.get("q") || "", limit: params.get("limit") || "" });
      const payload = scope === "topic" ? mockTopicRes
        : scope === "worker" ? mockWorkerRes
        : scope === "memory" ? mockMemoryRes
        : mockChatRes;
      return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => payload });
    }
    if (u.startsWith("/api/super/topics/view")) {
      const params = new URL(u, "https://example.test").searchParams;
      const entry = params.get("entry") || "";
      const topic = params.get("topic") || "";
      topicViewRequests.push({ entry, topic });
      const key = entry ? "entry:" + entry : "topic:" + topic;
      const payload = mockTopicViews.get(key);
      if (!payload) {
        return Promise.resolve({ ok: false, status: 404, statusText: "Not Found", headers: { get() { return ""; } }, json: async () => ({ error: "topic not found" }) });
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => payload });
    }
    return Promise.resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const expose = "  toast = (msg, tone) => { globalThis.__toasts.push({ msg, tone }); };\n" +
  "  globalThis.__tk = { setView: (v) => { view = v; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, renderCalicoThreadsMenu, openSuperSearchForTopics, openTopicFromSearch, getSearchFlat: () => searchFlat, getSearchIdx: () => searchIdx, getSearchScope: () => searchScopeMode, getActiveThreadRoot: () => activeThreadRoot, closeThreadDrawer, getInactiveOpen: () => inactiveThreadsOpen, getNotesExpanded: () => notesExpanded, setNotesExpanded };\n})();";
ctx.__toasts = toasts;
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__tk;

async function flush180() {
  for (const [id, t] of Array.from(timers.entries())) {
    if (t.ms === 180) { timers.delete(id); t.fn(); }
  }
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
}

(async () => {
  const base = Date.parse("2026-12-10T12:00:00Z");
  const iso = (minAgo) => new Date(base - minAgo * 60000).toISOString();

  T.setView("calico");
  T.setState({ ok: true, agents: [], shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });

  // Build 38 historical (>30m settled) topics to exceed the notebook's 30-item display cap.
  const entries = [];
  const topics = [];
  for (let i = 1; i <= 38; i++) {
    const rid = "e" + (i * 2 - 1);
    const lid = "e" + (i * 2);
    const title = i <= 4 ? ("风格迁移专题" + i) : ("历史排查主题" + i);
    const at = iso(120 + i * 5);
    entries.push(
      { id: rid, role: "user", at, topic: title, text: "讨论 " + title },
      { id: lid, role: "calico", at, topic: title, re: { entry: rid, who: "你" }, text: "已整理 " + title },
    );
    topics.push({
      root_id: rid, latest_id: lid, focus_id: lid, entry_ids: [rid, lid],
      topic: title, title, full_title: title,
      preview: "已整理 " + title, preview_role: "calico", latest_role: "calico",
      latest_at: at, total_count: 2,
    });
  }
  T.setSup({ entries, topics, threads: [], workers: [], pending: [], pinned: [], earlier: true, router: { status: "idle", alive: true } });
  T.renderCalicoThreadsMenu();

  // ── 1. Notebook DOM: [data-th-search] magnifying glass + bottom "搜索更早话题…" + anti-bubble ──
  const thHtml = getEl("#calico-threads-list").innerHTML;
  assert.ok(thHtml.includes('data-th-search'), "notebook history header includes [data-th-search]");
  assert.ok(thHtml.includes("搜索更早话题…"), "truncated/earlier history list renders footer trigger");
  assert.equal(T.getInactiveOpen(), false, "history fold starts collapsed");
  assert.equal(T.getNotesExpanded(), false, "notebook starts compact");

  const searchHistBtn = makeEl("th-search-btn");
  searchHistBtn.closest = (sel) => (sel.includes("[data-th-search]") ? searchHistBtn : null);
  const clickEv = getEl("#calico-threads-list").dispatch("click", { target: searchHistBtn });
  assert.equal(clickEv.propagationStopped, true, "clicking [data-th-search] stops propagation");
  assert.equal(T.getInactiveOpen(), false, "clicking [data-th-search] must NOT toggle history fold");
  assert.equal(T.getNotesExpanded(), false, "clicking [data-th-search] must NOT toggle notebook expand");

  // ── 2. Topic filter mode: topic tab selected (zero redundant chip) + empty input lists ALL 38 topics (>30 cap!) ──
  const scopeTabs = getEl("#super-search-scopes")._tabs;
  assert.equal(getEl("#super-search").hidden, false, "clicking [data-th-search] opens #super-search");
  assert.equal(T.getSearchScope(), "topic", "search enters topic scope mode");
  assert.equal(scopeTabs[2].getAttribute("aria-selected"), "true", "topic tab is selected directly");
  assert.equal(scopeTabs[0].getAttribute("aria-selected"), "false", "all tab is deselected");
  assert.equal(T.getSearchFlat().length, 38, "empty-input topic mode breaks 30-item cap and lists all 38 loaded topics");
  assert.equal(getEl("#super-search-input")._focused, true, "input is synchronously focused");

  // ── 3. Topic filter mode: 0ms local filter + 180ms scope=topic&limit=30 + noise filter + dedup ──
  const sInp = getEl("#super-search-input");
  const ssList = getEl("#super-search-list");
  mockTopicRes = {
    results: [
      // Duplicate of local topic "风格迁移专题1" -> must dedupe
      { id: "风格迁移专题1", kind: "topic", title: "风格迁移专题1", snippet: "风格迁移专题1", at: iso(125), thread: "chat:main", route: { scope: "topic", topic: "风格迁移专题1", entry: "e2", thread: "chat:main" } },
      // Noise: thread doc without route.topic -> must be filtered out
      { id: "chat:main", kind: "topic", title: "风格迁移主线程噪声", snippet: "noise", at: iso(10), thread: "chat:main", route: { scope: "topic", thread: "chat:main" } },
      // Noise: non-main peer thread -> must be filtered out
      { id: "风格迁移跨线程", kind: "topic", title: "风格迁移跨线程", snippet: "peer", at: iso(10), thread: "peer:alice", route: { scope: "topic", topic: "风格迁移跨线程", entry: "e900", thread: "peer:alice" } },
      // Cold topic with valid e<N> entry -> fast path
      { id: "冷历史风格迁移", kind: "topic", title: "冷历史风格迁移", snippet: "冷历史风格迁移", at: iso(5000), thread: "chat:main", route: { scope: "topic", topic: "冷历史风格迁移", entry: "e420", thread: "chat:main" } },
      // Cold topic whose route.entry was clobbered by worker slug "audit2" -> must NOT call ?entry=audit2
      { id: "旧风格迁移复盘", kind: "topic", title: "旧风格迁移复盘", snippet: "旧风格迁移复盘", at: iso(6000), thread: "chat:main", route: { scope: "topic", topic: "旧风格迁移复盘", entry: "audit2", thread: "chat:main" } },
    ],
    total: 5,
    has_more: false,
  };
  searchRequests.length = 0;
  sInp.value = "风格迁移";
  sInp.dispatch("input");
  assert.equal(T.getSearchFlat().length, 4, "0ms local topic filter matches 4 local topics immediately");

  await flush180();
  assert.equal(searchRequests.length, 1, "topic mode only queries scope=topic");
  assert.equal(searchRequests[0].scope, "topic");
  assert.equal(searchRequests[0].limit, "30");
  const topicTitles = T.getSearchFlat().map((x) => x.topic.title);
  assert.equal(topicTitles.length, 6, "4 local + 2 distinct cold topics = 6 (duplicate + thread noise + peer thread filtered)");
  assert.ok(!topicTitles.includes("风格迁移主线程噪声"), "topic:thread:* noise without route.topic filtered");
  assert.ok(!topicTitles.includes("风格迁移跨线程"), "non-chat:main thread filtered");

  // ── 4. Worker slug safety: route.entry="audit2" skips ?entry= and calls ?topic= directly ──
  mockTopicViews.set("topic:旧风格迁移复盘", {
    topic: { root_id: "e910", latest_id: "e911", entry_ids: ["e910", "e911"], topic: "旧风格迁移复盘", title: "旧风格迁移复盘", total_count: 2 },
    entries: [
      { id: "e910", role: "user", at: iso(6000), topic: "旧风格迁移复盘", text: "旧问题" },
      { id: "e911", role: "calico", at: iso(5999), topic: "旧风格迁移复盘", re: { entry: "e910", who: "你" }, text: "旧结论" },
    ],
  });
  topicViewRequests.length = 0;
  const workerSlugIdx = T.getSearchFlat().findIndex((x) => x.topic.title === "旧风格迁移复盘");
  assert.ok(workerSlugIdx >= 0);
  const slugItem = makeEl("slug-item");
  slugItem.dataset.topicIdx = String(workerSlugIdx);
  slugItem.closest = (sel) => (sel === ".ss-item[data-topic-idx]" ? slugItem : null);
  ssList.dispatch("click", { target: slugItem });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(topicViewRequests.length, 1, "single ?topic= request for worker slug");
  assert.equal(topicViewRequests[0].entry, "", "worker slug audit2 must NEVER be sent to ?entry=");
  assert.equal(topicViewRequests[0].topic, "旧风格迁移复盘");
  assert.equal(T.getActiveThreadRoot(), "e910", "cold worker-slug topic opens drawer cleanly");
  assert.equal(T.getSearchScope(), "all", "closing search resets scope back to global all");
  assert.equal(scopeTabs[0].getAttribute("aria-selected"), "true", "all tab re-selected after close");
  assert.equal(scopeTabs[2].getAttribute("aria-selected"), "false", "topic tab deselected after close");

  // ── 5. Valid e<N> fast path + 404 fallback to ?topic= (with search toast on double 404) ──
  T.closeThreadDrawer({ immediate: true });
  topicViewRequests.length = 0;
  mockTopicViews.set("entry:e420", {
    topic: { root_id: "e419", latest_id: "e420", entry_ids: ["e419", "e420"], topic: "冷历史风格迁移", title: "冷历史风格迁移", total_count: 2 },
    entries: [
      { id: "e419", role: "user", at: iso(5000), topic: "冷历史风格迁移", text: "冷问题" },
      { id: "e420", role: "calico", at: iso(4999), topic: "冷历史风格迁移", re: { entry: "e419", who: "你" }, text: "冷答复" },
    ],
  });
  T.openTopicFromSearch({ topic: "冷历史风格迁移", title: "冷历史风格迁移", entryId: "e420", local: false });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(topicViewRequests[0].entry, "e420", "valid e420 uses fast ?entry= path");
  assert.equal(T.getActiveThreadRoot(), "e419", "fast-path cold topic hydrates drawer");

  // 404 on ?entry= falls back to ?topic=, and double-404 uses non-pin search toast
  T.closeThreadDrawer({ immediate: true });
  topicViewRequests.length = 0;
  toasts.length = 0;
  T.openTopicFromSearch({ topic: "已删除旧话题", title: "已删除旧话题", entryId: "e9999", local: false });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(topicViewRequests.length, 2, "404 on ?entry= triggers ?topic= fallback");
  assert.equal(topicViewRequests[0].entry, "e9999");
  assert.equal(topicViewRequests[1].topic, "已删除旧话题");
  assert.ok(toasts.length === 1 && !toasts[0].msg.includes("图钉"), "search 404 toast must not mention unpinning: " + JSON.stringify(toasts));

  // ── 6. Topic mode 0-hit widen-to-all button & Backspace chip exit (with IME guard) ──
  T.openSuperSearchForTopics();
  assert.equal(T.getSearchScope(), "topic");
  mockTopicRes = { results: [], total: 0, has_more: false };
  mockChatRes = { results: [{ id: "e1", role: "user", at: iso(10), snippet: "正文里提到的冷门词xyz" }], total: 1, has_more: false };
  sInp.value = "冷门词xyz";
  sInp.dispatch("input");
  await flush180();
  assert.ok(ssList.innerHTML.includes('data-act="ss-widen-all"'), "0-hit topic mode renders widen-to-all button");
  const widenBtn = makeEl("widen-btn");
  widenBtn.closest = (sel) => (sel === "[data-act=ss-widen-all]" ? widenBtn : null);
  searchRequests.length = 0;
  ssList.dispatch("click", { target: widenBtn });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(T.getSearchScope(), "all", "widen button clears topic scope");
  assert.equal(scopeTabs[0].getAttribute("aria-selected"), "true");
  assert.equal(sInp.value, "冷门词xyz", "widen preserves current query without retyping");
  assert.equal(T.getSearchFlat().length, 1, "widened search surfaces chat body hit");

  // Clicking "全部" tab exits topic scope cleanly to overview (5 my-recent + 3 recent topics + View all -> topic)
  sInp.value = "";
  sInp.dispatch("input");
  T.openSuperSearchForTopics();
  assert.equal(T.getSearchScope(), "topic");
  assert.equal(scopeTabs[2].getAttribute("aria-selected"), "true");
  getEl("#super-search-scopes").dispatch("click", { target: scopeTabs[0] });
  assert.equal(T.getSearchScope(), "all", "clicking all tab exits topic scope");
  assert.equal(scopeTabs[0].getAttribute("aria-selected"), "true");
  assert.equal(scopeTabs[2].getAttribute("aria-selected"), "false");
  const ovHtml = ssList.innerHTML;
  assert.ok(ovHtml.includes(">我最近发过的<") && ovHtml.includes(">最近话题<") && ovHtml.indexOf(">我最近发过的<") < ovHtml.indexOf(">最近话题<"),
    "empty all overview orders My recent above Recent topics");
  assert.equal(T.getSearchFlat().filter((x) => x.kind === "hit").length, 5, "empty all overview caps My recent to 5");
  assert.equal(T.getSearchFlat().filter((x) => x.kind === "topic").length, 3, "empty all overview caps Recent topics to 3");
  assert.ok(ovHtml.includes('data-act="ss-switch-scope" data-scope="topic"'), "empty all overview renders View all -> topic");
  const ovTopicAll = makeEl("ov-topic-all");
  ovTopicAll.dataset.scope = "topic";
  ovTopicAll.closest = (sel) => (sel === "[data-act=ss-switch-scope]" ? ovTopicAll : null);
  ssList.dispatch("click", { target: ovTopicAll });
  assert.equal(T.getSearchScope(), "topic", "clicking overview Recent topics View all switches to topic tab");
  assert.equal(T.getSearchFlat().length, 38, "switched topic tab lists all 38 topics");
  getEl("#super-search-scopes").dispatch("click", { target: scopeTabs[0] });

  // ── 7. Global Cmd+K: Topics group (top 3 + expand) above Chats, and invariance when 0 topics match ──
  mockTopicRes = { results: [], total: 0, has_more: false };
  mockChatRes = { results: [{ id: "e1", role: "user", at: iso(10), snippet: "讨论 风格迁移专题1" }], total: 1, has_more: false };
  sInp.value = "风格迁移";
  sInp.dispatch("input");
  assert.equal(T.getSearchFlat().length, 3, "global Cmd+K caps 4 local topic matches to 3 by default");
  assert.ok(ssList.innerHTML.includes('data-act="ss-topics-toggle"'), "global Cmd+K renders topics expand toggle");
  await flush180();
  const globalHtml = ssList.innerHTML;
  const topicHeadIdx = globalHtml.indexOf(">话题<");
  const chatHeadIdx = globalHtml.indexOf(">对话<");
  assert.ok(topicHeadIdx >= 0 && chatHeadIdx > topicHeadIdx, "global Cmd+K orders Topics group above Conversations");
  assert.equal(T.getSearchFlat().length, 4, "3 collapsed topics + 1 chat hit = 4");
  const topicToggle = makeEl("topics-toggle");
  topicToggle.closest = (sel) => (sel === "[data-act=ss-topics-toggle]" ? topicToggle : null);
  ssList.dispatch("click", { target: topicToggle });
  assert.equal(T.getSearchFlat().length, 5, "expanding topics toggle reveals all 4 topics + 1 chat hit");

  // Status prefix skips remote scope=topic
  searchRequests.length = 0;
  sInp.value = "已归档";
  sInp.dispatch("input");
  await flush180();
  assert.ok(!searchRequests.some((r) => r.scope === "topic"), "status-prefix query skips remote scope=topic");

  // ── 8. Notebook solo trigger when 0 inactive topics + sup.earlier === true ──
  T.setSup({ entries: [], topics: [], threads: [], workers: [], pending: [], pinned: [], earlier: true, router: { status: "idle", alive: true } });
  T.renderCalicoThreadsMenu();
  const soloHtml = getEl("#calico-threads-list").innerHTML;
  assert.ok(soloHtml.includes("搜索历史话题…") && soloHtml.includes("data-th-search"), "sup.earlier=true with 0 inactive topics renders solo search trigger");
  assert.ok(!soloHtml.includes("np-th-inactive-fold"), "solo trigger must not emit np-th-inactive-fold");

  console.log("TOPIC_SEARCH_KISS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("topic search contract test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "TOPIC_SEARCH_KISS_OK") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
