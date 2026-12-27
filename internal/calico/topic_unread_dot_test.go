package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebTopicUnreadDotAndCollapsedIndicatorContracts(t *testing.T) {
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
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cssSrc = webBundle.readWebAppCSS(rootDir);
const webThreadSrc = webBundle.readWebAppThreadJS(rootDir);
const htmlSrc = fs.readFileSync(path.join(rootDir, "web", "index.html"), "utf8");

// ── 1) Minimalist CSS & HTML contracts ──
for (const sel of [
  ".th-pop-dot.is-unread",
  ".th-pop-cue.is-unread",
  ".th-head-dot.is-unread-only",
  ".np-tab-dot.is-unread-only",
  ".th-pop-item.is-unread .th-pop-title",
  ".np-sec-acts",
]) {
  assert.ok(cssSrc.includes(sel), "CSS must define " + sel);
}
for (const removedSel of [".np-th-bar", ".np-th-read-all"]) {
  assert.ok(!cssSrc.includes(removedSel), "CSS must not retain removed " + removedSel);
}
const unreadDotRule = (cssSrc.match(/\.th-pop-dot\.is-unread\s*\{[^}]*\}/) || [""])[0];
assert.ok(unreadDotRule && !unreadDotRule.includes("var(--attn)"), ".th-pop-dot.is-unread must use calm neutral gray, NOT var(--attn): " + unreadDotRule);
const unreadCueRule = (cssSrc.match(/\.th-pop-cue\.is-unread\s*\{[^}]*\}/) || [""])[0];
assert.ok(
  unreadCueRule &&
  !unreadCueRule.includes("var(--attn)") &&
  !unreadCueRule.includes("var(--danger)") &&
  !unreadCueRule.includes("background:") &&
  !unreadCueRule.includes("border:") &&
  (unreadCueRule.includes("var(--fg-3)") || unreadCueRule.includes("var(--fg-2)")),
  ".th-pop-cue.is-unread must use frameless calm neutral gray, NOT var(--attn): " + unreadCueRule
);
assert.match(cssSrc, /\.th-pop-main\.has-cue\s*\{[^}]*grid-template-columns:\s*10px minmax\(0,\s*1fr\) auto;/, ".th-pop-main.has-cue must reserve minmax(0, 1fr) for title and auto for cue");
assert.match(cssSrc, /\.th-pop-title\s*\{[^}]*min-width:\s*0;[^}]*white-space:\s*nowrap;[^}]*overflow:\s*hidden;[^}]*text-overflow:\s*ellipsis;/, ".th-pop-title must truncate cleanly with ellipsis on narrow 248px cards");
assert.match(cssSrc, /\.th-pop-cue\s*\{[^}]*justify-self:\s*end;\s*white-space:\s*nowrap;/, ".th-pop-cue must stay single-line nowrap at right edge");
assert.equal(i18nSrc.split('"notes.unreadCue"').length - 1, 2, "web/i18n.js must define zh and en entries for notes.unreadCue");
const headUnreadRule = (cssSrc.match(/\.th-head-dot\.is-unread-only\s*\{[^}]*\}/) || [""])[0];
assert.ok(headUnreadRule && !headUnreadRule.includes("var(--attn)") && headUnreadRule.includes("background:"), ".th-head-dot.is-unread-only must override yellow with calm neutral gray: " + headUnreadRule);
const tabUnreadRule = (cssSrc.match(/\.np-tab-dot\.is-unread-only\s*\{[^}]*\}/) || [""])[0];
assert.ok(tabUnreadRule && !tabUnreadRule.includes("var(--attn)") && tabUnreadRule.includes("background:"), ".np-tab-dot.is-unread-only must override yellow with calm neutral gray: " + tabUnreadRule);
const secHeadRule = (cssSrc.match(/\.np-sec-head\s*\{[^}]*\}/) || [""])[0];
assert.ok(secHeadRule && secHeadRule.includes("flex-wrap: nowrap"), ".np-sec-head must enforce single-line flex-wrap: nowrap: " + secHeadRule);
const secActsRule = (cssSrc.match(/\.np-sec-acts\s*\{[^}]*\}/) || [""])[0];
assert.ok(secActsRule && secActsRule.includes("flex-wrap: nowrap"), ".np-sec-acts must enforce single-line flex-wrap: nowrap: " + secActsRule);
assert.ok(
  /@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.th-pop-dot\.is-unread/.test(cssSrc),
  "forced-colors must include .th-pop-dot.is-unread"
);
const secTasksHeadMatch = htmlSrc.match(/<section class="np-sec np-sec-primary" id="np-sec-tasks"[\s\S]*?<div class="np-sec-head">([\s\S]*?)<div class="np-sec-panel" id="np-panel-threads"/);
assert.ok(
  htmlSrc.includes('id="open-notes-btn"') &&
  htmlSrc.includes('id="open-notes-dot"') &&
  htmlSrc.includes('id="calico-threads-dot"') &&
  !htmlSrc.includes('id="np-threads-bar"') &&
  !htmlSrc.includes('id="np-threads-read-all"') &&
  secTasksHeadMatch &&
  secTasksHeadMatch[1].includes('class="np-sec-acts"'),
  "index.html keeps #open-notes-dot/#calico-threads-dot and omits removed #np-threads-bar/#np-threads-read-all"
);

