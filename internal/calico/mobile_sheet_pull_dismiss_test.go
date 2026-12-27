package calico

import (
	"path/filepath"
	"testing"
)

func TestWebMobileSheetPullFromTopDismiss(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebInlinedAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const threadSrc = bundle.readWebAppThreadJS();
const allAppSrc = bundle.readWebAllAppJS();
const quotaCssSrc = fs.readFileSync("web/quota.css", "utf8");
const quotaJsSrc = fs.readFileSync("web/quota.js", "utf8");

// ─── 1. Static CSS / JS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".side-drawer.is-sheet-spring"), name + " must define critically-damped spring-back rule");
  assert.ok(src.includes("dialog.sheet.is-dragging::backdrop"), name + " must fade modal dialog backdrop via CSS var on GPU");
  assert.ok(src.includes("dialog.sheet.is-drag-dismissing"), name + " must smoothly slide out drag-dismissed modal sheets");
  assert.ok(src.includes(".dir-pop.sheet.is-dragging") && src.includes(".pick-pop.sheet.is-dragging"), name + " must style dragging state for mobile picker sheets");
  assert.ok(src.includes(".wd-todo-sheet.is-dragging") && src.includes(".wd-todo-sheet.is-drag-dismissing"), name + " must style dragging & dismiss states for worker todo sheet");
  assert.ok(!/dialog\.sheet\.is-(?:dragging|drag-dismissing)[^{]*\{[^}]*backdrop-filter:/i.test(src), name + " must never paint backdrop-filter during sheet drag");
}
{
  const name = "web/quota.css", src = quotaCssSrc;
  assert.ok(src.includes("#quota-popover.is-sheet.is-sheet-spring"), name + " must define spring-back rule");
  assert.ok(src.includes("#quota-popover.is-sheet.is-drag-dismissed"), name + " must slide offscreen when drag-dismissed");
}
{
  const name = "web/app*.js", src = allAppSrc;
  for (const needle of [
    "scrollAreas: [$(\"#fv-body\")]",
    "scrollAreas: [$(\"#np-body\")]",
    "scrollAreas: [tdBodyEl]",
    "scrollAreas: [wdThreadEl, wdLogEl]",
    "scrollAreas: [$(\"#int-modal-body\")]",
    "scrollAreas: [sheet.querySelector(\".sheet-body\")]",
    "scrollAreas: [timerModal.querySelector(\".tm-sheet-body\")]",
    "scrollAreas: [memImportModal.querySelector(\".mem-io-body\")]",
    "scrollAreas: [pickPop]",
    "scrollAreas: [$(\"#dp-body\", dirPop)]",
    "scrollAreas: [$(\"#wd-todo-list\")]",
    "closeFilePane({ dismissAll: true })",
    "closeThreadDrawer({ dismissAll: true })",
    "closeWorkerDrawer({ dismissAll: true })",
    "function clearSheetWillChange(",
    "function promoteSheetWillChange(",
  ]) {
    assert.ok(src.includes(needle), name + " missing expected pull-to-dismiss contract: " + needle);
  }
}
{
  const name = "web/quota.js", src = quotaJsSrc;
  assert.ok(src.includes("const bodyZone = body || pop.querySelector?.(\".qp-body\")"), name + " must wire .qp-body pull-from-top dismiss");
}

// ─── 2. Runtime Node VM Tests (iPhone 390x844 Touch Pull Matrix & 0 Forced Reflow) ───
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

let nowMs = 2000;
let trackLayoutReads = false;
let layoutReadLog = [];
let reducedMotion = false;
let mockSelectionText = "";
let rafQueue = [];
let rafSeq = 1;
let timerSeq = 1;
const timers = new Map();

function flushRAF() {
  const batch = rafQueue.splice(0, rafQueue.length);
  for (const item of batch) {
    if (!item.canceled) item.fn(nowMs);
  }
  return batch.filter((x) => !x.canceled).length;
}
function advanceTimers(ms) {
  nowMs += ms;
  for (const [id, t] of [...timers.entries()]) {
    if (t.at <= nowMs) {
      timers.delete(id);
      t.fn();
    }
  }
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _transform = "", _opacity = "", _willChange = "", _transition = "";
  let _transformWrites = 0;
  let _offsetHeight = 776, _offsetWidth = 390, _scrollHeight = 1400, _clientHeight = 700;
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    scrollTop: 0, scrollWidth: 390, clientWidth: 390, offsetLeft: 0, offsetParent: {}, isConnected: true,
    parentElement: null,
    _qs: {}, _qsa: {}, _captured: [],
    get _transformWrites() { return _transformWrites; },
    set _transformWrites(v) { _transformWrites = v; },
    get offsetHeight() { if (trackLayoutReads) layoutReadLog.push("offsetHeight@" + id); return _offsetHeight; },
    set offsetHeight(v) { _offsetHeight = v; },
    get offsetWidth() { if (trackLayoutReads) layoutReadLog.push("offsetWidth@" + id); return _offsetWidth; },
    set offsetWidth(v) { _offsetWidth = v; },
    get scrollHeight() { if (trackLayoutReads) layoutReadLog.push("scrollHeight@" + id); return _scrollHeight; },
    set scrollHeight(v) { _scrollHeight = v; },
    get clientHeight() { if (trackLayoutReads) layoutReadLog.push("clientHeight@" + id); return _clientHeight; },
    set clientHeight(v) { _clientHeight = v; },
    style: {
      get transform() { return _transform; },
      set transform(v) { _transform = String(v); _transformWrites++; },
      get opacity() { return _opacity; },
      set opacity(v) { _opacity = String(v); },
      get willChange() { return _willChange; },
      set willChange(v) { _willChange = String(v); },
      get transition() { return _transition; },
      set transition(v) { _transition = String(v); },
      width: "", left: "", right: "", top: "", bottom: "", minWidth: "", maxWidth: "", maxHeight: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "id") el.id = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(type, fn, opt) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push({ fn, capture: !!(opt === true || opt?.capture) });
    },
    removeEventListener(type, fn) {
      const l = listeners.get(type);
      if (!l) return;
      const i = l.findIndex((x) => x.fn === fn);
      if (i >= 0) l.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      const e = {
        type, target: el, currentTarget: el, cancelable: true, defaultPrevented: false,
        stopped: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this.stopped = true; },
        composedPath: () => [el],
        ...ev,
      };
      for (const rec of [...(listeners.get(type) || [])]) rec.fn(e);
      return e;
    },
    querySelector(sel) {
      if (el._qs[sel]) return el._qs[sel];
      if (sel.startsWith("#")) return getEl(sel);
      const child = makeEl(id + ":" + sel);
      child.parentElement = el;
      el._qs[sel] = child;
      return child;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest(sel) {
      let cur = el;
      while (cur) {
        if (sel && cur.matches && cur.matches(sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
    matches(sel) {
      if (!sel) return false;
      for (const part of String(sel).split(",").map((s) => s.trim()).filter(Boolean)) {
        if (part === curTagMatch(el)) return true;
        if (part.startsWith("#") && el.id === part.slice(1)) return true;
        if (part.startsWith(".") && el.classList.contains(part.slice(1))) return true;
        if (part === "[data-no-sheet-pull]" && el.hasAttribute("data-no-sheet-pull")) return true;
      }
      return false;
    },
    contains(n) {
      let cur = n;
      while (cur) {
        if (cur === el) return true;
        cur = cur.parentElement;
      }
      return false;
    },
    setPointerCapture(pid) { el._captured.push(pid); },
    focus() {}, blur() {},
    showModal() { el.open = true; },
    close(rv = "") { el.open = false; el.returnValue = rv; el.dispatch("close"); },
    showPopover() { el._popOpen = true; },
    hidePopover() { el._popOpen = false; },
    append(...ns) { for (const n of ns) { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } } },
    appendChild(n) { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    removeChild(n) { return n; }, remove() {},
    getAnimations() { return []; },
    getBoundingClientRect() { if (trackLayoutReads) layoutReadLog.push("rect@" + id); return { top: 0, left: 0, right: 390, bottom: 776, width: 390, height: 776 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
function curTagMatch(el) { return (el.tagName || "DIV").toLowerCase(); }

const els = new Map();
function getEl(sel) {
  if (!els.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const tag = (id === "launch" || id === "int-modal" || id === "timer-modal" || id === "mem-import-modal" || id === "lightbox" || id === "mobile-connect-sheet") ? "DIALOG"
      : (id.endsWith("-input") || id === "l-prompt" || id === "input" ? "TEXTAREA" : "DIV");
    const el = makeEl(id, tag);
    el.parentElement = makeEl(id + ":parent");
    els.set(sel, el);
  }
  return els.get(sel);
}
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#file-view").hidden = true;
getEl("#file-scrim").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#notes-pane").classList.add("is-hidden");

// Wire parent-child trees needed by scroll ancestor checks and dialog forms
const fvView = getEl("#file-view");
const fvBody = getEl("#fv-body");
fvBody.parentElement = fvView;
const npPane = getEl("#notes-pane");
const npBody = getEl("#np-body");
npBody.parentElement = npPane;
const tdDrawer = getEl("#thread-drawer");
const tdBody = getEl("#td-body");
tdBody.parentElement = tdDrawer;
const wdDrawer = getEl("#worker-drawer");
const wdViewer = getEl("#wd-viewer");
const wdChat = getEl("#wd-chat");
const wdThread = getEl("#wd-thread");
const wdLog = getEl("#wd-log");
const wdDockWrap = getEl("#wd-dock-wrap");
const wdTodoSheet = getEl("#wd-todo-sheet");
const wdTodoList = getEl("#wd-todo-list");
wdViewer.parentElement = wdDrawer;
wdChat.parentElement = wdViewer;
wdThread.parentElement = wdChat;
wdLog.parentElement = wdViewer;
wdDockWrap.parentElement = wdDrawer;
wdTodoSheet.parentElement = wdDockWrap;
wdTodoList.parentElement = wdTodoSheet;
wdTodoSheet.offsetHeight = 260;

const intModal = getEl("#int-modal");
const intBody = getEl("#int-modal-body");
intBody.parentElement = intModal;
intModal.offsetHeight = 560;

const launchDlg = getEl("#launch");
const launchBody = launchDlg.querySelector(".sheet-body");
launchDlg.offsetHeight = 500;
const timerDlg = getEl("#timer-modal");
const timerBody = timerDlg.querySelector(".tm-sheet-body");
timerDlg.offsetHeight = 456;
const memDlg = getEl("#mem-import-modal");
const memBody = memDlg.querySelector(".mem-io-body");
memDlg.offsetHeight = 440;

const winListeners = new Map();
const docListeners = new Map();
const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false,
  querySelector: (s) => getEl(s),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createElement: (t) => makeEl("", t.toUpperCase()),
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  removeEventListener(t, fn) { const l = docListeners.get(t); if (l) docListeners.set(t, l.filter((x) => x !== fn)); },
};
doc.activeElement = doc.body;
const histEntries = [{ state: null, url: "http://127.0.0.1:7788/#/calico" }];
let histIdx = 0;
function applyHistUrl(url) {
  if (typeof url !== "string" || !url) return;
  const hashIdx = url.indexOf("#");
  if (hashIdx >= 0) ctx.location.hash = url.slice(hashIdx);
  ctx.location.href = url.startsWith("http") ? url : "http://127.0.0.1:7788/" + ctx.location.hash;
}
function firePopstate() {
  for (const fn of [...(winListeners.get("popstate") || [])]) fn({ type: "popstate", state: ctx.history.state });
}
const pullFiles = new Map([
  ["/tmp/pull/a.md", "# Doc A\n\nSee [Doc B](./b.md).\n"],
  ["/tmp/pull/b.md", "# Doc B\n\nNested markdown body.\n"],
]);
const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn, canceled: false }); return id; },
  cancelAnimationFrame: (id) => { for (const r of rafQueue) if (r.id === id) r.canceled = true; },
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: {
    get state() { return histEntries[histIdx].state; },
    get length() { return histEntries.length; },
    pushState(s, _, url) {
      histEntries.splice(histIdx + 1);
      histEntries.push({ state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || ctx.location.href });
      histIdx = histEntries.length - 1;
      applyHistUrl(url);
    },
    replaceState(s, _, url) {
      histEntries[histIdx] = { state: s ? JSON.parse(JSON.stringify(s)) : null, url: url || histEntries[histIdx].url };
      applyHistUrl(url);
    },
    go(delta) {
      const next = histIdx + delta;
      if (next < 0 || next >= histEntries.length || next === histIdx) return;
      histIdx = next;
      applyHistUrl(histEntries[histIdx].url);
      firePopstate();
    },
    back() { ctx.history.go(-1); },
  },
  navigator: { platform: "iPhone", userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 390, innerHeight: 844,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "pull-test-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => ({
    matches: (q.includes("prefers-reduced-motion: reduce") && reducedMotion)
      || (q.includes("max-width: 760px") && ctx.innerWidth <= 760)
      || (q.includes("max-width: 1000px") && ctx.innerWidth <= 1000)
      || (q.includes("max-width: 1180px") && ctx.innerWidth <= 1180),
    addEventListener() {},
  }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: !mockSelectionText, toString: () => mockSelectionText }),
  addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  removeEventListener(t, fn) { const l = winListeners.get(t); if (l) winListeners.set(t, l.filter((x) => x !== fn)); },
  dispatchEvent() {},
  fetch: async (url) => {
    const u = new URL(String(url), "http://127.0.0.1:7788");
    if (u.pathname === "/api/file") {
      const p = u.searchParams.get("path") || "";
      const text = pullFiles.get(p) || "# Sample\nhello";
      return {
        ok: true, status: 200,
        headers: {
          get: (k) => {
            const lk = k.toLowerCase();
            if (lk === "content-type") return "application/octet-stream";
            if (lk === "x-file-kind") return "text";
            if (lk === "x-file-size") return String(new Blob([text]).size);
            if (lk === "x-file-path") return encodeURIComponent(p);
            return "";
          },
        },
        blob: async () => new Blob([text]),
      };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true, entries: [], workers: [], turns: [] }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__pullTest = { route, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, getNotesOpen: () => notesOpen, setSidePaneOverlay: (v) => { sidePaneOverlay = v; }, syncNotebookVisibility, showFilePane, openFile, closeFilePane, openThreadDrawer, closeThreadDrawer, openWorkerDrawer, closeWorkerDrawer, getActiveThreadRoot: () => activeThreadRoot, getActiveWorkerKey: () => activeWorkerKey, getReturnStack: () => drawerReturnStack.map((x) => ({ ...x })), getFileNavStack: () => fileNavStack.map((x) => ({ ...x })), getFvCur: () => fvCur, setWdMode: (m) => { wdMode = m; wdPeekMode = m === 'screen' ? 'screen' : 'chat'; if (wdViewerEl) wdViewerEl.dataset.mode = m; }, setWdTodos: (items) => { wdTodosState = { items }; setWdTodoOpen(true); }, mountAppPanelsIfRegistered, pickPop, pickBack, dirPop, dirBack, setPickOpen: (s) => { pickOpen = s; }, setDirCtx: (c) => { dirCtx = c; }, pushNotesReturn: () => { pushDrawerReturn({ kind: 'notes', tab: 'notes', scrollTop: 96 }); syncDrawerBackButtons(); }, pushThreadReturn: () => { pushDrawerReturn({ kind: 'thread', entryId: 'e1', anchorId: 'e2', scrollTop: 80 }); syncDrawerBackButtons(); }, pushWorkerReturn: () => { pushDrawerReturn({ kind: 'worker', key: 'pull-worker', worker: 'pull-worker', paneId: 'p1', scrollTop: 64 }); syncDrawerBackButtons(); }, pushFileNav: (p = '/tmp/pull/a.md') => { fileNavStack.push({ path: p, reqPath: p, name: p.split('/').pop(), scrollTop: 40, scrollLeft: 0 }); pushDrawerHistoryDepth(totalDrawerReturnDepth()); syncDrawerBackButtons(); } };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  globalThis.__pullTest.setMemBusy = (v) => { memImportBusy = !!v; };\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__pullTest.mountAppPanelsIfRegistered();
const T = ctx.__pullTest;

T.setState({
  agents: [{ pane_id: "p1", name: "pull-worker", label: "下拉测试", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/a" }],
  machines: [], shells: [],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{ name: "pull-worker", label: "下拉测试", pane_id: "p1", status: "working", task: "验证", ended: false }],
  threads: [{ root_id: "e1", latest_id: "e2", title: "话题起点", total_count: 2, entry_ids: ["e1", "e2"], parent_ids: { e2: "e1" } }],
  entries: [
    { id: "e1", role: "user", text: "话题起点", at: "2026-12-03T01:00:00Z" },
    { id: "e2", role: "calico", text: "话题回复", at: "2026-12-03T01:01:00Z", re: { entry: "e1", who: "你", text: "话题起点" } },
  ],
});
T.route();
flushRAF();

function touchEv(target, points) {
  return { target, touches: points.map(([x, y]) => ({ clientX: x, clientY: y })) };
}

// ─── 2a) File/MD preview drawer: pull from top (< threshold) -> spring back + 0 layout reads ───
T.showFilePane();
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
fvBody.scrollTop = 0;
nowMs += 500;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
layoutReadLog = [];
trackLayoutReads = true;
fvView._transformWrites = 0;
let mv = null;
for (let i = 1; i <= 5; i++) {
  nowMs += 16;
  mv = fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 220 + i * 10]]));
}
assert.equal(mv.defaultPrevented, true, "downward pull at scrollTop=0 must call preventDefault to stop iOS rubber-band / PTR");
assert.equal(fvView._transformWrites, 0, "touchmove must batch writes into rAF");
assert.equal(layoutReadLog.length, 0, "0 layout reads during touchmove; got " + JSON.stringify(layoutReadLog));
flushRAF();
assert.equal(fvView._transformWrites, 1, "5 touchmoves coalesce to 1 translate3d write");
assert.equal(fvView.style.transform, "translate3d(0, 42px, 0)", "subtracts 8px slop cleanly (50 - 8 = 42px)");
assert.equal(fvView.classList.contains("is-dragging"), true);
assert.equal(getEl("#file-scrim").classList.contains("is-dragging"), true);
assert.ok(Number(getEl("#file-scrim").style.opacity) < 1 && Number(getEl("#file-scrim").style.opacity) > 0);
assert.equal(layoutReadLog.length, 0, "0 layout reads during rAF flush");

