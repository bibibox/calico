package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebDrawerReturnStackAllViewports(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebInlinedAppJS();
const threadSrc = bundle.readWebAppThreadJS();

// ─── 1. Static HTML / CSS Contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  for (const id of ["fv-return", "td-return", "wd-return"]) {
    assert.ok(src.includes('id="' + id + '"') && src.includes('id="' + id + '-label"'), name + " must declare #" + id + " and #" + id + "-label");
  }
  assert.ok(!src.includes("np-back"), name + " must keep #notes-pane free of np-back");
}
{
  const name = "web/app.css", src = cssSrc;
  // The drawer ← chrome is enabled at EVERY width (desktop 1440 and iPad
  // landscape 1194 included): a width-independent show rule replaces the old
  // min-width:1001px blanket display:none !important hide (removed).
  assert.ok(src.includes(".sd-back:not([hidden]) { display: inline-flex; }"), name + " must show .sd-back:not([hidden]) at every viewport width");
  assert.ok(!src.includes("@media (min-width: 1001px) {\n  .sd-back { display: none !important; }\n}"), name + " must not blanket-hide .sd-back on desktop (>1000px)");
  assert.ok(src.includes("@media (min-width: 1001px) {\n  .sd-back {") && src.includes("max-width: 132px"), name + " must ship a polished wide-viewport .sd-back treatment");
  assert.ok(src.includes("@keyframes sd-drill-in") && src.includes("@keyframes sd-return-in"), name + " must define pure-GPU sd-drill-in / sd-return-in keyframes");
  const sdBackBlock = src.slice(src.indexOf(".sd-back {"), src.indexOf(".sd-title-wrap, .td-title-wrap"));
  assert.ok(!sdBackBlock.includes("backdrop-filter"), name + " drawer return UI/animations must not use backdrop-filter");
  assert.ok(sdBackBlock.includes("@media (prefers-reduced-motion: no-preference)"), name + " swap animations must respect prefers-reduced-motion");
}
// Gate split: the in-memory return stack + ← buttons are unconditional; only
// the synthetic history.pushState/popstate sync stays narrow (<=1000px) gated.
assert.ok(appSrc.includes("const isDrawerHistorySyncEnabled = () => innerWidth <= DRAWER_HISTORY_MAX_W;"), "web/app.js must gate only drawer history sync to <=1000px");
assert.ok(!appSrc.includes("DRAWER_RETURN_MAX_W"), "web/app.js must remove the old DRAWER_RETURN_MAX_W memory-stack width gate");
assert.ok(!/isDrawerReturnStackEnabled\s*=\s*\(\)\s*=>\s*innerWidth/.test(appSrc), "web/app.js must not width-gate the drawer return stack/buttons");
assert.ok(appSrc.includes("DRAWER_RETURN_LABELS") && appSrc.includes("popDrawerReturnStack"), "web/app.js must define the drawer return stack");

// ─── 2. Runtime VM Tests (Phone 390x844 + History; iPad 1194x834; Desktop 1440x900) ───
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
let nowMs = 1000;
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollLeft: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 390, clientWidth: 390,
    offsetWidth: 390, offsetHeight: 776, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {}, _blurCount: 0, _focusCount: 0, _captured: [],
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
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
    setPointerCapture(pid) { el._captured.push(pid); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { if (k === "href" && !attrs.has(k)) return el.href; return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; },
    contains(node) { return node === el || el.children.includes(node); },
    append() {}, appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {},
    focus() { el._focusCount++; doc.activeElement = el; },
    blur() { el._blurCount++; if (doc.activeElement === el) doc.activeElement = doc.body; },
    click() { el.dispatch("click"); },
    scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 776, left: 0, right: 390, width: 390, height: 776 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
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
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#file-view").hidden = true;
getEl("#file-scrim").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#thread-scrim").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#notes-pane").classList.add("is-hidden");
getEl("#fv-return").hidden = true;
getEl("#td-return").hidden = true;
getEl("#wd-return").hidden = true;

// Wire head elements & child containment for drag / focus blur checks
const fvDrawer = getEl("#file-view");
const fvHandle = getEl("#fv-handle");
const fvHead = fvDrawer.querySelector(".fv-head");
const fvBack = getEl("#fv-return");
const fvClose = makeEl("#fv-close", "BUTTON");
fvClose.closest = (sel) => (sel.includes("[data-fv-close]") || sel.includes("button:not(.sd-handle)") ? fvClose : null);
fvDrawer.contains = (n) => [fvDrawer, fvHandle, fvHead, fvBack, fvClose].includes(n);
fvHandle.closest = (sel) => (sel.includes("#fv-handle") ? fvHandle : null);

const tdDrawer = getEl("#thread-drawer");
const tdHandle = getEl("#td-handle");
const tdHead = tdDrawer.querySelector(".td-head");
const tdBack = getEl("#td-return");
const tdClose = getEl("#td-close");
tdDrawer.contains = (n) => [tdDrawer, tdHandle, tdHead, tdBack, tdClose, getEl("#td-input")].includes(n);
tdHandle.closest = (sel) => (sel.includes("#td-handle") ? tdHandle : null);

const wdDrawer = getEl("#worker-drawer");
const wdHandle = getEl("#wd-handle");
const wdHead = wdDrawer.querySelector(".wd-head");
const wdBack = getEl("#wd-return");
const wdClose = getEl("#wd-close");
wdDrawer.contains = (n) => [wdDrawer, wdHandle, wdHead, wdBack, wdClose, getEl("#wd-input")].includes(n);
wdHandle.closest = (sel) => (sel.includes("#wd-handle") ? wdHandle : null);

const notesPane = getEl("#notes-pane");
const npBody = getEl("#np-body");
const tdBody = getEl("#td-body");

const docListeners = new Map();
const winListeners = new Map();
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};
doc.activeElement = doc.body;

// Real simulated history stack so pushState / back / go / popstate work end-to-end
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
let timers = [];
const fetchedFileUrls = [];