function createHarness(label, appSrc, sharedStorage = new Map()) {
  let nowMs = 100000;
  let timerSeq = 0;
  const timers = new Map();
  let layoutNodes = [];
  let rowHeights = new Map();
  let defaultRowHeight = 380;
  let docHidden = false;
  let rectReadCount = 0;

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
        if (!el._qs[sel]) el._qs[sel] = makeEl("DIV");
        return el._qs[sel];
      },
      querySelectorAll() { return []; },
      closest() { return null; },
      contains() { return false; },
      appendChild(c) { el.children.push(c); return c; },
      append(...cs) { for (const c of cs) el.appendChild(c); },
      insertBefore(c) { return el.appendChild(c); },
      removeChild(c) { return c; },
      replaceChildren(...cs) { el.children = [...cs]; },
      remove() {},
      focus() {},
      blur() {},
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; return Promise.resolve(); },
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
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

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
  scroller.getBoundingClientRect = () => {
    rectReadCount++;
    return { top: 0, left: 0, right: scroller.clientWidth, bottom: scroller.clientHeight, width: scroller.clientWidth, height: scroller.clientHeight };
  };

  let unreadSepNode = null;
  function rebuildLayout(html) {
    layoutNodes = [];
    unreadSepNode = null;
    let y = 20;
    const re = /id="unread-sep"|data-id="(e\d+|_p\d+|[a-z]+\d+)"/g;
    let m;
    while ((m = re.exec(html)) !== null) {
      if (m[0] === 'id="unread-sep"') {
        const sepY = y;
        const sep = makeEl("DIV", "unread-sep");
        sep.getBoundingClientRect = () => ({
          top: sepY - scroller.scrollTop,
          bottom: sepY + 24 - scroller.scrollTop,
          left: 0, right: 760, width: 760, height: 24,
        });
        unreadSepNode = sep;
        y += 32;
        continue;
      }
      const id = m[1];
      const h = rowHeights.get(id) ?? defaultRowHeight;
      const node = makeEl("DIV", "msg:" + id);
      node.dataset.id = id;
      node.y = y;
      node.h = h;
      node.getBoundingClientRect = () => {
        rectReadCount++;
        return {
          top: node.y - scroller.scrollTop,
          bottom: node.y + node.h - scroller.scrollTop,
          left: 0,
          right: 760,
          width: 760,
          height: node.h,
        };
      };
      node.closest = () => node;
      layoutNodes.push(node);
      y += h + 16;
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
    if (dm) return layoutNodes.find((n) => n.dataset.id === dm[1]) || null;
    return null;
  };
  threadBox.querySelectorAll = (sel) => {
    if (sel.includes(".msg[data-id]")) return layoutNodes;
    return [];
  };

  const docListeners = new Map();
  const doc = {
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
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

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (sharedStorage.has(k) ? sharedStorage.get(k) : null),
      setItem: (k, v) => sharedStorage.set(k, String(v)),
      removeItem: (k) => sharedStorage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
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
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: false, status: 401, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" }),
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
    "window.__unreadTest = {",
    "  setView: (v) => { view = v; },",
    "  setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "  setSup: (s) => { sup = normSup(s); },",
    "  renderSuper: (o) => renderSuper(o),",
    "  renderCalicoThreadsMenu: (info, es) => renderCalicoThreadsMenu(info, es),",
    "  openThreadDrawer: (r, f, a, o) => openThreadDrawer(r, f, a, o),",
    "  closeThreadDrawer: (o) => closeThreadDrawer(o),",
    "  syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
    "  switchNotebookTab: (tab) => switchNotebookTab(tab),",
    "  persistSidePanePref: (p) => persistSidePanePref(p),",
    "  maybeAdvanceReadByScroll: () => maybeAdvanceReadByScroll(viewScroller('calico')),",
    "  getNotesOpen: () => notesOpen,",
    "  getReadCursorId: () => readCursorId,",
    "  setReadCursorId: (id) => { readCursorId = id || ''; serverReadCursorId = id || ''; },",
    "  commitChatRead: (id, o) => commitChatRead(id, o),",
    "  markAllTopicsRead: () => markAllTopicsRead(),",
    "  dismissPending: (id) => dismissPending(id),",
    "  handleQuickOptionClick: (ev, o) => handleQuickOptionClick(ev, o),",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": expected IIFE closing");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + appSrc.slice(idx)), ctx, { filename: label });
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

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
  const parseRows = () => {
    const html = getEl("#calico-threads-list").innerHTML;
    return html.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  };
  const rowOf = (rootId) => parseRows().find((h) => h.includes('data-th-pick="' + rootId + '"')) || "";
  const rowOrder = () => parseRows().map((h) => (h.match(/data-th-pick="([^"]+)"/) || [])[1]);
  const nodeOf = (id) => layoutNodes.find((n) => n.dataset.id === id) || null;

  return {
    T: ctx.window.__unreadTest,
    ctx, doc, getEl, scroller, storage: sharedStorage,
    advanceTime, parseRows, rowOf, rowOrder, nodeOf,
    getRectReadCount: () => rectReadCount,
    resetRectReadCount: () => { rectReadCount = 0; },
    setDefaultRowHeight: (h) => { defaultRowHeight = h; },
  };
}

