package calico

import (
	"path/filepath"
	"testing"
)

func TestWebWdCmdCollapseAndWrapContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  // Symmetric collapse & expand rules for details.tl-step-det
  assert.ok(src.includes(".tl-step-det[open]:not(.is-closing) > .tl-step-sum .tl-chev"), name + " must rotate chevron back immediately on .is-closing");
  assert.ok(src.includes(".tl-step-det[open]:not(.is-closing):not(.is-opening-prep) > .tl-det-shell"), name + " must drive tl-step-det shell height/opacity via open + :not(.is-closing):not(.is-opening-prep)");
  assert.ok(src.includes(".tl-step-det.is-closing > .tl-det-shell"), name + " must disable pointer-events on collapsing shell");
  assert.ok(src.includes(".tl-det-shell {\n    transition: grid-template-rows 220ms var(--ease-out-expo), opacity 180ms ease;") && !/\.tl-det-clip\s*\{[^}]*translate(?:3d|Y)/i.test(src), name + " must animate .tl-det-shell symmetrically without vertical translate on .tl-det-clip");
  assert.ok(src.includes("@starting-style") && src.includes(".tl-step-det[open]:not(.is-restored-open):not(.is-closing) > .tl-det-shell"), name + " must include @starting-style progressive enhancement for non-click opens");

  // Grid containment: prevent implicit auto track min-content blowup
  const railShellMatch = src.match(/\.tl-rail-shell\s*\{([^}]*)\}/);
  assert.ok(railShellMatch && /grid-template-columns:\s*minmax\(0,\s*1fr\)/.test(railShellMatch[1]) && /min-width:\s*0/.test(railShellMatch[1]), name + " .tl-rail-shell must constrain column via minmax(0, 1fr)");
  const detShellMatch = src.match(/\.tl-det-shell\s*\{([^}]*)\}/);
  assert.ok(detShellMatch && /grid-template-columns:\s*minmax\(0,\s*1fr\)/.test(detShellMatch[1]) && /min-width:\s*0/.test(detShellMatch[1]), name + " .tl-det-shell must constrain column via minmax(0, 1fr)");

  // Default auto soft-wrap across expanded command header, args/output, diff lines, and read-group paths
  const cmdMatch = src.match(/\.tool-panel-cmd\s*\{([^}]*)\}/);
  assert.ok(cmdMatch && /white-space:\s*pre-wrap/.test(cmdMatch[1]) && /overflow-wrap:\s*anywhere/.test(cmdMatch[1]) && !/white-space:\s*nowrap/.test(cmdMatch[1]), name + " .tool-panel-cmd must soft-wrap with pre-wrap + overflow-wrap: anywhere");
  const preMatch = src.match(/\.tl-pre\s*\{([^}]*)\}/);
  assert.ok(preMatch && /white-space:\s*pre-wrap/.test(preMatch[1]) && /overflow-wrap:\s*anywhere/.test(preMatch[1]), name + " .tl-pre must default to pre-wrap + overflow-wrap: anywhere");
  const diffCodeMatch = src.match(/\.diff-code\s*\{([^}]*)\}/);
  assert.ok(diffCodeMatch && /white-space:\s*pre-wrap/.test(diffCodeMatch[1]) && /overflow-wrap:\s*anywhere/.test(diffCodeMatch[1]), name + " .diff-code must soft-wrap with pre-wrap + overflow-wrap: anywhere");
  const diffRowMatch = src.match(/\.diff-row\s*\{([^}]*)\}/);
  assert.ok(diffRowMatch && !/min-width:\s*max-content/.test(diffRowMatch[1]) && /min-width:\s*0/.test(diffRowMatch[1]), name + " .diff-row must not force min-width: max-content");
  const rgPathMatch = src.match(/\.read-group-path\s*\{([^}]*)\}/);
  assert.ok(rgPathMatch && /white-space:\s*pre-wrap/.test(rgPathMatch[1]) && /overflow-wrap:\s*anywhere/.test(rgPathMatch[1]), name + " .read-group-path must soft-wrap");

  // Performance red lines preserved
  assert.ok(!/\.tl-[^{]*\{[^}]*transition:[^;]*(?:max-height|height|block-size)/i.test(src), name + " must never animate height/max-height/block-size on .tl-* disclosures");
  assert.ok(!/\.tl-[^{]*:has\(/.test(src), name + " must never use :has() on .tl-* selectors");
}

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function cancelStepDetAnim(") && src.includes("function getStepDetShell(") && src.includes("function syncStepDetOpenState("), name + " must define step-detail symmetric animation helpers");
  assert.ok(src.includes('</summary><div class="tl-det-shell"><div class="tl-det-clip">${detailHtml}</div></div></details>'), name + " must wrap tl-step-det body in .tl-det-shell > .tl-det-clip");
}

// ─── 2. Runtime VM State-Machine Verification (Open, Close, Rapid Clicks, Reduced Motion, 0 Reflow) ───
let reducedMotion = false;
let trackReflow = false;
let reflowReads = [];
let rafSeq = 1;
const rafQueue = new Map();
let timerSeq = 1;
const timerQueue = new Map();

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
  let _html = "", _text = "", _open = false;
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", tabIndex: 0,
    title: "", href: "", className: "",
    scrollTop: 0, scrollLeft: 0, clientWidth: 390, clientHeight: 720, scrollWidth: 390, scrollHeight: 720,
    dataset: {}, children: [], parentElement: null, isConnected: true,
    classList: makeClassList(),
    style: {
      setProperty: (k, v) => styles.set(k, String(v)),
      removeProperty: (k) => styles.delete(k),
      getPropertyValue: (k) => styles.get(k) || "",
      transform: "", opacity: "", width: "", height: "", willChange: "", overflowAnchor: "",
    },
    get open() { return _open; },
    set open(v) { _open = !!v; },
    get offsetWidth() { if (trackReflow) reflowReads.push("offsetWidth#" + id); return 390; },
    get offsetHeight() { if (trackReflow) reflowReads.push("offsetHeight#" + id); return 60; },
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
      let prevented = false;
      const e = {
        type, target: el, currentTarget: el,
        preventDefault() { prevented = true; },
        stopPropagation() {},
        get defaultPrevented() { return prevented; },
        ...ev,
      };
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
    getBoundingClientRect: () => {
      if (trackReflow) reflowReads.push("getBoundingClientRect#" + id);
      return { top: 0, left: 0, right: 390, bottom: 200, width: 390, height: 200 };
    },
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
const ctx = {
  console,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timerQueue.set(id, { fn, ms }); return id; },
  clearTimeout: (id) => { timerQueue.delete(id); },
  setInterval: () => 1, clearInterval: noop,
  requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.set(id, fn); return id; },
  cancelAnimationFrame: (id) => { rafQueue.delete(id); },
  performance: { now: () => 1000 },
  innerWidth: 390, innerHeight: 844, devicePixelRatio: 2,
  isSecureContext: true,
  navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:8080", pathname: "/", search: "" },
  history: { state: {}, replaceState: noop, pushState: noop },
  localStorage: {
    getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null),
    setItem: (k, v) => storeMap.set(k, String(v)),
    removeItem: (k) => storeMap.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: (q) => ({ matches: /prefers-reduced-motion:\s*reduce/.test(q) ? reducedMotion : false, addEventListener: noop }),
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams, Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: { onbeforematch: null } },
  HTMLDialogElement: { prototype: {} },
  ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  getComputedStyle: () => {
    if (trackReflow) reflowReads.push("getComputedStyle");
    return { getPropertyValue: () => "" };
  },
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
  "  globalThis.__wdCmdTest = {",
  "    drawThread, patchTlRailInPlace,",
  "    setWorkerLive: (working) => {",
  "      activeWorkerKey = 'wk-1'; wdWorkerName = 'wk-1'; wdPaneId = 'w5:p1';",
  "      state = { ok: true, agents: [{ pane_id: 'w5:p1', name: 'wk-1', kind: 'agy', status: working ? 'working' : 'idle', is_agent: true }], shells: [], machines: [] };",
  "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name: 'wk-1', pane_id: 'w5:p1', status: working ? 'working' : 'done' }] };",
  "      wdLastLive = working ? { status: 'working', tail: '' } : null;",
  "    },",
  "  };",
  "})();",
].join("\n");
vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });
const T = ctx.__wdCmdTest;