// Slow pause then lift -> elastic spring back, stays open
nowMs += 300;
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
trackLayoutReads = false;
assert.equal(layoutReadLog.length, 0, "0 layout reads on spring-back release");
assert.equal(fvView.classList.contains("is-dragging"), false);
assert.equal(fvView.classList.contains("is-sheet-spring"), true, "short slow release arms critically-damped spring-back");
assert.equal(fvView.style.transform, "");
assert.equal(fvView.hidden, false, "short slow pull keeps file drawer open");
fvView.dispatch("transitionend", { propertyName: "transform" });
assert.equal(fvView.classList.contains("is-sheet-spring"), false, "spring class clears on transitionend");

// ─── 2b) File/MD preview drawer: non-top scrollTop > 0 must NOT hijack ───
fvBody.scrollTop = 120;
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
nowMs += 16;
const mvMid = fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 360]]));
flushRAF();
assert.equal(mvMid.defaultPrevented, false, "scrolled content (scrollTop > 0) must never preventDefault");
assert.equal(fvView.classList.contains("is-dragging"), false, "scrolled content must never enter .is-dragging");
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
assert.equal(fvView.hidden, false);

// ─── 2c) Nested CSV scroller guard (.csv-wrap.scrollTop > 0 blocks, === 0 allows) ───
fvBody.scrollTop = 0;
const csvWrap = makeEl("csv-wrap");
csvWrap.classList.add("csv-wrap");
csvWrap.parentElement = fvBody;
csvWrap.scrollTop = 80;
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(csvWrap, [[195, 220]]));
nowMs += 16;
fvBody.dispatch("touchmove", touchEv(csvWrap, [[195, 360]]));
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), false, "nested scrolled .csv-wrap must not hijack scroll");
fvBody.dispatch("touchend", { target: csvWrap, touches: [] });