async function runSuite(label, appSrc) {
  const storage = new Map();
  const H = createHarness(label, appSrc, storage);
  const { T, ctx, getEl, scroller, advanceTime, rowOf, rowOrder, nodeOf } = H;
  const baseAt = Date.now() - 600000;
  const atSec = (s) => new Date(baseAt + s * 1000).toISOString();

  // ── 2) First load initializes baseline to latest entry: old history never lights up ──
  const initialEntries = [
    { id: "e1", role: "user", text: "排查话题A", at: atSec(10), topic: "话题A" },
    { id: "e2", role: "calico", text: "话题A 历史结论。", at: atSec(20), re: { entry: "e1" }, topic: "话题A" },
    { id: "e3", role: "user", text: "排查话题B", at: atSec(30), topic: "话题B" },
    { id: "e4", role: "calico", text: "话题B 历史结论。", at: atSec(40), re: { entry: "e3" }, topic: "话题B" },
    { id: "e5", role: "user", text: "排查话题C", at: atSec(50), topic: "话题C" },
    { id: "e6", role: "calico", text: "话题C 历史结论。", at: atSec(60), re: { entry: "e5" }, topic: "话题C" },
  ];
  T.setView("calico");
  T.setState({ agents: [] });
  T.setSup({ router: { status: "idle", alive: true }, entries: initialEntries, workers: [], pending: [] });
  ctx.window.CalicoI18n.setLang("zh");
  T.syncNotebookVisibility({ immediate: true });
  T.renderSuper({ force: true });

  assert.equal(storage.get("calico.topicRead"), undefined, label + ": no browser-local calico.topicRead is created");
  assert.equal(getEl("#open-notes-dot").hidden, true, label + ": old history without server read cursor must NOT light collapsed notebook dot");
  assert.equal(getEl("#calico-threads-dot").hidden, true, label + ": old history without server read cursor must NOT light 话题 tab dot");
  for (const rid of ["e1", "e3", "e5"]) {
    assert.ok(!rowOf(rid).includes('data-th-unread="1"'), label + ": old history " + rid + " must not be unread");
  }

  // Steady-state renderSuper fast path: 0 geometry reads when nothing is unread
  H.resetRectReadCount();
  T.renderSuper();
  assert.equal(H.getRectReadCount(), 0, label + ": steady-state renderSuper performs zero viewport geometry reads");

  // ── 3) Multi-topic concurrent completion burst derived directly from server last_read_entry_id ──
  const burstEntries = [
    ...initialEntries,
    { id: "e7", role: "calico", text: "话题A 完工交付：索引优化完成，P99 下降 42%。", at: atSec(110), re: { entry: "e2" }, topic: "话题A" },
    { id: "e8", role: "calico", text: "话题B 完工交付：导出任务已跑通并归档。", at: atSec(120), re: { entry: "e4" }, topic: "话题B" },
    { id: "e9", role: "calico", text: "话题C 完工交付：前端暗色对比度已校准。", at: atSec(130), re: { entry: "e6" }, topic: "话题C" },
  ];
  // User scrolled up inspecting earlier history when 3 topics complete concurrently:
  advanceTime(2500);
  scroller.scrollTop = 0;
  scroller.dispatch("scroll");
  T.setReadCursorId("e6");
  T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e6", entries: burstEntries, workers: [], pending: [] });
  T.renderSuper({ force: true });

  // Pending bar stays strictly hidden (ordinary reports never pollute todo bar above input!)
  assert.equal(getEl("#pending-wrap").hidden, true, label + ": plain completion reports must NOT enter pending todo bar");

  // All 3 topics after server watermark e6 light subtle unread dot + calm neutral 未读 cue:
  assert.ok(
    rowOf("e1").includes('data-th-unread="1"') &&
    rowOf("e1").includes('class="th-pop-dot is-unread"') &&
    rowOf("e1").includes('class="th-pop-main has-cue"') &&
    rowOf("e1").includes('<span class="th-pop-cue is-unread" aria-hidden="true">未读</span>'),
    label + ": completed Topic A after watermark e6 lights subtle unread dot + 未读 cue: " + rowOf("e1")
  );
  assert.ok(
    rowOf("e3").includes('data-th-unread="1"') &&
    rowOf("e3").includes('class="th-pop-dot is-unread"') &&
    rowOf("e3").includes('class="th-pop-main has-cue"') &&
    rowOf("e3").includes('<span class="th-pop-cue is-unread" aria-hidden="true">未读</span>'),
    label + ": completed Topic B after watermark e6 lights subtle unread dot + 未读 cue: " + rowOf("e3")
  );
  assert.ok(
    rowOf("e5").includes('data-th-unread="1"') &&
    rowOf("e5").includes('class="th-pop-dot is-unread"') &&
    rowOf("e5").includes('<span class="th-pop-cue is-unread" aria-hidden="true">未读</span>'),
    label + ": completed Topic C after watermark e6 lights subtle unread dot + 未读 cue: " + rowOf("e5")
  );
  assert.deepEqual(
    rowOrder(),
    ["e5", "e3", "e1"],
    label + ": all 3 newly replied topics sort newest unread first"
  );

  // Collapsed notebook expand button passes through tiny dot (zero numbers/text noise)
  T.persistSidePanePref("none");
  T.syncNotebookVisibility({ immediate: true });
  assert.equal(T.getNotesOpen(), false, label + ": notebook is collapsed");
  assert.equal(getEl("#open-notes-dot").hidden, false, label + ": collapsed 小本本 button shows tiny dot when unread exists");
  assert.equal(getEl("#open-notes-dot").classList.contains("is-unread-only"), true, label + ": unread-only collapsed dot uses softer is-unread-only class");
  assert.equal(getEl("#calico-threads-dot").hidden, false, label + ": 话题 tab dot shows when unread exists");
  assert.ok(
    getEl("#open-notes-btn").getAttribute("aria-label").includes("小本本") &&
    getEl("#open-notes-btn").getAttribute("aria-label").includes("未读"),
    label + ": collapsed button aria-label preserves visible name + unread cue"
  );

  // ── 4) 4-tier sort: Tier 0 pending > Tier 1 running worker > Tier 2 unread > Tier 3 history ──
  const tierEntries = [
    ...burstEntries,
    // Older Tier 0 pending (--opt)
    { id: "e10", role: "user", text: "准备灰度", at: atSec(70), topic: "灰度拍板" },
    { id: "e11", role: "calico", text: "选方案 1 还是方案 2？", at: atSec(75), re: { entry: "e10" }, topic: "灰度拍板", options: ["方案 1", "方案 2"] },
    // Running worker topic (user spoke last -> read, Tier 1 above unread)
    { id: "e12", role: "user", text: "跑压测回归", at: atSec(140), topic: "在跑压测" },
  ];
  const tierWorkers = [
    { name: "wk-bench", kind: "codex", status: "working", pane_id: "w1:p1", topic: "在跑压测", created_at: atSec(140) },
  ];
  const tierAgents = [
    { pane_id: "w1:p1", name: "wk-bench", kind: "codex", status: "working", is_agent: true },
  ];
  const tierPending = [
    { id: "e11", at: atSec(75), summary: "选方案 1 还是方案 2？", options: ["方案 1", "方案 2"] },
  ];
  T.setState({ agents: tierAgents });
  T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e6", entries: tierEntries, workers: tierWorkers, pending: tierPending });
  T.renderSuper({ force: true });
  assert.deepEqual(
    rowOrder(),
    ["e10", "e12", "e5", "e3", "e1"],
    label + ": 4-tier sort must place pending (e10) > running (e12) > unread (e5, e3, e1); got " + JSON.stringify(rowOrder())
  );
  assert.ok(
    rowOf("e10").includes('class="th-pop-cue is-opt"') && !rowOf("e10").includes("th-pop-cue is-unread"),
    label + ": pending topic shows 待拍板 cue instead of 未读: " + rowOf("e10")
  );
  assert.ok(
    !rowOf("e12").includes("th-pop-cue") && rowOf("e12").includes('data-th-active="1"'),
    label + ": running topic keeps dot only with no text cue: " + rowOf("e12")
  );
  assert.equal(getEl("#open-notes-dot").classList.contains("is-unread-only"), false, label + ": pending dot overrides is-unread-only when pending > 0");

  // Running / Calico-busy topics that are ALSO unread (inProgress && unread) must NOT render 未读 cue;
  // stuck unread topic must prioritize 卡住 cue over 未读.
  const busyUnreadEntries = [
    ...initialEntries,
    { id: "e12", role: "user", text: "跑压测回归", at: atSec(95), topic: "在跑压测" },
    { id: "e112", role: "calico", text: "第一轮压测已出，正在跑第二轮。", at: atSec(100), re: { entry: "e12" }, topic: "在跑压测" },
    { id: "e113", role: "calico", text: "补充指标已写入。", at: atSec(105), re: { entry: "e112" }, topic: "在跑压测" },
    { id: "e13", role: "user", text: "发版前检查", at: atSec(96), topic: "卡住话题" },
    { id: "e114", role: "calico", text: "已派出检查任务。", at: atSec(101), re: { entry: "e13" }, topic: "卡住话题" },
    { id: "e115", role: "calico", text: "需要确认凭据。", at: atSec(106), re: { entry: "e114" }, topic: "卡住话题" },
    { id: "e116", role: "user", text: "分析日志异常", at: atSec(97), topic: "处理中话题" },
    { id: "e117", role: "calico", text: "正在汇总异常堆栈。", at: atSec(102), re: { entry: "e116" }, topic: "处理中话题" },
    { id: "e118", role: "calico", text: "继续比对上下文。", at: atSec(107), re: { entry: "e117" }, topic: "处理中话题" },
    ...burstEntries.slice(initialEntries.length),
  ];
  T.setState({
    agents: [
      { pane_id: "w1:p1", name: "wk-bench", kind: "codex", status: "working", is_agent: true },
      { pane_id: "w1:p2", name: "wk-stuck", kind: "codex", status: "blocked", is_agent: true },
    ],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    last_read_entry_id: "e6",
    entries: busyUnreadEntries,
    msg_states: { e118: { state: "processing", since: atSec(107) } },
    workers: [
      { name: "wk-bench", kind: "codex", status: "working", pane_id: "w1:p1", topic: "在跑压测", created_at: atSec(95) },
      { name: "wk-stuck", kind: "codex", status: "blocked", pane_id: "w1:p2", topic: "卡住话题", created_at: atSec(96) },
    ],
    pending: [],
  });
  T.renderSuper({ force: true });
  assert.ok(
    rowOf("e12").includes('data-th-unread="1"') &&
    rowOf("e12").includes('data-th-active="1"') &&
    !rowOf("e12").includes("th-pop-cue"),
    label + ": in-progress unread topic keeps dot only without 未读 text cue: " + rowOf("e12")
  );
  assert.ok(
    rowOf("e13").includes('data-th-unread="1"') &&
    rowOf("e13").includes('data-th-stuck="1"') &&
    rowOf("e13").includes('class="th-pop-cue is-stuck"') &&
    !rowOf("e13").includes("th-pop-cue is-unread"),
    label + ": stuck unread topic prioritizes 卡住 cue over 未读: " + rowOf("e13")
  );
  assert.ok(
    rowOf("e116").includes('data-th-unread="1"') &&
    rowOf("e116").includes('data-th-calico-busy="1"') &&
    rowOf("e116").includes('class="th-pop-dot is-calico-busy"') &&
    !rowOf("e116").includes("th-pop-cue"),
    label + ": Calico-busy unread topic keeps breathing dot with no 未读 text cue: " + rowOf("e116")
  );

  // Clear pending & worker to continue unread clearing tests cleanly
  T.setState({ agents: [] });
  T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e6", entries: burstEntries, workers: [], pending: [] });
  T.renderSuper({ force: true });
  assert.equal(getEl("#open-notes-dot").hidden, false);
  assert.equal(getEl("#open-notes-dot").classList.contains("is-unread-only"), true);

  // ── 5) Opening Topic A drawer automatically advances authoritative watermark to e7 & clears Topic A ──
  // Hub reply to a topic read: the main cursor moves only to its last_read_entry_id.
  const readAck = (last) => { const b = JSON.stringify({ ok: true, last_read_entry_id: last, changed: true }); return Promise.resolve({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => JSON.parse(b), text: async () => b }); };
  const s5Reads = [], s5Fetch = ctx.fetch;
  ctx.fetch = (url, init = {}) => {
    if (url !== "/api/chat/read") return s5Fetch(url, init);
    s5Reads.push(JSON.parse(init.body));
    return readAck("e7"); // Topic A's e7 is the first unread after e6, so the Hub reads through it.
  };
  T.openThreadDrawer("e1", "e7", "e7", { immediate: true });
  assert.ok(!rowOf("e1").includes('data-th-unread="1"') && !rowOf("e1").includes("th-pop-cue"), label + ": opening Topic A drawer clears its unread dot and cue immediately");
  assert.deepEqual(s5Reads, [{ entry_id: "e7", topic: true, advance: true }], label + ": opening Topic A reports an advancing topic read to the Hub");
  assert.equal(T.getReadCursorId(), "e6", label + ": read cursor waits for the Hub's last_read_entry_id");
  await new Promise((r) => setImmediate(r));
  assert.ok(rowOf("e3").includes('data-th-unread="1"') && rowOf("e3").includes('class="th-pop-cue is-unread"'), label + ": Topic B (e8 > e7) remains unread after opening Topic A");
  assert.ok(rowOf("e5").includes('data-th-unread="1"'), label + ": Topic C (e9 > e7) remains unread after opening Topic A");
  assert.equal(getEl("#open-notes-dot").hidden, false, label + ": collapsed button dot stays lit while Topic B/C are still unread");
  assert.equal(T.getReadCursorId(), "e7", label + ": opening Topic A advances authoritative read cursor to e7");
  T.closeThreadDrawer({ immediate: true });

  // ── 6) Reload & cross-device sync: fresh browser hydrated only from server last_read_entry_id="e7" matches 100% ──
  const H2 = createHarness(label + " (reloaded)", appSrc, new Map());
  H2.T.setView("calico");
  H2.T.setState({ agents: [] });
  H2.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e7", entries: burstEntries, workers: [], pending: [] });
  H2.ctx.window.CalicoI18n.setLang("zh");
  H2.T.persistSidePanePref("none");
  H2.T.syncNotebookVisibility({ immediate: true });
  H2.T.renderSuper({ force: true });
  assert.ok(!H2.rowOf("e1").includes('data-th-unread="1"'), label + ": fresh device keeps Topic A read via server watermark e7");
  assert.ok(H2.rowOf("e3").includes('data-th-unread="1"'), label + ": fresh device preserves Topic B unread dot");
  assert.ok(H2.rowOf("e5").includes('data-th-unread="1"'), label + ": fresh device preserves Topic C unread dot");
  assert.equal(H2.getEl("#open-notes-dot").hidden, false, label + ": collapsed button dot stays lit for Topic B/C");

  // ── 7) Cross-device SSE watermark update (last_read_entry_id -> e9) clears remaining unread dots cleanly ──
  H2.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e9", entries: burstEntries, workers: [], pending: [] });
  H2.T.renderSuper({ force: true });
  assert.ok(!H2.rowOf("e3").includes('data-th-unread="1"') && !H2.rowOf("e3").includes("th-pop-cue"), label + ": server watermark e9 clears Topic B unread dot and cue");
  assert.ok(!H2.rowOf("e5").includes('data-th-unread="1"') && !H2.rowOf("e5").includes("th-pop-cue"), label + ": server watermark e9 clears Topic C unread dot and cue");
  assert.equal(H2.getEl("#open-notes-dot").hidden, true, label + ": collapsed notebook dot turns off once server watermark catches up");
  assert.equal(H2.getEl("#calico-threads-dot").hidden, true, label + ": 话题 tab dot turns off once server watermark catches up");
  assert.equal(H2.getEl("#open-notes-btn").classList.contains("has-unread"), false);
  assert.equal(H2.getEl("#open-notes-btn").getAttribute("aria-label"), "小本本");

  // ── 7b) The timeline read to e9 from Feishu, topics apart: only A was read; the end of the main chat reads the rest ──
  const HF = createHarness(label + " (topic floor)", appSrc, new Map());
  const floorReads = [];
  HF.ctx.fetch = ((next) => (url, init = {}) => {
    if (url !== "/api/chat/read") return next(url, init);
    floorReads.push(JSON.parse(init.body));
    const b = { ok: true, changed: true, last_read_entry_id: "e9", topic_read_floor: "e9" };
    return Promise.resolve({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => b, text: async () => JSON.stringify(b) });
  })(HF.ctx.fetch);
  const apart = { router: { status: "idle", alive: true }, last_read_entry_id: "e9", topic_read_floor: "e6", topic_read_cursors: { "话题a": "e7", e1: "e7" }, entries: burstEntries, workers: [], pending: [] };
  HF.T.setView("calico");
  HF.T.setState({ agents: [] });
  HF.T.setSup({ ...apart, last_read_entry_id: "e6", topic_read_cursors: {}, entries: initialEntries });
  HF.ctx.window.CalicoI18n.setLang("zh");
  HF.T.renderSuper({ force: true });
  HF.advanceTime(2500);
  HF.scroller.scrollTop = 0; // looking at earlier history
  HF.scroller.dispatch("scroll");
  HF.T.setSup(apart);
  HF.T.renderSuper({ force: true });
  assert.ok(!HF.rowOf("e1").includes('data-th-unread="1"'), label + " [floor]: Topic A is read by its own cursor");
  assert.ok(HF.rowOf("e3").includes('data-th-unread="1"') && HF.rowOf("e5").includes('data-th-unread="1"'), label + " [floor]: Topics B and C stay unread below the timeline's cursor");
  HF.advanceTime(2500);
  HF.scroller.scrollTop = HF.scroller.scrollHeight;
  HF.scroller.dispatch("scroll");
  HF.advanceTime(1500);
  assert.ok(floorReads.some((b) => b.entry_id === "e9" && !b.topic), label + " [floor]: the end of the main chat reports all read, " + JSON.stringify(floorReads));
  assert.ok(!HF.rowOf("e3").includes('data-th-unread="1"') && !HF.rowOf("e5").includes('data-th-unread="1"'), label + " [floor]: every topic is read at the end of the main chat");
  await new Promise((r) => setImmediate(r));
  floorReads.length = 0;
  HF.scroller.dispatch("scroll");
  HF.advanceTime(1500);
  assert.deepEqual(floorReads, [], label + " [floor]: what the Hub has acknowledged is not reported again");

  // ── 8) New unread replies after watermark e9 stay unread until watermark advances (no 1.4s client drift) ──
  const dEntry = { id: "e14", role: "calico", text: "话题D 刚完工汇报。", at: atSec(200), topic: "话题D" };
  const e15 = { id: "e15", role: "calico", text: "话题E 紧随其后汇报。", at: atSec(201), topic: "话题E" };
  const e16 = { id: "e16", role: "calico", text: "话题F 把前两条顶走。", at: atSec(202), topic: "话题F" };
  H2.advanceTime(2500);
  H2.scroller.scrollTop = 0;
  H2.scroller.dispatch("scroll");
  H2.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e9", entries: [...burstEntries, dEntry, e15, e16], workers: [], pending: [] });
  H2.T.renderSuper({ force: true });
  H2.advanceTime(1500);
  assert.ok(H2.rowOf("e14").includes('data-th-unread="1"'), label + ": Topic D stays unread while server watermark is e9");
  assert.ok(H2.rowOf("e15").includes('data-th-unread="1"'), label + ": Topic E stays unread while server watermark is e9");
  assert.ok(H2.rowOf("e16").includes('data-th-unread="1"'), label + ": Topic F stays unread while server watermark is e9");

  // ── 9) User replying in an unread topic clears its unread state naturally ──
  const userFollowE14 = { id: "e17", role: "user", text: "收到，话题D 辛苦！", at: atSec(210), re: { entry: "e14" }, topic: "话题D" };
  H2.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e9", entries: [...burstEntries, dEntry, e15, e16, userFollowE14], workers: [], pending: [] });
  H2.T.renderSuper({ force: true });
  assert.ok(!H2.rowOf("e14").includes('data-th-unread="1"'), label + ": user follow-up in Topic D clears Topic D unread state");
  assert.ok(H2.rowOf("e15").includes('data-th-unread="1"'), label + ": untouched Topic E remains unread");

  // English aria-label & unread cue check
  H2.ctx.window.CalicoI18n.setLang("en");
  H2.T.renderCalicoThreadsMenu();
  assert.ok(
    H2.getEl("#open-notes-btn").getAttribute("aria-label").includes("Notes") &&
    H2.getEl("#open-notes-btn").getAttribute("aria-label").includes("unread"),
    label + ": English aria-label preserves visible name Notes + unread cue"
  );
  assert.ok(
    H2.rowOf("e15").includes('<span class="th-pop-cue is-unread" aria-hidden="true">Unread</span>'),
    label + ": English completed unread topic renders calm Unread cue: " + H2.rowOf("e15")
  );

  // ── 10) Underlying markAllTopicsRead() API advances authoritative watermark and clears all unread indicators ──
  H2.ctx.window.CalicoI18n.setLang("zh");
  H2.T.renderCalicoThreadsMenu();
  H2.T.markAllTopicsRead();
  assert.equal(H2.T.getReadCursorId(), "e17", label + ": markAllTopicsRead advances read cursor to latest entry e17");
  assert.equal(H2.getEl("#open-notes-dot").hidden, true, label + ": markAllTopicsRead clears collapsed notebook dot when pending=0");
  assert.equal(H2.getEl("#calico-threads-dot").hidden, true, label + ": markAllTopicsRead clears 话题 tab dot when pending=0");
  assert.ok(!H2.rowOf("e15").includes('data-th-unread="1"') && !H2.rowOf("e15").includes("th-pop-cue"), label + ": Topic E unread dot and cue cleared by markAllTopicsRead");

  // ── 11) Authoritative server watermark controls all ages uniformly (no arbitrary 4h client decay drift) ──
  const H3 = createHarness(label + " (watermark)", appSrc, new Map());
  const hAgo = (h) => new Date(Date.now() - h * 3600000).toISOString();
  const decayEntries = [
    // Topic before readCursorId e25 -> read
    { id: "e20", role: "user", text: "凌晨任务一", at: hAgo(7), topic: "凌晨已过期话题" },
    { id: "e21", role: "calico", text: "正在跑", at: hAgo(6.5), re: { entry: "e20" }, topic: "凌晨已过期话题" },
    { id: "e22", role: "calico", text: "凌晨跑完了", at: hAgo(6.2), re: { entry: "e21" }, topic: "凌晨已过期话题" },
    { id: "e25", role: "user", text: "昨晚看到这里", at: hAgo(6) },
    // Old (>4h) topic AFTER readCursorId e25 -> stays unread until main cursor catches up!
    { id: "e30", role: "user", text: "夜间未读主线", at: hAgo(5.5), topic: "游标后旧话题" },
    { id: "e31", role: "calico", text: "开始处理", at: hAgo(5.3), re: { entry: "e30" }, topic: "游标后旧话题" },
    { id: "e32", role: "calico", text: "处理完成了", at: hAgo(5), re: { entry: "e31" }, topic: "游标后旧话题" },
    // Recent (<4h) topic AFTER readCursorId e25 -> unread until main cursor catches up!
    { id: "e40", role: "user", text: "近期主线", at: hAgo(1.5), topic: "近期未读话题" },
    { id: "e41", role: "calico", text: "处理中", at: hAgo(1.2), re: { entry: "e40" }, topic: "近期未读话题" },
    { id: "e42", role: "calico", text: "刚出结果", at: hAgo(1), re: { entry: "e41" }, topic: "近期未读话题" },
    // Bottom filler
    { id: "e50", role: "user", text: "最新消息", at: hAgo(0.1), topic: "当前会话" },
    { id: "e51", role: "calico", text: "当前底屏回复", at: hAgo(0.05), re: { entry: "e50" }, topic: "当前会话" },
    { id: "e52", role: "user", text: "收到", at: hAgo(0.01), re: { entry: "e51" }, topic: "当前会话" },
  ];
  H3.T.setView("calico");
  H3.T.setState({ agents: [] });
  H3.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e25", entries: decayEntries, workers: [], pending: [] });
  H3.ctx.window.CalicoI18n.setLang("zh");
  H3.T.renderSuper({ force: true });

  assert.ok(!H3.rowOf("e20").includes('data-th-unread="1"'), label + ": topic before readCursorId is read");
  assert.ok(H3.rowOf("e30").includes('data-th-unread="1"'), label + ": topic AFTER readCursorId stays unread");
  assert.ok(H3.rowOf("e40").includes('data-th-unread="1"'), label + ": recent topic AFTER readCursorId stays unread");

  // Catching up to bottom commits readCursorId -> e52, clearing ALL topics <= e52 cleanly!
  H3.T.commitChatRead("e52", { immediate: true });
  assert.ok(!H3.rowOf("e30").includes('data-th-unread="1"'), label + ": advancing readCursorId to e52 clears e30 immediately");
  assert.ok(!H3.rowOf("e40").includes('data-th-unread="1"'), label + ": advancing readCursorId to e52 clears e40 immediately (single source of truth)");

  // ── 12) Clicking --opt or --check at bottom advances authoritative watermark and clears unread ──
  const H4 = createHarness(label + " (opt-check-read)", appSrc, new Map());
  // /api/chat/read gets a real Hub read ack (changed:true) for the posted entry; other calls keep the pick mock.
  H4.ctx.fetch = async (url, init = {}) => url === "/api/chat/read"
    ? readAck(JSON.parse(init.body).entry_id)
    : { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e99", picked: true }), text: async () => '{"entry":"e99","picked":true}' };
  const optCheckEntries = [
    { id: "e10", role: "user", text: "拍板话题", at: hAgo(0.5), topic: "选项话题" },
    { id: "e11", role: "calico", text: "选哪个方案？", at: hAgo(0.4), re: { entry: "e10" }, topic: "选项话题", options: ["方案 A", "方案 B"] },
    { id: "e20", role: "user", text: "勾选话题", at: hAgo(0.3), topic: "待办话题" },
    { id: "e21", role: "calico", text: "空了核对一下", at: hAgo(0.25), re: { entry: "e20" }, topic: "待办话题", check: true },
    { id: "e30", role: "user", text: "底屏消息", at: hAgo(0.05), topic: "底屏" },
    { id: "e31", role: "calico", text: "底屏回复", at: hAgo(0.02), re: { entry: "e30" }, topic: "底屏" },
    { id: "e32", role: "user", text: "好", at: hAgo(0.01), re: { entry: "e31" }, topic: "底屏" },
  ];
  H4.T.setView("calico");
  H4.T.setState({ agents: [] });
  H4.T.setSup({
    router: { status: "idle", alive: true },
    last_read_entry_id: "e1",
    entries: optCheckEntries,
    workers: [],
    pending: [
      { id: "e11", at: hAgo(0.4), summary: "选哪个方案？", options: ["方案 A", "方案 B"] },
      { id: "e21", at: hAgo(0.25), summary: "空了核对一下", check: true },
    ],
  });
  H4.ctx.window.CalicoI18n.setLang("zh");
  H4.T.renderSuper({ force: true });
  assert.ok(H4.rowOf("e10").includes('data-th-unread="1"'), label + ": 选项话题 initially unread");
  assert.ok(H4.rowOf("e20").includes('data-th-unread="1"'), label + ": 待办话题 initially unread");

  // Simulate clicking --opt button on e11 -> watermark advances to e11 and clears 选项话题!
  const fakeGrp = { dataset: { entry: "e11" }, querySelectorAll: () => [] };
  const fakeOptBtn = { dataset: { opt: "方案 A" }, closest: (s) => (s.includes(".reply-opts") ? fakeGrp : fakeOptBtn) };
  await H4.T.handleQuickOptionClick({ target: { closest: (s) => (s.includes(".reply-opt") ? fakeOptBtn : null) }, preventDefault() {} });
  assert.ok(!H4.rowOf("e10").includes('data-th-unread="1"'), label + ": 选项话题 unread cleared on --opt click");

  // Clicking --check dismiss on e21 -> watermark advances to e21 and clears 待办话题!
  await H4.T.dismissPending("e21");
  assert.ok(!H4.rowOf("e20").includes('data-th-unread="1"'), label + ": 待办话题 unread cleared on --check click");

  // ── 13) Finished 1-2 msg Q&A & 1-msg truncated remnant demote to history/secondary section ──
  const H5 = createHarness(label + " (stubs)", appSrc, new Map());
  const stubEntries = [
    // 1-msg remnant truncated by 200-entry window (re.entry "e0" missing -> missingRoot, totalCount=2)
    { id: "e10", role: "calico", text: "首屏截断残片收尾。", at: hAgo(0.4), re: { entry: "e0", who: "你", text: "截断起点" }, topic: "首屏残片话题" },
    // 2-msg finished one-off Q&A (even pushed off-screen & recent -> must NOT hijack active zone)
    { id: "e12", role: "user", text: "一次性快问", at: hAgo(0.35), topic: "两轮碎壳问答" },
    { id: "e13", role: "calico", text: "一次性快答。", at: hAgo(0.3), re: { entry: "e12" }, topic: "两轮碎壳问答" },
    // Substantial 3-msg settled history topic (must sort AHEAD of 1-2 msg stubs in history!)
    { id: "e15", role: "user", text: "完整历史主线", at: hAgo(0.8), topic: "完整历史主线" },
    { id: "e16", role: "calico", text: "排查完成", at: hAgo(0.75), re: { entry: "e15" }, topic: "完整历史主线" },
    { id: "e17", role: "user", text: "收到辛苦", at: hAgo(0.7), re: { entry: "e16" }, topic: "完整历史主线" },
    // Active 1-msg topic WITH a running worker -> MUST stay in active zone!
    { id: "e19", role: "user", text: "新派出的在跑任务", at: hAgo(0.1), topic: "在跑单条任务" },
    // Bottom visible filler
    { id: "e25", role: "user", text: "底屏填充", at: hAgo(0.05) },
    { id: "e26", role: "calico", text: "底屏回复", at: hAgo(0.02), re: { entry: "e25" } },
    { id: "e27", role: "user", text: "好", at: hAgo(0.01), re: { entry: "e26" } },
  ];
  H5.T.setView("calico");
  H5.T.setState({ agents: [{ pane_id: "w1:p1", name: "wk-solo", kind: "codex", status: "working", is_agent: true }] });
  H5.T.setSup({
    router: { status: "idle", alive: true },
    last_read_entry_id: "e27",
    entries: stubEntries,
    workers: [{ name: "wk-solo", kind: "codex", status: "working", pane_id: "w1:p1", topic: "在跑单条任务", created_at: hAgo(0.1) }],
    pending: [],
  });
  H5.ctx.window.CalicoI18n.setLang("zh");
  H5.T.renderSuper({ force: true });

  const stubListHtml = H5.getEl("#calico-threads-list").innerHTML;
  const histSplitIdx = stubListHtml.indexOf("np-th-sec-inactive");
  assert.ok(histSplitIdx > 0, label + ": history section exists");
  const activePart = stubListHtml.slice(0, histSplitIdx);
  const histPart = stubListHtml.slice(histSplitIdx);

  assert.ok(activePart.includes('data-th-pick="e19"') && !activePart.includes('data-th-stub="1"'), label + ": running 1-msg worker topic stays in active zone");
  assert.ok(!activePart.includes('data-th-pick="e12"') && !activePart.includes('data-th-pick="e0"'), label + ": finished 2-msg Q&A & 1-msg truncated remnant must NOT appear in active zone");
  assert.ok(histPart.includes('data-th-pick="e12"') && H5.rowOf("e12").includes('data-th-stub="1"') && H5.rowOf("e12").includes("is-inactive"), label + ": finished 2-msg Q&A parked quietly in history section (not lost)");
  assert.ok(histPart.includes('data-th-pick="e0"') && H5.rowOf("e0").includes('data-th-stub="1"') && H5.rowOf("e0").includes("is-inactive"), label + ": 1-msg truncated remnant parked quietly in history section (not lost)");
  assert.ok(histPart.indexOf('data-th-pick="e15"') < histPart.indexOf('data-th-pick="e12"'), label + ": substantial >=3-msg history topic sorts ahead of newer 1-2 msg stub in history");

  // ── 14) Unread 1-2 msg topic MUST stay in active zone (topbar unread dot never diverges from active list) ──
  const H6 = createHarness(label + " (unread stub)", appSrc, new Map());
  H6.T.setView("calico");
  H6.T.setState({ agents: [{ pane_id: "w1:p1", name: "wk-solo", kind: "codex", status: "working", is_agent: true }] });
  H6.T.setSup({
    router: { status: "idle", alive: true },
    last_read_entry_id: "e11",
    entries: stubEntries,
    workers: [{ name: "wk-solo", kind: "codex", status: "working", pane_id: "w1:p1", topic: "在跑单条任务", created_at: hAgo(0.1) }],
    pending: [],
  });
  H6.ctx.window.CalicoI18n.setLang("zh");
  H6.T.renderSuper({ force: true });
  const unreadStubHtml = H6.getEl("#calico-threads-list").innerHTML;
  const unreadHistIdx = unreadStubHtml.indexOf("np-th-sec-inactive");
  const unreadActivePart = unreadHistIdx > 0 ? unreadStubHtml.slice(0, unreadHistIdx) : unreadStubHtml;
  assert.ok(unreadActivePart.includes('data-th-pick="e12"') && H6.rowOf("e12").includes('data-th-unread="1"') && H6.rowOf("e12").includes("is-active"), label + ": unread 2-msg topic stays in active zone instead of hiding in history");

  // ── 15) A6: Single ungrouped unread entry (totalCount===1, topic==="") clears immediately on open + out-of-order reads go to the Hub and come back after refresh + main-chat scroll-to-read clears visible unread topic ──
  const a6Storage = new Map();
  const H7 = createHarness(label + " (a6-single-and-persist)", appSrc, a6Storage);
  const a6Reads = [];
  const a6Fetch = H7.ctx.fetch;
  H7.ctx.fetch = (url, init = {}) => {
    if (url !== "/api/chat/read") return a6Fetch(url, init);
    a6Reads.push(JSON.parse(init.body));
    return readAck("e2"); // Skipped reads leave Topic X unread, so the Hub keeps its cursor at e2.
  };
  const a6Entries = [
    { id: "e1", role: "user", text: "旧消息", at: hAgo(2), topic: "旧话题" },
    { id: "e2", role: "calico", text: "旧结论", at: hAgo(1.9), re: { entry: "e1" }, topic: "旧话题" },
    // Earlier unread Topic X
    { id: "e3", role: "user", text: "问话题X", at: hAgo(1.2), topic: "话题X" },
    { id: "e4", role: "calico", text: "话题X 最新结论。", at: hAgo(1.1), re: { entry: "e3" }, topic: "话题X" },
    // Single ungrouped unread Calico reply (totalCount===1, topic==="")
    { id: "e5", role: "calico", text: "独立未归类提醒：镜像构建完成。", at: hAgo(0.8) },
    // Later unread Topic Y
    { id: "e6", role: "user", text: "问话题Y", at: hAgo(0.5), topic: "话题Y" },
    { id: "e7", role: "calico", text: "话题Y 最新结论。", at: hAgo(0.4), re: { entry: "e6" }, topic: "话题Y" },
  ];
  H7.T.setView("calico");
  H7.T.setState({ agents: [] });
  H7.T.setReadCursorId("e2");
  H7.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e2", entries: a6Entries, workers: [], pending: [] });
  H7.ctx.window.CalicoI18n.setLang("zh");
  H7.scroller.scrollTop = 0;
  H7.T.renderSuper({ force: true });
  assert.ok(H7.rowOf("e5").includes('data-th-unread="1"'), label + " [A6]: single ungrouped unread entry e5 starts unread in active zone");
  assert.ok(H7.rowOf("e3").includes('data-th-unread="1"') && H7.rowOf("e6").includes('data-th-unread="1"'), label + " [A6]: Topic X and Topic Y start unread");

  // Clicking single ungrouped unread entry e5 clears its unread dot immediately without skipping earlier Topic X!
  H7.T.openThreadDrawer("e5", "e5", "e5", { immediate: true });
  assert.ok(!H7.rowOf("e5").includes('data-th-unread="1"'), label + " [A6]: opening single ungrouped unread entry e5 clears its unread dot immediately");
  await new Promise((r) => setImmediate(r));
  assert.ok(H7.rowOf("e3").includes('data-th-unread="1"'), label + " [A6]: earlier Topic X remains unread after opening out-of-order e5");
  assert.equal(H7.T.getReadCursorId(), "e2", label + " [A6]: opening lone ungrouped e5 does not prematurely skip unread Topic X");
  H7.T.closeThreadDrawer({ immediate: true });

  // Out-of-order reads of e5 and Topic Y (e7) are reported to the Hub, which
  // keeps them in read_entry_ids (TestMarkTopicReadKeepsEarlierUnread); the browser stores none.
  H7.T.openThreadDrawer("e6", "e7", "e7", { immediate: true });
  assert.ok(!H7.rowOf("e6").includes('data-th-unread="1"'), label + " [A6]: opening Topic Y clears its unread dot");
  assert.deepEqual([...new Set(a6Reads.map((c) => c.entry_id))], ["e5", "e7"], label + " [A6]: out-of-order topic reads POST e5 and e7");
  assert.ok(a6Reads.every((c) => c.topic === true), label + " [A6]: topic reads are flagged for the Hub");
  assert.ok(!a6Storage.has("calico.topicRead"), label + " [A6]: topic reads are not kept in browser storage");
  H7.T.closeThreadDrawer({ immediate: true });

  const H7Reload = createHarness(label + " (a6-reloaded)", appSrc, a6Storage);
  H7Reload.T.setView("calico");
  H7Reload.T.setState({ agents: [] });
  H7Reload.T.setSup({ router: { status: "idle", alive: true }, last_read_entry_id: "e2", read_entry_ids: ["e5", "e7"], entries: a6Entries, workers: [], pending: [] });
  H7Reload.ctx.window.CalicoI18n.setLang("zh");
  H7Reload.scroller.scrollTop = 0;
  H7Reload.T.renderSuper({ force: true });
  assert.ok(!H7Reload.rowOf("e5").includes('data-th-unread="1"'), label + " [A6-reload]: single ungrouped e5 stays read across reload");
  assert.ok(!H7Reload.rowOf("e6").includes('data-th-unread="1"'), label + " [A6-reload]: Topic Y stays read across reload");
  assert.ok(H7Reload.rowOf("e3").includes('data-th-unread="1"'), label + " [A6-reload]: untouched Topic X remains unread across reload");

  // Scrolling Topic X (e4) into main-chat viewport clears its unread dot immediately!
  const e4Node = H7Reload.nodeOf("e4");
  assert.ok(e4Node, label + " [A6-scroll]: layout node for e4 exists");
  H7Reload.advanceTime(2500);
  H7Reload.scroller.scrollTop = Math.max(0, e4Node.y - 40);
  H7Reload.scroller.dispatch("scroll");
  assert.ok(!H7Reload.rowOf("e3").includes('data-th-unread="1"'), label + " [A6-scroll]: scrolling Topic X into viewport clears its unread dot immediately");
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAsset(tgt.file));
  }
  console.log("OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("topic unread dot contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected node test output: %s", string(out))
	}
}