// ─── Worker-file-nav scenario controller (Cases 8-11) ───
// Simulates the backend one-level subdir fallback contract at the fetch
// boundary: unique hit answers 200 with X-Calico-Resolved-Path, a missing
// file answers plain 404, and an ambiguous multi-repo hit answers 404 with
// the candidate list the UI turns into the no-guess message.
const NAV_WS = "/tmp/demo/ws/agent-workspace";
const NAV_APP_REAL = NAV_WS + "/calico/web/app.js";
const NAV_OTHER_REAL = NAV_WS + "/calico/web/other.js";
let workerNavMode = "legacy"; // legacy | resolved | chain | missing | ambiguous
const workerNavUrls = [];
function navJsonResponse(status, payload) {
  const body = JSON.stringify(payload);
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: { get: (k) => (String(k).toLowerCase() === "content-type" ? "application/json" : "") },
    json: async () => JSON.parse(body),
    blob: async () => new Blob([body]),
  };
}
function navFileResponse(opts) {
  const text = opts.text || "";
  const headers = {
    "content-type": opts.contentType || "application/octet-stream",
    "x-file-kind": opts.kind || "text",
    "x-file-size": String(new Blob([text]).size),
    "x-file-path": encodeURIComponent(opts.filePath || opts.reqPath || ""),
  };
  if (opts.resolvedPath) headers["x-calico-resolved-path"] = encodeURIComponent(opts.resolvedPath);
  return {
    ok: true,
    status: 200,
    headers: { get: (k) => headers[String(k).toLowerCase()] || "" },
    blob: async () => new Blob([text]),
  };
}
// Returns a scenario response for Worker-nav URLs, or null to fall back to the
// legacy stub so in-flight chains from Cases 1-7 keep their old answers.
function workerNavResponse(urlStr, u, reqPath, relCtx) {
  if (workerNavMode === "legacy") return null;
  if (workerNavMode === "resolved") {
    if (relCtx === "web/app.js" || reqPath === NAV_WS + "/web/app.js") {
      workerNavUrls.push(urlStr);
      return navFileResponse({
        reqPath,
        text: "// CALICO_WORKER_NAV_APP_FIXTURE\nconst calicoWorkerNavApp = true;\n",
        filePath: "~/agent-workspace/calico/web/app.js",
        resolvedPath: NAV_APP_REAL,
      });
    }
    return null;
  }
  if (workerNavMode === "chain") {
    if (relCtx === "web/app.js" || reqPath === NAV_WS + "/web/app.js" || reqPath === NAV_APP_REAL) {
      workerNavUrls.push(urlStr);
      return navFileResponse({
        reqPath,
        text: "// CALICO_WORKER_NAV_APP_FIXTURE\nconst calicoWorkerNavApp = true;\n",
        filePath: "~/agent-workspace/calico/web/app.js",
        resolvedPath: NAV_APP_REAL,
      });
    }
    if (reqPath === NAV_OTHER_REAL) {
      workerNavUrls.push(urlStr);
      return navFileResponse({
        reqPath,
        text: "// CALICO_WORKER_NAV_OTHER_FIXTURE\nconst calicoWorkerNavOther = true;\n",
        filePath: "~/agent-workspace/calico/web/other.js",
        resolvedPath: NAV_OTHER_REAL,
      });
    }
    return null;
  }
  if (workerNavMode === "missing") {
    if (relCtx === "web/missing-404.js" || reqPath === NAV_WS + "/web/missing-404.js") {
      workerNavUrls.push(urlStr);
      return navJsonResponse(404, { error: "找不到这个文件" });
    }
    return null;
  }
  if (workerNavMode === "ambiguous") {
    if (relCtx === "web/ambiguous.js" || reqPath === NAV_WS + "/web/ambiguous.js") {
      workerNavUrls.push(urlStr);
      return navJsonResponse(404, {
        error: "多个子目录下都存在该相对路径，无法自动确定，请改用包含仓库目录的完整路径",
        candidates: ["~/agent-workspace/repo-a/web/ambiguous.js", "~/agent-workspace/repo-b/web/ambiguous.js"],
      });
    }
    return null;
  }
  return null;
}
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn) => { const id = timers.length + 1; timers.push({ id, fn, cleared: false }); return id; },
  clearTimeout: (id) => { const t = timers.find((x) => x.id === id); if (t) t.cleared = true; },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; },
  cancelAnimationFrame() {},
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
  navigator: { platform: "iPhone", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 390, innerHeight: 844,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "drawer-stack-uuid" },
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
    matches: (q.includes("max-width: 760px") && ctx.innerWidth <= 760)
      || (q.includes("max-width: 1000px") && ctx.innerWidth <= 1000)
      || (q.includes("max-width: 1180px") && ctx.innerWidth <= 1180)
      || (q.includes("min-width: 1px"))
      || (q.includes("min-width: 1181px") && ctx.innerWidth >= 1181),
    addEventListener() {},
  }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
  fetch: async (url) => {
    if (String(url).includes("/api/file")) {
      fetchedFileUrls.push(String(url));
      const u = new URL(String(url), "http://127.0.0.1:7788");
      const reqPath = u.searchParams.get("path") || "";
      const relCtx = u.searchParams.get("rel") || "";
      const navResp = workerNavResponse(String(url), u, reqPath, relCtx);
      if (navResp) return navResp;
      const text = reqPath.includes("no-worker.md")
        ? "# 无 Worker 任务详情\n- **状态**：待人工确认\n- [ ] 检查最终交付物\n"
        : "# Notes\nhello world";
      return {
        ok: true,
        status: 200,
        headers: {
          get: (k) => {
            const lk = k.toLowerCase();
            if (lk === "content-type") return "application/octet-stream";
            if (lk === "x-file-kind") return "text";
            if (lk === "x-file-size") return String(new Blob([text]).size);
            if (lk === "x-file-path") return encodeURIComponent(reqPath);
            return "";
          },
        },
        blob: async () => new Blob([text]),
      };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true, date: "2026-11-28", tasks: [], artifacts: [], timers: [], messages: [] }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.setAnchorWindow = entries => { anchorWin = entries ? { entries } : null; invalidateEntryCaches(); };\n" +
  "  globalThis.__test = { getView: () => view, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, setNotebookData: (d) => { notebookData = d; }, getNotesOpen: () => notesOpen, getSidePaneActiveMode: () => sidePaneActiveMode, setSidePanePref: (v) => { sidePanePref = v; }, setSidePaneOverlay: (v) => { sidePaneOverlay = v; }, getActiveThreadRoot: () => activeThreadRoot, getActiveWorkerKey: () => activeWorkerKey, getReturnStack: () => drawerReturnStack.map((x) => ({ ...x })), route, syncNotebookVisibility, switchNotebookTab, openThreadDrawer, closeThreadDrawer, openFromNotebook, openWorkerDrawer, closeWorkerDrawer, openFile, closeFilePane, captureWorkerReturnTo, buildFileOpenOrigin, drawerReturnMeta, getFvCur: () => fvCur, getFileNavStack: () => fileNavStack.map((x) => ({ ...x })), setWorkerCwd: (c) => { wdMoreState.rawCwd = c; } };\n})();"
);
topicFixture.install(ctx);
vm.runInNewContext(topicFixture.instrument(instrumented), ctx, { filename: "web/app.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__test;

T.setState({
  agents: [
    { pane_id: "p-live-1", name: "fix-alpha", label: "修分页", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/demo" },
  ],
  machines: [],
  shells: [],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [
    { name: "fix-alpha", label: "修分页", pane_id: "p-live-1", status: "working", task: "修分页测试", thread: "e1", ended: false, created_at: "2026-11-28T02:00:00Z" },
  ],
  entries: [
    { id: "e1", role: "user", text: "帮忙修分页", at: "2026-11-28T02:00:00Z" },
    { id: "e2", role: "calico", text: "已派 fix-alpha 跟进，详见 /tmp/demo/plan.md", at: "2026-11-28T02:01:00Z", re: { entry: "e1", who: "你", text: "帮忙修分页" } },
    { id: "e3", role: "user", text: "好的继续", at: "2026-11-28T02:02:00Z", re: { entry: "e2", who: "Calico", text: "已派 fix-alpha 跟进" } },
  ],
});
T.setNotebookData({
  date: "2026-11-28",
  tasks: [{ id: "t1", title: "分页任务", worker: "fix-alpha", tone: "live" }],
  artifacts: [{ path: "/tmp/demo/plan.md", name: "plan.md", title: "分页方案", ext: "md" }],
  timers: [],
});

function visibleDrawerCount() {
  let n = 0;
  if (T.getNotesOpen() && !notesPane.classList.contains("is-hidden")) n++;
  if (getEl("#app").classList.contains("has-file") && !fvDrawer.hidden) n++;
  if (getEl("#app").classList.contains("has-thread") && !tdDrawer.hidden) n++;
  if (getEl("#app").classList.contains("has-worker") && !wdDrawer.hidden) n++;
  return n;
}
function openMobileNotes(tab = "threads", scrollTop = 0) {
  ctx.innerWidth = 390; ctx.innerHeight = 844;
  ctx.location.hash = "#/calico";
  T.route();
  T.setSidePaneOverlay(tab);
  T.syncNotebookVisibility({ immediate: true });
  if (tab !== T.getSidePaneActiveMode()) T.switchNotebookTab(tab);
  npBody.scrollTop = scrollTop;
  assert.equal(T.getNotesOpen(), true);
  assert.equal(visibleDrawerCount(), 1, "only notes drawer visible");
}
function dragDownDrawer(handleEl, drawerEl) {
  nowMs += 400;
  handleEl.dispatch("pointerdown", { target: handleEl, pointerId: 11, pointerType: "touch", clientX: 195, clientY: 100 });
  nowMs += 120;
  handleEl.dispatch("pointermove", { target: handleEl, pointerId: 11, pointerType: "touch", clientX: 195, clientY: 280 });
  nowMs += 40;
  handleEl.dispatch("pointerup", { target: handleEl, pointerId: 11, pointerType: "touch", clientX: 195, clientY: 280 });
}

// ── Case 1: 小本本 (话题 Tab + scrollTop=148) -> Worker -> < 小本本 / close / swipe-down / Browser Back ──
openMobileNotes("threads", 148);
const openNotebookWorker = () => T.openFromNotebook((ret) => T.openWorkerDrawer({ worker: "fix-alpha", returnTo: ret }));
const threadsList = getEl("#calico-threads-list");

const histBefore1 = histIdx;
openNotebookWorker();
assert.equal(T.getActiveWorkerKey(), "fix-alpha");
assert.equal(visibleDrawerCount(), 1, "zero stacked drawers: notes hidden immediately when worker opens");
assert.equal(wdBack.hidden, false, "#wd-back visible when opened from notes");
assert.equal(getEl("#wd-return-label").textContent, "小本本");
assert.equal(wdBack.getAttribute("aria-label"), "返回小本本");
assert.deepEqual(T.getReturnStack(), [{ kind: "notes", tab: "threads", scrollTop: 148 }]);
assert.equal(histIdx, histBefore1 + 1, "drill-down pushes one history state");

// Clicking < 小本本 restores notes with original tab & scrollTop, unwinds history
wdBack.focus();
wdBack.dispatch("click");
assert.equal(T.getActiveWorkerKey(), null);
assert.equal(T.getNotesOpen(), true);
assert.equal(T.getSidePaneActiveMode(), "threads");
assert.equal(npBody.scrollTop, 148, "restores notes scrollTop");
assert.equal(visibleDrawerCount(), 1, "only notes visible after return");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBefore1, "in-app back unwinds history entry");

// Re-enter Worker from notes, then swipe down handle -> dismisses straight to main chat and clears return stack (#t23932)
npBody.scrollTop = 166;
openNotebookWorker();
assert.equal(T.getActiveWorkerKey(), "fix-alpha");
assert.equal(T.getReturnStack().length, 1);
dragDownDrawer(wdHandle, wdDrawer);
assert.equal(T.getActiveWorkerKey(), null);
assert.equal(T.getNotesOpen(), false, "swiping down child worker drawer dismisses straight to main chat without reopening notes");
assert.equal(T.getReturnStack().length, 0, "swiping down clears drawerReturnStack");
assert.equal(wdBack.hidden, true, "swiping down hides #wd-return");
assert.equal(histIdx, histBefore1, "swiping down unwinds pushed drawer history");

// Re-enter Worker from notes, then Browser Back (history.back -> popstate) -> returns to notes
openMobileNotes("threads", 166);
openNotebookWorker();
assert.equal(T.getActiveWorkerKey(), "fix-alpha");
ctx.history.back();
assert.equal(T.getActiveWorkerKey(), null);
assert.equal(T.getNotesOpen(), true, "browser back restores notes drawer");
assert.equal(npBody.scrollTop, 166);
assert.equal(T.getReturnStack().length, 0);

// ── Case 2: 小本本 (话题 Tab + scrollTop=210) -> 话题抽屉 -> ← 返回小本本 / × 一键关闭回主聊天 ──
openMobileNotes("threads", 210);
const thItem = makeEl("th-pick-e1", "BUTTON");
thItem.dataset.thPick = "e1";
thItem.dataset.thLatest = "e3";
thItem.closest = (sel) => (sel === "[data-th-pick]" ? thItem : null);

const histBefore2 = histIdx;
getEl("#calico-threads-list").dispatch("click", { target: thItem, button: 0 });
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(visibleDrawerCount(), 1, "zero stacked drawers: notes hidden immediately when thread opens");
assert.equal(tdBack.hidden, false, "#td-back visible");
assert.equal(getEl("#td-return-label").textContent, "小本本");
assert.deepEqual(T.getReturnStack(), [{ kind: "notes", tab: "threads", scrollTop: 210 }]);

// Top-left ← (#td-return) returns to notes with 话题 tab & scrollTop preserved
tdBack.dispatch("click");
assert.equal(T.getActiveThreadRoot(), null);
assert.equal(T.getNotesOpen(), true);
assert.equal(T.getSidePaneActiveMode(), "threads", "preserves 话题 tab on return");
assert.equal(npBody.scrollTop, 210, "preserves notes scrollTop on return");
assert.equal(visibleDrawerCount(), 1);
assert.equal(histIdx, histBefore2);

// Re-enter thread drawer from notes, then click × (#td-close) -> directly closes straight to main chat & clears stack/history
getEl("#calico-threads-list").dispatch("click", { target: thItem, button: 0 });
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(T.getReturnStack().length, 1);
tdClose.dispatch("click");
assert.equal(T.getActiveThreadRoot(), null);
assert.equal(T.getNotesOpen(), false, "clicking #td-close dismisses straight to main chat without reopening notes");
assert.equal(T.getReturnStack().length, 0, "clicking #td-close clears drawerReturnStack");
assert.equal(tdBack.hidden, true);
assert.equal(histIdx, histBefore2, "clicking #td-close unwinds synthetic drawer history");

// ── Case 3: 小本本 (进行中 Tab + scrollTop=92) -> 文件预览抽屉 -> < 小本本 返回 / × 一键关闭 ──
openMobileNotes("threads", 92);
const npFile = makeEl("np-f1", "BUTTON");
npFile.dataset.npFile = "/tmp/demo/plan.md";
npFile.closest = (sel) => (sel === "[data-np-file]" ? npFile : null);
const histBefore3 = histIdx;
notesPane.dispatch("click", { target: npFile, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true);
assert.equal(visibleDrawerCount(), 1, "only file drawer visible");
assert.equal(fvBack.hidden, false);
assert.equal(getEl("#fv-return-label").textContent, "小本本");
fvBack.dispatch("click");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getNotesOpen(), true, "clicking < 小本本 returns to notes");
assert.equal(T.getSidePaneActiveMode(), "threads");
assert.equal(npBody.scrollTop, 92);
assert.equal(histIdx, histBefore3);

// Re-enter file drawer from notes, then click × -> closes directly to main chat & clears stack/history
notesPane.dispatch("click", { target: npFile, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true);
fvDrawer.dispatch("click", { target: fvClose });
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getNotesOpen(), false, "clicking file × dismisses straight to main chat without reopening notes");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBefore3);

// ── Case 3b: 小本本计划/OKR 项 -> 直接在 #file-view 打开 .md + < 小本本 返回 ──
openMobileNotes("threads", 124);
fetchedFileUrls.length = 0;
const npPlan = makeEl("np-plan-item", "BUTTON");
npPlan.dataset.npPlan = "p1";
npPlan.dataset.npFilePath = "~/.calico/router/memory/plans/p1.md";
npPlan.closest = (sel) => (sel.includes("[data-np-plan]") ? npPlan : null);

const histBeforePlan = histIdx;
notesPane.dispatch("click", { target: npPlan, button: 0 });
assert.equal(ctx.location.hash, "#/calico", "clicking plan item must stay on #/calico and NOT jump to #/auto");
assert.equal(T.getView(), "calico");
assert.equal(getEl("#app").classList.contains("has-file"), true, "plan item opens #file-view directly");
assert.equal(visibleDrawerCount(), 1, "zero stacked drawers when plan item opens #file-view");
assert.equal(fvBack.hidden, false, "#fv-return visible for plan md opened from 小本本");
assert.equal(getEl("#fv-return-label").textContent, "小本本");
assert.equal(fvBack.getAttribute("aria-label"), "返回小本本");
assert.deepEqual(T.getReturnStack(), [{ kind: "notes", tab: "threads", scrollTop: 124 }]);
assert.equal(histIdx, histBeforePlan + 1);
assert.equal(fetchedFileUrls.length, 1, "must fetch plan markdown via /api/file");
assert.ok(decodeURIComponent(fetchedFileUrls[0]).includes("path=~/.calico/router/memory/plans/p1.md"), "must pass full ~/ or absolute file_path to /api/file: " + fetchedFileUrls[0]);

// Click < 小本本 returns cleanly to 小本本 with scrollTop=124 and unwinds history
fvBack.dispatch("click");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getNotesOpen(), true, "clicking < 小本本 restores 小本本");
assert.equal(T.getSidePaneActiveMode(), "threads");
assert.equal(npBody.scrollTop, 124, "restores 小本本 scrollTop after viewing plan markdown");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histBeforePlan);

