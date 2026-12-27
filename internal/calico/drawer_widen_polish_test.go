package calico

import (
	"path/filepath"
	"testing"
)

func TestWebDrawerWidenAndWorkerDrawerPolish(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS & Sync Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".sd-act-btn:focus-visible") && src.includes("outline-offset: -2px") && src.includes("box-shadow: none"), name + " uses restrained inset outline focus ring on drawer action buttons");
  assert.ok(src.includes(".sd-act-btn:focus:not(:focus-visible)"), name + " suppresses lingering box-shadow/outline on pointer focus");
  assert.ok(src.includes("@media (forced-colors: active)") && src.includes("outline-color: Highlight;"), name + " provides forced-colors focus fallback");
  assert.ok(src.includes(".turn > .msg.assistant.is-interim"), name + " styles inline interim narration cleanly on paper stream");
  assert.ok(src.includes(".tl-cap-summary.is-mono") && src.includes(".tl-capsule.is-live .tl-cap-summary.is-live-target"), name + " styles active single-line concrete command/file target");
  assert.ok(/\.msg\.user\.is-task-fold\s*\{[^}]*border-radius:\s*0;[^}]*border:\s*0;[^}]*background:\s*transparent;[^}]*box-shadow:\s*none;/s.test(src), name + " keeps .is-task-fold frameless and transparent on paper stream");
  assert.ok(!/\.msg\.user\.is-task-fold\s*\{[^}]*border:\s*1px/s.test(src) && !/\.msg\.user\.is-task-fold:hover/s.test(src), name + " does not draw a boxed card border around .is-task-fold");
  assert.ok(/\.wd-task-fold-head\s*\{[^}]*display:\s*inline-flex;[^}]*border:\s*0;[^}]*background:\s*transparent;/s.test(src), name + " keeps .wd-task-fold-head as a lightweight borderless disclosure row");
  assert.ok(/\.wd-dp-bar\s*\{[^}]*width:\s*var\(--rail-col,\s*18px\);/s.test(src), name + " aligns .wd-dp-bar coaxially with the 1px execution rail");
  assert.ok(/\.wd-task-fold-body\s*\{[^}]*margin:\s*4px 0 4px var\(--rail-x,\s*8\.5px\);[^}]*border-top:\s*0;[^}]*border-left:\s*1px solid var\(--line\);[^}]*background:\s*transparent;/s.test(src), name + " aligns frameless .wd-task-fold-body left 1px hairline directly onto the execution rail");
}
assert.ok(appSrc.includes("function syncWdSummaryBar("), "web/app.js must define syncWdSummaryBar");

