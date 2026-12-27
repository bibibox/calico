package calico

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEmitHumanFeishuGroupDoesNotClearMainUnread(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := initState(db, dir, defaultSettings)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	st.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "start", At: now.Add(-4 * time.Minute)},
		{ID: "e2", Role: "calico", Thread: mainThread, Text: "read baseline", At: now.Add(-3 * time.Minute)},
		{ID: "e3", Role: "calico", Thread: mainThread, Text: "pick an option", Options: []string{"Option A", "Option B"}, At: now.Add(-2 * time.Minute)},
		{ID: "e4", Role: "calico", Thread: mainThread, Text: "unread follow-up", At: now.Add(-1 * time.Minute)},
	}
	st.Seq = 4
	st.LastReadEntryID = "e2"

	sec, _ := openSecretStore(dir)
	sp := &Super{db: db, st: st, subs: map[chan struct{}]bool{}}
	mgr := newIntegrationManager(sp, db, sec)
	sink := &managerSink{mgr: mgr, kind: feishuKind}

	// 1) Group chat mention routed into chat:main must NOT clear unread main-chat messages.
	if err := sink.EmitHuman(context.Background(), HumanEvent{
		Source:   feishuKind,
		DedupKey: "evt_group_001",
		Thread:   mainThread,
		From:     feishuKind,
		Text:     "group question",
		ChatID:   "oc_group_1",
		ChatType: "group",
	}); err != nil {
		t.Fatalf("group EmitHuman: %v", err)
	}
	if sp.st.LastReadEntryID != "e2" {
		t.Fatalf("group chat inbound overwrote LastReadEntryID = %q, want e2", sp.st.LastReadEntryID)
	}

	// 2) Silent option pick from group card still marks that specific picked entry read without jumping past e4.
	if err := sink.EmitHuman(context.Background(), HumanEvent{
		Source:    feishuKind,
		DedupKey:  "evt_group_pick_001",
		Thread:    mainThread,
		From:      feishuKind,
		Text:      "Option A",
		ReEntryID: "e3",
		Pick:      true,
		ChatID:    "oc_group_1",
		ChatType:  "group",
	}); err != nil {
		t.Fatalf("group silent pick EmitHuman: %v", err)
	}
	if sp.st.LastReadEntryID != "e3" {
		t.Fatalf("group silent pick LastReadEntryID = %q, want e3", sp.st.LastReadEntryID)
	}

	// 3) Direct (p2p) message still advances LastReadEntryID to the newly appended entry.
	var dmEntryID string
	if err := sink.EmitHuman(context.Background(), HumanEvent{
		Source:   feishuKind,
		DedupKey: "evt_p2p_001",
		Thread:   mainThread,
		From:     feishuKind,
		Text:     "direct message",
		ChatID:   "oc_p2p_1",
		ChatType: "p2p",
		OnEntry:  func(id string) { dmEntryID = id },
	}); err != nil {
		t.Fatalf("p2p EmitHuman: %v", err)
	}
	if dmEntryID == "" || sp.st.LastReadEntryID != dmEntryID {
		t.Fatalf("p2p inbound LastReadEntryID = %q, want %q", sp.st.LastReadEntryID, dmEntryID)
	}
}

func TestMainUnreadAnchorP0P1WebJS(t *testing.T) {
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
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));

