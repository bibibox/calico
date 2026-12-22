package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreadPillReappearAfterSendRegressionsJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir := filepath.Join("..", "..")

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const rootDir = process.argv[1];
const bundle = require(path.join(rootDir, "scripts", "web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

function makeHarness(label, appSrc) {
  let fakeNow = Date.parse("2026-12-10T10:00:00.000Z");
  let nextTimerId = 1;
  const timers = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const storage = new Map([["calico.lang", JSON.stringify("zh")]]);
  const eventSources = [];
  const apiCalls = [];
  let docHidden = false;
  let docFocused = true;
  let serverLastRead = "";
  let saySeq = 500;
  let superRevalidateNotModified = false;
  let bottomPaddingPx = 28;
  let workingRowHeight = 64;
  let defaultRowHeight = 140;
  let rowHeightById = new Map();
  let layoutNodes = [];

  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => cs.forEach((c) => c && set.add(c)),
      remove: (...cs) => cs.forEach((c) => set.delete(c)),
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c);
        else set.delete(c);
        return on;
      },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    let _innerHTML = "";
    const el = {
      id,
      tagName,
      value: "",
      textContent: "",
      hidden: false,
      disabled: false,
      checked: false,
      open: false,
      className: "",
      title: "",
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      dataset: {},
      classList: makeClassList(),
      children: [],
      selectedOptions: [],
      options: [],
      _scrollTop: 0,
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) {
        const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
        el._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
      },
      scrollHeight: 600,
      clientHeight: 600,
      clientWidth: 1000,
      offsetWidth: 400,
      offsetHeight: 80,
      offsetParent: {},
      isConnected: true,
      _qs: {},
      _qsa: {},
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) { _innerHTML = String(v || ""); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const list = listeners.get(type);
        if (!list) return;
        const idx = list.indexOf(fn);
        if (idx >= 0) list.splice(idx, 1);
      },
      dispatch(type, ev = {}) {
        const e = {
          type,
          target: el,
          currentTarget: el,
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          composedPath: () => [el],
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      requestSubmit() { this.dispatch("submit", {}); },
      querySelector(sel) {
        if (typeof el._querySelector === "function") {
          const custom = el._querySelector(sel);
          if (custom !== undefined) return custom;
        }
        if (el._qs[sel]) return el._qs[sel];
        const child = makeEl(id + ":" + sel);
        el._qs[sel] = child;
        return child;
      },
      querySelectorAll(sel) {
        if (typeof el._querySelectorAll === "function") return el._querySelectorAll(sel);
        return el._qsa[sel] || [];
      },
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      removeAttribute(k) { attrs.delete(k); if (k === "title") el.title = ""; },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; },
      contains(n) { return n === el; },
      append() {},
      remove() {},
      after() {},
      focus() {},
      blur() {},
      click() { el.dispatch("click"); },
      scrollIntoView() {},
      scrollTo(opts) {
        const top = typeof opts === "object" ? opts.top : opts;
        el.scrollTop = top;
        return Promise.resolve();
      },
      getBoundingClientRect() {
        if (typeof el._getRect === "function") return el._getRect();
        return { top: 0, bottom: el.clientHeight || 600, left: 0, right: 800, width: 800, height: el.clientHeight || 600 };
      },
    };
    for (const k of ["parentNode", "parentElement"]) {
      Object.defineProperty(el, k, { value: null, writable: true, enumerable: false, configurable: true });
    }
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }

  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#super-jump")._qs["#super-jump-badge"] = getEl("#super-jump-badge");
  getEl("#super-jump").hidden = true;
  getEl("#super-jump-badge").hidden = true;
  getEl("#login").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#file-view").hidden = true;

  const threadBox = getEl("#super-thread");
  const scroller = threadBox.parentElement;
  const workingEl = getEl("#super-working");
  workingEl.hidden = true;
  scroller.clientHeight = 600;
  scroller.clientWidth = 1000;
  scroller._getRect = () => ({
    top: 0,
    bottom: scroller.clientHeight,
    left: 0,
    right: scroller.clientWidth,
    width: scroller.clientWidth,
    height: scroller.clientHeight,
  });

  let lastThreadEndY = 0;
  function recomputeScrollHeight() {
    const wkExtra = workingEl.hidden ? 0 : workingRowHeight;
    scroller.scrollHeight = Math.max(scroller.clientHeight, lastThreadEndY + bottomPaddingPx + wkExtra);
  }
  let _wkHidden = true;
  Object.defineProperty(workingEl, "hidden", {
    get() { return _wkHidden; },
    set(v) { _wkHidden = !!v; recomputeScrollHeight(); },
  });

  function rebuildLayout(html) {
    layoutNodes = [];
    const tokenRe = /(<div class="unread-sep" id="unread-sep"[^>]*>)|data-id="(e\d+|_p\d+)"/g;
    let m;
    let y = 24;
    while ((m = tokenRe.exec(html)) !== null) {
      if (m[1]) {
        layoutNodes.push({ id: "__sep__", isSep: true, y, h: 24 });
        y += 36;
      } else {
        const id = m[2];
        const h = rowHeightById.has(id) ? rowHeightById.get(id) : defaultRowHeight;
        layoutNodes.push({ id, isSep: false, y, h });
        y += h + 16;
      }
    }
    lastThreadEndY = y;
    recomputeScrollHeight();
  }

  let _threadHtml = "";
  Object.defineProperty(threadBox, "innerHTML", {
    get() { return _threadHtml; },
    set(v) { _threadHtml = String(v || ""); rebuildLayout(_threadHtml); },
  });

  const wrapLayoutNode = (n) => {
    const el = makeEl(n.id);
    el.dataset = n.isSep ? {} : { id: n.id };
    el._getRect = () => ({
      top: n.y - scroller.scrollTop,
      bottom: n.y + n.h - scroller.scrollTop,
      left: 0,
      right: 720,
      width: 720,
      height: n.h,
    });
    el.closest = () => el;
    return el;
  };
  threadBox._querySelector = (sel) => {
    if (sel === "#unread-sep") {
      const n = layoutNodes.find((x) => x.isSep);
      return n ? wrapLayoutNode(n) : null;
    }
    const m = /data-id="([^"]+)"/.exec(sel);
    if (m) {
      const id = m[1].replace(/\\/g, "");
      const n = layoutNodes.find((x) => !x.isSep && x.id === id);
      return n ? wrapLayoutNode(n) : null;
    }
    return undefined;
  };
  threadBox._querySelectorAll = (sel) => {
    if (sel.includes(".msg[data-id]")) {
      return layoutNodes.filter((x) => !x.isSep).map(wrapLayoutNode);
    }
    return [];
  };

  class FakeES {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = FakeES.OPEN;
      this._listeners = new Map();
      this.onopen = null;
      this.onerror = null;
      eventSources.push(this);
    }
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    }
    emit(type, ev = {}) {
      for (const fn of [...(this._listeners.get(type) || [])]) fn(ev);
    }
    close() {
      this.readyState = FakeES.CLOSED;
    }
  }

  const RealDate = Date;
  class FakeDate extends RealDate {
    constructor(...args) { super(...(args.length ? args : [fakeNow])); }
    static now() { return fakeNow; }
  }

  function fakeSetTimeout(fn, ms = 0, ...args) {
    const id = nextTimerId++;
    timers.set(id, { id, at: fakeNow + Math.max(0, Number(ms) || 0), fn, args });
    return id;
  }
  function fakeClearTimeout(id) { timers.delete(id); }

  async function flushMicrotasks(rounds = 8) {
    for (let i = 0; i < rounds; i++) await new Promise((r) => setImmediate(r));
  }
  async function advanceTimers(ms) {
    const target = fakeNow + Math.max(0, Number(ms) || 0);
    await flushMicrotasks();
    while (true) {
      let next = null;
      for (const t of timers.values()) {
        if (t.at <= target && (!next || t.at < next.at || (t.at === next.at && t.id < next.id))) {
          next = t;
        }
      }
      if (!next) break;
      timers.delete(next.id);
      fakeNow = next.at;
      if (typeof next.fn === "function") next.fn(...next.args);
      await flushMicrotasks();
    }
    fakeNow = target;
    await flushMicrotasks();
  }

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    get hidden() { return docHidden; },
    hasFocus: () => !docHidden && docFocused,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (typeof sel === "string" && sel.includes('data-id="')) {
        return threadBox._querySelector(sel) || null;
      }
      return getEl(sel);
    },
    querySelectorAll: () => [],
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const list = docListeners.get(type);
      if (!list) return;
      const idx = list.indexOf(fn);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatch(type, ev = {}) {
      const e = { type, target: getEl("#super-input"), ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    },
  };

  const okJSON = (data, headers = {}) => ({
    ok: true,
    status: 200,
    statusText: "OK",
    headers: { get: (k) => headers[String(k || "").toLowerCase()] || null },
    json: async () => data,
    text: async () => JSON.stringify(data),
  });

  const ctx = vm.createContext({
    console,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 1,
    clearInterval() {},
    queueMicrotask,
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; },
    cancelAnimationFrame() {},
    Map, Set, Date: FakeDate, Math, JSON, RegExp, Array, Object, Promise, Error, Number, String, Boolean, Intl,
    URL, URLSearchParams, Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    EventSource: FakeES,
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    document: doc,
    CSS: { escape: (s) => String(s), supports: () => true },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    crypto: { randomUUID: () => "u-fix-" + (++saySeq) },
    navigator: { userAgent: "Chrome", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", hostname: "127.0.0.1" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {}, back() {} },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    performance: { now: () => fakeNow },
    innerWidth: 1440,
    innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent(ev) {
      for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev);
    },
    fetch: async (url, init = {}) => {
      const u = String(url);
      const body = init.body ? JSON.parse(init.body) : null;
      apiCalls.push({ url: u, method: init.method || "GET", body });
      if (u === "/api/super" && superRevalidateNotModified) {
        return { ok: false, status: 304, statusText: "Not Modified", headers: { get: () => null }, json: async () => ({}), text: async () => "" };
      }
      if (u === "/api/state" && superRevalidateNotModified) {
        return { ok: false, status: 304, statusText: "Not Modified", headers: { get: () => null }, json: async () => ({}), text: async () => "" };
      }
      if (u === "/api/chat/read") {
        const id = body?.entry_id || body?.last_read_entry_id || "";
        const n = parseInt(String(id).replace(/^e/, ""), 10) || 0;
        const curN = parseInt(String(serverLastRead).replace(/^e/, ""), 10) || 0;
        if (n > curN) serverLastRead = id;
        return okJSON({ ok: true, last_read_entry_id: serverLastRead, changed: n > curN });
      }
      if (u === "/api/super/say") {
        const id = "e" + (++saySeq);
        return okJSON({ ok: true, entry: id, trigger: "t" + saySeq });
      }
      if (u === "/api/super") {
        return okJSON({ router: { status: "idle", alive: true }, entries: [], workers: [], pending: [], pinned: [], last_read_entry_id: serverLastRead });
      }
      if (u === "/api/state") {
        return okJSON({ ok: true, stream: "st-a", revision: 1 + (parseInt(String(serverLastRead).replace(/^e/, ""), 10) || 0), agents: [], shells: [], machines: [], last_read_entry_id: serverLastRead });
      }
      return okJSON({ ok: true });
    },
  });
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": expected boot marker");
  const hook = [
    "  globalThis.__T = {",
    "    connect, renderSuper, applyLiveSuper, sendSuper, computeUnreadInfo, updateSuperJump,",
    "    maybeScheduleReadAtBottom, maybeAdvanceReadByScroll, isLastUnreadBottomVisible, isCalicoInVisibleTailReadZone,",
    "    noteUserActive, clearUserActive, isUserRecentlyActive,",
    "    setView: (v) => { view = v; },",
    "    setBooted: (v) => { booted = !!v; cachePreAuth = false; liveSuperSynced = true; },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setCalicoScrollDir: (d) => { calicoScrollDir = d; },",
    "    clearProgScroll: () => { programmaticScrollUntil = 0; },",
    "    getState: () => ({",
    "      readCursorId,",
    "      serverReadCursorId,",
    "      sessionUnreadMarkerId,",
    "      skippedUnreadReturn,",
    "      pendingResumeAnchor,",
    "      pendingUnreadAnchorOnVisible,",
    "      pendingReadDeferCursor,",
    "      pendingReadSyncId,",
    "      unreadAnchorApplied,",
    "    }),",
    "    reset: (srv = '') => {",
    "      older = []; anchorWin = null;",
    "      sup = { router: { status: 'idle', alive: true }, entries: [], workers: [], pending: [], pinned: [] };",
    "      pendingSays.length = 0;",
    "      readCursorId = srv; serverReadCursorId = srv;",
    "      sessionUnreadMarkerId = ''; preservedUpdateUnreadMarkerId = '';",
    "      skippedUnreadReturn = null;",
    "      pendingResumeAnchor = false; pendingUnreadAnchorOnVisible = false;",
    "      unreadAnchorApplied = false; activeCalicoRestore = null;",
    "      calicoScrollDir = 0; calicoLastST = 0; programmaticScrollUntil = 0; olderGuardUntil = 0;",
    "      cancelInitialAnchor(); cancelActiveJump(); clearScrollReadTimer(); cancelPendingChatRead();",
    "      invalidateEntryCaches();",
    "      if (srv) localStorage.setItem('calico.chatReadEntryId', JSON.stringify(srv));",
    "      else localStorage.removeItem('calico.chatReadEntryId');",
    "    },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInContext(appSrc.replace(marker, hook), ctx, { filename: label });

  const mkEntry = (n, role, text, extra = {}) => ({
    id: "e" + n,
    role,
    thread: "chat:main",
    text,
    at: new FakeDate(fakeNow - (60 - n) * 60000).toISOString(),
    ...extra,
  });

  return {
    T: ctx.__T,
    doc,
    ctx,
    getEl,
    threadBox,
    scroller,
    workingEl,
    eventSources,
    apiCalls,
    mkEntry,
    advanceTimers,
    flushMicrotasks,
    getLayoutNode: (id) => layoutNodes.find((x) => !x.isSep && x.id === id) || null,
    getServerLastRead: () => serverLastRead,
    setServerLastRead: (id) => { serverLastRead = id; },
    setHidden: (v) => { docHidden = !!v; doc.dispatch("visibilitychange"); },
    setFocused: (v) => { docFocused = !!v; ctx.dispatchEvent({ type: docFocused ? "focus" : "blur" }); },
    setBottomPadding: (px) => { bottomPaddingPx = px; recomputeScrollHeight(); },
    setWorkingHeight: (px) => { workingRowHeight = px; recomputeScrollHeight(); },
    setDefaultRowHeight: (px) => { defaultRowHeight = px; },
    setRowHeight: (id, px) => { rowHeightById.set(id, px); },
    clearRowHeights: () => { rowHeightById.clear(); },
    setSuperRevalidateNotModified: (v) => { superRevalidateNotModified = !!v; },
    getSaySeq: () => saySeq,
    chatReadCalls: () => apiCalls.filter((c) => c.url === "/api/chat/read"),
  };
}