// Plan item without an openable file_path makes zero /api/file requests
fetchedFileUrls.length = 0;
const npEmptyPlan = makeEl("np-empty-plan", "BUTTON");
npEmptyPlan.dataset.npPlan = "empty-plan";
npEmptyPlan.dataset.npFilePath = "";
npEmptyPlan.closest = (sel) => (sel.includes("[data-np-plan]") ? npEmptyPlan : null);
notesPane.dispatch("click", { target: npEmptyPlan, button: 0 });
assert.equal(fetchedFileUrls.length, 0, "must never fetch /api/file when file_path is empty");
assert.equal(ctx.location.hash, "#/calico");

// ── Case 4: 话题抽屉 (scrollTop=180) -> 文件预览抽屉 (both [data-open-file] and a.fpath) -> returns to 话题 ──
T.closeFilePane({ immediate: true });
T.setSidePaneOverlay("");
T.syncNotebookVisibility({ immediate: true });
T.openThreadDrawer("e1", "e3", "e3");
assert.equal(tdBack.hidden, true, "top-level thread opened from main chat has no back button");
tdBody.scrollTop = 180;

const tdFileBtn = makeEl("td-file-btn", "BUTTON");
tdFileBtn.dataset.openFile = "/tmp/demo/plan.md";
tdFileBtn.closest = (sel) => {
  if (sel.includes("[data-open-file]")) return tdFileBtn;
  if (sel === "#thread-drawer") return tdDrawer;
  return null;
};
getEl("#td-list").dispatch("click", { target: tdFileBtn, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true);
assert.equal(T.getActiveThreadRoot(), null);
assert.equal(visibleDrawerCount(), 1);
assert.equal(fvBack.hidden, false);
assert.equal(getEl("#fv-return-label").textContent, "帮忙修分页");
assert.equal(fvBack.getAttribute("aria-label"), "返回帮忙修分页");
assert.equal(T.getReturnStack()[0].kind, "thread");
assert.equal(T.getReturnStack()[0].entryId, "e1");
assert.equal(T.getReturnStack()[0].scrollTop, 180);

// Click < 话题 -> restores thread drawer & scrollTop=180
fvBack.dispatch("click");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(tdBody.scrollTop, 180, "restores thread scrollTop");
assert.equal(tdBack.hidden, true, "top-level thread still has no back button");

// Also verify a.fpath link inside #thread-drawer records thread origin,
// and swiping down #file-view dismisses straight to main chat without reopening thread (#t23932)
tdBody.scrollTop = 205;
const fpathLink = makeEl("td-fpath", "A");
fpathLink.dataset.path = "/tmp/demo/plan.md";
fpathLink.closest = (sel) => {
  if (sel === "a.fpath") return fpathLink;
  if (sel === "#thread-drawer") return tdDrawer;
  return null;
};
doc.dispatch("click", { target: fpathLink, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true);
assert.equal(getEl("#fv-return-label").textContent, "帮忙修分页");
dragDownDrawer(fvHandle, fvDrawer);
assert.equal(getEl("#app").classList.contains("has-file"), false, "swiping down file drawer closes it");
assert.equal(T.getActiveThreadRoot(), null, "swiping down file drawer returns straight to main chat without reopening thread");
assert.equal(T.getReturnStack().length, 0, "swiping down file drawer clears return stack");
assert.equal(fvBack.hidden, true, "swiping down file drawer hides #fv-return");
T.openThreadDrawer("e1", "e3", "e3");

// ── Case 5: 话题 -> Worker -> 点 #wd-thread-btn 退栈回原话题无死循环 ──
const tdWorkerLink = makeEl("td-wk-a", "A");
tdWorkerLink.dataset.tdWorker = "fix-alpha";
tdWorkerLink.href = "#/p/p-live-1";
tdWorkerLink.closest = (sel) => (sel === "a.td-worker[data-td-worker]" ? tdWorkerLink : null);
getEl("#td-workers").dispatch("click", { target: tdWorkerLink, button: 0 });
assert.equal(T.getActiveWorkerKey(), "fix-alpha");
assert.equal(wdBack.hidden, false);
assert.equal(getEl("#wd-return-label").textContent, "帮忙修分页");
assert.equal(wdBack.getAttribute("aria-label"), "返回帮忙修分页");
assert.equal(T.getReturnStack().length, 1);

getEl("#wd-thread-btn").dataset.wdThread = "e1";
getEl("#wd-thread-btn").dispatch("click");
assert.equal(T.getActiveWorkerKey(), null);
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(T.getReturnStack().length, 0, "clicking linked same thread pops instead of creating thread<->worker cycle");
assert.equal(tdBack.hidden, true);
T.closeThreadDrawer({ immediate: true });

// ── Case 6: 2-level stack 小本本(话题 Tab, 130) -> 话题(240) -> 文件 -> 逐层返回 & 点遮罩全清 ──
openMobileNotes("threads", 130);
getEl("#calico-threads-list").dispatch("click", { target: thItem, button: 0 });
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(getEl("#td-return-label").textContent, "小本本");
tdBody.scrollTop = 240;
getEl("#td-list").dispatch("click", { target: tdFileBtn, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true);
assert.equal(getEl("#fv-return-label").textContent, "帮忙修分页");
assert.equal(T.getReturnStack().length, 2, "2-level stack: [notes, thread]");

// Step back 1: file -> thread (retains < 小本本!)
fvBack.dispatch("click");
assert.equal(T.getActiveThreadRoot(), "e1");
assert.equal(tdBody.scrollTop, 240);
assert.equal(tdBack.hidden, false, "thread still knows it came from 小本本");
assert.equal(getEl("#td-return-label").textContent, "小本本");
assert.equal(T.getReturnStack().length, 1);

// Re-enter file (depth 2), then tap outer scrim -> clears ALL stack & returns straight to main chat!
const histBeforeScrim = histIdx;
getEl("#td-list").dispatch("click", { target: tdFileBtn, button: 0 });
assert.equal(T.getReturnStack().length, 2);
getEl("#file-scrim").dispatch("click");
assert.equal(T.getReturnStack().length, 0, "scrim tap clears entire return stack");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getActiveThreadRoot(), null, "scrim tap does NOT reopen thread");
assert.equal(T.getNotesOpen(), false, "scrim tap does NOT reopen notes");
assert.equal(fvBack.hidden, true);
assert.equal(tdBack.hidden, true);
assert.equal(wdBack.hidden, true);
assert.ok(histIdx <= histBeforeScrim, "scrim dismiss unwinds pushed drawer history entries");

// Opening a brand-new top-level drawer from main chat has zero ghost stack
T.openWorkerDrawer({ worker: "fix-alpha" });
assert.equal(T.getReturnStack().length, 0);
assert.equal(wdBack.hidden, true, "new top-level drawer has no ghost back button");
T.closeWorkerDrawer({ immediate: true });

// Opening a new top-level entry while a return stack exists wipes the old stack cleanly
openMobileNotes("threads", 77);
openNotebookWorker();
assert.equal(T.getReturnStack().length, 1);
// Simulate top-level main chat opening a thread directly (no returnTo)
T.openThreadDrawer("e1", "e3", "e3");
assert.equal(T.getReturnStack().length, 0, "new top-level entry clears stale returnTo stack");
assert.equal(tdBack.hidden, true);
T.closeThreadDrawer({ immediate: true });

// ── Case 7: All-width return stack — Desktop 1440x900 + iPad landscape 1194x834 ──
// The in-memory stack and the ← chrome are enabled at every width (the right
// drawer slot is mutually exclusive everywhere). Only history sync is narrow
// gated, so wide flows never pushState and in-app ← never calls history.back.
function setWideViewport(w, h) {
  ctx.innerWidth = w; ctx.innerHeight = h;
  ctx.location.hash = "#/calico";
  T.route();
}
function resetWideDrawers() {
  T.closeFilePane({ immediate: true });
  T.closeThreadDrawer({ immediate: true });
  T.closeWorkerDrawer({ immediate: true });
  T.setSidePaneOverlay("");
  T.syncNotebookVisibility({ immediate: true });
}
function openNotesAtWidth(w, h, tab, scrollTop) {
  setWideViewport(w, h);
  T.setSidePanePref(tab === "pins" ? "pins" : "threads");
  T.syncNotebookVisibility({ immediate: true });
  if (tab !== T.getSidePaneActiveMode()) T.switchNotebookTab(tab);
  npBody.scrollTop = scrollTop;
  assert.equal(T.getNotesOpen(), true, "notes pane open at " + w + "x" + h);
}
function wideWorkerFileRoundTrip(w, h, scrollTop) {
  setWideViewport(w, h);
  resetWideDrawers();
  T.openWorkerDrawer({ worker: "fix-alpha", paneId: "p-live-1", fromThreadRoot: "e1", title: "修分页任务", note: "备注" });
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", "Worker drawer opens at " + w);
  getEl("#wd-thread").scrollTop = scrollTop;
  const histBefore = histIdx;
  const chip = navChip("/tmp/demo/plan.md", "worker");
  doc.dispatch("click", { target: chip, button: 0 });
  assert.equal(getEl("#app").classList.contains("has-file"), true, w + " Worker->.md opens #file-viewer");
  assert.equal(T.getActiveWorkerKey(), null, w + " Worker hands the drawer slot to the file pane");
  assert.equal(fvBack.hidden, false, w + "x" + h + " #fv-return is visible for a Worker-origin file");
  assert.equal(fvBack.classList.contains("is-file-nav"), false, w + " Worker-origin back is the drawer return, not file-nav");
  assert.equal(getEl("#fv-return-label").textContent, "任务", w + " fv back label is 任务");
  assert.equal(fvBack.getAttribute("aria-label"), "返回任务");
  assert.equal(fvBack.dataset.returnKind, "worker");
  assert.deepEqual(T.getReturnStack()[0], {
    kind: "worker", key: "fix-alpha", worker: "fix-alpha", paneId: "p-live-1",
    histId: "", fromThreadRoot: "e1", title: "修分页任务", note: "备注", scrollTop,
  }, w + " Worker return entry preserves scrollTop=" + scrollTop);
  assert.equal(histIdx, histBefore, w + " wide Worker->file must not push drawer history");
  fvBack.dispatch("click");
  assert.equal(getEl("#app").classList.contains("has-file"), false, w + " ← closes the file pane");
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", w + " ← restores the original Worker drawer");
  assert.equal(T.getReturnStack().length, 0, w + " Worker return entry is popped");
  assert.equal(getEl("#wd-thread").scrollTop, scrollTop, w + " Worker scroll restored to " + scrollTop);
  assert.equal(wdBack.hidden, true, w + " restored top-level Worker has no #wd-return");
  assert.equal(histIdx, histBefore, w + " wide in-app ← must not unwind browser history");
  T.closeWorkerDrawer({ immediate: true });
}

// 7A) Desktop 1440x900: 小本本(scroll 303) -> Worker -> ← 小本本 with scroll kept;
//     the wide flow creates zero synthetic history entries.
openNotesAtWidth(1440, 900, "threads", 303);
const hist7A = histIdx;
openNotebookWorker();
assert.equal(T.getActiveWorkerKey(), "fix-alpha", "1440 notes->Worker opens Worker");
assert.deepEqual(T.getReturnStack(), [{ kind: "notes", tab: "threads", scrollTop: 303 }], "1440 captures 小本本 return origin");
assert.equal(wdBack.hidden, false, "1440 #wd-return visible after 小本本->Worker");
assert.equal(getEl("#wd-return-label").textContent, "小本本");
assert.equal(wdBack.getAttribute("aria-label"), "返回小本本");
assert.equal(wdBack.dataset.returnKind, "notes");
assert.equal(histIdx, hist7A, "1440 notes->Worker pushes no drawer history");
wdBack.dispatch("click");
assert.equal(T.getActiveWorkerKey(), null, "1440 ← leaves the Worker drawer");
assert.equal(T.getNotesOpen(), true, "1440 ← returns to 小本本");
assert.equal(T.getSidePaneActiveMode(), "threads");
assert.equal(npBody.scrollTop, 303, "1440 小本本 scroll preserved");
assert.equal(T.getReturnStack().length, 0);
assert.equal(wdBack.hidden, true, "restored top-level 小本本 flow hides #wd-return");
assert.equal(histIdx, hist7A, "1440 in-app ← touches no history");
T.closeWorkerDrawer({ immediate: true });

// 7B) The headline regression: Worker -> click .md -> visible ← 任务 -> back to
//     the exact Worker with scroll, at BOTH 1440x900 and 1194x834 (iPad landscape).
wideWorkerFileRoundTrip(1440, 900, 402);
wideWorkerFileRoundTrip(1194, 834, 318);

// 7C) iPad landscape 1194x834: 话题(scroll 246) -> .md -> ← 话题 restores thread.
setWideViewport(1194, 834);
resetWideDrawers();
T.openThreadDrawer("e1", "e3", "e3");
assert.equal(T.getActiveThreadRoot(), "e1", "1194 top-level thread opens");
assert.equal(tdBack.hidden, true, "top-level thread at 1194 has no back button");
tdBody.scrollTop = 246;
const hist7C = histIdx;
getEl("#td-list").dispatch("click", { target: tdFileBtn, button: 0 });
assert.equal(getEl("#app").classList.contains("has-file"), true, "1194 话题->.md opens file");
assert.equal(T.getActiveThreadRoot(), null);
assert.equal(fvBack.hidden, false, "1194 thread->file shows #fv-return");
assert.equal(getEl("#fv-return-label").textContent, "帮忙修分页");
assert.equal(fvBack.getAttribute("aria-label"), "返回帮忙修分页");
assert.equal(fvBack.dataset.returnKind, "thread");
assert.equal(T.getReturnStack()[0].kind, "thread");
assert.equal(T.getReturnStack()[0].entryId, "e1");
assert.equal(T.getReturnStack()[0].scrollTop, 246);
assert.equal(histIdx, hist7C, "1194 thread->file pushes no drawer history");
fvBack.dispatch("click");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getActiveThreadRoot(), "e1", "1194 ← restores 话题 drawer");
assert.equal(tdBody.scrollTop, 246, "1194 话题 scroll preserved");
assert.equal(tdBack.hidden, true, "restored top-level thread hides #td-return");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, hist7C, "1194 in-app ← touches no history");
T.closeThreadDrawer({ immediate: true });