function createHarness(label, appSrc) {
  let nowMs = 100000;
  let timerSeq = 0;
  const timers = new Map();
  const storage = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const readCalls = [];
  let docHidden = false;
  let desktopViewport = true;
  let wideNotesViewport = true;
  let curRowHeight = 140;
  let layoutNodes = [];
  let unreadSepNode = null;
  let fetchHandler = null;
  let serverLastRead = "";
  let scrollToAsyncDefer = null;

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
      open: false,
      value: "",
      textContent: "",
      _innerHTML: "",
      className: "",
      title: "",
      dataset: {},
      classList: makeClassList(),
      children: [],
      parentNode: null,
      parentElement: null,
      scrollTop: 0,
      scrollHeight: 600,
      clientHeight: 600,
      clientWidth: 900,
      offsetWidth: 300,
      offsetHeight: 600,
      offsetParent: {},
      isConnected: true,
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      _qs: {},
      _qsa: {},
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) {
        if (!listeners.has(type)) listeners.set(type, []);
        listeners.get(type).push(fn);
      },
      removeEventListener(type, fn) {
        const list = listeners.get(type);
        if (!list) return;
        const i = list.indexOf(fn);
        if (i >= 0) list.splice(i, 1);
      },
      dispatch(type, ev = {}) {
        const e = {
          type, target: el, currentTarget: el, defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          composedPath: () => [el],
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector(sel) {
        if (sel === "dialog[open]") return null;
        if (el._qs[sel] !== undefined) return el._qs[sel];
        if (sel.startsWith("#")) return getEl(sel);
        return null;
      },
      querySelectorAll(sel) {
        if (el._qsa[sel] !== undefined) return el._qsa[sel];
        return [];
      },
      closest(sel) { return el._closest ? el._closest(sel) : null; },
      contains(child) { return child === el || el.children.includes(child); },
      appendChild(c) { c.parentNode = el; c.parentElement = el; el.children.push(c); return c; },
      append(...cs) { for (const c of cs) el.appendChild(c); },
      insertBefore(c) { return el.appendChild(c); },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); return c; },
      replaceChildren(...cs) { el.children = []; for (const c of cs) if (typeof c === "object" && c) el.appendChild(c); el.textContent = cs.map((c) => typeof c === "string" ? c : (c?.textContent ?? "")).join(""); },
      remove() {},
      focus() {},
      blur() {},
      scrollTo(o) {
        if (o && typeof o.top === "number") el.scrollTop = o.top;
      },
      getBoundingClientRect() {
        return { top: 0, left: 0, right: el.clientWidth || 900, bottom: el.clientHeight || 600, width: el.clientWidth || 900, height: el.clientHeight || 600 };
      },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.includes("input") ? "TEXTAREA" : "DIV", sel.startsWith("#") ? sel.slice(1) : "");
      el.parentElement = makeEl("DIV", sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl("BUTTON");
    f._qs[".files"] = makeEl("DIV");
    f._qs[".attach"] = makeEl("BUTTON");
    f._qs['input[type="file"]'] = makeEl("INPUT");
  }
  getEl("#login").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");
  getEl("#super-jump").hidden = true;
  getEl("#super-jump-badge").hidden = true;
  getEl("#super-jump")._qs["#super-jump-badge"] = getEl("#super-jump-badge");
  getEl("#super-jump-badge").querySelector = () => null;
  getEl("#super-jump-badge").replaceChildren = undefined;

  const threadBox = getEl("#super-thread");
  const scroller = threadBox.parentElement;
  scroller.clientHeight = 600;
  scroller.clientWidth = 900;
  let _scrollerTop = 0;
  Object.defineProperty(scroller, "scrollTop", {
    get() { return _scrollerTop; },
    set(v) {
      const maxTop = Math.max(0, (scroller.scrollHeight || 0) - (scroller.clientHeight || 0));
      _scrollerTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    },
  });
  scroller.getBoundingClientRect = () => ({ top: 0, left: 0, right: scroller.clientWidth, bottom: scroller.clientHeight, width: scroller.clientWidth, height: scroller.clientHeight });
  scroller.scrollTo = (o) => {
    if (o && typeof o.top === "number") {
      if (o.behavior === "smooth" && scrollToAsyncDefer) {
        const target = o.top;
        scrollToAsyncDefer(() => { scroller.scrollTop = target; });
        return;
      }
      scroller.scrollTop = o.top;
    }
  };

  let extraMediaAfterSep = [];
  function rebuildLayout(html) {
    layoutNodes = [];
    unreadSepNode = null;
    let y = 20;
    const re = /<div class="unread-sep" id="unread-sep"[^>]*data-first-unread="([^"]*)"|data-id="(e\d+|_p\d+|[a-z]+\d+)"/g;
    let m;
    while ((m = re.exec(html)) !== null) {
      if (m[1] !== undefined) {
        const sepY = y;
        const sep = makeEl("DIV", "unread-sep");
        sep.dataset.firstUnread = m[1];
        sep.y = sepY;
        sep.h = 24;
        sep.compareDocumentPosition = (other) => (other && other._afterSep ? 4 : 2);
        sep.getBoundingClientRect = () => ({ top: sep.y - scroller.scrollTop, bottom: sep.y + 24 - scroller.scrollTop, left: 0, right: 760, width: 760, height: 24 });
        unreadSepNode = sep;
        y += 40;
        continue;
      }
      const id = m[2];
      const node = makeEl("DIV", "msg:" + id);
      node.dataset.id = id;
      node.y = y;
      node.h = curRowHeight;
      node.getBoundingClientRect = () => ({ top: node.y - scroller.scrollTop, bottom: node.y + node.h - scroller.scrollTop, left: 0, right: 760, width: 760, height: node.h });
      node.closest = () => node;
      layoutNodes.push(node);
      y += curRowHeight + 24;
    }
    scroller.scrollHeight = Math.max(scroller.clientHeight, y + 24);
  }
  Object.defineProperty(threadBox, "innerHTML", {
    get() { return threadBox._innerHTML; },
    set(v) { threadBox._innerHTML = String(v ?? ""); rebuildLayout(threadBox._innerHTML); },
  });
  threadBox.querySelector = (sel) => {
    if (sel === "#unread-sep") return unreadSepNode;
    const dm = sel.match(/data-id="([^"]+)"/);
    if (dm) return layoutNodes.find((n) => n.dataset.id === dm[1].replace(/\\/g, "")) || null;
    return null;
  };
  threadBox.querySelectorAll = (sel) => {
    if (sel.includes(".msg[data-id]")) return layoutNodes;
    if (sel.includes(".rv-mermaid.is-pending") || sel.includes("video.att-video-el")) return extraMediaAfterSep;
    return [];
  };
  threadBox.contains = (el) => el === threadBox || layoutNodes.includes(el) || extraMediaAfterSep.includes(el);

  const doc = {
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
    activeElement: null,
    get hidden() { return docHidden; },
    set hidden(v) { docHidden = !!v; },
    hasFocus: () => !docHidden,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("DIV"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatch(type, ev = {}) {
      for (const fn of [...(docListeners.get(type) || [])]) fn({ type, ...ev });
    },
  };

  class FakeES {
    constructor(url) { this.url = url; this.readyState = 1; this.ls = {}; FakeES.last = this; }
    addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;
  FakeES.OPEN = 1;

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    get innerWidth() { return desktopViewport ? 1440 : 390; },
    get innerHeight() { return desktopViewport ? 900 : 844; },
    matchMedia: (q) => ({
      matches: q.includes("min-width: 1281px") ? desktopViewport : q.includes("min-width: 1180px") ? wideNotesViewport : false,
      addEventListener() {},
    }),
    requestAnimationFrame: (fn) => { fn(nowMs); return 0; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => {
      const id = ++timerSeq;
      timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener() {},
    dispatchEvent() { return true; },
    dispatchWin(type, ev = {}) {
      for (const fn of [...(winListeners.get(type) || [])]) fn({ type, ...ev });
    },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: FakeES,
    fetch: async (url, init = {}) => {
      if (url === "/api/chat/read") {
        const body = init.body ? JSON.parse(init.body) : {};
        readCalls.push(body);
        // Topic reads leave the cursor to the Hub; tests set the reply via setServerLastRead.
        if (body.entry_id && !body.topic) serverLastRead = body.entry_id;
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true, last_read_entry_id: serverLastRead }), text: async () => JSON.stringify({ ok: true, last_read_entry_id: serverLastRead }) };
      }
      if (fetchHandler) return fetchHandler(url, init);
      const def = { ok: true, agents: [], shells: [], workspaces: [], panes: [], machines: [], hubs: [], entries: [], more: false };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => def, text: async () => JSON.stringify(def) };
    },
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
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

  const hook = [
    "window.__p01 = {",
    "  setView: (v) => { view = v; },",
    "  setBooted: (b) => { booted = !!b; },",
    "  setSup: (s) => { sup = normSup(s); },",
    "  setHydratedFromCache: (v) => { hydratedFromCache = !!v; liveSuperSynced = !v; },",
    "  setUserScrolledSinceCache: (v) => { userScrolledSinceCacheHydrate = !!v; },",
    "  setOlderMore: (v) => { olderMore = !!v; },",
    "  setLiveSSE: (ev) => { liveEv = ev; },",
    "  applyLiveSuper: (s, o) => applyLiveSuper(s, o),",
    "  renderSuper: (o) => renderSuper(o),",
    "  updateSuperJump: (o) => updateSuperJump(o),",
    "  maybeScheduleReadAtBottom: (o) => maybeScheduleReadAtBottom(o),",
    "  maybeAdvanceReadByScroll: () => maybeAdvanceReadByScroll(viewScroller('calico')),",
    "  loadOlder: (k, u) => loadOlder(k, u),",
    "  openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "  closeThreadDrawer: (o) => closeThreadDrawer(o),",
    "  openWorkerDrawer: (o) => { activeWorkerKey = o?.worker || 'wk1'; $('#worker-drawer').hidden = false; $('#app').classList.add('has-worker'); },",
    "  closeWorkerDrawer: (o) => closeWorkerDrawer(o),",
    "  syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
    "  setSidePaneOverlay: (m) => { sidePaneOverlay = m || ''; syncNotebookVisibility({ immediate: true }); },",
    "  hasPendingUnreadImages: (b, s) => hasPendingUnreadImages(b, s),",
    "  markTopicRead: (th, e, o) => markTopicRead(th, e, o),",
    "  computeReplyThreads: (es) => computeReplyThreads(es),",
    "  computeUnreadInfo: () => computeUnreadInfo(),",
    "  syncReadCursorFromServer: (id, es) => syncReadCursorFromServer(id, es),",
    "  clearProgScroll: () => { programmaticScrollUntil = 0; },",
    "  getState: () => ({ readCursorId, serverReadCursorId, sessionUnreadMarkerId, unreadAnchorApplied, pendingUnreadAnchorOnVisible, pendingResumeAnchor, superJumpHiding, calicoStickBottom, olderLen: older.length, calicoScrollDir }),",
    "  reset: (srv = '') => { localState = { agents: [], shells: [], workspaces: [], panes: [], machines: [], ok: true }; state = mergedState(); older = []; olderMore = false; sup = { router: { status: 'idle', alive: true }, entries: [], workers: [], pending: [], pinned: [] }; readCursorId = srv; serverReadCursorId = srv; _sessionReadEntryIds.clear(); sessionUnreadMarkerId = ''; unreadAnchorApplied = false; pendingUnreadAnchorOnVisible = false; pendingResumeAnchor = false; superJumpHiding = false; hydratedFromCache = false; liveSuperSynced = true; userScrolledSinceCacheHydrate = false; cachedUnreadFirstId = ''; activeThreadRoot = null; activeWorkerKey = null; sidePaneOverlay = ''; notesOpen = false; activeCalicoRestore = null; cancelInitialAnchor(); cancelActiveJump(); clearScrollReadTimer(); cancelPendingChatRead(); programmaticScrollUntil = 0; olderGuardUntil = 0; calicoScrollDir = 0; calicoLastST = 0; localStorage.removeItem('calico.chatReadEntryId'); if (srv) localStorage.setItem('calico.chatReadEntryId', JSON.stringify(srv)); },",
    "};",
  ].join("\n");
  // Replace the trailing boot() call with the hook (same as unread_reply_ux_test.go):
  // the harness sets booted/state itself via T.setBooted/T.reset, and an async boot()
  // would otherwise run mid-test (e.g. after setImmediate awaits) and clobber globals.
  const marker = "  boot();\n})();";
  const idx = appSrc.lastIndexOf(marker);
  assert.ok(idx > 0, label + ": expected trailing boot() + IIFE closing");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + "\n})();" + appSrc.slice(idx + marker.length)), ctx, { filename: label });

  const advanceTime = (ms) => {
    const target = nowMs + ms;
    while (true) {
      let nextId = null, nextAt = Infinity;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && t.at < nextAt) { nextAt = t.at; nextId = id; }
      }
      if (nextId == null) break;
      const item = timers.get(nextId);
      timers.delete(nextId);
      nowMs = item.at;
      item.fn();
    }
    nowMs = target;
  };
  const mkEntries = (from, to, extraFn) => {
    const base = Date.now() - 1800000;
    const out = [];
    for (let i = from; i <= to; i++) {
      out.push({
        id: "e" + i,
        role: "calico",
        thread: "chat:main",
        text: "message #" + i,
        at: new Date(base + i * 1000).toISOString(),
        ...(extraFn ? extraFn(i) : {}),
      });
    }
    return out;
  };

  return {
    T: ctx.window.__p01,
    ctx, doc, getEl, threadBox, scroller, storage, readCalls, FakeES,
    advanceTime, mkEntries,
    setDesktop: (v) => { desktopViewport = !!v; wideNotesViewport = !!v; },
    setDocHidden: (v) => { docHidden = !!v; },
    setCurRowHeight: (h) => { curRowHeight = h; },
    setFetchHandler: (fn) => { fetchHandler = fn; },
    setExtraMedia: (arr) => { extraMediaAfterSep = arr; },
    setScrollDefer: (fn) => { scrollToAsyncDefer = fn; },
    getSep: () => unreadSepNode,
    getLayoutNodes: () => layoutNodes,
    getServerLastRead: () => serverLastRead,
    setServerLastRead: (id) => { serverLastRead = id; },
  };
}

