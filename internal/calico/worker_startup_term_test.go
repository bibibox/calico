package calico

import (
	"path/filepath"
	"testing"
)

func TestWorkerStartupHidesRawTerminal(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();

// ─── 1. Static CSS / i18n Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".wd-startup-note"), name + " must style .wd-startup-note");
  assert.ok(src.includes(".wd-startup-note.is-solo"), name + " must center solo .wd-startup-note");
  assert.ok(src.includes(".wd-startup-fallback"), name + " must style .wd-startup-fallback");
  assert.ok(src.includes(".wd-startup-btn"), name + " must style .wd-startup-btn");
  assert.ok(!src.includes(".wd-startup-term"), name + " must not style removed .wd-startup-term");
  assert.ok(
    src.includes("#wd-thread.asking > .wd-startup-note") && src.includes("#thread.asking > .wd-startup-note"),
    name + " must hide .wd-startup-note while a confirmation card (.asking) is visible",
  );
  assert.ok(
    src.includes("#wd-thread.asking > .wd-startup-fallback") && src.includes("#thread.asking > .wd-startup-fallback"),
    name + " must hide .wd-startup-fallback while a confirmation card (.asking) is visible",
  );
}
{
  const name = "web/i18n.js", src = i18nSrc;
  assert.ok(src.includes('"worker.startingOutput": "正在启动，等待首条输出…"'), name + " must include ZH worker.startingOutput");
  assert.ok(src.includes('"worker.startingOutput": "Starting up…"'), name + " must include EN worker.startingOutput");
  assert.ok(src.includes('"worker.startupDelayed": "暂未检测到结构化对话记录，可打开实时终端查看"'), name + " must include actionable ZH worker.startupDelayed");
  assert.ok(src.includes('"worker.startupOpenTerm":'), name + " must include worker.startupOpenTerm");
  assert.ok(src.includes('"worker.startupFullTerm":'), name + " must include worker.startupFullTerm");
  assert.ok(src.includes('"worker.startupAlertAuth": "检测到登录或鉴权提示，请打开实时终端完成登录"'), name + " must include actionable ZH worker.startupAlertAuth");
  assert.ok(src.includes('"worker.startupAlertError": "检测到启动报错，请打开实时终端查看详情"'), name + " must include actionable ZH worker.startupAlertError");
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("renderStartupPlaceholder"), name + " must define renderStartupPlaceholder");
  assert.ok(!src.includes("wd-startup-term"), name + " must never render .wd-startup-term raw terminal cards");
  assert.ok(!src.includes('wdThreadEl.innerHTML = \x60<div class="fallback-note">'), name + " must not inject raw termcard fallback into #wd-thread");
}