async function runSuite(label, appSrc) {
  const H = makeHarness(label, appSrc);
  const { T, doc, getEl, scroller, mkEntry } = H;
  T.setBooted(true);
  T.setView("calico");

  // ── 1) Healthy SSE hide 1.5s-60s -> return -> click/type must NOT leak pendingResumeAnchor & must clear unread ──
  {
    H.clearRowHeights();
    H.setDefaultRowHeight(100);
    H.setBottomPadding(28);
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    const base4 = [
      mkEntry(1, "user", "hi"),
      mkEntry(2, "calico", "hello"),
      mkEntry(3, "user", "status?"),
      mkEntry(4, "calico", "all green"),
    ];
    T.setSup({ router: { status: "idle", alive: true }, entries: base4, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });
    T.connect();
    assert.equal(H.eventSources.length, 1, label + " [1]: initial SSE opened");
    const es0 = H.eventSources[0];

    // Switch tab away for 12s (within 1.5s-60s) while SSE remains healthy and delivers e5.
    H.setHidden(true);
    await H.advanceTimers(12000);
    es0.emit("ping");
    const withE5 = [...base4, mkEntry(5, "calico", "finished the check")];
    es0.emit("super", {
      data: JSON.stringify({ router: { status: "idle", alive: true }, entries: withE5, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" }),
      lastEventId: 'W/"sup-e5"',
    });
    assert.equal(T.getState().readCursorId, "e4", label + " [1]: hidden tab must not auto-mark e5 read");
    assert.equal(T.getState().pendingUnreadAnchorOnVisible, true, label + " [1]: hidden tab arms pendingUnreadAnchorOnVisible");

    // Return to tab with healthy SSE -> must NOT recycle SSE and must NOT leak pendingResumeAnchor!
    H.setHidden(false);
    assert.equal(H.eventSources.length, 1, label + " [1]: healthy SSE reused on 12s resume");
    assert.equal(T.getState().pendingResumeAnchor, false, label + " [1]: healthy SSE resume must NOT leak pendingResumeAnchor=true");
    assert.equal(T.getState().readCursorId, "e4", label + " [1]: before real user interaction, e5 stays unread");
    assert.equal(H.chatReadCalls().length, 0, label + " [1]: no /api/chat/read before user interaction");

    // User clicks composer input & types -> resumePassiveReadOnUserInteract() runs unblocked and clears e5 after 450ms.
    doc.dispatch("pointerdown");
    doc.dispatch("keydown", { key: "a" });
    assert.equal(T.getState().pendingReadDeferCursor, true, label + " [1]: pointerdown/keydown schedules deferred bottom read");
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e5", label + " [1]: readCursorId advances to e5 after user interaction");
    assert.equal(H.getServerLastRead(), "e5", label + " [1]: server read cursor persists e5");
    assert.equal(T.computeUnreadInfo().count, 0, label + " [1]: unread count drops to 0");
    assert.equal(getEl("#super-jump").hidden, true, label + " [1]: jump button stays hidden");

    // 1b) Hidden >= 60s with HTTP 304 Not Modified (and matching super_etag skipping SSE push) must clear pendingResumeAnchor too.
    const withE6 = [...withE5, mkEntry(6, "calico", "second short update")];
    H.setFocused(false);
    es0.emit("super", {
      data: JSON.stringify({ router: { status: "idle", alive: true }, entries: withE6, workers: [], pending: [], pinned: [], last_read_entry_id: "e5" }),
      lastEventId: 'W/"sup-e6"',
    });
    assert.equal(T.getState().readCursorId, "e5", label + " [1b]: unfocused arrival keeps e6 unread");
    H.setHidden(true);
    await H.advanceTimers(65000);
    H.setSuperRevalidateNotModified(true);
    H.setFocused(true);
    H.setHidden(false);
    // Reconnect was required (>=60s), so pendingResumeAnchor armed synchronously, then cleared once 304 settles!
    assert.equal(H.eventSources.length, 2, label + " [1b]: >=60s hide recycles SSE");
    await H.flushMicrotasks(12);
    assert.equal(T.getState().pendingResumeAnchor, false, label + " [1b]: HTTP 304 silentRevalidateOnResume clears pendingResumeAnchor");
    H.setSuperRevalidateNotModified(false);
    doc.dispatch("pointerdown");
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e6", label + " [1b]: clicking after >=60s 304 resume clears e6");
    assert.equal(H.getServerLastRead(), "e6", label + " [1b]: server cursor persists e6");

    // 1c) Unhealthy SSE on hide/show STILL arms pendingResumeAnchor and reanchors overflowing unreads.
    const es1 = H.eventSources[1];
    es1.close();
    H.setHidden(true);
    await H.advanceTimers(4000);
    H.setHidden(false);
    assert.equal(T.getState().pendingResumeAnchor, true, label + " [1c]: unhealthy SSE resume still arms pendingResumeAnchor");
    const overflow = [...withE6];
    for (let i = 7; i <= 14; i++) overflow.push(mkEntry(i, "calico", "overflow unread " + i));
    H.apiCalls.length = 0;
    T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: overflow, workers: [], pending: [], pinned: [], last_read_entry_id: "e6" });
    await H.advanceTimers(500);
    assert.equal(T.getState().pendingResumeAnchor, false, label + " [1c]: applyLiveSuper consumes pendingResumeAnchor");
    assert.equal(T.getState().sessionUnreadMarkerId, "e7", label + " [1c]: overflowing resume batch anchors at e7");
    assert.equal(T.getState().readCursorId, "e6", label + " [1c]: overflowing resume batch stays unread");
  }

  // ── 2) 37-120px bottom deadzone with last Calico reply bottom visible ──
  {
    // 2a) Sending a new message + receiving new Calico reply from 37-120px deadzone must NEVER pop up "回到未读（2 条）",
    // even when appending user bubble + #super-working pushes the old reply above viewport top!
    H.clearRowHeights();
    H.setDefaultRowHeight(140);
    H.setRowHeight("e5", 420); // Fits in single 600px viewport before send (#super-jump hidden in deadzone), yet appending user bubble (140px) + #super-working (64px) pushes e5 top < 0!
    H.setBottomPadding(110);   // Creates realistic bottom breathing space so dist=72px still keeps e5 bottom inside viewport.
    H.setWorkingHeight(64);
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.noteUserActive();

    const deadzoneEntries = [
      mkEntry(1, "user", "q1"),
      mkEntry(2, "calico", "a1"),
      mkEntry(3, "user", "q2"),
      mkEntry(4, "calico", "a2"),
      mkEntry(5, "calico", "long final reply already completely read"),
    ];
    T.setSup({ router: { status: "idle", alive: true }, entries: deadzoneEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });

    // Position scroller at dist = 72px (inside 37-120px jump-hidden deadzone), with e5's bottom edge completely visible inside viewport.
    const maxTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    scroller.scrollTop = maxTop - 72;
    T.clearProgScroll();
    const distBefore = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    assert.equal(distBefore, 72, label + " [2a]: precondition dist is inside 37-120px deadzone");
    const e5Node = H.getLayoutNode("e5");
    const e5RectBottom = (e5Node.y + e5Node.h) - scroller.scrollTop;
    assert.ok(e5RectBottom <= scroller.clientHeight, label + " [2a]: precondition e5 bottom (" + e5RectBottom + ") is visible inside viewport (" + scroller.clientHeight + ")");
    T.updateSuperJump();
    assert.equal(getEl("#super-jump").hidden, true, label + " [2a]: precondition #super-jump is hidden in deadzone");

    // User immediately sends a new message from composer -> appends user bubble + #super-working.
    getEl("#super-input").value = "继续下一步吧";
    getEl("#super-composer").requestSubmit();
    await H.advanceTimers(40);
    const sentId = "e" + H.getSaySeq();

    // Verify e5 WAS pushed off the top of the viewport after send (proving the pre-send fix prevented the old post-send deadlock).
    const e5After = H.getLayoutNode("e5");
    assert.ok(e5After.y - scroller.scrollTop < 0, label + " [2a]: e5 top pushed above viewport by user bubble + #super-working");
    assert.equal(T.getState().skippedUnreadReturn, null, label + " [2a]: deadzone send with visible tail must NOT arm skippedUnreadReturn");
    assert.equal(getEl("#super-jump").hidden, true, label + " [2a]: #super-jump stays hidden after send");
    assert.equal(H.getServerLastRead(), sentId, label + " [2a]: send commits read cursor through new user entry");

    // Calico sends a new reply via SSE -> must NEVER show "回到未读（2 条）"!
    const replyId = "e" + (H.getSaySeq() + 1);
    const afterReply = [
      ...deadzoneEntries,
      mkEntry(parseInt(sentId.slice(1), 10), "user", "继续下一步吧"),
      mkEntry(parseInt(replyId.slice(1), 10), "calico", "收到，马上处理。"),
    ];
    T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: afterReply, workers: [], pending: [], pinned: [], last_read_entry_id: sentId });
    await H.advanceTimers(500);
    assert.equal(T.getState().skippedUnreadReturn, null, label + " [2a]: new reply keeps skippedUnreadReturn null");
    assert.equal(getEl("#super-jump").hidden, true, label + " [2a]: new reply must NOT pop up 回到未读（2 条）");
    assert.notEqual(getEl("#super-jump").dataset.stage, "unread-return", label + " [2a]: stage must not enter unread-return");
    assert.equal(T.getState().readCursorId, replyId, label + " [2a]: readCursorId cleanly advances to new reply");
    assert.equal(H.getServerLastRead(), replyId, label + " [2a]: serverLastRead cleanly persists new reply");

    // 2b) Fix 3: maybeAdvanceReadByScroll & resumePassiveReadOnUserInteract clear 37-120px visible-tail deadzone,
    // while strictly preserving upward-scroll, idle/blur, and clipped-bottom guardrails.
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.clearUserActive();
    T.setSup({ router: { status: "idle", alive: true }, entries: deadzoneEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });
    await H.advanceTimers(2000); // expire initial unread-auto anchor window while idle
    assert.equal(T.getState().readCursorId, "e4", label + " [2b]: idle during initial anchor must stay unread");
    const maxTop2b = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    scroller.scrollTop = maxTop2b - 72;
    T.clearProgScroll();

    // Upward scroll into deadzone must NOT advance read cursor.
    scroller.dispatch("wheel", { deltaY: -40 });
    T.setCalicoScrollDir(-1);
    T.maybeAdvanceReadByScroll();
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e4", label + " [2b]: upward scroll in deadzone must not advance readCursorId");

    // Downward scroll into deadzone with e5 bottom fully visible advances readCursorId!
    scroller.dispatch("wheel", { deltaY: 40 });
    T.setCalicoScrollDir(1);
    T.maybeAdvanceReadByScroll();
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e5", label + " [2b]: downward scroll into 37-120px deadzone with visible tail advances readCursorId");
    assert.equal(H.getServerLastRead(), "e5", label + " [2b]: server read cursor persists e5");

    // Active interaction (resumePassiveReadOnUserInteract) in deadzone: idle blocks, active click advances after 450ms, blur cancels!
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.clearUserActive();
    T.setSup({ router: { status: "idle", alive: true }, entries: deadzoneEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });
    await H.advanceTimers(2000);
    scroller.scrollTop = maxTop2b - 72;
    T.clearProgScroll();
    await H.advanceTimers(1000);
    assert.equal(T.getState().readCursorId, "e4", label + " [2b]: idle in deadzone must NOT auto-mark read");

    // Click while focused -> arms deferred read -> blur before 450ms cancels!
    doc.dispatch("pointerdown");
    assert.equal(T.getState().pendingReadDeferCursor, true, label + " [2b]: interaction in deadzone arms deferred read");
    await H.advanceTimers(150);
    H.setFocused(false);
    await H.advanceTimers(600);
    assert.equal(T.getState().readCursorId, "e4", label + " [2b]: blur before 450ms cancels deadzone deferred read");

    // Refocus + interact and stay focused -> advances e5 after 450ms!
    H.setFocused(true);
    doc.dispatch("keydown", { key: "x" });
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e5", label + " [2b]: active interaction in deadzone advances readCursorId after 450ms");
    assert.equal(H.getServerLastRead(), "e5", label + " [2b]: server persists e5 after deadzone active interaction");

    // Guardrail: when e5 bottom is clipped 20px below viewport bottom at dist=72px, neither scroll nor interaction advances!
    H.setBottomPadding(36); // now at dist=72px, e5 bottom is ~20px below viewport bottom!
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.clearUserActive();
    T.setSup({ router: { status: "idle", alive: true }, entries: deadzoneEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });
    await H.advanceTimers(2000);
    const maxTopClip = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
    scroller.scrollTop = maxTopClip - 72;
    T.clearProgScroll();
    const e5Clip = H.getLayoutNode("e5");
    assert.ok((e5Clip.y + e5Clip.h) - scroller.scrollTop > scroller.clientHeight + 8, label + " [2b]: precondition e5 bottom clipped >8px below viewport");
    T.setCalicoScrollDir(1);
    T.maybeAdvanceReadByScroll();
    T.clearUserActive();
    doc.dispatch("pointerdown");
    await H.advanceTimers(500);
    assert.equal(T.getState().readCursorId, "e4", label + " [2b]: clipped last unread bottom must NOT advance in deadzone");
  }

  // ── 3) Guardrail: genuinely off-bottom with unread below viewport MUST preserve「回到未读」button ──
  {
    H.clearRowHeights();
    H.setDefaultRowHeight(140);
    H.setBottomPadding(28);
    H.setWorkingHeight(64);
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.noteUserActive();

    const manyEntries = [
      mkEntry(1, "user", "u1"),
      mkEntry(2, "calico", "c2"),
      mkEntry(3, "user", "u3"),
      mkEntry(4, "calico", "c4"),
      mkEntry(5, "calico", "unread 1"),
      mkEntry(6, "calico", "unread 2"),
      mkEntry(7, "calico", "unread 3"),
      mkEntry(8, "calico", "unread 4"),
      mkEntry(9, "calico", "unread 5"),
      mkEntry(10, "calico", "unread 6"),
    ];
    T.setSup({ router: { status: "idle", alive: true }, entries: manyEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });

    // User is scrolled up near e2 while e5..e10 are unread below viewport.
    scroller.scrollTop = 0;
    T.clearProgScroll();
    getEl("#super-input").value = "先帮我查一下日志";
    getEl("#super-composer").requestSubmit();
    await H.advanceTimers(40);

    assert.ok(T.getState().skippedUnreadReturn, label + " [3a]: off-bottom send with unread below must arm skippedUnreadReturn");
    assert.equal(T.getState().readCursorId, "e4", label + " [3a]: off-bottom send must preserve readCursorId e4");
    assert.equal(H.getServerLastRead(), "e4", label + " [3a]: off-bottom send must NOT advance server read cursor");
    assert.equal(getEl("#super-jump").hidden, false, label + " [3a]: #super-jump must remain visible");
    assert.equal(getEl("#super-jump").dataset.stage, "unread-return", label + " [3a]: #super-jump enters unread-return stage");
    assert.equal(getEl("#super-jump-badge").textContent, "回到未读（6 条）", label + " [3a]: pill shows 回到未读（6 条）");

    // Subsequent Calico reply increments unread-return count 6 -> 7 while keeping pill visible.
    const sentId = "e" + H.getSaySeq();
    const replyId = "e" + (H.getSaySeq() + 1);
    const withFollow = [
      ...manyEntries,
      mkEntry(parseInt(sentId.slice(1), 10), "user", "先帮我查一下日志"),
      mkEntry(parseInt(replyId.slice(1), 10), "calico", "好的，正在查日志。"),
    ];
    T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: withFollow, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    await H.advanceTimers(500);
    assert.equal(getEl("#super-jump").dataset.stage, "unread-return", label + " [3a]: pill stays in unread-return after follow-up reply");
    assert.equal(getEl("#super-jump-badge").textContent, "回到未读（7 条）", label + " [3a]: pill count increments 6 -> 7");

    // 3b) Single tall unread whose bottom edge is still below viewport -> sending must STILL show「回到未读（1 条）」!
    H.clearRowHeights();
    H.setDefaultRowHeight(140);
    H.setRowHeight("e5", 900);
    H.setBottomPadding(28);
    H.setServerLastRead("e4");
    H.apiCalls.length = 0;
    T.reset("e4");
    T.noteUserActive();
    const singleTall = [
      mkEntry(1, "user", "u1"),
      mkEntry(2, "calico", "c2"),
      mkEntry(3, "user", "u3"),
      mkEntry(4, "calico", "c4"),
      mkEntry(5, "calico", "very long unread reply whose bottom is below fold"),
    ];
    T.setSup({ router: { status: "idle", alive: true }, entries: singleTall, workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
    T.renderSuper({ force: true, unreadAnchor: true });
    const e5Tall = H.getLayoutNode("e5");
    scroller.scrollTop = Math.max(0, e5Tall.y - 14); // viewing top of e5; bottom of e5 is ~300px below viewport
    T.clearProgScroll();
    assert.ok((e5Tall.y + e5Tall.h) - scroller.scrollTop > scroller.clientHeight + 8, label + " [3b]: precondition tall e5 bottom is far below viewport");

    getEl("#super-input").value = "顺便问一句";
    getEl("#super-composer").requestSubmit();
    await H.advanceTimers(40);
    assert.ok(T.getState().skippedUnreadReturn, label + " [3b]: single tall unread with bottom below fold must arm skippedUnreadReturn");
    assert.equal(H.getServerLastRead(), "e4", label + " [3b]: must NOT swallow unfinished tall unread");
    assert.equal(getEl("#super-jump").hidden, false, label + " [3b]: #super-jump must show");
    assert.equal(getEl("#super-jump").dataset.stage, "unread-return", label + " [3b]: enters unread-return stage");
    assert.equal(getEl("#super-jump-badge").textContent, "回到未读（1 条）", label + " [3b]: pill shows 回到未读（1 条）");
  }
}

(async () => {
  {
    const tgt = { label: "web/app.js", src: bundle.readWebAppJS(rootDir) };
    await runSuite(tgt.label, tgt.src);
  }
  console.log("OK: unread pill reappear after send regressions passed (web/app.js)");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runNodeScript(t, script, rootDir)
	if err != nil {
		t.Fatalf("unread pill reappear after send regression test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: unread pill reappear after send regressions passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
