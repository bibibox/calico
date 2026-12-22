package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebNotebookClosedTopicsAnd7dPendingContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webThreadSrc = bundle.readWebAppThreadJS(rootDir);
const appTargets = [
  { label: "web/app.js", src: bundle.readWebAppJS(rootDir) },
];

function createHarness(label, appSrc) {
  let nowMs = 300000;
  let timerSeq = 0;
  const timers = new Map();
  const storage = new Map();

  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); },
      remove: (...cs) => { for (const c of cs) set.delete(c); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(tag = "DIV", id = "") {
    const attrs = new Map();
    const listeners = new Map();
    if (id) attrs.set("id", id);
    const el = {
      nodeType: 1,
      tagName: String(tag).toUpperCase(),
      id,
      hidden: false,
      disabled: false,
      value: "",
      textContent: "",
      _innerHTML: "",
      style: { setProperty() {}, removeProperty() {} },
      dataset: {},
      classList: makeClassList(),
      children: [],
      scrollTop: 0,
      scrollHeight: 800,
      clientHeight: 600,
      clientWidth: 280,
      offsetHeight: 36,
      parentElement: null,
      get innerHTML() { return this._innerHTML; },
      set innerHTML(v) { this._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      querySelector(sel) { return makeEl(/input|textarea/i.test(sel || "") ? "INPUT" : "DIV"); },
      querySelectorAll() { return []; },
      closest() { return null; },
      focus() {},
      blur() {},
      scrollIntoView() {},
      getBoundingClientRect: () => ({ top: 0, bottom: 36, left: 0, right: 280, width: 280, height: 36 }),
      appendChild(c) { if (c && typeof c === "object") { this.children.push(c); c.parentElement = this; } return c; },
      append(...cs) { for (const c of cs) this.appendChild(c); },
      prepend(...cs) { for (const c of cs.reverse()) if (c && typeof c === "object") { this.children.unshift(c); c.parentElement = this; } },
      insertBefore(c) { return this.appendChild(c); },
      replaceChildren(...cs) { this.children = []; this.append(...cs); },
      contains(n) { return n === this || this.children.some((c) => c === n || c.contains?.(n)); },
      remove() {},
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!sel) return null;
    if (els.has(sel)) return els.get(sel);
    const id = sel.startsWith("#") ? sel.slice(1) : "";
    const tag = /btn|tab/i.test(sel) ? "BUTTON" : "DIV";
    const el = makeEl(tag, id);
    if (sel === "#super-thread") el.parentElement = makeEl("DIV", "v-calico");
    els.set(sel, el);
    return el;
  };
  for (const sel of [
    "#notes-pane", "#open-notes-btn", "#open-notes-dot", "#calico-threads-dot",
    "#calico-threads-list", "#np-threads-cnt", "#np-threads-more",
    "#np-tab-threads", "#np-tab-tasks", "#np-panel-threads", "#np-panel-tasks",
    "#pending-wrap", "#pending-bar", "#pending-list", "#super-thread", "#thread-drawer", "#td-body", "#td-list",
  ]) getEl(sel);

  const doc = {
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("DIV"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(nowMs); return 0; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }),
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error,
    TypeError, Uint8Array, Intl,
    performance: { now: () => nowMs },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const hook = [
    "window.__leanRecall = {",
    "  setView: (v) => { view = v; },",
    "  setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "  setSup: (s) => { sup = normSup(s); dismissedLocal.clear(); pickedReplyOpts.clear(); pendingSays.length = 0; invalidateCalicoThreadsMenu(); },",
    "  dismissLocal: (id) => { dismissedLocal.add(id); invalidateCalicoThreadsMenu(); },",
    "  activePending: () => activePending(),",
    "  renderCalicoThreadsMenu: () => renderCalicoThreadsMenu(),",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": expected IIFE closing");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + appSrc.slice(idx)), ctx, { filename: label });
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

  return { T: ctx.window.__leanRecall, ctx, getEl };
}

