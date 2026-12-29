package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWaitingTimerThreadDrawerUIAndCache(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(process.cwd(), "cache.js"), "utf8");

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tag = "DIV") {
  const subBySel = new Map();
  const el = {
    id, tagName: tag, hidden: false, _className: "", _html: "", textContent: "", value: "", checked: false, disabled: false, open: false,
    dataset: {}, style: { setProperty() {}, removeProperty() {}, getPropertyValue() { return ""; } }, attrs: {}, children: [],
    setAttribute(k, v) {
      this.attrs[k] = String(v);
      if (k === "class") this.classList._setFromString(v);
      if (k.startsWith("data-")) {
        const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
        this.dataset[dk] = String(v);
      }
    },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    removeAttribute(k) { delete this.attrs[k]; },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    append() {}, prepend() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, insertBefore(c) { return c; }, remove() {}, replaceWith() {},
    focus() {}, blur() {}, scrollTo() {}, scrollIntoView() {},
    querySelector(sel) {
      if (!subBySel.has(sel)) subBySel.set(sel, makeEl("", "DIV"));
      return subBySel.get(sel);
    },
    querySelectorAll() { return []; },
    closest() { return null; }, contains() { return false; },
    matches() { return false; },
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 300, height: 400 }; },
    get className() { return this._className; },
    set className(v) { this.classList._setFromString(v); },
    get innerHTML() { return this._html; },
    set innerHTML(v) { this._html = String(v || ""); },
  };
  el.classList = makeClassList(el);
  return el;
}

const byId = new Map();
const getEl = (id, tag = "DIV") => {
  if (!byId.has(id)) byId.set(id, makeEl(id, tag));
  return byId.get(id);
};
const thPopList = getEl("calico-threads-list");
const openNotesDot = getEl("open-notes-dot", "SPAN");
const threadsDot = getEl("calico-threads-dot", "SPAN");
const openNotesBtn = getEl("open-notes-btn", "BUTTON");
const threadsCnt = getEl("np-threads-cnt", "SPAN");
const threadsMore = getEl("np-threads-more", "SPAN");

