package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestWebNotebookUXPolishContracts verifies the three targeted Notebook UX
// subtraction & interaction improvements in web/:
//  1. Quiet non-urgent states: only stuck (卡住) and decision-pending (--opt 待拍板)
//     carry semantic danger/attn color; routine running, --check pending, OKR goals
//     (ready/confirm), HTML artifact extensions, standalone workers, and timer focus
//     stay strictly monochrome low-noise.
//  2. Remove surface noise: strip internal prefixes (t:, topic:, task:, w:, worker:)
//     across topic/task/plan/bookmark/worker labels, drop redundant internal borders
//     (including dashed history divider), hide useless counters on active tabs, open
//     reference sections, and bookmark groups, and use outline focus indicators.
//  3. Fused topic direct drawer open: clicking the title/main button on a fused
//     topic+task row opens the right-side thread drawer directly, while step
//     expand/collapse is separated into a sibling .th-task-toggle trigger button
//     with accessible state-neutral aria-label, WCAG target sizes, and in-place
//     zero-rebuild toggling.
func TestWebNotebookUXPolishContracts(t *testing.T) {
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
const threadSrc = bundle.readWebAppThreadJS(rootDir);
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

const ruleBody = (css, sel) => {
  const esc = sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = css.match(new RegExp("(?:^|\\n)" + esc + "\\s*\\{([^}]*)\\}"));
  assert.ok(m, "expected CSS rule for " + sel);
  return m[1];
};

// ─── 1. Static CSS & i18n Contracts ───
{
  const label = "web/app.css", css = cssSrc;
  // Item 1: Quiet non-urgent states (zero --attn on check, OKR ready/confirm, HTML ext, timer focus)
  const checkDot = ruleBody(css, ".th-pop-item.is-pending-check .th-pop-dot.is-attn");
  assert.ok(checkDot.includes("var(--fg-2)") && checkDot.includes("box-shadow: none"), label + ": --check dot retreats to monochrome --fg-2 without halo");
  assert.ok(!css.includes(".th-pop-item.is-pending .np-task-ring .np-ring-fl"), label + ": broad .is-pending amber ring removed");
  assert.ok(css.includes(".th-pop-item .np-task-ring .np-ring-fl { stroke: var(--fg); opacity: .94;"), label + ": tracked task progress ring uses crisp high-contrast monochrome stroke");

  const readyRing = ruleBody(css, ".np-plan-row.is-ready .np-ring .np-ring-fl");
  assert.ok(!readyRing.includes("--attn") && readyRing.includes("var(--fg)"), label + ": OKR ready ring uses monochrome ink");
  assert.ok(
    css.includes(".np-plan-row.is-ready .np-plan-cue,\n.np-plan-row.is-confirm .np-plan-cue { color: var(--fg-2); font-weight: 450; }"),
    label + ": OKR ready/confirm cue uses monochrome --fg-2 without --attn",
  );
  const htmlExt = ruleBody(css, ".np-file-ext.is-html");
  assert.ok(!htmlExt.includes("--attn") && htmlExt.includes("var(--fg-3)"), label + ": HTML artifact extension uses monochrome --fg-3");
  const timerAnim = css.match(/@keyframes np-timer-focus-fade\s*\{[\s\S]*?\}\s*\}/)?.[0] || "";
  assert.ok(timerAnim.length > 0 && !timerAnim.includes("--attn"), label + ": timer focus fade stays monochrome without --attn");

  // Item 2: Remove redundant borders & useless counters, crisp outline focus ring
  const refSecPlus = ruleBody(css, ".np-ref-sec + .np-ref-sec");
  assert.ok(refSecPlus.includes("border-top: 0"), label + ": lower reference sections separate with whitespace instead of extra hairlines");
  const inactiveSec = ruleBody(css, ".np-th-sec-inactive");
  assert.ok(inactiveSec.includes("border-top: 0") && !inactiveSec.includes("dashed"), label + ": history threads section removes dashed border");
  assert.ok(ruleBody(css, ".np-okr-group + .np-okr-group").includes("border-top: 0"), label + ": OKR objective groups remove extra border");
  assert.ok(ruleBody(css, ".np-plan-foot").includes("border-top: 0"), label + ": OKR footer removes extra border");
  assert.ok(css.includes('.np-slash-tab[aria-selected="true"] .np-tab-cnt { display: none; }'), label + ": active slash tab hides redundant count");
  assert.ok(css.includes(".np-ref-sec:not(.is-folded) .np-sec-count { display: none; }"), label + ": open reference sections hide redundant counts");
  const focusRule = ruleBody(css, ".th-pop-item:focus-visible");
  assert.ok(focusRule.includes("outline:") && focusRule.includes("box-shadow: none"), label + ": .th-pop-item:focus-visible uses outline instead of box-shadow");

  // Item 3: Single-action topic rows (zero inline task accordion, chevron, or dual hotzone)
  assert.ok(!css.includes(".th-task-toggle") && !css.includes(".th-task-chev") && !css.includes(".np-task-exp"), label + ": removes inline task accordion & toggle CSS cleanly");
}

