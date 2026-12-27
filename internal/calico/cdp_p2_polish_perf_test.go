package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebCDPP2PolishPerfContracts guards the 3 P2 Chrome CDP performance optimizations:
//  1. Main chat scroll Overlap compositing layer isolation (.thumb static skeleton + paint
//     containment, #super-thread > .event / .dl-spine paint containment, off-screen gallery
//     tile sweep suppression, and active-scroll animation quietening).
//  2. First-open Automation -> Memory tab staged progressive render (above-the-fold Frame-0
//     mount + rAF below-the-fold chunks, cancel-on-leave/search/edit, and content-visibility
//     on deferred closed folds).
//  3. Worker drawer first-open (r1) slim tail-window mounting (2 turns on desktop/cold open,
//     2-turn backfill slices, Write-before-Read drawThread & reveal order, #wd-thread > .turn
//     containment, and frame-separated doneDrawer live-update flush).
func TestWebCDPP2PolishPerfContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebInlinedAppJS(rootDir);
const panelsSrc = bundle.readWebAppPanelsJS(rootDir);
const allAppSrc = bundle.readWebAllAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  // P2-1: Main chat Overlap layer isolation
  assert.ok(
    !src.includes("@keyframes thumb-wait") && !/\.thumb:has\(img:not\(\[src\]\)\):not\(\.broken\)\s*\{[^}]*animation:/m.test(src),
    name + ": unloaded .thumb must stay a static skeleton without infinite thumb-wait animation",
  );
  assert.ok(
    /\.thumb\s*\{[^}]*contain:\s*layout style paint;/m.test(src),
    name + ": .thumb must declare contain: layout style paint",
  );
  assert.ok(
    src.includes("#super-thread > .event { contain: layout style paint; }"),
    name + ": #super-thread > .event must isolate spinner animations with contain: layout style paint",
  );
  assert.ok(
    /\.event\.is-dispatch\s+\.dl-spine\s*\{[^}]*contain:\s*layout style paint;/m.test(src),
    name + ": .event.is-dispatch .dl-spine must declare contain: layout style paint",
  );
  assert.ok(
    src.includes("#super-thread .gal-tile:has(img:not([src])):not(.broken)::after")
      && src.includes("#v-calico .viewer.chatbg.is-scrolling #super-thread :is(.gal-tile, .dot, .dl-spin)::after"),
    name + ": must suppress off-screen gallery sweep and active-scroll spinner animations in #super-thread",
  );
  assert.ok(
    /button\.event:focus-visible\s*\{[^}]*outline-offset:\s*-1\.5px;/m.test(src),
    name + ": button.event:focus-visible must inset focus outline so contain: paint never clips it",
  );

  // P2-2: Below-the-fold memory fold content-visibility + fallback
  assert.ok(
    /\.mem-defer-card\s*>\s*\.mem-fold:not\(\[open\]\)\s*\{[^}]*content-visibility:\s*auto;[^}]*contain-intrinsic-block-size:\s*auto 42px;/s.test(src),
    name + ": deferred closed memory folds must use content-visibility: auto with contain-intrinsic-block-size",
  );
  assert.ok(
    /@supports not \(content-visibility: auto\)\s*\{[^}]*\.mem-defer-card\s*>\s*\.mem-fold:not\(\[open\]\)/s.test(src),
    name + ": deferred closed memory folds must provide @supports fallback containment",
  );

  // P2-3: Worker drawer turn containment
  assert.ok(
    src.includes("#wd-thread > .turn,") && /#wd-thread > \.turn,[\s\S]*?contain:\s*layout style;/.test(src),
    name + ": #wd-thread > .turn must declare contain: layout style",
  );
}

