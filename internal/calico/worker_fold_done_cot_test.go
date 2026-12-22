package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerFoldDoneCoTContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS & i18n Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".tl-note-text pre") && src.includes("overflow-x: auto"), name + " must contain wide pre/table overflow inside .tl-note-text");
  assert.ok(/@media \(pointer: coarse\)[\s\S]*?\.tl-cap-head,/.test(src), name + " must include .tl-cap-head touch target sizing under pointer: coarse");
  assert.ok(!/\.tl-[^{]*\{[^}]*transition:[^;]*(?:max-height|height|block-size)/i.test(src), name + " must never animate height/max-height/block-size on .tl-*");
  assert.ok(!/\.tl-[^{]*:has\(/.test(src) && !/\.turn[^{]*:has\(/.test(src), name + " must not use :has() on timeline selectors");
}
{
  const name = "web/i18n.js", src = i18nSrc;
  const sbox = { window: {}, globalThis: {}, localStorage: { getItem: () => null, setItem() {} } };
  vm.runInNewContext(src, sbox, { filename: name });
  const D = sbox.globalThis.CalicoI18n.D;
  for (const key of [
    "tl.donePriorSteps", "tl.doneChangedFiles", "tl.doneChangedOneFile",
    "tl.doneStepOne", "tl.countSubagentOne", "tl.countToolOne", "tl.countTool",
    "tl.countNoteOne", "tl.countNote", "tl.countFiles", "tl.countSearch",
  ]) {
    assert.ok(D.zh[key], name + " missing zh key " + key);
    assert.ok(D.en[key], name + " missing en key " + key);
  }
}
assert.ok(!appSrc.includes("hasExplicitFinal") && !appSrc.includes("isInterimAssistant"), "web/app.js folds no done-turn CoT itself: the hub's block says which run each step and note is in");

// ─── 2. Runtime VM Harness ───
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    [Symbol.iterator]: () => set.values(),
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
    scrollTop: 0, scrollLeft: 0, clientWidth: 480, clientHeight: 720, scrollWidth: 480, scrollHeight: 720,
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
    querySelector: (sel) => {
      if (sel === ".in-active-thread" || sel === ".thread-skel") return null;
      return getEl(id + ":" + sel);
    },
    querySelectorAll: () => [],
    closest: () => null,
    contains: (n) => n === el,
    focus: () => {},
    blur: () => {},
    append: (...ns) => { for (const n of ns) if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } },
    appendChild: (n) => { if (n && typeof n === "object") { n.parentElement = el; el.children.push(n); } return n; },
    removeChild: (n) => { el.children = el.children.filter((x) => x !== n); return n; },
    getBoundingClientRect: () => ({ top: 0, left: 0, right: 480, bottom: 720, width: 480, height: 720 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const byId = new Map();
const getEl = (sel) => {
  const key = String(sel || "");
  const id = key.startsWith("#") ? key.slice(1) : key;
  if (!byId.has(key)) byId.set(key, makeEl(id));
  return byId.get(key);
};
for (const id of [
  "app", "v-calico", "super-thread", "super-composer", "super-input", "super-send",
  "worker-drawer", "worker-scrim", "wd-thread", "wd-live", "thread",
]) {
  getEl("#" + id);
}

const noop = () => {};
const storeMap = new Map();
const microtasks = [];
const ctx = {
  console,
  queueMicrotask: (fn) => microtasks.push(fn),
  setTimeout: () => 1, clearTimeout: noop,
  setInterval: () => 1, clearInterval: noop,
  requestAnimationFrame: () => 1, cancelAnimationFrame: noop,
  performance: { now: () => 1000 },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
  location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: {
    getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
    setItem: (k, v) => storeMap.set(k, String(v)),
    removeItem: (k) => storeMap.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: { onbeforematch: null } },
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
    activeElement: null,
    hidden: false,
    visibilityState: "visible",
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
  "  globalThis.__foldTest = {",
  "    drawThread, groupThreadMsgs, ensureTlState, syncWorkerDrawerMeta, refreshAllForLang,",
  "    setWorkerLive: (working, tail) => {",
  "      activeWorkerKey = 'wk-fold'; wdWorkerName = 'wk-fold'; wdPaneId = 'w9:p1';",
  "      wdWasLive = true; wdStream = { close() {} };",
  "      state = { ok: true, agents: [{ pane_id: 'w9:p1', name: 'wk-fold', kind: 'claude', status: working ? 'working' : 'idle', is_agent: true }], shells: [], machines: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-fold', pane_id: 'w9:p1', status: working ? 'working' : 'done' }] };",
  "      wdLastLive = working ? { status: 'working', tail: tail || '' } : null;",
  "    },",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__foldTest;
const wd = getEl("#wd-thread");

function resetThread() {
  wd._tlState = null;
  wd._sig = "";
  wd._dataSigAll = "";
  wd._blocks = null;
  wd._turnIds = null;
  wd._turnDataSigs = null;
  wd._turnContentKeys = null;
  wd._openCompactKeys = null;
  wd._lastLiveWorking = undefined;
  wd.innerHTML = "";
}
function clickCapsule(segKey, { isLive = false, isExpanded = false, turnId = "" } = {}) {
  const lazyInner = makeEl("lazy-" + segKey);
  if (!isExpanded && !isLive) lazyInner.dataset.lazyTurn = segKey;
  const headBtn = makeEl("head-" + segKey, "BUTTON");
  headBtn.dataset.toggleCapsule = segKey;
  const railShell = makeEl("shell-" + segKey, "DIV");
  railShell.inert = !isExpanded;
  const capEl = makeEl("cap-" + segKey, "DIV");
  capEl.classList.add("tl-capsule", isLive ? "is-live" : "is-done");
  if (isExpanded) capEl.classList.add("is-expanded");
  capEl.dataset.capsule = segKey;
  const turnEl = turnId ? makeEl("turn-" + turnId, "DIV") : null;
  if (turnEl) { turnEl.classList.add("turn"); turnEl.dataset.turnId = turnId; }
  capEl.querySelector = (sel) => (
    sel.includes("data-lazy-turn") ? lazyInner
      : sel.includes("tl-cap-head") ? headBtn
      : sel.includes("tl-rail-shell") ? railShell
      : null
  );
  capEl.closest = (sel) => (sel.includes(".turn") ? turnEl : null);
  headBtn.closest = (sel) => (sel.includes("data-toggle-capsule") ? headBtn : sel.includes("tl-capsule") ? capEl : null);
  wd.dispatch("click", { target: headBtn });
  return { capEl, headBtn, railShell, lazyInner };
}

// ─── 3. Active Turn Keeps Live Stream; Completed Turn Unifies Into 1 Row ───
// As the hub sends them (chat_turns.go): a turn still going as it goes, each run of steps its own block and the
// notes between them on the paper; a finished one with its steps and notes up to the final reply one run.
const inRun = (block, msgs) => msgs.map((m) => (m.kind === "user" || (m.kind === "assistant" && m.phase !== "interim") ? m : { ...m, block }));
resetThread();
T.setWorkerLive(true, "checking tests");
const activeInterleaved = [
  { kind: "user", turn_id: "t-run", text: "优化 worker 折叠", first: true },
  { kind: "thought", turn_id: "t-run", block: "s1", step_id: "s1", summary: "检查渲染逻辑", duration_ms: 1200, text: "先检查 \x60groupThreadMsgs\x60。" },
  { kind: "tool", turn_id: "t-run", block: "s1", step_id: "s2", name: "read_file", category: "read", input: "web/app.js", output: "ok", duration_ms: 200 },
  { kind: "assistant", turn_id: "t-run", phase: "interim", text: "已定位到渲染入口，开始修改。" },
  { kind: "tool", turn_id: "t-run", block: "s3", step_id: "s3", name: "edit_file", category: "edit", input: "web/app.js", output: "ok", duration_ms: 400, diff_stat: { added: 5, removed: 1 } },
  { kind: "assistant", turn_id: "t-run", phase: "interim", text: "改完核心代码，准备跑单测。" },
  { kind: "tool", turn_id: "t-run", block: "s4", step_id: "s4", name: "Bash", category: "command", input: "go test ./...", status: "running", started_at: Date.now() - 1000 },
];
T.drawThread(activeInterleaved, wd);
const htmlLive = wd.innerHTML;
assert.equal((htmlLive.match(/class="msg assistant is-interim"/g) || []).length, 2, "active running turn keeps both interim narrations visible on paper stream");
assert.ok(htmlLive.includes('data-capsule="t-run"') && htmlLive.includes('data-capsule="t-run:seg2"'), "active running turn keeps split capsules around live narrations");
assert.ok(htmlLive.includes('class="tl-capsule is-live" data-capsule="t-run:seg2"'), "trailing step stays live while running");
assert.ok(htmlLive.includes('data-seg-key="int:0"') && htmlLive.includes('data-seg-key="int:1"'), "interim narrations use distinct int:* seg keys");

// Transient live-working state where assistant text arrived without phase="final" yet (before next tool): must NOT prematurely collapse!
const transientLive = activeInterleaved.slice(0, 5).concat([
  { kind: "assistant", turn_id: "t-run", text: "改完核心代码，准备跑单测。" },
]);
T.drawThread(transientLive, wd);
assert.ok(wd.innerHTML.includes('class="msg assistant is-interim"'), "live-working turn with non-final trailing assistant text must not prematurely collapse");

// Stopped / interrupted turn WITHOUT any final reply folds steps + interim narrations into 1 expandable done capsule (#t26887)
resetThread();
T.setWorkerLive(false, "");
const stoppedNoFinal = inRun("s1", activeInterleaved.slice(0, 6));
T.drawThread(stoppedNoFinal, wd);
assert.equal((wd.innerHTML.match(/class="tl-capsule is-done"/g) || []).length, 1, "done turn without final reply unifies steps + interim narrations into 1 collapsed capsule");
assert.equal((wd.innerHTML.match(/class="msg assistant is-interim"/g) || []).length, 0, "done turn without final reply folds interim narrations into capsule instead of leaving them exposed");
const clickNoFinal = clickCapsule("t-run", { turnId: "t-run" });
assert.ok(clickNoFinal.lazyInner.innerHTML.includes("已定位到渲染入口，开始修改。") && clickNoFinal.lazyInner.innerHTML.includes("改完核心代码，准备跑单测。"), "expanding replyless done capsule reveals preserved interim narrations");

// Now complete the turn with final reply -> ALL thoughts + tools + BOTH interims collapse into EXACTLY 1 row!
resetThread();
T.setWorkerLive(false, "");
const completedTurn = inRun("s1", activeInterleaved.map((m) =>
  m.step_id === "s4" ? { ...m, status: "done", output: "PASS", duration_ms: 1500 } : m
)).concat([
  { kind: "assistant", turn_id: "t-run", phase: "final", text: "全部优化已完成，测试全绿。" },
]);
T.drawThread(completedTurn, wd);
const htmlDone = wd.innerHTML;
assert.equal((htmlDone.match(/class="tl-capsule /g) || []).length, 1, "completed turn with final reply collapses ALL pre-reply process into EXACTLY 1 capsule");
assert.ok(htmlDone.includes('class="tl-capsule is-done" data-capsule="t-run"'), "single collapsed capsule uses turn id");
assert.ok(htmlDone.includes('<div class="tl-rail-shell" inert>'), "collapsed rail shell carries inert to prevent hidden tab focus");
assert.ok(!htmlDone.includes('class="msg assistant is-interim"'), "no interim narration left exposed outside capsule after completion");
assert.ok(htmlDone.includes("全部优化已完成，测试全绿。"), "clean final reply stays visible directly below");
assert.ok(htmlDone.includes("读 1 个文件") && htmlDone.includes("改 1 个文件") && htmlDone.includes("运行 1 条命令") && !htmlDone.includes("已完成 ·"), "unified concise summary aggregates counts across all pre-reply steps without redundant prefix: " + htmlDone);

// ─── 4. Click Expand / Collapse & Chronological Order + SSE Anti-Bounce ───
const click1 = clickCapsule("t-run", { turnId: "t-run" });
assert.equal(click1.capEl.classList.contains("is-expanded"), true, "first click expands capsule");
assert.equal(click1.headBtn.getAttribute("aria-expanded"), "true", "aria-expanded becomes true");
assert.equal(click1.railShell.inert, false, "inert removed when expanded");
const hydrated = click1.lazyInner.innerHTML;
const idxTh = hydrated.indexOf("检查渲染逻辑");
const idxRead = hydrated.indexOf("web/app.js");
const idxInt1 = hydrated.indexOf("已定位到渲染入口，开始修改。");
const idxInt2 = hydrated.indexOf("改完核心代码，准备跑单测。");
const idxCmd = hydrated.indexOf("go test ./...");
assert.ok(idxTh >= 0 && idxRead > idxTh && idxInt1 > idxRead && idxInt2 > idxInt1 && idxCmd > idxInt2, "expanded rail preserves exact chronological order: thought -> read -> interim1 -> edit -> interim2 -> bash");

// Open inner thought details too
const innerDet = makeEl("inner-det", "DETAILS");
innerDet.open = true;
innerDet.classList.add("tl-step-det");
innerDet.dataset.detStep = "s1";
innerDet.dataset.stepTurn = "t-run";
wd.dispatch("toggle", { target: innerDet });

// Subsequent SSE/poll refresh (same data + new Turn 2 arriving + metadata update) MUST NOT re-collapse t-run!
const withTurn2 = completedTurn.concat([
  { kind: "user", turn_id: "t-2", text: "再补个边界单测" },
  { kind: "thought", turn_id: "t-2", block: "t2-s1", step_id: "t2-s1", summary: "检查边界", duration_ms: 800, text: "覆盖空过程和 ask 节点。" },
  { kind: "tool", turn_id: "t-2", block: "t2-s1", step_id: "t2-s2", name: "Bash", category: "command", input: "go test ./internal/calico", output: "ok", duration_ms: 900 },
  { kind: "assistant", turn_id: "t-2", phase: "final", text: "边界单测已补齐。" },
]);
T.drawThread(withTurn2, wd);
const htmlAfterSse = wd.innerHTML;
assert.ok(htmlAfterSse.includes('class="tl-capsule is-done is-expanded" data-capsule="t-run"'), "SSE refresh must NOT bounce manually expanded t-run back to collapsed");
assert.ok(htmlAfterSse.includes('data-det-step="s1" data-step-turn="t-run" open>'), "manually opened inner step stays open across SSE refresh");
assert.ok(htmlAfterSse.includes('class="tl-capsule is-done" data-capsule="t-2"'), "multi-turn independence: t-2 remains collapsed while t-run is expanded");
assert.ok(!htmlAfterSse.includes('class="tl-capsule is-done is-expanded" data-capsule="t-2"'), "expanding t-run never leaks expanded state to t-2");

// Language switch ZH -> EN refreshes summary text AND preserves manually expanded state!
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
wd._msgs = withTurn2;
wd._redraw = () => T.drawThread(wd._msgs, wd);
T.refreshAllForLang();
const htmlEnAfterSwitch = wd.innerHTML;
assert.ok(htmlEnAfterSwitch.includes("read 1 file") && htmlEnAfterSwitch.includes("edited 1 file") && htmlEnAfterSwitch.includes("ran 1 command") && !htmlEnAfterSwitch.includes("Done ·"), "language switch updates collapsed/expanded capsule summaries to concise English: " + htmlEnAfterSwitch);
assert.ok(htmlEnAfterSwitch.includes('class="tl-capsule is-done is-expanded" data-capsule="t-run"'), "language switch preserves manually expanded state of t-run");
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });

// Click again to collapse -> subsequent SSE stays collapsed
const click2 = clickCapsule("t-run", { isExpanded: true, turnId: "t-run" });
assert.equal(click2.capEl.classList.contains("is-expanded"), false, "second click collapses capsule");
assert.equal(click2.headBtn.getAttribute("aria-expanded"), "false", "aria-expanded returns to false");
assert.equal(click2.railShell.inert, true, "inert restored when collapsed");
T.drawThread(withTurn2.concat([{ kind: "user", turn_id: "t-3", text: "好的收到" }, { kind: "assistant", turn_id: "t-3", text: "随时叫我。" }]), wd);
assert.ok(wd.innerHTML.includes('class="tl-capsule is-done" data-capsule="t-run"') && !wd.innerHTML.includes('class="tl-capsule is-done is-expanded" data-capsule="t-run"'), "manually collapsed turn stays collapsed across subsequent SSE updates");

// ─── 5. Active -> Done Transition With Pinned Sub-Capsule & syncWorkerDrawerMeta ───
resetThread();
T.setWorkerLive(true, "running tests");
T.drawThread(activeInterleaved, wd);
// User expands trailing live sub-capsule t-run:seg2 while active!
clickCapsule("t-run:seg2", { isLive: true, turnId: "t-run" });
assert.ok(wd._tlState.pinnedTurnIds.has("t-run"), "expanding live sub-capsule pins parent turnId");
// Worker completes -> unifies into t-run AND stays silently expanded because user was inspecting it!
T.setWorkerLive(false, "");
T.drawThread(completedTurn, wd);
assert.ok(wd.innerHTML.includes('class="tl-capsule is-done is-expanded" data-capsule="t-run"'), "pinned sub-capsule carries expanded state across unification on completion");
assert.ok(!wd.innerHTML.includes("已固定"), "never renders redundant pin badge");

// syncWorkerDrawerMeta queues redraw when worker flips working -> idle without new messages
resetThread();
T.setWorkerLive(true, "");
wd._msgs = completedTurn;
let redrawCount = 0;
wd._redraw = () => { redrawCount++; T.drawThread(wd._msgs, wd); };
T.drawThread(completedTurn, wd);
assert.equal(wd._lastLiveWorking, true);
T.setWorkerLive(false, "");
microtasks.length = 0;
T.syncWorkerDrawerMeta();
while (microtasks.length) microtasks.shift()();
assert.equal(redrawCount, 1, "syncWorkerDrawerMeta queues _redraw when liveWorking flips true -> false");
assert.equal((wd.innerHTML.match(/class="tl-capsule /g) || []).length, 1, "status-flip redraw unifies completed turn into 1 capsule");

// ─── 6. Edge Cases: Empty Process, Interim-Only, Other-Tool, Ask, Compaction ───
resetThread();
T.setWorkerLive(false, "");
// Finished turns as the hub sends them: each run cut by an ask or a compaction its own block.
const edgeMsgs = [
  // Turn A: pure reply (no thought/tool/interim) -> ZERO capsule
  { kind: "user", turn_id: "t-pure", text: "你好", first: true },
  { kind: "assistant", turn_id: "t-pure", phase: "final", text: "你好，有什么可以帮你？" },

  // Turn B: interim-only before final reply -> 1 capsule with note count
  { kind: "user", turn_id: "t-note-only", text: "确认一下结论" },
  { kind: "assistant", turn_id: "t-note-only", block: "work:b", phase: "interim", text: "先核对一遍上下文。" },
  { kind: "assistant", turn_id: "t-note-only", phase: "final", text: "核对完毕，结论无误。" },

  // Turn C: custom/other tool only -> 1 capsule with tool count
  { kind: "user", turn_id: "t-other-tool", text: "查下外部接口" },
  { kind: "tool", turn_id: "t-other-tool", block: "ot-1", step_id: "ot-1", name: "mcp_lookup", category: "other", input: "id=42", output: "ok" },
  { kind: "assistant", turn_id: "t-other-tool", phase: "final", text: "查到了结果。" },

  // Turn D: ask in the middle -> ask NOT swallowed, pre-ask & post-ask folded chronologically
  { kind: "user", turn_id: "t-ask", text: "部署到测试环境" },
  { kind: "thought", turn_id: "t-ask", block: "a-th1", step_id: "a-th1", summary: "检查分支", text: "确认当前分支。" },
  { kind: "assistant", turn_id: "t-ask", block: "a-th1", phase: "interim", text: "准备好了，需要你确认目标集群。" },
  { kind: "ask", turn_id: "t-ask", name: "confirm", text: "要发布到 staging-a 吗？", options: ["确认", "取消"], output: "确认" },
  { kind: "tool", turn_id: "t-ask", block: "a-t2", step_id: "a-t2", name: "Bash", category: "command", input: "deploy staging-a", output: "ok", duration_ms: 1200 },
  { kind: "assistant", turn_id: "t-ask", block: "a-t2", phase: "interim", text: "已触发发布，等待健康检查。" },
  { kind: "assistant", turn_id: "t-ask", phase: "final", text: "已成功发布到 staging-a。" },

  // Turn E: compaction in the middle -> compaction NOT swallowed
  { kind: "user", turn_id: "t-cmp", text: "长任务续跑" },
  { kind: "thought", turn_id: "t-cmp", block: "c-th1", step_id: "c-th1", summary: "阶段一分析", text: "第一段推理。" },
  { kind: "assistant", turn_id: "t-cmp", block: "c-th1", phase: "interim", text: "阶段一进度播报。" },
  { kind: "compaction", turn_id: "t-cmp", text: "This session is being continued from a previous conversation. Summary." },
  { kind: "tool", turn_id: "t-cmp", block: "c-t2", step_id: "c-t2", name: "read_file", category: "read", input: "README.md", output: "ok" },
  { kind: "assistant", turn_id: "t-cmp", block: "c-t2", phase: "interim", text: "续接后继续推进。" },
  { kind: "assistant", turn_id: "t-cmp", phase: "final", text: "长任务全部完成。" },
];
T.drawThread(edgeMsgs, wd);
const htmlEdge = wd.innerHTML;

// Turn A: pure reply -> zero capsule inside t-pure
const pureChunk = htmlEdge.slice(htmlEdge.indexOf('data-turn-id="t-pure"'), htmlEdge.indexOf('data-turn-id="t-note-only"'));
assert.ok(!pureChunk.includes("tl-capsule"), "pure reply turn with no thought/tool/interim must not render empty fold row");
assert.ok(pureChunk.includes("你好，有什么可以帮你？"), "pure reply renders cleanly");

// Turn B: interim-only -> 1 capsule with "1 条过程说明"
const noteChunk = htmlEdge.slice(htmlEdge.indexOf('data-turn-id="t-note-only"'), htmlEdge.indexOf('data-turn-id="t-other-tool"'));
assert.equal((noteChunk.match(/class="tl-capsule /g) || []).length, 1, "interim-only turn folds into 1 capsule");
assert.ok(noteChunk.includes(">1 条过程说明<") && !noteChunk.includes("已完成 ·"), "interim-only turn shows concise natural Chinese progress note summary: " + noteChunk);
assert.ok(!noteChunk.includes('class="msg assistant is-interim"'), "interim-only note is folded inside capsule");

// Turn C: other tool -> "调用 1 次工具"
const otherChunk = htmlEdge.slice(htmlEdge.indexOf('data-turn-id="t-other-tool"'), htmlEdge.indexOf('data-turn-id="t-ask"'));
assert.ok(otherChunk.includes(">调用 1 次工具<") && !otherChunk.includes("已完成 ·"), "other-category tool shows concise natural Chinese tool count: " + otherChunk);

// Turn D: ask preserved in exact chronological position between pre-ask and post-ask capsules
const askChunk = htmlEdge.slice(htmlEdge.indexOf('data-turn-id="t-ask"'), htmlEdge.indexOf('data-turn-id="t-cmp"'));
assert.ok(askChunk.includes('class="ask-card ') && askChunk.includes("要发布到 staging-a 吗？"), "ask card is never swallowed");
assert.ok(!askChunk.includes('class="msg assistant is-interim"'), "pre-ask and post-ask interims fold into their respective capsules");
assert.ok(
  askChunk.indexOf('data-capsule="t-ask"') < askChunk.indexOf('class="ask-card ')
    && askChunk.indexOf('class="ask-card ') < askChunk.indexOf('data-capsule="t-ask:seg1"')
    && askChunk.indexOf('data-capsule="t-ask:seg1"') < askChunk.indexOf("已成功发布到 staging-a。"),
  "ask turn keeps chronological order: pre-ask capsule -> ask card -> post-ask capsule -> final reply"
);

// Turn E: compaction preserved in exact chronological position
const cmpChunk = htmlEdge.slice(htmlEdge.indexOf('data-turn-id="t-cmp"'));
assert.ok(cmpChunk.includes('<details class="compact-sep"'), "compaction divider is never swallowed");
assert.ok(!cmpChunk.includes('class="msg assistant is-interim"'), "interims before final reply around compaction fold into capsules");
assert.ok(
  cmpChunk.indexOf('data-capsule="t-cmp"') < cmpChunk.indexOf('<details class="compact-sep"')
    && cmpChunk.indexOf('<details class="compact-sep"') < cmpChunk.indexOf('data-capsule="t-cmp:seg1"')
    && cmpChunk.indexOf('data-capsule="t-cmp:seg1"') < cmpChunk.indexOf("长任务全部完成。"),
  "compaction turn keeps chronological order: pre-compact capsule -> compact-sep -> post-compact capsule -> final reply"
);

// Post-compaction activity without a post-compaction reply must NOT swallow trailing interim (the hub keeps the
// run after the turn's reply as it is, the note after it on the paper)
const postCompactNoReply = [
  { kind: "user", turn_id: "t-pc", text: "分段任务", first: true },
  { kind: "assistant", turn_id: "t-pc", phase: "final", text: "第一段完成。" },
  { kind: "compaction", turn_id: "t-pc", text: "Summary" },
  { kind: "tool", turn_id: "t-pc", block: "pc-t", step_id: "pc-t", name: "Bash", category: "command", input: "ls", output: "ok" },
  { kind: "assistant", turn_id: "t-pc", phase: "interim", text: "压缩后仍在推进中。" },
];
const pcGroups = T.groupThreadMsgs(postCompactNoReply, { isLiveWorking: false });
assert.equal(pcGroups[0].segments.map((s) => s.kind).join(","), "reply,compaction,steps,interim", "post-compaction interim without subsequent reply must remain visible");

// English locale check for note-only and other-tool summaries
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
resetThread();
T.drawThread(edgeMsgs, wd);
assert.ok(wd.innerHTML.includes(">1 progress note<") && !wd.innerHTML.includes("Done ·"), "EN locale renders concise singular progress note summary");
assert.ok(wd.innerHTML.includes(">1 tool call<") && !wd.innerHTML.includes("Done ·"), "EN locale renders concise singular tool call summary");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("worker done-turn CoT folding contract test failed: %v\n%s", err, out)
	}
}