// 7D) Desktop 1440: a 小本本 plan item opens #file-viewer with ← 小本本
openNotesAtWidth(1440, 900, "threads", 271);
fetchedFileUrls.length = 0;
notesPane.dispatch("click", { target: npPlan, button: 0 });
assert.equal(ctx.location.hash, "#/calico", "1440 plan item stays on #/calico");
assert.equal(T.getView(), "calico");
assert.equal(getEl("#app").classList.contains("has-file"), true, "1440 plan item opens #file-viewer");
assert.equal(fvBack.hidden, false, "1440 plan item shows #fv-return");
assert.equal(getEl("#fv-return-label").textContent, "小本本");
assert.equal(fvBack.getAttribute("aria-label"), "返回小本本");
assert.deepEqual(T.getReturnStack()[0], { kind: "notes", tab: "threads", scrollTop: 271 });
assert.equal(fetchedFileUrls.length, 1, "plan markdown fetched once");
fvBack.dispatch("click");
assert.equal(getEl("#app").classList.contains("has-file"), false);
assert.equal(T.getNotesOpen(), true, "1440 ← returns to 小本本 after plan markdown");
assert.equal(npBody.scrollTop, 271, "1440 小本本 scroll preserved after plan md");
assert.equal(T.getReturnStack().length, 0);
T.closeFilePane({ immediate: true });