async function runSuite(label, appSrc) {
  const H = createHarness(label, appSrc);
  const { T, doc, ctx, getEl, threadBox, scroller, readCalls, mkEntries, advanceTime } = H;
  T.setBooted(true);
  T.setView("calico");

  // ── P0-1: Resume from lock screen / reconnect with >=3 new unreads while at bottom ──
  H.setDesktop(true);
  H.setServerLastRead("e10");
  readCalls.length = 0;
  T.reset("e10");
  const initial10 = mkEntries(1, 10);
  T.setSup({ router: { status: "idle", alive: true }, entries: initial10, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(scroller.scrollTop, scroller.scrollHeight - scroller.clientHeight, label + " [P0-1]: starts at bottom");

  // Simulate lock screen -> wake up with closed SSE -> applyLiveSuper brings 6 new unread entries e11..e16
  T.setLiveSSE({ readyState: 2, close() {} });
  H.setDocHidden(true);
  doc.dispatch("visibilitychange");
  advanceTime(5000);
  H.setDocHidden(false);
  H.setFetchHandler(async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }));
  doc.dispatch("visibilitychange");
  assert.equal(T.getState().pendingResumeAnchor, true, label + " [P0-1]: resume from sleep arms pendingResumeAnchor");

  readCalls.length = 0;
  T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: mkEntries(1, 16), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  advanceTime(600);
  assert.equal(T.getState().sessionUnreadMarkerId, "e11", label + " [P0-1]: resume anchors at first new unread e11");
  assert.ok(H.getSep() && Math.abs(H.getSep().y - scroller.scrollTop - 14) <= 2, label + " [P0-1]: viewport lands at #unread-sep instead of slamming bottom");
  assert.equal(readCalls.length, 0, label + " [P0-1]: resume with >1 screen new unreads must NOT mark read");

  // Verify patchSuperThread also extracts tailCalicoEl when >=3 entries arrive in one batch (source contract)
  assert.ok(!appSrc.includes("if (tailCandidates.length > 0 && tailCandidates.length <= 2)"), label + " [P0-1]: tailCalicoEl decoupled from <= 2 animation cap");

  // ── P0-2: Mobile full-screen overlay covering main chat blocks silent read & consumes pendingUnreadAnchorOnVisible on close ──
  H.setDesktop(false);
  H.setServerLastRead("e10");
  readCalls.length = 0;
  T.reset("e10");
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 10), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(scroller.scrollTop, scroller.scrollHeight - scroller.clientHeight, label + " [P0-2]: mobile starts at bottom");

  // Open mobile full-screen worker drawer covering main chat
  T.openWorkerDrawer({ worker: "wk-demo" });
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 16), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper();
  T.maybeScheduleReadAtBottom({ immediate: true });
  advanceTime(600);
  assert.equal(T.getState().pendingUnreadAnchorOnVisible, true, label + " [P0-2]: incoming unreads behind mobile full-screen drawer set pendingUnreadAnchorOnVisible");
  assert.equal(T.getState().readCursorId, "e10", label + " [P0-2]: mobile obscured main chat must NOT advance readCursorId");
  assert.equal(readCalls.length, 0, label + " [P0-2]: mobile obscured main chat must NOT POST /api/chat/read");

  // Close mobile worker drawer -> immediately consumes pendingUnreadAnchorOnVisible and anchors at e11
  T.closeWorkerDrawer({ immediate: true });
  assert.equal(T.getState().pendingUnreadAnchorOnVisible, false, label + " [P0-2]: closing mobile overlay consumes pendingUnreadAnchorOnVisible");
  assert.equal(T.getState().sessionUnreadMarkerId, "e11", label + " [P0-2]: closing mobile overlay anchors divider at e11");
  assert.ok(H.getSep() && Math.abs(H.getSep().y - scroller.scrollTop - 14) <= 2, label + " [P0-2]: main chat lands cleanly at #unread-sep after closing mobile drawer");
  assert.equal(readCalls.length, 0, label + " [P0-2]: >1 screen unreads still unread after returning from mobile drawer");

  // Also verify narrow notebook overlay protection
  T.setSidePaneOverlay("threads");
  T.maybeScheduleReadAtBottom({ immediate: true });
  assert.equal(readCalls.length, 0, label + " [P0-2]: narrow notebook overlay blocks maybeScheduleReadAtBottom");
  T.setSidePaneOverlay("");

  // ── P0-3: Thread Drawer topic reads go to the Hub, which owns the cursor (TestMarkTopicReadKeepsEarlierUnread) ──
  H.setDesktop(true);
  H.setServerLastRead("e2");
  readCalls.length = 0;
  T.reset("e2");
  const topicEntries = [
    { id: "e1", role: "user", thread: "chat:main", text: "old q", at: new Date(Date.now() - 600000).toISOString(), topic: "OldTopic" },
    { id: "e2", role: "calico", thread: "chat:main", text: "old a", re: { entry: "e1" }, at: new Date(Date.now() - 590000).toISOString(), topic: "OldTopic" },
    { id: "e3", role: "user", thread: "chat:main", text: "topic A start", at: new Date(Date.now() - 500000).toISOString(), topic: "TopicA" },
    { id: "e4", role: "calico", thread: "chat:main", text: "topic A reply", re: { entry: "e3" }, at: new Date(Date.now() - 490000).toISOString(), topic: "TopicA" },
    { id: "e5", role: "user", thread: "chat:main", text: "topic B start", at: new Date(Date.now() - 400000).toISOString(), topic: "TopicB" },
    { id: "e6", role: "calico", thread: "chat:main", text: "topic B reply", re: { entry: "e5" }, at: new Date(Date.now() - 390000).toISOString(), topic: "TopicB" },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: topicEntries, workers: [], pending: [], pinned: [], last_read_entry_id: "e2" });
  T.renderSuper({ force: true, unreadAnchor: true });

  // Reading TopicB first MUST NOT skip unread TopicA!
  const thInfo = T.computeReplyThreads(topicEntries);
  const thA = thInfo.allThreads.get("e3");
  const thB = thInfo.allThreads.get("e5");
  assert.ok(thA && thB, label + " [P0-3]: both topics resolved");
  const topicReads = () => readCalls.filter((c) => c.topic);
  T.markTopicRead(thB, null, { entries: topicEntries, threadInfo: thInfo });
  await new Promise((r) => setImmediate(r));
  assert.deepStrictEqual(topicReads(), [{ entry_id: "e6", topic: true, advance: true }], label + " [P0-3]: reading TopicB reports the topic read to the Hub");
  assert.equal(T.getState().readCursorId, "e2", label + " [P0-3]: reading TopicB must NOT skip unread TopicA");

  // Reading TopicA lets the Hub read through TopicB; the client takes the Hub's cursor.
  H.setServerLastRead("e6");
  T.markTopicRead(thA, null, { entries: topicEntries, threadInfo: thInfo });
  await new Promise((r) => setImmediate(r));
  assert.deepStrictEqual(topicReads()[1], { entry_id: "e4", topic: true, advance: true }, label + " [P0-3]: reading TopicA reports the topic read to the Hub");
  assert.equal(T.getState().readCursorId, "e6", label + " [P0-3]: Hub cursor after TopicA covers e4 & e6");
  assert.equal(T.getState().sessionUnreadMarkerId, "", label + " [P0-3]: completing all unread topics clears sessionUnreadMarkerId");
  advanceTime(2000);

  // ── P0-4: #super-jump Stage 2 interruption releases superJumpHiding & never prematurely marks read ──
  H.setDesktop(true);
  H.setServerLastRead("e4");
  readCalls.length = 0;
  T.reset("e4");
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 12), workers: [], pending: [], pinned: [], last_read_entry_id: "e4" });
  T.renderSuper({ force: true, unreadAnchor: true });
  // Anchored at #unread-sep -> Stage 2 ("latest")
  assert.equal(getEl("#super-jump").dataset.stage, "latest", label + " [P0-4]: anchored at divider -> stage 2");
  let finishSmooth = null;
  H.setScrollDefer((fn) => { finishSmooth = fn; });
  getEl("#super-jump").dispatch("click");
  assert.equal(T.getState().superJumpHiding, true, label + " [P0-4]: Stage 2 sets superJumpHiding while scrolling");
  assert.equal(readCalls.length, 0, label + " [P0-4]: Stage 2 must NOT commit read before smooth scroll completes");
  assert.equal(T.getState().readCursorId, "e4", label + " [P0-4]: readCursorId stays e4 mid-scroll");

  // Interrupt mid-scroll with PageUp key
  doc.dispatch("keydown", { key: "PageUp", target: scroller });
  assert.equal(T.getState().superJumpHiding, false, label + " [P0-4]: PageUp interrupt immediately clears superJumpHiding (no deadlock)");
  assert.equal(getEl("#super-jump").hidden, false, label + " [P0-4]: #super-jump immediately re-appears after interrupt");
  if (finishSmooth) finishSmooth();
  await Promise.resolve();
  advanceTime(40);
  assert.equal(readCalls.length, 0, label + " [P0-4]: interrupted Stage 2 never commits read");
  assert.equal(T.getState().readCursorId, "e4", label + " [P0-4]: readCursorId stays e4 after abort");

  // Complete Stage 2 uninterrupted -> commits e12 & resets superJumpHiding
  H.setScrollDefer(null);
  getEl("#super-jump").dispatch("click");
  await Promise.resolve();
  advanceTime(40);
  assert.equal(T.getState().superJumpHiding, false, label + " [P0-4]: completed Stage 2 resets superJumpHiding");
  assert.equal(T.getState().readCursorId, "e12", label + " [P0-4]: completed Stage 2 commits e12");
  assert.ok(readCalls.some((c) => c.entry_id === "e12"), label + " [P0-4]: completed Stage 2 POSTs /api/chat/read");

  // ── P1-5: Rich-media pending protection (Mermaid/SVG/KaTeX/Video) & fitsAtBottom stickiness ──
  H.setCurRowHeight(80);
  H.setServerLastRead("e8");
  readCalls.length = 0;
  T.reset("e8");
  const pendingMermaid = { tagName: "DIV", _afterSep: true };
  H.setExtraMedia([pendingMermaid]);
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 10), workers: [], pending: [], pinned: [], last_read_entry_id: "e8" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(T.hasPendingUnreadImages(threadBox, H.getSep()), true, label + " [P1-5]: detects pending Mermaid/SVG/KaTeX after #unread-sep");
  assert.equal(T.getState().calicoStickBottom, true, label + " [P1-5]: fitsAtBottom sets calicoStickBottom=true");
  assert.ok(Math.abs(scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop) <= 2,
    label + " [P1-5]: fitsAtBottom places the viewport within 2px of the tail");
  advanceTime(600);
  assert.equal(readCalls.length, 0, label + " [P1-5]: pending Mermaid suppresses premature 450ms deferCursor read");

  // Pending unready video also detected, ready video ignored
  const unreadyVid = { tagName: "VIDEO", readyState: 0, _afterSep: true, closest: () => ({ classList: { contains: () => false } }) };
  H.setExtraMedia([unreadyVid]);
  assert.equal(T.hasPendingUnreadImages(threadBox, H.getSep()), true, label + " [P1-5]: detects unready video.att-video-el after #unread-sep");
  const readyVid = { tagName: "VIDEO", readyState: 1, _afterSep: true, closest: () => ({ classList: { contains: () => true } }) };
  H.setExtraMedia([readyVid]);
  assert.equal(T.hasPendingUnreadImages(threadBox, H.getSep()), false, label + " [P1-5]: ready video is not pending");
  H.setExtraMedia([]);

  // Verify video loadedmetadata marks card ready via withCalicoStreamScrollAnchor
  const vidCard = { classList: (() => { const s = new Set(); return { add: (c) => s.add(c), contains: (c) => s.has(c) }; })() };
  const fakeVid = { tagName: "VIDEO", classList: { contains: (c) => c === "att-video-el" }, dataset: { videoPath: "/tmp/demo.mp4" }, videoWidth: 640, videoHeight: 360, closest: (sel) => (sel === ".att-video-card" ? vidCard : null) };
  doc.dispatch("loadedmetadata", { target: fakeVid });
  assert.equal(vidCard.classList.contains("is-ready"), true, label + " [P1-5]: loadedmetadata marks .att-video-card.is-ready");
  assert.equal(fakeVid.width, 640, label + " [P1-5]: loadedmetadata sets video width");
  assert.equal(fakeVid.height, 360, label + " [P1-5]: loadedmetadata sets video height");

  // ── P1-6: Single-screen unread below fold shows compact badge while keeping Stage 2 single-click ──
  H.setCurRowHeight(80);
  H.setServerLastRead("e14");
  T.reset("e14");
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 16), workers: [], pending: [], pinned: [], last_read_entry_id: "e14" });
  T.renderSuper({ force: true, unreadAnchor: true });
  scroller.scrollTop = 0;
  T.updateSuperJump();
  assert.equal(getEl("#super-jump").dataset.stage, "latest", label + " [P1-6]: single-screen unread keeps direct latest stage");
  assert.equal(getEl("#super-jump-badge").hidden, false, label + " [P1-6]: compact unread badge visible when unread sits below fold");
  assert.equal(getEl("#super-jump-badge").textContent, "2", label + " [P1-6]: compact badge displays numeric count '2'");
  // Once scrolled so first unread e15 is inside viewport, compact badge hides
  const e15Node = H.getLayoutNodes().find((n) => n.dataset.id === "e15");
  scroller.scrollTop = Math.max(0, e15Node.y - scroller.clientHeight + 100);
  T.updateSuperJump();
  assert.equal(getEl("#super-jump-badge").hidden, true, label + " [P1-6]: compact badge hides once first unread enters viewport");
  H.setCurRowHeight(140);

  // ── P1-7: >180 unreads loadOlder prepend guard & sessionUnreadMarkerId migration ──
  H.setServerLastRead("e10");
  readCalls.length = 0;
  T.reset("e10");
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(81, 120), earlier: true, workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.setOlderMore(true);
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(T.getState().sessionUnreadMarkerId, "e81", label + " [P1-7]: initial capped window marks e81");
  H.setFetchHandler(async (url) => {
    if (url.startsWith("/api/super/earlier")) {
      const payload = { entries: mkEntries(1, 80), more: false };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => payload, text: async () => JSON.stringify(payload) };
    }
    return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
  });
  const added = await T.loadOlder(true);
  assert.equal(added, true, label + " [P1-7]: loadOlder prepends earlier batch");
  assert.equal(T.getState().sessionUnreadMarkerId, "e11", label + " [P1-7]: sessionUnreadMarkerId migrates upward from e81 to true first unread e11");
  // Immediately calling maybeAdvanceReadByScroll (simulating scrollend 120ms after prepend) must NOT mark e11..e80 read!
  T.clearProgScroll();
  T.maybeAdvanceReadByScroll();
  advanceTime(200);
  T.maybeAdvanceReadByScroll();
  assert.equal(T.getState().readCursorId, "e10", label + " [P1-7]: prepend guard blocks premature mark-read of e11..e80");
  assert.equal(readCalls.length, 0, label + " [P1-7]: zero /api/chat/read during prepend/upward scroll");
  // Even after 1000ms, while calicoScrollDir is still upward (-1), maybeAdvanceReadByScroll stays blocked!
  advanceTime(1000);
  T.maybeAdvanceReadByScroll();
  assert.equal(T.getState().readCursorId, "e10", label + " [P1-7]: upward scroll direction prevents marking unread above fold as read");

  // ── P1-8: Ghost divider cleanup on cross-device/cache reconcile & cache micro-touch protection ──
  H.setCurRowHeight(80);
  H.setServerLastRead("e8");
  readCalls.length = 0;
  T.reset("e8");
  T.setHydratedFromCache(true);
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 10), workers: [], pending: [], pinned: [], last_read_entry_id: "e8" });
  T.renderSuper({ force: true, unreadAnchor: true });
  assert.equal(T.getState().sessionUnreadMarkerId, "e9", label + " [P1-8a]: cache shows single-screen unread divider at e9");
  // Live reconcile brings cross-device read e10 (unread = 0) while wasAtBottom=true -> clears ghost divider!
  T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: mkEntries(1, 10), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" }, { fromCacheReconcile: true });
  assert.equal(T.getState().sessionUnreadMarkerId, "", label + " [P1-8a]: cross-device read during cache reconcile clears ghost divider");
  assert.equal(H.getSep(), null, label + " [P1-8a]: ghost #unread-sep removed from DOM");

  // P1-8b: Cache hydration micro-touch near bottom + 10 brand-new unreads NOT in cache -> must NOT mark read!
  H.setCurRowHeight(140);
  H.setServerLastRead("e10");
  readCalls.length = 0;
  T.reset("e10");
  T.setHydratedFromCache(true);
  T.setSup({ router: { status: "idle", alive: true }, entries: mkEntries(1, 10), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" });
  T.renderSuper({ force: true, unreadAnchor: true });
  T.setUserScrolledSinceCache(true); // user slightly touched near bottom during RTT
  T.applyLiveSuper({ router: { status: "idle", alive: true }, entries: mkEntries(1, 20), workers: [], pending: [], pinned: [], last_read_entry_id: "e10" }, { fromCacheReconcile: true });
  advanceTime(600);
  assert.equal(T.getState().sessionUnreadMarkerId, "e11", label + " [P1-8b]: micro-touch near bottom still anchors uncached unreads at e11");
  assert.equal(T.getState().readCursorId, "e10", label + " [P1-8b]: micro-touch near bottom does NOT prematurely mark uncached e11..e20 read");
  assert.equal(readCalls.length, 0, label + " [P1-8b]: zero /api/chat/read after micro-touch reconcile");
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, bundle.readWebInlinedAppJS(rootDir));
  }
  console.log("OK");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("main unread anchor P0+P1 web JS test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}