const wd = getEl("#wd-thread");
T.setWorkerLive(true);
const longCmd = "curl -fsSL https://example.com/api/v1/very/long/path/without/spaces/token=abcdef0123456789abcdef0123456789abcdef0123456789 && go test -race ./internal/calico";
const longOut = "/very/long/filesystem/path/segment_01/segment_02/segment_03/segment_04/segment_05/output_token_0123456789abcdef0123456789abcdef.log";
T.drawThread([
  { kind: "user", turn_id: "t1", text: "run long cmd" },
  { kind: "tool", turn_id: "t1", step_id: "s-cmd", name: "Bash", category: "command", input: longCmd, output: longOut, status: "done", duration_ms: 800 },
], wd);

assert.ok(wd.innerHTML.includes('<div class="tl-det-shell"><div class="tl-det-clip"><div class="tl-detail">'), "rendered step detail must wrap .tl-detail inside .tl-det-shell > .tl-det-clip");
assert.ok(wd.innerHTML.includes('<pre class="tl-pre is-wrap">'), "command output must carry tl-pre is-wrap");

// Build a synthetic details.tl-step-det tree to drive click / transitionend / rapid-click states
function makeStepDet(sid = "s-cmd", tid = "t1") {
  const cap = makeEl("cap-" + tid, "DIV");
  cap.classList.add("tl-capsule", "is-live", "is-expanded");
  cap.dataset.capsule = tid;
  const det = makeEl("det-" + sid, "DETAILS");
  det.classList.add("tl-step-det");
  det.dataset.detStep = sid;
  det.dataset.stepTurn = tid;
  const sum = makeEl("sum-" + sid, "SUMMARY");
  sum.classList.add("tl-step-sum");
  const shell = makeEl("shell-" + sid, "DIV");
  shell.classList.add("tl-det-shell");
  det.querySelector = (sel) => {
    if (sel.includes("tl-det-shell")) return shell;
    if (sel.includes("tl-step-sum")) return sum;
    return null;
  };
  det.closest = (sel) => (sel.includes("tl-capsule") ? cap : sel.includes("details.tl-step-det") ? det : null);
  sum.closest = (sel) => {
    if (sel.includes("summary.tl-step-sum")) return sum;
    if (sel.includes("details.tl-step-det")) return det;
    if (sel.includes("a, button")) return null;
    return null;
  };
  return { cap, det, sum, shell };
}