{
  const name = "web/app*.js", src = allAppSrc;
  assert.ok(
    src.includes("function cancelMemoryDeferredRender(")
      && src.includes("function instructionsPreviewParts(")
      && src.includes("const WD_DESKTOP_TAIL_GROUPS = 2;")
      && src.includes("function wdDesktopTailGroups("),
    name + ": must include staged memory render and desktop worker tail helpers",
  );
  // Ensure reveal stagger reads happen BEFORE spawnWdSkelVeil appends the veil DOM node
  const revealIdx = src.indexOf("function triggerWdContentReveal(");
  assert.ok(revealIdx > 0, name + ": missing triggerWdContentReveal");
  const revealBody = src.slice(revealIdx, revealIdx + 900);
  const staggerPos = revealBody.indexOf("applyWdRevealStagger(el, \"reveal\")");
  const veilPos = revealBody.indexOf("spawnWdSkelVeil(el,");
  assert.ok(staggerPos > 0 && veilPos > staggerPos, name + ": applyWdRevealStagger must run BEFORE spawnWdSkelVeil");

  // Ensure doneDrawer defers flushDeferredSheetUpdates when _onSlideSettled is present
  assert.ok(
    src.includes("clearMobileSheetOpen(drawerEl, { deferFlush: !!cb });"),
    name + ": doneDrawer must separate deferred live updates from first-packet _onSlideSettled draw",
  );
}