// ─── 2. Runtime VM Contracts ───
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
let timerSeq = 1;
const timers = new Map();
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "", _innerHTMLWrites = 0, _popOpen = false;
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); _innerHTMLWrites++; },
    get _innerHTMLWrites() { return _innerHTMLWrites; },
    set _innerHTMLWrites(n) { _innerHTMLWrites = n; },
    get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", top: "", right: "", left: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 1440, clientWidth: 1440,
    offsetWidth: 480, offsetHeight: 600, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    matches(sel) { return sel === ":popover-open" ? _popOpen : false; },
    showPopover() { if (_popOpen) return; _popOpen = true; el.dispatch("toggle", { newState: "open", oldState: "closed" }); },
    hidePopover() { if (!_popOpen) return; _popOpen = false; el.dispatch("toggle", { newState: "closed", oldState: "open" }); },
    querySelector(sel) {
      if (sel === ".thread-skel") return _innerHTML.includes("thread-skel") ? makeEl("skel") : null;
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { if (k === "href" && !attrs.has(k)) return el.href; return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest(sel) { return sel === "#worker-drawer" && id === "wd-thread" ? getEl("#worker-drawer") : null; },
    contains(node) { return node === el || el.children.includes(node); },
    append() {}, appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {}, focus() {}, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 20, bottom: 56, left: 300, right: 336, width: 36, height: 36 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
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
getEl("#worker-drawer").hidden = true;
getEl("#worker-scrim").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#file-view").hidden = true;
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#wd-live").hidden = true;
getEl("#live").hidden = true;

// Wire #wd-mode-seg buttons (对话 / 屏幕 / 日志)
const wdModeChatBtn = makeEl("wd-mode-chat", "BUTTON"); wdModeChatBtn.dataset.wdMode = "chat";
const wdModeScreenBtn = makeEl("wd-mode-screen", "BUTTON"); wdModeScreenBtn.dataset.wdMode = "screen";
const wdModeLogBtn = makeEl("wd-mode-log", "BUTTON"); wdModeLogBtn.dataset.wdMode = "log";
for (const b of [wdModeChatBtn, wdModeScreenBtn, wdModeLogBtn]) {
  b.closest = (sel) => (sel === "button[data-wd-mode]" ? b : null);
}
getEl("#wd-mode-seg")._qsa["button"] = [wdModeChatBtn, wdModeScreenBtn, wdModeLogBtn];

const docListeners = new Map();
const storage = new Map();
const fetchCalls = [];
const openedES = [];

class FakeEventSource {
  constructor(url) {
    this.url = String(url);
    this.closed = false;
    this._listeners = new Map();
    openedES.push(this);
  }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, []);
    this._listeners.get(type).push(fn);
  }
  emit(type, payload) {
    if (this.closed) return;
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    for (const fn of [...(this._listeners.get(type) || [])]) fn({ type, data });
  }
  close() { this.closed = true; }
}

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
};
doc.activeElement = doc.body;

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape: (s) => String(s), supports: () => false },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "startup-test-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: FakeEventSource,
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: (q) => ({ matches: q.includes("max-width: 760px") && ctx.innerWidth <= 760, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, opts) => {
    fetchCalls.push({ url: String(url), method: opts?.method || "GET", body: opts?.body || "" });
    return { ok: true, status: 200, json: async () => ({ ok: true, models: [], default: "" }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setCurrent: (c) => { current = c; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, openWorkerDrawer, closeWorkerDrawer, syncWorkerDrawerMeta, renderHead, curWdMode, curMode, isWdShell, isShell, openChat, closeStream, drawThread, drawFallback, drawWdLive, resolveWorkerContext, prefs, store, syncDevModeUI, STARTUP_FALLBACK_MS };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function advanceTimers(ms) {
  nowMs += ms;
  let guard = 0;
  while (guard++ < 64) {
    const due = [...timers.values()].filter((t) => t.at <= nowMs).sort((a, b) => a.at - b.at || a.id - b.id);
    if (!due.length) break;
    const item = due[0];
    timers.delete(item.id);
    item.fn();
  }
}

function dispatchDocClick(target) {
  const ev = { type: "click", target, currentTarget: doc, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
  for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
}

const taskText = "Refactor the drawer startup flow so raw CLI banners never leak into the chat stream.\n\n- Keep task brief visible\n- Preserve approval cards and terminal toggle";
const rawBootBanner = [
  " ██████╗ ██████╗ ██╗     ██╗     ██╗███████╗",
  "Claude Code v2.4.0 · Opus",
  "Loading MCP servers…",
  "❯ ",
].join("\n");

T.setView("calico");
// As session_actions.go judges them: the worker's own local Claude Code pane (paneActions) and its run live there (workerActions).
T.setState({
  agents: [
    { pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", sid: "s-boot", binding: "b-boot", name: "fix-boot-ui", label: "优化启动抽屉", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/demo", actions: { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", suggest: true } },
    { pane_id: "w2:p1", name: "solo-agent", kind: "codex", status: "starting", is_agent: true, cwd: "/tmp/demo" },
  ],
  shells: [
    { pane_id: "w3:p1", name: "logs", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" },
  ],
  machines: [],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [
    { id: "wid-boot", worker_run: "3.0.1764748800000000", name: "fix-boot-ui", label: "优化启动抽屉", pane_id: "w1:p1", workspace_id: "w1", kind: "claude", status: "starting", task: taskText, cwd: "/tmp/demo", ended: false, actions: { read: true, terminal: true, interrupt: true, approve: true, send: "worker" } },
  ],
  entries: [],
});
// What the drawer sends goes to POST /api/session/{action} on the pane's run and names the worker run live there.
const bootTarget = { sid: "s-boot", binding: "b-boot", machine: "", pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", worker_id: "wid-boot", worker_run: "3.0.1764748800000000" };
const sessionCmds = () => fetchCalls.filter((c) => c.url.startsWith("/api/session/")).map((c) => [c.url, JSON.parse(c.body)]);

// Case 1: Startup meta + raw terminal log frames hide ASCII logo/banner/prompt and show only task brief + subtle status note
T.openWorkerDrawer({ worker: "fix-boot-ui", immediate: true });
const es1 = openedES[openedES.length - 1];
assert.ok(es1.url.endsWith("/api/panes/w1%3Ap1/chat"), "worker drawer opens /chat SSE");

es1.emit("meta", { kind: "claude", status: "starting", structured: false });
const wdThread = getEl("#wd-thread");
assert.ok(wdThread.innerHTML.includes("is-task-fold"), "startup state renders folded task brief");
assert.ok(wdThread.innerHTML.includes("任务背景"), "startup task brief shows 任务背景 kicker");
assert.ok(wdThread.innerHTML.includes("Refactor the drawer startup flow"), "startup task brief renders task text");
assert.ok(wdThread.innerHTML.includes("wd-startup-note") && wdThread.innerHTML.includes("is-startup-rail"), "startup state shows CoT-aligned startup execution rail");
assert.ok(wdThread.innerHTML.includes("正在启动，等待首条输出…"), "startup note uses restrained ZH copy");
assert.ok(wdThread.innerHTML.includes('class="tl-node" aria-hidden="true"') && wdThread.innerHTML.includes("tl-node-live") && wdThread.innerHTML.includes("tl-node-core"), "startup rail breathing node is marked aria-hidden");
assert.ok(!wdThread.innerHTML.includes("aria-live"), "interstitial startup note must not use live-region spam");
assert.ok(!wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("fallback-note"), "must not render termcard or fallback-note");

const writesAfterMeta = wdThread._innerHTMLWrites;
es1.emit("log", { text: rawBootBanner });
es1.emit("log", { text: rawBootBanner + "\n⠋ initializing…" });
assert.equal(wdThread._innerHTMLWrites, writesAfterMeta, "repeated raw terminal log ticks must not churn #wd-thread DOM");
assert.ok(!wdThread.innerHTML.includes("Claude Code v2.4.0") && !wdThread.innerHTML.includes("❯") && !wdThread.innerHTML.includes("██████"), "raw terminal banner/logo/prompt must never leak into chat stream");

// Case 2: Empty structured patch keeps folded task brief + startup note without flicker
es1.emit("reset", {});
es1.emit("patch", { base: 0, from: 0, msgs: [] });
assert.ok(wdThread.innerHTML.includes("is-task-fold") && wdThread.innerHTML.includes("wd-startup-note"), "empty structured patch preserves task brief + startup note");
assert.ok(!wdThread.innerHTML.includes("termcard"), "empty structured patch never leaks termcard");

// Case 2b: Language switch ZH -> EN while starting updates startup placeholder copy cleanly
ctx.window.CalicoI18n.setLang("en");
assert.ok(wdThread.innerHTML.includes("Starting up…"), "EN locale renders Starting up…");
assert.ok(wdThread.innerHTML.includes("Task brief"), "EN locale renders Task brief kicker");
ctx.window.CalicoI18n.setLang("zh");
assert.ok(wdThread.innerHTML.includes("正在启动，等待首条输出…"), "switching back to ZH restores Chinese startup copy");

// Case 3: Startup BLOCKED confirmation dialog renders cleanly & stays clickable while hiding startup note via .asking
es1.emit("live", {
  status: "blocked",
  approval: {
    question: "Do you trust the files in this folder?",
    choices: [
      { label: "Yes, trust this folder", text: "1", current: true },
      { label: "No, exit", text: "2" },
    ],
    screen: "Do you trust the files in this folder?\n❯ 1. Yes, trust this folder\n  2. No, exit",
  },
});
const wdLive = getEl("#wd-live");
assert.equal(wdLive.hidden, false, "startup BLOCKED confirmation card must stay visible");
assert.equal(wdThread.classList.contains("asking"), true, "#wd-thread gets .asking class so .wd-startup-note hides cleanly while task brief remains");
assert.ok(wdLive.innerHTML.includes("Do you trust the files in this folder?"), "confirmation question renders");
assert.ok(wdLive.innerHTML.includes("Yes, trust this folder"), "confirmation choices render");
assert.ok(!wdThread.innerHTML.includes("termcard"), "no raw termcard above confirmation card");

// Clicking choice 0 sends input to pane; clicking data-raw toggles ask-raw terminal peek
(async () => {
  const askEl = makeEl("ask-box");
  const choiceBtn = makeEl("choice-0", "BUTTON");
  choiceBtn.dataset.choice = "0";
  choiceBtn.closest = (sel) => (sel === "button" ? choiceBtn : sel === ".ask" ? askEl : null);
  fetchCalls.length = 0;
  wdLive.dispatch("click", { target: choiceBtn });
  for (let i = 0; i < 8; i++) await Promise.resolve();
  assert.deepEqual(sessionCmds(), [["/api/session/text", { target: bootTarget, input: { text: "1" } }]], "clicking confirmation choice dispatches input to pane");

  const rawBtn = makeEl("raw-toggle", "BUTTON");
  rawBtn.setAttribute("data-raw", "");
  rawBtn.closest = (sel) => (sel === "button" ? rawBtn : null);
  wdLive.dispatch("click", { target: rawBtn });
  assert.ok(wdLive.innerHTML.includes("ask-raw"), "clicking 查看终端 inside confirmation card still expands raw dialog terminal");

  // Clearing BLOCKED status removes .asking and hides #wd-live
  es1.emit("live", { status: "starting" });
  assert.equal(wdThread.classList.contains("asking"), false, "resolving dialog clears .asking");
  assert.equal(wdLive.hidden, true, "resolving dialog hides #wd-live");

  // Case 4: Real structured transcript transitions smoothly out of startup placeholder
  es1.emit("patch", {
    base: 0,
    from: 0,
    msgs: [
      { kind: "user", text: taskText },
      { kind: "assistant", text: "Inspecting the worker drawer now." },
      { kind: "tool", name: "Read", input: "web/app.js", output: "ok" },
    ],
  });
  assert.ok(!wdThread.innerHTML.includes("wd-startup-note"), "real transcript replaces startup note");
  assert.ok(wdThread.innerHTML.includes("Inspecting the worker drawer now."), "assistant message renders");

  // Case 5: Terminal view toggle remains functional via More menu + mode bar when viewing screen/log
  T.store.set("devMode", true);
  T.syncDevModeUI();
  assert.equal(getEl("#wd-mode-seg").hidden, true, "devMode keeps top-bar mode tabs hidden in default chat view");
  assert.equal(getEl("#wd-mp-log").hidden, false, "devMode exposes raw log toggle in More menu");
  getEl("#wd-mp-screen").dispatch("click");
  assert.equal(T.curWdMode(), "screen", "clicking 查看终端屏幕 switches to raw terminal view");
  assert.equal(getEl("#wd-mode-seg").hidden, false, "mode tabs reveal while viewing terminal screen");
  assert.equal(getEl("#wd-viewer").dataset.mode, "screen", "#wd-viewer enters screen mode");
  assert.ok(openedES[openedES.length - 1].url.includes("/stream?mode=screen"), "switching to screen opens /stream?mode=screen");
  getEl("#wd-mode-seg").dispatch("click", { target: wdModeChatBtn });
  assert.equal(T.curWdMode(), "chat", "clicking 对话 tab returns to chat view");
  assert.equal(getEl("#wd-mode-seg").hidden, true, "returning to chat view collapses mode tabs back");

  // Also verify mobile overflow menu terminal toggle with devMode OFF
  T.store.set("devMode", false);
  T.syncDevModeUI();
  assert.equal(getEl("#wd-mp-screen").hidden, false, "mobile overflow 查看终端屏幕 remains available");
  getEl("#wd-mp-screen").dispatch("click");
  assert.equal(T.curWdMode(), "screen", "mobile overflow toggles into terminal view");
  assert.ok(openedES[openedES.length - 1].url.includes("/stream?mode=screen"), "mobile terminal toggle opens /stream?mode=screen");
  getEl("#wd-mp-screen").dispatch("click");
  assert.equal(T.curWdMode(), "chat", "mobile overflow returns to chat view");

  // Case 5b: the drawer acts only as the run's actions say. A run that only reads shows no Ctrl-C; while its
  // agent is a bare shell for a moment (still starting), a message keeps its draft, never typed into the terminal.
  const bootCtx = T.resolveWorkerContext(), bootW = bootCtx.supW, bootPane = bootCtx.liveAgent;
  const bootWActs = bootW.actions, bootPaneActs = bootPane.actions;
  bootW.actions = { read: true };
  T.syncDevModeUI();
  assert.equal(getEl("#wd-mp-interrupt").hidden, true, "a read-only run hides 中断 in the More menu");
  bootW.actions = bootWActs;
  T.syncDevModeUI();
  assert.equal(getEl("#wd-mp-interrupt").hidden, false, "a live run's 中断 comes back");
  bootPane.is_agent = false;
  bootPane.actions = { terminal: true, interrupt: true };
  fetchCalls.length = 0;
  getEl("#wd-input").value = "先看下测试结果";
  getEl("#wd-composer").dispatch("submit");
  for (let i = 0; i < 16; i++) await Promise.resolve();
  assert.equal(sessionCmds().length, 0, "a starting worker's bare-shell pane takes no drawer message, not even as terminal text");
  assert.equal(getEl("#wd-input").value, "先看下测试结果", "the refused message stays in the drawer draft");
  bootPane.is_agent = true;
  bootPane.actions = bootPaneActs;
  getEl("#wd-composer").dispatch("submit");
  for (let i = 0; i < 16; i++) await Promise.resolve();
  assert.deepEqual(sessionCmds(), [["/api/session/prompt", { target: bootTarget, input: { text: "先看下测试结果" } }]], "once its agent is up, the message goes to its prompt");
  T.closeWorkerDrawer({ immediate: true });

  // Case 7: Live agent without supW.task renders solo startup note; ended historical worker with [] keeps normal .thread-empty
  T.openWorkerDrawer({ paneId: "w2:p1", immediate: true });
  openedES[openedES.length - 1].emit("log", { text: rawBootBanner });
  assert.ok(wdThread.innerHTML.includes("wd-startup-note is-solo"), "agent without task brief centers solo startup note");
  assert.ok(!wdThread.innerHTML.includes("is-task-brief") && !wdThread.innerHTML.includes("termcard"), "no empty brief card or termcard");
  T.closeWorkerDrawer({ immediate: true });

  T.drawThread([], wdThread, "这个任务会话没有消息记录。");
  assert.ok(wdThread.innerHTML.includes("thread-empty") && !wdThread.innerHTML.includes("wd-startup-note"), "non-live empty thread uses standard .thread-empty");

  // Case 8: Standalone #detail (#thread) hides startup raw terminal for live agents, preserves plain shell fallback
  T.setCurrent("w1:p1");
  T.drawFallback(rawBootBanner);
  assert.ok(getEl("#thread").innerHTML.includes("is-task-fold") && getEl("#thread").innerHTML.includes("wd-startup-note"), "standalone agent detail renders task brief + startup note");
  assert.ok(!getEl("#thread").innerHTML.includes("termcard") && !getEl("#thread").innerHTML.includes("Claude Code v2.4.0"), "standalone agent detail hides raw boot terminal");

  T.setCurrent("w3:p1");
  T.drawFallback("$ tail -f app.log");
  assert.ok(getEl("#thread").innerHTML.includes("termcard") && getEl("#thread").innerHTML.includes("tail -f app.log"), "plain non-agent shell keeps terminal fallback");

  // Case 9: Timeout fallback in worker drawer after STARTUP_FALLBACK_MS shows status + manual terminal button, NEVER auto-expands raw .wd-startup-term
  T.store.set("devMode", false);
  T.syncDevModeUI();
  T.openWorkerDrawer({ worker: "fix-boot-ui", immediate: true });
  const es9 = openedES[openedES.length - 1];
  es9.emit("meta", { kind: "claude", status: "working", structured: false });
  es9.emit("log", { text: "Running go test ./...\nok internal/calico 1.2s" });
  assert.ok(!wdThread.innerHTML.includes("wd-startup-fallback"), "before timeout, startup placeholder stays quiet");
  advanceTimers(T.STARTUP_FALLBACK_MS - 1000);
  assert.ok(!wdThread.innerHTML.includes("wd-startup-fallback"), "just before threshold, still hides delayed notice");
  advanceTimers(1500);
  assert.ok(wdThread.innerHTML.includes("wd-startup-fallback"), "after threshold, timeout fallback renders");
  assert.ok(wdThread.innerHTML.includes("wd-startup-note is-delayed"), "delayed notice renders");
  assert.ok(wdThread.innerHTML.includes('data-act="startup-term"'), "one-click terminal button renders");
  assert.ok(!wdThread.innerHTML.includes("wd-startup-term") && !wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("Running go test ./..."), "timeout fallback must NEVER auto-expand raw terminal output");

  // Subsequent log frame without alert causes zero DOM churn and never leaks raw text
  const writesAfterFallback = wdThread._innerHTMLWrites;
  es9.emit("log", { text: "Running go test ./...\nPASS all packages" });
  assert.equal(wdThread._innerHTMLWrites, writesAfterFallback, "subsequent log ticks do not rewrite #wd-thread DOM");
  assert.ok(!wdThread.innerHTML.includes("PASS all packages") && !wdThread.innerHTML.includes("wd-startup-term"), "subsequent log ticks never leak raw terminal text");

  // Language switch while in delayed fallback updates copy
  ctx.window.CalicoI18n.setLang("en");
  assert.ok(wdThread.innerHTML.includes("View terminal output"), "EN locale updates fallback button label");
  assert.ok(wdThread.innerHTML.includes("open live terminal to inspect"), "EN locale updates delayed guidance copy");
  ctx.window.CalicoI18n.setLang("zh");
  assert.ok(wdThread.innerHTML.includes("查看终端输出"), "ZH locale restores fallback button label");

  // Structured messages arriving later automatically restore clean structured conversation
  es9.emit("patch", {
    base: 0,
    from: 0,
    msgs: [
      { kind: "user", text: taskText },
      { kind: "assistant", text: "Tests passed." },
    ],
  });
  assert.ok(!wdThread.innerHTML.includes("wd-startup-fallback") && !wdThread.innerHTML.includes("wd-startup-term"), "structured patch clears timeout fallback");
  assert.ok(wdThread.innerHTML.includes("Tests passed."), "structured message displays cleanly");
  T.closeWorkerDrawer({ immediate: true });

  // Case 10: Timeout without logs shows one-click button that opens live terminal with devMode OFF and lets user return to chat
  T.openWorkerDrawer({ paneId: "w2:p1", immediate: true });
  const es10 = openedES[openedES.length - 1];
  es10.emit("meta", { kind: "codex", status: "starting", structured: false });
  advanceTimers(T.STARTUP_FALLBACK_MS + 500);
  assert.ok(wdThread.innerHTML.includes("wd-startup-fallback is-solo") && wdThread.innerHTML.includes("查看终端输出"), "empty-log timeout renders prompt + button");
  assert.ok(!wdThread.innerHTML.includes("wd-startup-term"), "no termcard on empty-log timeout");
  const openTermBtn = makeEl("startup-term-btn", "BUTTON");
  openTermBtn.dataset.act = "startup-term";
  openTermBtn.dataset.scope = "wd";
  openTermBtn.closest = (sel) => (sel === '[data-act="startup-term"]' ? openTermBtn : null);
  dispatchDocClick(openTermBtn);
  assert.equal(T.curWdMode(), "screen", "clicking one-click button opens screen view without devMode");
  assert.equal(getEl("#wd-mode-seg").hidden, false, "peek screen reveals compact chat/screen switcher");
  assert.equal(wdModeLogBtn.hidden, true, "log tab remains hidden while devMode is off");
  assert.ok(openedES[openedES.length - 1].url.includes("/stream?mode=screen"), "one-click button opens live screen SSE");
  getEl("#wd-mode-seg").dispatch("click", { target: wdModeChatBtn });
  assert.equal(T.curWdMode(), "chat", "clicking chat tab returns cleanly from peek screen");
  assert.equal(getEl("#wd-mode-seg").hidden, true, "returning to chat hides switcher again when devMode is off");
  T.closeWorkerDrawer({ immediate: true });

  // Case 11: Standalone #detail view timeout fallback never auto-expands raw terminal text, preserves manual terminal entry without devMode
  T.setView("pane");
  T.setCurrent("w1:p1");
  T.openChat("w1:p1");
  const es11 = openedES[openedES.length - 1];
  es11.emit("meta", { kind: "claude", status: "working", structured: false });
  es11.emit("log", { text: "Building package..." });
  assert.ok(!getEl("#thread").innerHTML.includes("wd-startup-fallback"), "standalone detail hides delayed notice before timeout");
  advanceTimers(T.STARTUP_FALLBACK_MS + 500);
  assert.ok(getEl("#thread").innerHTML.includes("wd-startup-fallback") && getEl("#thread").innerHTML.includes('data-act="startup-term"'), "standalone detail renders delayed notice + manual terminal button after timeout");
  assert.ok(!getEl("#thread").innerHTML.includes("wd-startup-term") && !getEl("#thread").innerHTML.includes("termcard") && !getEl("#thread").innerHTML.includes("Building package..."), "standalone detail must NEVER auto-expand raw terminal text after timeout");
  const detailTermBtn = makeEl("detail-term-btn", "BUTTON");
  detailTermBtn.dataset.act = "startup-term";
  detailTermBtn.dataset.scope = "detail";
  detailTermBtn.closest = (sel) => (sel === '[data-act="startup-term"]' ? detailTermBtn : null);
  dispatchDocClick(detailTermBtn);
  assert.equal(T.curMode(), "screen", "standalone one-click button enters screen mode without devMode");
  T.syncDevModeUI();
  assert.equal(T.curMode(), "chat", "exiting peek screen returns standalone detail to chat mode");
  T.closeStream();
  T.setView("calico");

  // Case 12a: Active known worker (even past old 90s grace or missing created_at) transiently in state.shells stays in chat mode, NEVER opens screen or renders .termcard
  const staleCreatedAt = new Date(Date.now() - 180000).toISOString();
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "fix-boot-ui", label: "优化启动抽屉", pane_id: "w1:p1", kind: "codex", status: "working", task: taskText, cwd: "/tmp/demo", created_at: staleCreatedAt, ended: false },
    ],
    entries: [],
  });
  T.setState({
    ok: true,
    agents: [],
    shells: [
      { pane_id: "w1:p1", name: "fix-boot-ui", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" },
      { pane_id: "w3:p1", name: "logs", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" },
    ],
    machines: [],
  });
  T.openWorkerDrawer({ worker: "fix-boot-ui", paneId: "w1:p1", immediate: true });
  assert.equal(T.isWdShell(), false, "active worker past grace window in state.shells is NOT misclassified as plain shell");
  assert.equal(T.curWdMode(), "chat", "active worker past grace stays in chat mode, never jumps to screen");
  const es12a = openedES[openedES.length - 1];
  assert.ok(es12a.url.endsWith("/api/panes/w1%3Ap1/chat"), "opens /chat SSE instead of /stream?mode=screen");
  es12a.emit("meta", { kind: "", status: "shell", structured: false });
  es12a.emit("log", { text: "dev@box$ codex --dangerously-bypass-approvals-and-sandbox\n>_ OpenAI Codex" });
  assert.ok(!wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("OpenAI Codex"), "transient shell meta + log never leaks .termcard for active worker");
  T.closeWorkerDrawer({ immediate: true });

  // Same guarantee on standalone #detail view
  T.setView("pane");
  T.setCurrent("w1:p1");
  assert.equal(T.isShell(), false, "detail view does not misclassify active worker past grace as plain shell");
  assert.equal(T.curMode(), "chat", "detail view keeps active worker in chat mode");
  T.openChat("w1:p1");
  const es12d = openedES[openedES.length - 1];
  es12d.emit("meta", { kind: "", status: "shell", structured: false });
  es12d.emit("log", { text: "dev@box$ codex --dangerously-bypass-approvals-and-sandbox" });
  assert.ok(!getEl("#thread").innerHTML.includes("termcard") && !getEl("#thread").innerHTML.includes("--dangerously-bypass"), "detail view never renders .termcard for active worker past grace");
  T.closeStream();
  T.setView("calico");

  // Case 12b: Delayed worker metadata — drawer opened by worker name before sup.workers arrives, and #detail cold-opened before state/sup arrive
  T.setSup({ router: { status: "idle", alive: true }, workers: [], entries: [] });
  T.setState({
    ok: true,
    agents: [],
    shells: [{ pane_id: "w8:p1", name: "wk-delayed-codex", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" }],
    machines: [],
  });
  T.openWorkerDrawer({ worker: "wk-delayed-codex", paneId: "w8:p1", immediate: true });
  assert.equal(T.isWdShell(), false, "named worker drawer with delayed sup metadata is NOT misclassified as plain shell");
  assert.equal(T.curWdMode(), "chat", "named worker drawer with delayed metadata opens in chat mode");
  const esDelayWd = openedES[openedES.length - 1];
  esDelayWd.emit("meta", { kind: "", status: "shell", structured: false });
  esDelayWd.emit("log", { text: "dev@box$ codex --full-auto\n>_ OpenAI Codex" });
  assert.ok(!wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("OpenAI Codex"), "delayed metadata drawer never leaks raw .termcard");
  // Once sup metadata arrives, task brief populates cleanly into the startup placeholder
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-delayed-codex", pane_id: "w8:p1", kind: "codex", status: "starting", task: "Late-arriving Codex task", cwd: "/tmp/demo", ended: false }],
    entries: [],
  });
  T.syncWorkerDrawerMeta();
  assert.ok(wdThread.innerHTML.includes("Late-arriving Codex task") && !wdThread.innerHTML.includes("termcard"), "late-arriving worker metadata populates task brief without terminal leak");
  T.closeWorkerDrawer({ immediate: true });

  // #detail cold-opened before state & sup arrive (metadata pending)
  T.setState({ ok: false, agents: [], shells: [], machines: [] });
  T.setSup({ router: { status: "idle", alive: true }, workers: [], entries: [] });
  T.setView("pane");
  T.setCurrent("w9:p1");
  assert.equal(T.curMode(), "chat", "detail cold load with pending metadata defaults to chat");
  T.openChat("w9:p1");
  const esDelayDetail = openedES[openedES.length - 1];
  esDelayDetail.emit("meta", { kind: "codex", status: "starting", structured: false });
  esDelayDetail.emit("log", { text: "dev@box$ codex --full-auto", boot_only: true });
  assert.ok(getEl("#thread").innerHTML.includes("wd-startup-note") && !getEl("#thread").innerHTML.includes("termcard") && !getEl("#thread").innerHTML.includes("--full-auto"), "detail cold load with meta.kind=codex never leaks .termcard");
  T.closeStream();
  T.setView("calico");

  // Case 12c: Ended worker dropped back to state.shells & genuine plain shells still open directly in screen mode
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "fix-boot-ui", label: "优化启动抽屉", pane_id: "w1:p1", kind: "claude", status: "failed", task: taskText, cwd: "/tmp/demo", ended: true },
    ],
    entries: [],
  });
  T.setState({
    ok: true,
    agents: [],
    shells: [
      { pane_id: "w1:p1", name: "fix-boot-ui", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" },
      { pane_id: "w3:p1", name: "logs", kind: "", status: "shell", is_agent: false, cwd: "/tmp/demo" },
    ],
    machines: [],
  });
  T.openWorkerDrawer({ worker: "fix-boot-ui", paneId: "w1:p1", immediate: true });
  const shellCtx = T.resolveWorkerContext();
  assert.equal(shellCtx.liveAgent, null, "ended shell fallback pane must not be treated as liveAgent");
  assert.equal(T.curWdMode(), "screen", "ended dropped-to-shell worker pane opens directly in screen mode");
  T.drawThread([], wdThread, "这个任务会话没有消息记录。");
  assert.ok(!wdThread.innerHTML.includes("wd-startup-note"), "drawThread([]) on ended shell pane never renders startup placeholder");
  T.closeWorkerDrawer({ immediate: true });

  // Genuine plain shell in #detail keeps screen mode + .termcard fallback untouched
  T.setView("pane");
  T.setCurrent("w3:p1");
  assert.equal(T.isShell(), true, "plain shell stays classified as shell");
  assert.equal(T.curMode(), "screen", "plain shell opens directly in screen mode");
  T.drawFallback("$ ps aux");
  assert.ok(getEl("#thread").innerHTML.includes("termcard") && getEl("#thread").innerHTML.includes("ps aux"), "plain shell retains .termcard fallback");
  T.setView("calico");

  console.log("ALL_WORKER_STARTUP_TERM_TESTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker startup terminal hiding test failed: %v\n%s", err, out)
	}
}