// 7E) Rotation 390 (phone, history lineage active) -> 1194 (iPad landscape):
//     the memory stack and ← survive the resize (rotation continuity) and the
//     button still performs the pure-memory return with scroll; the narrow
//     history lineage is detached at the 1000px boundary.
openMobileNotes("threads", 50);
openNotebookWorker();
assert.equal(T.getReturnStack().length, 1, "phone notes->worker stack exists before rotation");
assert.equal(wdBack.hidden, false);
const histAfterMobilePush = histIdx;
ctx.innerWidth = 1194; ctx.innerHeight = 834;
ctx.dispatchEvent({ type: "resize" });
assert.equal(T.getReturnStack().length, 1, "rotation 390->1194 keeps the memory return stack");
assert.equal(wdBack.hidden, false, "rotation 390->1194 keeps #wd-return visible");
assert.equal(getEl("#wd-return-label").textContent, "小本本");
wdBack.dispatch("click");
assert.equal(T.getActiveWorkerKey(), null, "after rotation ← leaves Worker");
assert.equal(T.getNotesOpen(), true, "after rotation ← restores 小本本");
assert.equal(npBody.scrollTop, 50, "rotation return preserves 小本本 scroll");
assert.equal(T.getReturnStack().length, 0);
assert.equal(histIdx, histAfterMobilePush, "wide post-rotation ← does not unwind the detached narrow history");
T.closeWorkerDrawer({ immediate: true });