const fixedNow = Date.parse("2026-12-08T10:00:00.000Z");
class FixedDate extends Date {
  constructor(...a) { super(...(a.length ? a : [fixedNow])); }
  static now() { return fixedNow; }
}
const store = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false,
  visibilityState: "visible",
  title: "Calico",
  hasFocus: () => true,
  getElementById: (id) => getEl(id),
  querySelector: (sel) => (sel && sel.startsWith("#") ? getEl(sel.slice(1)) : null),
  querySelectorAll: () => [],
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
  createDocumentFragment: () => makeEl("", "#FRAG"),
};
const win = {
  document: doc,
  location: { hash: "#/calico", href: "http://127.0.0.1/#/calico", origin: "http://127.0.0.1", pathname: "/", search: "" },
  history: { replaceState() {}, pushState() {} },
  navigator: { userAgent: "node", language: "en-US", languages: ["en-US"] },
  localStorage: {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => { store.set(k, String(v)); },
    removeItem: (k) => { store.delete(k); },
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  Event: class { constructor(t) { this.type = t; } },
  CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
  setTimeout: () => 1, clearTimeout() {},
  setInterval: () => 1, clearInterval() {},
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLDialogElement: class {},
  EventSource: class { close() {} addEventListener() {} },
  CSS: { escape: (s) => String(s) },
  fetch: () => new Promise(() => {}),
  Date: FixedDate,
  URL, URLSearchParams, Map, Set, WeakMap, WeakSet, Promise, Error, RegExp, JSON, Math, Number, String, Boolean, Array, Object, Symbol, Intl,
  console,
  innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1,
  performance: { now: () => 0 },
};
win.window = win;
win.self = win;
win.globalThis = win;

const ctx = vm.createContext(win);
vm.runInContext(i18nSrc, ctx);
win.CalicoI18n.setLang("en", { persist: false, notify: false });
vm.runInContext(cacheSrc, ctx);

// 1) Verify cache.js compactPayload preserves valid waiting_timers/topic waiting fields and strips Go zero timestamps.
const compacted = win.__calicoCache.compactPayload(
  {
    router: { alive: true, status: "idle" },
    entries: [],
    pending: [],
    pinned: [],
    workers: [],
    topics: [
      {
        root_id: "e1", latest_id: "e3", total_count: 3, topic: "CI Pipeline",
        has_waiting_timer: true, waiting_timer_next_run: "2026-12-08T10:45:00Z",
      },
      {
        root_id: "e4", latest_id: "e6", total_count: 3, topic: "Legacy Zero Topic",
        waiting_timer_next_run: "0001-01-01T00:00:00Z",
      },
    ],
    waiting_timers: [
      { topic: "Deploy Check", next_run: "2026-12-08T11:15:00Z" },
      { topic: "Zero Timer", next_run: "0001-01-01T00:00:00Z" },
    ],
  },
  { machines: [], agents: [] }
);
assert.equal(compacted.sup.topics[0].has_waiting_timer, true);
assert.equal(compacted.sup.topics[0].waiting_timer_next_run, "2026-12-08T10:45:00Z");
assert.equal(compacted.sup.topics[1].has_waiting_timer, undefined);
assert.equal(compacted.sup.topics[1].waiting_timer_next_run, undefined);
assert.equal(JSON.stringify(compacted.sup.waiting_timers), JSON.stringify([{ topic: "Deploy Check", next_run: "2026-12-08T11:15:00Z" }]));

// 2) Instrument app.js to expose renderCalicoThreadsMenu and sup/state hooks.
const hookCode = "\n  window.__testHook = { buildStatus() { return topbarTopicStatus(collectNotebookTopicRows().allRows.find(r => r.th.rootId === 'e10')); }, setSup(v) { sup = v; }, setState(v) { state = v; }, setReadCursor(id) { readCursorId = id; }, render: () => renderCalicoThreadsMenu() };\n})();";
const patched = appSrc.replace(/\}\)\(\);\s*$/, hookCode);
assert.ok(patched.includes("__testHook"), "failed to inject test hook");
vm.runInContext(patched, ctx);

const hook = win.__testHook;
hook.setState({ machines: [], agents: [] });

