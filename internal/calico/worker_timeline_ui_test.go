package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWorkerTimelineAndCoTContracts(t *testing.T) {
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
  assert.ok(src.includes("@keyframes tl-breathe") && src.includes("@keyframes tl-reveal"), name + " must declare GPU timeline keyframes");
  assert.ok(src.includes("html.is-bg .tl-node-live::after") && src.includes(".side-drawer.is-sheet-opening .tl-node-live::after"), name + " must pause breathing ring when hidden or sheet sliding");
  assert.ok(src.includes("#wd-thread > .turn,") && src.includes("contain: layout style;"), name + " must isolate .turn blocks with contain: layout style");
  assert.ok(!/\.tl-[^{]*:has\(/.test(src) && !/\.turn[^{]*:has\(/.test(src), name + " must not use :has() on timeline selectors");
  assert.ok(!/\.tl-[^{]*\{[^}]*transition:[^;]*(?:max-height|height|block-size)/i.test(src), name + " must never animate height/max-height/block-size on .tl-* disclosures");
  assert.ok(!/#wd-thread[^{]*\{[^}]*content-visibility:\s*auto/.test(src), name + " must never apply content-visibility: auto to #wd-thread");
  assert.ok(/\.cot-box\s*\{[^}]*max-height:\s*360px;[^}]*overflow-y:\s*auto;/s.test(src), name + " .cot-box must cap height at 360px with internal scroll");
  assert.ok(src.includes(".cot-prose strong"), name + " .cot-prose strong must style inline bold CoT headings");
}

// Verify full bilingual tl.* keys in web/i18n.js
{
  const name = "web/i18n.js", src = i18nSrc;
  const sbox = { window: {}, globalThis: {}, localStorage: { getItem: () => null, setItem() {} } };
  vm.runInNewContext(src, sbox, { filename: name });
  const D = sbox.globalThis.CalicoI18n.D;
  for (const key of [
    "tl.verbThought", "tl.verbRead", "tl.verbSearch", "tl.verbEdit", "tl.verbExec",
    "tl.verbSubagent", "tl.verbWeb", "tl.thinking", "tl.donePriorSteps",
    "tl.doneChangedFiles", "tl.doneChangedOneFile", "tl.doneThoughtAndSteps",
    "tl.doneStepsOnly", "tl.doneThoughtOnly", "tl.earlierSteps", "tl.errCount",
    "tl.badgePass", "tl.badgeErr", "tl.changedFiles", "tl.changedOneFile", "tl.cotTruncated",
  ]) {
    assert.ok(D.zh[key], name + " missing zh key " + key);
    assert.ok(D.en[key], name + " missing en key " + key);
  }
}
assert.ok(appSrc.includes("function renderTurnTimelineSegment(") && appSrc.includes("function tlRowPick("), "web/app.js must define the worker timeline renderer");

// ─── 2. Runtime VM Verification: Grouping, CoT, Diff, Lazy Hydrate, userPinned ───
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
  let _html = "", _text = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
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
    setAttribute: (k, v) => attrs.set(k, String(v)),
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    removeAttribute: (k) => attrs.delete(k),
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

let copiedTexts = [];
const noop = () => {};
const storeMap = new Map();
const ctx = {
  console,
  setTimeout: () => 1, clearTimeout: noop,
  setInterval: () => 1, clearInterval: noop,
  requestAnimationFrame: () => 1, cancelAnimationFrame: noop,
  performance: { now: () => 1000 },
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: {
    userAgent: "Mozilla/5.0",
    language: "zh-CN",
    languages: ["zh-CN"],
    clipboard: { writeText: async (s) => { copiedTexts.push(s); } },
  },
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

// Load i18n first, then app.js exposing timeline helpers
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const expose = [
  "  globalThis.__tlTest = {",
  "    drawThread, groupThreadMsgs, ensureTlState, prefs, tlRenderCotProse, pluginCleanSummary, splitLiveTailMeta,",
  "    setWorkerLive: (working, tail) => {",
  "      activeWorkerKey = 'wk-1'; wdWorkerName = 'wk-1'; wdPaneId = 'w5:p1';",
  "      state = { ok: true, agents: [{ pane_id: 'w5:p1', name: 'wk-1', kind: 'agy', status: working ? 'working' : 'idle', is_agent: true }], shells: [], machines: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-1', pane_id: 'w5:p1', status: working ? 'working' : 'done' }] };",
  "      wdLastLive = working ? { status: 'working', tail: tail || '' } : null;",
  "    },",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__tlTest;

const wdThread = getEl("#wd-thread");
T.setWorkerLive(true, "running 142/200 iterations");

// As the hub sends them (chat_turns.go): a finished turn's steps and notes up to its final reply one run (block),
// an open turn's run of steps its own block.
const msgsTurn1And2Active = [
  // Turn 1 (done): 5 steps (thought, error bash, interim note, edit with diff, pass bash) in one run + final reply
  { kind: "user", turn_id: "turn-1", text: "修复分页缓存键冲突并补单测", first: true },
  { kind: "thought", turn_id: "turn-1", block: "t1-th1", step_id: "t1-th1", summary: "检查 buildPageKey 键拼接逻辑", duration_ms: 2400, text: "先看 \x60buildPageKey\x60 是否遗漏了 \x60cursor\x60 参数。" },
  { kind: "tool", turn_id: "turn-1", block: "t1-th1", step_id: "t1-err", name: "Bash", category: "command", input: "go test ./internal/cache", output: "FAIL: duplicate key", error: true, status: "error", duration_ms: 1900 },
  { kind: "assistant", turn_id: "turn-1", block: "t1-th1", phase: "interim", text: "定位到 \x60buildPageKey\x60 缺少游标指纹，开始修改。" },
  { kind: "tool", turn_id: "turn-1", block: "t1-th1", step_id: "t1-edit", name: "edit_file", category: "edit", input: "internal/cache/pager.go", output: "ok", duration_ms: 600, diff_stat: { added: 2, removed: 1 }, diff: "@@ -64,2 +64,3 @@\n-oldKey()\n+newKey()\n+cloneResp()" },
  { kind: "tool", turn_id: "turn-1", block: "t1-th1", step_id: "t1-pass", name: "Bash", category: "command", input: "go test ./internal/cache", output: "PASS\nok kv-store/internal/cache 0.41s", duration_ms: 3100 },
  { kind: "assistant", turn_id: "turn-1", phase: "final", text: "已修复分页游标缓存键冲突，单测全部通过。" },

  // Turn 2 (active): 5 steps -> first 2 fold into .tl-earlier, tail 3 visible, last running
  { kind: "user", turn_id: "turn-2", text: "顺便跑一下 -race 压测" },
  { kind: "thought", turn_id: "turn-2", block: "t2-th1", step_id: "t2-th1", summary: "梳理并发读锁边界", duration_ms: 1800, text: "检查 \x60PurgeExpired\x60 解锁后是否仍访问可变节点。" },
  { kind: "tool", turn_id: "turn-2", block: "t2-th1", step_id: "t2-r1", name: "read_file", category: "read", input: "internal/cache/lru.go", output: "func PurgeExpired() {}", duration_ms: 200 },
  { kind: "thought", turn_id: "turn-2", block: "t2-th1", step_id: "t2-th2", summary: "确认需要快照不可变条目后再派发回调", duration_ms: 2100, text: "在持锁区拷贝 \x60evictItem\x60，解锁后派发 \x60onEvict\x60。" },
  { kind: "tool", turn_id: "turn-2", block: "t2-th1", step_id: "t2-edit", name: "edit_file", category: "edit", input: "internal/cache/lru.go", output: "ok", duration_ms: 500, diff_stat: { added: 4, removed: 2 }, diff: "@@ -108,2 +108,4 @@\n-stale := collect()\n-emit(stale)\n+evicted := detach()\n+for _, it := range evicted {\n+  cb(it.key, it.val)\n+}" },
  { kind: "tool", turn_id: "turn-2", block: "t2-th1", step_id: "t2-run", name: "run_command", category: "command", input: "go test -race -count=200 ./internal/cache", status: "running", started_at: Date.now() - 3200 },
];

T.drawThread(msgsTurn1And2Active, wdThread);
const html1 = wdThread.innerHTML;

// Turn 1 assertions: cardless collapsed single-line summary, amber error count, lazy body, L1 conclusion & file diff footer, folded first task brief
assert.ok(html1.includes('data-turn-id="turn-1" data-turn-status="done"'), "turn-1 rendered as done");
assert.ok(html1.includes('class="msg user is-md is-task-fold"'), "first task brief defaults collapsed (.is-task-fold)");
assert.ok(html1.includes('class="tl-capsule is-done" data-capsule="turn-1"'), "historical turn-1 defaults collapsed as cardless .tl-capsule.is-done");
assert.ok(html1.includes('aria-expanded="false"'), "collapsed turn-1 button declares aria-expanded=false");
assert.ok(html1.includes("思考") && html1.includes("读") && html1.includes("改"), "historical turn-1 shows semantic counts summary");
assert.ok(html1.includes("1 处异常"), "historical turn-1 surfaces amber error count");
assert.ok(html1.includes('data-lazy-turn="turn-1"'), "collapsed historical turn-1 uses lazy hydration");
assert.ok(html1.includes("已修复分页游标缓存键冲突，单测全部通过。"), "L1 conclusion prose visible");
assert.ok(html1.includes("改 1 个文件") && html1.includes('<span class="diff-add">+2</span><span class="diff-del">−1</span>') && !html1.includes("turn-foot-meta"), "the folded line says the files changed and their lines, no footer repeating it");
assert.ok(!/<summary[\s\S]*?<h[1-6]\b/i.test(html1), "no headings inside <summary>");
assert.ok(!/<details[^>]*\sname=/.test(html1), "no exclusive accordion name= attribute");

// Turn 2 assertions: cardless live capsule (collapsed by default to single row), GPU shimmer phrase, no "已固定" badge, CoT hairline, Unified Diff table
assert.ok(html1.includes('data-turn-id="turn-2" data-turn-status="active"'), "turn-2 rendered as active");
assert.ok(html1.includes('class="tl-capsule is-live" data-capsule="turn-2"'), "active turn-2 uses cardless .tl-capsule.is-live");
assert.ok(html1.includes('class="shimmer-phrase"'), "active turn renders GPU text shimmer phrase");
assert.ok(html1.includes('class="tl-ticker-viewport"') && (html1.match(/class="tl-ticker-row /g) || []).length === 3, "active turn keeps micro-viewport markup (visually collapsed to single row via CSS)");
assert.ok(!html1.includes("已固定"), "must never render redundant 已固定 badge");
assert.ok(html1.includes('data-det-step="t2-th2"') && html1.includes('class="cot-box"') && html1.includes("<code>evictItem</code>"), "CoT step renders hairline box with inline code");
assert.ok(html1.includes('class="diff-lines"') && html1.includes('class="diff-row is-hunk"') && html1.includes('class="diff-row is-add"') && html1.includes('class="diff-row is-del"'), "Edit tool renders Unified Diff with line numbers");
assert.ok(html1.includes('data-copy-step="t2-edit"'), "Tool panel includes copy button");
assert.ok(html1.includes('class="tl-node-live"') && html1.includes("running 142/200 iterations"), "Running step shows concentric breathing node & live whisper");

// Verify completed Turn 1 unifies pre-reply thoughts, tools, AND interim narration into ONE
// collapsed capsule (turn-1) with zero exposed .is-interim on the paper stream, while clicking
// once lazy-hydrates all steps + interim note in chronological order!
assert.ok(!html1.includes('data-capsule="turn-1:seg1"'), "completed turn-1 must unify all pre-reply steps + interim into a single capsule (no turn-1:seg1)");
assert.ok(!html1.includes('class="msg assistant is-interim"'), "completed turn-1 must fold interim narration into the unified capsule instead of leaving it on paper stream");
assert.ok(html1.includes('class="shimmer-phrase">运行</span>') && html1.includes("go test -race -count=200 ./internal/cache"), "active turn collapsed row surfaces concrete running command instead of generic phrase");

// Verify lazy hydration of collapsed Turn 1 unified capsule restores thoughts, interim note, and edit/test steps in order
const lazyBodyEl1 = makeEl("lazy-body-1");
lazyBodyEl1.dataset.lazyTurn = "turn-1";
const capHeadBtn1 = makeEl("cap-head-1", "BUTTON");
capHeadBtn1.dataset.toggleCapsule = "turn-1";
const railShellEl1 = makeEl("rail-shell-1", "DIV");
railShellEl1.inert = true;
const capEl1 = makeEl("cap-el-1", "DIV");
capEl1.classList.add("tl-capsule", "is-done");
capEl1.dataset.capsule = "turn-1";
capEl1.querySelector = (sel) => (sel.includes("data-lazy-turn") ? lazyBodyEl1 : sel.includes("tl-cap-head") ? capHeadBtn1 : sel.includes("tl-rail-shell") ? railShellEl1 : null);
capHeadBtn1.closest = (sel) => (sel.includes("data-toggle-capsule") ? capHeadBtn1 : sel.includes("tl-capsule") ? capEl1 : null);
wdThread.dispatch("click", { target: capHeadBtn1 });
assert.ok(lazyBodyEl1.innerHTML.includes("检查 buildPageKey 键拼接逻辑"), "expanding Turn 1 capsule lazy-hydrates thought steps");
assert.ok(lazyBodyEl1.innerHTML.includes("tl-note-text") && lazyBodyEl1.innerHTML.includes("定位到 <code>buildPageKey</code> 缺少游标指纹，开始修改。"), "expanding Turn 1 capsule lazy-hydrates interim narration in chronological rail");
assert.ok(lazyBodyEl1.innerHTML.includes("internal/cache/pager.go"), "expanding Turn 1 capsule lazy-hydrates post-narration edit/test steps");
assert.ok(
  lazyBodyEl1.innerHTML.indexOf("检查 buildPageKey 键拼接逻辑") < lazyBodyEl1.innerHTML.indexOf("缺少游标指纹")
    && lazyBodyEl1.innerHTML.indexOf("缺少游标指纹") < lazyBodyEl1.innerHTML.indexOf("internal/cache/pager.go"),
  "hydrated steps preserve chronological order: thought -> interim note -> edit"
);
assert.equal(railShellEl1.inert, false, "expanding capsule clears inert on .tl-rail-shell");
assert.equal(lazyBodyEl1.dataset.lazyTurn, undefined, "data-lazy-turn cleared after capsule hydration");

// Verify copy button copies unified diff payload
const copyBtn = makeEl("copy-btn", "BUTTON");
copyBtn.dataset.copyStep = "t2-edit";
copyBtn.closest = (sel) => (sel === "[data-copy-step]" ? copyBtn : null);
wdThread.dispatch("click", { target: copyBtn });
assert.ok(copiedTexts.length === 1 && copiedTexts[0].includes("evicted := detach()"), "clicking copy button copies step diff payload");

// ─── 3. userPinned Lifecycle Tests (silent pin without badge) ───
// 3a) Unpinned active turn auto-collapses when completing (active -> done)
T.setWorkerLive(false, "");
const msgsTurn2Completed = msgsTurn1And2Active.map((m) =>
  m.step_id === "t2-run" ? { ...m, status: "done", output: "PASS\nok kv-store/internal/cache 4.2s", duration_ms: 4200 } : m
).concat([{ kind: "assistant", turn_id: "turn-2", phase: "final", text: "200 轮 -race 压测全部通过。" }]);

T.drawThread(msgsTurn2Completed, wdThread);
const htmlAutoCollapse = wdThread.innerHTML;
assert.ok(htmlAutoCollapse.includes('data-turn-id="turn-2" data-turn-status="done"'), "turn-2 transitioned to done");
assert.ok(htmlAutoCollapse.includes('class="tl-capsule is-done" data-capsule="turn-2"') && !htmlAutoCollapse.includes('class="tl-capsule is-done is-expanded" data-capsule="turn-2"'), "unpinned turn-2 auto-collapses on completion");
assert.ok(htmlAutoCollapse.includes("200 轮 -race 压测全部通过。"), "final conclusion remains visible in L1");

// 3b) Pinned active turn (user expanded a step while active) MUST stay open silently on completion!
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.setWorkerLive(true, "running");
T.drawThread(msgsTurn1And2Active, wdThread);
const stepDetEl = makeEl("step-det", "DETAILS");
stepDetEl.open = true;
stepDetEl.classList.add("tl-step-det");
stepDetEl.dataset.detStep = "t2-th2";
stepDetEl.dataset.stepTurn = "turn-2";
wdThread.dispatch("toggle", { target: stepDetEl });
assert.ok([...wdThread._tlState.picks.values()].every((p) => p.open) && wdThread._tlState.picks.size, "expanding a step in active turn holds its row open");

T.setWorkerLive(false, "");
T.drawThread(msgsTurn2Completed, wdThread);
const htmlPinned = wdThread.innerHTML;
assert.ok(htmlPinned.includes('class="tl-capsule is-done is-expanded" data-capsule="turn-2"'), "userPinned turn-2 MUST stay open after completing");
assert.ok(!htmlPinned.includes("已固定"), "silent userPinned must not render 已固定 badge");

// ─── 4. One projection: the hub's turns, and an older computer's plain messages by the same rules ───
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
const hubMsgs = [
  { kind: "user", turn_id: "turn-9", text: "check tests", first: true },
  { kind: "assistant", turn_id: "turn-9", block: "b-1", phase: "interim", text: "Checking now." },
  { kind: "tool", turn_id: "turn-9", block: "b-1", step_id: "b-1", name: "Bash", input: "go test ./...", output: "ok" },
  { kind: "assistant", turn_id: "turn-9", phase: "final", text: "All tests passed." },
];
const hubGroups = T.groupThreadMsgs(hubMsgs, { isLiveWorking: false });
assert.equal(hubGroups.length, 1, "messages group into 1 turn");
assert.equal(hubGroups[0].id, "turn-9", "the turn keeps the hub's turn id");
assert.equal(hubGroups[0].replies.length, 1, "only final deliverable stays in turn.replies");
assert.equal(hubGroups[0].segments.map((s) => s.kind).join(","), "steps,reply", "the hub's run holds its note and tool");
assert.equal(hubGroups[0].segments[0].steps.length, 2, "the run keeps its note + tool call in order");
assert.equal(hubGroups[0].segments[0].steps[0].asNote, true, "first item in the run is the interim note");
assert.equal(hubGroups[0].segments[0].steps[1].msg.kind, "tool", "second item in the run is the tool call");
// While it works, the run's note shows as interim prose before its step, the trailing run is live and the turn active.
const hubActiveGroups = T.groupThreadMsgs(hubMsgs.slice(0, 3), { isLiveWorking: true });
assert.equal(hubActiveGroups[0].status, "active");
assert.equal(hubActiveGroups[0].segments.map((s) => s.kind).join(","), "interim,steps", "the working run's note shows before its step");
assert.equal(hubActiveGroups[0].segments[0].item.msg.text, "Checking now.", "the interim prose is the run's note");
assert.equal(hubActiveGroups[0].segments[1].steps.map((s) => s.msg.kind).join(","), "tool", "the run after the note holds the tool call");
assert.equal(hubActiveGroups[0].segments[1].status, "active", "the run still going is live");
// An older computer's plain messages (no turn_id / phase / block): neighbouring steps one run, prose a reply, no guessing.
const legacyMsgs = [
  { kind: "user", text: "check tests" },
  { kind: "assistant", text: "Checking now." },
  { kind: "thought", text: "Run them." },
  { kind: "tool", name: "Bash", input: "go test ./...", output: "ok" },
  { kind: "assistant", text: "All tests passed." },
];
const legacyGroups = T.groupThreadMsgs(legacyMsgs, { isLiveWorking: false });
assert.equal(legacyGroups.length, 1, "legacy messages group into 1 turn");
assert.equal(legacyGroups[0].segments.map((s) => s.kind).join(","), "reply,steps,reply", "plain prose stays prose, plain steps one run");
assert.equal(legacyGroups[0].segments[1].steps.length, 2);
const legacyActiveGroups = T.groupThreadMsgs(legacyMsgs.slice(0, 4), { isLiveWorking: true });
assert.equal(legacyActiveGroups[0].segments[1].status, "active", "an older computer's run still going is live too");

// ─── 5. English Locale Rendering Verification ───
ctx.CalicoI18n.setLang("en", { persist: false, notify: false });
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.setWorkerLive(true, "running 142/200 iterations");
T.drawThread(msgsTurn1And2Active, wdThread);
const htmlEn = wdThread.innerHTML;
assert.ok(htmlEn.includes("Thought") && htmlEn.includes("read") && htmlEn.includes("edit"), "en locale renders semantic completed turn summary");
assert.ok(htmlEn.includes("1 error") && !htmlEn.includes("1 errors"), "en locale renders singular error count");
assert.ok(htmlEn.includes('class="shimmer-phrase">Running</span>') && htmlEn.includes("go test -race -count=200 ./internal/cache"), "en locale renders concrete active running command in live headline");
assert.ok(htmlEn.includes("edited 1 file"), "en locale says the files changed on the folded line");

// ─── 6. CoT Inline Bold Rendering & Local Plugin Status Prefix Dedup ───
const cotHtml = T.tlRenderCotProse("**Checking cache**: inspect \x60**literal**\x60 and **verify** <tag>.");
assert.ok(cotHtml.includes("<strong>Checking cache</strong>"), "CoT renders inline **bold** as <strong>");
assert.ok(cotHtml.includes("<code>**literal**</code>"), "CoT preserves ** inside inline code");
assert.ok(cotHtml.includes("<strong>verify</strong>") && cotHtml.includes("&lt;tag&gt;"), "CoT escapes HTML while rendering bold");

assert.equal(T.pluginCleanSummary("已连通", "已连通 · @alice"), "@alice", "strips duplicated ZH connected prefix");
assert.equal(T.pluginCleanSummary("运行中", "运行中 · polling"), "polling", "strips duplicated ZH running prefix");
assert.equal(T.pluginCleanSummary("已连通", "已连通"), "", "strips identical status-only summary");
assert.equal(T.pluginCleanSummary("Connected", "Connected · v1.2"), "v1.2", "strips duplicated EN prefix");
assert.equal(T.pluginCleanSummary("Connected", "ConnectedUser"), "ConnectedUser", "keeps non-delimited word starting with label");

// ─── 7. Claude CoT Truncated Notice & Honest Hidden Zero/Sub-50ms Duration ───
ctx.CalicoI18n.setLang("zh", { persist: false, notify: false });
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.setWorkerLive(true, "");
const claudeCotMsgs = [
  { kind: "user", turn_id: "turn-c1", text: "检查长思考块展示" },
  { kind: "thought", turn_id: "turn-c1", step_id: "c1-th-zero", summary: "单时间戳无耗时思考", duration_ms: 0, text: "完整思考内容", truncated: false },
  { kind: "thought", turn_id: "turn-c1", step_id: "c1-th-tiny", summary: "极短噪声耗时思考", duration_ms: 24, text: "很长的推理过程 …", truncated: true },
];
T.drawThread(claudeCotMsgs, wdThread);
const htmlCot = wdThread.innerHTML;
assert.ok(!htmlCot.includes('class="tl-dur"'), "0ms and <50ms thoughts must cleanly hide duration instead of rendering 0s or 0.0s");
assert.ok(htmlCot.includes('class="cot-trunc">思考过程较长，此处已截断展示</div>'), "truncated thought must display clear Chinese truncation notice inside .cot-box");
assert.equal((htmlCot.match(/class="cot-trunc"/g) || []).length, 1, "non-truncated thought must not display truncation notice");

// ─── 8. Mobile CoT v2 Stability & Plan A Interleaving (#t21125 / #t21133 / #t21199) ───
// 8a) Zero flip-flop & no premature checkmark: while worker is working between tool calls
// (all recorded steps finished, no final reply yet), trailing steps capsule MUST stay is-live!
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.setWorkerLive(true, "Osmosing... (1m 49s · ↓ 38.0k tokens · thinking)");
const msgsBetweenTools = [
  { kind: "user", turn_id: "turn-live", text: "检查全仓单测并汇报阶段进展" },
  { kind: "thought", turn_id: "turn-live", block: "l-th1", step_id: "l-th1", summary: "先跑一次核心单测", duration_ms: 1400, text: "先跑核心包看现状。" },
  { kind: "tool", turn_id: "turn-live", block: "l-th1", step_id: "l-cmd1", name: "Bash", category: "command", input: "go test ./internal/calico", output: "ok", status: "done", duration_ms: 1200 },
];
T.drawThread(msgsBetweenTools, wdThread);
const htmlBetween = wdThread.innerHTML;
assert.ok(htmlBetween.includes('data-turn-id="turn-live" data-turn-status="active"'), "worker live working must mark latest turn active even between tool calls");
assert.ok(htmlBetween.includes('class="tl-capsule is-live" data-capsule="turn-live"'), "trailing steps capsule must stay is-live (no premature checkmark or flat explosion)");
assert.ok(!htmlBetween.includes('class="tl-capsule is-done" data-capsule="turn-live"'), "must not flip to done while worker is still working");

// 8b) Interleaved progress narration: worker emits interim narration then continues with another tool.
// The hub keeps steps → interim note → steps as one block, and the working last block has no work summary:
// preceding tools collapse cleanly into turn-live, the narration stays visible directly on the paper stream,
// and the trailing running tool appears below as the active is-live capsule (turn-live:seg1).
const msgsInterleaved = [
  ...msgsBetweenTools,
  { kind: "assistant", turn_id: "turn-live", block: "l-th1", phase: "interim", text: "核心单测已通过，接下来检查边界用例。" },
  { kind: "tool", turn_id: "turn-live", block: "l-th1", step_id: "l-cmd2", name: "Bash", category: "command", input: "go test -race ./internal/calico", status: "running", started_at: Date.now() - 800 },
];
T.drawThread(msgsInterleaved, wdThread);
const htmlInter = wdThread.innerHTML;
assert.ok(htmlInter.includes('class="tl-capsule is-done" data-capsule="turn-live"'), "preceding completed steps fold cleanly before interim narration");
assert.ok(htmlInter.includes('class="msg assistant is-interim"') && htmlInter.includes("核心单测已通过，接下来检查边界用例。"), "interim narration renders directly on the paper stream");
assert.ok(htmlInter.includes('class="tl-capsule is-live" data-capsule="turn-live:seg1"'), "trailing running tool renders as active is-live capsule below narration");
assert.ok(htmlInter.includes("go test -race ./internal/calico"), "active capsule surfaces concrete running command");

// 8c) Expanded state survives streaming refreshes on the same active segment.
const liveCap2 = makeEl("live-cap-2", "DIV");
liveCap2.classList.add("tl-capsule", "is-live");
liveCap2.dataset.capsule = "turn-live:seg1";
const liveHead2 = makeEl("live-head-2", "BUTTON");
liveHead2.dataset.toggleCapsule = "turn-live:seg1";
liveCap2.querySelector = (sel) => (sel.includes("tl-cap-head") ? liveHead2 : null);
liveHead2.closest = (sel) => (sel.includes("data-toggle-capsule") ? liveHead2 : sel.includes("tl-capsule") ? liveCap2 : null);
wdThread.dispatch("click", { target: liveHead2 });
const msgsInterleavedMore = [
  ...msgsInterleaved,
  { kind: "tool", turn_id: "turn-live", block: "l-th1", step_id: "l-read3", name: "read_file", category: "read", input: "internal/calico/super.go", output: "ok", status: "done", duration_ms: 120 },
];
T.drawThread(msgsInterleavedMore, wdThread);
assert.ok(wdThread.innerHTML.includes('class="tl-capsule is-live is-expanded" data-capsule="turn-live:seg1"'), "user-expanded active capsule stays expanded across streaming refreshes");

// 8d) Zero bare empty >_ rows in 3-row rolling micro-viewport, even for sparse tool steps.
wdThread._tlState = null; wdThread._sig = ""; wdThread._dataSigAll = ""; wdThread._blocks = null;
T.setWorkerLive(true, "");
const sparseMsgs = [
  { kind: "user", turn_id: "turn-sparse", text: "sparse check" },
  { kind: "tool", turn_id: "turn-sparse", step_id: "sp-1", name: "Bash", category: "command", input: "", output: "", status: "done" },
  { kind: "tool", turn_id: "turn-sparse", step_id: "sp-2", name: "", category: "command", input: "   ", output: "", status: "running" },
];
T.drawThread(sparseMsgs, wdThread);
const htmlSparse = wdThread.innerHTML;
const tickRows = [...htmlSparse.matchAll(/<div class="tl-ticker-row[^"]*"[^>]*>([\s\S]*?)<\/div>/g)].map((m) => m[1]);
assert.ok(tickRows.length >= 2, "sparse steps still render micro-viewport rows");
for (const rowHtml of tickRows) {
  const verbMatch = rowHtml.match(/<span class="tk-verb">([\s\S]*?)<\/span>/);
  const targetMatch = rowHtml.match(/<span class="tk-target[^"]*">([\s\S]*?)<\/span>/);
  const label = ((verbMatch && verbMatch[1]) || "").trim() + " " + ((targetMatch && targetMatch[1]) || "").trim();
  assert.ok(label.trim().length > 0, "micro-viewport row must never render an empty bare >_ label: " + rowHtml);
}

// 8e) Unified footer splitting & concentric micro-ring + 220ms collapse CSS contracts.
const split1 = T.splitLiveTailMeta("Osmosing... (1m 49s · ↓ 38.0k tokens · thinking)");
assert.equal(split1.tail, "Osmosing...", "splitLiveTailMeta strips parenthetical counters+thinking");
assert.equal(split1.meta, "1m 49s · ↓ 38.0k tokens", "splitLiveTailMeta preserves time and token counters");
const split2 = T.splitLiveTailMeta("Reading (src/main.go)");
assert.equal(split2.tail, "Reading (src/main.go)", "splitLiveTailMeta keeps non-counter filename parens");
assert.equal(split2.meta, "", "splitLiveTailMeta emits empty meta for filename parens");

assert.ok(cssSrc.includes("#worker-drawer .dot.working") && cssSrc.includes(".live-working .dot.working"), "CSS defines concentric micro-ring spinner for drawer header and live footer");
assert.ok(cssSrc.includes(".tl-ticker-clip") && cssSrc.includes("220ms"), "CSS defines ~220ms GPU smooth collapse transition for CoT ticker");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("worker timeline UI contract test failed: %v\n%s", err, out)
	}
}
