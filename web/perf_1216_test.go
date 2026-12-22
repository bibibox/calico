package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPerf1216ThumbDimsMemorySummaryAndBootDedup verifies the three 12-16
// performance optimizations end-to-end on the assembled web/app.js,
// web/app-panels.js, and web/app.css bundles:
//  1. P1: Single thumbnails ingest server file_meta before first paint, emit
//     --thumb-ar / --thumb-nat-w + width/height immediately, keep exact 0px
//     content-box ::before placeholder geometry, keep multi-image grids untouched,
//     and preserve pointer-events: none / draggable="false" extension guards.
//  2. P2: Memory view handles 100% summary_only payloads (including instructions.md,
//     notes/index.md, tasks/*.md, messages.md, dreams[0]), lazy-hydrating open
//     cards and preserving explicit/inferred instruction edit/delete/undo.
//  3. P3: Cold boot fires /api/version once (initial SSE onopen does not double
//     fetch, while reconnect after error still probes) and /api/super/settings
//     once across boot + renderTarget(true) + refreshChpSettings.
func TestPerf1216ThumbDimsMemorySummaryAndBootDedup(t *testing.T) {
	t.Parallel()

	cssStr := string(AppCSS())
	for _, pair := range []struct {
		label string
		src   string
	}{
		{"web/app.css", cssStr},
	} {
		for _, needle := range []string{
			`.mine-media.is-single .thumb[style*="--thumb-ar"],`,
			`.mine-media.is-single .thumb[style*="--thumb-ar"]:has(img:not([src])):not(.broken)::before`,
			`flex: 1 0 100%;`,
			`pointer-events: none;`,
			`-webkit-user-drag: none;`,
		} {
			if !strings.Contains(pair.src, needle) {
				t.Fatalf("%s missing required CSS rule %q", pair.label, needle)
			}
		}
	}

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	panelsJSPath := filepath.Join(tmpDir, "app-panels.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}
	if err := os.WriteFile(panelsJSPath, AppPanelsJS(), 0o600); err != nil {
		t.Fatalf("write app-panels.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const panelsSrc = fs.readFileSync(process.argv[2], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "web", "cache.js"), "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
  };
}
function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const listeners = new Map();
  const el = {
    id, tagName: tag, value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, open: false,
    className: "", title: "", dataset: {}, style: {
      _p: new Map(),
      setProperty(k, v) { this._p.set(k, String(v)); },
      getPropertyValue(k) { return this._p.get(k) || ""; },
      removeProperty(k) { this._p.delete(k); },
    },
    classList: makeClassList(), children: [], isConnected: true, scrollTop: 0, scrollHeight: 400, clientHeight: 400, clientWidth: 1000,
    _qs: {}, _qsa: {}, _inserted: "",
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) { for (const fn of (listeners.get(type) || [])) fn({ preventDefault() {}, stopPropagation() {}, ...ev }); },
    querySelector(sel) { return sel in el._qs ? el._qs[sel] : (el._qs[sel] = makeEl(id + ":" + sel)); },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k.startsWith("data-")) { const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()); el.dataset[dk] = String(v); } },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains() { return false; },
    getBoundingClientRect: () => ({ top: 0, bottom: 400, left: 0, right: 1000, width: 1000, height: 400 }),
    focus() {}, blur() {}, append() {}, remove() {}, after() {},
    insertAdjacentHTML(_pos, html) { el._inserted += String(html || ""); },
  };
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    if (sel === "#login") el.hidden = true;
    if (sel === "#super-thread") el.parentElement = makeEl("super-scroller");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};

let fakeNow = 100000;
const fetchCalls = [];
const eventSources = [];
class FakeEventSource {
  constructor(url) {
    this.url = url;
    this.readyState = 1;
    this.onopen = null;
    this.onerror = null;
    this._ls = new Map();
    eventSources.push(this);
  }
  addEventListener(type, fn) { if (!this._ls.has(type)) this._ls.set(type, []); this._ls.get(type).push(fn); }
  close() { this.readyState = 2; }
}
FakeEventSource.CONNECTING = 0;
FakeEventSource.OPEN = 1;
FakeEventSource.CLOSED = 2;

