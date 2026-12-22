package web

import (
	"strings"
	"testing"
)

func TestSearchPersonalTimelineAndScopeToggle(t *testing.T) {
	t.Parallel()

	root := ".."
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webHTML = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");
const webCSS = webBundle.readWebAppCSS(rootDir);
const webAppJS = webBundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static HTML, CSS, i18n, and Split-Budget Contracts ───
for (const [label, html] of [["web/index.html", webHTML]]) {
  assert.ok(html.includes('id="super-search-btn"') && html.includes('class="icon-btn super-search-trig"') && html.includes('aria-keyshortcuts="Meta+k Control+k"') && html.includes('id="super-search-kbd"'),
    label + ": #super-search-btn must render borderless shortcut hint with accessible keyshortcuts");
  assert.ok(html.includes('id="super-search-scopes"'), label + ": missing 3-state #super-search-scopes tablist");
  assert.ok(html.includes('data-ss-scope="all"') && html.includes('data-ss-scope="mine"') && html.includes('data-ss-scope="topic"'),
    label + ": #super-search-scopes must render all/mine/topic tabs");
  assert.ok(!html.includes('id="super-search-scope"') && !html.includes('ss-scope-chip'),
    label + ": redundant #super-search-scope / .ss-scope-chip must be removed");
}

for (const [label, css] of [["web/app.css", webCSS]]) {
  assert.ok(css.includes(".ss-scopes {"), label + ": missing .ss-scopes rule");
  assert.ok(!css.includes(".ss-scope-chip"), label + ": redundant .ss-scope-chip CSS must be removed");
  assert.ok(!css.includes(".ss-group-cnt"), label + ": engineering-style .ss-group-cnt counter CSS must be removed");
  assert.ok(css.includes('.ss-scope-tab[aria-selected="true"]::after'), label + ": active tab indicator uses border pseudo-element");
  assert.ok(css.includes("border-block-end: 1.5px solid var(--fg);"), label + ": active tab indicator uses 1.5px monochrome hairline");
  const trigRule = css.match(/\.icon-btn\.super-search-trig\s*\{[^}]*\}/);
  assert.ok(trigRule && !/\bborder\s*:/.test(trigRule[0]) && css.includes(".ss-trig-kbd"),
    label + ": desktop Cmd+K trigger must stay borderless with quiet shortcut hint");
  assert.ok(/@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.ss-trig-kbd\s*\{\s*display:\s*none;\s*\}/.test(css),
    label + ": narrow screens <=760px must collapse Cmd+K trigger back to pure icon button");
  assert.ok(/@media\s*\(pointer:\s*coarse\)\s*\{[\s\S]*?\.ss-trig-kbd\s*\{\s*display:\s*none;\s*\}/.test(css),
    label + ": coarse touch pointers must collapse Cmd+K trigger back to pure icon button");
  assert.ok(/@container\s+calico-top\s*\(inline-size\s*<\s*460px\)\s*\{[\s\S]*?\.ss-trig-kbd\s*\{\s*display:\s*none;\s*\}/.test(css),
    label + ": narrow split-pane calico-top container must collapse Cmd+K trigger back to pure icon button");
  assert.ok(css.includes(".ss-item.is-timeline") && css.includes("interpolate-size: allow-keywords;"),
    label + ": timeline items must opt into intrinsic-size transitions");
  assert.ok(css.includes(".ss-tl-text") && css.includes("text-overflow: ellipsis; white-space: nowrap;"),
    label + ": timeline text must truncate cleanly on 1 line");
  assert.ok(css.includes(".ss-tl-reply") && css.includes("block-size: 0;") && css.includes(".ss-item.is-timeline.active .ss-tl-reply") && css.includes("block-size: auto;"),
    label + ": reply preview must stay collapsed on resting rows and softly reveal on the active row");
  assert.ok(!css.includes(".ss-tl-reply-ico"), label + ": heavy return-arrow reply icon must be removed");
  const tagRule = css.match(/\.ss-topic-tag\s*\{[^}]*\}/);
  assert.ok(tagRule && !/\bborder\s*:/.test(tagRule[0]) && !/border-radius\s*:/.test(tagRule[0]),
    label + ": topic metadata must be borderless plain text without capsule pill");
  assert.ok(css.includes(".ss-item.is-topic-compact"), label + ": overview topics must use compact 1-line preview style");
  assert.ok(css.includes(".ss-load-more"), label + ": missing load-older button style");
  assert.ok(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{[\s\S]*?\.ss-tl-reply[\s\S]*?transition:\s*none;/.test(css),
    label + ": reduced-motion must disable reply reveal transition");
  assert.ok(/@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.icon-btn\.super-search-trig:focus-visible[\s\S]*?\.ss-scope-tab\[aria-selected="true"\]::after[\s\S]*?border-block-end-color:\s*Highlight;[\s\S]*?\.ss-topic-tag[\s\S]*?\.ss-tl-reply/.test(css),
    label + ": forced-colors must cover search trigger focus, active scope tab underline, active item, topic label, and reply snippet");
}

for (const rel of ["web/js/05a-calico-search-timeline.js", "web/js/05a-calico-search.js"]) {
  const lines = fs.readFileSync(path.join(rootDir, rel), "utf8").trimEnd().split("\n").length;
  assert.ok(lines < 800, rel + " must stay under 800-line hotspot cap, got " + lines);
}

for (const key of [
  "search.scopesAria", "search.scopeAll", "search.scopeMine", "search.scopeTopic", "search.attachName",
  "search.placeholderMine", "search.groupMyRecent", "search.replyPrefixAria", "search.groupRecentTopics", "search.viewAll",
  "search.viewAllMineAria", "search.viewAllTopicsAria", "search.hintOverview", "search.loadOlder", "search.loadingOlder",
  "search.emptyMine", "search.emptyMineTimeline", "search.hintMyRecent", "search.hintMineJump", "search.hintMineEmpty",
]) {
  const count = (i18nSrc.match(new RegExp('"' + key.replace(/\./g, "\\.") + '":', "g")) || []).length;
  assert.ok(count >= 2, "i18n key " + key + " must exist in both zh and en (found " + count + ")");
}

// ─── 2. Runtime VM Suite (web/app.js) ───
async function runSuite(label, appSrc) {
  let fakeNow = Date.parse("2026-12-16T02:00:00Z");
  const iso = (minAgo) => new Date(fakeNow - minAgo * 60000).toISOString();
  let timerSeq = 1;
  const timers = new Map();

  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
    };
  }

  let activeEl = null;
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id, tagName: tag.toUpperCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, readOnly: false, open: false, tabIndex: 0,
      value: "", textContent: "", _innerHTML: "", _className: "", title: "", placeholder: "",
      dataset: {}, children: [], _qs: {}, _qsa: {},
      scrollTop: 0, scrollHeight: 1600, clientHeight: 400, scrollWidth: 500, clientWidth: 500,
      offsetHeight: 36, offsetWidth: 300, offsetParent: {}, isConnected: true,
      style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v || ""); el.scrollTop = 0; },
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k === "placeholder") el.placeholder = String(v);
        if (k === "title") el.title = String(v);
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(c) { if (c) { c.parentElement = el; el.children.push(c); } return c; },
      append(...ns) { for (const n of ns) el.appendChild(n); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      replaceChildren() { el.children = []; el._innerHTML = ""; el.scrollTop = 0; },
      remove() {}, after() {}, insertBefore() {},
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((x) => x !== fn)); },
      dispatch(t, ev = {}) {
        const e = {
          type: t, target: el, defaultPrevented: false, cancelable: true,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      focus() { activeEl = el; el._focused = true; },
      blur() { if (activeEl === el) activeEl = null; el._focused = false; },
      select() {},
      scrollIntoView() {},
      closest(sel) {
        if (sel === "#" + el.id) return el;
        if (sel === "[data-ss-scope]" && el.dataset.ssScope) return el;
        return null;
      },
      matches() { return false; },
      contains(x) { return x === el || el.children.includes(x); },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        if (sel && sel.startsWith("#")) return getEl(sel);
        return null;
      },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      getBoundingClientRect: () => ({ top: 0, bottom: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth, height: el.clientHeight }),
      getAnimations: () => [],
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    el.classList = makeClassList(el);
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const tag = sel === "#super-search-input" ? "INPUT" : /input$/i.test(sel) ? "TEXTAREA" : "DIV";
      const el = makeEl(sel.replace(/^[#.]/, ""), tag);
      if (tag === "INPUT") el.type = "search";
      if (["#super-search", "#super-search-panel", "#super-search-clear", "#super-search-meta", "#super-search-head"].includes(sel)) {
        el.hidden = true;
      }
      els.set(sel, el);
    }
    return els.get(sel);
  };

  // Wire #super-search-scopes with 3 real tab elements
  const scopesWrap = getEl("#super-search-scopes");
  const tabAll = makeEl("ss-tab-all", "BUTTON"); tabAll.dataset.ssScope = "all"; tabAll.setAttribute("aria-selected", "true");
  const tabMine = makeEl("ss-tab-mine", "BUTTON"); tabMine.dataset.ssScope = "mine"; tabMine.setAttribute("aria-selected", "false");
  const tabTopic = makeEl("ss-tab-topic", "BUTTON"); tabTopic.dataset.ssScope = "topic"; tabTopic.setAttribute("aria-selected", "false");
  scopesWrap.append(tabAll, tabMine, tabTopic);
  scopesWrap._qsa["[data-ss-scope]"] = [tabAll, tabMine, tabTopic];

  const searchWrap = getEl("#super-search");
  const searchCard = getEl("#super-search-card");
  const searchPanel = getEl("#super-search-panel");
  const searchList = getEl("#super-search-list");
  const searchInput = getEl("#super-search-input");
  const searchBtn = getEl("#super-search-btn");
  const searchKbd = getEl("#super-search-kbd");
  searchBtn.append(searchKbd);
  const searchMeta = getEl("#super-search-meta");
  const searchHint = getEl("#super-search-hint");
  searchWrap.append(searchCard);
  searchCard.append(searchPanel);
  searchPanel.append(searchList);

  // Build 45 total historical user messages (e2..e90 even IDs) across 2 server pages;
  // only the newest 5 (e82..e90) plus an in-place reply (e89) live in initial sup.entries.
  const allServerMine = [];
  for (let i = 45; i >= 1; i--) {
    const id = "e" + (i * 2);
    allServerMine.push({
      id,
      role: "user",
      at: iso((46 - i) * 15),
      snippet: i === 45
        ? "架构评审：搜索空态直出个人时间线目录"
        : i === 10
          ? "很久以前的架构评审：确认跨历史跳楼能力"
          : "我发过的消息记录 #" + i,
      topic: i % 5 === 0 ? "专题-" + i : "",
    });
  }

  const fetchCalls = [];
  let page1Hold = null;
  let holdNextTimeline = true;
  const jumpCalls = [];

  const docListeners = new Map();
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    hidden: false,
    title: "Calico",
    get activeElement() { return activeEl || doc.body; },
    set activeElement(v) { activeEl = v; },
    hasFocus: () => true,
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
    removeEventListener() {},
    dispatch(t, ev = {}) {
      const e = { type: t, target: doc.body, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(docListeners.get(t) || [])]) fn(e);
      return e;
    },
  };

  const storage = new Map();
  const sandbox = {
    console,
    setTimeout(fn, ms) { const id = timerSeq++; timers.set(id, { fn, ms: Number(ms) || 0 }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(fakeNow); return 0; },
    cancelAnimationFrame() {},
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math, RegExp, Error, TypeError, Uint8Array, Intl,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    URL, URLSearchParams, TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent, atob, btoa,
    Event, CustomEvent,
    HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    performance: { now: () => fakeNow },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN", "zh"] },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: (q) => ({ matches: q.includes("pointer: fine") || q.includes("reduced-motion"), addEventListener() {}, removeEventListener() {} }),
    innerWidth: 1440, innerHeight: 900, scrollY: 0, scrollX: 0,
    scrollTo() {},
    document: doc,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: (url) => {
      const u = String(url);
      if (u.startsWith("/api/super/search")) {
        const params = new URL(u, "https://example.test").searchParams;
        const q = params.get("q") || "";
        const scope = params.get("scope") || "";
        const role = params.get("role") || "";
        const cursor = params.get("cursor") || "";
        const limit = Number(params.get("limit") || 30);
        fetchCalls.push({ q, scope, role, cursor, limit, url: u });

        if (!q && role === "user") {
          const offset = cursor === "p2" ? 30 : 0;
          const slice = allServerMine.slice(offset, offset + limit);
          const hasMore = offset + slice.length < allServerMine.length;
          const payload = {
            query: "",
            scope: "chat",
            results: slice,
            total: allServerMine.length,
            has_more: hasMore,
            next_cursor: hasMore ? "p2" : "",
          };
          const respond = () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => payload });
          if (holdNextTimeline && offset === 0) {
            holdNextTimeline = false;
            return new Promise((resolve) => { page1Hold = () => resolve(respond()); });
          }
          return Promise.resolve(respond());
        }
        if (q && role === "user") {
          const low = q.toLowerCase();
          const matched = allServerMine.filter((h) => h.snippet.toLowerCase().includes(low));
          const offset = cursor === "mq2" ? 1 : 0;
          const pageLim = q === "我发过的消息记录" ? 1 : limit;
          const slice = matched.slice(offset, offset + pageLim);
          const hasMore = offset + slice.length < matched.length;
          return Promise.resolve({
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              query: q, scope: "chat", results: slice, total: matched.length, has_more: hasMore,
              next_cursor: hasMore ? "mq2" : "",
            }),
          });
        }
        if (scope === "topic") {
          return Promise.resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ results: [], total: 0, has_more: false }) });
        }
        return Promise.resolve({
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            query: q,
            results: [{ id: "e87", role: "calico", at: iso(2), snippet: "Calico 回复里才有 " + q }],
            total: 1,
            has_more: false,
          }),
        });
      }
      return Promise.resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) });
    },
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": boot marker present");
  const patched = appSrc.slice(0, idx) +
    "  jumpToEntry = async (id, opts) => { globalThis.__jumps.push({ id, opts }); };\n" +
    "  globalThis.__MT = {\n" +
    "    setView: (v) => { view = v; },\n" +
    "    setSup: (s) => { sup = normSup(s); },\n" +
    "    setHist: (h) => { hist = h || []; },\n" +
    "    setPendingDelete: (ids) => { pendingChatDelete = ids ? { ids, idSet: new Set(ids) } : null; },\n" +
    "    getScope: () => searchScopeMode,\n" +
    "    getFlat: () => searchFlat,\n" +
    "    getIdx: () => searchIdx,\n" +
    "    closeSearch: () => closeSuperSearchFn(false),\n" +
    "  };\n})();";
  sandbox.__jumps = jumpCalls;
  vm.runInContext(patched, ctx, { filename: label });
  const MT = sandbox.__MT;

  const flush180 = async () => {
    for (const [id, t] of Array.from(timers.entries())) {
      if (t.ms === 180) { timers.delete(id); t.fn(); }
    }
    await new Promise((r) => setImmediate(r));
    await new Promise((r) => setImmediate(r));
  };

  MT.setView("calico");
  MT.setSup({
    entries: [
      { id: "e85", role: "calico", at: iso(14), topic: "前端体验", text: "Calico 的长回复不应出现在我最近发过的列表里" },
      { id: "e84", role: "user", at: iso(13), text: "附件：\n/home/alex/.calico/uploads/20261207/ec2cd5-demo_clip.mp4" },
      { id: "e83", role: "user", at: iso(16), text: "对比 ~/.calico/uploads/20261207/e5f6a7-before.png 和 ~/.calico/images/0123abcd.png" },
      { id: "e86", role: "user", at: iso(12), topic: "专题-43", text: "【经飞书 Flag 静默标记触发（研发群 · 小明）】我发过的消息记录 #43" },
      { id: "e88", role: "user", at: iso(10), topic: "待删消息", text: "这条正在撤回删除" },
      { id: "e89", role: "user", at: iso(8), in_place: true, re: { entry: "e85", who: "Calico" }, text: "就地回复：同意前端方案" },
      { id: "e90", role: "user", at: iso(5), topic: "专题-45", text: "【调研】架构评审：搜索空态直出个人时间线目录" },
    ],
    topics: [
      { root_id: "e85", latest_id: "e90", topic: "专题-45", title: "专题-45", preview: "[!NOTE] 已收敛为纯 GPU 合成层动画", latest_at: iso(5), total_count: 2 },
      { root_id: "e75", latest_id: "e76", topic: "专题-40", title: "专题-40", preview: "> [!WARNING] 切换阈值前请核对", latest_at: iso(25), total_count: 3 },
      { root_id: "e65", latest_id: "e66", topic: "专题-35", title: "专题-35", latest_at: iso(45), total_count: 2 },
      { root_id: "e55", latest_id: "e56", topic: "专题-30", title: "专题-30", latest_at: iso(65), total_count: 4 },
      { root_id: "e45", latest_id: "e46", topic: "专题-25", title: "专题-25", latest_at: iso(85), total_count: 2 },
    ],
    workers: [],
    pending: [],
    pinned: [],
    earlier: true,
    router: { status: "idle", alive: true },
  });
  MT.setPendingDelete(["e88"]);
  MT.setHist([
    { id: "h-arch-1", name: "old-worker-1", label: "归档任务甲", created_by: "calico", kind: "codex", session: "s1", ended: iso(120) },
    { id: "h-arch-2", name: "old-worker-2", label: "归档任务乙", created_by: "calico", kind: "claude", session: "s2", ended: iso(140) },
    { id: "h-arch-3", name: "old-worker-3", label: "归档任务丙", created_by: "calico", kind: "codex", session: "s3", ended: iso(160) },
    { id: "h-arch-4", name: "old-worker-4", label: "归档任务丁", created_by: "calico", kind: "claude", session: "s4", ended: iso(180) },
  ]);

  // ── 2a. Open empty search in "all" mode: overview order (① My recent <=5 -> ② Recent topics <=3 -> ③ Archived <=3), zero load-more ──
  searchBtn.dispatch("click");
  assert.equal(searchWrap.hidden, false, label + ": search opens");
  assert.equal(searchPanel.hidden, false, label + ": empty search opens panel immediately at 0ms");
  assert.equal(MT.getScope(), "all");
  const zeroMsHtml = searchList.innerHTML;
  assert.ok(zeroMsHtml.includes("我最近发过的"), label + ": 0ms renders My recent messages group heading");
  assert.ok(zeroMsHtml.includes("最近话题"), label + ": 0ms renders Recent topics group heading");
  assert.ok(zeroMsHtml.includes("已归档任务"), label + ": 0ms renders Archived tasks group heading");
  const idxMine0 = zeroMsHtml.indexOf(">我最近发过的<");
  const idxTopic0 = zeroMsHtml.indexOf(">最近话题<");
  const idxArch0 = zeroMsHtml.indexOf(">已归档任务<");
  assert.ok(idxMine0 >= 0 && idxTopic0 > idxMine0 && idxArch0 > idxTopic0,
    label + ": overview group order must be My recent -> Recent topics -> Archived tasks");
  assert.ok(zeroMsHtml.includes("【调研】架构评审：搜索空态直出个人时间线目录"), label + ": 0ms preserves legitimate human bracket tag");
  assert.ok(zeroMsHtml.includes("附件：demo_clip.mp4") && !zeroMsHtml.includes("📎") && !zeroMsHtml.includes("/home/alex/.calico/uploads"),
    label + ": 0ms strips paperclip emoji and local upload path cleanly");
  assert.ok(zeroMsHtml.includes("对比 before.png 和 0123abcd.png") && !zeroMsHtml.includes("~/.calico/"),
    label + ": 0ms strips ~/.calico upload and image paths inside message text");
  assert.ok(zeroMsHtml.includes("我发过的消息记录 #43") && !zeroMsHtml.includes("经飞书 Flag 静默标记触发"),
    label + ": 0ms strips verbose machine trigger prefix");
  assert.ok(zeroMsHtml.includes('data-hit-id="e89"') && zeroMsHtml.includes('data-target-id="e85"') && zeroMsHtml.includes("前端体验"),
    label + ": 0ms includes in-place user reply with resolved target-id and inherited topic tag");
  // Calico's reply is never its own row; it may only show as the 1-line reply summary of the user message it answers (e83).
  assert.ok(!zeroMsHtml.includes('data-hit-id="e85"') && !zeroMsHtml.includes('<span class="ss-tl-text">Calico 的长回复'), label + ": 0ms excludes Calico messages");
  assert.ok(/data-hit-id="e83"[\s\S]*?<span class="ss-tl-reply-text">Calico 的长回复不应出现在我最近发过的列表里<\/span>/.test(zeroMsHtml),
    label + ": 0ms shows the following Calico reply as e83's reply summary");
  assert.ok(!zeroMsHtml.includes("这条正在撤回删除"), label + ": 0ms excludes pending-delete user messages");
  assert.ok(!zeroMsHtml.includes('data-act="ss-load-more"'), label + ": overview never renders load-older button");
  assert.ok(!zeroMsHtml.includes('data-act="ss-topics-toggle"'), label + ": overview uses View all scope switch instead of in-place topic expand");
  assert.ok(zeroMsHtml.includes('data-act="ss-switch-scope" data-scope="mine"'), label + ": overview My recent renders View all -> mine action");
  assert.ok(zeroMsHtml.includes('data-act="ss-switch-scope" data-scope="topic"'), label + ": overview Recent topics renders View all -> topic action");
  assert.ok(zeroMsHtml.includes('aria-label="查看全部我最近发过的"') && zeroMsHtml.includes('aria-label="查看全部最近话题"'),
    label + ": duplicate View all buttons carry disambiguated accessible names");
  assert.ok(zeroMsHtml.includes('class="ss-item is-topic-compact"'), label + ": overview topics render compact 1-line preview rows");
  assert.ok(zeroMsHtml.includes("已收敛为纯 GPU 合成层动画") && zeroMsHtml.includes("切换阈值前请核对") && !zeroMsHtml.includes("[!NOTE]") && !zeroMsHtml.includes("[!WARNING]"),
    label + ": overview topic previews scrub Markdown callout markers cleanly");
  assert.ok(!zeroMsHtml.includes("ss-tl-reply-ico"), label + ": timeline reply rows omit rigid return-arrow icon");
  assert.equal(searchMeta.hidden, true, label + ": overview hides engineering counter badge");
  assert.equal(searchHint.textContent, "输入关键词搜全库 · 回车定位或打开", label + ": overview footer hint reflects overview semantics");
  assert.equal(fetchCalls.length, 1, label + ": kicks off single role=user timeline fetch");
  assert.equal(fetchCalls[0].role, "user");
  assert.equal(fetchCalls[0].q, "");
  assert.ok(!fetchCalls[0].url.includes("offset="), label + ": must never send legacy offset= param");

  // ── 2b. Resolve page 1 in overview -> preserves scrollTop, caps My recent at 5 + Topics at 3 + Archived at 3, NEVER shows load-older or infinite scroll ──
  searchList.scrollTop = 180;
  page1Hold();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(searchList.scrollTop, 180, label + ": page 1 sync must preserve scrollTop");
  const overviewHtml = searchList.innerHTML;
  const overviewFlat = MT.getFlat();
  assert.equal(overviewFlat.filter((x) => x.kind === "hit").length, 5, label + ": overview caps My recent messages to 5 items");
  assert.equal(overviewFlat.filter((x) => x.kind === "topic").length, 3, label + ": overview caps Recent topics to 3 items");
  assert.equal(overviewFlat.filter((x) => x.kind === "task").length, 3, label + ": overview caps Archived tasks to 3 items");
  assert.ok(!overviewHtml.includes('data-act="ss-load-more"'), label + ": overview omits load-older even when server has_more=true");
  assert.ok(!overviewHtml.includes("5/45") && !overviewHtml.includes("30/45") && !overviewHtml.includes("ss-group-cnt"),
    label + ": overview header omits engineering loaded/total counters");
  assert.ok(overviewHtml.includes('data-act="ss-tasks-toggle"'), label + ": overview keeps archived tasks expand toggle when >3 archived");
  // Scrolling or ArrowDown near end of overview must NOT trigger page 2 fetch
  searchList.scrollTop = 1500;
  searchList.dispatch("scroll");
  for (let k = 0; k < 5; k++) searchInput.dispatch("keydown", { key: "ArrowDown" });
  assert.equal(fetchCalls.length, 1, label + ": overview never triggers scroll or keyboard infinite pagination");

  // ── 2c. Click "查看全部" on Recent topics -> switches to "话题" tab with all 5 topics; switch back and click "查看全部" on My recent -> "我发的" tab ──
  const viewAllTopicsBtn = { dataset: { scope: "topic" }, closest: (sel) => (sel === "[data-act=ss-switch-scope]" ? viewAllTopicsBtn : null) };
  searchList.dispatch("click", { target: viewAllTopicsBtn });
  assert.equal(MT.getScope(), "topic", label + ": clicking Recent topics View all switches to topic tab");
  assert.equal(tabTopic.getAttribute("aria-selected"), "true");
  assert.equal(MT.getFlat().filter((x) => x.kind === "topic").length, 5, label + ": topic tab renders all 5 local topics");
  assert.ok(!searchList.innerHTML.includes("我最近发过的") && !searchList.innerHTML.includes("已归档任务"),
    label + ": topic tab renders topics only");

  // Back to "all" overview -> click "查看全部" on My recent -> switches directly to "我发的" tab (30-item pure timeline + load-older)
  scopesWrap.dispatch("click", { target: tabAll });
  assert.equal(MT.getScope(), "all");
  const viewAllMineBtn = { dataset: { scope: "mine" }, closest: (sel) => (sel === "[data-act=ss-switch-scope]" ? viewAllMineBtn : null) };
  searchList.dispatch("click", { target: viewAllMineBtn });
  assert.equal(MT.getScope(), "mine", label + ": clicking My recent View all switches to mine tab");
  assert.equal(tabMine.getAttribute("aria-selected"), "true");
  assert.equal(tabAll.getAttribute("aria-selected"), "false");
  const mineHtml = searchList.innerHTML;
  assert.ok(mineHtml.includes("我最近发过的") && !mineHtml.includes("最近话题") && !mineHtml.includes("已归档任务"),
    label + ": mine empty state shows pure personal timeline without topics or archived tasks");
  assert.ok(!mineHtml.includes('data-act="ss-switch-scope"'), label + ": mine tab omits overview View all action");
  assert.equal(MT.getFlat().length, 29, label + ": mine empty state renders full 30-item page 1 minus 1 pending-delete (e88)");
  assert.ok(mineHtml.includes('data-act="ss-load-more"'), label + ": mine empty state renders unified load-older button when has_more=true");
  assert.ok(!mineHtml.includes("30/45") && !mineHtml.includes("ss-group-cnt"),
    label + ": mine timeline header omits engineering loaded/total counter");
  assert.equal(searchMeta.hidden, true, label + ": mine empty state hides engineering counter badge");
  assert.equal(searchHint.textContent, "回车或点击定位到主对话 · 向下滚动加载更早", label + ": mine empty state hint advertises scroll-for-older");

  // ── 2d. Click Load older in "我发的" -> fetches cursor=p2 (no offset=), appends older SQLite history beyond initial sup.entries ──
  searchList.scrollTop = 180;
  const loadMoreTarget = { closest: (sel) => (sel === "[data-act=ss-load-more]" ? loadMoreTarget : null) };
  searchList.dispatch("click", { target: loadMoreTarget });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(fetchCalls.length, 2, label + ": clicking load-more in mine tab triggers page 2 fetch");
  assert.equal(fetchCalls[1].cursor, "p2");
  assert.ok(!fetchCalls[1].url.includes("offset="), label + ": page 2 uses cursor only");
  assert.equal(MT.getFlat().length, 44, label + ": mine tab appends all 45 historical user entries minus 1 pending-delete (e88)");
  assert.ok(searchList.innerHTML.includes('data-hit-id="e20"'), label + ": older historical user entry e20 appears after pagination");
  assert.ok(!searchList.innerHTML.includes('data-act="ss-load-more"'), label + ": load-older button hides once all pages loaded");
  assert.equal(searchList.scrollTop, 180, label + ": loading page 2 preserves scrollTop");

  // ── 2e. Keyword search in "我发的" -> ONLY role=user request, zero topic/worker/memory noise, supports unified cursor pagination ──
  fetchCalls.length = 0;
  searchInput.value = "架构评审";
  searchInput.dispatch("input");
  await flush180();
  assert.equal(fetchCalls.length, 1, label + ": mine keyword search issues single role=user request only");
  assert.equal(fetchCalls[0].role, "user");
  assert.equal(fetchCalls[0].scope, "");
  assert.equal(MT.getFlat().length, 2, label + ": mine keyword search returns both recent e90 and historical e20 user hits");
  assert.ok(searchList.innerHTML.includes("<mark>架构评审</mark>"), label + ": highlights matched terms in mine search");

  // Keyword pagination in mine mode (unified ss-load-more)
  searchInput.value = "我发过的消息记录";
  searchInput.dispatch("input");
  await flush180();
  assert.ok(searchList.innerHTML.includes('data-act="ss-load-more"'), label + ": renders unified load-more in mine keyword search");
  const hitsMoreTarget = { closest: (sel) => (sel === "[data-act=ss-load-more]" ? hitsMoreTarget : null) };
  searchList.dispatch("click", { target: hitsMoreTarget });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.ok(MT.getFlat().length > 1, label + ": mine keyword load-more appends next page of user hits");

  // 0-hit in mine mode renders widen-to-all button -> clicking widens back to "all" with Calico hit
  searchInput.value = "仅Calico提过的词";
  searchInput.dispatch("input");
  await flush180();
  assert.ok(searchList.innerHTML.includes('data-act="ss-widen-all"'), label + ": 0-hit mine search offers widen-to-all button");
  const widenTarget = { closest: (sel) => (sel === "[data-act=ss-widen-all]" ? widenTarget : null) };
  searchList.dispatch("click", { target: widenTarget });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(MT.getScope(), "all", label + ": widen switches scope back to all");
  assert.ok(searchList.innerHTML.includes("Calico 回复里才有"), label + ": widened search surfaces Calico reply");

  // ── 2f. Keyboard navigation on #super-search-scopes (ArrowRight -> mine -> topic) ──
  searchInput.value = "";
  searchInput.dispatch("input");
  scopesWrap.dispatch("keydown", { key: "ArrowRight" });
  assert.equal(MT.getScope(), "mine", label + ": ArrowRight from all selects mine");
  scopesWrap.dispatch("keydown", { key: "ArrowRight" });
  assert.equal(MT.getScope(), "topic", label + ": ArrowRight from mine selects topic");
  assert.equal(tabTopic.getAttribute("aria-selected"), "true", label + ": topic tab is active without redundant chip");
  assert.ok(searchList.innerHTML.includes("专题-45"), label + ": topic scope preserves empty-input topic browse");

  // ── 2g. Live EN switch updates scope tabs, overview labels & timeline labels ──
  scopesWrap.dispatch("click", { target: tabAll });
  sandbox.CalicoI18n.setLang("en", { notify: false, persist: false });
  sandbox.window.__calicoRefreshSearchLang();
  assert.equal(tabAll.textContent, "All");
  assert.equal(tabMine.textContent, "Mine");
  assert.equal(tabTopic.textContent, "Topics");
  const enOverviewHtml = searchList.innerHTML;
  assert.ok(enOverviewHtml.includes(">My recent messages<") && enOverviewHtml.includes(">Recent topics<") && enOverviewHtml.includes(">Archived tasks<"),
    label + ": EN overview renders localized headings");
  assert.ok(enOverviewHtml.includes(">View all<") && enOverviewHtml.includes('aria-label="View all my recent messages"') && enOverviewHtml.includes('aria-label="View all recent topics"'),
    label + ": EN overview renders localized View all buttons with distinct aria-labels");
  scopesWrap.dispatch("click", { target: tabMine });
  assert.ok(searchList.innerHTML.includes("My recent messages") && !searchList.innerHTML.includes("Recent topics"),
    label + ": EN mine tab renders pure My recent messages");

  // ── 2h. Clicking older timeline item jumps with recordReturn: true (arming .super-jump.stage-return) ──
  const oldHitEl = {
    dataset: { hitId: "e20", targetId: "" },
    closest: (sel) => (sel === ".ss-item[data-hit-id]" ? oldHitEl : null),
  };
  searchList.dispatch("click", { target: oldHitEl });
  assert.equal(searchWrap.hidden, true, label + ": clicking timeline item closes search");
  assert.equal(MT.getScope(), "all", label + ": closing search resets scope to all");
  assert.equal(jumpCalls.length, 1);
  assert.equal(jumpCalls[0].id, "e20");
  assert.equal(jumpCalls[0].opts.recordReturn, true, label + ": search/timeline jump records origin for .super-jump.stage-return");

  // ── 2i. Reopening search after closing from mine keyword query must re-query in "all" scope (never reuse stale mine results) ──
  searchBtn.dispatch("click");
  scopesWrap.dispatch("click", { target: tabMine });
  searchInput.value = "架构评审";
  searchInput.dispatch("input");
  await flush180();
  assert.equal(MT.getScope(), "mine");
  MT.closeSearch();
  assert.equal(MT.getScope(), "all");
  fetchCalls.length = 0;
  searchBtn.dispatch("click");
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.ok(fetchCalls.some((c) => c.q === "架构评审" && c.role === ""),
    label + ": reopening search with residual query after closing from mine scope must re-fetch in all scope");
  assert.ok(searchList.innerHTML.includes("Calico 回复里才有"),
    label + ": reopened all-scope search replaces stale mine-only hits");

  // ── 2j. Empty-group omission: when topics=0 & archived=0, overview renders My recent only; when all empty, panel hides ──
  MT.closeSearch();
  sandbox.CalicoI18n.setLang("zh", { notify: false, persist: false });
  sandbox.window.__calicoRefreshSearchLang();
  searchInput.value = "";
  MT.setSup({
    entries: [{ id: "e90", role: "user", at: iso(5), text: "只有一条消息" }],
    topics: [],
    workers: [],
    pending: [],
    pinned: [],
    earlier: false,
    router: { status: "idle", alive: true },
  });
  MT.setHist([]);
  allServerMine.length = 1;
  searchBtn.dispatch("click");
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(searchPanel.hidden, false, label + ": overview stays open with only My recent");
  assert.ok(searchList.innerHTML.includes(">我最近发过的<") && !searchList.innerHTML.includes(">最近话题<") && !searchList.innerHTML.includes(">已归档任务<"),
    label + ": overview omits empty Recent topics and Archived tasks groups");
  assert.ok(!searchList.innerHTML.includes('data-act="ss-switch-scope"'),
    label + ": overview omits View all when <=5 messages and has_more=false");

  MT.closeSearch();
  MT.setSup({ entries: [], topics: [], workers: [], pending: [], pinned: [], earlier: false, router: { status: "idle", alive: true } });
  allServerMine.length = 0;
  searchBtn.dispatch("click");
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(searchPanel.hidden, true, label + ": overview hides panel when all groups are empty");

  // ── 2k. Desktop shortcut kbd text + 1-line reply summary matching, hygiene, i18n & server hydration ──
  assert.equal(searchKbd.textContent, "⌘K", label + ": MacIntel sets #super-search-kbd to ⌘K");
  assert.ok(searchBtn.title.includes("⌘K"), label + ": fine pointer sets search button tooltip shortcut");

  MT.closeSearch();
  MT.setSup({
    entries: [
      { id: "e101", role: "user", at: iso(20), topic: "性能压测", text: "压测指标怎么样？" },
      { id: "e102", role: "calico", at: iso(19), topic: "性能压测", re: { entry: "e101" }, text: "旧回复：正在跑" },
      { id: "e103", role: "calico", at: iso(18), topic: "性能压测", in_reply_to: "e101", text: "【受控回群指引】\n### 压测结论\n已通过 **全部检查**，见 [报告](https://example.com/r) 和 /Users/alex/work/perf.md\n\x60\x60\x60metrics\nP99 延迟 | 28ms | -14ms\n通过率 | 100% | 24/24\n\x60\x60\x60" },
      { id: "e104", role: "user", at: iso(17), topic: "搜索体验", text: "顺序回复能避开事件噪声吗？" },
      { id: "e105", role: "event", at: iso(16), tone: "done", text: "worker finished" },
      { id: "e106", role: "calico", at: iso(15), tone: "peer-note", text: "好友知会不应串台" },
      { id: "e107", role: "calico", at: iso(14), topic: "搜索体验", text: "> [!NOTE]\n已过滤 **系统事件** 并跳过无关卡片。\n\x60\x60\x60go\nreturn nil\n\x60\x60\x60" },
      { id: "e108", role: "user", at: iso(13), topic: "发布流程", text: "不同话题不要串台" },
      { id: "e109", role: "calico", at: iso(12), topic: "数据库迁移", text: "数据库迁移完成" },
      { id: "e110", role: "user", at: iso(11), text: "刚发出还没回复的提问" },
    ],
    topics: [],
    workers: [],
    pending: [],
    pinned: [],
    earlier: false,
    router: { status: "idle", alive: true },
  });
  holdNextTimeline = true;
  allServerMine.push(
    { id: "e110", role: "user", at: iso(11), snippet: "刚发出还没回复的提问" },
    { id: "e108", role: "user", at: iso(13), snippet: "不同话题不要串台", topic: "发布流程" },
    { id: "e104", role: "user", at: iso(17), snippet: "顺序回复能避开事件噪声吗？", topic: "搜索体验", reply_snippet: "已过滤 系统事件 并跳过无关卡片。" },
    { id: "e101", role: "user", at: iso(20), snippet: "压测指标怎么样？", topic: "性能压测", reply_snippet: "压测结论 已通过 全部检查，见 报告 和 perf.md P99 延迟 28ms · 通过率 100%" },
    { id: "e50", role: "user", at: iso(60), snippet: "历史远古提问", topic: "归档专题", reply_snippet: "### 历史结论\n已修复 **游标偏移** [详情](https://example.com/old)" },
  );
  searchBtn.dispatch("click");
  const localReplyHtml = searchList.innerHTML;
  const itemBlock = (html, id) => {
    const start = html.indexOf('data-hit-id="' + id + '"');
    assert.ok(start >= 0, label + ": expected item " + id);
    const end = html.indexOf("</button>", start);
    return html.slice(start, end);
  };
  const blk101 = itemBlock(localReplyHtml, "e101");
  assert.ok(blk101.includes('class="ss-tl-reply"') && blk101.includes("压测结论") && blk101.includes("P99 延迟 28ms") && blk101.includes("perf.md"),
    label + ": 0ms direct reply picks latest in_reply_to/re.entry and renders cleaned 1-line summary");
  assert.ok(!blk101.includes("旧回复") && !blk101.includes("受控回群") && !blk101.includes("###") && !blk101.includes("**") && !blk101.includes("\x60\x60\x60") && !blk101.includes("https://example.com") && !blk101.includes("/Users/alex/"),
    label + ": 0ms reply snippet strips Markdown, metrics fences, links, routing tags, and local paths");
  const blk104 = itemBlock(localReplyHtml, "e104");
  assert.ok(blk104.includes("已过滤 系统事件 并跳过无关卡片。") && !blk104.includes("好友知会") && !blk104.includes("[!NOTE]") && !blk104.includes("return nil"),
    label + ": 0ms sequential reply skips event/peer-note and strips callout & code fence");
  const blk108 = itemBlock(localReplyHtml, "e108");
  assert.ok(!blk108.includes("ss-tl-reply") && !blk108.includes("数据库迁移完成"),
    label + ": 0ms cross-topic Calico message does not attach to different-topic prompt");
  const blk110 = itemBlock(localReplyHtml, "e110");
  assert.ok(!blk110.includes("ss-tl-reply"),
    label + ": 0ms unanswered prompt omits empty reply placeholder");

  // Resolve server timeline -> historical e50 renders sanitized server reply_snippet cleanly.
  page1Hold();
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  const srvReplyHtml = searchList.innerHTML;
  const blk50 = itemBlock(srvReplyHtml, "e50");
  assert.ok(blk50.includes('class="ss-tl-reply"') && blk50.includes("历史结论 已修复 游标偏移 详情") && !blk50.includes("###") && !blk50.includes("**") && !blk50.includes("https://example.com"),
    label + ": server timeline item renders cleaned 1-line reply_snippet");
  assert.ok(blk50.includes("Calico 回复："), label + ": ZH screen-reader reply prefix localized");
  sandbox.CalicoI18n.setLang("en", { notify: false, persist: false });
  sandbox.window.__calicoRefreshSearchLang();
  assert.ok(itemBlock(searchList.innerHTML, "e50").includes("Calico replied: "),
    label + ": EN screen-reader reply prefix updates live");
  assert.ok(!itemBlock(searchList.innerHTML, "e110").includes("ss-tl-reply"),
    label + ": server unanswered prompt still omits empty reply row");
}

(async () => {
  await runSuite("web/app.js", webAppJS);
  console.log("SEARCH_MY_TIMELINE_ALL_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, root, script, ".")
	if err != nil {
		t.Fatalf("search personal timeline test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "SEARCH_MY_TIMELINE_ALL_OK") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
