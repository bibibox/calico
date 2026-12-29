package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerDrawerPaperPolishContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebInlinedAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static HTML / CSS / i18n Contracts ───
{
  const name = "web/index.html", src = htmlSrc;
  assert.ok(
    src.includes('id="wd-peek-foot"')
      && src.includes('id="wd-interject-btn"')
      && src.includes('id="wd-composer"')
      && src.includes('id="wd-composer-collapse"'),
    name + " must preserve peek-foot -> on-demand composer jump markup (never permanent composer)",
  );
}

{
  const name = "web/app.css", src = cssSrc;
  // 1a) Frameless #wd-interject-btn (no stiff white bordered box)
  const pillMatch = src.match(/\.wd-pill-btn\s*\{([^}]*)\}/);
  assert.ok(pillMatch && pillMatch[1].includes("border: 0;") && pillMatch[1].includes("background: transparent;"), name + " .wd-pill-btn must be frameless transparent text entry");
  const interjectMatch = src.match(/\.wd-interject-btn\s*\{([^}]*)\}/);
  assert.ok(interjectMatch && interjectMatch[1].includes("border: 0;") && interjectMatch[1].includes("background: transparent;"), name + " .wd-interject-btn must remove stiff white-box border");

  // 1b) Header metadata restored cleanly (desktop keeps #wd-kind, #wd-role, .wd-model-effort; mobile restores .wd-meta-kind and hides .wd-cwd)
  assert.ok(!/^\.wd-meta > #wd-model \.wd-model-effort/m.test(src), name + " desktop header must keep .wd-model-effort visible");
  assert.ok(src.includes(".wd-head .wd-meta > .wd-cwd { display: none !important; }"), name + " mobile <=760px must hide .wd-cwd so #wd-model is not crowded");
  assert.ok(src.includes(".wd-head .wd-meta > .wd-meta-kind:not([hidden])"), name + " mobile <=760px must restore inline .wd-meta-kind engine label");

  // 1c) Inline step rail completely removed (single authoritative bottom #wd-todo-trigger + #wd-todo-sheet)
  assert.ok(!src.includes(".wd-plan-inline") && !src.includes(".wd-plan-fold"), name + " must remove inline step rail CSS in favor of single bottom todo dock");
}

for (const sym of ["function tlFormatCompactDurMs(", "function wdCompactCwdLabel("]) {
  assert.ok(appSrc.includes(sym), "web/app.js must declare hoisted " + sym);
}
for (const removed of ["wdInlinePlanShown", "computeWdInlinePlanState", "renderWdInlinePlanHtml", "isWdLastTurnShortBody"]) {
  assert.ok(!appSrc.includes(removed), "web/app.js must remove inline step rail symbol " + removed);
}