function flushNextRaf() {
  const entries = [...rafQueue.entries()];
  rafQueue.clear();
  for (const [, fn] of entries) fn(1016);
}
function flushTimers() {
  const entries = [...timerQueue.entries()];
  timerQueue.clear();
  for (const [, t] of entries) t.fn();
}

// 2a) Open from closed: 0 forced reflow, sets is-opening-prep + open=true, releases prep on rAF #2
{
  const { det, sum, shell } = makeStepDet("s-open-1", "t1");
  reflowReads = [];
  trackReflow = true;
  const ev = wd.dispatch("click", { target: sum });
  trackReflow = false;
  assert.equal(ev.defaultPrevented, true, "animated open intercepts native toggle");
  assert.deepEqual(reflowReads, [], "opening command step must trigger 0 forced reflows");
  assert.equal(det.open, true, "det.open becomes true on Frame 0");
  assert.equal(det.classList.contains("is-opening-prep"), true, "is-opening-prep holds 0fr on Frame 0");
  assert.equal(wd._tlState.openStepIds.has("s-open-1"), true, "openStepIds tracks opened step");
  assert.equal(wd._tlState.picks.get("sid:s-cmd")?.open, true, "opening a step holds its row open");
  // rAF #1 keeps prep armed for first paint; rAF #2 removes prep to start 0fr -> 1fr transition
  flushNextRaf();
  assert.equal(det.classList.contains("is-opening-prep"), true, "rAF #1 waits for Frame 0 paint");
  flushNextRaf();
  assert.equal(det.classList.contains("is-opening-prep"), false, "rAF #2 releases is-opening-prep");

  // 2b) Close from open: intercepts native close, adds is-closing, keeps open=true until grid-template-rows transitionend
  reflowReads = [];
  trackReflow = true;
  const closeEv = wd.dispatch("click", { target: sum });
  trackReflow = false;
  assert.equal(closeEv.defaultPrevented, true, "closing intercepts native instant close");
  assert.deepEqual(reflowReads, [], "closing command step must trigger 0 forced reflows");
  assert.equal(det.open, true, "det.open remains true while collapse animates");
  assert.equal(det.classList.contains("is-closing"), true, "det gains is-closing class");
  assert.equal(wd._tlState.openStepIds.has("s-open-1"), false, "openStepIds drops step immediately on close intent");

  // Unrelated opacity transitionend must NOT cut collapse short
  shell.dispatch("transitionend", { target: shell, propertyName: "opacity" });
  assert.equal(det.open, true, "opacity transitionend must not end collapse early");
  assert.equal(det.classList.contains("is-closing"), true, "is-closing stays until grid-template-rows ends");

  // grid-template-rows transitionend completes collapse cleanly
  shell.dispatch("transitionend", { target: shell, propertyName: "grid-template-rows" });
  assert.equal(det.open, false, "det.open becomes false once grid-template-rows transition finishes");
  assert.equal(det.classList.contains("is-closing"), false, "is-closing cleared after collapse completes");
  assert.equal(det._stepCloseTimer, 0, "safety timer cleaned up on transitionend");
}

