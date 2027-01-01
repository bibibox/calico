package web

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSidebarRenderSessionsPerfAndRegression verifies the three sidebar
// renderSessions() performance optimizations and guards against behavioral
// regressions:
//  1. planAHerdSeen in-memory cache avoids repeated JSON.parse on 1s SSE ticks
//     and immediately honors direct localStorage writes/removals (including
//     unit tests mutating localStorage directly).
//  2. renderSessions() sorts lightweight recent records before slicing to
//     RECENT_PLAN_A_N (3) and only calls histRow/extRow on the displayed rows
//     (preserving active extCur pinning, extAll expand/collapse, and search).
//  3. renderSessions() compares each list row by row (stable key and signature,
//     never the joined HTML) before DOM writes, skips gmSnap when #live-list
//     (and recent group layout) did not change, and always performs layout
//     reads strictly before DOM writes when #live-list changes.
func TestSidebarRenderSessionsPerfAndRegression(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appJSPath := filepath.Join(tmpDir, "app.js")
	if err := os.WriteFile(appJSPath, AppJS(), 0o600); err != nil {
		t.Fatalf("write app.js: %v", err)
	}

	script := projMiniDOM + `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const appSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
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

// tree: #proj-side-tree and templates on projMiniDOM, so the project tree patches its keyed rows as a browser does.
function buildEnv(tree = false) {
  const storage = new Map();
  const bySel = new Map();
  const ops = [];
  const stats = {
    herdGetItem: 0,
    herdSetItem: 0,
    jsonParseTotal: 0,
    jsonParseHerd: 0,
    rectReads: [],
  };

  function makeEl(id) {
    const listeners = new Map();
    const attrs = new Map();
    let textContentVal = "";
    let innerHTMLVal = "";
    let hiddenVal = false;
    const el = {
      id, tagName: "DIV", value: "",
      disabled: false, checked: false, open: true, className: "", title: "",
      style: { setProperty() {}, removeProperty() {} },
      dataset: {}, classList: makeClassList(), children: [],
      scrollTop: 0, scrollHeight: 200, clientHeight: 200, clientWidth: 400,
      offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {},
      get textContent() { return textContentVal; },
      set textContent(v) {
        const s = String(v ?? "");
        textContentVal = s;
        ops.push("write:text:" + id);
      },
      get innerHTML() { return innerHTMLVal; },
      set innerHTML(v) {
        innerHTMLVal = String(v ?? "");
        ops.push("write:html:" + id);
      },
      get hidden() { return hiddenVal; },
      set hidden(v) {
        hiddenVal = !!v;
        ops.push("write:hidden:" + id);
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      dispatch(type, ev) {
        ev = ev || {};
        const e = {
          type, target: el, currentTarget: el, defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {}, composedPath() { return [el]; },
        };
        for (const k of Object.keys(ev)) e[k] = ev[k];
        for (const fn of (listeners.get(type) || []).slice()) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        ops.push("write:attr:" + id + ":" + k);
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : ""; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; },
      contains() { return false; },
      append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
      getBoundingClientRect() {
        stats.rectReads.push(id);
        ops.push("read:rect:" + id);
        return { top: 40, bottom: 80, left: 0, right: 300, width: 300, height: 40 };
      },
    };
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    return el;
  }

  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = tree && (sel === "#proj-side-tree" || sel === "#proj-side-head") ? Object.assign(dom.root(), { hidden: false }) : makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }

  const seenCalls = [];
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    title: "Calico",
    hasFocus() { return true; },
    createElement(tag) { return tree && tag === "template" ? dom.document.createElement(tag) : makeEl(tag); },
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) { return sel === "dialog[open]" ? null : getEl(sel); },
    querySelectorAll() { return []; },
    addEventListener() {},
    removeEventListener() {},
  };

  const nativeJSON = JSON;
  const trackedJSON = {
    stringify: (...args) => nativeJSON.stringify(...args),
    parse(text, reviver) {
      stats.jsonParseTotal++;
      if (typeof text === "string" && text.includes("done@")) {
        stats.jsonParseHerd++;
      }
      return nativeJSON.parse(text, reviver);
    },
  };

  const localStorageObj = {
    getItem(k) {
      if (k === "calico.planAHerdSeen") stats.herdGetItem++;
      return storage.has(k) ? storage.get(k) : null;
    },
    setItem(k, v) {
      if (k === "calico.planAHerdSeen") stats.herdSetItem++;
      storage.set(k, String(v));
    },
    removeItem(k) {
      storage.delete(k);
    },
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error(...a) { console.error(...a); } },
    JSON: trackedJSON,
    document: doc, window: null, globalThis: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "Linux", language: "zh-CN", languages: ["zh-CN", "zh"] },
    localStorage: localStorageObj,
    matchMedia() { return { matches: false, addEventListener() {}, addListener() {}, removeEventListener() {} }; },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    CSS: { escape(s) { return String(s); }, supports() { return true; } },
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, atob, AbortController,
    crypto: { randomUUID() { return "perf-uuid-" + storage.size; } },
    performance: { now() { return 1000; } },
    requestAnimationFrame(fn) { try { fn(1000); } catch {} return 0; },
    cancelAnimationFrame() {},
    setTimeout() { return 0; }, clearTimeout() {},
    setInterval() { return 0; }, clearInterval() {},
    queueMicrotask,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event, CustomEvent,
    HTMLDialogElement: { prototype: {} },
    getComputedStyle() { return { getPropertyValue() { return ""; } }; },
    getSelection() { return { isCollapsed: true, toString() { return ""; } }; },
    fetch: async (url, init) => {
      seenCalls.push({ url: String(url || ""), body: init?.body ? JSON.parse(init.body) : null });
      return { ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const expose =
    "  booted = true; cachePreAuth = false;\n" +
    "  globalThis.__S = {\n" +
    "    setState: (s) => { state = s; },\n" +
    "    setSup: (s) => { sup = normSup(s); },\n" +
    "    setExt: (e) => { ext = e || []; },\n" +
    "    setHist: (h) => { hist = h || []; },\n" +
    "    setView: (v, cur, ec) => { view = v; if (cur !== undefined) current = cur; if (ec !== undefined) extCur = ec; },\n" +
    "    setExtAll: (v) => { extAll = !!v; },\n" +
    "    setRecentFind: (open, q) => { recentFindOpen = !!open; recentFindQuery = String(q || ''); },\n" +
    "    renderSessions, renderSide, herdStateOf, markPaneSeen, gmLive, patchKeyedList,\n" +
    "    tagState, peerActions, searchTasksLocal, resolveSuperBusy, blockedAskPendingItems, buildSuperEventItem,\n" +
    "    findWorkerForAgent, findWorkerForPane, title, extSendHint, renderExtHead, archiveForWorker, workerHist, sessionCiteRoute,\n" +
    "    makeMap: (entries) => new Map(entries),\n" +
    "    projUI, setExtLanded: () => { _lastExtSig = 'landed'; },\n" +
    "    setHubs: (h) => { hubs = h; }, remote, staleHubRows, getExt: () => ext, getHist: () => hist,\n" +
    "    connectHub, loadHubs, loadHubList, noteSidAliases, sidAliases,\n" +
    "  };\n})();";
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  function resetTrackers() {
    ops.length = 0;
    seenCalls.length = 0;
    stats.herdGetItem = 0;
    stats.herdSetItem = 0;
    stats.jsonParseTotal = 0;
    stats.jsonParseHerd = 0;
    stats.rectReads.length = 0;
  }

  return { ctx, getEl, storage, ops, stats, seenCalls, resetTrackers, T: ctx.__S };
}

const base = Date.parse("2026-12-06T09:00:00Z");
const ts = (min) => new Date(base - min * 60000).toISOString();
const oneMachine = [{ id: "", name: "devbox", local: true, online: true }];
const hrefIds = (html) => Array.from(String(html || "").matchAll(/href="#\/[pxh]\/([^"]+)"/g)).map((m) => decodeURIComponent(m[1]));

// ── 1. Server-backed herd state: 0 localStorage reads/JSON.parse, markPaneSeen posts /api/seen ──
{
  const E = buildEnv();
  const { T, stats, seenCalls } = E;
  assert.equal(T.gmLive(), true, "gmLive must be active in test VM");

  const doneAgents = Array.from({ length: 12 }, (_, i) => ({
    pane_id: "w" + (i + 1) + ":p1",
    name: "worker-" + (i + 1),
    kind: "claude",
    status: i < 6 ? "idle" : "done",
    display_status: i < 6 ? "idle" : "done",
    is_agent: true,
    cwd: "/tmp/w" + i,
    created_at: ts(i + 1),
  }));
  const workers = doneAgents.map((a) => ({
    name: a.name, kind: a.kind, pane_id: a.pane_id, status: a.status, created_at: a.created_at, ended: true,
  }));

  T.setState({ ok: true, agents: doneAgents, shells: [], machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers });
  T.setExt([]);
  T.setHist([]);

  E.resetTrackers();
  T.renderSessions();
  assert.equal(stats.jsonParseHerd, 0, "initial renderSessions performs 0 JSON.parse on removed planAHerdSeen");
  assert.equal(stats.herdGetItem, 0, "initial renderSessions performs 0 localStorage.getItem for planAHerdSeen");

  // 10 consecutive unchanged 1s SSE ticks: zero localStorage/JSON.parse calls.
  E.resetTrackers();
  for (let i = 0; i < 10; i++) T.renderSessions();
  assert.equal(stats.jsonParseHerd, 0, "10 steady-state SSE ticks perform 0 JSON.parse");
  assert.equal(stats.herdGetItem, 0, "10 steady-state SSE ticks perform 0 localStorage reads");

  // Direct herdStateOf reads classify server status purely in O(1).
  E.resetTrackers();
  for (let i = 0; i < 12; i++) {
    assert.equal(T.herdStateOf(doneAgents[i]), i < 6 ? "read-done" : "unread");
  }
  assert.equal(stats.jsonParseHerd, 0, "12 direct herdStateOf calls perform 0 JSON.parse");

  // markPaneSeen optimistically settles done -> read-done and posts /api/seen without touching localStorage.
  E.resetTrackers();
  T.markPaneSeen(doneAgents[6].pane_id);
  assert.equal(stats.herdSetItem, 0, "markPaneSeen writes 0 legacy localStorage keys");
  assert.equal(T.herdStateOf(doneAgents[6]), "read-done", "markPaneSeen settles done row immediately");
  assert.ok(seenCalls.some((c) => c.url === "/api/seen" && c.body?.pane === doneAgents[6].pane_id), "markPaneSeen posts /api/seen");

  // One read per news: its repeat, its frame still on the way, waits out the 3s hold; a short second round (the Hub's
  // next episode) or another conversation bound to the pane (sid) is read at once.
  const reads = () => seenCalls.filter((c) => c.url === "/api/seen").map((c) => c.body.pane);
  const unread = (a, more) => Object.assign(a, { status: "done", display_status: "done" }, more);
  const p = unread(doneAgents[7], { sid: "s1", transition: "done", transition_id: "t1" });
  E.resetTrackers();
  T.markPaneSeen(p.pane_id);
  T.markPaneSeen(unread(p).pane_id);
  assert.equal(reads().length, 1, "a repeat of one read waits");
  T.markPaneSeen(unread(p, { transition_id: "t2" }).pane_id);
  T.markPaneSeen(unread(p, { sid: "s2" }).pane_id);
  assert.equal(reads().length, 3, "a second round or a new binding is read at once");
  // A stale sample, or a window you are not in, reads nothing; back in front, it does.
  const q = unread(doneAgents[8], { stale: true }), r = doneAgents[9];
  E.resetTrackers();
  T.markPaneSeen(q.pane_id);
  E.ctx.document.hasFocus = () => false;
  T.markPaneSeen(r.pane_id);
  assert.deepEqual([reads(), T.herdStateOf(q), T.herdStateOf(r)], [[], "unread", "unread"], "no read off a stale sample or behind another window");
  E.ctx.document.hasFocus = () => true;
  T.markPaneSeen(r.pane_id);
  assert.deepEqual([reads(), T.herdStateOf(r)], [[r.pane_id], "read-done"], "in front again, it is read");
}

// ── 2. Lazy recent HTML materialization (sort lightweight -> slice -> render) ──
{
  const E = buildEnv();
  const { T, getEl } = E;
  const histRendered = new Set();
  const extRendered = new Set();

  // Build 200 unsorted history entries + 50 unsorted idle external sessions.
  const histList = Array.from({ length: 200 }, (_, i) => {
    // Interleave timestamps so the 3 newest are scattered across the array.
    const ageMin = (i === 137) ? 1 : (i === 42) ? 3 : (i === 188) ? 5 : (10 + ((i * 37) % 200));
    const item = {
      id: "h" + i,
      name: "History " + i,
      kind: "claude",
      cwd: "/tmp/h" + i,
      ended: ts(ageMin),
    };
    Object.defineProperty(item, "model", {
      enumerable: true,
      get() {
        histRendered.add(item.id);
        return "claude-sonnet";
      },
    });
    return item;
  });

  const extList = Array.from({ length: 50 }, (_, i) => {
    const ageMin = (i === 23) ? 2 : (20 + ((i * 19) % 150));
    const item = {
      id: "x" + i,
      title: "External " + i,
      app: "Cursor",
      live: false,
      status: "idle",
      cwd: "/tmp/x" + i,
      updated: ts(ageMin),
    };
    Object.defineProperty(item, "kind", {
      enumerable: true,
      get() {
        extRendered.add(item.id);
        return "cursor";
      },
    });
    return item;
  });

  T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
  T.setHist(histList);
  T.setExt(extList);
  T.setExtAll(false);

  // Default collapsed Recent: only top 3 newest items (h137 @1m, x23 @2m, h42 @3m) are rendered.
  T.renderSessions();
  const collapsedHtml = getEl("#recent-list").innerHTML;
  assert.deepEqual(hrefIds(collapsedHtml), ["h137", "x23", "h42"],
    "collapsed Recent renders exact 3 newest items across hist+ext in DESC order");
  assert.equal(histRendered.size, 2, "histRow only invoked for the 2 displayed hist rows (not 200)");
  assert.equal(extRendered.size, 1, "extRow only invoked for the 1 displayed ext row (not 50)");
  assert.ok(collapsedHtml.includes("展开更多（247）"), "remaining count reflects full 250 - 3 = 247");

  // Active extCur outside top 3 is pinned as 4th row; still only 4 rows rendered.
  histRendered.clear();
  extRendered.clear();
  T.setView("ext", "", "h:h99");
  T.renderSessions();
  const pinnedHtml = getEl("#recent-list").innerHTML;
  assert.deepEqual(hrefIds(pinnedHtml), ["h137", "x23", "h42", "h99"],
    "active history outside top 3 is appended while collapsed");
  assert.equal(histRendered.size, 3, "histRow invoked for 3 rows (2 top + 1 pinned extCur)");
  assert.equal(extRendered.size, 1, "extRow invoked for 1 row");

  // Active recent search skips unused non-search recent row HTML generation.
  histRendered.clear();
  extRendered.clear();
  T.setView("calico", "", "");
  T.setRecentFind(true, "History 137");
  T.renderSessions();
  const searchHtml = getEl("#recent-list").innerHTML;
  assert.ok(searchHtml.includes("h137"), "recent search still finds matching history row");
  assert.equal(getEl("#recent-inline-cnt").textContent, "1", "recent search count badge updated");

  // Expanded extAll=true renders all 250 rows in newest-first order.
  T.setRecentFind(false, "");
  T.setExtAll(true);
  histRendered.clear();
  extRendered.clear();
  T.renderSessions();
  const expandedHtml = getEl("#recent-list").innerHTML;
  assert.equal(hrefIds(expandedHtml).length, 250, "expanded Recent renders all 250 rows");
  assert.deepEqual(hrefIds(expandedHtml).slice(0, 4), ["h137", "x23", "h42", "h188"],
    "expanded order stays strictly newest-first");
  assert.equal(histRendered.size, 200, "expanded mode builds all 200 hist rows");
  assert.equal(extRendered.size, 50, "expanded mode builds all 50 ext rows");
}

// ── 3. Zero forced synchronous reflow & conditional gmSnap ──
{
  const E = buildEnv();
  const { T, getEl, ops, stats } = E;

  const makeWorkingAgents = (n) => Array.from({ length: n }, (_, i) => ({
    pane_id: "live" + (i + 1) + ":p1",
    name: "agent-" + (i + 1),
    kind: "codex",
    status: "working",
    is_agent: true,
    cwd: "/tmp/live" + i,
    created_at: ts(i + 1),
  }));

  const agents10 = makeWorkingAgents(10);
  const shells = [{ pane_id: "sh:p1", status: "shell", cwd: "/tmp/sh" }]; // the Terminals group is there
  T.setState({ ok: true, agents: agents10, shells, machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [] });
  T.setExt([]);
  T.setHist([{ id: "h1", name: "Older", kind: "claude", cwd: "/tmp/o", ended: ts(30) }]);

  // Render 1 (cold initial render): hydrates lists and sets _kR=1 without wasted gmSnap.
  E.resetTrackers();
  T.renderSessions();
  assert.equal(stats.rectReads.length, 0, "cold initial render skips unneeded gmSnap");
  assert.equal(getEl("#live-count").textContent, "10 个在跑", "initial live-count set");

  // Renders 2..11 (10 identical 1s SSE ticks): ZERO layout reads and ZERO DOM writes.
  E.resetTrackers();
  for (let i = 0; i < 10; i++) T.renderSessions();
  assert.equal(stats.rectReads.length, 0, "steady-state SSE ticks perform 0 getBoundingClientRect calls");
  const domWritesOnSteady = ops.filter((o) => o.startsWith("write:"));
  assert.deepEqual(domWritesOnSteady, [], "steady-state SSE ticks perform 0 redundant DOM writes: " + JSON.stringify(domWritesOnSteady));

  // Render 12: off-screen agent #10 (beyond LIVE_N=8 cap) flips working -> done.
  // #live-count changes (10 个在跑 -> 9/10 在跑), #live-list HTML does NOT change -> ZERO gmSnap.
  const agents10OneDone = agents10.map((a, idx) => (idx === 9 ? { ...a, status: "done" } : a));
  T.setState({ ok: true, agents: agents10OneDone, shells, machines: oneMachine });
  E.resetTrackers();
  T.renderSessions();
  assert.equal(getEl("#live-count").textContent, "9/10 在跑", "off-screen status updates #live-count");
  assert.equal(stats.rectReads.length, 0, "live-count-only change with unchanged #live-list triggers 0 gmSnap calls");

  // Render 13: actual #live-list change (new top agent arrives, changing BOTH #live-list and #live-count).
  // gmSnap MUST run for [#recent-group, #shell-group], and STRICTLY BEFORE any DOM write!
  const agents11 = [
    { pane_id: "live0:p1", name: "agent-0", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/live0", created_at: ts(0) },
    ...agents10OneDone,
  ];
  T.setState({ ok: true, agents: agents11, shells, machines: oneMachine });
  E.resetTrackers();
  T.renderSessions();
  assert.equal(getEl("#live-count").textContent, "10/11 在跑", "#live-count updated on live-list change");
  assert.deepEqual(stats.rectReads, ["#recent-group", "#shell-group"],
    "actual #live-list change snaps [#recent-group, #shell-group] for FLIP");
  const lastReadIdx = Math.max(...ops.map((o, idx) => (o.startsWith("read:rect:") ? idx : -1)));
  const firstWriteIdx = ops.findIndex((o) => o.startsWith("write:"));
  assert.ok(lastReadIdx >= 0 && firstWriteIdx > lastReadIdx,
    "all gmSnap layout reads occur strictly before first DOM write (zero forced synchronous reflow): " + JSON.stringify(ops));

  // Render 14: #recent-group hidden -> visible transition still snaps #shell-group before unhiding.
  getEl("#recent-group").hidden = true;
  E.resetTrackers();
  T.renderSessions();
  assert.equal(getEl("#recent-group").hidden, false, "#recent-group unhidden cleanly");
  assert.ok(stats.rectReads.includes("#shell-group"), "unhiding #recent-group snaps #shell-group before write");
  const unhideReadIdx = ops.indexOf("read:rect:#shell-group");
  const unhideWriteIdx = ops.indexOf("write:hidden:#recent-group");
  assert.ok(unhideReadIdx >= 0 && unhideWriteIdx > unhideReadIdx,
    "#shell-group snapped before #recent-group.hidden write: " + JSON.stringify(ops));

  // Render 15: Recent expand (extAll=false -> true): rows come (their keys) and only #shell-group snaps before writes.
  T.setHist(Array.from({ length: 6 }, (_, i) => ({ id: "rh" + i, name: "R" + i, kind: "claude", cwd: "/tmp/r" + i, ended: ts(i + 1) })));
  T.setExtAll(false);
  T.renderSessions();
  T.setExtAll(true);
  E.resetTrackers();
  T.renderSessions();
  assert.deepEqual(stats.rectReads, ["#shell-group"],
    "recent structural expand snaps #shell-group for FLIP without snapping #recent-group");
  const expReadIdx = ops.indexOf("read:rect:#shell-group");
  const expWriteIdx = ops.findIndex((o) => o.startsWith("write:"));
  assert.ok(expReadIdx >= 0 && expWriteIdx > expReadIdx,
    "recent expand snaps #shell-group strictly before DOM writes: " + JSON.stringify(ops));

  // Render 16: text-only update inside Recent (same keys) skips group gmSnap.
  T.setHist(Array.from({ length: 6 }, (_, i) => ({ id: "rh" + i, name: "R-updated-" + i, kind: "claude", cwd: "/tmp/r" + i, ended: ts(i + 1) })));
  E.resetTrackers();
  T.renderSessions();
  assert.equal(stats.rectReads.length, 0, "same-key recent text update skips group gmSnap");
}

// ── 4. Large list: the Hub's worker_group alone decides 喵小弟 vs 下班喵 ──
{
  const E = buildEnv();
  const { T, getEl } = E;

  // 120 same-topic workers, m119 the newest relay. The Hub superseded m0..m117 into "recent"
  // but kept m118's error "active" despite the newer relay; wk-solo has no topic and no relay
  // in sup at all, yet the Hub put its error in "recent". The browser follows the Hub both ways.
  const manyAgents = [];
  const manyWorkers = [];
  for (let i = 0; i < 120; i++) {
    const t = new Date(base + i * 1000).toISOString();
    const isNewest = i === 119;
    manyAgents.push({ pane_id: "m" + i + ":p1", name: "wk-m-" + i, kind: "codex", status: isNewest ? "working" : "error", is_agent: true, cwd: "/tmp/m", created_at: t, topic: "hot topic", worker_group: i >= 118 ? "active" : "recent" });
    manyWorkers.push({ name: "wk-m-" + i, kind: "codex", pane_id: "m" + i + ":p1", status: isNewest ? "working" : "error", ended: false, created_at: t, topic: "hot topic" });
  }
  manyAgents.push({ pane_id: "solo:p1", name: "wk-solo", kind: "codex", status: "error", is_agent: true, cwd: "/tmp/solo", created_at: ts(30), worker_group: "recent" });
  manyWorkers.push({ name: "wk-solo", kind: "codex", pane_id: "solo:p1", status: "error", ended: false, created_at: ts(30) });
  T.setState({ ok: true, agents: manyAgents, shells: [], machines: oneMachine });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: manyWorkers });
  T.setExt([]);
  T.setHist([]);
  T.setExtAll(true);
  const t0 = Date.now();
  T.renderSessions();
  const elapsedMs = Date.now() - t0;
  assert.deepEqual(hrefIds(getEl("#worker-list").innerHTML), ["m118:p1", "m119:p1"],
    "Hub-active error stays pinned in 喵小弟 despite a newer same-topic relay; Hub-recent errors leave");
  assert.deepEqual(hrefIds(getEl("#live-list").innerHTML), [], "Hub workers stay out of 上班喵");
  assert.equal(getEl("#worker-count").textContent, "2", "喵小弟 counts only its visible workers");
  assert.deepEqual([getEl("#worker-need").hidden, getEl("#worker-need").textContent], [false, "1 待查看"], "its unread error waits on you");
  const wantRecent = ["solo:p1", ...Array.from({ length: 118 }, (_, i) => "m" + i + ":p1")];
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML).sort(), wantRecent.sort(),
    "Hub-recent errors land in 下班喵, including one with no replacement worker in sup");
  assert.ok(elapsedMs < 2000, "121-worker renderSessions should finish well under 2s, took " + elapsedMs + "ms");
}

// Recent and search prefer the external session even when its archive is newer.
{
  const { T, getEl } = buildEnv();
  T.setState({ agents: [], shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  T.setExtAll(true);
  const session = { kind: "codex", session: "same", sid: "sid-same", title: "Sync icon" };
  const archive = { ...session, id: "archive", ended: ts(1) };
  T.setHist([archive, { ...archive, id: "other-hub", hub: "b" },
    { ...archive, id: "other-machine", machine: "remote", sid: "sid-remote" },
    { ...archive, id: "other-engine", kind: "claude", sid: "sid-claude" }]);
  T.setExt([{ ...session, id: "desktop", app: "Codex 桌面版", updated: ts(8) }]);
  for (const query of ["", "Sync icon"]) {
    T.setRecentFind(!!query, query);
    T.renderSessions();
    assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML).sort(),
      ["desktop", "other-engine", "other-hub", "other-machine"], "dedup by scoped session for " + query);
  }
  T.setExt([]);
  T.renderSessions();
  assert.ok(hrefIds(getEl("#recent-list").innerHTML).includes("archive"), "history returns when external session disappears");
}

// System panes stay reachable for confirmations without becoming user tasks.
{
  const { T, getEl } = buildEnv();
  const router = { name: "calico", kind: "agy", is_agent: true, pane_id: "r", status: "working" };
  const dream = { ...router, name: "calico-dream", pane_id: "d", session: "dream", status: "blocked", asking: true };
  const linked = T.tagState({ agents: [router] }, { key: "remote", name: "Remote" }, true);
  const normal = { ...router, name: "calico-notes", pane_id: "user" };
  const starting = { ...router, name: "calico · dream", workspace_label: "calico · dream", pane_id: "starting" };
  const project = { ...router, name: "calico-project-dream", pane_id: "pd", session: "project-dream", status: "working" };
  const projectStarting = { ...router, name: "calico · project dream", workspace_label: "calico · project dream", pane_id: "pd-starting" };
  // The removed project Dream's slots stay Calico's by their exact names; a user's session named alike is the user's.
  const slot = { ...router, name: "calico-project-dream-2", pane_id: "pd2" };
  const slotStarting = { ...router, name: "calico · project dream 3", workspace_label: "calico · project dream 3", pane_id: "pd3-starting" };
  const mine = { ...router, name: "calico-project-dream-demo", workspace_label: "calico · project dream notes", pane_id: "mine" };
  T.setState({ agents: [router, dream, ...linked.agents, starting, project, projectStarting, slot, slotStarting, mine, normal], machines: oneMachine,
    todo: [{ id: "approval", kind: "ask", pane_id: "d", ask: { id: "q", question: "Continue?" } }] });
  T.setSup({ router: { status: "dreaming" }, entries: [], workers: [] });
  T.setHist([{ id: "past", name: dream.name, ended: ts(60) }, { id: "project-past", name: project.name, ended: ts(50) }]);
  T.setExt([{ id: "copy", kind: dream.kind, session: dream.session, title: "Offline memory", updated: ts(1) },
    { id: "project-copy", kind: project.kind, session: project.session, title: "Project memory", updated: ts(1) }]);
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#live-list").innerHTML).sort(), ["mine", "user"]);
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML), []);
  const hits = [{ kind: "worker", id: dream.name }, { kind: "worker", id: project.name }, { kind: "worker", id: slot.name }];
  assert.deepEqual(Array.from(T.searchTasksLocal("calico", hits), t => t.key).sort(), ["p:mine", "p:user"]);
  assert.equal(T.resolveSuperBusy({ status: "dreaming" }, []).phase, "dreaming");
  assert.equal(T.blockedAskPendingItems()[0].paneId, "d");
  const notice = { ref: dream.name, tone: "blocked", text: "Confirm", at: ts(1) };
  assert.equal(T.buildSuperEventItem(notice, "event", notice.at, T.makeMap([])).href, "#/p/d");
}

// A linked Hub's rows get their actions where they come in (tagState, fromHubs), from what they declare and only
// what the page does through that Hub; one that judges only narrows them, and nothing only this Hub does.
{
  const { T } = buildEnv();
  const h = { key: "remote", name: "Remote" }, plain = (v) => JSON.parse(JSON.stringify(v));
  const panes = (agents, shells = []) => T.tagState({ agents, shells }, h, true);
  const [codex, stale, router] = panes([
    { pane_id: "p1", kind: "codex", is_agent: true, session: "s1", duty: "on", questions: [{ call: "c", index: 0, title: "q" }] },
    { pane_id: "p2", kind: "claude", is_agent: true, stale: true },
    { pane_id: "p3", kind: "codex", is_agent: true, name: "calico" }]).agents;
  assert.deepEqual(plain(codex.actions), { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", answer: true, echo: true }, "no fork, suggestion or reminder through another Hub");
  assert.deepEqual(plain([stale.actions, !!router.actions.echo, panes([], [{ pane_id: "s" }]).shells[0].actions]), [{ read: true }, false, { terminal: true, interrupt: true }]);
  const judged = panes([{ pane_id: "p4", kind: "codex", is_agent: true, actions: { read: true, terminal: true, send: "prompt", fork: true, suggest: true } }]).agents[0];
  assert.deepEqual(plain(judged.actions), { read: true, terminal: true, send: "prompt" }, "its own judgment narrows, never adds");
  const ext = (e) => plain(T.peerActions("ext", { id: "x", session: "s", ...e }));
  assert.deepEqual([ext({ kind: "claude", can_send: true, via: "inbox" }), ext({ kind: "agy", can_send: true, via: "app" }), ext({ kind: "codex", can_send: true }),
    ext({ kind: "codex", can_take_over: true, live: true }), ext({ kind: "codex", can_take_over: true }), ext({ kind: "codex", can_send: true, can_take_over: true, stale: true }),
    ext({ kind: "claude", can_send: true, actions: { read: true, send: "external", via: "inbox", reveal: true, remind: true } })],
  [{ read: true, send: "external", via: "inbox" }, { read: true, send: "external", via: "agy" }, { read: true, send: "external" },
    { read: true, takeover: "stop" }, { read: true, takeover: "resume" }, { read: true }, { read: true, send: "external", via: "inbox", reveal: true }]);
  const hist = (e) => plain(T.peerActions("hist", { id: "h", kind: "codex", session: "s", reason: "off_duty", ...e }));
  assert.deepEqual([hist({}), hist({ actions: { read: true, send: "resume", early: true, remind: true, resume: ["resume", "s"] } })],
    [{ read: true }, { read: true, resume: ["resume", "s"] }], "resume args only as it says; never reopened on a message or early from here");
  // Offline, nothing typed or sent; a terminal only from its shells or one it says is no agent, never one it says nothing of.
  const away = T.tagState({ agents: [{ pane_id: "p1", kind: "codex", is_agent: true }, { pane_id: "p5", is_agent: false }], shells: [{ pane_id: "s" }] }, h, false);
  assert.deepEqual(plain([...away.agents, ...away.shells].map((a) => a.actions)), [{ read: true }, null, null], "offline: reading only");
  assert.deepEqual(plain(panes([{ pane_id: "p6" }, { pane_id: "p7", is_agent: false }]).agents.map((a) => a.actions)), [null, { terminal: true, interrupt: true }]);
  // A Hub that judges nothing: an ended one reopens by hand with this Hub's args for its built-in kind (peer_resume), only that.
  const table = { codex: ["resume", "{session}"] };
  const old = (e) => plain(T.peerActions("hist", { id: "h", kind: "codex", session: "s", ...e }, table));
  assert.deepEqual([old({}), old({ kind: "demo" }), old({ kind: "constructor" }), old({ stale: true }), old({ actions: { read: true } }), old({ session: "" })],
    [{ read: true, resume: ["resume", "s"] }, { read: true }, { read: true }, { read: true }, { read: true }, null], "its own judgment, when it has one, still decides");
}

// A linked Hub's own computer (fromHubs' "!" + key) shows as before: no machine on its page, its fork note or its
// row, while another of its machines still names itself. Gone away (connectHub), its rows read only at once, with
// no list read; a row whose Hub is no longer linked takes over nowhere, never on this Hub.
{
  const { T, getEl, seenCalls, resetTrackers } = buildEnv();
  const plain = (v) => JSON.parse(JSON.stringify(v));
  T.setState({ ok: true, agents: [], shells: [], machines: [...oneMachine, { id: "!b", name: "Remote", hub: "b", online: true },
    { id: "mbp!b", name: "Remote · mbp", hub: "b", online: true }] });
  T.setSup({ entries: [], workers: [] });
  const fork = { id: "f!b", hub: "b", machine: "!b", kind: "codex", session: "s-f", cwd: "/r", reason: "fork", ended: ts(2), actions: { read: true, resume: ["resume", "s-f"] } };
  const far = { ...fork, id: "m!b", machine: "mbp!b", reason: "", session: "s-m", ended: ts(3) };
  T.setExt([]);
  T.setHist([fork, far]);
  T.setView("ext", null, "h:f!b");
  T.renderExtHead(false);
  assert.deepEqual([getEl("#x-tag").textContent, getEl("#x-cwd").textContent], ["未打开的分支", "/r"]);
  assert.match(getEl("#x-note").textContent, /分叉出的分支/);
  T.setView("ext", null, "h:m!b");
  T.renderExtHead(false);
  assert.equal(getEl("#x-cwd").textContent, "Remote · mbp · /r");
  T.renderSessions();
  const html = getEl("#recent-list").innerHTML;
  assert.ok(html.includes("Remote · mbp") && (html.match(/Remote/g) || []).length === (html.match(/Remote · mbp/g) || []).length, "its own computer's row names no machine: " + html);

  const live = { id: "x!b", hub: "b", machine: "!b", kind: "claude", session: "s-x", app: "Claude Code", live: true, status: "idle", cwd: "/r", started: ts(1),
    actions: { read: true, send: "external", via: "inbox", takeover: "resume" } };
  T.setHubs([{ key: "b", name: "Remote", url: "http://b", token: "t" }]);
  T.remote.set("b", { online: true, ext: [live], hist: [fork] });
  T.setExt([live]);
  T.setHist([fork]);
  T.setView("ext", null, "x!b");
  T.renderExtHead(false);
  assert.deepEqual([getEl("#x-composer").hidden, getEl("#x-takeover").hidden], [false, false]);
  resetTrackers();
  getEl("#x-takeover").dispatch("click");
  assert.equal(seenCalls[0]?.url, "http://b/api/external/x/takeover", "a takeover goes to its Hub");
  T.setHubs([]);
  resetTrackers();
  getEl("#x-takeover").dispatch("click");
  assert.deepEqual(seenCalls, [], "its Hub unlinked: nowhere, never this Hub");
  T.setHubs([{ key: "b", name: "Remote", url: "http://b", token: "t" }]);
  T.setExt([live]);
  T.setView("ext", null, "x!b");
  resetTrackers();
  T.staleHubRows("b");
  assert.deepEqual(plain([T.getExt()[0].actions, T.getHist()[0].actions, T.remote.get("b").ext[0].actions, T.remote.get("b").hist[0].actions]),
    [{ read: true }, { read: true }, { read: true }, { read: true }], "reading only at once");
  assert.deepEqual([getEl("#x-composer").hidden, getEl("#x-takeover").hidden, getEl("#x-tag").textContent], [true, true, "只读"]);
  assert.ok(!seenCalls.some((c) => /\/api\/(history|external)(\?|$)/.test(c.url)), "no list read started");
}

// A linked Hub's link: only its word moves its rows (a list without its agents, or no JSON, keeps them reading only; an
// empty one says they are gone). Away 8s from its first error, however its stream reopens at 5s; a list asked before
// lands nowhere, even once it is back, nor undoes a failure after it. Linked again under its key: nothing of the old
// link (stream, request, sid aliases) lands; another Hub's aliases stay.
(async () => {
  const { T, ctx } = buildEnv();
  let clock = 0, tid = 0;
  const timers = new Map(), streams = [], calls = [];
  ctx.setTimeout = (fn, ms) => { timers.set(++tid, { fn, ms, at: clock + ms }); return tid; };
  ctx.clearTimeout = (id) => { timers.delete(id); };
  const wait = (ms) => {
    clock += ms;
    for (const [id, t] of [...timers].sort((a, b) => a[1].at - b[1].at)) if ((t.ms === 5000 || t.ms === 8000) && t.at <= clock && timers.delete(id)) t.fn();
  };
  ctx.EventSource = class { constructor(url) { this.url = url; this.readyState = 1; this.on = {}; streams.push(this); } addEventListener(k, f) { this.on[k] = f; } close() { this.readyState = 2; } };
  ctx.EventSource.CLOSED = 2;
  ctx.fetch = (url, init = {}) => new Promise((resolve, reject) => calls.push({ url: String(url), signal: init.signal, fail: () => reject(new Error("down")),
    ok: (body) => resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => body }) }));
  const settle = async () => { for (let i = 0; i < 10; i++) await new Promise(setImmediate); };
  const asked = (path) => calls.filter((c) => c.url === "http://b" + path);
  const frame = (es, d) => es.on.state({ data: typeof d === "string" ? d : JSON.stringify(d) });
  const drop = (es) => { es.readyState = 2; es.onerror(); };
  const panes = () => Array.from(T.remote.get("b").state.agents, (a) => a.pane_id + (a.stale ? " stale" : ""));
  const outside = () => Array.from(T.getExt(), (e) => e.id + (e.actions?.send ? " send" : ""));
  const pane = (id) => ({ pane_id: id, name: "codex-" + id, kind: "codex", is_agent: true, status: "idle", created_at: ts(5) });
  const h = { key: "b", name: "Remote", url: "http://b", token: "t" };
  T.setSup({ entries: [], workers: [] });
  T.setHubs([h]);
  T.connectHub(h);
  const r = T.remote.get("b");
  frame(streams[0], { ok: true, agents: [pane("p1"), pane("p2")], shells: [] });
  asked("/api/external")[0].ok({ sessions: [{ id: "x1", kind: "claude", session: "s1", live: true, can_send: true }] });
  asked("/api/history")[0].ok({ sessions: [] });
  await settle();
  assert.deepEqual([panes(), outside()], [["p1!b", "p2!b"], ["x1!b send"]]);

  const run = { id: "local-c", backend: "codex", kind: "codex", sid: "c", binding: "b", is_agent: true, actions: { read: true, send: "prompt" } };
  frame(streams[0], { ok: false, agents: [run] });
  assert.deepEqual(panes(), ["p1!b stale", "p2!b stale", "local-c!b"], "only Herdr failed");
  assert.equal(r.state.agents.at(-1).actions.send, "prompt");
  frame(streams[0], "{");
  assert.equal(r.state.agents.at(-1).actions.send, undefined, "a broken frame leaves all rows read-only");
  frame(streams[0], { ok: false, agents: [] });
  assert.deepEqual(panes(), ["p1!b stale", "p2!b stale"], "the personal session closed while Herdr was down");
  frame(streams[0], { ok: true, agents: [pane("p1"), pane("p2")], shells: [] });
  frame(streams[0], { ok: true });
  frame(streams[0], "{");
  assert.deepEqual([panes(), r.online], [["p1!b stale", "p2!b stale"], true], "no agents, or no JSON: kept, reading only");
  frame(streams[0], { ok: true, agents: [] });
  assert.deepEqual(panes(), [], "an empty list: they are gone");

  T.loadHubList(h, "ext", true);
  const early = asked("/api/external")[1];
  drop(streams[0]);
  wait(5000);
  drop(streams[1]);
  wait(3000);
  assert.deepEqual([streams.length, r.online, outside(), early.signal.aborted], [2, false, ["x1!b"], true],
    "away 8s from the first error, its stream reopened at 5s: its rows read only, what it was asked cancelled");
  wait(2000);
  frame(streams[2], { ok: true, agents: [] });
  assert.equal(asked("/api/external").length, 3, "back again: its lists are asked anew");
  asked("/api/external")[2].fail();
  await settle();
  early.ok({ sessions: [] });
  await settle();
  assert.deepEqual(outside(), ["x1!b"], "an answer from before it went lands nowhere, nor undoes the failure after it");

  T.noteSidAliases([{ hub: "b", sid: "S", sid_aliases: ["A"] }, { hub: "c", sid: "S", sid_aliases: ["A"] }]);
  const before = asked("/api/history")[1], relink = T.loadHubs();
  calls.find((c) => c.url === "/api/hubs").ok({ hubs: [{ ...h, url: "http://b2", token: "t2" }] });
  await relink;
  frame(streams[2], { ok: true, agents: [pane("p9")] });
  before.ok({ sessions: [{ id: "h9", kind: "codex", session: "s9", ended: ts(1) }] });
  await settle();
  assert.deepEqual([T.remote.get("b") !== r, streams[2].readyState, before.signal.aborted, streams[3]?.url.startsWith("http://b2/")], [true, 2, true, true],
    "linked again: the old link closed, its request cancelled");
  assert.deepEqual([panes(), T.getHist().length, [...T.sidAliases.keys()]], [[], 0, [JSON.stringify(["c", "A"])]],
    "nothing of the old link lands; another Hub's aliases stay");
})().catch((err) => { console.error(err); process.exit(1); });

// Sessions outside herdr follow this Hub's clock: a settled one counting down stays in 上班喵 with the
// clock-out button, not passing for running; off duty, a linked Hub's or a clockless one rests in 下班喵.
// Showing one beats for its clock.
{
  const { T, getEl, seenCalls, resetTrackers } = buildEnv();
  T.setState({ ok: true, agents: [], shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  T.setHist([]);
  T.setExtAll(true);
  const rest = { kind: "codex", app: "Codex 桌面版", live: false, updated: ts(3) };
  const counting = { duty: "on", away: ts(3), off_at: ts(-27) };
  T.setExt([
    { ...rest, ...counting, id: "count", title: "Counting" },
    { ...rest, id: "run", title: "Running", live: true, status: "working", duty: "on" },
    { ...rest, id: "off", title: "Off", duty: "off" },
    { ...rest, ...counting, id: "linked", title: "Linked", hub: "b" },
    { ...rest, id: "old", title: "Old hub" },
  ]);
  T.renderSessions();
  const liveHtml = getEl("#live-list").innerHTML;
  assert.deepEqual(hrefIds(liveHtml).sort(), ["count", "run"], "on duty: running or counting down");
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML).sort(), ["linked", "off", "old"], "off duty, linked or clockless");
  assert.match(liveHtml, /class="duty" data-duty-pane="x:count" data-since="[^"]+" data-from="\d+" data-end="\d+" data-name="Counting"/);
  assert.equal((liveHtml.match(/class="duty"/g) || []).length, 1, "only the settled one counts down");
  assert.equal(getEl("#live-count").textContent, "1/2 在跑", "a countdown is not running");
  T.setRecentFind(true, "进行中");
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML).sort(), ["count", "run"], "search buckets follow the groups");
  T.setRecentFind(false, "");
  resetTrackers();
  T.setView("ext", null, "count");
  T.renderSessions();
  assert.ok(seenCalls.some((c) => c.url === "/api/viewing" && c.body?.pane === "x:count"), "showing it beats for its clock");
}

// A pane's own conversation (its sid) that /api/external, polled apart, still lists from before shows once: as the pane.
// The same id on another machine is another conversation (its own sid), and the same sid on a linked hub another too.
{
  const { T, getEl } = buildEnv();
  const pane = { pane_id: "w1:p1", name: "codex-1", kind: "codex", is_agent: true, status: "working", sid: "sid-new", session: "new", created_at: ts(1) };
  T.setState({ ok: true, agents: [pane], shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  T.setHist([]);
  const run = { kind: "codex", sid: "sid-new", session: "new", app: "Codex 终端", live: true, status: "working", started: ts(1) };
  T.setExt([{ ...run, id: "stale" }, { ...run, id: "remote", machine: "mbp", sid: "sid-mbp" }, { ...run, id: "linked", hub: "b" }]);
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#live-list").innerHTML).sort(), ["linked", "remote", "w1:p1"], "a pane's session lists once");
}

// A personal session this Hub started (duty) borrows nothing from yesterday's worker under its handle and pane id,
// before or after its own session shows; without that mark only the worker's own conversation is the worker's.
// The composer names the route the session's computer reports (via), resting or not.
{
  const { T, getEl } = buildEnv();
  const old = { name: "codex-1", kind: "codex", pane_id: "w1:p1", session: "old", ended: true, status: "done", task: "Spot集中抢占", run: ["gpt-old", "low"], created_at: ts(1500) };
  const wk = { name: "codex-2", kind: "codex", pane_id: "w2:p1", session: "t2", status: "working", task: "修 CI", created_at: ts(5) };
  T.setSup({ entries: [{ id: "e1", role: "calico", text: "派 codex-1（Spot集中抢占）去盯", at: ts(1500) }], workers: [old, wk] });
  const mine = { pane_id: "w1:p1", name: "codex-1", kind: "codex", is_agent: true, status: "idle", duty: "on", cwd: "/r/other", created_at: ts(1) };
  const running = { pane_id: "w2:p1", name: "codex-2", kind: "codex", is_agent: true, status: "working", session: "t2", cwd: "/r", created_at: ts(5) };
  for (const v of [mine, { ...mine, session: "mine" }]) {
    T.setState({ ok: true, agents: [v, running], shells: [], machines: oneMachine });
    T.renderSessions();
    const html = getEl("#live-list").innerHTML;
    assert.deepEqual([T.findWorkerForAgent(v), T.findWorkerForPane(v.pane_id, v), T.title(v)], [null, null, "新会话"]);
    assert.ok(!/Spot|gpt-old/i.test(html) && html.includes("修 CI"), "nothing borrowed; the running worker keeps its task: " + html);
  }
  const own = { ...mine, duty: undefined, session: "old" }, other = { ...own, session: "new" };
  assert.equal(T.findWorkerForAgent(own)?.task, "Spot集中抢占", "the worker's own pane keeps it");
  assert.deepEqual([T.findWorkerForAgent(other), T.findWorkerForPane(other.pane_id, other)], [null, null], "same handle and pane, another session");
  // Its history, marked calico_born, lists despite the handle; unmarked or on the worker's session it stays Calico's.
  T.setHist([{ id: "born", name: "codex-1", kind: "codex", session: "s-born", calico_born: true, ended: ts(2) },
    { id: "unborn", name: "codex-1", kind: "codex", session: "s-unborn", ended: ts(3) },
    { id: "wk-sess", name: "codex-1", kind: "codex", session: "old", calico_born: true, ended: ts(4) }]);
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML), ["born"]);
  // The handle on another Hub or machine, or another agent's same id, is no worker's: those list, untitled ones by no
  // worker's name, as does another agent's external session with the worker's id. Calico's own runs there stay apart
  // from the ended worker, which keeps its own record.
  T.setExtAll(true);
  T.setHist([{ id: "born", name: "codex-1", kind: "codex", session: "s-born", calico_born: true, ended: ts(2) },
    { id: "peer", name: "codex-1", kind: "codex", session: "s-peer", hub: "b", ended: ts(3) },
    { id: "remote", name: "codex-1", kind: "codex", session: "s-remote", machine: "mbp", ended: ts(4) },
    { id: "claude-old", name: "codex-1", kind: "claude", session: "old", calico_born: true, ended: ts(5) },
    { id: "wk-sess", name: "codex-1", kind: "codex", session: "old", calico_born: true, ended: ts(6) }]);
  T.renderSessions();
  const recentHtml = getEl("#recent-list").innerHTML;
  assert.deepEqual(hrefIds(recentHtml).sort(), ["born", "claude-old", "peer", "remote"], "only this Hub's, machine's and agent's worker hides");
  assert.equal(recentHtml.match(/href="#\/h\/born"[\s\S]*?<span class="nm">([^<]*)</)?.[1], "新会话", "a personal session borrows no worker's name");
  // Apart: a Calico run makes its conversation Calico's, a personal one on it included.
  T.setHist([{ id: "wk-sess", name: "codex-1", kind: "codex", session: "old", calico_born: true, ended: ts(6) },
    { id: "cw-claude", name: "codex-1", kind: "claude", session: "old", created_by: "calico", ended: ts(7) },
    { id: "cw-remote", name: "codex-1", kind: "codex", machine: "mbp", created_by: "calico", ended: ts(6) }]);
  const tasks = Array.from(T.searchTasksLocal("codex-1"));
  assert.deepEqual(tasks.filter((t) => t.source === "archived-worker").map((t) => t.key).sort(), ["aw:cw-claude", "aw:cw-remote"], "no other agent's or machine's run merges into the worker");
  assert.deepEqual(tasks.filter((t) => t.source === "ended-worker").map((t) => t.action.histId), ["wk-sess"]);
  T.setHist([]);
  T.setExt([{ id: "x-codex", kind: "codex", session: "old", app: "Codex 终端", live: false, updated: ts(8) },
    { id: "x-claude", kind: "claude", session: "old", app: "Claude Code", live: false, updated: ts(8) }]);
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#recent-list").innerHTML), ["x-claude"], "the worker's id under another agent is another session");

  T.setExt([{ id: "cx-1", kind: "codex", app: "Codex 终端", live: false, can_send: true, via: "daemon", cwd: "/r", updated: ts(1), actions: { send: "external", via: "daemon" } }]);
  T.setView("ext", "", "cx-1");
  T.renderExtHead(false);
  assert.equal(getEl("#x-hint").textContent, "经 Codex 后台送达", "an idle terminal thread goes through Codex's background service");
  // Where its actions say it lands (the Hub settles an older node's by its kind or process); none said, no hint.
  assert.deepEqual([{ via: "app" }, { via: "bg" }, { via: "agy" }, { via: "inbox" }, { via: "daemon" }, {}].map((a) => T.extSendHint({ kind: "codex", pid: 42, via: "inbox", actions: { send: "external", ...a } })),
    ["经 Codex App 送达", "经 Codex 后台送达", "经 Antigravity 送达", "经会话收件箱送达", "经 Codex 后台送达", ""], "by its actions' via only");
  // The same row's facts without the Hub's actions take nothing: no guessing from can_send or via.
  T.setExt([{ id: "cx-1", kind: "codex", app: "Codex 终端", live: false, can_send: true, via: "daemon", can_take_over: true, session: "s", cwd: "/r", updated: ts(1) }]);
  T.renderExtHead(false);
  assert.deepEqual([getEl("#x-composer").hidden, getEl("#x-takeover").hidden, getEl("#x-tag").textContent], [true, true, "只读"]);
}

// A worker's archive is its own: the record the Hub names (hist_id) or its conversation, each on its Hub, machine and
// kind; by its handle, a run of its kind and machine since it started, never a personal one (calico_born) under it.
// A session reference finds one agent under either of its names.
{
  const { T } = buildEnv();
  T.setState({ ok: true, agents: [{ pane_id: "g1", name: "agy-1", kind: "antigravity", is_agent: true, status: "idle", session: "g-1", machine: "" }], shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  const h = (id, x) => ({ id, name: "fix", kind: "codex", machine: "", session: "s-1", cwd: "/r", ended: ts(10), ...x });
  const w = { name: "fix", kind: "codex", machine: "", pane_id: "w1:p1", session: "s-1", ended: true, created_at: ts(200) };
  T.setHist([h("mine"), h("remote", { machine: "mbp", ended: ts(5) }), h("linked", { hub: "b", ended: ts(4) }), h("claude", { kind: "claude", ended: ts(3) })]);
  assert.deepEqual(["mine", "remote", "linked", "claude", ""].map((id) => T.archiveForWorker({ ...w, hist_id: id })?.id),
    ["mine", "mine", "mine", "mine", "mine"], "hist_id on its own Hub, machine and kind only, else its conversation's");
  T.setHist([h("claude", { kind: "claude" })]);
  assert.deepEqual([T.archiveForWorker(w), T.archiveForWorker({ ...w, kind: "" })], [null, null], "a known kind is never another kind's record, nor is an unknown one guessed");
  T.setHist([h("older", { session: "", ended: ts(201) }), h("born", { session: "", calico_born: true, ended: ts(150) }), h("remote", { session: "", machine: "mbp", ended: ts(140) }),
    h("linked", { session: "", hub: "b", ended: ts(130) }), h("claude", { session: "", kind: "claude", ended: ts(120) }), h("own", { session: "", ended: ts(100) })]);
  const bare = { ...w, session: "", ended_at: ts(200) };
  assert.equal(T.archiveForWorker(bare)?.id, "own", "by its handle: its own run, not a personal or another kind's, machine's or Hub's");
  T.setHist([h("older", { session: "", ended: ts(201) })]);
  assert.equal(T.archiveForWorker(bare), null, "never a run that ended before it started");
  T.setHist([h("a", { ended: ts(100) }), h("b", { session: "s-2", ended: ts(90) })]);
  assert.equal(T.archiveForWorker(bare), null, "by its handle, of two conversations that would do: neither");
  T.setHist([h("a", { ended: ts(100) }), h("b", { machine: "mbp", ended: ts(90) })]);
  assert.deepEqual([T.archiveForWorker(bare)?.id, T.workerHist("fix", 0)], ["a", null], "its own machine's; with no scope, of two machines': neither");
  assert.deepEqual(["#/s/agy/g-1", "#/s/antigravity/g-1"].map(T.sessionCiteRoute), ["#/p/g1", "#/p/g1"], "agy is antigravity");
  // Search opens the ended worker on its own archive only, never another machine's the Hub named.
  T.setSup({ entries: [], workers: [{ ...w, hist_id: "remote" }] });
  const opens = () => Array.from(T.searchTasksLocal("fix")).filter((t) => t.source === "ended-worker").map((t) => t.action.histId);
  T.setHist([h("remote", { machine: "mbp" })]);
  assert.deepEqual(opens(), [""], "a hist_id elsewhere binds nothing");
  T.setHist([h("mine"), h("remote", { machine: "mbp" })]);
  assert.deepEqual(opens(), ["mine"], "its own conversation's archive stays bound");
}

// One set of rows in both sidebars, the real lists and tree: a project's sessions on duty go in 上班喵's order, less
// its pin (a question waits atop 上班喵, while the tree keeps it in its place and dots the project's row while it is
// hidden); 上班喵 alone has the uncategorized one and the tree's 下班喵 the one off duty. A send moves a row first in
// both, its own output or the hub's activity time in neither; once answered, the question has one place in both.
{
  const { T, getEl } = buildEnv(true);
  const pane = (n, x) => ({ pane_id: "q" + n + ":p1", name: "codex-" + n, kind: "codex", is_agent: true, session: "s" + n, cwd: "/r/app", status: "working", created_at: ts(200), ...x });
  const agents = [pane(1, { sent_at: ts(40) }), pane(2, { created_at: ts(10) }), pane(3, { status: "idle", sent_at: ts(60) }), pane(4, { status: "blocked", sent_at: ts(90) }),
    pane(5, { status: "done", sent_at: ts(20) }), pane(9, { sent_at: ts(30) }), pane(7, { status: "idle", duty: "off", updated: ts(120) })];
  const outside = { id: "e6", kind: "codex", session: "s6", app: "Codex 桌面版", live: true, status: "working", duty: "on", sent_at: ts(50), started: ts(200) };
  const rows = [1, 2, 3, 4, 5, 6, 7, 9].map((n) => ({ kind: "codex", machine: "", session: "s" + n, project: n === 9 ? "" : "p1", status: "read", title: "T" + n, updated: ts(300 - n) }));
  T.setState({ ok: true, agents, shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  T.setExt([outside]);
  T.setHist([]);
  T.setExtLanded();
  Object.assign(T.projUI, { list: [{ id: "p1", name: "Alpha" }], sessions: rows });
  const treeEl = getEl("#proj-side-tree");
  const links = new Map([...agents.map((a) => ["#/p/" + encodeURIComponent(a.pane_id), a.session]), ["#/x/" + encodeURIComponent(outside.id), outside.session]]);
  const status = () => Array.from(getEl("#live-list").innerHTML.matchAll(/href="(#\/[pxh]\/[^"]+)"/g), ([, href]) => {
    assert.ok(links.has(href), "上班喵 links only the scene's sessions: " + href);
    return links.get(href);
  });
  const tree = () => Array.from(treeEl.innerHTML.matchAll(/data-ps-a="k" data-ps="codex\n\n(s\d+)"/g), (m) => m[1]);
  const inP1 = (s) => rows.some((r) => r.session === s && r.project === "p1");
  const agree = (why) => {
    const free = (s) => !agents.some((a) => a.session === s && a.status === "blocked");
    assert.deepEqual(tree().filter((s) => inP1(s) && free(s)), status().filter((s) => inP1(s) && free(s)), why + ": the tree keeps 上班喵's order, less its pin");
  };
  T.renderSessions();
  assert.deepEqual(status(), ["s4", "s2", "s5", "s9", "s1", "s6", "s3"], "上班喵: the question pinned, then by last send, else start");
  assert.deepEqual(tree(), ["s2", "s5", "s1", "s6", "s3", "s4", "s9"], "all active sessions, uncategorized last");
  assert.ok(treeEl.innerHTML.includes('class="dot blocked"'), "the question keeps its status");
  assert.ok(hrefIds(getEl("#recent-list").innerHTML).includes("q7:p1") && treeEl.innerHTML.includes("下班喵 1 "), "off duty in both lists");
  agree("first paint");

  agents[2].sent_at = ts(1);
  T.renderSessions();
  assert.deepEqual([status()[1], tree()[0]], ["s3", "s3"], "a send: first in both (after 上班喵's pin)");
  agree("a send");

  const before = [status(), tree()];
  agents[0].status = "done";
  rows[0].updated = ts(0);
  T.renderSessions();
  assert.deepEqual([status(), tree()], before, "its own output and the hub's activity move nothing");
  assert.ok(/class="ps-kid is-unread" data-ps-a="k" data-ps="codex\n\ns1"/.test(treeEl.innerHTML), "the tree shows the sidebar's status");

  agents[3].status = "working";
  T.renderSessions();
  assert.deepEqual(tree().filter(inP1), status().filter(inP1), "answered: one order in both");
}

// The project sidebar in index.html hides both status groups. Live data still
// updates the project tree, workers and rail, without building the hidden lists.
{
  const { T, getEl } = buildEnv(true);
  getEl("#live-group").hidden = getEl("#recent-group").hidden = true;
  const pane = { pane_id: "mine", name: "main", kind: "claude", is_agent: true, status: "working", session: "p" };
  const worker = { ...pane, pane_id: "wk", name: "helper", session: "w", worker_group: "active" };
  T.setState({ ok: true, agents: [pane, worker], shells: [], machines: oneMachine });
  T.setSup({ entries: [], workers: [] });
  T.setExtLanded();
  const old = { kind: "claude", session: "old", status: "read", talked: true, get updated() { throw new Error("sorted collapsed history"); } };
  Object.assign(T.projUI, { list: [], sessions: [{ kind: "claude", session: "p" }, old] });
  T.renderSessions();
  assert.deepEqual(hrefIds(getEl("#worker-list").innerHTML), ["wk"]);
  assert.ok(hrefIds(getEl("#rail-live").innerHTML).includes("mine"));
  assert.ok(getEl("#proj-side-tree").innerHTML.includes("下班喵 1 "));
  assert.equal(getEl("#live-list")._kItems, undefined);
  assert.equal(getEl("#recent-list")._kItems, undefined);
  assert.equal(getEl("#recent-group").hidden, true);
}

// A pane's state frame keeps the other rows and the collapsed history summary. A new live
// conversation takes its own row back out of history, and returning it restores the hidden dot.
{
  const { T, getEl } = buildEnv(true);
  const tree = getEl("#proj-side-tree");
  getEl("#live-group").hidden = getEl("#recent-group").hidden = true;
  T.setSup({ entries: [], workers: [] });
  T.setExtLanded();
  let reads = 0;
  const pane = (id, status = "working") => ({ pane_id: id, name: id, kind: "claude", is_agent: true, status, session: id, created_at: ts(1) });
  const frame = (...agents) => {
    T.setState({ ok: true, agents, shells: [], machines: oneMachine });
    T.renderSessions();
  };
  T.setHist([{ id: "ended", kind: "claude", session: "c", ended: ts(9), get name() { reads++; return "ended"; } }]);
  Object.assign(T.projUI, { list: [], sessions: [
    { kind: "claude", session: "a", status: "work" },
    { kind: "claude", session: "b", status: "work" },
    { kind: "claude", session: "c", sid: "canonical", get status() { reads++; return "error"; } },
  ] });
  frame(pane("a"), pane("b"));
  assert.ok(reads && tree.querySelector(".ps-main .error") && tree.innerHTML.includes("下班喵 1 "));
  reads = 0;
  frame(pane("a", "waiting"), pane("b"));
  assert.ok(tree.querySelector(".waiting") && tree.querySelector(".ps-main .error"));
  assert.equal(reads, 0, "no history selection or hidden row scan on status alone");
  const term = { id: "outside", kind: "claude", session: "b", live: true, duty: "on", status: "working" };
  T.setExt([term]);
  frame(pane("a"));
  reads = 0;
  T.setExt([{ ...term, title: "Renamed outside" }]);
  T.renderSessions();
  assert.ok(!reads && tree.innerHTML.includes("Renamed outside"), "a new outside title also keeps history");
  T.setExt([]);
  frame(pane("a"), pane("b"), pane("c"));
  assert.equal(tree.querySelectorAll(".ps-kid").length, 3);
  assert.ok(!tree.querySelector(".ps-offt") && !tree.querySelector(".ps-main .error"));
  frame(pane("a"), pane("b"));
  assert.ok(tree.querySelector(".ps-main .error") && tree.innerHTML.includes("下班喵 1 "));
  tree.fire("click", { target: tree.querySelector(".ps-offt") });
  assert.ok(tree.querySelector(".entry .error") && !tree.querySelector(".ps-main .error"), "expanding reads the actual history row");
  tree.fire("click", { target: tree.querySelector(".ps-offt") });
  T.setHist([{ id: "alias", kind: "claude", session: "other", sid: "old", ended: ts(9) }]);
  T.renderSessions();
  assert.ok(tree.innerHTML.includes("下班喵 2 "));
  T.noteSidAliases([{ sid: "canonical", sid_aliases: ["old"] }]);
  T.renderSessions();
  assert.ok(tree.innerHTML.includes("下班喵 1 "), "a new alias merges the ended row without changing either list");
  T.projUI.sessions = T.projUI.sessions.slice(0, 2);
  tree.fire("click", { target: tree.querySelector(".ps-offt") });
  assert.ok(!tree.querySelector(".ps-offt"), "a locally archived row cannot return through the previous history projection");
}

// One conversation, one row under one key (its sid on its Hub), whichever lists bring it in: its pane, else its outside
// row, else its newest ended record; another Hub's same sid is its own. A pane moving on (/new) is another row and what
// it left ends; resumed in another pane it is the same row. A Hub whose state fails, or a linked one away, sends
// nothing its last trusted panes run to 下班喵: the data layer lists them in state, stale (00a, 01's hubStateView), and
// the sidebar holds nothing of its own. A worker's next run in the same pane, with no sid, is another row.
{
  const { T, getEl } = buildEnv();
  const keys = (sel) => Array.from(getEl(sel)._kItems || [], (it) => it.key);
  const lists = () => [hrefIds(getEl("#live-list").innerHTML), hrefIds(getEl("#recent-list").innerHTML)];
  const at = (agents, ok = true) => T.setState({ ok, agents, shells: [], machines: oneMachine });
  const pane = { pane_id: "w1:p1", name: "codex-1", kind: "codex", is_agent: true, status: "working", duty: "on", sid: "A", session: "a", created_at: ts(30) };
  T.setSup({ entries: [], workers: [] });
  T.setExtAll(true);
  at([pane]);
  T.setExt([{ id: "xa", kind: "codex", sid: "A", session: "a", live: false, updated: ts(2) }]);
  T.setHist([{ id: "ha-old", kind: "codex", sid: "A", session: "a", ended: ts(50) }, { id: "ha", kind: "codex", sid: "A", session: "a", ended: ts(40) },
    { id: "hb", hub: "b", kind: "codex", sid: "A", session: "a", ended: ts(3) }]);
  T.renderSessions();
  assert.deepEqual(lists(), [["w1:p1"], ["hb"]], "the pane alone; another Hub's same sid stays its own");
  const rowKey = keys("#live-list")[0];
  at([{ ...pane, sid: "B", session: "b" }]);
  T.setExt([]);
  T.renderSessions();
  assert.notEqual(keys("#live-list")[0], rowKey, "/new in the same pane: another row");
  assert.deepEqual(lists(), [["w1:p1"], ["hb", "ha"]], "what it left ends, once");
  at([{ ...pane, pane_id: "w2:p1" }]);
  T.renderSessions();
  assert.deepEqual([keys("#live-list"), lists()], [[rowKey], [["w2:p1"], ["hb"]]], "resumed in another pane: the same row");
  const away = T.tagState({ agents: [{ ...pane, pane_id: "p1" }] }, { key: "b", name: "B" }, false).agents;
  at([{ ...pane, pane_id: "w2:p1", stale: true }, ...away], false);
  T.renderSessions();
  assert.deepEqual([keys("#live-list").includes(rowKey), lists()[0].sort(), lists()[1]], [true, ["p1!b", "w2:p1"], []],
    "its state failing, a linked Hub away: their kept panes stay their rows, nothing of them in 下班喵");
  at([]);
  T.renderSessions();
  assert.deepEqual(lists()[1], ["hb", "ha"], "answering again without it: it ended");
  const wk = { pane_id: "w3:p1", name: "wk-1", kind: "codex", is_agent: true, status: "working", worker_group: "active", created_at: ts(9) };
  at([wk]);
  T.renderSessions();
  const run1 = keys("#worker-list");
  at([{ ...wk, created_at: ts(1) }]);
  T.renderSessions();
  assert.ok(run1.length === 1 && keys("#worker-list")[0] !== run1[0], "a worker's next run in its pane: another row");
}

// patchKeyedList on a list it can patch: rows by key, each judged by its own signature, never the list's joined HTML.
// An unchanged list writes nothing; one changed row is rebuilt alone, keeping its highlight and focus; the same HTML
// under another key is another row; a move keeps the nodes, and the keyboard on a moved one (a browser drops it off a
// removed node: focused again, or moved whole by moveBefore); words off the signature (a send time's) rebuild nothing.
{
  const { T, ctx } = buildEnv();
  let writes = 0;
  const box = { children: [], hidden: false,
    get firstElementChild() { return this.children[0] || null; },
    insertBefore(el, ref) { this.removeChild(el); this.children.splice(this.children.indexOf(ref), 0, el); el.parentNode = this; writes++; },
    appendChild(el) { this.removeChild(el); this.children.push(el); el.parentNode = this; writes++; },
    removeChild(el) {
      const i = this.children.indexOf(el);
      if (i >= 0) { this.children.splice(i, 1); writes++; }
      if (ctx.document.activeElement === el) ctx.document.activeElement = null;
      el.parentNode = null;
    },
    replaceChild(el, old) { this.children[this.children.indexOf(old)] = el; el.parentNode = this; old.parentNode = null; writes++; },
  };
  const row = (html) => {
    const r = { html, parentNode: null, classList: makeClassList(), querySelector: () => null,
      matches: (s) => s === "a" || s === "a.sr-agent, a.item", contains: (x) => x === r, focus() { ctx.document.activeElement = r; } };
    Object.defineProperty(r, "nextElementSibling", { get: () => box.children[box.children.indexOf(r) + 1] || null });
    return r;
  };
  ctx.document.createElement = () => ({ content: {}, set innerHTML(h) { this.content = { firstElementChild: row(h) }; } });
  const it = (key, html, sig = html) => ({ key, sig, html });
  const patch = (...items) => { writes = 0; T.patchKeyedList(box, items, 0); return box.children.map((r) => r.html); };
  assert.deepEqual(patch(it("a", "A"), it("b", "B"), it("c", "C")), ["A", "B", "C"]);
  const [a, b, c] = box.children;
  patch(it("a", "A"), it("b", "B"), it("c", "C"));
  assert.equal(writes, 0, "an unchanged list writes nothing");
  b.classList.add("active");
  ctx.document.activeElement = b;
  assert.deepEqual(patch(it("a", "A"), it("b", "B2"), it("c", "C")), ["A", "B2", "C"]);
  const b2 = box.children[1];
  assert.deepEqual([writes, box.children[0] === a, box.children[2] === c, b2 !== b, b2.classList.contains("active"), ctx.document.activeElement === b2],
    [1, true, true, true, true, true], "one changed row rebuilt alone, its highlight and focus kept");
  patch(it("a", "A"), it("b2", "B2"), it("c", "C"));
  assert.ok(box.children[1] !== b2, "the same HTML under another key is another row");
  patch(it("c", "C"), it("a", "A"), it("b2", "B2"));
  assert.deepEqual([box.children[0] === c, box.children[1] === a], [true, true], "a move keeps its nodes");
  assert.deepEqual([patch(it("c", "C · 3 分钟前", "C"), it("a", "A"), it("b2", "B2"))[0], writes], ["C", 0], "words off the signature rebuild nothing");
  ctx.document.activeElement = a;
  patch(it("a", "A"), it("b2", "B2"), it("c", "C"));
  const refocused = box.children[0] === a && ctx.document.activeElement === a;
  let moves = 0;
  box.moveBefore = (el, ref) => { moves++; box.children.splice(box.children.indexOf(el), 1); box.children.splice(box.children.indexOf(ref), 0, el); };
  ctx.document.activeElement = c;
  assert.deepEqual([refocused, patch(it("c", "C"), it("a", "A"), it("b2", "B2")), moves, ctx.document.activeElement === c],
    [true, ["C", "A", "B2"], 1, true], "a moved row keeps its focus");
}

console.log("ALL_SIDEBAR_RENDER_PERF_TESTS_OK");
`

	out, err := runNodeScript(t, "", script, appJSPath)
	if err != nil {
		t.Fatalf("sidebar render perf regression test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
