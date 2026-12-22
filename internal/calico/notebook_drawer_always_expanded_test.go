package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookDrawerAlwaysExpandedContracts verifies that #notes-pane behaves
// cleanly across drawer form factors (mobile <=760px, tablet/touch incl. 13" iPad,
// and narrow desktop <1360px) vs. the wide desktop persistent floating card:
//   - Drawer mode defaults to fully expanded across all upper tabs (话题 / 进行中 /
//     钉住) and all lower reference sections (目标 / 今日产物 / 下一条定时), hiding
//     redundant expand/collapse (#np-exp-btn) and +N (.np-more-pill) fold controls.
//   - Wide desktop floating card keeps compact/expanded toggle, per-section +N
//     disclosure, and 16b-notebook-morph.js GPU transitions with zero regression.
//   - Viewport switches (wide <-> drawer, width resize and pointer/hover transitions)
//     synchronize state cleanly without leaking drawer expansion back into desktop
//     or leaving morph/animation residue.
func TestWebNotebookDrawerAlwaysExpandedContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const cssSrc = bundle.readWebAppCSS(rootDir);
const appSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

// ─── 1. Static CSS Contracts ───
{
  const label = "web/app.css", css = cssSrc;
  const drawerStart = css.lastIndexOf("@media (max-width: 1279px), (hover: none), (pointer: coarse)");
  assert.ok(drawerStart > 0, label + ": drawer media block exists");
  const mobileStart = css.indexOf("/* Mobile (<= 760px): unified rounded bottom sheet", drawerStart);
  assert.ok(mobileStart > drawerStart, label + ": mobile sheet media block follows drawer block");
  const drawerCss = css.slice(drawerStart, mobileStart);

  assert.ok(
    drawerCss.includes(".notepane #np-exp-btn,\n  .notepane .np-more-pill { display: none !important; }"),
    label + ": drawer CSS hides #np-exp-btn and all .np-more-pill triggers immediately",
  );
  assert.ok(
    !drawerCss.includes(".np-sec-primary .np-fold-more") && !drawerCss.includes(".np-ref-sec:not(.is-ref-open) .np-fold-more"),
    label + ": drawer CSS must not hide .np-fold-more items in primary or reference sections",
  );
  assert.ok(
    css.includes(".notepane.is-expanded .np-sec-primary .np-fold") && !css.includes(".notepane.is-np-morph") && !css.includes(".np-morph-cap"),
    label + ": desktop floating card uses pure CSS expand without legacy WAAPI morph/cap",
  );
}

{
  const label = "web/app.js", src = appSrc;
  for (const sym of ["function isNotesDrawerMode(", "function isNotebookExpanded("]) {
    assert.ok(src.includes(sym), label + ": defines " + sym);
  }
}