// ─── 2d) Horizontal code/table swipe guard (|dy| <= |dx| * 1.3) ───
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
nowMs += 16;
const mvHoriz = fvBody.dispatch("touchmove", touchEv(fvBody, [[240, 240]])); // dx=45, dy=20 -> 20 <= 45*1.3
assert.equal(mvHoriz.defaultPrevented, false, "horizontal code/table swipe must not preventDefault");
nowMs += 16;
const mvDrift = fvBody.dispatch("touchmove", touchEv(fvBody, [[245, 390]])); // later vertical drift stays rejected
assert.equal(mvDrift.defaultPrevented, false, "rejected horizontal swipe must never re-arm mid-touch");
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), false);
fvBody.dispatch("touchend", { target: fvBody, touches: [] });

// ─── 2e) Upward scroll from top then pull down in same touch stays rejected ───
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 300]]));
nowMs += 16;
fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 285]])); // dy = -15 (scrolling down doc)
nowMs += 16;
const mvRebound = fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 440]]));
flushRAF();
assert.equal(mvRebound.defaultPrevented, false);
assert.equal(fvView.classList.contains("is-dragging"), false, "scrolling up first then reversing must not hijack");
fvBody.dispatch("touchend", { target: fvBody, touches: [] });

// ─── 2f) Long-press text selection guard (> 320ms hold) & active selection guard ───
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
nowMs += 360; // finger held still > 320ms
const mvLong = fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 340]]));
flushRAF();
assert.equal(mvLong.defaultPrevented, false, "long-press (>320ms) must not hijack text selection");
assert.equal(fvView.classList.contains("is-dragging"), false);
fvBody.dispatch("touchend", { target: fvBody, touches: [] });