// ─── 2. Runtime VM Harness for P2-2 (Staged Memory) & P2-3 (Worker Drawer r1) ───
let nowMs = 1000;
let seq = 1;
const rafs = [];
const timers = new Map();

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
  const styles = new Map(), attrs = new Map();
  let _html = "";
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", textContent: "",
    scrollTop: 0, scrollHeight: 1600, clientHeight: 790, scrollWidth: 680, clientWidth: 680,
    offsetWidth: 680, offsetHeight: 790, offsetParent: {}, isConnected: true,
    children: [], dataset: {}, className: "",
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "", height: "", willChange: "", overflowAnchor: "",
      setProperty: (k, v) => styles.set(k, String(v)),
      getPropertyValue: (k) => styles.get(k) || "",
      removeProperty: (k) => styles.delete(k),
    },
    get innerHTML() { return _html; },
    set innerHTML(v) {
      _html = String(v);
      el._turnCount = (_html.match(/class="turn\b/g) || []).length;
      el._appends = [];
    },
    insertAdjacentHTML(pos, chunk) {
      const s = String(chunk);
      _html = pos === "afterbegin" ? s + _html : _html + s;
      el._turnCount = (_html.match(/class="turn\b/g) || []).length;
      (el._appends || (el._appends = [])).push({ pos, len: s.length, turns: (s.match(/class="turn\b/g) || []).length });
    },
    get childElementCount() { return el._turnCount || el.children.length || (_html ? 1 : 0); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener() {}, removeEventListener() {},
    querySelector(sel) {
      if (sel === ".mem-search-wrap") return el._memWrap || null;
      if (sel === "#mem-content") return el._memContent || null;
      if (sel === '[data-mem-sec="tasks"]' || sel === '[data-ins-group="explicit"] > .mem-ins-list' || sel === '[data-ins-group="inferred"] > .mem-ins-list' || sel === ".mem-ins-wrap") {
        return el;
      }
      if (sel === ".thread-skel") return _html.includes("thread-skel") ? makeEl("skel") : null;
      if (sel === ".mem-ins-item" || sel === ".mem-ins-undo") return null;
      return getEl(sel);
    },
    querySelectorAll() { return []; },
    closest() { return null; }, contains() { return false; },
    append() {}, appendChild(c) { return c; }, removeChild() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 680, bottom: 790, width: 680, height: 790 }; },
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

for (const s of ["#app", ".side", ".main", "#v-calico", "#v-auto", "#auto-body", "#worker-drawer", "#wd-thread", "#wd-viewer", "#wd-live", "#super-thread"]) {
  getEl(s);
}
const autoBody = getEl("#auto-body");
const memWrap = makeEl("mem-wrap");
const memContent = makeEl("mem-content");
autoBody._memWrap = memWrap;
autoBody._memContent = memContent;
autoBody.querySelector = (sel) => {
  if (sel === ".mem-search-wrap") return memWrap;
  if (sel === "#mem-content") return memContent;
  return null;
};

const doc = {
  documentElement: makeEl("html", "HTML"),
  body: makeEl("body", "BODY"),
  hidden: false, visibilityState: "visible", hasFocus: () => true,
  querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
  querySelectorAll: () => [],
  getElementById: (id) => getEl("#" + id),
  createElement: (t) => makeEl("", t.toUpperCase()),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
};

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, Promise, URL, URLSearchParams,
  document: doc,
  innerWidth: 1440, innerHeight: 900, devicePixelRatio: 2,
  navigator: { userAgent: "Mozilla/5.0 Chrome/130.0.0.0", language: "zh-CN", languages: ["zh-CN"] },
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", href: "http://127.0.0.1:7788/#/calico" },
  history: { state: {}, replaceState() {}, pushState() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1px") || q.includes("min-width: 1281px") || q.includes("hover: hover") || q.includes("pointer: fine"),
    addEventListener() {}, removeEventListener() {},
  }),
  getComputedStyle: () => ({ getPropertyValue: () => "0px", opacity: "0.6" }),
  performance: { now: () => nowMs },
  requestAnimationFrame: (fn) => { const id = seq++; rafs.push({ id, fn }); return id; },
  cancelAnimationFrame: (id) => { const i = rafs.findIndex((r) => r.id === id); if (i >= 0) rafs.splice(i, 1); },
  setTimeout: (fn, ms = 0) => { const id = seq++; timers.set(id, { fn, due: nowMs + ms }); return id; },
  clearTimeout: (id) => timers.delete(id),
  setInterval: () => seq++, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: () => new Promise(() => {}),
  EventSource: class { addEventListener() {} close() {} },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  Event: class { constructor(t) { this.type = t; } },
  HTMLElement: { prototype: {} },
  HTMLDialogElement: { prototype: {} },
};
ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

const probe = "\nwindow.__P2 = { renderMemoryView, cancelMemoryDeferredRender, wdDesktopTailGroups, mountWdThread, mountAppPanelsIfRegistered, setView: (v) => { view = v; }, setAutoTab: (t) => { autoTab = t; }, setMemEditing: (b) => { memEditing = !!b; }, setActiveWorker: (k) => { activeWorkerKey = k; } };\n";
vm.runInContext(appSrc.replace(/\}\)\(\);\s*$/, probe + "})();\n"), ctx, { filename: "web/app.js" });
vm.runInContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(window.__P2, { renderMemoryHTML });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__P2.mountAppPanelsIfRegistered();
const T = ctx.__P2;

function stepRAF() {
  nowMs += 16.7;
  const batch = rafs.splice(0);
  for (const r of batch) r.fn(nowMs);
}
function drainTimers(maxSteps = 40) {
  let n = 0;
  while (timers.size && n++ < maxSteps) {
    let nextId = null, nextDue = Infinity;
    for (const [id, t] of timers) {
      if (t.due < nextDue) { nextDue = t.due; nextId = id; }
    }
    if (nextId === null) break;
    const t = timers.get(nextId);
    timers.delete(nextId);
    nowMs = Math.max(nowMs, t.due);
    t.fn();
  }
}

// ─── Test A (P2-2): Staged Memory Cold First-Open & Cancellation ───
const nowIso = new Date().toISOString();
const bigMem = {
  version: "v1",
  up_front: 4096,
  messages: 512,
  loaded: 4608,
  budget: 10240,
  done_count: 80,
  files: [
    { name: "okr.md", size: 200, mod: nowIso, text: "# OKR\n- Ship fast." },
    {
      name: "instructions.md",
      size: 4000,
      mod: nowIso,
      text: "# Instructions\n" + Array.from({ length: 30 }, (_, i) => "- Rule " + (i + 1) + ": keep frame budget tight.").join("\n")
        + "\n## Inferred\n" + Array.from({ length: 12 }, (_, i) => "- (inferred) Pref " + (i + 1)).join("\n"),
    },
    { name: "notes/index.md", size: 2000, mod: nowIso, text: "# Index\n- Topic A\n- Topic B" },
    ...Array.from({ length: 20 }, (_, i) => ({ name: "tasks/t" + (i + 1) + ".md", size: 300, mod: nowIso, title: "Task " + (i + 1), summary_only: true })),
    ...Array.from({ length: 15 }, (_, i) => ({ name: "notes/n" + (i + 1) + ".md", size: 300, mod: nowIso, title: "Note " + (i + 1), summary_only: true })),
    { name: "messages.md", size: 512, mod: nowIso, preview: "Recent message line" },
  ],
  dreams: Array.from({ length: 12 }, (_, i) => ({ name: "2026-11-" + String(i + 1).padStart(2, "0") + "-0300.md", size: 400, mod: nowIso, preview: "Dream " + (i + 1), summary_only: true })),
};

// Default renderMemoryHTML(r, "") remains complete and synchronous
const fullSync = T.renderMemoryHTML(bigMem, "");
assert.ok(fullSync.html.includes("Rule 30") && fullSync.html.includes("Dream 12") && fullSync.html.includes("card mem-defer-card"), "non-staged renderMemoryHTML stays complete and tags below-the-fold cards");

// Cold renderMemoryView mounts only Frame-0 above-the-fold slice synchronously
T.setView("auto");
T.setAutoTab("memory");
memContent.innerHTML = "";
rafs.length = 0;
T.renderMemoryView(autoBody, bigMem, { preserveOpen: false });
assert.ok(memContent.innerHTML.includes("mem-status-card"), "Frame-0 mounts status card immediately");
assert.ok(memContent.innerHTML.includes("Task 10") && !memContent.innerHTML.includes("Task 11"), "Frame-0 caps initial tasks to above-the-fold slice");
assert.ok(!memContent.innerHTML.includes("Dream 12") && !memContent.innerHTML.includes("notes/index.md"), "Frame-0 defers below-the-fold notes and dreams");
assert.ok(rafs.length > 0, "staged render schedules rAF continuation");

// Step rAFs to complete all below-the-fold chunks cleanly
for (let k = 0; k < 15 && rafs.length > 0; k++) stepRAF();
assert.ok(memContent.innerHTML.includes("Task 20"), "deferred rAF completes remaining tasks");
assert.ok(memContent.innerHTML.includes("Rule 30") && memContent.innerHTML.includes("Pref 12"), "deferred rAF completes all instructions");
assert.ok(memContent.innerHTML.includes("notes/index.md") && memContent.innerHTML.includes("Dream 12") && memContent.innerHTML.includes("data-done-lazy=\"1\""), "deferred rAF completes notes, dreams, and done archive");

// Cancellation when leaving memory tab prevents stale rAF DOM writes
memContent.innerHTML = "";
rafs.length = 0;
T.renderMemoryView(autoBody, bigMem, { preserveOpen: false });
const snapAfterFrame0 = memContent.innerHTML;
T.cancelMemoryDeferredRender();
stepRAF();
assert.equal(memContent.innerHTML, snapAfterFrame0, "cancelled staged render must not mutate DOM");

// Restore with scrollTop > 0 stays synchronous (zero scroll-restore jump)
memContent.innerHTML = "";
rafs.length = 0;
T.renderMemoryView(autoBody, bigMem, { preserveOpen: false, restore: { scrollTop: 420 } });
assert.ok(memContent.innerHTML.includes("Dream 12"), "non-zero scroll restore renders synchronously");

// ─── Test B (P2-3): Worker Drawer Desktop r1 Slim Tail & 2-Turn Backfill ───
assert.equal(T.wdDesktopTailGroups(), 2, "desktop 1440x900 tail group count is 2");
const wd = getEl("#wd-thread");
const wdDrawer = getEl("#worker-drawer");
const turns12 = [];
for (let i = 1; i <= 12; i++) {
  turns12.push({ kind: "user", text: "Prompt " + i });
  turns12.push({ kind: "assistant", text: "Reply " + i + " with details" });
}
T.setView("calico");
T.setActiveWorker("worker-r1");
wd._sig = "";
wd._chunking = false;
wd._backfilling = false;
wd.clientHeight = 790;
wd.scrollHeight = 1600; // 2 rich turns already fill viewport
timers.clear();

T.mountWdThread(turns12, "empty", { cacheKey: "h:r1", rawSig: "sig-r1", allowReveal: true });
assert.equal(wd._turnCount, 2, "desktop cold open mounts only 2 trailing turns on Frame 1");
assert.equal(wd._chunking, true, "desktop cold open enters progressive backfill for remaining 10 turns");

drainTimers(30);
assert.equal(wd._turnCount, 12, "backfill completes all 12 turns");
assert.equal(wd._chunking, false, "chunking clears after backfill finishes");
assert.ok(wd._appends.length >= 5 && wd._appends.every((a) => a.turns <= 2), "each backfill slice prepends at most 2 turns (got " + JSON.stringify(wd._appends) + ")");

console.log("OK: all 3 CDP P2 polish perf contracts verified");
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("CDP P2 polish perf test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: all 3 CDP P2 polish perf contracts verified") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