console.log("ALL_DRAWER_RETURN_STACK_TESTS_OK");

// ─── Cases 8-11: Worker-drawer file nav return stack + subdir resolution ───
// These run in the outer Node realm so real timers flush the VM promise
// chains (the VM's own setTimeout is a recording stub that never fires).
const flushNav = (ms) => new Promise((resolve) => setTimeout(resolve, ms || 20));
function navChip(path, origin) {
  const chip = makeEl("nav-chip-" + String(path).replace(/[^a-z0-9]+/gi, "-"), "BUTTON");
  chip.dataset.openFile = path;
  chip.closest = (sel) => {
    if (sel.includes("[data-open-file]")) return chip;
    if (origin === "worker") {
      if (sel === "#worker-drawer") return wdDrawer;
      return null;
    }
    if (origin === "file") {
      if (sel === "#file-view") return fvDrawer;
      return null;
    }
    return null;
  };
  return chip;
}
function resetNavToWorker(scrollTop) {
  ctx.innerWidth = 390; ctx.innerHeight = 844;
  ctx.location.hash = "#/calico";
  T.route();
  T.closeFilePane({ immediate: true });
  T.closeThreadDrawer({ immediate: true });
  T.setSidePaneOverlay("");
  T.syncNotebookVisibility({ immediate: true });
  T.openWorkerDrawer({ worker: "fix-alpha", paneId: "p-live-1", fromThreadRoot: "e1", title: "修分页任务", note: "备注" });
  // syncWorkerDrawerMeta derives rawCwd from the seeded agent (/tmp/demo);
  // override it AFTER open so fileContextCwd sees the multi-repo workspace.
  T.setWorkerCwd(NAV_WS);
  getEl("#wd-thread").scrollTop = scrollTop;
  return getEl("#wd-thread");
}
function assertFvBackToWorker() {
  assert.equal(fvBack.hidden, false, "#fv-return visible for Worker-origin file");
  assert.equal(fvBack.classList.contains("is-file-nav"), false, "Worker-origin back is drawer return, not file-nav");
  assert.equal(getEl("#fv-return-label").textContent, "任务", "fv back label is the Worker label");
  assert.equal(fvBack.getAttribute("aria-label"), "返回任务");
  assert.equal(fvBack.dataset.returnKind, "worker");
}