mockSelectionText = "selected prose";
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
nowMs += 16;
fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 340]]));
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), false, "active text selection must not trigger sheet pull");
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
mockSelectionText = "";

// ─── 2g) Multi-touch pinch mid-drag aborts cleanly without dismissing ───
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 220]]));
nowMs += 16;
fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 280]]));
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), true);
nowMs += 16;
fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 320], [260, 320]])); // 2nd finger lands
assert.equal(fvView.classList.contains("is-dragging"), false, "2nd finger cancels drag");
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
assert.equal(fvView.hidden, false, "pinch abort never dismisses drawer");

// ─── 2h) Fast downward flick dismisses File/MD drawer, clears return & file-nav stacks, and goes straight to main chat (#t23932) ───
const histBefore2h = histIdx;
T.pushNotesReturn();
T.pushFileNav("/tmp/pull/a.md");
assert.equal(T.getReturnStack().length, 1);
assert.equal(T.getFileNavStack().length, 1);
assert.equal(getEl("#fv-return").hidden, false);
assert.equal(histIdx, histBefore2h + 2);
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 200]]));
nowMs += 20;
fvBody.dispatch("touchmove", touchEv(fvBody, [[196, 232]]));
nowMs += 20;
fvBody.dispatch("touchmove", touchEv(fvBody, [[196, 268]])); // moved = 60px (< threshold 96), vy ~ 1.5 px/ms!
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), true);
nowMs += 10;
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
advanceTimers(400);
assert.equal(fvView.hidden, true, "fast downward flick dismisses file drawer");
assert.equal(T.getNotesOpen(), false, "pull-dismissing file drawer must NOT reopen 小本本");
assert.equal(T.getReturnStack().length, 0, "pull-dismissing file drawer clears drawerReturnStack");
assert.equal(T.getFileNavStack().length, 0, "pull-dismissing file drawer clears fileNavStack");
assert.equal(getEl("#fv-return").hidden, true, "pull-dismissing file drawer hides #fv-return");
assert.equal(histIdx, histBefore2h, "pull-dismissing unwinds all synthetic drawer history depths");