for (const tgt of appTargets) {
  const { T, ctx, getEl } = createHarness(tgt.label, tgt.src);
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  const now = Date.now();
  const tsMin = (m) => new Date(now - m * 60000).toISOString();
  const tsHr = (h) => new Date(now - h * 3600000).toISOString();

  // 1) Render wire topics covering:
  //    - Stuck worker topic (active #1)
  //    - 3-day-old pending card topic (ABSENT from 24h sup.pending! -> active #2)
  //    - Active running worker topic (active #3)
  //    - Checkbox-less open task topic (progress.total === 0 -> active #4, NO 0/0 ring/stat!)
  //    - Closed recent topic (closed: true, even with pinned/task/unread flags -> MUST sink to .np-th-sec-inactive!)
  T.setState({
    agents: [
      { pane_id: "p-stuck", name: "wk-stuck", kind: "codex", status: "blocked", is_agent: true },
      { pane_id: "p-run", name: "wk-run", kind: "codex", status: "working", is_agent: true },
    ],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    hasPending: true,
    pending: [], // 24h pending-bar is EMPTY!
    pinned_topics: ["Archived Pin"],
    workers: [
      { name: "wk-stuck", kind: "codex", status: "blocked", pane_id: "p-stuck", topic: "Build Blocker", created_at: tsMin(20) },
      { name: "wk-run", kind: "codex", status: "working", pane_id: "p-run", topic: "Bench Run", created_at: tsMin(10) },
    ],
    entries: [
      { id: "e1", role: "user", text: "Fix build", at: tsMin(25), topic: "Build Blocker" },
      { id: "e2", role: "calico", text: "Blocked on approval", at: tsMin(20), re: { entry: "e1" }, topic: "Build Blocker" },
    ],
    topics: [
      {
        root_id: "e1", latest_id: "e2", latest_at: tsMin(20), latest_role: "calico",
        topic: "Build Blocker", title: "Build Blocker", total_count: 2, entry_ids: ["e1", "e2"],
        workers: ["wk-stuck"], active_workers: ["wk-stuck"], stuck: true, focus_id: "e2",
      },
      {
        root_id: "e10", latest_id: "e11", latest_at: tsHr(72), latest_role: "calico",
        topic: "72h Decision", title: "72h Decision", total_count: 2, entry_ids: ["e10", "e11"],
        pending_ids: ["e11"], pending_kind: "opt", focus_id: "e11", preview: "Ship v2 now?",
      },
      {
        root_id: "e20", latest_id: "e21", latest_at: tsMin(10), latest_role: "calico",
        topic: "Bench Run", title: "Bench Run", total_count: 2, entry_ids: ["e20", "e21"],
        workers: ["wk-run"], active_workers: ["wk-run"], focus_id: "e21",
      },
      {
        root_id: "e30", latest_id: "e31", latest_at: tsHr(48), latest_role: "calico",
        topic: "Prose Task", title: "Prose Task", total_count: 2, entry_ids: ["e30", "e31"],
        focus_id: "e31", progress: { task_id: "prose-task", done: 0, total: 0 },
      },
      {
        root_id: "e40", latest_id: "e41", latest_at: tsMin(2), latest_role: "calico",
        topic: "Archived Pin", title: "Archived Pin", total_count: 3, entry_ids: ["e40", "e41"],
        focus_id: "e41", pinned: true, closed: true, unread: true,
        progress: { task_id: "closed-task", done: 1, total: 2 },
      },
    ],
  });
  T.renderCalicoThreadsMenu();

  // Pending bar stays strictly empty (24h).
  assert.equal(T.activePending().length, 0, tgt.label + ": 72h pending card must not enter 24h pending-bar");

  const listHtml = getEl("#calico-threads-list").innerHTML;
  const splitIdx = listHtml.indexOf("np-th-sec-inactive");
  assert.ok(splitIdx > 0, tgt.label + ": closed topic must render inside existing .np-th-sec-inactive section");

  const activeHtml = listHtml.slice(0, splitIdx);
  const inactiveHtml = listHtml.slice(splitIdx);

  // Active count excludes closed topic -> exactly 4 active rows!
  assert.equal(getEl("#np-threads-cnt").textContent, "4", tgt.label + ": active count must exclude closed topic");

  // Natural sorting in active section: stuck (e1) > 72h pending (e10) > active worker (e20) > checkbox-less task (e30).
  const activePicks = [...activeHtml.matchAll(/data-th-pick="([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(activePicks, ["e1", "e10", "e20", "e30"], tgt.label + ": active order preserved");

  // 72h pending card stays visible as pending in Notebook active section!
  assert.ok(activeHtml.includes('data-th-pick="e10"') && activeHtml.includes('data-th-pending="1"'),
    tgt.label + ": 72h pending topic must keep pending state even when sup.pending (24h) is empty");

  // Checkbox-less task stays active with data-np-task="prose-task" and NO bogus 0/0 badge or ring.
  const proseRow = (activeHtml.match(/<div class="th-card[\s\S]*?data-th-pick="e30"[\s\S]*?<\/div>\s*<\/div>/) || [""])[0];
  assert.ok(proseRow.includes('data-np-task="prose-task"'), tgt.label + ": checkbox-less task keeps task link");
  assert.ok(!proseRow.includes("0/0") && !proseRow.includes("np-task-ring"),
    tgt.label + ": checkbox-less task must not render bogus 0/0 badge or ring");

  // Closed topic sits ONLY in .np-th-sec-inactive, marked closed & inactive, NEVER in activeHtml.
  assert.ok(!activeHtml.includes('data-th-pick="e40"'), tgt.label + ": closed topic must NOT appear in active section");
  assert.ok(inactiveHtml.includes('data-th-pick="e40"') && inactiveHtml.includes('data-th-closed="1"'),
    tgt.label + ": closed topic must appear inside .np-th-sec-inactive with data-th-closed=1");
  assert.ok(!inactiveHtml.includes('data-th-unread="1"') && !inactiveHtml.includes('data-th-pending="1"'),
    tgt.label + ": closed topic in history must not show unread or pending cues");

  // Zero-bloat guard: every row has at most 2 hover action buttons (rename + pin, NO 3rd icon),
  // and no snooze / undo toast / extra bucket headers exist.
  const rowWraps = listHtml.match(/<div class="th-row-wrap[\s\S]*?<\/div>\s*(?:<button type="button" class="th-wk-sub|<\/div>)/g) || [];
  assert.ok(rowWraps.length >= 5, tgt.label + ": expected rendered rows");
  for (const w of rowWraps) {
    const actionBtns = (w.match(/class="th-(?:rename|pin|close|snooze)-btn/g) || []).length;
    assert.ok(actionBtns <= 2, tgt.label + ": row must never add a 3rd hover action icon: " + w);
  }
  assert.ok(!listHtml.includes("snooze") && !listHtml.includes("th-close-btn"),
    tgt.label + ": notebook must remain zero-bloat without close/snooze icons");

  // Local optimistic dismissal of the 72h pending card clears its pending cue immediately!
  T.dismissLocal("e11");
  T.renderCalicoThreadsMenu();
  const afterDismissActive = getEl("#calico-threads-list").innerHTML.split("np-th-sec-inactive")[0];
  assert.ok(!afterDismissActive.includes('data-th-pick="e10"'),
    tgt.label + ": locally dismissed 72h pending card must clear from active section immediately");

  // 2) Verify closed-only snapshot clears notebook attention dots completely.
  T.setState({ agents: [] });
  T.setSup({
    router: { status: "idle", alive: true },
    hasPending: true,
    pending: [],
    pinned_topics: [],
    workers: [],
    entries: [],
    topics: [
      {
        root_id: "e50", latest_id: "e51", latest_at: tsMin(1), latest_role: "calico",
        topic: "Done Chat", title: "Done Chat", total_count: 3, entry_ids: ["e50", "e51"],
        closed: true, unread: true,
      },
    ],
  });
  T.renderCalicoThreadsMenu();
  assert.equal(getEl("#np-threads-cnt").textContent, "", tgt.label + ": closed-only list shows empty active count");
  assert.equal(getEl("#open-notes-dot").hidden, true, tgt.label + ": closed-only list hides #open-notes-dot");
  assert.equal(getEl("#calico-threads-dot").hidden, true, tgt.label + ": closed-only list hides #calico-threads-dot");

  // 3) Verify real Go topicFixture projection handles closed_topics + auto-revive end-to-end.
  T.setSup({
    router: { status: "idle", alive: true },
    pinned_topics: [],
    workers: [],
    closed_topics: { "closed via go": "e62", "revived via go": "e71" },
    entries: [
      { id: "e60", role: "user", text: "Done task", at: tsMin(7), topic: "Closed Via Go" },
      { id: "e61", role: "calico", text: "Checked", at: tsMin(6), re: { entry: "e60" }, topic: "Closed Via Go" },
      { id: "e62", role: "user", text: "Thanks, closing", at: tsMin(5), re: { entry: "e61" }, topic: "Closed Via Go" },
      { id: "e70", role: "user", text: "Initial", at: tsMin(4), topic: "Revived Via Go" },
      { id: "e71", role: "calico", text: "First wrap-up", at: tsMin(3), re: { entry: "e70" }, topic: "Revived Via Go" },
      { id: "e72", role: "calico", text: "New follow-up", at: tsMin(1), re: { entry: "e71" }, topic: "Revived Via Go" },
    ],
  });
  T.renderCalicoThreadsMenu();
  const goHtml = getEl("#calico-threads-list").innerHTML;
  const [goActive, goInactive = ""] = goHtml.split("np-th-sec-inactive");
  assert.ok(goActive.includes('data-th-pick="e70"'), tgt.label + ": auto-revived topic (e72 > e71) must be active");
  assert.ok(!goActive.includes('data-th-pick="e60"') && goInactive.includes('data-th-pick="e60"'),
    tgt.label + ": Go-projected closed topic (e62 <= e62) must sink into .np-th-sec-inactive");
}

console.log("ALL_LEAN_ACTIVE_RECALL_NOTEBOOK_TESTS_OK");
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("lean active recall notebook test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "ALL_LEAN_ACTIVE_RECALL_NOTEBOOK_TESTS_OK") {
		t.Fatalf("unexpected node test output: %s", string(out))
	}
}