// ─── 2. Runtime VM Harness ───
function makeClassList(initial = "") {
  const set = new Set(String(initial).split(/\s+/).filter(Boolean));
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
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, open: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 520, clientHeight: 740, scrollWidth: 520, scrollHeight: 740,
    dataset: {}, children: [], parentElement: null, isConnected: true,
    classList: makeClassList(),
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
      transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
    },
    get innerHTML() { return _html; },
    set innerHTML(v) { _html = String(v); },
    get textContent() { return _text; },
    set textContent(v) { _text = String(v); },
    get childElementCount() { return el.children.length || (_html ? 1 : 0); },
    setAttribute: (k, v) => { attrs.set(k, String(v)); if (k === "inert") el.inert = true; },
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => { attrs.delete(k); if (k === "inert") el.inert = false; },
    hasAttribute: (k) => attrs.has(k),
    addEventListener: (t, fn) => { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener: (t, fn) => { const arr = listeners.get(t); if (arr) listeners.set(t, arr.filter((f) => f !== fn)); },
    dispatch: (type, ev = {}) => {
      const e = { type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector: (sel) => (sel === ".in-active-thread" || sel === ".thread-skel" ? null : getEl(id + ":" + sel)),
    querySelectorAll: () => [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
    appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    removeChild: (n) => { el.children = el.children.filter((x) => x !== n); return n; },
    getBoundingClientRect: () => ({ top: 0, left: 0, right: 520, bottom: 740, width: 520, height: 740 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  if (!bySel.has(key)) bySel.set(key, makeEl(key.startsWith("#") ? key.slice(1) : key));
  return bySel.get(key);
};
for (const id of [
  "app", "v-calico", "worker-drawer", "worker-scrim", "wd-thread", "wd-live",
  "wd-title", "wd-kind", "wd-meta-kind", "wd-role", "wd-status", "wd-model", "wd-cwd",
  "wd-dock-wrap", "wd-todo-sheet", "wd-todo-list", "wd-todo-trigger", "wd-todo-count", "wd-todo-cur",
  "wd-peek-foot", "wd-peek-note", "wd-interject-btn", "wd-composer", "wd-input", "wd-send", "wd-composer-collapse",
]) {
  getEl("#" + id);
}
getEl("#wd-composer").hidden = true;
getEl("#wd-peek-foot").hidden = false;

const noop = () => {};
const storeMap = new Map();
const ctx = {
  console,
  queueMicrotask: (fn) => fn(),
  setTimeout: () => 1, clearTimeout: noop,
  setInterval: () => 1, clearInterval: noop,
  requestAnimationFrame: (fn) => { fn(1000); return 1; },
  cancelAnimationFrame: noop,
  performance: { now: () => 1000 },
  innerWidth: 1194, innerHeight: 834, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: {
    getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
    setItem: (k, v) => storeMap.set(k, String(v)),
    removeItem: (k) => storeMap.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  CSS: { escape: (s) => String(s), supports: () => true },
  URL, URLSearchParams,
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  fetch: async () => ({ ok: true, json: async () => ({}), text: async () => "{}" }),
  addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
  document: {
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    body: makeEl("body", "BODY"),
    activeElement: null, hidden: false, visibilityState: "visible",
    querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", tag),
    addEventListener: noop, removeEventListener: noop,
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__wdPolish = {",
  "    drawThread, syncWorkerDrawerMeta, syncWorkerComposerUI, openWorkerDrawer, closeWorkerDrawer,",
  "    wdCompactCwdLabel, tlFormatCompactDurMs, refreshAllForLang,",
  "    setWorkerEnv: ({ status, cwd, ended = false, machines = [{ id: '', name: 'hub', home: '/home/dev', local: true, online: true }], machine = '' }) => {",
  "      activeWorkerKey = 'wk-polish'; wdWorkerName = 'wk-polish'; wdPaneId = ended ? '' : 'w9:p1';",
  "      wdWasLive = !ended; wdComposerOpen = false;",
  "      // As session_actions.go judges them: the worker's own Antigravity pane (paneActions) and its run live there (workerActions); an ended run without a session gets none.",
  "      state = { ok: true, machines, agents: ended ? [] : [{ pane_id: 'w9:p1', name: 'wk-polish', label: '构建跨平台发布包', kind: 'agy', status, is_agent: true, cwd, machine, actions: { read: true, terminal: true, interrupt: true, approve: true, send: 'prompt' } }], shells: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-polish', label: '构建跨平台发布包', pane_id: ended ? '' : 'w9:p1', kind: 'agy', status, cwd, machine, ended, ...(ended ? {} : { actions: { read: true, terminal: true, interrupt: true, approve: true, send: 'worker' } }) }] };",
  "      wdLastLive = status === 'working' ? { status: 'working', tail: 'building' } : null;",
  "    },",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__wdPolish;
const wd = getEl("#wd-thread");

function resetWd() {
  wd._tlState = null; wd._sig = ""; wd._dataSigAll = ""; wd._blocks = null;
  wd._turnIds = null; wd._turnDataSigs = null; wd._turnContentKeys = null;
  wd.innerHTML = "";
}

// ─── 3. Restored Header Metadata: Visible #wd-kind/#wd-role + Distinguishable CWD + Full Path Tooltip ───
T.setWorkerEnv({ status: "waiting", cwd: "/home/dev/agent-workspace/open-release/calico-cli" });
T.syncWorkerDrawerMeta({ skipThreadRedraw: true });
assert.equal(getEl("#wd-kind").hidden, false, "#wd-kind engine label is restored");
assert.equal(getEl("#wd-kind").textContent, "antigravity");
assert.equal(getEl("#wd-role").hidden, false, "#wd-role worker role label is restored");
assert.equal(getEl("#wd-meta-kind").hidden, false, "#wd-meta-kind mobile engine label stays populated");
assert.equal(getEl("#wd-cwd").textContent, "~/…/open-release/calico-cli", "#wd-cwd displays distinguishable parent/leaf path");
assert.equal(getEl("#wd-cwd").title, "/home/dev/agent-workspace/open-release/calico-cli", "#wd-cwd title preserves full path tooltip");

// Multi-machine distinguishable cwd keeps machine prefix + relative parent/leaf
assert.deepEqual(
  { ...T.wdCompactCwdLabel("/Users/alex/code/shop-web", "~/code/shop-web", "mac", [{ id: "", name: "hub" }, { id: "mac", name: "mac" }]) },
  { label: "mac · ~/code/shop-web", fullTitle: "mac · /Users/alex/code/shop-web" },
);
assert.deepEqual(
  { ...T.wdCompactCwdLabel("/var/data/builds/team/calico-cli", "/var/data/builds/team/calico-cli", "", [{ id: "", name: "hub" }]) },
  { label: "/…/team/calico-cli", fullTitle: "/var/data/builds/team/calico-cli" },
);

// Compact duration helper preserves seconds for >= 60s (e.g. 1m 59s, 35m 46s)
assert.equal(T.tlFormatCompactDurMs(119 * 1000), "1m 59s");
assert.equal(T.tlFormatCompactDurMs((35 * 60 + 46) * 1000), "35m 46s");
assert.equal(T.tlFormatCompactDurMs(4200), "4.2s");
assert.equal(T.tlFormatCompactDurMs(30), "");

// ─── 4. Single Authoritative Bottom Todo Dock + Waiting CoT Stay-Active (#t23640) + Settled Concise Summary (#t23656) + Frameless Interject Flow ───
resetWd();
const waitingMsgs = [
  { kind: "user", turn_id: "t1", text: "构建发布包并跑通双端冒烟" },
  { kind: "thought", turn_id: "t1", step_id: "s1", summary: "检查构建脚本", duration_ms: 35 * 60 * 1000 + 46000, text: "确认打包配置" },
  { kind: "tool", turn_id: "t1", step_id: "s2", name: "edit_file", category: "edit", input: "scripts/build.sh", output: "ok", diff_stat: { added: 148, removed: 4 } },
  { kind: "tool", turn_id: "t1", step_id: "s3", name: "edit_file", category: "edit", input: "packaging/checksums.ts", output: "ok", diff_stat: { added: 96, removed: 0 } },
  { kind: "tool", turn_id: "t1", step_id: "s4", name: "update_steps", input: "3/6", detail: [
    "[x] 校验版本标签与多平台构建配置",
    "[x] 编译 Linux / macOS 发行包并生成校验和",
    "[>] 等待云端构建流水线完成",
    "[ ] 拉取双端产物并执行冒烟测试",
    "[ ] 比对离线包体积与首屏性能基线",
    "[ ] 汇总验收报告并回传主会话",
  ].join("\n") },
  { kind: "assistant", turn_id: "t1", text: "已设 15 分钟定时器巡检云端构建流水线进展，产出就绪后自动接续双端冒烟验收。" },
];
T.drawThread(waitingMsgs, wd);
const htmlWait = wd.innerHTML;

// While worker is waiting on background tasks (#t23640), latest CoT stays active & expanded — NEVER stamped is-done / 已完成
assert.ok(htmlWait.includes('class="tl-capsule is-live is-waiting is-expanded"'), "waiting state keeps latest CoT active and expanded: " + htmlWait);
assert.ok(htmlWait.includes("等待后台任务") && htmlWait.includes("· 改 2 个文件"), "waiting state displays calm waiting headline with rich progress summary: " + htmlWait);
assert.ok(htmlWait.includes('class="dot waiting"') && !htmlWait.includes('class="tl-spin"'), "no running waveform while waiting without a live step");
assert.ok(!htmlWait.includes("已完成"), "waiting state must NOT falsely stamp 已完成");
assert.ok(!htmlWait.includes('class="tl-capsule is-done"'), "waiting state must NOT collapse CoT as is-done");

// Zero inline step rail in stream -> single clickable #wd-todo-trigger in bottom dock
assert.ok(!htmlWait.includes('class="wd-plan-inline"') && !htmlWait.includes('class="wd-plan-fold"'), "no duplicate inline step rail in message stream");
assert.equal(getEl("#wd-todo-trigger").hidden, false, "bottom #wd-todo-trigger is always the single authoritative todo entry");
assert.equal(getEl("#wd-todo-count").textContent, "3/6 步");
assert.equal(getEl("#wd-peek-note").hidden, true, "#wd-peek-note yields cleanly to #wd-todo-trigger");
assert.equal(getEl("#wd-peek-foot").hidden, false, "peek footer stays visible by default");
assert.equal(getEl("#wd-composer").hidden, true, "composer is NEVER permanently visible");

// Once worker truly settles (waiting -> idle), CoT folds cleanly into frameless concise summary + diff footer
T.setWorkerEnv({ status: "idle", cwd: "/home/dev/agent-workspace/open-release/calico-cli" });
T.drawThread(waitingMsgs, wd);
const htmlIdle = wd.innerHTML;
assert.ok(htmlIdle.includes('class="tl-capsule is-done"') && !htmlIdle.includes("is-expanded"), "settled idle turn folds CoT automatically: " + htmlIdle);
assert.ok(htmlIdle.includes(">改 2 个文件<") && !htmlIdle.includes("已完成 ·"), "collapsed done capsule says what it did: " + htmlIdle);
assert.ok(!htmlIdle.includes("已完成前置步骤"), "collapsed done capsule must not erase CoT/tool summary into generic prior-steps copy");
assert.ok(!htmlIdle.includes('class="turn-foot-meta"') && htmlIdle.includes("改 2 个文件"), "a settled turn's folded line says the files changed, no footer repeating it");

// Click frameless 直接插话 -> opens #wd-composer, click 收起 -> restores #wd-peek-foot
getEl("#wd-interject-btn").dispatch("click");
assert.equal(getEl("#wd-composer").hidden, false, "clicking #wd-interject-btn reveals #wd-composer");
assert.equal(getEl("#wd-peek-foot").hidden, true, "peek footer hides while composer is open");
getEl("#wd-composer-collapse").dispatch("click");
assert.equal(getEl("#wd-composer").hidden, true, "clicking collapse hides #wd-composer");
assert.equal(getEl("#wd-peek-foot").hidden, false, "peek footer returns cleanly");

// English locale check for waiting stay-active & settled concise CoT summary
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
resetWd();
T.setWorkerEnv({ status: "waiting", cwd: "/home/dev/agent-workspace/open-release/calico-cli" });
T.drawThread(waitingMsgs, wd);
assert.ok(wd.innerHTML.includes('class="tl-capsule is-live is-waiting is-expanded"') && wd.innerHTML.includes("Waiting on task") && wd.innerHTML.includes("· edited 2 files"), "EN waiting state stays active/expanded without Done stamp: " + wd.innerHTML);
T.setWorkerEnv({ status: "idle", cwd: "/home/dev/agent-workspace/open-release/calico-cli" });
T.drawThread(waitingMsgs, wd);
assert.ok(wd.innerHTML.includes('class="tl-capsule is-done"') && wd.innerHTML.includes(">edited 2 files<") && !wd.innerHTML.includes("Done ·"), "EN collapsed summary says what it did: " + wd.innerHTML);

console.log("ALL_WORKER_DRAWER_PAPER_POLISH_TESTS_OK");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("worker drawer paper polish contract test failed: %v\n%s", err, out)
	}
}
