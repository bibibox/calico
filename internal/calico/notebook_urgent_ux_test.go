package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWebNotebookUrgentSortAndJumpContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)

	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const rootDir = process.argv[1];
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const webCss = bundle.readWebAppCSS(rootDir);
const webThreadSrc = bundle.readWebAppThreadJS(rootDir);

// ── 1) CSS frameless aesthetic, restrained red/amber dots, colorless active/idle, forced-colors & pulse ──
{
  const label = "web/app.css", css = webCss;
  const ruleOf = (sel) => {
    const esc = sel.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const m = css.match(new RegExp("(?:^|\\n)" + esc + "\\s*\\{([^}]*)\\}"));
    assert.ok(m, label + ": expected CSS rule for " + sel);
    return m[1];
  };

  assert.ok(ruleOf(".th-pop-dot.is-stuck").includes("var(--danger)"), label + ": .th-pop-dot.is-stuck uses restrained --danger");
  assert.ok(ruleOf(".np-dot.is-stuck").includes("var(--danger)"), label + ": .np-dot.is-stuck uses restrained --danger");
  assert.ok(ruleOf(".np-dot.is-attn").includes("var(--attn)"), label + ": .np-dot.is-attn uses restrained --attn");
  assert.ok(ruleOf(".th-pop-dot.is-attn").includes("var(--attn)"), label + ": .th-pop-dot.is-attn uses restrained --attn");

  // Active (in-progress) and idle dots stay strictly colorless monochrome
  for (const sel of [".th-pop-dot", ".np-dot", ".th-pop-dot.is-idle", ".np-dot.is-idle"]) {
    const body = ruleOf(sel);
    assert.ok(!body.includes("--attn") && !body.includes("--danger") && !body.includes("--ok"),
      label + ": " + sel + " must remain colorless monochrome: " + body);
  }

  // Frameless micro-cues: zero pill borders or colored chip fills
  const thCue = ruleOf(".th-pop-cue");
  assert.ok(thCue.includes("border: 0") && thCue.includes("background: transparent"),
    label + ": .th-pop-cue must stay frameless without pill box: " + thCue);
  const optCue = ruleOf(".th-pop-cue.is-opt");
  assert.ok(optCue.includes("var(--attn)") && !optCue.includes("background:") && !optCue.includes("border:"),
    label + ": .th-pop-cue.is-opt must not add colored background or border box: " + optCue);
  const stuckCue = ruleOf(".th-pop-cue.is-stuck");
  assert.ok(stuckCue.includes("var(--danger)") && !stuckCue.includes("background:") && !stuckCue.includes("border:"),
    label + ": .th-pop-cue.is-stuck must stay frameless: " + stuckCue);
  assert.ok(ruleOf(".np-item-cue.is-stuck").includes("var(--danger)"), label + ": .np-item-cue.is-stuck uses --danger");
  assert.ok(ruleOf(".np-item-cue.is-opt").includes("var(--attn)"), label + ": .np-item-cue.is-opt uses --attn");

  // Restrained highlight pulses for thread drawer & main chat stuck fallback
  assert.ok(css.includes(".td-node.is-focused.is-focus-attn::after"), label + ": thread drawer amber focus pulse");
  assert.ok(css.includes(".td-node.is-focused.is-focus-stuck::after"), label + ": thread drawer red focus pulse");
  assert.ok(css.includes("#v-calico :is(.msg, .event).flash.is-flash-stuck::before"), label + ": main chat red stuck pulse");
  assert.ok(/@media\s*\(forced-colors:\s*active\)\s*\{[\s\S]*?\.th-pop-dot\.is-stuck[\s\S]*?\.np-dot\.is-idle/.test(css),
    label + ": forced-colors must handle stuck dots and hollow idle rings");
}

for (const key of ['"notes.stuckCue"', '"notes.stuckPrefix"', '"notes.btnStuckCountAria"']) {
  const hits = i18nSrc.split(key).length - 1;
  assert.equal(hits, 2, "i18n.js must define zh and en entries for " + key);
}

// ── 2) Runtime VM harness ──
function createHarness(label, appSrc) {
  let nowMs = 200000;
  let timerSeq = 0;
  const timers = new Map();
  const storage = new Map();
  const fetchCalls = [];
  let fetchHandler = async () => ({ ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" });

  function makeClassList() {
    const set = new Set();
    return {
      add: (...cs) => { for (const c of cs) if (c) set.add(c); },
      remove: (...cs) => { for (const c of cs) set.delete(c); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function makeEl(tag = "DIV", id = "") {
    const attrs = new Map();
    const listeners = new Map();
    if (id) attrs.set("id", id);
    const el = {
      nodeType: 1,
      tagName: String(tag).toUpperCase(),
      id,
      hidden: false,
      disabled: false,
      open: false,
      value: "",
      textContent: "",
      _innerHTML: "",
      className: "",
      title: "",
      dataset: {},
      classList: makeClassList(),
      children: [],
      scrollTop: 0,
      scrollHeight: 900,
      clientHeight: 600,
      clientWidth: 900,
      offsetWidth: 320,
      offsetHeight: 600,
      offsetParent: {},
      isConnected: true,
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      _qs: {},
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener() {},
      dispatch(type, ev = {}) {
        const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      querySelector(sel) {
        if (sel === "dialog[open]") return null;
        if (!el._qs[sel]) el._qs[sel] = makeEl("DIV");
        return el._qs[sel];
      },
      querySelectorAll() { return []; },
      closest() { return null; },
      contains() { return false; },
      appendChild(c) { el.children.push(c); return c; },
      append(...cs) { for (const c of cs) el.appendChild(c); },
      insertBefore(c) { return el.appendChild(c); },
      removeChild(c) { return c; },
      replaceChildren(...cs) { el.children = [...cs]; },
      remove() {},
      focus() {},
      blur() {},
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; return Promise.resolve(); },
      getBoundingClientRect() { return { top: 0, left: 0, right: el.clientWidth || 900, bottom: el.clientHeight || 600, width: el.clientWidth || 900, height: el.clientHeight || 600 }; },
    };
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
    });
    el[Symbol.for("nodejs.util.inspect.custom")] = () => "<El " + tag + "#" + id + ">";
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel.includes("input") ? "TEXTAREA" : "DIV", sel.startsWith("#") ? sel.slice(1) : "");
      el.parentElement = makeEl("DIV", sel + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl("BUTTON");
    f._qs[".files"] = makeEl("DIV");
    f._qs[".attach"] = makeEl("BUTTON");
    f._qs['input[type="file"]'] = makeEl("INPUT");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#worker-drawer").hidden = true;

  // Dynamic #td-list nodes & #super-thread message nodes so focusNodeInDrawer and jumpToEntry can inspect live classes.
  const tdListEl = getEl("#td-list");
  let tdNodes = new Map();
  const rebuildTdNodes = (html) => {
    tdNodes = new Map();
    const re = /data-td-id="([^"]+)"/g;
    let m;
    let y = 0;
    while ((m = re.exec(html)) !== null) {
      const id = m[1];
      if (tdNodes.has(id)) continue;
      const n = makeEl("DIV", "td:" + id);
      n.dataset.tdId = id;
      const ny = y;
      n.getBoundingClientRect = () => ({ top: ny, bottom: ny + 80, left: 0, right: 400, width: 400, height: 80 });
      tdNodes.set(id, n);
      y += 90;
    }
  };
  Object.defineProperty(tdListEl, "innerHTML", {
    get() { return tdListEl._innerHTML; },
    set(v) { tdListEl._innerHTML = String(v ?? ""); rebuildTdNodes(tdListEl._innerHTML); },
  });
  tdListEl.querySelector = (sel) => {
    const m = /data-td-id="([^"]+)"/.exec(sel || "");
    if (m) return tdNodes.get(m[1].replace(/\\/g, "")) || null;
    return null;
  };
  tdListEl.querySelectorAll = (sel) => {
    if (sel && sel.includes("is-focused")) return [...tdNodes.values()].filter((n) => n.classList.contains("is-focused"));
    return [...tdNodes.values()];
  };

  const superThreadEl = getEl("#super-thread");
  let msgNodes = new Map();
  const rebuildMsgNodes = (html) => {
    msgNodes = new Map();
    const re = /data-id="([^"]+)"/g;
    let m;
    let y = 20;
    while ((m = re.exec(html)) !== null) {
      const id = m[1];
      if (msgNodes.has(id)) continue;
      const n = makeEl("DIV", "msg:" + id);
      n.dataset.id = id;
      const ny = y;
      n.getBoundingClientRect = () => ({ top: ny - superThreadEl.parentElement.scrollTop, bottom: ny + 80 - superThreadEl.parentElement.scrollTop, left: 0, right: 760, width: 760, height: 80 });
      msgNodes.set(id, n);
      y += 96;
    }
    superThreadEl.parentElement.scrollHeight = Math.max(600, y + 40);
  };
  Object.defineProperty(superThreadEl, "innerHTML", {
    get() { return superThreadEl._innerHTML; },
    set(v) { superThreadEl._innerHTML = String(v ?? ""); rebuildMsgNodes(superThreadEl._innerHTML); },
  });

  const doc = {
    documentElement: makeEl("HTML"),
    body: makeEl("BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag),
    createDocumentFragment: () => makeEl("DIV"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (sel === "#v-calico .flash") {
        for (const n of msgNodes.values()) if (n.classList.contains("flash")) return n;
        return null;
      }
      const dm = /data-id="([^"]+)"/.exec(sel || "");
      if (dm) return msgNodes.get(dm[1].replace(/\\/g, "")) || null;
      return getEl(sel);
    },
    querySelectorAll: (sel) => {
      if (sel && sel.includes("flash")) return [...msgNodes.values()].filter((n) => n.classList.contains("flash") || n.classList.contains("is-flash-stuck"));
      return [];
    },
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(nowMs); return 0; },
    cancelAnimationFrame() {},
    setTimeout: (fn, ms = 0) => { const id = ++timerSeq; timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async (url, init) => { fetchCalls.push(String(url || "")); return fetchHandler(url, init); },
    URL, URLSearchParams, Date, Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error,
    TypeError, Uint8Array, Intl,
    performance: { now: () => nowMs },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => true },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });

  const hook = [
    "window.__nbUrgent = {",
    "  setView: (v) => { view = v; },",
    "  setState: (st) => { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, st); state = mergedState(); },",
    "  setSup: (s) => { sup = normSup(s); dismissedLocal.clear(); pickedReplyOpts.clear(); pendingSays.length = 0; },",
    "  setNotebookData: (d) => { notebookData = d; },",
    "  renderSuper: (o) => renderSuper(o),",
    "  renderNotebook: () => renderNotebook(),",
    "  renderCalicoThreadsMenu: (i, e) => renderCalicoThreadsMenu(i, e),",
    "  syncNotebookVisibility: (o) => syncNotebookVisibility(o),",
    "  switchNotebookTab: (t) => switchNotebookTab(t),",
    "  openNotesOverlay: (t) => { sidePaneOverlay = t; syncNotebookVisibility({ immediate: true }); },",
    "  closeThreadDrawer: (o) => closeThreadDrawer(o),",
    "  closeWorkerDrawer: (o) => closeWorkerDrawer(o),",
    "  getActiveThreadRoot: () => activeThreadRoot,",
    "  getActiveWorkerKey: () => activeWorkerKey,",
    "  getNotesOpen: () => notesOpen,",
    "  dismissPending: (id) => dismissPending(id),",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": expected IIFE closing");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.slice(0, idx) + hook + appSrc.slice(idx)), ctx, { filename: label });
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

  const parseBtnAttrs = (html) => {
    const ds = {};
    for (const m of html.matchAll(/data-([a-z0-9-]+)="([^"]*)"/g)) {
      const camel = m[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      ds[camel] = m[2];
    }
    return ds;
  };
  const clickThreadRow = (rootId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const rows = html.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
    const hit = rows.find((r) => r.includes('data-th-pick="' + rootId + '"'));
    assert.ok(hit, label + ": thread row " + rootId + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => (sel && sel.includes("data-th-pick") ? fakeBtn : null);
    getEl("#calico-threads-list").dispatch("click", { target: fakeBtn });
  };
  const clickTaskRow = (taskId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const rows = html.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
    const hit = rows.find((r) => r.includes('data-np-task="' + taskId + '"'));
    assert.ok(hit, label + ": fused task row " + taskId + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => {
      if (sel === "[data-np-task-toggle]" && fakeBtn.dataset.npTaskToggle) return fakeBtn;
      if (sel === "[data-th-pick]" && fakeBtn.dataset.thPick !== undefined) return fakeBtn;
      if (sel === "[data-np-task]" && fakeBtn.dataset.npTask) return fakeBtn;
      return null;
    };
    getEl("#calico-threads-list").dispatch("click", { target: fakeBtn });
  };
  const clickTaskToggle = (taskId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const btns = html.match(/<button[^>]*data-np-task-toggle="[^"]*"[\s\S]*?<\/button>/g) || [];
    const hit = btns.find((r) => r.includes('data-np-task-toggle="' + taskId + '"'));
    assert.ok(hit, label + ": task toggle button for " + taskId + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => (sel === "[data-np-task-toggle]" || sel === "[data-np-task]" ? fakeBtn : null);
    getEl("#calico-threads-list").dispatch("click", { target: fakeBtn });
  };
  const clickTaskContinue = (rootId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const btns = html.match(/<button[^>]*data-th-continue="[^"]*"[\s\S]*?<\/button>/g) || [];
    const hit = btns.find((r) => r.includes('data-th-continue="' + rootId + '"'));
    assert.ok(hit, label + ": fused task continue link for " + rootId + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => (sel === "[data-th-continue]" ? fakeBtn : null);
    getEl("#calico-threads-list").dispatch("click", { target: fakeBtn });
  };
  const clickTaskJump = (taskId) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const btns = html.match(/<button[^>]*data-np-task-jump="[^"]*"[\s\S]*?<\/button>/g) || [];
    const hit = btns.find((r) => r.includes('data-np-task-jump="' + taskId + '"'));
    assert.ok(hit, label + ": task jump link for " + taskId + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => (sel === "[data-np-task-jump]" ? fakeBtn : null);
    getEl("#notes-pane").dispatch("click", { target: fakeBtn });
  };
  const clickTaskWorker = (workerName) => {
    const html = getEl("#calico-threads-list").innerHTML;
    const btns = html.match(/<button[^>]*data-np-task-worker="[^"]*"[\s\S]*?<\/button>/g) || [];
    const hit = btns.find((r) => r.includes('data-np-task-worker="' + workerName + '"'));
    assert.ok(hit, label + ": task worker link " + workerName + " not found");
    const fakeBtn = makeEl("BUTTON");
    fakeBtn.dataset = parseBtnAttrs(hit);
    fakeBtn.closest = (sel) => (sel === "[data-np-task-worker]" ? fakeBtn : null);
    getEl("#notes-pane").dispatch("click", { target: fakeBtn });
  };

  return {
    T: ctx.window.__nbUrgent,
    ctx, getEl, fetchCalls,
    setFetchHandler: (fn) => { fetchHandler = fn; },
    getTdNode: (id) => tdNodes.get(id) || null,
    getMsgNode: (id) => msgNodes.get(id) || null,
    clickThreadRow, clickTaskRow, clickTaskToggle, clickTaskContinue, clickTaskJump, clickTaskWorker,
    threadRows: () => getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [],
    taskRows: () => (getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || []).filter((h) => h.includes('data-np-task="')),
  };
}

async function runSuite(label, appSrc) {
  const H = createHarness(label, appSrc);
  const { T, ctx, getEl } = H;
  const now = Date.now();
  const ts = (minAgo) => new Date(now - minAgo * 60000).toISOString();

  // ── 3) Tab 1 (话题): Red stuck > Amber pending > Colorless running > Colorless history ──
  const entries = [
    // Oldest (-30m) topic with a BLOCKED worker -> MUST pin at #1 (red dot + 卡住)!
    { id: "e10", role: "user", text: "修复构建流水线", at: ts(35), topic: "构建流水线" },
    { id: "e11", role: "calico", text: "wk-stuck 在权限审批处卡住了，需要确认。", at: ts(32), re: { entry: "e10" }, topic: "构建流水线", worker: "wk-stuck" },
    { id: "e12", role: "calico", text: "另外补充了日志路径。", at: ts(30), re: { entry: "e11" }, topic: "构建流水线" },

    // Newer (-20m) topic with an ERROR worker -> MUST also pin in Tier 0 (red dot + 卡住)!
    { id: "e20", role: "user", text: "压测集群扩容", at: ts(25), topic: "压测扩容" },
    { id: "e21", role: "calico", text: "wk-err 退出报错，等待排查。", at: ts(20), re: { entry: "e20" }, topic: "压测扩容", worker: "wk-err" },

    // Newer (-12m) topic with --opt NOT being the latest entry -> Tier 1 (amber dot + 待拍板), focus target = e31!
    { id: "e30", role: "user", text: "灰度切版评审", at: ts(18), topic: "灰度切版" },
    { id: "e31", role: "calico", text: "今晚切 10% 还是 20%？", at: ts(15), re: { entry: "e30" }, topic: "灰度切版", options: ["10%", "20%"] },
    { id: "e32", role: "calico", text: "附上回归报告供参考。", at: ts(12), re: { entry: "e31" }, topic: "灰度切版" },

    // Standalone untagged 1-msg pending entry (-10m) with NO owning topic -> Tier 1, clicking falls back to main chat!
    { id: "e40", role: "calico", text: "临时确认：测试账号要重置密码吗？", at: ts(10), options: ["重置", "保留"] },

    // Newest (-3m) normal running worker topic -> Tier 3 (colorless solid dot, NO cue!)
    { id: "e50", role: "user", text: "索引性能分析", at: ts(6), topic: "索引分析" },
    { id: "e51", role: "calico", text: "已派 wk-run 跑基准测试。", at: ts(3), re: { entry: "e50" }, topic: "索引分析" },

    // Newest (-1m) settled history topic -> Tier 4 (colorless hollow ring, NO cue!)
    { id: "e60", role: "user", text: "看下旧周报", at: ts(4), topic: "旧周报归档" },
    { id: "e61", role: "calico", text: "已归档完毕。", at: ts(2), re: { entry: "e60" }, topic: "旧周报归档" },
    { id: "e62", role: "user", text: "好的谢谢", at: ts(1), re: { entry: "e61" }, topic: "旧周报归档" },

    // Standalone blocked event for a worker with NO topic (for Tab 2 main-chat fallback test)
    { id: "e70", role: "event", tone: "blocked", ref: "wk-orphan", text: "wk-orphan 等待终端确认", at: ts(8) },
  ];
  const workers = [
    { name: "wk-stuck", kind: "codex", status: "blocked", pane_id: "p-stuck", topic: "构建流水线", created_at: ts(35) },
    { name: "wk-err", kind: "codex", status: "error", pane_id: "p-err", topic: "压测扩容", created_at: ts(25) },
    { name: "wk-run", kind: "codex", status: "working", pane_id: "p-run", topic: "索引分析", created_at: ts(6) },
    { name: "wk-orphan", kind: "codex", status: "blocked", pane_id: "p-orphan", created_at: ts(9) },
  ];
  const agents = [
    { pane_id: "p-stuck", name: "wk-stuck", kind: "codex", status: "blocked", is_agent: true },
    { pane_id: "p-err", name: "wk-err", kind: "codex", status: "error", is_agent: true },
    { pane_id: "p-run", name: "wk-run", kind: "codex", status: "working", is_agent: true },
    { pane_id: "p-orphan", name: "wk-orphan", kind: "codex", status: "blocked", is_agent: true },
  ];
  const pending = [
    { id: "e31", at: ts(15), summary: "今晚切 10% 还是 20%？", options: ["10%", "20%"], topic: "灰度切版" },
    { id: "e40", at: ts(10), summary: "临时确认：测试账号要重置密码吗？", options: ["重置", "保留"] },
  ];

  ctx.window.CalicoI18n.setLang("zh");
  T.setView("calico");
  T.setState({ agents });
  T.setSup({ router: { status: "idle", alive: true }, entries, workers, pending });
  T.syncNotebookVisibility({ immediate: true });
  T.renderSuper({ force: true });

  const thRows = H.threadRows();
  const thOrder = thRows.map((h) => (h.match(/data-th-pick="([^"]+)"/) || [])[1]);
  assert.deepEqual(
    thOrder,
    ["e20", "e10", "e40", "e30", "e50", "e60"],
    label + ": Tab 1 must sort stuck red (e20 -20m, e10 -30m) > pending amber (e40 -10m, e30 -12m) > running colorless (e50 -3m) > history (e60 -1m); got " + JSON.stringify(thOrder),
  );

  const thRowOf = (id) => thRows.find((h) => h.includes('data-th-pick="' + id + '"')) || "";
  assert.ok(
    thRowOf("e10").includes('class="th-pop-dot is-stuck"') &&
    thRowOf("e10").includes('class="th-pop-cue is-stuck"') &&
    thRowOf("e10").includes(">卡住<") &&
    thRowOf("e10").includes('data-th-focus="e11"'),
    label + ": stuck topic row renders red dot, 卡住 cue, and targets stuck worker message e11 (not later e12): " + thRowOf("e10"),
  );
  assert.ok(
    thRowOf("e30").includes('class="th-pop-dot is-attn"') &&
    thRowOf("e30").includes('class="th-pop-cue is-opt"') &&
    thRowOf("e30").includes(">待拍板<") &&
    thRowOf("e30").includes('data-th-focus="e31"'),
    label + ": pending topic row renders amber dot, 待拍板 cue, and targets exact --opt entry e31 (not later e32): " + thRowOf("e30"),
  );
  assert.ok(
    thRowOf("e40").includes('data-th-focus="e40"'),
    label + ": standalone untagged pending item focuses its own message: " + thRowOf("e40"),
  );
  assert.ok(
    thRowOf("e50").includes('class="th-pop-dot is-worker"') && !thRowOf("e50").includes("th-pop-cue"),
    label + ": running topic uses lively monochrome worker spinner without colored dot or cue: " + thRowOf("e50"),
  );
  assert.ok(
    thRowOf("e60").includes('class="th-pop-dot is-idle"') && !thRowOf("e60").includes("th-pop-cue"),
    label + ": history topic stays colorless hollow ring without cue: " + thRowOf("e60"),
  );
  assert.equal(getEl("#open-notes-dot").classList.contains("is-stuck"), true, label + ": collapsed notebook dot turns red when stuck > 0");
  assert.equal(getEl("#calico-threads-dot").classList.contains("is-stuck"), true, label + ": 话题 tab dot turns red when stuck > 0");
  assert.ok(getEl("#open-notes-btn").getAttribute("aria-label").includes("卡住"), label + ": collapsed button aria-label surfaces stuck state");

  // ── 4) Topic rows open the drawer and highlight the actionable message ──
  // 4a) Pending topic -> opens thread drawer at exact --opt entry e31 with amber focus pulse
  H.clickThreadRow("e30");
  assert.equal(T.getActiveThreadRoot(), "e30", label + ": clicking pending topic opens its thread drawer");
  const tdE31 = H.getTdNode("e31");
  assert.ok(tdE31 && tdE31.classList.contains("is-focused") && tdE31.classList.contains("is-focus-attn"),
    label + ": thread drawer focuses & amber-pulses exact --opt entry e31");
  T.closeThreadDrawer({ immediate: true });

  // 4b) Stuck topic -> opens thread drawer at stuck worker message e11 with red focus pulse
  H.clickThreadRow("e10");
  assert.equal(T.getActiveThreadRoot(), "e10", label + ": clicking stuck topic opens its thread drawer");
  const tdE11 = H.getTdNode("e11");
  assert.ok(tdE11 && tdE11.classList.contains("is-focused") && tdE11.classList.contains("is-focus-stuck"),
    label + ": thread drawer focuses & red-pulses stuck worker message e11");
  T.closeThreadDrawer({ immediate: true });

  // 4c) Standalone pending item opens the same drawer on mobile.
  ctx.innerWidth = 390;
  T.openNotesOverlay("threads");
  assert.equal(T.getNotesOpen(), true, label + ": mobile notebook sheet opened");
  H.clickThreadRow("e40");
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(T.getActiveThreadRoot(), "e40", label + ": standalone pending row opens its one-message conversation");
  assert.equal(T.getNotesOpen(), false, label + ": mobile notebook sheet closes when its conversation opens");
  const tdE40 = H.getTdNode("e40");
  assert.ok(tdE40?.classList.contains("is-focus-attn"), label + ": drawer focuses the standalone decision");
  T.closeThreadDrawer({ immediate: true });

  // ── 5) Cross-day tasks fused into 话题: Red stuck > Amber pending > Colorless active > Colorless idle + click routing ──
  ctx.innerWidth = 1440;
  T.syncNotebookVisibility({ immediate: true });
  T.setNotebookData({
    date: "2026-12-04",
    tasks: [
      { id: "tk-idle", title: "空闲排期任务", note: "排在后面", tone: "idle", file_path: "~/idle.md" },
      { id: "tk-run", title: "正常推进任务", note: "跑基准中", tone: "active", entry_id: "e51", worker: "wk-run", file_path: "~/run.md", progress_done: 1, progress_total: 2 },
      { id: "tk-opt-topic", title: "灰度切版", note: "待拍板 10%/20%", tone: "attn", entry_id: "e31", worker: "wk-run", file_path: "~/gray.md", progress_done: 2, progress_total: 3 },
      { id: "tk-opt-solo", title: "临时账号确认", note: "无归属话题", tone: "attn", entry_id: "e40", file_path: "~/solo.md" },
      { id: "tk-stuck-topic", title: "构建流水线", note: "权限审批", tone: "active", worker: "wk-stuck", file_path: "~/build.md", progress_done: 1, progress_total: 3 },
      { id: "tk-stuck-solo", title: "孤立卡住任务", note: "终端卡住", tone: "active", worker: "wk-orphan", file_path: "~/orphan.md" },
    ],
    artifacts: [],
    timers: [],
  });
  T.renderNotebook();
  T.renderCalicoThreadsMenu();

  const tkRows = H.taskRows();
  const tkOrder = tkRows.map((h) => (h.match(/data-np-task="([^"]+)"/) || [])[1]);
  assert.deepEqual(
    tkOrder,
    ["tk-stuck-topic", "tk-opt-topic", "tk-run"],
    label + ": topic-linked tasks sort stuck (red) > attn (amber) > active (colorless) while unlinked standalone tasks stay out of Topics; got " + JSON.stringify(tkOrder),
  );
  const tkRowOf = (id) => tkRows.find((h) => h.includes('data-np-task="' + id + '"')) || "";
  assert.ok(
    tkRowOf("tk-stuck-topic").includes('class="th-pop-dot is-stuck"') &&
    tkRowOf("tk-stuck-topic").includes('class="th-pop-cue is-stuck"') &&
    tkRowOf("tk-stuck-topic").includes('data-th-pick="e10"') &&
    tkRowOf("tk-stuck-topic").includes('data-th-focus="e11"'),
    label + ": live blocked worker elevates fused task to red stuck & binds topic e10/e11: " + tkRowOf("tk-stuck-topic"),
  );
  assert.ok(
    tkRowOf("tk-opt-topic").includes('class="th-pop-dot is-attn"') &&
    tkRowOf("tk-opt-topic").includes('class="th-pop-cue is-opt"') &&
    tkRowOf("tk-opt-topic").includes('data-th-pick="e30"') &&
    tkRowOf("tk-opt-topic").includes('data-th-focus="e31"'),
    label + ": pending fused task binds amber dot + owning topic e30/e31: " + tkRowOf("tk-opt-topic"),
  );
  const qualityProgress = ">1/2<";
  assert.ok(
    tkRowOf("tk-run").includes('np-task-compact-dot is-worker"') && tkRowOf("tk-run").includes("np-task-ring") && tkRowOf("tk-run").includes(qualityProgress),
    label + ": active fused task renders task progress ring with compact worker dot and read-only progress cue: " + tkRowOf("tk-run"),
  );
  assert.equal(tkRowOf("tk-idle"), "", label + ": unlinked standalone idle task file is omitted from Topics");
  assert.equal(tkRowOf("tk-stuck-solo"), "", label + ": unlinked standalone task file without topic is omitted from Topics");
  assert.equal(getEl("#calico-threads-list").innerHTML.includes("th-task-toggle") || getEl("#calico-threads-list").innerHTML.includes("np-task-exp"), false, label + ": Topics list emits zero inline accordion or toggle buttons");

  // 5a) Clicking fused pending topic row opens thread drawer directly at e31 (NOT hijacked by worker drawer)
  H.clickTaskRow("tk-opt-topic");
  assert.equal(T.getActiveThreadRoot(), "e30", label + ": clicking fused pending topic row directly opens thread drawer e30");
  assert.equal(Boolean(T.getActiveWorkerKey()), false, label + ": clicking fused pending topic must NOT hijack into worker drawer");
  const tdTaskE31Direct = H.getTdNode("e31");
  assert.ok(Boolean(tdTaskE31Direct && tdTaskE31Direct.classList.contains("is-focused") && tdTaskE31Direct.classList.contains("is-focus-attn")),
    label + ": clicking fused pending topic focuses & amber-pulses e31 inside topic");
  T.closeThreadDrawer({ immediate: true });

  // 5b) Normal non-urgent active fused topic opens thread drawer on whole-row click
  ctx.innerWidth = 1440;
  T.syncNotebookVisibility({ immediate: true });
  H.clickTaskRow("tk-run");
  assert.equal(T.getActiveThreadRoot(), "e50", label + ": clicking normal active fused topic row directly opens thread drawer e50");
  assert.equal(Boolean(T.getActiveWorkerKey()), false, label + ": clicking normal active fused topic must NOT hijack into worker drawer");
  T.closeThreadDrawer({ immediate: true });

  // ── 6) Far off-window pending entry in split-boundary topic fetches the topic into the drawer ──
  H.setFetchHandler(async (url) => {
    if (String(url) === "/api/super/topics/view?entry=e901") {
      const payload = {
        topic: { root_id: "e900", latest_id: "e950", topic: "远端待拍板话题", total_count: 3, entry_ids: ["e900", "e901", "e950"], parent_ids: { e901: "e900", e950: "e900" } },
        entries: [
          { id: "e900", role: "user", text: "远端历史话题起点", at: ts(120), topic: "远端待拍板话题" },
          { id: "e901", role: "calico", text: "远端待拍板方案 A 还是 B？", at: ts(115), re: { entry: "e900" }, topic: "远端待拍板话题", options: ["方案 A", "方案 B"] },
        ],
      };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => payload, text: async () => JSON.stringify(payload) };
    }
    return { ok: false, status: 404, headers: { get: () => "application/json" }, json: async () => ({}), text: async () => "{}" };
  });
  T.setState({ agents: [] });
  T.setSup({
    router: { status: "idle", alive: true },
    earlier: true,
    entries: [
      { id: "e950", role: "calico", text: "远端话题最新跟进说明。", at: ts(5), re: { entry: "e900", who: "你", text: "远端历史话题起点" }, topic: "远端待拍板话题" },
    ],
    topics: [
      { root_id: "e900", latest_id: "e950", latest_at: ts(5), latest_role: "calico", topic: "远端待拍板话题", title: "远端待拍板话题", total_count: 3, reply_count: 2, entry_ids: ["e900", "e901", "e950"], pending_ids: ["e901"], pending_kind: "opt" },
    ],
    workers: [],
    pending: [
      { id: "e901", at: ts(115), summary: "远端待拍板方案 A 还是 B？", options: ["方案 A", "方案 B"], topic: "远端待拍板话题" },
    ],
  });
  T.switchNotebookTab("threads");
  T.renderSuper({ force: true });
  H.clickThreadRow("e900");
  await new Promise((r) => setTimeout(r, 0));
  assert.ok(H.fetchCalls.some((u) => u === "/api/super/topics/view?entry=e901"),
    label + ": split-boundary topic targets e901; requests: " + JSON.stringify(H.fetchCalls));
  const tdFar = H.getTdNode("e901");
  assert.ok(tdFar && tdFar.classList.contains("is-focused") && tdFar.classList.contains("is-focus-attn"),
    label + ": far off-window pending entry e901 mounts into thread drawer and receives amber focus pulse");
}

(async () => {
  {
    const tgt = { label: "web/app.js", src: bundle.readWebAppJS(rootDir) };
    await runSuite(tgt.label, tgt.src);
  }
  console.log("ALL_NOTEBOOK_URGENT_UX_CONTRACTS_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	out, err := runTopicNodeScript(t, "", script, rootDir)
	if err != nil {
		t.Fatalf("notebook urgent ux contract test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "ALL_NOTEBOOK_URGENT_UX_CONTRACTS_OK") {
		t.Fatalf("unexpected node test output: %s", string(out))
	}
}
