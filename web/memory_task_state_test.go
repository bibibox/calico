package web

import (
	"path/filepath"
	"testing"
)

func TestMemoryTaskStateButtonsContract(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..")

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.cwd();
const bundleHelper = require(path.resolve(root, "scripts/web-bundle.cjs"));
const appSrc = bundleHelper.readWebAppJS(root);
const panelsSrc = bundleHelper.readWebAppPanelsJS(root);
const cssSrc = bundleHelper.readWebAppCSS(root);
const notebookJsSrc = fs.readFileSync(path.resolve(root, "web/js/16-notebook.js"), "utf8");
const i18nSrc = fs.readFileSync(path.resolve(root, "web/i18n.js"), "utf8");

// 1) CSS & floating-notebook minimal guardrails.
{
  const label = "web/app.css", css = cssSrc;
  assert.ok(css.includes(".mem-task-row {"), label + " must define .mem-task-row layout");
  assert.ok(css.includes(".mem-task-row > .mem-fold[open] + .mem-task-row-act { display: none; }"), label + " must hide collapsed-row button when details opens so expanded body stays full width");
  assert.ok(css.includes(".mem-task-act {"), label + " must define frameless .mem-task-act button styles");
  assert.ok(css.includes("border: 0;") && css.includes("background: transparent;"), label + " must keep .mem-task-act frameless");
  assert.ok(css.includes(".mem-task-act:focus-visible"), label + " must style :focus-visible outline for .mem-task-act");
  assert.ok(css.includes(".mem-done-blist > .mem-task-row {"), label + " must apply content-visibility: auto to archived task rows");
}
assert.ok(!notebookJsSrc.includes("mem-task-state") && !notebookJsSrc.includes("mem-task-act"), "floating notebook (16-notebook.js) must stay minimal without archive/restore buttons");

// 2) Lightweight VM harness (Node v22 OOM-safe: scalar assertions only, never pass fake DomNodes to assert).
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
  const listeners = new Map();
  const attrs = new Map();
  const el = {
    id, tagName: tag, value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, open: false,
    className: "", title: "", style: { setProperty() {}, removeProperty() {} }, dataset: {},
    classList: makeClassList(), children: [], options: [], isConnected: true, _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) {
      if (Object.prototype.hasOwnProperty.call(el._qs, sel)) return el._qs[sel];
      const child = makeEl(id + ":" + sel);
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains() { return false; },
    append() {}, remove() {}, after() {},
    insertAdjacentHTML(_pos, html) { el._inserted = (el._inserted || "") + html; },
    focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 }; },
  };
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) bySel.set(sel, makeEl(sel));
  return bySel.get(sel);
};