// ─── 2. Runtime VM Verification ───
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
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _html = "", _text = "", blurCount = 0;
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 480, clientHeight: 720, scrollWidth: 480, scrollHeight: 720,
    offsetWidth: 300, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    dataset: {}, children: [], parentElement: null, classList: makeClassList(),
    _qs: {}, _qsa: {},
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "", willChange: "", overflowAnchor: "",
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    get blurCount() { return blurCount; },
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "title") el.title = String(v); if (k === "href") el.href = String(v); },
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : ""),
    removeAttribute: (k) => attrs.delete(k),
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch: (type, ev = {}) => {
      const e = { type, target: el, currentTarget: el, detail: 0, preventDefault() {}, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector: (sel) => {
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel);
      el._qs[sel] = c;
      return c;
    },
    querySelectorAll: (sel) => el._qsa[sel] || [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => { blurCount++; },
    setPointerCapture: () => {},
    append: () => {},
    appendChild: (c) => { c.parentElement = el; el.children.push(c); return c; },
    remove: () => {},
    getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  if (!bySel.has(sel)) {
    const el = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
};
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
getEl("#file-view").hidden = true;
getEl("#thread-drawer").hidden = true;
getEl("#worker-drawer").hidden = true;
getEl(".side").offsetWidth = 300;

const storage = new Map();
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "widen-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class {
    constructor(url) {
      this.url = String(url);
      this._ls = new Map();
      if (!ctx.__esList) ctx.__esList = [];
      ctx.__esList.push(this);
    }
    addEventListener(t, fn) { if (!this._ls.has(t)) this._ls.set(t, []); this._ls.get(t).push(fn); }
    emit(t, payload) {
      const data = typeof payload === "string" ? payload : JSON.stringify(payload);
      for (const fn of [...(this._ls.get(t) || [])]) fn({ type: t, data });
    }
    close() { this.closed = true; }
  },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1px") || (q.includes("min-width: 1281px") && ctx.innerWidth >= 1281),
    addEventListener() {},
  }),
  getComputedStyle: (el) => ({ getPropertyValue: (k) => el?.style?.getPropertyValue?.(k) || "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl("", tag),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__dw = {",
  "    setView: (v) => { view = v; },",
  "    setState: (s) => { state = s; },",
  "    setSup: (s) => { sup = normSup(s); },",
  "    setWdLive: (v) => { wdLastLive = v; },",
  "    drawerDefaultW, drawerWideW, drawerNormalMaxW, unifiedDrawerW, setUnifiedDrawerWide,",
  "    openWorkerDrawer, closeWorkerDrawer, drawThread, renderStartupPlaceholder, syncWorkerDrawerMeta,",
  "    isWdShell, curWdMode, isBootingAgentWorker,",
  "    tlShortenCommand, tlShortenFileLabel, tlActiveLiveHeadline, store,",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__dw;

// ─── 2a. Clear 50:50 remaining-space width separation across 1281 / 1440 / 1600 / 1920 desktop viewports (#t24295) ───
for (const [vw, sideW, wantDefault, wantWide] of [
  [1281, 300, 440, 540],
  [1440, 300, 490, 570],
  [1600, 300, 540, 650],
  [1920, 300, 540, 810],
]) {
  ctx.innerWidth = vw;
  getEl(".side").offsetWidth = sideW;
  const defW = T.drawerDefaultW();
  const wideW = T.drawerWideW();
  const avail = vw - sideW;
  assert.equal(defW, wantDefault, vw + "px default width");
  assert.equal(wideW, wantWide, vw + "px wide width=" + wideW + " must split remaining space 50:50 (floor 540px)");
  assert.ok(wideW - defW >= 80, vw + "px wide-vs-default delta must be >=80px (got " + (wideW - defW) + ")");
  assert.ok(avail - wideW >= 320, vw + "px leaves >=320px for left main chat");
  if (avail * 0.5 >= 540) {
    assert.ok(Math.abs((avail - wideW) - wideW) <= 1, vw + "px expanded sidebar splits main:drawer symmetrically 50:50");
  }
}

// ─── 2b. Stale/oversized localStorage.drawerW (e.g. 795px from prior grip drag) cannot collapse widen delta ───
ctx.innerWidth = 1920;
getEl(".side").offsetWidth = 300;
T.store.set("drawerW", 795);
T.setUnifiedDrawerWide(false);
const clampedNormal = T.unifiedDrawerW();
assert.ok(T.drawerWideW() - clampedNormal >= 160, "normal width is clamped below wideW - 160 even with stale drawerW=795");

T.setView("calico");
T.setState({
  agents: [{ pane_id: "p1", name: "fix-nits", label: "修三处硬伤", kind: "agy", status: "working", is_agent: true, cwd: "/work/repo" }],
  machines: [{ id: "", name: "hub", local: true, online: true, home: "/home/dev" }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{ name: "fix-nits", label: "修三处硬伤", pane_id: "p1", status: "working", task: "在独立 git worktree 里修复做梦静默与 plist 误链问题" }],
  entries: [],
});

ctx.innerWidth = 1440;
getEl(".side").offsetWidth = 300;
T.store.set("drawerW", 795);
T.openWorkerDrawer({ worker: "fix-nits" });
const wdWiden = getEl("#wd-mp-widen");
const wBefore = parseInt(getEl("#app").style.getPropertyValue("--drawer-w"), 10);
// Pointer click widen -> blurs button, widens to 570px (exact 50:50 of 1140px avail)
wdWiden.dispatch("click", { detail: 1 });
const wWide = parseInt(getEl("#app").style.getPropertyValue("--drawer-w"), 10);
assert.equal(wWide, 570, "clicking widen expands worker drawer to 570px (50:50 split) at 1440px");
assert.ok(wWide - wBefore >= 80, "widening moves cleanly by >=80px even with stale drawerW");
assert.equal(wdWiden.blurCount, 1, "pointer click releases focus so no sticky focus box remains");
assert.equal(wdWiden.getAttribute("aria-pressed"), "true");

// Keyboard click restore (detail: 0) -> keeps focus for keyboard users & cleans stale oversized drawerW back to 490px
wdWiden.dispatch("click", { detail: 0 });
const wRestored = parseInt(getEl("#app").style.getPropertyValue("--drawer-w"), 10);
assert.equal(wRestored, 490, "clicking restore cleans stale oversized drawerW and snaps back to 490px default");
assert.equal(wdWiden.blurCount, 1, "keyboard activation does not blur button");
assert.equal(wdWiden.getAttribute("aria-pressed"), "false");

// Zero-movement pointer click on #wd-grip must NOT poison drawerW
wdWiden.dispatch("click", { detail: 1 }); // widen back to 570
const wdGrip = getEl("#wd-grip");
wdGrip.dispatch("pointerdown", { pointerId: 9, clientX: 1440 - 570 });
wdGrip.dispatch("pointerup", { pointerId: 9 });
assert.equal(T.store.get("drawerW", 0), 0, "zero-movement click on #wd-grip does not write wide width into drawerW");
assert.equal(wdWiden.getAttribute("aria-pressed"), "true");

// ─── 2c. Polish #3: Header stays minimal 2 lines (top #wd-summary always hidden; details tucked in #wd-mp-summary) ───
const wdSummary = getEl("#wd-summary");
assert.equal(wdSummary.hidden, true, "direct worker open hides top #wd-summary immediately (0 CLS)");

// Opened from notebook with distinct parent project title -> top header stays strictly 2 lines (no redundant summary in topbar or More menu)
T.closeWorkerDrawer({ immediate: true });
T.openWorkerDrawer({ worker: "fix-nits", title: "Calico v0.3.33 灰度队列", note: "串行合入验收" });
assert.equal(wdSummary.hidden, true, "top #wd-summary stays hidden to preserve minimal 2-line header");
T.closeWorkerDrawer({ immediate: true });
T.openWorkerDrawer({ worker: "fix-nits", title: "在独立 git worktree 里修复做梦静默与 plist 误链问题" });
assert.equal(wdSummary.hidden, true, "notebook title duplicating 任务背景 brief keeps top #wd-summary hidden");

// ─── 2d. Polish #1 & #2: Concrete active command/file headline + cwd strip + visible interim narration ───
assert.equal(
  T.tlShortenCommand("git -C /work/repo worktree add -b fix/foo /tmp/wt HEAD", "/work/repo", "/home/dev"),
  "git worktree add -b fix/foo /tmp/wt HEAD",
  "strips git -C <cwd> cleanly"
);
assert.equal(
  T.tlShortenCommand("cd /work/repo && go test /work/repo/internal/calico", "/work/repo", "/home/dev"),
  "go test internal/calico",
  "strips cd <cwd> && and cwd prefix from command args"
);
assert.equal(T.tlShortenFileLabel("internal/calico/dream.go"), "dream.go", "extracts concise filename");
assert.equal(T.tlShortenFileLabel("web/index.html"), "web/index.html", "preserves parent dir for generic basename");

const wdThread = getEl("#wd-thread");
T.setWdLive({ status: "working", tail: "" });
T.drawThread([
  { kind: "user", turn_id: "t1", text: "在独立 git worktree 里修复做梦静默与 plist 误链问题" },
  { kind: "tool", turn_id: "t1", step_id: "s1", name: "run_command", category: "command", input: "git -C /work/repo worktree add -b fix/nits /tmp/wt HEAD", output: "ok", status: "done", duration_ms: 800 },
  { kind: "assistant", turn_id: "t1", phase: "interim", text: "已建好 worktree，正在查三处代码（做梦静默、plist 误链与默认目录）。" },
  { kind: "tool", turn_id: "t1", step_id: "s2", name: "read_file", category: "read", input: "/work/repo/internal/calico/dream.go", status: "running", started_at: Date.now() - 1500 },
], wdThread);
const outHtml = wdThread.innerHTML;
assert.ok(outHtml.includes("任务背景"), "first brief renders 任务背景 fold row");
assert.equal(wdSummary.hidden, true, "top #wd-summary stays hidden while 任务背景 fold row is rendered");
assert.ok(outHtml.includes('class="msg assistant is-interim"') && outHtml.includes("已建好 worktree，正在查三处代码"), "agent interim narration flows directly in paper stream");
assert.ok(outHtml.includes('class="shimmer-phrase">读取</span>') && outHtml.includes(">dream.go</span>"), "active collapsed row surfaces 读取 dream.go directly");
assert.ok(!outHtml.includes("正在查阅代码"), "does not fall back to generic phase text when concrete file exists");

// Active running command directly surfaces concrete command with cwd stripped
T.drawThread([
  { kind: "user", turn_id: "t1", text: "建 worktree" },
  { kind: "tool", turn_id: "t1", step_id: "s1", name: "run_command", category: "command", input: "git -C /work/repo worktree add -b fix/nits /tmp/wt HEAD", status: "running", started_at: Date.now() - 2300 },
], wdThread);
const cmdHtml = wdThread.innerHTML;
assert.ok(cmdHtml.includes('class="shimmer-phrase">运行</span>') && cmdHtml.includes("git worktree add -b fix/nits /tmp/wt HEAD"), "active command row displays concrete stripped command");
assert.ok(!cmdHtml.includes("正在运行校验"), "does not render vague 正在运行校验 when concrete command is available");

// ─── 2e. Zero terminal flash when loading a freshly-started remote Mac worker ───
// Scenario A: stale #wd-viewer[data-mode="screen"] from a prior shell must switch back to
// data-mode="chat" BEFORE #worker-drawer unhides (recorded via hidden setter hook).
T.closeWorkerDrawer({ immediate: true });
const wdViewer = getEl("#wd-viewer");
const wdDrawerEl = getEl("#worker-drawer");
wdViewer.dataset.mode = "screen"; // simulate stale terminal mode from earlier shell
let modeAtUnhide = null;
let wdHiddenVal = true;
Object.defineProperty(wdDrawerEl, "hidden", {
  get() { return wdHiddenVal; },
  set(v) {
    if (wdHiddenVal && !v) modeAtUnhide = wdViewer.dataset.mode;
    wdHiddenVal = !!v;
  },
  configurable: true,
});

// Remote Mac worker just spawned (<18s ago): pane temporarily appears in state.shells (is_agent: false)
// BEFORE remote herdr detects the CLI process, and remote /chat SSE briefly emits meta{status:"shell",kind:""} + log!
const recentCreatedAt = new Date(Date.now() - 2000).toISOString();
T.setState({
  agents: [],
  shells: [{ pane_id: "w8:p1@mac", name: "mac-sql", kind: "", status: "shell", is_agent: false, cwd: "/Users/dev/repo", machine: "mac" }],
  machines: [{ id: "mac", name: "Mac", local: false, online: true, home: "/Users/dev" }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [{
    name: "mac-sql",
    label: "Mac改SQL并干跑",
    pane_id: "w8:p1@mac",
    kind: "claude",
    status: "starting",
    created_at: recentCreatedAt,
    task: "在 Mac 上定位仓库并修改 SQL 干跑验证",
    ended: false,
  }],
  entries: [],
});

T.openWorkerDrawer({ worker: "mac-sql", immediate: true });
assert.equal(modeAtUnhide, "chat", "#wd-viewer must already be data-mode=chat BEFORE #worker-drawer unhides (zero 1-frame terminal flash)");
assert.equal(T.isBootingAgentWorker(), true, "freshly spawned worker recognized as booting agent");
assert.equal(T.isWdShell(), false, "booting remote agent worker temporarily in state.shells is NOT treated as plain shell");
assert.equal(T.curWdMode(), "chat", "booting remote agent worker opens in structured chat mode, never screen");
assert.equal(wdViewer.dataset.mode, "chat", "#wd-viewer stays in chat mode");
const wdStatusEl = getEl("#wd-status");
assert.equal(wdStatusEl.className, "status starting", "booting remote worker header status pill shows starting, never shell");
assert.ok(!wdStatusEl.innerHTML.includes("终端"), "booting remote worker header status label must not say 终端");
const macES = ctx.__esList[ctx.__esList.length - 1];
assert.ok(macES.url.includes("/api/panes/w8%3Ap1%40mac/chat"), "opens /chat SSE, not /stream?mode=screen");

// Remote node emits transient meta{status:"shell",kind:""} + raw terminal log before agent detection
macES.emit("meta", { kind: "", status: "shell", structured: false });
macES.emit("log", { text: "zsh% claude --dangerously-skip-permissions\n████ Claude Code" });
assert.equal(wdViewer.dataset.mode, "chat", "transient shell meta must not flip #wd-viewer to screen");
assert.ok(!wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("fallback-note") && !wdThread.innerHTML.includes("zsh% claude"), "transient shell meta + log must NEVER leak raw terminal card into #wd-thread");
assert.ok(wdThread.innerHTML.includes("is-task-fold") && wdThread.innerHTML.includes("wd-startup-note"), "shows calm task brief + startup placeholder during remote boot");

// Structured transcript arrives after delay -> smooth fill in chat mode
macES.emit("reset", {});
macES.emit("meta", { kind: "claude", status: "working", structured: true });
macES.emit("patch", {
  base: 0,
  from: 0,
  msgs: [
    { kind: "user", turn_id: "m1", text: "在 Mac 上定位仓库并修改 SQL 干跑验证" },
    { kind: "assistant", turn_id: "m1", phase: "interim", text: "正在定位仓库并检查 SQL 定义。" },
    { kind: "tool", turn_id: "m1", step_id: "ms1", name: "run_command", category: "command", input: "git status -s", status: "running", started_at: Date.now() - 400 },
  ],
});
macES.emit("live", { status: "working", tail: "" });
assert.equal(wdViewer.dataset.mode, "chat", "stays in chat mode after transcript arrives");
assert.equal(wdStatusEl.className, "status working", "header status pill upgrades to working once /chat live arrives");
assert.ok(wdThread.innerHTML.includes("正在定位仓库并检查 SQL 定义。") && wdThread.innerHTML.includes("git status -s"), "structured transcript renders cleanly");
assert.ok(!wdThread.innerHTML.includes("termcard"), "zero terminal artifacts after transcript arrives");
T.closeWorkerDrawer({ immediate: true });
assert.equal(wdViewer.dataset.mode, "chat", "closing drawer resets #wd-viewer cleanly to chat mode");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("drawer widen & worker drawer polish contract test failed: %v\n%s", err, out)
	}
}