const fileBodies = {
  "instructions.md": "# Instructions from the human\n- 汇报保持简洁\n- (inferred) 测试用隔离库\n",
  "notes/index.md": "# Notes Index\n- perf.md: latency budgets\n",
  "tasks/active-job.md": "# Active Job\n- Next: verify zero CLS\n",
  "dreams/2026-12-16-0400.md": "# Dream\n整理了 3 份笔记并归档 2 件任务。\n",
};
let mockVersion = "dev-test1";
const storage = new Map();

const doc = {
  hidden: false, visibilityState: "visible",
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  head: makeEl("head", "HEAD"),
  querySelector: (sel) => getEl(sel),
  querySelectorAll: () => [],
  createElement: (tag) => makeEl("", tag.toUpperCase()),
  addEventListener() {}, removeEventListener() {},
};
const ctx = {
  Date: class extends Date { static now() { return fakeNow; } },
  Math, JSON, Number, String, Boolean, Array, Object, Map, Set, RegExp, Error, TypeError, Promise,
  URL, URLSearchParams, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
  console, document: doc,
  innerWidth: 1440, innerHeight: 900, scrollY: 0, scrollTo() {},
  performance: { now: () => fakeNow },
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", maxTouchPoints: 0 },
  location: { hash: "#/calico", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/calico", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({ matches: q.includes("min-width: 1281px") || q.includes("min-width: 1024px"), addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
  EventSource: FakeEventSource,
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  AbortController: globalThis.AbortController,
  Event: globalThis.Event || class Event { constructor(t) { this.type = t; } },
  CustomEvent: globalThis.CustomEvent || class CustomEvent { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  HTMLElement: class {},
  HTMLDialogElement: class {},
  Element: class {},
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  CSS: { escape: (s) => String(s) },
  requestAnimationFrame: (fn) => { fn(); return 1; },
  cancelAnimationFrame() {},
  setTimeout: (fn, ms) => (ms === 0 ? (fn(), 1) : 1),
  clearTimeout() {},
  setInterval: () => 1,
  clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  confirm: () => true,
  fetch: async (url, init = {}) => {
    const u = String(url);
    const method = String(init.method || (init.body ? "POST" : "GET")).toUpperCase();
    fetchCalls.push({ url: u, method, body: init.body ? JSON.parse(String(init.body)) : null });
    const mk = (obj, extra = {}) => ({
      ok: true, status: extra.status || 200,
      headers: { get: (k) => (extra.headers && extra.headers[String(k).toLowerCase()]) || null },
      json: async () => obj,
      text: async () => JSON.stringify(obj),
    });
    if (u === "/api/session") return mk({ ok: true });
    if (u.startsWith("/api/version")) {
      return mk({ version: mockVersion, latest: mockVersion, outdated: [], machines: [] }, { headers: { "x-calico-web": "b1" } });
    }
    if (u === "/api/super/settings") {
      return mk({ settings: { worker_kind: "claude", router_kind: "claude", router_model: "sonnet" } }, { headers: { etag: '"s1"' } });
    }
    if (u.startsWith("/api/super/memory/file")) {
      const p = decodeURIComponent(u.split("path=")[1] || "");
      const text = fileBodies[p] ?? "";
      return mk({ file: { name: p.replace(/^dreams\//, ""), text, size: text.length, mod: "2026-12-16T10:00:00Z" } });
    }
    if (u.startsWith("/api/super")) {
      return mk({ router: { alive: true, status: "idle", kind: "claude" }, entries: [], workers: [], pending: [], pinned: [], topics: [], queued: 0 });
    }
    if (u.startsWith("/api/state")) return mk({ ok: true, machines: [], agents: [], shells: [] });
    if (u.startsWith("/api/agent-plugins")) return mk({ plugins: [] });
    return mk({ ok: true });
  },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker));
const expose = [
  "  globalThis.__T = {",
  "    boot, connect, checkUpdates, fetchSettingsCached, renderTarget, refreshChpSettings,",
  "    ingestEntryFileMeta, thumbBtn, renderUserMedia, thumbDims, mountAppPanelsIfRegistered,",
  "    setMemData: (d) => { memData = d; }, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; },",
  "  };",
  "})();",
].join("\n");
vm.runInContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const pMarker = "  return __panelsExport;\n};";
vm.runInContext(panelsSrc.replace(pMarker, "  Object.assign(globalThis.__T, { renderMemoryHTML, hydrateMemoryFold, resolveCachedMemFile });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__T.mountAppPanelsIfRegistered();
const T = ctx.__T;

(async () => {
  // ── P1: ingestEntryFileMeta pre-seeds --thumb-ar / --thumb-nat-w + width/height BEFORE image load ──
  const widePath = "/home/user/.calico/uploads/20261216/af6fcc-wide.png";
  const gridPathA = "/home/user/.calico/uploads/20261216/a.png";
  const gridPathB = "/home/user/.calico/uploads/20261216/b.png";
  T.ingestEntryFileMeta([
    {
      id: "e1", role: "user", text: "附件：\n" + widePath,
      file_meta: [
        { path: widePath, w: 758, h: 194 },
        { path: gridPathA, w: 800, h: 600 },
        { path: gridPathB, w: 600, h: 800 },
      ],
    },
  ]);
  const singleHtml = T.renderUserMedia([widePath]);
  assert.ok(singleHtml.includes('class="mine-media is-single"'), "single image wraps in .mine-media.is-single");
  assert.ok(singleHtml.includes('style="--thumb-ar:3.907216;--thumb-nat-w:758px"'), "first paint emits exact --thumb-ar & --thumb-nat-w before load: " + singleHtml);
  assert.ok(singleHtml.includes('width="758" height="194"'), "first paint emits explicit width/height attrs before load");
  assert.ok(singleHtml.includes('draggable="false"'), "extension guard draggable=false preserved");

  const gridHtml = T.renderUserMedia([gridPathA, gridPathB]);
  assert.ok(gridHtml.includes('class="mine-media is-grid-2"'), "2-image gallery wraps in .is-grid-2");
  assert.equal(gridHtml.includes("--thumb-ar"), false, "multi-image grid must never emit single-image --thumb-ar");

  // ── P2: 100% summary_only memory payload renders open lazy cards & hydrates on demand ──
  const summaryMem = {
    dir: "~/.calico/router",
    summary_mode: true,
    done_count: 10,
    up_front: 4096,
    messages: 1024,
    loaded: 5120,
    budget: 10240,
    files: [
      { name: "instructions.md", title: "Instructions from the human", summary_only: true, size: 80, mod: "2026-12-16T10:00:00Z" },
      { name: "notes/index.md", title: "Notes Index", summary_only: true, size: 60, mod: "2026-12-16T10:00:00Z" },
      { name: "tasks/active-job.md", title: "Zero CLS Rollout", summary_only: true, size: 48, mod: "2026-12-16T10:00:00Z" },
      { name: "tasks/plain-job.md", title: "Plain Job", preview: "Next: ship patch", summary_only: true, size: 42, mod: "2026-12-16T10:00:00Z" },
      { name: "messages.md", preview: "12-16 10:00 已完成巡检", summary_only: true, size: 120, mod: "2026-12-16T10:00:00Z" },
    ],
    dreams: [
      { name: "2026-12-16-0400.md", preview: "整理了 3 份笔记并归档 2 件任务。", summary_only: true, size: 100, mod: "2026-12-16T04:00:00Z" },
    ],
  };
  T.setMemData(summaryMem);
  const memView = T.renderMemoryHTML(summaryMem, "");
  assert.ok(memView.html.includes('open data-path="instructions.md"'), "instructions.md stays open by default in summary_mode");
  assert.ok(memView.html.includes('data-mem-custom="instructions"'), "summary_only instructions.md marks lazy custom instructions hydration");
  assert.ok(!memView.html.includes("还没有长期约定"), "summary_only instructions.md must not flash empty-instructions copy before lazy load");
  assert.ok(memView.html.includes('open data-path="notes/index.md"'), "notes/index.md stays open by default in summary_mode");
  assert.ok(memView.html.includes("Zero CLS Rollout"), "collapsed active task renders non-redundant Title in summary_mode");
  assert.ok(memView.html.includes("Next: ship patch"), "collapsed redundant-title task falls back to preview in summary_mode");
  assert.ok(memView.html.includes("整理了 3 份笔记并归档 2 件任务"), "latest dream summary row renders from preview without full text");

  // Hydrate instructions.md lazy fold via /api/super/memory/file
  const insDetails = makeEl("ins-fold", "DETAILS");
  insDetails.open = true;
  insDetails.dataset = { path: "instructions.md" };
  const insView = makeEl("ins-view");
  insView.dataset = { memLazy: "1", memKind: "file", memEdit: "1", memCustom: "instructions" };
  insDetails._qs['[data-view][data-mem-lazy="1"]'] = insView;
  insDetails._qs[".mem-tools"] = null;
  await T.hydrateMemoryFold(insDetails);
  assert.ok(insView.innerHTML.includes('data-ins-group="explicit"') && insView.innerHTML.includes("汇报保持简洁"), "lazy-hydrated instructions.md renders explicit group");
  assert.ok(insView.innerHTML.includes('data-ins-group="inferred"') && insView.innerHTML.includes('data-act="mem-ins-del"'), "lazy-hydrated instructions.md renders inferred group with delete action");
  assert.ok(insView._inserted.includes('data-act="mem-edit"'), "lazy-hydrated instructions.md appends mem-tools with Edit");
  assert.equal(fetchCalls.filter((c) => c.url.startsWith("/api/super/memory/file?path=instructions.md")).length, 1, "instructions.md fetched once on demand");

  // ── P3: Cold boot deduplicates /api/version and /api/super/settings to 1x each ──
  fetchCalls.length = 0;
  await T.boot();
  await new Promise((r) => setImmediate(r));
  // Initial SSE onopen fires right after boot
  assert.ok(eventSources.length >= 1, "boot opens SSE EventSource");
  const es = eventSources[eventSources.length - 1];
  es.onopen?.();
  await new Promise((r) => setImmediate(r));
  // Back-to-back renderTarget(true) + fresh fetchSettingsCached({ maxAgeMs: 5000 }) during boot window
  await T.renderTarget(true);
  await T.fetchSettingsCached({ maxAgeMs: 5000 });

  const verBootCalls = fetchCalls.filter((c) => c.url.startsWith("/api/version"));
  const setBootCalls = fetchCalls.filter((c) => c.url === "/api/super/settings");
  assert.equal(verBootCalls.length, 1, "cold boot + initial SSE onopen must call /api/version exactly once, got " + verBootCalls.length);
  assert.equal(setBootCalls.length, 1, "cold boot + renderTarget(true) must call /api/super/settings exactly once, got " + setBootCalls.length);

  // Subsequent SSE error + reconnect MUST still probe /api/version immediately!
  mockVersion = "dev-test2";
  es.readyState = 0;
  await es.onerror?.();
  es.readyState = 1;
  es.onopen?.();
  await new Promise((r) => setImmediate(r));
  const verAfterReconnect = fetchCalls.filter((c) => c.url.startsWith("/api/version"));
  assert.equal(verAfterReconnect.length, 2, "SSE reconnect after error must still probe /api/version");

  // Explicit header popover open & post-TTL refresh still revalidate /api/super/settings!
  await T.refreshChpSettings();
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/settings").length, 2, "explicit popover refreshChpSettings still hits /api/super/settings");
  fakeNow += 6000;
  await T.renderTarget(true);
  assert.equal(fetchCalls.filter((c) => c.url === "/api/super/settings").length, 3, "post-TTL renderTarget(true) revalidates /api/super/settings");

  console.log("ALL_PERF_1216_JS_CONTRACTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, filepath.Join(".."), script, appJSPath, panelsJSPath); err != nil {
		t.Fatalf("perf 1216 JS contract failed: %v\n%s", err, string(out))
	}
}