// 2c) Rapid click mid-close: cancels collapse cleanly and stays open even after safety timer window
{
  const { det, sum } = makeStepDet("s-rapid-1", "t1");
  det.open = true;
  det.classList.add("is-restored-open");
  wd._tlState.openStepIds.add("s-rapid-1");

  // Click 1 -> start closing (also strips is-restored-open!)
  wd.dispatch("click", { target: sum });
  assert.equal(det.open, true);
  assert.equal(det.classList.contains("is-closing"), true);
  assert.equal(det.classList.contains("is-restored-open"), false, "is-restored-open stripped when closing");
  const closeTid = det._stepCloseTimer;
  assert.ok(closeTid > 0, "close starts safety timer");

  // Click 2 mid-close -> smoothly reverse back to open
  const reopenEv = wd.dispatch("click", { target: sum });
  assert.equal(reopenEv.defaultPrevented, true, "reopen mid-close prevents native toggle");
  assert.equal(det.open, true, "det stays open on mid-close reopen");
  assert.equal(det.classList.contains("is-closing"), false, "is-closing cleared immediately on reopen");
  assert.equal(det.classList.contains("is-opening-prep"), false, "mid-close reopen reverses in place without snapping to 0fr");
  assert.equal(wd._tlState.openStepIds.has("s-rapid-1"), true, "openStepIds restored on mid-close reopen");
  assert.equal(det._stepCloseTimer, 0, "old close safety timer cleared");
  assert.equal(timerQueue.has(closeTid), false, "old close safety timer removed from queue");

  // Click 3 -> close again, verify fallback safety timer closes cleanly when transitionend never fires
  wd.dispatch("click", { target: sum });
  assert.equal(det.classList.contains("is-closing"), true);
  assert.equal(det.open, true);
  const closeTid2 = det._stepCloseTimer;
  assert.ok(timerQueue.has(closeTid2), "new close safety timer armed");
  timerQueue.get(closeTid2).fn();
  assert.equal(det.open, false, "safety timer guarantees collapse never gets stuck open");
  assert.equal(det.classList.contains("is-closing"), false);
  assert.equal(det._stepCloseTimer, 0);
}