// ─── 2. Runtime VM Suite (Desktop <-> Narrow / iPad Touch / Mobile Transitions) ───
function runSuite(label, src) {
  let nowMs = 3000;
  let coarseTouch = false;
  let rafSeq = 0;
  let rafs = [];
  let timerSeq = 0;
  let timers = [];
  const storage = new Map();
  const winListeners = new Map();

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
    const listeners = new Map(), attrs = new Map(), props = new Map();
    const el = {
      id, tagName, value: "", textContent: "", innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 248, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {}, _rectFn: null, _blurCount: 0,
      style: {
        transform: "", opacity: "", transition: "", height: "", maxHeight: "", clipPath: "", width: "",
        setProperty(k, v) { props.set(k, String(v)); },
        getPropertyValue(k) { return props.get(k) || ""; },
        removeProperty(k) { props.delete(k); },
      },
      animate(keyframes, timing = {}) {
        const anim = {
          el, keyframes, timing, cancelled: false, onfinish: null, oncancel: null,
          effect: { getComputedTiming: () => ({ progress: 0.5 }) },
          cancel() { anim.cancelled = true; },
          finish() { if (!anim.cancelled && typeof anim.onfinish === "function") anim.onfinish(); },
        };
        return anim;
      },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      dispatch(t, ev = {}) {
        const e = { type: t, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(t) || [])]) fn(e);
        return e;
      },
      querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
      querySelectorAll(sel) { return el._qsa[sel] || []; },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      closest() { return null; }, contains: (n) => n === el, matches: () => false,
      append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
      focus() { doc.activeElement = el; },
      blur() { el._blurCount++; if (doc.activeElement === el) doc.activeElement = null; },
      click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() {
        const base = el._rectFn ? el._rectFn() : { top: 0, left: 0, width: 248, height: 40 };
        let dy = 0, dx = 0;
        const m = String(el.style.transform || "").match(/translate3d\(([-\d.]+)px,\s*([-\d.]+)px/);
        if (m) { dx = parseFloat(m[1]) || 0; dy = parseFloat(m[2]) || 0; }
        return { top: base.top + dy, bottom: base.top + dy + base.height, left: base.left + dx, right: base.left + dx + base.width, width: base.width, height: base.height };
      },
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
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"], ["#wd-composer", "#wd-input"]]) {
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
  getEl("#super-search").hidden = true;
  getEl("#calico-menu").hidden = true;

  const notesPane = getEl("#notes-pane");
  const npHead = getEl("#np-head");
  const npBody = getEl("#np-body");
  const npExpBtn = getEl("#np-exp-btn");
  const npSecTasks = getEl("#np-sec-tasks");
  const npRef = getEl("#np-ref");
  const npSecPlans = getEl("#np-sec-plans");
  const npSecFiles = getEl("#np-sec-files");
  const npSecTimers = getEl("#np-sec-timers");
  const foldTasksMore = makeEl("tasks-fold-more");
  const foldFilesMore = makeEl("files-fold-more");
  const foldTimersMore = makeEl("timers-fold-more");
  npSecTasks._qsa[".np-fold-more"] = [foldTasksMore];
  npSecFiles._qsa[".np-fold-more"] = [foldFilesMore];
  npSecTimers._qsa[".np-fold-more"] = [foldTimersMore];
  notesPane.classList.add("is-hidden");

  const isExpandedLayout = () => notesPane.classList.contains("is-expanded");
  notesPane._rectFn = () => {
    if (ctx.innerWidth < 1280 || coarseTouch) return { top: 0, left: 0, width: Math.min(460, ctx.innerWidth), height: 800 };
    if (notesPane.style.height) return { top: 66, left: 1160, width: 256, height: parseFloat(notesPane.style.height) };
    return { top: 66, left: 1160, width: 256, height: isExpandedLayout() ? 480 : 400 };
  };
  npRef._rectFn = () => ({ top: isExpandedLayout() ? 330 : 250, left: 1181, width: 222, height: 140 });

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  const mqListeners = new Map();
  const ctx = {
    console, Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.push({ id, fn, at: nowMs + ms, cancelled: false }); return id; },
    clearTimeout: (id) => { const t = timers.find((x) => x.id === id); if (t) t.cancelled = true; },
    setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { const id = ++rafSeq; rafs.push({ id, fn, cancelled: false }); return id; },
    cancelAnimationFrame: (id) => { const r = rafs.find((x) => x.id === id); if (r) r.cancelled = true; },
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "nb-drawer-open-uuid" },
    performance: { now: () => nowMs },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: (q) => ({
      get matches() {
        if (q === "(min-width: 1px)") return true;
        if (q.includes("prefers-reduced-motion: reduce")) return false;
        if (q.includes("hover: none") || q.includes("pointer: coarse")) return coarseTouch;
        if (q.includes("min-width: 1280px") && q.includes("hover: hover")) return ctx.innerWidth >= 1280 && !coarseTouch;
        if (q.includes("max-width: 1279px")) return ctx.innerWidth <= 1279;
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return ctx.innerWidth >= 1281 && !coarseTouch;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        if (q.includes("max-width: 1000px")) return ctx.innerWidth <= 1000;
        return false;
      },
      addEventListener(t, fn) { if (!mqListeners.has(q)) mqListeners.set(q, []); mqListeners.get(q).push(fn); },
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
    removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setBooted: (v) => { booted = !!v; },",
    "    setSup: (s) => { sup = normSup(s); pinnedLocal.clear(); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    setSidePaneOverlay: (v) => { sidePaneOverlay = v; },",
    "    syncNotebookVisibility, switchNotebookTab, setNotesExpanded, toggleNotebookRefFold, toggleNotebookRefExpand, renderNotebook, renderNotebookPins, renderCalicoThreadsMenu,",
    "    isWideNotesViewport, isNotesDrawerMode, isNotebookExpanded,",
    "    getNotesExpanded: () => notesExpanded,",
    "    getRefExpanded: () => [...notesRefExpanded],",
    "    getNotesOpen: () => notesOpen,",
    "  };",
    "})();",
  ].join("\n");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");

  function stepRAF(dt = 16) {
    nowMs += dt;
    const batch = rafs.splice(0, rafs.length);
    for (const r of batch) if (!r.cancelled) r.fn(nowMs);
  }
  function drainRAF(steps = 25, dt = 20) {
    for (let i = 0; i < steps; i++) stepRAF(dt);
    let progressed = true;
    while (progressed) {
      progressed = false;
      for (const t of [...timers]) {
        if (!t.cancelled && t.at <= nowMs) {
          t.cancelled = true;
          progressed = true;
          t.fn();
        }
      }
    }
  }
  function fireResize(nextW) {
    ctx.innerWidth = nextW;
    for (const fn of [...(winListeners.get("resize") || [])]) fn({ type: "resize" });
  }
  function fireNotesWideMQChange() {
    for (const [q, fns] of mqListeners.entries()) {
      if (q.includes("min-width: 1281px")) for (const fn of [...fns]) fn({ type: "change" });
    }
  }

  // Seed rich dataset exceeding every single compact limit:
  // 5 active threads + 1 historical thread (> 3), 5 tasks (> 3), 7 pins (> 5), 4 goals (> 2), 4 files (> 2), 3 timers (> 1)
  const now = new Date();
  const atOffset = (daysAgo, h, m) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - daysAgo, h, m, 0).toISOString();
  const entries = [];
  const pending = [];
  for (let i = 1; i <= 5; i++) {
    const rId = "tr" + i, oId = "to" + i;
    entries.push({ id: rId, role: "user", text: "活跃话题 " + i, at: atOffset(0, 9, i), topic: "话题 " + i });
    entries.push({ id: oId, role: "calico", text: "待拍板 " + i, at: atOffset(0, 10, i), re: { entry: rId, who: "你", text: "活跃话题 " + i }, topic: "话题 " + i, options: ["A", "B"] });
    pending.push({ id: oId, at: atOffset(0, 10, i), summary: "待拍板 " + i, options: ["A", "B"] });
  }
  entries.push(
    { id: "h1", role: "user", text: "历史根消息", at: atOffset(2, 9, 0), topic: "历史归档" },
    { id: "h2", role: "calico", text: "已处理", at: atOffset(2, 9, 1), re: { entry: "h1", who: "你", text: "历史根消息" }, topic: "历史归档" },
    { id: "h3", role: "user", text: "好的", at: atOffset(2, 9, 2), re: { entry: "h2", who: "Calico", text: "已处理" }, topic: "历史归档" },
  );
  const pinned = [
    { id: "p7", at: atOffset(0, 11, 30), summary: "钉住 7", role: "calico" },
    { id: "p6", at: atOffset(0, 10, 30), summary: "钉住 6", role: "calico" },
    { id: "p5", at: atOffset(1, 18, 0), summary: "钉住 5", role: "user" },
    { id: "p4", at: atOffset(1, 15, 0), summary: "钉住 4", role: "calico" },
    { id: "p3", at: atOffset(5, 14, 0), summary: "钉住 3", role: "calico" },
    { id: "p2", at: atOffset(8, 12, 0), summary: "钉住 2", role: "calico" },
    { id: "p1", at: atOffset(12, 9, 0), summary: "钉住 1", role: "calico" },
  ];
  const plans = [
    { id: "g1", objective: "O1", title: "目标 1", status: "doing", state: "doing", line: 4, file_path: "~/okr.md" },
    { id: "g2", objective: "O1", title: "目标 2", status: "todo", state: "ready", line: 5, file_path: "~/okr.md" },
    { id: "g3", objective: "O2", title: "目标 3", status: "todo", state: "waiting", line: 8, file_path: "~/okr.md" },
    { id: "g4", objective: "O2", title: "目标 4", status: "done", state: "done", line: 9, file_path: "~/okr.md" },
  ];

  T.setBooted(true);
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending, pinned });
  T.setNotebookData({
    date: "2026-12-04",
    tasks: [
      { id: "t1", title: "任务 1", note: "进展 1", tone: "active" },
      { id: "t2", title: "任务 2", note: "进展 2", tone: "active" },
      { id: "t3", title: "任务 3", note: "进展 3", tone: "active" },
      { id: "t4", title: "任务 4", note: "进展 4", tone: "idle" },
      { id: "t5", title: "任务 5", note: "进展 5", tone: "idle" },
    ],
    plans,
    okr: {
      exists: true, path: "okr.md", file_path: "~/okr.md",
      objectives: [
        { id: "o1", title: "O1 · 核心", line: 3, items: [plans[0], plans[1]] },
        { id: "o2", title: "O2 · 稳定", line: 7, items: [plans[2], plans[3]] },
      ],
      counts: { todo: 2, doing: 1, done: 1, ready: 1, total: 4 },
    },
    artifacts: [
      { path: "~/f1.md", name: "f1.md", title: "产物 1", ext: "md", at: atOffset(0, 9, 10) },
      { path: "~/f2.html", name: "f2.html", title: "产物 2", ext: "html", at: atOffset(0, 9, 20) },
      { path: "~/f3.md", name: "f3.md", title: "产物 3", ext: "md", at: atOffset(0, 9, 30) },
      { path: "~/f4.png", name: "f4.png", title: "产物 4", ext: "png", at: atOffset(0, 9, 40) },
    ],
    timers: [
      { id: "tm1", spec: "daily 09:00", text: "定时 1", next_run: atOffset(0, 9, 0) },
      { id: "tm2", spec: "daily 12:00", text: "定时 2", next_run: atOffset(0, 12, 0) },
      { id: "tm3", spec: "daily 18:00", text: "定时 3", next_run: atOffset(0, 18, 0) },
    ],
  });

  // ─── 2a. Wide desktop (1440px) baseline: compact card + visible controls + GPU morph ───
  T.syncNotebookVisibility({ immediate: true });
  drainRAF(3, 16);
  assert.equal(T.isWideNotesViewport(), true);
  assert.equal(T.isNotesDrawerMode(), false);
  assert.equal(T.isNotebookExpanded(), false);
  assert.equal(notesPane.classList.contains("is-expanded"), false, label + ": desktop starts compact");
  assert.equal(notesPane.getAttribute("data-expanded"), "false");
  assert.equal(notesPane.hasAttribute("role"), false, label + ": desktop floating card omits dialog role");
  assert.equal(notesPane.hasAttribute("aria-modal"), false);
  assert.equal(npExpBtn.hidden, false, label + ": desktop shows #np-exp-btn");
  assert.equal(npExpBtn.tabIndex, 0);
  assert.equal(npHead.title, "点击空白处切换紧凑或展开", label + ": desktop header exposes blank-space toggle tooltip");
  assert.equal(getEl("#np-threads-more").hidden, false, label + ": desktop compact threads shows +N pill");
  assert.equal(foldTasksMore.inert, true, label + ": desktop compact tasks fold stays inert");
  assert.equal(getEl("#np-plans-list").hidden, false, label + ": desktop compact goals shows 2-row list");
  assert.equal(getEl("#np-plans-tree").hidden, true, label + ": desktop compact goals hides grouped tree");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": desktop compact goals shows +N");
  assert.equal(getEl("#np-files-more").hidden, false, label + ": desktop compact files shows +N");
  assert.equal(getEl("#np-timers-more").hidden, false, label + ": desktop compact timers shows +N");
  assert.equal(foldFilesMore.inert, true);
  assert.equal(foldTimersMore.inert, true);
  assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 3, label + ": desktop compact bookmarks caps at 3 rows");

  // ─── 2a-2. Wide desktop (1440px) expand: opens ALL upper tabs & lower reference sections in one shot, hides all +N pills, keeps manual fold & pure CSS transitions ───
  T.setNotesExpanded(true);
  assert.equal(notesPane.classList.contains("is-np-morph"), false, label + ": desktop expand uses pure CSS without WAAPI card morph");
  assert.equal(notesPane.style.clipPath, "", label + ": pure CSS expand leaves inline clipPath empty");
  drainRAF();
  assert.equal(notesPane.classList.contains("is-expanded"), true, label + ": desktop expanded sets .is-expanded");
  assert.equal(npExpBtn.hidden, false, label + ": desktop expanded keeps header shrink button");
  assert.equal(npExpBtn.getAttribute("aria-pressed"), "true");
  for (const pillSel of ["#np-threads-more", "#np-pins-more", "#np-plans-more", "#np-files-more", "#np-timers-more"]) {
    const p = getEl(pillSel);
    assert.equal(p.hidden, true, label + " desktop-expanded: " + pillSel + " hidden");
    assert.equal(p.tabIndex, -1, label + " desktop-expanded: " + pillSel + " unfocusable");
    assert.equal(p.getAttribute("aria-hidden"), "true", label + " desktop-expanded: " + pillSel + " aria-hidden");
  }
  assert.equal(foldTasksMore.inert, false, label + ": desktop expanded tasks/threads fold accessible");
  assert.equal(npSecPlans.classList.contains("is-ref-open"), true, label + ": desktop expanded opens Goals");
  assert.equal(getEl("#np-plans-list").hidden, true, label + ": desktop expanded hides compact Goals list");
  assert.equal(getEl("#np-plans-tree").hidden, false, label + ": desktop expanded shows full OKR Goals tree");
  assert.equal(npSecFiles.classList.contains("is-ref-open"), true, label + ": desktop expanded opens Files");
  assert.equal(foldFilesMore.inert, false, label + ": desktop expanded extra Files accessible");
  assert.equal(npSecTimers.classList.contains("is-ref-open"), true, label + ": desktop expanded opens Timers");
  assert.equal(foldTimersMore.inert, false, label + ": desktop expanded extra Timers accessible");
  assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 7, label + ": desktop expanded renders all 7 pins grouped");
  assert.ok(getEl("#np-pins-list").innerHTML.includes("np-pin-grp"), label + ": desktop expanded pins grouped by date");
  // Manual heading fold still works in desktop expanded mode; unfolding restores full expanded view without +N
  T.toggleNotebookRefFold("files");
  drainRAF();
  assert.equal(npSecFiles.classList.contains("is-folded"), true, label + ": desktop expanded allows manual Files fold");
  assert.equal(foldFilesMore.inert, true);
  T.toggleNotebookRefFold("files");
  drainRAF();
  assert.equal(npSecFiles.classList.contains("is-folded"), false);
  assert.equal(npSecFiles.classList.contains("is-ref-open"), true);
  assert.equal(foldFilesMore.inert, false);
  assert.equal(getEl("#np-files-more").hidden, true);
  // Collapsing back restores desktop compact truncation & +N pills cleanly via pure CSS transitions
  T.setNotesExpanded(false);
  assert.equal(notesPane.classList.contains("is-np-morph"), false, label + ": desktop collapse uses pure CSS without WAAPI card morph");
  assert.equal(notesPane.classList.contains("is-np-swap"), false, label + ": desktop collapse leaves no legacy .is-np-swap class");
  assert.equal(notesPane.classList.contains("is-np-folding"), false, label + ": desktop collapse leaves no legacy .is-np-folding class");
  drainRAF();
  assert.equal(notesPane.classList.contains("is-expanded"), false, label + ": desktop collapses cleanly back to compact");
  assert.equal(getEl("#np-plans-list").hidden, false);
  assert.equal(getEl("#np-plans-tree").hidden, true);
  assert.equal(getEl("#np-plans-more").hidden, false);
  assert.equal(getEl("#np-files-more").hidden, false);
  assert.equal(getEl("#np-timers-more").hidden, false);
  assert.equal(foldFilesMore.inert, true);
  assert.equal(foldTimersMore.inert, true);
  assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 3, label + ": desktop collapse reverts bookmarks to 3 compact rows");

  // ─── 2b. Drawer mode across narrow desktop (1279px & 1200px), touch 13" iPad (1366px), and mobile (390px) ───
  for (const tc of [
    { name: "narrow-1279", w: 1279, touch: false },
    { name: "narrow-1200", w: 1200, touch: false },
    { name: "ipad-touch-1366", w: 1366, touch: true },
    { name: "mobile-390", w: 390, touch: false },
  ]) {
    coarseTouch = tc.touch;
    ctx.innerWidth = tc.w;
    T.setSidePaneOverlay("threads");
    T.syncNotebookVisibility({ immediate: true });
    drainRAF(3, 16);

    assert.equal(T.isNotesDrawerMode(), true, label + " " + tc.name + ": detected as drawer mode");
    assert.equal(T.isNotebookExpanded(), true, label + " " + tc.name + ": effectively expanded");
    assert.equal(T.getNotesExpanded(), false, label + " " + tc.name + ": desktop notesExpanded stays false");
    assert.equal(notesPane.classList.contains("is-expanded"), true, label + " " + tc.name + ": #notes-pane has .is-expanded");
    assert.equal(notesPane.getAttribute("data-expanded"), "true");
    assert.equal(notesPane.getAttribute("role"), "dialog", label + " " + tc.name + ": open drawer exposes dialog role");
    assert.equal(notesPane.getAttribute("aria-modal"), "true", label + " " + tc.name + ": open drawer exposes aria-modal=true");
    assert.equal(npExpBtn.hidden, true, label + " " + tc.name + ": hides #np-exp-btn");
    assert.equal(npExpBtn.tabIndex, -1);
    assert.equal(npExpBtn.getAttribute("aria-hidden"), "true");
    assert.equal(npHead.title, "", label + " " + tc.name + ": clears desktop toggle tooltip on header");
    assert.equal(npHead.hasAttribute("title"), false);

    // All 6 +N pills hidden & removed from tab order
    for (const pillSel of ["#np-threads-more", "#np-pins-more", "#np-plans-more", "#np-files-more", "#np-timers-more"]) {
      const p = getEl(pillSel);
      assert.equal(p.hidden, true, label + " " + tc.name + ": " + pillSel + " hidden in drawer");
      assert.equal(p.tabIndex, -1, label + " " + tc.name + ": " + pillSel + " unfocusable in drawer");
      assert.equal(p.getAttribute("aria-hidden"), "true", label + " " + tc.name + ": " + pillSel + " aria-hidden in drawer");
    }

    // Upper tabs & lower sections fully expanded (zero truncation, non-inert)
    assert.equal(foldTasksMore.inert, false, label + " " + tc.name + ": extra tasks/threads fold accessible");
    assert.equal(foldTasksMore.getAttribute("aria-hidden"), "false");
    assert.equal(npSecPlans.classList.contains("is-ref-open"), true, label + " " + tc.name + ": Goals expanded");
    assert.equal(getEl("#np-plans-list").hidden, true, label + " " + tc.name + ": compact Goals list hidden");
    assert.equal(getEl("#np-plans-tree").hidden, false, label + " " + tc.name + ": full OKR Goals tree shown");
    assert.equal(npSecFiles.classList.contains("is-ref-open"), true, label + " " + tc.name + ": Files expanded");
    assert.equal(foldFilesMore.inert, false);
    assert.equal(npSecTimers.classList.contains("is-ref-open"), true, label + " " + tc.name + ": Timers expanded");
    assert.equal(foldTimersMore.inert, false);
    assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 7, label + " " + tc.name + ": all 7 pins rendered without 5-row cap");
    assert.ok(getEl("#np-pins-list").innerHTML.includes("np-pin-grp"), label + " " + tc.name + ": pins use date group headers");

    // Switching tabs inside drawer keeps all tabs & lower sections expanded without desktop card morph
    T.switchNotebookTab("pins");
    drainRAF();
    assert.equal(getEl("#np-pins-more").hidden, true, label + " " + tc.name + ": 书签 tab hides +N pill");
    assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 7, label + " " + tc.name + ": 书签 tab renders all 7 bookmarks");
    assert.equal(notesPane.classList.contains("is-np-morph"), false);
    T.switchNotebookTab("threads");
    drainRAF();
    assert.equal(getEl("#np-threads-more").hidden, true, label + " " + tc.name + ": 话题 tab hides +N pill");
    assert.equal(notesPane.classList.contains("is-np-morph"), false);

    // Calling setNotesExpanded(false) or toggleNotebookRefExpand("plans") in drawer mode is a safe no-op
    T.setNotesExpanded(false);
    T.toggleNotebookRefExpand("plans");
    assert.equal(notesPane.classList.contains("is-expanded"), true, label + " " + tc.name + ": cannot collapse drawer via setNotesExpanded");
    assert.equal(getEl("#np-plans-tree").hidden, false, label + " " + tc.name + ": cannot toggle ref compact in drawer");
    assert.equal(T.getRefExpanded().length, 0, label + " " + tc.name + ": desktop notesRefExpanded untouched");

    // Manual per-section fold (clicking section heading chevron) still works cleanly in drawer
    T.toggleNotebookRefFold("plans");
    drainRAF();
    assert.equal(npSecPlans.classList.contains("is-folded"), true, label + " " + tc.name + ": user can still fold Goals section manually");
    assert.equal(getEl("#np-plans-tree").hidden, true);
    T.toggleNotebookRefFold("plans");
    drainRAF();
    assert.equal(npSecPlans.classList.contains("is-folded"), false, label + " " + tc.name + ": unfolding Goals restores full OKR tree");
    assert.equal(getEl("#np-plans-tree").hidden, false);
    assert.equal(getEl("#np-plans-more").hidden, true, label + " " + tc.name + ": +N stays hidden after unfold");
  }

  // ─── 2c. Wide mid-morph -> Narrow drawer -> Back to Wide: clean abort & compact restore ───
  coarseTouch = false;
  fireResize(1440);
  drainRAF(3, 16);
  assert.equal(notesPane.classList.contains("is-expanded"), false, label + ": back on desktop restores compact state");
  assert.equal(npExpBtn.hidden, false, label + ": #np-exp-btn restored on desktop");
  assert.equal(getEl("#np-plans-list").hidden, false, label + ": desktop Goals reverts to 2-row compact list");
  assert.equal(getEl("#np-plans-tree").hidden, true, label + ": desktop Goals hides OKR tree");
  assert.equal(getEl("#np-plans-more").hidden, false, label + ": desktop Goals +N pill restored");
  assert.equal(getEl("#np-files-more").hidden, false, label + ": desktop Files +N pill restored");
  assert.equal(getEl("#np-timers-more").hidden, false, label + ": desktop Timers +N pill restored");
  assert.equal((getEl("#np-pins-list").innerHTML.match(/class="np-pin-row/g) || []).length, 3, label + ": desktop Bookmarks reverts to 3 compact rows");
  assert.equal(notesPane.hasAttribute("role"), false);
  assert.equal(notesPane.hasAttribute("aria-modal"), false);

  // Focus #np-exp-btn and expand desktop card, then shrink to narrow desktop (1100px)
  npExpBtn.focus();
  const blursBefore = npExpBtn._blurCount;
  T.setNotesExpanded(true);
  stepRAF(60);
  assert.equal(notesPane.classList.contains("is-expanded"), true, label + ": desktop expanded before resize");
  fireResize(1100);
  assert.equal(notesPane.style.clipPath, "");
  assert.equal(notesPane.style.height, "");
  assert.equal(npExpBtn.hidden, true, label + ": shrinking to 1100px hides #np-exp-btn");
  assert.equal(npExpBtn._blurCount, blursBefore + 1, label + ": focused #np-exp-btn blurs before hiding");
  drainRAF(3, 16);

  // Open drawer at 1100px, scroll body, then widen back to 1440px -> preserves user's desktop notesExpanded=true
  T.setSidePaneOverlay("notes");
  T.syncNotebookVisibility({ immediate: true });
  drainRAF(3, 16);
  npBody.scrollTop = 180;
  assert.equal(notesPane.getAttribute("role"), "dialog");
  fireResize(1440);
  assert.equal(getEl("#v-calico").classList.contains("no-notes-anim"), true, label + ": widening while open suppresses stray transitions");
  drainRAF(3, 16);
  assert.equal(getEl("#v-calico").classList.contains("no-notes-anim"), false, label + ": no-notes-anim clears cleanly after 2 RAFs");
  assert.equal(T.getNotesExpanded(), true, label + ": desktop user-expanded pref preserved across drawer roundtrip");
  assert.equal(notesPane.classList.contains("is-expanded"), true);
  assert.equal(npExpBtn.hidden, false);
  assert.equal(npExpBtn.getAttribute("aria-pressed"), "true");
  assert.equal(getEl("#np-plans-list").hidden, true, label + ": desktop expanded keeps full OKR Goals tree open");
  assert.equal(getEl("#np-plans-tree").hidden, false);
  assert.equal(getEl("#np-plans-more").hidden, true);
  assert.equal(getEl("#np-files-more").hidden, true);
  assert.equal(getEl("#np-timers-more").hidden, true);
  assert.equal(notesPane.hasAttribute("role"), false);

  // Collapse on desktop, open drawer at 1100px with scrolled body, widen back -> resets scrollTop & restores compact
  T.setNotesExpanded(false);
  drainRAF();
  assert.equal(notesPane.classList.contains("is-expanded"), false);
  fireResize(1100);
  drainRAF(3, 16);
  T.setSidePaneOverlay("pins");
  T.syncNotebookVisibility({ immediate: true });
  drainRAF(3, 16);
  npBody.scrollTop = 240;
  fireResize(1440);
  drainRAF(3, 16);
  assert.equal(notesPane.classList.contains("is-expanded"), false, label + ": compact desktop restored after drawer-open widen");
  assert.equal(npBody.scrollTop, 0, label + ": scrollTop resets cleanly when snapping from drawer back to compact desktop");

  // ─── 2d. Hybrid 13" iPad (1366px, constant width) pointer/hover MQ change syncs drawer <-> card ───
  ctx.innerWidth = 1366;
  coarseTouch = true;
  fireNotesWideMQChange();
  drainRAF(3, 16);
  assert.equal(T.isNotesDrawerMode(), true);
  assert.equal(npExpBtn.hidden, true, label + ": touch MQ flips to drawer mode even at 1366px");
  assert.equal(notesPane.classList.contains("is-expanded"), true);
  coarseTouch = false;
  fireNotesWideMQChange();
  drainRAF(3, 16);
  assert.equal(T.isNotesDrawerMode(), false);
  assert.equal(npExpBtn.hidden, false, label + ": fine pointer MQ restores desktop floating card at 1366px");
  assert.equal(notesPane.classList.contains("is-expanded"), false);
}

{
  const label = "web/app.js", src = appSrc;
  runSuite(label, src);
}
console.log("OK_NOTEBOOK_DRAWER_ALWAYS_EXPANDED");
`
	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook drawer always-expanded test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_DRAWER_ALWAYS_EXPANDED") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
