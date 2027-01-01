package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSnapshotReceiverRaceRegressions deterministically verifies the unified
// frontend snapshot receiver boundary in the assembled web/app.js bundle:
//  1. Resume revalidation (Promise.allSettled of /api/super + /api/state) where
//     /api/state returns "working", SSE delivers "done" in between, and
//     /api/super settles afterward: the stale REST state and ETag are dropped.
//  2. Delayed REST /api/state resolving after SSE "state" "done" (via both
//     silentRevalidateOnResume and direct setLocalState(await api("/api/state"))).
//  3. Late REST /api/super returning "working" (same entries, higher
//     latestEntryNum after deletion, and direct normSup callers) after SSE
//     "super" already applied "done": stale super and ETag are dropped while
//     independent fresh /api/state still commits.
//  4. Out-of-order overlapping REST responses without intervening SSE: older
//     request sequence is atomically discarded (data + ETag).
//  5. Cold boot() slow /api/state finishing after connect() + SSE "state".
//  6. Superseded EventSource instances and pre-showLogin() in-flight REST
//     responses cannot regress state or ETags.
//  7. Fresh REST started after SSE commits state + ETag atomically and feeds
//     the matching super ETag into the subsequent /api/events?sessions=1 reconnect.
//  8. Malformed frames never touch ETags; a fresh answer without one clears it.
//  9. state_delta lands only on its exact base (data + ETag together); an older
//     one is dropped, a gap or a failed base reloads the state alone; a failed
//     list keeps its members read-only and only a full list that holds clears.
//  10. This Hub's ext/hist: versioned answers land with their ETag, unversioned,
//     older or overtaken ones (or ones begun before sign-out) land nowhere.
//  11. A linked Hub away or failing keeps its rows read-only and is not asked;
//     linked again elsewhere under its key, all it listed and its old stream go.
//  12. What a super event leaves out is as its own stream last sent it: not as a
//     GET, an event the page dropped or a local edit left the page; a stream
//     opened anew starts from its whole event, one that vouched from that view.
//  13. A row the page changes ahead of the Hub is the Hub's again with its next event.
//  14. Sidebar deltas reconstruct the server list on its exact base. A gap
//     reloads it whole, and a project 304 still follows pending talk times.
func TestSnapshotReceiverRaceRegressions(t *testing.T) {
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

const webAppSrc = fs.readFileSync(process.argv[1], "utf8");
const i18nSrc = fs.readFileSync(path.join(process.cwd(), "i18n.js"), "utf8");
const marker = "  boot();\n})();";

function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function makeResponse(body, opts = {}) {
  const status = opts.status ?? 200;
  const ok = opts.ok ?? (status >= 200 && status < 300);
  const etag = opts.etag ?? "";
  const raw = body == null ? "" : (typeof body === "string" ? body : JSON.stringify(body));
  return {
    status,
    ok,
    statusText: opts.statusText || "",
    headers: {
      get(k) {
        const low = String(k || "").toLowerCase();
        if (low === "etag") return etag || null;
        return null;
      },
    },
    async text() { return raw; },
    async json() { return raw ? JSON.parse(raw) : {}; },
  };
}

function makeClassList() {
  const set = new Set();
  return {
    add(...cs) { for (const c of cs) if (c) set.add(c); },
    remove(...cs) { for (const c of cs) set.delete(c); },
    toggle(c, f) { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains(c) { return set.has(c); },
    toString() { return Array.from(set).join(" "); },
  };
}

function makeEl(id = "", tagName = "DIV") {
  const attrs = new Map(), styles = new Map();
  const cl = makeClassList();
  let html = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    value: "", textContent: "", title: "", href: "",
    get innerHTML() { return html; },
    set innerHTML(v) { html = String(v); },
    get className() { return cl.toString(); },
    set className(v) {
      for (const c of cl.toString().split(/\s+/).filter(Boolean)) cl.remove(c);
      for (const c of String(v || "").split(/\s+/).filter(Boolean)) cl.add(c);
    },
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: cl, children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 320, offsetHeight: 42, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener() {}, removeEventListener() {},
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains(n) { return n === el; }, matches() { return false; },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; el.children.push(n); } },
    prepend(...ns) { for (const n of ns.reverse()) if (n && typeof n === "object") { n.parentNode = el; el.children.unshift(n); } },
    appendChild(c) { if (c && typeof c === "object") { c.parentNode = el; el.children.push(c); } return c; },
    insertBefore(c, ref) { const i = el.children.indexOf(ref); c.parentNode = el; el.children.splice(i < 0 ? el.children.length : i, 0, c); return c; },
    removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
    replaceChildren(...ns) { el.children.length = 0; el.append(...ns); },
    get firstChild() { return el.children[0] || null; },
    get firstElementChild() { return el.children[0] || null; },
    remove() {}, after() {}, focus() {}, blur() {}, click() {}, scrollIntoView() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const k of ["parentNode", "parentElement"]) {
    Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
  }
  return el;
}