for (const key of ['"notes.taskStepsAria"', '"notes.taskStepsExpandTitle"', '"notes.taskStepsCollapseTitle"']) {
  assert.equal(i18nSrc.split(key).length - 1, 2, "i18n.js defines both zh and en for " + key);
}

// Zero colored OS emoji in modified notebook modules
const emojiRe = /[\u{1F300}-\u{1FAFF}\u{2600}-\u{26FF}\u{2700}-\u{27BF}]/u;
for (const rel of [
  "web/css/05-notebook-sidecard.css",
  "web/js/16-notebook.js",
  "web/js/16a-notebook-pins.js",
]) {
  assert.equal(emojiRe.test(fs.readFileSync(path.join(rootDir, rel), "utf8")), false, rel + " must contain zero colored emoji");
}

// ─── 2. Runtime VM Verification (web/app.js) ───
async function runSuite(label, src) {
  const storage = new Map();
  // Today's midday for the page too: entries minutes old never land on yesterday just after midnight.
  const nowMs = new Date().setHours(12, 0, 0, 0);
  class FakeDate extends Date {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
  }
  const openedWorkers = [];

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
    const el = {
      id, tagName, value: "", textContent: "", _innerHTML: "",
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      className: "", title: "", isConnected: true, offsetParent: {},
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 256, offsetHeight: 40,
      dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
      _qs: {}, _qsa: {},
      style: {
        transform: "", opacity: "", transition: "", height: "", maxHeight: "", clipPath: "", width: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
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
      focus() {}, blur() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 256, width: 256, height: 40 }; },
    };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, { value: null, writable: true, enumerable: false, configurable: true });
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
  for (const hid of ["#file-view", "#thread-drawer", "#worker-drawer", "#super-search", "#calico-menu"]) getEl(hid).hidden = true;
  getEl("#notes-pane").classList.add("is-hidden");

  // Track live task card DOM for in-place toggle assertions
  const thListEl = getEl("#calico-threads-list");
  let liveCards = new Map();
  let thListSetCount = 0;
  Object.defineProperty(thListEl, "innerHTML", {
    get() { return thListEl._innerHTML; },
    set(v) {
      thListSetCount++;
      thListEl._innerHTML = String(v ?? "");
      liveCards = new Map();
      const re = /<div class="(th-card[^"]*)" role="listitem" data-np-task-card="([^"]+)" data-np-has-exp="([01])">/g;
      let m;
      while ((m = re.exec(thListEl._innerHTML)) !== null) {
        const [, clsStr, tid, hasExp] = m;
        const card = makeEl("card:" + tid);
        for (const c of clsStr.split(/\s+/)) card.classList.add(c);
        card.dataset.npTaskCard = tid;
        card.dataset.npHasExp = hasExp;
        const toggleBtn = makeEl("toggle:" + tid, "BUTTON");
        toggleBtn.classList.add("th-task-toggle");
        toggleBtn.setAttribute("aria-expanded", card.classList.contains("is-open") ? "true" : "false");
        const exp = makeEl("exp:" + tid);
        exp.inert = !card.classList.contains("is-open");
        exp.setAttribute("aria-hidden", card.classList.contains("is-open") ? "false" : "true");
        card._qs["[data-np-task-toggle]"] = toggleBtn;
        card._qs[".np-task-exp"] = exp;
        card._qs[".np-task-exp-inner"] = makeEl("exp-inner:" + tid);
        liveCards.set(tid, card);
      }
      thListEl._qsa["[data-np-task-card]"] = [...liveCards.values()];
    },
  });
  thListEl.querySelector = (sel) => {
    const cm = /data-np-task-card="([^"]+)"/.exec(sel || "");
    if (cm) return liveCards.get(cm[1].replace(/\\/g, "")) || null;
    return null;
  };
  thListEl.querySelectorAll = (sel) => (sel === "[data-np-task-card]" ? [...liveCards.values()] : []);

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

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    Math, Date: FakeDate, JSON, Set, Map, WeakMap, RegExp, Error, TypeError, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Intl,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} }, HTMLElement: Object, Element: Object, Node: Object,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "nb-ux-polish-uuid" },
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
        if (q.includes("prefers-reduced-motion: reduce")) return true;
        if (q.includes("min-width: 1281px") && q.includes("hover: hover")) return ctx.innerWidth >= 1281;
        if (q.includes("max-width: 1280px")) return ctx.innerWidth <= 1280;
        if (q.includes("max-width: 760px")) return ctx.innerWidth <= 760;
        return false;
      },
      addEventListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => '{"ok":true}' }),
  };
  ctx.window = ctx; ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });

  const marker = "  boot();\n})();";
  const hook = [
    "  openWorkerDrawer = (o) => { globalThis.__openedWorkers.push(o); };",
    "  globalThis.__T = {",
    "    setView: (v) => { view = v; },",
    "    setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "    setSup: (s) => { sup = normSup(s); },",
    "    setNotebookData: (d) => { notebookData = d; },",
    "    syncNotebookVisibility, setNotesExpanded, renderNotebook, renderCalicoThreadsMenu, renderNotebookPins, closeThreadDrawer,",
    "    getActiveThreadRoot: () => activeThreadRoot,",
    "  };",
    "})();",
  ].join("\n");
  ctx.__openedWorkers = openedWorkers;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(src.replace(marker, hook)), ctx, { filename: label });
  vm.runInContext(threadSrc, ctx, { filename: label + ":thread" });
  const T = ctx.__T;
  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");

  const isoAgo = (min) => new Date(nowMs - min * 60000).toISOString();
  const entries = [
    // Topic 1: legacy "t:" prefix in entry topic, fused with task "多端同步重构"
    { id: "e1", role: "user", text: "推进多端同步重构", at: isoAgo(18), topic: "t:多端同步重构" },
    { id: "e2", role: "calico", text: "正在推进阶段 2，顺便确认一下清单", at: isoAgo(15), re: { entry: "e1" }, topic: "t:多端同步重构", check: true },
    // Topic 2: normal running topic with labeled worker (no task)
    { id: "e20", role: "user", text: "跑解析器回归", at: isoAgo(10), topic: "topic:解析器回归" },
    { id: "e21", role: "calico", text: "已派后台任务运行", at: isoAgo(8), re: { entry: "e20" }, topic: "topic:解析器回归" },
  ];
  const workers = [
    { name: "wk-parser", label: "跑边界回归", status: "working", pane_id: "p1", topic: "解析器回归", created_at: isoAgo(9) },
    { name: "wk-adhoc", label: "临时索引扫描", status: "working", pane_id: "p2", created_at: isoAgo(4) },
  ];
  const agents = [
    { pane_id: "p1", name: "wk-parser", status: "working", is_agent: true },
    { pane_id: "p2", name: "wk-adhoc", status: "working", is_agent: true },
  ];
  const pending = [
    { id: "e2", at: isoAgo(15), summary: "顺便确认一下清单", check: true, topic: "t:多端同步重构" },
  ];
  const pinned = [
    { id: "e2", at: isoAgo(15), summary: "t:阶段 2 核对要点", topic: "t:多端同步重构", role: "calico" },
  ];

  T.setState({ agents });
  T.setSup({ router: { status: "idle", alive: true }, entries, workers, pending, pinned });
  T.setNotebookData({
    date: "2026-12-10",
    tasks: [
      {
        id: "tk-sync",
        title: "t:多端同步重构",
        tone: "active",
        phases: [
          { text: "协议定义", status: "done" },
          { text: "增量游标", status: "doing" },
          { text: "双端回归", status: "todo" },
        ],
        progress_done: 1,
        progress_in_progress: 1,
        progress_total: 3,
        file_path: "~/.calico/router/memory/tasks/tk-sync.md",
      },
      {
        id: "tk-solo",
        title: "task:独立离线迁移",
        tone: "idle",
        phases: [{ text: "检查脚本", status: "done" }, { text: "执行迁移", status: "todo" }],
        progress_done: 1,
        progress_in_progress: 0,
        progress_total: 2,
        file_path: "~/.calico/router/memory/tasks/tk-solo.md",
      },
      {
        id: "w:wk-adhoc",
        kind: "ad_hoc",
        ad_hoc: true,
        title: "w:wk-adhoc",
        tone: "active",
        worker: "wk-adhoc",
        workers: [{ name: "wk-adhoc", label: "临时索引扫描", status: "working" }],
      },
    ],
    plans: [{ id: "g1", objective: "topic:O1 体验打磨", title: "t:完成小本本减法", status: "todo", state: "ready", file_path: "~/okr.md" }],
    artifacts: [{ path: "~/preview.html", name: "preview.html", title: "预览页", ext: "html", at: isoAgo(3) }],
    timers: [{ id: "tm1", spec: "daily 09:00", text: "每日巡检", next_run: new Date(nowMs + 3600000).toISOString() }],
  });

  T.syncNotebookVisibility({ immediate: true });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();
  T.setNotesExpanded(true);
  T.renderNotebookPins({ force: true });
  T.setNotesExpanded(false);

  const thHtml = thListEl.innerHTML;
  const parseBtnAttrs = (html) => {
    const ds = {};
    for (const m of html.matchAll(/data-([a-z0-9-]+)="([^"]*)"/g)) {
      ds[m[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = m[2];
    }
    return ds;
  };

  // A) Internal prefixes stripped cleanly across topics, fused tasks, standalone workers, worker sub-row, plans, bookmarks; unlinked standalone task files stay out of Topics list
  assert.ok(!thHtml.includes(">t:"), label + ": rendered topic list contains zero t: prefix");
  assert.ok(!thHtml.includes(">topic:"), label + ": rendered topic list contains zero topic: prefix");
  assert.ok(!thHtml.includes(">task:"), label + ": rendered topic list contains zero task: prefix");
  assert.ok(!thHtml.includes(">w:wk-adhoc<"), label + ": standalone ad-hoc worker strips w: prefix");
  assert.ok(thHtml.includes(">多端同步重构<") && thHtml.includes(">解析器回归<"), label + ": clean titles rendered after prefix stripping");
  assert.ok(!thHtml.includes(">独立离线迁移<"), label + ": unlinked standalone task file omitted from Topics list");
  assert.ok(!thHtml.includes("th-wk-sub"), label + ": conversation rows have no worker sub-buttons");
  assert.ok(!getEl("#np-plans-list").innerHTML.includes(">t:") && getEl("#np-plans-list").innerHTML.includes(">完成小本本减法<"), label + ": plans strip internal prefix");

  // Bookmarks expanded group omits redundant trailing count span & strips t: prefix
  T.setNotesExpanded(true);
  T.renderNotebookPins({ force: true });
  const pinsHtml = getEl("#np-pins-list").innerHTML;
  assert.ok(pinsHtml.includes('<div class="np-pin-grp"><span>今天</span></div>'), label + ": expanded bookmark group omits redundant count span");
  assert.ok(!pinsHtml.includes(">t:") && pinsHtml.includes(">阶段 2 核对要点<"), label + ": bookmark summary strips t: prefix");
  T.setNotesExpanded(false);

  // B) Quiet non-urgent states: --check fused topic uses unified leading gray dot (not amber ring), standalone running worker omits noisy 在跑 cue
  const fusedCard = thHtml.split('<div class="th-card').slice(1).find((c) => c.includes('data-np-task="tk-sync"')) || "";
  assert.ok(fusedCard.length > 0, label + ": t:多端同步重构 fused cleanly with task tk-sync");
  assert.ok(fusedCard.includes('class="th-pop-dot is-attn"') && fusedCard.includes("is-pending-check") && !fusedCard.includes("np-task-ring"), label + ": --check fused topic keeps unified monochrome dot on left");
  // C) Single whole-row action = open topic + read-only 1/3 progress badge (zero accordion / toggle / chevron)
  const fusedMainBtn = (fusedCard.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/) || [""])[0];
  assert.ok(fusedMainBtn.includes('data-th-pick="e1"') && !fusedMainBtn.includes("data-np-task-toggle"), label + ": fused main button has data-th-pick and NO data-np-task-toggle");
  assert.ok(fusedMainBtn.includes('class="th-pop-cue is-stat"') && fusedMainBtn.includes(">1/3<"), label + ": fused topic displays pure read-only 1/3 badge");
  assert.ok(!fusedCard.includes("th-task-toggle") && !fusedCard.includes("th-task-chev") && !fusedCard.includes("np-task-exp"), label + ": fused topic renders zero accordion, toggle button, or chevron");

  // Click fused topic row -> directly opens right-side thread drawer on e1!
  const fakeMain = makeEl("fused-main", "BUTTON");
  fakeMain.dataset = parseBtnAttrs(fusedMainBtn);
  fakeMain.closest = (sel) => (sel === "[data-th-pick]" ? fakeMain : null);
  thListEl.dispatch("click", { target: fakeMain });
  assert.equal(T.getActiveThreadRoot(), "e1", label + ": clicking fused topic row directly opens thread drawer e1");
  T.closeThreadDrawer({ immediate: true });
}

(async () => {
  await runSuite("web/app.js", appSrc);
  console.log("OK_NOTEBOOK_UX_POLISH_CONTRACTS");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook UX polish contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK_NOTEBOOK_UX_POLISH_CONTRACTS") {
		t.Fatalf("unexpected output: %s", string(out))
	}
}