// ─── 2h2) Nested pull-dismiss matrix vs top-left ← back button (#t23932) ───
// (1) 小本本 -> MD A -> MD B -> click top-left ← (#fv-return) STILL returns step-by-step (MD B -> MD A -> 小本本)!
const histBeforeBack = histIdx;
T.showFilePane({ returnTo: { kind: "notes", tab: "notes", scrollTop: 88 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
T.pushFileNav("/tmp/pull/a.md");
assert.equal(T.getReturnStack().length, 1);
assert.equal(T.getFileNavStack().length, 1);
assert.equal(getEl("#fv-return").hidden, false);
assert.equal(getEl("#fv-return").classList.contains("is-file-nav"), true);
assert.equal(histIdx, histBeforeBack + 2);
getEl("#fv-return").dispatch("click");
flushRAF(); advanceTimers(400);
assert.equal(fvView.hidden, false, "first ← pops MD B back to MD A and keeps file drawer open");
assert.equal(T.getFileNavStack().length, 0, "first ← pops fileNavStack");
assert.equal(T.getReturnStack().length, 1, "first ← keeps outer 小本本 return entry");
assert.equal(getEl("#fv-return").classList.contains("is-file-nav"), false);
assert.equal(getEl("#fv-return-label").textContent, "小本本");
assert.equal(histIdx, histBeforeBack + 1, "first ← unwinds 1 history depth");
getEl("#fv-return").dispatch("click");
flushRAF(); advanceTimers(400);
assert.equal(fvView.hidden, true, "second ← closes file drawer");
assert.equal(T.getNotesOpen(), true, "second ← returns to 小本本");
assert.equal(T.getReturnStack().length, 0, "second ← pops return stack");
assert.equal(histIdx, histBeforeBack, "second ← unwinds remaining synthetic history");

// (2) 话题 -> MD: pull-dismiss clears stack & does NOT reopen #thread-drawer
T.setSidePaneOverlay("");
T.syncNotebookVisibility({ immediate: true });
const histBeforeThreadMd = histIdx;
T.showFilePane({ returnTo: { kind: "thread", entryId: "e1", anchorId: "e2", scrollTop: 60 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
assert.equal(getEl("#fv-return-label").textContent, "话题起点");
fvBody.scrollTop = 0;
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[195, 200]]));
nowMs += 20;
fvBody.dispatch("touchmove", touchEv(fvBody, [[195, 340]]));
flushRAF();
nowMs += 16;
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
advanceTimers(400);
assert.equal(fvView.hidden, true);
assert.equal(T.getActiveThreadRoot(), null, "pull-dismissing Thread->MD must NOT reopen #thread-drawer");
assert.equal(tdDrawer.hidden, true);
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBeforeThreadMd);

// (3) Worker -> MD: pull-dismiss via header/handle drag clears stack & does NOT reopen #worker-drawer
const histBeforeWorkerMd = histIdx;
T.showFilePane({ returnTo: { kind: "worker", key: "pull-worker", worker: "pull-worker", paneId: "p1", scrollTop: 72 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
assert.equal(getEl("#fv-return-label").textContent, "任务");
const fvHandle = getEl("#fv-handle");
nowMs += 300;
fvHandle.dispatch("pointerdown", { target: fvHandle, pointerId: 31, pointerType: "touch", clientX: 195, clientY: 100 });
nowMs += 40;
fvHandle.dispatch("pointermove", { target: fvHandle, pointerId: 31, pointerType: "touch", clientX: 195, clientY: 260 });
flushRAF();
nowMs += 20;
fvHandle.dispatch("pointerup", { target: fvHandle, pointerId: 31, pointerType: "touch", clientX: 195, clientY: 260 });
advanceTimers(400);
assert.equal(fvView.hidden, true);
assert.equal(T.getActiveWorkerKey(), null, "pull-dismissing Worker->MD must NOT reopen #worker-drawer");
assert.equal(wdDrawer.hidden, true);
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBeforeWorkerMd);

// ─── 2i) Notes pane (#np-body) pull-from-top dismisses cleanly and clears any stale stack ───
T.setSidePaneOverlay("notes");
T.syncNotebookVisibility({ immediate: true });
assert.equal(T.getNotesOpen(), true);
npBody.scrollTop = 0;
nowMs += 300;
npBody.dispatch("touchstart", touchEv(npBody, [[195, 200]]));
nowMs += 24;
npBody.dispatch("touchmove", touchEv(npBody, [[195, 340]]));
flushRAF();
assert.equal(npPane.classList.contains("is-dragging"), true);
nowMs += 16;
npBody.dispatch("touchend", { target: npBody, touches: [] });
advanceTimers(350);
assert.equal(T.getNotesOpen(), false, "pulling #np-body from top dismisses 小本本");
assert.equal(T.getReturnStack().length, 0);
assert.equal(T.getFileNavStack().length, 0);

// ─── 2j) Thread drawer (#td-body) opened from 小本本: pull-from-top dismisses straight to main chat without reopening 小本本 ───
const histBeforeTd = histIdx;
T.openThreadDrawer("e1", "e2", "", { returnTo: { kind: "notes", tab: "threads", scrollTop: 110 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
assert.equal(getEl("#td-return").hidden, false);
assert.equal(T.getReturnStack().length, 1);
tdBody.scrollTop = 0;
nowMs += 300;
tdBody.dispatch("touchstart", touchEv(tdBody, [[195, 200]]));
nowMs += 24;
tdBody.dispatch("touchmove", touchEv(tdBody, [[195, 340]]));
flushRAF();
assert.equal(tdDrawer.classList.contains("is-dragging"), true);
nowMs += 16;
tdBody.dispatch("touchend", { target: tdBody, touches: [] });
advanceTimers(400);
assert.equal(tdDrawer.hidden, true, "pulling #td-body from top dismisses topic thread drawer");
assert.equal(T.getNotesOpen(), false, "pull-dismissing 小本本->话题 must NOT reopen 小本本");
assert.equal(T.getReturnStack().length, 0, "pull-dismissing #thread-drawer clears return stack");
assert.equal(getEl("#td-return").hidden, true);
assert.equal(histIdx, histBeforeTd);

// Contrast: clicking top-left ← (#td-return) still returns to 小本本
T.openThreadDrawer("e1", "e2", "", { returnTo: { kind: "notes", tab: "threads", scrollTop: 110 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
getEl("#td-return").dispatch("click");
flushRAF(); advanceTimers(400);
assert.equal(tdDrawer.hidden, true);
assert.equal(T.getNotesOpen(), true, "clicking #td-return still returns to 小本本");
T.setSidePaneOverlay("");
T.syncNotebookVisibility({ immediate: true });

// ─── 2k) Worker drawer conflict matrix + nested return stack + #wd-todo-sheet independence ───
const histBeforeWd = histIdx;
T.openThreadDrawer("e1", "e2", "", { returnTo: { kind: "notes", tab: "notes", scrollTop: 50 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
T.openWorkerDrawer({ worker: "pull-worker", returnTo: { kind: "thread", entryId: "e1", anchorId: "e2", scrollTop: 40 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
assert.equal(T.getReturnStack().length, 2, "2-level return stack [notes, thread] active under Worker drawer");
assert.equal(getEl("#wd-return").hidden, false);
wdThread.scrollTop = 0;
wdThread._awaitingLoad = false;
wdThread._loadingEarlier = false;
// Case 1: has earlier history -> must NOT hijack #wd-thread pull
wdThread._liveEarlier = 40;
T.setWdMode("chat");
nowMs += 300;
wdThread.dispatch("touchstart", touchEv(wdThread, [[195, 200]]));
nowMs += 20;
wdThread.dispatch("touchmove", touchEv(wdThread, [[195, 350]]));
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), false, "worker chat with earlier history must not hijack pull-to-load-earlier");
wdThread.dispatch("touchend", { target: wdThread, touches: [] });

// Case 2: xterm screen mode -> must NOT hijack content pull
wdThread._liveEarlier = 0;
T.setWdMode("screen");
nowMs += 300;
wdThread.dispatch("touchstart", touchEv(wdThread, [[195, 200]]));
nowMs += 20;
wdThread.dispatch("touchmove", touchEv(wdThread, [[195, 350]]));
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), false, "worker xterm screen mode must not hijack content pull");
wdThread.dispatch("touchend", { target: wdThread, touches: [] });

// Case 3: nested #wd-todo-sheet pull closes todo sheet WITHOUT closing #worker-drawer or disturbing return stack
T.setWdMode("chat");
T.setWdTodos([{ content: "Step 1", status: "in_progress" }]);
assert.equal(wdDockWrap.classList.contains("is-todo-open"), true);
wdTodoList.scrollTop = 0;
nowMs += 300;
wdTodoList.dispatch("touchstart", touchEv(wdTodoList, [[195, 500]]));
nowMs += 20;
const todoMv = wdTodoList.dispatch("touchmove", touchEv(wdTodoList, [[195, 610]]));
flushRAF();
assert.equal(todoMv.stopped, true, "todo sheet stops propagation so parent worker drawer is unaffected");
assert.equal(wdTodoSheet.classList.contains("is-dragging"), true);
assert.equal(wdDrawer.classList.contains("is-dragging"), false);
nowMs += 16;
wdTodoList.dispatch("touchend", { target: wdTodoList, touches: [] });
advanceTimers(300);
assert.equal(wdDockWrap.classList.contains("is-todo-open"), false, "pulling #wd-todo-list dismisses todo sheet");
assert.equal(wdDrawer.hidden, false, "parent worker drawer remains open");
assert.equal(T.getReturnStack().length, 2, "dismissing #wd-todo-sheet does not pop or disturb outer return stack");
assert.equal(T.getNotesOpen(), false);
assert.equal(T.getActiveThreadRoot(), null);

// Case 4: worker chat with NO more earlier history (earlierCursor === 0) -> dismisses straight to main chat & clears [notes, thread] stack!
wdThread._liveEarlier = 0;
nowMs += 300;
wdThread.dispatch("touchstart", touchEv(wdThread, [[195, 200]]));
nowMs += 20;
wdThread.dispatch("touchmove", touchEv(wdThread, [[195, 350]]));
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), true, "worker chat with no earlier history allows pull-from-top");
nowMs += 16;
wdThread.dispatch("touchend", { target: wdThread, touches: [] });
advanceTimers(400);
assert.equal(wdDrawer.hidden, true, "worker drawer dismisses when no earlier history remains");
assert.equal(T.getActiveThreadRoot(), null, "pull-dismissing Worker does NOT reopen #thread-drawer");
assert.equal(T.getNotesOpen(), false, "pull-dismissing Worker does NOT reopen #notes-pane");
assert.equal(T.getReturnStack().length, 0, "pull-dismissing Worker clears full return stack");
assert.equal(getEl("#wd-return").hidden, true);
assert.equal(histIdx, histBeforeWd, "pull-dismissing Worker unwinds all synthetic drawer history depths");

// Case 5: worker log mode with nested return stack -> dismisses straight to main chat & clears stack!
T.openWorkerDrawer({ worker: "pull-worker", returnTo: { kind: "notes", tab: "notes", scrollTop: 30 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
T.setWdMode("log");
wdLog.scrollTop = 0;
nowMs += 300;
wdLog.dispatch("touchstart", touchEv(wdLog, [[195, 200]]));
nowMs += 20;
wdLog.dispatch("touchmove", touchEv(wdLog, [[195, 350]]));
flushRAF();
assert.equal(wdDrawer.classList.contains("is-dragging"), true);
nowMs += 16;
wdLog.dispatch("touchend", { target: wdLog, touches: [] });
advanceTimers(400);
assert.equal(wdDrawer.hidden, true, "worker log mode dismisses on pull-from-top");
assert.equal(T.getNotesOpen(), false, "pull-dismissing Worker log mode does NOT reopen 小本本");
assert.equal(T.getReturnStack().length, 0);

// Case 6: contrast — clicking top-left ← on Worker (stack [notes, thread]) returns step-by-step: Worker -> Thread -> 小本本
const histBeforeWdBack = histIdx;
T.openThreadDrawer("e1", "e2", "", { returnTo: { kind: "notes", tab: "notes", scrollTop: 55 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
T.openWorkerDrawer({ worker: "pull-worker", returnTo: { kind: "thread", entryId: "e1", anchorId: "e2", scrollTop: 42 } });
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
assert.equal(T.getReturnStack().length, 2);
getEl("#wd-return").dispatch("click");
flushRAF(); advanceTimers(400);
assert.equal(wdDrawer.hidden, true);
assert.equal(T.getActiveThreadRoot(), "e1", "clicking #wd-return returns one level to #thread-drawer");
assert.equal(T.getReturnStack().length, 1);
assert.equal(getEl("#td-return-label").textContent, "小本本");
getEl("#td-return").dispatch("click");
flushRAF(); advanceTimers(400);
assert.equal(tdDrawer.hidden, true);
assert.equal(T.getNotesOpen(), true, "clicking #td-return returns next level to 小本本");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBeforeWdBack);
T.setSidePaneOverlay("");
T.syncNotebookVisibility({ immediate: true });

// ─── 2l) Modal <dialog class="sheet"> bottom sheets (#int-modal, #launch, #timer-modal, #mem-import-modal) ───
intModal.showModal();
intBody.scrollTop = 0;
nowMs += 300;
intBody.dispatch("touchstart", touchEv(intBody, [[195, 320]]));
nowMs += 20;
intBody.dispatch("touchmove", touchEv(intBody, [[195, 470]]));
flushRAF();
assert.equal(intModal.classList.contains("is-dragging"), true);
assert.ok(Number(intModal.style.getPropertyValue("--sheet-backdrop-opacity")) < 1, "dialog::backdrop fades via CSS custom property");
nowMs += 16;
intBody.dispatch("touchend", { target: intBody, touches: [] });
assert.equal(intModal.classList.contains("is-drag-dismissing"), true, "dialog plays smooth off-screen slide-out before close()");
advanceTimers(300);
assert.equal(intModal.open, false, "#int-modal closes cleanly after slide-out");

// #launch: textarea excluded, normal .sheet-body dismisses
launchDlg.showModal();
launchBody.scrollTop = 0;
const lPrompt = makeEl("l-prompt", "TEXTAREA");
lPrompt.parentElement = launchBody;
nowMs += 200;
launchBody.dispatch("touchstart", touchEv(lPrompt, [[195, 400]]));
nowMs += 20;
launchBody.dispatch("touchmove", touchEv(lPrompt, [[195, 560]]));
flushRAF();
assert.equal(launchDlg.classList.contains("is-dragging"), false, "textarea inside #launch must not trigger pull-to-dismiss");
launchBody.dispatch("touchend", { target: lPrompt, touches: [] });

nowMs += 200;
launchBody.dispatch("touchstart", touchEv(launchBody, [[195, 340]]));
nowMs += 20;
launchBody.dispatch("touchmove", touchEv(launchBody, [[195, 500]]));
flushRAF();
assert.equal(launchDlg.classList.contains("is-dragging"), true);
nowMs += 16;
launchBody.dispatch("touchend", { target: launchBody, touches: [] });
advanceTimers(300);
assert.equal(launchDlg.open, false, "#launch closes cleanly after slide-out");

// #timer-modal
timerDlg.showModal();
timerBody.scrollTop = 0;
nowMs += 200;
timerBody.dispatch("touchstart", touchEv(timerBody, [[195, 360]]));
nowMs += 20;
timerBody.dispatch("touchmove", touchEv(timerBody, [[195, 520]]));
flushRAF();
assert.equal(timerDlg.classList.contains("is-dragging"), true);
nowMs += 16;
timerBody.dispatch("touchend", { target: timerBody, touches: [] });
advanceTimers(300);
assert.equal(timerDlg.open, false, "#timer-modal closes cleanly");

// #mem-import-modal: blocked while busy, allowed when idle
memDlg.showModal();
memBody.scrollTop = 0;
T.setMemBusy(true);
nowMs += 200;
memBody.dispatch("touchstart", touchEv(memBody, [[195, 360]]));
nowMs += 20;
memBody.dispatch("touchmove", touchEv(memBody, [[195, 520]]));
flushRAF();
assert.equal(memDlg.classList.contains("is-dragging"), false, "busy #mem-import-modal must not drag-dismiss");
memBody.dispatch("touchend", { target: memBody, touches: [] });
T.setMemBusy(false);
nowMs += 200;
memBody.dispatch("touchstart", touchEv(memBody, [[195, 360]]));
nowMs += 20;
memBody.dispatch("touchmove", touchEv(memBody, [[195, 520]]));
flushRAF();
assert.equal(memDlg.classList.contains("is-dragging"), true);
nowMs += 16;
memBody.dispatch("touchend", { target: memBody, touches: [] });
advanceTimers(300);
assert.equal(memDlg.open, false, "idle #mem-import-modal closes cleanly");

// ─── 2m) Mobile picker bottom sheets (pickPop.sheet & dirPop.sheet) ───
const fakeSel = makeEl("fake-sel", "SELECT");
fakeSel._pick = makeEl("fake-pick-btn", "BUTTON");
T.setPickOpen(fakeSel);
T.pickPop.hidden = false;
T.pickPop.classList.add("sheet");
T.pickPop.scrollTop = 0;
T.pickPop.offsetHeight = 320;
nowMs += 200;
T.pickPop.dispatch("touchstart", touchEv(T.pickPop, [[195, 520]]));
nowMs += 20;
T.pickPop.dispatch("touchmove", touchEv(T.pickPop, [[195, 650]]));
flushRAF();
assert.equal(T.pickPop.classList.contains("is-dragging"), true);
nowMs += 16;
T.pickPop.dispatch("touchend", { target: T.pickPop, touches: [] });
advanceTimers(300);
assert.equal(T.pickPop.hidden, true, "pickPop.sheet closes cleanly on pull-from-top");

// ─── 2n) Tablet/Desktop width (> 760px): content pull completely inactive ───
ctx.innerWidth = 1024;
T.showFilePane();
flushRAF(); flushRAF(); advanceTimers(400); flushRAF();
fvBody.scrollTop = 0;
nowMs += 200;
fvBody.dispatch("touchstart", touchEv(fvBody, [[700, 200]]));
nowMs += 20;
fvBody.dispatch("touchmove", touchEv(fvBody, [[700, 380]]));
flushRAF();
assert.equal(fvView.classList.contains("is-dragging"), false, "no bottom-sheet pull-from-top at width > 760px");
fvBody.dispatch("touchend", { target: fvBody, touches: [] });
ctx.innerWidth = 390;

// ─── 3. Quota Mobile Sheet .qp-body Pull-from-Top & Zero-Reflow Test ───
const qEls = new Map();
let qTrackReads = false, qReadCount = 0, qRafQueue = [];
function makeQEl(id) {
  const ls = new Map(), attrs = new Map(), styles = new Map();
  let popOpen = false, tfWrites = 0, _tf = "", _wc = "";
  const el = {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false, scrollTop: 0,
    classList: makeClassList(),
    get _tfWrites() { return tfWrites; },
    set _tfWrites(v) { tfWrites = v; },
    get offsetHeight() { if (qTrackReads) qReadCount++; return 420; },
    style: {
      get transform() { return _tf; },
      set transform(v) { _tf = String(v); tfWrites++; },
      get willChange() { return _wc; },
      set willChange(v) { _wc = String(v); },
      left: "", right: "", top: "", bottom: "", opacity: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
    },
    _qs: {},
    querySelector(s) { if (!el._qs[s]) el._qs[s] = makeQEl(id + ":" + s); return el._qs[s]; },
    addEventListener(t, fn) { if (!ls.has(t)) ls.set(t, []); ls.get(t).push(fn); },
    removeEventListener(t, fn) { const l = ls.get(t); if (l) ls.set(t, l.filter((x) => x !== fn)); },
    dispatch(t, ev = {}) {
      const e = { type: t, target: el, cancelable: true, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, ...ev };
      for (const fn of [...(ls.get(t) || [])]) fn(e);
      return e;
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(s) { return s === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; el.dispatch("toggle", { newState: "open" }); },
    hidePopover() { popOpen = false; el.dispatch("toggle", { newState: "closed" }); },
    setPointerCapture() {}, closest() { return null; }, focus() {}, contains() { return false; },
    getBoundingClientRect() { if (qTrackReads) qReadCount++; return { left: 0, right: 390, top: 424, bottom: 844, width: 390, height: 420 }; },
  };
  return el;
}
const getQEl = (s) => { if (!qEls.has(s)) qEls.set(s, makeQEl(s)); return qEls.get(s); };
const qCtx = {
  console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
  performance: { now: () => nowMs },
  setInterval: () => 1, clearInterval() {},
  setTimeout: () => 1, clearTimeout() {},
  requestAnimationFrame: (fn) => { qRafQueue.push(fn); return qRafQueue.length; },
  cancelAnimationFrame() { qRafQueue = []; },
  CSS: { supports: () => true },
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") }),
  document: {
    hidden: false,
    querySelector: (s) => getQEl(s),
    querySelectorAll: () => [],
    createElement: (t) => makeQEl(t),
    body: { append() {} },
    addEventListener() {}, removeEventListener() {},
  },
};
qCtx.window = { innerWidth: 390, innerHeight: 844, addEventListener() {}, removeEventListener() {}, getSelection: () => ({ isCollapsed: true, toString: () => "" }) };
vm.createContext(qCtx);
vm.runInContext(quotaJsSrc, qCtx);
qCtx.window.__calicoQuota.init({ api: async () => ({ updated_at: "2026-12-03T01:00:00Z", agents: [] }), toast() {} });
qCtx.window.__calicoQuota.open(getQEl("#nav-quota"));
const qPop = getQEl("#quota-popover");
const qBody = getQEl("#qp-body");
// Non-top scroll must not hijack
qBody.scrollTop = 60;
qBody.dispatch("touchstart", touchEv(qBody, [[195, 520]]));
nowMs += 20;
qBody.dispatch("touchmove", touchEv(qBody, [[195, 680]]));
qRafQueue.splice(0).forEach((fn) => fn(nowMs));
assert.equal(qPop.classList.contains("is-dragging"), false, "quota .qp-body with scrollTop>0 must not hijack");
qBody.dispatch("touchend", { target: qBody, touches: [] });

// At scrollTop = 0, pull-from-top coalesces in rAF with 0 layout reads & dismisses cleanly
qBody.scrollTop = 0;
qBody.dispatch("touchstart", touchEv(qBody, [[195, 520]]));
qTrackReads = true; qReadCount = 0; qPop._tfWrites = 0;
nowMs += 16;
qBody.dispatch("touchmove", touchEv(qBody, [[195, 590]]));
nowMs += 16;
const qMv = qBody.dispatch("touchmove", touchEv(qBody, [[195, 680]]));
assert.equal(qMv.defaultPrevented, true);
assert.equal(qPop._tfWrites, 0);
qRafQueue.splice(0).forEach((fn) => fn(nowMs));
assert.equal(qPop._tfWrites, 1);
assert.equal(qPop.style.transform, "translate3d(0, 152px, 0)");
assert.equal(qReadCount, 0, "quota .qp-body pull performs 0 layout reads");
nowMs += 16;
qBody.dispatch("touchend", { target: qBody, touches: [] });
qTrackReads = false;
assert.equal(qReadCount, 0);
assert.equal(qPop.matches(":popover-open"), false, "quota sheet dismisses cleanly from .qp-body pull");
assert.equal(qPop.classList.contains("is-drag-dismissed"), true, "quota sheet marks .is-drag-dismissed for smooth slide-out");

console.log("ALL_MOBILE_SHEET_PULL_FROM_TOP_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("mobile sheet pull-from-top regression test failed: %v\n%s", err, out)
	}
}