function makeHarness(label, src) {
  assert.equal(src.includes(marker), true, label + ": boot marker missing");
  const bySel = new Map();
  const getEl = (sel) => {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  };
  for (const [f, inp] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const fm = getEl(f);
    fm._qs["textarea"] = getEl(inp);
    fm._qs[".send"] = makeEl(f + " .send");
    fm._qs[".files"] = makeEl(f + " .files");
    fm._qs[".attach"] = makeEl(f + " .attach");
    fm._qs['input[type="file"]'] = makeEl(f + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#login").hidden = true;

  let fakeNow = Date.parse("2026-12-12T00:00:00Z");
  const RealDate = Date;
  class FakeDate extends RealDate {
    constructor(...args) { super(...(args.length ? args : [fakeNow])); }
    static now() { return fakeNow; }
  }

  const esInstances = [];
  class FakeEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = FakeEventSource.OPEN;
      this.closed = false;
      this._listeners = new Map();
      esInstances.push(this);
    }
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    }
    emit(type, payload, lastEventId = "") {
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of [...(this._listeners.get(type) || [])]) {
        fn({ data, lastEventId });
      }
    }
    close() {
      this.closed = true;
      this.readyState = FakeEventSource.CLOSED;
    }
  }

  let fetchHandler = async () => makeResponse({ ok: true });
  const fetchCalls = [];
  const storage = new Map();
  let timerSeq = 1;
  const timers = new Map();
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console, Math, Date: FakeDate, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, ReferenceError,
    Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout(fn, ms = 0) {
      const id = timerSeq++;
      timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout(id) { timers.delete(id); },
    setInterval: () => 1,
    clearInterval() {},
    queueMicrotask,
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; },
    cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", userAgent: "Linux Chrome", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {}, removeEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
    crypto: { randomUUID: () => "snap-race-uuid" },
    performance: { now: () => fakeNow },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} unobserve() {} },
    MutationObserver: class { observe() {} disconnect() {} takeRecords() { return []; } },
    IntersectionObserver: class { observe() {} disconnect() {} unobserve() {} },
    EventSource: FakeEventSource,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() {},
    fetch: (url, init) => {
      const u = String(url);
      fetchCalls.push({ url: u, headers: { ...(init?.headers || {}) }, method: init?.method || "GET" });
      return fetchHandler(u, init || {});
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const hook = [
    "  globalThis.__T = {",
    "    api, apiEtags, connect, boot, showLogin, silentRevalidateOnResume,",
    "    applyLiveSuper, setLocalState, normSup, receiveSuperSnapshot, receiveStateSnapshot,",
    "    effectiveAgentStatus, workerStatus, getSnapshotReceiverState,",
    "    getState: () => state,",
    "    getLocalState: () => localState,",
    "    getSup: () => sup,",
    "    getPendingResumeAnchor: () => pendingResumeAnchor,",
    "    setPendingResumeAnchor: (v) => { pendingResumeAnchor = !!v; },",
    "    markPaneSeen, handleAskReplyEntry,",
    "    setBooted: (v) => { booted = !!v; cachePreAuth = false; },",
    "    setView: (v) => { view = v; },",
    "    loadHubs, loadExternal, loadHistory, getExt: () => ext, getHist: () => hist,",
    "    loadSessions, projUI, projSessionChanged,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(src.replace(marker, hook), ctx, { filename: label });

  const flushMicrotasks = async (n = 12) => {
    for (let i = 0; i < n; i++) await Promise.resolve();
  };
  const advanceTimers = async (ms) => {
    fakeNow += ms;
    const due = [...timers.entries()].filter(([, t]) => t.at <= fakeNow).sort((a, b) => a[1].at - b[1].at);
    for (const [id, t] of due) {
      timers.delete(id);
      t.fn();
    }
    await flushMicrotasks();
  };

  return {
    T: ctx.__T,
    esInstances,
    fetchCalls,
    getEl,
    setFetch(fn) { fetchHandler = fn; },
    advanceNow(ms) { fakeNow += ms; },
    flushMicrotasks,
    advanceTimers,
  };
}

// This Hub's versioned state (stream + revision, as /api/state with X-Calico-Sessions and
// /api/events?sessions=1 send it): one revision per content; a test returning to earlier
// content passes the next revision.
const STATE_REV = { working: 1, done: 2 };
function mkState(agentStatus, extra = {}) {
  return {
    ok: true,
    stream: "st-a",
    revision: STATE_REV[agentStatus] || 1,
    agents: [
      { pane_id: "w1:p1", workspace_id: "w1", name: "calico", kind: "claude", is_agent: true, status: "idle", cwd: "/repo" },
      { pane_id: "w2:p1", workspace_id: "w2", name: "worker-1", kind: "codex", is_agent: true, status: agentStatus, cwd: "/repo" },
    ],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
    ...extra,
  };
}

function mkSuper(workerStatusVal, routerStatus = "idle", entries = [{ id: "e1", role: "user", text: "hi" }], extra = {}) {
  return {
    router: { alive: true, status: routerStatus, pane_id: "w1:p1" },
    entries,
    workers: [
      { name: "worker-1", kind: "codex", pane_id: "w2:p1", workspace_id: "w2", status: workerStatusVal, ended: false },
    ],
    ended_worker_index: [],
    pending: [],
    pinned: [],
    topics: [],
    queued: 0,
    msg_states: {},
    ...extra,
  };
}

async function runSuite(label, src) {
  // ─── 1. Smell #6 exact repro: Promise.allSettled /api/state resolves "working",
  //        SSE "state" flips to "done", then /api/super settles. Must stay "done" + SSE ETag.
  {
    const H = makeHarness(label + "#1", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("working", "working"), '"sup-0"');
    es.emit("state", mkState("working"), '"st-0"');
    assert.equal(H.T.getState().agents[1].status, "working");
    assert.equal(H.T.apiEtags.get("state"), '"st-0"');

    const supDef = makeDeferred();
    const stDef = makeDeferred();
    H.setFetch((url) => {
      if (url === "/api/super") return supDef.promise;
      if (url === "/api/state") return stDef.promise;
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const revP = H.T.silentRevalidateOnResume("watchdog");
    // Stale REST /api/state resolves early with "working" + old ETag while /api/super is still in flight.
    stDef.resolve(makeResponse(mkState("working"), { etag: '"st-rest-working"' }));
    await H.flushMicrotasks();
    // ETag MUST NOT be eagerly overwritten by unapplied REST response.
    assert.equal(H.T.apiEtags.get("state"), '"st-0"', label + " [1]: unapplied REST must not mutate state ETag");

    // SSE delivers newer "done" before Promise.allSettled finishes.
    es.emit("state", mkState("done"), '"st-sse-done"');
    assert.equal(H.T.getState().agents[1].status, "done", label + " [1]: SSE updates state to done");
    assert.equal(H.T.apiEtags.get("state"), '"st-sse-done"', label + " [1]: SSE updates state ETag atomically");

    // Now /api/super resolves, releasing Promise.allSettled.
    supDef.resolve(makeResponse(mkSuper("done", "idle"), { etag: '"sup-rest-done"' }));
    await revP;

    assert.equal(H.T.getState().agents[1].status, "done", label + " [1]: late REST working must not revert SSE done");
    assert.equal(H.T.getLocalState().agents[1].status, "done", label + " [1]: localState stays done");
    assert.equal(H.T.effectiveAgentStatus(H.T.getState().agents[1]), "done", label + " [1]: effectiveAgentStatus stays done");
    assert.equal(H.T.apiEtags.get("state"), '"st-sse-done"', label + " [1]: state ETag stays at SSE done ETag");
    assert.equal(H.T.getSup().workers[0].status, "done", label + " [1]: fresh /api/super commits cleanly");
    assert.equal(H.T.apiEtags.get("super"), '"sup-rest-done"', label + " [1]: super ETag commits atomically with fresh super");
  }

  // ─── 1b. Same Promise.allSettled race when /api/super returns 304 Not Modified
  {
    const H = makeHarness(label + "#1b", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("working", "working"), '"sup-0"');
    es.emit("state", mkState("working"), '"st-0"');
    H.T.setPendingResumeAnchor(true);

    const supDef = makeDeferred();
    const stDef = makeDeferred();
    H.setFetch((url) => {
      if (url === "/api/super") return supDef.promise;
      if (url === "/api/state") return stDef.promise;
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const revP = H.T.silentRevalidateOnResume("watchdog");
    stDef.resolve(makeResponse(mkState("working"), { etag: '"st-rest-working"' }));
    await H.flushMicrotasks();
    es.emit("state", mkState("done"), '"st-sse-done"');
    supDef.resolve(makeResponse(null, { status: 304, ok: false }));
    await revP;

    assert.equal(H.T.getState().agents[1].status, "done", label + " [1b]: 304 super + stale state must not revert SSE done");
    assert.equal(H.T.apiEtags.get("state"), '"st-sse-done"', label + " [1b]: state ETag stays at SSE done");
    assert.equal(H.T.getPendingResumeAnchor(), false, label + " [1b]: 304 super still clears pendingResumeAnchor");
  }

  // ─── 1c. Dual stale REST (/api/super + /api/state both return working) after dual SSE done
  {
    const H = makeHarness(label + "#1c", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("working", "working"), '"sup-0"');
    es.emit("state", mkState("working"), '"st-0"');

    const supDef = makeDeferred();
    const stDef = makeDeferred();
    H.setFetch((url) => {
      if (url === "/api/super") return supDef.promise;
      if (url === "/api/state") return stDef.promise;
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const revP = H.T.silentRevalidateOnResume("watchdog");
    stDef.resolve(makeResponse(mkState("working"), { etag: '"st-rest-old"' }));
    await H.flushMicrotasks();
    es.emit("super", mkSuper("done", "idle"), '"sup-sse-done"');
    es.emit("state", mkState("done"), '"st-sse-done"');
    supDef.resolve(makeResponse(mkSuper("working", "working"), { etag: '"sup-rest-old"' }));
    await revP;

    assert.equal(H.T.getSup().workers[0].status, "done", label + " [1c]: dual stale super dropped");
    assert.equal(H.T.getSup().router.status, "idle", label + " [1c]: router stays idle");
    assert.equal(H.T.apiEtags.get("super"), '"sup-sse-done"', label + " [1c]: super ETag stays at SSE done");
    assert.equal(H.T.getState().agents[1].status, "done", label + " [1c]: dual stale state dropped");
    assert.equal(H.T.apiEtags.get("state"), '"st-sse-done"', label + " [1c]: state ETag stays at SSE done");
  }

  // ─── 2. Direct /api/state REST resolving AFTER SSE "state" "done"
  {
    const H = makeHarness(label + "#2", src);
    H.T.setBooted(true);
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("state", mkState("working"), '"st-0"');

    const stDef = makeDeferred();
    H.setFetch((url) => (url === "/api/state" ? stDef.promise : Promise.resolve(makeResponse({ ok: true }))));
    const apiP = H.T.api("/api/state", { etagKey: "state" });

    // Intervening SSE switches to done.
    es.emit("state", mkState("done"), '"st-sse-done"');
    stDef.resolve(makeResponse(mkState("working"), { etag: '"st-late-working"' }));
    const lateData = await apiP;
    const applied = H.T.setLocalState(lateData);

    assert.equal(applied, false, label + " [2]: setLocalState drops stale REST /api/state");
    assert.equal(H.T.getState().agents[1].status, "done", label + " [2]: state remains done");
    assert.equal(H.T.apiEtags.get("state"), '"st-sse-done"', label + " [2]: state ETag remains SSE done");
  }

  // ─── 3. Stale REST /api/super (same entries, deletion-shortened entries, and direct normSup)
  //        dropped after SSE "super" "done", while independent fresh /api/state still applies
  {
    const H = makeHarness(label + "#3a", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("working", "working"), '"sup-0"');
    es.emit("state", mkState("working"), '"st-0"');

    const supDef = makeDeferred();
    const stDef = makeDeferred();
    H.setFetch((url) => {
      if (url === "/api/super") return supDef.promise;
      if (url === "/api/state") return stDef.promise;
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const revP = H.T.silentRevalidateOnResume("watchdog");
    // SSE "super" advances to done/idle (no SSE "state" yet).
    es.emit("super", mkSuper("done", "idle"), '"sup-sse-done"');
    // Old /api/super returns working, while /api/state returns fresh done.
    supDef.resolve(makeResponse(mkSuper("working", "working"), { etag: '"sup-rest-working"' }));
    stDef.resolve(makeResponse(mkState("done"), { etag: '"st-rest-done"' }));
    await revP;

    assert.equal(H.T.getSup().router.status, "idle", label + " [3a]: stale REST super does not revert SSE router idle");
    assert.equal(H.T.getSup().workers[0].status, "done", label + " [3a]: stale REST super does not revert SSE worker done");
    assert.equal(H.T.apiEtags.get("super"), '"sup-sse-done"', label + " [3a]: super ETag stays at SSE done");
    assert.equal(H.T.getState().agents[1].status, "done", label + " [3a]: independent fresh /api/state still applies");
    assert.equal(H.T.apiEtags.get("state"), '"st-rest-done"', label + " [3a]: fresh /api/state commits ETag atomically");
  }

  {
    const H = makeHarness(label + "#3b", src);
    H.T.setBooted(true);
    H.T.connect();
    const es = H.esInstances[0];
    const entries3 = [{ id: "e1", role: "user", text: "a" }, { id: "e2", role: "calico", text: "b" }, { id: "e3", role: "calico", text: "c" }];
    es.emit("super", mkSuper("working", "working", entries3, { chat_revision: 1 }), '"sup-v1"');

    const supDef = makeDeferred();
    const normDef = makeDeferred();
    let superCallCount = 0;
    H.setFetch((url) => {
      if (url === "/api/super") return (++superCallCount === 1 ? supDef.promise : normDef.promise);
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const pApply = H.T.api("/api/super", { etagKey: "super" });
    const pNorm = H.T.api("/api/super");

    // SSE deletes e2 & e3 (shorter entries, lower latestEntryNum than old REST!) and switches to done.
    es.emit("super", mkSuper("done", "idle", [entries3[0]], { chat_revision: 2 }), '"sup-v2-del"');

    supDef.resolve(makeResponse(mkSuper("working", "working", entries3, { chat_revision: 1 }), { etag: '"sup-stale-v1"' }));
    normDef.resolve(makeResponse(mkSuper("working", "working", entries3, { chat_revision: 2 }), { etag: '"sup-stale-norm"' }));

    const [dApply, dNorm] = await Promise.all([pApply, pNorm]);
    assert.equal(H.T.applyLiveSuper(dApply), false, label + " [3b]: stale REST with higher latestEntryNum is rejected");
    const normRes = H.T.normSup(dNorm);
    assert.equal(normRes, H.T.getSup(), label + " [3c]: direct normSup caller rejects stale REST super");
    assert.equal(H.T.getSup().entries.length, 1, label + " [3b]: deleted entries stay deleted");
    assert.equal(H.T.getSup().workers[0].status, "done", label + " [3b]: worker stays done");
    assert.equal(H.T.apiEtags.get("super"), '"sup-v2-del"', label + " [3b]: super ETag stays at SSE v2");
  }

  // ─── 4. Overlapping REST requests completing out of order (no SSE in between)
  {
    const H = makeHarness(label + "#4", src);
    H.T.setBooted(true);
    const st1 = makeDeferred(), st2 = makeDeferred();
    const sup1 = makeDeferred(), sup2 = makeDeferred();
    let stN = 0, supN = 0;
    H.setFetch((url) => {
      if (url === "/api/state") return (++stN === 1 ? st1.promise : st2.promise);
      if (url === "/api/super") return (++supN === 1 ? sup1.promise : sup2.promise);
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const pSt1 = H.T.api("/api/state", { etagKey: "state" });
    const pSt2 = H.T.api("/api/state", { etagKey: "state" });
    const pSup1 = H.T.api("/api/super", { etagKey: "super" });
    const pSup2 = H.T.api("/api/super", { etagKey: "super" });

    // Newer req #2 finishes first.
    st2.resolve(makeResponse(mkState("done"), { etag: '"st-r2"' }));
    sup2.resolve(makeResponse(mkSuper("done", "idle"), { etag: '"sup-r2"' }));
    assert.equal(H.T.setLocalState(await pSt2), true, label + " [4]: newer REST state applies");
    assert.equal(H.T.applyLiveSuper(await pSup2), true, label + " [4]: newer REST super applies");
    assert.equal(H.T.getState().agents[1].status, "done");
    assert.equal(H.T.apiEtags.get("state"), '"st-r2"');
    assert.equal(H.T.getSup().workers[0].status, "done");
    assert.equal(H.T.apiEtags.get("super"), '"sup-r2"');

    // Older req #1 finishes late with "working" + older ETags.
    st1.resolve(makeResponse(mkState("working"), { etag: '"st-r1"' }));
    sup1.resolve(makeResponse(mkSuper("working", "working"), { etag: '"sup-r1"' }));
    assert.equal(H.T.setLocalState(await pSt1), false, label + " [4]: older REST state dropped");
    assert.equal(H.T.applyLiveSuper(await pSup1), false, label + " [4]: older REST super dropped");

    assert.equal(H.T.getState().agents[1].status, "done", label + " [4]: state remains at req #2");
    assert.equal(H.T.apiEtags.get("state"), '"st-r2"', label + " [4]: state ETag remains at req #2");
    assert.equal(H.T.getSup().workers[0].status, "done", label + " [4]: super remains at req #2");
    assert.equal(H.T.apiEtags.get("super"), '"sup-r2"', label + " [4]: super ETag remains at req #2");
  }

  // ─── 5. Cold boot(): slow /api/state settles AFTER connect() receives SSE "state" "done"
  {
    const H = makeHarness(label + "#5", src);
    const bootStateDef = makeDeferred();
    H.setFetch((url) => {
      if (url === "/api/session") return Promise.resolve(makeResponse({ ok: true }));
      if (url === "/api/super") return Promise.resolve(makeResponse(mkSuper("working", "working"), { etag: '"sup-boot"' }));
      if (url === "/api/state") return bootStateDef.promise;
      if (url === "/api/hubs") return Promise.resolve(makeResponse({ hubs: [] }));
      if (url.startsWith("/api/agent-plugins")) return Promise.resolve(makeResponse({ plugins: [] }));
      if (url.startsWith("/api/external") || url.startsWith("/api/history")) return Promise.resolve(makeResponse({ stream: "ls-a", revision: 1, sessions: [] }));
      if (url === "/api/identity") return Promise.resolve(makeResponse({ name: "Calico" }));
      if (url === "/api/super/notebook?artifacts=recent") return Promise.resolve(makeResponse({ tasks: [], files: [], timers: [] }));
      return Promise.resolve(makeResponse({ ok: true }));
    });

    const bootP = H.T.boot();
    await H.flushMicrotasks(24);
    // Advance past boot()'s 40ms stateP race so boot() opens SSE via connect().
    await H.advanceTimers(60);
    await H.flushMicrotasks(24);
    await bootP;

    assert.equal(H.esInstances.length, 1, label + " [5]: boot() opened SSE before slow stateP settled");
    const es = H.esInstances[0];
    es.emit("state", mkState("done"), '"st-boot-sse-done"');
    assert.equal(H.T.getState().agents[1].status, "done");
    assert.equal(H.T.apiEtags.get("state"), '"st-boot-sse-done"');

    // Now the pre-connect slow boot /api/state resolves with stale "working".
    bootStateDef.resolve(makeResponse(mkState("working"), { etag: '"st-boot-rest-stale"' }));
    await H.flushMicrotasks();

    assert.equal(H.T.getState().agents[1].status, "done", label + " [5]: late boot stateP must not overwrite SSE done");
    assert.equal(H.T.apiEtags.get("state"), '"st-boot-sse-done"', label + " [5]: state ETag stays at SSE done");
  }

  // ─── 6. Superseded EventSource and pre-showLogin() in-flight REST are rejected
  {
    const H = makeHarness(label + "#6", src);
    H.T.setBooted(true);
    H.T.connect();
    const es1 = H.esInstances[0];
    H.T.connect();
    const es2 = H.esInstances[1];

    es2.emit("super", mkSuper("done", "idle"), '"sup-es2"');
    es2.emit("state", mkState("done"), '"st-es2"');

    // Superseded es1 delivers stale frames.
    es1.emit("super", mkSuper("working", "working"), '"sup-es1-stale"');
    es1.emit("state", mkState("working"), '"st-es1-stale"');

    assert.equal(H.T.getSup().workers[0].status, "done", label + " [6]: stale EventSource super ignored");
    assert.equal(H.T.apiEtags.get("super"), '"sup-es2"', label + " [6]: stale EventSource cannot corrupt super ETag");
    assert.equal(H.T.getState().agents[1].status, "done", label + " [6]: stale EventSource state ignored");
    assert.equal(H.T.apiEtags.get("state"), '"st-es2"', label + " [6]: stale EventSource cannot corrupt state ETag");

    // In-flight REST started before showLogin() is dropped after showLogin().
    const stDef = makeDeferred();
    H.setFetch((url) => (url === "/api/state" ? stDef.promise : Promise.resolve(makeResponse({ ok: true }))));
    const preLoginP = H.T.api("/api/state", { etagKey: "state" });
    H.T.showLogin();
    assert.equal(H.T.apiEtags.has("state"), false, label + " [6]: showLogin clears state ETag");
    assert.equal(H.T.apiEtags.has("super"), false, label + " [6]: showLogin clears super ETag");
    stDef.resolve(makeResponse(mkState("working"), { etag: '"st-prelogin"' }));
    const preLoginRes = await preLoginP;
    assert.equal(H.T.setLocalState(preLoginRes), false, label + " [6]: pre-showLogin REST rejected");
    assert.equal(H.T.apiEtags.has("state"), false, label + " [6]: rejected pre-showLogin REST does not write ETag");
  }

  // ─── 7. Fresh REST started AFTER SSE commits atomically & reconnect carries matching ETag
  {
    const H = makeHarness(label + "#7", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es0 = H.esInstances[0];
    es0.emit("super", mkSuper("working", "working"), '"sup-sse-1"');
    es0.emit("state", mkState("working"), '"st-sse-1"');

    H.setFetch((url) => {
      if (url === "/api/super") return Promise.resolve(makeResponse(mkSuper("done", "idle"), { etag: '"sup-rest-2"' }));
      if (url === "/api/state") return Promise.resolve(makeResponse(mkState("done"), { etag: '"st-rest-2"' }));
      return Promise.resolve(makeResponse({ ok: true }));
    });
    H.fetchCalls.length = 0;
    await H.T.silentRevalidateOnResume("watchdog");

    const supCall = H.fetchCalls.find((c) => c.url === "/api/super");
    const stCall = H.fetchCalls.find((c) => c.url === "/api/state");
    assert.equal(supCall.headers["If-None-Match"], '"sup-sse-1"', label + " [7]: super REST sends SSE ETag");
    assert.equal(stCall.headers["If-None-Match"], '"st-sse-1"', label + " [7]: state REST sends SSE ETag");
    assert.equal(H.T.getSup().workers[0].status, "done", label + " [7]: fresh REST super applies");
    assert.equal(H.T.getState().agents[1].status, "done", label + " [7]: fresh REST state applies");
    assert.equal(H.T.apiEtags.get("super"), '"sup-rest-2"', label + " [7]: super ETag matches applied REST");
    assert.equal(H.T.apiEtags.get("state"), '"st-rest-2"', label + " [7]: state ETag matches applied REST");

    H.T.connect();
    const es1 = H.esInstances[1];
    const qs = new URLSearchParams(es1.url.split("?")[1] || "");
    assert.equal(qs.get("super_etag"), '"sup-rest-2"', label + " [7]: reconnect sends updated super_etag");
    // Versioned sessions: every connection starts from a full state, so no state_etag is sent.
    assert.equal(qs.get("sessions"), "1", label + " [7]: reconnect asks versioned sessions");
    assert.equal(qs.has("state_etag"), false, label + " [7]: reconnect never skips the full state baseline");
  }

  // ─── 8. Malformed SSE frame leaves ETag intact; accepted transport snapshot without ETag clears stale ETag
  {
    const H = makeHarness(label + "#8", src);
    H.T.setBooted(true);
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("done", "idle"), '"sup-good"');
    es.emit("state", mkState("done"), '"st-good"');

    // Malformed JSON frames must NOT overwrite apiEtags before JSON.parse/commit.
    es.emit("super", "{not-json", '"sup-bad"');
    es.emit("state", "{not-json", '"st-bad"');
    assert.equal(H.T.apiEtags.get("super"), '"sup-good"', label + " [8]: malformed SSE super must not mutate ETag");
    assert.equal(H.T.apiEtags.get("state"), '"st-good"', label + " [8]: malformed SSE state must not mutate ETag");

    // Accepted fresh REST without ETag clears stale ETag so state and ETag stay atomic.
    H.setFetch((url) => {
      if (url === "/api/state") return Promise.resolve(makeResponse(mkState("working", { revision: 3 }), { etag: "" }));
      return Promise.resolve(makeResponse({ ok: true }));
    });
    const freshNoEtag = await H.T.api("/api/state", { etagKey: "state" });
    assert.equal(H.T.setLocalState(freshNoEtag), true, label + " [8]: fresh REST without ETag commits");
    assert.equal(H.T.getState().agents[1].status, "working", label + " [8]: state updated to fresh payload");
    assert.equal(H.T.apiEtags.has("state"), false, label + " [8]: stale state ETag cleared when fresh transport omits ETag");
  }

  // ─── 9. state_delta on its exact base; older dropped; a gap or failed base reloads the state alone
  {
    const H = makeHarness(label + "#9", src);
    H.T.setBooted(true);
    H.T.connect();
    const es = H.esInstances[0];
    assert.equal(new URLSearchParams(es.url.split("?")[1] || "").get("sessions"), "1", label + " [9]: the page's stream asks versioned sessions");
    es.emit("super", mkSuper("working", "working"), '"sup-0"');
    es.emit("state", mkState("working"), '"st-1"');
    const [a1, a2] = mkState("working").agents;
    const meta = { ok: true, shells: [], machines: mkState("working").machines, todo: [] };
    const delta = (revision, base, upsert, remove, order) => ({ stream: "st-a", revision, base, upsert, remove, order, meta });
    es.emit("state_delta", delta(2, 1, [{ ...a2, status: "done" }], [], ["w1:p1", "w2:p1"]), '"st-2"');
    assert.deepEqual(H.T.getState().agents.map((a) => a.status), ["idle", "done"], label + " [9]: delta lands on its base");
    assert.equal(H.T.apiEtags.get("state"), '"st-2"', label + " [9]: with its full snapshot's ETag");

    const stateGets = () => H.fetchCalls.filter((c) => c.url === "/api/state");
    const reload = makeDeferred();
    H.setFetch((url) => (url === "/api/state" ? reload.promise : Promise.resolve(makeResponse({ ok: true }))));
    es.emit("state_delta", delta(2, 1, [], ["w2:p1"], ["w1:p1"]), '"st-2b"');
    assert.equal(stateGets().length, 0, label + " [9]: an older delta is dropped, nothing reloaded");
    es.emit("state_delta", delta(5, 4, [], ["w2:p1"], ["w1:p1"]), '"st-5"');
    es.emit("state_delta", "{not-json", '"st-x"');
    assert.equal(H.T.getState().agents.length, 2, label + " [9]: a gap leaves the state as it was");
    assert.equal(H.T.apiEtags.get("state"), '"st-2"', label + " [9]: and its ETag");
    assert.equal(stateGets().length, 1, label + " [9]: the state alone reloads, once");
    assert.equal(stateGets()[0].headers["X-Calico-Sessions"], "1", label + " [9]: versioned");
    assert.equal(H.esInstances.length, 1, label + " [9]: the stream, super with it, stays open");
    assert.equal(H.T.getSup().workers[0].status, "working", label + " [9]: super untouched");
    reload.resolve(makeResponse(mkState("done", { revision: 5, agents: [{ ...a1, actions: { read: true, send: "prompt" } }] }), { etag: '"st-5"' }));
    await H.flushMicrotasks();
    assert.equal(H.T.getState().agents.length, 1, label + " [9]: the reload lands");
    assert.equal(H.T.apiEtags.get("state"), '"st-5"');
    es.emit("state_delta", delta(6, 5, [{ ...a1, status: "working", actions: { read: true, send: "prompt" } }], [], ["w1:p1"]), '"st-6"');
    assert.equal(H.T.getState().agents[0].status, "working", label + " [9]: deltas follow on from the reload");

    // A failed list is no empty one: its members stay, reading only; no delta builds on it.
    es.emit("state", { ok: false, error: "herdr down", stream: "st-a", revision: 7, agents: [], shells: [], machines: meta.machines }, '"st-7"');
    const kept = H.T.getState().agents;
    assert.deepEqual([kept.length, kept[0].pane_id, kept[0].stale, JSON.stringify(kept[0].actions), H.T.getState().ok], [1, "w1:p1", true, '{"read":true}', false],
      label + " [9]: a failed list keeps the last members, read only");
    assert.equal(H.T.apiEtags.get("state"), '"st-7"');
    H.setFetch(() => Promise.resolve(makeResponse({ ok: true })));
    es.emit("state_delta", delta(8, 7, [], [], ["w1:p1"]), '"st-8"');
    assert.equal(H.T.getState().agents[0].stale, true, label + " [9]: no delta onto a failed list");
    assert.equal(stateGets().length, 2, label + " [9]: it reloads instead");
    es.emit("state", mkState("done", { revision: 8, agents: [] }), '"st-8"');
    assert.deepEqual([H.T.getState().agents.length, H.T.getState().ok], [0, true], label + " [9]: only a full list that holds clears");

    // A superseded stream's delta lands nowhere.
    H.T.connect();
    es.emit("state_delta", delta(9, 8, [a1], [], ["w1:p1"]), '"st-9"');
    assert.equal(H.T.getState().agents.length, 0, label + " [9]: superseded stream ignored");
    assert.equal(H.T.apiEtags.get("state"), '"st-8"');

    // A personal run has an id and no pane. It shares a snapshot and order with Herdr rows.
    const next = H.esInstances.at(-1), run = { backend: "codex", id: "local-s1", sid: "s1", binding: "b", kind: "codex", is_agent: true, status: "working" };
    next.emit("state", mkState("done", { revision: 9, agents: [a1, run] }), '"st-9"');
    assert.deepEqual(H.T.getState().agents.map((a) => a.pane_id), [a1.pane_id, run.id]);
    next.emit("state_delta", delta(10, 9, [{ ...run, status: "idle" }], [], [run.id, a1.pane_id]), '"st-10"');
    assert.deepEqual(H.T.getState().agents.map((a) => a.pane_id + "/" + a.status), ["local-s1/idle", "w1:p1/idle"]);
    next.emit("state_delta", delta(11, 10, [], [run.id], [a1.pane_id]), '"st-11"');
    assert.deepEqual(H.T.getState().agents.map((a) => a.pane_id), [a1.pane_id]);
    assert.equal(H.T.apiEtags.get("state"), '"st-11"');
    next.emit("state", mkState("done", { ok: false, revision: 12, agents: [{ ...run, actions: { read: true, send: "prompt" } }] }), '"st-12"');
    const [stale, native] = H.T.getState().agents;
    assert.deepEqual([stale.pane_id, stale.stale, native.pane_id, native.actions.send], [a1.pane_id, true, run.id, "prompt"],
      label + " [9]: Herdr failed but the new personal session is live");
  }

  // ─── 12. The slices a super event leaves out
  {
    const H = makeHarness(label + "#12", src);
    const at = label + " [12]: ";
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    const url = (e) => new URLSearchParams(e.url.split("?")[1] || "");
    assert.deepEqual([...url(es)], [["sessions", "1"], ["slices", "1"]], at + "the page asks for them");
    const wk = (name, status) => ({ name, kind: "codex", pane_id: name + ":p1", status, ended: false });
    const view = () => { const s = H.T.getSup(); return [s.workers.map((w) => w.name + "=" + w.status).join(), s.entries.map((e) => e.id).join(), s.pinned.map((p) => p.id).join(), s.topics.map((t) => t.root_id + "=" + (t.title || "")).join(), s.router.status]; };
    const kept = { pinned_unchanged: true, workers_unchanged: true, entries_unchanged: true, topics_unchanged: true, threads_unchanged: true, ended_worker_index_unchanged: true };
    const slim = (status, over = {}) => {
      const d = { router: { alive: true, status, pane_id: "w1:p1" }, pending: [], queued: 0, chat_revision: 5, ...kept, ...over };
      for (const k of Object.keys(over)) if (kept[k + "_unchanged"]) delete d[k + "_unchanged"];
      return d;
    };
    const whole = {
      router: { alive: true, status: "idle", pane_id: "w1:p1" }, pending: [], queued: 0, chat_revision: 5,
      workers: [wk("a", "working"), wk("b", "working")], entries: [{ id: "e1", role: "user", text: "hi" }, { id: "e2", role: "calico", text: "yo" }],
      pinned: [{ id: "e1" }], topics: [{ root_id: "e1", title: "T" }, { root_id: "e2", title: "U" }], threads: [], ended_worker_index: [],
    };
    es.emit("super", whole, '"v1"');
    es.emit("super", slim("working"), '"v2"');
    assert.deepEqual(view(), ["a=working,b=working", "e1,e2", "e1", "e1=T,e2=U", "working"], at + "left out stands");
    assert.deepEqual(Object.keys(H.T.getSup()).filter((k) => /_unchanged$|_patch$/.test(k)), [], at + "no mark is kept");

    // A GET answers meanwhile with what came and went again.
    H.setFetch((u) => Promise.resolve(u === "/api/super"
      ? makeResponse({ ...whole, workers: [wk("a", "blocked"), wk("c", "working")], entries: [...whole.entries, { id: "e3", role: "user", text: "x" }] }, { etag: '"g1"' }) : makeResponse({ ok: true })));
    H.T.applyLiveSuper(await H.T.api("/api/super", { etagKey: "super" }));
    assert.equal(view()[0], "a=blocked,c=working", at + "the GET lands");
    es.emit("super", slim("idle"), '"v3"');
    assert.deepEqual(view(), ["a=working,b=working", "e1,e2", "e1", "e1=T,e2=U", "idle"], at + "the stream's own lists, not the GET's");

    // An event out of order is dropped, yet the next builds on it; the same text again is news then.
    es.emit("super", slim("working", { chat_revision: 4, workers_patch: [wk("b", "blocked")], topics_patch: [{ root_id: "e2", title: "V" }], pinned: [] }), '"v4"');
    assert.equal(view()[0], "a=working,b=working", at + "an older revision is dropped");
    es.emit("super", slim("idle"), '"v5"');
    assert.deepEqual(view(), ["a=working,b=blocked", "e1,e2", "", "e1=T,e2=V", "idle"], at + "what it brought stands");

    // A row edited here before the Hub tells of it leaves the stream's list as it was.
    new Function("sup", "cleanTopicText", process.argv[2] + "const none = () => {}, stickyRenderedQuotes = new Map(), _topicScrollPos = new Map(), normalizeTopicKey = String, invalidateEntryCaches = none, tsLRUDel = none, syncReplyDraftTopic = none, invalidateCalicoThreadsMenu = none; let _topicInfoCache, _topicRenderKeyCache, _tsbUiSig; applyOptimisticTopicRenameLocal({ rootId: 'e1' }, 'U');")(H.T.getSup(), String);
    assert.equal(view()[3], "e1=U,e2=V", at + "renamed here");
    es.emit("super", slim("working"), '"v6"');
    assert.equal(view()[3], "e1=T,e2=V", at + "the Hub has not renamed it");

    // Opened anew by the browser or for a tab that joins: whole again, shorter lists included.
    es.emit("super", { ...whole, workers: [wk("z", "idle")], topics: undefined, pinned: [] }, '"v7"');
    es.emit("super", slim("dreaming"), '"v8"');
    assert.deepEqual(view(), ["z=idle", "e1,e2", "", "", "dreaming"], at + "builds on the new whole one");

    // A new stream vouches for the view the page took last, and starts from it.
    H.T.connect();
    assert.equal(url(H.esInstances[1]).get("super_etag"), '"v8"');
    es.emit("super", slim("late"), '"v9"');
    H.esInstances[1].emit("super", slim("idle"), '"v10"');
    assert.deepEqual(view(), ["z=idle", "e1,e2", "", "", "idle"], at + "builds on the view it vouched for");

    // Nothing to build on (its ETag is of a view the page no longer has): whole, then.
    H.T.apiEtags.set("super", '"other"');
    H.T.connect();
    assert.equal(url(H.esInstances[2]).has("super_etag"), false, at + "vouches for no view but the one it has");
    H.esInstances[2].emit("super", slim("x"), '"v11"');
    assert.equal(view()[4], "idle", at + "an event with a gap before it is not taken");
    assert.equal(H.esInstances.length, 4, at + "the stream opens anew");
    assert.equal(url(H.esInstances[3]).has("super_etag"), false);
  }

  // ─── 13. What the page guesses of a row (read, asked for a reply) gives way to the Hub's next event
  {
    const H = makeHarness(label + "#13", src);
    H.T.setBooted(true);
    H.T.setView("calico");
    H.T.connect();
    const es = H.esInstances[0];
    es.emit("super", mkSuper("done", "idle", [{ id: "e1", role: "user", text: "hi", silent_ack: true }]), '"v1"');
    es.emit("state", mkState("done"), '"st-1"');
    const rows = () => [H.T.getSup().workers[0].status, H.T.getSup().entries[0].silent_ack];
    H.setFetch((u) => Promise.resolve(u === "/api/seen" ? makeResponse({ error: "away" }, { status: 502 }) : makeResponse({ ok: true, state: "queued", already_active: true })));
    H.T.markPaneSeen("w2:p1");
    await H.T.handleAskReplyEntry("e1");
    assert.deepEqual(rows(), ["idle", false], label + " [13]: shown at once");
    const { workers, entries, pinned, topics, ended_worker_index, ...rest } = mkSuper("done", "working");
    es.emit("super", { ...rest, workers_unchanged: true, entries_unchanged: true, pinned_unchanged: true }, '"v2"');
    assert.deepEqual(rows(), ["done", true], label + " [13]: the Hub made nothing of either");
  }

  // ─── 10. This Hub's ended list: versioned, ordered, ETag with its data
  {
    const H = makeHarness(label + "#10", src);
    H.T.setBooted(true);
    const answers = [];
    H.setFetch((url) => {
      if (url !== "/api/history") return Promise.resolve(makeResponse({ ok: true }));
      answers.push(makeDeferred());
      return answers.at(-1).promise;
    });
    const row = (id) => ({ id, kind: "codex", session: "s-" + id, cwd: "/r", ended: "2026-12-11T00:00:00Z" });
    const ids = () => Array.from(H.T.getHist(), (h) => h.id);
    const ask = async (body, etag) => {
      const p = H.T.loadHistory({ force: true });
      await H.flushMicrotasks();
      answers.at(-1).resolve(makeResponse(body, { etag }));
      await p;
    };
    const p1 = H.T.loadHistory({ force: true });
    const p2 = H.T.loadHistory({ force: true });
    await H.flushMicrotasks();
    answers[1].resolve(makeResponse({ stream: "h-a", revision: 2, sessions: [row("b")] }, { etag: '"h-2"' }));
    await p2;
    assert.deepEqual([ids(), H.T.apiEtags.get("history")], [["b"], '"h-2"'], label + " [10]: lands with its ETag");
    answers[0].resolve(makeResponse({ stream: "h-a", revision: 3, sessions: [row("a")] }, { etag: '"h-3"' }));
    await p1;
    assert.deepEqual([ids(), H.T.apiEtags.get("history")], [["b"], '"h-2"'], label + " [10]: an overtaken answer lands nowhere");
    await ask({ stream: "h-a", revision: 1, sessions: [row("a")] }, '"h-1"');
    assert.deepEqual([ids(), H.T.apiEtags.get("history")], [["b"], '"h-2"'], label + " [10]: an older revision is dropped");
    await ask({ sessions: [row("c")] }, '"h-x"');
    assert.deepEqual([ids(), H.T.apiEtags.get("history")], [["b"], '"h-2"'], label + " [10]: unversioned: neither data nor ETag");
    await ask({ stream: "h-b", revision: 1, sessions: [row("d")] }, '"hb-1"');
    assert.deepEqual([ids(), H.T.apiEtags.get("history")], [["d"], '"hb-1"'], label + " [10]: another stream comes whole");
    assert.equal(H.fetchCalls.filter((c) => c.url === "/api/history").every((c) => c.headers["X-Calico-Sessions"] === "1"), true, label + " [10]: versioned requests");
    const p6 = H.T.loadHistory({ force: true });
    await H.flushMicrotasks();
    H.T.showLogin();
    answers.at(-1).resolve(makeResponse({ stream: "h-b", revision: 2, sessions: [row("e")] }, { etag: '"hb-2"' }));
    await p6;
    assert.deepEqual([ids(), H.T.apiEtags.has("history")], [[], false], label + " [10]: begun before sign-out, it lands nowhere");
  }

  // ─── 14. Session list deltas use the network base, including rows the sidebar filters out.
  {
    const H = makeHarness(label + "#14", src), T = H.T;
    T.setBooted(true);
    const row = id => ({ id, session: id, title: id, kind: "claude" });
    const response = (body, tag) => makeResponse({ stream: "s", ...body }, { etag: '"' + tag + '"' });
    const replies = [];
    H.setFetch(() => Promise.resolve(replies.shift()));
    replies.push(response({ revision: 1, sessions: [row("a"), row("b"), row("c")] }, "a"));
    await T.loadHistory();
    const [a, , c] = T.getHist();
    replies.push(response({ base: 1, revision: 2, patch: { sessions: [[2,1], row("d"), [0,1]] } }, "b"));
    await T.loadHistory();
    assert.equal(H.fetchCalls.at(-1).headers["X-Calico-Session-Delta"], "1");
    assert.deepEqual(Array.from(T.getHist(), x => x.id), ["c", "d", "a"]);
    assert.ok(T.getHist()[0] === c && T.getHist()[2] === a, "move and reuse untouched rows");
    assert.equal(T.apiEtags.get("history"), '"b"');

    const stale = makeDeferred();
    replies.push(stale.promise, makeResponse(null, { status: 304 }));
    const earlier = T.loadHistory({ force: true });
    await T.loadHistory({ force: true });
    stale.resolve(response({ stream: "old", revision: 1, sessions: [row("x")] }, "old"));
    await earlier;
    assert.equal(T.getHist()[0], c, "a later revalidation also supersedes an older response");

    // An impossible run is never partially applied. The retry asks for the full snapshot.
    replies.push(response({ base: 2, revision: 3, patch: { sessions: [row("x"), [2,2]] } }, "bad"), response({ stream: "new", revision: 1, sessions: [row("e")] }, "ok"));
    await T.loadHistory();
    assert.equal(H.fetchCalls.at(-2).headers["If-None-Match"], '"b"');
    assert.equal(H.fetchCalls.at(-1).headers["If-None-Match"], undefined);
    assert.deepEqual([T.getHist()[0].id, T.apiEtags.get("history")], ["e", '"ok"']);

    const side = "/api/super/project-sessions?sidebar=1";
    replies.push(response({ revision: 1, sessions: [{ ...row("worker"), worker: true }, row("a"), { ...row("b"), project: "old" }], archived: [], roots: [], pending: true }, "p"));
    await T.loadSessions();
    assert.equal(H.fetchCalls.at(-1).url, side);
    const original = T.projUI.sessions;
    assert.equal(original.length, 2);
    replies.push(makeResponse(null, { status: 304 }));
    await H.advanceTimers(3000);
    assert.equal(H.fetchCalls.at(-1).headers["If-None-Match"], '"p"');
    assert.equal(T.projUI.sessions, original, "304 keeps the existing projected list");
    replies.push(response({ base: 1, revision: 2, patch: { sessions: [[2,1]], archived: [{ ...row("a"), archived: true }], pending: false } }, "q"));
    await H.advanceTimers(3000);
    assert.equal(T.projUI.sessions[0], original[1], "pending poll continued and copied from before worker filtering");
    assert.equal(T.projUI.archived[0].id, "a");
    const n = H.fetchCalls.length;
    await H.advanceTimers(3000);
    assert.equal(H.fetchCalls.length, n, "talk times are complete");

    T.projSessionChanged(original[1], "new");
    assert.equal(T.projUI.sessions[0].project, "new");
    replies.push(makeResponse(null, { status: 304 }));
    await T.loadSessions();
    assert.equal(T.projUI.sessions[0].project, "old", "304 reconciles a local move undone in another tab");
    T.projUI.list = [];
    replies.push(makeResponse(null, { status: 304 }), makeResponse({ projects: [{ id: "old" }] }));
    await T.loadSessions();
    await H.flushMicrotasks();
    assert.equal(H.fetchCalls.at(-1).url, "/api/super/projects", "missing projects still reload when sessions are unchanged");
    assert.equal(T.projUI.list[0].id, "old");

    replies.push(makeResponse(null, { status: 304 }), makeResponse({ sessions: [row("b")], recorded: [row("past")] }));
    const opening = T.loadSessions();
    H.getEl("#projects-body").querySelector = () => null; // The projects index has no activity tab.
    T.setView("projects");
    await opening;
    assert.equal(T.projUI.sErr, "");
    assert.equal(H.fetchCalls.at(-1).url, "/api/super/project-sessions");
    assert.equal(T.projUI.recorded[0].id, "past", "route entry during a 304 still fetches activity");
    T.showLogin();
    assert.ok(!T.projUI.sBase && !T.apiEtags.has("sidebar"));
  }

  // ─── 11. A linked Hub away or failing keeps its rows read-only; linked again elsewhere, all of it goes
  {
    const H = makeHarness(label + "#11", src);
    H.T.setBooted(true);
    const hubB = { key: "b", name: "B", url: "http://b", token: "t" };
    let linked = [hubB];
    H.setFetch((url) => {
      if (url === "/api/hubs") return Promise.resolve(makeResponse({ hubs: linked }));
      if (url === "http://b/api/external") return Promise.resolve(makeResponse({ sessions: [{ id: "x1", kind: "claude", session: "s-x1", live: true, can_send: true }] }));
      return Promise.resolve(makeResponse({ ok: true }));
    });
    await H.T.loadHubs();
    const es = H.esInstances.find((e) => e.url.startsWith("http://b/api/events"));
    const pane = { pane_id: "p1", kind: "codex", is_agent: true, status: "working" };
    es.emit("state", { ok: true, agents: [pane], shells: [] });
    await H.flushMicrotasks(24);
    const theirs = () => H.T.getState().agents.find((a) => a.hub === "b");
    const acts = (o) => JSON.stringify(o?.actions);
    assert.deepEqual([theirs().pane_id, theirs().stale, H.T.getExt()[0]?.id, acts(H.T.getExt()[0])], ["p1!b", undefined, "x1!b", '{"read":true,"send":"external"}'],
      label + " [11]: its panes and list, once it answers");

    es.emit("state", { ok: false, error: "herdr down", agents: [], shells: [] });
    assert.deepEqual([theirs()?.pane_id, theirs()?.stale, acts(theirs())], ["p1!b", true, '{"read":true}'], label + " [11]: its list failing keeps its panes, read only");
    es.emit("state", { ok: true, agents: [pane], shells: [] });
    assert.equal(theirs().stale, undefined, label + " [11]: a list that holds again");

    es.onerror();
    await H.advanceTimers(8000);
    assert.deepEqual([theirs()?.stale, acts(theirs()), acts(H.T.getExt()[0])], [true, '{"read":true}', '{"read":true}'], label + " [11]: away: kept, reading only");
    H.fetchCalls.length = 0;
    await H.T.loadExternal();
    assert.equal(H.fetchCalls.some((c) => c.url.startsWith("http://b/")), false, label + " [11]: a Hub away is not asked");

    linked = [{ ...hubB, url: "http://b2" }];
    await H.T.loadHubs();
    es.emit("state", { ok: true, agents: [pane], shells: [] });
    assert.deepEqual([theirs(), H.T.getExt().length], [undefined, 0], label + " [11]: linked again elsewhere, all it listed goes and its old stream lands nowhere");
  }
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("OK: snapshot receiver race regression suite passed");
})().catch((err) => {
  console.error(err && err.stack ? err.stack : err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, "", script, appJSPath, cutJS(t, "17-topic-view.js", "  function applyOptimisticTopicRenameLocal(", "  function updateStageRenameFeedback("))
	if err != nil {
		t.Fatalf("snapshot receiver race node test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: snapshot receiver race regression suite passed") {
		t.Fatalf("unexpected node test output:\n%s", string(out))
	}
}