let activeLang = "zh";
const fetchCalls = [];
let nextTaskStateResponse = { status: 200, body: { ok: true, from: "tasks/done/old-job.md", path: "tasks/old-job.md", state: "active", changed: true, renamed: false } };
const nowIso = "2026-12-07T10:00:00.000Z";
let serverMemoryPayload = {
  dir: "~/.calico",
  up_front: 1200,
  messages: 100,
  loaded: 1300,
  budget: 10240,
  done_count: 1,
  version: "v-1",
  summary_mode: true,
  dreams: [],
  files: [
    { name: "instructions.md", text: "# Rules\n- Keep clean.\n", size: 30, mod: nowIso },
    { name: "tasks/release.md", text: "# Release v2\n- Next: verify canary\n", size: 140, mod: nowIso },
    { name: "tasks/index.md", text: "# Open tasks index\n- release | Release v2 | - | verify canary\n", size: 80, mod: nowIso },
    { name: "notes/index.md", text: "# Notes\n- repo.md\n", size: 30, mod: nowIso },
    { name: "notes/repo.md", text: "# Repo\n- details\n", size: 40, mod: nowIso },
    { name: "okr.md", text: "# Q4\n- [ ] Ship\n", size: 30, mod: nowIso },
    { name: "messages.md", text: "# Recent\n- hi\n", size: 20, mod: nowIso },
  ],
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: () => 1, cancelAnimationFrame() {},
  document: {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    hasFocus: () => true,
    createElement: (t) => makeEl(t, t.toUpperCase()),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  },
  location: { hash: "#/auto", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/auto", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "Linux", language: "zh-CN", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1280, innerHeight: 800,
  visualViewport: { height: 800, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "mem-task-state-uuid" },
  performance: { now: () => 0 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: {
    getItem: (k) => (k === "calico.lang" ? activeLang : null),
    setItem(k, v) { if (k === "calico.lang") activeLang = String(v); },
    removeItem() {},
  },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "", lineHeight: "21px" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const u = String(url);
    const method = String(init.method || "GET").toUpperCase();
    const bodyObj = init.body ? JSON.parse(String(init.body)) : null;
    fetchCalls.push({ url: u, method, body: bodyObj });
    if (u === "/api/super/memory/task-state" && method === "POST") {
      return {
        ok: nextTaskStateResponse.status >= 200 && nextTaskStateResponse.status < 300,
        status: nextTaskStateResponse.status,
        headers: { get: () => "" },
        text: async () => JSON.stringify(nextTaskStateResponse.body),
      };
    }
    if (u.startsWith("/api/super/memory/file")) {
      return {
        ok: true,
        status: 200,
        headers: { get: () => "" },
        text: async () => JSON.stringify({ file: { name: "tasks/done/old-job.md", text: "# Old Job\n- Archived earlier.\n", size: 64, mod: nowIso } }),
      };
    }
    if (u.startsWith("/api/super/memory?summary=1")) {
      return {
        ok: true,
        status: 200,
        headers: { get: () => '"' + serverMemoryPayload.version + '"' },
        text: async () => JSON.stringify(serverMemoryPayload),
      };
    }
    if (u === "/api/super/notebook?artifacts=recent") {
      return {
        ok: true,
        status: 200,
        headers: { get: () => "" },
        text: async () => JSON.stringify({ date: "2026-12-07", tasks: [], plans: [], artifacts: [], timers: [] }),
      };
    }
    return { ok: true, status: 200, headers: { get: () => "" }, text: async () => JSON.stringify({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__T = { memDoneState, mountAppPanelsIfRegistered, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, setMemData: (d) => { memData = d; } };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const pMarker = "  return __panelsExport;\n};";
vm.runInNewContext(panelsSrc.replace(pMarker, "  Object.assign(globalThis.__T, { memoryTaskTargetState, renderMemoryCardHTML, renderMemoryHTML, hydrateMemoryFold });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__T.mountAppPanelsIfRegistered();
const T = ctx.__T;

// 3) Pure target-state classifier excludes index.md, notes, instructions, okr, and nested paths.
assert.equal(T.memoryTaskTargetState("tasks/release.md"), "done");
assert.equal(T.memoryTaskTargetState("tasks/done/old-job.md"), "active");
assert.equal(T.memoryTaskTargetState("tasks/index.md"), "");
assert.equal(T.memoryTaskTargetState("tasks/done/index.md"), "");
assert.equal(T.memoryTaskTargetState("notes/repo.md"), "");
assert.equal(T.memoryTaskTargetState("instructions.md"), "");
assert.equal(T.memoryTaskTargetState("okr.md"), "");
assert.equal(T.memoryTaskTargetState("messages.md"), "");

// 4) Rendering in zh: active task gets 「归档」, done task gets 「恢复到进行中」, never nested inside <summary>.
const activeFile = { name: "tasks/release.md", text: "# Release v2\n- Next: verify canary\n", size: 140, mod: nowIso };
const doneFile = { name: "tasks/done/old-job.md", text: "", title: "误归档任务", preview: "等待确认", summary_only: true, size: 120, mod: nowIso };
const activeHtml = T.renderMemoryCardHTML(activeFile, { label: "release.md", crew: true }, null, [], {});
const doneHtml = T.renderMemoryCardHTML(doneFile, { label: "old-job.md", crew: true }, null, [], {});
const openActiveHtml = T.renderMemoryCardHTML(activeFile, { label: "release.md", crew: true, open: true }, null, [], {});
const noteHtml = T.renderMemoryCardHTML({ name: "notes/repo.md", text: "# Repo\n- hi\n", size: 40, mod: nowIso }, { label: "repo.md" }, null, [], {});
const indexHtml = T.renderMemoryCardHTML({ name: "tasks/index.md", text: "# Index\n", size: 40, mod: nowIso }, { label: "index.md" }, null, [], {});

assert.ok(activeHtml.startsWith('<div class="mem-task-row"><details class="mem-fold"'), "active task card wraps details in .mem-task-row");
assert.ok(activeHtml.includes('data-act="mem-task-state"') && activeHtml.includes('data-path="tasks/release.md"') && activeHtml.includes('data-target-state="done"'), "active task exposes archive action button");
assert.ok(activeHtml.includes('>归档</button>'), "active task button text in zh must be 归档");
assert.ok(activeHtml.includes('aria-label="归档：Release v2"'), "active task button aria-label disambiguates with task title");
const activeSummary = (activeHtml.match(/<summary>[\s\S]*?<\/summary>/i) || [""])[0];
assert.equal(/<button\b/i.test(activeSummary), false, "action button must NOT be nested inside <summary>");

assert.ok(doneHtml.startsWith('<div class="mem-task-row"><details class="mem-fold"'), "done task card wraps details in .mem-task-row");
assert.ok(doneHtml.includes('data-act="mem-task-state"') && doneHtml.includes('data-path="tasks/done/old-job.md"') && doneHtml.includes('data-target-state="active"'), "done task exposes restore action button");
assert.ok(doneHtml.includes('>恢复到进行中</button>'), "done task button text in zh must be 恢复到进行中");
assert.ok(doneHtml.includes('aria-label="恢复到进行中：误归档任务"'), "done task button aria-label disambiguates with task title");
const doneSummary = (doneHtml.match(/<summary>[\s\S]*?<\/summary>/i) || [""])[0];
assert.equal(/<button\b/i.test(doneSummary), false, "restore button must NOT be nested inside <summary>");

const toolsSlice = openActiveHtml.slice(openActiveHtml.indexOf('class="mem-tools"'));
assert.ok(toolsSlice.includes('data-act="mem-task-state"') && toolsSlice.includes('data-act="mem-edit"'), "expanded task card includes task-state action in .mem-tools beside Edit");

assert.equal(noteHtml.includes("mem-task-state"), false, "note card must not render task-state button");
assert.equal(noteHtml.includes("mem-task-row"), false, "note card must not wrap in .mem-task-row");
assert.equal(indexHtml.includes("mem-task-state"), false, "tasks/index.md must not render archive button");

// 5) English i18n check.
ctx.CalicoI18n.setLang("en");
const activeEn = T.renderMemoryCardHTML(activeFile, { label: "release.md" }, null, [], {});
const doneEn = T.renderMemoryCardHTML(doneFile, { label: "old-job.md" }, null, [], {});
assert.ok(activeEn.includes(">Archive</button>") && activeEn.includes('aria-label="Archive: Release v2"'), "English active task button must render Archive with disambiguated aria-label");
assert.ok(doneEn.includes(">Restore to active</button>") && doneEn.includes('aria-label="Restore to active: 误归档任务"'), "English done task button must render Restore to active");
ctx.CalicoI18n.setLang("zh");

// 6) Async flows: lazy hydration, click restore/archive delegation, and error recovery.
(async () => {
  // 6a) Lazy hydration of collapsed done task injects restore button into .mem-tools.
  T.setMemData({ files: [doneFile], dreams: [] });
  const doneDetails = makeEl("done-fold", "DETAILS");
  doneDetails.open = true;
  doneDetails.dataset = { path: "tasks/done/old-job.md" };
  const doneView = makeEl("done-view");
  doneView.dataset = { memLazy: "1", memKind: "file", memEdit: "1", memCrew: "1", memStripH1: "1" };
  doneDetails._qs['[data-view][data-mem-lazy="1"]'] = doneView;
  doneDetails._qs[".mem-tools"] = null;
  doneDetails.querySelector = (sel) => doneDetails._qs[sel] ?? null;
  await T.hydrateMemoryFold(doneDetails);
  assert.ok((doneView._inserted || "").includes('data-act="mem-task-state"') && (doneView._inserted || "").includes('data-target-state="active"'), "lazy-hydrated done card must expose restore button in .mem-tools");

  // 6b) Clicking 「恢复到进行中」 invokes POST /api/super/memory/task-state, refreshes memory + notebook, and updates memDoneState.
  T.setView("auto");
  T.setAutoTab("memory");
  T.memDoneState.files = [{ name: "tasks/done/old-job.md", title: "误归档任务", size: 120, mod: nowIso }];
  T.memDoneState.total = 1;
  T.memDoneState.loaded = true;
  T.memDoneState.version = "v-1";
  fetchCalls.length = 0;

  serverMemoryPayload = { ...serverMemoryPayload, done_count: 0, version: "v-2" };
  const restoreBtn = makeEl("restore-btn", "BUTTON");
  restoreBtn.dataset = { act: "mem-task-state", path: "tasks/done/old-job.md", targetState: "active" };
  restoreBtn.closest = (sel) => (sel === "button" ? restoreBtn : null);
  getEl("#auto-body").dispatch("click", { target: restoreBtn });
  await new Promise((r) => setTimeout(r, 0));
  await new Promise((r) => setImmediate(r));

  const postRestore = fetchCalls.find((c) => c.url === "/api/super/memory/task-state" && c.method === "POST");
  assert.equal(Boolean(postRestore), true, "clicking restore must POST /api/super/memory/task-state");
  assert.equal(postRestore.body.path, "tasks/done/old-job.md");
  assert.equal(postRestore.body.state, "active");
  assert.equal(T.memDoneState.files.length, 0, "restoring last done item clears memDoneState.files");
  assert.equal(T.memDoneState.loaded, false, "restoring last done item resets memDoneState.loaded");
  assert.equal(fetchCalls.some((c) => c.url.startsWith("/api/super/memory?summary=1")), true, "restoring refreshes memory list via loadAuto");
  assert.equal(fetchCalls.some((c) => c.url === "/api/super/notebook?artifacts=recent"), true, "restoring refreshes floating notebook data");

  // 6c) Clicking 「归档」 with error re-enables button cleanly.
  nextTaskStateResponse = { status: 400, body: { error: "bad path" } };
  const archiveBtn = makeEl("archive-btn", "BUTTON");
  archiveBtn.dataset = { act: "mem-task-state", path: "tasks/release.md", targetState: "done" };
  archiveBtn.closest = (sel) => (sel === "button" ? archiveBtn : null);
  getEl("#auto-body").dispatch("click", { target: archiveBtn });
  await new Promise((r) => setImmediate(r));
  assert.equal(archiveBtn.disabled, false, "failed task-state request must re-enable button");

  console.log("MEMORY TASK STATE JS CONTRACT PASSED");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, root, script); err != nil {
		t.Fatalf("memory task state JS contract failed: %v\n%s", err, string(out))
	}
}