(async () => {
  // Case 8: Worker -> repo-relative web/app.js penetrates the one subdir
  // (simulated 200 + X-Calico-Resolved-Path), the top bar shows the real
  // path, and < 任务 returns to the original Worker with scroll 321.
  workerNavMode = "resolved";
  workerNavUrls.length = 0;
  const histBefore8 = histIdx;
  resetNavToWorker(321);
  assert.equal(T.getActiveWorkerKey(), "fix-alpha");
  assert.equal(T.getReturnStack().length, 0, "fresh top-level Worker has no ghost stack");
  const chip8 = navChip("web/app.js", "worker");
  doc.dispatch("click", { target: chip8, button: 0 });
  assert.equal(getEl("#app").classList.contains("has-file"), true, "Worker chip opens the file pane");
  assert.equal(T.getActiveWorkerKey(), null, "Worker drawer hands off to the file pane");
  assertFvBackToWorker();
  assert.deepEqual(T.getReturnStack()[0], {
    kind: "worker", key: "fix-alpha", worker: "fix-alpha", paneId: "p-live-1",
    histId: "", fromThreadRoot: "e1", title: "修分页任务", note: "备注", scrollTop: 321,
  });
  assert.equal(histIdx, histBefore8 + 1, "Worker->file pushes one history depth");
  await flushNav(30);
  assert.ok(workerNavUrls.length >= 1, "scenario fetch was observed");
  const nu = new URL(workerNavUrls[0], "http://127.0.0.1:7788");
  assert.equal(nu.searchParams.get("rel"), "web/app.js", "request carries rel context: " + workerNavUrls[0]);
  assert.equal(nu.searchParams.get("cwd"), NAV_WS, "request carries cwd context: " + workerNavUrls[0]);
  assert.equal(nu.searchParams.get("path"), NAV_WS + "/web/app.js", "primary path is the cwd-joined miss: " + workerNavUrls[0]);
  assert.ok(getEl("#fv-path").textContent.includes("~/agent-workspace/calico/web/app.js"),
    "top bar shows the real tilde path: " + getEl("#fv-path").textContent);
  assert.equal(T.getFvCur().reqPath, NAV_APP_REAL, "fvCur.reqPath canonicalized to the resolved absolute path");
  assert.equal(T.getFvCur().path, "~/agent-workspace/calico/web/app.js");
  assert.ok(getEl("#fv-body").innerHTML.includes("CALICO_WORKER_NAV_APP_FIXTURE"), "code body renders the fixture marker");
  fvBack.dispatch("click");
  assert.equal(getEl("#app").classList.contains("has-file"), false);
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", "< 任务 restores the Worker drawer");
  assert.equal(T.getReturnStack().length, 0, "Worker return entry popped");
  assert.equal(getEl("#wd-thread").scrollTop, 321, "Worker scrollTop restored to 321");
  assert.equal(wdBack.hidden, true, "restored top-level Worker has no #wd-back");
  assert.equal(histIdx, histBefore8, "in-app back unwinds the pushed history");

  // Case 9: full chain Worker -> A(app.js) -> B(other.js from #file-view,
  // fromFileNav) -> < app.js (file-nav) -> < 任务 (Worker, scroll 321).
  workerNavMode = "chain";
  workerNavUrls.length = 0;
  const histBefore9 = histIdx;
  resetNavToWorker(321);
  const chip9a = navChip("web/app.js", "worker");
  doc.dispatch("click", { target: chip9a, button: 0 });
  assertFvBackToWorker();
  await flushNav(30);
  assert.ok(getEl("#fv-body").innerHTML.includes("CALICO_WORKER_NAV_APP_FIXTURE"), "chain A rendered");
  assert.equal(T.getFileNavStack().length, 0, "A opened from the Worker is the file-nav root");
  const chip9b = navChip(NAV_OTHER_REAL, "file");
  doc.dispatch("click", { target: chip9b, button: 0 });
  assert.equal(T.getFileNavStack().length, 1, "opening B captures A into fileNavStack");
  assert.equal(fvBack.classList.contains("is-file-nav"), true, "B back button uses file-nav styling");
  assert.equal(getEl("#fv-return-label").textContent, "app.js", "file-nav label names previous file A");
  assert.equal(fvBack.getAttribute("aria-label"), "返回 app.js");
  assert.equal(histIdx, histBefore9 + 2, "Worker->A and A->B push two history depths");
  await flushNav(30);
  assert.ok(getEl("#fv-body").innerHTML.includes("CALICO_WORKER_NAV_OTHER_FIXTURE"), "chain B rendered");
  assert.ok(getEl("#fv-path").textContent.includes("~/agent-workspace/calico/web/other.js"), "B top bar shows real path");
  fvBack.dispatch("click");
  await flushNav(30);
  assert.ok(getEl("#fv-body").innerHTML.includes("CALICO_WORKER_NAV_APP_FIXTURE"), "first back re-renders A");
  assert.equal(T.getFileNavStack().length, 0, "file-nav stack popped back to root A");
  assertFvBackToWorker();
  fvBack.dispatch("click");
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", "second back restores the Worker");
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(getEl("#wd-thread").scrollTop, 321, "Worker scroll preserved through the full chain");
  assert.equal(histIdx, histBefore9, "both history depths unwound to the chain start");

  // Case 10: nonexistent repo-relative path renders the 404 state, and the
  // chrome < 任务 back button (present on the error page too) returns to the
  // original Worker with its scroll.
  workerNavMode = "missing";
  workerNavUrls.length = 0;
  const histBefore10 = histIdx;
  resetNavToWorker(260);
  const chip10 = navChip("web/missing-404.js", "worker");
  doc.dispatch("click", { target: chip10, button: 0 });
  assertFvBackToWorker();
  assert.equal(T.getReturnStack()[0].scrollTop, 260);
  assert.equal(histIdx, histBefore10 + 1);
  await flushNav(30);
  const errHtml10 = getEl("#fv-body").innerHTML;
  assert.ok(errHtml10.includes("在这台电脑上都没找到这个文件。"), "404 renders the not-found message: " + errHtml10.slice(0, 200));
  assert.ok(errHtml10.includes("web/missing-404.js"), "404 page shows the attempted path");
  fvBack.dispatch("click");
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", "404 chrome back returns to Worker");
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(getEl("#wd-thread").scrollTop, 260, "Worker scroll restored after the 404 return");
  assert.equal(histIdx, histBefore10);

  // Case 11: ambiguous multi-hit answer surfaces both candidate repos and
  // never guesses; < 任务 still returns to the Worker drawer.
  workerNavMode = "ambiguous";
  workerNavUrls.length = 0;
  const histBefore11 = histIdx;
  resetNavToWorker(188);
  const chip11 = navChip("web/ambiguous.js", "worker");
  doc.dispatch("click", { target: chip11, button: 0 });
  assertFvBackToWorker();
  await flushNav(30);
  const errHtml11 = getEl("#fv-body").innerHTML;
  assert.ok(errHtml11.includes("多个子目录"), "ambiguity message rendered: " + errHtml11.slice(0, 300));
  assert.ok(errHtml11.includes("repo-a/web/ambiguous.js"), "ambiguity lists candidate repo A");
  assert.ok(errHtml11.includes("repo-b/web/ambiguous.js"), "ambiguity lists candidate repo B");
  assert.ok(!errHtml11.includes("CALICO_WORKER_NAV_APP_FIXTURE") && !errHtml11.includes("CALICO_WORKER_NAV_OTHER_FIXTURE"),
    "ambiguity response must not render any file content");
  fvBack.dispatch("click");
  assert.equal(T.getActiveWorkerKey(), "fix-alpha", "ambiguity chrome back returns to Worker");
  assert.equal(T.getReturnStack().length, 0);
  assert.equal(getEl("#wd-thread").scrollTop, 188, "Worker scroll restored after ambiguity return");
  assert.equal(histIdx, histBefore11);

  // Static contracts: the i18n keys ship in web/i18n.js, and the Worker
  // return capture / rank table / resolved-header handling are present in
  // the app source.
  const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
  assert.ok(i18nSrc.includes('"drawer.returnWorker"'), "web/i18n.js must define drawer.returnWorker");
  assert.ok(i18nSrc.includes('"file.subdirAmbiguous"'), "web/i18n.js must define file.subdirAmbiguous");
  assert.ok(appSrc.includes("function captureWorkerReturnTo"), "web/app.js must define captureWorkerReturnTo");
  assert.ok(appSrc.includes("const DRAWER_KIND_RANK"), "web/app.js must define DRAWER_KIND_RANK");
  assert.ok(appSrc.includes("X-Calico-Resolved-Path"), "web/app.js must read X-Calico-Resolved-Path");

  // Notes -> paged topic -> worker. A single Back must stop at the topic,
  // including when only local rows are available in the main anchor window.
  T.closeWorkerDrawer({ immediate: true });
  const originalFetch = ctx.fetch;
  for (const anchored of [false, true]) {
    const entries = Array.from({ length: anchored ? 3 : 65 }, (_, i) => ({
      id: "e" + (i + 1), role: "calico", topic: "Sketches", text: "Sketch " + (i + 1),
    }));
    const target = entries.at(-1).id;
    const topic = { root_id: "e1", latest_id: target, topic: "Sketches", total_count: entries.length,
      entry_ids: entries.map(e => e.id) };
    const page = { topic: { ...topic, entry_ids: topic.entry_ids.slice(-60) },
      entries: entries.slice(-60), has_older: !anchored, has_newer: false };
    let calls = 0, finish;
    ctx.fetch = url => {
      if (!String(url).includes("/api/super/topics/view")) return originalFetch(url);
      calls++;
      if (!anchored) return navJsonResponse(200, page);
      if (calls === 1) return navJsonResponse(503, { error: "offline" });
      return new Promise(resolve => { finish = resolve; });
    };
    T.setSup({ entries, topics: [topic] });
    openMobileNotes("threads", 130);
    ctx.setAnchorWindow(anchored ? entries : null);
    const startDepth = histIdx;
    T.openFromNotebook(ret => T.openThreadDrawer("e1", target, target, { returnTo: ret }));
    await new Promise(setImmediate);
    assert.equal(T.getActiveThreadRoot(), "e1");
    tdBody.scrollTop = 190;
    getEl("#td-workers").dispatch("click", { target: tdWorkerLink, button: 0 });
    assert.equal(T.getActiveWorkerKey(), "fix-alpha");
    assert.equal(T.getReturnStack().length, 2);
    if (anchored) ctx.history.back();
    else wdBack.dispatch("click");
    assert.equal(T.getActiveWorkerKey(), null);
    assert.equal(T.getActiveThreadRoot(), "e1", "Back restores local messages synchronously");
    assert.equal(tdBody.scrollTop, 190);
    assert.equal(T.getReturnStack().length, 1);
    assert.equal(T.getReturnStack()[0].kind, "notes");
    assert.equal(histIdx, startDepth + 1);
    assert.equal(calls, anchored ? 2 : 1, "reuse an intact page or refresh the local fallback");
    if (!anchored) {
      const listHtml = getEl("#td-list").innerHTML;
      assert.ok(!listHtml.includes("td-page"), "normal paged topic drawer must not render manual .td-page buttons");
      assert.ok(listHtml.includes('data-td-id="e6"') && !listHtml.includes('data-td-id="e1"'), "restored paged slice preserves the 60-message tail window");
    }
    tdBack.dispatch("click");
    if (finish) finish(navJsonResponse(200, page));
    await new Promise(setImmediate);
    assert.equal(T.getActiveThreadRoot(), null, "a late page cannot reopen the topic");
    assert.equal(T.getNotesOpen(), true);
    assert.equal(T.getReturnStack().length, 0);
    assert.equal(histIdx, startDepth);
  }
  console.log("ALL_WORKER_FILE_NAV_TESTS_OK");
})().catch((e) => {
  console.error("WORKER_FILE_NAV_CASE_FAILED:", e && e.stack ? e.stack : e);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("drawer return stack (all viewports) test failed: %v\n%s", err, out)
	}
	outStr := string(out)
	for _, marker := range []string{
		"ALL_DRAWER_RETURN_STACK_TESTS_OK",
		"ALL_WORKER_FILE_NAV_TESTS_OK",
	} {
		if !strings.Contains(outStr, marker) {
			t.Fatalf("drawer return stack test missing completion marker %q\n%s", marker, out)
		}
	}
}