// 2d) Rapid double-click within Frame 0 (during is-opening-prep): aborts immediately back to closed
{
  const { det, sum } = makeStepDet("s-rapid-2", "t1");
  wd.dispatch("click", { target: sum });
  assert.equal(det.open, true);
  assert.equal(det.classList.contains("is-opening-prep"), true);
  const openRaf1 = det._stepOpenRaf1;
  assert.ok(openRaf1 > 0 && rafQueue.has(openRaf1), "open schedules prep rAF");
  const cancelEv = wd.dispatch("click", { target: sum });
  assert.equal(cancelEv.defaultPrevented, true);
  assert.equal(det.open, false, "second click during opening-prep closes cleanly");
  assert.equal(det.classList.contains("is-opening-prep"), false);
  assert.equal(det.classList.contains("is-closing"), false);
  assert.equal(wd._tlState.openStepIds.has("s-rapid-2"), false);
  assert.equal(det._stepOpenRaf1, 0, "pending open rAF1 cleared");
  assert.equal(rafQueue.has(openRaf1), false, "pending open rAF cancelled from queue");
}

// 2e) Reduced motion: bypasses animation interception cleanly so native details toggles immediately
{
  reducedMotion = true;
  const { det, sum } = makeStepDet("s-rm", "t1");
  const openEv = wd.dispatch("click", { target: sum });
  assert.equal(openEv.defaultPrevented, false, "reduced-motion open lets native details open immediately");
  det.open = true;
  const closeEv = wd.dispatch("click", { target: sum });
  assert.equal(closeEv.defaultPrevented, false, "reduced-motion close lets native details close immediately");
  assert.equal(det.classList.contains("is-closing"), false);
  reducedMotion = false;
}

// 2f) patchTlRailInPlace preserves an in-flight closing details without breaking is-closing or forcing open
{
  const curInner = makeEl("cur-rail", "DIV");
  const nextInner = makeEl("next-rail", "DIV");
  const curStep = makeEl("cur-step", "DIV");
  curStep.dataset.stepId = "s-cmd";
  curStep.className = "tl-step is-tool";
  curStep.outerHTML = "<div>cur</div>";
  const nextStep = makeEl("next-step", "DIV");
  nextStep.dataset.stepId = "s-cmd";
  nextStep.className = "tl-step is-tool";
  nextStep.outerHTML = "<div>next</div>";

  const curDet = makeEl("cur-det", "DETAILS");
  curDet.open = true;
  curDet.classList.add("tl-step-det", "is-closing");
  const curSum = makeEl("cur-sum", "SUMMARY");
  curSum.innerHTML = "sum";
  const curDetail = makeEl("cur-detail", "DIV");
  curDetail.innerHTML = "body";
  curDet.querySelector = (sel) => (sel.includes("tl-step-sum") ? curSum : sel.includes("tl-detail") ? curDetail : null);

  const nextDet = makeEl("next-det", "DETAILS");
  nextDet.open = false;
  const nextSum = makeEl("next-sum", "SUMMARY");
  nextSum.innerHTML = "sum";
  const nextDetail = makeEl("next-detail", "DIV");
  nextDetail.innerHTML = "body-updated";
  nextDet.querySelector = (sel) => (sel.includes("tl-step-sum") ? nextSum : sel.includes("tl-detail") ? nextDetail : null);

  curStep.querySelector = (sel) => (sel.includes("tl-step-det") ? curDet : null);
  nextStep.querySelector = (sel) => (sel.includes("tl-step-det") ? nextDet : null);
  curInner.children = [curStep];
  curInner.firstElementChild = curStep;
  curInner.insertBefore = () => {};
  nextInner.children = [nextStep];

  T.patchTlRailInPlace(curInner, nextInner);
  assert.equal(curDet.classList.contains("is-closing"), true, "patchTlRailInPlace preserves in-flight is-closing");
  assert.equal(curDetail.innerHTML, "body-updated", "patchTlRailInPlace still patches inner detail body safely");
  assert.equal(curDet._programmaticToggle, undefined, "patchTlRailInPlace does not force open on closing details");
}

console.log("WD_CMD_COLLAPSE_WRAP_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("wd cmd collapse/wrap contract test failed: %v\n%s", err, string(out))
	}
}
