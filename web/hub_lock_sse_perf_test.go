package web

import (
	"strings"
	"testing"
)

// TestSSESlimEndedWorkerIndexFrontendCompatibility verifies that both modular
// web/app.js cleanly preserve, update, and clear
// sup.ended_worker_index across full and slim (ended_worker_index_unchanged)
// SSE frames with zero regression to worker lookup, sidebar filtering, task
// search, inline worker chips, and crew index.
func TestSSESlimEndedWorkerIndexFrontendCompatibility(t *testing.T) {
	t.Parallel()

	script := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");
const bundle = require("./scripts/web-bundle.cjs");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

function verifyBundle(label, appSrc, panelsSrc) {
  const idxEnd = appSrc.lastIndexOf("})();");
  assert.ok(idxEnd > 0, label + ": missing IIFE closing");
  const bootNeedle = "  boot();\n";
  const bootPos = appSrc.lastIndexOf(bootNeedle, idxEnd);
  assert.ok(bootPos > 0, label + ": missing boot() call");

  const expose = [
    "  let slices = null;",
    "  globalThis.__T = {",
    "    normSup: (s) => { slices = fillSuperSlices(s, slices); sup = normSup(s); return sup; },",
    "    getSup: () => sup,",
    "    setState: (s) => { state = s; localState = s; },",
    "    setExt: (x) => { ext = x; },",
    "    setHist: (h) => { hist = h; },",
    "    mountAppPanelsIfRegistered,",
    "    allKnownWorkers,",
    "    buildCalicoSessionFilter,",
    "    collectSearchableTasks,",
    "    getWorkerLookup,",
    "    computeReplyThreads,",
    "    computeWorkerThreadMap,",
    "  };",
  ].join("\n");
  const injectedApp = appSrc.slice(0, bootPos) + expose + "\n" + appSrc.slice(idxEnd);

  const makeEl = () => {
    const sub = new Map();
    const el = {
      hidden: false,
      textContent: "",
      innerHTML: "",
      value: "",
      children: [],
      style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } },
      dataset: {},
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      setAttribute() {},
      getAttribute() { return ""; },
      removeAttribute() {},
      addEventListener() {},
      removeEventListener() {},
      querySelector(s) {
        if (!sub.has(s)) sub.set(s, makeEl());
        return sub.get(s);
      },
      querySelectorAll() { return []; },
      closest() { return null; },
      contains() { return false; },
      appendChild(c) { return c; },
      insertBefore(c) { return c; },
      replaceChildren() {},
      append() {},
      focus() {},
      blur() {},
      click() {},
      remove() {},
      getBoundingClientRect() { return { top: 0, left: 0, width: 0, height: 0, right: 0, bottom: 0 }; },
    };
    return el;
  };

  const ctx = {
    console,
    Math, Date, JSON, RegExp, Array, Object, String, Number, Boolean, Set, Map, WeakMap, Promise, Error,
    URL, URLSearchParams,
    encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(0); return 1; }, cancelAnimationFrame() {},
    queueMicrotask: (fn) => Promise.resolve().then(fn),
    performance: { now: () => 0 },
    innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
    navigator: { clipboard: { writeText: async () => {} }, userAgent: "Mozilla/5.0" },
    location: { protocol: "http:", host: "127.0.0.1:7788", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hash: "#/calico" },
    history: { replaceState() {}, pushState() {} },
    localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
    sessionStorage: { getItem() { return null; }, setItem() {}, removeItem() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    HTMLDialogElement: { prototype: { closedBy: "any" } },
    HTMLElement: class {},
    Element: class {},
    Node: class {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => "{}", json: async () => ({}) }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    document: {
      hidden: false,
      visibilityState: "visible",
      activeElement: null,
      hasFocus() { return true; },
      head: makeEl(),
      body: makeEl(),
      documentElement: makeEl(),
      title: "Calico",
      addEventListener() {},
      removeEventListener() {},
      querySelector() { return makeEl(); },
      querySelectorAll() { return []; },
      getElementById() { return makeEl(); },
      createElement() { return makeEl(); },
      createTextNode(s) { return { textContent: s }; },
      createDocumentFragment() { return makeEl(); },
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  vm.runInContext(injectedApp, ctx, { filename: label + "/app.js" });
  vm.runInContext(
    panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__T, { getCrewIndex });\n  return __panelsExport;\n};"),
    ctx,
    { filename: label + "/app-panels.js" }
  );
  ctx.__T.mountAppPanelsIfRegistered();

  const T = ctx.__T;
  assert.ok(T && typeof T.getCrewIndex === "function", label + ": __T hooks not exposed");

  const nowIso = new Date().toISOString();
  const topWorkers = [
    { name: "wk-live-1", label: "实时任务", kind: "codex", status: "working", ended: false, session: "sess-live-1", created_by: "calico", created_at: nowIso },
  ];
  const initialIndex = [
    {
      name: "wk-arch-1", label: "历史归档任务", kind: "claude", status: "failed", ended: true,
      session: "sess-arch-1", session_key: JSON.stringify(["", "", "sess-arch-1"]),
      created_by: "calico", created_at: nowIso, ended_at: nowIso,
    },
  ];
  T.setState({ agents: [], shells: [], machines: [{ id: "", name: "local", local: true, online: true }] });
  T.setExt([{ id: "ext-1", kind: "claude", session: "sess-arch-1", title: "ordinary", live: false }]);
  T.setHist([{ id: "h-1", name: "wk-arch-1", session: "sess-arch-1", kind: "claude", ended: nowIso }]);

  const initialTopics = [
    {
      root_id: "e1", latest_id: "e3", latest_at: nowIso, latest_role: "calico",
      topic: "alpha-topic", title: "Alpha Topic", preview: "Status update",
      total_count: 3, reply_count: 2, entry_ids: ["e1", "e2", "e3"],
      workers: ["wk-live-1"], worker_links: { "wk-live-1": { entry_id: "e2", mention_at: nowIso, structured: true, owns: true, topic_match: true } },
    },
  ];
  const initialThreads = [
    {
      root_id: "e100", latest_id: "e102", latest_at: nowIso, latest_role: "calico",
      topic: "cold-archive", title: "Cold Archive", preview: "Historical summary",
      total_count: 3, reply_count: 2, worker_links_trimmed: true,
      workers: ["wk-arch-1"], worker_links: { "wk-arch-1": { entry_id: "e102", mention_at: nowIso, structured: true, owns: true, topic_match: true } },
    },
  ];

  // 1) Initial full snapshot populates topics, threads, and ended_worker_index.
  T.normSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: topWorkers,
    topics: initialTopics,
    threads: initialThreads,
    ended_worker_index: initialIndex,
    ended_workers_total: 16,
    ended_workers_omitted: 1,
    pending: [], pinned: [],
  });
  assert.equal(T.getSup().ended_worker_index.length, 1, label + ": initial ended_worker_index populated");
  assert.equal(T.getSup().topics.length, 1, label + ": initial topics populated");
  assert.equal(T.getSup().threads.length, 1, label + ": initial threads populated");
  const prevTopicsRef = T.getSup().topics;
  const prevThreadsRef = T.getSup().threads;
  const emptyEntries = [];
  const infoBefore = T.computeReplyThreads(emptyEntries);
  const wtBefore = T.computeWorkerThreadMap();

  // 2) Incremental slim SSE frame (*_unchanged: true for topics, threads, ended_worker_index)
  //    MUST preserve array references, strip transient flags, keep memo caches hit, and keep all lookups intact.
  const slimApplied = T.normSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: [{ ...topWorkers[0], status: "idle" }],
    topics_unchanged: true,
    threads_unchanged: true,
    ended_worker_index_unchanged: true,
    ended_workers_total: 16,
    ended_workers_omitted: 1,
    pending: [], pinned: [],
  });
  assert.equal(slimApplied.topics, prevTopicsRef, label + ": slim frame preserves topics reference identity");
  assert.equal(slimApplied.threads, prevThreadsRef, label + ": slim frame preserves threads reference identity");
  assert.equal("topics_unchanged" in slimApplied, false, label + ": transient topics_unchanged deleted");
  assert.equal("threads_unchanged" in slimApplied, false, label + ": transient threads_unchanged deleted");
  assert.equal(slimApplied.ended_worker_index.length, 1, label + ": slim frame preserves ended_worker_index");
  assert.equal(slimApplied.ended_worker_index[0].name, "wk-arch-1", label + ": slim frame preserves archived worker entry");
  assert.equal("ended_worker_index_unchanged" in slimApplied, false, label + ": transient unchanged flag deleted before cache persistence");
  assert.equal(T.computeReplyThreads(emptyEntries).allThreads.has("e100"), true, label + ": cold thread stays indexed after slim frame");
  assert.equal(T.computeReplyThreads(emptyEntries), infoBefore, label + ": computeReplyThreads memo cache hits when topics/threads refs preserved");
  assert.equal(T.computeWorkerThreadMap(), wtBefore, label + ": computeWorkerThreadMap memo cache hits when topics/threads refs preserved");
  assert.equal(T.computeWorkerThreadMap().get("wk-arch-1")?.rootId, "e100", label + ": worker->cold thread link survives slim frame");
  assert.equal(T.allKnownWorkers().length, 2, label + ": allKnownWorkers includes both active and preserved archived worker");
  assert.equal(T.buildCalicoSessionFilter().isCalicoExternal({ id: "ext-1", kind: "claude", session: "sess-arch-1", title: "ordinary" }), true, label + ": sidebar filter stays intact after slim frame");
  assert.equal(T.collectSearchableTasks().some((x) => x.matchSlug === "wk-arch-1"), true, label + ": task search stays intact after slim frame");
  assert.equal(T.getWorkerLookup().byName.get("wk-arch-1")?.label, "历史归档任务", label + ": worker ref lookup stays intact after slim frame");
  assert.equal(T.getCrewIndex().wordMap.get("wk-arch-1")?.status, "failed", label + ": crew index stays intact after slim frame");

  // 2b) Mixed incremental frame: topics updated, threads & ended_worker_index unchanged.
  const mixedApplied = T.normSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: topWorkers,
    topics: [
      ...initialTopics,
      { root_id: "e4", latest_id: "e5", latest_at: nowIso, latest_role: "calico", topic: "beta-topic", title: "Beta Topic", total_count: 2 },
    ],
    threads_unchanged: true,
    ended_worker_index_unchanged: true,
    pending: [], pinned: [],
  });
  assert.equal(mixedApplied.topics.length, 2, label + ": mixed frame updates topics");
  assert.equal(mixedApplied.threads, prevThreadsRef, label + ": mixed frame preserves threads");
  assert.equal(mixedApplied.ended_worker_index.length, 1, label + ": mixed frame preserves ended_worker_index");

  // 3) Archive-changed full frame replaces ended_worker_index cleanly.
  const updatedApplied = T.normSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: topWorkers,
    topics: initialTopics,
    threads: initialThreads,
    ended_worker_index: [
      ...initialIndex,
      { name: "wk-arch-2", label: "新归档任务", kind: "codex", status: "done", ended: true, session: "sess-arch-2", created_by: "calico", created_at: nowIso, ended_at: nowIso },
    ],
    ended_workers_total: 17,
    ended_workers_omitted: 2,
    pending: [], pinned: [],
  });
  assert.equal(updatedApplied.ended_worker_index.length, 2, label + ": full updated frame updates ended_worker_index to 2");

  // 4) Cleared full frame (neither arrays nor unchanged flags) clears all 3 arrays to [].
  const clearedApplied = T.normSup({
    router: { status: "idle", alive: true },
    entries: [],
    workers: topWorkers,
    pending: [], pinned: [],
  });
  assert.equal(clearedApplied.topics.length, 0, label + ": full frame without topics_unchanged clears topics");
  assert.equal(clearedApplied.threads.length, 0, label + ": full frame without threads_unchanged clears threads");
  assert.equal(clearedApplied.ended_worker_index.length, 0, label + ": full frame without unchanged flag clears stale archive index");
}

verifyBundle("web", bundle.readWebAppJS("."), bundle.readWebAppPanelsJS("."));
console.log("OK: web SSE slim ended_worker_index compatibility verified");
`
	out, err := runNodeScript(t, "..", script)
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK:") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}