// All messages are already read (readCursorId = e20) so unread is false.
hook.setReadCursor("e20");
const initialSup = {
  router: { alive: true, status: "idle" },
  last_read_entry_id: "e20",
  pending: [],
  pinned: [],
  workers: [
    { name: "wk-live", status: "working", ended: false, topic: "Active Build", created_at: "2026-12-08T09:50:00Z" },
  ],
  msg_states: {},
  entries: [
    { id: "e10", role: "user", thread: "chat:main", topic: "Active Build", text: "build", at: "2026-12-08T09:50:00Z" },
    { id: "e11", role: "calico", thread: "chat:main", topic: "Active Build", text: "building", at: "2026-12-08T09:51:00Z", re: { entry: "e10" } },
    { id: "e12", role: "user", thread: "chat:main", topic: "Deploy Check", text: "kick off deploy", at: "2026-12-08T09:52:00Z" },
    { id: "e13", role: "calico", thread: "chat:main", topic: "Deploy Check", text: "queued; checking back in 45m", at: "2026-12-08T09:53:00Z", re: { entry: "e12" } },
    { id: "e14", role: "user", thread: "chat:main", topic: "Done Topic", text: "a", at: "2026-12-08T09:10:00Z" },
    { id: "e15", role: "calico", thread: "chat:main", topic: "Done Topic", text: "b", at: "2026-12-08T09:11:00Z", re: { entry: "e14" } },
    { id: "e16", role: "user", thread: "chat:main", topic: "Done Topic", text: "thanks", at: "2026-12-08T09:12:00Z", re: { entry: "e15" } },
  ],
  topics: [
    { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-08T09:51:00Z", topic: "Active Build", total_count: 2, active_workers: ["wk-live"], entry_ids: ["e10", "e11"] },
    { root_id: "e12", latest_id: "e13", latest_role: "calico", latest_at: "2026-12-08T09:53:00Z", topic: "Deploy Check", total_count: 2, entry_ids: ["e12", "e13"], has_waiting_timer: true, waiting_timer_next_run: "2026-12-08T10:45:00Z" },
    { root_id: "e14", latest_id: "e16", latest_role: "user", latest_at: "2026-12-08T09:12:00Z", topic: "Done Topic", total_count: 3, entry_ids: ["e14", "e15", "e16"] },
    { root_id: "e1", latest_id: "e3", latest_role: "calico", latest_at: "2026-12-06T08:00:00Z", topic: "Old Eval Job", preview: "waiting for batch", total_count: 3, has_waiting_timer: true, waiting_timer_next_run: "2026-12-08T10:30:00Z" },
  ],
  waiting_timers: [
    { topic: "  deploy   check ", next_run: "2026-12-08T10:45:00Z" },
  ],
};
hook.setSup(initialSup);
hook.render();
assert.equal(hook.buildStatus(), "running");
const html = thPopList.innerHTML;
const activeSection = html.split("np-th-sec-inactive")[0];
const historySection = html.split("np-th-sec-inactive")[1] || "";

// Active section has Active Build (working), Deploy Check (in-window waiting), and Old Eval Job (off-window waiting).
assert.ok(activeSection.includes("Active Build"), "Active Build should be in active list");
assert.ok(activeSection.includes("Deploy Check"), "In-window waiting topic should stay in active list after being read");
assert.ok(activeSection.includes("Old Eval Job"), "Off-window waiting topic should stay in active list");
assert.ok(historySection.includes("Done Topic"), "Finished read topic should be in History");
assert.equal(threadsCnt.textContent, "3", "active count should be 3");

// Ordering: Active Build (tier 3) appears BEFORE Deploy Check & Old Eval Job (tier 4).
assert.ok(activeSection.indexOf("Active Build") < activeSection.indexOf("Deploy Check"), "waiting topic must order below working topic");
assert.ok(activeSection.indexOf("Active Build") < activeSection.indexOf("Old Eval Job"), "off-window waiting topic must order below working topic");

// Quiet static waiting indicator: .th-pop-dot.is-waiting + .th-pop-cue.is-waiting with next-run hint; NO busy spinner, NO unread badge.
assert.ok(activeSection.includes('class="th-pop-dot is-waiting"'), "waiting topic must render quiet static waiting dot");
assert.ok(activeSection.includes('class="th-pop-cue is-waiting"'), "waiting topic must render quiet waiting next-run cue");
assert.ok(activeSection.includes('data-th-waiting="1"'), "waiting topic must mark data-th-waiting");
assert.ok(!activeSection.includes("is-calico-busy"), "waiting topic must not render active busy spinner");
assert.equal(openNotesDot.hidden, true, "waiting timer must not light up top-level unread/attention badge");
assert.equal(threadsDot.hidden, true, "waiting timer must not light up threads attention dot");
assert.equal(openNotesBtn.classList.contains("has-unread"), false, "waiting timer must not set has-unread");

hook.setSup({ ...initialSup, workers: [{ ...initialSup.workers[0], status: "waiting" }] });
hook.render();
assert.equal(hook.buildStatus(), "waiting", "a topic with only waiting workers does not purr");
assert.ok(!thPopList.innerHTML.includes('class="th-pop-dot is-worker"'), "the waiting sub-row keeps a quiet indicator");

// 3) Once waiting timers clear (fired or deleted), read waiting topics drop out of active list cleanly.
hook.setSup({
  router: { alive: true, status: "idle" },
  last_read_entry_id: "e20",
  pending: [],
  pinned: [],
  workers: [
    { name: "wk-live", status: "working", ended: false, topic: "Active Build", created_at: "2026-12-08T09:50:00Z" },
  ],
  msg_states: {},
  entries: [
    { id: "e10", role: "user", thread: "chat:main", topic: "Active Build", text: "build", at: "2026-12-08T09:50:00Z" },
    { id: "e11", role: "calico", thread: "chat:main", topic: "Active Build", text: "building", at: "2026-12-08T09:51:00Z", re: { entry: "e10" } },
    { id: "e12", role: "user", thread: "chat:main", topic: "Deploy Check", text: "kick off deploy", at: "2026-12-08T09:52:00Z" },
    { id: "e13", role: "calico", thread: "chat:main", topic: "Deploy Check", text: "queued; checking back in 45m", at: "2026-12-08T09:53:00Z", re: { entry: "e12" } },
  ],
  topics: [
    { root_id: "e10", latest_id: "e11", latest_role: "calico", latest_at: "2026-12-08T09:51:00Z", topic: "Active Build", total_count: 2, active_workers: ["wk-live"], entry_ids: ["e10", "e11"] },
    { root_id: "e12", latest_id: "e13", latest_role: "calico", latest_at: "2026-12-08T09:53:00Z", topic: "Deploy Check", total_count: 2, entry_ids: ["e12", "e13"] },
  ],
  waiting_timers: [],
});
hook.render();

const htmlAfter = thPopList.innerHTML;
const activeAfter = htmlAfter.split("np-th-sec-inactive")[0];
const historyAfter = htmlAfter.split("np-th-sec-inactive")[1] || "";
assert.equal(threadsCnt.textContent, "1", "only Active Build should remain active after waiting timers clear");
assert.ok(!activeAfter.includes("Deploy Check"), "Deploy Check must leave active list once waiting timer clears");
assert.ok(historyAfter.includes("Deploy Check"), "Deploy Check should fall back into History once waiting timer clears");

// 4) Regression: legacy/cached Go zero time ("0001-01-01T00:00:00Z") must not trap completed topics in active list.
hook.setSup({
  router: { alive: true, status: "idle" },
  last_read_entry_id: "e20",
  pending: [],
  pinned: [],
  workers: [],
  msg_states: {},
  entries: [
    { id: "e14", role: "user", thread: "chat:main", topic: "Done In-Window", text: "a", at: "2026-12-08T09:10:00Z" },
    { id: "e15", role: "calico", thread: "chat:main", topic: "Done In-Window", text: "b", at: "2026-12-08T09:11:00Z", re: { entry: "e14" } },
    { id: "e16", role: "user", thread: "chat:main", topic: "Done In-Window", text: "thanks", at: "2026-12-08T09:12:00Z", re: { entry: "e15" } },
  ],
  topics: [
    {
      root_id: "e14", latest_id: "e16", latest_role: "user", latest_at: "2026-12-08T09:12:00Z",
      topic: "Done In-Window", title: "Done In-Window", preview: "thanks",
      total_count: 3, reply_count: 2,
      waiting_timer_next_run: "0001-01-01T00:00:00Z",
    },
    {
      root_id: "e2", latest_id: "e4", latest_role: "calico", latest_at: "2026-12-08T08:00:00Z",
      topic: "Done Off-Window", title: "Done Off-Window", preview: "completed",
      total_count: 3, reply_count: 2,
      waiting_timer_next_run: "0001-01-01T00:00:00Z",
    },
  ],
  waiting_timers: [
    { topic: "Done In-Window", next_run: "0001-01-01T00:00:00Z" },
  ],
});
hook.render();

const htmlZero = thPopList.innerHTML;
const activeZero = htmlZero.split("np-th-sec-inactive")[0];
const historyZero = htmlZero.split("np-th-sec-inactive")[1] || "";
assert.equal(threadsCnt.textContent, "", "no active topics expected when only zero waiting_timer_next_run is present");
assert.ok(!activeZero.includes("Done In-Window") && !activeZero.includes("Done Off-Window"), "completed topics with zero time must not appear in active list");
assert.ok(historyZero.includes("Done In-Window") && historyZero.includes("Done Off-Window"), "completed topics with zero time must be in History");
assert.ok(!htmlZero.includes('data-th-waiting="1"') && !htmlZero.includes("0001-01-01"), "zero waiting_timer_next_run must not render waiting indicator");
`
	if out, err := runNodeScript(t, ".", script, appJSPath); err != nil {
		t.Fatalf("node waiting timer thread drawer test failed: %v\n%s", err, out)
	}
}
